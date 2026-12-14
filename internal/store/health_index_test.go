package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite" // the driver the store opens databases with

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// queryPlan is how SQLite says it will answer query.
func queryPlan(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatalf("planning %s: %v", query, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var node, parent, unused int
		var detail string
		if err := rows.Scan(&node, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// TestOpenIndexesTheHealthCheckQuestion: a database written by a version
// before the index reaches Open without it. From then on "does this scene
// have a rule to check" is one lookup in idx_mappings_health_workspace,
// whatever the rule table holds. Without the index the same question walks
// every enabled rule of the scene on every health pass, which is what made
// a pass over a scene of 20,000 unchecked rules take 70 ms.
//
// The production change that fails it: leaving the CREATE INDEX out of
// migrate, so a database that never had the index never gets it.
func TestOpenIndexesTheHealthCheckQuestion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// The shape a database written before the index has.
	bare, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bare.Exec(`DROP INDEX IF EXISTS idx_mappings_health_workspace`); err != nil {
		t.Fatal(err)
	}
	if err := bare.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatalf("opening the database an earlier version wrote: %v", err)
	}
	defer s.Close()
	plan := queryPlan(t, s, healthMappings+mappingOrder, DefaultWorkspaceID)
	if !strings.Contains(plan, "USING INDEX idx_mappings_health_workspace") {
		t.Fatalf("the health-check question is answered without its index; the plan:\n%s", plan)
	}
}

// TestPropHealthListIsTheEnabledRulesWithACheck: 对任意两个场景、每个场景
// 任意 0..5 条规则，每条随机启用或停用、随机开或不开探测、随机可读或不
// 可读。某个场景的探测列表恰好是它启用的、开了探测的规则，按显示顺序；
// 没有这样一条规则时列表为空；有这样一条规则、同时有一条启用的规则读
// 不出来时，整次列表报错。另一个场景的规则不影响这一次的结果。
//
// 会让它失败的生产代码改动：去掉 EXISTS 预检（没有探测的场景也去读启
// 用规则，读不出来的那条就让一次本该为空的列表报错）；把预检改窄（开了
// 探测的场景被当成没有探测，列表漏掉规则）。
func TestPropHealthListIsTheEnabledRulesWithACheck(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp(root, "case")
		if err != nil {
			t.Fatalf("make a database directory: %v", err)
		}
		s, err := Open(filepath.Join(dir, "data.db"))
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if err := s.EnsureLocalHost(); err != nil {
			t.Fatalf("local host: %v", err)
		}
		if err := s.EnsureWorkspaces(); err != nil {
			t.Fatalf("scenes: %v", err)
		}
		other, err := s.CreateWorkspace("另一个场景")
		if err != nil {
			t.Fatalf("second scene: %v", err)
		}

		type rule struct {
			id             string
			enabled, check bool
			unreadable     bool
		}
		for _, ws := range []string{DefaultWorkspaceID, other.ID} {
			var rules []rule
			count := rapid.IntRange(0, 5).Draw(t, "rules in "+ws)
			for i := 0; i < count; i++ {
				r := rule{
					enabled:    rapid.Bool().Draw(t, "enabled"),
					check:      rapid.Bool().Draw(t, "health check"),
					unreadable: rapid.Bool().Draw(t, "unreadable"),
				}
				m, err := s.CreateMapping(ws, model.Mapping{
					Name: "rule " + ws + strconv.Itoa(i), Protocol: model.TCP,
					Enabled: r.enabled, HealthCheckEnabled: r.check,
				})
				if err != nil {
					t.Fatalf("create a rule in %s: %v", ws, err)
				}
				r.id = m.ID
				if r.unreadable {
					// A value no build wrote: the column decodes as an int.
					if _, err := s.db.Exec(`UPDATE mappings SET health_check_interval_sec = 'not a number' WHERE id = ?`, m.ID); err != nil {
						t.Fatalf("make a rule unreadable: %v", err)
					}
				}
				// Display order is sort_order, then created_at. Both are set
				// here so that two rules created in the same millisecond
				// still have the order this sample lists them in.
				if _, err := s.db.Exec(`UPDATE mappings SET sort_order = ?, created_at = ? WHERE id = ?`, i, i, m.ID); err != nil {
					t.Fatalf("order a rule: %v", err)
				}
				rules = append(rules, r)
			}

			var want []string
			aCheck, anUnreadable := false, false
			for _, r := range rules {
				if !r.enabled {
					continue
				}
				anUnreadable = anUnreadable || r.unreadable
				if r.check {
					aCheck = true
					want = append(want, r.id)
				}
			}
			rows, err := s.ListHealthCheckMappings(ws)
			switch {
			case !aCheck:
				if err != nil || len(rows) != 0 {
					t.Fatalf("scene %s has no rule to check, yet its list is %d rules with err %v", ws, len(rows), err)
				}
			case anUnreadable:
				if err == nil || len(rows) != 0 {
					t.Fatalf("scene %s has a rule to check and an enabled rule that cannot be read, yet its list is %d rules with err %v", ws, len(rows), err)
				}
			default:
				if err != nil {
					t.Fatalf("scene %s: %v", ws, err)
				}
				var got []string
				for _, m := range rows {
					got = append(got, m.ID)
				}
				if strings.Join(got, ",") != strings.Join(want, ",") {
					t.Fatalf("scene %s lists rules %v, want %v", ws, got, want)
				}
			}
		}
	})
}
