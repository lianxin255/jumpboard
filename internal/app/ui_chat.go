package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/app/icons"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

// The AI chat page is the approved "左边·对话优先" design: the scene's
// conversations on the left (新对话 at the top of the list), the
// conversation itself as the page's one subject, read in a column of the
// design's width, and the composer always in reach at the bottom. Drafts
// are a card inside the reply that produced them and open into a panel on
// request (chat_drafts.go), never a second column that squeezes the talk.
//
// The design's own breakpoints are in viewport pixels; the page counts
// its own width (the window less the app rail). Below chatNarrowW the
// conversation list becomes an overlay behind a header toggle, as the
// design's 720 rule does, so the talk keeps the whole width.
const (
	chatSidebarW    = 232.0
	chatNarrowW     = 760.0
	chatReadingW    = 760.0
	chatBubbleMaxW  = 520.0
	chatHeadH       = 48.0
	chatComposerMax = 160.0 // the composer's grown height before it scrolls
)

// chatTurnView is one row of the list: a stored turn, or the reply being
// streamed (which the app keeps as a partial until it lands).
type chatTurnView struct {
	ChatTurn
	streaming bool
	recovered bool
}

// aiChatPage draws the chat-first layout.
func (v *View) aiChatPage(c *ui.Context, t Tokens) {
	a := v.App
	if !a.AIReady() {
		v.chatNotReady(c, t)
		return
	}
	view := a.AIChatView()
	v.chatMarkConflicts(&view)
	w, h := c.Size()
	narrow := w-SidebarW < chatNarrowW
	// The page's height is set from the window, not left to grow: the
	// content column around a page only receives its height by stretch,
	// and a page root that asks to fill measures to its content there
	// (mygo v0.10.0, isolated in a bare tester) — so the message area
	// would never give room up, and the composer fell out of the window
	// once a reply was longer than the space left.
	pageH := h - headerHeight
	// Escape closes what this page opened, innermost first: the
	// conversation overlay, then the review panel, then the context note.
	// A window-level handler: the overlays are plain absolute elements,
	// so nothing around the focus takes the key for them.
	if v.chatSidebarOpen || v.chatReviewOpen || v.chatCtxOpen {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			switch {
			case v.chatSidebarOpen:
				v.chatSidebarOpen = false
			case v.chatReviewOpen:
				v.chatReviewOpen = false
			default:
				v.chatCtxOpen = false
			}
		})
	}
	ui.Row(c).FillWidth().Height(pageH).AlignItems(ui.Stretch).Children(func() {
		if narrow {
			if v.chatSidebarOpen {
				v.chatSidebarOverlay(c, t, view)
			}
		} else {
			ui.Box(c).Width(chatSidebarW).Shrink(0).Children(func() {
				v.chatSidebarBody(c, t, view, false)
			})
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			v.chatHead(c, t, view, narrow)
			if v.chatCtxOpen {
				v.chatCtxPanel(c, t, view)
			}
			v.chatMsgs(c, t, view)
			v.chatComposer(c, t, view)
		})
	})
	// The elapsed line under the composer counts the seconds of a reply
	// in flight; the stream redraws on its fragments, this keeps the
	// count honest between them.
	if view.Busy {
		c.After(time.Second)
	}
}

// chatNotReady is the page a user without AI configured lands on: what
// is missing, and the one button that goes where it is fixed. The card
// the settings open on is the AI one, so the landing needs no scroll.
func (v *View) chatNotReady(c *ui.Context, t Tokens) {
	ui.Column(c).Grow(1).Center().Gap(14).Children(func() {
		emptyCard(c, t, 460).Children(func() {
			ui.Column(c).Gap(12).AlignItems(ui.Center).Children(func() {
				emptyGlyph(c, t, "✨")
				ui.Text(c, "还没有配置 AI 服务").FontSize(HeadSize).Bold().TextColor(t.FG)
				ui.Text(c, "填好接口地址和模型后，这里可以和模型对话生成映射配置。").
					FontSize(BodySize).TextColor(t.Muted)
				if ui.PrimaryButton(c, "去设置").Clicked() {
					v.App.SetPage(PageSettings)
				}
			})
		})
	})
}

// chatReset clears what belongs to the conversation on screen: the
// composer's buffer and the edit in progress. Called whenever the
// conversation changes, so a draft typed for one never lands in another.
func (v *View) chatReset() {
	v.chatInput = ""
	v.chatEditing = 0
}

// chatSidebarOverlay is the conversation list on a narrow page: the same
// body over the talk behind a scrim, closed by the scrim, its own button,
// or choosing a conversation. It floats above the main column only.
func (v *View) chatSidebarOverlay(c *ui.Context, t Tokens, view ChatView) {
	if ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
		Background(ui.RGBA(0, 0, 0, 0.32)).Clicked() {
		v.chatSidebarOpen = false
	}
	ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(chatSidebarW).
		Background(t.Surface).Shadow(8, 0, 24, 0, t.Shadow).
		Children(func() {
			v.chatSidebarBody(c, t, view, true)
		})
}

