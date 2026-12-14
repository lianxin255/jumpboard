package app

import (
	"fmt"
	"time"
)

// RunBackground runs fn off the main thread and asks for a frame when it
// is done, reporting a panic as an error toast rather than crashing.
func (a *App) RunBackground(fn func() error) {
	a.RunAction("", fn)
}

// RunAction is RunBackground with a user-visible action name. A second
// action is refused while one is running, including from another page, so
// an apply and a stop cannot race because two buttons looked independent.
func (a *App) RunAction(action string, fn func() error) {
	a.runBackground(action, fn, true, nil)
}

// runBackground carries the optional action name. Confirmations call it
// from their own background runner with the guard already held, so the
// accepted stop or scene switch reports its action without being refused
// as a second task.
// trackBackground counts one background task for Close to wait for. It
// reports false once Close has begun, so no task starts after the wait.
func (a *App) trackBackground() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closing {
		return false
	}
	a.bg.Add(1)
	return true
}

// runBackground starts a task when the guard allows it. undo names the exact
// offer whose button was clicked: a busy refusal keeps that same offer alive
// instead of consuming it, while an idle start clears it before the work
// begins so one button cannot run the same undo twice.
func (a *App) runBackground(action string, fn func() error, guard bool, undo *UndoAction) {
	if !a.trackBackground() {
		return
	}
	a.mu.Lock()
	if undo != nil && a.status.Undo != undo {
		a.mu.Unlock()
		a.bg.Done()
		return
	}
	if guard && a.busy {
		closing := a.closing
		// 丢掉的这一次要说出来：静默丢弃看起来就是「改了没用」。状态在锁内落账，
		// 和忙碌判定连成一步，首任务随后收尾写下的结果不会反过来被这条迟到的
		// 拒绝盖掉。
		if !closing {
			a.status = Status{Text: refusedText(action), At: time.Now(), Undo: undo}
		}
		a.mu.Unlock()
		if !closing {
			// 先把提示送到窗口，再记账：Close 等到 Done 时，通知已经送完。
			a.notify()
		}
		a.bg.Done()
		return
	}
	if undo != nil {
		a.status.Undo = nil
	}
	a.busy, a.busyAction = true, action
	a.mu.Unlock()
	go func() {
		defer a.bg.Done()
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("内部错误: %v", r)
				}
			}()
			err = fn()
		}()
		a.mu.Lock()
		a.busy, a.busyAction = false, ""
		a.mu.Unlock()
		if err != nil {
			a.setStatus(err.Error(), true)
			a.Log.Error("%v", err)
		}
		a.mu.Lock()
		closing := a.closing
		a.mu.Unlock()
		if closing {
			return
		}
		_ = a.Reload()
	}()
}

// refusedText names the step a busy guard dropped and why: on screen, a
// dropped click must not read as one that did nothing.
func refusedText(action string) string {
	step := "这一步"
	switch action {
	case "undo":
		step = "「撤销」"
	case "check":
		step = "「预检」"
	case "apply":
		step = "「应用配置」"
	case "save":
		step = "「保存」"
	case "service":
		step = "「转发服务开关」"
	}
	return "没有执行" + step + "：上一项还在处理，等它结束后再试"
}

// BusyAction returns the action the window should describe while busy.
func (a *App) BusyAction() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busyAction
}
