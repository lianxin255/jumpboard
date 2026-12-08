package appt

import (
	"encoding/json"
	"fmt"

	"github.com/lianxin255/jumpboard/internal/nginx"
	"github.com/lianxin255/jumpboard/internal/services"
	"github.com/lianxin255/jumpboard/internal/store"
	"os"
	"path/filepath"
	"strings"
)

// Example shows how an export looks: the app keeps the format compatible
// with the Electron build's backups. What is exported is the active
// scene's rules — a backup of 公司 carries 公司's mappings, and 家里's
// stay home.
func (a *App) Export() (services.Payload, error) {
	return services.Export(a.Store, a.ActiveWorkspace())
}

// ExportBackupJSON is the backup the UI saves. The dialog stays in the UI;
// the payload and its formatting live here.
func (a *App) ExportBackupJSON() ([]byte, int, error) {
	payload, err := a.Export()
	if err != nil {
		return nil, 0, err
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	return data, len(payload.Mappings), nil
}

// WriteExportFile writes bytes the user chose a path for.
func (a *App) WriteExportFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o644)
}

// ReadImportFile reads a backup the user chose.
func (a *App) ReadImportFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// NginxExport is the current rules as a standard nginx.conf, for someone
// who wants to run them on a real nginx.
// NginxExportOrEmpty is NginxExport's shape for a frame that only wants
// the text: the error is not worth failing a read-only view over.
func (a *App) NginxExportOrEmpty() string {
	conf, _, err := a.NginxExport()
	if err != nil {
		return ""
	}
	return conf
}

func (a *App) NginxExport() (string, int, error) {
	conf, n, _, err := a.NginxExportReport()
	return conf, n, err
}

// NginxExportReport is NginxExport plus the extra directives the export
// leaves out, for the caller that tells the user which lines are missing.
func (a *App) NginxExportReport() (string, int, []nginx.Dropped, error) {
	spec, err := a.Spec()
	if err != nil {
		return "", 0, nil, err
	}
	conf, dropped := nginx.GenerateReport(spec.Mappings, nginx.GenOptions{WhitelistIPs: spec.WhitelistIPs})
	return conf, len(spec.Mappings), dropped, nil
}

// reportDropped appends the extra directives the generator left out to the
// apply warning, so a line the user wrote is never dropped silently.
func (a *App) reportDropped(dropped []nginx.Dropped) {
	if len(dropped) == 0 {
		return
	}
	msgs := make([]string, 0, len(dropped))
	for _, d := range dropped {
		msgs = append(msgs, fmt.Sprintf("「%s」的 %s 不会被写入配置（仅支持代理调优类指令）", d.Rule, d.Line))
		a.Log.Warn("额外指令被忽略：%s %s", d.Rule, d.Line)
	}
	a.mu.Lock()
	if a.applyWarn == "" {
		a.applyWarn = strings.Join(msgs, "；")
	} else {
		a.applyWarn += "；" + strings.Join(msgs, "；")
	}
	a.mu.Unlock()
}

// Import replaces the active scene's rules with a backup's.
func (a *App) Import(data []byte) error {
	res, err := services.Import(a.Store, a.ActiveWorkspace(), data)
	if err != nil {
		return err
	}
	a.Log.Info("导入完成：%d 条映射，%d 个快照，跳过 %d 条", res.MappingsImported, res.SnapshotsImported, res.Skipped)
	a.markDirty()
	return nil
}

// importKind names what a dropped file is by its extension: a JumpBoard
// backup, an nginx configuration, or nothing this app can use.
func importKind(ext string) string {
	switch strings.ToLower(ext) {
	case ".json":
		return "json"
	case ".conf":
		return "conf"
	default:
		return ""
	}
}

