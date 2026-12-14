package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// since returns how far the stamp moved between two readings.
func (a TableStamp) since(b TableStamp) TableStamp {
	return TableStamp{
		Rules:     a.Rules - b.Rules,
		Logs:      a.Logs - b.Logs,
		Snapshots: a.Snapshots - b.Snapshots,
		Whitelist: a.Whitelist - b.Whitelist,
	}
}

// moves is how far a statement should move the stamp: one count per set of
// copied rows it can change.
func moves(rules, logs, snapshots, whitelist uint64) TableStamp {
	return TableStamp{Rules: rules, Logs: logs, Snapshots: snapshots, Whitelist: whitelist}
}

// TestStampCountsTheWritesThatReachACopiedTable pins what the frame's
// caches and Reload stand on. A statement that names a table a copied set
// of rows follows moves that set's count however the statement was issued,
// including when the database refused it or its transaction was rolled
// back. A read never does, and neither does a write to another table: the
// settings and the conversations are written while a frame is on screen,
// and a log entry changes no rule.
func TestStampCountsTheWritesThatReachACopiedTable(t *testing.T) {
	s := open(t)
	db := s.DB()
	if _, err := db.Exec(`CREATE TABLE epoch_probe (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	scan := func(query string) error { return db.QueryRow(query).Scan(new(any)) }
	steps := []struct {
		name    string
		issue   func() error
		moves   TableStamp
		refused bool
	}{
		{"setting through the Store", func() error { return s.SetSetting("epoch", "1") }, moves(0, 0, 0, 0), false},
		{"read through the Store", func() error { s.Setting("epoch", ""); return nil }, moves(0, 0, 0, 0), false},
		{"log through the Store", func() error {
			return s.AddLog(model.LogInfo, model.SourceApp, "epoch")
		}, moves(0, 1, 0, 0), false},
		{"snapshot through the Store", func() error { return s.AddSnapshot("server { }", "apply") }, moves(0, 0, 1, 0), false},
		{"whitelist entry through the Store", func() error {
			_, err := s.AddWhitelist("10.0.0.1", "epoch")
			return err
		}, moves(0, 0, 0, 1), false},
		{"write through the raw handle", func() error {
			_, err := db.Exec(`UPDATE app_settings SET value='2' WHERE key='epoch'`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"read through the raw handle", func() error {
			return db.QueryRow(`SELECT value FROM app_settings WHERE key='epoch'`).Scan(new(string))
		}, moves(0, 0, 0, 0), false},
		{"read behind a WITH list", func() error {
			return scan(`WITH chosen AS (SELECT 1 AS n UNION ALL SELECT 2)
				SELECT sum(n) FROM chosen`)
		}, moves(0, 0, 0, 0), false},
		{"read after a WITH list, commented and quoted", func() error {
			return scan("WITH chosen AS (SELECT 1 /* select */) SELECT 'select' FROM chosen -- values")
		}, moves(0, 0, 0, 0), false},
		{"read with a trailing semicolon", func() error { return scan(`SELECT count(*) FROM epoch_probe;`) }, moves(0, 0, 0, 0), false},
		{"read with a semicolon in a literal", func() error { return scan(`SELECT 'a;b'`) }, moves(0, 0, 0, 0), false},
		{"write after a WITH list and a line comment", func() error {
			_, err := db.Exec("WITH chosen AS (SELECT 1) -- select the rows\nDELETE FROM epoch_probe")
			return err
		}, moves(0, 0, 0, 0), false},
		{"write after a WITH list and a block comment", func() error {
			_, err := db.Exec(`WITH chosen AS (SELECT 1) /* select */ UPDATE epoch_probe SET id = 1`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"quoted name that spells a verb", func() error {
			_, err := db.Exec(`WITH "select" AS (SELECT 1) DELETE FROM epoch_probe`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"insert after a WITH list", func() error {
			_, err := db.Exec(`WITH chosen AS (SELECT 1) INSERT INTO epoch_probe (id) SELECT 1 FROM chosen`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"statement batch", func() error {
			_, err := db.Exec(`INSERT INTO epoch_probe (id) VALUES (3); INSERT INTO epoch_probe (id) VALUES (4)`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"statement batch that fails halfway", func() error {
			// Row 1 is already there, so the first statement lands and the
			// second is refused.
			_, err := db.Exec(`INSERT INTO epoch_probe (id) VALUES (5); INSERT INTO epoch_probe (id) VALUES (1)`)
			return err
		}, moves(0, 0, 0, 0), true},
		{"statement led by a comment", func() error {
			_, err := db.Exec(`/* note */ DELETE FROM epoch_probe`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"pragma", func() error { return scan(`PRAGMA user_version`) }, moves(0, 0, 0, 0), false},
		{"pragma that changes a setting", func() error {
			_, err := db.Exec(`PRAGMA user_version = 7`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"prepared write", func() error {
			stmt, err := db.Prepare(`UPDATE app_settings SET value=? WHERE key='epoch'`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			_, err = stmt.Exec("3")
			return err
		}, moves(0, 0, 0, 0), false},
		{"prepared read", func() error {
			stmt, err := db.Prepare(`SELECT count(*) FROM app_settings`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			return stmt.QueryRow().Scan(new(int))
		}, moves(0, 0, 0, 0), false},
		{"write issued as a query", func() error {
			rows, err := db.Query(`UPDATE app_settings SET value='4' WHERE key='epoch' RETURNING value`)
			if err != nil {
				return err
			}
			rows.Close()
			return rows.Err()
		}, moves(0, 0, 0, 0), false},
		{"committed transaction", func() error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE app_settings SET value='5' WHERE key='epoch'`); err != nil {
				return err
			}
			return tx.Commit()
		}, moves(0, 0, 0, 0), false},
		{"rolled back transaction still ran its statement", func() error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE app_settings SET value='6' WHERE key='epoch'`); err != nil {
				return err
			}
			return tx.Rollback()
		}, moves(0, 0, 0, 0), false},
		{"write touching no row", func() error {
			_, err := db.Exec(`UPDATE app_settings SET value='x' WHERE key='missing'`)
			return err
		}, moves(0, 0, 0, 0), false},
		{"refused write", func() error {
			_, err := db.Exec(`INSERT INTO app_settings (key, value) VALUES ('epoch', 'again')`)
			return err
		}, moves(0, 0, 0, 0), true},
		{"malformed statement", func() error { return scan(`SELEC 1`) }, moves(0, 0, 0, 0), true},
		{"conversation and its first turn through the Store", func() error {
			session, err := s.CreateAIChatSession(DefaultWorkspaceID, "epoch", 1)
			if err != nil {
				return err
			}
			_, err = s.AddAIChatTurn(DefaultWorkspaceID, session.ID, "user", "hello", 2)
			return err
		}, moves(0, 0, 0, 0), false},
		{"table outside every copied set, created and written", func() error {
			if _, err := db.Exec(`CREATE TABLE epoch_other (id INTEGER PRIMARY KEY)`); err != nil {
				return err
			}
			_, err := db.Exec(`INSERT INTO epoch_other (id) VALUES (1)`)
			return err
		}, moves(0, 0, 0, 0), false},

		{"rule write through the Store", func() error { return s.SetMappingEnabled("missing", false) }, moves(1, 0, 0, 0), false},
		{"rule read through the Store", func() error {
			_, err := s.ListMappings(DefaultWorkspaceID)
			return err
		}, moves(0, 0, 0, 0), false},
		{"rule write through the raw handle", func() error {
			_, err := db.Exec(`UPDATE mappings SET name = name`)
			return err
		}, moves(1, 0, 0, 0), false},
		{"rule read through the raw handle", func() error {
			return db.QueryRow(`SELECT count(*) FROM mappings`).Scan(new(int))
		}, moves(0, 0, 0, 0), false},
		{"rule read led by a comment", func() error {
			return scan(`/* the rule book */ SELECT count(*) FROM mappings`)
		}, moves(0, 0, 0, 0), false},
		{"rule table named in another letter case and quoted", func() error {
			_, err := db.Exec(`UPDATE "MAPPINGS" SET name = name`)
			return err
		}, moves(1, 0, 0, 0), false},
		{"rule write after a WITH list", func() error {
			_, err := db.Exec(`WITH chosen AS (SELECT 1) DELETE FROM mappings WHERE id = 'missing'`)
			return err
		}, moves(1, 0, 0, 0), false},
		{"batch whose second statement names a rule table", func() error {
			_, err := db.Exec(`INSERT INTO epoch_probe (id) VALUES (6); UPDATE mappings SET name = name`)
			return err
		}, moves(1, 0, 0, 0), false},
		{"batch that fails before its rule statement", func() error {
			// Put row 1 back, so the first statement is refused and the rule
			// statement never runs. A batch is counted by its text: which of
			// its statements ran is not known here.
			if _, err := db.Exec(`INSERT INTO epoch_probe (id) VALUES (1)`); err != nil {
				return err
			}
			_, err := db.Exec(`INSERT INTO epoch_probe (id) VALUES (1); UPDATE mappings SET name = name`)
			return err
		}, moves(1, 0, 0, 0), true},
		{"prepared rule write", func() error {
			stmt, err := db.Prepare(`UPDATE mappings SET name = name WHERE id = ?`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			_, err = stmt.Exec("missing")
			return err
		}, moves(1, 0, 0, 0), false},
		{"prepared rule read", func() error {
			stmt, err := db.Prepare(`SELECT count(*) FROM mappings`)
			if err != nil {
				return err
			}
			defer stmt.Close()
			return stmt.QueryRow().Scan(new(int))
		}, moves(0, 0, 0, 0), false},
		{"rule write issued as a query", func() error {
			rows, err := db.Query(`UPDATE mappings SET name = name WHERE id = 'missing' RETURNING id`)
			if err != nil {
				return err
			}
			rows.Close()
			return rows.Err()
		}, moves(1, 0, 0, 0), false},
		{"committed transaction on a rule table", func() error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE mappings SET name = name`); err != nil {
				return err
			}
			return tx.Commit()
		}, moves(1, 0, 0, 0), false},
		{"rolled back transaction still ran its rule statement", func() error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE mappings SET name = name`); err != nil {
				return err
			}
			return tx.Rollback()
		}, moves(1, 0, 0, 0), false},
		{"refused rule write", func() error {
			// protocol is NOT NULL with no default.
			_, err := db.Exec(`INSERT INTO mappings (id, host_id, name) VALUES ('x', 'local', 'x')`)
			return err
		}, moves(1, 0, 0, 0), true},
		{"malformed statement naming a rule table", func() error {
			return scan(`SELEC * FROM mappings`)
		}, moves(1, 0, 0, 0), true},
		{"scene renamed", func() error { return s.RenameWorkspace(DefaultWorkspaceID, "renamed") }, moves(1, 0, 0, 0), false},
		{"scene created through the raw handle", func() error {
			_, err := db.Exec(`INSERT INTO workspaces (id, name, created_at) VALUES ('epoch', 'epoch', 1)`)
			return err
		}, moves(1, 0, 0, 0), false},
		{"host renamed, which rules and history follow", func() error {
			_, err := db.Exec(`UPDATE hosts SET name = 'epoch'`)
			return err
		}, moves(1, 0, 1, 0), false},
		{"host deleted, taking its rules and history along", func() error {
			_, err := db.Exec(`DELETE FROM hosts WHERE id = 'local'`)
			return err
		}, moves(1, 0, 1, 0), false},
		{"log written through the raw handle", func() error {
			_, err := db.Exec(`INSERT INTO app_logs (id, level, source, message, timestamp) VALUES ('e', 'info', 'app', 'e', 1)`)
			return err
		}, moves(0, 1, 0, 0), false},
		{"log read through the Store", func() error {
			_, err := s.ListLogs(5)
			return err
		}, moves(0, 0, 0, 0), false},
		{"history read through the Store", func() error {
			_, err := s.ListSnapshots(5)
			return err
		}, moves(0, 0, 0, 0), false},
		{"access list read through the Store", func() error {
			_, err := s.ListWhitelist()
			return err
		}, moves(0, 0, 0, 0), false},
		{"history deleted through the raw handle", func() error {
			_, err := db.Exec(`DELETE FROM config_snapshots`)
			return err
		}, moves(0, 0, 1, 0), false},
		{"access list changed through the raw handle", func() error {
			_, err := db.Exec(`UPDATE ip_whitelist SET enabled = 0`)
			return err
		}, moves(0, 0, 0, 1), false},
		{"wipe", func() error { return s.Wipe() }, moves(2, 1, 1, 1), false},
	}
	for _, step := range steps {
		before := s.Stamp()
		err := step.issue()
		if (err != nil) != step.refused {
			t.Fatalf("%s: error = %v, refused = %v", step.name, err, step.refused)
		}
		if got := s.Stamp().since(before); got != step.moves {
			t.Fatalf("%s: the stamp moved %+v, want %+v", step.name, got, step.moves)
		}
	}
}

// TestRawHandleWritesStillCount pins the wrapper's contract on the paths
// database/sql does not take. A client that reaches the driver connection
// through Raw can call the interfaces without a context, and a statement
// prepared without one is a driver statement. Those must count like the
// rest: a write that bypasses the count leaves the stamp still, and a copy
// read before it is served for good.
func TestRawHandleWritesStillCount(t *testing.T) {
	s := open(t)
	conn, err := s.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const (
		write   = `UPDATE mappings SET name = name`
		returns = write + ` RETURNING id`
	)
	prepared := func(c driver.Conn, query string, issue func(driver.Stmt) error) error {
		stmt, err := c.(driver.ConnPrepareContext).PrepareContext(context.Background(), query)
		if err != nil {
			return err
		}
		defer stmt.Close()
		return issue(stmt)
	}
	ways := []struct {
		name  string
		query string
		issue func(driver.Conn, string) error
	}{
		{"ExecContext", write, func(c driver.Conn, q string) error {
			_, err := c.(driver.ExecerContext).ExecContext(context.Background(), q, nil)
			return err
		}},
		{"QueryContext", returns, func(c driver.Conn, q string) error {
			rows, err := c.(driver.QueryerContext).QueryContext(context.Background(), q, nil)
			if err != nil {
				return err
			}
			return rows.Close()
		}},
		{"prepared, ExecContext", write, func(c driver.Conn, q string) error {
			return prepared(c, q, func(stmt driver.Stmt) error {
				_, err := stmt.(driver.StmtExecContext).ExecContext(context.Background(), nil)
				return err
			})
		}},
		{"prepared, QueryContext", returns, func(c driver.Conn, q string) error {
			return prepared(c, q, func(stmt driver.Stmt) error {
				rows, err := stmt.(driver.StmtQueryContext).QueryContext(context.Background(), nil)
				if err != nil {
					return err
				}
				return rows.Close()
			})
		}},
		{"Exec without a context", write, func(c driver.Conn, q string) error {
			execer, ok := c.(driver.Execer)
			if !ok {
				return errors.New("the connection does not offer Exec")
			}
			_, err := execer.Exec(q, nil)
			return err
		}},
		{"Query without a context", returns, func(c driver.Conn, q string) error {
			queryer, ok := c.(driver.Queryer)
			if !ok {
				return errors.New("the connection does not offer Query")
			}
			rows, err := queryer.Query(q, nil)
			if err != nil {
				return err
			}
			return rows.Close()
		}},
		{"Prepare without a context, Exec", write, func(c driver.Conn, q string) error {
			stmt, err := c.(driver.Conn).Prepare(q)
			if err != nil {
				return err
			}
			defer stmt.Close()
			_, err = stmt.Exec(nil)
			return err
		}},
		{"prepared, Exec without a context", write, func(c driver.Conn, q string) error {
			return prepared(c, q, func(stmt driver.Stmt) error {
				_, err := stmt.Exec(nil)
				return err
			})
		}},
		{"prepared, Query without a context", returns, func(c driver.Conn, q string) error {
			return prepared(c, q, func(stmt driver.Stmt) error {
				rows, err := stmt.Query(nil)
				if err != nil {
					return err
				}
				return rows.Close()
			})
		}},
	}
	for _, way := range ways {
		before := s.Stamp()
		if err := conn.Raw(func(driverConn any) error { return way.issue(driverConn.(driver.Conn), way.query) }); err != nil {
			t.Errorf("%s: %v", way.name, err)
			continue
		}
		if got, want := s.Stamp().since(before), moves(1, 0, 0, 0); got != want {
			t.Errorf("%s moved the stamp by %+v, want %+v", way.name, got, want)
		}
	}
}

// TestCopiedRowsChangeOnlyThroughFollowedTables pins the fact the stamp's
// classifier rests on: rows a copied set is read from can change only
// through a statement that names a table the set follows. It reads the
// schema the Store creates rather than the source, so a trigger, a view or
// a new cascading reference that breaks the fact fails here instead of
// leaving a stale copy on screen.
func TestCopiedRowsChangeOnlyThroughFollowedTables(t *testing.T) {
	s := open(t)
	db := s.DB()

	// A trigger or a view lets a write reach a table its text never names.
	// The temporary schema is read as well: a temp trigger may act on a
	// table of the main one.
	for _, master := range []string{"sqlite_master", "sqlite_temp_master"} {
		objects, err := db.Query(`SELECT type, name FROM ` + master + ` WHERE type IN ('trigger', 'view')`)
		if err != nil {
			t.Fatal(err)
		}
		for objects.Next() {
			var kind, name string
			if err := objects.Scan(&kind, &name); err != nil {
				t.Fatal(err)
			}
			t.Errorf("the schema has a %s (%s): a write naming no followed table could change a copied row through it", kind, name)
		}
		if err := objects.Err(); err != nil {
			t.Fatal(err)
		}
		objects.Close()
	}

	tables, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var name string
		if err := tables.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := tables.Err(); err != nil {
		t.Fatal(err)
	}
	tables.Close()

	// parents[t] lists the tables whose own delete or update can change
	// rows of t: each is the parent of a foreign key that acts on t.
	parents := map[string][]string{}
	for _, table := range names {
		fks, err := db.Query(`PRAGMA foreign_key_list("` + table + `")`)
		if err != nil {
			t.Fatal(err)
		}
		for fks.Next() {
			var id, seq int
			var parent, from, to, onUpdate, onDelete, match sql.NullString
			if err := fks.Scan(&id, &seq, &parent, &from, &to, &onUpdate, &onDelete, &match); err != nil {
				t.Fatal(err)
			}
			if cascades(onDelete.String) || cascades(onUpdate.String) {
				parents[table] = append(parents[table], parent.String)
			}
		}
		if err := fks.Err(); err != nil {
			t.Fatal(err)
		}
		fks.Close()
	}

	for i, set := range copiedSets {
		for _, read := range set.read {
			if !slices.Contains(names, read) {
				t.Errorf("the %s set is read from %s, which the schema does not have (bit %d)", set.name, read, i)
				continue
			}
			// Walk up from the table the set is read from: whatever can
			// change a table on the path can change a copied row, one
			// cascade at a time.
			reached := map[string]bool{read: true}
			for changed := true; changed; {
				changed = false
				for table, mine := range parents {
					if !reached[table] {
						continue
					}
					for _, parent := range mine {
						if !reached[parent] {
							reached[parent], changed = true, true
						}
					}
				}
			}
			for table := range reached {
				if !slices.Contains(set.followed, table) {
					t.Errorf("a write to %s can change %s rows, which the %s set is read from, and the stamp does not count it (bit %d)",
						table, read, set.name, i)
				}
			}
		}
	}
}

// cascades says whether a foreign key action changes the child's rows when
// the parent's key is deleted or updated. NO ACTION and RESTRICT refuse
// the parent's write instead.
func cascades(action string) bool {
	return action == "CASCADE" || action == "SET NULL" || action == "SET DEFAULT"
}

// TestPropStampMatchesItsModel runs a random mix of reads, writes and
// refused writes on one probe table per copied set, from several
// goroutines. Whatever the interleaving, each count ends exactly as far
// ahead as the number of statements attempted on the table it follows.
func TestPropStampMatchesItsModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		db := s.DB()
		// A probe's name contains the followed table's name, which is all
		// the classifier sees in a statement's text. The first probe
		// belongs to no set: a write to it must leave every count alone.
		probes := []string{"epoch_probe", "epoch_mappings_probe", "epoch_app_logs_probe", "epoch_config_snapshots_probe", "epoch_ip_whitelist_probe"}
		for _, table := range probes {
			if _, err := db.Exec(`CREATE TABLE ` + table + ` (id INTEGER PRIMARY KEY)`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO ` + table + ` (id) VALUES (0)`); err != nil {
				t.Fatal(err)
			}
		}
		start := s.Stamp()
		var attempted [5]atomic.Uint64
		var group sync.WaitGroup
		// write issues a statement that can change the probe's rows and
		// counts the attempt against the set the probe belongs to.
		write := func(set int, query string, args ...any) error {
			if set > 0 {
				attempted[set].Add(1)
			}
			_, err := db.Exec(query, args...)
			return err
		}
		for id := rapid.IntRange(0, 40).Draw(t, "statements"); id > 0; id-- {
			// Each insert gets its own row, so it cannot collide with another.
			kind, row := rapid.IntRange(0, 4).Draw(t, "kind"), id
			set := rapid.IntRange(0, len(probes)-1).Draw(t, "set")
			table := probes[set]
			group.Go(func() {
				var err error
				switch kind {
				case 0:
					err = db.QueryRow(`SELECT count(*) FROM ` + table).Scan(new(int))
				case 1:
					err = write(set, `INSERT INTO `+table+` (id) VALUES (?)`, row)
				case 2:
					// Row 0 exists from the start and is never removed.
					err = write(set, `INSERT INTO `+table+` (id) VALUES (0)`)
				case 3:
					err = write(set, `UPDATE `+table+` SET id = ? WHERE id = -1`, row)
				default:
					err = write(set, `DELETE FROM `+table+` WHERE id = ?`, row)
				}
				if (err != nil) != (kind == 2) {
					t.Errorf("statement %d on %s: error = %v", kind, table, err)
				}
			})
		}
		group.Wait()
		want := TableStamp{Rules: attempted[1].Load(), Logs: attempted[2].Load(), Snapshots: attempted[3].Load(), Whitelist: attempted[4].Load()}
		if got := s.Stamp().since(start); got != want {
			t.Fatalf("the stamp moved %+v, but these statements were attempted: %+v", got, want)
		}
	})
}

// TestDataVersionNamesItsConnection pins the third way a copy can go
// stale: a new connection starts its data version over, so a version read
// on one connection says nothing about another. Each reading names the
// connection it came from, and a pool with several connections names the
// one that answered.
func TestDataVersionNamesItsConnection(t *testing.T) {
	s := open(t)
	db := s.DB()
	if _, connection, err := s.DataVersion(); err != nil || connection != 1 {
		t.Fatalf("the first reading came from connection %d (error %v), want 1", connection, err)
	}
	// A second connection is made only when the first is busy: hold its
	// rows open while the version is read again.
	db.SetMaxOpenConns(2)
	rows, err := db.Query(`SELECT 1 UNION ALL SELECT 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("the first row is missing")
	}
	if _, connection, err := s.DataVersion(); err != nil || connection != 2 {
		t.Fatalf("the second reading came from connection %d (error %v), want 2", connection, err)
	}
}