// chatSidebarBody is the conversation list: the title, 新对话, the scene
// chip, the scene's conversations newest first, and the note that says
// where the history lives. Conversations belong to the scene; switching
// scenes is the rail's own control, and this list follows.
func (v *View) chatSidebarBody(c *ui.Context, t Tokens, view ChatView, narrow bool) {
	a := v.App
	a.mu.Lock()
	scene, ruleCount := workspaceName(a.workspaces, a.activeWS), len(a.mappings)
	a.mu.Unlock()
	ui.Column(c).Fill().Padding(12, 10).Gap(10).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, 6).Children(func() {
			ui.Text(c, "AI 助手").FontSize(HeadSize).Bold().TextColor(t.FG)
			ui.Spacer(c)
			if narrow && IconButton(c, t, icons.X, t.Muted, false).Label("收起对话列表").Clicked() {
				v.chatSidebarOpen = false
			}
		})
		// 新对话 is the list's own row, not a bar above it: the rail's nav
		// rows are the shape — glyph and word on one line, the hover fill
		// the conversations below take — so the action reads as the first
		// row of the list rather than as a floating label over it.
		newRow := ui.ButtonBase(c).FillWidth().Radius(RadiusButton).Padding(6, 9).
			Label("新建对话").Border(1, ui.Transparent)
		if newRow.Hovered() {
			newRow.Background(t.Surface2)
		}
		newRow.Children(func() {
			ui.Row(c).FillWidth().Justify(ui.Start).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Plus).Size(13, 13).TextColor(t.Meta)
				ui.Text(c, "新对话").FontSize(NoteSize).TextColor(t.FG2).Ellipsis("…")
			})
		})
		if newRow.Clicked() {
			v.chatReset()
			a.NewChatSession()
			v.chatSidebarOpen = false
			v.chatFocus = true
		}
		// The scene is a caption, not a second box: the rail already owns
		// switching scenes, so this only names where the conversations live.
		// The count of rules is the one number worth a line.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Padding(2, 10).Children(func() {
			ui.Icon(c, icons.Folder).Size(13, 13).TextColor(t.Meta)
			ui.Column(c).Gap(0).MinWidth(0).Children(func() {
				ui.Textf(c, "场景「%s」· %d 条规则", scene, ruleCount).
					FontSize(CaptionSize).TextColor(t.Muted).Ellipsis("…")
			})
		})
		ui.Text(c, "最近").FontSize(CaptionSize).TextColor(t.Meta).Padding(8, 10, 2, 10)
		if len(view.Sessions) == 0 {
			ui.Text(c, "还没有对话，从右侧开始提问。").FontSize(NoteSize).TextColor(t.Muted).Wrap().Padding(0, 10)
		}
		for _, s := range view.Sessions {
			v.chatSessionRow(c, t, s, s.ID == view.Current)
		}
		ui.Spacer(c)
		ui.Text(c, "历史按场景隔离，仅保存在本机").FontSize(CaptionSize).TextColor(t.Meta).Wrap()
	})
}

// chatSessionRow is one conversation in the list, drawn like the sidebar's
// own nav rows: the title at body size, the current one in the accent's
// quiet wash, and when it was last spoken in underneath.
func (v *View) chatSessionRow(c *ui.Context, t Tokens, s ChatSession, on bool) {
	a := v.App
	title := s.Title
	if title == "" {
		title = "新对话"
	}
	row := ui.ButtonBase(c).FillWidth().Radius(RadiusButton).Padding(6, 9).
		Label("对话："+title).Border(1, ui.Transparent)
	switch {
	case on:
		row.Background(t.AccentSoft).BorderColor(t.AccentLine)
	case row.Hovered():
		row.Background(t.Surface2)
	}
	row.Children(func() {
		ui.Column(c).Gap(2).MinWidth(0).Children(func() {
			text := ui.Text(c, title).FontSize(BodySize).Ellipsis("…").SingleLine()
			if on {
				text.FontWeight(500).TextColor(t.Accent)
			} else {
				text.TextColor(t.FG2)
			}
			ui.Text(c, chatAgo(s.UpdatedAt)).FontSize(CaptionSize).TextColor(t.Meta)
		})
	})
	if row.Clicked() {
		a.SelectChatSession(s.ID)
		v.chatReset()
		v.chatSidebarOpen = false
		v.chatFocus = true
	}
}

// chatAgo is the list's caption for a conversation: 刚刚, minutes ago,
// or the clock time for one from today.
func chatAgo(at int64) string {
	if at == 0 {
		return ""
	}
	then := time.UnixMilli(at)
	d := time.Since(then)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case then.Year() == time.Now().Year() && then.YearDay() == time.Now().YearDay():
		return then.Format("15:04")
	default:
		return then.Format("1月2日")
	}
}

