// Package store keeps the app's data in SQLite. The schema is the one the
// Electron build wrote, so an existing data/data.db opens as it is.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"modernc.org/sqlite" // the pure-Go driver: no cgo, cross-compiles everywhere
)

// collectStrings reads a single text column in result order.
func collectStrings(rows *sql.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	var value string
	for rows.Next() {
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// Store is the app's database.
type Store struct {
	db *sql.DB
	// writeMu serializes writes: the driver is used with one connection,
	// and SQLite allows one writer anyway.
	writeMu sync.Mutex
	// stamp counts, for each set of rows the app copies, the statements
	// that could have changed it, whichever part of the app issued them. A
	// frame cache compares two readings of it instead of asking SQLite
	// whether its data is still current.
	stamp stampCounts
}

// Open opens or creates the database at path and runs the migrations.
func Open(path string) (*Store, error) {
	connector, err := sqlite.NewConnector(path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	s := &Store{}
	s.db = sql.OpenDB(writeCounting(connector, &s.stamp))
	// One connection keeps the pragmas above on every statement and
	// avoids SQLITE_BUSY between the pool's connections.
	s.db.SetMaxOpenConns(1)
	s.db.SetConnMaxLifetime(0)
	if _, err := s.db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		s.db.Close()
		return nil, fmt.Errorf("enabling WAL: %w", err)
	}
	if err := s.migrate(); err != nil {
		s.db.Close()
		return nil, err
	}
	return s, nil
}

// RuleEpoch reports how many statements that could change a rule row this
// pool has attempted. Clients that keep a copy of query results compare two
// readings of it to learn whether the copy may still be served. The app is
// the only writer of its database while it runs, which is what the counter
// stands on: a commit made by another process is not reported here.
func (s *Store) RuleEpoch() uint64 { return s.stamp.rules.Load() }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the handle for the tests and the few queries that live
// outside the repositories.
func (s *Store) DB() *sql.DB { return s.db }

// migrate creates the schema, adding the columns later versions introduced
// the same way the Electron build did: ALTER TABLE has no IF NOT EXISTS,
// so each column is checked first.
func (s *Store) migrate() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("starting schema migration: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return fmt.Errorf("creating the schema: %w", err)
	}
	cols, err := queryTableColumns(tx, "mappings")
	if err != nil {
		return err
	}
	for _, c := range []struct{ name, ddl string }{
		{"proxy_mode", `ALTER TABLE mappings ADD COLUMN proxy_mode TEXT NOT NULL DEFAULT 'standard'`},
		{"proxy_headers", `ALTER TABLE mappings ADD COLUMN proxy_headers TEXT`},
		{"proxy_pass_url", `ALTER TABLE mappings ADD COLUMN proxy_pass_url TEXT`},
		{"health_check_target_path", `ALTER TABLE mappings ADD COLUMN health_check_target_path TEXT`},
		{"health_check_expected_status", `ALTER TABLE mappings ADD COLUMN health_check_expected_status INTEGER`},
		{"group_name", `ALTER TABLE mappings ADD COLUMN group_name TEXT NOT NULL DEFAULT ''`},
		{"workspace_id", `ALTER TABLE mappings ADD COLUMN workspace_id TEXT NOT NULL DEFAULT 'default'`},
	} {
		if cols[c.name] {
			continue
		}
		if _, err := tx.Exec(c.ddl); err != nil {
			return fmt.Errorf("adding mappings.%s: %w", c.name, err)
		}
	}
	// The workspace index comes after the column it covers: on a database
	// from before workspaces, the ALTER above has only just added it, and
	// an index in the schema above would run first and fail.
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_mappings_workspace ON mappings(workspace_id)`); err != nil {
		return fmt.Errorf("indexing mappings.workspace_id: %w", err)
	}
	// Only enabled rules that have a check occupy this index, so a scene
	// without one is told so by one lookup however many rules it holds.
	// It follows the column additions for the same reason as the index
	// above: a database from before workspaces has no workspace_id yet.
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_mappings_health_workspace ON mappings(workspace_id)
		WHERE enabled = 1 AND health_check_enabled IS NOT 0`); err != nil {
		return fmt.Errorf("indexing mappings for health checks: %w", err)
	}
	// app_settings gained no schema of its own; the rows are defaults.
	// Conversation history and pending drafts belong to their scenes: they
	// are deleted with the scene, not with a change of selected scene.
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS ai_chat_turns (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
			role TEXT NOT NULL CHECK(role IN ('user','assistant')),
			content TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_chat_turns_workspace ON ai_chat_turns(workspace_id, created_at, id)`,
		`CREATE TABLE IF NOT EXISTS ai_chat_drafts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
			sort_order INTEGER NOT NULL DEFAULT 0,
			operation TEXT NOT NULL DEFAULT 'create' CHECK(operation IN ('create','update')),
			target_id TEXT,
			original TEXT,
			proposed TEXT NOT NULL,
			explanation TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_chat_drafts_workspace ON ai_chat_drafts(workspace_id, sort_order, id)`,
		`CREATE TABLE IF NOT EXISTS ai_chat_sessions (
			id TEXT PRIMARY KEY,
			workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
			title TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_chat_sessions_workspace ON ai_chat_sessions(workspace_id, updated_at, id)`,
	} {
		if _, err := tx.Exec(ddl); err != nil {
			return fmt.Errorf("creating AI chat schema: %w", err)
		}
	}
	// A database from before conversations existed has the tables but
	// not their owners: every turn gains its session and outcome, every
	// draft the reply that proposed it and its state. The defaults are
	// what ListAIChatSessions reads as "not yet adopted", so the history
	// is moved into a conversation on first use instead of being dropped.
	for _, table := range []struct {
		name    string
		columns []struct{ name, ddl string }
	}{
		{"ai_chat_turns", []struct{ name, ddl string }{
			{"session_id", `ALTER TABLE ai_chat_turns ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`},
			{"state", `ALTER TABLE ai_chat_turns ADD COLUMN state TEXT NOT NULL DEFAULT ''`},
			{"error", `ALTER TABLE ai_chat_turns ADD COLUMN error TEXT NOT NULL DEFAULT ''`},
			{"note", `ALTER TABLE ai_chat_turns ADD COLUMN note TEXT NOT NULL DEFAULT ''`},
		}},
		{"ai_chat_drafts", []struct{ name, ddl string }{
			{"session_id", `ALTER TABLE ai_chat_drafts ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`},
			{"turn_id", `ALTER TABLE ai_chat_drafts ADD COLUMN turn_id INTEGER NOT NULL DEFAULT 0`},
			{"state", `ALTER TABLE ai_chat_drafts ADD COLUMN state TEXT NOT NULL DEFAULT 'pending'`},
		}},
	} {
		cols, err := queryTableColumns(tx, table.name)
		if err != nil {
			return err
		}
		for _, c := range table.columns {
			if cols[c.name] {
				continue
			}
			if _, err := tx.Exec(c.ddl); err != nil {
				return fmt.Errorf("adding %s.%s: %w", table.name, c.name, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing schema migration: %w", err)
	}
	return nil
}

// tableColumns returns the columns of a table, by name.
func (s *Store) tableColumns(table string) (map[string]bool, error) {
	return queryTableColumns(s.db, table)
}

// queryTableColumns reads a table's columns through db so the migration can
// see schema changes made earlier in its transaction.
func queryTableColumns(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, table string) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var (
			cid        int
			name, typ  string
			notNull    int
			dflt       sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &primaryKey); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// schema matches the Electron build's migrations.ts, so that an existing
// database needs no conversion.
const schema = `
CREATE TABLE IF NOT EXISTS hosts (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  type TEXT NOT NULL CHECK(type IN ('local','remote')),
  is_default INTEGER NOT NULL DEFAULT 0,
  local_config TEXT,
  remote_config TEXT,
  status TEXT NOT NULL DEFAULT 'unknown',
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS mappings (
  id TEXT PRIMARY KEY,
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  protocol TEXT NOT NULL CHECK(protocol IN ('tcp','udp','http','https')),
  listen_port INTEGER,
  server_names TEXT,
  listen_path TEXT,
  upstream_host TEXT NOT NULL,
  upstream_port INTEGER NOT NULL,
  tls_cert_path TEXT,
  tls_key_path TEXT,
  redirect_http INTEGER NOT NULL DEFAULT 0,
  extra_directives TEXT,
  health_check_enabled INTEGER NOT NULL DEFAULT 0,
  health_check_interval_sec INTEGER NOT NULL DEFAULT 30,
  health_check_target_path TEXT,
  health_check_expected_status INTEGER,
  health_status TEXT NOT NULL DEFAULT 'unknown',
  last_checked_at INTEGER,
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_mappings_host ON mappings(host_id);

CREATE TABLE IF NOT EXISTS config_snapshots (
  id TEXT PRIMARY KEY,
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  content TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_snapshots_host_time ON config_snapshots(host_id, created_at);

CREATE TABLE IF NOT EXISTS app_logs (
  id TEXT PRIMARY KEY,
  host_id TEXT,
  level TEXT NOT NULL,
  source TEXT NOT NULL,
  message TEXT NOT NULL,
  timestamp INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_logs_host_time ON app_logs(host_id, timestamp);

CREATE TABLE IF NOT EXISTS ip_whitelist (
  id TEXT PRIMARY KEY,
  ip TEXT NOT NULL,
  note TEXT,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS app_settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS workspaces (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
`

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when an edit no longer matches the version it
// was proposed against; the new write must not hide a user's newer change.
var ErrConflict = errors.New("conflict")

// nowMillis is the timestamp the app stores everywhere. Tests replace it to
// force several rows into the same millisecond.
var nowMillis = func() int64 { return time.Now().UnixMilli() }
