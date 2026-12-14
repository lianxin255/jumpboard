package store

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// 在同一个数据库里交替写入两台主机的快照。即使正文重复，也只给刚插入的行设定时间。
func seedSnapshots(t *rapid.T, s *Store) []model.Snapshot {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO hosts (id, name, type, created_at) VALUES ('remote-test', '测试主机', 'remote', 0)`); err != nil {
		t.Fatal(err)
	}
	var want []model.Snapshot
	for i, st := range drawStamps(t) {
		host := []string{localHostID, "remote-test"}[i%2]
		sn := model.Snapshot{Content: fmt.Sprintf("conf-%d", i%3), Reason: "prop", CreatedAt: st.at}
		if err := s.AddSnapshot(sn.Content, sn.Reason); err != nil {
			t.Fatal(err)
		}
		err := s.db.QueryRow(`UPDATE config_snapshots SET host_id = ?, created_at = ?
			WHERE rowid = last_insert_rowid() RETURNING id`, host, sn.CreatedAt).Scan(&sn.ID)
		if err != nil || sn.ID == "" {
			t.Fatalf("读取刚写入的快照 ID：%q，错误 %v", sn.ID, err)
		}
		want = append(want, sn)
	}
	// 时间相同时，较晚插入的排在前面。
	slices.Reverse(want)
	slices.SortStableFunc(want, func(a, b model.Snapshot) int { return cmp.Compare(b.CreatedAt, a.CreatedAt) })
	return want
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
		order := seedSnapshots(t, s)
		for _, limit := range []int{-1, 0, 1, len(order), len(order) + 1, rapid.IntRange(0, len(order)).Draw(t, "limit")} {
			got, err := s.ListSnapshots(limit)
			if err != nil {
				t.Fatalf("listing with limit %d: %v", limit, err)
			}
			want := order
			if limit >= 0 && limit < len(order) {
				want = order[:limit]
			}
			if !slices.Equal(got, want) {
				t.Fatalf("limit %d: order = %v, want %v", limit, got, want)
			}
		}
	})
}

func TestPropTrimSnapshotsKeepsExactlyTheNewest(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openPropDB(t)
		order := seedSnapshots(t, s)
		keep := rapid.IntRange(0, len(order)+2).Draw(t, "keep")

		if err := s.TrimSnapshots(keep); err != nil {
			t.Fatalf("trimming to %d: %v", keep, err)
		}
		got, err := s.ListSnapshots(-1)
		if err != nil {
			t.Fatalf("listing after trim: %v", err)
		}
		want := order
		if keep < len(want) {
			want = want[:keep]
		}
		if !slices.Equal(got, want) {
			t.Fatalf("after trimming to %d of %d: %v, want %v", keep, len(order), got, want)
		}
	})
}
