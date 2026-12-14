package store

import (
	"database/sql"
	"errors"

	"github.com/lianxin255/jumpboard/internal/model"
)

// Setting keys of app_settings.
const (
	SettingTheme        = "theme"             // "system" | "light" | "dark"
	SettingWhitelistOn  = "whitelist_enabled" // "1" | "0"
	SettingNginxLogRead = "nginx_log_read_enabled"
	SettingOpenAtLogin  = "open_at_login" // "1" | "0"
	// SettingShowTraffic turns the table's per-rule counters — connections,
	// bytes, the recent close and error — on and off. The forwarding itself
	// is untouched; only the display goes quiet.
	SettingShowTraffic = "show_traffic"
	SettingAIBaseURL   = "ai_base_url"
	SettingAIModel     = "ai_model"
	// SettingAIDiagModel names the model the failure diagnosis and the
	// interpretations use; "" means the main model. Mapping drafts always
	// use the main model.
	SettingAIDiagModel = "ai_diag_model"
	// SettingAIChatTurns caps turns sent to the model, not local history:
	// "4" | "8" | "12" | "20" | "all" (the persisted last 50 turns).
	SettingAIChatTurns = "ai_chat_turns"
	// SettingHotkey is the global show/hide accelerator; "" means the
	// default binding.
	SettingHotkey = "hotkey"
	// SettingActiveWorkspace is the id of the workspace whose mappings the
	// app runs and shows; an unset or stale value reads as the first
	// workspace, which for a fresh database is the default one.
	SettingActiveWorkspace = "active_workspace"
)

// Setting returns a value, or def when it is unset.
func (s *Store) Setting(key, def string) string {
	var v string
	err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		return def
	}
	return v
}

// SettingBool returns a boolean setting, where only "1" is true.
func (s *Store) SettingBool(key string, def bool) bool {
	v := s.Setting(key, "")
	if v == "" {
		return def
	}
	return v == "1"
}

// SetSetting stores a value.
func (s *Store) SetSetting(key, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.setSettingLocked(key, value)
}

// setSettingLocked stores a value with writeMu already held. It exists so
// callers that cannot take the lock themselves — ActiveWorkspace's heal,
// which closes rows and then writes on the same pooled connection —
// do not deadlock on a driver that runs with one connection.
func (s *Store) setSettingLocked(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO app_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// --- logs ---

// AddLog appends an entry to the operation log.
func (s *Store) AddLog(level model.LogLevel, source model.LogSource, message string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`INSERT INTO app_logs (id, host_id, level, source, message, timestamp)
		VALUES (?, NULL, ?, ?, ?, ?)`,
		newID(), string(level), string(source), message, nowMillis())
	return err
}

