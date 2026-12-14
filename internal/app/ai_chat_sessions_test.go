package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

// gatedGateway streams its first reply in two halves — the first half at
// once, the second only once the test lets it go or the request is
// cancelled — so a reply can be cut short mid-stream. Later requests
// answer whole.
type gatedGateway struct {
	mu      sync.Mutex
	first   string
	rest    string
	reply   string
	calls   int
	release chan struct{}
}

func (g *gatedGateway) handler(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.calls++
	n := g.calls
	first, rest, reply, release := g.first, g.rest, g.reply, g.release
	g.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	if n > 1 {
		writeDelta(w, fl, reply)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		return
	}
	writeDelta(w, fl, first)
	select {
	case <-release:
	case <-r.Context().Done():
		return
	}
	writeDelta(w, fl, rest)
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

func writeDelta(w http.ResponseWriter, fl http.Flusher, text string) {
	data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
	_, _ = w.Write([]byte("data: " + string(data) + "\n\n"))
	fl.Flush()
}

// serveGated wires a gated gateway in as the app's AI endpoint.
func serveGated(t *testing.T, a *App, g *gatedGateway) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(g.handler))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "chat-model"); err != nil {
		t.Fatal(err)
	}
}

// waitChat polls the chat state until cond holds, failing the test if it
// never does.
func waitChat(t *testing.T, a *App, what string, cond func(v ChatView) bool) ChatView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := a.AIChatView()
		if cond(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %+v", what, v)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestChatSessionsPerScene pins the conversation list: every scene has
// its own conversations, a new conversation starts empty and goes to the
// top of the list, and coming back to a scene reopens the one left.
func TestChatSessionsPerScene(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: "回复一"}
	serveChat(t, a, g)

	if err := a.RunChatSync("默认场景的问题"); err != nil {
		t.Fatal(err)
	}
	v := a.AIChatView()
	if len(v.Sessions) != 1 || v.Current != v.Sessions[0].ID || v.Sessions[0].Title != "默认场景的问题" {
		t.Fatalf("first conversation = %+v current %q", v.Sessions, v.Current)
	}
	first := v.Sessions[0].ID

	a.NewChatSession()
	v = a.AIChatView()
	if len(v.Sessions) != 2 || v.Current == first || v.Current == "" || len(v.Turns) != 0 {
		t.Fatalf("new conversation = %+v current %q turns %+v", v.Sessions, v.Current, v.Turns)
	}
	second := v.Current
	if v.Sessions[0].ID != second {
		t.Fatalf("the new conversation must lead the list: %+v", v.Sessions)
	}
	if err := a.RunChatSync("第二个会话"); err != nil {
		t.Fatal(err)
	}
	if v = a.AIChatView(); len(v.Sessions) != 2 || v.Sessions[0].Title != "第二个会话" {
		t.Fatalf("talking must not add conversations: %+v", v.Sessions)
	}

	home, err := a.Store.CreateWorkspace("家里")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.switchWorkspace(home.ID); err != nil {
		t.Fatal(err)
	}
	v = a.AIChatView()
	if len(v.Sessions) != 0 || v.Current != "" || len(v.Turns) != 0 {
		t.Fatalf("another scene must start without conversations: %+v current %q", v.Sessions, v.Current)
	}
	if err := a.RunChatSync("家里的问题"); err != nil {
		t.Fatal(err)
	}
	if v = a.AIChatView(); len(v.Sessions) != 1 || v.Sessions[0].Title != "家里的问题" {
		t.Fatalf("home conversation = %+v", v.Sessions)
	}

	if err := a.switchWorkspace(store.DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	v = a.AIChatView()
	if len(v.Sessions) != 2 || v.Current != second || len(v.Turns) != 2 || v.Turns[0].Content != "第二个会话" {
		t.Fatalf("coming back must reopen the conversation left: %+v current %q turns %+v", v.Sessions, v.Current, v.Turns)
	}
}

// TestStopChatKeepsPartial pins the stop button: the reply already on
// screen stays, marked as cut short, no draft is taken from it — even
// though the part that arrived holds a complete draft block — and the
// request ends at once.
func TestStopChatKeepsPartial(t *testing.T) {
	a := droppedApp(t)
	stoppedFirst := "先给草稿：\n\n```json\n{\"drafts\":[{\"name\":\"内网 MySQL\",\"protocol\":\"tcp\",\"listenPort\":" + itoa(chatPorts[0]) + ",\"upstreamHost\":\"192.168.1.10\",\"upstreamPort\":3306}]}\n```\n\n还要再说明"
	g := &gatedGateway{first: stoppedFirst, rest: "还在路上的部分", release: make(chan struct{})}
	serveGated(t, a, g)

	done := make(chan error, 1)
	go func() { done <- a.RunChatSync("介绍一下") }()
	waitChat(t, a, "the first half", func(v ChatView) bool { return v.Partial == stoppedFirst && v.Busy })

	a.StopChat()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stopping must not surface as a failure: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not end the request")
	}
	v := a.AIChatView()
	if v.Busy || v.Streaming || v.Partial != "" || v.ErrText != "" {
		t.Fatalf("state after stop = %+v", v)
	}
	if len(v.Turns) != 2 || v.Turns[1].Role != ai.RoleAssistant || v.Turns[1].State != "stopped" || v.Turns[1].Content != stoppedFirst {
		t.Fatalf("the partial reply must stay, marked stopped: %+v", v.Turns)
	}
	if v.Turns[1].Card != nil && len(v.Turns[1].Card.Drafts) != 0 {
		t.Fatalf("a stopped reply must not carry drafts: %+v", v.Turns[1].Card)
	}
	if len(v.Drafts) != 0 {
		t.Fatalf("nothing of a stopped reply may wait for import: %+v", v.Drafts)
	}
	if storedDrafts, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), v.Current); len(storedDrafts) != 0 {
		t.Fatalf("a stopped reply must not leave drafts to import: %+v", storedDrafts)
	}
	sess := v.Current
	stored, _ := a.Store.ListAIChatTurns(a.ActiveWorkspace(), sess, 50)
	if len(stored) != 2 || stored[1].State != "stopped" || stored[1].Content != stoppedFirst {
		t.Fatalf("the stopped reply must be stored as such: %+v", stored)
	}
	close(g.release)
	if v = a.AIChatView(); v.Turns[1].Content != stoppedFirst {
		t.Fatalf("late fragments must not land in a stopped reply: %+v", v.Turns)
	}
}

