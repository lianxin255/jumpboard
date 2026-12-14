package app

import (
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// writesOutsideTheRuleBook are the writes a running app makes while a
// frame is on screen: traffic and events into the log, the apply history,
// settings, the access list and the conversation the AI page shows.
// None of them can change a rule.
func writesOutsideTheRuleBook(a *App) []struct {
	name  string
	issue func() error
} {
	session, err := a.Store.CreateAIChatSession(a.ActiveWorkspace(), "对话", 1)
	if err != nil {
		return []struct {
			name  string
			issue func() error
		}{{"conversation", func() error { return err }}}
	}
	return []struct {
		name  string
		issue func() error
	}{
		{"log entry", func() error { return a.Store.AddLog(model.LogInfo, model.SourceApp, "连接建立") }},
		{"snapshot", func() error { return a.Store.AddSnapshot("server { }", "apply") }},
		{"setting", func() error { return a.Store.SetSetting("rule_cache_probe", "1") }},
		{"whitelist entry", func() error {
			_, err := a.Store.AddWhitelist("10.0.0.1", "probe")
			return err
		}},
		{"conversation turn", func() error {
			_, err := a.Store.AddAIChatTurn(a.ActiveWorkspace(), session.ID, "user", "你好", 2)
			return err
		}},
	}
}

// TestSuggestionCacheIgnoresWritesOutsideTheRuleBook pins what makes the
// cache useful on a busy app. A write to the log, the history, the
// settings or a conversation leaves it warm; a write to a rule is seen on
// the very next ask, including one through the raw handle.
func TestSuggestionCacheIgnoresWritesOutsideTheRuleBook(t *testing.T) {
	a := newTestApp(t)
	workspace := a.ActiveWorkspace()
	if _, err := a.Store.CreateMapping(workspace, wsMapping("规则", 0, "warm.example", 80)); err != nil {
		t.Fatal(err)
	}
	loads := 0
	load := func(gotWorkspace string) []string {
		loads++
		if gotWorkspace != workspace {
			t.Fatalf("loader workspace = %q, want %q", gotWorkspace, workspace)
		}
		return []string{"first"}
	}
	if got := a.cachedSuggestions(suggestionGroups, load); loads != 1 || !slices.Equal(got, []string{"first"}) {
		t.Fatalf("first load = %v after %d loads", got, loads)
	}
	for _, write := range writesOutsideTheRuleBook(a) {
		if err := write.issue(); err != nil {
			t.Fatalf("%s: %v", write.name, err)
		}
		if got := a.cachedSuggestions(suggestionGroups, load); loads != 1 || !slices.Equal(got, []string{"first"}) {
			t.Fatalf("%s: the list = %v after %d loads, want the warm list after 1", write.name, got, loads)
		}
	}

	if _, err := a.Store.DB().Exec(`UPDATE mappings SET group_name = 'changed'`); err != nil {
		t.Fatal(err)
	}
	a.cachedSuggestions(suggestionGroups, load)
	if loads != 2 {
		t.Fatalf("a rule write through the raw handle left %d loads, want 2", loads)
	}
}

// TestHostSuggestionsSurviveTraffic is the user's side of the cache: with
// traffic being logged, a form's autocomplete keeps answering from memory.
// The closed store makes a forgotten table scan fail instead of passing
// slowly.
func TestHostSuggestionsSurviveTraffic(t *testing.T) {
	a := newTestApp(t)
	m := wsMapping("规则", 0, "warm.example", 80)
	m.Group = "内网"
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
		t.Fatal(err)
	}
	wantHosts, wantGroups := a.UpstreamHostSuggestions(), a.GroupSuggestions()
	if !slices.Equal(wantHosts, []string{"warm.example"}) || !slices.Equal(wantGroups, []string{"内网"}) {
		t.Fatalf("warm lists = %v and %v", wantHosts, wantGroups)
	}
	for i := 0; i < 50; i++ {
		if err := a.Store.AddLog(model.LogInfo, model.SourceApp, "连接建立"); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if got := a.UpstreamHostSuggestions(); !slices.Equal(got, wantHosts) {
		t.Fatalf("logged traffic made the host list need the database: got %v, want %v", got, wantHosts)
	}
	if got := a.GroupSuggestions(); !slices.Equal(got, wantGroups) {
		t.Fatalf("logged traffic made the group list need the database: got %v, want %v", got, wantGroups)
	}
}

// TestChatConflictCacheIgnoresWritesOutsideTheRuleBook is the same boundary
// for the conflict check: a frame that shows the same pending edits reads
// no rule while other tables are written, and reads again once a rule
// changed, was deleted directly, or lost its host.
func TestChatConflictCacheIgnoresWritesOutsideTheRuleBook(t *testing.T) {
	a := newTestApp(t)
	m, err := a.Store.CreateMapping(a.ActiveWorkspace(), wsMapping("规则", 20001, "127.0.0.1", 8000))
	if err != nil {
		t.Fatal(err)
	}
	v := &View{App: a}
	loads := 0
	load := func(id string) (model.Mapping, error) {
		loads++
		return a.Store.GetMapping(id)
	}
	mark := func() *AIDraft {
		t.Helper()
		view := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
		v.markChatConflicts(&view, load)
		return &view.Drafts[0]
	}
	if draft := mark(); loads != 1 || draft.Conflict != "" {
		t.Fatalf("first mark: %d loads, conflict %q", loads, draft.Conflict)
	}
	for _, write := range writesOutsideTheRuleBook(a) {
		if err := write.issue(); err != nil {
			t.Fatalf("%s: %v", write.name, err)
		}
		if draft := mark(); loads != 1 || draft.Conflict != "" {
			t.Fatalf("%s: %d loads, conflict %q, want the cached rule after 1", write.name, loads, draft.Conflict)
		}
	}

	if _, err := a.Store.DB().Exec(`UPDATE mappings SET name = '后来改名'`); err != nil {
		t.Fatal(err)
	}
	if draft := mark(); loads != 2 {
		t.Fatalf("a rule write through the raw handle: %d loads, want 2 (conflict %q)", loads, draft.Conflict)
	}

	if err := a.Store.DeleteMapping(m.ID); err != nil {
		t.Fatal(err)
	}
	if draft := mark(); loads != 3 || draft.Conflict != "原规则已不存在，请重新生成草稿，避免覆盖你的改动。" {
		t.Fatalf("a deleted rule: %d loads, conflict %q", loads, draft.Conflict)
	}

	restored, err := a.Store.CreateMapping(a.ActiveWorkspace(), wsMapping("规则", 20001, "127.0.0.1", 8000))
	if err != nil {
		t.Fatal(err)
	}
	m = restored
	if draft := mark(); loads != 4 || draft.Conflict != "" {
		t.Fatalf("a recreated rule: %d loads, conflict %q", loads, draft.Conflict)
	}
	if _, err := a.Store.DB().Exec(`DELETE FROM hosts WHERE id = 'local'`); err != nil {
		t.Fatal(err)
	}
	if draft := mark(); loads != 5 || draft.Conflict != "原规则已不存在，请重新生成草稿，避免覆盖你的改动。" {
		t.Fatalf("a deleted host took the rule along: %d loads, conflict %q", loads, draft.Conflict)
	}
}

// TestChatConflictCacheKeepsOnlyTheTargetsOnScreen bounds the cache. It
// used to keep every target any frame had ever asked about until the next
// rule write; a long conversation with many drafts over many rules grew it
// without end. The targets of the latest frame are the ones the next frame
// is likely to need.
func TestChatConflictCacheKeepsOnlyTheTargetsOnScreen(t *testing.T) {
	a := newTestApp(t)
	v := &View{App: a}
	load := func(id string) (model.Mapping, error) { return a.Store.GetMapping(id) }
	var rules []model.Mapping
	for _, name := range []string{"第一条", "第二条", "第三条"} {
		m, err := a.Store.CreateMapping(a.ActiveWorkspace(), wsMapping(name, 0, "127.0.0.1", 80))
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, m)
	}
	for i, m := range rules {
		view := ChatView{Drafts: []AIDraft{updateDraft(m.ID, m)}}
		v.markChatConflicts(&view, load)
		if view.Drafts[0].Conflict != "" {
			t.Fatalf("%s: conflict %q", m.Name, view.Drafts[0].Conflict)
		}
		if len(a.chatMappingCache) != 1 {
			t.Fatalf("after the %d. frame the cache keeps %d targets, want 1", i+1, len(a.chatMappingCache))
		}
		if _, kept := a.chatMappingCache[m.ID]; !kept {
			t.Fatalf("the cache dropped the target on screen: %v", a.chatMappingCache)
		}
	}
}

