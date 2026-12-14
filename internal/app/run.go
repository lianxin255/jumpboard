package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans" // the toolkit's own strings in Chinese
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"

	"github.com/lianxin255/jumpboard/internal/paths"
	"github.com/lianxin255/jumpboard/internal/services"
)

// Options carries what main embeds: the built-in templates and the app icon.
type Options struct {
	Builtin fs.FS
	Icon    []byte
}

// Run assembles the desktop app and runs it until the user quits.
func Run(opts Options) error {
	// The toolkit's controls, menus and dialogs say their strings in the
	// app's language. The language has to be declared before the first
	// window exists, or the controls keep English: setting the locale
	// alone is not enough.
	mygo.App.SetLanguages("zh-Hans", "en")

	// A second copy would try to bind the same ports, and the first one
	// already owns them: bring the running window forward instead.
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}

	// A second copy signals this one before it exits, so the window comes
	// forward. The guard covers a second launch that arrives before
	// WhenReady has built the window: that window then opens on its own
	// when ready.
	var dock *Dock
	mygo.App.OnSecondInstance(func([]string, string) {
		if dock != nil {
			dock.Show()
		}
	})

	p, err := paths.Resolve()
	if err != nil {
		fail("无法准备数据目录", err)
	}

	a, err := New(p)
	if err != nil {
		fail("启动失败", err)
	}
	a.Tpl = services.NewTemplates(mustBuiltinTemplates(opts.Builtin), p.DataDir+"/templates/custom")
	// The clipboard needs the running app, so it is wired here rather than
	// inside the app's own code.
	a.Clipboard = mygo.Clipboard.WriteText
	// The clipboard's reader too, for 粘贴导入. mygo's ReadText returns
	// only the text, so the hook's error slot is for the shape the app
	// expects, and a read the app cannot do fails as one.
	a.ReadClipboard = func() (string, error) { return mygo.Clipboard.ReadText(), nil }
	// The desktop notifier too: it silently does nothing until the app is
	// packaged, so the behaviour holds in development and in tests.
	a.Notify = Notify
	// The updater, when the build carries one: a development build, or one
	// without updates configured, gets no hooks and the settings page says
	// so. The install runs on the update the check found, so main keeps it
	// between the two.
	a.AppVersion = mygo.App.Version()
	if mygo.Updater.Enabled() {
		var found *mygo.Update
		a.CheckUpdate = func(ctx context.Context) (*UpdateInfo, error) {
			up, err := mygo.Updater.Check(ctx)
			if err != nil || up == nil {
				return nil, err
			}
			found = up
			return &UpdateInfo{Version: up.Version, Notes: up.Notes}, nil
		}
		a.InstallUpdate = func(ctx context.Context, progress func(float64)) error {
			if found == nil {
				return errors.New("没有已发现的新版本，请先检查更新")
			}
			return found.Install(ctx, func(done, total int64) {
				if total > 0 {
					progress(float64(done) / float64(total))
				} else {
					progress(-1)
				}
			})
		}
		a.RelaunchApp = mygo.App.Relaunch
	}
	// The native file dialogs too.
	a.SaveDialog = mygo.Dialog.Save
	a.OpenDialog = mygo.Dialog.Open
	// The sidebar's material follows the toolkit's theme source, which
	// otherwise stays on the desktop's appearance. The saved choice has
	// to be in place before the window exists, or its first frame shows
	// the desktop's material. Later changes go through the same call.
	wireAppearance(a)

	// The engine is started here, before the window appears, so that a
	// failure is known when the first frame draws.
	a.OnChange = func() {} // replaced below, once the window exists

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "JumpBoard",
			Width:           1280,
			Height:          800,
			MinWidth:        960,
			MinHeight:       640,
			BackgroundColor: "light-dark(#FBFCFE, #14161c)",
			StateKey:        "main",
			// Immersive: the view reaches the top of the window and draws
			// its own bar; the traffic lights float over the sidebar. The
			// frame reads c.TitleBar() to keep clear of the controls.
			TitleBarStyle: mygo.TitleBarHiddenInset,
			// The sidebar material shows wherever the view draws no
			// background (macOS, Windows 11 22H2). Elsewhere the sidebar
			// paints its own frost color; the layout does not change.
			Vibrancy: mygo.VibrancySidebar,
			// Centred beside the brand mark, clear of the traffic lights.
			TrafficLightPosition: &mygo.Point{X: 16, Y: 20},
			Content:              ui.View(NewView(a)),
		})
		a.OnChange = func() { win.Update(func() {}) }
		a.Change()

		// The checker reports status changes from its own goroutine; the
		// window asks for a frame, and the frame reads the new state.
		a.Check.Start()

		// The tray, the close-to-tray behaviour and the global shortcut.
		// Dock.Setup installs its own quit hooks; the engine shutdown
		// below runs after them through the same OnBeforeQuit list.
		// Assigned, not declared: the second-instance guard above holds the
		// same variable, so a second launch can bring this window forward.
		dock = Setup(a, win, opts.Icon)

		// A deeplink that says "show me" needs the window; it is wired once
		// the dock exists, so the app never has to know the window does.
		a.ShowWindow = dock.Show

		// The menu bar the dock's window owns: Chinese labels where the
		// app writes its own items, the system's own menus where macOS
		// needs them untouched.
		SetupAppMenu(dock)

		// The desktop's login items are the source of truth — the user can
		// flip them in System Settings too — and the store only mirrors
		// them for the settings switch.
		a.OnOpenAtLogin = mygo.App.SetOpenAtLogin
		a.SyncOpenAtLogin(mygo.App.OpenAtLogin())

		// Quitting must not leave nginx behind: stop it before the
		// process exits, and close the database after. Closing the window
		// no longer quits — it hides into the tray — so the real quit
		// paths are the tray's 退出 and Cmd+Q.
		// A jumpboard:// URL reaches OnOpenURL: show, or import what it
		// carries, through the same preview a paste does. Registered before
		// Run on purpose, so the URL the app was launched with lands too.
		mygo.App.OnOpenURL(func(raw string) {
			if err := a.HandleDeeplink(raw); err != nil {
				dock.Show()
				a.Fail("%v", err)
			}
		})
		// The scheme has to exist before the first URL can arrive; this is
		// the cheap registration that also makes the app the default handler.
		_ = mygo.App.RegisterURLScheme("jumpboard")

		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			a.Close()
		})
	})

	if err := mygo.App.Run(); err != nil {
		fail("运行失败", err)
	}
	return nil
}

