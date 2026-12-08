package ui

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
)

// formatBytes renders a byte count for the table's counters: the usual
// binary units with one decimal.
func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	unit := "KB"
	for _, next := range []string{"KB", "MB", "GB", "TB"} {
		v /= 1024
		unit = next
		if v < 1024 {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", v, unit)
}

// detailPopover is the mapping's summary panel: what it forwards, how it
// is doing, and the edit action. Small by design — the form is where
// editing happens; this is the look-before-you-click view.
func (v *View) detailPopover(c *ui.Context, t Tokens, m model.Mapping) {
	a := v.App
	ui.Column(c).Width(260).Padding(14).Gap(8).
		Background(t.Surface).Border(1, t.Border).Radius(RadiusChip).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			v.protoCell(c, t, m)
			if m.Enabled {
				ui.Text(c, "已启用").FontSize(CaptionSize).TextColor(t.Meta)
			} else {
				ui.Text(c, "已停用").FontSize(CaptionSize).TextColor(t.Meta)
			}
			ui.Spacer(c)
			if ui.Text(c, "×").FontSize(NoteSize).TextColor(t.Meta).Label("关闭详情").Clicked() {
				v.detailID = ""
			}
		})
		ui.Text(c, m.Name).FontSize(BodySize).Bold().TextColor(t.FG)
		ui.Text(c, forwardLine(m)).Font(FontMono).FontSize(NoteSize).TextColor(t.FG2).
			Tooltip("本地地址 → 上游目标")
		if m.ServerNames != "" {
			ui.Textf(c, "域名 %s", m.ServerNames).FontSize(CaptionSize).TextColor(t.Meta)
		}
		if m.HealthCheckEnabled {
			word, color := "未检查", t.Meta
			switch m.HealthStatus {
			case model.HealthHealthy:
				word, color = "健康检查：正常", t.Success
			case model.HealthUnhealthy:
				word, color = "健康检查：异常", t.Danger
			}
			ui.Text(c, word).FontSize(CaptionSize).TextColor(color)
		} else {
			ui.Text(c, "健康检查未启用").FontSize(CaptionSize).TextColor(t.Meta)
		}
		// The traffic section is the same display the table carries, so the
		// setting quiets both. What it adds over the row is the recent
		// history: when a connection last ended, and the last refusal of
		// the upstream when there was one.
		if a.ShowTraffic() {
			v.throughputBlock(c, t, m.ID)
			info := a.RuleInfo(m.ID)
			if !info.LastCloseAt.IsZero() {
				ui.Textf(c, "最近断开 %s", info.LastCloseAt.Format("15:04:05")).
					FontSize(CaptionSize).TextColor(t.Meta)
			}
			if info.LastErr != "" {
				ui.Textf(c, "最近错误 %s", info.LastErr).FontSize(CaptionSize).TextColor(t.Danger).
					Tooltip(info.LastErrAt.Format("15:04:05")).Wrap()
			}
		}
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, "编辑").Clicked() {
				v.detailID = ""
				mm := m
				a.OpenForm(&mm)
			}
			if ui.Button(c, "关闭").Clicked() {
				v.detailID = ""
			}
		})
	})
}

// throughputBlock is the popover's throughput section: the current rate
// beside its title, and the last minute of it as a line whose right edge is
// now. Until two samples are in there is no line to draw, only the note
// that one is on the way.
func (v *View) throughputBlock(c *ui.Context, t Tokens, mappingID string) {
	rates := v.App.Throughput(mappingID)
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "吞吐").FontSize(CaptionSize).TextColor(t.Muted)
			ui.Spacer(c)
			ui.Textf(c, "当前速率 %s", formatRate(v.App.CurrentRate(mappingID))).
				FontSize(CaptionSize).TextColor(t.Meta)
		})
		if len(rates) < 2 {
			ui.Text(c, "收集中…").FontSize(CaptionSize).TextColor(t.Meta)
			return
		}
		v.throughputCurve(c, t, rates)
	})
}

// throughputCurve draws the last minute of rates as one line. The newest
// sample sits on the right edge, so the line grows leftward until the minute
// fills; one minute needs no x labels.
func (v *View) throughputCurve(c *ui.Context, t Tokens, rates []float64) {
	top := 0.0
	for _, r := range rates {
		top = max(top, r)
	}
	// Headroom over the peak keeps the newest point off the frame's top.
	y := chart.NewLinear(0, max(top*1.1, 1))
	y.Format = func(v float64) string { return formatBytes(int64(v)) }
	n := len(rates)
	xs, ys := make([]float32, n), make([]float32, n)
	for i, r := range rates {
		xs[i] = float32(i+appt.RateWindow-n) / float32(appt.RateWindow-1)
		ys[i] = y.At(r)
	}
	axes := chart.Axes{Left: y.Ticks(2)}
	axes.Label = func(_ chart.Side, tick chart.Tick) {
		ui.Text(c, tick.Label).FontSize(CaptionSize).TextColor(t.Meta).NoWrap()
	}
	chart.Plot(c, axes, func(area ui.Element) {
		area.Label("近一分钟吞吐")
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			p.StrokePath(chart.Line(r, xs, ys, chart.CurveLinear), 2, t.Accent)
		})
	}).Height(64).Gap(6)
}

// formatRate renders a throughput for the popover: the byte formatter with
// the per-second unit.
func formatRate(bps float64) string {
	return formatBytes(int64(bps)) + "/s"
}

// forwardLine：详情弹层里一行写出的转发关系，监听地址的说法与表格的转发格一致，host 用回环地址。
func forwardLine(m model.Mapping) string {
	listen, defaultPort := listenLabel("127.0.0.1", m)
	if defaultPort {
		listen += "（默认）"
	}
	return fmt.Sprintf("%s → %s:%d", listen, m.UpstreamHost, m.UpstreamPort)
}
