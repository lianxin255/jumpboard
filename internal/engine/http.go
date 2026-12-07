package engine

import (
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lianxin255/jumpboard/internal/model"
)

// HTTP and TLS reverse proxies: one server per listening port, routing by
// host and by path prefix, the way the generated configuration did.

// httpForwarder is a listening HTTP or HTTPS server.
type httpForwarder struct {
	srv   *http.Server
	ln    net.Listener
	port  int
	proto model.Protocol
	idle  time.Duration
	// config is what the server was started to serve. An apply that would
	// produce the same config on this port keeps the server instead of
	// closing and rebinding it, so an edit elsewhere in the table does not
	// drop the connections this port is carrying.
	config webConfig
	// routesMu guards routes, which stats reads while the server's own
	// goroutines may be done with it.
	routesMu sync.Mutex
	routes   []route
	conns    atomic.Int64
	active   atomic.Int32
	closing  atomic.Bool
	started  time.Time
}

// webConfig is what a port's server serves and how. Two applies that
// produce the same value on the same port answer every request the same
// way, which is what makes keeping the running server safe.
type webConfig struct {
	proto     model.Protocol
	idle      time.Duration
	dial      time.Duration
	whitelist string
	// access is the log the server writes to; a different one would
	// otherwise be silently ignored by a server that kept running.
	access *accessLog
	routes []webRouteKey
}

// webRouteKey is one route's share of the configuration: the fields that
// decide where a request goes and how it is answered.
type webRouteKey struct {
	id        string
	name      string
	names     string
	path      string
	upstream  string
	certStamp string
	keyStamp  string
	redirect  bool
	extra     string
	mode      model.ProxyMode
	headers   string
	passURL   string
}

// certStamp fingerprints a certificate file by what a rotation changes
// without touching the rule: its size and modification time. A port whose
// files are the same keeps its server; one whose files changed is rebuilt,
// so a rotated certificate takes effect on the next apply.
func certStamp(path string) string {
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return "unreadable:" + path
	}
	return fmt.Sprintf("%d/%d", info.Size(), info.ModTime().UnixNano())
}

// webConfigFor is the configuration startHTTPForwarder would serve with
// these inputs. It leaves out what only the table and the health checker
// write — status, timestamps, order, group — so that those alone never cost
// a port its connections.
func webConfigFor(proto model.Protocol, routes []route, spec Spec, access *accessLog) webConfig {
	cfg := webConfig{
		proto:     proto,
		idle:      spec.IdleTimeout,
		dial:      spec.DialTimeout,
		whitelist: strings.Join(spec.WhitelistIPs, "\x00"),
		access:    access,
		routes:    make([]webRouteKey, 0, len(routes)),
	}
	for _, r := range routes {
		m := r.mapping
		cfg.routes = append(cfg.routes, webRouteKey{
			id: m.ID, name: m.Name,
			names: m.ServerNames, path: r.path,
			upstream:  net.JoinHostPort(m.UpstreamHost, fmt.Sprint(m.UpstreamPort)),
			certStamp: certStamp(m.TLSCertPath), keyStamp: certStamp(m.TLSKeyPath),
			redirect: m.RedirectHTTP, extra: m.ExtraDirectives,
			mode: m.ProxyMode, headers: m.ProxyHeaders, passURL: m.ProxyPassURL,
		})
	}
	return cfg
}

// same reports whether two configurations serve a port identically.
func (c webConfig) same(o webConfig) bool {
	return c.proto == o.proto && c.idle == o.idle && c.dial == o.dial &&
		c.whitelist == o.whitelist && c.access == o.access && slices.Equal(c.routes, o.routes)
}

func (f *httpForwarder) key() ruleKey {
	return ruleKey{proto: f.proto, listen: listenAddr(f.port)}
}

