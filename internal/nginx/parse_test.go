package nginx

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// TestParseRoundTrip checks that the generator's output can be read back
// into the mappings it came from: a snapshot rollback depends on it.
func TestParseRoundTrip(t *testing.T) {
	in := []model.Mapping{
		{Name: "MySQL 内网", Protocol: model.TCP, Enabled: true, ListenPort: 9000,
			UpstreamHost: "192.168.1.10", UpstreamPort: 3306},
		{Name: "DNS", Protocol: model.UDP, Enabled: true, ListenPort: 5353,
			UpstreamHost: "8.8.8.8", UpstreamPort: 53},
		{Name: "GitLab", Protocol: model.HTTP, Enabled: true, ListenPort: 8080,
			ServerNames: "git.example.com", ListenPath: "/", UpstreamHost: "192.168.1.20",
			UpstreamPort: 80, ProxyMode: model.ProxyStandard},
		{Name: "TLS 站点", Protocol: model.HTTPS, Enabled: true, ListenPort: 443,
			ServerNames: "app.example.com", ListenPath: "/api",
			UpstreamHost: "10.0.0.7", UpstreamPort: 8080,
			TLSCertPath: "/etc/ssl/app.pem", TLSKeyPath: "/etc/ssl/app.key",
			RedirectHTTP: true, ProxyMode: model.ProxyStandard},
	}
	conf := Generate(in, GenOptions{Now: fixedNow})

	got, err := Parse(conf)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != len(in) {
		t.Fatalf("parsed %d rules, want %d:\n%s", len(got), len(in), conf)
	}

	// The generator writes the http rules before the stream ones, so the
	// rules are compared by name rather than by position.
	byName := map[string]model.Mapping{}
	for _, m := range got {
		byName[m.Name] = m
	}
	for _, want := range in {
		have, ok := byName[want.Name]
		if !ok {
			t.Errorf("rule %q is missing from the parse", want.Name)
			continue
		}
		if have.Protocol != want.Protocol ||
			have.ListenPort != want.ListenPort ||
			have.UpstreamHost != want.UpstreamHost ||
			have.UpstreamPort != want.UpstreamPort {
			t.Errorf("%q:\n got %+v\nwant %+v", want.Name, have, want)
		}
		if want.ServerNames != "" && have.ServerNames != want.ServerNames {
			t.Errorf("%q server_name: got %q want %q", want.Name, have.ServerNames, want.ServerNames)
		}
		if want.TLSCertPath != "" && have.TLSCertPath != want.TLSCertPath {
			t.Errorf("%q cert: got %q want %q", want.Name, have.TLSCertPath, want.TLSCertPath)
		}
		if want.RedirectHTTP && !have.RedirectHTTP {
			t.Errorf("%q should keep its HTTP redirect", want.Name)
		}
	}
}

// TestParseRejectsTruncated checks that a half-written configuration is an
// error rather than a partial rollback.
func TestParseRejectsTruncated(t *testing.T) {
	conf := "http {\n  server {\n    listen 8080;\n"
	if _, err := Parse(conf); err == nil {
		t.Error("a truncated configuration should be an error")
	}
}

func TestPropParsedDirectivesStayInTheirServerAndKeepOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var conf strings.Builder
		conf.WriteString("http {\n")
		blocks := rapid.IntRange(1, 5).Draw(t, "servers")
		headers, extra := make([][]string, blocks), make([][]string, blocks)
		for i := range blocks {
			fmt.Fprintf(&conf, "  server {\n    listen %d;\n    location / {\n", 8080+i)
			count := rapid.IntRange(0, 40).Draw(t, "directives")
			for j := range count {
				var line string
				if rapid.Bool().Draw(t, "header") {
					line = fmt.Sprintf("proxy_set_header X-Test-%d %d", j, i)
					headers[i] = append(headers[i], line+";")
				} else {
					line = fmt.Sprintf("proxy_read_timeout %ds", 1+i+j)
					extra[i] = append(extra[i], line+";")
				}
				if rapid.Bool().Draw(t, "semicolon") {
					line += ";"
				}
				fmt.Fprintln(&conf, "     ", line)
			}
			conf.WriteString("    }\n  }\n")
		}
		conf.WriteString("}\n")
		got, err := Parse(conf.String())
		if err != nil || len(got) != blocks {
			t.Fatalf("parsed %d servers, want %d: %v", len(got), blocks, err)
		}
		for i, m := range got {
			if m.ProxyHeaders != strings.Join(headers[i], "\n") || m.ExtraDirectives != strings.Join(extra[i], "\n") {
				t.Fatalf("server %d: headers %q, extra %q; want %q, %q", i, m.ProxyHeaders, m.ExtraDirectives, headers[i], extra[i])
			}
		}
	})
}