// chatHead is the conversation's title bar: on a narrow page the toggle
// that opens the list, the title, and the toggle that says what the
// request carries.
func (v *View) chatHead(c *ui.Context, t Tokens, view ChatView, narrow bool) {
	title := "新对话"
	for _, s := range view.Sessions {
		if s.ID == view.Current && s.Title != "" {
			title = s.Title
		}
	}
	ui.Row(c).FillWidth().Height(chatHeadH).Shrink(0).AlignItems(ui.Center).Gap(8).
		Padding(6, 12, 6, 16).BorderWidth(0, 0, 1, 0).BorderColor(t.Hair).Children(func() {
		if narrow && IconButton(c, t, icons.PanelLeft, t.FG2, false).Label("展开对话列表").Clicked() {
			v.chatSidebarOpen = true
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(BodySize).Bold().TextColor(t.FG).Ellipsis("…")
		})
		// The 草稿 button counts what waits and opens the review panel. The
		// header chips wear the filter chips' own pair: quiet when off, the
		// accent's ink on its tint when on.
		drafts := fmt.Sprintf("草稿 %d", len(view.Drafts))
		if len(view.Drafts) == 0 {
			drafts = "草稿"
		}
		reviewOn := v.chatReviewOpen && v.chatReviewTurn == 0
		review := chipStyle(ui.ButtonBase(c).Radius(RadiusChip).Padding(5, 8).Label("查看待审草稿"), t, reviewOn)
		review.Children(func() {
			ink := ui.Text(c, drafts).FontSize(CaptionSize)
			if reviewOn {
				ink.Bold().TextColor(t.Accent)
			} else {
				ink.TextColor(t.FG2)
			}
		})
		if review.Clicked() {
			v.chatReviewSet(0)
		}
		// The context entry is short — what the request carries is the panel's
		// to say — so the title keeps the row. The full sentence lives in the
		// tooltip until the panel is open.
		toggle := chipStyle(ui.ButtonBase(c).Radius(RadiusChip).Padding(5, 8).Label("查看发送给模型的内容"), t, v.chatCtxOpen).
			Tooltip("本次使用：最近对话 + 当前场景映射摘要")
		toggle.Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "上下文").FontSize(CaptionSize)
				ui.Icon(c, icons.ChevronDown).Size(12, 12).TextColor(t.Meta)
			})
		})
		if toggle.Clicked() {
			v.chatCtxOpen = !v.chatCtxOpen
		}
		// Clearing stays available for the conversation on screen: the
		// design has no button for it, but the behavior existed before
		// and a conversation is only cleared after this confirmation. It is
		// the row's least-visited action, so it sits as a caption-sized
		// quiet link, not a third chip.
		if len(view.Turns) > 0 || len(view.Drafts) > 0 {
			clear := chatAct(c, t, "清空", "清空对话", "只清当前对话和它的待审草稿，已保存映射不受影响").
				TextColor(t.Muted).Padding(4, 4)
			if view.Busy {
				clear = ui.Text(c, "清空").FontSize(CaptionSize).TextColor(t.Meta).Label("清空对话").
					Padding(4, 4)
			}
			if clear.Clicked() {
				v.App.Ask(&Confirm{
					Title: "清空当前对话",
					Body:  fmt.Sprintf("仅清除「%s」的对话和待审草稿，已保存的映射、其他对话和配置历史不受影响。", title),
					Label: "清空对话",
					Run:   v.App.ClearChat,
				})
			}
		}
	})
}

// chatCtxPanel says exactly what a request carries — the current
// conversation's recent turns, the scene's redacted mapping summary and
// the system prompt — and what it does not: other conversations, the
// fields the summary leaves out, and anything written before an import.
func (v *View) chatCtxPanel(c *ui.Context, t Tokens, view ChatView) {
	a := v.App
	row := func(name, text string) {
		ui.Row(c).FillWidth().Gap(12).Children(func() {
			ui.Box(c).Width(96).Shrink(0).Children(func() {
				ui.Text(c, name).FontSize(CaptionSize).TextColor(t.Muted)
			})
			ui.Column(c).MinWidth(0).Children(func() {
				ui.Text(c, text).FontSize(NoteSize).TextColor(t.FG2).Wrap()
			})
		})
	}
	ui.Column(c).FillWidth().Shrink(0).Padding(10, 16).Gap(6).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Hair).Children(func() {
		// The numbers and the field list are what the request really carries
		// (see the app's ChatContext* and mappingSummaries): nothing here may
		// promise less or more than that.
		row("最近对话", fmt.Sprintf("当前对话的最近 %d 轮，每轮最多 8000 字；其他对话不发送", a.ChatContextTurns()))
		scene := "场景里还没有规则，本次不发送映射摘要"
		if a.ChatContextHasSummary() {
			scene = "「" + a.ActiveWorkspaceName() + "」的映射摘要：id、分组、启用状态、协议、监听端口、域名、路径、上游地址和代理模式，供模型识别可修改的规则"
		}
		row("当前场景", scene)
		row("规则脱敏", "摘要不含自定义 Headers、完整代理地址和 TLS 路径")
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
			ui.Icon(c, icons.Info).Size(12, 12).TextColor(t.Accent)
			ui.Text(c, "以上内容和系统提示会发送到你配置的 AI 接口；草稿只在你点「导入」时才写入规则。").
				FontSize(CaptionSize).TextColor(t.Muted).Wrap()
		})
	})
}

