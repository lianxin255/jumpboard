package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lianxin255/jumpboard/internal/model"
	"sync"
	"time"
)

// View is the window's content: it draws the app from its state.
//
// The fields below the app are the view's own: the text in the search
// box, the table's scroll and choice, and the renderers' caches. They are
// only touched inside a frame, on the main thread.
type View struct {
	App *App

	query  string
	filter int
	// groupFilter is the group the chips row picked, "" for 全部. Like the
	// query it is the view's own: it narrows what the table shows, not what
	// the app holds.
	groupFilter string
	// The table's inputs, kept from the frame before. Each entry is keyed
	// by the rule book's generation, which Reload moves whenever it
	// publishes new rules: a frame that redraws the same search gets the
	// same rows without walking the whole book again.
	rows      []model.Mapping
	rowsKey   tableRowsKey
	groups    []string
	groupsGen uint64
	// live holds the ids the rule book still has, for dropping chosen
	// rows that are gone. It is built only while a choice is open.
	live    map[string]bool
	liveGen uint64
	// hay is each published rule's search text, in the rule's position,
	// built on the first search of its generation.
	hay    []string
	hayGen uint64
	// aiRows is the table's list under a landed AI filter, rebuilt when
	// the rows it narrowed or the filter's own publication move.
	aiRows    []model.Mapping
	aiRowsKey aiRowsKey
	// aiFilterPrompt is what the natural language filter's input holds.
	// The ask and its answer live in the app, like the busy state of
	// every other AI path; this is only the text, with v.query's
	// main-thread home.
	aiFilterPrompt string
	table          ui.ListState
	// chosen is the rows the table has chosen, by mapping id: a click
	// chooses one, ⌘-click adds or takes one out, ⇧-click a run, ⌘A all
	// shown. A drag of a chosen row carries the whole choice, so several
	// rules move as one block. Like the table's other row state, the
	// choice follows its rows — the Key's ids — through filtering,
	// reordering and reloading.
	chosen ui.Selection[string]
	// detailID is the mapping whose detail popover is open, "" for none.
	// One popover at a time: opening another row's 详情 closes the first.
	detailID string
	// halo drives the arrival sweep that plays when the page changes.
	halo      haloState
	haloSweep haloSweep
	// pendingDot is the amber strip's dot, bound so its pulse has an
	// identity across frames; pendingDotStarted seeds it at rest once.
	pendingDot        ui.Handle
	pendingDotStarted bool

	// The forms' own state, which the app's state does not need to know
	// about until it is saved.
	whitelistIP   string
	whitelistNote string
	logTab        int
	logLevel      int
	logQuery      string
	// The scene card's own state: the name a new scene would take, and
	// the row being renamed with the text its field holds. Main thread
	// only, like the whitelist's fields.
	wsNewName    string
	wsRenameID   string
	wsRenameName string
	// The AI chat page's own state: the composer's buffer and the
	// conversation list's scroll place, which follows the newest message
	// until the user scrolls up. The conversation itself lives in the
	// app, like every other AI feature's state; these are only the
	// field and the list, with the whitelist fields' main-thread home.
	chatInput     string
	chatListState ui.ListState
	// chatSidebarOpen is the conversation list's overlay on a narrow
	// window (wide windows show it beside the chat). chatCtxOpen is the
	// header's "what gets sent" panel. chatEditing is the user turn being
	// edited (0 = none): its text sits in the composer with the edit bar.
	// chatFocus asks the composer to take the focus on its next frame.
	// chatReviewOpen is the draft review panel, on chatReviewTurn's card
	// (0 = the latest card); chatDraftEdits and chatDraftErrs hold what the
	// user typed into its fields and what the app said about it, for as
	// long as the panel stays open.
	chatSidebarOpen bool
	chatCtxOpen     bool
	chatReviewOpen  bool
	chatReviewTurn  int64
	chatDraftEdits  map[int64]*chatDraftEdit
	chatDraftErrs   map[int64]map[string]string
	chatEditing     int64
	chatFocus       bool
	// The log and history lists keep their scroll position in the view:
	// a ListState built inside a frame forgets it every frame, so the
	// list could never be scrolled past its first page.
	logList     ui.ListState
	historyList ui.ListState
	// historyChosenID is the history page's chosen snapshot — the one the
	// reading pane shows. The view's own main-thread state, like the
	// settings group it sits beside.
	historyChosenID string
	nginxAccess     []string
	nginxErrors     []string
	nginxLoadedAt   int64
	settingsName    string
	nameLoaded      bool
	// settingsSection is the settings nav's chosen group, one of the ids
	// settingsSections lists. The view's own main-thread state, like the
	// log tab it sits beside.
	settingsSection int

	// confEditor is the read-only configuration viewer's editor state,
	// held here so the buffer is not rebuilt each frame.
	confEditor *editor.State

	// The terminal page is a set of session tabs — a local shell, a probe of
	// a forwarded port, a serial device — which the user opens and closes
	// on their own. The sessions are started off the frame — the emulator
	// library may be a first-run download, a dial to a dead port takes a
	// moment, and opening a serial port can block — so the goroutines
	// write the fields behind termMu and the frame reads a snapshot, the
	// AI settings card's pattern. Each tab carries its own mutable state,
	// which is what keeps two sessions from tripping over each other.
	termMu      sync.Mutex
	termTabs    []*tabSession
	termActive  int
	termSeq     int
	termNewKind int
	termInit    sync.Once

	// Last status shown as a toast, so that it is not added every frame.
	shownStatusAt   time.Time
	shownStatusText string
	// searchBorn counts ⌘F presses. AutoFocus only works on the frame an
	// element is born, so the shortcut changes the search box's Key: the
	// field is reborn and takes the caret, no clicking needed.
	searchBorn int

	// AI settings, loaded once from the store. The model list is filled by
	// 拉取模型, whose goroutine writes it, so it sits behind aiMu and the
	// frame reads a snapshot.
	aiSettingsLoaded bool
	aiBaseURL        string
	aiModel          string
	// aiDiagModel is the optional 诊断/解读模型 field; empty means the
	// main model, which is what its placeholder says.
	aiDiagModel string
	aiKey       string
	aiKeySet    bool
	aiMu        sync.Mutex
	aiModels    []string
	aiFetching  bool
	aiListErr   string
	// aiProbing and aiProbeNote are the settings page's connection test:
	// only the frame reads them; the background probe writes behind aiMu.
	aiProbing   bool
	aiProbeNote string
	// aiSuggest is the first model of a landed fetch, offered once. The
	// goroutine only writes this; the frame applies it to aiModel itself,
	// so the field the TextInput buffers is never touched off the frame's
	// thread.
	aiSuggest string
	// modelPicker shows the fetched list under the model field.
	modelPicker bool
	// workspaceChoice is the scene select's draft. It only follows the
	// active scene after a completed switch: a cancelled dirty-scene
	// confirmation must not change the trigger before the engine changes.
	workspaceChoice string
	workspaceLoaded string
}

