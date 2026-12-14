package app

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// footerLabels are the dialog's own buttons, below the scrolling form.
var footerLabels = []string{"取消", "保存"}

// lastRowLabels are the quick-insert chips under 额外指令, the lowest line
// the form draws.
var lastRowLabels = []string{"超时 1 小时", "WebSocket", "不缓冲"}

// formValuesGen draws what the form's controls can hold: any protocol, any
// proxy mode, the switches either way, and text short enough to stay on its
// line.
func formValuesGen() *rapid.Generator[FormValues] {
	text := func(t *rapid.T, label string) string { return rapid.StringN(0, 12, 48).Draw(t, label) }
	return rapid.Custom(func(t *rapid.T) FormValues {
		return FormValues{
			Name:                text(t, "Name"),
			Group:               text(t, "Group"),
			Protocol:            rapid.SampledFrom(ProtocolChoices).Draw(t, "Protocol"),
			ListenPort:          text(t, "ListenPort"),
			ServerNames:         text(t, "ServerNames"),
			ListenPath:          text(t, "ListenPath"),
			UpstreamHost:        text(t, "UpstreamHost"),
			UpstreamPort:        text(t, "UpstreamPort"),
			TLSCertPath:         text(t, "TLSCertPath"),
			TLSKeyPath:          text(t, "TLSKeyPath"),
			RedirectHTTP:        rapid.Bool().Draw(t, "RedirectHTTP"),
			ExtraDirectives:     rapid.StringN(0, 60, 240).Draw(t, "ExtraDirectives"),
			ProxyMode:           rapid.SampledFrom(append([]string{""}, ProxyModes...)).Draw(t, "ProxyMode"),
			ProxyHeaders:        text(t, "ProxyHeaders"),
			ProxyPassURL:        text(t, "ProxyPassURL"),
			HealthCheckEnabled:  rapid.Bool().Draw(t, "HealthCheckEnabled"),
			HealthCheckPath:     text(t, "HealthCheckPath"),
			HealthCheckCode:     text(t, "HealthCheckCode"),
			HealthCheckInterval: text(t, "HealthCheckInterval"),
		}
	})
}

// formRows lists, in drawing order, the labels of every line of input the
// form draws for f; a line shared by two fields lists both.
func formRows(f FormValues) [][]string {
	web := isWeb(f.Protocol)
	rows := [][]string{{"名称", "分组"}, {"协议"}}
	listen := []string{"监听端口"}
	upstream := []string{"上游地址"}
	if web {
		listen = append(listen, "server_name")
		upstream = append(upstream, "location 路径")
	}
	rows = append(rows, listen, upstream)
	if web {
		rows = append(rows, []string{"代理模式"})
		if f.ProxyMode == ProxyModes[2] {
			rows = append(rows, []string{"自定义代理头"})
		}
		rows = append(rows, []string{"自定义 proxy_pass"})
	}
	if f.Protocol == ProtocolChoices[3] {
		rows = append(rows, []string{"证书文件", "私钥文件"}, []string{"HTTP 跳转 HTTPS"})
	}
	rows = append(rows, []string{"启用检查"})
	if f.HealthCheckEnabled {
		health := []string{"间隔（秒）"}
		if web {
			health = append(health, "检查路径", "期望状态码")
		}
		rows = append(rows, health)
	}
	return rows
}

// formFieldLabels flattens formRows; the last is the form's lowest field.
func formFieldLabels(f FormValues) []string {
	var labels []string
	for _, row := range formRows(f) {
		labels = append(labels, row...)
	}
	return labels
}

// formApp is an App on a throwaway data directory, without the keychain.
func formApp(t *testing.T) *App {
	t.Helper()
	return newTestApp(t)
}

// formTester opens the new-mapping dialog on f in a width×height window.
func formTester(a *App, f FormValues, width, height int) *ui.Tester {
	a.OpenForm(nil)
	a.SetForm(f)
	return ui.NewTester(NewView(a), width, height)
}

