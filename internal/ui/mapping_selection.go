package ui

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/appt"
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
func (v *View) batchBar(c *ui.Context, t Tokens, filtered []model.Mapping, busy bool) {
	a := v.App
	// A choice narrows the bar's reach as surely as a filter does: only
	// the chosen rows the table still shows take the batch, so a search
	// hiding part of the choice leaves those rows untouched.
	if chosen := v.chosenInFiltered(filtered); len(chosen) > 0 {
		var ids, onIDs, offIDs []string
		for _, m := range chosen {
			ids = append(ids, m.ID)
			if m.Enabled {
				onIDs = append(onIDs, m.ID)
			} else {
				offIDs = append(offIDs, m.ID)
			}
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "已选 %d 条 · 启用 %d · 停用 %d", len(chosen), len(onIDs), len(offIDs)).
				FontSize(CaptionSize).Bold().TextColor(t.FG)
			ui.Spacer(c)
			if QuietAction(c, t, "批量启用", busy || len(offIDs) == 0).FontSize(CaptionSize).
				Tooltip("启用选中的停用规则").Clicked() {
				a.RunBackground(func() error { return a.SetMappingsEnabled(offIDs, true) })
			}
			if QuietAction(c, t, "批量停用", busy || len(onIDs) == 0).FontSize(CaptionSize).
				Tooltip("停用选中的启用规则").Clicked() {
				a.RunBackground(func() error { return a.SetMappingsEnabled(onIDs, false) })
			}
			if DangerQuietButton(c, t, "批量删除").FontSize(CaptionSize).Disabled(busy).
				Tooltip("删除选中的规则").Clicked() {
				a.Ask(&appt.Confirm{
					Title:       "批量删除",
					Body:        fmt.Sprintf("将删除选中的 %d 条规则，删除后无法恢复，需要重新创建。", len(ids)),
					Label:       "确认删除",
					Destructive: true,
					// The choice is the frame's own state, so the rows it
					// names are pruned by the frame once the store lets
					// them go, never from this background action.
					Run: func() error { return a.DeleteMappings(ids) },
				})
			}
			if QuietAction(c, t, "取消选择", busy).FontSize(CaptionSize).
				Tooltip("清空当前选择").Clicked() {
				v.chosen.Clear()
			}
		})
		return
	}
	var onIDs, offIDs []string
	for _, m := range filtered {
		if m.Enabled {
			onIDs = append(onIDs, m.ID)
		} else {
			offIDs = append(offIDs, m.ID)
		}
	}
	scope := "当前列表"
	// The AI filter counts as a filter here too: the bar acts on what is
	// on screen, which an AI ask has narrowed as surely as a search did.
	if _, _, aiQuery, _, _ := v.App.AIFilterState(); v.query != "" || v.filter != 0 || v.groupFilter != "" || aiQuery != "" {
		scope = "筛选结果"
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Textf(c, "%s %d 条 · 启用 %d · 停用 %d", scope, len(filtered), len(onIDs), len(offIDs)).
			FontSize(CaptionSize).TextColor(t.Muted)
		ui.Spacer(c)
		// Enabling and disabling are reversible, so neither asks first: the
		// change lands and the toast offers 撤销. A dialog here would charge
		// every use for a mistake that costs one click to undo, and the
		// rules only take effect on the next 应用配置 anyway.
		if len(offIDs) > 0 {
			if QuietAction(c, t, "全部启用", busy).FontSize(CaptionSize).
				Tooltip("启用当前列表中停用的规则，改完后需应用配置；可撤销").Clicked() {
				ids := append([]string(nil), offIDs...)
				a.RunBackground(func() error { return a.SetMappingsEnabled(ids, true) })
			}
		}
		if len(onIDs) > 0 {
			if QuietAction(c, t, "全部停用", busy).FontSize(CaptionSize).
				Tooltip("停用当前列表中启用的规则，改完后需应用配置；可撤销").Clicked() {
				ids := append([]string(nil), onIDs...)
				a.RunBackground(func() error { return a.SetMappingsEnabled(ids, false) })
			}
		}
	})
}

// chosenInFiltered keeps the chosen rules the table is showing. A choice
// can hold rows a filter or a search has hidden; the batch actions take
// only what is on screen, the same scope the bar's 全部启用/全部停用 take.
func (v *View) chosenInFiltered(filtered []model.Mapping) []model.Mapping {
	out := make([]model.Mapping, 0, len(filtered))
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