// stats reports the port's connection counts and one mapping's own: the
// requests it served, the ones in flight, the bytes it moved, when its
// latest request ended and its latest refusal. A port serves several rules,
// so each rule's counters are its own; a rule whose route could not be built
// moved none.
func (f *httpForwarder) stats(mappingID string) ruleStats {
	st := ruleStats{connections: f.conns.Load(), active: int(f.active.Load())}
	f.routesMu.Lock()
	defer f.routesMu.Unlock()
	for i := range f.routes {
		r := &f.routes[i]
		if r.mapping.ID != mappingID {
			continue
		}
		st.bytesIn = r.traffic.in.Load()
		st.bytesOut = r.traffic.out.Load()
		st.connections = r.traffic.conns.Load()
		st.active = int(r.traffic.active.Load())
		st.lastCloseAt = time.Unix(0, r.traffic.lastClose.Load())
		st.lastErrAt = time.Unix(0, r.traffic.lastErrAt.Load())
		st.lastErr = ptrValue(r.traffic.lastErr.Load())
		break
	}
	return st
}

func (f *httpForwarder) Close() error {
	if f.closing.Swap(true) {
		return nil
	}
	// Shutdown waits for in-flight requests, which a reload should not
	// block on: the timeout bounds it.
	err := f.srv.Close()
	// The transports' idle connections would otherwise hold sockets to the
	// upstreams open for their idle timeout, past the rule that used them.
	f.routesMu.Lock()
	for _, r := range f.routes {
		if r.transport != nil {
			r.transport.CloseIdleConnections()
		}
	}
	f.routes = nil
	f.routesMu.Unlock()
	return err
}

// route is one mapping's place in a port's routing table.
type route struct {
	mapping     model.Mapping
	upstream    *url.URL
	proxy       *httputil.ReverseProxy
	serverNames []string
	path        string
	// traffic counts the body bytes this rule moved, shared by pointer so
	// the route value can be handed around freely.
	traffic *ruleTraffic
	// transport is the proxy's own, so a forwarder being replaced can
	// close its idle connections: without that, sockets to the upstream
	// linger for the transport's idle timeout after the rule is gone.
	transport *http.Transport
}

// ruleTraffic is a rule's counters. They live as long as the port's server:
// a rebuild starts them at zero, and an apply that keeps the server keeps
// them counting — the same lifetime the forwarder's connection counters
// have.
type ruleTraffic struct {
	// in counts request bodies: what clients sent through the rule.
	in atomic.Int64
	// out counts response bodies: what the rule sent back to them.
	out atomic.Int64
	// conns and active count the requests the rule served and the ones in
	// flight now: a port serves several rules, so each one counts its own.
	conns  atomic.Int64
	active atomic.Int32
	// lastClose, lastErrAt and lastErr say when the rule's latest request
	// was answered and, when the upstream refused it, why — unix
	// nanoseconds, zero until the first one.
	lastClose atomic.Int64
	lastErrAt atomic.Int64
	lastErr   atomic.Pointer[string]
	// poke wakes whoever watches the rule's counters, nil when nobody
	// does. It is called from the request path and never blocks.
	poke func()
}

// recordErr folds a refusal of the upstream into the rule's history: what
// went wrong and when. The last error is all the UI keeps.
func (r *ruleTraffic) recordErr(msg string) {
	r.lastErr.Store(&msg)
	r.lastErrAt.Store(time.Now().UnixNano())
	r.wake()
}

func (r *ruleTraffic) wake() {
	if r.poke != nil {
		r.poke()
	}
}

// countingTransport counts a rule's traffic where it flows: each read of a
// request body counts in, each read of the response body counts out. It
// wraps the proxy's transport, so every request of the rule passes through,
// from concurrent connections too — the counters are atomic.
type countingTransport struct {
	next    http.RoundTripper
	traffic *ruleTraffic
}

func (t *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		// The proxy closes the body it knows about, which is the one under
		// this wrapper, so the wrapper itself needs no closer of its own.
		req.Body = &countingBody{body: req.Body, counter: &t.traffic.in}
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &countingBody{body: resp.Body, counter: &t.traffic.out}
	return resp, nil
}

// countingBody adds what it reads to a rule's counter.
type countingBody struct {
	body    io.ReadCloser
	counter *atomic.Int64
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.counter.Add(int64(n))
	}
	return n, err
}

