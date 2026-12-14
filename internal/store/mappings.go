package store

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
)

// localHostID is the single host a local-only build keeps. The mappings
// table has a NOT NULL host_id, so one row holds it.
const localHostID = "local"

// EnsureLocalHost creates the local host row the mappings belong to.
func (s *Store) EnsureLocalHost() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM hosts WHERE id = ?`, localHostID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		// A database from the Electron build may have no default host;
		// make this one the default.
		_, err := s.db.Exec(`UPDATE hosts SET is_default = ? WHERE id = ?`, 1, localHostID)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO hosts (id, name, type, is_default, local_config, remote_config, status, created_at)
		VALUES (?, ?, 'local', 1, ?, NULL, 'unknown', ?)`,
		localHostID, "本机网关", `{"nginxPath":"","confDir":"","logDir":""}`, nowMillis())
	return err
}

// HostName returns the local host's display name.
func (s *Store) HostName() (string, error) {
	var name string
	err := s.db.QueryRow(`SELECT name FROM hosts WHERE id = ?`, localHostID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// SetHostName renames the local host.
func (s *Store) SetHostName(name string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE hosts SET name = ? WHERE id = ?`, name, localHostID)
	return err
}

// mappingColumns is the SELECT list, in mappingScanner's order. Inserts name
// host_id as well, which a local-only build always sets to localHostID.
const mappingColumns = `id, name, group_name, enabled, protocol, listen_port, server_names, listen_path,
	upstream_host, upstream_port, tls_cert_path, tls_key_path, redirect_http, extra_directives,
	proxy_mode, proxy_headers, proxy_pass_url,
	health_check_enabled, health_check_interval_sec, health_check_target_path, health_check_expected_status,
	health_status, last_checked_at, sort_order, created_at, updated_at`

// insertMapping writes one mapping, with the local host. The workspace is
// a parameter, not a field of the mapping: which scene a rule belongs to
// is a fact about where it was created, and the app knows that.
const insertMapping = `INSERT INTO mappings (id, host_id, workspace_id, name, group_name, enabled, protocol, listen_port,
	server_names, listen_path, upstream_host, upstream_port, tls_cert_path, tls_key_path,
	redirect_http, extra_directives, proxy_mode, proxy_headers, proxy_pass_url,
	health_check_enabled, health_check_interval_sec, health_check_target_path,
	health_check_expected_status, health_status, last_checked_at, sort_order, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// mappingScanner reuses scan destinations for the lifetime of a single query.
func mappingScanner(sc interface{ Scan(...any) error }) func() (model.Mapping, error) {
	var (
		m                        model.Mapping
		enabled, redirect        int
		listenPort, upstreamPort sql.NullInt64
		serverNames, listenPath  sql.NullString
		cert, key, extra         sql.NullString
		proxyMode, headers, pass sql.NullString
		hcEnabled                int
		hcPath                   sql.NullString
		hcCode                   sql.NullInt64
		health                   string
		lastChecked              sql.NullInt64
	)
	dest := []any{&m.ID, &m.Name, &m.Group, &enabled, &m.Protocol, &listenPort, &serverNames, &listenPath,
		&m.UpstreamHost, &upstreamPort, &cert, &key, &redirect, &extra,
		&proxyMode, &headers, &pass,
		&hcEnabled, &m.HealthCheckIntervalSec, &hcPath, &hcCode,
		&health, &lastChecked, &m.SortOrder, &m.CreatedAt, &m.UpdatedAt}
	return func() (model.Mapping, error) {
		if err := sc.Scan(dest...); err != nil {
			return model.Mapping{}, err
		}
		m.Enabled = enabled == 1
		m.RedirectHTTP = redirect == 1
		m.ListenPort = int(listenPort.Int64)
		m.UpstreamPort = int(upstreamPort.Int64)
		m.ServerNames = serverNames.String
		m.ListenPath = listenPath.String
		m.TLSCertPath = cert.String
		m.TLSKeyPath = key.String
		m.ExtraDirectives = extra.String
		m.ProxyMode = model.ProxyMode(proxyMode.String)
		if !m.ProxyMode.Valid() {
			m.ProxyMode = model.ProxyStandard
		}
		m.ProxyHeaders = headers.String
		m.ProxyPassURL = pass.String
		m.HealthCheckEnabled = hcEnabled == 1
		m.HealthCheckTargetPath = hcPath.String
		m.HealthCheckExpectedCode = int(hcCode.Int64)
		m.HealthStatus = model.HealthStatus(health)
		m.LastCheckedAt = lastChecked.Int64
		return m, nil
	}
}

const workspaceMappings = `SELECT ` + mappingColumns + ` FROM mappings WHERE workspace_id = ?1`
const mappingOrder = ` ORDER BY sort_order, created_at`

// CountMappings returns the number of rules in one workspace, including disabled rules.
func (s *Store) CountMappings(ws string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM mappings WHERE workspace_id = ?`, ws).Scan(&count)
	return count, err
}

// MappingCountsByWorkspace counts enabled and disabled rules in one read.
func (s *Store) MappingCountsByWorkspace() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT workspace_id, count(*) FROM mappings GROUP BY workspace_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

// ListMappings returns every mapping of one workspace, in display order.
func (s *Store) ListMappings(ws string) ([]model.Mapping, error) {
	return s.listMappings(ws, workspaceMappings+mappingOrder, false)
}

// MappingGroups returns nonempty group labels in their first display order.
func (s *Store) MappingGroups(ws string) ([]string, error) {
	rows, err := s.db.Query(`SELECT group_name FROM mappings
		WHERE workspace_id = ? AND group_name <> '' ORDER BY sort_order, created_at`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make([]string, 0, 8)
	seen := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !seen[name] {
			groups = append(groups, name)
			seen[name] = true
		}
	}
	return groups, rows.Err()
}

// ListEnabledMappings returns the mappings of one workspace that a
// configuration is built from.
func (s *Store) ListEnabledMappings(ws string) ([]model.Mapping, error) {
	return s.listMappings(ws, workspaceMappings+` AND enabled = 1`+mappingOrder, false)
}

// healthMappings reads the enabled rules of one scene, but only while the
// scene has a rule to check: a scene without one answers without reading a
// rule, however many it holds. idx_mappings_health_workspace answers the
// EXISTS.
//
// The EXISTS is wider than the decode on purpose. mappingScanner counts a
// rule as checked only when its flag reads 1, and every writer stores 0 or
// 1, so on anything the app wrote the two agree. A flag that is nonzero
// without being 1 — only a hand edit can leave one — keeps the scene's
// enabled rules being read, so an unreadable one is still reported there.
const healthMappings = workspaceMappings + ` AND enabled = 1 AND EXISTS (
	SELECT 1 FROM mappings WHERE workspace_id = ?1 AND enabled = 1 AND health_check_enabled IS NOT 0
)`

// ListHealthCheckMappings preserves scan errors on enabled legacy rows when a
// scene has checks to run.
func (s *Store) ListHealthCheckMappings(ws string) ([]model.Mapping, error) {
	return s.listMappings(ws, healthMappings+mappingOrder, true)
}

func (s *Store) listMappings(ws, query string, checksOnly bool) ([]model.Mapping, error) {
	rows, err := s.db.Query(query, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Mapping
	scan := mappingScanner(rows)
	for rows.Next() {
		m, err := scan()
		if err != nil {
			return nil, err
		}
		if !checksOnly || m.HealthCheckEnabled {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

// GetMapping returns a mapping by ID.
func (s *Store) GetMapping(id string) (model.Mapping, error) {
	row := s.db.QueryRow(`SELECT `+mappingColumns+` FROM mappings WHERE id = ?`, id)
	return readMapping(row)
}

// GetMappingIn returns a mapping only when it belongs to the scene.
//
// A mapping's id is unique across the database, so GetMapping alone would
// hand back a rule from another scene — which is how an AI draft naming a
// foreign id could rewrite a rule the user is not looking at. The scene
// is part of the question wherever the answer is written back.
func (s *Store) GetMappingIn(ws, id string) (model.Mapping, error) {
	row := s.db.QueryRow(`SELECT `+mappingColumns+` FROM mappings WHERE id = ? AND workspace_id = ?`, id, ws)
	return readMapping(row)
}

func readMapping(row *sql.Row) (model.Mapping, error) {
	scan := mappingScanner(row)
	m, err := scan()
	if errors.Is(err, sql.ErrNoRows) {
		return model.Mapping{}, ErrNotFound
	}
	return m, err
}

// CreateMapping inserts a mapping into a workspace and returns it with
// its ID and timestamps filled in.
func (s *Store) CreateMapping(ws string, m model.Mapping) (model.Mapping, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	now := nowMillis()
	if m.ID == "" {
		m.ID = newID()
	}
	m.CreatedAt, m.UpdatedAt = now, now
	if m.SortOrder == 0 {
		// The tail of the table is the tail of this workspace's rules, not
		// of every rule in the database.
		var max int
		if err := s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), -1) FROM mappings WHERE workspace_id = ?`, ws).Scan(&max); err != nil {
			return model.Mapping{}, err
		}
		m.SortOrder = max + 1
	}
	if m.ProxyMode == "" {
		m.ProxyMode = model.ProxyStandard
	}
	if m.HealthStatus == "" {
		m.HealthStatus = model.HealthUnknown
	}
	_, err := s.db.Exec(insertMapping,
		m.ID, localHostID, ws, m.Name, m.Group, boolInt(m.Enabled), string(m.Protocol), m.ListenPort, m.ServerNames, m.ListenPath,
		m.UpstreamHost, m.UpstreamPort, m.TLSCertPath, m.TLSKeyPath, boolInt(m.RedirectHTTP), m.ExtraDirectives,
		string(m.ProxyMode), m.ProxyHeaders, m.ProxyPassURL,
		boolInt(m.HealthCheckEnabled), m.HealthCheckIntervalSec, m.HealthCheckTargetPath, m.HealthCheckExpectedCode,
		string(m.HealthStatus), nullInt(m.LastCheckedAt), m.SortOrder, m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return model.Mapping{}, fmt.Errorf("inserting the mapping: %w", err)
	}
	return m, nil
}

// UpdateMapping replaces a mapping's fields.
func (s *Store) UpdateMapping(m model.Mapping) error {
	return s.updateMapping(m, nil)
}

// UpdateMappingIfUnchanged replaces a mapping only while its editable
// fields still match original. It is the conflict guard for an AI edit:
// a user change made after the proposal is never silently overwritten.
func (s *Store) UpdateMappingIfUnchanged(m, original model.Mapping) error {
	return s.updateMapping(m, &original)
}

func appendEditableFields(args []any, m model.Mapping) []any {
	return append(args,
		m.Name, m.Group, boolInt(m.Enabled), string(m.Protocol), m.ListenPort, m.ServerNames, m.ListenPath,
		m.UpstreamHost, m.UpstreamPort, m.TLSCertPath, m.TLSKeyPath, boolInt(m.RedirectHTTP),
		m.ExtraDirectives, string(m.ProxyMode), m.ProxyHeaders, m.ProxyPassURL,
		boolInt(m.HealthCheckEnabled), m.HealthCheckIntervalSec, m.HealthCheckTargetPath,
		m.HealthCheckExpectedCode)
}

func (s *Store) updateMapping(m model.Mapping, original *model.Mapping) error {
	const update = `UPDATE mappings SET
		name=?, group_name=?, enabled=?, protocol=?, listen_port=?, server_names=?, listen_path=?,
		upstream_host=?, upstream_port=?, tls_cert_path=?, tls_key_path=?, redirect_http=?,
		extra_directives=?, proxy_mode=?, proxy_headers=?, proxy_pass_url=?,
		health_check_enabled=?, health_check_interval_sec=?, health_check_target_path=?,
		health_check_expected_status=?, updated_at=?
		WHERE id=?`
	const guarded = update + ` AND name=? AND group_name=? AND enabled=? AND protocol=? AND COALESCE(listen_port,0)=?
		AND COALESCE(server_names,'')=? AND COALESCE(listen_path,'')=? AND upstream_host=? AND upstream_port=?
		AND COALESCE(tls_cert_path,'')=? AND COALESCE(tls_key_path,'')=? AND redirect_http=?
		AND COALESCE(extra_directives,'')=?
		AND proxy_mode=? AND COALESCE(proxy_headers,'')=? AND COALESCE(proxy_pass_url,'')=? AND health_check_enabled=?
		AND health_check_interval_sec=? AND COALESCE(health_check_target_path,'')=?
		AND COALESCE(health_check_expected_status,0)=?`
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var values [42]any // 20 fields, timestamp and ID, then 20 original values.
	args := appendEditableFields(values[:0], m)
	args = append(args, nowMillis(), m.ID)
	query, missing := update, ErrNotFound
	if original != nil {
		query, missing = guarded, ErrConflict
		args = appendEditableFields(args, *original)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return missing
	}
	return nil
}

// SetMappingEnabled turns a mapping on or off.
func (s *Store) SetMappingEnabled(id string, enabled bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE mappings SET enabled = ?, updated_at = ? WHERE id = ?`,
		boolInt(enabled), nowMillis(), id)
	return err
}

// DeleteMapping removes a mapping.
func (s *Store) DeleteMapping(id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`DELETE FROM mappings WHERE id = ?`, id)
	return err
}

// SetMappingHealth records the outcome of a health check.
func (s *Store) SetMappingHealth(id string, status model.HealthStatus, at int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE mappings SET health_status = ?, last_checked_at = ? WHERE id = ?`,
		string(status), at, id)
	return err
}

// MappingIDs lists one workspace's mappings' ids in the order the table
// shows them, which is the order a move reorders. It is the cheap shape
// of ListMappings: a reorder only needs the ids, and pulling every field
// of every rule to move one is the sort of waste this list exists to
// skip.
func (s *Store) MappingIDs(ws string) ([]string, error) {
	return collectStrings(s.db.Query(`SELECT id FROM mappings WHERE workspace_id = ? ORDER BY sort_order, created_at`, ws))
}

// ReorderMappings applies a new sort order to one workspace: ids[i] gets
// position i. The workspace rides along on the UPDATE so a stale id from
// another scene cannot be dragged into this one's order.
func (s *Store) ReorderMappings(ws string, ids []string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(ids) == 0 {
		return tx.Commit()
	}
	stmt, err := tx.Prepare(`UPDATE mappings SET sort_order = ? WHERE id = ? AND workspace_id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, id := range ids {
		if _, err := stmt.Exec(i, id, ws); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplaceAllMappings removes every mapping of one workspace and inserts
// the given ones there, which is what an import does.
func (s *Store) ReplaceAllMappings(ws string, ms []model.Mapping) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM mappings WHERE workspace_id = ?`, ws); err != nil {
		return err
	}
	// Snapshots are the history of the rules, not part of them: a
	// rollback and an import both come through here, and wiping the
	// history on the way in is how a rollback used to erase every
	// snapshot it was meant to sit beside. The caller that wants a
	// record of what it replaced saves one itself, before calling.
	if len(ms) == 0 {
		return tx.Commit()
	}
	insert, err := tx.Prepare(insertMapping)
	if err != nil {
		return fmt.Errorf("importing %q: %w", ms[0].Name, err)
	}
	defer insert.Close()
	for i, m := range ms {
		if m.ID == "" {
			m.ID = newID()
		}
		if _, err := insert.Exec(
			m.ID, localHostID, ws, m.Name, m.Group, boolInt(m.Enabled), string(m.Protocol), m.ListenPort, m.ServerNames, m.ListenPath,
			m.UpstreamHost, m.UpstreamPort, m.TLSCertPath, m.TLSKeyPath, boolInt(m.RedirectHTTP), m.ExtraDirectives,
			string(m.ProxyMode), m.ProxyHeaders, m.ProxyPassURL,
			boolInt(m.HealthCheckEnabled), m.HealthCheckIntervalSec, m.HealthCheckTargetPath, m.HealthCheckExpectedCode,
			string(model.HealthUnknown), nil, i, m.CreatedAt, nowMillis()); err != nil {
			return fmt.Errorf("importing %q: %w", m.Name, err)
		}
	}
	return tx.Commit()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullInt(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
