package app

import (
	"strconv"
	"testing"
	"testing/synctest"
)

// TestPropCloseRefusesWorkThatArrivesAfterIt pins the exit gate: once
// Close has begun, no background action may start. A task accepted after
// the wait group was waited for would run against a closed store and its
// writes would land nowhere.
func TestPropCloseRefusesWorkThatArrivesAfterIt(t *testing.T) {
	for actions := 1; actions <= 3; actions++ {
		t.Run(strconv.Itoa(actions), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := formApp(t)
				a.Close()
				for range actions {
					a.RunAction("late", func() error {
						t.Error("退出后仍执行了后台任务")
						return nil
					})
				}
			})
		})
	}
}
