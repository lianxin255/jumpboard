// The AI chat's persistence: a scene's conversations, each turn and
// draft with a stable owner. A conversation is a session row; a turn
// belongs to exactly one session and carries the outcome of its request
// (complete, stopped with the part that arrived, or failed); a draft
// belongs to the assistant turn that proposed it and sits in one of three
// states — pending (waiting for a decision), imported, or history (an
// earlier proposal kept read-only under its own reply once a later reply
// proposed a new set). Deleting a turn deletes the drafts it owns, so a
// card can never outlive the reply it hangs under.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/lianxin255/jumpboard/internal/model"
)

// AIChatSession is one conversation in a scene.
type AIChatSession struct {
	ID          string
	WorkspaceID string
	Title       string
	CreatedAt   int64
	UpdatedAt   int64
}

// AIChatTurn is one message of a conversation. State is "" for a reply
// that completed, "stopped" for one the user cut short (Content is what
// arrived), and "failed" for one whose request broke (Error says why).
type AIChatTurn struct {
	ID          int64
	SessionID   string
	WorkspaceID string
	Role        string
	Content     string
	State       string
	Error       string
	Note        string
	CreatedAt   int64
}

// AIChatDraft is one proposed mapping, bound to the turn that proposed
// it. State is "pending", "imported" or "history".
type AIChatDraft struct {
	ID          int64
	SessionID   string
	WorkspaceID string
	TurnID      int64
	State       string
	Operation   string
	TargetID    string
	Original    *json.RawMessage
	Proposed    json.RawMessage
	Explanation string
}

// ensureDefaultWorkspace gives a Store opened directly (as storage tests
// and importers do) the same valid default scene opening the App has. It
// reads first: the scene is there in every app that has opened, and a
// write naming it would count as a rule change for the frame caches. The
// caller holds writeMu.
func (s *Store) ensureDefaultWorkspace() error {
	err := s.db.QueryRow(`SELECT 1 FROM workspaces WHERE id = ?`, DefaultWorkspaceID).Scan(new(int))
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO workspaces (id, name, created_at) VALUES (?, ?, ?)`, DefaultWorkspaceID, DefaultWorkspaceName, nowMillis())
	return err
}

// CreateAIChatSession adds an empty conversation to a scene.
func (s *Store) CreateAIChatSession(workspaceID, title string, at int64) (AIChatSession, error) {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	sess := AIChatSession{ID: newID(), WorkspaceID: workspaceID, Title: strings.TrimSpace(title), CreatedAt: at, UpdatedAt: at}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if workspaceID == DefaultWorkspaceID {
		if err := s.ensureDefaultWorkspace(); err != nil {
			return AIChatSession{}, err
		}
	}
	if _, err := s.db.Exec(`INSERT INTO ai_chat_sessions (id, workspace_id, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		sess.ID, sess.WorkspaceID, sess.Title, sess.CreatedAt, sess.UpdatedAt); err != nil {
		return AIChatSession{}, fmt.Errorf("creating AI chat session: %w", err)
	}
	return sess, nil
}

