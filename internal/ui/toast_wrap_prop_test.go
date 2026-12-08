package ui

import (
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
)

// zwsp 是 toastText 放进长串里给它折行的零宽空格（dialogs.go 的 breakToastWords）。
const zwsp = "\u200b"

// 守的是：状态提示的原因里带着一段没有断点的长串（base64、十六进制指纹、长标识符）时，
// 提示把它原样交给工具包；工具包不在词内折行，也不把文字缩到比最宽的词窄，长串就横着
// 冲出提示和窗口，原因的结尾看不到。现在长的字母数字串里每隔几个字符有一个零宽空格，
// 工具包在那里折行：文字落在提示里，提示落在窗口里。
// 断言的是布局矩形而不是无障碍树里的整段文字——被裁掉的文字在树里仍是全文。
func TestPropToastKeepsALongReasonInsideTheWindow(t *testing.T) {
	unbreakable := 0
	rapid.Check(t, func(t *rapid.T) {
		reason := longReason(t, "reason", 600)
		if hasUnbreakableRun(reason) {
			unbreakable++
		}
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1200).Draw(t, "height")
		theme := appt.ThemeLight
		if rapid.Bool().Draw(t, "dark") {
			theme = appt.ThemeDark
		}

		a := a3App(t)
		a.SetPage(appt.PageMappings)
		v := NewViewForTest(a)
		tt := a3TesterFor(t, a, v, width, height, theme)

		a.Fail("%s", reason)
		tt.Frame()
		tt.Advance(400 * time.Millisecond) // 刚加进来的提示是透明的，等它显影
		tt.Frame()

		box, okBox := nodeNamed(tt, ui.RoleStatus, reason)
		text, okText := nodeNamed(tt, ui.RoleText, reason)
		if !okBox || !okText {
			t.Fatalf("%dx%d：失败后无障碍树里没有这条提示（提示=%v 文字=%v），原因是 %q", width, height, okBox, okText, a3OneLine(reason))
		}
		within := func(outer, inner ui.Rect) bool {
			return inner.X >= outer.X-0.5 && inner.Y >= outer.Y-0.5 && inner.X+inner.W <= outer.X+outer.W+0.5 && inner.Y+inner.H <= outer.Y+outer.H+0.5
		}
		window := ui.Rect{W: float32(width), H: float32(height)}
		// 修复前这里见红：文字横着冲出提示，提示留在窗口里，文字去了窗口外。
		if !within(box.Bounds, text.Bounds) || !within(window, box.Bounds) {
			t.Fatalf("%dx%d：原因的文字占 %v，装不进提示 %v（提示在窗口内=%v），结尾在提示外：%q",
				width, height, text.Bounds, box.Bounds, within(window, box.Bounds), a3OneLine(reason))
		}
		// 屏幕上真的有：原因的最后一行有笔画。
		last := text.Bounds
		if last.H >= 28 {
			last.Y += last.H / 2
			last.H /= 2
		}
		img := tt.Image()
		surface := img.RGBAAt(int(box.Bounds.X+12), int(box.Bounds.Y+box.Bounds.H/2)) // 提示左内边距的中点，碰不到字
		ink := int(last.W+1)*int(last.H+1) - pixelsNear(img, last, ui.Color{R: surface.R, G: surface.G, B: surface.B, A: 255}, 6)
		if ink == 0 {
			t.Fatalf("%dx%d：提示里原因的最后一行 %v 没有笔画（提示 %v，文字 %v）：%q", width, height, last, box.Bounds, text.Bounds, a3OneLine(reason))
		}
	})
	if unbreakable == 0 {
		t.Fatalf("空洞：没有生成过带长串的原因")
	}
}

// nodeNamed 在无障碍树里找角色为 role、名字去掉零宽空格后是 want 的节点，取最后一个：
// 提示最后画，在树的末尾。
func nodeNamed(tt *ui.Tester, role ui.Role, want string) (ui.AccessInfo, bool) {
	var found ui.AccessInfo
	ok := false
	for _, info := range tt.AccessAll() {
		if info.Role == role && strings.ReplaceAll(info.Name, zwsp, "") == want {
			found, ok = info, true
		}
	}
	return found, ok
}

// longReason 生成 1–max 个字符的原因，像引擎应用失败、证书读不出来的报错原文那样中英文
// 混排：散文（汉字、字母数字、标点，之间有空格和换行），夹着 8–240 个字符的十六进制串、
// base64 串和长标识符——后三类整段没有断点，是把提示挤出窗口的那种文字；间隔里的
// 不换行空格（U+00A0）也不断行，会把两段粘成更长的一串。
func longReason(t *rapid.T, name string, max int) string {
	n := rapid.IntRange(1, max).Draw(t, name)
	prose := rapid.RuneFrom([]rune(`%'"“”‘’\/:;,.!?()<>#&=~+-_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789`), unicode.Han)
	tokens := rapid.SampledFrom([][]rune{
		[]rune("0123456789abcdefABCDEF"),
		[]rune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="),
		[]rune("abcdefghijklmnopqrstuvwxyz0123456789_."),
	})
	gap := rapid.SampledFrom([]rune("   \n，：、；.\u00a0"))
	var b strings.Builder
	for len([]rune(b.String())) < n {
		// rapid 的字符串长度偏小，长度单独均匀抽。
		l := rapid.IntRange(8, 240).Draw(t, name+"Len")
		if rapid.IntRange(0, 5).Draw(t, name+"Part") < 3 {
			l = rapid.IntRange(1, 40).Draw(t, name+"ProseLen")
			b.WriteString(rapid.StringOfN(prose, l, l, -1).Draw(t, name+"Prose"))
		} else {
			b.WriteString(rapid.StringOfN(rapid.RuneFrom(tokens.Draw(t, name+"Set")), l, l, -1).Draw(t, name+"Token"))
		}
		b.WriteRune(gap.Draw(t, name+"Gap"))
	}
	out := []rune(b.String())
	if len(out) > n {
		out = out[:n]
	}
	return strings.TrimRight(string(out), " \n")
}

// hasUnbreakableRun 报告 s 里有没有一段 40 个字符以上折不了的长串。字母、数字、下划线
// 和点算在内，汉字不算——汉字之间本来就折行。
func hasUnbreakableRun(s string) bool {
	run := 0
	for _, r := range s {
		if r == '_' || r == '.' || (unicode.IsLetter(r) || unicode.IsDigit(r)) && !unicode.Is(unicode.Han, r) {
			if run++; run >= 40 {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}
