// Package nginx generates and parses nginx configurations: the export
// format and the snapshot carrier. The rules themselves run in the Go
// engine, not in nginx.
package nginx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lianxin255/jumpboard/internal/model"
)

// GenOptions are the extras a configuration is built with.
type GenOptions struct {
	// WhitelistIPs, when not empty, adds allow/deny to every server block.
	WhitelistIPs []string
	// Now is the timestamp written into the header, for stable output in
	// tests. Zero means the current time.
	Now time.Time
}

// sanitize removes the characters that could end the directive a value is
// written into, or escape its block.
func sanitize(v string) string { return model.StripInject(v) }

// safePort returns p when it is a usable port, and 0 otherwise.
func safePort(p int) int {
	if p < 1 || p > 65535 {
		return 0
	}
	return p
}

// extraAllowedPrefixes are the directive families a rule's extra
// directives may use: proxy and client tuning, compression, headers and
// connection limits. The field is for settings inside the block, so a
// directive that shapes the rule instead — where it listens, who may
// reach it, what it serves, which block opens, where a file is read from
// — is not one of these and is dropped.
var extraAllowedPrefixes = []string{
	"proxy_", "client_", "gzip", "add_header", "keepalive_", "limit_",
}

// extraAllowedNames are the allowed directives with no prefix above.
var extraAllowedNames = map[string]bool{
	"send_timeout": true,
	"tcp_nodelay":  true,
	"tcp_nopush":   true,
}

// extraDeniedNames are matched by a prefix above but still shape the rule:
// proxy_pass sets what the rule forwards to.
var extraDeniedNames = map[string]bool{"proxy_pass": true}

// extraAllowed reports whether a directive name may appear in a rule's
// extra directives.
func extraAllowed(name string) bool {
	if name == "" || extraDeniedNames[name] {
		return false
	}
	for _, p := range extraAllowedPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return extraAllowedNames[name]
}

// scanExtra walks one line and reports where an unquoted comment starts,
// and whether the line stays inside one directive: no brace, no backslash
// that would escape the semicolon, no control character, no unclosed
// quote.
func scanExtra(s string) (comment int, ok bool) {
	comment = -1
	var quote rune
	for i, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '#':
			return i, true
		case r == '{' || r == '}' || r == '\\' || (r < 0x20 && r != '\t') || r == 0x7f:
			return -1, false
		}
	}
	return -1, quote == 0
}

// splitExtra splits a directive body into its name and its value.
func splitExtra(body string) (name, value string) {
	if i := strings.IndexAny(body, " \t"); i >= 0 {
		return body[:i], strings.TrimSpace(body[i:])
	}
	return body, ""
}

// cleanExtraLine returns the line to write for one extra directive, and
// false when the line is not a setting this field may hold.
func cleanExtraLine(line string) (string, bool) {
	t := strings.TrimSpace(line)
	if t == "" {
		return "", false
	}
	comment, ok := scanExtra(t)
	if !ok {
		return "", false
	}
	if comment >= 0 {
		t = strings.TrimSpace(t[:comment])
	}
	if t == "" || !strings.HasSuffix(t, ";") {
		return "", false
	}
	name, value := splitExtra(strings.TrimSuffix(t, ";"))
	if !extraAllowed(name) || value == "" || strings.Contains(value, ";") {
		return "", false
	}
	return t, true
}

// Dropped is an extra directive the generator did not write, and the rule
// it belonged to.
type Dropped struct {
	Rule string
	Line string
}

// DroppedLines reports the extra directives of one rule that the generator
// would leave out, so the form can say so when the rule is saved.
func DroppedLines(m model.Mapping) []Dropped {
	if strings.TrimSpace(m.ExtraDirectives) == "" {
		return nil
	}
	var dropped []Dropped
	renderExtra(m.Name, m.ExtraDirectives, "", &dropped)
	return dropped
}

