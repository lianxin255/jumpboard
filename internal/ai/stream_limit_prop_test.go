package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// limitRig is a gateway whose answer a test sets before each request. It
// counts the requests it was asked and the bytes its response writer
// accepted: what the client took, give or take the socket buffers.
type limitRig struct {
	url   string
	mu    sync.Mutex
	quiet *sync.Cond
	reply func(w http.ResponseWriter)
	posts int
	bytes int
	live  int // requests still being answered
}

func newLimitRig(t *testing.T) *limitRig {
	g := &limitRig{}
	g.quiet = sync.NewCond(&g.mu)
	srv := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

func (g *limitRig) answer(reply func(w http.ResponseWriter)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reply, g.posts, g.bytes = reply, 0, 0
}

func (g *limitRig) serve(w http.ResponseWriter, _ *http.Request) {
	g.mu.Lock()
	reply, posts := g.reply, g.posts+1
	g.posts, g.live = posts, g.live+1
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.live--
		g.quiet.Broadcast()
		g.mu.Unlock()
	}()
	if reply != nil {
		reply(countedWriter{ResponseWriter: w, rig: g})
	}
}

// countedWriter adds what the response writer took to the rig's count.
type countedWriter struct {
	http.ResponseWriter
	rig *limitRig
}

func (c countedWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.rig.mu.Lock()
	c.rig.bytes += n
	c.rig.mu.Unlock()
	return n, err
}

// Flush is the writer's own: an embedded interface does not carry it over.
func (c countedWriter) Flush() {
	c.ResponseWriter.(http.Flusher).Flush()
}

func (g *limitRig) asked() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.posts
}

// sent waits until every answer is finished, written or given up, and
// reports how many bytes left the gateway.
func (g *limitRig) sent() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	for g.live > 0 {
		g.quiet.Wait()
	}
	return g.bytes
}

// events answers a stream request with one data event per fragment, each
// flushed as written, and [DONE] at the end.
func events(w http.ResponseWriter, frags ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, f := range frags {
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":" + string(mustJSON(f)) + "}}]}\n\n"))
		w.(http.Flusher).Flush()
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

// Stream text has a cap because the gateway is one the user configured,
// not a trusted peer: a reply that never ends must not grow the process's
// memory until it dies. The reply is the longest run of fragments that
// fits the cap — every one of them returned and handed to onDelta in
// arrival order — and the fragment that would cross it ends the stream
// with an error.
func TestPropStreamTextStopsAtTheCap(t *testing.T) {
	rig := newLimitRig(t)
	c := New(Settings{BaseURL: rig.url, Model: "m", APIKey: "k", Timeout: time.Minute})

	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(0, 6).Draw(t, "fragments")
		sizes := make([]int, n)
		for i := range sizes {
			sizes[i] = rapid.SampledFrom([]int{0, 1, 7, 1 << 10}).Draw(t, fmt.Sprintf("length of fragment %d", i))
		}
		// One stream in ten puts its total within two bytes of the cap,
		// with one fragment taking the rest: at the cap, one past it, one
		// short of it. The others stay small, which keeps the run short.
		if n > 0 && rapid.IntRange(0, 9).Draw(t, "one in ten") == 0 {
			total := 0
			for _, s := range sizes {
				total += s
			}
			target := maxStreamText + rapid.IntRange(-2, 2).Draw(t, "total minus the cap")
			if target >= total {
				sizes[rapid.IntRange(0, n-1).Draw(t, "the long fragment")] += target - total
			}
		}
		frags := make([]string, n)
		for i, size := range sizes {
			frags[i] = strings.Repeat(string(rune('a'+i)), size)
		}
		rig.answer(func(w http.ResponseWriter) { events(w, frags...) })

		var want strings.Builder
		var wantDeltas []string
		refused := false
		for _, f := range frags {
			if want.Len()+len(f) > maxStreamText {
				refused = true
				break
			}
			want.WriteString(f)
			if f != "" {
				wantDeltas = append(wantDeltas, f)
			}
		}

		var deltas []string
		text, err := c.postChatStream(context.Background(), "s", "u", func(frag string) { deltas = append(deltas, frag) })
		if text != want.String() || strings.Join(deltas, "\x00") != strings.Join(wantDeltas, "\x00") {
			t.Fatalf("sizes %v: reply of %d bytes in %d deltas, want %d bytes in %d deltas",
				sizes, len(text), len(deltas), want.Len(), len(wantDeltas))
		}
		if (err != nil) != refused {
			t.Fatalf("sizes %v: kept %d of the %d-byte cap and got err %v; an error is due exactly when the next fragment would cross the cap",
				sizes, want.Len(), maxStreamText, err)
		}
	})
}

