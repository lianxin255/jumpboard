"""Render the archived title bar before and after 4600b1a with its pinned toolkit."""
import os
from pathlib import Path
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
PROBE = '''package ui
import (
    "os"
    "testing"
    "github.com/egoist/mygo/ui"
    "github.com/lianxin255/nginx-jump-gui/internal/appt"
)
func TestArchivedTitleBar(t *testing.T) {
    view := &View{App: &appt.App{}}
    for _, width := range []int{900, 1200, 1600} {
        for _, left := range []float32{0, 70, 100} {
            tt := ui.NewTester(func(c *ui.Context) { view.topbar(c, Tokens{}) }, width, 600)
            tt.SetTitleBar(ui.TitleBar{Left:left})
            tt.Frame()
            label, ok := tt.Find("NginxJump")
            if !ok || label.X < left { t.Fatalf("window %d inset %v: label %+v",width,left,label) }
            _, extraMark := tt.Find("跳")
            if extraMark != (os.Getenv("OLD_TITLE_BAR") == "1") { t.Fatalf("texts %v", tt.Texts()) }
        }
    }
}
'''


def check(revision, before):
    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp)
        archive = subprocess.check_output(
            ["git", "archive", revision, "go.mod", "go.sum", "internal"], cwd=ROOT)
        subprocess.run(["tar", "-xf", "-"], cwd=folder, input=archive, check=True)
        (folder / "internal/ui/titlebar_regression_test.go").write_text(PROBE)
        print(revision, "3 widths x 3 insets", flush=True)
        subprocess.run(["go", "test", "./internal/ui", "-run", "^TestArchivedTitleBar$", "-count=1"],
                       cwd=folder, check=True,
                       env={**os.environ, "GOWORK": "off", "GOPROXY": "off", "OLD_TITLE_BAR": str(int(before))})


if __name__ == "__main__":
    check("4600b1a^", True)
    check("4600b1a", False)