// ListAIChatSessions returns a scene's conversations, the most recently
// used first. Rows written before conversations existed — turns and
// drafts with no session — are adopted into one conversation on the way,
// titled from their first question, so an upgrade keeps every history.
func (s *Store) ListAIChatSessions(workspaceID string) ([]AIChatSession, error) {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	if err := s.adoptLegacyChat(workspaceID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id, workspace_id, title, created_at, updated_at FROM ai_chat_sessions WHERE workspace_id = ? ORDER BY updated_at DESC, id`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("listing AI chat sessions: %w", err)
	}
	defer rows.Close()
	var out []AIChatSession
	for rows.Next() {
		var sess AIChatSession
		if err := rows.Scan(&sess.ID, &sess.WorkspaceID, &sess.Title, &sess.CreatedAt, &sess.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// adoptLegacyChat moves the scene's session-less rows into one
// conversation. It runs on each listing and does nothing when there is
// nothing to adopt.
func (s *Store) adoptLegacyChat(workspaceID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var pending int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM ai_chat_turns WHERE workspace_id = ? AND session_id = '') + (SELECT COUNT(*) FROM ai_chat_drafts WHERE workspace_id = ? AND session_id = '')`, workspaceID, workspaceID).Scan(&pending); err != nil {
		return fmt.Errorf("checking legacy AI chat rows: %w", err)
	}
	if pending == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowMillis()
	id := newID()
	title := "历史对话"
	var first sql.NullString
	_ = tx.QueryRow(`SELECT content FROM ai_chat_turns WHERE workspace_id = ? AND session_id = '' AND role = 'user' ORDER BY created_at, id LIMIT 1`, workspaceID).Scan(&first)
	if first.Valid && strings.TrimSpace(first.String) != "" {
		title = ChatTitle(first.String)
	}
	if _, err := tx.Exec(`INSERT INTO ai_chat_sessions (id, workspace_id, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, id, workspaceID, title, now, now); err != nil {
		return fmt.Errorf("adopting legacy AI chat: %w", err)
	}
	if _, err := tx.Exec(`UPDATE ai_chat_turns SET session_id = ? WHERE workspace_id = ? AND session_id = ''`, id, workspaceID); err != nil {
		return fmt.Errorf("adopting legacy AI chat turns: %w", err)
	}
	// The old release kept one draft set per scene with no reply behind
	// it. It belongs to the last reply of the conversation it was written
	// in; a set that outlived every reply (the old clear removed turns
	// only) has nothing to attach to and becomes history on the spot: it
	// can be looked at and dropped, never imported.
	if _, err := tx.Exec(`UPDATE ai_chat_drafts SET turn_id = COALESCE((SELECT MAX(id) FROM ai_chat_turns WHERE session_id = ? AND role = 'assistant'), 0), session_id = ? WHERE workspace_id = ? AND session_id = ''`, id, id, workspaceID); err != nil {
		return fmt.Errorf("adopting legacy AI chat drafts: %w", err)
	}
	if _, err := tx.Exec(`UPDATE ai_chat_drafts SET state = 'history' WHERE workspace_id = ? AND session_id = ? AND turn_id = 0`, workspaceID, id); err != nil {
		return fmt.Errorf("filing orphaned AI chat drafts: %w", err)
	}
	return tx.Commit()
}

// ChatTitle is the title a conversation takes from its first message:
// the opening words, cut with an ellipsis, the way a chat list names an
// untitled conversation. The list row and the conversation's head both
// ellipsis what does not fit, so this only has to keep a stored title
// short enough to read as a name — 28 characters is where a Chinese
// question still says what it asks ("把内网 MySQL 和 Redis 分别暴露…")
// instead of stopping at the product names.
func ChatTitle(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	return model.LimitRunes(text, chatTitleMax, "…")
}

// chatTitleMax is how many characters of the first message a stored title
// keeps.
const chatTitleMax = 28

// RenameAIChatSession sets a conversation's title.
func (s *Store) RenameAIChatSession(id, title string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`UPDATE ai_chat_sessions SET title = ? WHERE id = ?`, strings.TrimSpace(title), id); err != nil {
		return fmt.Errorf("renaming AI chat session: %w", err)
	}
	return nil
}

// TouchAIChatSession moves a conversation to the top of its scene's list.
func (s *Store) TouchAIChatSession(id string, at int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`UPDATE ai_chat_sessions SET updated_at = MAX(updated_at, ?) WHERE id = ?`, at, id); err != nil {
		return fmt.Errorf("touching AI chat session: %w", err)
	}
	return nil
}

// DeleteAIChatSession removes a conversation with its turns and drafts.
func (s *Store) DeleteAIChatSession(id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM ai_chat_sessions WHERE id = ?`, id); err != nil {
		return fmt.Errorf("deleting AI chat session: %w", err)
	}
	if _, err := s.db.Exec(`DELETE FROM ai_chat_turns WHERE session_id = ?`, id); err != nil {
		return fmt.Errorf("deleting AI chat turns: %w", err)
	}
	if _, err := s.db.Exec(`DELETE FROM ai_chat_drafts WHERE session_id = ?`, id); err != nil {
		return fmt.Errorf("deleting AI chat drafts: %w", err)
	}
	return nil
}

