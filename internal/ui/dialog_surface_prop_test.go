package ui

import (
	"fmt"
	"image/color"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/services"
)

// dialogMargin is the room every dialog leaves on each side of the window:
// dialog() caps its panel at the window less twice this.
const dialogMargin = float32(30)

var dialogNames = [...]string{"form", "template", "confirm", "snapshot", "conf", "paste"}

type dialogFixture struct {
	values appt.FormValues
	text   string
	lines  int
	count  int
}

func openDialog(a *appt.App, kind int, fx dialogFixture) error {
	switch dialogNames[kind] {
	case "form":
		a.OpenForm(nil)
		a.SetForm(fx.values)
	case "template":
		a.SetTemplatePicker(true)
	case "confirm":
		a.Ask(&appt.Confirm{Title: fx.text, Body: fx.text, Label: fx.text, Destructive: true, Run: func() error { return nil }})
	case "snapshot":
		a.SetSnapshotView(&model.Snapshot{ID: "s1", Content: strings.Repeat("listen 80;\n", fx.lines), Reason: "apply", CreatedAt: time.Now().UnixMilli()})
	case "conf":
		a.SetConfViewOpen(true)
	case "paste":
		return a.StartPasteFromText(fmt.Sprintf(`{"version":2,"mappings":[%s]}`, strings.TrimSuffix(strings.Repeat("{},", fx.count), ",")))
	}
	return nil
}

func closeDialog(a *appt.App, kind int) {
	switch dialogNames[kind] {
	case "form":
		a.CloseForm()
	case "template":
		a.SetTemplatePicker(false)
	case "confirm":
		a.ResolveConfirm(false)
	case "snapshot":
		a.SetSnapshotView(nil)
	case "conf":
		a.SetConfViewOpen(false)
	case "paste":
		a.CancelPasteImport()
	}
}

// builtinTemplates loads the templates the app embeds, so the template
// dialog lists what it lists in the app.
func builtinTemplates(t testing.TB) *services.Templates {
	dir := "../services/builtin"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, e := range entries {
		data, err := os.ReadFile(dir + "/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = data
	}
	tpls, err := services.LoadBuiltin(files)
	if err != nil {
		t.Fatal(err)
	}
	return services.NewTemplates(tpls, t.TempDir())
}

func nearPixel(p color.RGBA, c ui.Color) bool {
	for _, d := range [3]int{int(p.R) - int(c.R), int(p.G) - int(c.G), int(p.B) - int(c.B)} {
		if d > 2 || d < -2 {
			return false
		}
	}
	return true
}

func hex(p color.RGBA) string { return fmt.Sprintf("#%02X%02X%02X", p.R, p.G, p.B) }
func hexOf(c ui.Color) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

func TestPropDialogPaintsOneSurfaceInsideTheWindow(t *testing.T) {
	a := formApp(t)
	a.Tpl = builtinTemplates(t)
	seen := map[string]int{}
	capped, dark := 0, 0

	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.IntRange(0, len(dialogNames)-1).Draw(t, "kind")
		width := rapid.IntRange(960, 2560).Draw(t, "width")
		height := rapid.IntRange(640, 1600).Draw(t, "height")
		isDark := rapid.Bool().Draw(t, "dark")
		fx := dialogFixture{
			values: formValuesGen().Draw(t, "values"),
			text:   rapid.StringN(1, 8, 200).Draw(t, "text"),
			lines:  rapid.IntRange(1, 400).Draw(t, "lines"),
			count:  rapid.IntRange(0, 50).Draw(t, "count"),
		}
		where := fmt.Sprintf("%dx%d %s dark=%v", width, height, dialogNames[kind], isDark)

		tt := ui.NewTester(NewView(a), width, height)
		tt.SetDark(isDark)
		tt.Frame()
		base := append([]uint8(nil), tt.Image().Pix...)
		if err := openDialog(a, kind, fx); err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		tt.Frame()

		dialogs := 0
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleDialog {
				dialogs++
			}
		}
		info, ok := tt.AccessByRole(ui.RoleDialog, "")
		if !ok || dialogs != 1 {
			closeDialog(a, kind)
			t.Fatalf("%s: %d dialogs on screen (found=%v), want exactly one", where, dialogs, ok)
		}
		r := info.Bounds
		seen[dialogNames[kind]]++
		if r.W >= float32(width)-2*dialogMargin-1 || r.H >= float32(height)-2*dialogMargin-1 {
			capped++
		}
		if isDark {
			dark++
		}
		if r.X < dialogMargin-0.5 || r.Y < dialogMargin-0.5 || r.X+r.W > float32(width)-dialogMargin+0.5 || r.Y+r.H > float32(height)-dialogMargin+0.5 {
			closeDialog(a, kind)
			t.Fatalf("%s: the dialog %v leaves the %vpx margin the window keeps", where, r, dialogMargin)
		}

		tk := TokensFor(a.Theme(), isDark)
		img := tt.Image()
		cx := int(r.X + r.W/2)
		edge := -1
		for y := int(r.Y) - 1; y <= int(r.Y)+2; y++ {
			if nearPixel(img.RGBAAt(cx, y), tk.Border) {
				edge = y
				break
			}
		}
		if edge < 0 || !nearPixel(img.RGBAAt(cx, edge+1), tk.Surface) || !nearPixel(img.RGBAAt(cx, edge+8), tk.Surface) {
			closeDialog(a, kind)
			y := int(r.Y)
			t.Fatalf("%s: the dialog's top edge at (%d, %d..%d) runs %s %s %s, not the border %s over one surface %s",
				where, cx, y, y+2, hex(img.RGBAAt(cx, y)), hex(img.RGBAAt(cx, y+1)), hex(img.RGBAAt(cx, y+2)), hexOf(tk.Border), hexOf(tk.Surface))
		}

		// Outside the surface only the dimmed page may show: the backdrop
		// multiplies it by 0.6 and the shadow only darkens further.
		pix, stride := img.Pix, img.Stride
		x0, x1 := max(0, int(r.X)-2), min(width, int(r.X+r.W)+3)
		y0, y1 := max(0, int(r.Y)-2), min(height, int(r.Y+r.H)+3)
		brighter := func(y, xa, xb int) (int, bool) {
			for x := xa; x < xb; x++ {
				i := y*stride + x*4
				for ch := 0; ch < 3; ch++ {
					if int(pix[i+ch]) > int(base[i+ch])*6/10+3 {
						return x, true
					}
				}
			}
			return 0, false
		}
		for y := 0; y < height; y++ {
			x, bad := 0, false
			if y < y0 || y >= y1 {
				x, bad = brighter(y, 0, width)
			} else {
				if x, bad = brighter(y, 0, x0); !bad {
					x, bad = brighter(y, x1, width)
				}
			}
			if bad {
				closeDialog(a, kind)
				i := y*stride + x*4
				t.Fatalf("%s: the dialog paints at (%d, %d), outside its surface %v: #%02X%02X%02X over the page's #%02X%02X%02X",
					where, x, y, r, pix[i], pix[i+1], pix[i+2], base[i], base[i+1], base[i+2])
			}
		}
		closeDialog(a, kind)
	})

	total := 0
	for _, name := range dialogNames {
		if seen[name] == 0 {
			t.Fatalf("%s never opened", name)
		}
		total += seen[name]
	}
	if capped == 0 {
		t.Fatal("no dialog ever reached the margin cap")
	}
	if dark == 0 {
		t.Fatal("the dark appearance was never drawn")
	}
	t.Logf("checked %d dialogs %v, %d at the margin cap, %d dark", total, seen, capped, dark)
}
