package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
)

// seedRules puts count named rules in the store, in the order given, and
// returns their ids in that order.
func seedRules(t *testing.T, a *App, names ...string) []string {
	t.Helper()
	ids := make([]string, 0, len(names))
	for _, name := range names {
		m := model.Mapping{
			Name: name, Protocol: model.TCP, Enabled: true,
			ListenPort: sparePort(t), UpstreamHost: "127.0.0.1", UpstreamPort: 1,
		}
		created, err := a.Store.CreateMapping(a.ActiveWorkspace(), m)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, created.ID)
	}
	return ids
}

func assertRuleOrder(t *testing.T, a *App, names []string, want ...string) {
	t.Helper()
	got, err := a.Store.MappingIDs(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("stored IDs = %v, want %v", got, want)
	}
	for i, id := range got {
		m, err := a.Store.GetMapping(id)
		if err != nil || m.Name != names[i] {
			t.Fatalf("row %d: got name %q, want %q (err=%v)", i, m.Name, names[i], err)
		}
	}
}

// TestReorderFilteredMappingsWholeList is the plain drag: the table shows
// every rule, and the order it hands over becomes the store's order.
func TestReorderFilteredMappingsWholeList(t *testing.T) {
	a := newTestApp(t)
	ids := seedRules(t, a, "一号", "二号", "三号")

	if err := a.ReorderFilteredMappings([]string{ids[2], ids[0], ids[1]}); err != nil {
		t.Fatal(err)
	}
	assertRuleOrder(t, a, []string{"三号", "一号", "二号"}, ids[2], ids[0], ids[1])
	if a.Dirty() {
		t.Error("a drag must not mark the configuration dirty")
	}
}

// TestReorderFilteredMappingsUnderFilter checks the narrowed case: the
// rows the drag could not see keep their slots, and the shown ones take
// the shown slots in the order the drag left them.
func TestReorderFilteredMappingsUnderFilter(t *testing.T) {
	// 三行的五种同名关系都应产生相同的按 ID 排序结果。
	for _, names := range [][]string{{"甲", "乙", "丙"}, {"甲", "甲", "丙"}, {"甲", "乙", "甲"}, {"甲", "乙", "乙"}, {"甲", "甲", "甲"}} {
		t.Run(strings.Join(names, "-"), func(t *testing.T) {
			a := newTestApp(t)
			ids := seedRules(t, a, names...)
			assertRuleOrder(t, a, names, ids...)
			if err := a.ReorderFilteredMappings([]string{ids[2], ids[0]}); err != nil {
				t.Fatal(err)
			}
			assertRuleOrder(t, a, []string{names[2], names[1], names[0]}, ids[2], ids[1], ids[0])
		})
	}
}

// TestReorderFilteredMappingsRefusesStale refuses a drag whose rows do
// not match the store, rather than silently dropping or duplicating rows.
func TestReorderFilteredMappingsRefusesStale(t *testing.T) {
	a := newTestApp(t)
	ids := seedRules(t, a, "一号", "二号")
	if err := a.ReorderFilteredMappings([]string{ids[0], "不存在的"}); err == nil {
		t.Fatal("a stale list should be refused")
	}
	assertRuleOrder(t, a, []string{"一号", "二号"}, ids...)
}

// TestReorderFilteredMappingsMovesSeveral is the multi-select drag: rows
// that are not neighbours, chosen together, land as one block, and the
// rows the filter hid keep their slots around it.
func TestReorderFilteredMappingsMovesSeveral(t *testing.T) {
	a := newTestApp(t)
	ids := seedRules(t, a, "甲", "乙", "丙", "丁", "戊")
	// The table showed 甲, 丙 and 戊 (乙 and 丁 filtered out); 甲 and 戊
	// were chosen together and dragged to below 丙.
	if err := a.ReorderFilteredMappings([]string{ids[2], ids[0], ids[4]}); err != nil {
		t.Fatal(err)
	}
	assertRuleOrder(t, a, []string{"丙", "乙", "甲", "丁", "戊"}, ids[2], ids[1], ids[0], ids[3], ids[4])
	if a.Dirty() {
		t.Error("a drag must not mark the configuration dirty")
	}
}
