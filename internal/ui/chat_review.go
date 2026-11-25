package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	appt "github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/ui/icons"
)

// chatReviewW is the review panel's width, as the design sets it: it floats
// over the messages, never over the composer, so a draft never takes the
// input away.
const chatReviewW = 360

// chatDraftEdit is what the user typed into one pending draft's fields in
// the review panel. It lives until the panel closes, so a value the app
// refused can stay on screen while it is being corrected.
type chatDraftEdit struct{ name, port, target string }

// chatReviewSet opens the review panel on a reply's card; turn 0 means the
// conversation's latest card, the one carrying the pending drafts; -1 is
// the drafts left over from a version before conversations existed.
func (v *View) chatReviewSet(turn int64) {
	v.chatReviewTurn = turn
	v.chatReviewOpen = true
	v.chatDraftEdits = nil
	v.chatDraftErrs = nil
}

// chatCardFor is the card the panel reviews: the named turn's, or the latest
// card in the conversation.
func chatCardFor(view appt.ChatView, turn int64) (appt.ChatTurn, bool) {
	if turn != 0 {
		for _, t := range view.Turns {
			if t.ID == turn && t.Card != nil {
				return t, true
			}
		}
		return appt.ChatTurn{}, false
	}
	var last appt.ChatTurn
	found := false
	for _, t := range view.Turns {
		if t.Card != nil {
			last, found = t, true
		}
	}
	return last, found
}

// chatReview is the draft review panel: a floating sheet over the message
// area only, opened on demand by the card's button or the header's 草稿
// button, closed by its own button or Escape. Drafts stay out of the way
// until the user asks for them, and the composer keeps its place whatever
// the panel shows.
func (v *View) chatReview(c *ui.Context, t Tokens, view appt.ChatView) {
	var card *appt.ChatCard
	recovered := false
	if v.chatReviewTurn == -1 {
		if len(view.Recovered) == 0 {
			v.chatReviewOpen = false
			return
		}
		card = &appt.ChatCard{State: appt.ChatDraftHistory, Drafts: view.Recovered}
		recovered = true
	} else {
		turn, ok := chatCardFor(view, v.chatReviewTurn)
		if !ok {
			v.chatReviewOpen = false
			return
		}
		card = turn.Card
	}
	v.chatPruneEdits(card)
	ui.Box(c).Absolute().Top(8).Right(8).Bottom(8).Width(chatReviewW).
		Background(t.Surface).Border(1, t.Border).Radius(RadiusPanel).
		Shadow(0, 12, 40, 0, t.Shadow).Children(func() {
		ui.Column(c).Fill().Radius(RadiusPanel).Clip().Children(func() {
			v.chatReviewHead(c, t, card, recovered)
			ui.Box(c).Grow(1).MinHeight(0).Children(func() {
				ui.Scroll(c).Fill().Children(func() {
					v.chatReviewList(c, t, card)
				})
			})
			v.chatReviewFoot(c, t, card)
		})
	})
}

// chatPruneEdits forgets the typed values of drafts that left the card.
func (v *View) chatPruneEdits(card *appt.ChatCard) {
	keep := make(map[int64]bool, len(card.Drafts))
	for _, d := range card.Drafts {
		keep[d.ID] = true
	}
	for id := range v.chatDraftEdits {
		if !keep[id] {
			delete(v.chatDraftEdits, id)
			delete(v.chatDraftErrs, id)
		}
	}
}

// chatReviewWords is the panel's title and caption for a card state.
func chatReviewWords(state string) (title, caption string) {
	switch state {
	case appt.ChatDraftImported:
		return "已导入的草稿", "已写入当前场景，点「应用配置」后才会生效。"
	case appt.ChatDraftHistory:
		return "历史草稿", "仅供回看，不能再导入；最新待审草稿在后续回复中。"
	case appt.ChatDraftDropped:
		return "已丢弃的草稿", "丢弃的草稿不会写入；需要时可重新生成。"
	default:
		return "待审草稿", "修改、丢弃或导入当前场景；导入不会自动生效。"
	}
}

