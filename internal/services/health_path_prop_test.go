package services

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// seenRequest is what one endpoint recorded about a request: the request
// target on the request line and the Host header.
type seenRequest struct {
	uri  string
	host string
}

// probeRig is two local endpoints: the upstream the check is pointed at
// and a second one a hostile path would reach if it could move the
// request. Both record every request they see.
type probeRig struct {
	mu       sync.Mutex
	upstream []seenRequest
	other    []seenRequest
	status   int
	upHost   string
	upPort   int
	upAuth   string
	otherURL string
}

func newProbeRig(t *rapid.T) *probeRig {
	t.Helper()
	rig := &probeRig{status: http.StatusOK}
	record := func(dst *[]seenRequest) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			rig.mu.Lock()
			*dst = append(*dst, seenRequest{uri: r.RequestURI, host: r.Host})
			rig.mu.Unlock()
			rig.mu.Lock()
			status := rig.status
			rig.mu.Unlock()
			w.WriteHeader(status)
		}
	}
	up := httptest.NewServer(record(&rig.upstream))
	other := httptest.NewServer(record(&rig.other))
	t.Cleanup(up.Close)
	t.Cleanup(other.Close)

	host, port := hostPort(t, up.URL)
	rig.upHost, rig.upPort, rig.upAuth, rig.otherURL = host, port, up.Listener.Addr().String(), other.URL
	return rig
}

func (r *probeRig) seen() (upstream, other []seenRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]seenRequest(nil), r.upstream...), append([]seenRequest(nil), r.other...)
}

func (r *probeRig) reset(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.upstream, r.other, r.status = nil, nil, status
}

// hostPort splits a server URL into the host and port CheckHTTP takes.
func hostPort(t *rapid.T, raw string) (string, int) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parsing %q: %v", raw, err)
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("splitting %q: %v", raw, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parsing the port of %q: %v", raw, err)
	}
	return host, port
}

// hostilePaths are shapes a path field may take that look like, or are,
// another address. Each carries a second endpoint's authority so that a
// path able to move the request lands somewhere observable.
func hostilePaths(otherAuth string) []string {
	return []string{
		"@" + otherAuth + "/steal",
		"//" + otherAuth + "/steal",
		"/" + "@" + otherAuth + "/steal",
		"/x@" + otherAuth + "/steal",
		"http://" + otherAuth + "/steal",
		"http:" + "//" + otherAuth + "/steal",
		"https://" + otherAuth + "/steal",
		"//user:pass@" + otherAuth + "/steal",
		"@" + otherAuth,
		"//" + otherAuth,
		"@" + otherAuth + "?a=b",
		"//" + otherAuth + "?a=b",
		"@" + otherAuth + "#frag",
		"//" + otherAuth + "#frag",
		"\\" + otherAuth + "/steal",
		"/\\" + otherAuth + "/steal",
		" @" + otherAuth + "/steal",
		"\t@" + otherAuth + "/steal",
		"%2f@" + otherAuth + "/steal",
		":" + otherAuth + "@" + otherAuth + "/steal",
	}
}

// A configured health-check path is a path, never an address: whatever
// it contains, the probe must reach the upstream and nothing else. None
// of these shapes is one an HTTP client refuses to send, so every one of
// them must reach the upstream exactly once.
func TestPropAHealthCheckPathNeverLeavesTheUpstream(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rig := newProbeRig(t)
		otherHost, otherPort := hostPort(t, rig.otherURL)
		otherAuth := net.JoinHostPort(otherHost, itoa(otherPort))
		shapes := hostilePaths(otherAuth)
		path := shapes[rapid.IntRange(0, len(shapes)-1).Draw(t, "shape")]
		if rapid.Bool().Draw(t, "with a query") {
			path += "?q=" + rapid.StringMatching(`[a-zA-Z0-9._~-]{0,6}`).Draw(t, "query")
		}
		rig.reset(http.StatusOK)

		st := CheckHTTP(rig.upHost, rig.upPort, path, http.StatusOK, false)
		up, other := rig.seen()
		if len(other) != 0 {
			t.Fatalf("path %q reached another endpoint: %v", path, other)
		}
		if len(up) != 1 {
			t.Fatalf("path %q made the upstream see %d requests, want 1: %v", path, len(up), up)
		}
		if st != model.HealthHealthy {
			t.Fatalf("path %q: status %v, want healthy", path, st)
		}
		req := up[0]
		if req.host != rig.upAuth {
			t.Fatalf("path %q reached the upstream addressed to %q, want %q", path, req.host, rig.upAuth)
		}
		if !strings.HasPrefix(req.uri, "/") {
			t.Fatalf("path %q reached the upstream as %q, which is not a path", path, req.uri)
		}
	})
}

// The paths a user actually types are ordinary paths, and those must
// reach the upstream unchanged: a guard that refuses everything is no
// guard.
func TestPropAnOrdinaryHealthCheckPathReachesTheUpstreamIntact(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rig := newProbeRig(t)
		segments := rapid.SliceOfN(rapid.StringMatching(`[a-zA-Z0-9._~-]{1,12}`), 0, 4).Draw(t, "segments")
		path := "/" + strings.Join(segments, "/")
		if rapid.Bool().Draw(t, "trailing slash") && !strings.HasSuffix(path, "/") {
			path += "/"
		}
		query := rapid.StringMatching(`[a-z]{1,6}=[a-z0-9]{1,6}`).Draw(t, "query")
		if rapid.Bool().Draw(t, "with a query") {
			path += "?" + query
		}
		expected := rapid.SampledFrom([]int{http.StatusOK, http.StatusNoContent, http.StatusAccepted}).Draw(t, "expected")
		rig.reset(expected)

		st := CheckHTTP(rig.upHost, rig.upPort, path, expected, false)
		up, other := rig.seen()
		if len(other) != 0 {
			t.Fatalf("path %q reached another endpoint: %v", path, other)
		}
		if st != model.HealthHealthy {
			t.Fatalf("path %q: status %v, want healthy", path, st)
		}
		if len(up) != 1 {
			t.Fatalf("path %q: the upstream saw %d requests, want 1", path, len(up))
		}
		if up[0].uri != path {
			t.Fatalf("path %q reached the upstream as %q", path, up[0].uri)
		}
		if up[0].host != rig.upAuth {
			t.Fatalf("path %q reached the upstream addressed to %q, want %q", path, up[0].host, rig.upAuth)
		}
	})
}

// A status the upstream does not answer with is an unhealthy upstream,
// not a lost request.
func TestPropAHealthCheckThatSeesAnotherStatusIsUnhealthy(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rig := newProbeRig(t)
		answer := rapid.SampledFrom([]int{http.StatusInternalServerError, http.StatusNotFound, http.StatusForbidden}).Draw(t, "answer")
		rig.reset(answer)

		st := CheckHTTP(rig.upHost, rig.upPort, "/health", http.StatusOK, false)
		up, other := rig.seen()
		if len(other) != 0 {
			t.Fatalf("the check reached another endpoint: %v", other)
		}
		if st != model.HealthUnhealthy {
			t.Fatalf("upstream answering %d: status %v, want unhealthy", answer, st)
		}
		if len(up) != 1 {
			t.Fatalf("the upstream saw %d requests, want 1", len(up))
		}
	})
}
