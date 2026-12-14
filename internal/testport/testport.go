// Package testport hands out listening ports to tests.
package testport

import (
	"math/rand/v2"
	"net"
	"strconv"
	"sync/atomic"
)

// base and span keep the tests' ports below the ephemeral range every
// platform draws outbound connections from (Linux 32768, macOS 49152).
//
// A bind of ":0" cannot pick these: it hands back a port from that same
// pool, and the tests dial as much as they listen, so an outbound
// connection can claim the port in the gap between the probe closing and
// Apply binding it. On a machine whose pool is busy the apply then dies
// with "address already in use" — a fact about the machine, not the
// engine.
const (
	base = 21000
	span = 9000
)

// next is the offset of the port after the last one handed out. It starts
// at a random point so test binaries running side by side do not all open
// on the same port.
var next atomic.Int32

func init() { next.Store(rand.Int32N(span)) }

// Bind opens addr and returns a function that closes what it opened.
type Bind func(addr string) (close func() error, err error)

// TCP returns a TCP port in the tests' range that nothing listens on right
// now.
//
// Three probes, because on a dual-stack machine (v6only=0) each one misses
// what the others catch. A bind of "tcp" ":port" lands on the IPv6 wildcard
// and succeeds while another program holds "0.0.0.0:port"; the kernel then
// sends every IPv4 connection to that other program, and the engine reports
// a listening rule that never sees a client. A bind of "tcp4" misses the
// opposite case: a program holding "[::]:port" alone, which leaves the
// engine's own dual-stack bind nowhere to go. Loopback is the address the
// tests dial, and is free or not independently of the wildcards.
func TCP() (int, error) {
	return pick(func(addr string) (func() error, error) {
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

// UDP is TCP for UDP, whose namespaces are separate.
func UDP() (int, error) {
	return pick(func(addr string) (func() error, error) {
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

// pick walks the tests' range until a port can be bound on the wildcard
// address, on loopback, and by the family-specific bind as well.
func pick(dual, single Bind) (int, error) {
	var lastErr error
	for range span {
		port := base + int(next.Add(1))%span
		free, err := BindsFree(port, dual, single)
		if free {
			return port, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	return 0, lastErr
}

// BindsFree reports whether port can be bound on the wildcard address, on
// loopback, and on the wildcard by the family-specific bind.
func BindsFree(port int, dual, single Bind) (bool, error) {
	probes := []struct {
		bind Bind
		addr string
	}{
		{dual, ":" + strconv.Itoa(port)},
		{single, ":" + strconv.Itoa(port)},
		{single, "127.0.0.1:" + strconv.Itoa(port)},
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
