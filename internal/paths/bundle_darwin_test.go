package paths

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"pgregory.net/rapid"
)

// b9de1b8: portable data must survive replacing the .app bundle. Exercise
// os.Executable from inside a bundle with the same layout as the release.
func TestPropMacBundleKeepsDataBesideApplication(t *testing.T) {
	const child = "JUMPBOARD_TEST_BUNDLE_PARENT"
	if parent := os.Getenv(child); parent != "" {
		p, err := Resolve()
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(parent, "data")
		if p.Fallback || p.DataDir != want {
			t.Fatalf("portable data directory = %q, fallback=%t, want %q", p.DataDir, p.Fallback, want)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Copy once so hard links below stay on the fixture's filesystem.
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(root, "test-binary")
	if err := os.WriteFile(seed, binary, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JUMPBOARD_DATA_ROOT", "")
	t.Setenv("NGJ_DATA_ROOT", "")
	// Each helper exits after checking its directory; avoid 100 race-runtime exit sleeps.
	t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
	rapid.Check(t, func(t *rapid.T) {
		base, err := os.MkdirTemp(root, "portable-")
		if err != nil {
			t.Fatal(err)
		}
		segment := rapid.SampledFrom([]string{"内网 工具", "Portable.v2", "Applications", "Archive.app"})
		for n := rapid.IntRange(0, 4).Draw(t, "depth"); n > 0; n-- {
			base = filepath.Join(base, segment.Draw(t, "parent"))
		}
		bundle := filepath.Join(base, segment.Draw(t, "application")+".app")
		dir := filepath.Join(bundle, "Contents", "MacOS")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		program := filepath.Join(dir, "JumpBoard")
		if err := os.Link(seed, program); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(program, "-test.run=^TestPropMacBundleKeepsDataBesideApplication$")
		cmd.Env = append(os.Environ(), child+"="+base)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("running from the generated bundle: %v\n%s", err, out)
		}
		for _, name := range []string{"logs", "nginx-conf", "templates/custom"} {
			if info, err := os.Stat(filepath.Join(base, "data", name)); err != nil || !info.IsDir() {
				t.Fatalf("expected data/%s beside the bundle: %v", name, err)
			}
		}
	})
}