// TestFormFrameReadsTheBusyFlagWithoutCopyingTheState pins a form frame's
// cost. The dialog disables its buttons while a save is running, and it
// used to take that flag out of a copy of every rule, log entry and
// snapshot: a long apply history was copied on every keystroke.
func TestFormFrameReadsTheBusyFlagWithoutCopyingTheState(t *testing.T) {
	a := newTestApp(t)
	if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), frameCacheRules(4000)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if err := a.Store.AddSnapshot(strings.Repeat("server {\n}\n", 2000), "apply"); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	tt := formTester(a, NewForm(), 1280, 900)
	tt.Frame()
	if got := bytesPerFrame(5, tt.Frame); got > 128<<10 {
		t.Fatalf("a form frame allocated %.0f bytes; it needs the busy flag, not a copy of the rule book and the history", got)
	}
}

// showsWhole reports whether tt shows all of the text label: Find gives what
// is on screen of it, its text node the room it was laid out in.
func showsWhole(tt *ui.Tester, label string) bool {
	r, ok := tt.Find(label)
	if !ok {
		return false
	}
	text, ok := tt.AccessByRole(ui.RoleText, label)
	return ok && r.H >= text.Bounds.H-0.5 && r.W >= text.Bounds.W-0.5
}

// dialogPanel is the form dialog's box on screen.
func dialogPanel(tt *ui.Tester) (ui.Rect, error) {
	panel, ok := tt.AccessByRole(ui.RoleDialog, "")
	if !ok {
		return ui.Rect{}, fmt.Errorf("no dialog is on screen")
	}
	return panel.Bounds, nil
}

// shown is what is on screen of the text or control named label, and the
// box its access node was laid out in. The first is cut off when the form
// is clipped; the second is not, and it moves when the form scrolls.
func shown(tt *ui.Tester, role ui.Role, label string) (ui.Rect, ui.Rect, error) {
	visible, ok := tt.Find(label)
	if !ok {
		return ui.Rect{}, ui.Rect{}, fmt.Errorf("nothing named %q is on screen", label)
	}
	node, ok := tt.AccessByRole(role, label)
	if !ok {
		return ui.Rect{}, ui.Rect{}, fmt.Errorf("no %v named %q is on screen", role, label)
	}
	return visible, node.Bounds, nil
}

// lastRow is where the form's lowest line is laid out.
func lastRow(tt *ui.Tester) ([]ui.Rect, error) {
	var boxes []ui.Rect
	for _, chip := range lastRowLabels {
		_, box, err := shown(tt, ui.RoleButton, chip)
		if err != nil {
			return nil, err
		}
		boxes = append(boxes, box)
	}
	return boxes, nil
}

// lastRowWhole reports whether the chips are on screen whole: each lies
// within what the form's scroll area shows. Find gives a chip's text, cut off
// where the form is clipped, and no access node gives that text its room, so
// the row is judged by its buttons, which keep their laid-out box.
func lastRowWhole(tt *ui.Tester) bool {
	view, ok := tt.AccessByRole(ui.RoleScroll, "")
	if !ok {
		return false
	}
	bottom := view.Bounds.Y + view.Bounds.H
	for _, chip := range lastRowLabels {
		_, box, err := shown(tt, ui.RoleButton, chip)
		if err != nil || box.Y < view.Bounds.Y-0.5 || box.Y+box.H > bottom+0.5 {
			return false
		}
	}
	return true
}

// sameBoxes reports whether two readings of a row of boxes match to within
// half a pixel: a layout carries float noise in its last digit, a scrolled
// row does not.
func sameBoxes(a, b []ui.Rect) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(float64(a[i].X-b[i].X)) > 0.5 || math.Abs(float64(a[i].Y-b[i].Y)) > 0.5 ||
			math.Abs(float64(a[i].W-b[i].W)) > 0.5 || math.Abs(float64(a[i].H-b[i].H)) > 0.5 {
			return false
		}
	}
	return true
}

// wheel rolls the wheel down over the form with the pointer at x, y — a
// scroll goes to the view under the pointer, so the pointer is there
// first — and lets the roll play out.
func wheel(tt *ui.Tester, x, y float32) {
	tt.Wheel(x, y, 0, 600)
	tt.Frame()
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
}

