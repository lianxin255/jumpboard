package app

import (
	"fmt"
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/app/icons"
	"pgregory.net/rapid"
)

// TestPropDisabledButtonsPaintTheirFace: every button constructor that takes
// `disabled` paints a different picture when asked to — the flat fill for
// PrimaryAction and SecondaryAction, the muted ink in place of the enabled
// one for the see-through buttons — and the enabled face otherwise, whatever
// the label and the theme.
// 6eca4c0: the wrappers checked IsDisabled() before the caller had set it, so
// the disabled face was dead code.
func TestPropDisabledButtonsPaintTheirFace(t *testing.T) {
	kinds := []struct {
		name   string
		flat   func(Tokens) ui.Color // the disabled fill of a raised button; nil for the see-through ones
		iconic bool                  // painted with the ink the caller passed, not with the label
		draw   func(c *ui.Context, t Tokens, label string, ink ui.Color, disabled bool)
	}{
		{"PrimaryAction", func(t Tokens) ui.Color { return t.Surface2 }, false,
			func(c *ui.Context, t Tokens, label string, _ ui.Color, disabled bool) {
				PrimaryAction(c, t, label, disabled)
			}},
		{"SecondaryAction", func(t Tokens) ui.Color { return t.Surface3 }, false,
			func(c *ui.Context, t Tokens, label string, _ ui.Color, disabled bool) {
				SecondaryAction(c, t, label, disabled)
			}},
		{"QuietAction", nil, false,
			func(c *ui.Context, t Tokens, label string, _ ui.Color, disabled bool) {
				QuietAction(c, t, label, disabled)
			}},
		{"GhostAction", nil, false,
			func(c *ui.Context, t Tokens, label string, _ ui.Color, disabled bool) {
				GhostAction(c, t, label, disabled)
			}},
		{"IconButton", nil, true,
			func(c *ui.Context, t Tokens, _ string, ink ui.Color, disabled bool) {
				IconButton(c, t, icons.Delete, ink, disabled)
			}},
	}
	// [kind][dark]: the least ink, in whole pixels, a disabled button showed
	fewest := make([][2]int, len(kinds))
	rapid.Check(t, func(t *rapid.T) {
		label := rapid.StringOfN(rapid.RuneFrom([]rune("应用配置预检保存取消删除新建映射从模板粘贴导入AbcXYZ0129")), 1, 16, 64).Draw(t, "label")
		inkOf := rapid.IntRange(0, 2).Draw(t, "ink")
		for ki, kind := range kinds {
			for _, dark := range []bool{false, true} {
				choice := ThemeLight
				if dark {
					choice = ThemeDark
				}
				tk := TokensFor(choice, false)
				ink := [...]ui.Color{tk.FG, tk.Danger, tk.Accent}[inkOf]

				render := func(disabled bool) (*image.RGBA, ui.Rect) {
					view := func(c *ui.Context) {
						ui.Row(c).Padding(20).Children(func() { kind.draw(c, tk, label, ink, disabled) })
					}
					tt := ui.NewTester(view, 300, 120)
					tt.SetDark(dark)
					tt.Frame()
					tt.Move(280, 110)
					tt.Frame()
					if kind.iconic {
						return tt.Image(), ui.Rect{X: 20, Y: 20, W: IconButtonSize, H: IconButtonSize}
					}
					info, ok := tt.AccessByRole(ui.RoleButton, label)
					if !ok {
						t.Fatalf("%s %q, dark=%v: the button is not on screen", kind.name, label, dark)
					}
					return tt.Image(), info.Bounds
				}
				off, r := render(true)
				on, _ := render(false)
				where := fmt.Sprintf("%s %q, dark=%v, rect=%v", kind.name, label, dark, r)

				if n := changedPixels(off, on, r); n < 8 {
					t.Fatalf("%s: the disabled and the enabled button are the same picture (%d pixels differ) — the disabled face is not painted", where, n)
				}
				// The face inside the border and away from the edges: every
				// mark on it is ink over its ground.
				face := ui.Rect{X: r.X + 2, Y: r.Y + 2, W: r.W - 4, H: r.H - 4}
				if covered, toward := inkToward(off, face, tk.Meta); !toward {
					t.Fatalf("disabled %s: the ink it shows does not lead to the muted ink #%02X%02X%02X", where, tk.Meta.R, tk.Meta.G, tk.Meta.B)
				} else if d := boolInt(dark); fewest[ki][d] == 0 || covered < fewest[ki][d] {
					fewest[ki][d] = covered
				}
				if kind.iconic {
					if sumsLeadTo(off, face, ink) {
						t.Fatalf("disabled %s: the icon still leads to the ink it was given, #%02X%02X%02X", where, ink.R, ink.G, ink.B)
					}
				}
				if kind.flat == nil {
					continue
				}
				fill := kind.flat(tk)
				if n, all := pixelsNear(off, r, fill, 0), int(r.W)*int(r.H); n*4 < all {
					t.Fatalf("disabled %s: only %d of %d pixels are the flat face #%02X%02X%02X", where, n, all, fill.R, fill.G, fill.B)
				}
				x, top, bottom := int(r.X)+4, int(r.Y)+3, int(r.Y+r.H)-4
				if a, b := off.RGBAAt(x, top), off.RGBAAt(x, bottom); a != b {
					t.Fatalf("disabled %s: the face is not flat — #%02X%02X%02X at the top, #%02X%02X%02X at the bottom", where, a.R, a.G, a.B, b.R, b.G, b.B)
				}
				if a, b := on.RGBAAt(x, top), on.RGBAAt(x, bottom); a == b {
					t.Fatalf("enabled %s: the material's gradient is gone — #%02X%02X%02X at the top and bottom", where, a.R, a.G, a.B)
				}
			}
		}
	})
	t.Logf("least ink on a disabled button, in whole pixels, by kind and theme [light, dark]: %v", fewest)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a) - int(b)
	}
	return int(b) - int(a)
}