func (v *View) chatReviewHead(c *ui.Context, t Tokens, card *appt.ChatCard, recovered bool) {
	title, caption := chatReviewWords(card.State)
	if recovered {
		title, caption = "旧版本对话遗留的草稿", "来自升级前的对话，原回复已不在；仅供回看，可丢弃。"
	}
	ui.Row(c).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(8).Padding(12, 8, 10, 12).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Hair).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(HeadSize).Bold().TextColor(t.FG)
			ui.Text(c, caption).FontSize(CaptionSize).TextColor(t.Muted).Wrap()
		})
		if IconButton(c, t, icons.X, t.Muted, false).Label("收起草稿面板").Clicked() {
			v.chatReviewOpen = false
		}
	})
}

// chatReviewList shows the card's state and one section per draft.
func (v *View) chatReviewList(c *ui.Context, t Tokens, card *appt.ChatCard) {
	editable := card.State == appt.ChatDraftPending
	tag, ink, bg := "尚未导入", t.Warning, t.WarningSoft
	switch card.State {
	case appt.ChatDraftImported:
		tag, ink, bg = "导入完成", t.Success, t.SuccessSoft
	case appt.ChatDraftHistory:
		tag, ink, bg = "仅回看", t.FG2, t.Surface2
	case appt.ChatDraftDropped:
		tag, ink, bg = "已丢弃", t.FG2, t.Surface2
	}
	n := len(card.Drafts)
	ui.Column(c).FillWidth().Gap(8).Padding(10, 12).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c).Radius(RadiusChip).Padding(2, 6).Background(bg).Children(func() {
				ui.Text(c, tag).FontSize(CaptionSize).TextColor(ink)
			})
			ui.Text(c, fmt.Sprintf("%d 条草稿", n)).FontSize(CaptionSize).TextColor(t.Muted)
		})
		if n == 0 {
			ui.Text(c, "没有待审草稿。重新生成回复可再次得到草稿。").
				FontSize(NoteSize).TextColor(t.Muted).Wrap()
			return
		}
		for i := range card.Drafts {
			v.chatReviewDraft(c, t, card.Drafts[i], editable)
		}
	})
}

