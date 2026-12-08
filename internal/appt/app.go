// Package appt is the app's state and its wiring to the store, the engine
// and the background services. It knows nothing about drawing: the UI
// package reads this state every frame.
//
// Two kinds of state live here, and they are guarded differently:
//
//   - Data the user edits and the background work reads — mappings, the
//     log, the engine status — is behind a mutex, because goroutines write
//     it and the frame reads it.
//   - The UI's own transient state — which page is shown, which dialog is
//     open, what is typed into a field — is only ever touched on the main
//     thread, inside a frame or an action a frame ran. It needs no lock,
//     and adding one would invite a deadlock between the two.
package appt

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/paths"
	"github.com/lianxin255/jumpboard/internal/services"
	"github.com/lianxin255/jumpboard/internal/store"
)

// Page is the page the window shows.
type Page int

// Pages.
const (
	PageMappings Page = iota
	PageLogs
	PageHistory
	PageTerminal
	PageAIChat
	PageSettings
)

// Status is a short outcome the UI shows as a toast.
type Status struct {
	Text  string
	IsErr bool
	// At is when it was set, so the view can drop it after a while.
	At time.Time
	// Undo, when set, is the action that puts back what the toast just
	// reported. It is how a reversible change avoids a confirmation dialog:
	// the change happens at once and the way back is offered beside it, so
	// the common case costs one click instead of two.
	//
	// It is nil for anything that cannot be undone, and for a plain report
	// like "已应用 3 条映射" — a toast with no undo is not a failure, it is
	// just news.
	Undo *UndoAction
}

// UndoAction is one way back from a change that already happened.
type UndoAction struct {
	// Label is the verb on the button — 撤销, 恢复.
	Label string
	// Run puts the change back. It runs on the background runner, so it may
	// touch the store and the engine.
	Run func() error
}

// ThemeChoice is the appearance the user picked.
type ThemeChoice string

// Theme choices.
const (
	ThemeSystem ThemeChoice = "system"
	ThemeLight  ThemeChoice = "light"
	ThemeDark   ThemeChoice = "dark"
)