func (b *countingBody) Close() error { return b.body.Close() }

// ptrValue returns the value behind a *string, empty when nil.
func ptrValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// newHTTPForwarder starts a server for one port.
func newHTTPForwarder(port int, proto model.Protocol, routes []route, spec Spec, access *accessLog) (*httpForwarder, error) {
	return startHTTPForwarder(port, proto, routes, spec, access, nil)
}

// prepareTLS loads the certificates a port's rules need, so that a rule
// with an unreadable certificate fails before any listener is touched: the
// running site keeps serving while the user fixes the path.
func prepareTLS(proto model.Protocol, routes []route) (*tls.Config, error) {
	if proto != model.HTTPS {
		return nil, nil
	}
	return tlsConfigFor(routes)
}

// startHTTPForwarder binds the port and serves it, with cfg when the port
// is TLS (nil loads the certificates itself).
func startHTTPForwarder(port int, proto model.Protocol, routes []route, spec Spec, access *accessLog, cfg *tls.Config) (*httpForwarder, error) {
	addr := listenAddr(port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}

	if proto == model.HTTPS {
		if cfg == nil {
			tlsConfig, err := tlsConfigFor(routes)
			if err != nil {
				ln.Close()
				return nil, err
			}
			cfg = tlsConfig
		}
		ln = tls.NewListener(ln, cfg)
	}

	f := &httpForwarder{port: port, proto: proto, idle: spec.IdleTimeout, ln: ln, started: time.Now(), routes: routes,
		config: webConfigFor(proto, routes, spec, access)}
	if f.idle == 0 {
		f.idle = 5 * time.Minute
	}

	handler := &router{routes: routes, whitelist: parseWhitelist(spec.WhitelistIPs), log: access, host: f}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       f.idle,
		// No write timeout: a proxied download or a streamed response has
		// no bounded length, and the idle timeout covers a dead peer.
		ConnState: func(c net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				f.conns.Add(1)
				f.active.Add(1)
			case http.StateClosed, http.StateHijacked:
				f.active.Add(-1)
			}
		},
		// A GUI has no stderr to read, and the probe dials a health
		// checker and a port scanner make are noise here; the access log
		// is the record that matters.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	f.srv = srv
	go func() {
		_ = srv.Serve(ln)
	}()
	return f, nil
}

// tlsConfigFor builds a configuration that picks the certificate by the
// server name the client asked for.
func tlsConfigFor(routes []route) (*tls.Config, error) {
	certs := map[string]*tls.Certificate{}
	var first *tls.Certificate
	for _, r := range routes {
		m := r.mapping
		if m.TLSCertPath == "" || m.TLSKeyPath == "" {
			continue
		}
		cert, err := tls.LoadX509KeyPair(m.TLSCertPath, m.TLSKeyPath)
		if err != nil {
			return nil, fmt.Errorf("读取证书 %s: %w", m.TLSCertPath, err)
		}
		c := cert
		names := splitNames(m.ServerNames)
		if len(names) == 0 {
			// A rule with no server name takes every name on the port: it
			// is the default certificate.
			if first == nil {
				first = &c
			}
			continue
		}
		for _, n := range names {
			if _, taken := certs[n]; !taken {
				certs[n] = &c
			}
		}
		// The first certificate also answers names nothing matched, as
		// nginx's default server does.
		if first == nil {
			first = &c
		}
	}
	if first == nil && len(certs) == 0 {
		return nil, fmt.Errorf("HTTPS 端口需要至少一个可用的证书")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := hostName(hello.ServerName)
			if c, ok := certs[name]; ok {
				return c, nil
			}
			// A wildcard in the configuration is matched the way a client
			// expects: the longest suffix wins.
			best, rest := "", name
			for configured := range certs {
				if strings.HasPrefix(configured, "*.") && strings.HasSuffix(name, configured[1:]) {
					if len(configured) > len(best) {
						best, rest = configured, configured
					}
				}
			}
			if best != "" {
				return certs[rest], nil
			}
			if first != nil {
				return first, nil
			}
			return nil, fmt.Errorf("没有匹配 %q 的证书", name)
		},
	}, nil
}

