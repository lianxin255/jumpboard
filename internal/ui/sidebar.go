package ui

import (
	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/ui/icons"
	"strconv"
)

// sidebar is the rail: the Relay brand, the pages in their two groups —
// 工作区 and 工具 — and, at the foot, 设置 above the engine. It draws no
// background when the window has a material, so the frost shows through;
// otherwise it paints the sidebar color. The pages keep the names the
// tests click: 映射, 日志, 历史, 终端, AI 对话, 设置.
func (v *View) sidebar(c *ui.Context, t Tokens) {
	a := v.App
	mappings, _, _, _, engine, _, busy, _ := a.Snapshot()
	page := int(a.Page())
	bar := c.TitleBar()

	side := ui.Column(c).Width(SidebarW).Shrink(0)
	if c.Vibrancy() {
		side.Background(ui.Transparent)
	} else {
		side.Background(t.Sidebar)
	}
	side.BorderWidth(0, 1, 0, 0).BorderColor(t.Hair).Children(func() {
		// Room for the traffic lights, then the brand. Dragging the brand
		// moves the window; the nav items below do not.
		//
		// The spacer covers their height, and the brand's own left padding
		// adds their width: with the bar 28 tall and the lights 72 wide, a
		// brand at the rail's usual 16 would sit under them. On Windows the
		// controls are on the right, so Left is zero there and the brand
		// keeps its place.
		top := bar.Height
		if top < 16 {
			top = 16
		}
		ui.Box(c).Height(top).Shrink(0).FillWidth().DragWindow()

		brandLeft := float32(16) + bar.Left
		ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(4, 16, 14, brandLeft).DragWindow().Children(func() {
			// The brand mark is the Relay itself — the two endpoints and
			// the arrow between them — in the accent, on the accent's own
			// quiet wash: the product's one symbol, in the one place it
			// lives, restrained the way the plan keeps it.
			ui.Box(c).Size(28, 28).Radius(RadiusChip).
				Background(t.AccentSoft).Border(1, t.AccentLine).Children(func() {
				ui.Column(c).Fill().Center().Children(func() {
					ui.Icon(c, icons.Relay).Size(16, 16).TextColor(t.Accent)
				})
			})
			ui.Column(c).Gap(0).Children(func() {
				ui.Text(c, "JumpBoard").FontSize(BodySize).Bold().TextColor(t.FG)
				ui.Text(c, "内网端口转发").FontSize(CaptionSize).TextColor(t.Muted)
			})
		})

		// The nav is two groups of the same row: the pages the rules live
		// by, then the tools beside them. The current page is the one
		// state the rail names — the accent's quiet wash with the accent's
		// own ink, the plan's tint selection — while the rest stay
		// transparent and let the material through.
		type navItem struct {
			label string
			icon  *ui.SVG
			count string
		}
		groups := []struct {
			name  string
			items []navItem
		}{
			{"工作区", []navItem{
				{"映射", icons.Relay, strconv.Itoa(len(mappings))},
				{"日志", icons.Logs, ""},
				{"历史", icons.History, ""},
			}},
			{"工具", []navItem{
				{"终端", icons.Terminal, ""},
				{"AI 对话", icons.Chat, ""},
			}},
		}
		labels := []string{"映射", "日志", "历史", "终端", "AI 对话", "设置"}
		tabs := ui.TabsBase(c, &page, len(labels))
		idx := 0
		navRow := func(item navItem) {
			on := idx == page
			tab := tabs.Tab(idx).FillWidth().Height(32).Radius(RadiusButton).
				Padding(0, 9).AlignItems(ui.Center).Gap(9)
			if on {
				tab.Background(t.AccentSoft).Border(1, t.AccentLine)
			}
			tab.Children(func() {
				// The icon inherits the row's ink: the accent's own on the
				// current page, the secondary text elsewhere.
				ic := ui.Icon(c, item.icon).Size(15, 15)
				text := ui.Text(c, item.label).FontSize(BodySize)
				if on {
					ic.TextColor(t.Accent)
					text.FontWeight(500).TextColor(t.Accent)
				} else {
					text.TextColor(t.FG2)
				}
				if item.count != "" {
					ui.Spacer(c)
					cnt := ui.Text(c, item.count).FontSize(CaptionSize).FontFeatures("tnum")
					if on {
						cnt.TextColor(t.Accent)
					} else {
						cnt.TextColor(t.Meta)
					}
				}
			})
			idx++
		}
		ui.Column(c).Gap(2).Padding(0, 12).Children(func() {
			for _, g := range groups {
				ui.Text(c, g.name).FontSize(CaptionSize).TextColor(t.Meta).
					Padding(6, 10, 2, 10)
				for _, item := range g.items {
					navRow(item)
				}
			}
		})

		ui.Spacer(c)

		// 设置 and the engine sit at the rail's foot: the least-visited
		// page and the always-present state, below the work.
		ui.Column(c).Gap(2).Padding(0, 12).Children(func() {
			navRow(navItem{"设置", icons.Settings, ""})
		})
		if tabs.List.Changed() {
			a.SetPage(appt.Page(page))
		}

		v.engineFooter(c, t, engine, busy)
	})
}

// engineFooter is the rail's foot: the forwarding service's one master
// control. The row names the service — its title, its state as a word,
// the engine it runs on — and the switch beside it is the whole control:
// on while the engine runs, off while it is stopped, derived from the
// engine's real state every frame, so the switch never remembers a state
// the service left a frame ago. Turning it off stays the destructive act
// it always was — the confirmation asks first, with the words the tests
// click — while a busy window holds the switch; turning it on applies
// the rules, which is what a start is.
func (v *View) engineFooter(c *ui.Context, t Tokens, engine string, busy bool) {
	a := v.App
	running := engine == "running"
	ui.Column(c).Gap(8).Padding(10, 14, 14, 14).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 10).Radius(RadiusChip).
			Background(t.Chip).Border(1, t.Border).Children(func() {
			dot := t.Muted
			if running {
				dot = t.Success
			}
			ui.Box(c).Size(7, 7).Radius(4).Background(dot)
			ui.Column(c).Gap(0).Grow(1).Children(func() {
				ui.Text(c, "转发服务").FontSize(NoteSize).Bold().TextColor(t.FG)
				state := engineLabel(engine)
				if busy && a.BusyAction() == "service" {
					state = "正在切换…"
				}
				ui.Text(c, state).FontSize(CaptionSize).TextColor(dot)
				ui.Text(c, a.Eng.Mode()).FontSize(CaptionSize).TextColor(t.Meta)
			})
			// The label names the switch alone — the title above already
			// says 转发服务, and two elements with one name would make the
			// click ambiguous, the whitelist master switch's rule.
			on := running
			sw := CompactSwitch(c, &on).Label("转发服务开关").
				Tooltip("开启按当前配置转发；关闭前会确认，关闭后所有转发立即失效").
				Disabled(busy)
			if sw.Changed() {
				if running {
					a.Ask(&appt.Confirm{
						Title: "停止引擎",
						Body:  "停止后所有转发规则立即失效，外部无法访问。",
						Label: "停止", Destructive: true,
						Run: a.StopEngine,
					})
				} else {
					a.RunAction("service", a.StartEngine)
				}
			}
		})
	})
}