// NewView returns the window's content for an app.
func NewView(a *App) func(c *ui.Context) {
	v := &View{App: a}
	return v.draw
}

// draw builds one frame.
func (v *View) draw(c *ui.Context) {
	// The toolkit's theme is reset every frame, so the palette is applied
	// at the start of each one. Following the desktop needs the appearance
	// it reports, which is the theme the frame started with.
	systemDark := c.Theme().Dark
	t := TokensFor(v.App.Theme(), systemDark)
	c.SetTheme(theme(t))

	// The sidebar material shows wherever nothing is painted. The content
	// column always paints, so the frost stays in the rail. Without a
	// material the rail paints its own frost color and the layout is the
	// same.
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(t.Canvas)
	}

	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		v.sidebar(c, t)
		ui.Column(c).Grow(1).MinWidth(0).Background(t.Canvas).Children(func() {
			// The window bar first, then the page: the bar carries the
			// page's mark and name, so the page itself starts with its
			// tools instead of a title of its own.
			v.windowHeader(c, t, v.headerTrailing())
			// The arrival halo sweeps the content once when the page
			// changes. It is clipped to this column, so it never reaches
			// the rail, and it passes the pointer through, so it never
			// swallows a click.
			//
			// The sweep is animated by the toolkit's own clock: a
			// self-scheduled c.After loop would keep the window awake for
			// its whole duration, which stalls anything waiting for a
			// settled frame.
			arrived := v.halo.haloStart(v.App.Page())
			v.body(c, t)
			if arrived || v.haloSweep.Live() {
				w, h := c.Size()
				// IgnoreInput as well as PassThrough: the sweep sits over
				// the page, and a layer that answered the pointer would eat
				// the click that opened the page in the first place.
				ui.Box(c).Absolute().Left(0).Top(0).Width(w - SidebarW).Height(h).
					ClipX().PassThrough().IgnoreInput(true).Children(func() {
					v.haloSweep.draw(c, t, arrived, w-SidebarW, h)
				})
			}
		})
	})
	v.dialogs(c, t)
	v.toast(c, t)
	v.shortcuts(c)
}

// headerTrailing is the page's own action in the window bar's trailing
// slot, nil when the page has none. Clearing a conversation belongs to
// the conversation panel, not to the window's global action row.
func (v *View) headerTrailing() func(c *ui.Context, t Tokens) {
	return nil
}

// shortcuts wires the keys a desktop app is expected to answer.
func (v *View) shortcuts(c *ui.Context) {
	a := v.App
	c.OnShortcut(ui.Cmd, ui.KeyN, func() {
		if a.Page() == PageMappings && !a.FormOpen() {
			a.OpenForm(nil)
		}
	})
	c.OnShortcut(ui.Cmd, ui.KeyF, func() {
		if a.Page() == PageMappings {
			v.searchBorn++
		}
	})
	c.OnShortcut(ui.Cmd, ui.KeyR, func() {
		if a.Page() == PageMappings {
			a.RunBackground(a.Apply)
		}
	})
}

// body draws the page shown.
func (v *View) body(c *ui.Context, t Tokens) {
	switch v.App.Page() {
	case PageLogs:
		v.logsPage(c, t)
	case PageHistory:
		v.historyPage(c, t)
	case PageTerminal:
		v.terminalPage(c, t)
	case PageAIChat:
		v.aiChatPage(c, t)
	case PageSettings:
		v.settingsPage(c, t)
	default:
		v.mappingsPage(c, t)
	}
}
