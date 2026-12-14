package app

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
)

// mappingsEmpty is the first-run card: the Relay mark — the relation the
// page is for — over one clear path to add a rule.
func (v *View) mappingsEmpty(c *ui.Context, t Tokens, busy bool) {
	a := v.App
	ui.Column(c).Fill().Center().Gap(14).Children(func() {
		emptyStateCard(c, t, 460,
			"还没有转发规则",
			"把内网 MySQL、SSH、Web 等服务转到这台机器的端口上；建好后点「应用配置」或 ⌘R，立刻对外生效。",
			4, func() {
				if PrimaryAction(c, t, "新建映射", busy).
					Tooltip("新建一条映射（⌘N）").Clicked() {
					a.OpenForm(nil)
				}
				if SecondaryAction(c, t, "从模板新建", busy).Clicked() {
					a.SetTemplatePicker(true)
				}
			})
		ui.Text(c, "常用模板：SSH · RDP · MySQL · Redis · Web").FontSize(CaptionSize).TextColor(t.Muted)
	})
}

// emptyState draws the placeholder a page shows with nothing in it.
func (v *View) emptyState(c *ui.Context, t Tokens, title, hint string) {
	ui.Column(c).Fill().Center().Gap(10).Children(func() {
		emptyCard(c, t, 360).Children(func() {
			ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(HeadSize).Bold().TextColor(t.FG).Balance()
				ui.Text(c, hint).FontSize(NoteSize).TextColor(t.Muted)
			})
		})
	})
}

// batchBar offers enable/disable for the rules currently on screen — or,
// while rows are chosen, for the choice alone.
func (v *View) batchBar(c *ui.Context, t Tokens, filtered, chosen []model.Mapping, busy bool) {
	a := v.App
	rows := filtered
	selected := len(chosen) > 0
	scope := "当前列表"
	if selected {
		rows, scope = chosen, "已选"
	} else if _, _, aiQuery, _, _, _ := a.aiFilter(); v.query != "" || v.filter != 0 || v.groupFilter != "" || aiQuery != "" {
		scope = "筛选结果"
	}
	enabled := 0
	for i := range rows {
		if rows[i].Enabled {
			enabled++
		}
	}
	disabled := len(rows) - enabled
	// Capture IDs from this frame only when its action is taken.
	toggle := func(label, hint string, on bool, count int) {
		if count == 0 && !selected {
			return
		}
		if QuietAction(c, t, label, busy || count == 0).FontSize(CaptionSize).Tooltip(hint).Clicked() {
			ids := make([]string, 0, count)
			for i := range rows {
				if rows[i].Enabled != on {
					ids = append(ids, rows[i].ID)
				}
			}
			a.RunBackground(func() error { return a.SetMappingsEnabled(ids, on) })
		}
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		text := ui.Textf(c, "%s %d 条 · 启用 %d · 停用 %d", scope, len(rows), enabled, disabled).
			FontSize(CaptionSize).TextColor(t.Muted)
		if selected {
			text.Bold().TextColor(t.FG)
		}
		ui.Spacer(c)
		if !selected {
			toggle("全部启用", "启用当前列表中停用的规则，改完后需应用配置；可撤销", true, disabled)
			toggle("全部停用", "停用当前列表中启用的规则，改完后需应用配置；可撤销", false, enabled)
			return
		}
		toggle("批量启用", "启用选中的停用规则", true, disabled)
		toggle("批量停用", "停用选中的启用规则", false, enabled)
		if DangerQuietButton(c, t, "批量删除").FontSize(CaptionSize).Disabled(busy).
			Tooltip("删除选中的规则").Clicked() {
			ids := make([]string, len(chosen))
			for i := range chosen {
				ids[i] = chosen[i].ID
			}
			a.Ask(&Confirm{
				Title: "批量删除", Body: fmt.Sprintf("将删除选中的 %d 条规则，删除后无法恢复，需要重新创建。", len(ids)),
				Label: "确认删除", Destructive: true,
				Run: func() error { return a.DeleteMappings(ids) },
			})
		}
		if QuietAction(c, t, "取消选择", busy).FontSize(CaptionSize).
			Tooltip("清空当前选择").Clicked() {
			v.chosen.Clear()
		}
	})
}

// chosenInFiltered keeps the chosen rules the table is showing. A choice
// can hold rows a filter or a search has hidden; the batch actions take
// only what is on screen, the same scope the bar's 全部启用/全部停用 take.
func (v *View) chosenInFiltered(filtered []model.Mapping) []model.Mapping {
	if v.chosen.Len() == 0 {
		return nil
	}
	out := make([]model.Mapping, 0, min(v.chosen.Len(), len(filtered)))
	for _, m := range filtered {
		if v.chosen.Has(m.ID) {
			out = append(out, m)
		}
	}
	return out
}

// filterEmpty is the card shown when search/filter matches nothing.
func (v *View) filterEmpty(c *ui.Context, t Tokens) {
	ui.Column(c).Fill().Center().Gap(12).Children(func() {
		emptyCard(c, t, 420).Children(func() {
			ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "没有匹配的规则").FontSize(HeadSize).Bold().TextColor(t.FG)
				hint := "试试别的关键词，或清掉筛选条件。"
				if v.query != "" {
					hint = fmt.Sprintf("没有名称、域名或端口匹配「%s」的规则。", v.query)
				}
				ui.Text(c, hint).FontSize(BodySize).TextColor(t.Muted)
				ui.Row(c).Gap(8).Children(func() {
					if QuietAction(c, t, "清除筛选", false).Clicked() {
						v.query = ""
						v.filter = 0
						v.groupFilter = ""
						// The AI filter may be the reason nothing matched;
						// one button retires every filter the page has.
						v.App.ClearAIFilter()
					}
					if v.filter != 0 {
						if QuietAction(c, t, "显示全部", false).Clicked() {
							v.filter = 0
						}
					}
				})
			})
		})
	})
}
