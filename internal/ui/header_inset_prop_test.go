package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
)

// TestPropHeaderActionsClearTheWindowControls: whatever room the platform's
// window controls take, and whatever the window's size down to the app's
// minimum, the header's actions end before the controls on the right
// begin, and the rail's brand starts after the ones on the left and below
// their band. 48681e5: the header padded a fixed PagePadX, so on Windows
// 应用配置 sat under the close button. The head — icon, title, subtitle —
// gives up its width first: 960 px wide with 138 taken on the left and 200
// on the right used to push 应用配置 under the right-hand controls.
func TestPropHeaderActionsClearTheWindowControls(t *testing.T) {
	a := formApp(t)
	const brandInset = float32(16) // the rail's own left inset, before TitleBar.Left
	var actions, tight, trafficLights int
	rapid.Check(t, func(t *rapid.T) {
		bar := ui.TitleBar{
			Left:   float32(rapid.IntRange(0, 160).Draw(t, "left")),
			Right:  float32(rapid.IntRange(0, 200).Draw(t, "right")),
			Height: float32(rapid.IntRange(24, 48).Draw(t, "barHeight")),
		}
		width := rapid.IntRange(960, 2560).Draw(t, "width")
		height := rapid.IntRange(640, 1600).Draw(t, "height")
		page := rapid.SampledFrom([]appt.Page{appt.PageMappings, appt.PageLogs, appt.PageHistory}).Draw(t, "page")

		v := NewViewForTest(a)
		tt := ui.NewTester(v.Draw, width, height)
		tt.SetTitleBar(bar)
		a.SetPage(page)
		tt.Frame()

		limit := float32(width) - bar.Right
		for _, label := range []string{"预检", "应用配置"} {
			info, ok := tt.AccessByRole(ui.RoleButton, label)
			if !ok {
				t.Fatalf("page %v: %s is not on screen: %v", page, label, tt.Texts())
			}
			r := info.Bounds
			actions++
			if bar.Right > PagePadX {
				tight++
			}
			if r.X < bar.Left-0.5 || r.X+r.W > limit+0.5 {
				t.Fatalf("page %v, window %dx%d, TitleBar{Left:%v Right:%v Height:%v}: %s spans [%.2f, %.2f], outside [%.2f, %.2f] — a window control covers it",
					page, width, height, bar.Left, bar.Right, bar.Height, label, r.X, r.X+r.W, bar.Left, limit)
			}
		}

		brand, ok := tt.Find("JumpBoard")
		if !ok {
			t.Fatalf("the brand is not on screen: %v", tt.Texts())
		}
		if bar.Left > 0 {
			trafficLights++
		}
		if brand.X < brandInset+bar.Left-0.5 {
			t.Fatalf("window %dx%d, TitleBar{Left:%v Right:%v Height:%v}: the brand starts at x=%.2f, under the controls that end at %v",
				width, height, bar.Left, bar.Right, bar.Height, brand.X, brandInset+bar.Left)
		}
		if band := max(bar.Height, 16); brand.Y < band {
			t.Fatalf("window %dx%d, TitleBar{Left:%v Right:%v Height:%v}: the brand starts at y=%.2f, inside the controls' band [0, %v]",
				width, height, bar.Left, bar.Right, bar.Height, brand.Y, band)
		}
	})
	t.Logf("checked %d actions, %d with Right > PagePadX; %d brands with Left > 0", actions, tight, trafficLights)
	if tight == 0 || trafficLights == 0 {
		t.Fatalf("vacuous: %d actions checked, %d with Right > PagePadX, %d with Left > 0", actions, tight, trafficLights)
	}
}