// hasDraftConflicts reports whether the batch contains a stale edit.
// chatMsgs is the conversation: the turns in a list that follows its end
// while the newest arrives and lets go when the user scrolls up, with
// the way back down floating over it. The empty conversation offers two
// starting questions, as the design does.
func (v *View) chatMsgs(c *ui.Context, t Tokens, view ChatView) {
	rows := make([]chatTurnView, 0, len(view.Turns)+1)
	for _, turn := range view.Turns {
		rows = append(rows, chatTurnView{ChatTurn: turn})
	}
	streaming := view.Busy && view.Partial != ""
	if streaming {
		rows = append(rows, chatTurnView{ChatTurn: ChatTurn{Role: ai.RoleAssistant, Content: view.Partial}, streaming: true})
	}
	// Drafts left over from a version before conversations existed hang at
	// the end of the conversation, apart from any reply.
	recovered := len(view.Recovered) > 0
	if recovered && !streaming {
		rows = append(rows, chatTurnView{ChatTurn: ChatTurn{ID: -1, Role: ai.RoleAssistant}, recovered: true})
	}
	// Clip keeps the box shrinkable: without it the box's least height is
	// its content's, and a long reply pushes the composer off screen.
	ui.Box(c).Grow(1).MinHeight(120).Clip().Children(func() {
		// The review panel floats inside this box: over the messages,
		// never over the composer under it.
		if v.chatReviewOpen {
			v.chatReview(c, t, view)
		}
		if len(rows) == 0 && !view.Busy {
			v.chatEmpty(c, t)
			return
		}
		v.chatListState.Key = func(i int) any {
			switch {
			case rows[i].recovered:
				return "recovered"
			case rows[i].streaming:
				return "streaming"
			}
			return rows[i].ID
		}
		v.chatListState.FollowEnd = true
		v.chatListState.FollowAnimation = &ui.Smooth
		ui.List(c, &v.chatListState, len(rows), func(i int) {
			ui.Box(c).FillWidth().Children(func() {
				ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
					ui.Column(c).FillWidth().MaxWidth(chatReadingW).Padding(0, 24).Children(func() {
						if rows[i].recovered {
							v.chatRecoveredCard(c, t, view)
							return
						}
						v.chatRow(c, t, view, rows[i])
					})
				})
			})
		}).Grow(1).Padding(PagePadY, 0, PageGap, 0)
		if !v.chatListState.AtEnd() {
			if ui.Button(c, "回到底部").Label("回到底部").Absolute().Right(24).Bottom(12).Clicked() {
				v.chatListState.ScrollToEnd()
			}
		}
	})
}

// chatEmpty is the conversation before its first question: a heading, one
// line of what to do, and the starting questions as one tidy column of
// same-width buttons, so nothing steps down the middle.
func (v *View) chatEmpty(c *ui.Context, t Tokens) {
	ui.Column(c).Fill().Center().Gap(14).Padding(40, 24).Children(func() {
		ui.Text(c, "开始新的对话").FontSize(HeadSize).Bold().TextColor(t.FG)
		ui.Text(c, "描述要转发的服务，AI 会给出映射草稿，审阅后再导入当前场景。").
			FontSize(BodySize).TextColor(t.Muted)
		// One tidy column: both offers the width of the longer one, their
		// text starting at the same x — the column takes the widest child's
		// width and the shorter one fills it.
		ui.Column(c).Gap(8).Children(func() {
			for _, q := range []string{
				"把内网 MySQL 和 Redis 分别暴露到 9000/9001",
				"给 git.example.com 配一条 HTTPS 转发到内网 3000",
			} {
				if ui.Button(c, q).Height(ControlHeight).FillWidth().Justify(ui.Start).Clicked() {
					v.chatInput = q
					v.chatFocus = true
				}
			}
		})
	})
}

// chatAct is a message action: the caption-sized quiet link the original
// page used for 复制, so the actions read as words under the message
// rather than as a row of buttons.
func chatAct(c *ui.Context, t Tokens, text, label, tip string) ui.Element {
	return ui.Text(c, text).FontSize(CaptionSize).TextColor(t.Muted).
		Label(label).Tooltip(tip).Padding(2, 4)
}

