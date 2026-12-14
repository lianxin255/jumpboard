package engine

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// Stop 的承诺：forwarder 的 Close 返回之后，不再有任何东西写共享资源。
// 访问日志就是这个共享资源——Stop 在所有 forwarder 关闭后才关它。修前
// tcpForwarder.Close 只关监听器就返回，连接 goroutine 还卡在拷贝里；Stop
// 关掉日志句柄之后它们才结束，那一条连接的访问日志就永远丢了。
//
// 这里让上游接受连接但不回一个字节，把每条连接按在拷贝阶段，再随机
// 1..12 条、随机 idle 超时，Stop 之后逐个端口数日志行。

// propHoldingUpstream accepts every connection and holds it open without
// writing, so a pipe that reaches it stays in the copy loop. The accepted
// counter says when every pipe has completed its dial.
func propHoldingUpstream(t *rapid.T) (int, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("upstream: %v", err)
	}
	done := make(chan struct{})
	var accepted atomic.Int32
	t.Cleanup(func() {
		_ = ln.Close()
		close(done)
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer c.Close()
				<-done
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, &accepted
}

// propStartStreamRule starts one TCP rule on a port the OS has free and
// returns the engine and the port it bound. A port can be taken between
// the probe and Apply's bind — this machine runs several suites at once —
// so a bind that lost its port draws fresh ones, five times at most.
func propStartStreamRule(t *rapid.T, dir string, up int, idle time.Duration) (*Local, int) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		port := propFreeTCPPort(t)
		e := NewLocal()
		_, err := e.Apply(Spec{
			LogDir:      dir,
			IdleTimeout: idle,
			Mappings:    []model.Mapping{propRule("1", port, up)},
		})
		if err == nil {
			t.Cleanup(func() { _ = e.Stop() })
			return e, port
		}
		_ = e.Stop()
		lastErr = err
	}
	t.Fatalf("could not start the TCP rule in 5 tries: %v", lastErr)
	return nil, 0
}

// propActive reports how many connections the rule is serving now.
func propActive(e *Local, mappingID string) int {
	for _, row := range e.Rules() {
		if row.MappingID == mappingID {
			return row.Active
		}
	}
	return -1
}

// propAccessLines reads the access log, dropping blank lines.
func propAccessLines(t *rapid.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("open the access log: %v", err)
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read the access log: %v", err)
	}
	return lines
}

// TestPropEveryServedConnectionIsLoggedWhenTheEngineStops: 引擎 Stop
// 返回后，每一条被接进来的 TCP 连接在访问日志里恰好一行，且那一行带着
// 它自己的客户端端口。
//
// 会让这个测试失败的生产代码改动：让 tcpForwarder.Close 只关监听器，
// 既不 Close 活着的 tcpPipe 也不 wg.Wait()（第 8 条修复前的行为）。
func TestPropEveryServedConnectionIsLoggedWhenTheEngineStops(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		connections := rapid.IntRange(1, 12).Draw(t, "connections")
		// Zero is the engine's default (five minutes), which keeps a pipe in
		// the copy loop for as long as the test needs. The other values make
		// the idle deadline part of the draw: a short one must not turn into
		// a missing or duplicated line either.
		idle := rapid.SampledFrom([]time.Duration{
			0, 300 * time.Millisecond, 600 * time.Millisecond, time.Second, 2 * time.Second,
		}).Draw(t, "idle")
		up, accepted := propHoldingUpstream(t)
		dir, err := os.MkdirTemp(root, "case")
		if err != nil {
			t.Fatalf("make a log directory: %v", err)
		}
		e, listen := propStartStreamRule(t, dir, up, idle)

		var clients []net.Conn
		t.Cleanup(func() {
			for _, c := range clients {
				_ = c.Close()
			}
		})
		ports := make([]int, 0, connections)
		for i := 0; i < connections; i++ {
			c, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(listen), 3*time.Second)
			if err != nil {
				// A busy machine can refuse a loopback dial; that is not a
				// statement about the engine, so this iteration is dropped.
				t.Skipf("dial the engine: %v", err)
			}
			clients = append(clients, c)
			ports = append(ports, c.LocalAddr().(*net.TCPAddr).Port)
		}

		// Every pipe must have reached its upstream before Stop: the property
		// is about connections parked in the copy loop, not ones still
		// dialing. A short idle timeout can end one early; then the machine
		// was too slow for this draw and the iteration says nothing.
		deadline := time.Now().Add(3 * time.Second)
		for accepted.Load() < int32(connections) {
			if time.Now().After(deadline) {
				t.Skipf("only %d of %d connections reached the upstream", accepted.Load(), connections)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if active := propActive(e, "1"); active != connections {
			t.Skipf("%d of %d connections were still active before Stop (idle %v)", active, connections, idle)
		}

		if err := e.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}

		lines := propAccessLines(t, filepath.Join(dir, "access.log"))
		perClient := make(map[int]int, connections)
		for _, line := range lines {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				t.Fatalf("an access-log line has no client address: %q", line)
			}
			_, portText, err := net.SplitHostPort(fields[0])
			if err != nil {
				t.Fatalf("access-log line %q does not start with a client address: %v", line, err)
			}
			port, err := strconv.Atoi(portText)
			if err != nil {
				t.Fatalf("client port %q in access-log line %q: %v", portText, line, err)
			}
			perClient[port]++
		}
		for i, port := range ports {
			if perClient[port] != 1 {
				t.Fatalf("connection %d (client port %d) has %d access-log lines, want exactly 1; the log:\n%s",
					i, port, perClient[port], strings.Join(lines, "\n"))
			}
		}
		if len(lines) != connections {
			t.Fatalf("the access log has %d lines for %d connections; the log:\n%s",
				len(lines), connections, strings.Join(lines, "\n"))
		}
	})
}
