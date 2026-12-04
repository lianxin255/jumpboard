package appt

import (
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/paths"
)

// TestCloseWaitsForBackgroundTask checks that Close does not return while
// a background action is still running. The action runs in its own
// goroutine, so the wait group has to be held by that goroutine and not by
// the call that started it.
func TestCloseWaitsForBackgroundTask(t *testing.T) {
	t.Setenv("JUMPBOARD_DATA_ROOT", t.TempDir())
	t.Setenv("JUMPBOARD_NO_KEYCHAIN", "1")
	p, err := paths.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(p)
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	a.RunAction("test", func() error {
		close(started)
		<-release
		return nil
	})
	<-started

	closed := make(chan struct{})
	go func() {
		a.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Error("Close returned while the background action was still running")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the background action finished")
	}
}