// chatRow is one message: the user's question as a right-aligned bubble,
// or the assistant's reply with its state, its Markdown, the drafts it
// produced, and the actions each side allows. Actions on a turn are the
// design's: 复制 for both, 修改问题 on the question (and from its reply),
// 重新生成 on the reply; none of them while a reply is in flight.
func (v *View) chatRow(c *ui.Context, t Tokens, view ChatView, row chatTurnView) {
	a := v.App
	turn := row.ChatTurn
	if turn.Role == ai.RoleUser {
		ui.Column(c).FillWidth().Gap(6).AlignItems(ui.End).Children(func() {
			ui.Text(c, "你").FontSize(CaptionSize).TextColor(t.Muted)
			// The bubble is the original page's: the accent's wash at a
			// tenth, no border, the toolkit's own radius.
			ui.Text(c, turn.Content).FontSize(BodySize).Selectable().Wrap().
				Padding(8, 12).Radius(RadiusButton).
				Background(t.Accent.Alpha(0.10)).TextColor(t.FG).
				MaxWidth(chatBubbleMaxW)
			ui.Row(c).Gap(2).Children(func() {
				if chatAct(c, t, "复制", "复制问题", "复制这条原问题").Clicked() {
					a.CopyText(turn.Content)
				}
				if !view.Busy {
					if chatAct(c, t, "修改问题", "修改问题", "改写这条提问并重新生成；之后的回复会被移除").Clicked() {
						v.startChatEdit(turn)
					}
				}
			})
		})
		return
	}

	streaming := row.streaming
	column := ui.Column(c).FillWidth().Gap(6)
	type replyBody struct{ source, text string }
	cached := ui.Local(column, "reply-body", func() replyBody { return replyBody{} })
	if cached.source != turn.Content {
		cached.source, cached.text = turn.Content, ai.WithoutDraftBlocks(turn.Content)
	}
	body := cached.text
	column.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Chat).Size(14, 14).TextColor(t.Accent)
			ui.Text(c, "JumpBoard 助手").FontSize(CaptionSize).Bold().TextColor(t.FG2)
			if caption := chatStateCaption(turn, streaming); caption != "" {
				ui.Text(c, caption).FontSize(CaptionSize).TextColor(chatStateColor(turn, streaming, t))
			}
		})
		switch {
		case streaming:
			if body != "" {
				markdown.Stream(c, body, &markdown.Options{})
			} else {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Label("正在生成")
					ui.Text(c, "正在生成…").FontSize(BodySize).TextColor(t.Muted)
				})
			}
		case body != "":
			markdown.View(c, body, &markdown.Options{})
		case strings.TrimSpace(turn.Content) != "":
			ui.Text(c, "（这条回复只有配置草稿）").FontSize(CaptionSize).TextColor(t.Muted)
		}
		if !streaming && turn.Card != nil {
			v.chatCard(c, t, view, turn)
		}
		if note := chatTurnNote(turn); note != "" && !streaming {
			v.chatNote(c, t, turn, note)
		}
		if turn.Note != "" && !streaming && turn.State == "" {
			ui.Text(c, turn.Note).FontSize(CaptionSize).TextColor(t.Muted).Wrap()
		}
		if !streaming {
			ui.Row(c).Gap(2).Children(func() {
				if chatAct(c, t, "复制", "复制回复", "只复制可读正文，不包含草稿 JSON").Clicked() {
					a.CopyText(body)
				}
				if !view.Busy {
					if chatAct(c, t, "重新生成", "重新生成", "按同一个问题重新生成这条回复").Clicked() {
						v.chatRegenerate(view, turn)
					}
					if chatAct(c, t, "修改问题", "修改问题", "改写前面的提问并重新生成；之后的回复会被移除").Clicked() {
						if q := chatQuestionBefore(view, turn.ID); q != nil {
							v.startChatEdit(*q)
						}
					}
				}
			})
		}
	})
}

// chatStateCaption is the reply head's state word.
func chatStateCaption(turn ChatTurn, streaming bool) string {
	switch {
	case streaming:
		return "正在生成"
	case turn.State == ChatTurnStopped:
		return "已停止 · 保留部分回复"
	case turn.State == ChatTurnFailed:
		return "生成失败"
	}
	return ""
}

func chatStateColor(turn ChatTurn, streaming bool, t Tokens) ui.Color {
	switch {
	case streaming:
		return t.Muted
	case turn.State == ChatTurnFailed:
		return t.Danger
	}
	return t.Meta
}

// chatTurnNote is the line under a reply that did not finish: why it
// stopped or failed, with the retry a failure deserves.
func chatTurnNote(turn ChatTurn) string {
	switch turn.State {
	case ChatTurnStopped:
		return "已停止生成，保留了已生成的部分。"
	case ChatTurnFailed:
		reason := strings.TrimSpace(turn.Err)
		if reason == "" {
			reason = "没有收到回复"
		}
		return "生成失败：" + reason + "。你的提问已保留，重试不会重复发送。"
	}
	return ""
}

