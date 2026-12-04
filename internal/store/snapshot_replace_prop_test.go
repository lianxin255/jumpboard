package store

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// openProp opens a store with its scenes ready, for the properties that
// work on rules rather than on snapshots.
func openProp(t *rapid.T) *Store {
	t.Helper()
	s := openPropDB(t)
	if err := s.EnsureWorkspaces(); err != nil {
		t.Fatalf("ensuring the workspaces: %v", err)
	}
	return s
}

// getSnapContent reads one snapshot by content without going through the
// ordering under test.
func getSnapContent(t rapid.TB, s *Store, content string) (model.Snapshot, bool) {
	t.Helper()
	var sn model.Snapshot
	err := s.db.QueryRow(`SELECT id, content, reason, created_at FROM config_snapshots WHERE content = ?`, content).
		Scan(&sn.ID, &sn.Content, &sn.Reason, &sn.CreatedAt)
	if err != nil {
		return model.Snapshot{}, false
	}
	return sn, true
}

// Snapshots are the history of the rules, not part of them: replacing
// the rules must leave every snapshot exactly as it was.
func TestPropReplacingTheRulesKeepsEverySnapshot(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		stamps := drawStamps(t)
		seedSnapshots(t, s, stamps)

		ms := make([]model.Mapping, rapid.IntRange(0, 5).Draw(t, "rules"))
		for i := range ms {
			ms[i] = model.Mapping{
				Name:         fmt.Sprintf("rule-%d", i),
				Protocol:     model.TCP,
				ListenPort:   9000 + i,
				UpstreamHost: "10.0.0.1",
				UpstreamPort: 22,
				Enabled:      true,
			}
		}
		if err := s.ReplaceAllMappings(DefaultWorkspaceID, ms); err != nil {
			t.Fatalf("replacing the rules: %v", err)
		}

		got, err := s.ListSnapshots(len(stamps))
		if err != nil {
			t.Fatalf("listing snapshots: %v", err)
		}
		if !sameStrings(contents(got), wantOrder(stamps)) {
			t.Fatalf("snapshots after replace = %v, want %v", contents(got), wantOrder(stamps))
		}
		for _, st := range stamps {
			sn, ok := getSnapContent(t, s, st.content)
			if !ok {
				t.Fatalf("snapshot %q was dropped by a replace", st.content)
			}
			if sn.CreatedAt != st.at || sn.Reason != "prop" {
				t.Fatalf("snapshot %q changed: %+v", st.content, sn)
			}
		}
	})
}

func TestPropReplacingOneSceneLeavesTheOthersAlone(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		other, err := s.CreateWorkspace("other")
		if err != nil {
			t.Fatalf("creating the other scene: %v", err)
		}
		mine := make([]model.Mapping, rapid.IntRange(0, 4).Draw(t, "mine"))
		for i := range mine {
			created, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
				Name: fmt.Sprintf("mine-%d", i), Protocol: model.TCP,
				ListenPort: 8000 + i, UpstreamHost: "10.0.0.1", UpstreamPort: 22,
			})
			if err != nil {
				t.Fatalf("creating a rule in the default scene: %v", err)
			}
			mine[i] = created
		}
		theirs := make([]model.Mapping, rapid.IntRange(1, 4).Draw(t, "theirs"))
		for i := range theirs {
			created, err := s.CreateMapping(other.ID, model.Mapping{
				Name: fmt.Sprintf("theirs-%d", i), Protocol: model.TCP,
				ListenPort: 7000 + i, UpstreamHost: "10.0.0.2", UpstreamPort: 23,
			})
			if err != nil {
				t.Fatalf("creating a rule in the other scene: %v", err)
			}
			theirs[i] = created
		}

		if err := s.ReplaceAllMappings(DefaultWorkspaceID, nil); err != nil {
			t.Fatalf("replacing the default scene: %v", err)
		}
		gone, err := s.ListMappings(DefaultWorkspaceID)
		if err != nil {
			t.Fatalf("listing the default scene: %v", err)
		}
		if len(gone) != 0 {
			t.Fatalf("the default scene still has %d rules after a replace with none", len(gone))
		}
		kept, err := s.ListMappings(other.ID)
		if err != nil {
			t.Fatalf("listing the other scene: %v", err)
		}
		if len(kept) != len(theirs) {
			t.Fatalf("the other scene has %d rules, want %d", len(kept), len(theirs))
		}
		for i, m := range kept {
			if m != theirs[i] {
				t.Fatalf("the other scene's rule %d changed:\n got  %+v\n want %+v", i, m, theirs[i])
			}
		}
	})
}

