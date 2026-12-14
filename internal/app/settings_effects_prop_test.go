package app

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/store"
)

func TestPropThemeChangesReachTheWindowOnce(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		var received []ThemeChoice
		a.OnTheme = func(theme ThemeChoice) { received = append(received, theme) }
		var want []ThemeChoice
		for i, n := 0, rapid.IntRange(1, 8).Draw(t, "changes"); i < n; i++ {
			theme := rapid.SampledFrom([]ThemeChoice{ThemeSystem, ThemeLight, ThemeDark}).Draw(t, fmt.Sprintf("theme%d", i))
			want = append(want, theme)
			a.SetTheme(theme)
			if !reflect.DeepEqual(received, want) || a.Theme() != theme || a.Store.Setting(store.SettingTheme, "") != string(theme) {
				t.Fatalf("主题未同时到达窗口和设置：callbacks=%v want=%v state=%q stored=%q", received, want, a.Theme(), a.Store.Setting(store.SettingTheme, ""))
			}
		}
	})
}

func TestPropAIWriteFailureIsReturned(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a, closeApp := propAppWithClose(t)
		before := fmt.Sprintf("http://127.0.0.1:%d", rapid.IntRange(10000, 19999).Draw(t, "oldPort"))
		after := fmt.Sprintf("http://127.0.0.1:%d", rapid.IntRange(20000, 29999).Draw(t, "newPort"))
		if err := a.SetAI(before, "old-model"); err != nil {
			t.Fatal(err)
		}
		// 关闭连接模拟设置无法写入，另开连接核对磁盘中的旧值。
		closeApp()
		if err := a.SetAI(after, "new-model"); err == nil {
			t.Fatal("存储已关闭，SetAI 仍声称保存成功")
		}
		// A refused write leaves the mirror on the value the store kept.
		if a.AIBaseURL() != before || a.AIModel() != "old-model" {
			t.Fatalf("a failed save moved the mirror to %q / %q", a.AIBaseURL(), a.AIModel())
		}
		s, err := store.Open(filepath.Join(a.Paths.DataDir, "data.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if got := s.Setting(store.SettingAIBaseURL, ""); got != before {
			t.Fatalf("写入失败改变了已存地址：got=%q want=%q", got, before)
		}
		if got := s.Setting(store.SettingAIModel, ""); got != "old-model" {
			t.Fatalf("写入失败改变了已存模型：%q", got)
		}
	})
}

func TestPropUnreadableAccessLogReportsItsCause(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		a.SetNginxLogRead(true)
		a.Paths.LogsDir = filepath.Join(a.Paths.DataDir, "unreadable-logs")
		path := filepath.Join(a.Paths.LogsDir, "access.log")
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		access, errs := a.NginxLogs(rapid.IntRange(1, 200).Draw(t, "lines"))
		if len(access) != 0 || len(errs) != 1 || !strings.Contains(errs[0], "读取访问日志失败") || !strings.Contains(errs[0], "access.log") {
			t.Fatalf("目录不能伪装成空日志：access=%v errs=%v", access, errs)
		}
		a.SetNginxLogRead(false)
		access, errs = a.NginxLogs(10)
		if len(access) != 0 || len(errs) != 0 {
			t.Fatalf("关闭日志读取后仍访问坏路径：access=%v errs=%v", access, errs)
		}
	})
}
