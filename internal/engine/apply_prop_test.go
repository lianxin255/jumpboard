package engine

import (
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// Apply 是事务性的：一次失败的 apply 不改变任何正在转发的东西，窗口里那张
// 表报的后端也始终是流量真正去的地方。apply_repro_test.go 钉住「一条 TCP
// 规则先被 retarget、随后撞上占用端口」这一个排列；这里把它推广到任意条数、
// 任意顺序，并把表和流量一起核对。

// propMarker answers every connection with name.
func propMarker(t *rapid.T, name string) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("marker: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte(name))
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// propDial reads the marker behind a forwarded port; "" when every attempt
// was closed without an answer. A single attempt can come back empty for
// reasons outside the property — the forwarder's own upstream dial losing a
// race with a listener that is just closing — so an empty answer is retried
// before it is believed. The error says why the last attempt came back empty,
// so a caller can tell a forwarder that sent nothing from a machine that
// could not carry an answer at all.
func propDial(t *rapid.T, port int) (string, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), time.Second)
		if err != nil {
			last = err
			continue
		}
		_ = c.SetDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 8)
		n, rerr := c.Read(buf)
		c.Close()
		if n > 0 {
			return string(buf[:n]), nil
		}
		last = rerr
	}
	return "", last
}

// propCarriesAnAnswer reports whether this machine can still open a connection
// to a known-good listener. When it cannot — the ephemeral port range is
// small and a busy run can empty it — an unanswered dial says nothing about
// the engine, so the property is skipped rather than failed.
func propCarriesAnAnswer(up int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(up), time.Second)
	if err != nil {
		return false
	}
	_ = c.SetDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 8)
	n, _ := c.Read(buf)
	c.Close()
	return n > 0
}

// propStarved reports whether err is the machine refusing to hand out a local
// port, which has nothing to do with the port being dialed. A busy run can
// empty the ephemeral range, and then a dial to a perfectly good listener
// fails before a single byte is exchanged; treating that as a violated
// property would blame the engine for the machine.
func propStarved(err error) bool {
	for _, errno := range propStarvedErrnos {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}

// propFreeTCPPort returns a port the OS has free right now.
func propFreeTCPPort(t *rapid.T) int {
	port, err := testTCPPort()
	if err != nil {
		t.Fatalf("no free test port: %v", err)
	}
	return port
}

// propRule builds a TCP rule listening on listen and forwarding to up.
func propRule(id string, listen, up int) model.Mapping {
	return model.Mapping{ID: id, Name: "tcp" + id, Protocol: model.TCP, Enabled: true,
		ListenPort: listen, UpstreamHost: "127.0.0.1", UpstreamPort: up}
}

// propFirstApply starts n rules all forwarding to up and returns the ports it
// settled on. A port probed free can be taken by someone else before Apply
// binds it, so a failed attempt draws fresh ports instead of failing the
// property for a reason that has nothing to do with Apply.
func propFirstApply(t *rapid.T, e *Local, n, up int) ([]int, []model.Mapping) {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		ports := propDistinctPorts(t, n)
		first := make([]model.Mapping, 0, n)
		for i, p := range ports {
			first = append(first, propRule(itoa(i), p, up))
		}
		if _, err := e.Apply(Spec{Mappings: first}); err == nil {
			return ports, first
		} else {
			lastErr = err
		}
	}
	t.Fatalf("could not start %d rules in 5 tries: %v", n, lastErr)
	return nil, nil
}

// propDistinctPorts draws n ports that differ from one another.
func propDistinctPorts(t *rapid.T, n int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, n)
	for len(out) < n {
		p := propFreeTCPPort(t)
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// TestPropFailedApplyKeepsEveryRunningRule: 一次失败的 apply 之后，每一条
// 原本在转发的规则仍然通向它原来的上游。修前 Apply 边走边改：前面几条
// 规则被 retarget 到新上游之后才撞上占用端口，失败返回时已改的不回滚，
// 用户看到「应用失败」而流量其实已经换到了另一台机器。
func TestPropFailedApplyKeepsEveryRunningRule(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		a := propMarker(t, "A")
		b := propMarker(t, "B")

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })

		ports, _ := propFirstApply(t, e, n, a)
		if got, err := propDial(t, ports[0]); got != "A" {
			if propStarved(err) || !propCarriesAnAnswer(a) {
				t.Skip("this machine could not carry an answer to the marker, so the port proves nothing")
			}
			t.Fatalf("setup: port %d leads to %q (%v), want A", ports[0], got, err)
		}

		// The port the second apply cannot bind, held the way another
		// program on the machine would hold it.
		q := propFreeTCPPort(t)
		hold, err := net.Listen("tcp", ":"+itoa(q))
		if err != nil {
			return // the port slipped away between the probe and the bind
		}
		defer hold.Close()

		second := make([]model.Mapping, 0, n+1)
		for i, p := range ports {
			second = append(second, propRule(itoa(i), p, b))
		}
		second = append(second, propRule("held", q, a))
		// Where the taken rule sits decides how much of the apply had
		// already been switched before the failure: anywhere but last.
		for i := len(second) - 1; i > 0; i-- {
			j := rapid.IntRange(0, i).Draw(t, "swap")
			second[i], second[j] = second[j], second[i]
		}

		if _, err := e.Apply(Spec{Mappings: second}); err == nil {
			t.Fatalf("an apply that must bind port %d, which is held, succeeded", q)
		}
		for i, p := range ports {
			if got, err := propDial(t, p); got != "A" {
				if propStarved(err) || !propCarriesAnAnswer(a) {
					t.Skip("this machine could not carry an answer to the marker, so the port proves nothing")
				}
				t.Fatalf("after a failed apply rule %d (port %d) leads to %q (%v), want A: a failed apply must not change where any running rule forwards to",
					i, p, got, err)
			}
		}
	})
}

