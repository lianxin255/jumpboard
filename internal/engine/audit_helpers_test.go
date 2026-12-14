package engine

// What the audit properties share: whitelist_prop_test.go (4ed5662),
// host_prop_test.go (9514c09) and rules_status_prop_test.go (505e29f).
// Each is also run on the code before its fix, through go test -overlay,
// so this file sticks to the standard library, rapid, helpers_test.go and
// the engine's public API: none of the other property files, which were
// written after those commits.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"syscall"
	"time"

	"pgregory.net/rapid"
)

// auditStarved is propStarved (apply_prop_test.go) for a bare error,
// written again because that file did not exist at those commits.
func auditStarved(err error) bool {
	for _, errno := range propStarvedErrnos {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}

// auditTCPPorts returns n ports of the tests' range, no two alike.
func auditTCPPorts(t *rapid.T, n int) []int {
	t.Helper()
	ports := make([]int, 0, n)
	for len(ports) < n {
		port, err := testTCPPort()
		if err != nil {
			t.Fatalf("no free test port: %v", err)
		}
		if !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	return ports
}

// auditRun runs scenario on a fresh engine with n ports of the tests'
// range, and stops the engine once the scenario returns. A port can be
// taken between its probe and the engine's bind — this machine runs
// several suites at once — so a scenario that failed for that reason is
// run again on other ports, five times at most, as propFirstApply does.
// Any other error is a finding and fails the property where it happened.
func auditRun(t *rapid.T, n int, scenario func(e *Local, ports []int) error) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		ports := auditTCPPorts(t, n)
		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })
		err := scenario(e, ports)
		_ = e.Stop()
		if err == nil {
			return
		}
		if !auditStarved(err) {
			t.Fatalf("%v", err)
		}
		lastErr = err
	}
	t.Fatalf("the scenario lost its port between the probe and the bind 5 times in a row: %v", lastErr)
}

// auditUpstream listens on a loopback port and hands every connection to
// handle, which owns the connection until it returns. The listener closes
// when the property exits.
func auditUpstream(t *rapid.T, handle func(c net.Conn)) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for an upstream: %v", err)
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
				handle(c)
			}()
		}
	}()
	return "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
}

// auditMarkerUpstream writes marker to every client that reaches it.
func auditMarkerUpstream(t *rapid.T, marker string) (host string, port int) {
	t.Helper()
	return auditUpstream(t, func(c net.Conn) { _, _ = io.WriteString(c, marker) })
}

// auditEchoUpstream answers every datagram with the same bytes.
func auditEchoUpstream(t *rapid.T) (host string, port int) {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for a UDP upstream: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteTo(buf[:n], from)
		}
	}()
	return "127.0.0.1", c.LocalAddr().(*net.UDPAddr).Port
}

// auditRequest is one request as an upstream read it off the wire.
type auditRequest struct {
	host   string
	header http.Header
}

// auditRecorder is a recording upstream's log of what reached it.
type auditRecorder struct {
	mu   sync.Mutex
	seen []auditRequest
}

// last is the newest request the upstream read.
func (r *auditRecorder) last(t *rapid.T) auditRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seen) == 0 {
		t.Fatalf("the upstream received no request")
	}
	return r.seen[len(r.seen)-1]
}

// auditRecordingUpstream answers every request with body and logs it.
func auditRecordingUpstream(t *rapid.T, rec *auditRecorder, body string) (host string, port int) {
	t.Helper()
	return auditUpstream(t, func(c net.Conn) {
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			return
		}
		rec.mu.Lock()
		rec.seen = append(rec.seen, auditRequest{host: req.Host, header: req.Header.Clone()})
		rec.mu.Unlock()
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: "+
			itoa(len(body))+"\r\nConnection: close\r\n\r\n"+body)
	})
}

// auditTCPReachable reports whether a client on 127.0.0.1 gets bytes back
// from port: a served one receives what the upstream wrote, a refused one
// is accepted and closed without a byte, so its read ends at once.
func auditTCPReachable(port int) (bool, error) {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(port)), 3*time.Second)
	if err != nil {
		return false, fmt.Errorf("dial :%d: %w", port, err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := c.Read(make([]byte, 64))
	if n > 0 {
		return true, nil
	}
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		return false, nil
	}
	if err == nil {
		return false, fmt.Errorf("read :%d: no bytes and no end of the stream", port)
	}
	return false, fmt.Errorf("read :%d: %w", port, err)
}

// auditUDPReachable reports whether a datagram from 127.0.0.1 comes back
// from port within wait: a served one is echoed back, a refused one is
// dropped, so nothing arrives before the deadline.
func auditUDPReachable(port int, wait time.Duration) (bool, error) {
	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return false, fmt.Errorf("dial udp :%d: %w", port, err)
	}
	defer c.Close()
	payload := []byte("jumpboard")
	if _, err := c.Write(payload); err != nil {
		return false, fmt.Errorf("send to udp :%d: %w", port, err)
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, len(payload))
	n, err := c.Read(buf)
	if n == len(payload) {
		return true, nil
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false, nil
	}
	return false, fmt.Errorf("read udp :%d: %w", port, err)
}

// auditAsk puts every question at once, so questions whose answer is
// "nothing arrives" cost one deadline between them rather than one each.
// The questions run off the test's goroutine and must not fail the test:
// an answer one of them could not get comes back as an error.
func auditAsk(questions []func() (bool, error)) ([]bool, error) {
	answers := make([]bool, len(questions))
	errs := make([]error, len(questions))
	var wg sync.WaitGroup
	for i, q := range questions {
		wg.Add(1)
		go func(i int, q func() (bool, error)) {
			defer wg.Done()
			answers[i], errs[i] = q()
		}(i, q)
	}
	wg.Wait()
	return answers, errors.Join(errs...)
}

// auditAdmits reads a whitelist as it is written: no entries admit
// everyone, otherwise an address passes when an entry is its address or a
// network holding it. It uses the standard library alone, so it is the
// whitelist's word against the engine's.
func auditAdmits(entries []string, ip net.IP) bool {
	if len(entries) == 0 {
		return true
	}
	for _, entry := range entries {
		if _, network, err := net.ParseCIDR(entry); err == nil && network.Contains(ip) {
			return true
		}
		if listed := net.ParseIP(entry); listed != nil && listed.Equal(ip) {
			return true
		}
	}
	return false
}

// auditGet fetches url with host as the Host header and returns the
// status and the body. It keeps no connection to the engine's port.
func auditGet(url, host string) (status int, body string, err error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	req.Host = host
	transport := &http.Transport{DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(raw), nil
}
