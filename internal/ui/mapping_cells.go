package ui

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/ui/icons"
)

// protoColor is the tint of a protocol chip.
func protoColor(t Tokens, p model.Protocol) ui.Color {
	switch p {
	case model.UDP:
		return t.UDP
	case model.HTTP:
		return t.HTTP
	case model.HTTPS:
		return t.HTTPS
	default:
		return t.TCP
	}
}

// protoCell is the protocol's mark: a small classification patch — the
// protocol's hue in a tight badge with its own ink. The fill is the
// opaque surface the rows share so the badge reads the same on the
// canvas, on hover and on selection, and the area stays small: the
// protocol is a class, not the row's news. The cell itself is a neutral
// click band — a click or a drag start here chooses and drags the row,
// it does not edit the protocol.
func (v *View) protoCell(c *ui.Context, t Tokens, m model.Mapping) {
	color := protoColor(t, m.Protocol)
	ui.Box(c).Padding(1, 6).Radius(RadiusBadge).
		Background(t.Surface).Border(1, color).Children(func() {
		ui.Text(c, m.Protocol.Label()).FontSize(CaptionSize).Bold().TextColor(color)
	})
}

// nameCell shows the mapping's name and the host under it. The protocol
// has its own column, so it is not repeated here. The cell carries the
// row's context menu: what the 操作 column's buttons do, plus 克隆, copy,
// one right-click away. When the row is one of several chosen, the
// menu speaks for the whole choice instead, with the batch actions the
// bar offers.
func (v *View) nameCell(c *ui.Context, t Tokens, m model.Mapping, chosenFiltered []model.Mapping) {
	a := v.App
	id := m.ID
	listening, problem := v.App.RuleState(m.ID)
	cell := ui.Column(c).Gap(2)
	cell.ContextMenu(func(menu *ui.Menu) {
		// The menu names what the choice holds, not the row under it,
		// while several rows are chosen and this row is one of them. A
		// rule the search hid stays out of the batch: the choice is cut
		// to what the table shows, as the bar's buttons cut it.
		if v.chosen.Has(m.ID) && len(chosenFiltered) > 1 {
			var ids, onIDs, offIDs []string
			for _, cm := range chosenFiltered {
				ids = append(ids, cm.ID)
				if cm.Enabled {
					onIDs = append(onIDs, cm.ID)
				} else {
					offIDs = append(offIDs, cm.ID)
				}
			}
			if menu.Item("批量启用").Disabled(len(offIDs) == 0).Chosen() {
				a.RunBackground(func() error { return a.SetMappingsEnabled(offIDs, true) })
			}
			if menu.Item("批量停用").Disabled(len(onIDs) == 0).Chosen() {
				a.RunBackground(func() error { return a.SetMappingsEnabled(onIDs, false) })
			}
			menu.Separator()
			if menu.Item("批量删除…").Chosen() {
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
			menu.Separator()
			if menu.Item("取消选择").Chosen() {
				v.chosen.Clear()
			}
			return
		}
		if menu.Item("编辑").Chosen() {
			mm := m
			a.OpenForm(&mm)
		}
		if menu.Item("已启用").Checked(m.Enabled).Chosen() {
			mm := m
			a.RunBackground(func() error { return a.SetMappingEnabled(mm.ID, !mm.Enabled) })
		}
		menu.Separator()
		if menu.Item("克隆").Chosen() {
			a.RunBackground(func() error { return a.CloneMapping(id) })
		}
		if menu.Item("复制转发地址").Chosen() {
			mm := m
			a.RunBackground(func() error { return a.CopyAddress(mm) })
		}
		menu.Separator()
		if menu.Item("上移").Chosen() {
			a.RunBackground(func() error { return a.MoveMapping(id, true) })
		}
		if menu.Item("下移").Chosen() {
			a.RunBackground(func() error { return a.MoveMapping(id, false) })
		}
		menu.Separator()
		if menu.Item("删除…").Chosen() {
			name := m.Name
			a.Ask(&appt.Confirm{
				Title:       "删除映射",
				Body:        fmt.Sprintf("「%s」将被删除，需要重新创建。", name),
				Label:       "确认删除",
				Destructive: true,
				// As with the batch delete: the frame drops the row's id
				// from the choice when the store lets it go.
				Run: func() error { return a.DeleteMapping(id) },
			})
		}
		// A row of the choice — the only one chosen, or one among several
		// whose menu fell to the single-row branch above — can hand the
		// choice back.
		if v.chosen.Has(m.ID) {
			menu.Separator()
			if menu.Item("取消选择").Chosen() {
				v.chosen.Clear()
			}
		}
	})
	cell.Children(func() {
		// The name opens the detail popover; the anchor is the name
		// itself, so the panel points at what it is about. open is
		// recomputed from detailID every frame, which keeps the popover
		// honest when another row's name is clicked instead.
		name := ui.Text(c, m.Name).FontSize(BodySize).Bold().TextColor(t.FG).SingleLine().
			Tooltip("点一下看详情，右键更多操作")
		if name.Clicked() {
			if v.detailID == m.ID {
				v.detailID = ""
			} else {
				v.detailID = m.ID
			}
		}
		open := v.detailID == m.ID
		ui.Popover(c, name, &open, func() { v.detailPopover(c, t, m) })
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			// The dot says whether the rule is listening right now. It is
			// only drawn once the engine has been applied to: before that,
			// "not listening" is the expected state, not news.
			if v.App.EngineApplied() {
				dot := t.Muted
				hint := ""
				switch {
				case !m.Enabled:
					hint = "已停用"
				case listening:
					dot, hint = t.Success, "监听中"
				case problem == "" || problem == "未应用":
					hint = "改动还没应用"
				default:
					dot, hint = t.Danger, problem
				}
				ui.Box(c).Size(6, 6).Radius(3).Background(dot).Tooltip(hint)
			}
			ui.Text(c, displayHost(m)).FontSize(CaptionSize).TextColor(t.Meta).SingleLine()
			// A rule that cannot listen says why in the row itself.
			if v.App.EngineApplied() && m.Enabled && !listening && problem != "" && problem != "未应用" {
				ui.Text(c, problem).FontSize(CaptionSize).TextColor(t.Danger).SingleLine()
			}
		})
	})
}

