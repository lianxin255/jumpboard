package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"sync/atomic"
)

// TableStamp counts, for each set of rows the app copies out of the
// database, how many statements this pool has attempted that could have
// changed it.
type TableStamp struct {
	Rules     uint64
	Logs      uint64
	Snapshots uint64
	Whitelist uint64
}

// copiedSets names each set of rows the app copies: the tables it is read
// from, and the tables a write must name to change it — its own, and a
// parent whose delete or update takes its rows along. The rules also follow
// the scenes, because deleting one deletes its rules in the same
// transaction. The schema has no trigger and no view, so nothing else can
// change a copied row: TestCopiedRowsChangeOnlyThroughFollowedTables
// checks that against the schema the Store creates.
var copiedSets = [...]struct {
	name           string
	read, followed []string
}{
	{"rules", []string{"mappings", "workspaces"}, []string{"mappings", "hosts", "workspaces"}},
	{"logs", []string{"app_logs"}, []string{"app_logs"}},
	{"snapshots", []string{"config_snapshots"}, []string{"config_snapshots", "hosts"}},
	{"whitelist", []string{"ip_whitelist"}, []string{"ip_whitelist"}},
}

// One bit per copied set, in copiedSets' order.
const (
	rulesBit uint8 = 1 << iota
	logsBit
	snapshotsBit
	whitelistBit
)

// stampCounts is TableStamp as it is kept — one count per set, so a write
// to the log never contends with a write to a rule — and the number of
// connections the pool has made, which is each connection's id.
type stampCounts struct {
	rules, logs, snapshots, whitelist, connects atomic.Uint64
}

// add moves each count the mask names.
func (c *stampCounts) add(mask uint8) {
	if mask&rulesBit != 0 {
		c.rules.Add(1)
	}
	if mask&logsBit != 0 {
		c.logs.Add(1)
	}
	if mask&snapshotsBit != 0 {
		c.snapshots.Add(1)
	}
	if mask&whitelistBit != 0 {
		c.whitelist.Add(1)
	}
}

// Stamp reports how many statements this pool has attempted that could
// have changed each copied set, and how many connections it has made. A
// client that keeps a copy of query results takes one reading before the
// copy is read and another when the copy is about to be served: equal
// counts mean no statement through this pool could have changed the rows.
//
// Two limits are by design. A commit made by another connection is not
// reported, which DataVersion covers. And a statement is counted by its
// text before anything is known of its outcome, so a refused write and a
// rolled-back one count too: which statements of a batch ran is not known
// on this side, and an extra reread is the whole cost of counting one
// that changed nothing.
func (s *Store) Stamp() TableStamp {
	return TableStamp{
		Rules:     s.stamp.rules.Load(),
		Logs:      s.stamp.logs.Load(),
		Snapshots: s.stamp.snapshots.Load(),
		Whitelist: s.stamp.whitelist.Load(),
	}
}

// DataVersion reports SQLite's data_version and the id of the pooled
// connection it was read on. Two readings from one connection differ when
// another connection committed in between, and only another connection's
// commits move it. That is the change Stamp cannot see: a second Store on
// the file, another process. The value carries no meaning from one
// connection to the next, so a caller keeps the id with it and compares
// two versions only when their ids agree.
func (s *Store) DataVersion() (version int64, connection uint64, err error) {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	if err := conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&version); err != nil {
		return 0, 0, err
	}
	// The id is read off the very connection that ran the statement, so a
	// pool with several connections reports the one that answered.
	err = conn.Raw(func(driverConn any) error {
		serving, ok := driverConn.(interface{ ConnectionID() uint64 })
		if !ok {
			return errors.New("the connection does not say which one it is")
		}
		connection = serving.ConnectionID()
		return nil
	})
	return version, connection, err
}

