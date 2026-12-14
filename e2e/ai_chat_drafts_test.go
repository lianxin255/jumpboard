package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/app"
	"github.com/lianxin255/jumpboard/internal/model"
)

// chatDraftAsk is the question the draft tests ask; chatDraftReply is the
// fake model's answer: a readable sentence and two usable drafts.
const (
	chatDraftAsk   = "把内网 MySQL 和 Redis 分别暴露到 19105/19106"
	chatDraftReply = "两条映射如下：\n\n```json\n{\"drafts\":[" +
		`{"name":"内网 MySQL","protocol":"tcp","listenPort":19105,"upstreamHost":"192.168.1.10","upstreamPort":3306,"explanation":"数据库"},` +
		`{"name":"内网 Redis","protocol":"tcp","listenPort":19106,"upstreamHost":"192.168.1.11","upstreamPort":6379,"explanation":"缓存"}` +
		"]}\n```\n\n导入前可再调整端口。"
)

// chatWithDrafts runs one round that ends in two pending drafts and waits
// for the reply's card to be on screen.
func chatWithDrafts(t *testing.T, w, h int) (*app.App, *ui.Tester) {
	t.Helper()
	a := testApp(t)
	srv := fakeOpenAI(t, chatDraftReply)
	a.SetAI(srv.URL, "chat-model")
	tt := openChat(t, a, w, h)
	fillField(t, tt, "消息", chatDraftAsk)
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the reply and its draft card", func() bool {
		return tt.HasText("两条映射如下") && tt.HasText("2 条草稿 · 尚未导入") && tt.HasText("审阅草稿")
	})
	return a, tt
}

// TestAIChatDraftCardOpensReview pins the chat-first rule: the reply reads
// like prose with a small card under it, drafts stay out of the way until
// the user asks for them, and the card is the way in.
func TestAIChatDraftCardOpensReview(t *testing.T) {
	_, tt := chatWithDrafts(t, 1280, 800)

	// Drafts are collapsed by default: the review panel is closed (its
	// title and import button are not on screen), and the page carries no
	// editor for a draft.
	if _, ok := tt.Find("待审草稿"); ok {
		t.Fatalf("drafts must not take the screen before the user asks: %v", tt.Texts())
	}
	if _, ok := tt.Find("导入 2 条"); ok {
		t.Fatalf("the import action must wait for the review: %v", tt.Texts())
	}
	// The header's 草稿 button counts what waits.
	if !tt.HasText("草稿 2") {
		t.Fatalf("the header should count the pending drafts: %v", tt.Texts())
	}
	// The card itself stays compact: the rows, the state, the way in.
	if !tt.HasText("待审") || !tt.HasText("内网 MySQL") || !tt.HasText("内网 Redis") {
		t.Errorf("the card should list the drafts: %v", tt.Texts())
	}

	tt.Click("审阅草稿")
	waitFor(t, tt, "the review panel", func() bool { return tt.HasText("尚未导入") && tt.HasText("导入 2 条") })
	if !tt.HasText("名称") || !tt.HasText("本地端口") || !tt.HasText("目标地址") {
		t.Errorf("the panel should offer the draft's fields: %v", tt.Texts())
	}
	tt.Click("收起草稿面板")
	waitFor(t, tt, "the panel closed", func() bool {
		_, open := tt.Find("待审草稿")
		return !open
	})
	if !tt.HasText("2 条草稿 · 尚未导入") {
		t.Errorf("closing the panel must keep the card: %v", tt.Texts())
	}
	// The header button reopens it.
	tt.Click("草稿 2")
	waitFor(t, tt, "the panel reopened", func() bool {
		_, open := tt.Find("待审草稿")
		return open
	})
	if _, edit := tt.Find("导入 2 条"); !edit {
		t.Errorf("the reopened panel must offer the import: %v", tt.Texts())
	}
}

