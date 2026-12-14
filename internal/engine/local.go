package engine

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lianxin255/jumpboard/internal/model"
)

// Local is the engine that runs the rules itself, in this process.
type Local struct {
	mu           sync.Mutex
	running      map[ruleKey]forwarder
	rules        []ruleEntry
	ruleProblems map[string]string
	spec         Spec
	access       *accessLog
	status       Status
	started      time.Time
	// lastWarning holds the directives that could not be honored.
	lastWarning []string
	// events is poked whenever a rule's counters moved — a connection
	// opened or ended, an upstream refused — so that whoever watches the
	// rules can reread them at once. One buffered slot and non-blocking
	// sends: a burst coalesces into a single wake, and a serving goroutine
	// never waits on whoever is reading.
	events chan struct{}
}

// NewLocal returns an engine with no rules running.
func NewLocal() *Local {
	return &Local{
		running: map[ruleKey]forwarder{},
		status:  Stopped,
		events:  make(chan struct{}, 1),
	}
}

// Events is poked when a rule's counters moved. Reading it must never be
// required for the engine's own progress: the pokes are non-blocking, so a
// watcher that has gone away leaves them dropped, not piled up.
func (l *Local) Events() <-chan struct{} { return l.events }

// poke asks for a reread of the rules. It runs from the serving goroutines
// and returns at once: filling the single slot is all it does, and a slot
// already full says the same thing.
func (l *Local) poke() {
	select {
	case l.events <- struct{}{}:
	default:
	}
}

// Mode names the engine.
func (l *Local) Mode() string { return "内置引擎（Go）" }

// Status reports whether any rule is running.
func (l *Local) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status
}

// ruleEntry pairs a rule's row with the listener that serves it.
type ruleEntry struct {
	status RuleStatus
	key    ruleKey
}

// Rules reports what each rule is doing.
func (l *Local) Rules() []RuleStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]RuleStatus, 0, len(l.rules))
	for _, entry := range l.rules {
		row := entry.status
		if row.Err != "" {
			out = append(out, row)
			continue
		}
		// An HTTP rule is served by its port's server, which the key
		// names; a stream rule by its own listener.
		f, ok := l.running[entry.key]
		if !ok && (entry.key.proto == model.HTTP || entry.key.proto == model.HTTPS) {
			key, found := l.webKey(entry.key.listen)
			if found {
				f, ok = l.running[key]
			}
		}
		if ok {
			st := f.stats(entry.status.MappingID)
			row.Connections, row.Active = st.connections, st.active
			row.BytesIn, row.BytesOut = st.bytesIn, st.bytesOut
			row.LastCloseAt, row.LastErrAt, row.LastErr = st.lastCloseAt, st.lastErrAt, st.lastErr
			row.Listening = true
		}
		out = append(out, row)
	}
	return out
}

// Stop closes every listener.
func (l *Local) Stop() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.updateRuleStates()
	for key, f := range l.running {
		_ = f.Close()
		delete(l.running, key)
	}
	l.access.Close()
	l.access = nil
	l.status = Stopped
	for i := range l.rules {
		l.rules[i].status.Listening = false
		l.rules[i].status.Active = 0
	}
	return nil
}

