package appt

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/services"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NginxLogs reads the engine's access log.
func (a *App) NginxLogs(lines int) (access, errs []string) {
	if !a.NginxLogRead() {
		return nil, nil
	}
	got, err := services.TailFile(filepath.Join(a.Paths.LogsDir, "access.log"), lines)
	if err == nil {
		return got, nil
	}
	// "No log yet" and "cannot read the log" are different answers: the
	// first is an engine that has served nothing, the second is a problem
	// the log page exists to reveal. A missing file is the first; anything
	// else (permissions, a directory in its place) reaches the page.
	if os.IsNotExist(err) {
		return nil, nil
	}
	return nil, []string{"读取访问日志失败：" + err.Error()}
}

// ClearNginxLogs truncates the access log.
func (a *App) ClearNginxLogs() error {
	path := filepath.Join(a.Paths.LogsDir, "access.log")
	if err := os.Truncate(path, 0); err != nil {
		// A log that was never written is already empty; other failures
		// must say so, or the user clears a problem and believes it gone.
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	a.Log.Info("访问日志已清空")
	return nil
}

// AppLogExport is the operation log as plain text, oldest first, for the
// export button. The page shows the newest five hundred; a file someone
// keeps should hold everything there is.
func (a *App) AppLogExport() ([]byte, int, error) {
	logs, err := a.Store.ListLogs(10000)
	if err != nil {
		return nil, 0, err
	}
	var b strings.Builder
	for i := len(logs) - 1; i >= 0; i-- {
		l := logs[i]
		fmt.Fprintf(&b, "%s %s %s\n",
			time.UnixMilli(l.Timestamp).Format("2006-01-02 15:04:05"),
			strings.ToUpper(string(l.Level)), l.Message)
	}
	return []byte(b.String()), len(logs), nil
}

// AccessLogExport is the engine's access log as it stands on disk. A log
// that was never written exports as an empty file — that is what it is.
func (a *App) AccessLogExport() ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(a.Paths.LogsDir, "access.log"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

// ClearAppLogs empties the operation log.
func (a *App) ClearAppLogs() error {
	if err := a.Store.ClearLogs(); err != nil {
		return err
	}
	a.Log.Info("操作日志已清空")
	return nil
}