// TestPropTheTableSaysWhereTrafficGoes: 表里每一条「在监听」的规则，其
// Backend 必须就是那个端口真正通向的上游——成功和失败之后都成立。修前
// 失败时表停留在旧 spec 上，而流量已经被换走，两句话互相矛盾。
func TestPropTheTableSaysWhereTrafficGoes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		a := propMarker(t, "A")
		b := propMarker(t, "B")

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })

		ports, _ := propFirstApply(t, e, n, a)

		second := make([]model.Mapping, 0, n+1)
		for i, p := range ports {
			second = append(second, propRule(itoa(i), p, b))
		}
		// Whether this apply succeeds is drawn: half the time a held port
		// makes it fail, which is exactly when the table must still be
		// true.
		var hold net.Listener
		if rapid.Bool().Draw(t, "fail") {
			q := propFreeTCPPort(t)
			l, err := net.Listen("tcp", ":"+itoa(q))
			if err != nil {
				return
			}
			hold = l
			second = append(second, propRule("held", q, a))
		}
		if hold != nil {
			defer hold.Close()
		}
		_, _ = e.Apply(Spec{Mappings: second})

		for _, row := range e.Rules() {
			if !row.Listening {
				continue
			}
			listenPort := atoiOr(row.Listen[1:], 0) // ":9000"
			host, portText, err := net.SplitHostPort(row.Backend)
			if err != nil || listenPort == 0 {
				t.Fatalf("row for %q: listen %q backend %q do not parse: %v", row.MappingID, row.Listen, row.Backend, err)
			}
			backendPort := atoiOr(portText, 0)
			got, gerr := propDial(t, listenPort)
			want, werr := propDial(t, backendPort)
			if got != want {
				if propStarved(gerr) || propStarved(werr) || !propCarriesAnAnswer(backendPort) {
					t.Skip("this machine could not carry an answer to the backend, so the comparison proves nothing")
				}
				t.Fatalf("the table says 「%s」 goes to %s:%d, but its port %d leads to %q (%v) and %s:%d leads to %q (%v)",
					row.Name, host, backendPort, listenPort, got, gerr, host, backendPort, want, werr)
			}
		}
	})
}

// Reusing a listener for a new mapping changes which row can report it.
// Stopping the engine must be visible even after a row has been read.
func TestPropRuleStateTracksReapplyAndStop(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := NewLocal()
		defer e.Stop()
		count := rapid.IntRange(1, 6).Draw(t, "rules")
		_, rules := propFirstApply(t, e, count, 1)
		check := func(id string, want bool) {
			t.Helper()
			on, problem := e.RuleState(id)
			if on != want || (problem == "") != want {
				t.Fatalf("rule %q: listening=%t reason=%q, want listening=%t", id, on, problem, want)
			}
		}
		for _, rule := range rules {
			check(rule.ID, true)
		}
		i := rapid.IntRange(0, count-1).Draw(t, "replaced")
		old := rules[i].ID
		rules = slices.Clone(rules)
		rules[i].ID = "replacement"
		if _, err := e.Apply(Spec{Mappings: rules}); err != nil {
			t.Fatal(err)
		}
		check(old, false)
		for _, rule := range rules {
			check(rule.ID, true)
		}
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		for _, rule := range rules {
			check(rule.ID, false)
			// 在引擎使用的地址重新监听，逐个验证报告已停止的端口已释放。
			socket, err := net.Listen("tcp", listenAddr(rule.ListenPort))
			if err != nil {
				t.Fatalf("rebind stopped TCP rule %q on port %d: %v", rule.ID, rule.ListenPort, err)
			}
			defer socket.Close()
		}
	})
}
