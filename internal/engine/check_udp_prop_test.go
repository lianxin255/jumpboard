package engine

import (
	"errors"
	"net"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// UDP 有同样的漏检（macOS）：别的程序绑 0.0.0.0:端口 时，
// net.ListenPacket("udp", ":端口") 落在 IPv6 通配上照样成功，IPv4 的包却全被那个
// 程序接走。这里钉住：占位时预检拒绝并指名端口和 UDP，应用不受影响；引擎已经在
// 监听时预检照旧放行；占位关掉后 UDP 包经引擎到上游并回得来。

// TestPropCheckRefusesAUDPPortHeldOnIPv4Wildcard: 0.0.0.0:端口 被别的程序以 UDP
// 占着时，预检必须拒绝；没有占位、以及引擎已经应用之后，预检照旧放行。
func TestPropCheckRefusesAUDPPortHeldOnIPv4Wildcard(t *testing.T) {
	up, stop := udpEchoServer(t)
	t.Cleanup(stop)

	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		// Which rule's port is taken, and so how much of the spec the
		// preflight walked before it got there.
		taken := rapid.IntRange(0, n-1).Draw(t, "taken")
		// One port more than the rules need: the last is the control of the
		// platform probe, and is never one of theirs.
		all := propDistinctUDPPorts(t, n+1)
		control, ports := all[n], all[:n]

		var spec Spec
		for i := range ports {
			spec.Mappings = append(spec.Mappings, propProtoRule(itoa(i), model.UDP, ports[i], up, "", ""))
		}

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })

		// Nothing held: the preflight passes. That is the control group.
		if err := e.Check(spec); err != nil {
			var bindErr *ErrBind
			if errors.As(err, &bindErr) {
				return // a port slipped away between the probe and the check
			}
			t.Fatalf("setup: the preflight refused a spec whose ports are free: %v", err)
		}

		// The taken port, held the way another program on the machine holds
		// it: the IPv4 wildcard, nothing else.
		addr := "0.0.0.0:" + itoa(ports[taken])
		hold, err := net.ListenPacket("udp4", addr)
		if err != nil {
			return // the port slipped away between the probe and the bind
		}
		t.Cleanup(func() { _ = hold.Close() })

		// The preflight refuses it, and names the port and the protocol.
		cerr := e.Check(spec)
		var bindErr *ErrBind
		if !errors.As(cerr, &bindErr) {
			t.Fatalf("another program holds %s, the port of the udp rule 「%s」: Check returned %v, want *ErrBind",
				addr, spec.Mappings[taken].Name, cerr)
		}
		if bindErr.Port != ports[taken] || bindErr.Proto != "UDP" {
			t.Fatalf("another program holds %s: Check blamed %s port %d, want UDP port %d (%v)",
				addr, bindErr.Proto, bindErr.Port, ports[taken], cerr)
		}

		shares, ok := propWildcardSharesPort(ports[taken], control, propBindUDP)
		if !ok {
			return // the machine refused a wildcard bind on a free port too
		}

		// The refusal is the preflight tightened, not Apply unable to bind.
		_, aerr := e.Apply(spec)
		var applied *ErrBind
		if errors.As(aerr, &applied) && applied.Port != ports[taken] {
			return // another port slipped away between the probe and the bind
		}
		if shares && aerr != nil {
			t.Fatalf("the wildcard bind stands next to the holder of %s on this platform: Apply starts the rules there, "+
				"it is the preflight alone that refuses them (%v)", addr, aerr)
		}
		if !shares && (!errors.As(aerr, &applied) || applied.Proto != "UDP") {
			t.Fatalf("the wildcard bind cannot stand next to the holder of %s on this platform, "+
				"so Apply must fail on that port as the UDP rule: got %v", addr, aerr)
		}
		if shares {
			// The engine is on the wildcard of the taken port and the holder
			// is still on the IPv4 wildcard: a probe that ran on a port the
			// engine itself holds would refuse it here.
			if err := e.Check(spec); err != nil {
				t.Fatalf("the engine listens on :%d and another program holds %s; checking the applied spec again must pass: %v",
					ports[taken], addr, err)
			}
		}

		// The holder gone: the preflight passes, the rules run, and a client
		// on 127.0.0.1 gets its datagrams back through every port.
		_ = hold.Close()
		if !shares {
			if _, err := e.Apply(spec); err != nil {
				return // the port slipped away between the probe and the bind
			}
		}
		if err := e.Check(spec); err != nil {
			t.Fatalf("the engine runs this spec, so checking it again must pass: %v", err)
		}
		for i := range spec.Mappings {
			want := "udp" + itoa(i)
			got, gerr := propUDPEcho(ports[i], want)
			if got != want {
				if propStarved(gerr) {
					t.Skip("this machine could not carry a datagram to the upstream, so the port proves nothing")
				}
				t.Fatalf("after the holder of %s closed, port %d answered %q (%v), want %q through the engine",
					addr, ports[i], got, gerr, want)
			}
		}
	})
}

// propDistinctUDPPorts is propDistinctPorts for UDP.
func propDistinctUDPPorts(t *rapid.T, n int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, n)
	for len(out) < n {
		p := propFreeUDPPort(t)
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// propUDPEcho sends want to the port from 127.0.0.1 and returns what came
// back, with the error of the attempt.
func propUDPEcho(port int, want string) (string, error) {
	c, err := net.DialTimeout("udp4", "127.0.0.1:"+itoa(port), 2*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(want)); err != nil {
		return "", err
	}
	buf := make([]byte, len(want))
	n, err := c.Read(buf)
	return string(buf[:n]), err
}
