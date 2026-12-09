package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
)

// mappingsPage draws the forwarding rules.
func (v *View) mappingsPage(c *ui.Context, t Tokens) {
	a := v.App
	mappings, _, _, _, _, _, busy, _ := a.Snapshot()

	groups := distinctGroups(mappings)
	// A selected group can vanish: its rule edited into another group, or
	// deleted outright. The chip row would no longer show the group, so
	// the filter would quietly match nothing — the view follows the data
	// and falls back to 全部.
	if v.groupFilter != "" {
		kept := false
		for _, g := range groups {
			kept = kept || g == v.groupFilter
		}
		if !kept {
			v.groupFilter = ""
		}
	}

	filtered := filterMappings(mappings, v.query, v.filter, v.groupFilter)
	// The AI filter narrows what the search left: once one has landed —
	// its query is set, which is the flag, so "matched nothing" stays a
	// filter too — only the rows it named stay, possibly none, which the
	// empty-state card below explains. While the ask is out the table is
	// unfiltered: guessing rows the model has not named yet would only
	// flicker.
	if _, _, aiQuery, _, aiIDs := a.AIFilterState(); aiQuery != "" {
		kept := make([]model.Mapping, 0, len(filtered))
		for _, m := range filtered {
			if aiIDs[m.ID] {
				kept = append(kept, m)
			}
		}
		filtered = kept
	}
	// Rows the store no longer holds leave the choice. A delete runs on a
	// background goroutine, which must not touch the frame's own state,
	// so the frame that first sees the rows gone drops their ids — a
	// row's own delete, a batch, and a wipe all land here.
	if v.chosen.Len() > 0 {
		live := make(map[string]bool, len(mappings))
		for _, m := range mappings {
			live[m.ID] = true
		}
		for id := range v.chosen.All() {
			if !live[id] {
				v.chosen.Remove(id)
			}
		}
	}

	// The whole page is a drop target: a backup or an nginx.conf dragged
	// anywhere on the rules imports, with the border lighting up while a
	// file hangs over it. DroppedFiles hands over the paths; what each
	// one becomes is importDropped's decision.
	page := ui.Column(c).Fill().Padding(PagePadY, PagePadX).Gap(12)
	if paths := page.DroppedFiles(); paths != nil {
		v.importDropped(paths)
	}
	if page.FileDragOver() {
		page.Border(2, t.Accent)
	}
	page.Children(func() {

		// The page's tool rows, one meaning each, following the plan: the
		// first is where the rules live — which scene's rules, and every
		// door that creates one (a blank form, a template, a paste), with
		// 新建映射 last as the page's primary action. The second narrows
		// what the table shows: the search through it, the status segments
		// and the AI filter. The third is the group chips alone, so a rule
		// book with many groups can never push the search or the doors off
		// the page. Creation and filtering never share a row.
		ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
			v.workspaceChips(c, t, busy)
			ui.Spacer(c)
			if len(mappings) > 0 {
				if SecondaryAction(c, t, "从模板新建", busy).Clicked() {
					a.SetTemplatePicker(true)
				}
				if SecondaryAction(c, t, "粘贴导入", busy).Label("粘贴导入").
					Tooltip("把剪贴板里的 JumpBoard 备份（JSON）或 nginx 配置导入进来").Clicked() {
					a.RunBackground(a.StartPasteImport)
				}
			}
			if len(mappings) > 0 {
				if PrimaryAction(c, t, "新建映射", busy).
					Tooltip("新建一条映射（⌘N）").Clicked() {
					a.OpenForm(nil)
				}
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			if len(mappings) > 0 {
				v.searchBox(c, t)
				ui.Segmented(c, &v.filter, "全部", "已启用", "已停用").Label("筛选").Height(ControlHeight)
			}
			ui.Spacer(c)
			// The AI's doors sit on the quiet right edge of the filter row:
			// a first run can ask for its first rules in one sentence even
			// with no rules yet.
			v.aiEntry(c, t)
			v.aiFilterBar(c, t)
		})
		// The group chips: one row of their own, under the filters they
		// narrow — the plan's placement, and the one that keeps a long
		// group list from crowding the row above.
		if len(mappings) > 0 && len(groups) > 0 {
			v.groupChips(c, t, groups)
		}
		// The line a filter ask leaves behind: its error, or its rationale
		// and the button that puts the table back.
		v.aiFilterResult(c, t)
		// The window bar's actions and what they leave behind: the pending
		// strip, an apply failure, a warning, an outside edit. Each row is
		// drawn only while it is true.
		v.pageNotices(c, t, busy)
		// A dropped conf leaves a bar offering the interpretation, and its
		// card lands right below: the answer sits where the drop did.
		v.confImportBar(c, t, busy)
		v.interpretSection(c, t, "import")

		if len(mappings) == 0 {
			v.mappingsEmpty(c, t, busy)
			return
		}

		if len(filtered) == 0 {
			panelShell(c, t).Grow(1).Children(func() {
				v.filterEmpty(c, t)
				ui.Box(c).FillWidth().Shrink(0).Padding(8, 14).
					BorderWidth(0, 1, 0, 0).BorderColor(t.Hair).Children(func() {
					v.batchBar(c, t, filtered, busy)
				})
			})
			return
		}

		// The rows keep their state by ID as the list changes, so the
		// choice below follows its rows as they are filtered, reordered
		// and reloaded, and a row dragged away stays itself.
		// What the choice holds on screen: the rows the bar's batch
		// buttons and the chosen rows' context menu act on.
		chosenFiltered := v.chosenInFiltered(filtered)
		v.table.Key = func(i int) any { return filtered[i].ID }
		v.table.Label = func(i int) string { return filtered[i].Name }
		// Rows can be chosen together: a click chooses one, ⌘-click adds
		// or takes one out, ⇧-click a run, ⌘A everything shown. The
		// choice is what a drag of a chosen row carries, as the desktop
		// does; nothing else here acts on it, and a right-click on a row
		// not chosen chooses it alone before its menu opens.
		v.table.Selection = &v.chosen
		// A row dragged to a new place reorders through the same store
		// call the context menu's 上移/下移 use. The toolkit carries the
		// dragged rows at half opacity and draws the line they would land
		// on; what the drop hands over are the dragged rows — the whole
		// choice when the row grabbed is one of them, else that row
		// alone — and the row they go before, in the indices of the list
		// as it stands.
		v.table.Reorder = func(rows []int, to int) {
			inDrag := make(map[int]bool, len(rows))
			moved := make([]string, 0, len(rows))
			for _, r := range rows {
				inDrag[r] = true
				moved = append(moved, filtered[r].ID)
			}
			// The shown list, without the dragged rows, with them back
			// where they landed: `to` is the original index of the row
			// they go before, the count of rows for the end.
			var rest []string
			at := 0
			for i, m := range filtered {
				if i == to {
					at = len(rest)
				}
				if !inDrag[i] {
					rest = append(rest, m.ID)
				}
			}
			if to == len(filtered) {
				at = len(rest)
			}
			shown := make([]string, 0, len(filtered))
			shown = append(shown, rest[:at]...)
			shown = append(shown, moved...)
			shown = append(shown, rest[at:]...)
			a.RunBackground(func() error { return a.ReorderFilteredMappings(shown) })
		}

		// The workbench itself: one surface panel holding the table, with
		// the batch bar as the panel's own footer — the counts and the
		// batch actions are the table's, stated where the table ends
		// rather than in a row above it.
		panelShell(c, t).Grow(1).Children(func() {
			// Under the narrow threshold the fixed columns rebalance — a
			// shorter name column, a tighter actions column — so the
			// forwarding relation keeps room at the window's floor; the
			// relation answers by stacking (forwardCell).
			w, _ := c.Size()
			narrow := w < forwardNarrowW
			nameCol, actionsCol := float32(200), float32(84)
			if narrow {
				nameCol, actionsCol = 132, 76
			}
			cols := []ui.TableColumn{
				{Title: "规则", Width: nameCol},
				{Title: "协议", Width: 72},
				{Title: "转发关系"},
				{Title: "健康", Width: 116},
				{Title: "启用", Width: 64},
				// The actions column carries no title: the two glyphs say
				// themselves, and the plan leaves the header blank so the
				// eye stops at 启用 rather than at a word with nothing to
				// group.
				{Title: "", Width: actionsCol},
			}
			ui.Table(c, &v.table, cols, len(filtered), func(row, col int) {
				m := filtered[row]
				switch col {
				case 0:
					v.nameCell(c, t, m, chosenFiltered)
				case 1:
					v.protoCell(c, t, m)
				case 2:
					v.forwardCell(c, t, m, narrow)
				case 3:
					v.healthCell(c, t, m)
				case 4:
					on := m.Enabled
					if CompactSwitch(c, &on).Label("启用-" + m.Name).Changed() {
						id := m.ID
						a.RunBackground(func() error { return a.SetMappingEnabled(id, on) })
					}
				case 5:
					v.rowActions(c, t, m, busy)
				}
			}).Grow(1)
			ui.Box(c).FillWidth().Shrink(0).Padding(8, 14).
				BorderWidth(0, 1, 0, 0).BorderColor(t.Hair).Children(func() {
				v.batchBar(c, t, filtered, busy)
			})
		})
	})
}