// Apply replaces the rules with spec.
//
// It runs in two phases. The first opens every listener the spec needs that
// no running forwarder holds, so a port that cannot be bound fails the apply
// while the previous rules keep running. The second, which cannot fail, then
// switches the rules that are kept: a stream listener that stays on its port
// is retargeted and given the current whitelist in place, and an HTTP port
// that is already serving keeps its server when what it serves is unchanged,
// and is closed and rebound otherwise. Only after that are the listeners no
// longer wanted closed.
//
// Rules whose listen address and upstream are unchanged are left alone,
// which keeps an apply from dropping live connections — the app applies
// after every edit.
func (l *Local) Apply(spec Spec) (Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.updateRuleStates()

	var res Result
	warnings := unsupportedDirectives(spec.Mappings)
	res.Warnings = warnings
	// The access log of a previous apply stays open: it is one file the
	// rules append to, and reopening it per apply would lose lines.
	if err := l.openAccess(spec.LogDir); err != nil {
		res.Warnings = append(res.Warnings, "无法写访问日志: "+err.Error())
	}

	// Group the HTTP and HTTPS mappings by port: one server per port
	// routes among them.
	byPort := map[int][]route{}
	broken := map[string]string{}
	for _, m := range spec.Mappings {
		if m.Protocol.IsStream() {
			continue
		}
		r, err := buildRoute(m, spec, l.poke)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("「%s」%v", m.Name, err))
			broken[m.ID] = err.Error()
			continue
		}
		byPort[m.ListenPort] = append(byPort[m.ListenPort], r)
	}

	retargeted := map[ruleKey]bool{}
	next := map[ruleKey]forwarder{}
	var opened []forwarder
	whitelist := parseWhitelist(spec.WhitelistIPs)

	// Phase one: the stream rules that need a listener of their own.
	fresh := map[ruleKey]bool{}
	for _, m := range spec.Mappings {
		if !m.Protocol.IsStream() {
			continue
		}
		key := ruleKey{proto: m.Protocol, listen: listenAddr(m.ListenPort),
			upstream: net.JoinHostPort(m.UpstreamHost, strconv.Itoa(m.UpstreamPort))}
		if _, ok := l.running[key]; ok {
			continue
		}
		// The same port with a different upstream is a retarget, not a new
		// rule: the old listener still holds the port, so opening another
		// would fail with "address already in use" — and changing a
		// backend is the most common edit there is. It is switched in
		// phase two, once nothing can fail any more.
		if _, _, ok := l.streamOn(key.listen, m.Protocol); ok {
			continue
		}
		// A new listener asks the same question the preflight asks: the
		// bind below succeeds beside a holder on the IPv4 wildcard or the
		// loopback wherever the platform lets them stand together, and the
		// rule would report listening while the traffic goes to the other
		// program. Refusing here keeps Check and Apply one judgement.
		if m.Protocol == model.UDP {
			if err := probeUDPPort(m.ListenPort); err != nil {
				closeAll(opened)
				return res, probeErr(m.ListenPort, m.Protocol, err)
			}
		} else {
			if err := probeTCPPort(m.ListenPort); err != nil {
				closeAll(opened)
				return res, probeErr(m.ListenPort, m.Protocol, err)
			}
		}
		idle := idleFor(m, spec)
		// The watcher callback is handed to the constructor, so the serving
		// goroutine it starts already has one: a rule whose first connection
		// ends before any reapply would otherwise never wake the table.
		var (
			f   forwarder
			err error
		)
		if m.Protocol == model.UDP {
			f, err = newUDPForwarder(key.listen, key.upstream, idle, whitelist, l.poke)
		} else {
			f, err = newTCPForwarder(key.listen, key.upstream, idle, l.access, whitelist, l.poke)
		}
		if err != nil {
			closeAll(opened)
			return res, &ErrBind{Port: m.ListenPort, Proto: strings.ToUpper(string(m.Protocol)), Err: err}
		}
		next[key] = f
		fresh[key] = true
		opened = append(opened, f)
		res.Started = append(res.Started, key.listen)
	}

	// Phase one: the HTTP and HTTPS ports nothing is serving yet.
	type webPlan struct {
		port    int
		proto   model.Protocol
		routes  []route
		cfg     *tls.Config
		key     ruleKey
		heldKey ruleKey
	}
	var held []webPlan
	for port, routes := range byPort {
		proto := routes[0].mapping.Protocol
		// A port serves one protocol. Grouping by port alone would serve an
		// HTTPS rule as plain HTTP whenever an HTTP rule shares the port:
		// the certificate would never load, and the rule would quietly run
		// with less protection than it says.
		for _, r := range routes[1:] {
			if r.mapping.Protocol != proto {
				res.Warnings = append(res.Warnings,
					fmt.Sprintf("「%s」没有生效：%s 端口 %d 已被 %s 规则占用",
						r.mapping.Name, r.mapping.Protocol.Label(), port, proto.Label()))
			}
		}
		key := ruleKey{proto: proto, listen: listenAddr(port)}
		// Load the certificates first: a rule whose certificate cannot be
		// read must not take the running site down.
		cfg, err := prepareTLS(proto, routes)
		if err != nil {
			closeAll(opened)
			return res, &ErrBind{Port: port, Proto: strings.ToUpper(string(proto)), Err: err}
		}
		plan := webPlan{port: port, proto: proto, routes: routes, cfg: cfg, key: key}
		if heldKey, ok := l.webKey(key.listen); ok {
			plan.heldKey = heldKey
			held = append(held, plan)
			continue
		}
		// A port nothing serves yet asks the same question the preflight
		// asks, for the same reason as the stream rules above.
		if err := probeTCPPort(port); err != nil {
			closeAll(opened)
			return res, probeErr(port, proto, err)
		}
		f, err := startHTTPForwarder(port, proto, routes, spec, l.access, cfg)
		if err != nil {
			closeAll(opened)
			return res, &ErrBind{Port: port, Proto: strings.ToUpper(string(proto)), Err: err}
		}
		next[key] = f
		opened = append(opened, f)
		res.Started = append(res.Started, key.listen)
	}

	// Phase two: the HTTP and HTTPS ports already serving. A port whose
	// server would serve exactly what it serves now keeps it, so an edit
	// elsewhere in the table does not drop the connections this port is
	// carrying. Anything else has to go first: the old listener has to let
	// go before the new one can bind the same port. This is the one step
	// that can still fail after something was given up; it runs before any
	// stream rule is switched, so that costs one port's listener and not
	// the whole apply.
	for _, p := range held {
		wantCfg := webConfigFor(p.proto, p.routes, spec, l.access)
		old := l.running[p.heldKey]
		if f, ok := old.(*httpForwarder); ok && f.config.same(wantCfg) {
			next[p.heldKey] = f
			continue
		}
		_ = old.Close()
		delete(l.running, p.heldKey)
		f, err := startHTTPForwarder(p.port, p.proto, p.routes, spec, l.access, p.cfg)
		if err != nil {
			closeAll(opened)
			return res, &ErrBind{Port: p.port, Proto: strings.ToUpper(string(p.proto)), Err: err}
		}
		next[p.key] = f
		opened = append(opened, f)
		res.Started = append(res.Started, p.key.listen)
	}

	// Phase two: the stream rules that keep their listener. Both the exact
	// match and the retarget get the current whitelist here: a filter that
	// only reaches new listeners leaves a running rule answering addresses
	// the user just removed.
	rows := statuses(spec.Mappings, broken)
	for i := range rows {
		key := rows[i].key
		if !key.proto.IsStream() {
			continue
		}
		if fresh[key] {
			continue
		}
		if existing, ok := l.running[key]; ok {
			if r, ok := existing.(streamRetargeter); ok {
				r.setWhitelist(whitelist)
			}
			next[key] = existing
			res.Retargeted = append(res.Retargeted, key.listen)
			continue
		}
		if old, oldKey, ok := l.streamOn(key.listen, key.proto); ok {
			// The listener moves to the map under its new key; the entry
			// under the old one must survive the "close what is no longer
			// wanted" pass, because both keys name the same forwarder.
			// Use the key stored in the map for this listener: a
			// stream forwarder reports its bound address, which differs in
			// form from the ":port" these keys are built from.
			old.setUpstream(key.upstream)
			old.setWhitelist(whitelist)
			retargeted[oldKey] = true
			next[key] = old
			res.Retargeted = append(res.Retargeted, key.listen)
			continue
		}
	}

	// The HTTP→HTTPS redirects. One listener on port 80 serves every
	// mapping that asks for one, the way the generated configuration's
	// shared redirect block did.
	res.Warnings = append(res.Warnings, l.applyRedirects(spec, byPort, next)...)

	// Close what is no longer wanted.
	for key, f := range l.running {
		if _, kept := next[key]; kept || retargeted[key] {
			continue
		}
		_ = f.Close()
		delete(l.running, key)
		res.Stopped = append(res.Stopped, key.listen)
	}

	l.running = next
	l.spec = spec
	l.status = Running
	l.started = time.Now()
	l.lastWarning = warnings
	l.rules = rows

	sort.Strings(res.Started)
	sort.Strings(res.Stopped)
	res.OK = true
	return res, nil
}

