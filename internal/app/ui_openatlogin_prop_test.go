package app

import (
	"errors"
	"image"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"
)

// 守的是 49acf12：设置页「开机自启动」开关原先写的是 `_ = a.SetOpenAtLogin(on)`，
// 失败被吞掉——开关弹回关，屏上没有任何解释。现在失败要以 toast 报出原因，
// 开关照旧画成关；成功时开关画成开、没有失败提示。
func TestPropOpenAtLoginFailureIsSeenAndStaysOff(t *testing.T) {
	for _, tc := range []struct {
		name    string
		errHook bool
	}{{"success", false}, {"failure", true}} {
		t.Run(tc.name, func(t *testing.T) {
			rapid.Check(t, func(t *rapid.T) {
				errText := a3HookError(t)
				width := rapid.IntRange(960, 1800).Draw(t, "width")
				height := rapid.IntRange(640, 1500).Draw(t, "height")
				theme := ThemeLight
				if rapid.Bool().Draw(t, "dark") {
					theme = ThemeDark
				}

				a := a3App(t)
				var hookErr error
				if tc.errHook {
					hookErr = errors.New(errText)
				}
				a.OnOpenAtLogin = func(bool) error { return hookErr }
				// 直接落到设置的「通用与外观」分组：怎么导航过去不是这条属性的事。
				a.SetPage(PageSettings)
				v := NewViewForTest(a)
				v.settingsSection = 1
				tt := a3TesterFor(t, a, v, width, height, theme)
				a3Reveal(t, tt, "开机自启动", width, height)

				swBefore, ok := tt.Access("开机自启动")
				if !ok || swBefore.Checked {
					t.Fatalf("%dx%d：设置页上的「开机自启动」开关读不到或还没点就画成开（ok=%v checked=%v）", width, height, ok, swBefore.Checked)
				}
				before := a3CopyImage(tt.Image())
				a3Click(t, tt, "开机自启动")
				// toast 有 200ms 淡入，测试器的时钟自己不走：先推进过去，再读屏。
				tt.Advance(300 * time.Millisecond)
				tt.Frame()
				swAfter, ok := tt.Access("开机自启动")
				if !ok {
					t.Fatalf("%dx%d：点击后找不到开机自启动开关", width, height)
				}

				if !tc.errHook {
					if tt.HasText("设置开机自启失败") {
						t.Fatalf("%dx%d：钩子成功，屏上却有失败提示", width, height)
					}
					if !swAfter.Checked {
						t.Fatalf("%dx%d：钩子成功，开关却画成关", width, height)
					}
					return
				}
				a3AssertToastVisible(t, tt, "设置开机自启失败："+errText, width, height, before)
				if swAfter.Checked {
					t.Fatalf("%dx%d：钩子报错 %q，开关却画成了开", width, height, a3OneLine(errText))
				}
			})
		})
	}
}

// a3ErrRunes 是错误原文会出现的字符：除了汉字表，还有英文、数字、%、各种引号和标点。
var a3ErrRunes = []rune(`%'"“”‘’\/:;,.!?()<>#&=~+-_ ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789`)

// a3HookError 生成钩子报的错误原文：1–120 个字符，0–3 个换行，一定带一个 %
// 和一个引号（格式串与标点最容易在提示里走样）。每 24 个字符内必有一个空格
// 或换行，给折行留断点——没有断点的长串会被 toast 裁掉，那是另一个缺陷，
// 不在这条属性的范围内。
func a3HookError(t *rapid.T) string {
	raw := []rune(rapid.StringOfN(rapid.RuneFrom(a3ErrRunes, unicode.Han), 1, 100, 400).Draw(t, "hookError"))
	raw = append(raw, '%', rapid.SampledFrom([]rune(`"'“”‘’`)).Draw(t, "quote"))
	var b strings.Builder
	newlines := rapid.IntRange(0, 3).Draw(t, "newlines")
	for len(raw) > 0 {
		n := rapid.IntRange(8, 24).Draw(t, "chunk")
		if n > len(raw) {
			n = len(raw)
		}
		b.WriteString(string(raw[:n]))
		raw = raw[n:]
		if len(raw) == 0 {
			break
		}
		if newlines > 0 && rapid.Bool().Draw(t, "newline") {
			b.WriteByte('\n')
			newlines--
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// a3AssertToastVisible 断言 toast 的整段文字真的画在窗口里，而不只是在状态里：
// 文字节点没有被裁剪、整段落在窗口内、toast 的底色盖住了页面、文字区域有笔画，
// 并且这些像素是点击之后才出现的。
func a3AssertToastVisible(t *rapid.T, tt *ui.Tester, want string, width, height int, before *image.RGBA) {
	t.Helper()
	if !tt.HasText(want) {
		t.Fatalf("%dx%d：屏上没有「%s」", width, height, a3OneLine(want))
	}
	r, okFind := tt.Find(want)
	node, okNode := tt.AccessByRole(ui.RoleText, want)
	box, okBox := tt.Access(want)
	if !okFind || !okNode || !okBox {
		t.Fatalf("%dx%d：toast 文字 %q 在无障碍树里找不到（find=%v text=%v status=%v）", width, height, a3OneLine(want), okFind, okNode, okBox)
	}
	whole := r.W >= node.Bounds.W-0.5 && r.H >= node.Bounds.H-0.5
	inside := r.X >= 0 && r.Y >= 0 && r.X+r.W <= float32(width)+0.5 && r.Y+r.H <= float32(height)+0.5
	img := tt.Image()
	surface := img.RGBAAt(int(box.Bounds.X+12), int(box.Bounds.Y+box.Bounds.H/2)) // 盒子左内边距的中点，碰不到字
	page := img.RGBAAt(2, height-2)                                               // 窗口左下角，toast 居中，盖不到这里
	painted := absDiff(surface.R, page.R) > 2 || absDiff(surface.G, page.G) > 2 || absDiff(surface.B, page.B) > 2
	ink := int(r.W+1)*int(r.H+1) - pixelsNear(img, r, ui.Color{R: surface.R, G: surface.G, B: surface.B, A: 255}, 6)
	changed := changedPixels(before, img, r)
	if !whole || !inside || !painted || ink == 0 || changed == 0 {
		t.Fatalf("%dx%d：toast 文字没有完整画出来：整段可见=%v 屏上盒=%v 文字节点=%v 在窗口内=%v 底色盖住页面=%v 笔画像素=%d 点击前后变化的像素=%d",
			width, height, whole, r, node.Bounds, inside, painted, ink, changed)
	}
}

// a3CopyImage 复制一帧，留给之后比较像素用。
func a3CopyImage(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	copy(dst.Pix, src.Pix)
	return dst
}

// a3OneLine 把换行压成一个记号，报错时一行能读完。
func a3OneLine(s string) string {
	return strings.ReplaceAll(s, "\n", "⏎")
}
