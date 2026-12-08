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

// 守的是 toast_wrap_prop_test.go 那个缺陷的另一半：提示带着撤销按钮时，长串把按钮挤出
// 窗口，撤销就点不到。带撤销的状态只有批量启停会产生，文字很短，应用层走不出一条
// 长原因的撤销提示；这里直接画工具包的提示，文字用 toast 交给它的那一段。
func TestPropToastUndoButtonStaysInsideTheWindow(t *testing.T) {
	unbreakable := 0
	rapid.Check(t, func(t *rapid.T) {
		reason := longReason(t, "reason", 600)
		if hasUnbreakableRun(reason) {
			unbreakable++
		}
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1200).Draw(t, "height")
		dark := rapid.Bool().Draw(t, "dark")
		undos := 0
		tt := ui.NewTester(func(c *ui.Context) {
			choice := appt.ThemeLight
			if dark {
				choice = appt.ThemeDark
			}
			c.SetTheme(theme(TokensFor(choice, dark)))
			c.Root().Background(TokensFor(choice, dark).Canvas)
			c.ToastAction(toastText(reason), "撤销", func() { undos++ })
		}, width, height)
		tt.SetDark(dark)
		tt.Frame()
		tt.Advance(400 * time.Millisecond) // 刚加进来的提示是透明的，等它显影
		tt.Frame()

		// 带按钮的提示，无障碍名字是文字加按钮名。
		box, okBox := nodePrefixed(tt, ui.RoleStatus, reason)
		text, okText := nodeNamed(tt, ui.RoleText, reason)
		undo, okUndo := tt.AccessByRole(ui.RoleButton, "撤销")
		within := func(outer, inner ui.Rect) bool {
			return inner.X >= outer.X-0.5 && inner.Y >= outer.Y-0.5 && inner.X+inner.W <= outer.X+outer.W+0.5 && inner.Y+inner.H <= outer.Y+outer.H+0.5
		}
		window := ui.Rect{W: float32(width), H: float32(height)}
		// 把长串原样交给工具包时这里见红：文字冲出提示，按钮落到窗口外。
		if !okBox || !okText || !okUndo || !within(box.Bounds, text.Bounds) || !within(window, box.Bounds) {
			t.Fatalf("%dx%d：撤销提示装不下原因的文字（提示=%v 文字=%v；找到 提示=%v 文字=%v 按钮=%v）：%q",
				width, height, box.Bounds, text.Bounds, okBox, okText, okUndo, a3OneLine(reason))
		}
		// 工具包在「文字一行放得下、加上按钮放不下」时会让按钮略微探出提示底板，
		// 只要它至少有一半留在窗口里就还点得到；长串把按钮整个挤出窗口才是缺陷。
		shown := min(undo.Bounds.X+undo.Bounds.W, float32(width)) - undo.Bounds.X
		if undo.Bounds.X < 0 || shown < undo.Bounds.W/2 {
			t.Fatalf("%dx%d：「撤销」只剩 %.1f/%.1f 像素在窗口里，被原因挤出去了：%v",
				width, height, shown, undo.Bounds.W, a3OneLine(reason))
		}
		if err := tt.Click("撤销"); err != nil {
			t.Fatalf("%dx%d：撤销按钮在 %v，点不到：%v", width, height, undo.Bounds, err)
		}
		tt.Frame()
		if undos != 1 {
			t.Fatalf("%dx%d：点「撤销」后撤销动作跑了 %d 次", width, height, undos)
		}
	})
	if unbreakable == 0 {
		t.Fatalf("空洞：没有生成过带长串的原因")
	}
}

// 守的是 toastText 的约定：没有长串的文字一字不改（短原因的显示与停留时间不变）；
// 有长串时只多出零宽空格，零宽空格只落在字母数字前、词字符后，长串里每 32 个
// 字母数字之内就有一个。32 写死、不跟着 toastWordChunk 走：常量被改大时，
// 这条属性不能跟着放水。
func TestPropToastTextBreaksLongWordsOnly(t *testing.T) {
	broken := 0
	rapid.Check(t, func(t *rapid.T) {
		in := longReason(t, "text", 600)
		out := toastText(in)
		if longestWordRun(in) <= toastWordLimit {
			if out != in {
				t.Fatalf("没有长串也被改了：%q → %q", a3OneLine(in), a3OneLine(out))
			}
			return
		}
		broken++
		if strings.ReplaceAll(out, zwsp, "") != in {
			t.Fatalf("去掉零宽空格后与原文不一致：%q → %q", a3OneLine(in), a3OneLine(out))
		}
		runes := []rune(out)
		letters := 0
		for i, r := range runes {
			switch {
			case r == '\u200b':
				if i == 0 || i == len(runes)-1 || !toastWordRune(runes[i-1]) || !toastAlnum(runes[i+1]) {
					t.Fatalf("零宽空格落在 %q 的第 %d 个字符前，两边不是「词字符、字母数字」", a3OneLine(in), i)
				}
				letters = 0
			case toastAlnum(r):
				if letters++; letters > 32 {
					t.Fatalf("%q 里连续 %d 个字母数字没有断点", a3OneLine(in), letters)
				}
			default:
				letters = 0
			}
		}
	})
	if broken == 0 {
		t.Fatalf("空洞：没有生成过长串")
	}
}

// 不换行空格两边在工具包那里也是一段不断的长串，断点得照放；属性里这种串太稀，
// 这里钉一个定死的例子。
func TestToastTextBreaksNoBreakSpaceRuns(t *testing.T) {
	joined := strings.Repeat("abcdefgh\u00a0", 20) // 每段 8 个字符，粘起来 180 个
	out := toastText(joined)
	if !strings.Contains(out, zwsp) {
		t.Fatalf("不换行空格粘起来的长串没有断点：%q", out)
	}
	if strings.ReplaceAll(out, zwsp, "") != joined {
		t.Fatalf("除了断点还改了别的：%q", out)
	}
}

// toastAlnum 报告 r 是否 toast 会给它断点的字母数字：汉字不算，汉字之间本来就折行。
func toastAlnum(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r)) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// longestWordRun 返回 s 里最长一段词字符（toastWordRune）的长度。
func longestWordRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if !toastWordRune(r) {
			run = 0
		} else if run++; run > longest {
			longest = run
		}
	}
	return longest
}
