package ui

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
)

// 守的是：保存还在跑的时候，表单底栏的「保存」「应用配置」是禁用态——点不动、聚焦不到，
// ⌘S 发起的那一次被忙碌保护拦下，屏上有一句说明（哪一步没执行、因为上一项还在处理），
// 保存本身没有被再调一次；保存结束后两个按钮恢复可用，点了各跑一次。
// 「保存还在跑」用受闸门控制的受保护动作造出来，不靠睡眠去猜时序。

func TestPropSaveShortcutIsRefusedOutLoud(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := a3App(t)
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		tt := formTester(a, savableForm("快捷键", sparePort(t)), width, height)
		tt.Frame()

		// 这一次保存被按在半路：表单还开着，App 是忙碌的。
		pin := pinAction(t, a, "save", func() error { return a.SaveForm() })
		tt.Frame()
		tt.Key(ui.Cmd, ui.KeyS)
		tt.Frame()

		st, ok := a.Status()
		if !ok || !strings.Contains(st.Text, "没有执行「保存」") || !strings.Contains(st.Text, "上一项") {
			t.Fatalf("%dx%d：保存进行中按 ⌘S，那一步被拦下，屏上却没有说明（Status=%+v 有=%v）", width, height, st, ok)
		}
		tt.Advance(400 * time.Millisecond) // 刚加进来的提示是透明的，等它显影
		tt.Frame()
		if _, ok := nodeNamed(tt, ui.RoleStatus, st.Text); !ok {
			t.Fatalf("%dx%d：无障碍树里没有这条提示：%q", width, height, st.Text)
		}
		if n := mappingCount(t, a); n != 0 || !a.FormOpen() {
			t.Fatalf("%dx%d：⌘S 之后库里有 %d 条映射、表单开着=%v：保存被又调了一次", width, height, n, a.FormOpen())
		}

		// 放行后被按住的那一次保存落地，而且只落地这一次。
		pin.letGo()
		a3Wait(t, tt, "保存结束", func() bool { return !appBusy(a) })
		if n := mappingCount(t, a); n != 1 || a.FormOpen() {
			t.Fatalf("%dx%d：放行后库里有 %d 条映射、表单开着=%v，应为 1 条、已关闭（%s）", width, height, n, a.FormOpen(), formDiagnosis(a))
		}
		if st, _ := a.Status(); !strings.Contains(st.Text, "已保存") {
			t.Fatalf("%dx%d：保存落地后的提示是 %q", width, height, st.Text)
		}
	})
}