// renderExtra renders the user's extra directives inside their block, and
// reports the ones it left out so the caller can say so.
//
// A line that is not one setting is dropped rather than trusted: a line
// that closes the block, opens another one, adds a listen or a return
// would turn into configuration of its own, which the exported nginx.conf
// would then run. Blank lines and comments say nothing to write and are
// skipped without a report.
func renderExtra(rule, extra, indent string, dropped *[]Dropped) []string {
	if strings.TrimSpace(extra) == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(extra, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if comment, _ := scanExtra(t); comment == 0 {
			continue
		}
		if clean, ok := cleanExtraLine(t); ok {
			out = append(out, indent+clean)
			continue
		}
		if dropped != nil {
			*dropped = append(*dropped, Dropped{Rule: rule, Line: t})
		}
	}
	return out
}

// standardProxyHeaders are the headers a standard reverse proxy sets.
//
// HTTP/1.1, body size, timeouts and buffering live in the http block, so
// every mode inherits them. The headers cannot move up there:
// proxy_set_header replaces the whole set, so a minimal or custom location
// would inherit Host and be unable to drop it.
func standardProxyHeaders(indent string) []string {
	return []string{
		indent + "proxy_set_header Host $host;",
		indent + "proxy_set_header X-Real-IP $remote_addr;",
		indent + "proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;",
		indent + "proxy_set_header X-Forwarded-Proto $scheme;",
		indent + "proxy_set_header Upgrade $http_upgrade;",
		indent + "proxy_set_header Connection $connection_upgrade;",
	}
}

// proxyDirective matches a line of the custom proxy headers that may be
// written inside a location: a proxy_* directive ending with a semicolon,
// with no brace, quote or newline in it.
var proxyDirective = regexp.MustCompile(`^proxy_[a-z_]+[ \t]+[^;{}#"'\x00-\x1f]+;$`)

// renderProxyDirectives renders what follows proxy_pass in a location.
//
// The custom mode accepts only proxy_* directives, so a line that closes
// the location or starts a server block is dropped rather than trusted:
// the field is for setting headers, not for writing arbitrary nginx.
func renderProxyDirectives(m model.Mapping, indent string) []string {
	switch m.ProxyMode {
	case model.ProxyMinimal:
		return nil
	case model.ProxyCustom:
		if strings.TrimSpace(m.ProxyHeaders) == "" {
			return standardProxyHeaders(indent)
		}
		var out []string
		for _, line := range strings.Split(model.StripProxyHeaders(m.ProxyHeaders), "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			if !proxyDirective.MatchString(t) {
				continue // not a header directive: leave it out entirely
			}
			out = append(out, indent+t)
		}
		if len(out) == 0 {
			return standardProxyHeaders(indent)
		}
		return out
	}
	return standardProxyHeaders(indent)
}

// renderWhitelist renders allow lines and a closing deny all. It emits no
// deny all when no address survives sanitizing, which would lock the
// administrator out.
func renderWhitelist(ips []string, indent string) []string {
	if len(ips) == 0 {
		return nil
	}
	var out []string
	for _, ip := range ips {
		if clean := sanitize(ip); clean != "" {
			out = append(out, indent+"allow "+clean+";")
		}
	}
	if len(out) > 0 {
		out = append(out, indent+"deny all;")
	}
	return out
}

// renderProxyPass returns the proxy_pass line for a mapping.
func renderProxyPass(m model.Mapping, path, indent string) string {
	if strings.TrimSpace(m.ProxyPassURL) != "" {
		return indent + "proxy_pass " + sanitize(m.ProxyPassURL) + ";"
	}
	// A trailing slash on the root location keeps path normalization right
	// for backends such as GitLab.
	slash := ""
	if path == "/" {
		slash = "/"
	}
	return fmt.Sprintf("%sproxy_pass http://%s:%d%s;", indent, sanitize(m.UpstreamHost), m.UpstreamPort, slash)
}

// mapHeader starts every mapping's block.
func mapHeader(name string) []string {
	return []string{"  # mapping: " + sanitize(name), "  server {"}
}

