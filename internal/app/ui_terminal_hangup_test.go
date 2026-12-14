package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// hangUp must not clear a launch that is in flight.
//
// This is the regression test for a leak that killed a Windows run at the
// runtime's 10000-thread limit: startShell set starting = true and then
// called hangUp to drop the previous session, and hangUp cleared starting
// too. Every frame that drew the tab therefore saw "nothing starting, no
// terminal" and launched another shell, leaking one per frame for as long as
// the launch took. The assertion is the invariant that broke, which is the
// part that can be checked without waiting for a slow spawn.
func TestHangUpKeepsStartingFlag(t *testing.T) {
	v := &View{}
	s := &tabSession{kind: termShell, starting: true}

	v.hangUp(s)

	if !s.starting {
		t.Fatal("hangUp cleared starting: the next frame would launch another shell")
	}
	if s.term != nil {
		t.Error("hangUp should have left no terminal")
	}
}

// 终端库按进程缓存首次加载结果，用独立测试进程制造失败。
func TestTerminalFailedShellLaunchCanRetry(t *testing.T) {
	const child = "JUMPBOARD_TEST_MISSING_TERMINAL_LIB"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTerminalFailedShellLaunchCanRetry$")
		cmd.Env = append(os.Environ(), child+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("启动失败后的会话状态：%v\n%s", err, output)
		}
		return
	}
	t.Setenv("MYGO_GHOSTTY_VT", filepath.Join(t.TempDir(), "missing-library"))
	changed := make(chan struct{}, 1)
	v := &View{App: &App{OnChange: func() { changed <- struct{}{} }}}
	for _, done := range []bool{false, true} {
		for _, priorError := range []string{"", "上次的错误"} {
			s := &tabSession{kind: termShell, done: done, err: priorError}
			for attempt := 1; attempt <= 2; attempt++ {
				v.startShell(s)
				select {
				case <-changed:
				case <-time.After(5 * time.Second):
					t.Fatalf("第 %d 次启动没有通知窗口", attempt)
				}
				if s.starting || s.term != nil || s.done || s.err == "" || s.err == "上次的错误" {
					t.Fatalf("第 %d 次失败后 starting=%t term=%p done=%t err=%q", attempt, s.starting, s.term, s.done, s.err)
				}
			}
		}
	}
}
