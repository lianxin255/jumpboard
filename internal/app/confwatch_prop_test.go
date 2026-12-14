package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// editExportedConf writes the exported configuration the way an editor
// outside the app does — the file as it stands with a note added — and
// stamps the file with a time of its own, so the watch can tell this
// edit from the write before it.
func editExportedConf(t rapid.TB, a *App, note string, at time.Time) {
	t.Helper()
	path := filepath.Join(a.Paths.ExportDir, "nginx.conf")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the app's own apply should have exported the configuration: %v", err)
	}
	if err := os.WriteFile(path, append(body, []byte("# "+note+"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// TestPropConfChangedFlagFollowsTheFile walks the flag the banner
// "配置文件被外部修改" hangs on, on real files, through any run of the
// five things that can happen to it:
//
//   - an edit outside the app raises the flag when the app next looks at
//     the file, and it stays up through every further look;
//   - the app's own apply never raises it;
//   - an edit nobody has looked at yet is answered by a dismiss or an
//     import like a reported one, and is never reported after that;
//   - a dismiss or an import takes the flag down, and the same edit does
//     not put it back — the next edit does.
//
// The run opens with an apply, so the watch knows the file it is
// watching. What an apply does to a flag that is already up is left out:
// the app's config overwrites the file then, and whether the banner
// should survive that is a question for the product, not for this table.
func TestPropConfChangedFlagFollowsTheFile(t *testing.T) {
	var edits, raised, dismissed, imported, applied, polled int
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		// The loop's two-second tick takes the same look PollConfForTest
		// does; with it stopped, the property chooses when the file is
		// looked at.
		a.conf.Stop()
		if err := a.Apply(); err != nil {
			t.Fatal(err)
		}
		a.PollConfForTest()
		if a.ConfChanged() {
			t.Fatal("the app's own apply raised the flag")
		}

		// The flag as the property expects it: pending is an edit the
		// watch has reported and nobody has answered; unseen is an edit on
		// disk that it has not looked at yet.
		pending, unseen := false, false
		clock := time.Unix(1700000000, 0)
		steps := rapid.IntRange(1, 30).Draw(t, "steps")
		for i := 1; i <= steps; i++ {
			ops := []string{"edit", "poll", "dismiss", "import"}
			if !pending && !unseen {
				ops = append(ops, "apply")
			}
			op := rapid.SampledFrom(ops).Draw(t, "op")
			switch op {
			case "edit":
				clock = clock.Add(time.Duration(rapid.IntRange(1, 3600).Draw(t, "later")) * time.Second)
				editExportedConf(t, a, fmt.Sprintf("hand edit at step %d", i), clock)
				unseen = true
				edits++
			case "poll":
				a.PollConfForTest()
				if unseen {
					pending = true
					raised++
				}
				unseen = false
				polled++
			case "apply":
				if err := a.Apply(); err != nil {
					t.Fatal(err)
				}
				unseen = false
				applied++
			case "dismiss":
				a.DismissConfChange()
				if pending {
					dismissed++
				}
				pending, unseen = false, false
			case "import":
				// What the import makes of the file is its own business —
				// one with nothing to merge answers the edit all the same.
				_ = a.ImportChangedConf()
				if pending {
					imported++
				}
				pending, unseen = false, false
			}
			if got := a.ConfChanged(); got != pending {
				t.Fatalf("after %s (step %d): ConfChanged() is %v, the flag should be %v", op, i, got, pending)
			}
		}
	})
	// What no case reached was not checked.
	for _, reached := range []struct {
		what string
		n    int
	}{
		{"an edit outside the app", edits},
		{"a look that reported an edit", raised},
		{"a dismiss that answered a reported edit", dismissed},
		{"an import that answered a reported edit", imported},
		{"an apply", applied},
		{"a look at the file", polled},
	} {
		if reached.n == 0 {
			t.Fatalf("vacuous: no case reached %s", reached.what)
		}
	}
}
