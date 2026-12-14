package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/app"
	"github.com/lianxin255/jumpboard/internal/store"
)

// tester builds a Tester on the real view and app.
func tester(t *testing.T, a *app.App, w, h int) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(app.NewView(a), w, h)
	tt.SetDark(true)
	return tt
}

// openSettings walks into the settings page and, when group is not empty,
// clicks the nav row that shows it — the master-detail page's own door.
// An empty group opens the page on its first group, the AI one.
func openSettings(t *testing.T, tt *ui.Tester, group string) {
	t.Helper()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if group == "" {
		return
	}
	if err := tt.Click("设置分组 " + group); err != nil {
		t.Fatalf("the settings nav row for %s is missing: %v", group, err)
	}
	tt.Frame()
}

// TestMappingLifecycle walks the path a user takes: create, see it in the
// table, edit it, turn it off, delete it.
func TestMappingLifecycle(t *testing.T) {
	a := testApp(t)
	tt := tester(t, a, 1200, 760)

	if !tt.HasText("还没有转发规则") {
		t.Fatalf("an empty app should say so: %v", tt.Texts())
	}

	// Create.
	openMappingForm(t, tt, "新建映射")
	if !tt.HasText("上游主机") {
		t.Fatalf("the form did not open: %v", tt.Texts())
	}
	fillField(t, tt, "名称", "MySQL 内网")
	fillField(t, tt, "监听端口", "9000")
	fillField(t, tt, "上游主机", "192.168.1.10")
	fillField(t, tt, "上游端口", "3306")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the mapping in the table", func() bool { return tt.HasText("MySQL 内网") })

	// It is in the database, disabled from running until applied.
	list, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if list[0].Name != "MySQL 内网" || list[0].ListenPort != 9000 || list[0].UpstreamHost != "192.168.1.10" {
		t.Fatalf("stored wrongly: %+v", list[0])
	}
	if !tt.HasText("未应用") {
		t.Errorf("a saved change should mark the configuration dirty: %v", tt.Texts())
	}

	// Edit.
	openMappingForm(t, tt, "编辑")
	fillField(t, tt, "名称", "MySQL 改了名字")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the new name", func() bool { return tt.HasText("MySQL 改了名字") })

	// Delete, through the confirmation.
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("删除映射") {
		t.Fatalf("the confirmation did not open: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if list, _ := a.Store.ListMappings(a.ActiveWorkspace()); len(list) != 1 {
		t.Fatal("canceling the confirmation should keep the mapping")
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("the confirmation did not open: %v", tt.Texts())
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the mapping gone", func() bool {
		list, _ := a.Store.ListMappings(a.ActiveWorkspace())
		return len(list) == 0
	})
}

// b0bbae6：背景页也有应用按钮，按弹窗打开前后的增量核对表单动作。
func openMappingForm(t *testing.T, tt *ui.Tester, entry string) {
	t.Helper()
	countActions := func() (save, apply int) {
		for _, label := range tt.Texts() {
			switch label {
			case "保存":
				save++
			case "应用配置":
				apply++
			}
		}
		return
	}
	saveBefore, applyBefore := countActions()
	if err := tt.Click(entry); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	save, apply := countActions()
	if save != saveBefore+1 || apply != applyBefore+1 {
		t.Errorf("%s表单应各新增一个保存和应用配置按钮，实际增量 %d、%d", entry, save-saveBefore, apply-applyBefore)
	}
	if !tt.HasText("「保存」只入库；「应用配置」保存并生效") {
		t.Error("表单说明缺少保存和应用配置的区别")
	}
}

// fillField replaces the content of the field labelled label.
//
// A click puts the caret where the pointer landed, so typing after it
// appends; the field is selected first, as a user does with Cmd+A.
func fillField(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("clicking %q: %v", label, err)
	}
	tt.Command("selectAll")
	tt.Type(text)
	tt.Frame()
}

// reveal scrolls the form until the element labelled label is visible.
//
// A long form (HTTPS with every field) is taller than its scroll box, so a
// field near the bottom is clipped to no height. Clicking a clipped field
// lands on the dialog's backdrop and closes it — which is right for a real
// user, who cannot click what they cannot see, and wrong for a test that
// has not scrolled. So the test scrolls, as the user would.
func reveal(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		if r, ok := tt.Find(label); ok && r.H > 0 {
			return
		}
		// The toolkit's scroll event carries the wheel's own direction:
		// a positive delta moves the content up, which reveals what sits
		// below the fold.
		tt.Scroll(600, 400, 0, 120)
		tt.Frame()
	}
	t.Fatalf("%q never became visible", label)
}

// fillFieldScrolled fills a field that may sit below the fold, scrolling
// the form until the field is visible first.
func fillFieldScrolled(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	reveal(t, tt, label)
	fillField(t, tt, label, text)
}

// clickScrolled clicks an element that may sit below the fold of a page's
// own scroll — present in the tree with height, but past the window's
// bottom edge, where reveal's clipped-height test cannot tell it from a
// visible one. The click is tried first: an element already in view costs
// nothing, and one that is not earns a scroll, as a user would give it.
func clickScrolled(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	var err error
	for i := 0; i < 12; i++ {
		if err = tt.Click(label); err == nil {
			return
		}
		tt.Scroll(600, 400, 0, 120)
		tt.Frame()
	}
	t.Fatalf("clicking %q: %v", label, err)
}

