package app

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 430465e：忙碌时每种动作都要说明拒绝原因；空闲后重试只执行一次。
func TestPropRefusedActionIsAnnounced(t *testing.T) {
	names := map[string]string{"check": "「预检」", "apply": "「应用配置」", "service": "「转发服务开关」", "save": "「保存」", "": "这一步"}
	a := newTestApp(t)
	for running := range names {
		for refused, label := range names {
			t.Run(running+"/"+refused, func(t *testing.T) {
				a.Info("准备执行")
				started, release := make(chan struct{}), make(chan struct{})
				finish := sync.OnceFunc(func() { close(release) })
				defer finish()
				a.RunAction(running, func() error {
					close(started)
					<-release
					return nil
				})
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("首任务未启动")
				}
				a.RunAction(refused, func() error {
					t.Error("忙碌时仍执行了被拒绝的回调")
					return nil
				})
				st, ok := a.Status()
				if !ok || st.IsErr || !strings.Contains(st.Text, "没有执行"+label) || !strings.Contains(st.Text, "上一项") {
					t.Errorf("拒绝提示错误: %+v", st)
				}
				finish()
				a.bg.Wait()
				var calls atomic.Int32
				a.RunAction(refused, func() error { calls.Add(1); return nil })
				a.bg.Wait()
				if n := calls.Load(); n != 1 {
					t.Errorf("空闲后重试执行了 %d 次", n)
				}
			})
		}
	}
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

// 430465e：每种受保护的动作组合都应保留先执行任务的最终错误，
// 即使发送拒绝提示的调用比首任务更晚返回。
func TestFinalErrorFollowsRefusalNotice(t *testing.T) {
	actions := []string{"apply", "save", "check", "service", ""}
	for _, running := range actions {
		for _, refused := range actions {
			t.Run(running+"/"+refused, func(t *testing.T) {
				a := newTestApp(t)
				sentinel := errors.New("首任务失败")
				release := make(chan struct{})
				finish := sync.OnceFunc(func() { close(release) })
				defer finish()
				a.RunAction(running, func() error { <-release; return sentinel })

				notified, resume := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(resume) })
				defer unblock()
				var first atomic.Bool
				a.OnChange = func() {
					if first.CompareAndSwap(false, true) {
						close(notified)
						<-resume
					}
				}
				done := make(chan struct{})
				go func() {
					a.RunAction(refused, func() error { return errors.New("被拒绝的动作启动了") })
					close(done)
				}()
				select {
				case <-notified:
				case <-time.After(5 * time.Second):
					t.Fatal("拒绝提示未送达")
				}
				finish()
				waitStatusText(t, a, sentinel.Error())
				unblock()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("拒绝路径未返回")
				}
				if st, _ := a.Status(); st.Text != sentinel.Error() || !st.IsErr {
					t.Fatalf("最终错误被覆盖：%+v", st)
				}
			})
		}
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
