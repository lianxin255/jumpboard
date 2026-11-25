package ui

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/ui/icons"
)

// chatCard is the draft card inside the reply that produced the drafts.
// It is bound to that reply — a card's drafts are the ones that reply
// yielded, and nothing else — and says its state in its title and tag:
// 待审 for the one set that can be reviewed and imported, 已导入 for one
// that was, 仅回看 for an earlier set that a newer reply superseded.
// Only the pending set opens the review panel; history is read-only.
func (v *View) chatCard(c *ui.Context, t Tokens, view appt.ChatView, turn appt.ChatTurn) {
	card := turn.Card
	n := len(card.Drafts)
	title, tag, tagInk, tagFill := fmt.Sprintf("%d 条草稿 · 尚未导入", n), "待审", t.Warning, t.WarningSoft
	caption := "审阅、修改或丢弃后导入当前场景；导入不会自动生效"
	button := "审阅草稿"
	switch card.State {
	case appt.ChatDraftImported:
		title, tag, tagInk, tagFill = fmt.Sprintf("%d 条草稿 · 已导入", n), "已导入", t.Success, t.SuccessSoft
		caption = "已写入当前场景，点「应用配置」后才会生效"
		button = "查看草稿"
	case appt.ChatDraftHistory:
		title, tag, tagInk, tagFill = fmt.Sprintf("%d 条草稿 · 历史记录", n), "仅回看", t.Muted, t.Surface2
		caption = "历史草稿仅供回看；最新待审草稿在后续回复中"
		button = ""
	case appt.ChatDraftDropped:
		title, tag, button = "草稿已全部丢弃", "", ""
		caption = "丢弃的草稿不会写入；需要时可重新生成"
	}
	ui.Row(c).FillWidth().Padding(10, 0, 0, 0).Children(func() {
		ui.Column(c).FillWidth().Border(1, t.Border).Radius(RadiusChip).Background(t.Surface3).Children(func() {
			v.chatCardBody(c, t, title, tag, tagInk, tagFill, card.Drafts, caption, button, func() { v.chatReviewSet(turn.ID) })
		})
	})
}

// chatRecoveredCard is the card for drafts saved by a version whose
// 「清空」removed the turns but kept the drafts: they come back apart from
// any reply, read-only, droppable, never pending and never importable.
func (v *View) chatRecoveredCard(c *ui.Context, t Tokens, view appt.ChatView) {
	n := len(view.Recovered)
	ui.Row(c).FillWidth().Padding(10, 0, 0, 0).Children(func() {
		ui.Column(c).FillWidth().Border(1, t.Border).Radius(RadiusChip).Background(t.Surface3).Children(func() {
			v.chatCardBody(c, t, fmt.Sprintf("旧版本对话遗留的 %d 条草稿", n), "仅回看", t.Muted, t.Surface2, view.Recovered,
				"来自升级前的对话，原回复已不在；可丢弃，不会导入", "查看草稿", func() { v.chatReviewSet(-1) })
		})
	})
}

// chatCardBody is a card's look: the titled head with its tag, one row per
// draft (its route, and the old one when it is an edit), and the foot with
// what the card means and the way into the review, if there is one.
func (v *View) chatCardBody(c *ui.Context, t Tokens, title, tag string, tagInk, tagFill ui.Color, drafts []appt.AIDraft, caption, button string, open func()) {
	// The title takes the row and the tag sits right after it on the same
	// baseline, so the eye reads "what · state" as one line; the tag is not
	// pushed to the card's far corner.
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 10).Children(func() {
		ui.Icon(c, icons.FileText).Size(14, 14).TextColor(t.Accent)
		ui.Text(c, title).FontSize(BodySize).Bold().TextColor(t.FG)
		if tag != "" {
			ui.Text(c, tag).FontSize(CaptionSize).TextColor(tagInk).
				Padding(1, 6).Radius(RadiusChip).Background(tagFill)
		}
	})
	for _, d := range drafts {
		listen, defaultPort := localListenLabel(d.Mapping)
		if defaultPort {
			// Same marker as the saved rule's row: the protocol's
			// default port, not an undetermined one.
			listen += "（默认）"
		}
		// An edit says so and keeps the old listen address beside
		// the new one, so a port change is visible on the card.
		edit, was := d.Operation == "update", ""
		if edit && d.Original != nil {
			if old, oldDefault := localListenLabel(*d.Original); old != listen {
				was = old
				if oldDefault {
					was += "（默认）"
				}
			}
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(5, 10).Children(func() {
			if edit {
				ui.Text(c, "修改").FontSize(CaptionSize).TextColor(t.Accent).Padding(1, 5).Radius(RadiusChip).Background(t.AccentSoft)
			}
			ui.Text(c, d.Mapping.Name).FontSize(CaptionSize).Bold().TextColor(t.FG2).MinWidth(44).Ellipsis("…")
			if was != "" {
				ui.Text(c, "原 "+was).Font(FontMono).FontSize(CaptionSize).TextColor(t.Muted)
			}
			ui.Text(c, listen).Font(FontMono).FontSize(CaptionSize).TextColor(t.FG2)
			ui.Icon(c, icons.Connector).Size(20, 12).TextColor(t.Meta)
			ui.Text(c, "→").FontSize(CaptionSize).TextColor(t.Meta)
			ui.Text(c, upstreamAddress(d.Mapping)).Font(FontMono).FontSize(CaptionSize).TextColor(t.FG2)
		})
		if d.Conflict != "" {
			ui.Row(c).FillWidth().Padding(0, 10, 5, 10).Children(func() {
				ui.Text(c, fmt.Sprintf("「%s」%s", d.Mapping.Name, d.Conflict)).FontSize(CaptionSize).TextColor(t.Danger).Wrap()
			})
		}
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(6, 8, 8, 10).
		BorderWidth(0, 1, 0, 0).BorderColor(t.Hair).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, caption).FontSize(CaptionSize).TextColor(t.Muted).Wrap()
		})
		if button != "" {
			if ui.Button(c, button).Label(button).Clicked() {
				open()
			}
		}
	})
}
