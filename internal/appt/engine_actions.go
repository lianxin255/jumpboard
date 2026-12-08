package appt

import (
	"errors"
	"fmt"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/nginx"
	"os"
	"path/filepath"
	"strings"
)

// Apply builds the rule set from the database and starts it.
//
// The engine applies the whole set at once: it opens every new listener
// before closing the ones it replaces, so a port that cannot be bound
// leaves the running rules untouched. That makes the operation
// transactional without a configuration file, a test run or a rollback.
func (a *App) Apply() error {
	a.mu.Lock()
	a.applyErr, a.applyWarn = "", ""
	a.applyErrPort, a.failKind = 0, ""
	a.mu.Unlock()

	spec, err := a.spec()
	if err != nil {
		// A rule set that cannot even be built — the whitelist refusing
		// to run with no addresses — is as much a failed apply as an
		// engine error, and just as invisible with the window closed.
		a.notifyUser("JumpBoard", "应用规则失败："+truncateNotice(err.Error(), 120))
		return err
	}
	res, err := a.Eng.Apply(spec)
	if err != nil {
		// The hint reads the store and the running rules, so it is computed
		// before the lock: RuleStatus takes the same one.
		hint := a.bindHint(err)
		a.mu.Lock()
		a.applyErr = withBindHint(err, hint)
		a.applyErrPort, a.failKind = bindPort(err), "apply"
		// A new failure retires the diagnosis of the old one: advice about
		// a failure that no longer exists must not ride along under the
		// fresh red bar.
		a.diagErr, a.diagAdvice = "", nil
		a.mu.Unlock()
		a.Log.Error("应用规则失败: %v", err)
		a.refreshEngine()
		// The window may be closed in the tray when an apply fails — the
		// tray menu can run one too — so the failure is a notification,
		// not just a toast.
		a.notifyUser("JumpBoard", "应用规则失败："+truncateNotice(err.Error(), 120))
		return err
	}

	if len(res.Warnings) > 0 {
		a.mu.Lock()
		a.applyWarn = strings.Join(res.Warnings, "；")
		a.mu.Unlock()
		for _, w := range res.Warnings {
			a.Log.Warn("%s", w)
		}
	}
	a.refreshEngine()
	a.mu.Lock()
	a.applied = true
	a.mu.Unlock()
	if len(spec.Mappings) == 0 {
		a.setStatus("没有启用的映射，所有监听已关闭", false)
	} else {
		a.setStatus(fmt.Sprintf("已应用 %d 条映射", len(spec.Mappings)), false)
		// Worth a notification only when something is listening: an empty
		// rule set is a shutdown, and the tray menu's 应用配置 is the path
		// that runs without the window.
		a.notifyUser("JumpBoard", fmt.Sprintf("已应用 %d 条映射", len(spec.Mappings)))
	}
	a.Log.Info("规则已应用：%d 条映射", len(spec.Mappings))

	// A snapshot keeps the configuration the rules describe, so that it can
	// be exported to a real nginx or compared later.
	conf, dropped := nginx.GenerateReport(spec.Mappings, nginx.GenOptions{WhitelistIPs: spec.WhitelistIPs})
	a.reportDropped(dropped)
	_ = a.Store.AddSnapshot(conf, "apply")
	_ = a.Store.TrimSnapshots(50)
	// The export is written for anyone who wants the same rules in nginx.
	// The watch takes the file's mtime as the app's own, so this write is
	// never reported as a foreign edit.
	_ = os.WriteFile(filepath.Join(a.Paths.ExportDir, "nginx.conf"), []byte(conf), 0o644)
	if a.conf != nil {
		a.conf.noteSelfWrite()
	}

	a.mu.Lock()
	a.dirty = false
	a.mu.Unlock()
	return nil
}

// ApplyError returns why the last apply failed, for the detail line the
// user can expand.
func (a *App) ApplyError() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.applyErr
}

// bindPort pulls the listen port out of a bind failure, so the diagnosis
// can name the mapping involved without parsing error text.
func bindPort(err error) int {
	var bind *engine.ErrBind
	if errors.As(err, &bind) {
		return bind.Port
	}
	return 0
}

// ApplyWarning returns what the engine could not honor.
func (a *App) ApplyWarning() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.applyWarn
}

// StartEngine re-applies the rules: the engine has no separate start, and
// a stopped engine is one with no listeners.
func (a *App) StartEngine() error { return a.Apply() }

// StopEngine closes every listener.
func (a *App) StopEngine() error {
	if err := a.Eng.Stop(); err != nil {
		return err
	}
	a.refreshEngine()
	a.Log.Info("已停止，所有转发失效")
	a.setStatus("已停止，所有转发失效", false)
	return nil
}

// TestConfig applies the rule set without keeping it, which is what the
// old nginx -t did: a port that is taken is reported before the running
// rules change.
func (a *App) TestConfig() error {
	spec, err := a.spec()
	if err != nil {
		return err
	}
	if err := a.Eng.Check(spec); err != nil {
		hint := a.bindHint(err)
		a.mu.Lock()
		a.applyErr = withBindHint(err, hint)
		a.applyErrPort, a.failKind = bindPort(err), "check"
		// As with a failed apply: the diagnosis belongs to the failure that
		// asked for it, not to whichever red bar shows next.
		a.diagErr, a.diagAdvice = "", nil
		a.mu.Unlock()
		return fmt.Errorf("预检失败：%v", err)
	}
	a.setStatus("预检通过：端口可用，上游地址可解析", false)
	return nil
}
