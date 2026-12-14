package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/app"
)

func submitAIFilter(t *testing.T, a *app.App, serverURL, query, result string) *ui.Tester {
	t.Helper()
	if err := a.SetAI(serverURL, "test-model"); err != nil {
		t.Fatal(err)
	}
	tt := tester(t, a, 1200, 760)
	tt.Frame()
	fillField(t, tt, "AI 筛选", query)
	if err := tt.Click("开始筛选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, result, func() bool { return tt.HasText(result) })
	return tt
}

func clearAIFilter(t *testing.T, a *app.App, tt *ui.Tester, count int) {
	t.Helper()
	if err := tt.Click("清除筛选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "清除筛选后显示全部规则", func() bool {
		for i := range count {
			if !tt.HasText(fmt.Sprintf("规则%d", i)) {
				return false
			}
		}
		return !tt.HasText("清除筛选") && !tt.HasText("AI 筛选失败")
	})
	if busy, errText, query, rationale, ids := a.AIFilterState(); busy || errText != "" || query != "" || rationale != "" || len(ids) != 0 {
		t.Fatalf("清除后仍有筛选状态：%t %q %q %q %v", busy, errText, query, rationale, ids)
	}
}

// 每种非空匹配集合都同时约束表格、批量计数和实际写入范围。
func TestAIFilterNarrowsTable(t *testing.T) {
	const count = 3
	for mask := 1; mask < 1<<count; mask++ {
		t.Run(fmt.Sprintf("%03b", mask), func(t *testing.T) {
			a, ids := seedBatchSwitches(t, count, 0)
			var matched []string
			for i, id := range ids {
				if mask&(1<<i) != 0 {
					matched = append(matched, id)
				}
			}
			// 网关的回复顺序不能改变规则在表格中的位置。
			slices.Reverse(matched)
			reply, err := json.Marshal(map[string]any{"ids": matched, "rationale": "匹配指定端口"})
			if err != nil {
				t.Fatal(err)
			}
			tt := submitAIFilter(t, a, fakeOpenAI(t, string(reply)).URL, "按端口筛选", "匹配指定端口")
			var lastY float32 = -1
			for i := range ids {
				name := fmt.Sprintf("规则%d", i)
				rect, visible := tt.Find(name)
				if visible != (mask&(1<<i) != 0) {
					t.Fatalf("%s 可见性错误：%v", name, tt.Texts())
				}
				if visible {
					if rect.Y <= lastY {
						t.Fatalf("%s 顺序错误：上一行 y=%v，本行 y=%v", name, lastY, rect.Y)
					}
					lastY = rect.Y
				}
			}
			if !tt.HasText(fmt.Sprintf("筛选结果 %d 条", len(matched))) {
				t.Fatalf("批量计数错误：%v", tt.Texts())
			}
			if err := tt.Click("全部启用"); err != nil {
				t.Fatal(err)
			}
			checkBatchSwitches(t, a, tt, ids, mask)
			clearAIFilter(t, a, tt, count)
		})
	}
}

func TestAIFilterEmptyAnswer(t *testing.T) {
	a, ids := seedBatchSwitches(t, 2, 3)
	srv := fakeOpenAI(t, `{"ids":[],"rationale":"没有监听 9999 的映射"}`)
	tt := submitAIFilter(t, a, srv.URL, "9999", "没有监听 9999 的映射")
	if !tt.HasText("没有匹配的规则") || tt.HasText("规则0") || tt.HasText("规则1") {
		t.Fatalf("空结果页面错误：%v", tt.Texts())
	}
	clearAIFilter(t, a, tt, len(ids))
	checkBatchSwitches(t, a, tt, ids, 3)
}

func TestAIFilterServerErrorClears(t *testing.T) {
	a, ids := seedBatchSwitches(t, 2, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"message":"filter down"}}`)
	}))
	t.Cleanup(srv.Close)
	tt := submitAIFilter(t, a, srv.URL, "3306", "AI 筛选失败")
	if !tt.HasText("500") || !tt.HasText("规则0") || !tt.HasText("规则1") {
		t.Fatalf("错误提示或规则列表不符：%v", tt.Texts())
	}
	clearAIFilter(t, a, tt, len(ids))
	checkBatchSwitches(t, a, tt, ids, 3)
}
