package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
)

// TestPropHaloSweepIsSeenBeforeItStops: a sweep started by a page change is on
// screen in between, never moves backwards and always stops, whatever the
// canvas and the spacing of the frames. 6eca4c0: the band had no identity
// across frames, so the animation returned its end on the first frame and the
// sweep was never seen.
func TestPropHaloSweepIsSeenBeforeItStops(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		width := float32(rapid.IntRange(320, 2560).Draw(t, "width"))
		height := float32(rapid.IntRange(200, 1600).Draw(t, "height"))
		steps := rapid.SliceOfN(rapid.IntRange(8, 200), 1, 4).Draw(t, "stepMs")

		var s haloSweep
		arrived := true
		var seen []float32 // progress after each frame of the current sweep
		band := 0          // frames that got as far as drawing the band
		view := func(c *ui.Context) {
			s.draw(c, TokensFor(appt.ThemeLight, false), arrived, width, height)
			arrived = false
			seen = append(seen, s.progress)
			if s.live && 0 < s.progress && s.progress < 1 {
				band++
			}
		}
		tt := ui.NewTester(view, int(width), int(height))

		for n, ms := range steps {
			step := time.Duration(ms) * time.Millisecond
			seen, band, arrived = nil, 0, true
			for frames := 0; ; frames++ {
				if frames > 1000 {
					t.Fatalf("sweep %d (step %v) is still live after %d frames", n+1, step, frames)
				}
				tt.Frame()
				if !s.Live() {
					break
				}
				tt.Advance(step)
			}
			if band == 0 {
				t.Fatalf("sweep %d (step %v, canvas %.0fx%.0f) was never on screen: progress per frame %v",
					n+1, step, width, height, seen)
			}
			for i, p := range seen {
				if p < 0 || p > 1 {
					t.Fatalf("sweep %d: progress %v at frame %d is outside [0, 1]", n+1, p, i)
				}
				if i > 0 && p < seen[i-1] {
					t.Fatalf("sweep %d: progress went backwards at frame %d: %v after %v", n+1, i, p, seen[i-1])
				}
			}
			if last := seen[len(seen)-1]; last < 1 {
				t.Fatalf("sweep %d stopped at progress %v, short of its end", n+1, last)
			}
		}
	})
}