// streamOn finds the running stream listener on an address, whatever its
// upstream: a rule pointed at a new backend keeps its port. It returns the
// key the forwarder sits under, so the caller can keep that entry alive.
func (l *Local) streamOn(addr string, proto model.Protocol) (streamRetargeter, ruleKey, bool) {
	for k, f := range l.running {
		if k.listen != addr || k.proto != proto {
			continue
		}
		if r, ok := f.(streamRetargeter); ok {
			return r, k, true
		}
	}
	return nil, ruleKey{}, false
}

// streamRetargeter is a stream forwarder whose upstream can be swapped
// without closing the listener.
type streamRetargeter interface {
	forwarder
	setUpstream(string)
	setWhitelist([]*net.IPNet)
}

// Web listeners use one protocol per port and have no upstream in their key.
func (l *Local) webKey(addr string) (ruleKey, bool) {
	key := ruleKey{listen: addr, proto: model.HTTP}
	if _, ok := l.running[key]; ok {
		return key, true
	}
	key.proto = model.HTTPS
	_, ok := l.running[key]
	return key, ok
}

// applyRedirects starts or keeps the port-80 listener that sends plain
// HTTP to the TLS port.
//
// The redirect is a convenience: a port it cannot bind — port 80 wants
// privileges, and an HTTP rule may already hold it — degrades to a warning
// instead of failing the apply, because the TLS rules it belongs to still
// work without it.
func (l *Local) applyRedirects(spec Spec, byPort map[int][]route,
	next map[ruleKey]forwarder) []string {

	if _, taken := byPort[80]; taken {
		return []string{"HTTP→HTTPS 跳转未生效：80 端口已由 HTTP 规则使用"}
	}
	wanted := false
	for _, m := range spec.Mappings {
		if m.Protocol == model.HTTPS && m.RedirectHTTP &&
			strings.TrimSpace(m.ServerNames) != "" && m.ListenPort != 80 {
			wanted = true
			break
		}
	}
	if !wanted {
		return nil
	}
	// The whitelist is part of the listener's identity: a redirect that
	// keeps answering after the list shrinks leaks the site to a client
	// the user just removed. The upstream slot of the key carries its
	// fingerprint, so changing the list rebuilds the listener.
	key := ruleKey{proto: redirectProto, listen: listenAddr(80),
		upstream: strings.Join(spec.WhitelistIPs, ",")}
	if existing, ok := l.running[key]; ok {
		next[key] = existing
		return nil
	}
	for k, old := range l.running {
		if k.proto == redirectProto && k.listen == listenAddr(80) {
			// Port 80 cannot be bound twice: the stale redirect goes first.
			_ = old.Close()
			delete(l.running, k)
		}
	}
	f, err := newRedirectForwarder(80, parseWhitelist(spec.WhitelistIPs), l.access)
	if err != nil {
		return []string{"HTTP→HTTPS 跳转未生效：无法监听 80 端口（需要管理员权限或端口被占用）"}
	}
	next[key] = f
	return nil
}