func TestPropSaveButtonsAnswerOnlyWhenIdle(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := a3App(t)
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		firstPort := sparePort(t)
		tt := formTester(a, savableForm("第一条", firstPort), width, height)
		tt.Frame()
		inside := func(r ui.Rect) bool {
			return r.X >= -0.5 && r.Y >= -0.5 && r.X+r.W <= float32(width)+0.5 && r.Y+r.H <= float32(height)+0.5
		}

		// 不忙碌：两个按钮都是可用态，点了各跑一次。
		for _, label := range []string{"保存", "应用配置"} {
			if info := footerButtonState(t, tt, label, false); !inside(info.Bounds) {
				t.Fatalf("%dx%d：「%s」在窗口外：%v", width, height, label, info.Bounds)
			}
		}
		clickFooter(t, tt, "保存")
		a3Wait(t, tt, "保存结束", func() bool { return !appBusy(a) })
		if n := mappingCount(t, a); n != 1 || a.FormOpen() {
			t.Fatalf("%dx%d：点「保存」后库里有 %d 条映射、表单开着=%v，应为 1 条、已关闭（%s）", width, height, n, a.FormOpen(), formDiagnosis(a))
		}

		a.OpenForm(nil)
		a.SetForm(savableForm("第二条", sparePort(t, firstPort)))
		tt.Frame()
		before := snapshotIDs(t, a)
		clickFooter(t, tt, "应用配置")
		a3Wait(t, tt, "应用配置结束", func() bool { return !appBusy(a) })
		after := snapshotIDs(t, a)
		applied := len(after) - len(before)
		for id := range before {
			if !after[id] {
				applied++
			}
		}
		if n := mappingCount(t, a); n != 2 || a.FormOpen() || applied != 1 {
			t.Fatalf("%dx%d：点「应用配置」后库里有 %d 条映射、表单开着=%v、应用了 %d 次，应为 2 条、已关闭、1 次（%s）",
				width, height, n, a.FormOpen(), applied, formDiagnosis(a))
		}

		// 忙碌：两个按钮都是禁用态，点了什么都不发生。
		a.OpenForm(nil)
		a.SetForm(savableForm("第三条", sparePort(t)))
		tt.Frame()
		statusBefore, _ := a.Status()
		pin := pinAction(t, a, "save", func() error { return nil })
		tt.Frame()
		for _, label := range []string{"保存", "应用配置"} {
			if info := footerButtonState(t, tt, label, true); !inside(info.Bounds) {
				t.Fatalf("%dx%d：「%s」在窗口外：%v", width, height, label, info.Bounds)
			}
		}
		clickFooter(t, tt, "保存")
		clickFooter(t, tt, "应用配置")
		if n := mappingCount(t, a); n != 2 || !a.FormOpen() {
			t.Fatalf("%dx%d：忙碌时点了「保存」「应用配置」，库里有 %d 条映射、表单开着=%v", width, height, n, a.FormOpen())
		}
		if st, _ := a.Status(); st.Text != statusBefore.Text {
			t.Fatalf("%dx%d：忙碌时点禁用的按钮，提示从 %q 变成了 %q", width, height, statusBefore.Text, st.Text)
		}

		// 保存结束：两个按钮恢复可用态。
		pin.letGo()
		a3Wait(t, tt, "上一项结束", func() bool { return !appBusy(a) })
		for _, label := range []string{"保存", "应用配置"} {
			footerButtonState(t, tt, label, false)
		}
	})
}

// 守的是：保存进行中底栏画的是禁用面，但底栏的布局不因此改变——任何窗口宽度下，
// 「保存」「应用配置」的矩形与可用态一致，都还在对话框面板里。
func TestPropBusyFooterKeepsTheLayout(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := a3App(t)
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		tt := formTester(a, formValuesGen().Draw(t, "form"), width, height)
		tt.Frame()
		idle := footerBoxes(t, tt)

		pin := pinAction(t, a, "save", func() error { return nil })
		tt.Frame()
		busy := footerBoxes(t, tt)
		for _, label := range []string{"保存", "应用配置"} {
			footerButtonState(t, tt, label, true)
		}
		if !sameBoxes(idle, busy) {
			t.Fatalf("%dx%d：忙碌改了底栏布局：可用态 %v，禁用态 %v", width, height, idle, busy)
		}
		panel, err := dialogPanel(tt)
		if err != nil {
			t.Fatalf("%dx%d：%v", width, height, err)
		}
		for i, label := range []string{"保存", "应用配置"} {
			r := busy[i]
			if r.X < panel.X-0.5 || r.Y < panel.Y-0.5 || r.X+r.W > panel.X+panel.W+0.5 || r.Y+r.H > panel.Y+panel.H+0.5 {
				t.Fatalf("%dx%d：「%s」%v 不在对话框面板 %v 里", width, height, label, r, panel)
			}
		}
		pin.letGo()
		a3Wait(t, tt, "上一项结束", func() bool { return !appBusy(a) })
	})
}

// pinned 是一个被按在半路的受保护动作：放行之前 App 一直忙碌。
type pinned struct {
	release chan struct{}
	once    sync.Once
}

// pinAction 起一个受忙碌保护的动作，等它跑起来才返回；放行后它去跑 body。
func pinAction(t *rapid.T, a *appt.App, action string, body func() error) *pinned {
	t.Helper()
	started := make(chan struct{})
	p := &pinned{release: make(chan struct{})}
	// 比 a3App 晚注册，所以先于 a.Close 执行：不然关闭等不到它。
	t.Cleanup(p.letGo)
	a.RunAction(action, func() error {
		close(started)
		<-p.release
		return body()
	})
	<-started
	return p
}

