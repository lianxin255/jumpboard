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
package app

import (
	"context"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/paths"
	"github.com/lianxin255/jumpboard/internal/services"
	"github.com/lianxin255/jumpboard/internal/store"
	"sync"
	"time"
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
	mappings []model.Mapping
	// mappingGen counts the publications of mappings. Reload is the only
	// writer: it bumps the count in the same lock hold that swaps the
	// slice, so a frame cache keyed by it can only be served against the
	// slice it was built from.
	mappingGen uint64
	logs       []model.LogEntry
	snapshots  []model.Snapshot
	whitelist  []model.WhitelistEntry
	status     Status
	engine     string
	dirty      bool
	busy       bool
	// busyAction is the foreground task a view may name while busy: a
	// config pre-check, an apply, or a service start/stop. It is set by
	// RunAction, not by a button, so the whole window reports one truth.
	busyAction string
	// workspaces is the scene list and activeWS the one whose rules the
	// app runs and shows; both live behind the mutex because CRUD and
	// switches write them from the background goroutines.
	workspaces []model.Workspace
	activeWS   string
	// mappingCounts is published with workspaces by Reload. The scene
	// menu is redrawn every frame while open; querying SQLite from that
	// draw made an unchanged popup repeat the same table scan indefinitely.
	mappingCounts map[string]int
	// loaded is the stamp and the data version the published copies were
	// read under, loadedConnection the pooled connection that version was
	// read on, and loadedValid whether they may still be taken for
	// current. Reload reads a set again only when one of these moved since
	// the copy was read.
	loaded           store.TableStamp
	loadedVersion    int64
	loadedConnection uint64
	loadedValid      bool
	// suggestionCache keeps the form's autocomplete lists between frames.
	// The store's write epoch travels with each entry, so a direct write
	// invalidates it before it can be served again.
	suggestionCache [suggestionKindCount]suggestionCacheEntry
	// chatMappingCache keeps only the rule versions pending chat edits are
	// checked against. The page copies are rebuilt on every view, so caching
	// whole drafts here would defeat that snapshot boundary.
	chatMappingCache map[string]chatMappingFingerprint
	chatMappingStamp uint64
	chatMappingValid bool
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
	// ruleStatus is what each rule is doing, refreshed with the data, and
	// ruleIndex finds a row of it by mapping id — the first row of a
	// duplicated id. Both are replaced together, by setRules, and neither
	// is edited in place: a frame may still be reading the last rows.
	ruleStatus []engine.RuleStatus
	ruleIndex  map[string]int
	// ai holds the AI endpoint settings as the store last saved them. The
	// frame reads them on every draw, so they are mirrored rather than
	// fetched: SetAI and its kin write the store first and this second,
	// and a wipe reloads it with the other settings.
	ai aiSettings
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
	// filterGen counts the publications of the state above. The set is
	// replaced whole, never written in place, so a frame can keep what it
	// derived from one publication until the count moves.
	filterGen uint64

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
	a.ai = aiSettingsOf(st)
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