// changedPixels counts the pixels of r that differ between a and b by more
// than rounding: a face that is painted differently shows in every glyph
// pixel even when anti-aliasing lands on no exact color.
func changedPixels(a, b *image.RGBA, r ui.Rect) int {
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if p, q := a.RGBAAt(x, y), b.RGBAAt(x, y); absDiff(p.R, q.R) > 2 || absDiff(p.G, q.G) > 2 || absDiff(p.B, q.B) > 2 {
				n++
			}
		}
	}
	return n
}

// pixelsNear counts the pixels of r within tol of c on every channel.
func pixelsNear(img *image.RGBA, r ui.Rect, c ui.Color, tol uint8) int {
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if p := img.RGBAAt(x, y); absDiff(p.R, c.R) <= int(tol) && absDiff(p.G, c.G) <= int(tol) && absDiff(p.B, c.B) <= int(tol) {
				n++
			}
		}
	}
	return n
}

// dominantColor is the color most pixels of r carry: the ground a mark
// sits on, independent of where the glyph happens to fall.
func dominantColor(img *image.RGBA, r ui.Rect) color.RGBA {
	counts := map[color.RGBA]int{}
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			// Alpha drops to 8 bits so that near-transparent haze, which
			// differs per pixel, folds into the same bucket as the face.
			p := img.RGBAAt(x, y)
			counts[color.RGBA{R: p.R, G: p.G, B: p.B, A: 0xff}]++
		}
	}
	var best color.RGBA
	for c, n := range counts {
		if n > counts[best] || (n == counts[best] && lessColor(c, best)) {
			best = c
		}
	}
	return best
}

// lessColor orders colors so that a tie between two equally common ones
// resolves the same way every run.
func lessColor(a, b color.RGBA) bool {
	if a.R != b.R {
		return a.R < b.R
	}
	if a.G != b.G {
		return a.G < b.G
	}
	return a.B < b.B
}

// inkSlack is how far, in levels, a pixel may sit off the ground or past the
// ink on account of rounding.
const inkSlack = 6

// inkToward reports how much ink r in img carries, in whole pixels, and
// whether it leads from the ground under it toward ink: the pixels off the
// ground are that ground blended toward ink, each of their channels no
// further from the ground than ink's own is, and there is ink.
//
// The pixels are read one at a time, not added up along the line from the
// ground to the ink (sumsLeadTo): where the system antialiases text by
// subpixels (ClearType, on Windows), red, green and blue blend each by its
// own coverage, and what the pixels add up to leaves that line by several
// percent whichever ink painted them — more than a line held to one percent
// tells from another ink. A pixel's place in the box from the ground to the
// ink holds whatever the coverage of each channel is.
func inkToward(img *image.RGBA, r ui.Rect, ink ui.Color) (int, bool) {
	ground := dominantColor(img, r)
	g, k := [...]int{int(ground.R), int(ground.G), int(ground.B)}, [...]int{int(ink.R), int(ink.G), int(ink.B)}
	thousandths := 0 // coverage, in thousandths of a pixel, over the three channels
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			p := img.RGBAAt(x, y)
			for c, q := range [...]int{int(p.R), int(p.G), int(p.B)} {
				a, d := q-g[c], k[c]-g[c] // the pixel's and the ink's distance from the ground
				if d == 0 {
					if absInt(q-g[c]) > inkSlack {
						return 0, false
					}
					continue
				}
				slack := inkSlack*1000/absInt(d) + 1
				cov := a * 1000 / d
				if cov > 1000+slack || cov < -slack {
					return 0, false // past the ink, or off the ground the other way
				}
				thousandths += max(cov, 0)
			}
		}
	}
	// Less than a whole pixel is no ink to read.
	return thousandths / 3000, thousandths >= 3000
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// sumsLeadTo reports whether the pixels of r in img add up along the line
// from the ground under them to ink: a mark painted in ink covers each pixel
// partly or wholly, and its pixels add up along that one line whatever the
// coverage. It is asked of an ink the face must not show — the icon's own —
// where it answers no unless every channel moved as that ink's would.
func sumsLeadTo(img *image.RGBA, r ui.Rect, ink ui.Color) bool {
	ground := dominantColor(img, r)
	var sum [3]int
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			p := img.RGBAAt(x, y)
			sum[0] += int(p.R) - int(ground.R)
			sum[1] += int(p.G) - int(ground.G)
			sum[2] += int(p.B) - int(ground.B)
		}
	}
	d := [...]int{int(ink.R) - int(ground.R), int(ink.G) - int(ground.G), int(ink.B) - int(ground.B)}
	dot := sum[0]*d[0] + sum[1]*d[1] + sum[2]*d[2]
	if dot <= 0 {
		return false
	}
	// k: thousandths of a pixel wholly covered.
	k := dot * 1000 / (d[0]*d[0] + d[1]*d[1] + d[2]*d[2])
	for c := range sum {
		if drift := sum[c] - k*d[c]/1000; drift > 12+k/800 || -drift > 12+k/800 {
			return false
		}
	}
	return true
}
