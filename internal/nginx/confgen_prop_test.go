package nginx

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// listenLine matches a listen directive at the start of a line.
var listenLine = regexp.MustCompile(`(?m)^\s*listen (\d+)(?: (ssl|udp))?;`)

// dirtyGen draws text that carries the characters able to end a directive
// or close a block.
func dirtyGen() *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom([]rune("ab9 ;{}#\n\r\t\"'\\/$")), 0, 10, 20)
}

func dirtyString(t *rapid.T, label string) string { return dirtyGen().Draw(t, label) }

// someNames is either text that survives sanitizing or text that may not.
func someNames(t *rapid.T, label string) string {
	return rapid.OneOf(rapid.Just("a.example.com"), dirtyGen()).Draw(t, label)
}

// extraLineGen draws one line of the extra-directives field: a directive
// name with a value that may carry the characters able to end it or open a
// block, or a line that only looks like one.
//
// The concrete shapes are drawn as often as the random ones on purpose:
// a directive that moves the rule (a listen, an allow, a proxy_pass) is
// exactly what the field must not be able to do, so every run has to try
// it rather than wait for a lucky draw.
func extraLineGen() *rapid.Generator[string] {
	names := []string{
		"proxy_timeout", "proxy_buffering", "client_max_body_size", "gzip",
		"listen", "server_name", "allow", "deny", "proxy_pass", "include",
		"location", "upstream", "server", "stream", "http", "map", "events",
		"return", "rewrite", "root", "alias", "try_files", "set",
	}
	directive := rapid.Custom(func(t *rapid.T) string {
		name := rapid.SampledFrom(names).Draw(t, "name")
		if !rapid.Bool().Draw(t, "with a value") {
			return name + ";"
		}
		return name + " " + dirtyGen().Draw(t, "value") + ";"
	})
	return rapid.OneOf(
		rapid.SampledFrom([]string{
			"listen 6666;",
			"listen 7000 udp;",
			"proxy_pass 6.6.6.6:80;",
			"allow 0.0.0.0;",
			"deny all;",
			"server_name other.example.com;",
			"include /etc/passwd;",
			"return 301 https://evil.example.com;",
			"client_max_body_size 10m;",
			"proxy_timeout 1h;",
			"proxy_buffering off\\;",
			`add_header X-Frame-Options "SAMEORIGIN";`,
			`proxy_set_header Connection "";`,
			"proxy_read_timeout 1h; # long jobs",
			"proxy_timeout\t2m;",
			"proxy_timeout ;;",
			"proxy_timeout 1h;;",
			"proxy_timeout 1h; gzip on;",
		}),
		directive,
		dirtyGen(),
		rapid.Just("# a comment"),
	)
}

// extraLines draws the extra-directives field: zero to four lines.
func extraLines(t *rapid.T, label string) string {
	n := rapid.IntRange(0, 4).Draw(t, label)
	parts := make([]string, n)
	for i := range parts {
		parts[i] = extraLineGen().Draw(t, label)
	}
	return strings.Join(parts, "\n")
}

// drawMapping draws a rule with every field filled, from the values the
// form and the importer can actually store: ports are 0 or usable.
func drawMapping(t *rapid.T, i int) model.Mapping {
	port := rapid.SampledFrom([]int{0, 1, 80, 443, 8080, 8443, 65535}).Draw(t, "listen port")
	return model.Mapping{
		Name:            dirtyString(t, "name"),
		Protocol:        rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP, model.HTTP, model.HTTPS}).Draw(t, "protocol"),
		Enabled:         rapid.Bool().Draw(t, "enabled"),
		ListenPort:      port,
		ServerNames:     someNames(t, "server names"),
		ListenPath:      dirtyString(t, "path"),
		UpstreamHost:    dirtyString(t, "upstream host"),
		UpstreamPort:    rapid.IntRange(1, 65535).Draw(t, "upstream port"),
		TLSCertPath:     dirtyString(t, "cert"),
		TLSKeyPath:      dirtyString(t, "key"),
		RedirectHTTP:    rapid.Bool().Draw(t, "redirect"),
		ExtraDirectives: extraLines(t, "extra"),
		ProxyMode:       rapid.SampledFrom([]model.ProxyMode{model.ProxyStandard, model.ProxyMinimal, model.ProxyCustom}).Draw(t, "proxy mode"),
		ProxyHeaders:    dirtyString(t, "proxy headers"),
		ProxyPassURL:    dirtyString(t, "proxy pass url"),
		SortOrder:       i,
	}
}