// hostName normalizes a name for comparison: lower case, and without the
// trailing dots of an absolute name. "a.com." and "a.com.." are the same
// name to a client, so they have to be the same name here.
func hostName(s string) string {
	return strings.TrimRight(strings.ToLower(s), ".")
}

// splitNames turns a server_name value into its names.
func splitNames(s string) []string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = hostName(f)
		// A field that was nothing but dots names no host.
		if f != "" && f != "_" {
			out = append(out, f)
		}
	}
	return out
}

// router picks the route for a request and proxies it.
type router struct {
	routes    []route
	whitelist []*net.IPNet
	log       *accessLog
	host      *httpForwarder
}

func (rt *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !allowed(rt.whitelist, r.RemoteAddr) {
		http.Error(w, "403 forbidden", http.StatusForbidden)
		rt.log.write(rt.host.port, r, 403, 0)
		return
	}

	host := hostName(stripPort(r.Host))
	best := -1
	for i := range rt.routes {
		rte := &rt.routes[i]
		if !hostMatches(rte.serverNames, host) {
			continue
		}
		if !pathMatches(rte.path, r.URL.Path) {
			continue
		}
		// The longest path wins, as nginx's prefix locations do.
		if best < 0 || len(rte.path) > len(rt.routes[best].path) {
			best = i
		}
	}
	if best < 0 {
		// A host no rule names falls to the port's default server: the
		// first rule with no server_name, or the first rule at all, as
		// nginx's default server does.
		for i := range rt.routes {
			if len(rt.routes[i].serverNames) == 0 && pathMatches(rt.routes[i].path, r.URL.Path) {
				best = i
				break
			}
		}
	}
	if best < 0 {
		for i := range rt.routes {
			if pathMatches(rt.routes[i].path, r.URL.Path) {
				best = i
				break
			}
		}
	}
	if best < 0 {
		http.NotFound(w, r)
		rt.log.write(rt.host.port, r, 404, 0)
		return
	}

	rte := &rt.routes[best]
	rec := &statusRecorder{ResponseWriter: w, status: 200}
	// A port serves several rules, so a rule counts its own requests: what
	// it served and what it is serving now. A hijacked connection counts
	// out when the proxy hands it over, whatever it then becomes.
	rte.traffic.conns.Add(1)
	rte.traffic.active.Add(1)
	rte.traffic.wake()
	defer func() {
		rte.traffic.active.Add(-1)
		rte.traffic.lastClose.Store(time.Now().UnixNano())
		rte.traffic.wake()
	}()
	rte.proxy.ServeHTTP(rec, r)
	rt.log.write(rt.host.port, r, rec.status, rec.bytes)
}

// hostMatches reports whether a route takes this host.
func hostMatches(names []string, host string) bool {
	if len(names) == 0 {
		return true // the default server of the port
	}
	for _, n := range names {
		if n == host {
			return true
		}
		if strings.HasPrefix(n, "*.") && strings.HasSuffix(host, n[1:]) {
			return true
		}
	}
	return false
}

// pathMatches reports whether a request path falls under a location.
func pathMatches(prefix, path string) bool {
	if prefix == "" || prefix == "/" {
		return true
	}
	// A prefix location matches whole segments: /api takes /api and
	// /api/x, not /apix.
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	return len(path) == len(prefix) || prefix[len(prefix)-1] == '/' || path[len(prefix)] == '/'
}

// stripPort removes the port from a Host header.
func stripPort(host string) string {
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.Contains(host[i:], "]") {
		return host[:i]
	}
	return host
}

// statusRecorder remembers what a handler answered, for the log.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

// Hijack lets a WebSocket or other Upgrade take the connection over.
func (s *statusRecorder) Hijack() (net.Conn, *bufio_ReadWriter, error) {
	h, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("the response writer cannot be hijacked")
	}
	return h.Hijack()
}

