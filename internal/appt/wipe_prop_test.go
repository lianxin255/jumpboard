package appt

import (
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
		theme := rapid.SampledFrom([]ThemeChoice{ThemeSystem, ThemeLight, ThemeDark}).Draw(t, "theme")
		a.SetTheme(theme)
		if err := a.SetWhitelistOn(rapid.Bool().Draw(t, "whitelist")); err != nil {
			t.Fatalf("set whitelist: %v", err)
		}
		a.SetNginxLogRead(rapid.Bool().Draw(t, "logread"))

		if err := a.Wipe(); err != nil {
			t.Fatalf("wipe: %v", err)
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
