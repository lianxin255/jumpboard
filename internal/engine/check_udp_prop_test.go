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
//
// 预检该拒绝还是该放行，取决于平台让不让 127.0.0.1:端口 的绑定与 0.0.0.0:端口 的
// 占位并存。macOS 不让：预检的第二次绑定失败，于是拒绝。Windows 让：两段绑定都
// 成功，预检放行——放行对不对，要看 127.0.0.1 的包是否仍归引擎。所以每轮先问
// 平台，再按答案断言：不让则拒绝；让则放行、应用成功，且 127.0.0.1 的包经引擎回
// 得来。Windows 上哪一方接到这些包，是这条属性在那里的第一次验证：接不到即见红。

// TestPropCheckRefusesAUDPPortHeldOnIPv4Wildcard: 0.0.0.0:端口 被别的程序以 UDP
// 占着时，预检的决定跟着平台走：127.0.0.1:端口 绑不上则拒绝；绑得上则放行，且
// 127.0.0.1 的包仍到引擎。没有占位、以及引擎已经应用之后，预检照旧放行。
func TestPropCheckRefusesAUDPPortHeldOnIPv4Wildcard(t *testing.T) {
	up, stop := udpEchoServer(t)
	t.Cleanup(stop)

	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		// Which rule's port is taken, and so how much of the spec the
		// preflight walked before it got there.
		taken := rapid.IntRange(0, n-1).Draw(t, "taken")
		// One port more than the rules need: the last is the control of the
		// platform probes, and is never one of theirs.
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

		// What this platform makes of that holder is asked in this round,
		// with the holder the only thing standing on the port and nothing
		// between the questions and the assertion: whether the IPv4 loopback
		// of the port binds next to it, and whether the address Apply binds
		// does. macOS refuses the first and lets the second; Windows lets
		// both. The property does not assume which way a platform goes.
		loopback, ok := propLoopbackSharesUDPPort(ports[taken], control)
		if !ok {
			return // a port slipped away, or the machine could not answer
		}
		shares, ok := propWildcardSharesPort(ports[taken], control, propBindUDP)
		if !ok {
			return // the machine refused a wildcard bind on a free port too
		}

		if loopback && shares {
			// Both binds of the preflight stand next to the holder, so it
			// passes. That the pass is right is not assumed: it is asserted
			// below, by a datagram on 127.0.0.1 reaching the engine while
			// the holder still stands.
			cerr := e.Check(spec)
			var bindErr *ErrBind
			if errors.As(cerr, &bindErr) && bindErr.Port != ports[taken] {
				return // another port slipped away between the probe and the check
			}
			if cerr != nil {
				t.Fatalf("the loopback and the wildcard of %s both bind next to its holder on this platform, so the preflight passes: Check returned %v",
					addr, cerr)
			}
		} else {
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
		if loopback && shares {
			// The preflight passed with the holder standing, which is right
			// only while the rule keeps its own traffic: a client on 127.0.0.1
			// must reach the engine now, the holder still on 0.0.0.0. A
			// datagram taken by the holder never answers, so a miss is
			// retried before it is believed, the way propDial retries; it is
			// never a skip.
			want := "udp" + itoa(taken)
			got, gerr := propUDPEchoAnswered(ports[taken], want)
			if got != want {
				t.Fatalf("the preflight passed %s because this platform leaves the rule its traffic, yet with the engine running beside the holder port %d answered %q (%v), want %q through the engine",
					addr, ports[taken], got, gerr, want)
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

// propLoopbackSharesUDPPort reports whether this platform lets the IPv4
// loopback of a port be bound while another socket holds the IPv4 wildcard
// of it: the bind Check makes second, the one a holder on 0.0.0.0 is caught
// by on macOS and is not in the way of on Windows. The caller holds
// 0.0.0.0:port, so the question is asked of the very port and the very
// holder the assertion is about. ok is false when the machine could not
// answer: the loopback did not bind although the platform lets it stand,
// so someone else took it; or the wildcard of control, found free a moment
// ago, would not bind.
func propLoopbackSharesUDPPort(port, control int) (shares, ok bool) {
	loopback, err := net.ListenPacket("udp4", "127.0.0.1:"+itoa(port))
	if err == nil {
		_ = loopback.Close()
		return true, true
	}
	// The loopback did not bind next to the holder. Either the platform
	// refuses it, or someone else holds the loopback of the port now. The
	// same two binds on control, whose wildcard only this probe holds,
	// tell the two apart.
	hold, err := net.ListenPacket("udp4", "0.0.0.0:"+itoa(control))
	if err != nil {
		return false, false
	}
	defer hold.Close()
	loopback, err = net.ListenPacket("udp4", "127.0.0.1:"+itoa(control))
	if err == nil {
		_ = loopback.Close()
		return false, false // the platform lets it stand: the port's loopback was taken
	}
	return false, true
}

// propUDPEchoAnswered sends want to the port from 127.0.0.1 up to three
// times, and returns the first answer with a nil error, or the last empty
// answer with the error of the last attempt. A datagram lost on the way is
// retried; a holder that takes the port's traffic answers nothing every time.
func propUDPEchoAnswered(port int, want string) (string, error) {
	var (
		got string
		err error
	)
	for attempt := 0; attempt < 3; attempt++ {
		got, err = propUDPEcho(port, want)
		if got == want {
			return got, nil
		}
	}
	return got, err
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
