package engine

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// 预检说「端口可用」，用户才点应用。可是在 macOS 上（net.inet6.ip6.v6only=0），
// 另一个程序占着 127.0.0.1:端口 时，net.Listen("tcp", ":端口") 落在 IPv6 通配
// 地址上照样成功：修前的 Check 只做这一个探测，于是放行、Apply 也成功，而本机
// 发往 127.0.0.1 的连接全被那个程序接走。这里钉住：占位时预检拒绝并指名端口，
// 应用同样拒绝并指名端口；没有占位、以及引擎已经在监听时，预检照旧放行。0.0.0.0:端口
// 的占法走同一段脚本，见 check_wildcard_prop_test.go。

// propSpec is a spec the preflight is asked about: one to three rules, TCP,
// HTTP and HTTPS in any mix, on distinct free ports, with the upstreams they
// need. control is one port more, for the platform probe, never a rule's;
// taken is the rule whose port a test holds.
type propSpec struct {
	spec    Spec
	protos  []model.Protocol
	ports   []int
	taken   int
	control int
	tcpUp   int // the marker upstream, 0 without a stream rule
	webUp   int // the HTTP upstream, 0 without a web rule
}

// propDrawSpec draws one.
func propDrawSpec(t *rapid.T, certPath, keyPath string) propSpec {
	var s propSpec
	n := rapid.IntRange(1, 3).Draw(t, "rules")
	stream, web := false, false
	for i := 0; i < n; i++ {
		proto := rapid.SampledFrom([]model.Protocol{model.TCP, model.HTTP, model.HTTPS}).Draw(t, "proto")
		s.protos = append(s.protos, proto)
		stream = stream || proto.IsStream()
		web = web || !proto.IsStream()
	}
	// Which rule's port is taken, and so how much of the spec the preflight
	// walked before it got there.
	s.taken = rapid.IntRange(0, n-1).Draw(t, "taken")
	// One port more than the rules need: the last is the control of the
	// platform probe, and is never one of theirs.
	all := propDistinctPorts(t, n+1)
	s.control = all[n]
	s.ports = all[:n]

	if stream {
		s.tcpUp = propMarker(t, "T")
	}
	if web {
		s.webUp = propHTTPUpstream(t, "W")
	}
	for i, proto := range s.protos {
		up := s.webUp
		if proto.IsStream() {
			up = s.tcpUp
		}
		s.spec.Mappings = append(s.spec.Mappings, propProtoRule(itoa(i), proto, s.ports[i], up, certPath, keyPath))
	}
	return s
}

// propWebPortAnswers fetches a web rule's port the way a browser on this
// machine would — 127.0.0.1, with the rule's server name — and returns the
// body with the error of the attempt.
func propWebPortAnswers(t *rapid.T, client *http.Client, m model.Mapping) (string, error) {
	scheme := "http"
	if m.Protocol == model.HTTPS {
		scheme = "https"
	}
	req, err := http.NewRequest("GET", scheme+"://127.0.0.1:"+itoa(m.ListenPort)+"/", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Host = m.ServerNames
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b), nil
}

// TestPropCheckRefusesAPortHeldOnLoopback: 127.0.0.1:端口 被别的程序占着时，
// 预检必须拒绝；应用同样拒绝并指名端口；没有占位、以及引擎已经应用之后，预检照旧放行。
func TestPropCheckRefusesAPortHeldOnLoopback(t *testing.T) {
	propCheckRefusesAHeldPort(t, "127.0.0.1")
}

