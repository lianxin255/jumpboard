package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/appt"
)

// streamingOpenAI streams `first` at once, then holds the stream open
// until the test closes `release` or the client gives up, then streams
// `rest` and ends the stream.
func streamingOpenAI(t *testing.T, first, rest string) (*httptest.Server, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(text string) {
			data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
			_, _ = w.Write([]byte("data: " + string(data) + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
		write(first)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		write(rest)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	return srv, release
}

// openChat lands on the chat page and waits for its composer: the
// field's label is what the tester can find — a placeholder is not text.
func openChat(t *testing.T, a *appt.App, w, h int) *ui.Tester {
	t.Helper()
	tt := tester(t, a, w, h)
	tt.Click("AI 对话")
	waitFor(t, tt, "composer", func() bool { _, ok := tt.Find("消息"); return ok })
	return tt
}

// TestAIChatComposerEnterSendsShiftEnterNewline pins the composer keys:
// Shift+Enter breaks the line inside one message, Enter sends it.
func TestAIChatComposerEnterSendsShiftEnterNewline(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "好的。")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 1280, 800)

	fillField(t, tt, "消息", "第一行")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("第二行")
	tt.Frame()
	tt.Frame()
	if turns, _, _, busy, _, _, _ := a.AIChatState(); len(turns) != 0 || busy {
		t.Fatalf("Shift+Enter must break the line, not send: %+v busy=%v", turns, busy)
	}

	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the reply", func() bool {
		turns, _, _, busy, _, _, _ := a.AIChatState()
		return len(turns) == 2 && !busy
	})
	turns, _, _, _, _, _, _ := a.AIChatState()
	if turns[0].Role != "user" || turns[0].Content != "第一行\n第二行" {
		t.Fatalf("the question must keep the line break: %+v", turns[0])
	}
	if !tt.HasText("好的。") {
		t.Fatal("the reply must be on screen")
	}
}

// TestAIChatComposingEnterDoesNotSend pins the input-method rule: Enter
// choosing a candidate while Chinese input composes sends nothing; only
// Enter after the composition is committed sends. (The tester models the
// platforms' input-method filter, so this pins the composer's wiring —
// the Enter that does reach the editor — rather than the filter itself.)
func TestAIChatComposingEnterDoesNotSend(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "好的。")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 1280, 800)

	tt.Click("消息")
	tt.Compose("中", 1)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if turns, _, _, busy, _, _, _ := a.AIChatState(); len(turns) != 0 || busy {
		t.Fatalf("Enter while composing must not send: %+v busy=%v", turns, busy)
	}
	tt.Type("中")
	tt.Type("文问题")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the reply", func() bool {
		turns, _, _, busy, _, _, _ := a.AIChatState()
		return len(turns) == 2 && !busy
	})
	turns, _, _, _, _, _, _ := a.AIChatState()
	if turns[0].Content != "中文问题" {
		t.Fatalf("the committed text must be the question: %+v", turns[0])
	}
}

// TestAIChatBlankMessageNotSent: whitespace alone never becomes a
// question, by Enter or by the send button.
func TestAIChatBlankMessageNotSent(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "好的。")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 1280, 800)

	fillField(t, tt, "消息", "   ")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if send, ok := tt.Find("发送"); !ok || send.W == 0 {
		t.Fatal("the send button must stay on screen")
	}
	tt.Click("发送")
	tt.Frame()
	tt.Frame()
	if turns, _, _, busy, _, _, _ := a.AIChatState(); len(turns) != 0 || busy {
		t.Fatalf("a blank message must not be sent: %+v busy=%v", turns, busy)
	}
}

// TestAIChatStopKeepsReceivedText: the send button turns into 停止 while
// the reply streams; stopping keeps what arrived, marks it stopped, and
// the fragment still on the wire never lands.
func TestAIChatStopKeepsReceivedText(t *testing.T) {
	a := testApp(t)
	srv, release := streamingOpenAI(t, "已经收到的", "还在路上的")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 1280, 800)

	fillField(t, tt, "消息", "介绍一下")
	tt.Key(0, ui.KeyEnter)
	// The streamed text reveals itself frame by frame (markdown.Stream's
	// fade-in), so the wire state is read from the app; the stop button
	// is what the screen must already show.
	waitFor(t, tt, "the first fragment", func() bool {
		v := a.AIChatView()
		return v.Busy && v.Partial == "已经收到的" && tt.HasText("停止生成")
	})
	if tt.HasText("还在路上的") {
		t.Fatal("the held-back fragment must not be on screen")
	}
	tt.Click("停止生成")
	waitFor(t, tt, "the stopped state", func() bool {
		_, _, _, busy, _, _, _ := a.AIChatState()
		return !busy && tt.HasText("已停止 · 保留部分回复") && tt.HasText("已经收到的")
	})
	close(release)
	tt.Frame()
	tt.Frame()
	turns, _, _, busy, _, _, _ := a.AIChatState()
	if len(turns) != 2 || turns[1].State != "stopped" || turns[1].Content != "已经收到的" || busy {
		t.Fatalf("stop must keep the received text as a stopped reply: %+v busy=%v", turns, busy)
	}
	if tt.HasText("还在路上的") {
		t.Fatal("a fragment that arrives after stop must not be shown")
	}
	if _, stop := tt.Find("停止"); stop {
		t.Fatal("the stop button must turn back into 发送 once idle")
	}
	if _, send := tt.Find("发送"); !send {
		t.Fatal("the send button must be back once idle")
	}
}