// renderTCP renders a stream server forwarding a TCP port.
func renderTCP(m model.Mapping, whitelist []string, dropped *[]Dropped) []string {
	listen := safePort(m.ListenPort)
	if listen == 0 {
		return nil
	}
	out := mapHeader(m.Name)
	out = append(out,
		fmt.Sprintf("    listen %d;", listen))
	out = append(out, renderWhitelist(whitelist, "    ")...)
	out = append(out, fmt.Sprintf("    proxy_pass %s:%d;", sanitize(m.UpstreamHost), m.UpstreamPort))
	out = append(out, renderExtra(m.Name, m.ExtraDirectives, "    ", dropped)...)
	out = append(out, "  }")
	return out
}

// renderUDP renders a stream server forwarding a UDP port.
func renderUDP(m model.Mapping, whitelist []string, dropped *[]Dropped) []string {
	listen := safePort(m.ListenPort)
	if listen == 0 {
		return nil
	}
	out := mapHeader(m.Name)
	out = append(out, fmt.Sprintf("    listen %d udp;", listen))
	out = append(out, renderWhitelist(whitelist, "    ")...)
	out = append(out, fmt.Sprintf("    proxy_pass %s:%d;", sanitize(m.UpstreamHost), m.UpstreamPort))
	out = append(out, renderExtra(m.Name, m.ExtraDirectives, "    ", dropped)...)
	out = append(out, "  }")
	return out
}

// renderHTTP renders a plain HTTP reverse proxy.
func renderHTTP(m model.Mapping, whitelist []string, dropped *[]Dropped) []string {
	port := safePort(m.ListenPort)
	if port == 0 {
		port = 80
	}
	path := sanitize(m.ListenPath)
	if path == "" {
		path = "/"
	}
	out := mapHeader(m.Name)
	out = append(out, fmt.Sprintf("    listen %d;", port))
	if names := sanitize(m.ServerNames); names != "" {
		out = append(out, "    server_name "+names+";")
	}
	out = append(out, "    location "+path+" {")
	out = append(out, renderWhitelist(whitelist, "      ")...)
	out = append(out, renderProxyPass(m, path, "      "))
	out = append(out, renderProxyDirectives(m, "      ")...)
	out = append(out, renderExtra(m.Name, m.ExtraDirectives, "      ", dropped)...)
	out = append(out, "    }", "  }")
	return out
}

// renderHTTPS renders a TLS reverse proxy, with an optional HTTP redirect.
func renderHTTPS(m model.Mapping, whitelist []string, dropped *[]Dropped) []string {
	path := sanitize(m.ListenPath)
	if path == "" {
		path = "/"
	}
	names := sanitize(m.ServerNames)

	var out []string
	out = append(out, "  # mapping: "+sanitize(m.Name))

	// The redirect block takes the whitelist too: without it port 80 would
	// bypass the access control the TLS block enforces.
	if m.RedirectHTTP && names != "" {
		out = append(out, "  server {", "    listen 80;", "    server_name "+names+";")
		out = append(out, renderWhitelist(whitelist, "    ")...)
		out = append(out, "    return 301 https://$host$request_uri;", "  }", "")
	}

	// The TLS port is the mapping's own: 443 only when the user left it
	// empty, the same default the form and the engine apply.
	port := m.ListenPort
	if port == 0 {
		port = 443
	}
	out = append(out, "  server {", fmt.Sprintf("    listen %d ssl;", port))
	if names != "" {
		out = append(out, "    server_name "+names+";")
	}
	if m.TLSCertPath != "" {
		out = append(out, "    ssl_certificate "+sanitize(m.TLSCertPath)+";")
	}
	if m.TLSKeyPath != "" {
		out = append(out, "    ssl_certificate_key "+sanitize(m.TLSKeyPath)+";")
	}
	out = append(out, "    location "+path+" {")
	out = append(out, renderWhitelist(whitelist, "      ")...)
	out = append(out, renderProxyPass(m, path, "      "))
	out = append(out, renderProxyDirectives(m, "      ")...)
	out = append(out, renderExtra(m.Name, m.ExtraDirectives, "      ", dropped)...)
	out = append(out, "    }", "  }")
	return out
}