// waitTimeout bounds waitFor. It is generous on purpose.
//
// The app changes its state in goroutines, so a test asks for frames until
// the change lands rather than assuming one is enough. What that costs is
// wildly platform-dependent: starting a shell on macOS takes a few
// milliseconds, and on Windows a ConPTY spawn can take seconds — long enough
// that a tight bound fails on the platform without anything being wrong.
// A generous timeout still catches a real hang, because a hang never
// resolves; it only stops a slow machine from being mistaken for one.
const waitTimeout = 60 * time.Second

// waitFor runs the frames until cond holds.
func waitFor(t *testing.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	t.Fatalf("timed out waiting for %s", what)
}

// waitIdle waits until the background action a click started has run to its
// end. The engine reporting "running" only says the apply started it: the
// apply goes on to write its snapshot, and a scene's table shows its rules
// before the switch has started their listeners.
func waitIdle(t *testing.T, tt *ui.Tester, a *app.App, what string) {
	t.Helper()
	waitFor(t, tt, what, func() bool {
		_, _, _, _, _, _, busy, _ := a.Snapshot()
		return !busy
	})
}

// TestValidationBlocksBadInput checks that the form refuses what the
// generator could not use.
func TestValidationBlocksBadInput(t *testing.T) {
	a := testApp(t)
	tt := tester(t, a, 1200, 760)

	if err := tt.Click("新建映射"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	fillField(t, tt, "名称", "坏的")
	fillField(t, tt, "监听端口", "99999")
	fillField(t, tt, "上游主机", "10.0.0.1")
	fillField(t, tt, "上游端口", "80")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("端口应为 1-65535") {
		t.Errorf("the port error should show: %v", tt.Texts())
	}
	if list, _ := a.Store.ListMappings(a.ActiveWorkspace()); len(list) != 0 {
		t.Errorf("an invalid mapping was saved: %+v", list)
	}
}

// TestThemeSwitch checks that the three appearances are all selectable and
// remembered.
func TestThemeSwitch(t *testing.T) {
	a := testApp(t)
	tt := tester(t, a, 1200, 760)

	openSettings(t, tt, "通用与外观")
	for _, want := range []struct {
		label string
		theme app.ThemeChoice
	}{
		{"亮色", app.ThemeLight},
		{"暗色", app.ThemeDark},
		{"跟随系统", app.ThemeSystem},
	} {
		if err := tt.Click(want.label); err != nil {
			t.Fatalf("clicking %q: %v", want.label, err)
		}
		tt.Frame()
		if got := a.Theme(); got != want.theme {
			t.Errorf("theme after %q = %q, want %q", want.label, got, want.theme)
		}
	}
	if got := a.Store.Setting("theme", ""); got != string(app.ThemeSystem) {
		t.Errorf("the theme was not stored: %q", got)
	}
}

// TestWhitelistRefusesEmpty checks the fail-closed rule: a whitelist with
// no addresses must not produce a configuration.
func TestWhitelistRefusesEmpty(t *testing.T) {
	a := testApp(t)
	tt := tester(t, a, 1200, 760)

	openSettings(t, tt, "访问控制")
	clickScrolled(t, tt, "启用白名单")
	tt.Frame()
	// The switch calls back into the app as it flips; the change lands
	// before the next frame.
	waitFor(t, tt, "the whitelist on", a.WhitelistOn)
	if !tt.HasText("应用配置会被拒绝") {
		t.Errorf("the warning should show: %v", tt.Texts())
	}

	if err := a.Apply(); err == nil {
		t.Fatal("applying with an empty whitelist should fail")
	}

	// Adding an address makes it work.
	fillFieldScrolled(t, tt, "白名单地址", "192.168.1.0/24")
	clickScrolled(t, tt, "添加")
	waitFor(t, tt, "the address in the list", func() bool { return tt.HasText("192.168.1.0/24") })
}

// TestWhitelistSetIsIdempotent checks that asking for the state the app
// already has writes nothing to the operation log. An access-control
// switch that logs "已开启" every time a frame touches it is worse than
// one that does not flip at all.
func TestWhitelistSetIsIdempotent(t *testing.T) {
	a := testApp(t)
	before, _ := a.Store.CountLogs()

	a.SetWhitelistOn(false) // it already is off
	a.SetWhitelistOn(false)
	if a.WhitelistOn() {
		t.Error("it should still be off")
	}

	a.SetWhitelistOn(true)
	if !a.WhitelistOn() {
		t.Fatal("the real change should land")
	}
	a.SetWhitelistOn(true) // now a no-op

	logs, err := a.Store.ListLogs(100)
	if err != nil {
		t.Fatal(err)
	}
	flips := 0
	for _, e := range logs {
		if strings.Contains(e.Message, "白名单已") {
			flips++
		}
	}
	// Exactly one log line: the single off→on change. The duplicate calls
	// and the startup state write nothing.
	if flips != 1 {
		t.Errorf("one real flip should log one line, got %d (before=%d)", flips, before)
	}
	if a.Store.Setting(store.SettingWhitelistOn, "") != "1" {
		t.Error("the store should hold the turned-on state")
	}
}
