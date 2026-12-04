package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// redirectRig is the endpoint the user configured — it answers every
// request with a redirect — and the one that redirect names.
type redirectRig struct {
	mu       sync.Mutex
	status   int
	location string
	origin   int
	other    int
	leaked   string
}

func (r *redirectRig) aim(status int, location string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status, r.location = status, location
	r.origin, r.other, r.leaked = 0, 0, ""
}

func (r *redirectRig) redirect(w http.ResponseWriter, _ *http.Request) {
	r.mu.Lock()
	r.origin++
	status, location := r.status, r.location
	r.mu.Unlock()
	w.Header().Set("Location", location)
	w.WriteHeader(status)
}

func (r *redirectRig) land(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.other++
	if got := req.Header.Get("Authorization"); got != "" {
		r.leaked = got
	}
	r.mu.Unlock()
	_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
}

func (r *redirectRig) seen() (origin, other int, leaked string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.origin, r.other, r.leaked
}

func hostOf(t *rapid.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u.Host
}

// A redirect to another port, host or scheme gets no request and no key.
func TestPropRedirectOffTheConfiguredEndpointIsRefused(t *testing.T) {
	rig := &redirectRig{}
	other := httptest.NewServer(http.HandlerFunc(rig.land))
	t.Cleanup(other.Close)
	origin := httptest.NewServer(http.HandlerFunc(rig.redirect))
	t.Cleanup(origin.Close)
	c := New(Settings{BaseURL: origin.URL, Model: "m", APIKey: "sk-redirect-prop", Timeout: 5 * time.Second})

	rapid.Check(t, func(t *rapid.T) {
		hop := rapid.SampledFrom([]string{"port", "host", "scheme"}).Draw(t, "hop")
		status := rapid.SampledFrom([]int{301, 302, 303, 307, 308}).Draw(t, "status")
		entry := rapid.SampledFrom([]string{"draft", "models"}).Draw(t, "entry")

		to := &url.URL{Scheme: "http", Host: hostOf(t, origin.URL), Path: "/v1/chat/completions"}
		switch hop {
		case "port":
			to.Host = hostOf(t, other.URL)
		case "host":
			to.Host = "localhost:" + to.Port()
		case "scheme":
			to.Scheme = "https"
		}
		rig.aim(status, to.String())

		var err error
		if entry == "models" {
			_, err = c.Models(context.Background())
		} else {
			_, err = c.Draft(context.Background(), "把内网 MySQL 暴露到 9000")
		}
		originHits, otherHits, leaked := rig.seen()
		if err == nil || originHits != 1 || otherHits != 0 || leaked != "" {
			t.Fatalf("hop=%s status=%d entry=%s: err=%v; the configured endpoint saw %d requests, the other one %d, and it received %q",
				hop, status, entry, err, originHits, otherHits, leaked)
		}
	})
}
