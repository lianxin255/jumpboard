package engine

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// UDP 有同样的漏检：别的程序绑 0.0.0.0:端口 时，
// net.ListenPacket("udp", ":端口") 落在 IPv6 通配上照样成功，IPv4 的包却全被那个
// 程序接走。这里钉住：占位时预检拒绝并指名端口和 UDP，应用同样拒绝；引擎已经在
// 监听时预检照旧放行；占位关掉后 UDP 包经引擎到上游并回得来。
//
// Windows 上前两段探针看不见这个占用者：通配的双栈绑定与 127.0.0.1 的
// udp4 绑定都与 udp4 0.0.0.0 的占用并存（macOS 不让后者并存）。第三段
// udp4 :端口 的绑定是唯一能看见它的探针，所以三段缺一不可，Apply 也在
// 绑定前问同样的问题。

// TestPropCheckRefusesAUDPPortHeldOnIPv4Wildcard: 0.0.0.0:端口 被别的程序以 UDP
// 占着时，预检与应用都必须拒绝并指名端口和 UDP。没有占位、以及引擎已经
// 应用之后（换个端口的规则），预检照旧放行。
func TestPropCheckRefusesAUDPPortHeldOnIPv4Wildcard(t *testing.T) {
	up, stop := udpEchoServer(t)
	t.Cleanup(stop)

	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		// Which rule's port is taken, and so how much of the spec the
		// preflight walked before it got there.
		taken := rapid.IntRange(0, n-1).Draw(t, "taken")
		ports := propDistinctUDPPorts(t, n)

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

		// The preflight refuses it, and names the port and the protocol:
		// on Windows only the third probe (udp4 on the wildcard) can see
		// a holder on udp4 0.0.0.0, the first two standing next to it.
		cerr := e.Check(spec)
		var bindErr *ErrBind
		if errors.As(cerr, &bindErr) && bindErr.Port != ports[taken] {
			return // another port slipped away between the probe and the check
		}
		if !errors.As(cerr, &bindErr) {
			t.Fatalf("another program holds %s, the port of the udp rule 「%s」: Check returned %v, want *ErrBind",
				addr, spec.Mappings[taken].Name, cerr)
		}
		if bindErr.Port != ports[taken] || bindErr.Proto != "UDP" {
			t.Fatalf("another program holds %s: Check blamed %s port %d, want UDP port %d (%v)",
				addr, bindErr.Proto, bindErr.Port, ports[taken], cerr)
		}

		// Apply asks the same question before it binds, so it refuses the
		// same port as the UDP rule instead of starting beside the holder
		// and reporting a rule that never sees its traffic.
		_, aerr := e.Apply(spec)
		var applied *ErrBind
		if errors.As(aerr, &applied) && applied.Port != ports[taken] {
			return // another port slipped away between the probe and the bind
		}
		if !errors.As(aerr, &applied) || applied.Proto != "UDP" {
			t.Fatalf("another program holds %s: Apply must fail on that port as the UDP rule: got %v", addr, aerr)
		}
		if strings.Count(aerr.Error(), "端口") != 1 {
			t.Fatalf("another program holds %s: Apply's refusal should name the port once, got %q", addr, aerr.Error())
		}

		// The holder gone: the preflight passes, the rules run, and a client
		// on 127.0.0.1 gets its datagrams back through every port.
		_ = hold.Close()
		if _, err := e.Apply(spec); err != nil {
			return // the port slipped away between the probe and the bind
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
