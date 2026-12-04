package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
