package app

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/ai"
	"pgregory.net/rapid"
)

// The page can draw while a request finishes. Each view must show either
// the pending question or the complete outcome for the same question.
func TestPropChatSnapshotDuringCompletion(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prompt := rapid.StringMatching("[a-z]{1,12}").Draw(t, "question")
		reply := rapid.StringMatching("[A-Z]{1,12}").Draw(t, "reply")
		fail := rapid.Bool().Draw(t, "failure")
		a := propApp(t)
		entered, release := make(chan struct{}, 1), make(chan struct{})
		gateway := &chatGateway{reply: reply}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			if fail {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			gateway.handler(w, r)
		}))
		defer srv.Close()
		if err := a.SetAI(srv.URL, "chat-model"); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		var sendErr error
		go func() {
			defer close(done)
			sendErr = a.RunChatSync(prompt)
		}()
		released := false
		defer func() {
			if !released {
				close(release)
			}
			<-done
		}()
		select {
		case <-entered:
		case <-done:
			t.Fatalf("send ended before reaching gateway: %v", sendErr)
		case <-time.After(3 * time.Second):
			t.Fatal("gateway never received the question")
		}
		check := func(v ChatView) {
			if len(v.Turns) == 0 || v.Turns[0].Role != ai.RoleUser || v.Turns[0].Content != prompt {
				t.Fatalf("snapshot lost question: %+v", v)
			}
			if v.Busy {
				if len(v.Turns) != 1 || v.ErrText != "" || !strings.HasPrefix(reply, v.Partial) {
					t.Fatalf("mixed pending and settled state: %+v", v)
				}
				return
			}
			if v.Streaming || v.Partial != "" || len(v.Turns) != 2 || v.Turns[1].Role != ai.RoleAssistant {
				t.Fatalf("incomplete settled state: %+v", v)
			}
			outcome := v.Turns[1]
			if fail {
				if outcome.State != ChatTurnFailed || outcome.Content != "" || v.ErrText == "" || v.ErrText != outcome.Err {
					t.Fatalf("inconsistent failed reply: %+v", v)
				}
			} else if outcome.Content != reply || outcome.State != "" || v.ErrText != "" {
				t.Fatalf("inconsistent completed reply: %+v", v)
			}
		}
		v := a.AIChatView()
		if !v.Busy {
			t.Fatal("chat already idle while gateway is waiting")
		}
		check(v)
		close(release)
		released = true
		for {
			check(a.AIChatView())
			select {
			case <-done:
				v = a.AIChatView()
				if v.Busy || (sendErr != nil) != fail {
					t.Fatalf("after completion: busy=%v sendErr=%v", v.Busy, sendErr)
				}
				check(v)
				return
			default:
				runtime.Gosched()
			}
		}
	})
}
