package engine

import (
	"net"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/model"
)

// This file is the reproduction of one audit finding: a whitelist change
// must reach a stream rule that is already running.

// markerServer answers every connection with its own name.
func markerServer(t *testing.T, name string) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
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
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = ln.Close() }
}

// dialMarker returns which upstream a port leads to.
func dialMarker(t *testing.T, port int) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), time.Second)
	if err != nil {
		t.Fatalf("dial :%d: %v", port, err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 8)
	n, _ := c.Read(buf)
	return string(buf[:n])
}

// udpEchoServer answers every datagram with what it carried.
func udpEchoServer(t *testing.T) (int, func()) {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteTo(buf[:n], from)
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).Port, func() { _ = c.Close() }
}

// udpEcho sends one datagram through a port and returns what came back.
func udpEcho(t *testing.T, port int) string {
	t.Helper()
	c, err := net.DialTimeout("udp", "127.0.0.1:"+itoa(port), time.Second)
	if err != nil {
		t.Fatalf("dial udp :%d: %v", port, err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
	if _, err := c.Write([]byte("x")); err != nil {
		return ""
	}
	buf := make([]byte, 8)
	n, err := c.Read(buf)
	if err != nil {
		return ""
	}
	return string(buf[:n])
}

// TestWhitelistChangeReachesRunningStreamRule checks that turning the
// whitelist on, tightening it or turning it off takes effect on a TCP or
// UDP rule that is already running. An unchanged rule keeps its listener,
// and the filter was handed to the listener when it was created.
func TestWhitelistChangeReachesRunningStreamRule(t *testing.T) {
	tcpRule := func(listen, up int) model.Mapping {
		return model.Mapping{ID: "1", Name: "tcp", Protocol: model.TCP, Enabled: true,
			ListenPort: listen, UpstreamHost: "127.0.0.1", UpstreamPort: up}
	}
	udpRule := func(listen, up int) model.Mapping {
		return model.Mapping{ID: "1", Name: "udp", Protocol: model.UDP, Enabled: true,
			ListenPort: listen, UpstreamHost: "127.0.0.1", UpstreamPort: up}
	}

	t.Run("tcp tighten", func(t *testing.T) {
		up, stop := markerServer(t, "A")
		defer stop()
		listen := freePort(t)
		e := NewLocal()
		defer e.Stop()
		if _, err := e.Apply(Spec{Mappings: []model.Mapping{tcpRule(listen, up)}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Apply(Spec{WhitelistIPs: []string{"10.9.9.9"},
			Mappings: []model.Mapping{tcpRule(listen, up)}}); err != nil {
			t.Fatal(err)
		}
		if got := dialMarker(t, listen); got != "" {
			t.Errorf("after tightening the whitelist the rule still forwarded to %q", got)
		}
	})

	t.Run("tcp loosen", func(t *testing.T) {
		up, stop := markerServer(t, "A")
		defer stop()
		listen := freePort(t)
		e := NewLocal()
		defer e.Stop()
		if _, err := e.Apply(Spec{WhitelistIPs: []string{"10.9.9.9"},
			Mappings: []model.Mapping{tcpRule(listen, up)}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Apply(Spec{Mappings: []model.Mapping{tcpRule(listen, up)}}); err != nil {
			t.Fatal(err)
		}
		if got := dialMarker(t, listen); got != "A" {
			t.Errorf("after turning the whitelist off the rule answered %q, want A", got)
		}
	})

	t.Run("udp tighten", func(t *testing.T) {
		up, stop := udpEchoServer(t)
		defer stop()
		listen := freeUDPPort(t)
		e := NewLocal()
		defer e.Stop()
		if _, err := e.Apply(Spec{Mappings: []model.Mapping{udpRule(listen, up)}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Apply(Spec{WhitelistIPs: []string{"10.9.9.9"},
			Mappings: []model.Mapping{udpRule(listen, up)}}); err != nil {
			t.Fatal(err)
		}
		if got := udpEcho(t, listen); got != "" {
			t.Errorf("after tightening the whitelist the rule still forwarded %q", got)
		}
	})
}
