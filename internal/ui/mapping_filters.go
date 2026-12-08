package ui

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/ui/icons"
	"strconv"
	"strings"
)

// searchBox is the mappings page's filter: a plain text input, so that
// ⌘F can focus it — the input itself carries the AutoFocus, and changing
// its Key on the shortcut rebirths it, which is the one moment AutoFocus
// takes the caret. (The toolkit's SearchField hides its input inside a
// wrapper that neither Handle.Focus nor AutoFocus can reach.)
func (v *View) searchBox(c *ui.Context, t Tokens) {
	ui.Box(c).Width(240).Padding(0, 10).Radius(RadiusButton).
		Background(t.Chip).Border(1, t.Border).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Search).Size(13, 13).TextColor(t.Meta)
			// The key goes on the context before the input is built: a
			// TextInput owns its buffer in state, so its identity has to
			// be fixed up front, not changed afterwards.
			ic := c.Key("search-" + strconv.Itoa(v.searchBorn))
			ui.TextInput(ic, &v.query).Placeholder("搜索规则 / 端口 / IP").Grow(1).
				Label("搜索规则").
				Tooltip("按名称、域名、端口搜索（⌘F）").
				AutoFocus()
			if v.query != "" {
				if ui.Text(c, "×").FontSize(NoteSize).TextColor(t.Meta).
					Label("清空搜索").Clicked() {
					v.query = ""
				}
			}
		})
	})
}

// workspaceChips is the scene switcher: a complete 32-DIP select, not a
// row of chips that breaks in a narrow window. The trigger names the
// active scene; its menu lists every scene with the rule count. Choosing
// another scene goes through the existing confirmation and transactional
// apply, while 管理场景 stays a separate action beside it.
func (v *View) workspaceChips(c *ui.Context, t Tokens, busy bool) {
	a := v.App
	list, active := a.WorkspacesState()
	if active != v.workspaceLoaded {
		v.workspaceLoaded, v.workspaceChoice = active, active
	}
	selected := active
	if v.workspaceChoice != "" {
		selected = v.workspaceChoice
	}
	choice := ui.SelectBase(c, &selected)
	choice.Trigger.Height(ControlHeight).MinWidth(190).Padding(0, 11).Gap(8).
		AlignItems(ui.Center).Radius(RadiusButton).
		Background(t.Surface3).Border(1, t.Border).
		Label("当前场景").Tooltip("选择整套映射；有未应用改动时会先确认").
		Children(func() {
			ui.Icon(c, icons.Relay).Size(15, 15).TextColor(t.FG2)
			ui.Text(c, "场景").FontSize(NoteSize).TextColor(t.FG2)
			ui.Text(c, a.WorkspaceName(selected)).FontSize(BodySize).FontWeight(500).TextColor(t.FG)
			ui.Spacer(c)
			ui.Text(c, "⌄").FontSize(NoteSize).TextColor(t.FG2)
		})
	choice.Popup(func(panel ui.Element) {
		panel.Padding(6).Radius(RadiusButton).Background(t.Surface3).
			Border(1, t.Border).Shadow(0, 8, 24, 0, t.Shadow).MinWidth(250)
		ui.Text(c, "切换整套映射，当前改动会保留").FontSize(CaptionSize).
			TextColor(t.FG2).Padding(4, 8, 8, 8)
		for _, w := range list {
			w := w
			on := w.ID == active
			item := choice.Item(w.ID).FillWidth().Padding(7, 9).Gap(8).
				AlignItems(ui.Center).Radius(RadiusChip).
				Label("场景 " + w.Name).Tooltip("切换到「" + w.Name + "」")
			if on {
				item.Background(t.AccentSoft)
			} else if item.Hovered() {
				item.Background(t.Surface2)
			}
			item.Children(func() {
				ui.Text(c, w.Name).FontSize(BodySize).FontWeight(func() int {
					if on {
						return 500
					}
					return 400
				}()).TextColor(t.FG)
				ui.Spacer(c)
				count := 0
				if rules, err := a.Store.ListMappings(w.ID); err == nil {
					count = len(rules)
				}
				ui.Textf(c, "%d 条规则", count).FontSize(CaptionSize).TextColor(t.FG2)
				if on {
					ui.Text(c, "当前").FontSize(CaptionSize).TextColor(t.Accent)
				}
			})
		}
	})
	if selected != active && selected != "" {
		v.workspaceChoice = active
		a.RequestSwitchWorkspace(selected)
	}
	if SecondaryAction(c, t, "管理场景", busy).Height(ControlHeight).
		Tooltip("在设置里新建、改名、删除场景").Clicked() {
		a.SetPage(appt.PageSettings)
	}
}

// sceneChipStyle is kept for the scene chip's color contract in tests;
// the workspace control itself is now the select above.
func sceneChipStyle(e ui.Element, t Tokens, on bool) ui.Element {
	if on {
		return e.FontWeight(500).TextColor(t.Accent).
			Background(t.AccentSoft).Border(1, t.AccentLine)
	}
	return chipQuiet(e.TextColor(t.FG2), t)
}

// groupChips is the group filter under the search box: 全部, then one chip
// per group in use, in first-seen order. A click picks the group the table
// shows alongside the text query; the selected chip says so in accent, the
// way the sidebar's tab does. The row wraps, so a long rule book cannot
// push its oldest group off screen.
func (v *View) groupChips(c *ui.Context, t Tokens, groups []string) {
	if len(groups) == 0 {
		return
	}
	names := append([]string{"全部"}, groups...)
	// The chips own their row now: a wider bound lets a long group list
	// read across before it wraps, since it no longer shares space with
	// the search and the creation doors.
	ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().MaxWidth(720).Children(func() {
		for _, name := range names {
			// 全部 selects the empty filter, the state with no group chosen.
			target := name
			if name == "全部" {
				target = ""
			}
			on := v.groupFilter == target
			chip := ui.Text(c, name).FontSize(CaptionSize).SingleLine().
				Label("组 "+name).Tooltip("按分组筛选").
				Padding(3, 8).Radius(RadiusChip)
			chipStyle(chip, t, on)
			if chip.Clicked() {
				v.groupFilter = target
			}
		}
	})
}

// distinctGroups lists the groups in use, in first-seen order: the order
// the chips row shows them in.
func distinctGroups(mappings []model.Mapping) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mappings {
		if m.Group == "" || seen[m.Group] {
			continue
		}
		seen[m.Group] = true
		out = append(out, m.Group)
	}
	return out
}

// filterMappings keeps the rules the search and the filters let through.
// A group of "" lets every group by, grouped and ungrouped alike.
func filterMappings(all []model.Mapping, query string, filter int, group string) []model.Mapping {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]model.Mapping, 0, len(all))
	for _, m := range all {
		if group != "" && m.Group != group {
			continue
		}
		switch filter {
		case 1:
			if !m.Enabled {
				continue
			}
		case 2:
			if m.Enabled {
				continue
			}
		}
		if q != "" {
			listen, _ := localListenLabel(m)
			hay := strings.ToLower(fmt.Sprintf("%s %s %s %s %d %s",
				m.Name, m.ServerNames, m.UpstreamHost, listen, m.UpstreamPort, m.Protocol))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}
