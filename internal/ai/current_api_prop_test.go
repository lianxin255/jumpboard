package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"pgregory.net/rapid"
)

// One traversal reports what the reply held: the drafts up to the cap, that
// more were cut, and that it explicitly held none.
func TestPropParseChatDraftsReportsWhatTheReplyHeld(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := drawReply(t, "")
		drafts, overCap, empty := ParseChatDrafts(r.text)
		if DraftsOverCap(r.text) != overCap {
			t.Fatalf("DraftsOverCap = %v, ParseChatDrafts said %v", DraftsOverCap(r.text), overCap)
		}
		if from := DraftsFrom(r.text); len(from) != len(drafts) {
			t.Fatalf("DraftsFrom gave %d drafts, ParseChatDrafts %d", len(from), len(drafts))
		}
		limit := min(len(r.names), 5)
		if len(drafts) != limit {
			t.Fatalf("got %d drafts from %q, want %d", len(drafts), r.text, limit)
		}
		if overCap != (len(r.names) > 5) {
			t.Fatalf("overCap = %v for %d drafts", overCap, len(r.names))
		}
		if empty != (len(r.names) == 0 && r.hasEmpty) {
			t.Fatalf("explicitlyEmpty = %v for %d drafts and hasEmpty=%v", empty, len(r.names), r.hasEmpty)
		}
		for i := range drafts {
			if drafts[i].Name != r.names[i] {
				t.Fatalf("draft %d is %q, want %q", i, drafts[i].Name, r.names[i])
			}
		}
	})
}

// A long answer is cut by the client's own short timeout, and only the copy
// WithTimeout returns outlives it.
func TestWithTimeoutRaisesOnlyTheCopyItReturns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			fl.Flush()
			time.Sleep(600 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	turns := []ChatTurn{{Role: RoleUser, Content: "一句话"}}
	short := New(Settings{BaseURL: srv.URL, Model: "m", APIKey: "k", Timeout: 250 * time.Millisecond})
	long := short.WithTimeout(5 * time.Second)

	text, err := short.Chat(context.Background(), turns)
	if err == nil || !strings.HasPrefix("xxx", text) {
		t.Fatalf("the 250ms client answered %q with %v; want a cut-off prefix", text, err)
	}
	if text, err := long.Chat(context.Background(), turns); err != nil || text != "xxx" {
		t.Fatalf("the 5s copy answered %q with %v", text, err)
	}
	if text, err := short.Chat(context.Background(), turns); err == nil || !strings.HasPrefix("xxx", text) {
		t.Fatalf("the 250ms client changed after WithTimeout: %q, %v", text, err)
	}
}

func TestPropWithTimeoutOfZeroOrLessIsTheSameClient(t *testing.T) {
	c := New(Settings{BaseURL: "http://127.0.0.1:1", Model: "m"})
	rapid.Check(t, func(t *rapid.T) {
		d := time.Duration(rapid.Int64Range(-1e12, 0).Draw(t, "d"))
		if got := c.WithTimeout(d); got != c {
			t.Fatalf("WithTimeout(%v) returned another client", d)
		}
	})
}

// piecesTransport answers every request with a reply that arrives one
// piece at a time: piece i can be read once gaps[i] has passed since the
// piece before it. The clock is synctest's, so the pace costs no time.
type piecesTransport struct {
	pieces []string
	gaps   []time.Duration
}

func (p piecesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       &piecesBody{ctx: req.Context(), pieces: p.pieces, gaps: p.gaps},
		Request:    req,
	}, nil
}

type piecesBody struct {
	ctx    context.Context
	pieces []string
	gaps   []time.Duration
}

func (b *piecesBody) Read(p []byte) (int, error) {
	if len(b.pieces) == 0 {
		return 0, io.EOF
	}
	if b.gaps[0] > 0 {
		select {
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		case <-time.After(b.gaps[0]):
		}
	}
	n := copy(p, b.pieces[0])
	b.pieces, b.gaps = b.pieces[1:], b.gaps[1:]
	return n, nil
}

func (b *piecesBody) Close() error { return nil }

// TestPropWithTimeoutCutsAtThePiecesThatArrived generalizes the case
// above: whatever the pace of the pieces and the timeout, a client cut
// off mid-answer holds exactly the pieces that arrived before its
// deadline, and the copy WithTimeout returns reads the whole answer.
func TestPropWithTimeoutCutsAtThePiecesThatArrived(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		count := int(rapid.IntRange(2, 10).Draw(rt, "pieces"))
		gaps := make([]time.Duration, count+1)
		for i := 1; i <= count; i++ {
			gaps[i] = time.Duration(rapid.IntRange(2, 3000).Draw(rt, "gap")) * time.Millisecond
		}
		var total time.Duration
		for _, gap := range gaps {
			total += gap
		}
		// Half a millisecond keeps the deadline off every arrival.
		timeout := time.Duration(rapid.IntRange(1, int(total/time.Millisecond)-1).Draw(rt, "timeout"))*time.Millisecond +
			500*time.Microsecond
		arrived, at := 0, time.Duration(0)
		for _, gap := range gaps {
			at += gap
			if at < timeout {
				arrived++
			}
		}
		const piece = "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"
		pieces := make([]string, count+1)
		for i := range pieces {
			pieces[i] = piece
		}
		pieces[count] = "data: [DONE]\n\n"

		synctest.Test(t, func(st *testing.T) {
			replay := func(c *Client) *Client {
				c.http.Transport = piecesTransport{pieces: pieces, gaps: gaps}
				return c
			}
			turns := []ChatTurn{{Role: RoleUser, Content: "一句话"}}
			brief := replay(New(Settings{BaseURL: "http://ai.invalid", Model: "m", APIKey: "k", Timeout: timeout}))
			cut, err := brief.Chat(context.Background(), turns)
			if err == nil || cut != strings.Repeat("x", arrived) {
				st.Fatalf("cut off at %v of %v with %d of %d pieces in: %q, %v", timeout, total, arrived, count, cut, err)
			}
			full := replay(brief.WithTimeout(timeout + total + time.Hour))
			if text, err := full.Chat(context.Background(), turns); err != nil || text != strings.Repeat("x", count) {
				st.Fatalf("the copy WithTimeout returns answered %q of %d with %v", text, count, err)
			}
			if again, err := brief.Chat(context.Background(), turns); err == nil || again != cut {
				st.Fatalf("the first client answered %q, %v after WithTimeout, want %q and an error again", again, err, cut)
			}
		})
	})
}