// An nginx snapshot records the emitted configuration. These two valid UI
// modes deliberately emit the same directives; a reader cannot infer the
// original mode from that snapshot, even if it preserves all six headers.
func TestPropSnapshotTextCannotDistinguishEquivalentProxyModes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rule := model.Mapping{
			Name: "site", Enabled: true, Protocol: model.HTTP,
			ListenPort:   rapid.IntRange(1, 65535).Draw(t, "listen"),
			UpstreamHost: "127.0.0.1", UpstreamPort: rapid.IntRange(1, 65535).Draw(t, "upstream"),
			ListenPath: rapid.SampledFrom([]string{"/", "/api", "/static"}).Draw(t, "path"),
			ProxyMode:  model.ProxyStandard,
		}
		opts := GenOptions{Now: fixedNow}
		standard := Generate([]model.Mapping{rule}, opts)
		rule.ProxyMode = model.ProxyCustom
		rule.ProxyHeaders = strings.Join(standardProxyHeaders(""), "\n")
		custom := Generate([]model.Mapping{rule}, opts)
		if custom != standard || !strings.Contains(custom, "proxy_set_header Host $host;") {
			t.Fatalf("expected two distinct modes to produce the same non-empty proxy configuration")
		}
	})
}

// 57f5c41：location 中的跳转只属于当前路径，不能吞掉规则或把跳转标记传给下一条。
func TestPropLocationRedirectKeepsItsServer(t *testing.T) {
	for mask := 0; mask < 8; mask++ {
		for target := range 3 {
			t.Run(fmt.Sprintf("redirects=%03b/location=%d", mask, target), func(t *testing.T) {
				var rules []model.Mapping
				for i := range 3 {
					rules = append(rules, model.Mapping{
						Name: fmt.Sprintf("site-%d", i), Protocol: model.HTTPS, Enabled: true,
						ServerNames: fmt.Sprintf("site-%d.example", i), ListenPort: 8443 + i,
						ListenPath: fmt.Sprintf("/path-%d", i), UpstreamHost: "localhost", UpstreamPort: 9000 + i,
						RedirectHTTP: mask&(1<<i) != 0, TLSCertPath: "/cert", TLSKeyPath: "/key",
					})
				}
				conf := Generate(rules, GenOptions{Now: fixedNow})
				location := "location " + rules[target].ListenPath + " {"
				if strings.Count(conf, location) != 1 {
					t.Fatalf("expected exactly one %q", location)
				}
				conf = strings.Replace(conf, location, location+"\n      return 301 /moved;", 1)
				got, err := Parse(conf)
				if err != nil || len(got) != len(rules) {
					t.Fatalf("read %d rules, want %d: %v", len(got), len(rules), err)
				}
				for i, m := range got {
					want := rules[i]
					if m.Name != want.Name || m.RedirectHTTP != want.RedirectHTTP || m.ListenPath != want.ListenPath || m.UpstreamPort != want.UpstreamPort {
						t.Fatalf("rule %d: name=%q redirect=%v path=%q upstream port=%d; want %q %v %q %d", i, m.Name, m.RedirectHTTP, m.ListenPath, m.UpstreamPort, want.Name, want.RedirectHTTP, want.ListenPath, want.UpstreamPort)
					}
				}
			})
		}
	}
}