// TestSceneSwitchCancelsStream pins the isolation between scenes: a
// reply still streaming when the scene changes is cut short where it
// was, and nothing of it follows into the new scene.
func TestSceneSwitchCancelsStream(t *testing.T) {
	a := droppedApp(t)
	g := &gatedGateway{first: "默认场景的部分", rest: "尾巴", reply: "家里的完整回复", release: make(chan struct{})}
	serveGated(t, a, g)

	done := make(chan error, 1)
	go func() { done <- a.RunChatSync("默认场景的问题") }()
	waitChat(t, a, "the stream to start", func(v ChatView) bool { return v.Streaming })
	left := a.AIChatView().Current

	home, err := a.Store.CreateWorkspace("家里")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.switchWorkspace(home.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("switching scenes must end the old request")
	}
	v := a.AIChatView()
	if v.Busy || v.Streaming || v.Partial != "" || len(v.Turns) != 0 {
		t.Fatalf("the new scene must start clean: %+v", v)
	}
	if err := a.RunChatSync("家里的问题"); err != nil {
		t.Fatal(err)
	}
	v = a.AIChatView()
	if len(v.Turns) != 2 || v.Turns[1].Content != "家里的完整回复" || strings.Contains(v.Turns[1].Content, "默认场景") {
		t.Fatalf("the home reply must be its own: %+v", v.Turns)
	}
	if err := a.switchWorkspace(store.DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	a.SelectChatSession(left)
	v = a.AIChatView()
	if len(v.Turns) != 2 || v.Turns[1].State != "stopped" || v.Turns[1].Content != "默认场景的部分" {
		t.Fatalf("the old scene keeps the part that arrived, stopped: %+v", v.Turns)
	}
}

// TestLateStreamIsolated pins the isolation between conversations: a new
// conversation cancels the old reply, and the reply of the new one never
// shows under the old.
func TestLateStreamIsolated(t *testing.T) {
	a := droppedApp(t)
	g := &gatedGateway{first: "A 的部分", rest: "A 的尾巴", reply: "B 的完整回复", release: make(chan struct{})}
	serveGated(t, a, g)

	done := make(chan error, 1)
	go func() { done <- a.RunChatSync("A 的问题") }()
	waitChat(t, a, "A's stream", func(v ChatView) bool { return v.Partial == "A 的部分" })
	a.NewChatSession()
	<-done
	v := a.AIChatView()
	if v.Busy || len(v.Turns) != 0 || v.Partial != "" {
		t.Fatalf("the new conversation must start empty and idle: %+v", v)
	}
	sessionB := v.Current
	if err := a.RunChatSync("B 的问题"); err != nil {
		t.Fatal(err)
	}
	v = a.AIChatView()
	if len(v.Turns) != 2 || v.Turns[1].Content != "B 的完整回复" || v.Turns[1].State != "" {
		t.Fatalf("B's conversation = %+v", v.Turns)
	}
	a.SelectChatSession(v.Sessions[1].ID)
	v = a.AIChatView()
	if v.Current == sessionB || len(v.Turns) != 2 || v.Turns[1].Content != "A 的部分" || v.Turns[1].State != "stopped" {
		t.Fatalf("A's conversation keeps its own part: %+v", v.Turns)
	}
}

// TestRetryDoesNotDuplicateUserTurn pins the retry after a failure: the
// question is asked again, not added again.
func TestRetryDoesNotDuplicateUserTurn(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: ""}
	serveChat(t, a, g)

	if err := a.RunChatSync(chatAsk()); err == nil {
		t.Fatal("an empty reply must fail")
	}
	v := a.AIChatView()
	// The failure is a reply row of its own — the page shows the reason
	// and the retry under the question — and it is saved, so a restart
	// still offers the retry.
	if len(v.Turns) != 2 || v.Turns[0].Content != chatAsk() || v.Turns[1].Role != ai.RoleAssistant || v.Turns[1].State != ChatTurnFailed || v.Turns[1].Content != "" || v.ErrText == "" {
		t.Fatalf("a failed round keeps the question and the error: %+v err %q", v.Turns, v.ErrText)
	}
	g.reply = chatReplyWithDrafts(chatPorts[0], chatPorts[1])
	failed := v.Turns[1].ID
	a.RetryChat()
	v = waitChat(t, a, "the retry to finish", func(v ChatView) bool { return !v.Busy && len(v.Turns) == 2 && v.Turns[1].ID != failed })
	if v.Turns[1].Role != ai.RoleAssistant || v.Turns[1].State != "" || v.ErrText != "" {
		t.Fatalf("retry = %+v err %q", v.Turns, v.ErrText)
	}
	stored, _ := a.Store.ListAIChatTurns(a.ActiveWorkspace(), v.Current, 50)
	if len(stored) != 2 {
		t.Fatalf("the retry must not add the question twice: %+v", stored)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	questions := 0
	for _, m := range g.msgs {
		if m.Content == chatAsk() {
			questions++
		}
	}
	if questions != 1 {
		t.Fatalf("the retried request must carry the question once, got %d in %+v", questions, g.msgs)
	}
}

// TestRegenerateReplacesReply pins 重新生成: the reply and its drafts are
// replaced in place, the question keeps its row, nothing is appended.
func TestRegenerateReplacesReply(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: chatReplyWithDrafts(chatPorts[0], chatPorts[1])}
	serveChat(t, a, g)
	if err := a.RunChatSync(chatAsk()); err != nil {
		t.Fatal(err)
	}
	v := a.AIChatView()
	question, reply := v.Turns[0], v.Turns[1]
	if reply.Card == nil || reply.Card.State != "pending" || len(reply.Card.Drafts) != 2 || reply.Card.Drafts[0].TurnID != reply.ID {
		t.Fatalf("round one card = %+v", reply.Card)
	}
	g.reply = "换一种：\n\n```json\n{\"drafts\":[{\"name\":\"内网 MySQL\",\"protocol\":\"tcp\",\"listenPort\":" + itoa(chatPorts[0]+10) + ",\"upstreamHost\":\"192.168.1.10\",\"upstreamPort\":3306}]}\n```\n"
	if err := a.RegenerateChat(reply.ID); err != nil {
		t.Fatal(err)
	}
	v = waitChat(t, a, "the regeneration", func(v ChatView) bool { return !v.Busy && len(v.Turns) == 2 && v.Turns[1].ID != reply.ID })
	if v.Turns[0].ID != question.ID || v.Turns[0].Content != chatAsk() {
		t.Fatalf("the question must keep its row: %+v", v.Turns[0])
	}
	if v.Turns[1].Card == nil || len(v.Turns[1].Card.Drafts) != 1 || v.Turns[1].Card.Drafts[0].TurnID != v.Turns[1].ID {
		t.Fatalf("the new reply owns the new drafts: %+v", v.Turns[1].Card)
	}
	stored, _ := a.Store.ListAIChatTurns(a.ActiveWorkspace(), v.Current, 50)
	if len(stored) != 2 || stored[0].ID != question.ID {
		t.Fatalf("regenerating must replace, not append: %+v", stored)
	}
	drafts, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), v.Current)
	if len(drafts) != 1 || drafts[0].TurnID != v.Turns[1].ID || drafts[0].State != "pending" {
		t.Fatalf("the replaced reply's drafts must go with it: %+v", drafts)
	}
}

