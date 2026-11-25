package appt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

// legacyChat seeds what the previous release left behind: turns and drafts
// with no conversation, exactly as a migrated database holds them.
func legacyChat(t *testing.T, a *App, withDraft bool) {
	t.Helper()
	db := a.Store.DB()
	if _, err := db.Exec(`INSERT OR IGNORE INTO workspaces (id, name, created_at) VALUES (?, '默认场景', 1)`, store.DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	for i, row := range []struct{ role, content string }{{"user", "把内网 MySQL 暴露到 9000"}, {"assistant", "```json\n{\"drafts\":[]}\n```"}} {
		if _, err := db.Exec(`INSERT INTO ai_chat_turns (workspace_id, role, content, created_at) VALUES (?, ?, ?, ?)`, store.DefaultWorkspaceID, row.role, row.content, i+1); err != nil {
			t.Fatal(err)
		}
	}
	if withDraft {
		proposed := `{"name":"旧草稿","protocol":"tcp","listenPort":9000,"upstreamHost":"10.0.0.1","upstreamPort":3306}`
		if _, err := db.Exec(`INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, 0, 'create', ?, '旧解释')`, store.DefaultWorkspaceID, proposed); err != nil {
			t.Fatal(err)
		}
	}
}

// chatSummaryPrefix is how the redacted mapping summary turn begins.
const chatSummaryPrefix = "当前场景的映射摘要"

// A legacy draft set belongs to the reply it was written with. A newer
// reply demotes it to history, and reading the store back must not revive
// it as pending on the new reply — whether or not the new reply carries
// drafts of its own.
func TestLegacyDraftsStayHistoryAfterNewReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		newDrafts   int
	}{
		{"plain reply", "纯文字回复。", 0},
		{"reply with drafts", chatReplyWithDrafts(19121, 19122), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := droppedApp(t)
			legacyChat(t, a, true)
			v := a.AIChatView()
			if len(v.Turns) != 2 || v.Turns[1].Card == nil || v.Turns[1].Card.State != ChatDraftPending || len(v.Turns[1].Card.Drafts) != 1 {
				t.Fatalf("the legacy draft starts pending under its own reply: %+v", v.Turns)
			}
			old := v.Turns[1].Card.Drafts[0]
			g := &chatGateway{reply: tc.reply}
			serveChat(t, a, g)
			if err := a.RunChatSync("继续"); err != nil {
				t.Fatal(err)
			}
			v = a.AIChatView()
			if len(v.Turns) != 4 {
				t.Fatalf("two more turns after the reply: %+v", v.Turns)
			}
			if v.Turns[1].Card == nil || v.Turns[1].Card.State != ChatDraftHistory {
				t.Errorf("the legacy set must be history once a new reply lands: %+v", v.Turns[1].Card)
			}
			if len(v.Drafts) != tc.newDrafts {
				t.Errorf("only the new reply's drafts are pending: %+v", v.Drafts)
			}
			session := v.Current
			// Leaving and coming back reads the store again.
			home, err := a.Store.CreateWorkspace("家里")
			if err != nil {
				t.Fatal(err)
			}
			if err := a.switchWorkspace(home.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.switchWorkspace(store.DefaultWorkspaceID); err != nil {
				t.Fatal(err)
			}
			a.SelectChatSession(session)
			v = a.AIChatView()
			if len(v.Turns) != 4 {
				t.Fatalf("the conversation is intact after reloading: %+v", v.Turns)
			}
			legacy, last := v.Turns[1].Card, v.Turns[3].Card
			if legacy == nil || legacy.State != ChatDraftHistory || len(legacy.Drafts) != 1 || legacy.Drafts[0].Mapping.Name != "旧草稿" {
				t.Errorf("the legacy set stays history on its own reply: %+v", legacy)
			}
			switch {
			case tc.newDrafts == 0 && last != nil:
				t.Errorf("a plain reply must not inherit the legacy drafts: %+v", last)
			case tc.newDrafts > 0 && (last == nil || last.State != ChatDraftPending || len(last.Drafts) != tc.newDrafts):
				t.Errorf("the new reply keeps only its own drafts: %+v", last)
			}
			if len(v.Drafts) != tc.newDrafts {
				t.Errorf("reloading must not revive the legacy set as pending: %+v", v.Drafts)
			}
			for _, d := range v.Drafts {
				if d.ID == old.ID {
					t.Errorf("the legacy draft must not be pending again: %+v", d)
				}
			}
			if _, err := a.UpdateChatDraft(old.ID, "改名", 9000, "10.0.0.1:3306"); err == nil {
				t.Error("a history draft cannot be edited")
			}
			if err := a.DropChatDraftByID(old.ID); err != nil {
				t.Errorf("a legacy draft can still be dropped for good: %v", err)
			}
			stored, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), session)
			for _, d := range stored {
				if d.ID == old.ID {
					t.Errorf("the dropped legacy draft stays gone: %+v", d)
				}
			}
			if again := a.AIChatView(); again.Turns[1].Card == nil || again.Turns[1].Card.State != ChatDraftDropped {
				t.Errorf("its card shows the set was dropped: %+v", again.Turns[1].Card)
			}
		})
	}
}

