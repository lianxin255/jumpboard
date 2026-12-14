package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
)

// TestFormGroupRoundTrip checks the group label survives the whole form
// cycle: mapping in, form filled, mapping out.
func TestFormGroupRoundTrip(t *testing.T) {
	m := model.Mapping{
		Name: "mysql", Group: "数据库", Protocol: model.TCP, Enabled: true,
		ListenPort: 9000, UpstreamHost: "127.0.0.1", UpstreamPort: 3306,
	}
	f := FormFromMapping(m)
	if f.Group != "数据库" {
		t.Fatalf("FormFromMapping group = %q, want %q", f.Group, "数据库")
	}
	got, errs, ok := f.Validate()
	if !ok {
		t.Fatalf("a valid mapping failed validation: %v", errs)
	}
	if got.Group != "数据库" {
		t.Fatalf("Validate group = %q, want %q", got.Group, "数据库")
	}

	// The blank side of the label: an ungrouped rule stays ungrouped
	// rather than inheriting a default.
	f.Group = ""
	got, _, ok = f.Validate()
	if !ok {
		t.Fatal("an empty group should validate")
	}
	if got.Group != "" {
		t.Fatalf("empty group became %q", got.Group)
	}
}

// TestFormGroupSanitized pins the two rules a typed group obeys: padded
// input is trimmed, and a label longer than fifty runes — the import
// path's cap — is cut to fifty rather than refused.
func TestFormGroupSanitized(t *testing.T) {
	f := NewForm()
	f.Name = "站"
	f.ListenPort = "9000"
	f.UpstreamHost = "127.0.0.1"
	f.UpstreamPort = "3306"

	f.Group = "  内网  "
	got, errs, ok := f.Validate()
	if !ok {
		t.Fatalf("validation: %v", errs)
	}
	if got.Group != "内网" {
		t.Fatalf("group not trimmed: %q", got.Group)
	}

	long := strings.Repeat("组", 60)
	f.Group = long
	got, errs, ok = f.Validate()
	if !ok {
		t.Fatalf("validation: %v", errs)
	}
	if want := strings.Repeat("组", 50); got.Group != want {
		t.Fatalf("group capped to %d runes, want 50", len([]rune(got.Group)))
	}
}