func (p *pinned) letGo() { p.once.Do(func() { close(p.release) }) }

// savableForm 是一条能存下、也能应用（监听端口当下空闲）的 TCP 映射。
func savableForm(name string, port int) appt.FormValues {
	f := appt.NewForm()
	f.Name = name
	f.ListenPort = strconv.Itoa(port)
	f.UpstreamHost = "127.0.0.1"
	f.UpstreamPort = "8443"
	return f
}

// sparePort 在临时端口范围之外找一个当下空闲的 TCP 端口并让出。系统会把临时范围内的
// 端口分给出站连接：用 :0 要来的端口，让出之后、保存探测之前就可能被占，保存就因
// 「端口已被其他程序占用」落空，属性也就跟着抖。
func sparePort(t *rapid.T, excluded ...int) int {
	t.Helper()
	for i := 0; i < 64; i++ {
		port := rapid.IntRange(21000, 39999).Draw(t, "port")
		used := false
		for _, prior := range excluded {
			if port == prior {
				used = true
				break
			}
		}
		if used {
			continue
		}
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			_ = l.Close()
			return port
		}
	}
	t.Fatalf("21000–39999 里找不到空闲端口")
	return 0
}

func appBusy(a *appt.App) bool {
	_, _, _, _, _, _, busy, _ := a.Snapshot()
	return busy
}

// formDiagnosis 带上失败现场：表单错误、提示、忙碌位。
func formDiagnosis(a *appt.App) string {
	open, _, _, errs := a.FormState()
	st, _ := a.Status()
	return fmt.Sprintf("表单开着=%v 表单错误=%v 提示=%q 忙碌=%v", open, errs, st.Text, appBusy(a))
}

func mappingCount(t *rapid.T, a *appt.App) int {
	t.Helper()
	list, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatalf("读映射：%v", err)
	}
	return len(list)
}

// footerButton 在无障碍树里找表单底栏里名为 label 的按钮。页头也有一个「应用配置」，
// 按它落在对话框面板里来分。
func footerButton(tt *ui.Tester, label string) (ui.AccessInfo, bool) {
	panel, ok := tt.AccessByRole(ui.RoleDialog, "")
	if !ok {
		return ui.AccessInfo{}, false
	}
	var found ui.AccessInfo
	ok = false
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleButton || info.Name != label {
			continue
		}
		b := info.Bounds
		if b.X >= panel.Bounds.X-0.5 && b.Y >= panel.Bounds.Y-0.5 &&
			b.X+b.W <= panel.Bounds.X+panel.Bounds.W+0.5 && b.Y+b.H <= panel.Bounds.Y+panel.Bounds.H+0.5 {
			found, ok = info, true
		}
	}
	return found, ok
}

// footerButtonState 断言底栏按钮的态：禁用时禁用且聚焦不到，可用时不禁用。
func footerButtonState(t *rapid.T, tt *ui.Tester, label string, disabled bool) ui.AccessInfo {
	t.Helper()
	info, ok := footerButton(tt, label)
	if !ok {
		t.Fatalf("表单底栏里找不到「%s」", label)
	}
	if info.Disabled != disabled || (disabled && info.Focusable) {
		t.Fatalf("「%s」现在是 禁用=%v 可聚焦=%v，应为 禁用=%v", label, info.Disabled, info.Focusable, disabled)
	}
	return info
}

// footerBoxes 是底栏「保存」「应用配置」的布局矩形，顺序同此。
func footerBoxes(t *rapid.T, tt *ui.Tester) []ui.Rect {
	t.Helper()
	var boxes []ui.Rect
	for _, label := range []string{"保存", "应用配置"} {
		info, ok := footerButton(tt, label)
		if !ok {
			t.Fatalf("表单底栏里找不到「%s」", label)
		}
		boxes = append(boxes, info.Bounds)
	}
	return boxes
}

// clickFooter 点底栏按钮的中心，随后画一帧。
func clickFooter(t *rapid.T, tt *ui.Tester, label string) {
	t.Helper()
	info, ok := footerButton(tt, label)
	if !ok {
		t.Fatalf("表单底栏里找不到「%s」", label)
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
}