// statuses builds the per-rule rows the window shows. broken maps a
// mapping ID to why its route could not be built: such a rule is not
// listening, whatever its port's server does for the rules that did build.
func statuses(mappings []model.Mapping, broken map[string]string) []ruleEntry {
	out := make([]ruleEntry, 0, len(mappings))
	for _, m := range mappings {
		key := ruleKey{proto: m.Protocol, listen: listenAddr(m.ListenPort)}
		upstream := net.JoinHostPort(m.UpstreamHost, strconv.Itoa(m.UpstreamPort))
		row := RuleStatus{
			MappingID: m.ID,
			Name:      m.Name,
			Listen:    key.listen,
			Backend:   upstream,
		}
		if m.ListenPort == 0 {
			row.Listen = ""
			row.Err = "没有监听端口"
		}
		if msg, bad := broken[m.ID]; bad {
			// A rule whose route failed to build is not served by its
			// port's server, however well that server is doing for the
			// rules that did build.
			row.Err = msg
		}
		if m.Protocol.IsStream() {
			key.upstream = upstream
		}
		out = append(out, ruleEntry{status: row, key: key})
	}
	return out
}

// buildRoute prepares one HTTP mapping.
func buildRoute(m model.Mapping, spec Spec, poke func()) (route, error) {
	// The traffic counters are allocated here, so the route value can be
	// copied into the port's table while the counters stay shared. poke is
	// set once and read from the request path, which the server starts only
	// after every route is built.
	r := route{mapping: m, traffic: &ruleTraffic{poke: poke}}
	proxy, u, tr, err := newProxy(m, spec, r.traffic)
	if err != nil {
		return route{}, err
	}
	path := m.ListenPath
	if path == "" {
		path = "/"
	}
	r.upstream = u
	r.proxy = proxy
	r.serverNames = splitNames(m.ServerNames)
	r.path = path
	r.transport = tr
	return r, nil
}