// ListLogs returns the most recent entries, newest first.
func (s *Store) ListLogs(limit int) ([]model.LogEntry, error) {
	// The host/time index covers both branches. Rank IDs before reading
	// messages, which can be much larger than the requested window.
	rows, err := s.db.Query(`WITH newest AS (
		SELECT rowid AS seq, timestamp FROM app_logs WHERE host_id IS NULL
		UNION ALL SELECT rowid, timestamp FROM app_logs WHERE host_id IS NOT NULL
		ORDER BY timestamp DESC, seq DESC LIMIT ?)
		SELECT n.seq, l.level, l.source, l.message, n.timestamp
		FROM newest AS n JOIN app_logs AS l ON l.rowid = n.seq
		ORDER BY n.timestamp DESC, n.seq DESC`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LogEntry
	for rows.Next() {
		var e model.LogEntry
		if err := rows.Scan(&e.ID, &e.Level, &e.Source, &e.Message, &e.Timestamp); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CountLogs returns how many entries the log holds.
func (s *Store) CountLogs() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM app_logs`).Scan(&n)
	return n, err
}

// ClearLogs removes every entry.
func (s *Store) ClearLogs() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM app_logs`)
	return err
}

// TrimLogs keeps the newest entries. A negative limit keeps all rows.
// Selecting the overflow avoids sorting the retained history on every trim.
func (s *Store) TrimLogs(keep int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM app_logs WHERE rowid IN (
		SELECT rowid FROM app_logs ORDER BY timestamp, rowid
		LIMIT CASE WHEN ? < 0 THEN 0 ELSE max(0, (SELECT COUNT(*) FROM app_logs) - ?) END)`, keep, keep)
	return err
}

// --- snapshots ---

// AddSnapshot stores a configuration.
func (s *Store) AddSnapshot(content, reason string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`INSERT INTO config_snapshots (id, host_id, content, reason, created_at)
		VALUES (?, ?, ?, ?, ?)`, newID(), localHostID, content, reason, nowMillis())
	return err
}

// ListSnapshots returns the newest snapshots.
func (s *Store) ListSnapshots(limit int) ([]model.Snapshot, error) {
	// 先选出最新的行，避免选取过程中携带大段配置正文。
	rows, err := s.db.Query(`WITH newest AS MATERIALIZED (
		SELECT rowid AS seq, created_at FROM config_snapshots
		ORDER BY created_at DESC, seq DESC LIMIT ?
	)
	SELECT s.id, s.content, s.reason, n.created_at
	FROM newest n JOIN config_snapshots s ON s.rowid = n.seq
	ORDER BY n.created_at DESC, n.seq DESC`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Snapshot
	for rows.Next() {
		var sn model.Snapshot
		if err := rows.Scan(&sn.ID, &sn.Content, &sn.Reason, &sn.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

// TrimSnapshots keeps the newest keep snapshots.
func (s *Store) TrimSnapshots(keep int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM config_snapshots WHERE id NOT IN (
		SELECT id FROM config_snapshots ORDER BY created_at DESC, rowid DESC LIMIT ?)`, keep)
	return err
}

// --- whitelist ---

// ListWhitelist returns the allowed addresses.
func (s *Store) ListWhitelist() ([]model.WhitelistEntry, error) {
	rows, err := s.db.Query(`SELECT rowid, ip, note, enabled, created_at FROM ip_whitelist ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.WhitelistEntry
	for rows.Next() {
		var e model.WhitelistEntry
		var enabled int
		if err := rows.Scan(&e.ID, &e.IP, &e.Note, &enabled, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Enabled = enabled == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

// EnabledWhitelistIPs returns the addresses a configuration should allow.
func (s *Store) EnabledWhitelistIPs() ([]string, error) {
	return collectStrings(s.db.Query(`SELECT ip FROM ip_whitelist WHERE enabled = 1 ORDER BY created_at`))
}

// AddWhitelist allows an address.
func (s *Store) AddWhitelist(ip, note string) (model.WhitelistEntry, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	e := model.WhitelistEntry{IP: ip, Note: note, Enabled: true, CreatedAt: nowMillis()}
	res, err := s.db.Exec(`INSERT INTO ip_whitelist (id, ip, note, enabled, created_at) VALUES (?, ?, ?, 1, ?)`,
		newID(), ip, note, e.CreatedAt)
	if err != nil {
		return model.WhitelistEntry{}, err
	}
	id, _ := res.LastInsertId()
	e.ID = id
	return e, nil
}

// DeleteWhitelist removes an entry.
func (s *Store) DeleteWhitelist(id int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ip_whitelist WHERE rowid = ?`, id)
	return err
}

// SetWhitelistEnabled turns one entry on or off.
func (s *Store) SetWhitelistEnabled(id int64, enabled bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE ip_whitelist SET enabled = ? WHERE rowid = ?`, boolInt(enabled), id)
	return err
}

// WhitelistOn reports whether the whitelist limits access at all.
func (s *Store) WhitelistOn() bool { return s.SettingBool(SettingWhitelistOn, false) }

// SetWhitelistOn turns the whitelist on or off.
func (s *Store) SetWhitelistOn(on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return s.SetSetting(SettingWhitelistOn, v)
}

// Wipe removes every row of every table, keeping the schema.
func (s *Store) Wipe() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range []string{"app_logs", "config_snapshots", "mappings", "ip_whitelist", "app_settings", "workspaces"} {
		if _, err := tx.Exec(`DELETE FROM ` + t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Keep sqlite imported for the tests' convenience.
var _ = sql.ErrNoRows
