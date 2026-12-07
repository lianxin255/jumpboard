package appt

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// serveChatRapid is serveChat for a property check, which has no *testing.T.
func serveChatRapid(t *rapid.T, a *App, g *chatGateway) {
	srv := httptest.NewServer(http.HandlerFunc(g.handler))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "chat-model"); err != nil {
		t.Fatalf("set ai: %v", err)
	}
}

// TestPropFailedSendDoesNotLeaveTheChatBusy pins what happens when a
// message cannot be stored: the request never starts, so the chat is not
// busy. Leaving the flag up answered every later message with "上一条回复
// 还在路上" until the app restarted.
//
// The failure is aimed at the one insert the send has to make: a trigger
// aborts the turn, while every setting the ready check reads still works,
// so the send gets past the gate and fails where the bug was.
func TestPropFailedSendDoesNotLeaveTheChatBusy(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		serveChatRapid(t, a, &chatGateway{reply: "好的。"})
		if _, err := a.Store.DB().Exec(`CREATE TRIGGER prop_no_turn BEFORE INSERT ON ai_chat_turns
			BEGIN SELECT RAISE(ABORT, 'the store is full'); END`); err != nil {
			t.Fatalf("install the failing insert: %v", err)
		}

		first := rapid.StringMatching(`[a-z]{3,8}`).Draw(t, "first")
		if err := a.sendChat(first, false); err == nil {
			t.Fatal("sending a message the store cannot record reported success")
		}
		_, _, _, busy, _, _, _ := a.AIChatState()
		if busy {
			t.Fatal("a request that never started left the chat busy: every later message is refused as 上一条回复还在路上")
		}

		second := rapid.StringMatching(`[a-z]{3,8}`).Draw(t, "second")
		err := a.sendChat(second, false)
		if err == nil {
			t.Fatal("the second message reported success with the failing insert still in place")
		}
		if strings.Contains(err.Error(), "上一条回复还在路上") {
			t.Fatalf("the second message was refused as busy: %v", err)
		}
	})
}
