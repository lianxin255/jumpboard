package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

// replyGateway 按当前设定的内容作答，用来喂一份指定的模型回复。
type replyGateway struct {
	mu      sync.Mutex
	content string
	srv     *httptest.Server
}

func newReplyGateway(t *testing.T) *replyGateway {
	t.Helper()
	g := &replyGateway{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		content := g.content
		g.mu.Unlock()
		w.Write(chatReply(content))
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *replyGateway) draft(t *rapid.T, obj map[string]any) (Draft, error) {
	t.Helper()
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	g.mu.Lock()
	g.content = string(b)
	g.mu.Unlock()
	return New(Settings{BaseURL: g.srv.URL, Model: "test"}).Draft(context.Background(), "x")
}

var labelRunes = []rune("abcXYZ019 -_.:/中文")

func drawLabel(t *rapid.T, name string) string {
	return rapid.StringOfN(rapid.RuneFrom(labelRunes), 1, 12, 48).Draw(t, name)
}

func drawFields(t *rapid.T) map[string]any {
	return map[string]any{
		"name":            drawLabel(t, "name"),
		"protocol":        rapid.SampledFrom([]string{"tcp", "udp", "http", "https"}).Draw(t, "protocol"),
		"listenPort":      rapid.IntRange(1, 65535).Draw(t, "listenPort"),
		"serverNames":     drawLabel(t, "serverNames"),
		"listenPath":      drawLabel(t, "listenPath"),
		"upstreamHost":    drawLabel(t, "upstreamHost"),
		"upstreamPort":    rapid.IntRange(1, 65535).Draw(t, "upstreamPort"),
		"proxyMode":       rapid.SampledFrom([]string{"standard", "minimal", "custom"}).Draw(t, "proxyMode"),
		"extraDirectives": rapid.SampledFrom([]string{"proxy_timeout 1h;", "client_max_body_size 10m;", "proxy_read_timeout 60s;"}).Draw(t, "extraDirectives"),
		"explanation":     drawLabel(t, "explanation"),
	}
}

func draftString(d Draft, k string) string {
	switch k {
	case "name":
		return d.Name
	case "protocol":
		return d.Protocol
	case "serverNames":
		return d.ServerNames
	case "listenPath":
		return d.ListenPath
	case "upstreamHost":
		return d.UpstreamHost
	case "proxyMode":
		return d.ProxyMode
	case "extraDirectives":
		return d.ExtraDirectives
	case "explanation":
		return d.Explanation
	}
	return ""
}

func draftPort(d Draft, k string) int {
	if k == "listenPort" {
		return d.ListenPort
	}
	return d.UpstreamPort
}

func draftFields(d Draft) []any {
	return []any{d.Name, d.Protocol, d.ListenPort, d.ServerNames, d.ListenPath, d.UpstreamHost, d.UpstreamPort, d.ProxyMode, d.ExtraDirectives, d.Explanation}
}

// checkDraft 断言草稿里除 skip 以外的字段都等于 want。
func checkDraft(t *rapid.T, got Draft, want map[string]any, skip string) {
	t.Helper()
	for k, v := range want {
		if k == skip {
			continue
		}
		switch k {
		case "listenPort":
			if got.ListenPort != v.(int) {
				t.Fatalf("listenPort = %d, want %v", got.ListenPort, v)
			}
		case "upstreamPort":
			if got.UpstreamPort != v.(int) {
				t.Fatalf("upstreamPort = %d, want %v", got.UpstreamPort, v)
			}
		default:
			if s := draftString(got, k); s != v.(string) {
				t.Fatalf("%s = %q, want %q", k, s, v.(string))
			}
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var fieldKind = map[string]string{
	"name": "str", "protocol": "str", "listenPort": "port", "serverNames": "str",
	"listenPath": "str", "upstreamHost": "str", "upstreamPort": "port",
	"proxyMode": "str", "extraDirectives": "str", "explanation": "str",
}

var wrongStrings = []string{`123`, `true`, `{"a":1}`, `[1,2]`, `[]`}
var wrongPorts = []string{`true`, `{"a":1}`, `[1,2]`, `"abc"`, `"1.5"`, `[]`, `1e400`}

// 一个字段写错形状，只丢那个字段（落到零值），其余照常解出。
func TestPropOneMisshapenFieldDoesNotVoidTheDraft(t *testing.T) {
	g := newReplyGateway(t)
	for _, bad := range sortedKeys(fieldKind) {
		shapes := wrongStrings
		if fieldKind[bad] == "port" {
			shapes = wrongPorts
		}
		for _, shape := range shapes {
			t.Run(bad+"="+shape, func(t *testing.T) {
				rapid.Check(t, func(t *rapid.T) {
					want := drawFields(t)
					want[bad] = json.RawMessage(shape)
					d, err := g.draft(t, want)
					if err != nil {
						t.Fatalf("%s written as %s voided the whole draft: %v", bad, shape, err)
					}
					checkDraft(t, d, want, bad)
					if fieldKind[bad] == "port" {
						if p := draftPort(d, bad); p != 0 {
							t.Fatalf("%s written as %s became %d, want 0", bad, shape, p)
						}
					} else if s := draftString(d, bad); s != "" {
						t.Fatalf("%s written as %s became %q, want empty", bad, shape, s)
					}
				})
			})
		}
	}
}

// 同一个值的几种等价写法，解出的草稿相同。
func TestPropEquivalentFieldShapesDecodeTheSame(t *testing.T) {
	g := newReplyGateway(t)
	rapid.Check(t, func(t *rapid.T) {
		plain := drawFields(t)
		plain["serverNames"] = rapid.StringOfN(rapid.RuneFrom([]rune("abcXYZ019._中文")), 1, 12, 48).Draw(t, "serverNames")
		loose := map[string]any{}
		for k, v := range plain {
			loose[k] = v
		}
		if rapid.Bool().Draw(t, "listenPortAsString") {
			loose["listenPort"] = strconv.Itoa(plain["listenPort"].(int))
		}
		if rapid.Bool().Draw(t, "upstreamPortAsString") {
			loose["upstreamPort"] = " " + strconv.Itoa(plain["upstreamPort"].(int)) + " "
		}
		if rapid.Bool().Draw(t, "serverNamesAsList") {
			loose["serverNames"] = []string{plain["serverNames"].(string)}
		}
		if rapid.Bool().Draw(t, "directivesAsList") {
			loose["extraDirectives"] = []string{plain["extraDirectives"].(string)}
		}
		a, err := g.draft(t, plain)
		if err != nil {
			t.Fatalf("plain shape: %v", err)
		}
		checkDraft(t, a, plain, "")
		b, err := g.draft(t, loose)
		if err != nil {
			t.Fatalf("equivalent shape %v voided the draft: %v", loose, err)
		}
		if !reflect.DeepEqual(draftFields(a), draftFields(b)) {
			t.Fatalf("plain %v\nloose %v", draftFields(a), draftFields(b))
		}
	})
}

// 产品承诺的别名，独立于实现里的表。
var promisedAliases = map[string][]string{
	"listenPort":      {"listenPort", "listen_port", "listen", "port"},
	"serverNames":     {"serverNames", "server_names", "serverName"},
	"listenPath":      {"listenPath", "listen_path", "path"},
	"upstreamHost":    {"upstreamHost", "upstream_host", "upstreamIp", "upstream_ip", "upstreamAddr", "host", "target"},
	"upstreamPort":    {"upstreamPort", "upstream_port", "targetPort", "target_port"},
	"proxyMode":       {"proxyMode", "proxy_mode"},
	"extraDirectives": {"extraDirectives", "extra_directives", "directives"},
	"explanation":     {"explanation", "note"},
}

// 字段写成任一别名，与写成规范名结果相同。
func TestPropFieldAliasesDecodeTheSame(t *testing.T) {
	g := newReplyGateway(t)
	for _, field := range sortedKeys(promisedAliases) {
		for _, alias := range promisedAliases[field] {
			t.Run(field+"="+alias, func(t *testing.T) {
				rapid.Check(t, func(t *rapid.T) {
					plain := drawFields(t)
					loose := map[string]any{}
					for k, v := range plain {
						if k != field {
							loose[k] = v
						}
					}
					loose[alias] = plain[field]
					a, err := g.draft(t, plain)
					if err != nil {
						t.Fatalf("canonical %s: %v", field, err)
					}
					checkDraft(t, a, plain, "")
					b, err := g.draft(t, loose)
					if err != nil {
						t.Fatalf("alias %s: %v", alias, err)
					}
					if !reflect.DeepEqual(draftFields(a), draftFields(b)) {
						t.Fatalf("%s written as %q\ncanonical %v\nalias    %v", field, alias, draftFields(a), draftFields(b))
					}
				})
			})
		}
	}
}

// 产品承诺的代理模式别名，独立于实现里的表。
var promisedModes = map[string]string{
	"standard": "standard", "std": "standard", "default": "standard", "normal": "standard", "full": "standard",
	"minimal": "minimal", "min": "minimal", "fast": "minimal", "simple": "minimal", "passthrough": "minimal",
	"custom": "custom", "none": "custom",
}

func drawSpelling(t *rapid.T, s string) string {
	var b strings.Builder
	for i, r := range s {
		if rapid.Bool().Draw(t, fmt.Sprintf("upper%d", i)) {
			b.WriteString(strings.ToUpper(string(r)))
		} else {
			b.WriteRune(r)
		}
	}
	pad := rapid.SampledFrom([]string{"", " ", "  ", "\t", " \n"}).Draw(t, "pad")
	return pad + b.String() + pad
}

func modeDraft(t *rapid.T, g *replyGateway, mode any) Draft {
	t.Helper()
	d, err := g.draft(t, map[string]any{
		"name": "x", "protocol": "tcp", "upstreamHost": "1.2.3.4", "upstreamPort": 80,
		"proxyMode": mode, "explanation": "说明",
	})
	if err != nil {
		t.Fatalf("proxyMode %v: %v", mode, err)
	}
	return d
}

// 代理模式写成任一别名（不论大小写和空格），都落到承诺的模式上。
func TestPropProxyModeAliasesReachThePromisedMode(t *testing.T) {
	g := newReplyGateway(t)
	aliases := sortedKeys(promisedModes)
	rapid.Check(t, func(t *rapid.T) {
		alias := rapid.SampledFrom(aliases).Draw(t, "alias")
		spelling := drawSpelling(t, alias)
		m, _, err := modeDraft(t, g, spelling).Mapping()
		if err != nil {
			t.Fatalf("proxyMode %q: %v", spelling, err)
		}
		if string(m.ProxyMode) != promisedModes[alias] {
			t.Fatalf("proxyMode %q -> %q, want %q", spelling, m.ProxyMode, promisedModes[alias])
		}
	})
}

// 不认识的代理模式回落为标准反代，并在说明里讲出来。
func TestPropUnknownProxyModeFallsBackAndSaysSo(t *testing.T) {
	g := newReplyGateway(t)
	rapid.Check(t, func(t *rapid.T) {
		label := strings.TrimSpace(drawLabel(t, "mode"))
		if label == "" {
			t.Skip("drawn an empty mode")
		}
		spelling := drawSpelling(t, label)
		lower := strings.ToLower(strings.TrimSpace(spelling))
		if _, known := promisedModes[lower]; known {
			t.Skip("drawn a known alias")
		}
		m, explanation, err := modeDraft(t, g, spelling).Mapping()
		if err != nil {
			t.Fatalf("proxyMode %q: %v", spelling, err)
		}
		if string(m.ProxyMode) != "standard" {
			t.Fatalf("proxyMode %q -> %q, want standard", spelling, m.ProxyMode)
		}
		if explanation == "说明" || !strings.Contains(explanation, lower) || !strings.Contains(explanation, "标准反代") {
			t.Fatalf("proxyMode %q: explanation %q should keep the model's note and say it fell back to 标准反代", spelling, explanation)
		}
	})
}