// forwardNarrowW is the window width under which the workbench stacks the
// forwarding relation: below it there is no room for local and upstream
// beside each other, so each takes its own always-drawn line and the
// columns rebalance to give the relation what remains.
const forwardNarrowW = float32(1150)

// noPortLabel 顶替没有监听端口的 TCP/UDP 规则的地址：它不转发，编一个地址就成了谎话。
const noPortLabel = "未设置端口"

// localListenLabel：表格行和草稿卡片共用的监听地址。端口是规则的有效端口——留空的 Web 规则
// 是协议默认端口并带「默认」标记；配了域名就显示域名，比回环地址有用；
// 没有端口可听的规则照实说，不显示地址。
func localListenLabel(m model.Mapping) (label string, defaultPort bool) {
	host := "127.0.0.1"
	if m.ServerNames != "" {
		host = m.ServerNames
	}
	return listenLabel(host, m)
}

// listenLabel：同 localListenLabel，只是地址部分用给定的 host。
func listenLabel(host string, m model.Mapping) (label string, defaultPort bool) {
	port := appt.EffectiveListenPort(m)
	if port == 0 {
		return noPortLabel, false
	}
	return fmt.Sprintf("%s:%d", host, port), m.ListenPort == 0
}

// forwardCell shows what the mapping listens on and where it goes: the
// forwarding relation is the row's hero — the mono pair the row is for,
// at the row title's size on a window that has room, stacked one per
// line on one that does not. The group rides the secondary line beside
// the traffic counters, never the address line: the relation stays whole
// first, its metadata second. Both lines are geometry — drawn whenever
// the row has a group or the traffic display is on — so a row's height
// never changes as traffic arrives.
func (v *View) forwardCell(c *ui.Context, t Tokens, m model.Mapping, narrow bool) {
	localLabel, blankPort := localListenLabel(m)
	noPort := localLabel == noPortLabel
	info := v.App.RuleInfo(m.ID)
	a := v.App
	// The address is what someone shares, so a click puts it on the
	// clipboard rather than making them select the text by hand. A local
	// longer than the column keeps its whole self in the tooltip and the
	// clipboard; the line shows what fits, ended cleanly. 没有端口的规则没有地址可复制：
	// 写一句说明原因的普通文字。
	local := func(size float32) {
		text := ui.Text(c, localLabel).Font(FontMono).FontSize(size).SingleLine()
		if noPort {
			text.TextColor(t.Meta).Tooltip("没有监听端口，这条规则不转发；编辑规则填上端口")
			return
		}
		if text.TextColor(t.FG).Label("复制地址-"+m.Name).Tooltip("点一下复制本地地址").
			Padding(4, 8).Radius(RadiusChip).Background(t.Chip).Border(1, t.Border).Clicked() {
			mm := m
			a.RunBackground(func() error { return a.CopyAddress(mm) })
		}
	}
	// A web rule whose listen port was left blank shows the default it
	// will take; the marker is a label, the copied address stays what the
	// rule itself says.
	marker := func() {
		if blankPort {
			ui.Text(c, "（默认）").FontSize(CaptionSize).TextColor(t.Meta).NoWrap().
				Tooltip("监听端口留空时，Web 规则用默认端口：HTTP 80，HTTPS 443")
		}
	}
	upstream := func(size float32) {
		ui.Textf(c, "%s:%d", m.UpstreamHost, m.UpstreamPort).Font(FontMono).
			FontSize(size).TextColor(t.FG2).SingleLine().Tooltip("上游目标")
	}
	// relayConnector is the row's own mark: two endpoint blocks joined by
	// one line — the Relay motif without a second arrow, drawn small and
	// quiet between the addresses. It is a label, not a control — the
	// arrow text beside it and the local address carry everything
	// clickable the relation has.
	relayConnector := func(name string) {
		ui.Icon(c, icons.Connector).Size(20, 12).TextColor(t.Meta).
			Label("转发-" + name).Tooltip("本地端口转发到上游")
	}

	ui.Column(c).Gap(2).Children(func() {
		if narrow {
			// The floor: one part per line, the pair read top to bottom.
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				local(NoteSize)
				marker()
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				relayConnector(m.Name)
				ui.Text(c, "→").FontSize(NoteSize).TextColor(t.Meta)
				upstream(NoteSize)
			})
		} else {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				local(RowTitleSize)
				marker()
				relayConnector(m.Name)
				ui.Text(c, "→").FontSize(RowTitleSize).TextColor(t.Meta)
				upstream(RowTitleSize)
			})
		}
		if m.Group != "" || a.ShowTraffic() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				// The group is a label, not a control — the chips above the
				// table are where a group is picked, this only says which
				// one the rule belongs to.
				if m.Group != "" {
					ui.Text(c, m.Group).FontSize(CaptionSize).TextColor(t.Meta).SingleLine().
						Label("分组 "+m.Group).Tooltip("分组："+m.Group).
						Padding(2, 6).Radius(RadiusChip).Background(t.Chip).Border(1, t.Border)
				}
				if a.ShowTraffic() {
					if info.Active > 0 {
						ui.Textf(c, "· %d 活跃", info.Active).FontSize(CaptionSize).FontFeatures("tnum").
							TextColor(t.Success).
							Tooltip("这条规则此刻正开着的连接数")
					}
					ui.Textf(c, "· %d 次", info.Connections).FontSize(CaptionSize).FontFeatures("tnum").
						TextColor(t.Meta).
						Tooltip("这条规则累计转发的连接数")
					tooltip := "这条规则累计转发的流量：↓ 从客户端收到，↑ 发回客户端"
					if !info.LastCloseAt.IsZero() {
						tooltip += "；最近断开 " + info.LastCloseAt.Format("15:04:05")
					}
					ui.Textf(c, "流量 ↓%s ↑%s", formatBytes(info.BytesIn), formatBytes(info.BytesOut)).
						FontSize(CaptionSize).FontFeatures("tnum").TextColor(t.Meta).Tooltip(tooltip)
				}
			})
		}
	})
}