// A reply that finishes while its conversation is off screen (the user
// switched away, which stops it) still touches that conversation, and the
// in-memory list must then agree with the store's most-recent order.
func TestChatFinishedOffscreenSessionLeadsRecent(t *testing.T) {
	a := droppedApp(t)
	g := &gatedGateway{first: "默认场景的", rest: " 部分回复", reply: "完整回复。"}
	serveGated(t, a, g)
	done := make(chan error, 1)
	go func() { done <- a.RunChatSync("第一个问题") }()
	waitChat(t, a, "the stream to start", func(v ChatView) bool { return v.Busy && v.Partial != "" })
	first := a.AIChatView().Current
	a.NewChatSession()
	if v := a.AIChatView(); v.Current == first || len(v.Sessions) != 2 {
		t.Fatalf("a second conversation leads the list: %+v", v.Sessions)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitChat(t, a, "the stopped turn to land", func(v ChatView) bool {
		for _, s := range v.Sessions {
			if s.ID == first {
				return s.UpdatedAt > 0
			}
		}
		return false
	})
	v := a.AIChatView()
	if len(v.Sessions) != 2 || v.Sessions[0].ID != first {
		t.Errorf("the conversation whose reply just finished leads the list: %+v", v.Sessions)
	}
	stored, err := a.Store.ListAIChatSessions(a.ActiveWorkspace())
	if err != nil || len(stored) != 2 || stored[0].ID != first || stored[0].ID != v.Sessions[0].ID {
		t.Errorf("memory and store must agree on the order: store %+v, %v", stored, err)
	}
}

// A new conversation that was never used (no message, no draft, no request)
// is not kept once the user leaves it; a conversation with content always is.
func TestChatEmptyNewSessionNotKept(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: "好的。"}
	serveChat(t, a, g)
	if err := a.RunChatSync("第一个问题"); err != nil {
		t.Fatal(err)
	}
	first := a.AIChatView().Current
	a.NewChatSession()
	if v := a.AIChatView(); len(v.Sessions) != 2 || v.Current == first {
		t.Fatalf("a new conversation is opened: %+v", v.Sessions)
	}
	a.SelectChatSession(first)
	if v := a.AIChatView(); len(v.Sessions) != 1 || v.Sessions[0].ID != first {
		t.Errorf("leaving an untouched new conversation must not leave a shell behind: %+v", v.Sessions)
	}
	if stored, _ := a.Store.ListAIChatSessions(a.ActiveWorkspace()); len(stored) != 1 {
		t.Errorf("the shell must not be stored either: %+v", stored)
	}
	a.NewChatSession()
	used := a.AIChatView().Current
	if err := a.RunChatSync("第二个对话的问题"); err != nil {
		t.Fatal(err)
	}
	a.SelectChatSession(first)
	if v := a.AIChatView(); len(v.Sessions) != 2 {
		t.Errorf("a conversation with content is kept: %+v", v.Sessions)
	}
	// Leaving through a scene change drops the shell the same way.
	a.NewChatSession()
	home, err := a.Store.CreateWorkspace("家里")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.switchWorkspace(home.ID); err != nil {
		t.Fatal(err)
	}
	stored, _ := a.Store.ListAIChatSessions(store.DefaultWorkspaceID)
	if len(stored) != 2 {
		t.Errorf("an unused new conversation does not survive a scene change: %+v", stored)
	}
	for _, s := range stored {
		if s.ID != first && s.ID != used {
			t.Errorf("only the two conversations with content remain: %+v", stored)
		}
	}
}