// needsNoScroll reports why the form in tt cannot be read whole without
// scrolling on a height px tall window, or nil: the dialog has nothing left
// to settle once it has opened, every field and the last row are on screen
// from then on, and the wheel over the form moves nothing, on screen or
// under it. The dialog is left open for the caller to check its footer.
func needsNoScroll(tt *ui.Tester, f FormValues, height int) error {
	panel, err := dialogPanel(tt)
	if err != nil {
		return err
	}
	if panel.Y < 0 || panel.Y+panel.H > float32(height)+0.5 {
		return fmt.Errorf("the dialog spans %v of a %d px tall window", panel, height)
	}
	if tt.FramePending() {
		return fmt.Errorf("the dialog is still settling a frame after it opened: its first frame is not its final one")
	}
	for _, label := range formFieldLabels(f) {
		if !showsWhole(tt, label) {
			r, _ := tt.Find(label)
			text, _ := tt.AccessByRole(ui.RoleText, label)
			return fmt.Errorf("%q needs scrolling: shows %v of %v", label, r, text.Bounds)
		}
	}
	for _, chip := range lastRowLabels {
		visible, box, err := shown(tt, ui.RoleButton, chip)
		if err != nil {
			return fmt.Errorf("the form's last row: %w", err)
		}
		if visible.H < 1 {
			return fmt.Errorf("%q, the form's last row, is below the fold: laid out at %v, nothing on screen", chip, box)
		}
	}
	row, err := lastRow(tt)
	if err != nil {
		return fmt.Errorf("the form's last row: %w", err)
	}

	// Idle frames move nothing: the dialog opened at its final height.
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	if now, err := lastRow(tt); err != nil || !sameBoxes(row, now) {
		return fmt.Errorf("the dialog keeps changing once it is open: the last row was at %v, now %v (%v)", row, now, err)
	}

	// The wheel over the form moves nothing.
	head, ok := tt.Find("健康检查")
	if !ok {
		return fmt.Errorf("no 健康检查 heading is on screen")
	}
	x, y := head.X+head.W/2, head.Y+head.H/2
	tt.Move(x, y)
	tt.Frame()
	// Where the nodes are is the evidence, not the pixels: a form that
	// fits still has a scroll range of a hundred-thousandth of a pixel, and
	// the wheel's settling on it shifts the odd anti-aliased edge a step of grey.
	before := tt.AccessAll()
	wheel(tt, x, y)
	if now, err := lastRow(tt); err != nil || !sameBoxes(row, now) {
		return fmt.Errorf("the wheel over the form moved the last row: %v, then %v (%v)", row, now, err)
	}
	if moved, first := movedNodes(before, tt.AccessAll()); moved > 0 {
		return fmt.Errorf("the wheel over the form at %.0f, %.0f moved %d nodes on a %d px tall window: %s", x, y, moved, height, first)
	}
	return nil
}

// movedNodes counts the nodes whose box left its place between two readings
// of the tree by more than half a pixel, and says which went first.
func movedNodes(before, after []ui.AccessInfo) (int, string) {
	if len(before) != len(after) {
		return len(before) + len(after), fmt.Sprintf("the tree had %d nodes, then %d", len(before), len(after))
	}
	moved, first := 0, ""
	for i := range before {
		a, b := before[i].Bounds, after[i].Bounds
		if math.Abs(float64(a.X-b.X)) > 0.5 || math.Abs(float64(a.Y-b.Y)) > 0.5 ||
			math.Abs(float64(a.W-b.W)) > 0.5 || math.Abs(float64(a.H-b.H)) > 0.5 {
			if moved == 0 {
				first = fmt.Sprintf("%q from %v to %v", before[i].Name, a, b)
			}
			moved++
		}
	}
	return moved, first
}

