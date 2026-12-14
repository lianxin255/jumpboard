package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite" // the driver the store opens databases with

	"github.com/lianxin255/jumpboard/internal/model"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.EnsureLocalHost(); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureWorkspaces(); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestReplaceAllMappingsKeepsSnapshotHistory locks in that replacing the
// rules — what both an import and a rollback do — leaves the snapshots
// where they are. A rollback used to erase the whole history on its way
// in, which is the opposite of what a history is for.
func TestReplaceAllMappingsKeepsSnapshotHistory(t *testing.T) {
	s := open(t)
	if _, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
		Name: "old", Protocol: model.TCP, ListenPort: 9000,
		UpstreamHost: "10.0.0.5", UpstreamPort: 3306, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSnapshot("server { }", "apply"); err != nil {
		t.Fatal(err)
	}

	if err := s.ReplaceAllMappings(DefaultWorkspaceID, []model.Mapping{{
		Name: "new", Protocol: model.TCP, ListenPort: 9001,
		UpstreamHost: "10.0.0.6", UpstreamPort: 3306, Enabled: true,
	}}); err != nil {
		t.Fatal(err)
	}

	snaps, err := s.ListSnapshots(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 || snaps[0].Reason != "apply" {
		t.Fatalf("the snapshot should have survived the replace: %+v", snaps)
	}
	list, err := s.ListMappings(DefaultWorkspaceID)
	if err != nil || len(list) != 1 || list[0].Name != "new" {
		t.Fatalf("the rules should have been replaced: %+v %v", list, err)
	}
}

func TestMappingCRUD(t *testing.T) {
	s := open(t)
	created, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
		Name: "mysql", Protocol: model.TCP, ListenPort: 9000,
		UpstreamHost: "10.0.0.5", UpstreamPort: 3306, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.SortOrder != 0 {
		t.Fatalf("bad create result: %+v", created)
	}
	list, err := s.ListMappings(DefaultWorkspaceID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if list[0].Name != "mysql" || !list[0].Enabled || list[0].Protocol != model.TCP {
		t.Fatalf("roundtrip mismatch: %+v", list[0])
	}

	created.Name = "mysql-renamed"
	created.ListenPort = 9100
	if err := s.UpdateMapping(created); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMapping(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "mysql-renamed" || got.ListenPort != 9100 {
		t.Fatalf("update did not stick: %+v", got)
	}

	if err := s.SetMappingEnabled(created.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMapping(created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMapping(created.ID); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestEnabledFilter(t *testing.T) {
	s := open(t)
	for _, m := range []model.Mapping{
		{Name: "a", Protocol: model.TCP, ListenPort: 1, UpstreamHost: "h", UpstreamPort: 1, Enabled: true},
		{Name: "b", Protocol: model.TCP, ListenPort: 2, UpstreamHost: "h", UpstreamPort: 1, Enabled: false},
	} {
		if _, err := s.CreateMapping(DefaultWorkspaceID, m); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := s.ListMappings(DefaultWorkspaceID)
	enabled, _ := s.ListEnabledMappings(DefaultWorkspaceID)
	if len(all) != 2 || len(enabled) != 1 || enabled[0].Name != "a" {
		t.Fatalf("all=%d enabled=%d", len(all), len(enabled))
	}
}

func TestSettings(t *testing.T) {
	s := open(t)
	if got := s.Setting(SettingTheme, "system"); got != "system" {
		t.Fatalf("default: %q", got)
	}
	if err := s.SetSetting(SettingTheme, "dark"); err != nil {
		t.Fatal(err)
	}
	if got := s.Setting(SettingTheme, "system"); got != "dark" {
		t.Fatalf("after set: %q", got)
	}
	if s.WhitelistOn() {
		t.Fatal("whitelist should default off")
	}
	if err := s.SetWhitelistOn(true); err != nil {
		t.Fatal(err)
	}
	if !s.WhitelistOn() {
		t.Fatal("whitelist should be on")
	}
}

func TestSnapshotsSameMillisecondStayNewestFirst(t *testing.T) {
	s := open(t)
	frozen := int64(1_700_000_000_000)
	prev := nowMillis
	nowMillis = func() int64 { return frozen }
	t.Cleanup(func() { nowMillis = prev })

	var newest []model.Snapshot
	for _, content := range []string{"v1", "conf", "conf", "v2", "conf"} {
		if err := s.AddSnapshot(content, "reload"); err != nil {
			t.Fatal(err)
		}
		sn := model.Snapshot{Content: content, Reason: "reload", CreatedAt: frozen}
		if err := s.db.QueryRow("SELECT id FROM config_snapshots WHERE rowid = last_insert_rowid()").Scan(&sn.ID); err != nil {
			t.Fatal(err)
		}
		newest = append(newest, sn)
	}
	slices.Reverse(newest)
	for _, keep := range []int{6, 5, 4, 3, 2, 2, 1, 0} {
		if err := s.TrimSnapshots(keep); err != nil {
			t.Fatal(err)
		}
		newest = newest[:min(keep, len(newest))]
		got, err := s.ListSnapshots(-1)
		if err != nil || !slices.Equal(got, newest) {
			t.Fatalf("保留 %d 条后得到 %+v，期望 %+v，读取错误 %v", keep, got, newest, err)
		}
	}
}

func TestSnapshotsTrim(t *testing.T) {
	s := open(t)
	for i := 0; i < 5; i++ {
		if err := s.AddSnapshot("conf", "reload"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.TrimSnapshots(3); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListSnapshots(10)
	if len(list) != 3 {
		t.Fatalf("trim left %d", len(list))
	}
}

func TestWhitelistAndWipe(t *testing.T) {
	s := open(t)
	e, err := s.AddWhitelist("192.168.1.0/24", "lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetWhitelistEnabled(e.ID, false); err != nil {
		t.Fatal(err)
	}
	ips, _ := s.EnabledWhitelistIPs()
	if len(ips) != 0 {
		t.Fatalf("disabled entry still enabled: %v", ips)
	}
	if _, err := s.AddWhitelist("10.0.0.1", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Wipe(); err != nil {
		t.Fatal(err)
	}
	after, _ := s.ListWhitelist()
	if len(after) != 0 {
		t.Fatalf("wipe left %d entries", len(after))
	}
}

// TestMappingGroupRoundtrip checks the optional group label through every
// write path: created with one, updated to another, and created without
// one — which must read back as the empty string, not NULL.
func TestMappingGroupRoundtrip(t *testing.T) {
	s := open(t)
	created, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
		Name: "mysql", Group: "数据库", Protocol: model.TCP, ListenPort: 9000,
		UpstreamHost: "10.0.0.5", UpstreamPort: 3306, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.ListMappings(DefaultWorkspaceID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if list[0].Group != "数据库" {
		t.Fatalf("group after create: %q", list[0].Group)
	}

	created.Group = "内网"
	if err := s.UpdateMapping(created); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMapping(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Group != "内网" {
		t.Fatalf("group after update: %q", got.Group)
	}

	bare, err := s.CreateMapping(DefaultWorkspaceID, model.Mapping{
		Name: "bare", Protocol: model.TCP, ListenPort: 9001,
		UpstreamHost: "10.0.0.5", UpstreamPort: 3306, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	bareGot, err := s.GetMapping(bare.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bareGot.Group != "" {
		t.Fatalf("mapping without a group read back %q, want \"\"", bareGot.Group)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.db")
	for i := 0; i < 3; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		s.Close()
	}
	// A reopened database must still carry every column migrate adds —
	// including group_name, which only the ALTER path ever creates.
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cols, err := s.tableColumns("mappings")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"proxy_mode", "health_check_expected_status", "group_name"} {
		if !cols[name] {
			t.Errorf("mappings.%s missing after reopen", name)
		}
	}
}

// ddlFromSchema cuts one CREATE TABLE out of the package schema, so a test
// that builds a database in the shape an earlier version wrote stays in
// sync with the real DDL instead of copying it.
func ddlFromSchema(t *testing.T, table string) string {
	t.Helper()
	needle := "CREATE TABLE IF NOT EXISTS " + table + " ("
	start := strings.Index(schema, needle)
	if start < 0 {
		t.Fatalf("%s DDL not found in schema", table)
	}
	end := strings.Index(schema[start:], "\n);")
	if end < 0 {
		t.Fatalf("%s DDL unterminated", table)
	}
	return schema[start : start+end+len("\n);")]
}

// TestMigrationsUpgradePreWorkspacesDatabase opens a database that only an
// earlier version could have written: mappings without a workspace column,
// and no workspaces table at all. Opening it must leave every pre-existing
// rule in the 默认 scene and hand the app a scene to be active, which is
// the whole reason the migration and EnsureWorkspaces exist.
func TestMigrationsUpgradePreWorkspacesDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		ddlFromSchema(t, "hosts"),
		ddlFromSchema(t, "mappings"),
		ddlFromSchema(t, "app_settings"),
	} {
		if _, err := legacy.Exec(ddl); err != nil {
			t.Fatalf("building the legacy schema: %v", err)
		}
	}
	// A rule as an older build wrote it: no workspace_id, and no
	// workspaces table to be active in.
	if _, err := legacy.Exec(
		`INSERT INTO hosts (id, name, type, is_default, created_at) VALUES ('h1', '本机', 'local', 1, 1)`); err != nil {
		t.Fatalf("host row: %v", err)
	}
	if _, err := legacy.Exec(
		`INSERT INTO mappings (id, host_id, name, enabled, protocol, listen_port,
		 upstream_host, upstream_port, health_status, created_at, updated_at)
		 VALUES ('m1', 'h1', '旧规则', 1, 'tcp', 9100, '10.0.0.1', 3306, 'unknown', 1, 1)`); err != nil {
		t.Fatalf("mapping row: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("opening the legacy database: %v", err)
	}
	defer s.Close()
	cols, err := s.tableColumns("mappings")
	if err != nil {
		t.Fatal(err)
	}
	if !cols["workspace_id"] {
		t.Error("mappings.workspace_id missing after migrating the legacy database")
	}
	if err := s.EnsureWorkspaces(); err != nil {
		t.Fatal(err)
	}
	if got := s.ActiveWorkspace(); got != DefaultWorkspaceID {
		t.Errorf("active workspace = %q, want %q", got, DefaultWorkspaceID)
	}
	ms, err := s.ListMappings(DefaultWorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Name != "旧规则" {
		t.Errorf("the legacy rule should live in 默认: %+v %v", ms, err)
	}
	// The index that serves the workspace query survived the ALTER: the
	// query it accelerates still answers.
	if err := s.db.QueryRow(
		`SELECT name FROM mappings WHERE workspace_id = ?`, DefaultWorkspaceID).Scan(new(string)); err != nil {
		t.Errorf("querying by workspace_id after migration: %v", err)
	}
}

// TestMigrationsRollBackWhenAStatementFails makes the migration fail
// after its schema has already created tables. The old database holds a
// view named config_snapshots: the mappings table and its index are
// created, then CREATE INDEX on that view fails. Everything the
// transaction created before that point has to disappear with the
// rollback.
func TestMigrationsRollBackWhenAStatementFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(ddlFromSchema(t, "hosts")); err != nil {
		t.Fatalf("building the legacy schema: %v", err)
	}
	if _, err := legacy.Exec(`CREATE VIEW config_snapshots AS SELECT 'i' AS id, 'h' AS host_id, 'c' AS content, 'r' AS reason, 1 AS created_at`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err == nil {
		s.Close()
		t.Fatal("opening a database whose migration must fail succeeded")
	}
	if !strings.Contains(err.Error(), "creating the schema") || !strings.Contains(err.Error(), "views may not be indexed") {
		t.Fatalf("the migration failed somewhere other than the expected statement: %v", err)
	}

	// The mappings table and its index were created inside the failed
	// transaction and must be gone; the view is exactly what the old
	// database held.
	after, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()
	for _, object := range []string{"mappings", "idx_mappings_host", "app_settings", "workspaces", "ai_chat_turns", "ai_chat_drafts", "ai_chat_sessions"} {
		var name string
		err := after.QueryRow(`SELECT name FROM sqlite_master WHERE name = ?`, object).Scan(&name)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%s survived the rolled-back migration (err=%v)", object, err)
		}
	}
	var columns int
	if err := after.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('config_snapshots')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 5 {
		t.Errorf("config_snapshots has %d columns after the rolled-back migration, want the view's 5", columns)
	}

	// With the obstacle gone, the same database migrates on the next open.
	if err := after.Close(); err != nil {
		t.Fatal(err)
	}
	fixed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixed.Exec(`DROP VIEW config_snapshots`); err != nil {
		t.Fatal(err)
	}
	if err := fixed.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatalf("opening the database again after the failed migration: %v", err)
	}
	defer s.Close()
	cols, err := s.tableColumns("mappings")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"id", "proxy_mode", "workspace_id"} {
		if !cols[name] {
			t.Errorf("mappings.%s missing after the retry", name)
		}
	}
}