// displayHost is the host part shown under a mapping's name.
func displayHost(m model.Mapping) string {
	if m.ServerNames != "" {
		return m.ServerNames
	}
	return m.UpstreamHost
}

// healthCell shows the last check's outcome: the status as a glyph and a
// word in one quiet pill that never wraps and never grows past a single
// line's height — a wrapped 未检查 would shove the buttons under a
// pointer that is already down. The fill is opaque Surface and the status
// rides on the border, the word and the glyph: a translucent fill washes
// out over a hovered or selected row, and the pill has to read the same
// on the canvas, on hover and on selection.
func (v *View) healthCell(c *ui.Context, t Tokens, m model.Mapping) {
	if !m.HealthCheckEnabled {
		ui.Box(c).Padding(2, 8).Radius(RadiusPill).Background(t.Surface).
			Border(1, t.Border).Children(func() {
			ui.Text(c, "未启用").FontSize(CaptionSize).TextColor(t.Meta).NoWrap()
		})
		return
	}
	// The label carries the mapping's name: several rows can show the same
	// status, and a control has to say which one it acts on. The pill is
	// one text — the dot is a glyph — so the whole thing is clickable.
	label := "检查-" + m.Name
	word, color, tip := "未检查", t.Meta, "点一下检查"
	glyph := icons.Unchecked
	switch m.HealthStatus {
	case model.HealthHealthy:
		word, color, tip, glyph = "健康", t.Success, "点一下重新检查", icons.Check
	case model.HealthUnhealthy:
		word, color, tip, glyph = "异常", t.Danger, "点一下重新检查", icons.Alert
	}
	// A pill with a border keeps the height it had without one: the border
	// takes the place of a padding pixel, so the column and the row that
	// hold the pill do not move. The row inside never wraps, so the pill
	// stays one line tall.
	pill := ui.Box(c).Padding(2, 8).Radius(RadiusPill).Background(t.Surface).
		Border(1, color).Label(label).Tooltip(tip)
	pill.Children(func() {
		v.healthWord(c, t, glyph, word, color)
	})
	if pill.Clicked() {
		mm := m
		v.App.RunBackground(func() error { return v.App.CheckNow(mm) })
	}
}

