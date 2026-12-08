package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
)

// TestPropHaloSweepPassesClicksThrough: while the halo sweeps the page, at
// whatever progress and window size, a click on a control under it reaches
// the same element as with no sweep and fires exactly once — also with the
// band right over the control — and so does a click once the sweep is over.
// 6eca4c0: the sweep's layers took the click themselves, so 应用配置 did
// nothing while the band was on screen.
func TestPropHaloSweepPassesClicksThrough(t *testing.T) {
	a := formApp(t)
	var midSweep, onBand, afterSweep int
	rapid.Check(t, func(t *rapid.T) {
		width := rapid.IntRange(960, 2560).Draw(t, "width")
		height := rapid.IntRange(640, 1600).Draw(t, "height")
		step := time.Duration(rapid.IntRange(8, 300).Draw(t, "stepMs")) * time.Millisecond

		v := NewViewForTest(a)
		tt := ui.NewTester(v.Draw, width, height)
		a.SetPage(appt.PageLogs)
		tt.Frame()
		a.SetPage(appt.PageMappings)

		apply := func(when string, progress float32) {
			// The last frame may predate the end of the apply before it,
			// when the header still showed its spinner above the buttons.
			tt.Frame()
			before := snapshotIDs(t, a)
			if err := tt.Click("应用配置"); err != nil {
				t.Fatalf("%s, window %dx%d, progress %.3f: %v", when, width, height, progress, err)
			}
			// The frame a window's loop draws after the release; the
			// Tester's clock stands still until Advance.
			tt.Frame()
			busySeen := a.BusyAction()
			deadline := time.Now().Add(10 * time.Second)
			for a.BusyAction() != "" {
				if time.Now().After(deadline) {
					t.Fatalf("%s: 应用配置 did not finish", when)
				}
				time.Sleep(2 * time.Millisecond)
			}
			after := snapshotIDs(t, a)
			fired := len(after) - len(before)
			for id := range before {
				if !after[id] {
					fired++
				}
			}
			if fired != 1 {
				st, _ := a.Status()
				t.Fatalf("%s, window %dx%d, progress %.3f: 应用配置 fired %d times, want 1 (busy right after the click: %q; status: %q; apply error: %v)", when, width, height, progress, fired, busySeen, st.Text, a.ApplyError())
			}
		}

		sweep := &v.haloSweep
		for i := 0; sweep.progress == 0; i++ {
			if i > 200 {
				t.Fatalf("window %dx%d, step %v: the sweep does not start", width, height, step)
			}
			tt.Frame()
			tt.Advance(step)
		}
		if !sweep.Live() {
			t.Fatalf("window %dx%d, step %v: the sweep ended before it was mid-way, at progress %.3f", width, height, step, sweep.progress)
		}
		apply("mid-sweep", sweep.progress)
		midSweep++

		button, ok := tt.Find("应用配置")
		if !ok {
			t.Fatalf("window %dx%d: 应用配置 is not on screen", width, height)
		}
		// Where the band covers the button, by haloBand's geometry: the band
		// is a third of the window wide and travels from just outside the
		// left edge to just outside the right one. Once it has passed the
		// button, this sweep offers no such moment.
		w, band := float32(width), float32(width)*0.34
		cx := button.X + button.W/2
		from, to := cx/(w+band), (cx+band)/(w+band)
		for sweep.Live() && sweep.progress < from {
			// Ease-out is steepest where it starts: 3 for its whole duration.
			// A step that long cannot reach the band's reach, so it cannot
			// step over the moment; a longer one goes in smaller frames.
			d := time.Duration(float32(haloDuration) * (from - sweep.progress) / 3)
			if d > step {
				d = step
			}
			if d < time.Millisecond {
				d = time.Millisecond
			}
			tt.Advance(d)
			tt.Frame()
		}
		if sweep.Live() && sweep.progress < to {
			apply("with the band over it", sweep.progress)
			onBand++
		}

		for i := 0; sweep.Live(); i++ {
			if i > 200 {
				t.Fatalf("window %dx%d, step %v: the sweep does not end", width, height, step)
			}
			tt.Advance(step)
			tt.Frame()
		}
		apply("after the sweep", sweep.progress)
		afterSweep++
	})
	// Most draws have the band on the button at some frame; a sweep that was
	// stepped past it in one frame has none, and a long step makes many.
	if midSweep == 0 || afterSweep == 0 || onBand*5 < midSweep {
		t.Fatalf("vacuous: %d clicks mid-sweep, %d with the band over the button, %d after", midSweep, onBand, afterSweep)
	}
	t.Logf("%d clicks mid-sweep, %d with the band over the button, %d after", midSweep, onBand, afterSweep)
}

// snapshotIDs lists the configuration snapshots on record; one is added per
// apply, which makes 应用配置's runs countable.
func snapshotIDs(t *rapid.T, a *appt.App) map[string]bool {
	snaps, err := a.Store.ListSnapshots(200)
	if err != nil {
		t.Fatalf("listing snapshots: %v", err)
	}
	ids := make(map[string]bool, len(snaps))
	for _, sn := range snaps {
		ids[sn.ID] = true
	}
	return ids
}
