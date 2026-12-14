package app

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// 刷新可以替换整张规则表。先前 UI 帧留下的行键和标签必须仍然成对指向旧行。
func TestPropMappingFrameKeepsPublishedRows(t *testing.T) {
	a := formApp(t)
	v := NewViewForTest(a)
	tt := ui.NewTester(v.Draw, 1200, 760)
	ws := a.ActiveWorkspace()
	rapid.Check(t, func(t *rapid.T) {
		size := rapid.IntRange(1, 12).Draw(t, "size")
		nextSize := rapid.IntRange(1, 12).Draw(t, "nextSize")
		publish := func(n int, prefix string) []model.Mapping {
			rows := make([]model.Mapping, n)
			for i := range rows {
				rows[i] = model.Mapping{ID: fmt.Sprintf("%s-%d", prefix, i), Name: fmt.Sprintf("规则-%s-%d", prefix, i), Protocol: model.TCP}
			}
			if err := a.Store.ReplaceAllMappings(ws, rows); err != nil {
				t.Fatal(err)
			}
			if err := a.Reload(); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			return rows
		}
		before := publish(size, "old")
		key, label := v.table.Key, v.table.Label
		after := publish(nextSize, "new")
		for i, row := range before {
			if key(i) != row.ID || label(i) != row.Name {
				t.Fatalf("old frame row %d changed after reload", i)
			}
		}
		for i, row := range after {
			if v.table.Key(i) != row.ID || v.table.Label(i) != row.Name {
				t.Fatalf("new frame row %d did not load", i)
			}
		}
	})
}