// TestPropRuleCachesReloadOnlyAfterRuleWrites mixes the writes a running
// app makes with frames that ask both caches. A frame reloads after a rule
// changed and only then, whatever the order of everything else.
func TestPropRuleCachesReloadOnlyAfterRuleWrites(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		var rules []model.Mapping
		for i := 0; i < 3; i++ {
			m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
				Name: "规则", Protocol: model.TCP, Enabled: true,
				ListenPort:   rapid.IntRange(20000, 30000).Draw(t, "port"),
				UpstreamHost: "127.0.0.1", UpstreamPort: 80,
			})
			if err != nil {
				t.Fatal(err)
			}
			rules = append(rules, m)
		}
		groupLoads, ruleLoads := 0, 0
		groups := func(string) []string { groupLoads++; return []string{"内网"} }
		rule := func(id string) (model.Mapping, error) { ruleLoads++; return a.Store.GetMapping(id) }
		v := &View{App: a}
		frame := func() {
			a.cachedSuggestions(suggestionGroups, groups)
			var drafts []AIDraft
			for _, m := range rules {
				drafts = append(drafts, updateDraft(m.ID, m))
			}
			view := ChatView{Drafts: drafts}
			v.markChatConflicts(&view, rule)
		}
		frame()
		warmGroups, warmRules := groupLoads, ruleLoads
		stale := false
		for steps := rapid.IntRange(1, 30).Draw(t, "steps"); steps > 0; steps-- {
			target := rules[rapid.IntRange(0, len(rules)-1).Draw(t, "target")]
			switch rapid.IntRange(0, 6).Draw(t, "action") {
			case 0:
				if err := a.Store.AddLog(model.LogInfo, model.SourceApp, "连接建立"); err != nil {
					t.Fatal(err)
				}
			case 1:
				if err := a.Store.AddSnapshot("server { }", "apply"); err != nil {
					t.Fatal(err)
				}
			case 2:
				if err := a.Store.SetSetting("rule_cache_probe", "1"); err != nil {
					t.Fatal(err)
				}
			case 3:
				stale = true
				if err := a.Store.SetMappingEnabled(target.ID, !target.Enabled); err != nil {
					t.Fatal(err)
				}
			case 4:
				stale = true
				if _, err := a.Store.DB().Exec(`UPDATE mappings SET name = '改名' WHERE id = ?`, target.ID); err != nil {
					t.Fatal(err)
				}
			case 5:
				stale = true
				if err := a.Store.DeleteMapping(target.ID); err != nil {
					t.Fatal(err)
				}
			default:
				stale = true
				if err := a.Store.SetMappingHealth(target.ID, model.HealthHealthy, 1); err != nil {
					t.Fatal(err)
				}
			}
			frame()
			if stale {
				// One reload answers both caches; a frame after it is warm again.
				warmGroups, warmRules, stale = groupLoads, ruleLoads, false
				continue
			}
			if groupLoads != warmGroups || ruleLoads != warmRules {
				t.Fatalf("a frame after a write outside the rule book loaded %d group lists and %d rules (warm: %d and %d)",
					groupLoads-warmGroups, ruleLoads-warmRules, warmGroups, warmRules)
			}
		}
	})
}