// TestEditChatTruncates pins 修改问题: the question's text changes in
// place, what followed is removed and regenerated, and drafts owned by a
// removed reply go with it.
func TestEditChatTruncates(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: chatReplyWithDrafts(chatPorts[0], chatPorts[1])}
	serveChat(t, a, g)
	a.RunChatSync(chatAsk())
	g.reply = "好的，已了解。"
	a.RunChatSync("第二问")
	v := a.AIChatView()
	if len(v.Turns) != 4 {
		t.Fatalf("two rounds = %+v", v.Turns)
	}
	u1, a1, u2, a2 := v.Turns[0], v.Turns[1], v.Turns[2], v.Turns[3]

	if err := a.EditChatMessage(u2.ID, "第二问，改过了"); err != nil {
		t.Fatal(err)
	}
	v = waitChat(t, a, "the edited round", func(v ChatView) bool { return !v.Busy && len(v.Turns) == 4 && v.Turns[3].ID != a2.ID })
	if v.Turns[2].ID != u2.ID || v.Turns[2].Content != "第二问，改过了" {
		t.Fatalf("the edited question keeps its row with new text: %+v", v.Turns[2])
	}
	// The new reply brings its own set, which is now the conversation's
	// pending one; the earlier reply keeps its set as history, read-only.
	if v.Turns[1].ID != a1.ID || v.Turns[1].Card == nil || v.Turns[1].Card.State != "history" || len(v.Turns[1].Card.Drafts) != 2 {
		t.Fatalf("an earlier reply's drafts stay as history: %+v", v.Turns[1].Card)
	}

	if err := a.EditChatMessage(u1.ID, "第一问，改过了"); err != nil {
		t.Fatal(err)
	}
	v = waitChat(t, a, "the first edited round", func(v ChatView) bool { return !v.Busy && len(v.Turns) == 2 && v.Turns[1].ID != a1.ID })
	if v.Turns[0].ID != u1.ID || v.Turns[0].Content != "第一问，改过了" {
		t.Fatalf("first question edited in place: %+v", v.Turns[0])
	}
	if v.Turns[1].Card != nil && len(v.Turns[1].Card.Drafts) != 0 {
		t.Fatalf("the removed reply's drafts must not survive: %+v", v.Turns[1].Card)
	}
	if drafts, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), v.Current); len(drafts) != 0 {
		t.Fatalf("drafts of a removed reply must be deleted: %+v", drafts)
	}
}