// ImportDroppedFiles takes the files dropped on the window and handles
// each one by what it is. A .conf's server blocks merge in as new
// mappings right away — additions are safe to do to a gesture. A .json
// backup replaces the whole rule set, which is too destructive to do
// unconfirmed, so it only raises the same preview a paste does and
// waits for the confirmation. Anything else is named and skipped — a
// drop is a gesture, not a dialog, so refusals are a status line, never
// a crash, and one bad file does not stop the ones behind it.
//
// A backup also stands alone: two .json files, or a .json beside
// anything else, would leave the user guessing which of the files won,
// so the whole drop is refused and nothing in it is imported — a
// preview that was already pending keeps its place.
//
// It runs on the caller's background goroutine; the summary it leaves in
// the status line covers the whole drop at once.
func (a *App) ImportDroppedFiles(paths []string) error {
	jsons := 0
	for _, p := range paths {
		if importKind(filepath.Ext(p)) == "json" {
			jsons++
		}
	}
	if jsons > 1 || (jsons == 1 && len(paths) > 1) {
		a.Fail("已忽略本次拖入的 %d 个文件：备份（.json）请单独拖入一个，不要与其它文件一起", len(paths))
		return nil
	}
	var imported, skippedFiles []string
	for _, p := range paths {
		base := filepath.Base(p)
		data, err := os.ReadFile(p)
		if err != nil {
			a.Fail("读取 %s 失败：%v", base, err)
			continue
		}
		switch importKind(filepath.Ext(p)) {
		case "json":
			pv, ok := sniffBackup(data)
			if !ok {
				a.Fail("导入 %s 失败：不是 JumpBoard 备份（JSON 中没有可识别的备份版本）", base)
				continue
			}
			// The preview is the whole import until the user confirms it:
			// nothing is written, so the rules the backup would replace
			// are still the ones standing if the preview is cancelled.
			a.mu.Lock()
			a.pastePending = pv
			a.mu.Unlock()
			a.notify()
			a.Info("已读取备份 %s，确认后才会替换现有规则", base)
		case "conf":
			n, err := a.ImportNginxConf(data)
			if err != nil {
				a.Fail("导入 %s 失败：%v", base, err)
				continue
			}
			// The bar remembers the path, not the bytes: by the time the
			// user asks for an interpretation the file may already be gone,
			// and that read failure is then reported as an error rather
			// than explained from a copy the user cannot see. A dropped
			// backup replaces the rules and is no interpretation entry, so
			// it records nothing.
			a.setConfImport(ConfImport{Path: p, Name: base, Count: n})
			imported = append(imported, fmt.Sprintf("%s（合并 %d 条）", base, n))
		default:
			skippedFiles = append(skippedFiles, base)
		}
	}
	if len(imported) > 0 {
		a.Info("已导入 %d 个文件：%s", len(imported), strings.Join(imported, "、"))
	}
	if len(skippedFiles) > 0 {
		a.Fail("已跳过不支持的文件：%s（支持 .json 备份与 .conf 配置）", strings.Join(skippedFiles, "、"))
	}
	return nil
}

// ImportNginxConf merges an nginx.conf's server blocks in as new
// mappings, for a conf dragged onto the window. Unlike Import — a
// backup, which replaces everything — a conf is additions.
func (a *App) ImportNginxConf(data []byte) (int, error) {
	added, skipped, err := services.ImportNginxConf(a.Store, a.ActiveWorkspace(), data)
	if err != nil {
		return 0, err
	}
	a.Log.Info("从 nginx 配置导入 %d 条映射，跳过 %d 块", added, skipped)
	a.markDirty()
	return added, nil
}

// Wipe clears every piece of data and rebuilds the engine.
func (a *App) Wipe() error {
	_ = a.Eng.Stop()
	if err := a.Store.Wipe(); err != nil {
		return err
	}
	if err := a.Store.EnsureLocalHost(); err != nil {
		return err
	}
	if err := a.Store.EnsureWorkspaces(); err != nil {
		return err
	}
	a.refreshEngine()
	a.Log.Warn("已清空所有数据")
	// The settings live in the store and are mirrored in memory; a wipe
	// resets the store, so the mirror has to be reloaded or the window
	// keeps showing the old theme and, worse, an "enabled" whitelist that
	// the next apply reads as off — which would allow every address.
	theme := ThemeChoice(a.Store.Setting(store.SettingTheme, string(ThemeSystem)))
	whitelistOn := a.Store.WhitelistOn()
	nginxLogRead := a.Store.SettingBool(store.SettingNginxLogRead, true)
	// The name is read from the store it was just wiped from — the old
	// mirror is being replaced, not consulted.
	var hostName string
	if name, err := a.Store.HostName(); err == nil {
		hostName = name
	}
	a.mu.Lock()
	// The scenes are data too: what the wipe leaves is the one scene a
	// fresh database starts with, active and with no edits waiting.
	a.activeWS = store.DefaultWorkspaceID
	a.dirty = false
	// The mirror is written behind the same lock the accessors read with:
	// a wipe runs on a background goroutine, and the frame may be drawing
	// the theme and the whitelist switch it is replacing.
	a.theme, a.whitelistOn, a.nginxLogRead, a.hostName = theme, whitelistOn, nginxLogRead, hostName
	a.mu.Unlock()
	if err := a.Reload(); err != nil {
		return err
	}
	return nil
}