// reachesLastRow wheels the form in tt down until its last row is on screen
// whole, and reports why it could not, or nil once it is, in reach of a click.
func reachesLastRow(tt *ui.Tester) error {
	panel, err := dialogPanel(tt)
	if err != nil {
		return err
	}
	// The dialog's middle is over the form's scroll area on every window
	// the app allows, wherever the form has scrolled to.
	x, y := panel.X+panel.W/2, panel.Y+panel.H/2
	tt.Move(x, y)
	tt.Frame()
	for i := 0; !lastRowWhole(tt); i++ {
		if i == 40 {
			return fmt.Errorf("%q never came into view whole", lastRowLabels[0])
		}
		before, err := lastRow(tt)
		if err != nil {
			return err
		}
		wheel(tt, x, y)
		if after, err := lastRow(tt); err == nil && sameBoxes(before, after) {
			return fmt.Errorf("the wheel no longer moves the form and %q is still cut off at %v", lastRowLabels[0], after[0])
		}
	}
	if err := tt.Click(lastRowLabels[0]); err != nil {
		return fmt.Errorf("%q is on screen but out of reach: %w", lastRowLabels[0], err)
	}
	return nil
}

// footerReachable reports why the dialog's own buttons are out of reach on a
// width×height window, or nil: the dialog stays inside the window, the
// buttons lie inside the dialog, and 取消 takes a click — which closes the
// dialog, so it is the last thing a test asks of it.
func footerReachable(tt *ui.Tester, height int) error {
	panel, ok := tt.AccessByRole(ui.RoleDialog, "")
	if !ok {
		return fmt.Errorf("no dialog is on screen")
	}
	if panel.Bounds.Y < 0 || panel.Bounds.Y+panel.Bounds.H > float32(height)+0.5 {
		return fmt.Errorf("the dialog spans %v of a %d px tall window", panel.Bounds, height)
	}
	for _, label := range footerLabels {
		button, ok := tt.Access(label)
		if !ok {
			return fmt.Errorf("no %q button is on screen", label)
		}
		if button.Bounds.Y+button.Bounds.H > panel.Bounds.Y+panel.Bounds.H+0.5 {
			return fmt.Errorf("%q lies at %v, below the dialog %v", label, button.Bounds, panel.Bounds)
		}
	}
	if err := tt.Click("取消"); err != nil {
		return fmt.Errorf("取消 is out of reach: %w", err)
	}
	return nil
}

// TestFormDialogOnReportedWindow is the report itself: five forms on a
// 1200×1362 window, each with its last row below the fold although the
// window had room, because the scroll area's height was estimated from the
// form's field count. Each now opens whole and takes no scrolling — but
// HTTPS with the custom proxy mode: at 1361 px it is taller than the window
// less the margins the dialog keeps, so the dialog is capped there and the
// last row scrolls into reach instead.
func TestFormDialogOnReportedWindow(t *testing.T) {
	const width, height = 1200, 1362
	custom := ProxyModes[2]
	cases := []struct {
		name    string
		form    FormValues
		scrolls bool
	}{
		{"TCP", FormValues{Protocol: ProtocolChoices[0]}, false},
		{"HTTP 自定义", FormValues{Protocol: ProtocolChoices[2], ProxyMode: custom}, false},
		{"HTTP 默认", FormValues{Protocol: ProtocolChoices[2]}, false},
		{"HTTPS 自定义", FormValues{Protocol: ProtocolChoices[3], ProxyMode: custom}, true},
		{"HTTPS 默认", FormValues{Protocol: ProtocolChoices[3]}, false},
	}
	a := formApp(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt := formTester(a, tc.form, width, height)
			if !tc.scrolls {
				if err := needsNoScroll(tt, tc.form, height); err != nil {
					t.Fatal(err)
				}
			} else if err := reachesLastRow(tt); err != nil {
				t.Fatal(err)
			}
			if err := footerReachable(tt, height); err != nil {
				t.Fatalf("on a %d×%d window: %v", width, height, err)
			}
		})
	}
}

