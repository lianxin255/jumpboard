package e2e

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/app"
	"github.com/lianxin255/jumpboard/internal/model"
)

// mask 的第 i 位记录第 i 条规则的开关，ID 用于核对同一条持久化记录。
func seedBatchSwitches(t *testing.T, count, mask int) (*app.App, []string) {
	t.Helper()
	a := testApp(t)
	ids := make([]string, count)
	for i := range ids {
		rule := model.Mapping{Name: fmt.Sprintf("规则%d", i), Protocol: model.TCP, ListenPort: 18101 + i,
			UpstreamHost: "127.0.0.1", UpstreamPort: 3306, Enabled: mask&(1<<i) != 0}
		saved, err := a.Store.CreateMapping(a.ActiveWorkspace(), rule)
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = saved.ID
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	return a, ids
}

func checkBatchSwitches(t *testing.T, a *app.App, tt *ui.Tester, ids []string, mask int) {
	t.Helper()
	waitFor(t, tt, fmt.Sprintf("开关恢复到 %b", mask), func() bool {
		rows, err := a.Store.ListMappings(a.ActiveWorkspace())
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(ids) {
			t.Fatalf("规则数变为 %d", len(rows))
		}
		for i, m := range rows {
			if m.ID != ids[i] {
				t.Fatal("规则身份或顺序发生变化")
			}
			if m.Enabled != (mask&(1<<i) != 0) {
				return false
			}
		}
		_, _, _, _, _, _, busy, _ := a.Snapshot()
		return !busy
	})
}

func TestBatchEnableDisable(t *testing.T) {
	a, ids := seedBatchSwitches(t, 3, 0)
	tt := tester(t, a, 1200, 760)
	for _, action := range []struct {
		label string
		want  int
	}{{"全部启用", 7}, {"全部停用", 0}} {
		tt.Frame()
		if err := tt.Click(action.label); err != nil {
			t.Fatal(err)
		}
		checkBatchSwitches(t, a, tt, ids, action.want)
	}
}

// TestFilterEmptyClear clears a search that matches nothing.
func TestFilterEmptyClear(t *testing.T) {
	a := testApp(t)
	m := model.Mapping{
		Name: "仅此一条", Protocol: model.TCP, ListenPort: 19001,
		UpstreamHost: "127.0.0.1", UpstreamPort: 80, Enabled: true,
	}
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	tt := tester(t, a, 1200, 760)
	tt.Frame()

	if err := tt.Click("搜索规则"); err != nil {
		t.Fatal(err)
	}
	tt.Type("根本不存在的名字zzz")
	tt.Frame()
	if !tt.HasText("没有匹配的规则") {
		t.Fatalf("empty filter card missing: %v", tt.Texts())
	}
	if err := tt.Click("清除筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("仅此一条") {
		t.Fatalf("clearing filter should show the rule again: %v", tt.Texts())
	}
}

// 两条规则的每种启停组合都应在点击撤销后恢复各自原来的开关。
func TestBatchEnableUndoPutsItBack(t *testing.T) {
	for initial := 0; initial < 4; initial++ {
		for _, action := range []struct {
			label  string
			target int
		}{{"全部启用", 3}, {"全部停用", 0}} {
			t.Run(fmt.Sprintf("%02b/%s", initial, action.label), func(t *testing.T) {
				a, ids := seedBatchSwitches(t, 2, initial)
				tt := tester(t, a, 1200, 760)
				tt.Frame()
				if initial == action.target {
					if tt.HasText(action.label) {
						t.Fatalf("没有可变更的规则时仍显示 %s", action.label)
					}
					return
				}
				if err := tt.Click(action.label); err != nil {
					t.Fatal(err)
				}
				checkBatchSwitches(t, a, tt, ids, action.target)
				waitFor(t, tt, "撤销可用", func() bool { return tt.HasText("撤销") })
				if err := tt.Click("撤销"); err != nil {
					t.Fatal(err)
				}
				checkBatchSwitches(t, a, tt, ids, initial)
			})
		}
	}
}

// 忙碌拒绝不能把撤销按钮一起吃掉。两条规则分别覆盖启用和停用方向；
// 释放后台任务后，用户必须还能点同一个按钮并恢复各规则的原始开关。
func TestBatchUndoSurvivesBusyRefusal(t *testing.T) {
	for _, busy := range []bool{false, true} {
		for _, action := range []struct {
			label string
			mask  int
		}{{"全部启用", 3}, {"全部停用", 0}} {
			t.Run(fmt.Sprintf("busy=%t/%s", busy, action.label), func(t *testing.T) {
				const initial = 1
				a, ids := seedBatchSwitches(t, 2, initial)
				tt := tester(t, a, 1200, 760)
				tt.Frame()
				if err := tt.Click(action.label); err != nil {
					t.Fatal(err)
				}
				checkBatchSwitches(t, a, tt, ids, action.mask)
				waitFor(t, tt, "撤销按钮", func() bool { return tt.HasText("撤销") })

				if busy {
					entered, release := make(chan struct{}), make(chan struct{})
					finish := sync.OnceFunc(func() { close(release) })
					defer finish()
					a.RunAction("check", func() error {
						close(entered)
						<-release
						return nil
					})
					select {
					case <-entered:
					case <-time.After(5 * time.Second):
						t.Fatal("blocking task did not start")
					}
					if err := tt.Click("撤销"); err != nil {
						t.Fatal(err)
					}
					tt.Frame()
					st, _ := a.Status()
					if !strings.Contains(st.Text, "没有执行「撤销」") || st.Undo == nil {
						t.Fatalf("busy click lost the retry: %+v", st)
					}
					if !tt.HasText("撤销") {
						t.Fatalf("busy refusal hid the undo button: %v", tt.Texts())
					}
					rows, err := a.Store.ListMappings(a.ActiveWorkspace())
					if err != nil {
						t.Fatal(err)
					}
					for i, m := range rows {
						if m.ID != ids[i] || m.Enabled != (action.mask&(1<<i) != 0) {
							t.Fatalf("busy click changed rule %d: %+v", i, m)
						}
					}
					finish()
					checkBatchSwitches(t, a, tt, ids, action.mask)
				}

				if err := tt.Click("撤销"); err != nil {
					t.Fatalf("retry unavailable: %v", err)
				}
				checkBatchSwitches(t, a, tt, ids, initial)
			})
		}
	}
}