// TestDraftCardsBoundToReply pins the card rule: a reply's drafts hang
// under that reply; a later reply with drafts turns the earlier set into
// read-only history that cannot be dropped or edited again.
func TestDraftCardsBoundToReply(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: chatReplyWithDrafts(chatPorts[0], chatPorts[1])}
	serveChat(t, a, g)
	a.RunChatSync(chatAsk())
	g.reply = "```json\n{\"drafts\":[{\"name\":\"内网 Redis\",\"protocol\":\"tcp\",\"listenPort\":" + itoa(chatPorts[0]+20) + ",\"upstreamHost\":\"192.168.1.11\",\"upstreamPort\":6379}]}\n```\n"
	a.RunChatSync("再来一条")
	v := a.AIChatView()
	first, second := v.Turns[1], v.Turns[3]
	if first.Card == nil || first.Card.State != "history" || len(first.Card.Drafts) != 2 {
		t.Fatalf("the earlier reply's card must be history: %+v", first.Card)
	}
	if second.Card == nil || second.Card.State != "pending" || len(second.Card.Drafts) != 1 {
		t.Fatalf("the latest reply's card must be pending: %+v", second.Card)
	}
	if len(v.Drafts) != 1 || v.Drafts[0].TurnID != second.ID {
		t.Fatalf("only the latest set is pending: %+v", v.Drafts)
	}
	old := first.Card.Drafts[0]
	// History is read-only — never edited, never imported — but it can be
	// dropped for good; it never comes back as pending.
	if _, err := a.UpdateChatDraft(old.ID, "改名", 19199, "10.0.0.1:3306"); err == nil || !strings.Contains(err.Error(), "待审") {
		t.Fatalf("history must not be editable, got %v", err)
	}
	if err := a.DropChatDraftByID(old.ID); err != nil {
		t.Fatalf("history can be dropped for good: %v", err)
	}
	stored, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), v.Current)
	if len(stored) != 2 || stored[0].State != "history" || stored[1].State != "pending" {
		t.Fatalf("stored states = %+v", stored)
	}
}

