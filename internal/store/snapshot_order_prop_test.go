package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// openPropDB opens a bare store for one rapid draw: rapid's T has no
// TempDir, so the directory is made by hand and released with Cleanup.
func openPropDB(t *rapid.T) *Store {
	t.Helper()
	dir, err := os.MkdirTemp("", "jumpboard-prop-")
	if err != nil {
		t.Fatalf("making a temp dir: %v", err)
	}
	s, err := Open(filepath.Join(dir, "data.db"))
	if err != nil {
		t.Fatalf("opening the store: %v", err)
	}
	t.Cleanup(func() {
		s.Close()
		os.RemoveAll(dir)
	})
	if err := s.EnsureLocalHost(); err != nil {
		t.Fatalf("ensuring the local host: %v", err)
	}
	return s
}

type stamped struct {
	content string
	at      int64
	seq     int
}

// seedSnapshots writes every stamp as a snapshot with exactly that
// created_at, in the order given. The timestamp is set with SQL rather
// than a replaced clock, so the test pins the ordering rule itself and
// not the way a timestamp happens to be produced.
func seedSnapshots(t rapid.TB, s *Store, stamps []stamped) {
	t.Helper()
	for _, st := range stamps {
		if err := s.AddSnapshot(st.content, "prop"); err != nil {
			t.Fatalf("adding snapshot %q: %v", st.content, err)
		}
		if _, err := s.db.Exec(`UPDATE config_snapshots SET created_at = ? WHERE content = ?`, st.at, st.content); err != nil {
			t.Fatalf("stamping snapshot %q: %v", st.content, err)
		}
	}
}

// wantOrder is the order the product promises: newest first, and among
// snapshots sharing a millisecond the one written later comes first.
func wantOrder(stamps []stamped) []string {
	sorted := append([]stamped(nil), stamps...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].at != sorted[j].at {
			return sorted[i].at > sorted[j].at
		}
		return sorted[i].seq > sorted[j].seq
	})
	out := make([]string, len(sorted))
	for i, st := range sorted {
		out[i] = st.content
	}
	return out
}

func contents(snaps []model.Snapshot) []string {
	out := make([]string, len(snaps))
	for i, sn := range snaps {
		out[i] = sn.Content
	}
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// drawStamps builds stamps that deliberately collide: few distinct
// milliseconds for many snapshots, and insertion order unrelated to time.
func drawStamps(t *rapid.T) []stamped {
	n := rapid.IntRange(1, 24).Draw(t, "count")
	span := int64(rapid.IntRange(0, 4).Draw(t, "span"))
	base := int64(1_700_000_000_000)
	stamps := make([]stamped, n)
	for i := range stamps {
		stamps[i] = stamped{
			content: fmt.Sprintf("conf-%d", i),
			at:      base + int64(rapid.IntRange(0, int(span)).Draw(t, "ms")),
			seq:     i,
		}
	}
	return stamps
}

func TestPropSnapshotsComeBackNewestFirstWithTiesBrokenByInsertion(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openPropDB(t)
		stamps := drawStamps(t)
		seedSnapshots(t, s, stamps)

		got, err := s.ListSnapshots(len(stamps))
		if err != nil {
			t.Fatalf("listing snapshots: %v", err)
		}
		want := wantOrder(stamps)
		if !sameStrings(contents(got), want) {
			t.Fatalf("order = %v, want %v", contents(got), want)
		}
	})
}

func TestPropTrimSnapshotsKeepsExactlyTheNewest(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openPropDB(t)
		stamps := drawStamps(t)
		seedSnapshots(t, s, stamps)
		keep := rapid.IntRange(0, len(stamps)+2).Draw(t, "keep")

		if err := s.TrimSnapshots(keep); err != nil {
			t.Fatalf("trimming to %d: %v", keep, err)
		}
		got, err := s.ListSnapshots(len(stamps) + 2)
		if err != nil {
			t.Fatalf("listing after trim: %v", err)
		}
		want := wantOrder(stamps)
		if keep < len(want) {
			want = want[:keep]
		}
		if !sameStrings(contents(got), want) {
			t.Fatalf("after trimming to %d of %d: %v, want %v", keep, len(stamps), contents(got), want)
		}
	})
}
