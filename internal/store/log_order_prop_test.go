package store

import (
	"slices"
	"testing"

	"pgregory.net/rapid"
)

func TestPropLogWindowAndTrimAgreeOnNewest(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openPropDB(t)
		var stamps []stamped
		if !rapid.Bool().Draw(t, "empty") {
			stamps = drawStamps(t)
		}
		hosts := []any{nil, "", "local", "旧主机"}
		for _, st := range stamps {
			host := hosts[rapid.IntRange(0, len(hosts)-1).Draw(t, "host")]
			if _, err := s.db.Exec(`INSERT INTO app_logs(id, host_id, level, source, message, timestamp)
				VALUES (?, ?, 'info', 'app', ?, ?)`, st.content, host, st.content, st.at); err != nil {
				t.Fatal(err)
			}
		}
		keep := rapid.IntRange(-2, len(stamps)+2).Draw(t, "keep")
		want := wantOrder(stamps)
		if keep >= 0 && keep < len(want) {
			want = want[:keep]
		}
		checkWindow := func(limit int) {
			entries, err := s.ListLogs(limit)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(entries))
			for i, entry := range entries {
				got[i] = entry.Message
			}
			if !slices.Equal(got, want) {
				t.Fatalf("keep=%d limit=%d: got %v, want %v", keep, limit, got, want)
			}
		}
		checkWindow(keep)
		if err := s.TrimLogs(keep); err != nil {
			t.Fatal(err)
		}
		checkWindow(-1)
	})
}
