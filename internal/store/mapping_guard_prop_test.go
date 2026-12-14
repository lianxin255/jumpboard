package store

import (
	"errors"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// nullableColumns are the columns a row from before a column existed
// stores as NULL. The guard must treat NULL and the zero value as the
// same thing.
var nullableColumns = []string{
	"listen_port", "server_names", "listen_path", "tls_cert_path", "tls_key_path",
	"extra_directives", "proxy_headers", "proxy_pass_url",
	"health_check_target_path", "health_check_expected_status",
}

func TestPropGuardAcceptsARowWhoseOptionalColumnsAreNull(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		nulls := rapid.Permutation(nullableColumns).Draw(t, "null columns")
		cut := rapid.IntRange(0, len(nulls)).Draw(t, "how many")
		nulls = nulls[:cut]

		// 列表读取会复用扫描变量；前一条规则的值不能带入旧数据的 NULL 列。
		if _, err := s.CreateMapping(DefaultWorkspaceID, drawRule(t, 0)); err != nil {
			t.Fatal(err)
		}

		created, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
			Name:         rapid.StringN(1, 12, 24).Draw(t, "name"),
			Group:        rapid.StringN(0, 12, 24).Draw(t, "group"),
			Protocol:     model.TCP,
			ListenPort:   9100,
			UpstreamHost: "10.0.0.1",
			UpstreamPort: 22,
			Enabled:      true,
		})
		if err != nil {
			t.Fatalf("creating the rule: %v", err)
		}
		if len(nulls) > 0 {
			set := ""
			for i, col := range nulls {
				if i > 0 {
					set += ", "
				}
				set += col + " = NULL"
			}
			if _, err := s.db.Exec(`UPDATE mappings SET `+set+` WHERE id = ?`, created.ID); err != nil {
				t.Fatalf("nulling %v: %v", nulls, err)
			}
		}

		original, err := s.GetMapping(created.ID)
		if err != nil {
			t.Fatalf("reading the rule back: %v", err)
		}
		list, err := s.ListMappings(DefaultWorkspaceID)
		if err != nil || len(list) != 2 || list[1] != original {
			t.Fatalf("list and single reads disagree for NULL columns %v: list=%+v original=%+v err=%v", nulls, list, original, err)
		}
		proposed := original
		proposed.Name = original.Name + "-edited"
		if err := s.UpdateMappingIfUnchanged(proposed, original); err != nil {
			t.Fatalf("the guard refused an unchanged rule with NULL in %v: %v", nulls, err)
		}
		after, err := s.GetMapping(created.ID)
		if err != nil {
			t.Fatalf("reading the rule after the edit: %v", err)
		}
		if after.Name != proposed.Name {
			t.Fatalf("name = %q, want %q", after.Name, proposed.Name)
		}
	})
}

// An edit that leaves the optional columns alone must go through; the
// guard compares the whole row, not just the columns being changed.
func TestPropGuardAcceptsAnEditThatOnlyTouchesOtherFields(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		created, err := s.CreateMapping(DefaultWorkspaceID, drawRule(t, 1))
		if err != nil {
			t.Fatalf("creating the rule: %v", err)
		}
		original, err := s.GetMapping(created.ID)
		if err != nil {
			t.Fatalf("reading the rule back: %v", err)
		}
		proposed := original
		proposed.Name = rapid.StringN(1, 16, 32).Draw(t, "new name")
		proposed.Enabled = !original.Enabled
		// 从读取到保存期间，健康检查可能已写入较新的探测结果。
		checkedAt := rapid.Int64Range(1, 2_000_000_000_000).Draw(t, "checked at")
		health := rapid.SampledFrom([]model.HealthStatus{model.HealthHealthy, model.HealthUnhealthy}).Draw(t, "probe result")
		if err := s.SetMappingHealth(created.ID, health, checkedAt); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateMappingIfUnchanged(proposed, original); err != nil {
			t.Fatalf("the guard refused an edit to name and enabled: %v", err)
		}
		after, err := s.GetMapping(created.ID)
		if err != nil {
			t.Fatalf("reading the rule after the edit: %v", err)
		}
		want := proposed
		want.HealthStatus, want.LastCheckedAt = health, checkedAt
		want.UpdatedAt = after.UpdatedAt // 保存时由数据库访问层写入。
		if after != want {
			t.Fatalf("guarded edit: got %+v, want %+v", after, want)
		}
	})
}

// guardColumn is one column the guard compares, with the value a user
// writing to it after the proposal leaves behind. Every value differs
// from what the proposal was built on.
type guardColumn struct {
	name    string
	changed func(model.Mapping) any
}

