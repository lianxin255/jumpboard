package app

import (
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/services"
)

// 无论有多少次点击因忙碌而被拒绝，退出都要等已接受的任务执行完。
func TestPropCloseWaitsForAcceptedAction(t *testing.T) {
	for refused := 0; refused <= 4; refused++ {
		t.Run(strconv.Itoa(refused), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := &App{Eng: engine.NewLocal(), Check: &services.Checker{}}
				started, release := make(chan struct{}), make(chan struct{})
				a.RunAction("apply", func() error {
					close(started)
					<-release
					return nil
				})
				<-started
				for range refused {
					a.RunAction("save", func() error {
						t.Error("second action started while apply was busy")
						return nil
					})
				}
				closed := make(chan struct{})
				go func() {
					a.Close()
					close(closed)
				}()
				synctest.Wait()
				select {
				case <-closed:
					t.Error("Close returned while accepted action was blocked")
				default:
				}
				close(release)
				<-closed
			})
		})
	}
}