// Flush passes a flush through, so that a streamed response arrives.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// newProxy builds the reverse proxy of a mapping, counting what it moves
// into traffic.
func newProxy(m model.Mapping, spec Spec, traffic *ruleTraffic) (*httputil.ReverseProxy, *url.URL, *http.Transport, error) {
	target := m.ProxyPassURL
	if target == "" {
		scheme := "http"
		if m.Protocol == model.HTTPS {
			// The upstream is usually plain HTTP behind a TLS front;
			// an explicit proxy_pass URL picks https.
			scheme = "http"
		}
		target = fmt.Sprintf("%s://%s:%d", scheme, m.UpstreamHost, m.UpstreamPort)
		if m.ListenPath == "/" || m.ListenPath == "" {
			target += "/"
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("proxy_pass %q: %w", target, err)
	}

	transport := &http.Transport{
		Proxy:                 nil, // an internal upstream, never a proxy's
		DialContext:           (&net.Dialer{Timeout: dialTimeout(spec), KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		// A private upstream usually has a self-signed certificate, and
		// verifying it here would reject every internal HTTPS service.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		// Stream the response: nginx's proxy_buffering off, which is what
		// git push, server-sent events and large downloads need.
		DisableCompression: false,
	}

	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			// The client's Host is what nginx's $host means, so it is read
			// before the request is retargeted at the upstream.
			clientHost := req.Host
			// proxy_pass without a path sends the request path unchanged,
			// which is what nginx does when the URL has no URI part.
			// A path in proxy_pass replaces the location prefix, as nginx's
			// trailing-slash rule does.
			req.URL.Scheme = u.Scheme
			req.URL.Host = u.Host
			if u.Path != "" && u.Path != "/" {
				req.URL.Path = singleJoin(u.Path, req.URL.Path)
			}
			req.Host = req.URL.Host
			applyHeaders(req, m, clientHost)
		},
		Transport:     &countingTransport{next: transport, traffic: traffic},
		FlushInterval: -1, // write through, as proxy_buffering off
		ErrorLog:      nil,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// The refusal is the rule's news: it becomes the row's last
			// error, kept until the upstream answers again.
			traffic.recordErr(err.Error())
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("502 bad gateway: " + err.Error()))
		},
	}
	return proxy, u, transport, nil
}

// applyHeaders sets the headers a mapping asks for.
//
// clientHost is the Host the client sent, which is what nginx's $host
// expands to: by this point the request itself carries the upstream's.
//
// Go 客户端从 req.Host 序列化线上 Host（HTTP/2 为 :authority），
// 不使用 req.Header 中的 Host；标准模式和自定义 Host 必须设置 req.Host。
func applyHeaders(req *http.Request, m model.Mapping, clientHost string) {
	switch m.ProxyMode {
	case model.ProxyMinimal:
		// Nothing added: the upstream sees what the client sent, with the
		// Host rewritten to the upstream above. The reverse proxy appends
		// X-Forwarded-For on its own, and the minimal mode is what a
		// backend that rejects extra headers (GitLab signing a webhook)
		// asks for, so that one is removed too.
		req.Header["X-Forwarded-For"] = nil
	case model.ProxyCustom:
		// The custom lines are nginx directives; the ones that map onto a
		// request header are honored, the rest is reported when applied.
		// Host 是 Request 的专用字段，不能仅写入普通头部字典。
		for name, value := range customHeaders(m.ProxyHeaders, req, clientHost) {
			if strings.EqualFold(name, "Host") {
				// 未支持的变量保留原上游 Host，不能把 nginx 表达式发到线上。
				if !strings.Contains(value, "$") {
					req.Host = value
				}
				continue
			}
			req.Header.Set(name, value)
		}
	default:
		req.Host = clientHost
		req.Header.Set("X-Real-IP", clientIP(req.RemoteAddr))
		req.Header.Set("X-Forwarded-For", appendForwarded(req))
		proto := "http"
		if req.TLS != nil {
			proto = "https"
		}
		req.Header.Set("X-Forwarded-Proto", proto)
		// WebSocket and other upgrades pass through as they are: the
		// client's Upgrade and Connection headers are left alone.
	}
}