// App is the whole application state.
type App struct {
	Paths paths.Paths
	Store *store.Store
	Eng   *engine.Local
	Tpl   *services.Templates
	Log   *services.Logger
	Check *services.Checker
	// rates samples the rules' byte counters once a second, for the detail
	// popover's throughput curve.
	rates *rateSampler
	// watch keeps the table's rule counters fresh: it rereads the engine
	// when a rule's traffic moves and once a second besides, and asks for
	// a frame only when what the table shows changed.
	watch *ruleWatcher
	// conf watches the exported nginx.conf for edits made outside the app.
	conf *confWatch

	// OnChange asks the window for a frame. Set by the UI.
	OnChange func()
	// OnTheme applies the appearance to the window's material, which the
	// sidebar shows through. Set by the UI; nil in tests.
	OnTheme func(ThemeChoice)
	// OnOpenAtLogin applies the start-at-login choice to the desktop's
	// login items. main.go points it at mygo's SetOpenAtLogin, which needs
	// the running app; a test leaves it nil and the choice is only
	// recorded.
	OnOpenAtLogin func(bool) error
	// Clipboard puts text on the system clipboard. main.go points it at
	// mygo's clipboard, which needs the running app; a test leaves it nil
	// and reads Copied instead.
	Clipboard func(string)
	// ReadClipboard takes text off the system clipboard, the inverse of
	// Clipboard, for 粘贴导入. main.go wires it to mygo's; a test sets it
	// to a string it holds, mirroring Copied's memory stance.
	ReadClipboard func() (string, error)
	// ShowWindow brings the main window to the front, for a deeplink
	// that asks to be seen. main.go points it at the dock's Show, which
	// needs the window; a test leaves it nil and a deeplink without it
	// just does nothing about the window.
	ShowWindow func()
	// CheckUpdate asks the update feed for a newer version, returning nil
	// when the app is up to date. main.go points it at mygo's updater,
	// which works only in a packaged build with updates configured; a test
	// leaves it nil and the settings page says updates are unavailable.
	CheckUpdate func(ctx context.Context) (*UpdateInfo, error)
	// InstallUpdate downloads and installs what CheckUpdate found, and
	// RelaunchApp restarts the app once it did. Wired beside CheckUpdate,
	// and nil together with it.
	InstallUpdate func(ctx context.Context, progress func(fraction float64)) error
	// RelaunchApp takes the arguments the new instance starts with. mygo
	// 0.9.0 grew them; the app relaunches with none, so the variadic form
	// is what the hook is typed as rather than something the caller needs.
	RelaunchApp func(args ...string)
	// AppVersion is the running version, for the settings page. Set once
	// in main.go before the window exists.
	AppVersion string
	// SaveDialog and OpenDialog ask the user where to put a file and
	// which files to read. main.go points them at the native dialogs,
	// which need the running app; a test leaves them nil, and the UI
	// treats a nil hook as a dialog the user canceled.
	SaveDialog func(mygo.SaveDialogOptions) (string, error)
	OpenDialog func(mygo.OpenDialogOptions) ([]string, error)
	// Notify posts a desktop notification, for what is worth knowing
	// while the window sits closed in the tray: a rule set that failed to
	// apply, a service that stopped answering. main.go points it at the
	// native notifier; a test leaves it nil and nothing is sent.
	Notify func(title, body string)

	mu sync.Mutex
	// data below is read by the frame and written from goroutines.
	mappings  []model.Mapping
	logs      []model.LogEntry
	snapshots []model.Snapshot
	whitelist []model.WhitelistEntry
	status    Status
	engine    string
	dirty     bool
	busy      bool
	// busyAction is the foreground task a view may name while busy: a
	// config pre-check, an apply, or a service start/stop. It is set by
	// RunAction, not by a button, so the whole window reports one truth.
	busyAction string
	// workspaces is the scene list and activeWS the one whose rules the
	// app runs and shows; both live behind the mutex because CRUD and
	// switches write them from the background goroutines.
	workspaces []model.Workspace
	activeWS   string
	// The settings mirrored into memory — theme, host name, whitelist
	// switch, nginx log reading — sit behind the mutex for the same reason
	// the scene list does: the frame reads them every draw, and Wipe writes
	// them from a background goroutine. A theme the window has been showing
	// all along, changed under it by a wipe, is as much shared state as a
	// scene switch.
	theme        ThemeChoice
	hostName     string
	whitelistOn  bool
	nginxLogRead bool
	// applyErr is why the last apply failed, shown next to the button.
	applyErr string
	// applyErrPort is the port a bind failure named, 0 when the failure
	// was not about a port: the diagnosis uses it to find the one
	// mapping involved without parsing error text.
	applyErrPort int
	// failKind says which action failed, "apply" or "check", so the
	// diagnosis can name the operation the user actually ran.
	failKind string
	// applyWarn is what the engine could not honor, shown once.
	applyWarn string
	// ruleStatus is what each rule is doing, refreshed with the data.
	ruleStatus []engine.RuleStatus
	// copied is the last text CopyAddress put on the clipboard.
	copied string
	// chatLastRequest is the exact last question used for a retry. It is
	// not a new user turn, so retrying never duplicates the conversation.
	chatLastRequest string
	// bg tracks RunBackground's goroutines, so Close can wait them out.
	bg sync.WaitGroup
	// closing is set once Close has begun. A task that asks to start
	// after that is refused, so bg.Add can never race Close's bg.Wait.
	closing bool
	// closers hold the cleanups OnClose registered — the UI's terminal
	// sessions hang up here — run once, before the store closes. Guarded
	// by closeMu, which its own is: a terminal lands from a goroutine.
	closers []func()
	closeMu sync.Mutex
	// applied is set once a rule set has been started, so that the table
	// can tell "not started yet" from "started and not listening".
	applied bool

	// The AI failure diagnosis: diagBusy while the request is out,
	// diagErr when it failed, diagAdvice once it landed.
	diagBusy   bool
	diagErr    string
	diagAdvice *ai.Advice

	// The AI interpretation: interpretBusy while the request is out,
	// interpretErr when it failed, interpretation once it landed.
	// interpretTarget names the file, interpretSource says which entry
	// asked ("import" or "logs"), so the card draws where the
	// question came from.
	//
	// interpretStreaming says fragments are still arriving, and
	// interpretSpinner says nothing has arrived yet. They are separate
	// from interpretBusy on purpose: busy is the request gate and stays
	// up until the reply finishes, while the spinner ends with the first
	// fragment — so the card stops spinning without the gate opening.
	interpretBusy      bool
	interpretStreaming bool
	interpretSpinner   bool
	interpretErr       string
	interpretation     *ai.Interpretation
	interpretTarget    string
	interpretSource    string
	// confImport remembers the last dropped .conf that merged in, so the
	// mappings page can offer to interpret it after the import.
	confImport *ConfImport

	// The AI natural-language filter: filterBusy while the request is
	// out, filterErr when it failed. A landed filter is filterQuery plus
	// its answer — filterIDs is the set of rows the table keeps, and a
	// non-empty filterQuery is what says the filter is on, so "no row
	// matched" (an empty set) stays distinguishable from "no filter".
	filterBusy      bool
	filterErr       string
	filterQuery     string
	filterRationale string
	filterIDs       map[string]bool

	// The AI chat: the open scene's conversations and a mirror of the
	// open conversation — its turns, the reply on its way (chatPartial
	// while chatStreaming delivers fragments) and the drafts waiting for
	// the user's decision. The store holds the truth; these are copies
	// the page reads every frame, behind the mutex because the request
	// goroutine writes them.
	chatLoaded   bool
	chatScene    string
	chatSessions []store.AIChatSession
	chatSession  string
	chatTurns    []ChatTurn
	// chatDrafts are sanitized AIDrafts of the pending set, never raw
	// model output; chatDropped is the reply whose set the user emptied.
	chatDrafts  []AIDraft
	chatDropped int64
	// chatRecovered lists drafts saved by versions without conversations,
	// whose reply is gone: read-only, droppable, never pending.
	chatRecovered []AIDraft
	chatPartial   string
	chatBusy      bool
	chatStarted   time.Time
	chatErr       string
	// chatGen numbers the requests; a fragment from an older one is a
	// late result and lands nowhere. chatReq is the request in flight.
	chatGen uint64
	chatReq *chatRequest

	// The update the last check found, if any, and how far its download
	// got: negative means unknown or not downloading. updateBusy covers a
	// check or an install in flight. Written by the check and install
	// goroutines, read by the settings page.
	updateAvail    *UpdateInfo
	updateProgress float64
	updateBusy     bool

	// UI state: main thread only.
	page     Page
	formOpen bool
	formEdit *model.Mapping
	form     FormValues
	// formErrs are the fields the last save found wrong, cleared when the
	// form is saved or reopened.
	formErrs map[string]string
	// formPortFix is the free port offered when ListenPort is taken, 0
	// when no fix was found or the port is valid.
	formPortFix  int
	templateOpen bool
	confirm      *Confirm
	snapshotView *model.Snapshot
	confViewOpen bool
	pastePending *PastePreview
	openAtLogin  bool
	// showTraffic says the table carries each rule's counters. Off is only
	// quieter: the engine still counts, the detail popover simply stops
	// showing it.
	showTraffic bool
}