// chatNote draws the note as a quiet chip; a failed reply carries its
// retry here, where the eye lands on the failure.
func (v *View) chatNote(c *ui.Context, t Tokens, turn ChatTurn, note string) {
	if turn.State != ChatTurnFailed {
		// A stopped reply keeps its text and says so in a caption, the way
		// the original page phrased its notes.
		ui.Text(c, note).FontSize(CaptionSize).TextColor(t.Muted).Wrap()
		return
	}
	// A failed reply reads as the original error row: the reason in the
	// danger color, and the retry as an ordinary button beside it.
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, note).FontSize(NoteSize).TextColor(t.Danger).Selectable().Wrap().Pretty().Grow(1)
		if ui.Button(c, "重试").Label("重试").Height(ControlHeight).
			Tooltip("用原问题重试，不重复添加用户消息").Clicked() {
			v.chatReset()
			v.App.RetryChat()
		}
	})
}

// chatQuestionBefore is the user turn a reply answers, for 修改问题 from
// the reply.
func chatQuestionBefore(view ChatView, replyID int64) *ChatTurn {
	var last *ChatTurn
	for i := range view.Turns {
		if view.Turns[i].ID == replyID {
			return last
		}
		if view.Turns[i].Role == ai.RoleUser {
			last = &view.Turns[i]
		}
	}
	return nil
}

// chatRegenerate runs 重新生成 on a reply. For the latest reply that is
// simply a new answer to the same question; for an earlier one everything
// after it goes first, exactly as 修改问题 says it does, so the user is
// told what will be removed and confirms it — no switch, just the same
// confirmation the rest of the app uses for a removal.
func (v *View) chatRegenerate(view ChatView, turn ChatTurn) {
	q := chatQuestionBefore(view, turn.ID)
	question := ""
	if q != nil {
		question = q.Content
	}
	var later []ChatTurn
	for i := range view.Turns {
		if view.Turns[i].ID == turn.ID {
			later = append([]ChatTurn(nil), view.Turns[i+1:]...)
			break
		}
	}
	if len(later) == 0 {
		v.chatReset()
		v.App.RegenerateChat(turn.ID)
		return
	}
	var questions []string
	replies := 0
	for _, t := range later {
		switch t.Role {
		case ai.RoleUser:
			questions = append(questions, t.Content)
		case ai.RoleAssistant:
			replies++
		}
	}
	what := fmt.Sprintf("之后的 %d 条回复", replies)
	if len(questions) > 0 {
		what = fmt.Sprintf("之后的问题「%s」和 %d 条回复", strings.Join(questions, "」「"), replies)
	}
	v.App.Ask(&Confirm{
		Title: "重新生成这条回复？",
		Body: fmt.Sprintf("重新生成「%s」的回复，会先移除它%s（共 %d 条消息），再按同一个问题重新生成。",
			chatTrim(question, 18), what, len(later)),
		Label: "移除并重新生成",
		Run: func() error {
			v.chatReset()
			return v.App.RegenerateChat(turn.ID)
		},
	})
}

