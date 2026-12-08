package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
)

// 守的是：AI 筛选失败的原因一长（网关把整段上游报错塞进 message），失败行那行红字
// 不折行，把同一行里的「清除筛选」挤到窗口外，提示收不掉。现在失败原因按这一行剩下的
// 宽度折行，按钮留在窗口里，点得到，点了提示就退掉。
// 断言的是布局矩形而不是无障碍树里的整段文字——被裁掉的文字在树里仍是全文。
func TestPropAIFilterFailureRowStaysInsideTheWindow(t *testing.T) {
	unbreakable := 0
	rapid.Check(t, func(t *rapid.T) {
		msg := longReason(t, "gatewayMessage", 600)
		if hasUnbreakableRun(msg) {
			unbreakable++
		}
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		theme := appt.ThemeLight
		if rapid.Bool().Draw(t, "dark") {
			theme = appt.ThemeDark
		}
		status := rapid.SampledFrom(a3BadStatuses).Draw(t, "status")

		a := a3App(t)
		// 表格里没有映射时筛选不发请求，也就不会失败：先放两条。
		for i := 0; i < 2; i++ {
			if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
				Name: "svc-" + string(rune('a'+i)), Protocol: model.TCP, Enabled: true,
				ListenPort: 20000 + 7*i, UpstreamHost: "10.0.0.1", UpstreamPort: 80,
			}); err != nil {
				t.Fatalf("建映射：%v", err)
			}
		}
		if err := a.Reload(); err != nil {
			t.Fatalf("载入映射：%v", err)
		}
		body, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg}})
		gw := &a3FilterGateway{fail: a3FilterFailure{name: "非 2xx 带消息", status: status, ctype: "application/json", body: string(body)}}
		srv := httptest.NewServer(http.HandlerFunc(gw.serveHTTP))
		t.Cleanup(srv.Close)
		if err := a.SetAI(srv.URL, "test-model"); err != nil {
			t.Fatalf("配置 AI 服务：%v", err)
		}
		a.SetPage(appt.PageMappings)
		v := NewViewForTest(a)
		tt := a3TesterFor(t, a, v, width, height, theme)

		a3RunFilter(t, v, "8080")
		a3Wait(t, tt, "筛选失败", func() bool {
			busy, errText, _, _, _ := a.AIFilterState()
			return !busy && errText != ""
		})
		_, errText, _, _, _ := a.AIFilterState()
		text, okText := nodePrefixed(tt, ui.RoleText, "AI 筛选失败：")
		button, okButton := tt.Find("清除筛选")
		inside := func(r ui.Rect) bool {
			return r.X >= -0.5 && r.Y >= -0.5 && r.X+r.W <= float32(width)+0.5 && r.Y+r.H <= float32(height)+0.5
		}
		// 修复前这里见红：红字不折行，和按钮一起横着出了窗口。
		if !okText || !okButton || !inside(text.Bounds) || button.W <= 0 || !inside(button) {
			t.Fatalf("%dx%d：失败行 %v（文字节点=%v）和「清除筛选」%v（找到=%v）没有都留在窗口里，网关给的原因是 %q",
				width, height, text.Bounds, okText, button, okButton, a3OneLine(msg))
		}
		// 屏幕上真的有：红字的最后一行有笔画。
		last := text.Bounds
		if last.H >= 28 {
			last.Y += last.H / 2
			last.H /= 2
		}
		canvas := TokensFor(theme, theme == appt.ThemeDark).Canvas
		ink := int(last.W+1)*int(last.H+1) - pixelsNear(tt.Image(), last, canvas, 10)
		if ink == 0 {
			t.Fatalf("%dx%d：失败行的最后一行 %v 没有笔画（文字节点 %v）：%q", width, height, last, text.Bounds, a3OneLine(msg))
		}

		a3Click(t, tt, "清除筛选")
		busy, errText, query, rationale, ids := a.AIFilterState()
		if busy || errText != "" || query != "" || rationale != "" || len(ids) != 0 {
			t.Fatalf("%dx%d：点「清除筛选」后状态没清干净（busy=%v err=%q query=%q rationale=%q ids=%v）", width, height, busy, errText, query, rationale, ids)
		}
		if tt.HasText("AI 筛选失败") {
			t.Fatalf("%dx%d：点「清除筛选」后屏上还有失败提示", width, height)
		}
	})
	if unbreakable == 0 {
		t.Fatalf("空洞：没有生成过带长串的原因")
	}
}

// nodePrefixed 在无障碍树里找角色为 role、名字去掉零宽空格后以 prefix 开头的节点，取最后一个。
func nodePrefixed(tt *ui.Tester, role ui.Role, prefix string) (ui.AccessInfo, bool) {
	var found ui.AccessInfo
	ok := false
	for _, info := range tt.AccessAll() {
		if info.Role == role && strings.HasPrefix(strings.ReplaceAll(info.Name, zwsp, ""), prefix) {
			found, ok = info, true
		}
	}
	return found, ok
}