// wantedBlocks is what the configuration must contain for one rule: the
// promise, written out rather than read back from the generator.
func wantedBlocks(m model.Mapping) int {
	if !m.Enabled {
		return 0
	}
	switch m.Protocol {
	case model.TCP, model.UDP:
		if m.ListenPort < 1 || m.ListenPort > 65535 {
			return 0
		}
		return 1
	case model.HTTP:
		return 1
	case model.HTTPS:
		if m.RedirectHTTP && model.StripInject(m.ServerNames) != "" {
			return 2
		}
		return 1
	}
	return 0
}

// wantedPort is the port a rule's own block listens on: the rule's port,
// or the protocol's default when the user left it empty.
func wantedPort(m model.Mapping) int {
	if m.ListenPort >= 1 && m.ListenPort <= 65535 {
		return m.ListenPort
	}
	if m.Protocol == model.HTTPS {
		return 443
	}
	return 80
}

func listensIn(conf string) []string {
	var out []string
	for _, mt := range listenLine.FindAllStringSubmatch(conf, -1) {
		out = append(out, strings.TrimSpace(mt[0]))
	}
	sort.Strings(out)
	return out
}

// No value a user types may add a server block, a listen directive or an
// allow line: whatever it holds stays inside the value it was written to.
func TestPropInjectedValuesCannotAddBlocksOrListens(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		ms := make([]model.Mapping, n)
		for i := range ms {
			ms[i] = drawMapping(t, i)
		}

		conf := Generate(ms, GenOptions{Now: fixedNow})

		blocks := len(lineServer.FindAllString(conf, -1))
		wantBlocks := 0
		for _, m := range ms {
			wantBlocks += wantedBlocks(m)
		}
		if blocks != wantBlocks {
			t.Fatalf("%d server blocks, want %d:\n%s", blocks, wantBlocks, conf)
		}

		var want []string
		for _, m := range ms {
			if !m.Enabled {
				continue
			}
			switch m.Protocol {
			case model.TCP, model.UDP:
				if p := m.ListenPort; p >= 1 && p <= 65535 {
					suffix := ""
					if m.Protocol == model.UDP {
						suffix = " udp"
					}
					want = append(want, fmt.Sprintf("listen %d%s;", p, suffix))
				}
			case model.HTTP:
				want = append(want, fmt.Sprintf("listen %d;", wantedPort(m)))
			case model.HTTPS:
				want = append(want, fmt.Sprintf("listen %d ssl;", wantedPort(m)))
				if m.RedirectHTTP && model.StripInject(m.ServerNames) != "" {
					want = append(want, "listen 80;")
				}
			}
		}
		sort.Strings(want)
		if got := listensIn(conf); !sameList(got, want) {
			t.Fatalf("listen directives = %v, want %v:\n%s", got, want, conf)
		}
	})
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A custom proxy header list may only ever produce proxy_* header
// directives: a line that would close the location or start a block is
// dropped, and when nothing survives the standard headers come back.
func TestPropCustomProxyHeadersStayHeaders(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Protocol = model.HTTP
		m.ProxyMode = model.ProxyCustom
		m.ExtraDirectives = ""

		conf := Generate([]model.Mapping{m}, GenOptions{Now: fixedNow})

		if n := len(lineServer.FindAllString(conf, -1)); n != 1 {
			t.Fatalf("%d server blocks for one rule:\n%s", n, conf)
		}
		if n := len(listenLine.FindAllString(conf, -1)); n != 1 {
			t.Fatalf("%d listen directives for one rule:\n%s", n, conf)
		}

		var kept int
		var pass string
		for _, line := range strings.Split(conf, "\n") {
			body := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(body, "proxy_set_header"):
				if !proxyDirective.MatchString(body) {
					t.Fatalf("a line that is not a header directive survived: %q", body)
				}
				kept++
			case strings.HasPrefix(body, "proxy_pass"):
				pass = body
			}
		}
		if pass == "" {
			t.Fatalf("the location has no proxy_pass:\n%s", conf)
		}
		// Either the user's directives survive as headers, or the standard
		// set stands in for them; never an empty location.
		if kept == 0 {
			t.Fatalf("no proxy headers at all:\n%s", conf)
		}
		if kept < len(standardProxyHeaders("")) {
			t.Fatalf("%d proxy headers, fewer than the standard set:\n%s", kept, conf)
		}
	})
}