// TestAIChatHistoryCardReadOnly: a second reply with drafts turns the first
// reply's drafts into a read-only snapshot. The old card keeps its rows and
// loses its way in; the panel never edits it; nothing re-imports it.
func TestAIChatHistoryCardReadOnly(t *testing.T) {
	a, tt := chatWithDrafts(t, 1280, 800)
	v := a.AIChatView()
	firstReply := v.Turns[len(v.Turns)-1].ID

	// Round two: one new draft, which demotes round one's set. The reply
	// comes from a new fake, so the app is pointed at it first.
	srv := fakeOpenAI(t, "```json\n{\"drafts\":["+
		`{"name":"内网 Git","protocol":"tcp","listenPort":19107,"upstreamHost":"192.168.1.12","upstreamPort":80,"explanation":"git"}`+
		"]}\n```")
	a.SetAI(srv.URL, "chat-model")
	fillField(t, tt, "消息", "再加一条 Git")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the second reply's card", func() bool {
		return tt.HasText("1 条草稿 · 尚未导入") && tt.HasText("内网 Git")
	})
	if !tt.HasText("2 条草稿 · 历史记录") || !tt.HasText("仅回看") {
		t.Fatalf("the first reply's drafts must become a read-only snapshot: %v", tt.Texts())
	}
	if tt.HasText("历史草稿仅供回看；最新待审草稿在后续回复中") == false {
		t.Errorf("the history card should say where the pending drafts are: %v", tt.Texts())
	}
	// No way back in from the snapshot: the history card carries no
	// button, while the pending card under it still offers 审阅草稿.
	if _, ok := tt.Find("查看草稿"); ok {
		t.Errorf("a history card must not open anything: %v", tt.Texts())
	}
	if _, ok := tt.Find("审阅草稿"); !ok {
		t.Errorf("the pending card should still open the review: %v", tt.Texts())
	}
	// The snapshot is read-only from the app's side as well: the first
	// reply's drafts are no longer pending and cannot be edited or dropped.
	v = a.AIChatView()
	var history []app.AIDraft
	for _, turn := range v.Turns {
		if turn.ID == firstReply && turn.Card != nil {
			history = turn.Card.Drafts
		}
	}
	if len(history) != 2 {
		t.Fatalf("the first reply should keep its two drafts as history: %+v", v.Turns)
	}
	for _, d := range history {
		if d.State != "history" {
			t.Errorf("demoted draft must be history: %+v", d)
		}
		if _, err := a.UpdateChatDraft(d.ID, "改名", 19199, "10.0.0.9:80"); err == nil {
			t.Errorf("a history draft must refuse edits: %+v", d)
		}
	}
	// History is read-only but not a burden: it can be dropped for good,
	// and nothing comes back as pending.
	for _, d := range history {
		if err := a.DropChatDraftByID(d.ID); err != nil {
			t.Errorf("a history draft can be dropped for good: %v", err)
		}
	}
	if kept, err := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), v.Current); err != nil || len(kept) != 1 || kept[0].State != "pending" {
		t.Errorf("only the pending draft survives: %v %v", kept, err)
	}
	// Importing works on the pending set only: one rule, not three.
	tt.Click("草稿 1")
	waitFor(t, tt, "the panel on the pending set", func() bool { return tt.HasText("导入 1 条") })
	if tt.HasText("内网 MySQL") && tt.HasText("导入 2 条") {
		t.Errorf("the panel must not offer the history set: %v", tt.Texts())
	}
}

