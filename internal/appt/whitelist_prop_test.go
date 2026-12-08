package appt

import (
	"os"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/paths"
)

// propApp builds an app on a throwaway data root and tears it down when
// the property function returns. Building one costs a few milliseconds,
// so a property can afford a fresh app per case.
func propApp(t *rapid.T) *App {
	a, _ := propAppWithClose(t)
	return a
}

func propAppWithClose(t *rapid.T) (*App, func()) {
	root, err := os.MkdirTemp("", "jb-prop-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	prevRoot, hadRoot := os.LookupEnv("JUMPBOARD_DATA_ROOT")
	prevKey, hadKey := os.LookupEnv("JUMPBOARD_NO_KEYCHAIN")
	t.Cleanup(func() {
		restoreEnv("JUMPBOARD_DATA_ROOT", prevRoot, hadRoot)
		restoreEnv("JUMPBOARD_NO_KEYCHAIN", prevKey, hadKey)
	})
	if err := os.Setenv("JUMPBOARD_DATA_ROOT", root); err != nil {
		t.Fatalf("set data root: %v", err)
	}
	if err := os.Setenv("JUMPBOARD_NO_KEYCHAIN", "1"); err != nil {
		t.Fatalf("set no-keychain: %v", err)
	}
	p, err := paths.Resolve()
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	a, err := New(p)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	closeApp := sync.OnceFunc(a.Close)
	t.Cleanup(closeApp)
	return a, closeApp
}

// restoreEnv puts an environment variable back the way it was, so one
// property case's data root does not leak into the next.
func restoreEnv(key, value string, had bool) {
	if had {
		_ = os.Setenv(key, value)
		return
	}
	_ = os.Unsetenv(key)
}

// TestPropWhitelistSwitchIsIdempotent pins what a repeated click on the
// switch must not do: the second call with the value already set is a
// no-op, so the operation log gains no second entry claiming a change
// that did not happen.
func TestPropWhitelistSwitchIsIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		on := rapid.Bool().Draw(t, "on")
		if err := a.SetWhitelistOn(on); err != nil {
			t.Fatalf("first call: %v", err)
		}
		before, err := a.Store.CountLogs()
		if err != nil {
			t.Fatalf("count logs: %v", err)
		}
		// A second call with the same value, however many times.
		for i := 0; i < rapid.IntRange(1, 3).Draw(t, "repeats"); i++ {
			if err := a.SetWhitelistOn(on); err != nil {
				t.Fatalf("repeat call %d: %v", i, err)
			}
		}
		after, err := a.Store.CountLogs()
		if err != nil {
			t.Fatalf("count logs: %v", err)
		}
		if after != before {
			t.Fatalf("setting the whitelist to %v again wrote %d log entries", on, after-before)
		}
		if a.WhitelistOn() != on {
			t.Fatalf("the switch reads %v after being set to %v", a.WhitelistOn(), on)
		}
		if a.Store.WhitelistOn() != on {
			t.Fatalf("the store holds %v after being set to %v", a.Store.WhitelistOn(), on)
		}
	})
}

// TestPropWhitelistSwitchFlipsExactlyOnce pins the other half: a call
// that does change the value writes one entry, and the mirror and the
// store agree afterwards.
func TestPropWhitelistSwitchFlipsExactlyOnce(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		flips := rapid.IntRange(1, 4).Draw(t, "flips")
		on := a.WhitelistOn()
		before, err := a.Store.CountLogs()
		if err != nil {
			t.Fatalf("count logs: %v", err)
		}
		for i := 0; i < flips; i++ {
			on = !on
			if err := a.SetWhitelistOn(on); err != nil {
				t.Fatalf("flip %d: %v", i, err)
			}
		}
		after, err := a.Store.CountLogs()
		if err != nil {
			t.Fatalf("count logs: %v", err)
		}
		if after-before != flips {
			t.Fatalf("%d flips wrote %d log entries, want one each", flips, after-before)
		}
		if a.WhitelistOn() != on || a.Store.WhitelistOn() != on {
			t.Fatalf("after %d flips the mirror reads %v and the store %v, want %v",
				flips, a.WhitelistOn(), a.Store.WhitelistOn(), on)
		}
	})
}

// TestPropWhitelistSwitchNeverReportsASaveItDidNotMake pins the failure
// path: when the write cannot reach the database the call says so, and
// the switch the window shows stays on the value the database still
// holds. A switch that reports success without saving would leave the
// next start reading "off" — which allows every address.
func TestPropWhitelistSwitchNeverReportsASaveItDidNotMake(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		start := a.WhitelistOn()
		want := !start
		// A closed database is a write that cannot land, without having
		// to fake one.
		if err := a.Store.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
		err := a.SetWhitelistOn(want)
		if err == nil {
			t.Fatalf("setting the whitelist to %v with the database closed reported success", want)
		}
		if a.WhitelistOn() != start {
			t.Fatalf("the mirror reads %v after a failed write, want the saved %v", a.WhitelistOn(), start)
		}
	})
}
