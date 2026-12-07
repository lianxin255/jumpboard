package engine

import (
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// itoa renders a port for the tests' URLs.
func itoa(n int) string { return strconv.Itoa(n) }

// testPortBase and testPortSpan keep the tests' ports below the ephemeral
// range every platform draws outbound connections from (Linux 32768,
// macOS 49152).
//
// A bind of ":0" cannot pick these: it hands back a port from that same
// pool, and the tests dial as much as they listen, so an outbound
// connection can claim the port in the gap between the probe closing and
// Apply binding it. On a machine whose pool is busy the apply then dies
// with "address already in use" — a fact about the machine, not the
// engine.
const (
	testPortBase = 21000
	testPortSpan = 9000
)

var testPortNext atomic.Int32

// testTCPPort returns a TCP port in the tests' range that nothing listens
// on right now.
//
// Three probes, because on a dual-stack machine (v6only=0) each one misses
// what the others catch. A bind of "tcp" ":port" lands on the IPv6 wildcard
// and succeeds while another program holds "0.0.0.0:port"; the kernel then
// sends every IPv4 connection to that other program, and the engine reports
// a listening rule that never sees a client. A bind of "tcp4" misses the
// opposite case: a program holding "[::]:port" alone, which leaves the
// engine's own dual-stack bind nowhere to go. Loopback is the address the
// tests dial, and is free or not independently of the wildcards.
func testTCPPort() (int, error) {
	return testPort(func(addr string) (func() error, error) {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, err
		}
		return l.Close, nil
	}, func(addr string) (func() error, error) {
		l, err := net.Listen("tcp4", addr)
		if err != nil {
			return nil, err
		}
		return l.Close, nil
	})
}

// testUDPPort is testTCPPort for UDP, whose namespaces are separate.
func testUDPPort() (int, error) {
	return testPort(func(addr string) (func() error, error) {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return nil, err
		}
		return c.Close, nil
	}, func(addr string) (func() error, error) {
		c, err := net.ListenPacket("udp4", addr)
		if err != nil {
			return nil, err
		}
		return c.Close, nil
	})
}

// testPort walks the tests' range until a port can be bound on the
// wildcard address, on loopback, and by the family-specific bind as well.
func testPort(dual, single func(addr string) (close func() error, err error)) (int, error) {
	var lastErr error
	for try := 0; try < testPortSpan; try++ {
		port := testPortBase + int(testPortNext.Add(1))%testPortSpan
		free, err := bindsFree(port, dual, single)
		if free {
			return port, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	return 0, lastErr
}

// bindsFree reports whether port can be bound on the wildcard address, on
// loopback, and on the wildcard by the family-specific bind.
func bindsFree(port int, dual, single func(addr string) (close func() error, err error)) (bool, error) {
	probes := []struct {
		bind func(addr string) (func() error, error)
		addr string
	}{
		{dual, ":" + itoa(port)},
		{single, ":" + itoa(port)},
		{single, "127.0.0.1:" + itoa(port)},
	}
	for _, p := range probes {
		close, err := p.bind(p.addr)
		if err != nil {
			return false, err
		}
		if err := close(); err != nil {
			return false, err
		}
	}
	return true, nil
}

// atoiOr parses a port, returning def when it does not parse.
func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// waitActive polls a rule's active count until it reaches want, so a test
// sees a counter settle without hanging when it never does: the decrement
// runs in the goroutine that served the connection, which the client can
// outrun by finishing its read first.
func waitActive(t *testing.T, e *Local, mappingID string, want int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	var last int
	for {
		found := false
		for _, r := range e.Rules() {
			if r.MappingID != mappingID {
				continue
			}
			found, last = true, r.Active
			if r.Active == want {
				return
			}
		}
		if !found {
			t.Fatalf("rule %q not found", mappingID)
		}
		if time.Now().After(deadline) {
			t.Fatalf("rule %q active = %d, want %d (waited %v)", mappingID, last, want, within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