// A whitelist that sanitizes away must never leave a bare deny all behind,
// which would lock the administrator out of their own rule.
func TestPropWhitelistNeverLeavesABareDeny(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 4).Draw(t, "entries")
		ips := make([]string, n)
		for i := range ips {
			ips[i] = dirtyString(t, "ip")
		}
		m := drawMapping(t, 0)
		m.Enabled = true

		conf := Generate([]model.Mapping{m}, GenOptions{WhitelistIPs: ips, Now: fixedNow})

		if !strings.Contains(conf, "deny all;") {
			return // nothing to lock out
		}
		if !strings.Contains(conf, "allow ") {
			t.Fatalf("deny all with no allow:\n%s", conf)
		}
		for _, line := range strings.Split(conf, "\n") {
			body := strings.TrimSpace(line)
			if !strings.HasPrefix(body, "allow ") {
				continue
			}
			arg := strings.TrimSuffix(strings.TrimPrefix(body, "allow "), ";")
			if arg == "" || strings.ContainsAny(arg, ";{}#\n\r") {
				t.Fatalf("an allow line carries a character that ends it: %q", body)
			}
		}
	})
}

// The HTTP-to-HTTPS redirect is a second way into the rule, so it carries
// the same access control as the TLS block: a whitelist that closes the
// TLS block cannot be walked around through port 80.
func TestPropHTTPSRedirectCarriesTheWhitelist(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := model.Mapping{
			Name:         "tls",
			Protocol:     model.HTTPS,
			Enabled:      true,
			ListenPort:   rapid.SampledFrom([]int{0, 443, 8443}).Draw(t, "port"),
			ServerNames:  "app.example.com",
			ListenPath:   "/",
			UpstreamHost: "10.0.0.7",
			UpstreamPort: rapid.IntRange(1, 65535).Draw(t, "upstream port"),
			RedirectHTTP: true,
		}
		ip := fmt.Sprintf("10.%d.%d.%d", rapid.IntRange(0, 255).Draw(t, "a"), rapid.IntRange(0, 255).Draw(t, "b"), rapid.IntRange(1, 254).Draw(t, "c"))

		conf := Generate([]model.Mapping{m}, GenOptions{WhitelistIPs: []string{ip}, Now: fixedNow})

		var blocks []string
		for _, part := range strings.Split(conf, "  server {") {
			if strings.Contains(part, "allow "+ip+";") {
				blocks = append(blocks, part)
			}
		}
		if len(blocks) != 2 {
			t.Fatalf("%d blocks carry the whitelist, want the redirect and the TLS block:\n%s", len(blocks), conf)
		}
		if !strings.Contains(conf, "return 301 https://$host$request_uri;") {
			t.Fatalf("the redirect went missing:\n%s", conf)
		}
	})
}

// The listen port in the configuration is the rule's own: the port the
// user typed, or the protocol's default when they left it empty.
func TestPropListenPortIsTheRulesOwn(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Protocol = rapid.SampledFrom([]model.Protocol{model.HTTP, model.HTTPS}).Draw(t, "protocol")
		m.ListenPort = rapid.SampledFrom([]int{0, 1, 80, 443, 8080, 8443, 65535}).Draw(t, "port")
		m.RedirectHTTP = false

		conf := Generate([]model.Mapping{m}, GenOptions{Now: fixedNow})

		want := fmt.Sprintf("listen %d", wantedPort(m))
		if m.Protocol == model.HTTPS {
			want += " ssl"
		}
		want += ";"
		if got := listensIn(conf); !sameList(got, []string{want}) {
			t.Fatalf("listen = %v, want %q:\n%s", got, want, conf)
		}
	})
}