// propCheckRefusesAHeldPort is that property for a port held on host: the IPv4
// loopback in this file, the IPv4 wildcard in check_wildcard_prop_test.go.
// Check and Apply ask the same question of the port, so where the wildcard
// only one of them binds stands next to the holder, both refuse the same
// port: a listener beside the holder would show the rule running while the
// loopback traffic goes to the other program.
func propCheckRefusesAHeldPort(t *testing.T, host string) {
	certPath, keyPath := testCert(t)

	rapid.Check(t, func(t *rapid.T) {
		s := propDrawSpec(t, certPath, keyPath)
		spec, protos, ports := s.spec, s.protos, s.ports
		taken := s.taken

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })

		// Nothing held: the preflight passes. That is the control group —
		// a Check that refuses everything would satisfy the rest.
		if err := e.Check(spec); err != nil {
			var bindErr *ErrBind
			if errors.As(err, &bindErr) {
				return // a port slipped away between the probe and the check
			}
			t.Fatalf("setup: the preflight refused a spec whose ports are free: %v", err)
		}

		// The taken port, held the way another program on the machine holds
		// it: that one address, nothing else.
		addr := host + ":" + itoa(ports[taken])
		hold, err := net.Listen("tcp4", addr)
		if err != nil {
			return // the port slipped away between the probe and the bind
		}
		t.Cleanup(func() { _ = hold.Close() })

		// The preflight refuses it, and names the port.
		cerr := e.Check(spec)
		var bindErr *ErrBind
		if !errors.As(cerr, &bindErr) {
			t.Fatalf("another program holds %s, the port of the %s rule 「%s」: Check returned %v, want *ErrBind",
				addr, protos[taken], spec.Mappings[taken].Name, cerr)
		}
		if bindErr.Port != ports[taken] || bindErr.Proto != "TCP" {
			t.Fatalf("another program holds %s: Check blamed %s port %d, want TCP port %d (%v)",
				addr, bindErr.Proto, bindErr.Port, ports[taken], cerr)
		}

		// Apply asks the same question before it binds, so it refuses the
		// same port, named the way its rule does: TCP, HTTP or HTTPS.
		_, aerr := e.Apply(spec)
		var applied *ErrBind
		if errors.As(aerr, &applied) && applied.Port != ports[taken] {
			return // another port slipped away between the probe and the bind
		}
		if !errors.As(aerr, &applied) || applied.Proto != strings.ToUpper(string(protos[taken])) {
			t.Fatalf("another program holds %s: Apply must fail on that port as the %s rule: got %v", addr, protos[taken], aerr)
		}

		// The holder gone: the preflight passes, the rules run, and a client
		// on 127.0.0.1 reaches the engine through every port.
		_ = hold.Close()
		if _, err := e.Apply(spec); err != nil {
			return // the port slipped away between the probe and the bind
		}
		if err := e.Check(spec); err != nil {
			t.Fatalf("the engine runs this spec, so checking it again must pass: %v", err)
		}
		propLoopbackReachesEveryRule(t, s, addr)
	})
}

// propLoopbackReachesEveryRule has a client on 127.0.0.1 use every rule of the
// spec and wants its upstream's answer each time. addr names the port's
// holder, for the failure message.
func propLoopbackReachesEveryRule(t *rapid.T, s propSpec, addr string) {
	var client *http.Client
	if s.webUp != 0 {
		transport := &http.Transport{Proxy: nil, TLSClientConfig: insecureTLS()}
		t.Cleanup(transport.CloseIdleConnections)
		client = &http.Client{Transport: transport}
	}
	for i, m := range s.spec.Mappings {
		if m.Protocol.IsStream() {
			got, derr := propDial(t, s.ports[i])
			if got != "T" {
				if propStarved(derr) || !propCarriesAnAnswer(s.tcpUp) {
					t.Skip("this machine could not carry an answer to the marker, so the port proves nothing")
				}
				t.Fatalf("port %d leads to %q (%v), want T through the engine (holder of %s)",
					s.ports[i], got, derr, addr)
			}
			continue
		}
		body, gerr := propWebPortAnswers(t, client, m)
		if body != "W" {
			if propStarved(gerr) || !propCarriesAnAnswer(s.webUp) {
				t.Skip("this machine could not carry an answer to the upstream, so the port proves nothing")
			}
			t.Fatalf("%s on port %d answered %q (%v), want W through the engine (holder of %s)",
				m.Protocol, s.ports[i], body, gerr, addr)
		}
	}
}