// writeCounting wraps the driver so that every statement that can change a
// copied set of rows advances that set's count. The app redraws its frame
// several times per input, and a frame that asks SQLite whether its caches
// are still current pays a WAL lock and a thread wakeup each time. A
// counter kept on this side answers that question without a round trip. It
// sees every path, including writes issued through the raw handle, because
// all of them end in the driver.
func writeCounting(inner driver.Connector, stamp *stampCounts) driver.Connector {
	return countingConnector{Connector: inner, stamp: stamp}
}

type countingConnector struct {
	driver.Connector
	stamp *stampCounts
}

func (c countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	id := c.stamp.connects.Add(1)
	return &countingConn{Conn: conn, stamp: c.stamp, id: id}, nil
}

// countingConn keeps the optional interfaces the driver's connection
// carries: dropping one would silently change how database/sql treats the
// connection. The assertions are unchecked on purpose: the connection is
// always the one modernc.org/sqlite v1.60.1 returns, all seven interfaces
// are in its method set, and a driver upgrade that drops one must fail at
// the first statement, in every test, rather than skip a check unnoticed.
type countingConn struct {
	driver.Conn
	stamp *stampCounts
	// id is this connection's place in the pool's count of connections.
	id uint64
}

// ConnectionID names the connection for DataVersion.
func (c *countingConn) ConnectionID() uint64 { return c.id }

func (c *countingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	result, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
	c.count(query)
	return result, err
}

func (c *countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	c.count(query)
	return rows, err
}

func (c *countingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &countingStmt{Stmt: stmt, stamp: c.stamp, mask: changedCopies(query)}, nil
}

func (c *countingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *countingConn) Ping(ctx context.Context) error {
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c *countingConn) ResetSession(ctx context.Context) error {
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *countingConn) IsValid() bool {
	return c.Conn.(driver.Validator).IsValid()
}

// The interfaces without a context are not what database/sql calls — it
// goes to the methods above — but a client that reaches the driver
// connection through Raw can call them. They count the same way, and they
// keep the connection offering what the driver's does: a connection
// without Exec would refuse a client the driver would have served.
func (c *countingConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *countingConn) Exec(query string, args []driver.Value) (driver.Result, error) {
	result, err := c.Conn.(driver.Execer).Exec(query, args)
	c.count(query)
	return result, err
}

func (c *countingConn) Query(query string, args []driver.Value) (driver.Rows, error) {
	rows, err := c.Conn.(driver.Queryer).Query(query, args)
	c.count(query)
	return rows, err
}

// count runs once a statement has been attempted; Stamp says why a write
// counts even when the database refused it.
func (c *countingConn) count(query string) {
	c.stamp.add(changedCopies(query))
}

type countingStmt struct {
	driver.Stmt
	stamp *stampCounts
	mask  uint8
}

func (s *countingStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	result, err := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	s.count()
	return result, err
}

func (s *countingStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	s.count()
	return rows, err
}

// Exec and Query are the statement's interfaces without a context, kept
// for the client that reaches the driver through Raw, as on the
// connection.
func (s *countingStmt) Exec(args []driver.Value) (driver.Result, error) {
	result, err := s.Stmt.Exec(args)
	s.count()
	return result, err
}

func (s *countingStmt) Query(args []driver.Value) (driver.Rows, error) {
	rows, err := s.Stmt.Query(args)
	s.count()
	return rows, err
}

func (s *countingStmt) count() {
	s.stamp.add(s.mask)
}

// changedCopies reports, as one bit per copied set, which sets a statement
// can have changed: it is not a read, and it names a table the set
// follows. The name is looked for anywhere in the text, in any letter
// case, so a quoted name, a schema prefix, a batch and a cascading delete
// all count. A statement the database could not parse counts the same way,
// because which part of a batch ran is not known here.
func changedCopies(query string) uint8 {
	if readOnlyStatement(query) {
		return 0
	}
	lower := strings.ToLower(query)
	var mask uint8
	for i, set := range copiedSets {
		for _, table := range set.followed {
			if strings.Contains(lower, table) {
				mask |= 1 << i
				break
			}
		}
	}
	return mask
}