// Drafts saved by a version whose「清空」removed the turns but kept the
// drafts come back as read-only history of their own — never lost, never
// pending, never dressed up as a model reply — and can be dropped for good.
func TestLegacyOrphanDraftsRecoverReadOnly(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: "好的。"}
	serveChat(t, a, g)
	db := a.Store.DB()
	if _, err := db.Exec("INSERT OR IGNORE INTO workspaces (id, name, created_at) VALUES (?, '默认场景', 1)", store.DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	proposed := `{"name":"遗留的 MySQL","protocol":"tcp","listenPort":9000,"upstreamHost":"10.0.0.1","upstreamPort":3306}`
	if _, err := db.Exec("INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, 0, 'create', ?, '旧版本留下的')", store.DefaultWorkspaceID, proposed); err != nil {
		t.Fatal(err)
	}
	v := a.AIChatView()
	if len(v.Turns) != 0 || len(v.Drafts) != 0 || len(v.Recovered) != 1 || v.Recovered[0].Mapping.Name != "遗留的 MySQL" || v.Recovered[0].State != ChatDraftHistory {
		t.Fatalf("an orphan draft is recovered read-only, apart from any reply: turns %d drafts %d recovered %+v", len(v.Turns), len(v.Drafts), v.Recovered)
	}
	if err := a.ImportChatDrafts(); err == nil {
		t.Fatal("an orphan draft is never imported")
	}
	if errs, err := a.UpdateChatDraft(v.Recovered[0].ID, "改名", 9000, "10.0.0.1:3306"); err == nil || errs != nil {
		t.Fatal("an orphan draft is read-only")
	}
	if err := a.RunChatSync("继续"); err != nil {
		t.Fatal(err)
	}
	v = a.AIChatView()
	if len(v.Turns) != 2 || v.Turns[1].Card != nil || len(v.Drafts) != 0 || len(v.Recovered) != 1 {
		t.Fatalf("the orphan stays apart from the new reply: %+v / %d recovered", v.Turns, len(v.Recovered))
	}
	if err := a.DropChatDraftByID(v.Recovered[0].ID); err != nil {
		t.Fatalf("an orphan draft can be dropped for good: %v", err)
	}
	if v := a.AIChatView(); len(v.Recovered) != 0 || len(v.Drafts) != 0 {
		t.Fatalf("dropped for good: %+v", v.Recovered)
	}
	if stored, _ := a.Store.ListAIChatDrafts(store.DefaultWorkspaceID, v.Current); len(stored) != 0 {
		t.Fatalf("the store keeps no trace: %+v", stored)
	}
}

// A view is a snapshot: whatever the page writes into it (conflict marks,
// edited names) must not leak into the app's state or the next view.
func TestChatViewIsASnapshot(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: chatReplyWithDrafts(19131, 19132)}
	serveChat(t, a, g)
	if err := a.RunChatSync("给两条草稿"); err != nil {
		t.Fatal(err)
	}
	v1 := a.AIChatView()
	if len(v1.Turns) != 2 || v1.Turns[1].Card == nil || len(v1.Turns[1].Card.Drafts) != 2 || len(v1.Drafts) != 2 {
		t.Fatalf("two pending drafts under the reply: %+v", v1.Turns)
	}
	v1.Turns[1].Card.Drafts[0].Conflict = "页面写入的冲突"
	v1.Turns[1].Card.State = "页面改过的状态"
	v1.Turns[0].Content = "页面改过的问题"
	v1.Drafts[0].Mapping.Name = "页面改过的名字"
	v1.Drafts[1].Original = &model.Mapping{Name: "页面塞进去的原规则"}
	v2 := a.AIChatView()
	card := v2.Turns[1].Card
	if v2.Turns[0].Content != "给两条草稿" || card == nil || card.State != ChatDraftPending || card.Drafts[0].Conflict != "" || v2.Drafts[0].Mapping.Name != "内网 MySQL" || v2.Drafts[1].Original != nil {
		t.Errorf("a view must be a snapshot: %+v / %+v", v2.Turns[0], card)
	}
}