// chatTrim shortens a question for a confirmation body.
func chatTrim(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// startChatEdit loads a question into the composer for 修改问题: the
// edit bar says what sending will do, and the next send replaces the
// question and regenerates everything below it.
func (v *View) startChatEdit(turn ChatTurn) {
	v.chatEditing = turn.ID
	v.chatInput = turn.Content
	v.chatFocus = true
}

// chatComposer is the message field and its controls. Enter sends and
// Shift+Enter breaks the line, as the design's field does; an input
// method's Enter (choosing a candidate) never reaches the field's key
// handler, so a composing Enter sends nothing. A blank message is not a
// message. While a reply is in flight the button is 停止, and the
// elapsed line counts.
func (v *View) chatComposer(c *ui.Context, t Tokens, view ChatView) {
	a := v.App
	text := strings.TrimSpace(v.chatInput)
	if view.Busy {
		v.chatEditing = 0
	}
	ui.Box(c).Shrink(0).FillWidth().Children(func() {
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(chatReadingW).Padding(8, 24, 14, 24).Gap(6).Children(func() {
				if v.chatEditing != 0 {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(4, 10).
						Radius(RadiusButton).Background(t.Accent.Alpha(0.12)).Border(1, t.Accent.Alpha(0.30)).Children(func() {
						ui.Icon(c, icons.Edit).Size(12, 12).TextColor(t.Accent)
						ui.Text(c, "正在修改提问：发送后会替换原问题并重新生成，之后的回复会被移除").
							FontSize(CaptionSize).TextColor(t.FG2).Wrap()
						ui.Spacer(c)
						if ui.Button(c, "取消").Label("取消修改").Clicked() {
							v.chatReset()
						}
					})
				}
				box := ui.Column(c).FillWidth().Radius(RadiusButton).Background(t.Surface).Border(1, t.Border)
				// The field is built inside its box; what the frame learns
				// from it (composing, focus) is read right there, in the
				// build, and the box's focus ring follows it.
				var focused bool
				box.Children(func() {
					// The field's height follows its text, from two lines to
					// chatComposerMax, then scrolls: a text node measures
					// wrapped text exactly, while a text area is measured by
					// its parent as one line whatever Lines/MinHeight/Height
					// say (mygo v0.10.0, isolated in a bare tester) — which
					// under-allocates the composer and pushes its foot below
					// the window. So a transparent text node of the same font
					// sets the height and the editor fills the box over it.
					probe := v.chatInput
					if strings.Count(probe, "\n") == 0 {
						probe = "\n" + probe
					}
					ui.Box(c).FillWidth().MaxHeight(chatComposerMax).Clip().Children(func() {
						ui.Text(c, probe).FontSize(BodySize).Padding(10, 12, 4, 12).FillWidth().Wrap().
							TextColor(ui.Transparent).IgnoreInput(true)
						in := ui.TextAreaBase(c, &v.chatInput).FontSize(BodySize).Padding(10, 12, 4, 12).
							Absolute().Top(0).Left(0).Right(0).Bottom(0).
							Placeholder("输入消息，Enter 发送，Shift+Enter 换行").Label("消息")
						composing := in.Composing()
						in.OnTextKey(func(k ui.TextKey) bool {
							if k.Key != ui.KeyEnter || k.Mods != 0 || composing {
								return false
							}
							v.sendChat(view)
							k.SetText("")
							return true
						})
						if v.chatFocus {
							in.Focus()
							v.chatFocus = false
						}
						focused = in.Focused()
					})
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(4, 8, 8, 12).Children(func() {
						// The placeholder already says how Enter and Shift+Enter
						// behave; the foot carries only what is live: the elapsed
						// seconds while a reply streams, and the key action.
						ui.Spacer(c)
						if view.Busy {
							secs := int(time.Since(view.Started).Seconds())
							ui.Textf(c, "已生成 %d 秒", secs).FontSize(CaptionSize).FontFeatures("tnum").TextColor(t.Meta)
						}
						if view.Busy {
							if ui.Button(c, "停止").Label("停止生成").Height(ControlHeight).Clicked() {
								a.StopChat()
							}
						} else {
							if ui.PrimaryButton(c, "发送").Height(ControlHeight).Disabled(text == "").Clicked() {
								v.sendChat(view)
							}
						}
					})
				})
				if focused {
					box.BorderColor(t.AccentLine)
				}
			})
		})
	})
}

// sendChat sends the composer's text: as an edit when a question is
// being edited, else as a new question. Blank text is not sent; neither
// is anything while a reply is in flight.
func (v *View) sendChat(view ChatView) {
	text := strings.TrimSpace(v.chatInput)
	if text == "" || view.Busy {
		return
	}
	a := v.App
	if v.chatEditing != 0 {
		id := v.chatEditing
		v.chatReset()
		a.EditChatMessage(id, text)
		return
	}
	v.chatInput = ""
	v.chatListState.ScrollToEnd()
	a.SendChatMessage(text)
}

// hasDraftConflicts reports whether the batch contains a stale edit.
func hasDraftConflicts(drafts []AIDraft) bool {
	for _, draft := range drafts {
		if draft.Conflict != "" {
			return true
		}
	}
	return false
}

// chatMarkConflicts compares every pending edit on screen with the rule it
// would change, so a rule edited after the proposal is explained where the
// draft is shown, before anyone tries to import it. Only the pending set is
// checked: a history or imported card is a record, and nothing will write
// it. The view is the page's own copy, so marking it touches no shared state.
func (v *View) chatMarkConflicts(view *ChatView) {
	v.markChatConflicts(view, v.App.Store.GetMapping)
}

type chatMappingFingerprint struct {
	found     bool
	updatedAt int64
}

