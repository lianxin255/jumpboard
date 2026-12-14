package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// segControl describes one Segmented control the pages draw: the page it
// is on, the name assistive technology knows it by, what has to hold for
// the page to draw it, and how to build the same control on its own —
// which is how the width its labels need is measured, instead of a number
// typed into this file.
type segControl struct {
	page    Page
	name    string
	require func(v *View)
	build   func(c *ui.Context, selected *int) ui.Element
}

// segmentedControls are the three controls e310d8d cut loose from their
// fixed widths: the two on the logs page and the status filter on the
// rules page. Each build is its page's own call; a page that changes its
// control is told so by the property instead of being measured against a
// control that no longer exists.
var segmentedControls = []segControl{
	{page: PageLogs, name: "日志类型", build: func(c *ui.Context, selected *int) ui.Element {
		return ui.Segmented(c, selected, "操作日志", "访问日志").Label("日志类型")
	}},
	{page: PageLogs, name: "级别", require: func(v *View) { v.logTab = 0 }, build: func(c *ui.Context, selected *int) ui.Element {
		return ui.Segmented(c, selected, "全部", "错误", "警告", "信息").Label("级别")
	}},
	{page: PageMappings, name: "筛选", build: func(c *ui.Context, selected *int) ui.Element {
		return ui.Segmented(c, selected, "全部", "已启用", "已停用").Label("筛选").Height(ControlHeight)
	}},
}

// fataler is what the measuring helpers need from a test, rapid's or
// testing's.
type fataler interface {
	Helper()
	Fatalf(format string, args ...any)
}

// segShape is a Segmented control as one frame laid it out: its box, and
// its segments in order with the box each was given.
type segShape struct {
	box      ui.Rect
	segments []string
	boxes    []ui.Rect
	widths   map[string]float32
}

// shapeOf reads the Segmented control named name out of the tester's last
// frame, with the segments it holds. They are the radios read right after
// the group — a segment squeezed out of a control that narrow is still
// the control's, and is what has to be seen.
func shapeOf(t fataler, tt *ui.Tester, name string) segShape {
	t.Helper()
	all := tt.AccessAll()
	for i, info := range all {
		if info.Role != ui.RoleRadioGroup || info.Name != name {
			continue
		}
		s := segShape{box: info.Bounds, widths: map[string]float32{}}
		for j := i + 1; j < len(all) && all[j].Role == ui.RoleRadio && all[j].Segment; j++ {
			s.segments = append(s.segments, all[j].Name)
			s.boxes = append(s.boxes, all[j].Bounds)
			s.widths[all[j].Name] = all[j].Bounds.W
		}
		if len(s.segments) == 0 {
			t.Fatalf("the segmented control %q at %v shows no segment", name, info.Bounds)
		}
		return s
	}
	t.Fatalf("no segmented control named %q is on screen; the segmented controls are %q",
		name, segmentedNames(all))
	return segShape{}
}

// segmentedNames lists the segmented controls a frame shows, for a
// failure to name what was there instead.
func segmentedNames(all []ui.AccessInfo) []string {
	var names []string
	for _, info := range all {
		if info.Role == ui.RoleRadioGroup {
			names = append(names, info.Name)
		}
	}
	return names
}

// TestPropSegmentedControlsAreAsWideAsTheirLabels: whatever the window's
// width in the range the app is sized for, the theme and the appearance,
// each of the three Segmented controls is as wide as its labels need — as
// wide as the same control is on its own under the same theme and font
// size — with every segment inside it and as wide as its label, too.
// e310d8d: the controls carried fixed widths, 筛选 190 px against labels
// that need 225, so a label ran past the control into what sat beside it.
func TestPropSegmentedControlsAreAsWideAsTheirLabels(t *testing.T) {
	a := formApp(t)
	// The rules page draws its filter only once there is a rule to filter.
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
		Name: "一条规则", Protocol: model.TCP, Enabled: true, UpstreamHost: "10.0.0.1", UpstreamPort: 3306,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}

	// need is the width the labels take: the control built on its own in a
	// window with room to spare, under the theme and appearance the page
	// will be drawn in. Measured once per control and theme, not per case.
	type look struct {
		control int
		choice  ThemeChoice
		dark    bool
	}
	need := map[look]segShape{}
	needed := func(k look) segShape {
		if s, ok := need[k]; ok {
			return s
		}
		selected := 0
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(theme(TokensFor(k.choice, k.dark)))
			ui.Row(c).Padding(20).Children(func() { segmentedControls[k.control].build(c, &selected) })
		}, 1200, 300)
		tt.SetDark(k.dark)
		tt.Frame()
		s := shapeOf(t, tt, segmentedControls[k.control].name)
		need[k] = s
		return s
	}

	checked := make([]int, len(segmentedControls))
	rapid.Check(t, func(t *rapid.T) {
		ci := rapid.IntRange(0, len(segmentedControls)-1).Draw(t, "control")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1600).Draw(t, "height")
		choice := rapid.SampledFrom([]ThemeChoice{ThemeLight, ThemeDark, ThemeSystem}).Draw(t, "theme")
		dark := rapid.Bool().Draw(t, "dark")
		logTab := rapid.IntRange(0, 1).Draw(t, "logTab")
		control := segmentedControls[ci]

		v := NewViewForTest(a)
		v.logTab = logTab
		if control.require != nil {
			control.require(v)
		}
		tt := ui.NewTester(v.Draw, width, height)
		tt.SetDark(dark)
		a.SetTheme(choice)
		a.SetPage(control.page)
		tt.Frame()

		got := shapeOf(t, tt, control.name)
		want := needed(look{ci, choice, dark})
		checked[ci]++
		if !slices.Equal(got.segments, want.segments) {
			t.Fatalf("the %q control on page %d shows segments %q; segmentedControls describes %q — the table is out of step with the page",
				control.name, control.page, got.segments, want.segments)
		}
		where := fmt.Sprintf("window %dx%d, theme %v, dark=%v", width, height, choice, dark)
		if got.box.W < want.box.W-0.5 {
			t.Fatalf("%s: the %q control is %.2f wide; its labels %q need %.2f (the control measured on its own)",
				where, control.name, got.box.W, want.segments, want.box.W)
		}
		for i, label := range got.segments {
			if r := got.boxes[i]; r.X < got.box.X-0.5 || r.X+r.W > got.box.X+got.box.W+0.5 {
				t.Fatalf("%s: the %q segment of %q spans [%.2f, %.2f], outside its control's [%.2f, %.2f] — it runs into what sits beside the control",
					where, label, control.name, r.X, r.X+r.W, got.box.X, got.box.X+got.box.W)
			}
		}
		for _, label := range want.segments {
			if got.widths[label] < want.widths[label]-0.5 {
				t.Fatalf("%s: the %q segment of %q is %.2f wide; its label needs %.2f",
					where, label, control.name, got.widths[label], want.widths[label])
			}
		}
	})
	var lines []string
	for i, n := range checked {
		if n == 0 {
			t.Fatalf("vacuous: the %q control was never checked", segmentedControls[i].name)
		}
		lines = append(lines, fmt.Sprintf("%s %d", segmentedControls[i].name, n))
	}
	t.Logf("cases per control: %s", strings.Join(lines, ", "))
}
