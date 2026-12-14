package engine

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// The whitelist limits every rule, not only the web ones: a TCP forward —
// SSH, RDP, MySQL — and a UDP forward must refuse an address the list
// leaves out exactly as an HTTP route does, and a refused client must not
// be counted as served. security_test.go pins one TCP rule and one
// direction; whitelist_prop_test.go asks a changed list of rules that were
// already running. This property is the other axis: any number of TCP, UDP
// and HTTP rules side by side, under a list that is off, covers loopback or
// leaves it out, each probed more than once, and then the same rules under
// the opposite list, which must reach them at once because setWhitelist
// swaps the filter in place.
//
// A client of this test is always on 127.0.0.1, the only address a local
// test can speak from, so "covers" and "leaves out" are decided for that
// one address. The lines around it are still varied — bare addresses, CIDR
// blocks with and without host bits, IPv6, lines that do not parse — so the
// lists exercise the parser rather than one hand-written line.

// streamUDPPayload is what a UDP probe sends and what its echo upstream
// returns, so the same bytes are counted in and out.
const streamUDPPayload = "jumpboard-udp"

// streamTCPPayload is what a TCP probe sends.
const streamTCPPayload = "ping\n"

// streamUDPRefusedWait is how long a UDP probe waits for an answer before
// it believes the datagram was dropped. A dropped datagram reports nothing
// at all, so the wait is the only way to tell "refused" from "not yet";
// every probe of a phase runs at once, so a refusal costs one wait for the
// whole phase.
const streamUDPRefusedWait = 200 * time.Millisecond

// streamOpenWait is the deadline a probe gets when the list admits
// loopback. It is only reached when something is wrong.
const streamOpenWait = 3 * time.Second

// streamSettle is how long the counters are left alone after the last
// probe before a refusal is judged. A served probe's counters are written
// before its answer reaches the client, except a UDP datagram's bytesIn,
// which is added just after the write to the upstream; the settle covers
// that tail.
const streamSettle = 50 * time.Millisecond

// streamEntry is one line of a whitelist with the verdict the reference
// model gives it: parsed is whether the engine's parser keeps the line at
// all, admits whether the line lets a client on 127.0.0.1 through.
type streamEntry struct {
	text   string
	parsed bool
	admits bool
}

// streamEntryOf reads one line the way the engine does, with the standard
// library alone: a CIDR block or a bare address, and nothing else.
func streamEntryOf(text string) streamEntry {
	return streamEntry{
		text:   text,
		parsed: streamParses(text),
		admits: auditAdmits([]string{text}, net.IPv4(127, 0, 0, 1)),
	}
}

// streamParses reports whether parseWhitelist keeps the line: a CIDR block
// or a bare address. A line that fails both is dropped, so a list made only
// of such lines is empty — and an empty whitelist admits everyone. That is
// why a list meant to refuse loopback always carries a line that parses.
func streamParses(entry string) bool {
	if _, _, err := net.ParseCIDR(entry); err == nil {
		return true
	}
	return net.ParseIP(entry) != nil
}