// TestUpdateChatDraftValidates pins the review panel's edits: a pending
// draft's name, port and target are checked with the form's own rules
// before anything is written.
func TestUpdateChatDraftValidates(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: chatReplyWithDrafts(chatPorts[0], chatPorts[1])}
	serveChat(t, a, g)
	a.RunChatSync(chatAsk())
	d := a.AIChatView().Drafts[0]
	target := "10.0.0.12:3306"

	if errs, err := a.UpdateChatDraft(d.ID, "", chatPorts[0], target); err != nil || errs["Name"] != "请填写名称" {
		t.Fatalf("empty name = %v, %v", errs, err)
	}
	if errs, err := a.UpdateChatDraft(d.ID, "名字", 0, target); err != nil || errs["ListenPort"] != "请填写监听端口" {
		t.Fatalf("empty port = %v, %v", errs, err)
	}
	if errs, err := a.UpdateChatDraft(d.ID, "名字", 70000, target); err != nil || errs["ListenPort"] != "端口应为 1-65535" {
		t.Fatalf("port out of range = %v, %v", errs, err)
	}
	if errs, err := a.UpdateChatDraft(d.ID, "名字", chatPorts[0], "不是地址"); err != nil || errs["Target"] == "" {
		t.Fatalf("bad target = %v, %v", errs, err)
	}
	if stored, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), a.AIChatView().Current); len(stored) != 2 || stored[0].ID != d.ID {
		t.Fatalf("a failed edit must write nothing: %+v", stored)
	}
	if errs, err := a.UpdateChatDraft(d.ID, "内网 MySQL 改", chatPorts[0]+5, "10.0.0.12:3307"); errs != nil || err != nil {
		t.Fatalf("valid edit = %v, %v", errs, err)
	}
	v := a.AIChatView()
	got := v.Drafts[0]
	if got.ID != d.ID || got.Mapping.Name != "内网 MySQL 改" || got.Mapping.ListenPort != chatPorts[0]+5 || got.Mapping.UpstreamHost != "10.0.0.12" || got.Mapping.UpstreamPort != 3307 {
		t.Fatalf("edited draft = %+v", got.Mapping)
	}
	stored, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), v.Current)
	var m model.Mapping
	if err := json.Unmarshal(stored[0].Proposed, &m); err != nil || m.Name != "内网 MySQL 改" || m.ListenPort != chatPorts[0]+5 {
		t.Fatalf("the edit must be stored: %+v %v", stored[0].Proposed, err)
	}
}

