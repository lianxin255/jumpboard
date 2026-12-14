package app

import (
	"runtime"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/store"
)

// TestPropWipeLeavesTheMirrorMatchingTheStore pins what a wipe must not
// leave behind: an in-memory setting the database no longer holds. The
// dangerous one is the whitelist — a mirror reading "on" while the store
// reads "off" makes the next apply allow every address.
func TestPropWipeLeavesTheMirrorMatchingTheStore(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		storedHost := "库中名称"
		host := "测试-" + rapid.StringMatching("[甲乙a-z]{1,16}").Draw(t, "host")
		a.SetHostName(host)
		// hosts 表在重置后保留。独立修改数据库，让测试可以观察镜像是否重载。
		if err := a.Store.SetHostName(storedHost); err != nil {
			t.Fatal(err)
		}
		theme := rapid.SampledFrom([]ThemeChoice{ThemeSystem, ThemeLight, ThemeDark}).Draw(t, "theme")
		a.SetTheme(theme)
		whitelist := rapid.Bool().Draw(t, "whitelist")
		if err := a.SetWhitelistOn(whitelist); err != nil {
			t.Fatalf("set whitelist: %v", err)
		}
		logRead := rapid.Bool().Draw(t, "logread")
		a.SetNginxLogRead(logRead)

		// 后台重置时界面仍能读取这些字段。四个访问器独立加锁，
		// 一帧可以跨越重置，但单个字段只能是重置前或重置后的完整值。
		done := make(chan error, 1)
		go func() { done <- a.Wipe() }()
		valid := true
	readFrames:
		for {
			name, appearance := a.HostName(), a.Theme()
			allowList, readLog := a.WhitelistOn(), a.NginxLogRead()
			if (name != host && name != storedHost) || (appearance != theme && appearance != ThemeSystem) ||
				(allowList && !whitelist) || (!readLog && logRead) {
				valid = false
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("wipe: %v", err)
				}
				break readFrames
			default:
				runtime.Gosched()
			}
		}
		if !valid || a.HostName() != storedHost {
			t.Fatalf("inconsistent settings during reset: valid=%v host=%q, want %q", valid, a.HostName(), storedHost)
		}

		if a.WhitelistOn() != a.Store.WhitelistOn() {
			t.Fatalf("the whitelist mirror reads %v, the store %v",
				a.WhitelistOn(), a.Store.WhitelistOn())
		}
		wantTheme := ThemeChoice(a.Store.Setting(store.SettingTheme, string(ThemeSystem)))
		if a.Theme() != wantTheme {
			t.Fatalf("the theme mirror reads %q, the store %q", a.Theme(), wantTheme)
		}
		wantLogRead := a.Store.SettingBool(store.SettingNginxLogRead, true)
		if a.NginxLogRead() != wantLogRead {
			t.Fatalf("the log mirror reads %v, the store %v", a.NginxLogRead(), wantLogRead)
		}
		if a.ActiveWorkspace() != a.Store.ActiveWorkspace() {
			t.Fatalf("the active scene reads %q, the store %q",
				a.ActiveWorkspace(), a.Store.ActiveWorkspace())
		}
	})
}
