package appt

import (
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestPropCloseRefusesWorkThatArrivesAfterIt pins the exit gate: once
// Close has begun, no background action may start. A task accepted after
// the wait group was waited for would run against a closed store and its
// writes would land nowhere.
func TestPropCloseRefusesWorkThatArrivesAfterIt(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		a.Close()

		var ran atomic.Int32
		for i := 0; i < rapid.IntRange(1, 3).Draw(t, "actions"); i++ {
			a.RunAction("late", func() error {
				ran.Add(1)
				return nil
			})
		}
		// The action would start on its own goroutine; give it room.
		deadline := time.Now().Add(300 * time.Millisecond)
		for ran.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := ran.Load(); got != 0 {
			t.Fatalf("%d actions ran after Close returned", got)
		}
	})
}