// chatReviewDraft is one draft in the panel: its name and route, the fields
// the user may fix (name, local port, target), the read-only listen address,
// the first thing wrong with it, and the way to drop it. History and
// imported cards show the same fields locked.
func (v *View) chatReviewDraft(c *ui.Context, t Tokens, d appt.AIDraft, editable bool) {
	if v.chatDraftEdits == nil {
		v.chatDraftEdits = map[int64]*chatDraftEdit{}
		v.chatDraftErrs = map[int64]map[string]string{}
	}
	e, ok := v.chatDraftEdits[d.ID]
	if !ok {
		e = &chatDraftEdit{name: d.Mapping.Name, target: upstreamAddress(d.Mapping)}
		if d.Mapping.ListenPort != 0 {
			e.port = strconv.Itoa(d.Mapping.ListenPort)
		}
		v.chatDraftEdits[d.ID] = e
	}
	errs := v.chatDraftErrs[d.ID]
	invalid := func(key string) bool { return errs[key] != "" }
	panelClean := !invalid("Name") && !invalid("ListenPort") && !invalid("Target") && !invalid("")
	problems := v.chatDraftProblems(d)
	// History drafts can be dropped for good — read-only is not "kept
	// forever" — but never edited or imported; an imported set is the
	// record of a write and stays.
	droppable := editable || d.State == appt.ChatDraftHistory
	listen, _ := localListenLabel(d.Mapping)
	changed := func() { v.chatDraftChanged(d) }
	ui.Column(c).FillWidth().Gap(8).Padding(8, 10, 10, 10).
		Background(t.Surface3).Border(1, t.Border).Radius(RadiusChip).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, e.name).FontSize(RowTitleSize).Bold().TextColor(t.FG).Ellipsis("…")
			ui.Spacer(c)
			ui.Text(c, listen+" → "+e.target).FontSize(CaptionSize).TextColor(t.FG2).Ellipsis("…")
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				v.chatReviewField(c, t, "名称", &e.name, editable, invalid("Name"), d.Mapping.Name, changed)
			})
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				v.chatReviewField(c, t, "本地端口", &e.port, editable, invalid("ListenPort"), d.Mapping.Name, changed)
			})
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				v.chatReviewReadonly(c, t, "监听地址", listen)
			})
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				v.chatReviewField(c, t, "目标地址", &e.target, editable, invalid("Target"), d.Mapping.Name, changed)
			})
		})
		// An edit also shows every field it changes against the rule as it
		// was, not only the three the panel lets the user fix.
		if d.Operation == "update" && d.Original != nil {
			ui.Row(c).FillWidth().Padding(6, 8, 0, 8).BorderWidth(1, 0, 0, 0).BorderColor(t.Hair).Children(func() {
				ui.Column(c).FillWidth().Padding(6, 0, 0, 0).Gap(6).Children(func() {
					v.chatDraftDiff(c, t, d)
				})
			})
			if d.Conflict != "" {
				ui.Text(c, d.Conflict).FontSize(CaptionSize).TextColor(t.Danger).Wrap()
			}
		}
		// Everything the rule still lacks is on screen — the panel's own
		// refusals first, then what the full form refuses in the rest of it —
		// so an incomplete draft is never a dead end.
		for i, why := range problems {
			if i == 6 {
				ui.Text(c, fmt.Sprintf("另有 %d 处需要修正", len(problems)-6)).FontSize(CaptionSize).TextColor(t.Danger).Wrap()
				break
			}
			ui.Text(c, why).FontSize(CaptionSize).TextColor(t.Danger).Wrap()
		}
		if droppable {
			// 填入表单 keeps the single-rule path the workbench always
			// had: the draft opens in the ordinary mapping form — with the
			// panel's valid edits applied — and leaves the pending set, so
			// it cannot be imported a second time. It is there whenever the
			// panel's own fields hold, which is exactly when the rest of the
			// rule needs the form to be finished.
			ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Children(func() {
				if editable && panelClean && ui.Button(c, "填入表单").Label("填入表单 "+e.name).Clicked() {
					filled := d.Mapping
					if n, err := strconv.Atoi(strings.TrimSpace(e.port)); err == nil && e.port != "" {
						filled.ListenPort = n
					}
					parts := strings.SplitN(strings.TrimSpace(e.target), ":", 2)
					if len(parts) == 2 {
						filled.UpstreamHost = strings.TrimSpace(parts[0])
						if n, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
							filled.UpstreamPort = n
						}
					}
					filled.Name = strings.TrimSpace(e.name)
					if err := v.App.DropChatDraftByID(d.ID); err != nil {
						v.App.Info("%s", err.Error())
						return
					}
					v.App.OpenDraftForm(appt.AIDraft{Mapping: filled, Operation: d.Operation, TargetID: d.TargetID, Original: d.Original})
					v.App.Info("草稿已填入表单，确认后保存")
				}
				if ui.Button(c, "丢弃").Label("丢弃草稿 " + e.name).Clicked() {
					_ = v.App.DropChatDraftByID(d.ID)
				}
			})
		}
	})
}

// chatReviewField is one editable field of a draft; locked when the card is
// not pending, outlined in danger when the app refused its value.
func (v *View) chatReviewField(c *ui.Context, t Tokens, label string, value *string, editable, invalid bool, draft string, changed func()) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(func() {
		ui.Text(c, label).FontSize(CaptionSize).TextColor(t.Muted)
		if !editable {
			v.chatReviewValue(c, t, *value)
			return
		}
		// The label names the draft too, so each field is told apart by
		// name, the way the rest of the app's fields are.
		in := ui.TextInput(c, value).Height(ControlHeight).Label("草稿" + label + " " + draft)
		if invalid {
			in.BorderColor(t.Danger)
		}
		in.OnChange(changed)
	})
}

// chatReviewReadonly is a field the user cannot change, shown as a value.
func (v *View) chatReviewReadonly(c *ui.Context, t Tokens, label, value string) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(func() {
		ui.Text(c, label).FontSize(CaptionSize).TextColor(t.Muted)
		v.chatReviewValue(c, t, value)
	})
}

func (v *View) chatReviewValue(c *ui.Context, t Tokens, value string) {
	ui.Box(c).FillWidth().Height(26).Radius(RadiusButton).Border(1, t.Border).
		Background(t.Surface).Padding(0, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, value).FontSize(NoteSize).TextColor(t.FG2).Ellipsis("…")
	})
}