// 按完整变量名匹配，避免将 $host_suffix 错当成 $host 加后缀。
var proxyHeaderVariable = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*`)

// customHeaders reads the proxy_set_header lines of a custom mode.
func customHeaders(raw string, req *http.Request, clientHost string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "proxy_set_header ") {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(line, "proxy_set_header "), ";")
		fields := strings.SplitN(strings.TrimSpace(rest), " ", 2)
		if len(fields) != 2 {
			continue
		}
		name, value := fields[0], strings.TrimSpace(fields[1])
		value = strings.Trim(value, `"`)
		value = proxyHeaderVariable.ReplaceAllStringFunc(value, func(variable string) string {
			switch variable {
			case "$host", "$http_host":
				return clientHost
			case "$proxy_host":
				return req.URL.Host
			case "$remote_addr":
				return clientIP(req.RemoteAddr)
			case "$http_upgrade":
				return req.Header.Get("Upgrade")
			case "$connection_upgrade":
				return connectionUpgrade(req)
			default:
				return variable
			}
		})
		out[name] = value
	}
	return out
}

// connectionUpgrade is what nginx's map produces: "upgrade" for a request
// that upgrades, "close" otherwise.
func connectionUpgrade(req *http.Request) string {
	if req.Header.Get("Upgrade") != "" {
		return "upgrade"
	}
	return "close"
}

// appendForwarded extends X-Forwarded-For.
func appendForwarded(req *http.Request) string {
	prior := req.Header.Get("X-Forwarded-For")
	ip := clientIP(req.RemoteAddr)
	if prior == "" {
		return ip
	}
	return prior + ", " + ip
}

// clientIP returns the address of a RemoteAddr.
func clientIP(remote string) string {
	if host, _, err := net.SplitHostPort(remote); err == nil {
		return host
	}
	return remote
}

// singleJoin joins a base path and a request path with one slash.
func singleJoin(base, path string) string {
	switch {
	case base == "":
		return path
	case path == "":
		return base
	case strings.HasSuffix(base, "/") && strings.HasPrefix(path, "/"):
		return base + path[1:]
	case !strings.HasSuffix(base, "/") && !strings.HasPrefix(path, "/"):
		return base + "/" + path
	}
	return base + path
}

// dialTimeout is the connection timeout an upstream gets.
func dialTimeout(spec Spec) time.Duration {
	if spec.DialTimeout > 0 {
		return spec.DialTimeout
	}
	return 10 * time.Second
}

// accessLog writes one line per request, in a shape close to nginx's.
type accessLog struct {
	mu   sync.Mutex
	file *os.File
	path string
}

func openAccessLog(path string) (*accessLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &accessLog{file: f, path: path}, nil
}

// writeStream logs a forwarded connection, in the shape nginx's stream log
// has: the client, when it came in, and how long it lasted.
func (l *accessLog) writeStream(client, upstream string, d time.Duration) {
	if l == nil {
		return
	}
	line := fmt.Sprintf("%s [%s] -> %s %s\n", client,
		time.Now().Format("02/Jan/2006:15:04:05 -0700"), upstream, d.Round(time.Millisecond))
	l.writeLine(line)
}

func (l *accessLog) write(port int, r *http.Request, status int, bytes int64) {
	if l == nil {
		return
	}
	line := fmt.Sprintf("%s - [%s] \"%s %s %s\" %d %d \"%s\"\n",
		clientIP(r.RemoteAddr), time.Now().Format("02/Jan/2006:15:04:05 -0700"),
		r.Method, r.URL.RequestURI(), r.Proto, status, bytes, r.Referer())
	l.writeLine(line)
}

// writeLine appends one line, if the log is still open.
//
// Whether the file exists is decided under the lock: Stop closes it, and
// a connection's logging goroutine has no way to know that happened, so
// checking the pointer before taking the lock was a data race (and let a
// write reach a closed descriptor).
func (l *accessLog) writeLine(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	_, _ = l.file.WriteString(line)
}

func (l *accessLog) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.file.Close()
	l.file = nil
	return err
}