// Removing disabled rules must preserve both the exported bytes and the diagnostics.
func TestPropDisabledRulesAreNotRendered(t *testing.T) {
	opts := GenOptions{Now: fixedNow}
	if lineServer.MatchString(Generate(nil, opts)) {
		t.Fatal("empty configuration contains a server block")
	}
	rapid.Check(t, func(t *rapid.T) {
		var all, enabled []model.Mapping
		for i, n := 0, rapid.IntRange(1, 6).Draw(t, "rules"); i < n; i++ {
			m := drawMapping(t, i)
			if i == 0 {
				m.Enabled = false
			}
			all = append(all, m)
			if m.Enabled {
				enabled = append(enabled, m)
			}
		}
		got, gotDropped := GenerateReport(all, opts)
		want, wantDropped := GenerateReport(enabled, opts)
		if got != want || !slices.Equal(gotDropped, wantDropped) {
			t.Fatalf("disabled rows changed export: configuration equal=%v, dropped lines=%v want=%v", got == want, gotDropped, wantDropped)
		}
	})
}

// tuningDirective is the set of directives the field may hold, written out
// here rather than read from the generator: the promise is that the export
// only gains proxy and client tuning, not that it agrees with whatever the
// generator currently allows.
func tuningDirective(name string) bool {
	if name == "proxy_pass" {
		return false
	}
	for _, prefix := range []string{"proxy_", "client_", "gzip", "add_header", "keepalive_", "limit_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	switch name {
	case "send_timeout", "tcp_nodelay", "tcp_nopush":
		return true
	}
	return false
}

// directiveShape reports whether a line the configuration gained is one
// setting: a name from the tuning families, one value, and a semicolon,
// with no block brace and no second directive in it. Braces and semicolons
// inside quotes are literal text to nginx, so the walk tracks quotes.
func directiveShape(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || !strings.HasSuffix(t, ";") {
		return false
	}
	var quote rune
	semis := 0
	for _, r := range t {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ';':
			semis++
		case r == '{' || r == '}' || r == '\\' || (r < 0x20 && r != '\t') || r == 0x7f:
			// nginx reads a backslash as an escape, so "off\;" is not a
			// directive that ends: the export would fail to parse rather
			// than apply it.
			return false
		}
	}
	if quote != 0 || semis != 1 {
		return false
	}
	name := t[:strings.IndexAny(t, " \t;")]
	return tuningDirective(name)
}

// braceCount counts the braces nginx would see as block boundaries: the ones
// outside quotes. A value may hold a brace as literal text — proxy_timeout
// '{'; is balanced even though the text holds one more { than } — so counting
// the raw characters would report a configuration that nginx reads as
// balanced as unbalanced.
func braceCount(conf string) (open, close int) {
	var quote rune
	for _, r := range conf {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '{':
			open++
		case r == '}':
			close++
		}
	}
	return open, close
}

// bodyOf is a line without its trailing comment, for comparing what the
// user wrote with what the configuration holds.
func bodyOf(line string) string {
	if i, ok := scanExtra(line); ok && i > 0 {
		return strings.TrimSpace(line[:i])
	}
	return strings.TrimSpace(line)
}

// The field adds directives and nothing else. Compared with the same rule
// without extra directives, every line the configuration gains is one bare
// directive: nothing it holds can close a block, open one, or comment out
// what follows. Our own parser is forgiving about a stray brace inside a
// line; nginx, which runs the export, is not.
func TestPropExtraDirectivesOnlyAddDirectiveLines(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.ExtraDirectives = extraLines(t, "extra")
		base := m
		base.ExtraDirectives = ""

		got := Generate([]model.Mapping{m}, GenOptions{Now: fixedNow})
		want := Generate([]model.Mapping{base}, GenOptions{Now: fixedNow})

		inBase := make(map[string]bool)
		for _, line := range strings.Split(want, "\n") {
			inBase[line] = true
		}
		for _, line := range strings.Split(got, "\n") {
			if inBase[line] || strings.TrimSpace(line) == "" {
				continue
			}
			if !directiveShape(line) {
				t.Fatalf("extra directives %q added a line that is not one directive: %q\n%s",
					m.ExtraDirectives, line, got)
			}
		}
		// Compared with the same rule without extra directives: the field may
		// not change how many blocks the configuration opens or closes.
		gotOpen, gotClose := braceCount(got)
		baseOpen, baseClose := braceCount(want)
		if gotOpen != baseOpen || gotClose != baseClose {
			t.Fatalf("extra directives %q changed the block structure: %d { and %d } became %d { and %d }\n%s",
				m.ExtraDirectives, baseOpen, baseClose, gotOpen, gotClose, got)
		}
	})
}

