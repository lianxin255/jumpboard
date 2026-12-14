package e2e

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/app"
)

// termLibReady reports whether the terminal emulator's library can load.
// It is an environment dependency — a first-run download, or a file
// MYGO_GHOSTTY_VT names — so the terminal tests skip rather than fail
// where it cannot: the feature's own logic is covered by the tests that
// drive it where the library is present, and the CI runners download it.
func termLibReady(t *testing.T) {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
}

// TestTerminalShellRuns opens a shell tab the page offers, types at it
// through the view, and reads the echo back — the whole terminal path:
// page, tab, lazy session, plugin view.
func TestTerminalShellRuns(t *testing.T) {
	termLibReady(t)
	a := testApp(t)
	v := app.NewViewForTest(a)
	tt := ui.NewTester(v.Draw, 1200, 760)

	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("新建会话"); err != nil {
		t.Fatal(err)
	}
	checkShellOutput(t, tt, v, "jb-term-ok")
}

func checkShellOutput(t *testing.T, tt *ui.Tester, v *app.View, marker string) {
	t.Helper()
	waitFor(t, tt, "终端可接收输入", func() bool {
		if tt.HasText("终端不可用") {
			t.Fatalf("启动失败：%v", tt.Texts())
		}
		_, ok := tt.Find("Terminal")
		return ok
	})
	if err := tt.Click("Terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Type("echo " + marker)
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "shell 输出独立的结果行", func() bool {
		screen := v.ShellTextForTest()
		for line := range strings.SplitSeq(screen, "\n") {
			if strings.TrimSpace(line) == marker {
				return true
			}
		}
		if tt.HasText("shell 已退出") {
			t.Fatalf("shell 已退出，未输出结果行：%q", screen)
		}
		return false
	})
}

// TestTerminalProbeConnects drives the probe pane against a fake upstream:
// a rule forwarding to a local listener, a connection through the pane,
// and the greeting the listener writes shows in the terminal.
func TestTerminalProbeConnects(t *testing.T) {
	termLibReady(t)
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("jb-probe-ready\r\n"))
		// 逐字节读，确保请求跨多次 Read 时同样成立。
		var one [1]byte
		for _, want := range []byte("probe-hello") {
			if _, err := io.ReadFull(conn, one[:]); err != nil || one[0] != want {
				return
			}
		}
		_, _ = io.WriteString(conn, "jb-probe-echo\r\n")
	}()

	a := testApp(t)
	m := streamRule(t, "探测目标")
	m.UpstreamHost, m.UpstreamPort = "127.0.0.1", upstream.Addr().(*net.TCPAddr).Port
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
		t.Fatal(err)
	}
	if err := a.Apply(); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}

	v := app.NewViewForTest(a)
	tt := ui.NewTester(v.Draw, 1200, 760)
	if err := tt.Click("终端"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("端口探测"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("新建会话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	waitFor(t, tt, "the picker to offer the rule", func() bool {
		return tt.HasText("探测目标 — 127.0.0.1:" + strconv.Itoa(m.ListenPort))
	})
	if err := tt.Click("连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the greeting to show", func() bool {
		return strings.Contains(v.ProbeTextForTest(), "jb-probe-ready")
	})

	// What is typed goes to the port raw: the fake upstream echoes on the
	// agreed word.
	tt.Type("probe-")
	tt.Type("hello")
	waitFor(t, tt, "the upstream's answer", func() bool {
		return strings.Contains(v.ProbeTextForTest(), "jb-probe-echo")
	})

	waitFor(t, tt, "对端关闭后提供重新连接", func() bool {
		return tt.HasText("连接已断开") && tt.HasText("重新连接")
	})
	_, logs, _, _, _, _, _, _ := a.Snapshot()
	for _, entry := range logs {
		if strings.Contains(entry.Message, "端口探测已连接") {
			return
		}
	}
	t.Error("缺少端口探测连接日志")
}