// TestPropFormDialogNeedsNoScrollOnTallWindow: on a window taller than any
// form, the dialog opens at its final height with every field and its last
// row on screen, and the wheel over the form moves nothing.
func TestPropFormDialogNeedsNoScrollOnTallWindow(t *testing.T) {
	a := formApp(t)
	rapid.Check(t, func(t *rapid.T) {
		f := formValuesGen().Draw(t, "form")
		width := rapid.IntRange(960, 1600).Draw(t, "width")
		height := rapid.IntRange(1800, 2400).Draw(t, "height")
		tt := formTester(a, f, width, height)

		if err := needsNoScroll(tt, f, height); err != nil {
			t.Fatalf("on a %d×%d window (%s, mode %q, health %v): %v", width, height, f.Protocol, f.ProxyMode, f.HealthCheckEnabled, err)
		}
		if err := footerReachable(tt, height); err != nil {
			t.Fatalf("on a %d×%d window: %v", width, height, err)
		}
	})
}

// TestPropFormDialogHeightFollowsFormAndWindow: the dialog's height is the
// form's. A taller window never shrinks it; a form that gains fields grows
// the dialog that is already open, unless the window caps it; and on every
// window the app allows the dialog stays inside the window — the defect
// 555239e fixed, where a form height fixed taller than the window pushed the
// footer off screen.
func TestPropFormDialogHeightFollowsFormAndWindow(t *testing.T) {
	a := formApp(t)
	rapid.Check(t, func(t *rapid.T) {
		f := formValuesGen().Draw(t, "form")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1500).Draw(t, "height")
		tt := formTester(a, f, width, height)
		panel, err := dialogPanel(tt)
		if err != nil {
			t.Fatal(err)
		}
		if panel.H <= 0 || panel.Y < 0 || panel.Y+panel.H > float32(height)+0.5 {
			t.Fatalf("the dialog spans %v of a %d×%d window (%s, mode %q, health %v)", panel, width, height, f.Protocol, f.ProxyMode, f.HealthCheckEnabled)
		}

		taller := height + rapid.IntRange(0, 900).Draw(t, "extraHeight")
		big, err := dialogPanel(formTester(a, f, width, taller))
		if err != nil {
			t.Fatal(err)
		}
		if big.H < panel.H-0.5 {
			t.Fatalf("a taller window shrinks the dialog: %v on %d px, %v on %d px", panel, height, big, taller)
		}

		more := f
		more.Protocol = ProtocolChoices[3]
		more.ProxyMode = ProxyModes[2]
		more.HealthCheckEnabled = true
		a.SetForm(more)
		tt.Frame()
		grown, err := dialogPanel(tt)
		if err != nil {
			t.Fatal(err)
		}
		if grown.H < panel.H-0.5 {
			t.Fatalf("gaining the TLS fields, the custom proxy mode and the health check shrank the open dialog: %v, then %v", panel, grown)
		}
	})
}

// TestPropFormDialogLeavesNoBlankSpaceOnTallWindow: on a window with room
// to spare, nothing lies under the form but the divider and the dialog's
// own padding — a scroll area given a height of its own would float a
// short form over a blank band. The height used to be estimated too low,
// never too high, so this one guards the fix rather than reproducing the
// bug.
func TestPropFormDialogLeavesNoBlankSpaceOnTallWindow(t *testing.T) {
	a := formApp(t)
	rapid.Check(t, func(t *rapid.T) {
		f := formValuesGen().Draw(t, "form")
		width := rapid.IntRange(960, 1600).Draw(t, "width")
		height := rapid.IntRange(1800, 2400).Draw(t, "height")
		tt := formTester(a, f, width, height)
		if err := needsNoScroll(tt, f, height); err != nil {
			t.Fatalf("on a %d×%d window: %v", width, height, err)
		}

		panel, _ := dialogPanel(tt)
		cancel, ok := tt.Access("取消")
		if !ok {
			t.Fatalf("no %q button is on screen", "取消")
		}
		padding := panel.Y + panel.H - (cancel.Bounds.Y + cancel.Bounds.H)
		row, err := lastRow(tt)
		if err != nil {
			t.Fatal(err)
		}
		if gap := cancel.Bounds.Y - (row[0].Y + row[0].H); gap > 2*padding+0.5 {
			t.Fatalf("%.0f px lie between the form's last row and the footer on a %d×%d window (%s, mode %q, health %v): no more than the divider and twice the dialog's %.0f px of padding belong there",
				gap, width, height, f.Protocol, f.ProxyMode, f.HealthCheckEnabled, padding)
		}
	})
}