// The extra directives a user types are settings inside their block, not a
// way to write more configuration: a line that closes the block or starts
// a new one cannot turn into a rule of its own, and the configuration
// still reads back as the one rule it was written from.
func TestPropExtraDirectivesStayInsideTheirBlock(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Protocol = rapid.SampledFrom([]model.Protocol{model.HTTP, model.HTTPS, model.TCP}).Draw(t, "protocol")
		m.ListenPort = rapid.SampledFrom([]int{80, 443, 8080}).Draw(t, "port")
		m.RedirectHTTP = false
		m.ServerNames = "a.example.com"
		m.ListenPath = "/"
		m.UpstreamHost = "10.0.0.1"
		m.TLSCertPath, m.TLSKeyPath = "", ""
		m.ExtraDirectives = extraLines(t, "extra")

		conf := Generate([]model.Mapping{m}, GenOptions{Now: fixedNow})

		if n, want := len(lineServer.FindAllString(conf, -1)), wantedBlocks(m); n != want {
			t.Fatalf("extra directives %q made %d server blocks, want %d:\n%s", m.ExtraDirectives, n, want, conf)
		}
		var want []string
		if m.Protocol == model.HTTPS {
			want = []string{fmt.Sprintf("listen %d ssl;", wantedPort(m))}
		} else if m.Protocol == model.HTTP {
			want = []string{fmt.Sprintf("listen %d;", wantedPort(m))}
		} else {
			want = []string{fmt.Sprintf("listen %d;", m.ListenPort)}
		}
		if got := listensIn(conf); !sameList(got, want) {
			t.Fatalf("extra directives %q added listens: %v, want %v:\n%s", m.ExtraDirectives, got, want, conf)
		}
		// The whole point of the field: whatever it holds, the export is
		// still one well-formed rule that reads back as itself.
		back, err := Parse(conf)
		if err != nil {
			t.Fatalf("extra directives %q made the configuration unreadable: %v\n%s", m.ExtraDirectives, err, conf)
		}
		if len(back) != 1 {
			t.Fatalf("extra directives %q read back as %d rules, want 1:\n%s", m.ExtraDirectives, len(back), conf)
		}
		if back[0].ListenPort != wantedPort(m) {
			t.Fatalf("extra directives %q moved the rule to port %d, want %d:\n%s",
				m.ExtraDirectives, back[0].ListenPort, wantedPort(m), conf)
		}
	})
}