// Generate builds a complete nginx.conf for the enabled mappings.
//
// Every path in it is relative to nginx's prefix, which the engine passes
// with -p, so that neither backslashes nor non-ASCII characters in the
// install path reach nginx.
func Generate(mappings []model.Mapping, opts GenOptions) string {
	conf, _ := GenerateReport(mappings, opts)
	return conf
}

// GenerateReport builds the configuration and reports the extra
// directives it left out, so a caller that writes or applies the file can
// say which lines will not be there.
func GenerateReport(mappings []model.Mapping, opts GenOptions) (string, []Dropped) {
	var dropped []Dropped
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	var tcp, udp, http, https []model.Mapping
	for _, m := range mappings {
		if !m.Enabled {
			continue
		}
		switch m.Protocol {
		case model.TCP:
			tcp = append(tcp, m)
		case model.UDP:
			udp = append(udp, m)
		case model.HTTP:
			http = append(http, m)
		case model.HTTPS:
			https = append(https, m)
		}
	}
	hasStream := len(tcp) > 0 || len(udp) > 0
	hasHTTP := len(http) > 0 || len(https) > 0

	var lines []string
	lines = append(lines,
		"# 由 JumpBoard 自动生成，请勿手动编辑",
		"# 生成时间: "+now.UTC().Format("2006-01-02T15:04:05.000Z"),
		"worker_processes 1;",
		"error_log logs/error.log warn;",
		"pid temp/nginx.pid;",
		"",
		"events {",
		"  worker_connections 1024;",
		"}",
		"",
	)

	if hasHTTP {
		lines = append(lines,
			"http {",
			"  map $http_upgrade $connection_upgrade {",
			"    default upgrade;",
			`    ""      close;`,
			"  }",
			"  proxy_http_version 1.1;",
			"  client_max_body_size 0;",
			"  proxy_read_timeout 300s;",
			"  proxy_buffering off;",
			"  access_log logs/access.log;",
			"  client_body_temp_path temp/client_body;",
			"  proxy_temp_path temp/proxy;",
			"  include mime.types;",
		)
		if len(http) > 0 {
			lines = append(lines, "  # ---------- HTTP server 块 ----------")
			for _, m := range http {
				lines = append(lines, renderHTTP(m, opts.WhitelistIPs, &dropped)...)
			}
		}
		if len(https) > 0 {
			lines = append(lines, "  # ---------- HTTPS server 块 ----------")
			for _, m := range https {
				lines = append(lines, renderHTTPS(m, opts.WhitelistIPs, &dropped)...)
			}
		}
		lines = append(lines, "}", "")
	}

	if hasStream {
		lines = append(lines,
			"stream {",
			`  log_format stream '$remote_addr [$time_local] $protocol $status $bytes_sent';`,
			"  access_log logs/stream_access.log stream;",
		)
		for _, m := range tcp {
			lines = append(lines, renderTCP(m, opts.WhitelistIPs, &dropped)...)
		}
		for _, m := range udp {
			lines = append(lines, renderUDP(m, opts.WhitelistIPs, &dropped)...)
		}
		lines = append(lines, "}", "")
	}

	return strings.Join(lines, "\n"), dropped
}

// HumanizeListen renders a mapping's public side for the UI: ":9000" for
// stream mappings, "git.example.com:80" for HTTP ones.
//
// The port shown is the port the configuration and the engine use: the
// rule's own, and only the protocol's default when the user left it empty.
// Showing 443 for a rule listening on 8443 would put the wrong address on
// the clipboard.
func HumanizeListen(m model.Mapping) string {
	port := m.ListenPort
	if port == 0 {
		if m.Protocol == model.HTTPS {
			port = 443
		} else if m.Protocol == model.HTTP {
			port = 80
		}
	}
	if m.ServerNames != "" {
		return m.ServerNames + ":" + strconv.Itoa(port)
	}
	return ":" + strconv.Itoa(port)
}
