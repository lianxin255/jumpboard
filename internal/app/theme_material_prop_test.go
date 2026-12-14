package app

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"
)

// materialSource is what a choice asks of the window's material. It is the
// test's own table, so the app has to agree with it rather than with itself.
func materialSource(choice ThemeChoice) mygo.ThemeSource {
	switch choice {
	case ThemeLight:
		return mygo.ThemeLight
	case ThemeDark:
		return mygo.ThemeDark
	}
	return mygo.ThemeSystem
}

func samePixel(got color.RGBA, want ui.Color) bool {
	return got.R == want.R && got.G == want.G && got.B == want.B && got.A == want.A
}

// TestPropMaterialFollowsEveryThemeChoice: 96c133f. The rail paints nothing
// where the window has a material, so the material is the rail's color, and
// it follows the toolkit's theme source. Whatever the user chose, whatever
// the desktop looks like, and whether the window has a material or not, the
// source asked for is the choice's — the saved one before any window exists,
// then every change, once each — while the widgets follow the tokens.
func TestPropMaterialFollowsEveryThemeChoice(t *testing.T) {
	real := setThemeSource
	t.Cleanup(func() { setThemeSource = real })
	choices := []ThemeChoice{ThemeSystem, ThemeLight, ThemeDark}
	a := formApp(t)
	v := NewViewForTest(a)
	seen := map[ThemeChoice]int{}
	var darkDesktops, lightDesktops, frosted, flat int

	rapid.Check(t, func(t *rapid.T) {
		var asked []mygo.ThemeSource
		setThemeSource = func(source mygo.ThemeSource) { asked = append(asked, source) }

		// A launch: the choice is the one the store kept, no window exists
		// yet, and nothing has changed since.
		saved := rapid.SampledFrom(choices).Draw(t, "saved")
		a.OnTheme = nil
		a.SetTheme(saved)
		asked = nil
		wireAppearance(a)
		if len(asked) != 1 || asked[0] != materialSource(saved) {
			t.Fatalf("启动时已保存的主题 %q 没有到达窗口材质：asked=%v want=[%q]", saved, asked, materialSource(saved))
		}

		tt := ui.NewTester(v.Draw, 900, 600)
		steps := rapid.IntRange(1, 6).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			choice := rapid.SampledFrom(choices).Draw(t, "choice")
			desktopDark := rapid.Bool().Draw(t, "desktopDark")
			material := rapid.Bool().Draw(t, "material")
			width := rapid.IntRange(900, 1280).Draw(t, "width")
			height := rapid.IntRange(600, 800).Draw(t, "height")
			before := len(asked)
			a.SetTheme(choice)
			if len(asked) != before+1 || asked[before] != materialSource(choice) {
				t.Fatalf("主题改为 %q 后，窗口材质被要求的是 %v（本次新增 %v），want=[%q]", choice, asked, asked[before:], materialSource(choice))
			}

			tt.SetSize(width, height)
			tt.SetDark(desktopDark)
			tt.SetVibrancy(material)
			tt.Frame()
			want := TokensFor(choice, desktopDark)
			img := tt.Image()
			// A column inside the rail, clear of its content: the brand,
			// the nav and the engine card all start further in.
			for _, y := range []int{rapid.IntRange(40, height-40).Draw(t, "railY"), 300, 360} {
				if y < 40 || y > height-40 {
					continue
				}
				got := img.RGBAAt(6, y)
				if material {
					frosted++
					if got.A != 0 {
						t.Fatalf("theme %q on a %v desktop with a material: the rail painted %v at (6,%d), hiding the material", choice, desktopWord(desktopDark), got, y)
					}
				} else {
					flat++
					if !samePixel(got, want.Sidebar) {
						t.Fatalf("theme %q on a %v desktop without a material: the rail is %v at (6,%d), want %v", choice, desktopWord(desktopDark), got, y, want.Sidebar)
					}
				}
			}
			if got := img.RGBAAt(250, 8); !samePixel(got, want.Canvas) {
				t.Fatalf("theme %q on a %v desktop, material=%v: the canvas is %v, want %v", choice, desktopWord(desktopDark), material, got, want.Canvas)
			}
			seen[choice]++
			if desktopDark {
				darkDesktops++
			} else {
				lightDesktops++
			}
		}
	})
	if len(seen) != len(choices) || darkDesktops == 0 || lightDesktops == 0 || frosted == 0 || flat == 0 {
		t.Fatalf("vacuous: themes %v, dark desktops %d, light desktops %d, with a material %d, without %d", seen, darkDesktops, lightDesktops, frosted, flat)
	}
}

func desktopWord(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}
