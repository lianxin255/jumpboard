package app

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/services"
	"strings"
	"time"
)

// notify asks for a frame after the state changed.
func (a *App) notify() {
	if a.OnChange != nil {
		a.OnChange()
	}
}

// notifyUser posts a desktop notification. The hook is nil in tests, and
// the notifier itself stays silent on a desktop that has none, so this is
// always safe to call.
func (a *App) notifyUser(title, body string) {
	if a.Notify != nil {
		a.Notify(title, body)
	}
}

// notifyHealthChanges tells the user about mappings that were healthy and
// stopped answering — the one health transition that is news. A mapping
// that was never checked turning unhealthy is the first look, not a
// change, and recovery is visible in the table when the window opens.
// One notification names them all: a switch that drops half the rules
// should not fire half a dozen banners.
func (a *App) notifyHealthChanges(changed []services.HealthChange) {
	var down []string
	for _, ch := range changed {
		if ch.From == model.HealthHealthy && ch.To == model.HealthUnhealthy {
			down = append(down, ch.Mapping.Name)
		}
	}
	if len(down) == 0 {
		return
	}
	a.Log.Warn("健康检查失败：%s", strings.Join(down, "、"))
	if len(down) == 1 {
		a.notifyUser("JumpBoard", fmt.Sprintf("「%s」健康检查失败，上游没有响应", down[0]))
		return
	}
	a.notifyUser("JumpBoard", fmt.Sprintf("%d 条映射健康检查失败：%s", len(down), strings.Join(down, "、")))
}

// setStatus shows a toast.
func (a *App) setStatus(text string, isErr bool) {
	a.mu.Lock()
	a.status = Status{Text: text, IsErr: isErr, At: time.Now()}
	a.mu.Unlock()
}

// setStatusUndoable shows a toast that carries the way back.
//
// This is the alternative to asking first. A change the user can put back
// does not need a dialog in front of it: the dialog costs every use, the
// undo costs only the ones that were wrong. Reserve Ask for what cannot be
// undone, and for what reaches beyond this machine.
func (a *App) setStatusUndoable(text string, undo *UndoAction) {
	a.mu.Lock()
	a.status = Status{Text: text, At: time.Now(), Undo: undo}
	a.mu.Unlock()
}

// undo starts the offer the user clicked. A busy app keeps the offer in the
// refusal toast: the work it would put back is still waiting, and the same
// button must be available once the foreground task ends.
func (a *App) undo(undo *UndoAction) {
	if undo == nil || undo.Run == nil {
		return
	}
	a.runBackground("undo", undo.Run, true, undo)
}

// Info shows a success toast.
func (a *App) Info(format string, args ...any) { a.setStatus(fmt.Sprintf(format, args...), false) }

// Fail shows an error toast.
func (a *App) Fail(format string, args ...any) { a.setStatus(fmt.Sprintf(format, args...), true) }

// Status returns the toast to show, if any.
func (a *App) Status() (Status, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.status.Text == "" {
		return Status{}, false
	}
	return a.status, true
}

// ClearStatusSoon drops a status after its time, unless a newer one was
// shown meanwhile: a message with a countdown of its own.
func (a *App) ClearStatusSoon(at time.Time) {
	go func() {
		time.Sleep(6 * time.Second)
		a.mu.Lock()
		if a.status.At.Equal(at) {
			a.status = Status{}
		}
		a.mu.Unlock()
		a.notify()
	}()
}

// truncateNotice keeps a notification's body to one banner's worth: the
// full error stays in the log and the window either way.
func truncateNotice(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