// TestAIChatSidebarSwitchesSessions: 新对话 opens an empty conversation
// at the top of the list; talking titles it; selecting the earlier one
// brings its turns back and empties the input.
func TestAIChatSidebarSwitchesSessions(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "第一条回复。")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 1280, 800)

	fillField(t, tt, "消息", "把内网 MySQL 暴露到 9000")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the reply", func() bool {
		turns, _, _, busy, _, _, _ := a.AIChatState()
		return len(turns) == 2 && !busy && tt.HasText("第一条回复。")
	})

	tt.Click("新对话")
	tt.Frame()
	tt.Frame()
	view := a.AIChatView()
	if len(view.Sessions) != 2 || view.Current != view.Sessions[0].ID || len(view.Turns) != 0 {
		t.Fatalf("新对话 must open an empty conversation leading the list: %+v", view.Sessions)
	}
	if view.Sessions[0].Title != "" || view.Sessions[1].Title != "把内网 MySQL 暴露到 9000" {
		t.Fatalf("the first question must title its conversation: %+v", view.Sessions)
	}
	if tt.HasText("第一条回复。") {
		t.Fatal("the other conversation's turns must not show")
	}

	// Swap the fake's reply before the second question goes out, so the
	// request cannot race the swap and be answered with the first reply.
	srv.Config.Handler = fakeOpenAIHandler("第二条回复。")
	fillField(t, tt, "消息", "第二个问题")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the second reply", func() bool {
		return tt.HasText("第二条回复。")
	})

	tt.Click("对话：把内网 MySQL 暴露到 9000")
	tt.Frame()
	tt.Frame()
	view = a.AIChatView()
	if view.Current != view.Sessions[1].ID || len(view.Turns) != 2 {
		t.Fatalf("selecting a conversation must bring back its turns: %+v", view)
	}
	if !tt.HasText("第一条回复。") || tt.HasText("第二条回复。") {
		t.Fatal("only the selected conversation's turns must be on screen")
	}
	if !tt.Focused("消息") {
		// Not required, but the input must be ready for the next question.
		tt.Click("消息")
	}
	tt.Type("草稿文字")
	tt.Frame()
	tt.Click("新对话")
	tt.Frame()
	tt.Frame()
	if view = a.AIChatView(); view.Current != view.Sessions[0].ID || len(view.Turns) != 0 {
		t.Fatalf("back to the empty conversation: %+v", view)
	}
	if turns, _, _, _, _, _, _ := a.AIChatState(); len(turns) != 0 {
		t.Fatalf("unsent text must not be sent by switching: %+v", turns)
	}
}

// TestAIChatEditQuestionRegenerates: 修改问题 loads the question into
// the composer with the edit bar; sending replaces the question and
// regenerates the reply below it without duplicating the question.
func TestAIChatEditQuestionRegenerates(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "第一版回复。")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 1280, 800)

	fillField(t, tt, "消息", "把内网 MySQL 暴露到 9000")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the reply", func() bool {
		turns, _, _, busy, _, _, _ := a.AIChatState()
		return len(turns) == 2 && !busy && tt.HasText("第一版回复。")
	})

	tt.Click("修改问题")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("正在修改提问") {
		t.Fatal("the edit bar must explain what sending will do")
	}
	tt.Command("selectAll")
	tt.Type("把内网 Redis 暴露到 9001")
	srv.Config.Handler = fakeOpenAIHandler("第二版回复。")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the regenerated reply", func() bool {
		turns, _, _, busy, _, _, _ := a.AIChatState()
		return len(turns) == 2 && !busy && tt.HasText("第二版回复。")
	})
	turns, _, _, _, _, _, _ := a.AIChatState()
	if turns[0].Content != "把内网 Redis 暴露到 9001" {
		t.Fatalf("the question must be replaced in place: %+v", turns[0])
	}
	if tt.HasText("第一版回复。") || tt.HasText("正在修改提问") {
		t.Fatal("the old reply and the edit bar must go")
	}
}