// idleFor returns how long a rule keeps a quiet connection.
func idleFor(m model.Mapping, spec Spec) time.Duration {
	if d := parseTimeout(m.ExtraDirectives); d > 0 {
		return d
	}
	if spec.IdleTimeout > 0 {
		return spec.IdleTimeout
	}
	return 5 * time.Minute
}

// closeAll closes what an apply opened before it failed.
func closeAll(fs []forwarder) {
	for _, f := range fs {
		_ = f.Close()
	}
}

// timeoutDirective finds proxy_timeout and the proxy_*_timeout lines a
// mapping may carry.
var timeoutDirective = regexp.MustCompile(`(?m)^\s*proxy_(?:read_)?timeout\s+([0-9]+)(ms|s|m|h)?\s*;`)

// parseTimeout reads a timeout from a mapping's extra directives.
//
// The directives a mapping carries are nginx's, so the value is parsed the
// nginx way, including the unit-less seconds.
func parseTimeout(extra string) time.Duration {
	m := timeoutDirective.FindStringSubmatch(extra)
	if m == nil {
		return 0
	}
	var n int
	if _, err := fmt.Sscanf(m[1], "%d", &n); err != nil || n <= 0 {
		return 0
	}
	switch m[2] {
	case "ms":
		return time.Duration(n) * time.Millisecond
	case "m":
		return time.Duration(n) * time.Minute
	case "h":
		return time.Duration(n) * time.Hour
	}
	return time.Duration(n) * time.Second
}

var directiveName = regexp.MustCompile(`^\s*([a-z_]+)`)

// unsupportedDirectives reports the directives the engine cannot honor, so
// that the user learns what an edit means rather than finding a directive
// silently missing.
func unsupportedDirectives(mappings []model.Mapping) []string {
	known := map[string]bool{
		"proxy_timeout":         true,
		"proxy_read_timeout":    true,
		"proxy_connect_timeout": true,
		"proxy_http_version":    true,
		"proxy_buffering":       true,
		"proxy_set_header":      true,
	}
	var out []string
	for _, m := range mappings {
		for _, key := range []string{m.ExtraDirectives, m.ProxyHeaders} {
			for line := range strings.SplitSeq(key, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				sub := directiveName.FindStringSubmatch(line)
				if sub == nil || known[sub[1]] {
					continue
				}
				out = append(out, fmt.Sprintf("「%s」的 %s 由内置引擎忽略", m.Name, sub[1]))
			}
		}
	}
	return out
}

// openAccess makes sure the access log is open.
func (l *Local) openAccess(dir string) error {
	if l.access != nil {
		return nil
	}
	if dir == "" {
		return nil
	}
	a, err := openAccessLog(filepath.Join(dir, "access.log"))
	if err != nil {
		return err
	}
	l.access = a
	return nil
}