// The two edges of the text cap, with the reply written out.
func TestStreamTextCapEdges(t *testing.T) {
	rig := newLimitRig(t)
	c := New(Settings{BaseURL: rig.url, Model: "m", APIKey: "k"})
	long := strings.Repeat("a", maxStreamText-3)
	for _, tc := range []struct {
		name       string
		frags      []string
		wantText   string
		wantErr    bool
		wantDeltas []string
	}{
		{name: "exactly the cap, in two fragments", frags: []string{long, "abc"},
			wantText: long + "abc", wantDeltas: []string{long, "abc"}},
		{name: "one byte past the cap", frags: []string{long, "abcd", "never shown"},
			wantErr: true, wantText: long, wantDeltas: []string{long}},
		{name: "the first fragment alone past the cap", frags: []string{long + "abcd", "never shown"},
			wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig.answer(func(w http.ResponseWriter) { events(w, tc.frags...) })
			var deltas []string
			text, err := c.postChatStream(context.Background(), "s", "u", func(frag string) { deltas = append(deltas, frag) })
			if text != tc.wantText || (err != nil) != tc.wantErr || strings.Join(deltas, "|") != strings.Join(tc.wantDeltas, "|") {
				t.Fatalf("%d bytes in %d deltas, err %v; want %d bytes in %d deltas, error %t (err %v)",
					len(text), len(deltas), err, len(tc.wantText), len(tc.wantDeltas), tc.wantErr, err)
			}
		})
	}
}

// A gateway that ignores stream:true and answers one JSON body is read
// through maxPlainBody. A body within it is the reply and one past it is
// an error, and either way the gateway is asked once.
func TestPropPlainBodyAnswerStopsAtTheCap(t *testing.T) {
	rig := newLimitRig(t)
	c := New(Settings{BaseURL: rig.url, Model: "m", APIKey: "k", Timeout: time.Minute})
	bodies := map[int][]byte{}

	rapid.Check(t, func(t *rapid.T) {
		// One body in ten is within two bytes of the cap; the rest are
		// small, which keeps the run short.
		size := len(chatReply("")) + rapid.IntRange(0, 1500).Draw(t, "content")
		if rapid.IntRange(0, 9).Draw(t, "one in ten") == 0 {
			size = maxPlainBody + rapid.IntRange(-2, 2).Draw(t, "body minus the cap")
		}
		body, built := bodies[size]
		if !built {
			body = chatReply(strings.Repeat("x", size-len(chatReply(""))))
			bodies[size] = body
		}
		if len(body) != size {
			t.Fatalf("body of %d bytes, wanted %d", len(body), size)
		}
		rig.answer(func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		})

		text, err := c.postChatAuto(context.Background(), "s", "u", nil)
		if posts := rig.asked(); posts != 1 {
			t.Fatalf("a %d-byte body: the gateway was asked %d times", size, posts)
		}
		if size > maxPlainBody {
			if err == nil || text != "" {
				t.Fatalf("a body of %d bytes, past the %d cap: reply of %d bytes, err %v", size, maxPlainBody, len(text), err)
			}
			return
		}
		if err != nil || len(text) != size-len(chatReply("")) {
			t.Fatalf("a body of %d bytes, within the cap: reply of %d bytes, err %v; want its %d-byte content back",
				size, len(text), err, size-len(chatReply("")))
		}
	})
}