// drawRule is a rule with every column filled in with a value of its
// own, so that a column written into the wrong place shows up as a
// different rule rather than as an empty one.
func drawRule(t *rapid.T, i int) model.Mapping {
	t.Helper()
	return model.Mapping{
		ID:                      fmt.Sprintf("rule-%d", i),
		Name:                    rapid.StringN(1, 12, 24).Draw(t, "name"),
		Group:                   rapid.StringN(0, 12, 24).Draw(t, "group"),
		Enabled:                 rapid.Bool().Draw(t, "enabled"),
		Protocol:                rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP, model.HTTP, model.HTTPS}).Draw(t, "protocol"),
		ListenPort:              rapid.IntRange(1, 65535).Draw(t, "listen port"),
		ServerNames:             rapid.StringN(0, 12, 24).Draw(t, "server names"),
		ListenPath:              rapid.StringN(0, 12, 24).Draw(t, "listen path"),
		UpstreamHost:            rapid.StringN(1, 12, 24).Draw(t, "upstream host"),
		UpstreamPort:            rapid.IntRange(1, 65535).Draw(t, "upstream port"),
		TLSCertPath:             rapid.StringN(0, 12, 24).Draw(t, "cert"),
		TLSKeyPath:              rapid.StringN(0, 12, 24).Draw(t, "key"),
		RedirectHTTP:            rapid.Bool().Draw(t, "redirect"),
		ExtraDirectives:         rapid.StringN(0, 12, 24).Draw(t, "extra directives"),
		ProxyMode:               rapid.SampledFrom([]model.ProxyMode{model.ProxyStandard, model.ProxyMinimal, model.ProxyCustom}).Draw(t, "proxy mode"),
		ProxyHeaders:            rapid.StringN(0, 12, 24).Draw(t, "proxy headers"),
		ProxyPassURL:            rapid.StringN(0, 12, 24).Draw(t, "proxy pass url"),
		HealthCheckEnabled:      rapid.Bool().Draw(t, "health check"),
		HealthCheckIntervalSec:  rapid.IntRange(5, 3600).Draw(t, "interval"),
		HealthCheckTargetPath:   rapid.StringN(0, 12, 24).Draw(t, "health path"),
		HealthCheckExpectedCode: rapid.IntRange(100, 599).Draw(t, "expected status"),
		CreatedAt:               rapid.Int64Range(1, 1_700_000_000_000).Draw(t, "created at"),
	}
}

// A replace is how an import and a rollback write rules, so every column
// of every rule must come back as it was written: the rules that came
// out are the rules that were put in, in the order they were put in.
func TestPropReplacedRulesComeBackAsWritten(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		ms := make([]model.Mapping, rapid.IntRange(0, 6).Draw(t, "rules"))
		for i := range ms {
			ms[i] = drawRule(t, i)
		}
		before := nowMillis()
		if err := s.ReplaceAllMappings(DefaultWorkspaceID, ms); err != nil {
			t.Fatalf("replacing the rules: %v", err)
		}
		got, err := s.ListMappings(DefaultWorkspaceID)
		if err != nil {
			t.Fatalf("listing the rules: %v", err)
		}
		if len(got) != len(ms) {
			t.Fatalf("got %d rules, want %d", len(got), len(ms))
		}
		for i := range ms {
			// A replace places the rules itself and has never checked
			// them, so the health columns are not its to keep.
			want := ms[i]
			want.SortOrder = i
			want.HealthStatus = model.HealthUnknown
			want.LastCheckedAt = 0
			if got[i].UpdatedAt < before {
				t.Fatalf("rule %d was last updated at %d, before the replace at %d", i, got[i].UpdatedAt, before)
			}
			want.UpdatedAt = got[i].UpdatedAt
			if got[i] != want {
				t.Fatalf("rule %d came back as\n got  %+v\n want %+v", i, got[i], want)
			}
		}
	})
}