// chatDraftChanged hands a typed field to the app's validation right away,
// so the panel, the card and the import button all follow the same verdict.
// A value the app refuses stays in the field with its reason under it.
func (v *View) chatDraftChanged(d appt.AIDraft) {
	e := v.chatDraftEdits[d.ID]
	if e == nil {
		return
	}
	port := 0
	if s := strings.TrimSpace(e.port); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 65535 {
			v.chatDraftErrs[d.ID] = map[string]string{"ListenPort": "端口应为 1-65535"}
			return
		}
		port = n
	}
	errs, err := v.App.UpdateChatDraft(d.ID, e.name, port, e.target)
	switch {
	case err != nil:
		v.chatDraftErrs[d.ID] = map[string]string{"": err.Error()}
	case len(errs) == 0:
		delete(v.chatDraftErrs, d.ID)
	default:
		v.chatDraftErrs[d.ID] = errs
	}
}

// chatDraftProblems is everything the review shows as still wrong with a
// draft: what the app refused for the panel's own fields, in the panel's
// order, then what the full mapping form refuses in the rest of the rule
// (TLS paths, domains, upstream, …), in a stable order.
func (v *View) chatDraftProblems(d appt.AIDraft) []string {
	errs := v.chatDraftErrs[d.ID]
	panel := map[string]bool{"Name": true, "ListenPort": true, "Target": true, "": true}
	var out []string
	for _, key := range []string{"Name", "ListenPort", "Target", ""} {
		if errs[key] != "" {
			out = append(out, errs[key])
		}
	}
	rest := map[string]string{}
	for k, why := range d.Problems {
		if !panel[k] {
			rest[k] = why
		}
	}
	for k, why := range errs {
		if !panel[k] {
			rest[k] = why
		}
	}
	keys := make([]string, 0, len(rest))
	for k := range rest {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, rest[k])
	}
	return out
}

// chatReviewFoot carries the drop-all and import actions of a pending set;
// an imported set shows that it is done, a history set has nothing to act on.
func (v *View) chatReviewFoot(c *ui.Context, t Tokens, card *appt.ChatCard) {
	if card.State != appt.ChatDraftPending && card.State != appt.ChatDraftImported {
		return
	}
	n := len(card.Drafts)
	// A draft counts as needing work for anything it still lacks, not only
	// for a field the panel refused — the import would refuse it all the same.
	bad := 0
	for _, d := range card.Drafts {
		if len(v.chatDraftProblems(d)) > 0 {
			bad++
		}
	}
	ui.Row(c).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(8).Padding(10, 12).
		BorderWidth(1, 0, 0, 0).BorderColor(t.Hair).Children(func() {
		if card.State == appt.ChatDraftPending && n > 0 {
			if ui.Button(c, "丢弃全部").Label("丢弃全部").Clicked() {
				v.App.Ask(&appt.Confirm{
					Title: "丢弃全部草稿",
					Body:  fmt.Sprintf("丢弃当前对话的 %d 条待审草稿？历史回复里的草稿不受影响，需要时可重新生成。", n),
					Label: "丢弃",
					Run:   v.App.DropAllChatDrafts,
				})
			}
		}
		ui.Spacer(c)
		switch {
		case card.State == appt.ChatDraftImported:
			ui.Button(c, "已导入").Disabled(true)
		case n == 0:
			ui.Button(c, "没有可导入的草稿").Disabled(true)
		case hasDraftConflicts(card.Drafts):
			// The app refuses the whole batch for a stale edit; the button
			// says so before the confirmation opens.
			ui.Button(c, "原规则已变化，请重新生成").Disabled(true)
		case bad > 0:
			ui.Button(c, fmt.Sprintf("请先修正 %d 处", bad)).Disabled(true)
		default:
			if ui.PrimaryButton(c, fmt.Sprintf("导入 %d 条", n)).Clicked() {
				v.App.Ask(&appt.Confirm{
					Title: "导入映射",
					Body:  fmt.Sprintf("把 %d 条草稿写入当前场景，端口冲突会整批拒绝。导入后点「应用配置」才会生效。", n),
					Label: "导入",
					Run:   v.App.ImportChatDrafts,
				})
			}
		}
	})
}
