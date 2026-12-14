package app

import (
	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
)

// refreshEngine copies the engine's state into what the frame reads.
func (a *App) refreshEngine() {
	status := string(a.Eng.Status())
	rules := a.Eng.Rules()
	a.mu.Lock()
	a.engine = status
	a.setRules(rules)
	a.mu.Unlock()
}

// EngineApplied reports whether the rules have been started at least once,
// so that a row's "not listening" state means something.
func (a *App) EngineApplied() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.applied
}

// Copied returns the text of the last successful copy, for the tests.
func (a *App) Copied() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.copied
}

// RuleState reports whether a mapping is listening, for its row.
func (a *App) RuleState(mappingID string) (bool, string) {
	return a.Eng.RuleState(mappingID)
}

// RuleInfo returns the counters of a mapping's rule, for its row.
func (a *App) RuleInfo(mappingID string) engine.RuleStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i, ok := a.ruleIndex[mappingID]; ok {
		return a.ruleStatus[i]
	}
	return engine.RuleStatus{}
}

// RuleStatus returns what each rule is doing, for the table.
func (a *App) RuleStatus() []engine.RuleStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]engine.RuleStatus(nil), a.ruleStatus...)
}

// Throughput returns a rule's throughput history, one sample per second
// oldest-first, for the popover's chart.
func (a *App) Throughput(mappingID string) []float64 {
	if a.rates == nil {
		return nil
	}
	return a.rates.throughput(mappingID)
}

// CurrentRate is a rule's latest throughput in bytes per second, 0 with no
// sample yet.
func (a *App) CurrentRate(mappingID string) float64 {
	if a.rates == nil {
		return 0
	}
	return a.rates.current(mappingID)
}

// Reload rereads what the UI shows and asks for a frame. A set of rows is
// read again only when nothing could have changed it since the copy on the
// app was read: no statement through this pool names a table the set
// follows, no other connection has committed, and, for the rules, the
// active scene is the same. A commit by another connection is learned from
// SQLite's data version, which each connection keeps for itself, so two
// versions are compared only when they were read on one connection.
//
// The stamp is read before the rows, and each of its counts moves after
// its statement ran, so a write that lands during the reads leaves the
// stamp behind: the copy is published, and the next Reload reads the set
// again. The data version is read before the rows for the same reason: a
// commit another connection makes during the reads moves it, and a
// version taken after the reads would already count that commit.
func (a *App) Reload() error {
	st := a.Store
	// The active scene is the store's word: a switch wrote it there, and
	// a stale in-memory id — after a wipe, say — must not outlive the
	// rows it named.
	active := st.ActiveWorkspace()
	stamp := st.Stamp()
	version, connection, versionErr := st.DataVersion()
	a.mu.Lock()
	// The copies are current when nothing moved since they were read. A
	// data version that could not be read says nothing, and neither does
	// one read on another connection.
	current := a.loadedValid && versionErr == nil && connection == a.loadedConnection &&
		version == a.loadedVersion
	rulesCurrent := current && stamp.Rules == a.loaded.Rules && active == a.activeWS
	logsCurrent := current && stamp.Logs == a.loaded.Logs
	historyCurrent := current && stamp.Snapshots == a.loaded.Snapshots
	whitelistCurrent := current && stamp.Whitelist == a.loaded.Whitelist
	mappings, workspaces, counts := a.mappings, a.workspaces, a.mappingCounts
	logs, snaps, wl := a.logs, a.snapshots, a.whitelist
	a.mu.Unlock()

	var err error
	if !rulesCurrent {
		if mappings, err = st.ListMappings(active); err != nil {
			return err
		}
		if workspaces, err = st.ListWorkspaces(); err != nil {
			return err
		}
		// The scene menu ignored count-read failures before this snapshot
		// existed and drew zero. Keep that fallback while removing its
		// per-frame query from the popup.
		counts, _ = st.MappingCountsByWorkspace()
	}
	if !logsCurrent {
		if logs, err = st.ListLogs(500); err != nil {
			return err
		}
	}
	if !historyCurrent {
		if snaps, err = st.ListSnapshots(50); err != nil {
			return err
		}
	}
	if !whitelistCurrent {
		if wl, err = st.ListWhitelist(); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.activeWS = active
	if !rulesCurrent {
		// A new slice goes with a new generation, swapped in one lock
		// hold: a frame cache keyed by the generation is only ever served
		// against the slice it was built from.
		a.mappingGen++
		a.mappings, a.workspaces, a.mappingCounts = mappings, workspaces, counts
	}
	a.logs, a.snapshots, a.whitelist = logs, snaps, wl
	a.loaded, a.loadedVersion, a.loadedConnection = stamp, version, connection
	a.loadedValid = versionErr == nil
	a.mu.Unlock()
	a.refreshEngine()
	a.notify()
	return nil
}

// MappingState returns the rules and the state drawn beside them. Reload
// publishes new slices, so callers must treat the returned mappings as
// read-only and can keep using them after a later reload.
func (a *App) MappingState() (mappings []model.Mapping, busy bool, engine string, dirty bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mappings, a.busy, a.engine, a.dirty
}

// mappingSet returns the rules with the generation they were published
// under, both from one lock hold: the frame's caches are keyed by the
// generation, so a key must never travel apart from the slice it names.
// Like MappingState's, the slice is read-only for the caller.
func (a *App) mappingSet() ([]model.Mapping, uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mappings, a.mappingGen
}

// Busy reports whether a foreground task holds the window.
func (a *App) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

// Snapshot returns what the frame draws, copied so that the frame can walk
// it without holding the lock.
func (a *App) Snapshot() (mappings []model.Mapping, logs []model.LogEntry,
	snaps []model.Snapshot, wl []model.WhitelistEntry, engine string, dirty, busy bool, status Status) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]model.Mapping(nil), a.mappings...),
		append([]model.LogEntry(nil), a.logs...),
		append([]model.Snapshot(nil), a.snapshots...),
		append([]model.WhitelistEntry(nil), a.whitelist...),
		a.engine, a.dirty, a.busy, a.status
}

// markDirty records that the database and the running configuration
// differ, which the apply button shows.
func (a *App) markDirty() {
	a.mu.Lock()
	a.dirty = true
	a.mu.Unlock()
}

// Dirty reports whether a configuration is waiting to be applied.
func (a *App) Dirty() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dirty
}
