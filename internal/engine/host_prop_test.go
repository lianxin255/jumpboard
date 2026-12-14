package engine

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// auditClientHost is a Host header a client could send: a name or an
// address, with or without a port.
func auditClientHost(t *rapid.T) string {
	var host string
	if rapid.Bool().Draw(t, "clientHostIsAnAddress") {
		host = fmt.Sprintf("192.0.2.%d", rapid.IntRange(1, 254).Draw(t, "clientHostAddress"))
	} else {
		host = fmt.Sprintf("git-%d.example.test", rapid.IntRange(0, 9999).Draw(t, "clientHostName"))
	}
	if rapid.Bool().Draw(t, "clientHostHasAPort") {
		host += ":" + itoa(rapid.IntRange(1, 65535).Draw(t, "clientHostPort"))
	}
	return host
}

// auditHeaderWanted is a proxy_set_header line and the value it must put on
// the wire, given the upstream's address.
type auditHeaderWanted struct {
	line string
	name string
	want func(upstream string) string
}

// TestPropUpstreamSeesTheConfiguredHost：客户端的 Host 头是什么都不要紧。
// 规则约定了上游该看到哪个 Host——标准模式传客户端的，minimal 传上游
// 自己的，自定义模式按 proxy_set_header Host 那一行——抵达上游的就恒
// 是那个值；$proxy_host 展开成上游地址，未知的 $x 原样保留。
func TestPropUpstreamSeesTheConfiguredHost(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		clientHost := auditClientHost(t)
		// Variables nothing knows about: they cannot start like a known one.
		unknown := "$x_" + rapid.StringMatching(`[a-z]{2,10}`).Draw(t, "unknownVariable")
		unknown2 := "$x_" + rapid.StringMatching(`[a-z]{2,10}`).Draw(t, "unknownVariable2")
		literal := "inward.example.test"
		if rapid.Bool().Draw(t, "literalHasAPort") {
			literal += ":" + itoa(rapid.IntRange(1, 65535).Draw(t, "literalPort"))
		}

		m := model.Mapping{
			ID: "1", Name: "git", Enabled: true, Protocol: model.HTTP, ListenPath: "/",
			UpstreamHost: "127.0.0.1",
		}
		// The rule decides which Host the upstream sees; which way the
		// client wrote its own does not matter.
		ofClient := func(string) string { return clientHost }
		ofUpstream := func(upstream string) string { return upstream }
		wantHost := ofClient
		var hostLine string // the proxy_set_header for Host, "" when there is none
		switch rapid.IntRange(0, 7).Draw(t, "style") {
		case 0:
			m.ProxyMode = model.ProxyStandard
		case 1:
			m.ProxyMode = model.ProxyMinimal
			wantHost = ofUpstream
		case 2:
			m.ProxyMode, hostLine = model.ProxyCustom, "Host $host"
		case 3:
			m.ProxyMode, hostLine = model.ProxyCustom, "Host $http_host"
		case 4:
			m.ProxyMode, hostLine, wantHost = model.ProxyCustom, "Host $proxy_host", ofUpstream
		case 5:
			m.ProxyMode, hostLine = model.ProxyCustom, "Host "+literal
			wantHost = func(string) string { return literal }
		case 6:
			// A variable the engine does not know leaves the upstream's own Host.
			m.ProxyMode, hostLine, wantHost = model.ProxyCustom, "Host "+unknown, ofUpstream
		default:
			// No line for Host: the upstream's own address is what goes out.
			m.ProxyMode, wantHost = model.ProxyCustom, ofUpstream
		}

		// Ordinary headers that ride along in a custom mode, each with the
		// value it must have on the wire.
		asIs := func(s string) func(string) string { return func(string) string { return s } }
		riders := []auditHeaderWanted{
			{"X-Trace " + unknown2, "X-Trace", asIs(unknown2)},
			{"X-Up $proxy_host", "X-Up", ofUpstream},
			{"X-Client $host", "X-Client", ofClient},
			{"X-Suffix $host_suffix", "X-Suffix", asIs("$host_suffix")},
			{"X-Http $http_host", "X-Http", ofClient},
			{"X-Remote $remote_addr", "X-Remote", asIs("127.0.0.1")},
		}
		var lines []auditHeaderWanted
		if m.ProxyMode == model.ProxyCustom {
			for i, rider := range riders {
				if rapid.Bool().Draw(t, fmt.Sprintf("with%d", i)) {
					lines = append(lines, rider)
				}
			}
		}

		rec := &auditRecorder{}
		_, up := auditRecordingUpstream(t, rec, "ok")
		m.UpstreamPort = up

		auditRun(t, 1, func(e *Local, ports []int) error {
			m.ListenPort = ports[0]
			if m.ProxyMode == model.ProxyCustom {
				raw := make([]string, 0, len(lines)+1)
				for _, line := range lines {
					raw = append(raw, "proxy_set_header "+line.line+";")
				}
				if hostLine != "" {
					raw = slices.Insert(raw, rapid.IntRange(0, len(raw)).Draw(t, "hostLineAt"), "proxy_set_header "+hostLine+";")
				}
				m.ProxyHeaders = strings.Join(raw, "\n")
			}
			if _, err := e.Apply(Spec{Mappings: []model.Mapping{m}}); err != nil {
				return err
			}
			url := fmt.Sprintf("http://127.0.0.1:%d/info/refs?service=git-upload-pack", ports[0])
			status, body, err := auditGet(url, clientHost)
			if err != nil {
				return fmt.Errorf("GET through the proxy with Host %q: %w", clientHost, err)
			}
			if status != http.StatusOK || body != "ok" {
				return fmt.Errorf("GET through the proxy with Host %q: status %d, body %q; want 200 and %q", clientHost, status, body, "ok")
			}

			upstream := "127.0.0.1:" + itoa(up)
			seen := rec.last(t)
			var wrong []string
			if seen.host != wantHost(upstream) {
				wrong = append(wrong, fmt.Sprintf("Host %q, want %q", seen.host, wantHost(upstream)))
			}
			for _, line := range lines {
				if got := seen.header.Get(line.name); got != line.want(upstream) {
					wrong = append(wrong, fmt.Sprintf("%s %q, want %q", line.name, got, line.want(upstream)))
				}
			}
			if len(wrong) > 0 {
				return fmt.Errorf("client sent Host %q, rule is %s with\n%s\nthe upstream received %s", clientHost, m.ProxyMode, m.ProxyHeaders, strings.Join(wrong, "; "))
			}
			return nil
		})
	})
}