// healthWord is the pill's own glyph-and-word pair, drawn inside the
// clickable pill's children — one line, the glyph before the word.
func (v *View) healthWord(c *ui.Context, t Tokens, glyph *ui.SVG, word string, color ui.Color) {
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, glyph).Size(11, 11).TextColor(color)
		ui.Text(c, word).FontSize(CaptionSize).Bold().TextColor(color)
	})
}

// rowActions is the row's own pair: 编辑 and 删除, the two things a row
// is edited by, as icon buttons that keep their words as labels and
// tooltips — the column narrows to the pair and gives the room back to
// the forwarding relation. 克隆 lives one right-click away, in the row's
// context menu.
func (v *View) rowActions(c *ui.Context, t Tokens, m model.Mapping, busy bool) {
	a := v.App
	id := m.ID
	ui.Row(c).Gap(4).Children(func() {
		edit := IconButton(c, t, icons.Edit, t.FG2, busy).
			Label("编辑").Tooltip("编辑这条映射").Disabled(busy)
		if edit.Clicked() {
			mm := m
			a.OpenForm(&mm)
		}
		del := IconButton(c, t, icons.Delete, t.Danger, busy).
			Label("删除").Tooltip("删除这条映射，删除前会确认").Disabled(busy)
		if del.Clicked() {
			name := m.Name
			a.Ask(&appt.Confirm{
				Title:       "删除映射",
				Body:        fmt.Sprintf("「%s」将被删除，需要重新创建。", name),
				Label:       "确认删除",
				Destructive: true,
				// The row's id leaves the choice when the store lets the
				// row go: the frame prunes it, never this background action.
				Run: func() error { return a.DeleteMapping(id) },
			})
		}
	})
}
