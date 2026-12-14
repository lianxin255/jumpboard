package engine

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lianxin255/jumpboard/internal/model"
)

// TCP forwarder: one listener per mapping, a two-way copy per connection.

// forwarder is a running rule of any kind. Its Close must be idempotent,
// must return promptly, and must leave nothing writing to a shared
// resource (the access log) once it has: Stop closes the log after the
// forwarders.
type forwarder interface {
	Close() error
	// stats reports the counters the UI shows. mappingID names the rule
	// asked about: an HTTP port serves several rules and counts each one's
	// bytes apart, while a stream listener serves one rule and ignores the
	// name.
	stats(mappingID string) ruleStats
}

// ruleStats is what a forwarder reports about the rule it serves.
type ruleStats struct {
	connections int64
	active      int
	// bytesIn and bytesOut are the body or payload bytes the rule moved,
	// clients in and back out again.
	bytesIn  int64
	bytesOut int64
	// lastCloseAt is when the rule's latest connection ended; lastErrAt
	// and lastErr its latest failure. Zero values mean "not yet".
	lastCloseAt time.Time
	lastErrAt   time.Time
	lastErr     string
}

// connectionSnapshot reads the active count before the total. Admission
// increments the total first, so this order cannot put a new active
// connection in a snapshot whose total was read before that connection.
func connectionSnapshot(active func() int, total func() int64) (int, int64) {
	activeCount := active()
	return activeCount, total()
}

// trafficSnapshot reads bytes before the connection counts. A connection is
// counted before it moves bytes, so bytes in a snapshot always belong to a
// connection the same snapshot has already counted.
func trafficSnapshot(bytes func() (int64, int64), active func() int, total func() int64) ruleStats {
	bytesIn, bytesOut := bytes()
	activeCount, connections := connectionSnapshot(active, total)
	return ruleStats{bytesIn: bytesIn, bytesOut: bytesOut, active: activeCount, connections: connections}
}

// ruleTraffic counts traffic for one stream listener or one HTTP route.
// Retargeting a stream keeps these counters with the listening socket.
type ruleTraffic struct {
	in, out   atomic.Int64
	conns     atomic.Int64
	active    atomic.Int32
	lastClose atomic.Int64
	lastErrAt atomic.Int64
	lastErr   atomic.Pointer[string]
	poke      func()
}

// Writers count a connection before its bytes. Read bytes first so a new
// connection cannot contribute bytes to a snapshot reporting zero connections.
func (r *ruleTraffic) stats(string) ruleStats {
	stats := trafficSnapshot(
		func() (int64, int64) { return r.in.Load(), r.out.Load() },
		func() int { return int(r.active.Load()) },
		func() int64 { return r.conns.Load() },
	)
	stats.lastCloseAt = time.Unix(0, r.lastClose.Load())
	stats.lastErrAt = time.Unix(0, r.lastErrAt.Load())
	stats.lastErr = ptrValue(r.lastErr.Load())
	return stats
}

// recordErr folds a refusal of the upstream into the rule's history: what
// went wrong and when. The last error is all the UI keeps.
func (r *ruleTraffic) recordErr(msg string) {
	r.lastErr.Store(&msg)
	r.lastErrAt.Store(time.Now().UnixNano())
	r.wake()
}

func (r *ruleTraffic) wake() {
	if r.poke != nil {
		r.poke()
	}
}

// ruleKey identifies what a listener is bound to and what it does, so that
// reapplying a spec keeps unchanged listeners open instead of bouncing
// them (which would drop live connections and briefly free a port).
//
// The upstream slot doubles as the whitelist fingerprint of the redirect
// listener: a redirect that keeps running after the list changes leaks the
// site to a client the user just removed.
type ruleKey struct {
	proto    model.Protocol
	listen   string
	upstream string
}

// tcpForwarder accepts connections on a port and pipes them to an upstream.
//
// The upstream is mutable so that pointing a rule at a different backend
// changes it in place: closing and reopening the listener would drop every
// live connection and, while the old one still holds the port, fail to bind
// at all.
type tcpForwarder struct {
	ln net.Listener
	// upstream is read per connection and swapped by setUpstream.
	upstream atomic.Pointer[string]
	idle     time.Duration
	ruleTraffic
	closing atomic.Bool
	wg      sync.WaitGroup
	// access logs each connection, as nginx's stream access_log does.
	access *accessLog
	// whitelist limits which clients may connect, the same filter the HTTP
	// path applies. Without it a TCP rule — SSH, RDP, MySQL — would answer
	// every address even when the whitelist is on, which is the opposite of
	// what the setting promises. It is swapped in place by setWhitelist, so
	// a changed list reaches a rule that keeps its listener.
	whitelist atomic.Pointer[[]*net.IPNet]

	// mu guards live: the pipes running now, closable from Close.
	mu   sync.Mutex
	live map[*tcpPipe]struct{}
}

func newTCPForwarder(listenAddr, upstream string, idle time.Duration, access *accessLog, whitelist []*net.IPNet, poke func()) (*tcpForwarder, error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	f := &tcpForwarder{ln: ln, idle: idle, access: access, ruleTraffic: ruleTraffic{poke: poke}, live: map[*tcpPipe]struct{}{}}
	f.whitelist.Store(&whitelist)
	f.upstream.Store(&upstream)
	f.wg.Add(1)
	go f.serve()
	return f, nil
}