// TestAIChatNarrowKeepsComposerVisible: at the window's minimum size the
// conversation list becomes an overlay behind a toggle; with it open or
// closed, the composer stays on screen.
func TestAIChatNarrowKeepsComposerVisible(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "好的。")
	a.SetAI(srv.URL, "test-model")
	tt := openChat(t, a, 960, 640)

	in, ok := tt.Find("消息")
	if !ok {
		t.Fatal("composer field missing at 960×640")
	}
	if in.Y+in.H > 640-20+0.5 {
		t.Fatalf("composer field must stay inside the window: %+v", in)
	}
	// The header may still title the conversation 新对话; it is the list's
	// own 新建对话 button that tells the overlay is open.
	if _, open := tt.Find("新建对话"); open {
		t.Fatal("the conversation list must not take space from the chat at the narrow width")
	}
	tt.Click("展开对话列表")
	tt.Frame()
	tt.Frame()
	if _, open := tt.Find("新建对话"); !open || !tt.HasText("历史按场景隔离，仅保存在本机") {
		t.Fatal("the overlay must show the conversation list")
	}
	// Escape closes the overlay first, the way the design orders it.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if _, open := tt.Find("新建对话"); open {
		t.Fatal("Escape must close the conversation overlay")
	}
	fillField(t, tt, "消息", "窄窗口提问")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the reply", func() bool {
		turns, _, _, busy, _, _, _ := a.AIChatState()
		return len(turns) == 2 && !busy
	})
	if _, open := tt.Find("新建对话"); open {
		t.Fatal("the conversation overlay must stay closed while chatting")
	}
	if !tt.HasText("好的。") {
		t.Fatal("the reply must show at the narrow width")
	}
	if in, ok := tt.Find("消息"); !ok || in.Y+in.H > 640-20+0.5 {
		t.Fatalf("composer must still be on screen after a reply at the narrow width: %+v", in)
	}
}

// TestAIChatRegenerateEarlyReplyAsksFirst: regenerating a reply that is not
// the last one removes everything after it, so the page says so and asks;
// the last reply regenerates straight away.
func TestAIChatRegenerateEarlyReplyAsksFirst(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "第一版回复。")
	a.SetAI(srv.URL, "chat-model")
	tt := openChat(t, a, 1280, 800)
	ask := func(text string, turns int) {
		fillField(t, tt, "消息", text)
		tt.Key(0, ui.KeyEnter)
		waitFor(t, tt, "the reply to "+text, func() bool {
			v := a.AIChatView()
			return len(v.Turns) == turns && !v.Busy
		})
	}
	ask("第一个问题", 2)
	ask("第二个问题", 4)
	tt.Click("重新生成")
	waitFor(t, tt, "the warning", func() bool {
		c := a.ConfirmState()
		return c != nil && strings.Contains(c.Body, "之后的") && strings.Contains(c.Body, "第二个问题")
	})
	if c := a.ConfirmState(); !strings.Contains(c.Body, "1 条回复") {
		t.Errorf("the warning counts what goes: %q", c.Body)
	}
	tt.Click("取消")
	waitFor(t, tt, "the warning to close", func() bool { return a.ConfirmState() == nil })
	if v := a.AIChatView(); len(v.Turns) != 4 {
		t.Errorf("cancelling leaves the conversation alone: %+v", v.Turns)
	}
	srv.Config.Handler = fakeOpenAIHandler("新的第一版。")
	tt.Click("重新生成")
	waitFor(t, tt, "the warning again", func() bool { return a.ConfirmState() != nil })
	tt.Click("移除并重新生成")
	waitFor(t, tt, "the regenerated reply", func() bool {
		return tt.HasText("新的第一版。") && a.ConfirmState() == nil
	})
	v := a.AIChatView()
	if len(v.Turns) != 2 || v.Turns[0].Content != "第一个问题" || v.Turns[1].Content != "新的第一版。" || tt.HasText("第二个问题") {
		t.Errorf("confirming removes the later exchange and keeps the question: %+v", v.Turns)
	}
	// The last reply needs no warning.
	srv.Config.Handler = fakeOpenAIHandler("再生成一次。")
	tt.Click("重新生成")
	waitFor(t, tt, "the direct regeneration", func() bool { return tt.HasText("再生成一次。") })
	if a.ConfirmState() != nil {
		t.Errorf("regenerating the last reply asks nothing: %+v", a.ConfirmState())
	}
}