// TestAIChatDropDrafts: dropping a draft in the panel updates the card and
// the header count in place, and 丢弃全部 leaves a card that says so.
func TestAIChatDropDrafts(t *testing.T) {
	a, tt := chatWithDrafts(t, 1280, 800)
	tt.Click("审阅草稿")
	waitFor(t, tt, "the panel", func() bool { return tt.HasText("导入 2 条") })
	tt.Click("丢弃草稿 内网 MySQL")
	waitFor(t, tt, "one draft left", func() bool {
		return tt.HasText("导入 1 条") && tt.HasText("草稿 1") && tt.HasText("1 条草稿 · 尚未导入")
	})
	// The question itself names MySQL, so the check is on the card's and
	// the panel's own lines: the draft's drop button and row are gone.
	if _, ok := tt.Find("丢弃草稿 内网 MySQL"); ok {
		t.Errorf("the dropped draft must leave the panel: %v", tt.Texts())
	}
	if !tt.HasText("丢弃草稿 内网 Redis") {
		t.Errorf("the kept draft must stay in the panel: %v", tt.Texts())
	}
	tt.Click("丢弃全部")
	confirm(t, tt, "丢弃")
	waitFor(t, tt, "everything dropped", func() bool { return tt.HasText("草稿已全部丢弃") })
	if tt.HasText("草稿 1") {
		t.Errorf("the header count must clear: %v", tt.Texts())
	}
	v := a.AIChatView()
	if len(v.Drafts) != 0 {
		t.Fatalf("no draft may stay pending: %+v", v.Drafts)
	}
}

