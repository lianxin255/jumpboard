package appt

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/nginx"
)

// SnapshotView returns the snapshot opened for reading.
func (a *App) SnapshotView() *model.Snapshot { return a.snapshotView }

// SetSnapshotView opens or closes the snapshot reader.
func (a *App) SetSnapshotView(s *model.Snapshot) {
	a.snapshotView = s
	a.notify()
}

// Rollback restores a snapshot's configuration into the rule set.
//
// A snapshot holds nginx directives, not the app's own model, so the
// mappings it names are imported back into the database and then applied:
// the snapshot becomes the truth for both.
func (a *App) RollbackSnapshot(sn model.Snapshot) error {
	mappings, err := nginx.Parse(sn.Content)
	if err != nil {
		return fmt.Errorf("快照无法解析：%v", err)
	}
	// Keep a record of what the rollback replaces, so the history grows
	// instead of being the thing a rollback throws away. The snapshot of
	// the rules as they stand now is what a second rollback returns to.
	if current, _, genErr := a.NginxExport(); genErr != nil {
		a.Log.Warn("回滚前保存当前配置失败：%v", genErr)
	} else if err := a.Store.AddSnapshot(current, "rollback"); err != nil {
		return fmt.Errorf("保存回滚前的配置失败：%v", err)
	}
	if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), mappings); err != nil {
		return err
	}
	if err := a.Reload(); err != nil {
		return err
	}
	if err := a.Apply(); err != nil {
		return err
	}
	a.Log.Info("已回滚到快照 %s（%d 条映射已恢复）", sn.ID, len(mappings))
	a.setStatus(fmt.Sprintf("已回滚：%d 条映射已恢复", len(mappings)), false)
	return nil
}