// streamEntryGen is one line of a whitelist among the forms a user writes:
// the loopback address bare, as a /32, inside a block that holds it and
// inside one that does not, an IPv6 loopback, addresses that have nothing
// to do with this machine, and lines that do not parse at all.
var streamEntryGen = rapid.Custom(func(dt *rapid.T) streamEntry {
	a := rapid.IntRange(0, 255).Draw(dt, "octetA")
	b := rapid.IntRange(0, 255).Draw(dt, "octetB")
	c := rapid.IntRange(0, 255).Draw(dt, "octetC")
	switch rapid.IntRange(0, 18).Draw(dt, "form") {
	case 0:
		return streamEntryOf("127.0.0.1")
	case 1:
		return streamEntryOf("127.0.0.1/32")
	case 2:
		return streamEntryOf("127.0.0.0/8")
	case 3:
		return streamEntryOf("127.0.0.0/24")
	case 4:
		// Host bits inside a shorter prefix still name the client's network.
		return streamEntryOf("127.0.0.1/24")
	case 5:
		return streamEntryOf("0.0.0.0/0")
	case 6:
		return streamEntryOf("127.0.0.1/0")
	case 7:
		return streamEntryOf(fmt.Sprintf("127.%d.0.0/16", a))
	case 8:
		return streamEntryOf(fmt.Sprintf("127.0.0.%d", c))
	case 9:
		return streamEntryOf(fmt.Sprintf("10.%d.%d.%d", a, b, c))
	case 10:
		return streamEntryOf(fmt.Sprintf("10.%d.0.0/16", a))
	case 11:
		return streamEntryOf(fmt.Sprintf("192.0.2.%d/24", c))
	case 12:
		return streamEntryOf("::1")
	case 13:
		return streamEntryOf("2001:db8::1")
	case 14:
		return streamEntryOf("")
	case 15:
		return streamEntryOf("not-an-ip")
	case 16:
		return streamEntryOf("999.1.1.1")
	case 17:
		return streamEntryOf("127.0.0.1/33")
	default:
		return streamEntryOf(" 127.0.0.1")
	}
})

// streamWhitelist builds the list of one phase. "off" is no whitelist at
// all. "covering" carries a line that admits 127.0.0.1. "closed" carries
// none that does and at least one that parses, so it can never degenerate
// into the empty list that admits everyone. Both may mix in addresses that
// have nothing to do with loopback and lines that do not parse.
func streamWhitelist(t *rapid.T, mode string) []string {
	t.Helper()
	if mode == "off" {
		return nil
	}
	var entries []streamEntry
	for _, entry := range rapid.SliceOfN(streamEntryGen, 0, 3).Draw(t, "entries") {
		if mode == "closed" && entry.admits {
			continue // a line that admits loopback would make the list cover it
		}
		entries = append(entries, entry)
	}
	// The line that decides the mode is drawn from the forms that can
	// express it, so the list never depends on a line the parser drops.
	for {
		entry := streamEntryGen.Draw(t, "decider")
		if mode == "covering" && !entry.admits {
			continue
		}
		if mode == "closed" && (!entry.parsed || entry.admits) {
			continue
		}
		entries = append(entries, entry)
		break
	}
	for i := len(entries) - 1; i > 0; i-- {
		j := rapid.IntRange(0, i).Draw(t, "shuffle")
		entries[i], entries[j] = entries[j], entries[i]
	}
	out := make([]string, 0, len(entries))
	parsed, admits := 0, false
	for _, entry := range entries {
		out = append(out, entry.text)
		if entry.parsed {
			parsed++
		}
		admits = admits || entry.admits
	}
	// The reference model must read the list the way the mode says, or the
	// property would be asking about something else.
	if mode == "covering" && !admits {
		t.Fatalf("the whitelist %q was meant to cover 127.0.0.1 and does not", out)
	}
	if mode == "closed" && (admits || parsed == 0) {
		t.Fatalf("the whitelist %q was meant to leave 127.0.0.1 out and does not (admits=%t, parsed=%d)", out, admits, parsed)
	}
	return out
}

// streamRule is one rule of the scenario — a stream forward or the HTTP
// control — with the upstream that answers it and how many probes it gets.
type streamRule struct {
	id     string
	proto  model.Protocol
	marker string
	sends  int
	upHost string
	upPort int
	port   int
}

// streamPhase is one whitelist the rules run under.
type streamPhase struct {
	mode    string
	entries []string
}

// streamCounters is what the table says about one rule.
type streamCounters struct {
	connections int64
	bytesIn     int64
	bytesOut    int64
	// lastErr is the rule's latest upstream failure, empty until one.
	lastErr string
}

