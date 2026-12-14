package app

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/paths"
	"pgregory.net/rapid"
)

// TestPropBusyUndoKeepsTheClickedOffer pins the retry contract after a batch
// switch. A click made while another background task runs must neither run
// the undo nor consume its button. Once the foreground task releases, that
// same button runs exactly once; repeated and stale clicks do nothing.
func TestPropBusyUndoKeepsTheClickedOffer(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		var runs atomic.Int32
		offer := &UndoAction{
			Label: "撤销",
			Run: func() error {
				runs.Add(1)
				return nil
			},
		}
		a.setStatusUndoable("已停用 1 条规则", offer)

		started, release := make(chan struct{}), make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		t.Cleanup(finish)
		a.RunAction("check", func() error {
			close(started)
			<-release
			return nil
		})
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("blocking task did not start")
		}

		a.undo(offer)
		if n := runs.Load(); n != 0 {
			t.Fatalf("busy click ran the undo %d times", n)
		}
		st, ok := a.Status()
		if !ok || st.Undo != offer || st.Text != refusedText("undo") {
			t.Fatalf("busy refusal did not preserve the clicked offer: %+v", st)
		}

		finish()
		a.bg.Wait()
		a.undo(offer)
		a.bg.Wait()
		if n := runs.Load(); n != 1 {
			t.Fatalf("retry ran the undo %d times, want 1", n)
		}

		for range rapid.IntRange(0, 3).Draw(t, "staleClicks") {
			a.undo(offer)
		}
		a.bg.Wait()
		if n := runs.Load(); n != 1 {
			t.Fatalf("a consumed button ran the undo %d times, want 1", n)
		}
	})
}

// TestPropUndoAdmissionIsAtomic pins the race between checking an undo offer
// and claiming the background slot. Several clicks on one offer, and a stale
// click after a newer offer replaces it, must never start a callback.
func TestPropUndoAdmissionIsAtomic(t *testing.T) {
	for clicks := 1; clicks <= 8; clicks++ {
		t.Run(strconv.Itoa(clicks), func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("JUMPBOARD_DATA_ROOT", root)
			t.Setenv("JUMPBOARD_NO_KEYCHAIN", "1")
			p, err := paths.Resolve()
			if err != nil {
				t.Fatal(err)
			}
			a, err := New(p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)
			var runs atomic.Int32
			offer := &UndoAction{
				Label: "撤销",
				Run: func() error {
					runs.Add(1)
					return nil
				},
			}
			a.setStatusUndoable("已停用 1 条规则", offer)

			var group sync.WaitGroup
			for range clicks {
				group.Go(func() { a.undo(offer) })
			}
			group.Wait()
			a.bg.Wait()
			if n := runs.Load(); n != 1 {
				t.Fatalf("%d simultaneous clicks ran the undo %d times", clicks, n)
			}

			newer := &UndoAction{Label: "撤销", Run: func() error { runs.Add(1); return nil }}
			a.setStatusUndoable("已启用 1 条规则", newer)
			a.undo(offer)
			a.bg.Wait()
			st, _ := a.Status()
			if runs.Load() != 1 || st.Undo != newer {
				t.Fatalf("stale click ran or consumed the newer offer: runs=%d status=%+v", runs.Load(), st)
			}
		})
	}
}