// Confirm is a question the user must answer before an action runs.
type Confirm struct {
	Title       string
	Body        string
	Label       string
	Destructive bool
	Run         func() error
}

// New wires the app up: it opens the database, builds the engine and
// loads everything the first frame shows.
func New(p paths.Paths) (*App, error) {
	st, err := store.Open(p.DataDir + "/data.db")
	if err != nil {
		return nil, fmt.Errorf("打开数据库: %w", err)
	}
	if err := st.EnsureLocalHost(); err != nil {
		st.Close()
		return nil, fmt.Errorf("初始化本机主机: %w", err)
	}
	if err := st.EnsureWorkspaces(); err != nil {
		st.Close()
		return nil, fmt.Errorf("初始化场景: %w", err)
	}

	a := &App{
		Paths: p,
		Store: st,
		Eng:   engine.NewLocal(),
		Log:   services.NewLogger(st),
		Check: services.NewChecker(st),
	}
	a.rates = newRateSampler(a.Eng, a.notify)
	a.conf = newConfWatch(p.ExportDir, a.notify)
	a.theme = ThemeChoice(st.Setting(store.SettingTheme, string(ThemeSystem)))
	a.whitelistOn = st.WhitelistOn()
	a.nginxLogRead = st.SettingBool(store.SettingNginxLogRead, true)
	a.openAtLogin = st.SettingBool(store.SettingOpenAtLogin, false)
	a.showTraffic = st.SettingBool(store.SettingShowTraffic, true)
	if name, err := st.HostName(); err == nil && name != "" {
		a.hostName = name
	}
	// The active scene is healed by the store — a stale pointer falls
	// back to the first scene — so what the app holds is always one that
	// exists.
	a.activeWS = st.ActiveWorkspace()

	if err := a.Reload(); err != nil {
		return nil, err
	}
	// Bring the rules up, so that the mappings the user had are forwarding
	// again. A port that cannot be bound is reported rather than fatal: the
	// window still opens, and the rule shows its error.
	spec, err := a.spec()
	if err != nil {
		return nil, err
	}
	if _, err := a.Eng.Apply(spec); err != nil {
		a.Log.Warn("启动时应用规则失败: %v", err)
	}
	a.mu.Lock()
	a.engine = string(a.Eng.Status())
	a.mu.Unlock()

	a.Check.OnResult = func(changed []services.HealthChange) {
		_ = a.Reload()
		a.notifyHealthChanges(changed)
	}
	// The sampler runs beside the checker: the popover's chart reads it, and
	// it asks for a frame each tick that lands a sample.
	a.rates.Start()
	// The rule watcher runs beside it: the table's counters read it, and it
	// asks for a frame when traffic moved them — at once when the engine
	// pokes, and within a second when nothing did.
	a.watch = newRuleWatcher(a.Eng, a.refreshRules, a.notify)
	a.watch.Start()
	// The exported configuration is watched from the start, so an edit made
	// while the app was closed is noticed at the first look too.
	a.conf.start()
	_ = st.TrimLogs(10000)
	return a, nil
}

