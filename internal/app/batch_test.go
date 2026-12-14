package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// enabledOf reads one rule's switch from the store.
func enabledOf(t *testing.T, a *App, id string) bool {
	t.Helper()
	m, err := a.Store.GetMapping(id)
	if err != nil {
		t.Fatalf("reading the rule: %v", err)
	}
	return m.Enabled
}

// namesLeft lists the rules the store still holds, in its order.
func namesLeft(t *testing.T, a *App) []string {
	t.Helper()
	list, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(list))
	for _, m := range list {
		names = append(names, m.Name)
	}
	return names
}

// TestBatchDeleteMappings removes several rules in one pass and leaves
// the counts the window shows.
func TestBatchDeleteMappings(t *testing.T) {
	a := newTestApp(t)
	ids := seedRules(t, a, "甲", "乙", "丙")

	if err := a.DeleteMappings([]string{ids[0], ids[2]}); err != nil {
		t.Fatal(err)
	}
	if got := namesLeft(t, a); len(got) != 1 || got[0] != "乙" {
		t.Fatalf("store = %v, want [乙]", got)
	}
	if !a.Dirty() {
		t.Error("a batch delete should mark the configuration dirty")
	}
	if st, ok := a.Status(); !ok || st.Text != "已删除 2 条规则" {
		t.Errorf("status = %q %v, want 已删除 2 条规则", st.Text, ok)
	}
}

// Unselected rules keep their state. Every requested ID, including a repeat,
// contributes one ordered log entry and one unit to the reported count.
func FuzzBatchSetMappingsEnabled(f *testing.F) {
	f.Add([]byte{2, 0, 2, 1})
	f.Add([]byte{1, 1})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, order []byte) {
		if len(order) > 32 {
			t.Skip()
		}
		a := newTestApp(t)
		names := []string{"甲", "乙", "丙"}
		ids := seedRules(t, a, names...)
		var input []string
		selected := make(map[string]bool)
		for _, b := range order {
			id := ids[int(b)%len(ids)]
			input = append(input, id)
			selected[id] = true
		}
		for _, on := range []bool{false, true} {
			verb := "停用"
			if on {
				verb = "启用"
			}
			if err := a.SetMappingsEnabled(input, on); err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				if enabledOf(t, a, id) != (!selected[id] || on) {
					t.Fatalf("%s 后规则 %s 开关错误，输入 %v", verb, id, order)
				}
			}
			var messages []string
			for _, b := range order {
				messages = append(messages, verb+"映射「"+names[int(b)%len(ids)]+"」")
			}
			checkBatchLogs(t, a, verb, messages)
			if a.Dirty() != (len(input) > 0) {
				t.Fatalf("输入 %v，脏标记 %t", order, a.Dirty())
			}
			if len(input) > 0 {
				want := fmt.Sprintf("已%s %d 条规则", verb, len(input))
				if st, ok := a.Status(); !ok || st.Text != want {
					t.Fatalf("期望 %q，得到 %q", want, st.Text)
				}
			}
		}
	})
}

func checkBatchLogs(t *testing.T, a *App, verb string, want []string) {
	t.Helper()
	logs, err := a.Store.ListLogs(-1)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range logs {
		if strings.HasPrefix(entry.Message, verb+"映射") {
			got = append(got, entry.Message)
		}
	}
	slices.Reverse(got)
	if !slices.Equal(got, want) {
		t.Fatalf("日志 %v，期望 %v", got, want)
	}
}

// TestBatchDeleteMappingsError stops at the first rule that fails, says
// how many went before it, and keeps what the batch never reached.
func TestBatchDeleteMappingsError(t *testing.T) {
	a := newTestApp(t)
	ids := seedRules(t, a, "甲", "乙", "丙")

	err := a.DeleteMappings([]string{ids[0], "不存在的", ids[1]})
	if err == nil {
		t.Fatal("a batch with a missing rule should fail")
	}
	if !strings.Contains(err.Error(), "已处理 1 条，第 2 条失败") {
		t.Errorf("error = %v, want the partial count in it", err)
	}
	if got := namesLeft(t, a); len(got) != 2 || got[0] != "乙" || got[1] != "丙" {
		t.Fatalf("store = %v, want [乙 丙]", got)
	}
	if !a.Dirty() {
		t.Error("the rules deleted before the failure should mark the configuration dirty")
	}
}

// TestBatchSetMappingsEnabledError stops at the first rule that fails,
// leaving the flips before it in place and the rest untouched.
func TestBatchSetMappingsEnabledError(t *testing.T) {
	names := []string{"甲", "乙", "丙"}
	for _, fault := range []string{"missing", "ABORT", "ROLLBACK"} {
		for failed := range names {
			t.Run(fmt.Sprintf("%s/%d", fault, failed+1), func(t *testing.T) {
				a := newTestApp(t)
				ids := seedRules(t, a, names...)
				input := slices.Clone(ids)
				if fault == "missing" {
					input[failed] = "不存在的"
				} else {
					// 两种拒绝方式在逐条提交时都只影响当前规则。
					trigger := fmt.Sprintf("CREATE TEMP TRIGGER refuse_switch BEFORE UPDATE OF enabled ON mappings WHEN OLD.name='%s' BEGIN SELECT RAISE(%s,'refused'); END", names[failed], fault)
					if _, err := a.Store.DB().Exec(trigger); err != nil {
						t.Fatal(err)
					}
				}
				err := a.SetMappingsEnabled(input, false)
				want := fmt.Sprintf("已处理 %d 条，第 %d 条失败", failed, failed+1)
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("期望 %q，得到 %v", want, err)
				}
				var messages []string
				for i, id := range ids {
					if enabledOf(t, a, id) != (i >= failed) {
						t.Fatalf("第 %d 条开关不符", i+1)
					}
					if i < failed {
						messages = append(messages, "停用映射「"+names[i]+"」")
					}
				}
				checkBatchLogs(t, a, "停用", messages)
				if a.Dirty() != (failed > 0) {
					t.Fatalf("已处理 %d 条，脏标记 %t", failed, a.Dirty())
				}
			})
		}
	}
}
