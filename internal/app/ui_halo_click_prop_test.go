package app

import (
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"
)

// TEMPORARY PROBE — to be restored from /tmp/jb-halo/orig_test.go.
func TestPropHaloSweepPassesClicksThrough(t *testing.T) {
	a := formApp(t)
	var midSweep, onBand, afterSweep int
	var frames int
	var drawNS int64
	type sec struct {
		n int
		d time.Duration
		f int
	}
	secs := map[string]*sec{}
	mark := func(name string) func() {
		start, f0 := time.Now(), frames
		return func() {
			s := secs[name]
			if s == nil {
				s = &sec{}
				secs[name] = s
			}
			s.n++
			s.d += time.Since(start)
			s.f += frames - f0
		}
	}
	rapid.Check(t, func(t *rapid.T) {
		width := rapid.IntRange(960, 2560).Draw(t, "width")
		height := rapid.IntRange(640, 1600).Draw(t, "height")
		step := time.Duration(rapid.IntRange(8, 300).Draw(t, "stepMs")) * time.Millisecond
		if w, err := strconv.Atoi(os.Getenv("JB_HALO_W")); err == nil {
			width = w
		}
		if h, err := strconv.Atoi(os.Getenv("JB_HALO_H")); err == nil {
			height = h
		}
		if ms, err := strconv.Atoi(os.Getenv("JB_HALO_STEP")); err == nil {
			step = time.Duration(ms) * time.Millisecond
		}

		t0, f0 := time.Now(), frames
		v := NewViewForTest(a)
		var tt *ui.Tester
		func() {
			defer mark("1 NewTester")()
			tt = ui.NewTester(func(c *ui.Context) {
				n := time.Now()
				v.Draw(c)
				drawNS += int64(time.Since(n))
				frames++
			}, width, height)
		}()
		a.SetPage(PageLogs)
		func() { defer mark("2 setup Frame (logs)")(); tt.Frame() }()
		a.SetPage(PageMappings)

		apply := func(when string, progress float32) {
			// The last frame may predate the end of the apply before it,
			// when the header still showed its spinner above the buttons.
			func() { defer mark("apply a: Frame before")(); tt.Frame() }()
			before := snapshotIDs(t, a)
			func() {
				defer mark("apply b: Click")()
				if err := tt.Click("应用配置"); err != nil {
					t.Fatalf("%s, window %dx%d, progress %.3f: %v", when, width, height, progress, err)
				}
			}()
			// The frame a window's loop draws after the release; the
			// Tester's clock stands still until Advance.
			func() { defer mark("apply c: Frame after")(); tt.Frame() }()
			busySeen := a.BusyAction()
			func() {
				defer mark("apply d: wait busy")()
				deadline := time.Now().Add(10 * time.Second)
				for a.BusyAction() != "" {
					if time.Now().After(deadline) {
						t.Fatalf("%s: 应用配置 did not finish", when)
					}
					time.Sleep(2 * time.Millisecond)
				}
			}()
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
			func() { defer mark("3 start: Frame")(); tt.Frame() }()
			func() { defer mark("3 start: Advance")(); tt.Advance(step) }()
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
			func() { defer mark("4 band: Advance")(); tt.Advance(d) }()
			func() { defer mark("4 band: Frame")(); tt.Frame() }()
		}
		if sweep.Live() && sweep.progress < to {
			apply("with the band over it", sweep.progress)
			onBand++
		}

		for i := 0; sweep.Live(); i++ {
			if i > 200 {
				t.Fatalf("window %dx%d, step %v: the sweep does not end", width, height, step)
			}
			func() { defer mark("5 end: Advance")(); tt.Advance(step) }()
			func() { defer mark("5 end: Frame")(); tt.Frame() }()
		}
		apply("after the sweep", sweep.progress)
		afterSweep++
		t.Logf("check %dx%d step=%v frames=%d checkTime=%v", width, height, step, frames-f0, time.Since(t0))
	})
	// Most draws have the band on the button at some frame; a sweep that was
	// stepped past it in one frame has none, and a long step makes many.
	if midSweep == 0 || afterSweep == 0 || onBand*5 < midSweep {
		t.Fatalf("vacuous: %d clicks mid-sweep, %d with the band over the button, %d after", midSweep, onBand, afterSweep)
	}
	t.Logf("%d clicks mid-sweep, %d with the band over the button, %d after", midSweep, onBand, afterSweep)
	names := make([]string, 0, len(secs))
	for n := range secs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := secs[n]
		t.Logf("PROBE %-28s calls=%-6d frames=%-6d time=%v (draw %v)", n, s.n, s.f, s.d.Round(time.Millisecond), time.Duration(drawNS).Round(time.Millisecond))
	}
	t.Logf("PROBE total frames=%d draw time=%v", frames, time.Duration(drawNS).Round(time.Millisecond))
}

// snapshotIDs lists the configuration snapshots on record; one is added per
// apply, which makes 应用配置's runs countable.
func snapshotIDs(t *rapid.T, a *App) map[string]bool {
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