// The batch import runs the form's own validation. A draft the form would
// refuse (HTTPS rules without certificate paths or without a domain) is
// refused by name with the way out, and nothing is written.
func TestImportChatDraftsRefusesIncompleteDrafts(t *testing.T) {
	a := droppedApp(t)
	g := &chatGateway{reply: "```json\n{\"drafts\":[" +
		`{"name":"加密站","protocol":"https","listenPort":0,"serverNames":"git.example.com","upstreamHost":"10.0.0.8","upstreamPort":8443,"explanation":"HTTPS"},` +
		`{"name":"无域名","protocol":"https","listenPort":0,"serverNames":"","upstreamHost":"10.0.0.9","upstreamPort":8443,"explanation":"缺域名"}]}` + "\n```"}
	serveChat(t, a, g)
	if err := a.RunChatSync("给两条草稿"); err != nil {
		t.Fatal(err)
	}
	v := a.AIChatView()
	if len(v.Drafts) != 2 {
		t.Fatalf("both drafts reach the review: %+v (note %q)", v.Drafts, v.Note)
	}
	// What the full form still refuses travels with the draft, by the
	// form's own field, so the review can show it before any edit.
	if p := v.Drafts[0].Problems; p["TLSCertPath"] != "HTTPS 需要证书和私钥路径" {
		t.Errorf("the HTTPS draft carries what it lacks: %+v", p)
	}
	if p := v.Drafts[1].Problems; p["ServerNames"] != "HTTPS 需要 server_name" {
		t.Errorf("the domain-less draft carries what it lacks: %+v", p)
	}
	// A panel edit is kept even while the rest of the rule is incomplete;
	// the refusals come back instead of a dead end.
	problems, err := a.UpdateChatDraft(v.Drafts[0].ID, "加密站改名", 0, "10.0.0.8:8443")
	if err != nil || problems["TLSCertPath"] != "HTTPS 需要证书和私钥路径" {
		t.Errorf("the edit lands and the refusals are reported: %v, %v", problems, err)
	}
	again := a.AIChatView()
	if again.Drafts[0].Mapping.Name != "加密站改名" || again.Turns[1].Card.Drafts[0].Mapping.Name != "加密站改名" {
		t.Errorf("the valid field is kept in the draft and its card: %+v", again.Drafts[0].Mapping)
	}
	stored, _ := a.Store.ListAIChatDrafts(a.ActiveWorkspace(), again.Current)
	if len(stored) != 2 || !strings.Contains(string(stored[0].Proposed), "加密站改名") {
		t.Errorf("the kept edit is persisted: %+v", stored)
	}
	err = a.ImportChatDrafts()
	if err == nil || !strings.Contains(err.Error(), "加密站") || !strings.Contains(err.Error(), "HTTPS 需要证书和私钥路径") || !strings.Contains(err.Error(), "无域名") || !strings.Contains(err.Error(), "HTTPS 需要 server_name") || !strings.Contains(err.Error(), "填入表单") {
		t.Errorf("incomplete drafts must be refused by name with the way out: %v", err)
	}
	if ms, _ := a.Store.ListMappings(a.ActiveWorkspace()); len(ms) != 0 {
		t.Errorf("nothing may be written: %+v", ms)
	}
	if v := a.AIChatView(); len(v.Drafts) != 2 || v.Turns[1].Card.State != ChatDraftPending {
		t.Errorf("the drafts stay for the form: %+v", v.Drafts)
	}
}

