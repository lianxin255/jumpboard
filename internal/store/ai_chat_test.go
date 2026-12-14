package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func openChatStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustSession(t *testing.T, s *Store, ws, title string, at int64) AIChatSession {
	t.Helper()
	sess, err := s.CreateAIChatSession(ws, title, at)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func mustTurn(t *testing.T, s *Store, ws, sess, role, content string, at int64) int64 {
	t.Helper()
	id, err := s.AddAIChatTurn(ws, sess, role, content, at)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func draftJSON(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"name": name, "protocol": "tcp", "listenPort": 9000, "upstreamHost": "10.0.0.1", "upstreamPort": 3306})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestAIChatPersistenceAndSceneIsolation checks the database contract:
// history and pending drafts survive a reopen and remain per scene —
// now inside the scene's conversation, which the reopen finds again.
func TestAIChatPersistenceAndSceneIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	def := mustSession(t, s, DefaultWorkspaceID, "", 1)
	if _, err := s.AddAIChatTurn(DefaultWorkspaceID, def.ID, "user", "默认问题", 2); err != nil {
		t.Fatal(err)
	}
	home, err := s.CreateWorkspace("家里")
	if err != nil {
		t.Fatal(err)
	}
	homeSess := mustSession(t, s, home.ID, "", 3)
	if _, err := s.AddAIChatTurn(home.ID, homeSess.ID, "user", "家里问题", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defSessions, err := s.ListAIChatSessions(DefaultWorkspaceID)
	if err != nil || len(defSessions) != 1 || defSessions[0].ID != def.ID {
		t.Fatalf("default sessions = %+v, %v", defSessions, err)
	}
	turns, err := s.ListAIChatTurns(DefaultWorkspaceID, def.ID, 50)
	if err != nil || len(turns) != 1 || turns[0].Content != "默认问题" {
		t.Fatalf("default history = %+v, %v", turns, err)
	}
	other, err := s.ListAIChatTurns(home.ID, homeSess.ID, 50)
	if err != nil || len(other) != 1 || other[0].Content != "家里问题" {
		t.Fatalf("home history = %+v, %v", other, err)
	}
	if err := s.ClearAIChatTurns(DefaultWorkspaceID, def.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListAIChatTurns(DefaultWorkspaceID, def.ID, 50); len(got) != 0 {
		t.Errorf("default was not cleared: %+v", got)
	}
	if got, _ := s.ListAIChatTurns(home.ID, homeSess.ID, 50); len(got) != 1 {
		t.Errorf("home must not be cleared with default: %+v", got)
	}
}

// TestAIChatSessionsPerWorkspace: a scene lists only its own
// conversations, the most recently used first, and a rename sticks.
func TestAIChatSessionsPerWorkspace(t *testing.T) {
	s := openChatStore(t)
	home, err := s.CreateWorkspace("家里")
	if err != nil {
		t.Fatal(err)
	}
	a := mustSession(t, s, DefaultWorkspaceID, "第一段", 10)
	b := mustSession(t, s, DefaultWorkspaceID, "第二段", 20)
	mustSession(t, s, home.ID, "家里", 30)
	if err := s.TouchAIChatSession(a.ID, 40); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListAIChatSessions(DefaultWorkspaceID)
	if err != nil || len(list) != 2 {
		t.Fatalf("default sessions = %+v, %v", list, err)
	}
	if list[0].ID != a.ID || list[1].ID != b.ID {
		t.Errorf("most recently used first: got %s then %s, want %s then %s", list[0].ID, list[1].ID, a.ID, b.ID)
	}
	if list[0].Title != "第一段" || list[0].UpdatedAt != 40 {
		t.Errorf("touch must keep the title and move the time: %+v", list[0])
	}
	if err := s.RenameAIChatSession(b.ID, "映射 MySQL"); err != nil {
		t.Fatal(err)
	}
	list, _ = s.ListAIChatSessions(DefaultWorkspaceID)
	if list[1].Title != "映射 MySQL" {
		t.Errorf("rename lost: %+v", list[1])
	}
	other, err := s.ListAIChatSessions(home.ID)
	if err != nil || len(other) != 1 || other[0].WorkspaceID != home.ID {
		t.Fatalf("home sessions = %+v, %v", other, err)
	}
}

// TestAIChatTurnsBindToSession: turns carry their id, session and
// outcome; an edit rewrites one turn, a regeneration removes a reply and
// everything after it, and the trim keeps the newest per session.
func TestAIChatTurnsBindToSession(t *testing.T) {
	s := openChatStore(t)
	sess := mustSession(t, s, DefaultWorkspaceID, "", 1)
	other := mustSession(t, s, DefaultWorkspaceID, "", 2)
	u1 := mustTurn(t, s, DefaultWorkspaceID, sess.ID, "user", "问题一", 10)
	a1 := mustTurn(t, s, DefaultWorkspaceID, sess.ID, "assistant", "回答一", 11)
	u2 := mustTurn(t, s, DefaultWorkspaceID, sess.ID, "user", "问题二", 12)
	mustTurn(t, s, DefaultWorkspaceID, other.ID, "user", "别处的问题", 13)
	// A turn without a conversation has no owner and is refused, so no
	// reply can ever be shown under the wrong history.
	if _, err := s.AddAIChatTurn(DefaultWorkspaceID, "", "user", "没有归属", 14); err == nil {
		t.Fatal("a turn without a session must be refused")
	}

	turns, err := s.ListAIChatTurns(DefaultWorkspaceID, sess.ID, 50)
	if err != nil || len(turns) != 3 {
		t.Fatalf("session turns = %+v, %v", turns, err)
	}
	if turns[0].ID != u1 || turns[1].ID != a1 || turns[2].ID != u2 || turns[0].SessionID != sess.ID || turns[0].State != "" {
		t.Errorf("ids, session and default state wrong: %+v", turns)
	}
	if err := s.SetAIChatTurnOutcome(a1, "stopped", "", "草稿仅保留前 5 条"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAIChatTurn(u2, "改过的问题"); err != nil {
		t.Fatal(err)
	}
	turns, _ = s.ListAIChatTurns(DefaultWorkspaceID, sess.ID, 50)
	if turns[1].State != "stopped" || turns[1].Note != "草稿仅保留前 5 条" || turns[2].Content != "改过的问题" || turns[2].ID != u2 {
		t.Errorf("outcome and edit must land on the same rows: %+v", turns)
	}

	// Regenerating the first reply removes it and everything after.
	if err := s.DeleteAIChatTurnsFrom(sess.ID, a1); err != nil {
		t.Fatal(err)
	}
	turns, _ = s.ListAIChatTurns(DefaultWorkspaceID, sess.ID, 50)
	if len(turns) != 1 || turns[0].ID != u1 {
		t.Errorf("DeleteAIChatTurnsFrom kept the wrong rows: %+v", turns)
	}
	// Editing a question keeps it and drops what followed.
	a2 := mustTurn(t, s, DefaultWorkspaceID, sess.ID, "assistant", "回答二", 20)
	mustTurn(t, s, DefaultWorkspaceID, sess.ID, "user", "问题三", 21)
	if err := s.DeleteAIChatTurnsAfter(sess.ID, a2); err != nil {
		t.Fatal(err)
	}
	turns, _ = s.ListAIChatTurns(DefaultWorkspaceID, sess.ID, 50)
	if len(turns) != 2 || turns[1].ID != a2 {
		t.Errorf("DeleteAIChatTurnsAfter kept the wrong rows: %+v", turns)
	}
	// Another session is never touched, and the trim is per session.
	if got, _ := s.ListAIChatTurns(DefaultWorkspaceID, other.ID, 50); len(got) != 1 {
		t.Errorf("other session changed: %+v", got)
	}
	for i := 0; i < 5; i++ {
		mustTurn(t, s, DefaultWorkspaceID, sess.ID, "user", "更多", int64(30+i))
	}
	if err := s.TrimAIChatTurns(DefaultWorkspaceID, sess.ID, 3); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListAIChatTurns(DefaultWorkspaceID, sess.ID, 50); len(got) != 3 {
		t.Errorf("trim should keep the newest 3 of this session: %+v", got)
	}
}

// TestAIChatDraftOwnership: drafts belong to the reply that proposed
// them. A newer proposal turns the older pending set into a read-only
// history snapshot; only pending drafts can be edited, dropped or marked
// imported; deleting the reply deletes its drafts with it.
func TestAIChatDraftOwnership(t *testing.T) {
	s := openChatStore(t)
	sess := mustSession(t, s, DefaultWorkspaceID, "", 1)
	a1 := mustTurn(t, s, DefaultWorkspaceID, sess.ID, "assistant", "第一次", 10)
	a2 := mustTurn(t, s, DefaultWorkspaceID, sess.ID, "assistant", "第二次", 20)

	first := []AIChatDraft{{Proposed: draftJSON(t, "MySQL"), Explanation: "一"}, {Proposed: draftJSON(t, "Redis"), Explanation: "二"}}
	if err := s.SaveAIChatDrafts(DefaultWorkspaceID, sess.ID, a1, first); err != nil {
		t.Fatal(err)
	}
	drafts, err := s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if err != nil || len(drafts) != 2 {
		t.Fatalf("drafts = %+v, %v", drafts, err)
	}
	if drafts[0].TurnID != a1 || drafts[0].State != "pending" || drafts[0].SessionID != sess.ID || drafts[0].Operation != "create" {
		t.Errorf("first drafts must be pending and bound to their reply: %+v", drafts[0])
	}
	// Edit one, drop the other.
	edited := drafts[0]
	edited.Proposed = draftJSON(t, "MySQL 改")
	if err := s.UpdateAIChatDraft(edited); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAIChatDraft(drafts[1].ID); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if len(drafts) != 1 {
		t.Fatalf("after edit and drop: %+v", drafts)
	}
	var got map[string]any
	_ = json.Unmarshal(drafts[0].Proposed, &got)
	if got["name"] != "MySQL 改" {
		t.Errorf("edit lost: %s", drafts[0].Proposed)
	}

	// A second proposal demotes the first to history.
	if err := s.SaveAIChatDrafts(DefaultWorkspaceID, sess.ID, a2, []AIChatDraft{{Proposed: draftJSON(t, "SSH"), Explanation: "三"}}); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if len(drafts) != 2 || drafts[0].State != "history" || drafts[1].State != "pending" || drafts[1].TurnID != a2 {
		t.Fatalf("history then pending, ordered by reply: %+v", drafts)
	}
	// History is read-only: it cannot be edited, and a new proposal
	// never revives it.
	if err := s.UpdateAIChatDraft(drafts[0]); err == nil {
		t.Error("editing a history draft must be refused")
	}
	if err := s.SaveAIChatDrafts(DefaultWorkspaceID, sess.ID, a2, []AIChatDraft{{Proposed: draftJSON(t, "SSH 2")}}); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if len(drafts) != 2 || drafts[0].State != "history" || drafts[1].Proposed == nil {
		t.Errorf("re-saving the same reply replaces only its own set: %+v", drafts)
	}
	// Import marks the pending set only.
	if err := s.MarkAIChatDraftsImported(DefaultWorkspaceID, sess.ID); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if drafts[0].State != "history" || drafts[1].State != "imported" {
		t.Errorf("import must touch pending only: %+v", drafts)
	}
	// Deleting the reply that owns a card deletes the card with it.
	if err := s.DeleteAIChatTurnsFrom(sess.ID, a2); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if len(drafts) != 1 || drafts[0].TurnID != a1 {
		t.Errorf("the removed reply's drafts must go with it: %+v", drafts)
	}
	if err := s.ClearAIChatDrafts(DefaultWorkspaceID, sess.ID); err != nil {
		t.Fatal(err)
	}
	if drafts, _ = s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID); len(drafts) != 0 {
		t.Errorf("clear left drafts: %+v", drafts)
	}
}

// TestLegacyChatRowsAdopted: a database written before conversations
// existed — turns and drafts with no session — keeps its history: the
// scene's list adopts them into one conversation titled from its first
// question, and nothing is deleted.
func TestLegacyChatRowsAdopted(t *testing.T) {
	s := openChatStore(t)
	// The old app wrote the default scene's row itself before its first
	// turn; a database from that time has it.
	if _, err := s.DB().Exec(`INSERT OR IGNORE INTO workspaces (id, name, created_at) VALUES (?, '默认场景', 1)`, DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	// The old schema wrote rows without a session; the new columns
	// default to '' exactly as a migrated old database would hold them.
	for _, row := range []struct{ role, content string }{{"user", "把内网 MySQL 暴露到 9000"}, {"assistant", "```json\n{\"drafts\":[]}\n```"}} {
		if _, err := s.DB().Exec(`INSERT INTO ai_chat_turns (workspace_id, role, content, created_at) VALUES (?, ?, ?, ?)`, DefaultWorkspaceID, row.role, row.content, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB().Exec(`INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, 0, 'create', ?, '')`, DefaultWorkspaceID, string(draftJSON(t, "旧草稿"))); err != nil {
		t.Fatal(err)
	}

	sessions, err := s.ListAIChatSessions(DefaultWorkspaceID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("legacy rows must become one conversation: %+v, %v", sessions, err)
	}
	sess := sessions[0]
	if sess.Title != "把内网 MySQL 暴露到 9000" || sess.ID == "" {
		t.Errorf("title comes from the first question: %+v", sess)
	}
	turns, err := s.ListAIChatTurns(DefaultWorkspaceID, sess.ID, 50)
	if err != nil || len(turns) != 2 || turns[0].Content != "把内网 MySQL 暴露到 9000" {
		t.Fatalf("legacy turns must move into the conversation: %+v, %v", turns, err)
	}
	drafts, err := s.ListAIChatDrafts(DefaultWorkspaceID, sess.ID)
	if err != nil || len(drafts) != 1 || drafts[0].State != "pending" {
		t.Fatalf("legacy drafts must move too and stay pending: %+v, %v", drafts, err)
	}
	// A second listing is stable: no duplicate adoption.
	if again, _ := s.ListAIChatSessions(DefaultWorkspaceID); len(again) != 1 || again[0].ID != sess.ID {
		t.Errorf("adoption must run once: %+v", again)
	}
}

// TestMigrationsUpgradeLegacyAIChatTables opens a database whose chat
// tables predate conversations. The migration must add the owner and
// outcome columns without touching the old rows, and the defaults must
// match what a freshly created database would hold.
func TestMigrationsUpgradeLegacyAIChatTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(ddlFromSchema(t, "workspaces")); err != nil {
		t.Fatalf("building legacy workspaces: %v", err)
	}
	for _, ddl := range []string{
		`CREATE TABLE ai_chat_turns (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
			role TEXT NOT NULL CHECK(role IN ('user','assistant')),
			content TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE ai_chat_drafts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
			sort_order INTEGER NOT NULL DEFAULT 0,
			operation TEXT NOT NULL DEFAULT 'create' CHECK(operation IN ('create','update')),
			target_id TEXT,
			original TEXT,
			proposed TEXT NOT NULL,
			explanation TEXT NOT NULL DEFAULT ''
		)`,
	} {
		if _, err := legacy.Exec(ddl); err != nil {
			t.Fatalf("building legacy AI chat schema: %v", err)
		}
	}
	if _, err := legacy.Exec(`INSERT INTO workspaces (id, name, created_at) VALUES (?, '默认场景', 1)`, DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`INSERT INTO ai_chat_turns (workspace_id, role, content, created_at) VALUES (?, 'user', '旧问题', 10)`, DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, 0, 'create', ?, '说明')`,
		DefaultWorkspaceID, string(draftJSON(t, "旧草稿"))); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("opening the legacy chat database: %v", err)
	}
	defer s.Close()

	for table, required := range map[string][]string{
		"ai_chat_turns":  {"session_id", "state", "error", "note"},
		"ai_chat_drafts": {"session_id", "turn_id", "state"},
	} {
		cols, err := s.tableColumns(table)
		if err != nil {
			t.Fatalf("reading %s columns: %v", table, err)
		}
		for _, name := range required {
			if !cols[name] {
				t.Errorf("%s.%s missing after migration", table, name)
			}
		}
	}

	var sessionID, state, errMsg, note string
	if err := s.DB().QueryRow(`SELECT session_id, state, error, note FROM ai_chat_turns WHERE content = '旧问题'`).
		Scan(&sessionID, &state, &errMsg, &note); err != nil {
		t.Fatalf("reading migrated turn: %v", err)
	}
	if sessionID != "" || state != "" || errMsg != "" || note != "" {
		t.Errorf("migrated turn defaults = (%q, %q, %q, %q), want empty strings", sessionID, state, errMsg, note)
	}

	var draftSession string
	var turnID int64
	var draftState string
	if err := s.DB().QueryRow(`SELECT session_id, turn_id, state FROM ai_chat_drafts WHERE explanation = '说明'`).
		Scan(&draftSession, &turnID, &draftState); err != nil {
		t.Fatalf("reading migrated draft: %v", err)
	}
	if draftSession != "" || turnID != 0 || draftState != "pending" {
		t.Errorf("migrated draft defaults = (%q, %d, %q), want (\"\", 0, \"pending\")", draftSession, turnID, draftState)
	}

	for _, index := range []string{"idx_ai_chat_turns_workspace", "idx_ai_chat_drafts_workspace"} {
		var name string
		if err := s.DB().QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name); err != nil {
			t.Errorf("index %s missing after migration: %v", index, err)
		}
	}
}

// Legacy drafts were never bound to the reply that produced them. Adoption
// binds the set to the last assistant reply of the adopted conversation so a
// later reply demotes it for good instead of reviving it as pending.
func TestLegacyDraftsBindToTheirReply(t *testing.T) {
	s := openChatStore(t)
	if _, err := s.DB().Exec(`INSERT OR IGNORE INTO workspaces (id, name, created_at) VALUES (?, '默认场景', 1)`, DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	for i, row := range []struct{ role, content string }{
		{"user", "把内网 MySQL 暴露到 9000"}, {"assistant", "```json\n{\"drafts\":[]}\n```"},
		{"user", "再加一条 Redis"}, {"assistant", "```json\n{\"drafts\":[]}\n```"},
	} {
		if _, err := s.DB().Exec(`INSERT INTO ai_chat_turns (workspace_id, role, content, created_at) VALUES (?, ?, ?, ?)`, DefaultWorkspaceID, row.role, row.content, i+1); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range []string{"旧草稿一", "旧草稿二"} {
		if _, err := s.DB().Exec(`INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, ?, 'create', ?, '')`, DefaultWorkspaceID, i, string(draftJSON(t, name))); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := s.ListAIChatSessions(DefaultWorkspaceID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("legacy rows must become one conversation: %+v, %v", sessions, err)
	}
	turns, err := s.ListAIChatTurns(DefaultWorkspaceID, sessions[0].ID, 50)
	if err != nil || len(turns) != 4 {
		t.Fatalf("legacy turns must move into the conversation: %+v, %v", turns, err)
	}
	lastReply := turns[3].ID
	drafts, err := s.ListAIChatDrafts(DefaultWorkspaceID, sessions[0].ID)
	if err != nil || len(drafts) != 2 {
		t.Fatalf("legacy drafts must move into the conversation: %+v, %v", drafts, err)
	}
	for _, d := range drafts {
		if d.TurnID != lastReply {
			t.Errorf("a legacy draft must bind to the reply that produced it (turn %d), got turn %d: %s", lastReply, d.TurnID, d.Proposed)
		}
		if d.State != "pending" {
			t.Errorf("a legacy draft under its own reply stays pending: %+v", d)
		}
	}
	// A new reply with its own drafts demotes the adopted set for good.
	reply := mustTurn(t, s, DefaultWorkspaceID, sessions[0].ID, "assistant", "```json\n{\"drafts\":[]}\n```", 9)
	if err := s.SaveAIChatDrafts(DefaultWorkspaceID, sessions[0].ID, reply, []AIChatDraft{{Operation: "create", Proposed: draftJSON(t, "新草稿")}}); err != nil {
		t.Fatal(err)
	}
	after, err := s.ListAIChatDrafts(DefaultWorkspaceID, sessions[0].ID)
	if err != nil || len(after) != 3 {
		t.Fatalf("three drafts expected: %+v, %v", after, err)
	}
	for _, d := range after {
		if d.TurnID == reply {
			if d.State != "pending" {
				t.Errorf("the new reply's draft is pending: %+v", d)
			}
			continue
		}
		if d.State != "history" || d.TurnID != lastReply {
			t.Errorf("the adopted set must be history on its own reply after a newer reply: %+v", d)
		}
	}
	// A legacy draft can still be dropped from its read-only card.
	if err := s.DeleteAIChatDraft(drafts[0].ID); err != nil {
		t.Errorf("a legacy history draft can be dropped: %v", err)
	}
	if rest, _ := s.ListAIChatDrafts(DefaultWorkspaceID, sessions[0].ID); len(rest) != 2 {
		t.Errorf("the dropped draft stays gone: %+v", rest)
	}
	// Re-listing runs no second adoption and changes nothing.
	if again, _ := s.ListAIChatSessions(DefaultWorkspaceID); len(again) != 1 || again[0].ID != sessions[0].ID {
		t.Errorf("adoption must run once: %+v", again)
	}
	if same, _ := s.ListAIChatDrafts(DefaultWorkspaceID, sessions[0].ID); len(same) != 2 || same[0].TurnID != lastReply || same[0].State != "history" {
		t.Errorf("relisting must not revive the adopted set: %+v", same)
	}
}

// A conversation cleared by the old release left its drafts behind with no
// turn at all. They must survive as read-only history that can be dropped,
// never as pending drafts of a reply that does not exist.
func TestLegacyOrphanDraftsStayReadOnly(t *testing.T) {
	s := openChatStore(t)
	if _, err := s.DB().Exec(`INSERT OR IGNORE INTO workspaces (id, name, created_at) VALUES (?, '默认场景', 1)`, DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`INSERT INTO ai_chat_drafts (workspace_id, sort_order, operation, proposed, explanation) VALUES (?, 0, 'create', ?, '')`, DefaultWorkspaceID, string(draftJSON(t, "孤儿草稿"))); err != nil {
		t.Fatal(err)
	}
	sessions, err := s.ListAIChatSessions(DefaultWorkspaceID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("the leftovers get a conversation to live in: %+v, %v", sessions, err)
	}
	drafts, err := s.ListAIChatDrafts(DefaultWorkspaceID, sessions[0].ID)
	if err != nil || len(drafts) != 1 {
		t.Fatalf("the orphan draft must be listed: %+v, %v", drafts, err)
	}
	if drafts[0].State != "history" || drafts[0].TurnID != 0 {
		t.Errorf("an orphan is history with no reply, never pending: %+v", drafts[0])
	}
	if err := s.DeleteAIChatDraft(drafts[0].ID); err != nil {
		t.Errorf("an orphan draft can be dropped: %v", err)
	}
	if rest, _ := s.ListAIChatDrafts(DefaultWorkspaceID, sessions[0].ID); len(rest) != 0 {
		t.Errorf("the dropped orphan stays gone: %+v", rest)
	}
	if err := s.DeleteAIChatDraft(drafts[0].ID); err == nil {
		t.Error("dropping a draft that is already gone must be reported")
	}
}