// wireAppearance hands the appearance to the window's material: the saved
// choice now, before the window exists and shows its first frame in the
// desktop's material, and every later change through SetTheme. The rail
// paints nothing of its own over a material, so the material's source is
// the rail's color.
func wireAppearance(a *App) {
	ApplyAppearance(a.Theme())
	a.OnTheme = ApplyAppearance
}

// mustBuiltinTemplates parses the embedded YAML templates.
func mustBuiltinTemplates(builtin fs.FS) map[string]model.Template {
	files := map[string][]byte{}
	entries, err := fs.ReadDir(builtin, "internal/services/builtin")
	if err != nil {
		log.Fatalf("读取内置模板: %v", err)
	}
	for _, e := range entries {
		data, err := fs.ReadFile(builtin, "internal/services/builtin/"+e.Name())
		if err != nil {
			log.Fatalf("读取内置模板 %s: %v", e.Name(), err)
		}
		files[e.Name()] = data
	}
	tpls, err := services.LoadBuiltin(files)
	if err != nil {
		log.Fatalf("解析内置模板: %v", err)
	}
	return tpls
}

// fail reports a startup problem the user can act on, using the system's
// own dialog: the app has no window yet to show it in.
func fail(title string, err error) {
	msg := fmt.Sprintf("%s\n\n%v", title, err)
	mygo.Dialog.Message(mygo.MessageOptions{
		Type:    mygo.MessageError,
		Message: "JumpBoard 启动失败",
		Detail:  msg,
	})
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
