package app

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// TestPropChatConflictFingerprintsFollowDatabaseVersion checks the cache
// boundary the page relies on. A repeated frame may reuse a rule version,
// but the first check after any write, including Store.DB().Exec, must read
// the new row. The page is a snapshot, so marking one draft cannot affect a
// later view or a different draft.
func TestPropChatConflictFingerprintsFollowDatabaseVersion(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
			Name:         "原始规则",
			Protocol:     model.TCP,
			Enabled:      true,
			ListenPort:   rapid.IntRange(20000, 30000).Draw(t, "port"),
			UpstreamHost: "127.0.0.1",
			UpstreamPort: rapid.IntRange(1, 65535).Draw(t, "upstream port"),
		})
		if err != nil {
			t.Fatal(err)
		}
		original := m
		view := ChatView{
			Turns: []ChatTurn{{
				Card: &ChatCard{
					State: ChatDraftPending,
					Drafts: []AIDraft{
						updateDraft(m.ID, original),
						updateDraft(m.ID, original),
					},
				},
			}},
			Drafts: []AIDraft{updateDraft(m.ID, original)},
		}

		loads := 0
		load := func(id string) (model.Mapping, error) {
			loads++
			return a.Store.GetMapping(id)
		}
		v := &View{App: a}
		v.markChatConflicts(&view, load)
		if loads != 1 {
			t.Fatalf("three drafts on one target loaded %d rows, want 1", loads)
		}
		if view.Turns[0].Card.Drafts[0].Conflict != "" || view.Drafts[0].Conflict != "" {
			t.Fatalf("an unchanged target reported a conflict: %+v", view)
		}

		v.markChatConflicts(&view, load)
		if loads != 1 {
			t.Fatalf("an unchanged database loaded %d rows, want 1", loads)
		}

		view.Turns[0].Card.Drafts[0].Conflict = "页面写入的冲突"
		// A write is stamped with whole milliseconds. Step past the one
		// the rule was created in, so the update cannot share its stamp.
		for time.Now().UnixMilli() == original.UpdatedAt {
			time.Sleep(time.Millisecond)
		}
		if err := a.Store.UpdateMapping(model.Mapping{
			ID: m.ID, Name: "后来改名", Protocol: m.Protocol, Enabled: m.Enabled,
			ListenPort: m.ListenPort, UpstreamHost: m.UpstreamHost, UpstreamPort: m.UpstreamPort,
		}); err != nil {
			t.Fatal(err)
		}
		v.markChatConflicts(&view, load)
		if loads != 2 {
			t.Fatalf("a changed row loaded %d rows, want 2", loads)
		}
		if got := view.Turns[0].Card.Drafts[1].Conflict; got != "原规则已在对话后被修改，请重新生成草稿，避免覆盖你的改动。" {
			t.Fatalf("changed-row conflict = %q", got)
		}
		if got := view.Turns[0].Card.Drafts[0].Conflict; got != "页面写入的冲突" {
			t.Fatalf("a view-supplied conflict was overwritten: %q", got)
		}

		if _, err := a.Store.DB().Exec("DELETE FROM mappings WHERE id=?", m.ID); err != nil {
			t.Fatal(err)
		}
		after := ChatView{Drafts: []AIDraft{updateDraft(m.ID, original)}}
		v.markChatConflicts(&after, load)
		if loads != 3 {
			t.Fatalf("a direct delete loaded %d rows, want 3", loads)
		}
		if got := after.Drafts[0].Conflict; got != "原规则已不存在，请重新生成草稿，避免覆盖你的改动。" {
			t.Fatalf("deleted-row conflict = %q", got)
		}

		reloaded := ChatView{Drafts: []AIDraft{updateDraft(m.ID, original)}}
		v.markChatConflicts(&reloaded, load)
		if loads != 3 {
			t.Fatalf("a cached missing row loaded %d rows, want 3", loads)
		}
	})
}

// TestPropChatConflictFingerprintDoesNotPublishAnOverlappingRead pins the
// version fence. A row read that races a write may answer this frame, but it
// must not be published as current: the next frame has to read again.
func TestPropChatConflictFingerprintDoesNotPublishAnOverlappingRead(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
			Name: "竞态规则", Protocol: model.TCP, Enabled: true,
			ListenPort:   rapid.IntRange(20000, 30000).Draw(t, "port"),
			UpstreamHost: "127.0.0.1", UpstreamPort: 80,
		})
		if err != nil {
			t.Fatal(err)
		}
		loads := 0
		load := func(id string) (model.Mapping, error) {
			loads++
			if loads == 1 {
				if _, err := a.Store.DB().Exec("UPDATE mappings SET name='中间写入' WHERE id=?", id); err != nil {
					t.Fatal(err)
				}
			}
			return a.Store.GetMapping(id)
		}
		v := &View{App: a}
		first := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
		v.markChatConflicts(&first, load)
		second := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
		v.markChatConflicts(&second, load)
		if loads != 2 {
			t.Fatalf("an overlapping read was published: %d loads, want 2", loads)
		}
	})
}

// TestPropChatConflictFingerprintReadFailureIsNotCached pins the failure
// path: a missing row is cached as missing, while a transient read error is
// treated as a conflict for this frame and retried on the next one.
func TestPropChatConflictFingerprintReadFailureIsNotCached(t *testing.T) {
	a := droppedApp(t)
	m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
		Name: "读取失败", Protocol: model.TCP, Enabled: true,
		ListenPort: 23456, UpstreamHost: "127.0.0.1", UpstreamPort: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	loads := 0
	load := func(string) (model.Mapping, error) {
		loads++
		if loads == 1 {
			return model.Mapping{}, errors.New("temporary read failure")
		}
		return a.Store.GetMapping(m.ID)
	}
	v := &View{App: a}
	first := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
	v.markChatConflicts(&first, load)
	if first.Drafts[0].Conflict == "" {
		t.Fatal("a read failure must still be explained as a conflict")
	}
	second := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
	v.markChatConflicts(&second, load)
	if loads != 2 {
		t.Fatalf("a transient read failure was cached: %d loads, want 2", loads)
	}
	if second.Drafts[0].Conflict != "" {
		t.Fatalf("the retried read should clear the conflict: %q", second.Drafts[0].Conflict)
	}
}

// TestChatConflictCacheServesWithoutDatabase is the cache's reason to exist:
// a frame that shows the same pending edits must not take the database. The
// closed store makes a forgotten round trip fail instead of passing slowly.
func TestChatConflictCacheServesWithoutDatabase(t *testing.T) {
	a := newTestApp(t)
	m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
		Name: "规则", Protocol: model.TCP, Enabled: true, ListenPort: 20001,
		UpstreamHost: "127.0.0.1", UpstreamPort: 8000,
	})
	if err != nil {
		t.Fatal(err)
	}
	v := &View{App: a}
	view := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
	v.markChatConflicts(&view, func(string) (model.Mapping, error) { return a.Store.GetMapping(m.ID) })
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	v.markChatConflicts(&view, func(string) (model.Mapping, error) {
		t.Fatal("an unchanged frame read the database")
		return model.Mapping{}, nil
	})
}

// updateDraft builds the page-local edit shape the conflict check consumes.
func updateDraft(id string, original model.Mapping) AIDraft {
	return AIDraft{
		Operation: "update",
		TargetID:  id,
		Mapping:   model.Mapping{ID: id, Name: original.Name},
		Original:  &original,
	}
}
