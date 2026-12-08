package engine

import (
	"errors"
	"net"
	"runtime"
	"testing"

	"pgregory.net/rapid"
)

// 同一种漏检还有第二种 TCP 占法（macOS）：别的程序绑 0.0.0.0:端口 时，通配绑定
// 和 127.0.0.1 的探测都成功，而所有 IPv4 连接全被那个程序接走。这里用同一段脚本
// 钉住它；并守住不该拦的那一种——只占某个网卡地址。

// TestPropCheckRefusesAPortHeldOnIPv4Wildcard: 0.0.0.0:端口 被别的程序占着时，
// 预检必须拒绝并指名端口；其余与 127.0.0.1 的占法相同（check_ipv4_prop_test.go）。
func TestPropCheckRefusesAPortHeldOnIPv4Wildcard(t *testing.T) {
	propCheckRefusesAHeldPort(t, "0.0.0.0")
}

// TestPropCheckPassesAPortHeldOnASpecificAddress: 只占某个网卡地址（如
// 192.168.1.6:端口）时，预检照旧放行、应用成功，127.0.0.1 的流量照常到引擎。
// 只在 macOS 上断言：别的平台上通配绑定与这种占位是否冲突没有实测过。
func TestPropCheckPassesAPortHeldOnASpecificAddress(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS is known to let the wildcard stand next to a specific address")
	}
	certPath, keyPath := testCert(t)

	rapid.Check(t, func(t *rapid.T) {
		s := propDrawSpec(t, certPath, keyPath)

		hold, addr, ok := propHoldOnAnInterface(s.ports[s.taken])
		if !ok {
			return // no address of this machine's own to hold, or the port slipped away
		}
		t.Cleanup(func() { _ = hold.Close() })

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })

		if err := e.Check(s.spec); err != nil {
			t.Fatalf("another program holds %s, one address of this machine and not the loopback: "+
				"the preflight must still pass, got %v", addr, err)
		}
		if _, err := e.Apply(s.spec); err != nil {
			var bindErr *ErrBind
			if errors.As(err, &bindErr) && bindErr.Port != s.ports[s.taken] {
				return // another port slipped away between the probe and the bind
			}
			t.Fatalf("another program holds %s: Apply must still start the rules, got %v", addr, err)
		}
		propLoopbackReachesEveryRule(t, s, addr)
	})
}

// propHoldOnAnInterface takes the port on an address of this machine other
// than the loopback — the first one that takes the bind — the way a program
// listening on one interface does.
func propHoldOnAnInterface(port int) (hold net.Listener, addr string, ok bool) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, "", false
	}
	for _, ifc := range ifaces {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, isNet := a.(*net.IPNet)
			if !isNet || n.IP.To4() == nil || n.IP.IsLoopback() {
				continue
			}
			addr = net.JoinHostPort(n.IP.String(), itoa(port))
			if hold, err = net.Listen("tcp4", addr); err == nil {
				return hold, addr, true
			}
		}
	}
	return nil, "", false
}
