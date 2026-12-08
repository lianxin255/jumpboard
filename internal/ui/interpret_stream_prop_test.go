package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
)

// a3Words 生成 n 个三字节的小写词，用空格连成一段正文。每个词的首字母
// 从 lead 起各不相同，所以段内没有重复词；首段最多 14 个词（a 到 n），其余
// 片段从 o 起，两段不会撞词。
func a3Words(t *rapid.T, name string, n int, lead byte) string {
	t.Helper()
	words := make([]string, n)
	for i := range words {
		tail := rapid.StringMatching("[a-z][1-9]").Draw(t, fmt.Sprintf("%s%d", name, i))
		words[i] = string(lead+byte(i)) + tail
	}
	return strings.Join(words, " ")
}

// a3InWindow 报告一块区域是否真的落在窗口里并且有面积。
func a3InWindow(r ui.Rect, width, height int) bool {
	return r.W > 0 && r.H > 0 && r.X >= 0 && r.Y >= 0 && r.X+r.W <= float32(width) && r.Y+r.H <= float32(height)
}

// a3TextShowing 找包含 substr 的文字节点在屏上的区域。
func a3TextShowing(tt *ui.Tester, substr string) (ui.Rect, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleText && strings.Contains(info.Name, substr) {
			return info.Bounds, true
		}
	}
	return ui.Rect{}, false
}

// a3WordsOnScreen 返回 words 里还没有完整落在窗口内的那些；全部在屏上时返回空。
func a3WordsOnScreen(tt *ui.Tester, words []string, width, height int) []string {
	var missing []string
	for _, w := range words {
		r, ok := a3TextShowing(tt, w)
		if !ok || !a3InWindow(r, width, height) {
			missing = append(missing, w)
		}
	}
	return missing
}

// a3SpinnerOnScreen 报告解读卡的等待提示（转圈或「正在分析文件…」）是否还在屏上。
func a3SpinnerOnScreen(tt *ui.Tester) bool {
	for _, label := range []string{"解读中", "正在分析文件…"} {
		if r, ok := tt.Find(label); ok && r.W > 0 && r.H > 0 {
			return true
		}
	}
	return false
}

// a3Union 求若干区域的并集。
func a3Union(rects []ui.Rect) ui.Rect {
	if len(rects) == 0 {
		return ui.Rect{}
	}
	u := rects[0]
	for _, r := range rects[1:] {
		x2 := max(u.X+u.W, r.X+r.W)
		y2 := max(u.Y+u.H, r.Y+r.H)
		u.X, u.Y = min(u.X, r.X), min(u.Y, r.Y)
		u.W, u.H = x2-u.X, y2-u.Y
	}
	return u
}