// TestGroupSuggestions checks what the form's autocomplete offers: every
// group in use, once each, empty groups skipped, in first-seen order.
func TestGroupSuggestions(t *testing.T) {
	a := droppedApp(t)
	first := a.ActiveWorkspace()
	check := func(want ...string) {
		t.Helper()
		if got := a.GroupSuggestions(); got == nil || !slices.Equal(got, want) {
			t.Fatalf("workspace %s: suggestions = %#v, want %v", a.ActiveWorkspace(), got, want)
		}
	}
	check()
	var ids []string
	for _, group := range []string{"数据库", "内网", "数据库", ""} {
		m, err := a.Store.CreateMapping(first, model.Mapping{
			Name: "规则", Group: group, Protocol: model.TCP, UpstreamHost: "127.0.0.1", UpstreamPort: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	check("数据库", "内网")
	if err := a.Store.ReorderMappings(first, []string{ids[3], ids[1], ids[0], ids[2]}); err != nil {
		t.Fatal(err)
	}
	check("内网", "数据库")

	other, err := a.Store.CreateWorkspace("第二场景")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.switchWorkspace(other.ID); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := a.Store.CreateMapping(other.ID, model.Mapping{
		Name: "第二场景规则", Group: "独立分组", Protocol: model.TCP, UpstreamHost: "127.0.0.1", UpstreamPort: 1,
	}); err != nil {
		t.Fatal(err)
	}
	check("独立分组")
	if err := a.switchWorkspace(first); err != nil {
		t.Fatal(err)
	}
	check("内网", "数据库")
}

func TestUpstreamHostSuggestions(t *testing.T) {
	a := droppedApp(t)
	ws := a.ActiveWorkspace()
	other := createHomeWorkspace(t, a)
	if _, err := a.Store.CreateMapping(other.ID, wsMapping("其他场景", 0, "other.example", 80)); err != nil {
		t.Fatal(err)
	}

	var ids, hosts []string
	check := func() {
		t.Helper()
		var want []string
		for _, host := range hosts {
			if host != "" && !slices.Contains(want, host) {
				want = append(want, host)
			}
		}
		want = want[:min(20, len(want))]
		if got := a.UpstreamHostSuggestions(); got == nil || !slices.Equal(got, want) {
			t.Fatalf("%d 条规则，地址建议为 %#v，期望 %v", len(ids), got, want)
		}
	}
	check()
	for i := range 50 {
		host := fmt.Sprintf("host-%02d", (i/2)%23)
		if i%13 == 0 {
			host = ""
		}
		m := wsMapping("规则", 0, host, 80)
		m.Enabled = (i/2)%2 == 0
		row, err := a.Store.CreateMapping(ws, m)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
		hosts = append(hosts, host)
		check()
	}
	slices.Reverse(ids)
	slices.Reverse(hosts)
	if err := a.Store.ReorderMappings(ws, ids); err != nil {
		t.Fatal(err)
	}
	check()

	// SQLite 允许旧库在整数列存文本。即使前面已有 20 项，读取后续行失败也会返回 nil。
	for _, index := range []int{0, len(ids) - 1} {
		if _, err := a.Store.DB().Exec("UPDATE mappings SET listen_port='invalid' WHERE id=?", ids[index]); err != nil {
			t.Fatal(err)
		}
		if got := a.UpstreamHostSuggestions(); got != nil {
			t.Fatalf("第 %d 条端口无法解码，仍返回 %v", index+1, got)
		}
		if _, err := a.Store.DB().Exec("UPDATE mappings SET listen_port=NULL WHERE id=?", ids[index]); err != nil {
			t.Fatal(err)
		}
		check()
	}
}

// TestSuggestionCacheReusesUntilDatabaseChanges pins the cache's reason to
// exist and its invalidation contract. A frame may ask for the same list
// repeatedly, but a write through the Store or its raw DB handle must be
// visible on the very next ask.
func TestSuggestionCacheReusesUntilDatabaseChanges(t *testing.T) {
	a := droppedApp(t)
	workspace := a.ActiveWorkspace()
	if _, err := a.Store.CreateMapping(workspace, wsMapping("规则", 0, "cached.example", 80)); err != nil {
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

	first := a.cachedSuggestions(suggestionGroups, load)
	if loads != 1 || !slices.Equal(first, []string{"first"}) {
		t.Fatalf("first load = %v after %d loads", first, loads)
	}
	first[0] = "mutated"
	second := a.cachedSuggestions(suggestionGroups, load)
	if loads != 1 || !slices.Equal(second, []string{"first"}) {
		t.Fatalf("cache hit = %v after %d loads", second, loads)
	}

	if _, err := a.Store.DB().Exec(
		"UPDATE mappings SET group_name='changed' WHERE workspace_id=?", workspace,
	); err != nil {
		t.Fatal(err)
	}
	third := a.cachedSuggestions(suggestionGroups, load)
	if loads != 2 || !slices.Equal(third, []string{"first"}) {
		t.Fatalf("after direct write = %v after %d loads", third, loads)
	}
}

// TestSuggestionCacheServesWithoutDatabase is the cache's reason to exist:
// once warm, a frame gets its list with no round trip. Closing the store
// makes any query that still happens fail the test instead of passing slowly.
func TestSuggestionCacheServesWithoutDatabase(t *testing.T) {
	a := droppedApp(t)
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), wsMapping("规则", 0, "warm.example", 80)); err != nil {
		t.Fatal(err)
	}
	want := a.UpstreamHostSuggestions()
	if !slices.Equal(want, []string{"warm.example"}) {
		t.Fatalf("warm list = %v", want)
	}
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if got := a.UpstreamHostSuggestions(); !slices.Equal(got, want) {
		t.Fatalf("a warm list needed the database: got %v, want %v", got, want)
	}
}

func TestFormAutocompleteAfterBlank(t *testing.T) {
	for _, field := range []struct{ label, option string }{{"分组", "design-内网"}, {"上游主机", "dev.内网"}} {
		t.Run(field.label, func(t *testing.T) {
			a := newTestApp(t)
			m := wsMapping("规则", 9000, "dev.内网", 80)
			m.Group = "design-内网"
			if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
				t.Fatal(err)
			}
			tt := formTester(a, NewForm(), 1280, 900)
			if err := tt.Click(field.label); err != nil {
				t.Fatal(err)
			}
			check := func(want bool) {
				t.Helper()
				if found := tt.HasText(field.option); found != want {
					t.Fatalf("候选 %q 可见=%t，期望 %t", field.option, found, want)
				}
			}
			check(false)
			tt.Type("d")
			check(true)
			tt.Command("selectAll")
			tt.Type("　")
			check(false)
			tt.Command("selectAll")
			tt.Compose("nei", 3)
			tt.Type("内")
			check(true)
			tt.Key(0, ui.KeyDown)
			tt.Key(0, ui.KeyEnter)
			_, _, f, _ := a.FormState()
			if field.label == "分组" && f.Group != field.option || field.label == "上游主机" && f.UpstreamHost != field.option {
				t.Fatalf("选择后分组=%q，主机=%q", f.Group, f.UpstreamHost)
			}
		})
	}
}