// AddAIChatTurn appends a message to a conversation and returns its id.
// A turn without a conversation is refused: every turn has an owner.
func (s *Store) AddAIChatTurn(workspaceID, sessionID, role, content string, at int64) (int64, error) {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	if sessionID == "" {
		return 0, errors.New("AI chat turn needs a session")
	}
	role, content = strings.TrimSpace(role), strings.TrimSpace(content)
	if role != "user" && role != "assistant" {
		return 0, fmt.Errorf("AI chat turn role %q", role)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if workspaceID == DefaultWorkspaceID {
		if err := s.ensureDefaultWorkspace(); err != nil {
			return 0, err
		}
	}
	res, err := s.db.Exec(`INSERT INTO ai_chat_turns (workspace_id, session_id, role, content, created_at) VALUES (?, ?, ?, ?, ?)`,
		workspaceID, sessionID, role, content, at)
	if err != nil {
		return 0, fmt.Errorf("adding AI chat turn: %w", err)
	}
	id, _ := res.LastInsertId()
	if _, err := s.db.Exec(`UPDATE ai_chat_sessions SET updated_at = MAX(updated_at, ?) WHERE id = ?`, at, sessionID); err != nil {
		return 0, fmt.Errorf("touching AI chat session: %w", err)
	}
	return id, nil
}

// ListAIChatTurns returns a conversation's newest `limit` messages in
// order. Failed and stopped replies are included: the page shows them
// with their outcome.
func (s *Store) ListAIChatTurns(workspaceID, sessionID string, limit int) ([]AIChatTurn, error) {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, session_id, workspace_id, role, content, state, error, note, created_at
		FROM (SELECT * FROM ai_chat_turns WHERE workspace_id = ? AND session_id = ? ORDER BY created_at DESC, id DESC LIMIT ?)
		ORDER BY created_at, id`, workspaceID, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing AI chat turns: %w", err)
	}
	defer rows.Close()
	var out []AIChatTurn
	for rows.Next() {
		var t AIChatTurn
		if err := rows.Scan(&t.ID, &t.SessionID, &t.WorkspaceID, &t.Role, &t.Content, &t.State, &t.Error, &t.Note, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateAIChatTurn rewrites a question's text in place, keeping its place
// and id so the reply that follows replaces only what came after it.
func (s *Store) UpdateAIChatTurn(id int64, content string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`UPDATE ai_chat_turns SET content = ? WHERE id = ?`, strings.TrimSpace(content), id); err != nil {
		return fmt.Errorf("editing AI chat turn: %w", err)
	}
	return nil
}

// SetAIChatTurnOutcome records how a reply ended — "stopped" with the
// part that arrived, or "failed" with the reason — and the note that
// goes with the reply's drafts.
func (s *Store) SetAIChatTurnOutcome(id int64, state, errMsg, note string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`UPDATE ai_chat_turns SET state = ?, error = ?, note = ? WHERE id = ?`, state, errMsg, note, id); err != nil {
		return fmt.Errorf("recording AI chat turn outcome: %w", err)
	}
	return nil
}

// DeleteAIChatTurnsFrom removes a reply and everything after it — a
// regeneration — together with the drafts those replies owned.
func (s *Store) DeleteAIChatTurnsFrom(sessionID string, fromID int64) error {
	return s.deleteAIChatTurns(sessionID, `id >= ?`, fromID)
}

// DeleteAIChatTurnsAfter removes everything after a turn — an edited
// question keeps its row and loses the replies it had.
func (s *Store) DeleteAIChatTurnsAfter(sessionID string, afterID int64) error {
	return s.deleteAIChatTurns(sessionID, `id > ?`, afterID)
}

func (s *Store) deleteAIChatTurns(sessionID, cond string, id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM ai_chat_drafts WHERE session_id = ? AND turn_id IN (SELECT id FROM ai_chat_turns WHERE session_id = ? AND `+cond+`)`, sessionID, sessionID, id); err != nil {
		return fmt.Errorf("deleting AI chat drafts: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM ai_chat_turns WHERE session_id = ? AND `+cond, sessionID, id); err != nil {
		return fmt.Errorf("deleting AI chat turns: %w", err)
	}
	return tx.Commit()
}

// TrimAIChatTurns keeps a conversation to its newest `keep` messages.
func (s *Store) TrimAIChatTurns(workspaceID, sessionID string, keep int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM ai_chat_turns WHERE workspace_id = ? AND session_id = ? AND id NOT IN (SELECT id FROM ai_chat_turns WHERE workspace_id = ? AND session_id = ? ORDER BY created_at DESC, id DESC LIMIT ?)`,
		workspaceID, sessionID, workspaceID, sessionID, keep); err != nil {
		return fmt.Errorf("trimming AI chat turns: %w", err)
	}
	if _, err := s.db.Exec(`DELETE FROM ai_chat_drafts WHERE session_id = ? AND turn_id > 0 AND turn_id NOT IN (SELECT id FROM ai_chat_turns WHERE session_id = ?)`, sessionID, sessionID); err != nil {
		return fmt.Errorf("trimming AI chat drafts: %w", err)
	}
	return nil
}

// ClearAIChatTurns empties one conversation's messages.
func (s *Store) ClearAIChatTurns(workspaceID, sessionID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM ai_chat_turns WHERE workspace_id = ? AND session_id = ?`, workspaceID, sessionID); err != nil {
		return fmt.Errorf("clearing AI chat turns: %w", err)
	}
	return nil
}