// TestPropInterpretShowsTextAsItStreams 守 73add61：修复前首个片段一到就把
// busy 清掉，InterpretStreaming 恒为假，卡片永远走不到渐进渲染。现在：
// 首片段之前屏上是转圈，首片段到了文字就开始逐字出现且转圈消失，放行后
// 全文显示，中途断流时错误和半截正文同时留在屏上。
func TestPropInterpretShowsTextAsItStreams(t *testing.T) {
	var spins, completes, aborts int
	rapid.Check(t, func(t *rapid.T) {
		first := a3Words(t, "first", rapid.IntRange(8, 14).Draw(t, "firstWords"), 'a')
		rest := " " + a3Words(t, "rest", rapid.IntRange(3, 6).Draw(t, "restWords"), 'o')
		abort := rapid.Bool().Draw(t, "abort")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1500).Draw(t, "height")
		theme := rapid.SampledFrom([]appt.ThemeChoice{appt.ThemeLight, appt.ThemeDark}).Draw(t, "theme")
		where := func(what string) string {
			return fmt.Sprintf("%s；%dx%d，主题 %v，abort=%v", what, width, height, theme, abort)
		}

		a := a3App(t)
		g := newA3StreamGateway(first, rest)
		g.abortRest = abort
		a3ServeStream(t, a, g)
		v := NewViewForTest(a)
		v.logTab = 1 // 访问日志页签下才有解读卡
		a.SetPage(appt.PageLogs)
		tt := a3TesterFor(t, a, v, width, height, theme)
		beforeCard := a3CopyImage(tt.Image())

		// 请求放在 goroutine 里跑；finished 关闭后才能读 runErr。
		var runErr error
		finished := make(chan struct{})
		t.Cleanup(func() {
			// 先让请求收尾再关服务和 App，免得 goroutine 用到已关的对象。
			g.releaseFirst()
			g.releaseRest()
			select {
			case <-finished:
			case <-time.After(10 * time.Second):
			}
		})
		go func() {
			runErr = a.InterpretText("access", "access.log", "127.0.0.1 - GET / 200")
			close(finished)
		}()

		// 1. 首片段之前：屏上是转圈，还没有任何正文。
		a3Wait(t, tt, "解读开始", func() bool {
			busy, _, _, _, _ := a.Interpretation()
			return busy
		})
		tt.Frame()
		if !a3SpinnerOnScreen(tt) {
			t.Fatalf("首片段之前屏上没有转圈（%s）", where("应画着「解读中」/「正在分析文件…」"))
		}
		hint, _ := tt.Find("正在分析文件…")
		if !a3InWindow(hint, width, height) {
			t.Fatalf("「正在分析文件…」不在窗口内：%v（%s）", hint, where(""))
		}
		if len(a3WordsOnScreen(tt, strings.Fields(first), width, height)) != len(strings.Fields(first)) {
			t.Fatalf("首片段之前屏上已经有正文（%s）", where(""))
		}
		if changedPixels(beforeCard, tt.Image(), hint) == 0 {
			t.Fatalf("「正在分析文件…」只是节点、没有画出来（%s）", where(""))
		}
		spins++

		// 2. 首片段已到、其余被闸门扣住：转圈消失，文字开始逐字出现。
		g.releaseFirst()
		// 片段到了的状态两版代码都有（interp 非空），所以用它等，不在等待里
		// 用 InterpretStreaming——那正是修复前恒为假的量。
		a3Wait(t, tt, "首片段到达", func() bool {
			_, _, interp, _, _ := a.Interpretation()
			return interp != nil
		})
		tt.Frame()
		if a3SpinnerOnScreen(tt) {
			t.Fatalf("首片段已到屏上还有转圈（%s）", where(""))
		}
		firstWords := strings.Fields(first)
		if missing := a3WordsOnScreen(tt, firstWords[:1], width, height); len(missing) != 0 {
			t.Fatalf("首片段已到屏上没有开头 %v（%s）", missing, where(""))
		}
		if missing := a3WordsOnScreen(tt, firstWords[len(firstWords)-1:], width, height); len(missing) == 0 {
			t.Fatalf("首片段一到就整段铺满，没有渐进渲染（%s）", where("虚拟时钟没走时不该看到末尾的词"))
		}
		// 推进虚拟时钟让逐字显示走完，已到的文字要完整画在屏上。
		for i := 0; i < 20 && len(a3WordsOnScreen(tt, firstWords, width, height)) > 0; i++ {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
		if missing := a3WordsOnScreen(tt, firstWords, width, height); len(missing) != 0 {
			t.Fatalf("首片段的文字没有全部显示 %v（%s）", missing, where(""))
		}
		if a3SpinnerOnScreen(tt) {
			t.Fatalf("显示首片段时转圈又出现了（%s）", where(""))
		}
		var rects []ui.Rect
		for _, w := range firstWords {
			r, _ := a3TextShowing(tt, w)
			rects = append(rects, r)
		}
		if changedPixels(beforeCard, tt.Image(), a3Union(rects)) == 0 {
			t.Fatalf("首片段的文字只是节点、没有画出来（%s）", where(""))
		}

		// 3/4. 放行其余片段：或全文显示，或中途断流时错误与半截正文同时可见。
		g.releaseRest()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Fatalf("解读请求没有结束（%s）", where(""))
		}
		if abort && runErr == nil {
			t.Fatalf("服务端断流却没报错（%s）", where(""))
		}
		if !abort && runErr != nil {
			t.Fatalf("完整应答却报错：%v（%s）", runErr, where(""))
		}
		busy, errText, interp, target, source := a.Interpretation()
		if busy || a.InterpretStreaming() {
			t.Fatalf("请求结束后还在忙：busy=%v streaming=%v（%s）", busy, a.InterpretStreaming(), where(""))
		}
		if interp == nil || target != "access.log" || source != "logs" {
			t.Fatalf("解读状态不对：interp=%v target=%q source=%q（%s）", interp != nil, target, source, where(""))
		}
		allWords := append(append([]string{}, firstWords...), strings.Fields(rest)...)
		tt.Frame()
		for i := 0; i < 20 && len(a3WordsOnScreen(tt, allWords, width, height)) > 0; i++ {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
		if a3SpinnerOnScreen(tt) {
			t.Fatalf("请求结束后屏上还有转圈（%s）", where(""))
		}
		if missing := a3WordsOnScreen(tt, firstWords, width, height); len(missing) != 0 {
			t.Fatalf("半截正文从屏上消失了 %v（%s）", missing, where(""))
		}
		if abort {
			if errText == "" {
				t.Fatalf("断流后没有错误文字（%s）", where(""))
			}
			r, ok := tt.Find(errText)
			if !ok || !a3InWindow(r, width, height) {
				t.Fatalf("错误文字没有完整画在屏上：%q → %v（%s）", errText, r, where(""))
			}
			if interp.Text != first {
				t.Fatalf("断流后半截正文不对：%q（%s）", interp.Text, where(""))
			}
			if len(a3WordsOnScreen(tt, strings.Fields(rest), width, height)) != len(strings.Fields(rest)) {
				t.Fatalf("断流后不该到的片段却显示出来了（%s）", where(""))
			}
			aborts++
		} else {
			if errText != "" {
				t.Fatalf("完整应答却有错误文字 %q（%s）", errText, where(""))
			}
			if missing := a3WordsOnScreen(tt, allWords, width, height); len(missing) != 0 {
				t.Fatalf("全文没有显示 %v（%s）", missing, where(""))
			}
			if interp.Text != first+rest {
				t.Fatalf("全文不对：%q（%s）", interp.Text, where(""))
			}
			completes++
		}
	})
	if spins == 0 || completes == 0 || aborts == 0 {
		t.Fatalf("vacuous: 转圈 %d 次，完整 %d 次，断流 %d 次", spins, completes, aborts)
	}
	t.Logf("完整 %d 次，断流 %d 次", completes, aborts)
}
