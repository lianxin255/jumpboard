package engine

import (
	"net"
	"strconv"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// 属性：一条 UDP 规则的上游地址无法解析时，报文被丢弃，进程不崩，规则的
// connections 和 bytesIn 始终是 0，失败被记进 lastErr，而且失败不会被缓存。
//
// 会让它失败的生产代码改动：udpForwarder.session() 在 ResolveUDPAddr 或
// DialUDP 失败时返回一个 upstream 为 nil 的会话（提交 555239e 之前的行为）。
// readClients 随后往 nil socket 写，goroutine panic，测试进程整个消失。
// session() 把失败缓存成永久会话，或把被丢弃的报文计入 f.in，也都会失败：
// 前者让重新 Apply 之后的报文仍然不通，后者让 bytesIn 不再是 0。

// propBadUpstream 是一种「上游地址无法解析」的写法。host 和 port 分开，
// 因为模型里是两个字段，引擎用 net.JoinHostPort 拼出真正去解析的地址。
type propBadUpstream struct {
	shape string
	host  string
	port  int
}

// propBadUpstreams 列出逐个量过、确实走到 session() 失败分支的写法。
//
// 本机的 DNS 是 fake-IP：.invalid 和 999.999.999.999 都会被解析到
// 198.18.0.0/15，DialUDP 也会成功，所以「.invalid 结尾的主机名」用带空标签
// 的写法（解析器在本地就拒绝，不发 DNS），「畸形字面 IP」用多了一层方括号
// 的 IPv6。空主机单独出现时（:53）会成功连上 0.0.0.0:53，所以空主机只与
// 越界端口组合出现，让 ResolveUDPAddr 在本地就失败。每一类都靠 lastErr
// 断言它真的走到了失败分支。
func propBadUpstreams() []propBadUpstream {
	return []propBadUpstream{
		{shape: "invalid-name", host: "no-such-host..invalid", port: 53},
		{shape: "malformed-ip", host: "[[::1]]", port: 53},
		{shape: "port-too-large", host: "127.0.0.1", port: 65536},
		{shape: "port-negative", host: "127.0.0.1", port: -1},
		{shape: "empty-host", host: "", port: 65536},
	}
}

// propBadUDPEchoServer starts a UDP server that answers each datagram with itself.
func propBadUDPEchoServer(t *rapid.T) int {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("udp echo: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, addr, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = conn.WriteToUDP(buf[:n], addr)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr).Port
}

// propBadUDPDial opens a connected UDP socket to port.
func propBadUDPDial(t *rapid.T, port int) *net.UDPConn {
	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatalf("dial udp 127.0.0.1:%d: %v", port, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// propBadUDPExchange sends one datagram and returns the echo.
func propBadUDPExchange(t *rapid.T, port int, payload []byte) []byte {
	conn := propBadUDPDial(t, port)
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("send to udp port %d: %v", port, err)
	}
	buf := make([]byte, 64<<10)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("no echo from udp port %d: %v", port, err)
	}
	return buf[:n]
}

// propBadUDPStatus reads the rule's row, which is where the forwarder's stats
// reach the user.
func propBadUDPStatus(t *rapid.T, e *Local, id string) RuleStatus {
	for _, row := range e.Rules() {
		if row.MappingID == id {
			return row
		}
	}
	t.Fatalf("rule %q is missing from the table", id)
	return RuleStatus{}
}

// propBadUDPWaitForError polls until the rule records its failure: the datagram
// is read by a goroutine, so the error lands shortly after the send.
func propBadUDPWaitForError(t *rapid.T, e *Local, id string) RuleStatus {
	deadline := time.Now().Add(2 * time.Second)
	for {
		row := propBadUDPStatus(t, e, id)
		if row.LastErr != "" {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("rule %q dropped its datagrams but recorded no lastErr", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// propBadUDPDistinctPorts draws n distinct UDP ports.
func propBadUDPDistinctPorts(t *rapid.T, n int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, n)
	for len(out) < n {
		port, err := testUDPPort()
		if err != nil {
			t.Fatalf("no free test udp port: %v", err)
		}
		if seen[port] {
			continue
		}
		seen[port] = true
		out = append(out, port)
	}
	return out
}

// propBadUDPApply starts the rules, drawing fresh ports when a port is
// taken between the probe and the bind. Another agent's test on this machine
// can take it; that is not a property failure.
func propBadUDPApply(t *rapid.T, e *Local, rules []model.Mapping) {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		ports := propBadUDPDistinctPorts(t, len(rules))
		for i := range rules {
			rules[i].ListenPort = ports[i]
		}
		if _, err := e.Apply(Spec{Mappings: rules}); err == nil {
			return
		} else {
			lastErr = err
		}
	}
	t.Fatalf("could not start %d UDP rules in 5 tries: %v", len(rules), lastErr)
}

// TestPropDatagramToAnUnresolvableUpstreamIsDropped: 上游地址无法解析时，
// 报文被丢弃而不是写向 nil socket；规则的计数保持为 0，失败被记录，旁边
// 的健康规则照常回显，把规则重新指向健康上游后下一个报文就通。
func TestPropDatagramToAnUnresolvableUpstreamIsDropped(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		shapes := propBadUpstreams()
		shape := shapes[rapid.IntRange(0, len(shapes)-1).Draw(t, "shape")]
		count := rapid.IntRange(1, 8).Draw(t, "datagrams")
		withNeighbor := rapid.Bool().Draw(t, "neighbor")

		echoPort := propBadUDPEchoServer(t)
		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })

		rules := []model.Mapping{{
			ID: "bad", Name: "bad", Protocol: model.UDP, Enabled: true,
			UpstreamHost: shape.host, UpstreamPort: shape.port,
		}}
		if withNeighbor {
			rules = append(rules, model.Mapping{
				ID: "good", Name: "good", Protocol: model.UDP, Enabled: true,
				UpstreamHost: "127.0.0.1", UpstreamPort: echoPort,
			})
		}
		propBadUDPApply(t, e, rules)
		badPort, goodPort := rules[0].ListenPort, 0
		if withNeighbor {
			goodPort = rules[1].ListenPort
		}

		client := propBadUDPDial(t, badPort)
		for i := 0; i < count; i++ {
			payload := rapid.SliceOfN(rapid.Byte(), 1, 512).Draw(t, "payload")
			if _, err := client.Write(payload); err != nil {
				t.Fatalf("datagram %d: %v", i+1, err)
			}
			row := propBadUDPStatus(t, e, "bad")
			if row.Connections != 0 || row.BytesIn != 0 {
				t.Fatalf("after %d of %d datagrams the rule moved traffic it must drop: connections=%d bytesIn=%d (lastErr=%q)",
					i+1, count, row.Connections, row.BytesIn, row.LastErr)
			}
		}
		row := propBadUDPWaitForError(t, e, "bad")
		if row.Connections != 0 || row.BytesIn != 0 {
			t.Fatalf("the rule recorded a session or bytes: connections=%d bytesIn=%d lastErr=%q",
				row.Connections, row.BytesIn, row.LastErr)
		}

		if withNeighbor {
			if got := propBadUDPExchange(t, goodPort, []byte("neighbor")); string(got) != "neighbor" {
				t.Fatalf("the healthy neighbor stopped echoing while the bad rule dropped datagrams: %q", got)
			}
		}

		// 失败没有被缓存：同一个 ID 指向健康上游之后，下一个报文就通。
		rules[0].UpstreamHost = "127.0.0.1"
		rules[0].UpstreamPort = echoPort
		if _, err := e.Apply(Spec{Mappings: rules}); err != nil {
			t.Fatalf("retargeting the rule at the healthy upstream: %v", err)
		}
		row = propBadUDPStatus(t, e, "bad")
		want := net.JoinHostPort("127.0.0.1", strconv.Itoa(echoPort))
		if row.Backend != want || !row.Listening {
			t.Fatalf("after the retarget the rule is not listening at the healthy upstream: listening=%t backend=%q want %q",
				row.Listening, row.Backend, want)
		}
		if got := propBadUDPExchange(t, badPort, []byte("after-retarget")); string(got) != "after-retarget" {
			t.Fatalf("the failure was cached: after the retarget the datagram did not come back: %q", got)
		}
	})
}