// TestPropFormDialogReachesBottomOnShortWindow: on any window the app allows,
// the lowest field can be scrolled into reach, and the dialog's own buttons
// are in reach too — the defect 555239e fixed, where a form height fixed
// taller than the window pushed the footer off screen.
func TestPropFormDialogReachesBottomOnShortWindow(t *testing.T) {
	a := formApp(t)
	rapid.Check(t, func(t *rapid.T) {
		f := formValuesGen().Draw(t, "form")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		fields := formFieldLabels(f)
		bottom := fields[len(fields)-1]
		tt := formTester(a, f, width, height)

		scroll := func() {
			tt.Scroll(float32(width)/2, float32(height)/2, 0, 120)
			tt.Frame()
		}
		for i := 0; !showsWhole(tt, bottom); i++ {
			if i == 60 {
				r, _ := tt.Find(bottom)
				text, _ := tt.AccessByRole(ui.RoleText, bottom)
				t.Fatalf("%q never came into view on a %d×%d window (%s, mode %q, health %v): shows %v of %v",
					bottom, width, height, f.Protocol, f.ProxyMode, f.HealthCheckEnabled, r, text.Bounds)
			}
			scroll()
		}
		scroll() // the control under the label clears the fold too
		if err := tt.Click(bottom); err != nil {
			t.Fatalf("%q is on screen but out of reach on a %d×%d window: %v", bottom, width, height, err)
		}
		if err := footerReachable(tt, height); err != nil {
			t.Fatalf("on a %d×%d window: %v", width, height, err)
		}
	})
}

// TestPropFormDialogReachesLastRowOnShortWindow: on any window the app
// allows, the wheel takes the form's last row — the quick-insert chips, the
// line the report lost — into view whole, where it takes a click.
func TestPropFormDialogReachesLastRowOnShortWindow(t *testing.T) {
	a := formApp(t)
	rapid.Check(t, func(t *rapid.T) {
		f := formValuesGen().Draw(t, "form")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		tt := formTester(a, f, width, height)
		if err := reachesLastRow(tt); err != nil {
			t.Fatalf("on a %d×%d window (%s, mode %q, health %v): %v", width, height, f.Protocol, f.ProxyMode, f.HealthCheckEnabled, err)
		}
		if err := footerReachable(tt, height); err != nil {
			t.Fatalf("on a %d×%d window: %v", width, height, err)
		}
	})
}

// 取消模板后转入编辑，首帧的所有输入都应属于所选规则。
func TestPropEditAfterTemplateCancelUsesSelectedRule(t *testing.T) {
	a := formApp(t)
	rapid.Check(t, func(t *rapid.T) {
		f := propForm(t)
		selected, errs, ok := f.Validate()
		if !ok {
			t.Fatalf("invalid generated rule: %v", errs)
		}
		selected.ID = "selected"
		tpl := model.Template{Mapping: model.TemplateMapping{
			Protocol: model.HTTP, UpstreamHost: "template.invalid",
			UpstreamPort: rapid.IntRange(1, 65535).Draw(t, "templatePort"),
		}}
		a.OpenFormFromTemplate(tpl)
		view := ui.NewTester(NewView(a), 1200, 1362)
		view.Frame()
		if err := view.Click("取消"); err != nil || a.FormOpen() {
			t.Fatalf("cancel did not close the template: %v", err)
		}
		a.OpenForm(&selected)
		view.Frame()
		open, edit, got, _ := a.FormState()
		if !open || edit == nil || edit.ID != selected.ID || got != FormFromMapping(selected) {
			t.Fatalf("expected selected rule %+v, got edit=%+v form=%+v", selected, edit, got)
		}
		a.CloseForm()
	})
}
