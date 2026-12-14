package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

// copiedSet is one set of rows Reload reads out of the database. Several
// can be named at once.
type copiedSet uint8

// The sets Reload copies: the rules of the active scene with the scene
// list, the operation log, the apply history and the access list.
const (
	rulesSet copiedSet = 1 << iota
	logsSet
	snapshotsSet
	whitelistSet
)

// published is what Reload has put on the app, taken in one lock hold.
// The slices are the copies the frame reads, so their addresses say
// whether a later Reload read that set again.
type published struct {
	mappings   []model.Mapping
	logs       []model.LogEntry
	snapshots  []model.Snapshot
	whitelist  []model.WhitelistEntry
	workspaces []model.Workspace
	counts     map[string]int
	rulesGen   uint64
	active     string
}

func takePublished(a *App) published {
	a.mu.Lock()
	defer a.mu.Unlock()
	return published{
		mappings:   a.mappings,
		logs:       a.logs,
		snapshots:  a.snapshots,
		whitelist:  a.whitelist,
		workspaces: a.workspaces,
		counts:     a.mappingCounts,
		rulesGen:   a.mappingGen,
		active:     a.activeWS,
	}
}

// sameCopy reports whether two published slices are one and the same
// copy. The older slice stays reachable until the comparison, so a new
// read cannot land on its address and pass for it.
func sameCopy[T any](older, newer []T) bool {
	if len(older) == 0 || len(newer) == 0 {
		return len(older) == len(newer)
	}
	return unsafe.SliceData(older) == unsafe.SliceData(newer)
}

// seedReloadSets puts one row into each set Reload copies, so that every
// set has a copy whose address can be followed.
func seedReloadSets(a *App, mark string) error {
	if err := a.Store.AddLog(model.LogInfo, model.SourceApp, mark+"日志"); err != nil {
		return err
	}
	if err := a.Store.AddSnapshot("server { }", mark+"快照"); err != nil {
		return err
	}
	_, err := a.Store.AddWhitelist("10.0.0.5", mark+"地址")
	return err
}