// OnClose registers a cleanup to run once, before the store closes, when
// the app quits. The UI registers the sessions it owns here — a terminal
// is a program the app started, and quitting should hang it up even
// though this package knows nothing of terminals. Safe from any
// goroutine.
func (a *App) OnClose(fn func()) {
	a.closeMu.Lock()
	a.closers = append(a.closers, fn)
	a.closeMu.Unlock()
}

// runClosers runs the registered cleanups once, first come first run.
func (a *App) runClosers() {
	a.closeMu.Lock()
	fns := a.closers
	a.closers = nil
	a.closeMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// Close stops the background work and closes the database.
//
// The background tasks are waited for first: an Apply still binding ports
// or an Import still writing rows would otherwise race the store closing
// underneath them at quit.
func (a *App) Close() {
	a.runClosers()
	a.Check.Stop()
	if a.watch != nil {
		a.watch.Stop()
	}
	if a.rates != nil {
		a.rates.Stop()
	}
	if a.conf != nil {
		a.conf.Stop()
	}
	_ = a.Eng.Stop()
	// A reply on its way ends with the window: its part is saved under
	// its conversation before the store closes.
	a.mu.Lock()
	a.cancelChatLocked()
	a.closing = true
	a.mu.Unlock()
	a.bg.Wait()
	if a.Store != nil {
		_ = a.Store.Close()
	}
}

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

// notify asks for a frame after the state changed.
func (a *App) notify() {
	if a.OnChange != nil {
		a.OnChange()
	}
}

// notifyUser posts a desktop notification. The hook is nil in tests, and
// the notifier itself stays silent on a desktop that has none, so this is
// always safe to call.
func (a *App) notifyUser(title, body string) {
	if a.Notify != nil {
		a.Notify(title, body)
	}
}

// notifyHealthChanges tells the user about mappings that were healthy and
// stopped answering — the one health transition that is news. A mapping
// that was never checked turning unhealthy is the first look, not a
// change, and recovery is visible in the table when the window opens.
// One notification names them all: a switch that drops half the rules
// should not fire half a dozen banners.
func (a *App) notifyHealthChanges(changed []services.HealthChange) {
	var down []string
	for _, ch := range changed {
		if ch.From == model.HealthHealthy && ch.To == model.HealthUnhealthy {
			down = append(down, ch.Mapping.Name)
		}
	}
	if len(down) == 0 {
		return
	}
	a.Log.Warn("健康检查失败：%s", strings.Join(down, "、"))
	if len(down) == 1 {
		a.notifyUser("JumpBoard", fmt.Sprintf("「%s」健康检查失败，上游没有响应", down[0]))
		return
	}
	a.notifyUser("JumpBoard", fmt.Sprintf("%d 条映射健康检查失败：%s", len(down), strings.Join(down, "、")))
}

// setStatus shows a toast.
func (a *App) setStatus(text string, isErr bool) {
	a.mu.Lock()
	a.status = Status{Text: text, IsErr: isErr, At: time.Now()}
	a.mu.Unlock()
}

// setStatusUndoable shows a toast that carries the way back.
//
// This is the alternative to asking first. A change the user can put back
// does not need a dialog in front of it: the dialog costs every use, the
// undo costs only the ones that were wrong. Reserve Ask for what cannot be
// undone, and for what reaches beyond this machine.
func (a *App) setStatusUndoable(text string, undo *UndoAction) {
	a.mu.Lock()
	a.status = Status{Text: text, At: time.Now(), Undo: undo}
	a.mu.Unlock()
}

// UndoStatus runs the undo the current toast offers, if any, and clears it so
// the same change cannot be put back twice.
func (a *App) UndoStatus() {
	a.mu.Lock()
	undo := a.status.Undo
	a.status.Undo = nil
	a.mu.Unlock()
	if undo == nil || undo.Run == nil {
		return
	}
	a.RunBackground(undo.Run)
}

// Info shows a success toast.
func (a *App) Info(format string, args ...any) { a.setStatus(fmt.Sprintf(format, args...), false) }

// Fail shows an error toast.
func (a *App) Fail(format string, args ...any) { a.setStatus(fmt.Sprintf(format, args...), true) }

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

// Spec exposes the rule set the engine would run, for the export.
func (a *App) Spec() (engine.Spec, error) { return a.spec() }

// EffectiveListenPort 是规则实际监听的端口，也是「这条规则监听哪个端口」唯一的出处：
// 填了就是填的那个；留空的 Web 规则是协议默认端口（HTTP 80、HTTPS 443）；
// 留空的 TCP/UDP 规则没有端口，返回 0。
func EffectiveListenPort(m model.Mapping) int {
	switch {
	case m.ListenPort != 0:
		return m.ListenPort
	case m.Protocol == model.HTTPS:
		return 443
	case m.Protocol == model.HTTP:
		return 80
	}
	return 0
}

// spec builds the engine's rule set from the database.
//
// A whitelist that is on with no addresses is refused: it would block
// every client, including the administrator.
func (a *App) spec() (engine.Spec, error) {
	var wl []string
	if a.Store.WhitelistOn() {
		ips, err := a.Store.EnabledWhitelistIPs()
		if err != nil {
			return engine.Spec{}, err
		}
		if len(ips) == 0 {
			return engine.Spec{}, fmt.Errorf("白名单已开启但没有任何 IP，请先添加或在设置里关闭白名单")
		}
		wl = ips
	}
	mappings, err := a.Store.ListEnabledMappings(a.ActiveWorkspace())
	if err != nil {
		return engine.Spec{}, err
	}
	// 只改交给引擎的副本：留空的 Web 规则带着默认端口进 spec，库里仍是 0。
	runnable := make([]model.Mapping, 0, len(mappings))
	for _, m := range mappings {
		m.ListenPort = EffectiveListenPort(m)
		if m.ListenPort == 0 {
			continue
		}
		runnable = append(runnable, m)
	}
	return engine.Spec{
		Mappings:     runnable,
		WhitelistIPs: wl,
		LogDir:       a.Paths.LogsDir,
	}, nil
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

// RunBackground runs fn off the main thread and asks for a frame when it
// is done, reporting a panic as an error toast rather than crashing.
func (a *App) RunBackground(fn func() error) {
	a.RunAction("", fn)
}

// RunAction is RunBackground with a user-visible action name. A second
// action is refused while one is running, including from another page, so
// an apply and a stop cannot race because two buttons looked independent.
func (a *App) RunAction(action string, fn func() error) {
	a.runBackground(action, fn, true)
}

// runBackground carries the optional action name. Confirmations call it
// from their own background runner with the guard already held, so the
// accepted stop or scene switch reports its action without being refused
// as a second task.
// trackBackground counts one background task for Close to wait for. It
// reports false once Close has begun, so no task starts after the wait.
func (a *App) trackBackground() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closing {
		return false
	}
	a.bg.Add(1)
	return true
}

func (a *App) runBackground(action string, fn func() error, guard bool) {
	if !a.trackBackground() {
		return
	}
	a.mu.Lock()
	if guard && a.busy {
		closing := a.closing
		// 丢掉的这一次要说出来：静默丢弃看起来就是「改了没用」。状态在锁内落账，
		// 和忙碌判定连成一步，首任务随后收尾写下的结果不会反过来被这条迟到的
		// 拒绝盖掉。
		if !closing {
			a.status = Status{Text: refusedText(action), At: time.Now()}
		}
		a.mu.Unlock()
		if !closing {
			// 先把提示送到窗口，再记账：Close 等到 Done 时，通知已经送完。
			a.notify()
		}
		a.bg.Done()
		return
	}
	a.busy, a.busyAction = true, action
	a.mu.Unlock()
	go func() {
		defer a.bg.Done()
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("内部错误: %v", r)
				}
			}()
			err = fn()
		}()
		a.mu.Lock()
		a.busy, a.busyAction = false, ""
		a.mu.Unlock()
		if err != nil {
			a.setStatus(err.Error(), true)
			a.Log.Error("%v", err)
		}
		a.mu.Lock()
		closing := a.closing
		a.mu.Unlock()
		if closing {
			return
		}
		_ = a.Reload()
	}()
}

// refusedText names the step a busy guard dropped and why: on screen, a
// dropped click must not read as one that did nothing.
func refusedText(action string) string {
	step := "这一步"
	switch action {
	case "check":
		step = "「预检」"
	case "apply":
		step = "「应用配置」"
	case "save":
		step = "「保存」"
	case "service":
		step = "「转发服务开关」"
	}
	return "没有执行" + step + "：上一项还在处理，等它结束后再试"
}

// BusyAction returns the action the window should describe while busy.
func (a *App) BusyAction() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busyAction
}