// TestAIChatContextPanelTruthful: the header's context toggle explains what
// the request carries — the current conversation, the scene's redacted
// mapping summary — without claiming the raw question stays local.
func TestAIChatContextPanelTruthful(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "好的。")
	a.SetAI(srv.URL, "chat-model")
	tt := openChat(t, a, 1280, 800)
	if tt.HasText("其他对话不发送") {
		t.Fatal("the context note must stay closed until asked for")
	}
	tt.Click("查看发送给模型的内容")
	waitFor(t, tt, "the context panel", func() bool { return tt.HasText("其他对话不发送") })
	for _, want := range []string{"最近对话", "当前场景", "规则脱敏", "TLS 路径", fmt.Sprintf("当前对话的最近 %d 轮", a.ChatContextTurns())} {
		if !tt.HasText(want) {
			t.Errorf("the context panel should mention %q: %v", want, tt.Texts())
		}
	}
	if !a.ChatContextHasSummary() && !tt.HasText("本次不发送映射摘要") {
		t.Errorf("an empty scene says so instead of promising a summary: %v", tt.Texts())
	}
	// With a rule in the scene the summary is on the wire, and the panel
	// names exactly the fields it carries — the app's own allow-list — and
	// nothing it does not.
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{ID: "m1", Name: "内网 MySQL", Protocol: model.TCP, ListenPort: 9000, UpstreamHost: "10.0.0.5", UpstreamPort: 3306, Enabled: true, ListenPath: "/"}); err != nil {
		t.Fatal(err)
	}
	a.Reload()
	tt.Frame()
	for _, want := range []string{"id、分组、启用状态、协议、监听端口、域名、路径、上游地址和代理模式"} {
		if !tt.HasText(want) {
			t.Errorf("the summary's real fields should be named (%q): %v", want, tt.Texts())
		}
	}
	if tt.HasText("本次不发送映射摘要") {
		t.Errorf("a scene with a rule does send the summary: %v", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if text == "不会发送任何内容" || text == "不会发送原文" {
			t.Errorf("the note must not claim nothing leaves the machine: %q", text)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if tt.HasText("其他对话不发送") {
		t.Error("Escape must close the context panel")
	}
}

// TestAIChatReviewPanelNeverCoversComposer: the review panel floats over the
// messages, never over the composer, at both the desktop and the narrowest
// size the window allows.
func TestAIChatReviewPanelNeverCoversComposer(t *testing.T) {
	for _, sz := range [][2]int{{1280, 800}, {960, 640}} {
		a, tt := chatWithDrafts(t, sz[0], sz[1])
		tt.Click("审阅草稿")
		waitFor(t, tt, "the panel", func() bool { return tt.HasText("尚未导入") })
		in, ok := tt.Find("消息")
		if !ok {
			t.Fatalf("%v: composer missing", sz)
		}
		panel, ok := tt.Find("待审草稿")
		if !ok {
			t.Fatalf("%v: the panel's title is missing", sz)
		}
		// The panel's title sits above the composer's top edge, and the
		// panel's own box ends above it too: the composer stays whole.
		if panel.Y >= in.Y {
			t.Errorf("%v: the panel must stay above the composer: panel=%+v composer=%+v", sz, panel, in)
		}
		// The send button is still reachable: it sits right of the field
		// and the panel does not take its place.
		send, _ := tt.Find("发送")
		if send.X < in.X || send.Y < in.Y {
			t.Errorf("%v: the send button must stay beside the field: field=%+v send=%+v", sz, in, send)
		}
		a.Close()
	}
}

// TestAIChatReviewEditsAndImports: the panel's fields follow the app's
// validation as the user types — a bad port disables the import and says
// why, the stored draft stays as it was — and a confirmed import writes the
// drafts into the scene without applying them.
func TestAIChatReviewEditsAndImports(t *testing.T) {
	a, tt := chatWithDrafts(t, 1280, 800)
	tt.Click("审阅草稿")
	waitFor(t, tt, "the panel", func() bool { _, ok := tt.Find("导入 2 条"); return ok })

	// An empty name is caught by the rule form's own validation (the same
	// check as the manual form), reported under the draft, and blocks the
	// import until the name is back.
	fillField(t, tt, "草稿名称 内网 MySQL", " ")
	waitFor(t, tt, "the refused name", func() bool {
		return tt.HasText("请先修正 1 处") && tt.HasText("请填写名称")
	})
	if _, ok := tt.Find("导入 2 条"); ok {
		t.Errorf("a draft without a name must disable the import: %v", tt.Texts())
	}
	fillField(t, tt, "草稿名称 内网 MySQL", "内网 MySQL")
	waitFor(t, tt, "the import back after the name", func() bool { return tt.HasText("导入 2 条") })

	// A port out of range is refused on the spot: the import says how many
	// fields are wrong, the reason sits under the draft, and the card keeps
	// the stored value.
	fillField(t, tt, "草稿本地端口 内网 MySQL", "70000")
	waitFor(t, tt, "the refused port", func() bool {
		return tt.HasText("请先修正 1 处") && tt.HasText("端口应为 1-65535")
	})
	if _, ok := tt.Find("导入 2 条"); ok {
		t.Errorf("an invalid draft must disable the import: %v", tt.Texts())
	}
	if !tt.HasText("127.0.0.1:19105") {
		t.Errorf("the card must keep the stored port while the edit is refused: %v", tt.Texts())
	}

	// The fix is taken as typed: the card follows the draft.
	fillField(t, tt, "草稿本地端口 内网 MySQL", "19125")
	waitFor(t, tt, "the fixed port", func() bool {
		return tt.HasText("导入 2 条") && tt.HasText("127.0.0.1:19125")
	})

	// Import asks first, then writes — and still does not apply.
	tt.Click("导入 2 条")
	waitFor(t, tt, "the import asks", func() bool { return tt.HasText("把 2 条草稿写入当前场景") })
	confirm(t, tt, "导入")
	ws := a.ActiveWorkspace()
	waitFor(t, tt, "the rules stored", func() bool {
		list, _ := a.Store.ListMappings(ws)
		return len(list) == 2
	})
	list, _ := a.Store.ListMappings(ws)
	for _, m := range list {
		if m.Name == "内网 MySQL" && m.ListenPort != 19125 {
			t.Errorf("the edited port must be what gets written: %+v", m)
		}
		if listening, _ := a.RuleState(m.ID); listening {
			t.Errorf("「%s」must not start forwarding on its own", m.Name)
		}
	}
	if !a.Dirty() {
		t.Error("an import marks the configuration dirty, like a save")
	}
	waitFor(t, tt, "the imported card", func() bool {
		return tt.HasText("2 条草稿 · 已导入") && tt.HasText("导入完成") &&
			tt.HasText("已写入当前场景，点「应用配置」后才会生效")
	})
	if _, still := tt.Find("导入 2 条"); still {
		t.Errorf("the import button must give way once imported: %v", tt.Texts())
	}
}

// chatHTTPSReply proposes an HTTPS rule the form cannot save as-is: the
// model's draft format has no certificate paths.
const chatHTTPSReply = "```json\n{\"drafts\":[" +
	`{"name":"加密站","protocol":"https","listenPort":%d,"serverNames":"git.example.com","upstreamHost":"10.0.0.8","upstreamPort":8443,"explanation":"HTTPS"}` +
	"]}\n```"

// TestAIChatReviewShowsEveryRefusal: a refusal that comes from a field the
// review panel does not show (certificate paths) is still spelled out by
// name, and the way out — the full form, carrying the edits that are valid —
// stays open.
func TestAIChatReviewShowsEveryRefusal(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, fmt.Sprintf(chatHTTPSReply, freePort(t)))
	a.SetAI(srv.URL, "chat-model")
	tt := openChat(t, a, 1280, 800)
	fillField(t, tt, "消息", "生成 HTTPS 草稿")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "the HTTPS draft card", func() bool { return tt.HasText("1 条草稿 · 尚未导入") })
	tt.Click("审阅草稿")
	waitFor(t, tt, "the panel", func() bool { _, ok := tt.Find("待审草稿"); return ok })
	// Before any edit the panel already says what the form would refuse, by
	// the form's own words, and the import counts it — no dead end.
	if !tt.HasText("HTTPS 需要证书和私钥路径") || !tt.HasText("请先修正 1 处") || tt.HasText("导入 1 条") {
		t.Errorf("before any edit the panel lists what the form would refuse: %v", tt.Texts())
	}
	fillField(t, tt, "草稿名称 加密站", "加密站改名")
	waitFor(t, tt, "the edited name on the button", func() bool { _, ok := tt.Find("填入表单 加密站改名"); return ok })
	if !tt.HasText("HTTPS 需要证书和私钥路径") || !tt.HasText("请先修正 1 处") {
		t.Errorf("the refusal stays visible and counted after the edit: %v", tt.Texts())
	}
	if _, ok := tt.Find("填入表单 加密站改名"); !ok {
		t.Errorf("a refusal outside the panel must still lead to the full form: %v", tt.Texts())
	}
	if _, ok := tt.Find("填入表单 加密站"); ok {
		t.Errorf("the form path carries the edited name: %v", tt.Texts())
	}
	tt.Click("填入表单 加密站改名")
	waitFor(t, tt, "the form", func() bool {
		open, _, f, _ := a.FormState()
		return open && f.Name == "加密站改名"
	})
	_, _, f, _ := a.FormState()
	if f.ServerNames != "git.example.com" || f.UpstreamHost != "10.0.0.8" || f.TLSCertPath != "" || !strings.HasPrefix(f.Protocol, "HTTPS") {
		t.Errorf("the form keeps every field the draft carried: %+v", f)
	}
	// Saving from the form is refused by its own validation — the ordinary
	// rule, not relaxed for the draft — and the field is named on the form.
	if err := a.SaveForm(); err == nil || err.Error() != "表单有 1 处需要修正" {
		t.Errorf("the form itself refuses the incomplete rule: %v", err)
	}
	if _, _, _, errs := a.FormState(); errs["TLSCertPath"] != "HTTPS 需要证书和私钥路径" {
		t.Errorf("the form names the missing certificate: %v", errs)
	}
	// Dropping the draft still works from the panel after the refusal.
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the form to close", func() bool { open, _, _, _ := a.FormState(); return !open })
	// The draft moved into the form, as 填入表单 has always done: nothing
	// is left pending behind it.
	if v := a.AIChatView(); len(v.Drafts) != 0 {
		t.Errorf("the draft is consumed by the form: %+v", v.Drafts)
	}
}