// TestReloadRereadsOnlyTheSetAWriteReached pins what Reload reads again.
// A write reaches one set, and the next Reload reads that set and leaves
// the other copies as they are: the log and the history are written while
// a frame is on screen, and neither is a reason to read ten thousand
// rules again. What the app shows after each Reload is what the writes
// left.
func TestReloadRereadsOnlyTheSetAWriteReached(t *testing.T) {
	a := newTestApp(t)
	rule, err := a.Store.CreateMapping(a.ActiveWorkspace(), wsMapping("规则", 0, "10.0.0.1", 80))
	if err != nil {
		t.Fatal(err)
	}
	if err := seedReloadSets(a, "旧"); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		name   string
		issue  func() error
		reread copiedSet
	}{
		{"log entry", func() error { return a.Store.AddLog(model.LogInfo, model.SourceApp, "新日志") }, logsSet},
		{"snapshot", func() error { return a.Store.AddSnapshot("server { }", "新快照") }, snapshotsSet},
		{"whitelist entry", func() error {
			_, err := a.Store.AddWhitelist("10.0.0.9", "新地址")
			return err
		}, whitelistSet},
		{"setting", func() error { return a.Store.SetSetting("reload_probe", "1") }, 0},
		{"nothing at all", func() error { return nil }, 0},
		{"rule through the Store", func() error { return a.Store.SetMappingEnabled(rule.ID, false) }, rulesSet},
		{"rule through the raw handle", func() error {
			_, err := a.Store.DB().Exec(`UPDATE mappings SET name = '改名'`)
			return err
		}, rulesSet},
		{"log through the raw handle", func() error {
			_, err := a.Store.DB().Exec(`INSERT INTO app_logs (id, level, source, message, timestamp) VALUES ('raw', 'info', 'app', '直写日志', 1)`)
			return err
		}, logsSet},
		{"refused rule write", func() error {
			// protocol is NOT NULL with no default, so nothing lands. The
			// stamp counts the attempt all the same, and the rules are read
			// again.
			_, err := a.Store.DB().Exec(`INSERT INTO mappings (id, host_id, name) VALUES ('x', 'local', 'x')`)
			if err == nil {
				return errors.New("the write was not refused")
			}
			return nil
		}, rulesSet},
		{"host renamed, which rules and history follow", func() error {
			_, err := a.Store.DB().Exec(`UPDATE hosts SET name = '改名'`)
			return err
		}, rulesSet | snapshotsSet},
	}
	for _, step := range steps {
		before := takePublished(a)
		if err := step.issue(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if err := a.Reload(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		after := takePublished(a)
		for _, set := range []struct {
			name string
			bit  copiedSet
			same bool
		}{
			{"the rules", rulesSet, sameCopy(before.mappings, after.mappings) && before.rulesGen == after.rulesGen},
			{"the log", logsSet, sameCopy(before.logs, after.logs)},
			{"the history", snapshotsSet, sameCopy(before.snapshots, after.snapshots)},
			{"the access list", whitelistSet, sameCopy(before.whitelist, after.whitelist)},
		} {
			if reread := step.reread&set.bit != 0; reread == set.same {
				t.Fatalf("%s: %s reread = %v, want the other way around", step.name, set.name, !set.same)
			}
		}
	}

	final := takePublished(a)
	if len(final.mappings) != 1 || final.mappings[0].Name != "改名" || final.mappings[0].Enabled {
		t.Fatalf("the rules on the app = %+v", final.mappings)
	}
	if got := logsText(final.logs); !slices.Equal(got, []string{"新日志", "旧日志", "直写日志"}) && !slices.Equal(got, []string{"旧日志", "新日志", "直写日志"}) {
		t.Fatalf("the log on the app = %v", got)
	}
	if len(final.snapshots) != 2 || final.snapshots[0].Reason != "新快照" {
		t.Fatalf("the history on the app = %+v", final.snapshots)
	}
	if len(final.whitelist) != 2 {
		t.Fatalf("the access list on the app = %+v", final.whitelist)
	}
}

// logsText lists the messages of the log, oldest last.
func logsText(logs []model.LogEntry) []string {
	out := make([]string, len(logs))
	for i := range logs {
		out[i] = logs[i].Message
	}
	return out
}

// TestReloadWithNothingChangedReadsNoTable is the cost the decision is
// for. After a large rule set, a full log and a history are on the app, a
// Reload with nothing written must ask the store only what it needs to
// know that: two small reads, not the tables again. It took 49 allocations
// at any size when this was written, against 174,560 for these rows when
// every Reload read every table.
func TestReloadWithNothingChangedReadsNoTable(t *testing.T) {
	a := newTestApp(t)
	rules := frameCacheRules(10000)
	for i := range rules {
		rules[i].ID = fmt.Sprintf("rule-%d", i)
	}
	if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), rules); err != nil {
		t.Fatal(err)
	}
	for i := range 500 {
		if err := a.Store.AddLog(model.LogInfo, model.SourceApp, fmt.Sprintf("连接建立 %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 50 {
		if err := a.Store.AddSnapshot("server { }", fmt.Sprintf("apply %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if err := a.Reload(); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 400 {
		t.Fatalf("a Reload with nothing changed allocated %.0f times for %d rules, want at most 400", allocs, len(rules))
	}
}

// TestReloadSeesWhatAnotherConnectionCommitted pins the limit of counting
// this pool's own statements: a commit made by another connection moves no
// count, and Reload must read the set again all the same.
func TestReloadSeesWhatAnotherConnectionCommitted(t *testing.T) {
	a := newTestApp(t)
	other, err := store.Open(a.Paths.DataDir + "/data.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })

	steps := []struct {
		name  string
		issue func() error
		shown func(published) bool
	}{
		{"rule", func() error {
			_, err := other.CreateMapping(a.ActiveWorkspace(), wsMapping("另一连接", 0, "10.0.0.2", 80))
			return err
		}, func(p published) bool { return len(p.mappings) == 1 && p.mappings[0].Name == "另一连接" }},
		{"log entry", func() error { return other.AddLog(model.LogInfo, model.SourceApp, "另一连接的日志") },
			func(p published) bool { return len(p.logs) == 1 && p.logs[0].Message == "另一连接的日志" }},
		{"snapshot", func() error { return other.AddSnapshot("server { }", "另一连接的快照") },
			func(p published) bool {
				return len(p.snapshots) == 1 && p.snapshots[0].Reason == "另一连接的快照"
			}},
		{"whitelist entry", func() error {
			_, err := other.AddWhitelist("10.0.0.9", "另一连接")
			return err
		}, func(p published) bool { return len(p.whitelist) == 1 && p.whitelist[0].Note == "另一连接" }},
	}
	for _, step := range steps {
		if err := step.issue(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if err := a.Reload(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := takePublished(a); !step.shown(got) {
			t.Fatalf("%s: a Reload after another connection's commit still shows %+v", step.name, got)
		}
	}
}

// TestReloadSeesACommitMadeWhileThePoolReconnected pins the part of the
// decision the counts cannot carry. A data version belongs to one
// connection: the next one starts on the same number, so a commit another
// connection made in between reads as no change unless the connection the
// version came from is part of the comparison.
func TestReloadSeesACommitMadeWhileThePoolReconnected(t *testing.T) {
	const committed = "重连期间的提交"
	a := newTestApp(t)
	other, err := store.Open(a.Paths.DataDir + "/data.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	before, oldConnection, err := a.Store.DataVersion()
	if err != nil {
		t.Fatal(err)
	}
	// The pool keeps no idle connection for one statement, which lets the
	// old one go, and keeps them again from then on.
	a.Store.DB().SetMaxIdleConns(0)
	if _, err := a.Store.DB().Exec(`SELECT 1`); err != nil {
		t.Fatal(err)
	}
	a.Store.DB().SetMaxIdleConns(2)
	if err := other.AddLog(model.LogInfo, model.SourceApp, committed); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	after, newConnection, err := a.Store.DataVersion()
	if err != nil {
		t.Fatal(err)
	}
	// The trap itself: the numbers are equal, so only the connections tell
	// the commit apart. A driver that starts a connection on another number
	// leaves this test passing without exercising the trap.
	if before != after || newConnection == oldConnection {
		t.Fatalf("versions %d (connection %d) and %d (connection %d): the commit shows in the number or the connection never changed",
			before, oldConnection, after, newConnection)
	}
	if got := takePublished(a); !slices.Contains(logsText(got.logs), committed) {
		t.Fatalf("after the reconnection a Reload shows the log %v, without %q", logsText(got.logs), committed)
	}
}

// TestReloadFollowsASceneSwitchWithoutARuleWrite: which rules are shown
// follows a setting, and switching scenes writes that and no table the
// rules follow. Reload must read the other scene's rules all the same.
func TestReloadFollowsASceneSwitchWithoutARuleWrite(t *testing.T) {
	a := newTestApp(t)
	home := createHomeWorkspace(t, a)
	addRule(t, a, store.DefaultWorkspaceID, wsMapping("office", 9201, "10.0.0.1", 3306))
	addRule(t, a, home.ID, wsMapping("home", 9202, "10.0.0.2", 3306))
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := takePublished(a); len(got.mappings) != 1 || got.mappings[0].Name != "office" {
		t.Fatalf("the rules of the first scene = %+v", got.mappings)
	}

	if err := a.Store.SetActiveWorkspace(home.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := takePublished(a); got.active != home.ID || len(got.mappings) != 1 || got.mappings[0].Name != "home" {
		t.Fatalf("after the switch the app shows scene %q with rules %+v", got.active, got.mappings)
	}
}

// samePublishedAs says whether what the app shows is what a connection
// reading the database now gets. Sets whose order can tie — the access
// list sorts by a millisecond timestamp — are compared regardless of order.
func samePublishedAs(p published, fresh *store.Store) (string, bool) {
	active := fresh.ActiveWorkspace()
	mappings, err := fresh.ListMappings(active)
	if err != nil {
		return err.Error(), false
	}
	logs, err := fresh.ListLogs(500)
	if err != nil {
		return err.Error(), false
	}
	snaps, err := fresh.ListSnapshots(50)
	if err != nil {
		return err.Error(), false
	}
	wl, err := fresh.ListWhitelist()
	if err != nil {
		return err.Error(), false
	}
	workspaces, err := fresh.ListWorkspaces()
	if err != nil {
		return err.Error(), false
	}
	counts, err := fresh.MappingCountsByWorkspace()
	if err != nil {
		return err.Error(), false
	}

	switch {
	case p.active != active:
		return fmt.Sprintf("the app shows scene %q, the database holds %q", p.active, active), false
	case !slices.EqualFunc(p.mappings, mappings, func(x, y model.Mapping) bool {
		return x.ID == y.ID && x.Name == y.Name && x.Enabled == y.Enabled && x.HealthStatus == y.HealthStatus
	}):
		return fmt.Sprintf("the app shows rules %+v, the database holds %+v", ruleNames(p.mappings), ruleNames(mappings)), false
	case !slices.EqualFunc(p.logs, logs, func(x, y model.LogEntry) bool { return x.ID == y.ID && x.Message == y.Message }):
		return fmt.Sprintf("the app shows the log %v, the database holds %v", logsText(p.logs), logsText(logs)), false
	case !slices.EqualFunc(p.snapshots, snaps, func(x, y model.Snapshot) bool { return x.ID == y.ID && x.Reason == y.Reason }):
		return fmt.Sprintf("the app shows history %+v, the database holds %+v", p.snapshots, snaps), false
	case !slices.Equal(whitelistNotes(p.whitelist), whitelistNotes(wl)):
		return fmt.Sprintf("the app shows the access list %v, the database holds %v", p.whitelist, wl), false
	case len(p.workspaces) != len(workspaces):
		return fmt.Sprintf("the app shows scenes %+v, the database holds %+v", p.workspaces, workspaces), false
	case !maps.Equal(p.counts, counts):
		return fmt.Sprintf("the app shows counts %v, the database holds %v", p.counts, counts), false
	}
	return "", true
}

func ruleNames(mappings []model.Mapping) []string {
	out := make([]string, len(mappings))
	for i := range mappings {
		out[i] = mappings[i].Name
	}
	return out
}

// whitelistNotes sorts an access list by row id, so two reads that ordered
// same-millisecond entries differently still compare equal.
func whitelistNotes(wl []model.WhitelistEntry) []string {
	out := make([]string, len(wl))
	for i := range wl {
		out[i] = fmt.Sprintf("%d %s", wl[i].ID, wl[i].IP)
	}
	slices.Sort(out)
	return out
}

// TestPropReloadPublishesWhatTheDatabaseHolds interleaves every kind of
// write Reload's decision rests on — through the app's own store, through
// the raw handle, a cascading delete, a second connection, a scene switch
// — with Reloads. After each Reload what the app shows is what a third
// connection reads fresh: a set may be left as it is only when it is what
// the database holds.
func TestPropReloadPublishesWhatTheDatabaseHolds(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		other, err := store.Open(a.Paths.DataDir + "/data.db")
		if err != nil {
			t.Fatalf("opening a second connection: %v", err)
		}
		t.Cleanup(func() { _ = other.Close() })
		fresh, err := store.Open(a.Paths.DataDir + "/data.db")
		if err != nil {
			t.Fatalf("opening a third connection: %v", err)
		}
		t.Cleanup(func() { _ = fresh.Close() })
		home, err := a.Store.CreateWorkspace("家里")
		if err != nil {
			t.Fatal(err)
		}
		scenes := []string{store.DefaultWorkspaceID, home.ID}

		ops := []struct {
			name  string
			issue func(n int) error
		}{
			{"rule created", func(int) error {
				if err := a.Store.EnsureLocalHost(); err != nil {
					return err
				}
				_, err := a.Store.CreateMapping(a.ActiveWorkspace(), wsMapping("规则", 0, "10.0.0.1", 80))
				return err
			}},
			{"rule toggled through the raw handle", func(int) error {
				_, err := a.Store.DB().Exec(`UPDATE mappings SET enabled = 1 - enabled`)
				return err
			}},
			{"rules deleted through the raw handle", func(int) error {
				_, err := a.Store.DB().Exec(`DELETE FROM mappings`)
				return err
			}},
			{"log entry", func(int) error { return a.Store.AddLog(model.LogInfo, model.SourceApp, "连接建立") }},
			{"log trimmed through the raw handle", func(int) error {
				_, err := a.Store.DB().Exec(`DELETE FROM app_logs WHERE rowid % 2 = 0`)
				return err
			}},
			{"snapshot", func(int) error {
				// The history belongs to the local host, which an earlier
				// step may have deleted.
				if err := a.Store.EnsureLocalHost(); err != nil {
					return err
				}
				return a.Store.AddSnapshot("server { }", "apply")
			}},
			{"access list entry", func(n int) error {
				_, err := a.Store.AddWhitelist(fmt.Sprintf("10.%d.%d.1", n%200, n%250), "probe")
				return err
			}},
			{"access list disabled through the raw handle", func(int) error {
				_, err := a.Store.DB().Exec(`UPDATE ip_whitelist SET enabled = 0`)
				return err
			}},
			{"host deleted, taking rules and history along", func(int) error {
				_, err := a.Store.DB().Exec(`DELETE FROM hosts WHERE id = 'local'`)
				return err
			}},
			{"scene renamed through the raw handle", func(int) error {
				_, err := a.Store.DB().Exec(`UPDATE workspaces SET name = '改名'`)
				return err
			}},
			{"scene switch", func(n int) error { return a.Store.SetActiveWorkspace(scenes[n%len(scenes)]) }},
			{"setting", func(int) error { return a.Store.SetSetting("reload_probe", "1") }},
			{"refused rule write", func(int) error {
				_, err := a.Store.DB().Exec(`INSERT INTO mappings (id, host_id, name) VALUES ('dup', 'local', 'x')`)
				if err == nil {
					return errors.New("the write was not refused")
				}
				return nil
			}},
			{"rule through another connection", func(int) error {
				_, err := other.DB().Exec(`UPDATE mappings SET name = '另一连接'`)
				return err
			}},
			{"log through another connection", func(int) error {
				return other.AddLog(model.LogInfo, model.SourceApp, "另一连接的日志")
			}},
			{"history through another connection", func(int) error {
				_, err := other.DB().Exec(`DELETE FROM config_snapshots`)
				return err
			}},
			{"access list through another connection", func(int) error {
				_, err := other.DB().Exec(`UPDATE ip_whitelist SET enabled = 1`)
				return err
			}},
			{"pool reconnected", func(int) error {
				a.Store.DB().SetMaxIdleConns(0)
				if _, err := a.Store.DB().Exec(`SELECT 1`); err != nil {
					return err
				}
				a.Store.DB().SetMaxIdleConns(2)
				return nil
			}},
			{"nothing", func(int) error { return nil }},
		}
		for n := rapid.IntRange(1, 25).Draw(t, "steps"); n > 0; n-- {
			op := &ops[rapid.IntRange(0, len(ops)-1).Draw(t, "operation")]
			if err := op.issue(n); err != nil {
				t.Fatalf("%s: %v", op.name, err)
			}
			if err := a.Reload(); err != nil {
				t.Fatalf("after %s: %v", op.name, err)
			}
			if why, ok := samePublishedAs(takePublished(a), fresh); !ok {
				t.Fatalf("after %s, %s", op.name, why)
			}
		}
	})
}

// TestReloadThatRacedWithAWriteReadsTheSetAgain: Reload is called from
// several goroutines at once — an action, the health check and a log line
// each ask for one — so a write can land between another Reload's reads and
// its end. The stamp and the data version are both taken before the rows
// for that reason. Taken after, a Reload that read the log just before a
// write would publish the old log under a stamp or a version that already
// counts the write, and every later Reload would take the old log for
// current. Here one goroutine writes — through this pool, which moves the
// stamp, and through a second connection, which moves only the version —
// and looks for its write while others Reload; a write that never reaches
// the app is that stale copy.
func TestReloadThatRacedWithAWriteReadsTheSetAgain(t *testing.T) {
	a := newTestApp(t)
	other, err := store.Open(a.Paths.DataDir + "/data.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if err := a.Reload(); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	defer func() {
		close(stop)
		readers.Wait()
	}()

	for i := range 200 {
		message := fmt.Sprintf("第 %d 条", i)
		// Every other write is another connection's: it moves no count,
		// so only the data version read before the rows can bring it back.
		write := a.Store.AddLog
		if i%2 == 1 {
			write = other.AddLog
		}
		if err := write(model.LogInfo, model.SourceApp, message); err != nil {
			t.Fatal(err)
		}
		// A reader that began before the write may publish what it read
		// after these Reloads, as it always could. Its stamp is older than
		// the write, so one more Reload reads again. A copy published under
		// a stamp that already counts the write is never read again, and
		// that is what the deadline waits out.
		deadline := time.Now().Add(2 * time.Second)
		for reloads := 0; ; reloads += 3 {
			for range 3 {
				if err := a.Reload(); err != nil {
					t.Fatal(err)
				}
			}
			if slices.Contains(logsText(takePublished(a).logs), message) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("write %q never reached the app, through %d Reloads after it", message, reloads)
			}
		}
	}
}

// TestPublishedCopiesAreNeverHandedOutTwice guards the comparison the
// tests above stand on: two reads of a set that changed hand back two
// copies, and the address of a copy the caller still holds is its own.
func TestPublishedCopiesAreNeverHandedOutTwice(t *testing.T) {
	a := newTestApp(t)
	if err := seedReloadSets(a, "旧"); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	first := takePublished(a)
	if err := a.Store.AddLog(model.LogInfo, model.SourceApp, "新日志"); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if second := takePublished(a); sameCopy(first.logs, second.logs) {
		t.Fatal("a log that grew was published as the same copy")
	}
	if len(first.logs) != 1 || first.logs[0].Message != "旧日志" {
		t.Fatalf("the copy the caller held changed under it: %v", logsText(first.logs))
	}
}

// TestReloadDoesNotReadAcrossAnOpenWrite pins the premise the freshness
// of a kept copy rests on (scripts/proofs/reload_freshness.smt2, part
// one). A write is counted when it is attempted and shows in the rows
// only once its transaction commits. Reload never reads between the two,
// because the transaction holds the pool's one connection and Reload
// waits for it. On a pool with room for a second connection Reload
// returns while the write is still open, and the proof no longer
// describes it.
func TestReloadDoesNotReadAcrossAnOpenWrite(t *testing.T) {
	a := newTestApp(t)
	addRule(t, a, a.ActiveWorkspace(), wsMapping("原名", 9301, "10.0.0.1", 80))
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}

	tx, err := a.Store.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE mappings SET name = '开着的事务'`); err != nil {
		t.Fatal(err)
	}

	reloaded := make(chan error, 1)
	go func() { reloaded <- a.Reload() }()
	// Either Reload queues for the connection the transaction holds, or it
	// has returned. The second is what must not happen.
	deadline := time.Now().Add(5 * time.Second)
	for a.Store.DB().Stats().WaitCount == 0 {
		select {
		case err := <-reloaded:
			t.Fatalf("a Reload returned with error %v while a write was still open: it read across the transaction", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the Reload neither returned nor queued for the connection")
		}
		time.Sleep(time.Millisecond)
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-reloaded:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the Reload did not return after the commit")
	}
	if got := takePublished(a); len(got.mappings) != 1 || got.mappings[0].Name != "开着的事务" {
		t.Fatalf("after the commit a Reload shows rules %v", ruleNames(got.mappings))
	}
}
