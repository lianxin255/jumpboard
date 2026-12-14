package e2e

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/app"
)

// dragRow presses a row's name, moves in steps to where it is dropped,
// and releases there — the way a pointer drag goes, so the drag machinery
// engages the same as it does by hand.
func dragRow(t *testing.T, tt *ui.Tester, fromX, fromY, toX, toY float32) {
	t.Helper()
	tt.Press(fromX, fromY)
	for k := 1; k <= 4; k++ {
		f := float32(k) / 4
		tt.Move(fromX+(toX-fromX)*f, fromY+(toY-fromY)*f)
	}
	tt.Release(toX, toY)
}

func createReorderRule(t *testing.T, a *app.App, name string) string {
	t.Helper()
	m, err := a.Store.CreateMapping(a.ActiveWorkspace(), streamRule(t, name))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := a.Store.GetMapping(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != name {
		t.Fatalf("created rule %s has name %q, want %q", m.ID, stored.Name, name)
	}
	return m.ID
}

func storedOrderIs(t *testing.T, a *app.App, want ...string) bool {
	t.Helper()
	ids, err := a.Store.MappingIDs(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	return slices.Equal(ids, want)
}

// Other labels appear between the row names in the rendered table.
func showsRowsInOrder(tt *ui.Tester, names ...string) bool {
	texts := tt.Texts()
	for _, name := range names {
		i := slices.Index(texts, name)
		if i < 0 {
			return false
		}
		texts = texts[i+1:]
	}
	return true
}

// TestMoveMappingUpAndDown checks the reorder a row's context menu drives:
// swapping one rule with its neighbour changes only the order, leaves the
// rules and the configuration untouched, and stops politely at the edges.
func TestMoveMappingUpAndDown(t *testing.T) {
	a := testApp(t)
	order := []string{createReorderRule(t, a, "第一条"), createReorderRule(t, a, "第二条"), createReorderRule(t, a, "第三条")}
	if err := a.Apply(); err != nil {
		t.Fatal(err)
	}
	checkOrder := func() {
		t.Helper()
		got, err := a.Store.MappingIDs(a.ActiveWorkspace())
		if err != nil || !slices.Equal(got, order) {
			t.Fatalf("持久化顺序 %v，期望 %v，读取错误 %v", got, order, err)
		}
		if a.Dirty() {
			t.Fatal("调整顺序不应使配置变脏")
		}
	}
	checkOrder()
	for at := range order {
		for _, up := range []bool{true, false} {
			if err := a.MoveMapping(order[at], up); err != nil {
				t.Fatal(err)
			}
			to := at + 1
			if up {
				to = at - 1
			}
			if to >= 0 && to < len(order) {
				order[at], order[to] = order[to], order[at]
			}
			checkOrder()
		}
	}
}

// TestDragRowReorders drives the drag the table itself offers: a row
// pressed on its name, carried over another, and released lands the order
// in the store, through the same call the context menu's 上移/下移 use —
// and a row dropped where it came from does nothing.
func TestDragRowReorders(t *testing.T) {
	a := testApp(t)
	first := createReorderRule(t, a, "拖动一号")
	second := createReorderRule(t, a, "拖动二号")
	third := createReorderRule(t, a, "拖动三号")
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	tt := tester(t, a, 1200, 760)

	// The store lands the reorder off the main thread; the table catches
	// up a frame later. Waiting on the table's own text (rather than the
	// store) is what makes the next drag's coordinates honest.

	// The drop goes below the second row's middle and above the third's —
	// before 三号 in the list as it stands — so the first lands second.
	// (Above 二号's middle would be the first row's own place: the
	// toolkit drops that as the no-op it is.)
	firstDropVisible := func() bool {
		return showsRowsInOrder(tt, "拖动二号", "拖动一号", "拖动三号") && storedOrderIs(t, a, second, first, third)
	}
	row1, ok := tt.Find("拖动一号")
	if !ok {
		t.Fatalf("the row is missing: %v", tt.Texts())
	}
	row2, _ := tt.Find("拖动二号")
	dragRow(t, tt, row1.X+row1.W/2, row1.Y+row1.H/2, row2.X+row2.W/2, row2.Y+row2.H*0.6)
	waitFor(t, tt, "the drag to land", firstDropVisible)

	// Dropping a row where it came from changes nothing.
	row0, _ := tt.Find("拖动二号")
	dragRow(t, tt, row0.X+row0.W/2, row0.Y+row0.H/2, row0.X+row0.W/2, row0.Y+row0.H/2+6)
	tt.Frame()
	if !firstDropVisible() {
		t.Fatal("原地放下改变了顺序")
	}

	// A drag past the last row's middle carries the row to the end.
	row0, _ = tt.Find("拖动二号")
	last, _ := tt.Find("拖动三号")
	dragRow(t, tt, row0.X+row0.W/2, row0.Y+row0.H/2, last.X+last.W/2, last.Y+last.H*0.9)
	waitFor(t, tt, "the row to reach the end", func() bool {
		return showsRowsInOrder(tt, "拖动一号", "拖动三号", "拖动二号") && storedOrderIs(t, a, first, third, second)
	})
	if a.Dirty() {
		t.Error("a drag must not mark the configuration dirty")
	}

	// The context menu's moves still work beside the drag.
	if err := a.MoveMapping(third, true); err != nil {
		t.Fatal(err)
	}
	// 三号 swaps with 一号: [三号, 一号, 二号].
	if !storedOrderIs(t, a, third, first, second) {
		t.Fatal("菜单上移后的规则 ID 顺序错误")
	}
}
