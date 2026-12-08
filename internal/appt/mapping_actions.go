package appt

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/nginx"
	"strings"
)

// DeleteMapping removes a mapping.
func (a *App) DeleteMapping(id string) error {
	m, err := a.Store.GetMapping(id)
	if err != nil {
		return err
	}
	if err := a.Store.DeleteMapping(id); err != nil {
		return err
	}
	a.Log.Info("删除映射「%s」", m.Name)
	a.markDirty()
	return nil
}

// SetMappingEnabled turns one mapping on or off.
//
// Dirty is marked before the operation log write: the store change is
// what makes the running configuration stale, and a waiter that only
// watches Enabled must not observe the flip before Dirty is set
// (Windows scheduling made that race fail TestToggleMapping).
func (a *App) SetMappingEnabled(id string, on bool) error {
	m, err := a.Store.GetMapping(id)
	if err != nil {
		return err
	}
	if err := a.Store.SetMappingEnabled(id, on); err != nil {
		return err
	}
	a.markDirty()
	if on {
		a.Log.Info("启用映射「%s」", m.Name)
	} else {
		a.Log.Info("停用映射「%s」", m.Name)
	}
	return nil
}

// MoveMapping swaps one mapping with its neighbour, up or down, so the
// table's order is what the user arranges it to be. Only the sort order
// changes: the rules themselves are the same, so the engine and the
// configuration it generates are untouched and nothing is marked dirty.
func (a *App) MoveMapping(id string, up bool) error {
	m, err := a.Store.GetMapping(id)
	if err != nil {
		return err
	}
	ids, err := a.Store.MappingIDs(a.ActiveWorkspace())
	if err != nil {
		return err
	}
	at := -1
	for i, v := range ids {
		if v == id {
			at = i
			break
		}
	}
	if at < 0 {
		return fmt.Errorf("映射「%s」不在排序列表中", m.Name)
	}
	to := at + 1
	if up {
		to = at - 1
	}
	if to < 0 || to >= len(ids) {
		// Already at the edge: nothing to do, and no toast either — the
		// action cannot fail, only do nothing.
		return nil
	}
	ids[at], ids[to] = ids[to], ids[at]
	if err := a.Store.ReorderMappings(a.ActiveWorkspace(), ids); err != nil {
		return err
	}
	dir := "下移"
	if up {
		dir = "上移"
	}
	a.Log.Info("%s映射「%s」", dir, m.Name)
	return nil
}

// ReorderFilteredMappings applies the order a drag of the table left the
// rows it shows in: shown holds those ids, in their new order. A filter or
// a search may narrow the table, so the rows the drag could not see keep
// their places, and the shown ones take the shown slots in the order the
// drag left them — the table the user watches moves exactly as it lands.
// Like 上移/下移, only the sort order changes: the engine and the
// configuration it generates are untouched and nothing is marked dirty.
func (a *App) ReorderFilteredMappings(shown []string) error {
	ids, err := a.Store.MappingIDs(a.ActiveWorkspace())
	if err != nil {
		return err
	}
	shownAt := make(map[string]int, len(shown))
	for i, id := range shown {
		shownAt[id] = i
	}
	next := make([]string, len(ids))
	j := 0
	for pos, id := range ids {
		if _, ok := shownAt[id]; !ok {
			next[pos] = id // a row the drag could not see stays put
			continue
		}
		next[pos] = shown[j]
		j++
	}
	if j != len(shown) {
		// The table the drag came from was narrower than the store thinks,
		// or wider: acting on it would silently drop or duplicate rows.
		return fmt.Errorf("拖动排序时表里的映射与配置不一致，请刷新后再试")
	}
	if err := a.Store.ReorderMappings(a.ActiveWorkspace(), next); err != nil {
		return err
	}
	a.Log.Info("拖动调整了映射顺序")
	return nil
}

// SetMappingsEnabled turns every listed mapping on or off in one pass.
//
// It stops on the first failure so a partial batch leaves a clear toast;
// successful flips already mark the configuration dirty.
func (a *App) SetMappingsEnabled(ids []string, on bool) error {
	if len(ids) == 0 {
		return nil
	}
	n := 0
	for _, id := range ids {
		if err := a.SetMappingEnabled(id, on); err != nil {
			if n > 0 {
				a.markDirty()
			}
			return fmt.Errorf("已处理 %d 条，第 %d 条失败：%w", n, n+1, err)
		}
		n++
	}
	// Enabling or disabling a rule is fully reversible, so it is offered as
	// an undo instead of a confirmation: the change lands immediately and
	// the toast carries the way back. Asking first would charge every use a
	// dialog for a mistake that costs one click to fix.
	verb := "已启用"
	if !on {
		verb = "已停用"
	}
	ids = append([]string(nil), ids...)
	a.setStatusUndoable(fmt.Sprintf("%s %d 条规则", verb, n), &UndoAction{
		Label: "撤销",
		Run:   func() error { return a.SetMappingsEnabled(ids, !on) },
	})
	return nil
}

// DeleteMappings removes every listed mapping in one pass.
//
// Like SetMappingsEnabled it stops on the first failure so a partial
// batch leaves a clear toast; successful deletions already mark the
// configuration dirty.
func (a *App) DeleteMappings(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	n := 0
	for _, id := range ids {
		if err := a.DeleteMapping(id); err != nil {
			if n > 0 {
				a.markDirty()
			}
			return fmt.Errorf("已处理 %d 条，第 %d 条失败：%w", n, n+1, err)
		}
		n++
	}
	a.setStatus(fmt.Sprintf("已删除 %d 条规则", n), false)
	return nil
}

// CopyAddress puts a mapping's public address on the clipboard, which is
// what someone sharing a rule actually needs.
func (a *App) CopyAddress(m model.Mapping) error {
	if EffectiveListenPort(m) == 0 {
		return fmt.Errorf("「%s」没有监听端口，没有可复制的地址", m.Name)
	}
	addr := nginx.HumanizeListen(m)
	if strings.HasPrefix(addr, ":") {
		addr = "本机" + addr
	}
	a.mu.Lock()
	a.copied = addr
	a.mu.Unlock()
	if a.Clipboard != nil {
		a.Clipboard(addr)
	}
	a.setStatus("已复制 "+addr, false)
	return nil
}

// CopyText puts arbitrary text on the clipboard — a diagnostic command,
// say — by the same path CopyAddress takes.
func (a *App) CopyText(text string) error {
	if text == "" {
		return nil
	}
	a.mu.Lock()
	a.copied = text
	a.mu.Unlock()
	if a.Clipboard != nil {
		a.Clipboard(text)
	}
	// A command can run long; the toast keeps to one line's worth.
	a.setStatus("已复制 "+truncateNotice(text, 60), false)
	return nil
}

// CloneMapping copies a mapping under a new name.
func (a *App) CloneMapping(id string) error {
	m, err := a.Store.GetMapping(id)
	if err != nil {
		return err
	}
	m.ID = ""
	m.Name += " 副本"
	m.Enabled = false
	// The listen port would collide with the original's, so clear it and
	// let the user pick one.
	m.ListenPort = 0
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
		return err
	}
	a.Log.Info("克隆映射「%s」", m.Name)
	a.markDirty()
	return nil
}