// streamSnapshot reads every rule's counters from the table.
func streamSnapshot(t *rapid.T, e *Local, rules []streamRule) map[string]streamCounters {
	t.Helper()
	out := map[string]streamCounters{}
	for _, row := range e.Rules() {
		out[row.MappingID] = streamCounters{connections: row.Connections, bytesIn: row.BytesIn, bytesOut: row.BytesOut, lastErr: row.LastErr}
	}
	for _, rule := range rules {
		if _, ok := out[rule.id]; !ok {
			t.Fatalf("rule %q is missing from the table", rule.id)
		}
	}
	return out
}

// streamTraffic is what one probe moves: the bytes the client sends and
// the bytes the upstream answers with.
func streamTraffic(rule streamRule) (in, out int64) {
	switch rule.proto {
	case model.TCP:
		return int64(len(streamTCPPayload)), int64(len(rule.marker))
	case model.UDP:
		return int64(len(streamUDPPayload)), int64(len(streamUDPPayload))
	default:
		// A GET carries no body; the rule's traffic is the response.
		return 0, int64(len(rule.marker))
	}
}

// streamMinConns is how many connections a served probe must add to the
// rule's count. Every probe of a TCP rule and every HTTP request is one
// connection. A UDP probe is one session, keyed by the client's address,
// and the OS may hand a closed socket's port to the next probe, which then
// reuses the session; a UDP rule is therefore held to one.
func streamMinConns(rule streamRule) int {
	if rule.proto == model.UDP {
		return 1
	}
	return rule.sends
}

// streamMarkerUpstream writes marker to every client that reaches it, once
// it has read the probe's line. auditMarkerUpstream answers without reading,
// and that close is not graceful everywhere: a socket closed while the
// client's bytes still sit unread in its receive buffer is reset by the
// Windows stack rather than shut down, and a reset throws away the answer
// that was queued behind those bytes at the forwarder — a served probe would
// read an empty stream, once in so often. Reading first keeps the close
// graceful on every platform.
func streamMarkerUpstream(t *rapid.T, marker string) (host string, port int) {
	t.Helper()
	return auditUpstream(t, func(c net.Conn) {
		_ = c.SetReadDeadline(time.Now().Add(streamOpenWait))
		_, _ = io.ReadFull(c, make([]byte, len(streamTCPPayload)))
		_, _ = io.WriteString(c, marker)
	})
}

// streamProbeOnce sends one probe and reports whether the upstream's
// answer came back.
func streamProbeOnce(rule streamRule, open bool) (bool, error) {
	switch rule.proto {
	case model.TCP:
		return streamProbeTCP(rule, open)
	case model.UDP:
		return streamProbeUDP(rule, open)
	default:
		return streamProbeHTTP(rule)
	}
}

// streamProbeTCP reports whether the upstream's marker comes back through
// the forwarded port. A refused client is accepted and closed without a
// byte, so its read ends at once. Under a list that admits loopback the same
// end is a missing answer, so the error then says how far the probe got and
// how long each stage took: a dial or a write that failed, or a read that
// ended empty — at once, or only at the deadline.
func streamProbeTCP(rule streamRule, open bool) (bool, error) {
	start := time.Now()
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(rule.port)), 3*time.Second)
	if err != nil {
		return false, fmt.Errorf("dial: %w", err)
	}
	defer c.Close()
	dial := time.Since(start)
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(c, streamTCPPayload); err != nil {
		return false, fmt.Errorf("write: %w", err)
	}
	readStart := time.Now()
	got := make([]byte, 0, len(rule.marker))
	chunk := make([]byte, 64)
	var readErr error
	for len(got) < len(rule.marker) {
		n, err := c.Read(chunk)
		got = append(got, chunk[:n]...)
		if err != nil {
			readErr = err
			break
		}
	}
	if len(got) > 0 {
		if string(got) != rule.marker {
			return false, fmt.Errorf("the upstream answered %q, want %q", got, rule.marker)
		}
		return true, nil
	}
	if !open {
		return false, nil
	}
	return false, fmt.Errorf("no answer: dial %v, write %v, read %v, then %w",
		dial, readStart.Sub(start)-dial, time.Since(readStart), readErr)
}

