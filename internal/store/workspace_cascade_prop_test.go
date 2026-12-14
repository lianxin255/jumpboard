package store

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"
)

// e444ae9: SQLite can accept ON DELETE CASCADE in a schema while leaving
// its enforcement off. Exercise the deletion through the store and check
// the actual child rows, including rows the UI could no longer select.
func TestPropDeletingWorkspaceRemovesOnlyItsChatRows(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openPropDB(t)
		if err := s.EnsureWorkspaces(); err != nil {
			t.Fatal(err)
		}
		n := rapid.IntRange(2, 4).Draw(t, "scenes")
		target := rapid.IntRange(0, n-1).Draw(t, "deleted scene")
		scenes := make([]string, n)
		counts := make([]int, n)
		for i := range scenes {
			ws, err := s.CreateWorkspace(fmt.Sprintf("scene-%d", i))
			if err != nil {
				t.Fatal(err)
			}
			scenes[i] = ws.ID
			counts[i] = rapid.IntRange(1, 4).Draw(t, "conversations")
			for j := 0; j < counts[i]; j++ {
				session, err := s.CreateAIChatSession(ws.ID, "conversation", int64(j))
				if err != nil {
					t.Fatal(err)
				}
				turn, err := s.AddAIChatTurn(ws.ID, session.ID, "assistant", "draft", int64(j))
				if err != nil {
					t.Fatal(err)
				}
				drafts := []AIChatDraft{{Operation: "create", Proposed: []byte(`{"name":"example"}`)}}
				if err := s.SaveAIChatDrafts(ws.ID, session.ID, turn, drafts); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.DeleteWorkspace(scenes[target]); err != nil {
			t.Fatal(err)
		}
		counts[target] = 0
		for i, ws := range scenes {
			for _, table := range []string{"ai_chat_sessions", "ai_chat_turns", "ai_chat_drafts"} {
				var got int
				if err := s.db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE workspace_id = ?", ws).Scan(&got); err != nil {
					t.Fatal(err)
				}
				if got != counts[i] {
					t.Fatalf("%s: scene %d has %d rows after deleting scene %d, want %d", table, i, got, target, counts[i])
				}
			}
		}
	})
}