var guardColumns = []guardColumn{
	{"name", func(m model.Mapping) any { return m.Name + "-by the user" }},
	{"group_name", func(m model.Mapping) any { return m.Group + "-by the user" }},
	{"enabled", func(m model.Mapping) any { return boolInt(!m.Enabled) }},
	{"protocol", func(m model.Mapping) any { return string(model.TCP) }},
	{"listen_port", func(m model.Mapping) any { return m.ListenPort + 1 }},
	{"server_names", func(m model.Mapping) any { return "b.example.com" }},
	{"listen_path", func(m model.Mapping) any { return m.ListenPath + "2" }},
	{"upstream_host", func(m model.Mapping) any { return m.UpstreamHost + "9" }},
	{"upstream_port", func(m model.Mapping) any { return m.UpstreamPort + 1 }},
	{"tls_cert_path", func(m model.Mapping) any { return m.TLSCertPath + "2" }},
	{"tls_key_path", func(m model.Mapping) any { return m.TLSKeyPath + "2" }},
	{"redirect_http", func(m model.Mapping) any { return boolInt(!m.RedirectHTTP) }},
	{"extra_directives", func(m model.Mapping) any { return "client_max_body_size 20m;" }},
	{"proxy_mode", func(m model.Mapping) any { return string(model.ProxyMinimal) }},
	{"proxy_headers", func(m model.Mapping) any { return "proxy_set_header X-B 2;" }},
	{"proxy_pass_url", func(m model.Mapping) any { return "http://10.0.0.3:8080" }},
	{"health_check_enabled", func(m model.Mapping) any { return boolInt(!m.HealthCheckEnabled) }},
	{"health_check_interval_sec", func(m model.Mapping) any { return m.HealthCheckIntervalSec + 1 }},
	{"health_check_target_path", func(m model.Mapping) any { return m.HealthCheckTargetPath + "z" }},
	{"health_check_expected_status", func(m model.Mapping) any { return m.HealthCheckExpectedCode + 1 }},
}

// Every column the guard compares is a guard column: a change the user
// made to any one of them after the proposal must turn the proposal into
// a conflict, and the user's version must survive untouched.
func TestPropGuardRefusesWhenTheUserChangedOneColumn(t *testing.T) {
	for _, gc := range guardColumns {
		t.Run(gc.name, func(t *testing.T) {
			rapid.Check(t, func(t *rapid.T) {
				s := openProp(t)
				created, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
					Name:                    rapid.StringN(1, 12, 24).Draw(t, "name"),
					Group:                   rapid.StringN(0, 12, 24).Draw(t, "group"),
					Protocol:                model.HTTP,
					ListenPort:              9102,
					ServerNames:             "a.example.com",
					ListenPath:              "/api",
					UpstreamHost:            "10.0.0.1",
					UpstreamPort:            8080,
					TLSCertPath:             "/c.pem",
					TLSKeyPath:              "/k.pem",
					RedirectHTTP:            rapid.Bool().Draw(t, "redirect"),
					ExtraDirectives:         "client_max_body_size 10m;",
					ProxyMode:               model.ProxyCustom,
					ProxyHeaders:            "proxy_set_header X-A 1;",
					ProxyPassURL:            "http://10.0.0.2:8080",
					HealthCheckEnabled:      rapid.Bool().Draw(t, "health check"),
					HealthCheckIntervalSec:  rapid.IntRange(5, 3600).Draw(t, "interval"),
					HealthCheckTargetPath:   "/health",
					HealthCheckExpectedCode: 204,
				})
				if err != nil {
					t.Fatalf("creating the rule: %v", err)
				}
				original, err := s.GetMapping(created.ID)
				if err != nil {
					t.Fatalf("reading the rule back: %v", err)
				}

				var arg any = gc.changed(original)
				if _, err := s.db.Exec(`UPDATE mappings SET `+gc.name+` = ? WHERE id = ?`, arg, created.ID); err != nil {
					t.Fatalf("the user changing %s: %v", gc.name, err)
				}
				userValue, err := s.GetMapping(created.ID)
				if err != nil {
					t.Fatalf("reading the user's version: %v", err)
				}

				proposed := original
				proposed.Name = "from the AI"
				proposed.ListenPort = 9999
				err = s.UpdateMappingIfUnchanged(proposed, original)
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("after the user changed %s the guard returned %v, want a conflict", gc.name, err)
				}
				after, err := s.GetMapping(created.ID)
				if err != nil {
					t.Fatalf("reading the rule after the refused edit: %v", err)
				}
				if after != userValue {
					t.Fatalf("the refused edit changed the rule:\n got  %+v\n want %+v", after, userValue)
				}
			})
		})
	}
}
