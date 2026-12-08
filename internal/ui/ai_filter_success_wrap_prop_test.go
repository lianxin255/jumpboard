package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
)

// 有命中的成功说明必须给计数和清除按钮留出位置；零命中另走空状态入口。
func TestPropAIFilterSuccessRowStaysInsideTheWindow(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rationale := longReason(t, "rationale", 600)
		switch rapid.IntRange(0, 2).Draw(t, "kind") {
		case 0:
			rationale = strings.Repeat("0123456789abcdef", rapid.IntRange(8, 32).Draw(t, "hexBlocks"))
		case 1:
			rationale = strings.Repeat("这条规则符合端口条件，保留在筛选结果中。", rapid.IntRange(1, 16).Draw(t, "sentences"))
		}
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		theme := rapid.SampledFrom([]appt.ThemeChoice{appt.ThemeLight, appt.ThemeDark}).Draw(t, "theme")
		n := rapid.IntRange(2, 5).Draw(t, "mappings")
		hits := rapid.IntRange(1, n-1).Draw(t, "hits")
		a := a3App(t)
		names, ids := make([]string, n), make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf("svc-%d", i)
			m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
				Name: names[i], Protocol: model.TCP, Enabled: true,
				ListenPort: 20000 + i, UpstreamHost: "10.0.0.1", UpstreamPort: 80,
			})
			if err != nil {
				t.Fatalf("建映射：%v", err)
			}
			ids[i] = m.ID
		}
		if err := a.Reload(); err != nil {
			t.Fatalf("载入映射：%v", err)
		}
		content, err := json.Marshal(map[string]any{"ids": ids[:hits], "rationale": rationale})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(reply)
		}))
		t.Cleanup(srv.Close)
		if err := a.SetAI(srv.URL, "test-model"); err != nil {
			t.Fatalf("配置 AI：%v", err)
		}
		a.SetPage(appt.PageMappings)
		v := NewViewForTest(a)
		tt := a3TesterFor(t, a, v, width, height, theme)
		a3RunFilter(t, v, "端口条件")
		a3Wait(t, tt, "筛选结果", func() bool {
			busy, errText, query, _, _ := a.AIFilterState()
			return !busy && (errText != "" || query != "")
		})
		_, errText, _, gotReason, gotIDs := a.AIFilterState()
		if errText != "" || gotReason != rationale || len(gotIDs) != hits {
			t.Fatalf("成功结果不符：err=%q rationale=%q ids=%v", errText, gotReason, gotIDs)
		}
		inside := func(r ui.Rect) bool {
			return r.W > 0 && r.H > 0 && r.X >= -0.5 && r.Y >= -0.5 && r.X+r.W <= float32(width)+0.5 && r.Y+r.H <= float32(height)+0.5
		}
		text, okText := nodePrefixed(tt, ui.RoleText, "AI 筛选「")
		count, okCount := tt.AccessByRole(ui.RoleText, fmt.Sprintf("（%d 条）", hits))
		button, okButton := tt.Find("清除筛选")
		if !okText || !okCount || !okButton || !inside(text.Bounds) || !inside(count.Bounds) || !inside(button) {
			t.Fatalf("%dx%d：成功说明 %v、计数 %v、清除按钮 %v 没有全部留在窗口内（找到=%v/%v/%v）", width, height, text.Bounds, count.Bounds, button, okText, okCount, okButton)
		}
		baseline := ui.NewTester(func(c *ui.Context) {
			ui.Textf(c, "（%d 条）", hits).FontSize(CaptionSize)
		}, width, height)
		baseline.SetDark(theme == appt.ThemeDark)
		baseline.Frame()
		singleLine, ok := baseline.AccessByRole(ui.RoleText, fmt.Sprintf("（%d 条）", hits))
		if !ok || count.Bounds.H > singleLine.Bounds.H+0.5 {
			t.Fatalf("结果计数被挤成多行：%v，单行高度 %v", count.Bounds, singleLine.Bounds.H)
		}
		a3Click(t, tt, "清除筛选")
		busy, errText, query, reason, remaining := a.AIFilterState()
		if busy || errText != "" || query != "" || reason != "" || remaining != nil {
			t.Fatalf("清除后状态未复原：busy=%v err=%q query=%q reason=%q ids=%v", busy, errText, query, reason, remaining)
		}
		listed := a3NamesInTable(t, tt, names, width, height)
		for _, name := range names {
			if !listed[name] {
				t.Fatalf("清除后表格没有恢复 %q", name)
			}
		}
	})
}