// A configuration the generator wrote reads back as the rules it was
// written from, so a snapshot rolled back restores the same rules.
func TestPropGeneratedConfigReadsBackAsTheSameRules(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		ms := make([]model.Mapping, n)
		for i := range ms {
			ms[i] = drawMapping(t, i)
			ms[i].Name = fmt.Sprintf("rule-%d", i)
			ms[i].Enabled = true
			ms[i].Protocol = rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP, model.HTTP, model.HTTPS}).Draw(t, "protocol")
			ms[i].ListenPort = rapid.SampledFrom([]int{80, 443, 8080, 8443, 9000, 5353}).Draw(t, "port")
			ms[i].ExtraDirectives = ""
			ms[i].ProxyMode = model.ProxyStandard
			ms[i].ProxyHeaders = ""
			ms[i].ProxyPassURL = ""
			ms[i].RedirectHTTP = false
			ms[i].ServerNames = "a.example.com"
			ms[i].UpstreamHost = "10.0.0.1"
		}

		conf := Generate(ms, GenOptions{Now: fixedNow})
		back, err := Parse(conf)
		if err != nil {
			t.Fatalf("reading back the configuration: %v\n%s", err, conf)
		}
		if len(back) != len(ms) {
			t.Fatalf("%d rules came back, want %d:\n%s", len(back), len(ms), conf)
		}
		// The configuration is written grouped by protocol, so the rules
		// come back in that order rather than the one they went in: they
		// are matched by name.
		byName := make(map[string]model.Mapping, len(back))
		for _, m := range back {
			byName[m.Name] = m
		}
		for i := range ms {
			got, ok := byName[ms[i].Name]
			if !ok {
				t.Fatalf("rule %q did not come back:\n%s", ms[i].Name, conf)
			}
			if got.Protocol != ms[i].Protocol {
				t.Fatalf("rule %q came back as %s, want %s:\n%s", ms[i].Name, got.Protocol, ms[i].Protocol, conf)
			}
			if got.ListenPort != wantedPort(ms[i]) {
				t.Fatalf("rule %q came back on port %d, want %d:\n%s", ms[i].Name, got.ListenPort, wantedPort(ms[i]), conf)
			}
			if got.UpstreamHost != ms[i].UpstreamHost || got.UpstreamPort != ms[i].UpstreamPort {
				t.Fatalf("rule %q came back as %s:%d, want %s:%d:\n%s", ms[i].Name,
					got.UpstreamHost, got.UpstreamPort, ms[i].UpstreamHost, ms[i].UpstreamPort, conf)
			}
		}
	})
}

// The address the UI copies is the address the rule listens on: the port
// shown and the port written into the configuration are the same one.
func TestPropHumanizeListenShowsTheListeningPort(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Protocol = rapid.SampledFrom([]model.Protocol{model.HTTP, model.HTTPS}).Draw(t, "protocol")
		m.ListenPort = rapid.SampledFrom([]int{0, 80, 443, 8080, 8443, 65535}).Draw(t, "port")
		m.RedirectHTTP = false
		if model.StripInject(m.ServerNames) == "" {
			m.ServerNames = ""
		}

		shown := HumanizeListen(m)
		if i := strings.LastIndex(shown, ":"); i >= 0 {
			port, err := strconv.Atoi(shown[i+1:])
			if err != nil {
				t.Fatalf("the shown address carries no port: %q", shown)
			}
			if port != wantedPort(m) {
				t.Fatalf("%s port %d is shown as %q, but it listens on %d", m.Protocol, m.ListenPort, shown, wantedPort(m))
			}
		}
	})
}

// Nothing the user wrote disappears without a word: a line the generator
// did not write comes back in the report, named with its rule, and a line
// it did write is in the configuration.
func TestPropEveryDroppedLineIsReported(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Name = "rule-under-test"
		m.Protocol = rapid.SampledFrom([]model.Protocol{model.TCP, model.HTTP, model.HTTPS}).Draw(t, "protocol")
		m.ListenPort = rapid.SampledFrom([]int{80, 443, 8080}).Draw(t, "port")
		m.ExtraDirectives = extraLines(t, "extra")

		conf, dropped := GenerateReport([]model.Mapping{m}, GenOptions{Now: fixedNow})

		// A dropped line must not be among the lines the field added. A
		// bare "}" is a fair line to drop and also a fair line to write as
		// a block's close, so the comparison is against the same rule with
		// no extra directives, not against every line of the file.
		base := m
		base.ExtraDirectives = ""
		added := make(map[string]int)
		for _, line := range strings.Split(conf, "\n") {
			added[strings.TrimSpace(line)]++
		}
		for _, line := range strings.Split(Generate([]model.Mapping{base}, GenOptions{Now: fixedNow}), "\n") {
			added[strings.TrimSpace(line)]--
		}

		reported := make(map[string]bool, len(dropped))
		for _, d := range dropped {
			if d.Rule != m.Name {
				t.Fatalf("a dropped line is reported under rule %q, want %q: %q", d.Rule, m.Name, d.Line)
			}
			reported[d.Line] = true
			if added[d.Line] > 0 {
				t.Fatalf("line %q is reported as dropped but the field added it:\n%s", d.Line, conf)
			}
		}

		for _, line := range strings.Split(m.ExtraDirectives, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			if comment, _ := scanExtra(trimmed); comment == 0 {
				continue // a comment says nothing to write
			}
			clean, ok := cleanExtraLine(trimmed)
			switch {
			case ok && added[clean] <= 0:
				t.Fatalf("line %q was accepted but is not in the configuration:\n%s", trimmed, conf)
			case !ok && !reported[trimmed]:
				t.Fatalf("line %q was dropped without being reported (dropped: %v)\n%s",
					trimmed, dropped, conf)
			}
		}
	})
}

