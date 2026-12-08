package appt

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

// Theme returns the chosen appearance. The lock is the one the frame's
// reads of the shared state take: Wipe rewrites this from a background
// goroutine, and a theme read while that lands is a torn read.
func (a *App) Theme() ThemeChoice {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.theme
}

// SetTheme stores the appearance and applies it at once, to the widgets on
// the next frame and to the window's material now.
func (a *App) SetTheme(t ThemeChoice) {
	a.mu.Lock()
	a.theme = t
	a.mu.Unlock()
	_ = a.Store.SetSetting(store.SettingTheme, string(t))
	if a.OnTheme != nil {
		a.OnTheme(t)
	}
	a.notify()
}

// HostName returns the local host's name.
func (a *App) HostName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hostName
}

// SetHostName renames the local host.
func (a *App) SetHostName(name string) {
	if name == "" {
		return
	}
	a.mu.Lock()
	a.hostName = name
	a.mu.Unlock()
	_ = a.Store.SetHostName(name)
	a.notify()
}

// WhitelistOn reports whether access is limited to the whitelist.
func (a *App) WhitelistOn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.whitelistOn
}

// SetWhitelistOn turns the whitelist on or off.
//
// Setting it to what it already is does nothing: the switch already
// reports only real changes, and a repeated call would write "已开启" into
// the operation log for a flip that never happened, which reads like an
// access-control change.
func (a *App) SetWhitelistOn(on bool) error {
	a.mu.Lock()
	prev := a.whitelistOn
	if prev == on {
		a.mu.Unlock()
		return nil
	}
	a.whitelistOn = on
	a.mu.Unlock()
	// An access-control switch that reports success without reaching the
	// database is worse than an error: the window would say "已开启" while
	// the next launch — and any other reader of the store — sees it off,
	// allowing every address. A failed write rolls the mirror back.
	if err := a.Store.SetWhitelistOn(on); err != nil {
		a.mu.Lock()
		a.whitelistOn = prev
		a.mu.Unlock()
		a.Fail("白名单设置未保存：%v", err)
		return err
	}
	if on {
		a.Log.Info("白名单已开启，仅允许列表中的 IP 访问")
	} else {
		a.Log.Info("白名单已关闭，全部允许")
	}
	a.notify()
	return nil
}

// NginxLogRead reports whether the app reads the engine's access log.
func (a *App) NginxLogRead() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.nginxLogRead
}

// SetNginxLogRead stores the setting.
func (a *App) SetNginxLogRead(on bool) {
	a.mu.Lock()
	a.nginxLogRead = on
	a.mu.Unlock()
	v := "0"
	if on {
		v = "1"
	}
	_ = a.Store.SetSetting(store.SettingNginxLogRead, v)
	a.notify()
}

// ShowTraffic reports whether the table carries each rule's counters.
func (a *App) ShowTraffic() bool { return a.showTraffic }

// SetShowTraffic stores the choice. The engine keeps counting either way;
// this only says whether the table and the detail popover show it.
func (a *App) SetShowTraffic(on bool) {
	a.showTraffic = on
	v := "0"
	if on {
		v = "1"
	}
	_ = a.Store.SetSetting(store.SettingShowTraffic, v)
	a.notify()
}

// OpenAtLogin reports whether the app starts when the user logs in.
func (a *App) OpenAtLogin() bool { return a.openAtLogin }

// SetOpenAtLogin turns the start-at-login choice on or off.
//
// Setting it to what it already is does nothing, as with the whitelist: a
// repeated call would log a flip that never happened. The desktop is asked
// first, and its refusal — a development build has no app bundle to
// register — leaves both the switch and the store untouched; a store that
// cannot take the mirror is healed by the next launch's sync.
func (a *App) SetOpenAtLogin(on bool) error {
	if a.openAtLogin == on {
		return nil
	}
	if a.OnOpenAtLogin != nil {
		if err := a.OnOpenAtLogin(on); err != nil {
			a.Fail("开机自启未设置：%v", err)
			return err
		}
	}
	v := "0"
	if on {
		v = "1"
	}
	if err := a.Store.SetSetting(store.SettingOpenAtLogin, v); err != nil {
		a.Fail("开机自启未设置：%v", err)
		return err
	}
	a.openAtLogin = on
	if on {
		a.Log.Info("开机自启已开启，登录后自动启动")
	} else {
		a.Log.Info("开机自启已关闭")
	}
	a.notify()
	return nil
}

// SyncOpenAtLogin adopts what the desktop's login items actually say, at
// startup. The desktop is the source of truth — the user can flip the entry
// in System Settings or the Task Manager, and a development build without a
// bundle honestly reports false — so a difference is taken over silently:
// it is not a user action. A store that cannot take the new mirror is
// ignored; the field keeps the desktop's state either way.
func (a *App) SyncOpenAtLogin(on bool) {
	if a.openAtLogin == on {
		return
	}
	a.openAtLogin = on
	v := "0"
	if on {
		v = "1"
	}
	_ = a.Store.SetSetting(store.SettingOpenAtLogin, v)
}

// AddWhitelist allows an address.
func (a *App) AddWhitelist(ip, note string) error {
	ip = model.StripInject(ip)
	if !model.ValidIPOrCIDR(ip) {
		return fmt.Errorf("IP 格式不正确，应为 1.2.3.4 或 10.0.0.0/24")
	}
	if _, err := a.Store.AddWhitelist(ip, note); err != nil {
		return err
	}
	a.Log.Info("白名单添加 %s", ip)
	a.markDirty()
	return nil
}

// DeleteWhitelist removes an address.
func (a *App) DeleteWhitelist(id int64) error {
	if err := a.Store.DeleteWhitelist(id); err != nil {
		return err
	}
	a.markDirty()
	return nil
}

// ToggleWhitelist turns one address on or off.
func (a *App) ToggleWhitelist(id int64, on bool) error {
	if err := a.Store.SetWhitelistEnabled(id, on); err != nil {
		return err
	}
	a.markDirty()
	return nil
}
