package store

import (
	"errors"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

func TestPropBothSavePathsPersistEditableFields(t *testing.T) {
	for _, mode := range []string{"plain", "guarded"} {
		t.Run(mode, func(t *testing.T) {
			rapid.Check(t, func(t *rapid.T) {
				s := openProp(t)
				original, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
					Name: "original", Protocol: model.TCP, SortOrder: 7, LastCheckedAt: 123,
				})
				if err != nil {
					t.Fatal(err)
				}
				edit := model.Mapping{
					ID: original.ID, Name: "changed", Group: "group", Protocol: model.HTTPS,
					Enabled: rapid.Bool().Draw(t, "enabled"), RedirectHTTP: rapid.Bool().Draw(t, "redirect"),
					ListenPort: rapid.IntRange(1, 65535).Draw(t, "port"), ServerNames: "a.test", ListenPath: "/a",
					UpstreamHost: "up.test", UpstreamPort: 9000, TLSCertPath: "/cert", TLSKeyPath: "/key",
					ProxyMode: model.ProxyCustom, ProxyHeaders: "X-From test", ProxyPassURL: "http://up.test/a",
					ExtraDirectives: "proxy_timeout 1h;", HealthCheckEnabled: rapid.Bool().Draw(t, "check"),
					HealthCheckIntervalSec: 45, HealthCheckTargetPath: "/status", HealthCheckExpectedCode: 204,
				}
				save := s.UpdateMapping
				missing := ErrNotFound
				if mode == "guarded" {
					save = func(m model.Mapping) error { return s.UpdateMappingIfUnchanged(m, original) }
					missing = ErrConflict
				}
				// 旧时间戳让同一毫秒内的保存也能验证更新时间。
				if _, err := s.db.Exec(`UPDATE mappings SET updated_at = 1 WHERE id = ?`, original.ID); err != nil {
					t.Fatal(err)
				}
				if err := save(edit); err != nil {
					t.Fatal(err)
				}
				got, err := s.GetMapping(edit.ID)
				if err != nil {
					t.Fatal(err)
				}
				want := edit
				want.SortOrder, want.LastCheckedAt, want.HealthStatus = original.SortOrder, original.LastCheckedAt, original.HealthStatus
				want.CreatedAt, want.UpdatedAt = original.CreatedAt, got.UpdatedAt
				if got != want || got.UpdatedAt <= 1 {
					t.Fatalf("save/read mismatch: got %+v, want %+v", got, want)
				}
				edit.ID = "missing"
				if err := save(edit); !errors.Is(err, missing) {
					t.Fatalf("saving missing row: got %v, want %v", err, missing)
				}
			})
		})
	}
}
