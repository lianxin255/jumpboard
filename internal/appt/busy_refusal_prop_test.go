package appt

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// 守的是：受忙碌保护的动作一个一个来。上一项还在跑时，下一项不启动，并且屏上
// 留一句说明（哪一步没执行、因为上一项还在处理），不再静默丢弃；上一项结束后，
// 它才能照常启动。「上一项在放行之后还要跑多久」由生成器给，很短到几百毫秒。
// 时序靠闸门钉住，不靠睡眠去猜。
func TestPropRefusedActionIsAnnounced(t *testing.T) {
	names := map[string]string{"check": "「预检」", "apply": "「应用配置」", "service": "「转发服务开关」", "save": "「保存」", "": "这一步"}
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		hold := time.Duration(rapid.IntRange(0, 30).Draw(t, "holdMs")) * time.Millisecond
		if rapid.Bool().Draw(t, "slow") {
			hold = time.Duration(rapid.IntRange(200, 400).Draw(t, "slowHoldMs")) * time.Millisecond
		}
		running := rapid.SampledFrom([]string{"check", "apply", "service", "save", ""}).Draw(t, "running")
		refused := rapid.SampledFrom([]string{"check", "apply", "service", "save", ""}).Draw(t, "refused")

		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		// 比 a.Close 晚注册，所以先于它执行：不然 Close 等不到被钉住的那一项。
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
		var first, second atomic.Int32
		a.RunAction(running, func() error {
			first.Add(1)
			close(started)
			<-release
			time.Sleep(hold)
			return nil
		})
		<-started

		a.RunAction(refused, func() error { second.Add(1); return nil })
		if n := second.Load(); n != 0 {
			t.Fatalf("上一项（%q）还在跑，%q 却启动了 %d 次", running, refused, n)
		}
		st, ok := a.Status()
		if !ok {
			t.Fatalf("上一项（%q）还在跑时 %q 被忙碌保护丢弃，Status() 里没有说明", running, refused)
		}
		for _, want := range []string{"没有执行" + names[refused], "上一项"} {
			if !strings.Contains(st.Text, want) {
				t.Fatalf("丢弃 %q 的说明 %q 里没有 %q", refused, st.Text, want)
			}
		}
		if st.IsErr {
			t.Fatalf("丢弃不是失败，说明不该按错误显示：%+v", st)
		}

		releaseOnce.Do(func() { close(release) })
		waitNotBusy(t, a)
		a.RunAction(refused, func() error { second.Add(1); return nil })
		waitForCount(t, &second, 1)
		if first.Load() != 1 {
			t.Fatalf("上一项应该只跑一次，实际 %d 次", first.Load())
		}
	})
}

// TestCloseWaitsForRefusalNotice 守的是拒绝路径的收尾顺序：提示送到窗口之后
// 才记账。Close 等到 bg.Done 时，窗口已经收到提示，不会在提示还在路上时就把
// 数据库关掉。旧实现先 Done 再 setStatus/notify，这条会红。
func TestCloseWaitsForRefusalNotice(t *testing.T) {
	a := newTestApp(t)
	sentinel := errors.New("首任务失败")

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	notified := make(chan struct{})
	allowNotify := make(chan struct{})
	var notifyOnce sync.Once
	releaseNotify := func() { notifyOnce.Do(func() { close(allowNotify) }) }
	t.Cleanup(releaseNotify)
	var firstNotify atomic.Bool
	a.OnChange = func() {
		// 第一条通知是拒绝发出的，把它钉在窗口里；首任务收尾的 Reload 通知
		// 排在放行之后，不能一起拦住，否则 Close 本来就等得到它。
		if firstNotify.CompareAndSwap(false, true) {
			close(notified)
			<-allowNotify
		}
	}

	a.RunAction("apply", func() error {
		close(started)
		<-release
		return sentinel
	})
	<-started

	refusedDone := make(chan struct{})
	go func() {
		a.RunAction("save", func() error { return nil })
		close(refusedDone)
	}()
	select {
	case <-notified:
	case <-time.After(5 * time.Second):
		t.Fatal("拒绝路径一直没发出通知")
	}

	// 放首任务去收尾。旧实现此刻已经把 bg 记完，只剩首任务这一笔。
	releaseOnce.Do(func() { close(release) })
	waitStatusText(t, a, sentinel.Error())

	closed := make(chan struct{})
	go func() {
		a.Close()
		close(closed)
	}()
	select {
	case <-closed:
		// 别把还钉在通知里的 goroutine 晾着。
		releaseNotify()
		<-refusedDone
		t.Fatal("Close 在拒绝提示送到窗口之前返回了")
	case <-time.After(300 * time.Millisecond):
	}
	releaseNotify()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("通知放行后 Close 仍未返回")
	}
	select {
	case <-refusedDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Close 返回后拒绝路径仍未走完")
	}
}

// 拒绝提示发出之后，首任务的最终错误应成为最后一条状态。
// 这条守状态先后关系；锁间窗口的历史反例由覆盖文件放大后另行取证。
func TestFinalErrorFollowsRefusalNotice(t *testing.T) {
	a := newTestApp(t)
	sentinel := errors.New("首任务失败")

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	a.RunAction("apply", func() error {
		close(started)
		<-release
		return sentinel
	})
	<-started

	notified := make(chan struct{})
	var notifiedOnce sync.Once
	a.OnChange = func() { notifiedOnce.Do(func() { close(notified) }) }
	refusedDone := make(chan struct{})
	go func() {
		a.RunAction("save", func() error { return nil })
		close(refusedDone)
	}()
	select {
	case <-notified:
	case <-time.After(5 * time.Second):
		t.Fatal("拒绝提示没有发出通知")
	}
	releaseOnce.Do(func() { close(release) })

	deadline := time.Now().Add(5 * time.Second)
	for {
		st, ok := a.Status()
		if ok && st.Text == sentinel.Error() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("首任务的最终错误没有落到状态：%+v", st)
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-refusedDone:
	case <-time.After(5 * time.Second):
		t.Fatal("拒绝路径没有在 5 秒内走完")
	}
	if st, _ := a.Status(); st.Text != sentinel.Error() {
		t.Fatalf("首任务的最终错误被拒绝提示盖掉了：%+v", st)
	}
}

// waitStatusText 等状态变成 want，超时就把当前状态报出来。
func waitStatusText(t *testing.T, a *App, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if st, ok := a.Status(); ok && st.Text == want {
			return
		}
		if time.Now().After(deadline) {
			st, _ := a.Status()
			t.Fatalf("5 秒内状态没有变成 %q：%+v", want, st)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitNotBusy(t *rapid.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, _, _, _, _, _, busy, _ := a.Snapshot(); !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("上一项放行 5 秒后还在忙")
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForCount(t *rapid.T, counter *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for counter.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("计数 5 秒后是 %d，应为 %d", counter.Load(), want)
		}
		time.Sleep(time.Millisecond)
	}
}