// readOnlyStatement reports whether a statement cannot have changed stored
// data: a SELECT, alone or behind a WITH list, or a PRAGMA, which changes
// settings and files but never the rows a cached query read. Every other
// shape counts as a write, so a shape it does not recognise can only cause
// an extra reload, never a stale cache.
func readOnlyStatement(query string) bool {
	verb, rest, ok := cutKeyword(query)
	if !ok || secondStatementFollows(rest) {
		return false
	}
	switch verb {
	case "SELECT", "PRAGMA":
		return true
	case "WITH":
		return selectsAfterWith(rest)
	}
	return false
}

// cutKeyword returns the statement's first word in upper case and the text
// after it, stepping over the whitespace and comments in front of it.
func cutKeyword(query string) (verb, rest string, ok bool) {
	rest = skipTrivia(query)
	end := 0
	for end < len(rest) && isLetter(rest[end]) {
		end++
	}
	if end == 0 {
		return "", "", false
	}
	return strings.ToUpper(rest[:end]), rest[end:], true
}

func isLetter(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// secondStatementFollows reports whether text goes on past the first
// statement's end. A semicolon inside a quote or comment belongs to it.
func secondStatementFollows(rest string) bool {
	for rest != "" {
		switch c := rest[0]; {
		case c == ';':
			return skipTrivia(rest[1:]) != ""
		case c == '-' && strings.HasPrefix(rest, "--"):
			rest = after(rest, "\n")
		case c == '/' && strings.HasPrefix(rest, "/*"):
			rest = after(rest, "*/")
		case c == '\'' || c == '"' || c == '`' || c == '[':
			rest = afterQuoted(rest)
		default:
			rest = rest[1:]
		}
	}
	return false
}

// selectsAfterWith reports whether the statement a WITH list leads into is a
// SELECT. The list's table expressions sit inside parentheses, so the first
// SELECT, VALUES, INSERT, UPDATE, DELETE or REPLACE found at parenthesis
// depth zero is the statement's own verb. Comments and quoted names are
// stepped over, so neither can lend the list a verb it does not have.
func selectsAfterWith(rest string) bool {
	for depth := 0; ; {
		rest = skipTrivia(rest)
		if rest == "" {
			return false
		}
		switch c := rest[0]; {
		case c == '(':
			depth++
		case c == ')':
			if depth == 0 {
				return false
			}
			depth--
		case depth == 0 && isLetter(c):
			verb, tail, _ := cutKeyword(rest)
			switch verb {
			case "SELECT", "VALUES":
				return true
			case "INSERT", "UPDATE", "DELETE", "REPLACE":
				return false
			}
			rest = tail
			continue
		case c == '\'' || c == '"' || c == '`' || c == '[':
			rest = afterQuoted(rest)
			continue
		}
		rest = rest[1:]
	}
}

// skipTrivia returns the text after any whitespace and comments in front.
func skipTrivia(text string) string {
	for {
		text = strings.TrimLeft(text, " \t\r\n\f\v")
		switch {
		case strings.HasPrefix(text, "--"):
			text = after(text, "\n")
		case strings.HasPrefix(text, "/*"):
			text = after(text, "*/")
		default:
			return text
		}
	}
}

// after returns the text following marker. An unterminated comment or quote
// ends the scan: a WITH list never reaches a verb that way and counts as a
// write.
func after(text, marker string) string {
	if i := strings.Index(text, marker); i >= 0 {
		return text[i+len(marker):]
	}
	return ""
}

// afterQuoted returns the text after the quoted token text starts with. A
// doubled quote belongs to the token instead of ending it.
func afterQuoted(text string) string {
	quote := text[0]
	if quote == '[' {
		return after(text, "]")
	}
	for text = text[1:]; text != ""; {
		end := strings.IndexByte(text, quote)
		if end < 0 {
			return ""
		}
		text = text[end+1:]
		if text == "" || text[0] != quote {
			return text
		}
		text = text[1:]
	}
	return ""
}