// streamProbeUDP reports whether a datagram comes back through the
// forwarded port. A refused datagram is dropped, so nothing arrives before
// the deadline.
func streamProbeUDP(rule streamRule, open bool) (bool, error) {
	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: rule.port})
	if err != nil {
		return false, fmt.Errorf("dial: %w", err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(streamUDPPayload)); err != nil {
		return false, fmt.Errorf("write: %w", err)
	}
	wait := streamUDPRefusedWait
	if open {
		wait = streamOpenWait
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if n > 0 {
		if string(buf[:n]) != streamUDPPayload {
			return false, fmt.Errorf("the upstream answered %q, want %q", buf[:n], streamUDPPayload)
		}
		return true, nil
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false, nil
	}
	return false, fmt.Errorf("read: %w", err)
}

// streamProbeHTTP reports whether the HTTP route answers with the
// upstream's body. A refused client gets the router's 403 and never
// reaches the upstream.
func streamProbeHTTP(rule streamRule) (bool, error) {
	status, body, err := auditGet("http://127.0.0.1:"+itoa(rule.port)+"/", "127.0.0.1")
	if err != nil {
		return false, fmt.Errorf("get: %w", err)
	}
	if status == http.StatusForbidden {
		return false, nil
	}
	if status == http.StatusOK && body == rule.marker {
		return true, nil
	}
	return false, fmt.Errorf("status %d, body %q", status, body)
}

// streamAskAll puts every probe of every rule at once, so the refused UDP
// probes of a phase share one deadline instead of paying one each.
func streamAskAll(rules []streamRule, open bool) ([]int, error) {
	type probe struct {
		rule, send int
	}
	var probes []probe
	for i, rule := range rules {
		for send := 1; send <= rule.sends; send++ {
			probes = append(probes, probe{rule: i, send: send})
		}
	}
	answered := make([]bool, len(probes))
	errs := make([]error, len(probes))
	var wg sync.WaitGroup
	for j, p := range probes {
		wg.Add(1)
		go func(j int, p probe) {
			defer wg.Done()
			rule := rules[p.rule]
			ok, err := streamProbeOnce(rule, open)
			if err != nil {
				errs[j] = fmt.Errorf("%s (%s, port %d), probe %d of %d: %w", rule.id, rule.proto, rule.port, p.send, rule.sends, err)
				return
			}
			answered[j] = ok
		}(j, p)
	}
	wg.Wait()
	counts := make([]int, len(rules))
	for j, p := range probes {
		if answered[j] {
			counts[p.rule]++
		}
	}
	return counts, errors.Join(errs...)
}

// streamWaitCounters polls the table until every rule has counted the
// probes it was sent. A served probe's counters are written before its
// answer reaches the client, so this only covers the scheduling tail; a
// counter that never arrives is caught by the caller's exact check.
func streamWaitCounters(t *rapid.T, e *Local, rules []streamRule, before map[string]streamCounters) map[string]streamCounters {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		after := streamSnapshot(t, e, rules)
		settled := true
		for _, rule := range rules {
			wantIn, wantOut := streamTraffic(rule)
			if after[rule.id].connections < before[rule.id].connections+int64(streamMinConns(rule)) ||
				after[rule.id].bytesIn < before[rule.id].bytesIn+int64(rule.sends)*wantIn ||
				after[rule.id].bytesOut < before[rule.id].bytesOut+int64(rule.sends)*wantOut {
				settled = false
			}
		}
		if settled || time.Now().After(deadline) {
			return after
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// streamVerdict probes every rule under one whitelist and holds the answers
// and the counters against what the reference model says about the list.
func streamVerdict(t *rapid.T, e *Local, rules []streamRule, phase streamPhase) error {
	before := streamSnapshot(t, e, rules)
	answers, err := streamAskAll(rules, phase.mode != "closed")
	if phase.mode == "closed" {
		if err != nil {
			return err
		}
		time.Sleep(streamSettle)
		after := streamSnapshot(t, e, rules)
		return streamRefusedVerdict(rules, phase, answers, before, after)
	}
	after := streamWaitCounters(t, e, rules, before)
	// A short count is reported with the counters, which tell a refused
	// probe (counted by nothing) from an answered one whose reply was lost
	// (counted in full); what the probes themselves said is appended.
	if verr := streamServedVerdict(rules, phase, answers, before, after); verr != nil {
		if err != nil {
			return fmt.Errorf("%w; the probes said: %v", verr, err)
		}
		return verr
	}
	return err
}

// streamRefusedVerdict holds the answers and the counters of a phase whose
// list leaves loopback out: no rule may answer and no counter may move.
func streamRefusedVerdict(rules []streamRule, phase streamPhase, answers []int, before, after map[string]streamCounters) error {
	for i, rule := range rules {
		was, got := before[rule.id], after[rule.id]
		if answers[i] != 0 {
			return fmt.Errorf("%s (%s, port %d): %d of %d probes were answered under the whitelist %q, which leaves 127.0.0.1 out",
				rule.id, rule.proto, rule.port, answers[i], rule.sends, phase.entries)
		}
		if got != was {
			return fmt.Errorf("%s (%s, port %d): the refused probes moved the counters from %+v to %+v",
				rule.id, rule.proto, rule.port, was, got)
		}
	}
	return nil
}

// streamServedVerdict holds the answers and the counters of a phase whose
// list admits loopback: every probe answers and every byte is counted.
func streamServedVerdict(rules []streamRule, phase streamPhase, answers []int, before, after map[string]streamCounters) error {
	for i, rule := range rules {
		wantIn, wantOut := streamTraffic(rule)
		was, got := before[rule.id], after[rule.id]
		if answers[i] != rule.sends {
			return fmt.Errorf("%s (%s, port %d): %d of %d probes were answered under the whitelist %q, which admits 127.0.0.1; the counters moved by %+d connections, %+d bytes in, %+d bytes out, where %d served probes move +%d, +%d, +%d; the rule's last error is %q",
				rule.id, rule.proto, rule.port, answers[i], rule.sends, phase.entries,
				got.connections-was.connections, got.bytesIn-was.bytesIn, got.bytesOut-was.bytesOut,
				rule.sends, rule.sends, int64(rule.sends)*wantIn, int64(rule.sends)*wantOut, got.lastErr)
		}
		if got.connections < was.connections+int64(streamMinConns(rule)) || got.connections > was.connections+int64(rule.sends) {
			return fmt.Errorf("%s (%s, port %d): connections went from %d to %d after %d served probes, want %d or %d more",
				rule.id, rule.proto, rule.port, was.connections, got.connections, rule.sends, streamMinConns(rule), rule.sends)
		}
		if got.bytesIn != was.bytesIn+int64(rule.sends)*wantIn {
			return fmt.Errorf("%s (%s, port %d): bytesIn went from %d to %d after %d served probes, want %d more",
				rule.id, rule.proto, rule.port, was.bytesIn, got.bytesIn, rule.sends, int64(rule.sends)*wantIn)
		}
		if got.bytesOut != was.bytesOut+int64(rule.sends)*wantOut {
			return fmt.Errorf("%s (%s, port %d): bytesOut went from %d to %d after %d served probes, want %d more",
				rule.id, rule.proto, rule.port, was.bytesOut, got.bytesOut, rule.sends, int64(rule.sends)*wantOut)
		}
	}
	return nil
}

// errStreamPortLost marks an apply that failed because a port was taken
// between its probe and the bind. This machine runs several suites at once,
// so that is a fact about the machine; the scenario runs again on fresh
// ports, as propFirstApply does.
var errStreamPortLost = errors.New("a port was taken between its probe and the bind")

// streamRun runs scenario on a fresh engine with n ports of the tests'
// range and stops the engine once it returns. A port can be taken between
// its probe and the engine's bind, so a scenario that failed for that
// reason runs again on other ports, five times at most. Any other error is
// a finding and fails the property where it happened.
func streamRun(t *rapid.T, n int, scenario func(e *Local, ports []int) error) {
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
		if !errors.Is(err, errStreamPortLost) {
			t.Fatalf("%v", err)
		}
		lastErr = err
	}
	t.Fatalf("the scenario lost a port between its probe and the bind 5 times in a row: %v", lastErr)
}

// TestPropTheWhitelistGatesTCPAndUDPLikeHTTP：白名单对 TCP、UDP 和 HTTP
// 一视同仁。名单不含 127.0.0.1 时三种协议都拿不到上游应答，connections
// 和 bytes 也不动；名单关闭或含 127.0.0.1 时三种协议都通并且计数；名单
// 在运行中的规则上从「覆盖」改成「不覆盖」立即拒绝，反过来立即放行。
func TestPropTheWhitelistGatesTCPAndUDPLikeHTTP(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		total := rapid.IntRange(1, 4).Draw(t, "streamRules")
		tcpCount := rapid.IntRange(0, total).Draw(t, "tcpRules")
		udpCount := total - tcpCount

		rules := make([]streamRule, 0, total+1)
		for i := 0; i < tcpCount; i++ {
			marker := "upstream-tcp-" + itoa(i)
			host, port := streamMarkerUpstream(t, marker)
			rules = append(rules, streamRule{
				id: "tcp" + itoa(i), proto: model.TCP, marker: marker,
				sends:  rapid.IntRange(1, 3).Draw(t, "sends"+itoa(i)),
				upHost: host, upPort: port,
			})
		}
		for i := 0; i < udpCount; i++ {
			host, port := auditEchoUpstream(t)
			rules = append(rules, streamRule{
				id: "udp" + itoa(i), proto: model.UDP, marker: streamUDPPayload,
				sends:  rapid.IntRange(1, 3).Draw(t, "sends"+itoa(i)),
				upHost: host, upPort: port,
			})
		}
		webMarker := "upstream-web"
		webHost, webPort := auditRecordingUpstream(t, &auditRecorder{}, webMarker)
		rules = append(rules, streamRule{
			id: "web", proto: model.HTTP, marker: webMarker,
			sends:  rapid.IntRange(1, 3).Draw(t, "sendsWeb"),
			upHost: webHost, upPort: webPort,
		})

		// Three lists in a row: the first is whatever the user might have,
		// the second is always the one that refuses loopback unless the
		// first already did, and the third is the opposite of the second,
		// so every run tightens and loosens a rule that keeps its listener.
		first := rapid.SampledFrom([]string{"off", "covering", "closed"}).Draw(t, "firstMode")
		second := "closed"
		if first == "closed" {
			second = "covering"
		}
		third := "closed"
		if second == "closed" {
			third = "covering"
		}
		phases := []streamPhase{
			{mode: first, entries: streamWhitelist(t, first)},
			{mode: second, entries: streamWhitelist(t, second)},
			{mode: third, entries: streamWhitelist(t, third)},
		}

		streamRun(t, total+1, func(e *Local, ports []int) error {
			mappings := make([]model.Mapping, 0, len(rules))
			for i := range rules {
				rules[i].port = ports[i]
				mappings = append(mappings, model.Mapping{
					ID: rules[i].id, Name: rules[i].id, Enabled: true,
					Protocol: rules[i].proto, ListenPort: rules[i].port,
					UpstreamHost: rules[i].upHost, UpstreamPort: rules[i].upPort,
					ListenPath: "/",
				})
			}
			for i, phase := range phases {
				if _, err := e.Apply(Spec{Mappings: mappings, WhitelistIPs: phase.entries}); err != nil {
					return fmt.Errorf("%w: applying the whitelist %q: %v", errStreamPortLost, phase.entries, err)
				}
				if err := streamVerdict(t, e, rules, phase); err != nil {
					return fmt.Errorf("phase %d (%s): %w", i, phase.mode, err)
				}
			}
			return nil
		})
	})
}