// Check reports whether the rules could be started, without starting them.
//
// It binds every port the rules need for a moment and lets it go, and
// resolves each upstream name. That is what the old nginx -t did: it told
// the user about the mistakes before the running rules changed.
func (l *Local) Check(spec Spec) error {
	// HTTPS needs its certificates readable.
	for _, m := range spec.Mappings {
		if m.Protocol != model.HTTPS {
			continue
		}
		if m.TLSCertPath == "" || m.TLSKeyPath == "" {
			return fmt.Errorf("「%s」缺少证书或私钥路径", m.Name)
		}
		if _, err := tls.LoadX509KeyPair(m.TLSCertPath, m.TLSKeyPath); err != nil {
			return fmt.Errorf("「%s」的证书无法读取：%v", m.Name, err)
		}
	}

	// An upstream name that does not resolve would fail every request
	// silently, so it is reported here the way nginx reports it.
	for _, m := range spec.Mappings {
		if m.UpstreamHost == "" {
			return fmt.Errorf("「%s」缺少上游地址", m.Name)
		}
		if net.ParseIP(m.UpstreamHost) != nil {
			continue
		}
		// A resolver that answers nothing is no proof the name exists, and
		// a lookup that hangs would freeze the preflight: a short deadline
		// and the error both count as unresolved.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := net.DefaultResolver.LookupHost(ctx, m.UpstreamHost)
		cancel()
		if err != nil {
			return fmt.Errorf("「%s」的上游 %s 无法解析", m.Name, m.UpstreamHost)
		}
	}

	// Each port is bound once, and left to whoever holds it while the
	// check runs.
	//
	// The two questions a rule asks of a port are the ones Apply asks: which
	// rules can share it, and whether a running listener of this engine
	// already answers there. Both are answered with the same predicates
	// Apply uses, so that what passes here cannot fail there.
	streams := map[string]string{}
	web := map[string]webPort{}
	for _, m := range spec.Mappings {
		addr := listenAddr(m.ListenPort)
		if m.Protocol.IsStream() {
			// A stream rule owns the port for its own family: TCP shares
			// with HTTP and HTTPS, UDP shares with nothing but itself.
			family := "tcp"
			if m.Protocol == model.UDP {
				family = "udp"
			}
			if other, dup := streams[family+addr]; dup {
				return fmt.Errorf("「%s」和「%s」都监听 %s", other, m.Name, addr)
			}
			if other, dup := web[addr]; dup && family == "tcp" {
				return fmt.Errorf("「%s」和「%s」都监听 %s", other.name, m.Name, addr)
			}
			streams[family+addr] = m.Name

			// A port this engine already holds for this protocol is not
			// "taken" in the sense the check means: the question is whether
			// applying would work, and reapplying a running rule always
			// does. A listener of another protocol does not count — Apply
			// would have to bind over it, and cannot.
			if l.streamHeld(addr, m.Protocol) {
				continue
			}
			if family == "udp" {
				if err := probeUDPPort(m.ListenPort); err != nil {
					return err
				}
				continue
			}
			if err := probeTCPPort(m.ListenPort); err != nil {
				return err
			}
			continue
		}

		// Several web rules share a port and are told apart by host and
		// path, so they are not duplicates of one another. The port still
		// serves one protocol: an HTTP and an HTTPS rule on it would leave
		// one of them running as plain HTTP, so that is refused here.
		if other, dup := web[addr]; dup {
			if other.proto != m.Protocol {
				return fmt.Errorf("「%s」和「%s」都监听 %s", other.name, m.Name, addr)
			}
			continue
		}
		if other, dup := streams["tcp"+addr]; dup {
			return fmt.Errorf("「%s」和「%s」都监听 %s", other, m.Name, addr)
		}
		web[addr] = webPort{name: m.Name, proto: m.Protocol}

		if l.webHeld(addr) {
			continue
		}
		if err := probeTCPPort(m.ListenPort); err != nil {
			return err
		}
	}
	return nil
}

// webPort is one port's web rules, as the check counts them: the name of
// the first rule seen there, and the protocol it serves.
type webPort struct {
	name  string
	proto model.Protocol
}

