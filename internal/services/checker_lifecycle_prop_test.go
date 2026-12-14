package services

import (
	"runtime"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// goroutineAllowance is how many goroutines may sit above the baseline
// without the test calling it a leak. runtime.NumGoroutine counts the
// runtime's own background goroutines — GC workers come and go with every
// collection — so a fixed two covers a GC worker or a finalizer that
// happens to be alive when the count is read. The number is a constant:
// a leak grows with the rounds, and two never does.
const goroutineAllowance = 2

// settleGoroutines waits until the goroutine count stops moving, then
// returns it. A baseline taken during a GC cycle would be too high and
// hide a leak, and one taken between two GC workers would be too low and
// report one that is not there. Three equal readings 5ms apart mean the
// count is quiet enough to compare against.
func settleGoroutines(t *rapid.T, within time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(within)
	last := runtime.NumGoroutine()
	equal := 0
	for {
		time.Sleep(5 * time.Millisecond)
		now := runtime.NumGoroutine()
		if now == last {
			equal++
			if equal >= 3 {
				return now
			}
		} else {
			equal = 0
			last = now
		}
		if time.Now().After(deadline) {
			return now
		}
	}
}

// waitGoroutinesDown polls until the count reaches limit or the deadline
// passes, and returns the last count. The loop's goroutine leaves through
// the done channel as soon as Stop runs, so the healthy case settles in a
// few milliseconds; a goroutine parked on a stopped timer never does.
func waitGoroutinesDown(limit int, within time.Duration) int {
	deadline := time.Now().Add(within)
	for {
		now := runtime.NumGoroutine()
		if now <= limit {
			return now
		}
		if time.Now().After(deadline) {
			return now
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestPropCheckStartStopLeavesNoLoopBehind: 每一轮 Start/Stop 结束后，循环的
// goroutine 必须真的离开。修前它等在已经 Stop 的 timer 上：Stop 关掉了 done，
// 但 select 里没有 done，于是每轮留下一个永久阻塞的 goroutine。这里把轮数、
// 间隔和等待时间都随机化，最后要求 goroutine 数回到基线附近。
//
// 会让这个测试失败的生产代码改动：把 Start 里的 select 改回只等 <-t.C
// （去掉 <-done 分支），或者让 Stop 不再 close(done)。
func TestPropCheckStartStopLeavesNoLoopBehind(t *testing.T) {
	s := testStore(t)
	rapid.Check(t, func(t *rapid.T) {
		rounds := rapid.IntRange(1, 40).Draw(t, "rounds")
		c := NewChecker(s)
		c.Interval = time.Duration(rapid.IntRange(1, 30).Draw(t, "intervalMs")) * time.Millisecond

		baseline := settleGoroutines(t, 500*time.Millisecond)
		for round := 0; round < rounds; round++ {
			c.Start()
			// A Stop that lands before the loop's first pass ends the
			// goroutine through the stopped flag, which is not the leak
			// being measured. The wait lets the loop reach the timer
			// wait, where a missing done branch strands it.
			time.Sleep(time.Duration(rapid.IntRange(0, 5).Draw(t, "afterStartMs")) * time.Millisecond)
			c.Stop()
			time.Sleep(time.Duration(rapid.IntRange(0, 5).Draw(t, "afterStopMs")) * time.Millisecond)
		}

		after := waitGoroutinesDown(baseline+goroutineAllowance, 2*time.Second)
		if after > baseline+goroutineAllowance {
			t.Fatalf("after %d Start/Stop rounds %d goroutines remain above the baseline of %d (allowance %d): a loop is still waiting on a stopped timer",
				rounds, after-baseline, baseline, goroutineAllowance)
		}
	})
}