// SaveAIChatDrafts stores the drafts a reply proposed as the
// conversation's pending set: the reply's earlier set is replaced, and
// any other pending set — an earlier reply's — becomes history, kept
// read-only under its own reply. Only complete replies save drafts.
func (s *Store) SaveAIChatDrafts(workspaceID, sessionID string, turnID int64, drafts []AIChatDraft) error {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE ai_chat_drafts SET state = 'history' WHERE session_id = ? AND state = 'pending'`, sessionID); err != nil {
		return fmt.Errorf("filing earlier AI drafts: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM ai_chat_drafts WHERE session_id = ? AND turn_id = ?`, sessionID, turnID); err != nil {
		return fmt.Errorf("replacing AI drafts: %w", err)
	}
	for i, d := range drafts {
		operation := d.Operation
		if operation == "" {
			operation = "create"
		}
		var original any
		if d.Original != nil {
			original = []byte(*d.Original)
		}
		if _, err := tx.Exec(`INSERT INTO ai_chat_drafts (workspace_id, session_id, turn_id, state, sort_order, operation, target_id, original, proposed, explanation) VALUES (?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?)`,
			workspaceID, sessionID, turnID, i, operation, d.TargetID, original, []byte(d.Proposed), d.Explanation); err != nil {
			return fmt.Errorf("saving AI draft %d: %w", i, err)
		}
	}
	return tx.Commit()
}

// ListAIChatDrafts returns a conversation's drafts in the order their
// replies came, each set in its proposed order.
func (s *Store) ListAIChatDrafts(workspaceID, sessionID string) ([]AIChatDraft, error) {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	rows, err := s.db.Query(`SELECT id, session_id, workspace_id, turn_id, state, operation, target_id, original, proposed, explanation
		FROM ai_chat_drafts WHERE workspace_id = ? AND session_id = ? ORDER BY turn_id, sort_order, id`, workspaceID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("listing AI chat drafts: %w", err)
	}
	defer rows.Close()
	var out []AIChatDraft
	for rows.Next() {
		var d AIChatDraft
		var original, target sql.NullString
		var proposed string
		if err := rows.Scan(&d.ID, &d.SessionID, &d.WorkspaceID, &d.TurnID, &d.State, &d.Operation, &target, &original, &proposed, &d.Explanation); err != nil {
			return nil, err
		}
		d.TargetID = target.String
		d.Proposed = json.RawMessage(proposed)
		if original.Valid {
			raw := json.RawMessage(original.String)
			d.Original = &raw
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpdateAIChatDraft rewrites a pending draft's proposal; a history or
// imported draft is read-only and refused.
func (s *Store) UpdateAIChatDraft(d AIChatDraft) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var original any
	if d.Original != nil {
		original = []byte(*d.Original)
	}
	res, err := s.db.Exec(`UPDATE ai_chat_drafts SET operation = ?, target_id = ?, original = ?, proposed = ?, explanation = ? WHERE id = ? AND state = 'pending'`,
		d.Operation, d.TargetID, original, []byte(d.Proposed), d.Explanation, d.ID)
	if err != nil {
		return fmt.Errorf("editing AI draft: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("AI draft %d is not pending", d.ID)
	}
	return nil
}

// DeleteAIChatDraft drops one draft from its reply's set: a pending draft,
// or one of an earlier set that was never written (history, including the
// old release's leftovers). An imported set is the record of a write and
// stays. A draft that is already gone is reported.
func (s *Store) DeleteAIChatDraft(id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`DELETE FROM ai_chat_drafts WHERE id = ? AND state IN ('pending', 'history')`, id)
	if err != nil {
		return fmt.Errorf("dropping AI draft: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("AI draft %d cannot be dropped", id)
	}
	return nil
}

// MarkAIChatDraftsImported records that the pending set was written into
// the scene. History and earlier imports keep their state.
func (s *Store) MarkAIChatDraftsImported(workspaceID, sessionID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`UPDATE ai_chat_drafts SET state = 'imported' WHERE workspace_id = ? AND session_id = ? AND state = 'pending'`, workspaceID, sessionID); err != nil {
		return fmt.Errorf("marking AI drafts imported: %w", err)
	}
	return nil
}

// ClearAIChatDrafts removes every draft of one conversation.
func (s *Store) ClearAIChatDrafts(workspaceID, sessionID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM ai_chat_drafts WHERE workspace_id = ? AND session_id = ?`, workspaceID, sessionID); err != nil {
		return fmt.Errorf("clearing AI chat drafts: %w", err)
	}
	return nil
}
