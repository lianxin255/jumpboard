package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"
)

// c9146a2：持续重绘时，旧提示仍会过期；再次发生的同文事件仍能显示。
func TestPropRedrawDoesNotRenewToast(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		redraws := rapid.IntRange(2, 12).Draw(t, "redraws")
		a := a3App(t)
		v := NewViewForTest(a)
		tt := ui.NewTester(func(c *ui.Context) { v.toast(c, Tokens{}) }, 800, 600)
		const msg = "保存失败"
		check := func(visible bool) {
			tt.Frame()
			if _, found := nodeNamed(tt, ui.RoleStatus, msg); found != visible {
				t.Fatalf("经过 %d 次重绘，提示可见=%t，期望 %t", redraws, found, visible)
			}
		}
		a.Fail("%s", msg)
		check(true)
		for i := 0; i < redraws; i++ {
			tt.Advance(5 * time.Second / time.Duration(redraws))
			tt.Frame()
		}
		check(false)
		a.Fail("%s", msg)
		check(true)
	})
}