// The request carries what the page says it carries: the redacted mapping
// summary plus at most the client's window of recent turns — the summary is
// never the turn the window cuts — for every history setting.
func TestChatContextMatchesWireWindow(t *testing.T) {
	for _, tc := range []struct {
		level   string
		mapping bool
		turns   int  // conversation turns on the wire
		msgs    int  // every message on the wire, system prompt included
		lead    bool // the kept history starts with a reply, as after a trim
		lone    int  // user turns whose reply never came, at the end
	}{
		{"all", true, 18, 20, false, 9}, // a ragged end: the cut lands on a question, the slot keeps the summary in
		{"all", true, 19, 21, false, 0},
		{"all", true, 19, 21, true, 0},
		{"20", true, 19, 21, false, 0},
		{"8", true, 7, 9, true, 0},
		{"all", false, 19, 20, false, 0},
		{"8", false, 7, 8, false, 0},
		{"4", false, 3, 4, true, 0},
	} {
		name := tc.level
		if tc.mapping {
			name += "+summary"
		}
		if tc.lead {
			name += "+lead"
		}
		if tc.lone > 0 {
			name += "+ragged"
		}
		t.Run(name, func(t *testing.T) {
			a := droppedApp(t)
			if err := a.SetAIChatTurns(tc.level); err != nil {
				t.Fatal(err)
			}
			if tc.mapping {
				if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{ID: "m1", Name: "内网 MySQL", Protocol: model.TCP, ListenPort: 9000, UpstreamHost: "10.0.0.5", UpstreamPort: 3306, Enabled: true, ListenPath: "/"}); err != nil {
					t.Fatal(err)
				}
				a.Reload()
			}
			a.NewChatSession()
			session := a.AIChatView().Current
			if tc.lead {
				if _, err := a.Store.AddAIChatTurn(a.ActiveWorkspace(), session, ai.RoleAssistant, "开场白", 0); err != nil {
					t.Fatal(err)
				}
			}
			pairs := 15
			if tc.lone > 0 {
				pairs = 10
			}
			for i := 0; i < pairs; i++ {
				if _, err := a.Store.AddAIChatTurn(a.ActiveWorkspace(), session, ai.RoleUser, fmt.Sprintf("问题 %d", i), int64(2*i+1)); err != nil {
					t.Fatal(err)
				}
				if _, err := a.Store.AddAIChatTurn(a.ActiveWorkspace(), session, ai.RoleAssistant, fmt.Sprintf("回答 %d", i), int64(2*i+2)); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < tc.lone; i++ {
				if _, err := a.Store.AddAIChatTurn(a.ActiveWorkspace(), session, ai.RoleUser, fmt.Sprintf("没有回复的问题 %d", i), int64(100+i)); err != nil {
					t.Fatal(err)
				}
			}
			home, err := a.Store.CreateWorkspace("家里")
			if err != nil {
				t.Fatal(err)
			}
			if err := a.switchWorkspace(home.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.switchWorkspace(store.DefaultWorkspaceID); err != nil {
				t.Fatal(err)
			}
			g := &chatGateway{reply: "好。"}
			serveChat(t, a, g)
			if err := a.RunChatSync("继续"); err != nil {
				t.Fatal(err)
			}
			g.mu.Lock()
			msgs := append([]ai.ChatTurn(nil), g.msgs...)
			g.mu.Unlock()
			if len(msgs) == 0 || msgs[0].Role != "system" {
				t.Fatalf("the request starts with the system prompt: %+v", msgs)
			}
			body := msgs[1:]
			summary := -1
			for i, m := range body {
				if strings.HasPrefix(m.Content, chatSummaryPrefix) {
					summary = i
				}
			}
			if tc.mapping && summary != 0 {
				t.Errorf("the mapping summary must lead the history, got index %d: %+v", summary, body)
			}
			if !tc.mapping && summary != -1 {
				t.Errorf("no summary without rules in the scene: %+v", body)
			}
			recent := body
			if summary == 0 {
				recent = body[1:]
			}
			if len(recent) != tc.turns || len(msgs) != tc.msgs {
				t.Errorf("%d recent turns in %d messages on the wire, want %d in %d: first %q, last %q", len(recent), len(msgs), tc.turns, tc.msgs, recent[0].Content, recent[len(recent)-1].Content)
				t.Logf("WIRE %s", func() string {
					var s []string
					for _, m := range body {
						s = append(s, m.Content)
					}
					return strings.Join(s, "|")
				}())
			}
			// The page's own number is the wire's number.
			if said := a.ChatContextTurns(); said != len(recent) {
				t.Errorf("the page says %d recent turns, the wire carries %d", said, len(recent))
			}
			if has := a.ChatContextHasSummary(); has != (summary == 0) {
				t.Errorf("the page says summary %v, the wire has it at %d", has, summary)
			}
			if recent[0].Role != ai.RoleUser || recent[len(recent)-1].Content != "继续" {
				t.Errorf("the window starts on a question and ends with the new one: %+v", recent)
			}
			for _, m := range recent[:len(recent)-1] {
				if m.Content == "继续" {
					t.Errorf("the question is sent once: %+v", recent)
				}
			}
		})
	}
}