// setUpstream points the rule at a new backend without touching the
// listener, so the port stays bound and live connections keep running.
func (f *tcpForwarder) setUpstream(upstream string) { f.upstream.Store(&upstream) }

// setWhitelist swaps the address filter without touching the listener, so
// a list the user just changed reaches the rule at once.
func (f *tcpForwarder) setWhitelist(list []*net.IPNet) { f.whitelist.Store(&list) }

func (f *tcpForwarder) target() string { return *f.upstream.Load() }

func (f *tcpForwarder) serve() {
	defer f.wg.Done()
	for {
		client, err := f.ln.Accept()
		if err != nil {
			if f.closing.Load() {
				return
			}
			// A transient accept error (too many files) should not kill
			// the rule; a closing listener must.
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if f.closing.Load() {
				return
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		// The address filter applies to a plain port forward too: a
		// whitelist that skipped TCP would leave the sensitive rules
		// open while the web ones are closed. A refused client is not
		// a served one, so it never reaches the counters.
		if !allowed(*f.whitelist.Load(), client.RemoteAddr().String()) {
			_ = client.Close()
			continue
		}
		p := &tcpPipe{client: client, upstream: f.target(), idle: f.idle,
			in: &f.in, out: &f.out}
		f.mu.Lock()
		if f.closing.Load() {
			f.mu.Unlock()
			_ = client.Close()
			continue
		}
		f.live[p] = struct{}{}
		f.mu.Unlock()
		f.conns.Add(1)
		f.active.Add(1)
		f.wake()
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			defer f.active.Add(-1)
			start := time.Now()
			err := p.run()
			f.mu.Lock()
			delete(f.live, p)
			f.mu.Unlock()
			f.pipeDone(err)
			if f.access != nil {
				f.access.writeStream(client.RemoteAddr().String(), p.upstream, time.Since(start))
			}
		}()
	}
}

// pipeDone folds a finished pipe into the rule's history: when it ended,
// and — when the upstream could not be reached at all — why. It wakes the
// watcher so the table hears about the disconnect at once.
func (f *tcpForwarder) pipeDone(dialErr error) {
	now := time.Now().UnixNano()
	if dialErr != nil {
		msg := "上游连接失败：" + dialErr.Error()
		f.lastErr.Store(&msg)
		f.lastErrAt.Store(now)
	}
	f.lastClose.Store(now)
	f.wake()
}

func (f *tcpForwarder) Close() error {
	if f.closing.Swap(true) {
		return nil
	}
	err := f.ln.Close()
	// Cut the live pipes before waiting: a forwarded SSH session has no
	// reason to end on its own, and waiting for it would hang the app's
	// quit.
	f.mu.Lock()
	for p := range f.live {
		p.Close()
	}
	f.mu.Unlock()
	f.wg.Wait()
	return err
}

// tcpPipe owns one forwarded connection pair.
//
// The upstream end appears mid-run, when the dial completes, and Close may
// come first: both ends are tracked so that nothing is left dialing or
// copying after the forwarder is closed.
type tcpPipe struct {
	client   net.Conn
	upstream string
	idle     time.Duration
	// in and out are the rule's counters: what this pipe reads from the
	// client counts as traffic in, what it reads from the upstream as
	// traffic out.
	in  *atomic.Int64
	out *atomic.Int64

	mu     sync.Mutex
	server net.Conn
	closed bool
}

func (p *tcpPipe) Close() {
	p.mu.Lock()
	p.closed = true
	server := p.server
	p.mu.Unlock()
	_ = p.client.Close()
	if server != nil {
		_ = server.Close()
	}
}

// run connects the client to the upstream and copies both ways until
// either side closes. It reports the dial error itself, the only failure
// that belongs to the rule rather than to a connection that simply ended.
func (p *tcpPipe) run() error {
	defer p.client.Close()
	server, err := net.DialTimeout("tcp", p.upstream, 10*time.Second)
	if err != nil {
		return err
	}
	p.mu.Lock()
	abandoned := p.closed
	if !abandoned {
		p.server = server
	}
	p.mu.Unlock()
	if abandoned {
		// The forwarder closed while the dial was in flight.
		_ = server.Close()
		return nil
	}
	defer server.Close()

	done := make(chan struct{}, 2)
	copyHalf := func(dst, src net.Conn, counter *atomic.Int64) {
		buf := make([]byte, 32<<10)
		for {
			// Only the read side carries the idle deadline, renewed each
			// round. A one-shot deadline set when the connection opened
			// would cut off an SSH or database session that is alive but
			// quiet — the deadline should expire on silence, not on age.
			if p.idle > 0 {
				_ = src.SetReadDeadline(time.Now().Add(p.idle))
			}
			n, err := src.Read(buf)
			if n > 0 {
				counter.Add(int64(n))
				if _, werr := dst.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		// Half-close so that a client which shut down its sending side
		// still receives the upstream's answer.
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go copyHalf(server, p.client, p.in)
	go copyHalf(p.client, server, p.out)
	<-done
	<-done
	return nil
}

// listenAddr turns a port into the address a rule listens on.
func listenAddr(port int) string { return fmt.Sprintf(":%d", port) }