// markChatConflicts reads each distinct target once. A fingerprint may be
// reused only while the store's rule epoch stays put: a change to a rule,
// including one made through the raw handle or by deleting its host, is
// seen on the next frame, while traffic going into the log is not. The
// epoch is read on both sides of the loads so a scan overlapping a write is
// useful to this frame but is not published as current for the next one.
func (v *View) markChatConflicts(
	view *ChatView,
	load func(string) (model.Mapping, error),
) {
	var drafts []*AIDraft
	ids := make(map[string]struct{})
	add := func(d *AIDraft) {
		if d.Operation != "update" || d.Original == nil || d.Conflict != "" {
			return
		}
		drafts = append(drafts, d)
		ids[d.TargetID] = struct{}{}
	}
	for i := range view.Turns {
		if card := view.Turns[i].Card; card != nil && card.State == ChatDraftPending {
			for j := range card.Drafts {
				add(&card.Drafts[j])
			}
		}
	}
	for i := range view.Drafts {
		add(&view.Drafts[i])
	}
	if len(drafts) == 0 {
		return
	}

	before := v.App.Store.RuleEpoch()
	fingerprints := make(map[string]chatMappingFingerprint, len(ids))
	v.App.mu.Lock()
	if v.App.chatMappingValid && v.App.chatMappingStamp == before {
		for id, fingerprint := range v.App.chatMappingCache {
			fingerprints[id] = fingerprint
		}
	}
	v.App.mu.Unlock()
	cacheable := make(map[string]bool, len(ids))
	for id := range ids {
		if _, ok := fingerprints[id]; ok {
			continue
		}
		cur, err := load(id)
		fingerprint := chatMappingFingerprint{updatedAt: cur.UpdatedAt}
		switch {
		case err == nil && cur.ID != "":
			fingerprint.found = true
			cacheable[id] = true
		case err == nil || errors.Is(err, store.ErrNotFound):
			cacheable[id] = true
		}
		fingerprints[id] = fingerprint
	}
	if v.App.Store.RuleEpoch() == before {
		v.App.mu.Lock()
		// The cache holds the targets this frame shows and nothing else:
		// one that no frame asks about is dropped here, so a long
		// conversation over many rules cannot grow it without end.
		next := make(map[string]chatMappingFingerprint, len(ids))
		if v.App.chatMappingValid && v.App.chatMappingStamp == before {
			for id := range ids {
				if fingerprint, ok := v.App.chatMappingCache[id]; ok {
					next[id] = fingerprint
				}
			}
		}
		for id, ok := range cacheable {
			if ok {
				next[id] = fingerprints[id]
			}
		}
		v.App.chatMappingCache = next
		v.App.chatMappingStamp = before
		v.App.chatMappingValid = true
		v.App.mu.Unlock()
	}

	for _, d := range drafts {
		fingerprint := fingerprints[d.TargetID]
		switch {
		case !fingerprint.found:
			d.Conflict = "原规则已不存在，请重新生成草稿，避免覆盖你的改动。"
		case fingerprint.updatedAt != d.Original.UpdatedAt:
			d.Conflict = "原规则已在对话后被修改，请重新生成草稿，避免覆盖你的改动。"
		}
	}
}

// chatDraftDiff shows only fields that actually change. Unchanged fields
// stay out of the card, so an edit cannot masquerade as a new mapping or
// hide a port change in a full configuration dump.
func (v *View) chatDraftDiff(c *ui.Context, t Tokens, d AIDraft) {
	before, after := *d.Original, d.Mapping
	fields := []struct {
		name string
		old  string
		new  string
	}{
		{"名称", before.Name, after.Name},
		{"分组", before.Group, after.Group},
		{"启用状态", enabledLabel(before.Enabled), enabledLabel(after.Enabled)},
		{"协议", before.Protocol.Label(), after.Protocol.Label()},
		{"监听端口", listenAddress(before), listenAddress(after)},
		{"域名", before.ServerNames, after.ServerNames},
		{"路径", before.ListenPath, after.ListenPath},
		{"上游地址", upstreamAddress(before), upstreamAddress(after)},
		// The proxy mode decides whether the custom headers are sent at
		// all, and the extra directives carry the timeouts: a draft that
		// changes either would otherwise look unchanged on the card and
		// silently drop the rule's authentication on import.
		{"代理模式", before.ProxyMode.Label(), after.ProxyMode.Label()},
		{"附加指令", before.ExtraDirectives, after.ExtraDirectives},
	}
	for _, field := range fields {
		if field.old == field.new {
			continue
		}
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, field.name).FontSize(CaptionSize).TextColor(t.Muted)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, diffValue(field.old)).Font(FontMono).FontSize(CaptionSize).TextColor(t.Muted)
				ui.Text(c, "→").FontSize(CaptionSize).TextColor(t.Meta)
				ui.Text(c, diffValue(field.new)).Font(FontMono).FontSize(CaptionSize).TextColor(t.Accent)
			})
		})
	}
}

// diffValue shows an empty side of a change as (空) so the arrow still
// reads as "this became that" rather than pointing at nothing.
func diffValue(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(空)"
	}
	return s
}

func enabledLabel(on bool) string {
	if on {
		return "已启用"
	}
	return "已停用"
}

func listenAddress(m model.Mapping) string {
	listen, defaultPort := localListenLabel(m)
	if defaultPort {
		listen += "（默认）"
	}
	return listen
}

func upstreamAddress(m model.Mapping) string {
	return fmt.Sprintf("%s:%d", m.UpstreamHost, m.UpstreamPort)
}
