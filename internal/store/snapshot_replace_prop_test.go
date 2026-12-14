package store

import (
	"fmt"
	"slices"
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

// Snapshots are the history of the rules, not part of them: replacing
// the rules must leave every snapshot exactly as it was.
func TestPropReplacingTheRulesKeepsEverySnapshot(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		before := seedSnapshots(t, s)
		ms := drawRules(t, rapid.IntRange(0, 5).Draw(t, "rules"))
		if err := s.ReplaceAllMappings(DefaultWorkspaceID, ms); err != nil {
			t.Fatalf("replacing the rules: %v", err)
		}

		after, err := s.ListSnapshots(-1)
		if err != nil || !slices.Equal(before, after) {
			t.Fatalf("替换规则改变了快照历史：原有 %+v，现有 %+v，读取错误 %v", before, after, err)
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
		create := func(ws, prefix string, count int) []model.Mapping {
			rows := make([]model.Mapping, count)
			for i := range rows {
				rule := drawRule(t, i)
				rule.ID = fmt.Sprintf("%s-%d", prefix, i)
				created, err := s.CreateMapping(ws, rule)
				if err != nil {
					t.Fatal(err)
				}
				rows[i] = created
			}
			return rows
		}
		create(DefaultWorkspaceID, "mine", rapid.IntRange(0, 4).Draw(t, "mine"))
		theirs := create(other.ID, "theirs", rapid.IntRange(1, 4).Draw(t, "theirs"))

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
		if !slices.Equal(kept, theirs) {
			t.Fatalf("替换影响了其他场景：实际 %+v，期望 %+v", kept, theirs)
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

func drawRules(t *rapid.T, count int) []model.Mapping {
	t.Helper()
	rows := make([]model.Mapping, count)
	for i := range rows {
		rows[i] = drawRule(t, i)
	}
	return rows
}

// A replace is how an import and a rollback write rules, so every column
// of every rule must come back as it was written: the rules that came
// out are the rules that were put in, in the order they were put in.
func TestPropReplacedRulesComeBackAsWritten(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		ms := drawRules(t, rapid.IntRange(0, 6).Draw(t, "rules"))
		for i := range ms {
			ms[i].SortOrder = len(ms) - i
			ms[i].HealthStatus = model.HealthHealthy
			ms[i].LastCheckedAt = ms[i].CreatedAt
			ms[i].UpdatedAt = ms[i].CreatedAt
		}
		before := nowMillis()
		if err := s.ReplaceAllMappings(DefaultWorkspaceID, ms); err != nil {
			t.Fatalf("replacing the rules: %v", err)
		}
		after := nowMillis()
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
			if got[i].UpdatedAt < before || got[i].UpdatedAt > after {
				t.Fatalf("规则 %d 的更新时间 %d 超出替换区间 [%d, %d]", i, got[i].UpdatedAt, before, after)
			}
			want.UpdatedAt = got[i].UpdatedAt
			if got[i] != want {
				t.Fatalf("rule %d came back as\n got  %+v\n want %+v", i, got[i], want)
			}
		}
	})
}

// An import or rollback must restore the original rows, including their
// identities and order, even if an insert fails after the delete succeeded.
func TestPropFailedReplacementRestoresOriginalRules(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		ws := DefaultWorkspaceID
		old := drawRules(t, rapid.IntRange(1, 5).Draw(t, "original rules"))
		if err := s.ReplaceAllMappings(ws, old); err != nil {
			t.Fatal(err)
		}
		before, err := s.ListMappings(ws)
		if err != nil {
			t.Fatal(err)
		}
		// A foreign row with the same primary key causes a real constraint
		// failure, without changing the schema or intercepting the write.
		other, err := s.CreateWorkspace("neighbour")
		if err != nil {
			t.Fatal(err)
		}
		foreign, err := s.CreateMapping(other.ID, model.Mapping{
			ID: "foreign", Name: "reserved id", Protocol: model.TCP, UpstreamHost: "localhost",
		})
		if err != nil {
			t.Fatal(err)
		}
		next := drawRules(t, rapid.IntRange(1, 12).Draw(t, "new rules"))
		at := rapid.IntRange(0, len(next)-1).Draw(t, "conflict position")
		next[at].ID = foreign.ID
		if err := s.ReplaceAllMappings(ws, next); err == nil {
			t.Fatal("replacement accepted an ID already used by another workspace")
		}
		after, err := s.ListMappings(ws)
		if err != nil || !slices.Equal(before, after) {
			t.Fatalf("failed replacement changed the original rules: before=%+v after=%+v error=%v", before, after, err)
		}
		kept, err := s.GetMappingIn(other.ID, foreign.ID)
		if err != nil || kept != foreign {
			t.Fatalf("foreign mapping changed: got=%+v want=%+v error=%v", kept, foreign, err)
		}
	})
}