// TestLegacyConversationAdopted pins the upgrade: a database from before
// conversations existed keeps its history as one conversation, and the
// drafts it held stay pending under the reply that is on screen last.
func TestLegacyConversationAdopted(t *testing.T) {
	a := droppedApp(t)
	db := a.Store.DB()
	for _, row := range []struct{ role, content string }{{"user", "把内网 MySQL 暴露到 9000"}, {"assistant", "```json\n{\"drafts\":[{\"name\":\"旧草稿\",\"protocol\":\"tcp\",\"listenPort\":9000,\"upstreamHost\":\"10.0.0.1\",\"upstreamPort\":3306}]}\n```\n"}, {"user", "再加一条"}} {
		if _, err := db.Exec(`INSERT INTO ai_chat_turns (workspace_id, role, content, created_at) VALUES (?, ?, ?, ?)`, a.ActiveWorkspace(), row.role, row.content, 1); err != nil {
			t.Fatal(err)
		}
	}
	legacy, _ := json.Marshal(model.Mapping{Name: "旧草稿", Enabled: true, Protocol: "tcp", ListenPort: 9000, UpstreamHost: "10.0.0.1", UpstreamPort: 3306})
	if _, err := db.Exec(`INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, 0, 'create', ?, '旧')`, a.ActiveWorkspace(), string(legacy)); err != nil {
		t.Fatal(err)
	}

	v := a.AIChatView()
	if len(v.Sessions) != 1 || v.Sessions[0].Title != "把内网 MySQL 暴露到 9000" || v.Current != v.Sessions[0].ID {
		t.Fatalf("legacy rows must become one conversation: %+v current %q", v.Sessions, v.Current)
	}
	if len(v.Turns) != 3 || v.Turns[0].Content != "把内网 MySQL 暴露到 9000" {
		t.Fatalf("legacy turns = %+v", v.Turns)
	}
	if v.Turns[1].Card == nil || v.Turns[1].Card.State != "pending" || len(v.Turns[1].Card.Drafts) != 1 || v.Turns[1].Card.Drafts[0].Mapping.Name != "旧草稿" {
		t.Fatalf("the legacy draft must stay pending under its reply: %+v", v.Turns[1].Card)
	}
	if len(v.Drafts) != 1 {
		t.Fatalf("pending drafts = %+v", v.Drafts)
	}
	g := &chatGateway{reply: "接着聊。"}
	serveChat(t, a, g)
	if err := a.RunChatSync("继续"); err != nil {
		t.Fatal(err)
	}
	if v = a.AIChatView(); len(v.Sessions) != 1 || len(v.Turns) != 5 {
		t.Fatalf("talking must stay in the adopted conversation: %+v turns %d", v.Sessions, len(v.Turns))
	}
}