// streamHeld reports whether a running stream listener of this engine
// already answers on the address, which is what makes Apply skip binding it.
func (l *Local) streamHeld(addr string, proto model.Protocol) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _, ok := l.streamOn(addr, proto)
	return ok
}

// webHeld is the same question for a web port.
func (l *Local) webHeld(addr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.webKey(addr)
	return ok
}

// probeErr names a probe refusal the way the rule that owns the port is
// named. The probes answer in TCP/UDP; a web rule's refusal must say HTTP or
// HTTPS, and the probe's own ErrBind unwraps to the bind failure it carries,
// so the message does not print the port twice.
func probeErr(port int, proto model.Protocol, err error) *ErrBind {
	return &ErrBind{Port: port, Proto: strings.ToUpper(string(proto)), Err: errors.Unwrap(err)}
}

// probeTCPPort is the check's probe of a TCP port: the address Apply binds,
// then the IPv4 loopback address, then the IPv4 wildcard. Where the first is
// the IPv6 wildcard and shares its port with IPv4 (macOS by default), it
// binds fine while another program holds either of the other two, and IPv4
// clients reach that program instead of the rule. Only a port this engine
// does not hold may come here: where the wildcard will not stand next to
// such a listener, the engine's own is the conflict.
func probeTCPPort(port int) error {
	bind := func(network, addr string) error {
		ln, err := net.Listen(network, addr)
		if err != nil {
			return &ErrBind{Port: port, Proto: "TCP", Err: err}
		}
		_ = ln.Close()
		return nil
	}
	if err := bind("tcp", listenAddr(port)); err != nil {
		return err
	}
	if err := bind("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		return err
	}
	return bind("tcp4", listenAddr(port))
}

// probeUDPPort is the same for a UDP port: the address Apply binds, then the
// IPv4 loopback address, then the IPv4 wildcard. The third bind is the only
// one that sees a program holding the IPv4 wildcard on Windows, where the
// first two bind fine next to it while the IPv4 traffic goes to that program;
// on macOS the second already refuses it.
func probeUDPPort(port int) error {
	bind := func(network, addr string) error {
		pc, err := net.ListenPacket(network, addr)
		if err != nil {
			return &ErrBind{Port: port, Proto: "UDP", Err: err}
		}
		_ = pc.Close()
		return nil
	}
	if err := bind("udp", listenAddr(port)); err != nil {
		return err
	}
	if err := bind("udp4", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		return err
	}
	return bind("udp4", listenAddr(port))
}

// PortFree reports whether a port is free for the engine to bind, asked the
// way Check and Apply ask it: the three binds of probeTCPPort or
// probeUDPPort. The app's port suggestions and form check ask the same
// question, so they share this one instead of a single bind that a holder
// on the IPv4 wildcard passes unnoticed.
func PortFree(port int, udp bool) bool {
	if udp {
		return probeUDPPort(port) == nil
	}
	return probeTCPPort(port) == nil
}

// RuleState reports whether the rule of a mapping is listening, and why
// not when it is not.
//
// The table shows it next to each rule, so that "applied but the port was
// taken" is visible without opening the log.
func (l *Local) RuleState(mappingID string) (listening bool, problem string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	why, ok := l.ruleProblems[mappingID]
	if !ok {
		return false, "未应用"
	}
	return why == "", why
}

// updateRuleStates runs with mu held, including on failed rebinds where
// Apply may already have released a listener.
func (l *Local) updateRuleStates() {
	l.ruleProblems = make(map[string]string, len(l.rules))
	addresses := make(map[string]bool, len(l.running))
	for key := range l.running {
		addresses[key.listen] = true
	}
	// Preserve the first occurrence if a caller supplied a repeated ID.
	for i := len(l.rules) - 1; i >= 0; i-- {
		entry := &l.rules[i]
		why := entry.status.Err
		if why == "" {
			_, listening := l.running[entry.key]
			web := entry.key.proto == model.HTTP || entry.key.proto == model.HTTPS
			if !listening && !(web && addresses[entry.key.listen]) {
				why = "未应用"
			}
		}
		l.ruleProblems[entry.status.MappingID] = why
	}
}