// The field only ever adds tuning: no line it holds can change where the
// rule listens, who may reach it, what it forwards to, or which block it
// sits in — however the line is written.
func TestPropExtraDirectivesAreTuningOnly(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Protocol = rapid.SampledFrom([]model.Protocol{model.TCP, model.HTTP, model.HTTPS}).Draw(t, "protocol")
		m.ListenPort = rapid.SampledFrom([]int{80, 443, 8080}).Draw(t, "port")
		m.RedirectHTTP = false
		m.ServerNames = "a.example.com"
		m.ExtraDirectives = extraLines(t, "extra")

		base := m
		base.ExtraDirectives = ""
		got, _ := GenerateReport([]model.Mapping{m}, GenOptions{Now: fixedNow})
		want := Generate([]model.Mapping{base}, GenOptions{Now: fixedNow})

		inBase := make(map[string]bool)
		for _, line := range strings.Split(want, "\n") {
			inBase[line] = true
		}
		for _, line := range strings.Split(got, "\n") {
			if inBase[line] || strings.TrimSpace(line) == "" {
				continue
			}
			trimmed := strings.TrimSpace(line)
			name := trimmed[:strings.IndexAny(trimmed, " \t;")]
			if !tuningDirective(name) {
				t.Fatalf("extra directives %q added %q, which is not tuning:\n%s", m.ExtraDirectives, line, got)
			}
			for _, denied := range []string{"listen ", "server_name ", "allow ", "deny ", "proxy_pass ", "include "} {
				if strings.Contains(trimmed, denied) {
					t.Fatalf("extra directives %q added %q:\n%s", m.ExtraDirectives, line, got)
				}
			}
		}
	})
}

// A directive that names an outside file, or that nginx runs before the
// access rules, is not tuning and is never written: a rule's access
// control has to hold whatever the field holds.
func TestPropRuleShapingDirectivesAreNeverWritten(t *testing.T) {
	shaping := []string{
		"return 200 ok;",
		"return 301 https://evil.example.com;",
		"rewrite ^ https://evil.example.com permanent;",
		"set_real_ip_from 0.0.0.0/0;",
		"real_ip_header X-Forwarded-For;",
		"real_ip_recursive on;",
		"satisfy any;",
		"auth_basic off;",
		"auth_basic_user_file /etc/passwd;",
		"auth_request /admin;",
		"fastcgi_pass 127.0.0.1:9000;",
		"uwsgi_pass 127.0.0.1:9000;",
		"scgi_pass 127.0.0.1:9000;",
		"grpc_pass grpc://127.0.0.1:9000;",
		"memcached_pass 127.0.0.1:11211;",
		"mirror /evil;",
		"access_log /tmp/leak.log;",
		"root /etc;",
		"alias /etc/;",
		"ssl_certificate /etc/passwd;",
		"error_page 404 /evil;",
		"try_files $uri /evil;",
	}
	for _, protocol := range []model.Protocol{model.TCP, model.HTTP, model.HTTPS} {
		for _, line := range shaping {
			conf, dropped := GenerateReport([]model.Mapping{{
				Name: "r", Protocol: protocol, Enabled: true, ListenPort: 8080,
				ServerNames: "a.example.com", UpstreamHost: "10.0.0.1", UpstreamPort: 80,
				ExtraDirectives: line,
			}}, GenOptions{Now: fixedNow})

			if strings.Contains(conf, line) {
				t.Errorf("%s rule wrote shaping directive %q:\n%s", protocol, line, conf)
			}
			if len(dropped) != 1 || dropped[0].Line != line {
				t.Errorf("%s rule dropped %q without reporting it: %v", protocol, line, dropped)
			}
		}
	}
}

