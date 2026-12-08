package ui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/ui/icons"
)

// TestPropDisabledButtonsTakeNothing: a button built with disabled=true
// takes no click from the pointer and none from the keyboard, is left out
// of the focus order and is reported disabled — whatever it says, wherever
// it sits, in either theme. Before the fix the constructors only chose the
// face, so a disabled 应用配置 could still be pressed and tabbed to.
func TestPropDisabledButtonsTakeNothing(t *testing.T) {
	labelled := [...]func(*ui.Context, Tokens, string, bool) ui.Element{PrimaryAction, SecondaryAction, QuietAction, GhostAction}
	names := [...]string{"PrimaryAction", "SecondaryAction", "QuietAction", "GhostAction", "IconButton"}
	rapid.Check(t, func(t *rapid.T) {
		label := rapid.StringOfN(rapid.RuneFrom([]rune("应用配置预检保存取消删除AbcXYZ0129")), 1, 12, 40).Draw(t, "label")
		kind := rapid.IntRange(0, len(labelled)).Draw(t, "kind")
		dark := rapid.Bool().Draw(t, "dark")
		pad := float32(rapid.IntRange(0, 40).Draw(t, "pad"))
		choice := appt.ThemeLight
		if dark {
			choice = appt.ThemeDark
		}
		tk := TokensFor(choice, false)
		where := func(what string) string {
			return fmt.Sprintf("%s %q, dark=%v: %s", names[kind], label, dark, what)
		}

		// press draws the button, clicks its middle, holds the keyboard over
		// it, then Tabs. It returns how many clicks were fired and the button
		// as the tester reports it once Tab was pressed.
		press := func(disabled bool) (clicks int, report ui.AccessInfo, found bool) {
			view := func(c *ui.Context) {
				ui.Row(c).Padding(pad).Children(func() {
					var b ui.Element
					if kind == len(labelled) {
						b = IconButton(c, tk, icons.Delete, tk.FG, disabled)
					} else {
						b = labelled[kind](c, tk, label, disabled)
					}
					if b.Clicked() {
						clicks++
					}
				})
			}
			tt := ui.NewTester(view, 320, 140)
			tt.SetDark(dark)
			tt.Frame()
			r := ui.Rect{X: pad, Y: pad, W: IconButtonSize, H: IconButtonSize}
			for _, info := range tt.AccessAll() {
				if info.Role == ui.RoleButton {
					r, report, found = info.Bounds, info, true
				}
			}
			if !found && kind != len(labelled) {
				t.Fatalf("%s", where("the button is not on screen"))
			}
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			tt.ClickAt(cx, cy)
			tt.Frame()
			tt.Move(cx, cy)
			tt.Frame()
			tt.Key(0, ui.KeySpace)
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			tt.Key(0, ui.KeyTab)
			tt.Frame()
			for _, info := range tt.AccessAll() {
				if info.Bounds == r {
					report = info
				}
			}
			return clicks, report, found
		}

		clicks, report, found := press(true)
		if clicks != 0 {
			t.Fatalf("%s", where(fmt.Sprintf("a pointer click and Space/Enter on the disabled button fired it %d times", clicks)))
		}
		if !report.Disabled || report.Focusable {
			t.Fatalf("%s", where(fmt.Sprintf("the tester reports disabled=%v focusable=%v, want disabled and out of the focus order", report.Disabled, report.Focusable)))
		}
		if found && report.Focused {
			t.Fatalf("%s", where("Tab put the focus on the disabled button"))
		}
		// The same press on the enabled button fires, or this proved nothing.
		if on, _, _ := press(false); on == 0 {
			t.Fatalf("%s", where("the enabled button took no click: the press never reached it"))
		}
	})
}