// 已导入的草稿在重开会话后仍应只读，再点导入也不能新增映射。
func TestPropReopeningImportedDraftsKeepsTheSameMappings(t *testing.T) {
	for count := 1; count <= 5; count++ {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			a := newTestApp(t)
			ports := make(map[int]bool)
			var items []string
			for len(items) < count {
				port := sparePort(t)
				if ports[port] {
					continue
				}
				ports[port] = true
				items = append(items, fmt.Sprintf(`{"name":"rule-%d","protocol":"tcp","listenPort":%d,"upstreamHost":"127.0.0.1","upstreamPort":8000}`, len(items), port))
			}
			reply := "{\"drafts\":[" + strings.Join(items, ",") + "]}"
			serveChat(t, a, &chatGateway{reply: "```json\n" + reply + "\n```"})
			if err := a.RunChatSync("生成规则"); err != nil {
				t.Fatal(err)
			}
			initial := a.AIChatView()
			scene := a.ActiveWorkspace()
			if len(initial.Drafts) != count {
				t.Fatalf("got %d pending drafts, want %d", len(initial.Drafts), count)
			}
			// A free-port probe cannot reserve the port until ImportChatDrafts
			// binds it. Another test process can win that race, so retry the
			// still-pending set on fresh ports without weakening the assertions
			// about what a successful import writes.
			for attempt := 0; ; attempt++ {
				err := a.ImportChatDrafts()
				if err == nil {
					break
				}
				// Keep the retry loop bounded, but leave enough room for the
				// unavoidable probe-then-bind race on a busy machine. A
				// retry only changes the still-pending draft ports; every
				// assertion about the successful import remains unchanged.
				if attempt == 20 || !strings.Contains(err.Error(), "监听端口不可用") {
					t.Fatal(err)
				}
				for _, d := range a.AIChatView().Drafts {
					var port int
					for port == 0 || ports[port] {
						port = sparePort(t)
					}
					ports[port] = true
					target := fmt.Sprintf("%s:%d", d.Mapping.UpstreamHost, d.Mapping.UpstreamPort)
					if errs, err := a.UpdateChatDraft(d.ID, d.Mapping.Name, port, target); err != nil || len(errs) != 0 {
						t.Fatalf("retry draft %d on port %d: errors=%v, err=%v", d.ID, port, errs, err)
					}
				}
			}
			rows := func() []model.Mapping {
				t.Helper()
				ms, err := a.Store.ListMappings(scene)
				if err != nil {
					t.Fatal(err)
				}
				return ms
			}
			before := rows()
			if len(before) != count {
				t.Fatalf("first import wrote %d mappings, want %d", len(before), count)
			}
			a.NewChatSession()
			if a.AIChatView().Current == initial.Current {
				t.Fatal("session did not switch")
			}
			a.SelectChatSession(initial.Current)
			reopened := a.AIChatView()
			if reopened.Current != initial.Current {
				t.Fatal("session did not reopen")
			}
			if len(reopened.Drafts) != 0 {
				t.Errorf("%d imported drafts pending after reopen", len(reopened.Drafts))
			}
			history, err := a.Store.ListAIChatDrafts(scene, initial.Current)
			if err != nil || len(history) != count {
				t.Fatalf("stored drafts=%d, err=%v", len(history), err)
			}
			for i, d := range history {
				if d.ID != initial.Drafts[i].ID || d.State != ChatDraftImported {
					t.Errorf("draft %d after reopen: id=%d state=%s", i, d.ID, d.State)
				}
			}
			if err := a.ImportChatDrafts(); err == nil {
				t.Error("second import reported success")
			}
			if after := rows(); !slices.Equal(before, after) {
				t.Errorf("second attempt changed mappings: before=%d after=%d", len(before), len(after))
			}
		})
	}
}