// The directives the chips and the golden test offer keep working: a field
// whose lines are all tuning loses none of them.
func TestPropTuningLinesAreAllKept(t *testing.T) {
	kept := []string{
		"proxy_timeout 1h;",
		"proxy_connect_timeout 5s;",
		"proxy_read_timeout 1h;",
		"proxy_http_version 1.1;",
		"proxy_buffering off;",
		"client_max_body_size 10m;",
		"gzip on;",
		"proxy_read_timeout 1h; # long jobs",
		`add_header X-Frame-Options "SAMEORIGIN";`,
		`proxy_set_header Connection "";`,
		"proxy_timeout\t2m;",
	}
	for _, protocol := range []model.Protocol{model.TCP, model.HTTP, model.HTTPS} {
		conf, dropped := GenerateReport([]model.Mapping{{
			Name: "r", Protocol: protocol, Enabled: true, ListenPort: 8080,
			ServerNames: "a.example.com", UpstreamHost: "10.0.0.1", UpstreamPort: 80,
			ExtraDirectives: strings.Join(kept, "\n"),
		}}, GenOptions{Now: fixedNow})

		if len(dropped) != 0 {
			t.Errorf("%s rule dropped tuning lines: %v", protocol, dropped)
		}
		for _, line := range kept {
			if !strings.Contains(conf, bodyOf(line)) {
				t.Errorf("%s rule lost %q:\n%s", protocol, line, conf)
			}
		}
	}
}

// Nothing is cleared at save time and lost later: every line the apply
// leaves out was already named when the rule was saved. A rule that is
// disabled or has no port is not written at all, so the save may name more
// lines than the apply does — saying those will not be written stays true.
func TestPropSavedRuleReportsWhatApplyReports(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := drawMapping(t, 0)
		m.Enabled = true
		m.Name = "rule-under-test"
		m.ExtraDirectives = extraLines(t, "extra")

		atSave := make(map[Dropped]bool)
		for _, d := range DroppedLines(m) {
			atSave[d] = true
		}

		_, atApply := GenerateReport([]model.Mapping{m}, GenOptions{Now: fixedNow})
		for _, d := range atApply {
			if !atSave[d] {
				t.Fatalf("apply drops %q but saving the rule said nothing about it (extra %q)",
					d.Line, m.ExtraDirectives)
			}
		}
	})
}

func TestPropProxyHeadersAlignWithProxyPass(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := model.Mapping{
			Name: "align", Enabled: true, ListenPort: 8080,
			ServerNames: "align.example.test", UpstreamHost: "localhost",
			UpstreamPort: rapid.IntRange(1, 65535).Draw(t, "upstream port"),
			ListenPath:   rapid.SampledFrom([]string{"/", "/api/", "/v1/search"}).Draw(t, "path"),
			RedirectHTTP: rapid.Bool().Draw(t, "redirect"),
			ProxyMode:    rapid.SampledFrom([]model.ProxyMode{model.ProxyStandard, model.ProxyCustom}).Draw(t, "mode"),
		}
		for _, proto := range []model.Protocol{model.HTTP, model.HTTPS} {
			m.Protocol = proto
			conf := Generate([]model.Mapping{m}, GenOptions{Now: fixedNow})
			_, body, found := strings.Cut(conf, "    location "+m.ListenPath+" {\n")
			body, _, end := strings.Cut(body, "\n    }")
			if !found || !end {
				t.Fatalf("%s: missing location for %s", proto, m.ListenPath)
			}
			passIndent := ""
			var headerIndents []string
			for _, line := range strings.Split(body, "\n") {
				directive := strings.TrimLeft(line, " \t")
				indent := strings.TrimSuffix(line, directive)
				if strings.HasPrefix(directive, "proxy_pass ") {
					passIndent = indent
				}
				if strings.HasPrefix(directive, "proxy_set_header ") {
					headerIndents = append(headerIndents, indent)
				}
			}
			if passIndent != "      " || len(headerIndents) == 0 {
				t.Fatalf("%s: missing indented proxy_pass or default headers:\n%s", proto, body)
			}
			for _, indent := range headerIndents {
				if indent != passIndent {
					t.Fatalf("%s: header indentation %q differs from proxy_pass %q", proto, indent, passIndent)
				}
			}
		}
	})
}
