package appt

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
	a.ruleStatus = rules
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
	rules := a.ruleStatus
	a.mu.Unlock()
	for _, r := range rules {
		if r.MappingID == mappingID {
			return r
		}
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

// Reload rereads everything the UI shows and asks for a frame.
func (a *App) Reload() error {
	// The active scene is the store's word: a switch wrote it there, and
	// a stale in-memory id — after a wipe, say — must not outlive the
	// rows it named.
	active := a.Store.ActiveWorkspace()
	mappings, err := a.Store.ListMappings(active)
	if err != nil {
		return err
	}
	logs, err := a.Store.ListLogs(500)
	if err != nil {
		return err
	}
	snaps, err := a.Store.ListSnapshots(50)
	if err != nil {
		return err
	}
	wl, err := a.Store.ListWhitelist()
	if err != nil {
		return err
	}
	workspaces, err := a.Store.ListWorkspaces()
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.activeWS = active
	a.mappings, a.logs, a.snapshots, a.whitelist = mappings, logs, snaps, wl
	a.workspaces = workspaces
	a.mu.Unlock()
	a.refreshEngine()
	a.notify()
	return nil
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
