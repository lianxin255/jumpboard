package appt

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/ai"
)

// propStreamGateway streams an interpretation in two halves: the first at
// once, the rest only when the test lets it go, so the state the card
// reads can be observed while fragments are still arriving.
type propStreamGateway struct {
	mu      sync.Mutex
	first   string
	rest    string
	release chan struct{}
}

func (g *propStreamGateway) handler(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	first, rest, release := g.first, g.rest, g.release
	g.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	writeDelta(w, fl, first)
	select {
	case <-release:
	case <-r.Context().Done():
		return
	}
	writeDelta(w, fl, rest)
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

// servePropStream wires the streaming gateway in as the app's AI endpoint.
func servePropStream(t *rapid.T, a *App, g *propStreamGateway) {
	srv := httptest.NewServer(http.HandlerFunc(g.handler))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "test-model"); err != nil {
		t.Fatalf("set ai: %v", err)
	}
}

// waitInterpret polls the card's state until cond holds.
func waitInterpret(t *rapid.T, a *App, what string, cond func(*ai.Interpretation) bool) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, _, interp, _, _ := a.Interpretation()
		if cond(interp) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestPropInterpretStreamingTracksTheFragments pins the three states the
// card reads apart: a spinner until the first fragment, progressive
// render while fragments arrive, neither once the request ends. Reading
// the streaming flag together with the request gate made it permanently
// false — the gate outlives the fragments — so the card never rendered
// progressively.
func TestPropInterpretStreamingTracksTheFragments(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		first := "### 摘要\n\n" + rapid.StringMatching(`[a-z]{3,8}`).Draw(t, "first")
		rest := "，" + rapid.StringMatching(`[a-z]{3,8}`).Draw(t, "rest")
		g := &propStreamGateway{first: first, rest: rest, release: make(chan struct{})}
		servePropStream(t, a, g)
		var once sync.Once
		release := func() { once.Do(func() { close(g.release) }) }
		// A failed check leaves the request open; let the gateway finish so
		// the server can close instead of waiting for the 60s timeout.
		t.Cleanup(release)

		done := make(chan error, 1)
		go func() { done <- a.InterpretText("access", "access.log", "127.0.0.1 - GET / 200") }()

		waitInterpret(t, a, "the first fragment", func(interp *ai.Interpretation) bool {
			return interp != nil && strings.Contains(interp.Text, first)
		})
		if !a.InterpretStreaming() {
			t.Fatalf("a fragment is on the card and the request is still open, yet InterpretStreaming reads false: the card cannot render progressively")
		}
		if a.InterpretSpinner() {
			t.Fatalf("text is on the card, yet InterpretSpinner still reads true")
		}

		release()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("interpret: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the interpretation never finished")
		}
		if a.InterpretStreaming() {
			t.Fatalf("the request ended, yet InterpretStreaming still reads true")
		}
		if a.InterpretSpinner() {
			t.Fatalf("the request ended, yet InterpretSpinner still reads true")
		}
		_, errText, interp, target, source := a.Interpretation()
		if errText != "" || interp == nil || !strings.Contains(interp.Text, rest) {
			t.Fatalf("the finished document should hold both halves: err=%q interp=%+v", errText, interp)
		}
		if target != "access.log" || source != "logs" {
			t.Fatalf("target/source = %q/%q", target, source)
		}
	})
}
