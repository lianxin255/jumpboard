package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lianxin255/jumpboard/internal/app/icons"
	"github.com/lianxin255/jumpboard/internal/model"
)

// dialogs draws whatever overlay is open.
func (v *View) dialogs(c *ui.Context, t Tokens) {
	a := v.App

	if open, editing, f, errs := a.FormState(); open {
		v.formDialog(c, t, editing, f, errs, a.FormPortFix())
	}
	if a.TemplatePickerOpen() {
		v.templateDialog(c, t)
	}
	if q := a.ConfirmState(); q != nil {
		v.confirmDialog(c, q, t)
	}
	if sn := a.SnapshotView(); sn != nil {
		v.snapshotDialog(c, t, sn)
	}
	if a.ConfViewOpen() {
		v.confViewDialog(c, t)
	}
	if pv := a.PastePreview(); pv != nil {
		v.pasteDialog(c, t, pv)
	}
}

// formDialog is the mapping editor.
//
// The inputs bind straight to the form value the app holds: binding them
// to a copy is the classic way to lose every keystroke, and the e2e tests
// check they stick.
//
// The layout follows the design: labels sit above their fields, and the
// fields form a two-column grid, so a rule reads as a form rather than a
// checklist. Groups (转发 / 反向代理 / 健康检查) carry a small heading;
// the protocol is a segmented control, and the extra-directives box gets
// quick-insert chips for the directives people ask for most.
func (v *View) formDialog(c *ui.Context, t Tokens, editing *model.Mapping, f FormValues, errs map[string]string, portFix int) {
	a := v.App
	open := true
	title := "新建映射"
	if editing != nil {
		title = "编辑映射"
	}

	// fld is one labelled field: the label above the control, the error
	// under it. Outside a ui.Form, Field draws exactly that. The element
	// comes back so a field can share a row and still take its share of it.
	fld := func(label, errKey string, fn func()) ui.Element {
		e := ui.Field(c, label, fn)
		if msg := errs[errKey]; msg != "" {
			e.Error(msg)
		}
		return e
	}
	// groupHead is the small heading above a set of fields: the group's
	// name in the section ink with a hair rule carrying the line to the
	// dialog's edge — a fieldset's legend, so a long form reads as parts
	// rather than one column of fields. The rule grows into the space the
	// name leaves, and the heading keeps its natural height.
	groupHead := func(label string) {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(NoteSize).Bold().TextColor(t.FG2)
			ui.Box(c).Grow(1).Height(1).Background(t.Hair)
		})
	}
	// advHead is groupHead's quieter sibling for the form's advanced
	// corner: the muted ink and a 高级 badge say "optional, stop here on
	// purpose" while nothing collapses — the box below stays open and
	// reachable exactly as it was.
	advHead := func(label string) {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(NoteSize).Bold().TextColor(t.Muted)
			ui.Text(c, "高级").FontSize(CaptionSize).TextColor(t.Meta).
				Padding(1, 6).Radius(RadiusBadge).
				Background(t.Surface3).Border(1, t.Border)
			ui.Box(c).Grow(1).Height(1).Background(t.Hair)
		})
	}

	dialog(c, t, &open, 640, 16, func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(HeadSize).Bold().TextColor(t.FG).Balance()
			if isWeb(f.Protocol) {
				ui.Text(c, "反代").FontSize(CaptionSize).Bold().TextColor(t.HTTP).
					Padding(2, 8).Radius(RadiusBadge).Background(protoTint(t.HTTP))
			}
			ui.Spacer(c)
			if ui.Text(c, "×").FontSize(HeadSize).TextColor(t.Muted).Label("关闭").Clicked() {
				a.CloseForm()
			}
		})
		// Live forward preview so the rule reads as an address path
		// while editing: the Relay mark between the two ends, the
		// same connector the table's rows carry.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(RadiusChip).
			Background(t.Surface3).Border(1, t.Border).Children(func() {
			ui.Text(c, formPreviewLocal(f)).Font(FontMono).FontSize(NoteSize).Bold().TextColor(t.Accent)
			ui.Icon(c, icons.Connector).Size(20, 12).TextColor(t.Accent).Label("转发预览")
			ui.Text(c, "→").FontSize(NoteSize).TextColor(t.Muted)
			ui.Text(c, formPreviewUpstream(f)).Font(FontMono).FontSize(NoteSize).TextColor(t.FG2)
			ui.Spacer(c)
			ui.Text(c, f.Protocol).FontSize(CaptionSize).TextColor(t.Muted)
		})

		// The scroll view is as tall as the form it holds. Laid out without a
		// height of its own it takes its content's height, so the dialog grows
		// and shrinks with the fields it shows, in the frame they appear in:
		// nothing is estimated, and nothing is measured first and corrected a
		// frame later, so the height never jumps.
		//
		// A window too short for the form is the dialog's own MaxHeight's to
		// stop (dialog, in primitives.go): the panel fills the room it leaves,
		// and the scroll view, the one child that can give up height, takes
		// what is left of it and scrolls, title and footer intact.
		ui.Scroll(c).Children(func() {
			ui.Column(c).Gap(16).Children(func() {

				// The name and its group share a row: the group is
				// the name's qualifier, a label beside a label. The
				// groups already in use suggest themselves, the way
				// the upstream hosts do.
				ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
					fld("名称", "Name", func() {
						ui.TextInput(c, &f.Name).AutoFocus().Placeholder("例如：内网 MySQL").Grow(1)
					}).Grow(1)
					fld("分组", "", func() {
						ui.Autocomplete(c, &f.Group, suggestionsForInput(f.Group, a.GroupSuggestions)).
							Placeholder("可选，如 数据库").Width(220)
					})
				})
				ui.Field(c, "协议", func() {
					protoIdx := ProtocolIndex(f.Protocol)
					ui.Segmented(c, &protoIdx, ProtocolChoices...).OnChange(func() {
						f.Protocol = ProtocolChoices[protoIdx]
						a.SetForm(f)
					})
				})

				groupHead("转发")
				ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
					fld("监听端口", "ListenPort", func() {
						if isWeb(f.Protocol) {
							ui.TextInput(c, &f.ListenPort).Placeholder("留空用 80 / 443").Width(180)
						} else {
							ui.TextInput(c, &f.ListenPort).Placeholder("9000").Width(180)
						}
					})
					if isWeb(f.Protocol) {
						fld("server_name", "ServerNames", func() {
							ui.TextInput(c, &f.ServerNames).Placeholder("git.example.com").Grow(1)
						})
					}
				})
				// A save that found the port taken comes back with the
				// nearest free port: one button fills the field, so
				// "who holds the port" leads to "move to this one"
				// without retyping or investigating further.
				if portFix != 0 {
					port := strconv.Itoa(portFix)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Textf(c, "或改用 %d：", portFix).FontSize(CaptionSize).TextColor(t.Muted)
						if ui.Button(c, "改用 "+port).FontSize(CaptionSize).Clicked() {
							// f is this frame's copy of the form;
							// the app holds its own. Writing only
							// the app's would not do: the input
							// built this frame against f writes f
							// back over the app's at the frame's
							// end, and the editor, mid-input, can
							// still prefer its own text. Both
							// sides get the port: the app's, and
							// the copy the next frame builds from.
							f.ListenPort = port
							a.UseFormPortFix()
							a.SetForm(f)
						}
						if ui.Button(c, "忽略").FontSize(CaptionSize).Clicked() {
							a.ClearFormPortFix()
						}
					})
				}
				ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
					if isWeb(f.Protocol) {
						fld("location 路径", "", func() {
							ui.TextInput(c, &f.ListenPath).Placeholder("/").Width(140)
						})
					}
					// Host and port on one line, the way an address
					// is written. Each keeps its own label: two
					// controls in one field have to say which is
					// which, to a screen reader and to the tests.
					ui.Field(c, "上游地址", func() {
						ui.Row(c).Gap(8).Children(func() {
							// The host is the form's most repetitive
							// typing: an internal network has a handful
							// of servers, so the ones already in use
							// suggest themselves here.
							e := ui.Autocomplete(c, &f.UpstreamHost, suggestionsForInput(f.UpstreamHost, a.UpstreamHostSuggestions)).
								Label("上游主机").Placeholder("192.168.1.10")
							if msg := errs["UpstreamHost"]; msg != "" {
								e.Error(msg)
							}
							e.Grow(1)
							e2 := ui.TextInput(c, &f.UpstreamPort).Label("上游端口").Placeholder("3306").Width(90)
							if msg := errs["UpstreamPort"]; msg != "" {
								e2.Error(msg)
							}
						})
					}).Grow(1)
				})

				if isWeb(f.Protocol) {
					groupHead("反向代理")
					modeIdx := ProxyModeIndex(f.ProxyMode)
					ui.Field(c, "代理模式", func() {
						ui.Segmented(c, &modeIdx, ProxyModes...).OnChange(func() {
							f.ProxyMode = ProxyModes[modeIdx]
							a.SetForm(f)
						})
					})
					if f.ProxyMode == ProxyModes[2] {
						fld("自定义代理头", "", func() {
							ui.TextArea(c, &f.ProxyHeaders).Lines(3, 8).
								Placeholder("proxy_set_header Host $host;")
						})
					}
					fld("自定义 proxy_pass", "ProxyPassURL", func() {
						ui.TextInput(c, &f.ProxyPassURL).Placeholder("留空则用上面的上游地址")
					})
				}

				if f.Protocol == ProtocolChoices[3] {
					groupHead("TLS 证书")
					ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
						fld("证书文件", "TLSCertPath", func() {
							ui.TextInput(c, &f.TLSCertPath).Placeholder("/etc/ssl/cert.pem").Grow(1)
						})
						fld("私钥文件", "", func() {
							ui.TextInput(c, &f.TLSKeyPath).Placeholder("/etc/ssl/key.pem").Grow(1)
						})
					})
					ui.Field(c, "HTTP 跳转 HTTPS", func() {
						CompactSwitch(c, &f.RedirectHTTP).OnChange(func() { a.SetForm(f) })
					})
				}

				groupHead("健康检查")
				ui.Field(c, "启用检查", func() {
					CompactSwitch(c, &f.HealthCheckEnabled).OnChange(func() { a.SetForm(f) })
				})
				if f.HealthCheckEnabled {
					ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
						fld("间隔（秒）", "HealthCheckInterval", func() {
							ui.TextInput(c, &f.HealthCheckInterval).Placeholder("30").Width(140)
						})
						if isWeb(f.Protocol) {
							fld("检查路径", "", func() {
								ui.TextInput(c, &f.HealthCheckPath).Placeholder("/health").Width(180)
							})
							fld("期望状态码", "HealthCheckCode", func() {
								ui.TextInput(c, &f.HealthCheckCode).Placeholder("200").Width(140)
							})
						}
					})
				}

				advHead("额外指令")
				fld("", "", func() {
					ui.TextArea(c, &f.ExtraDirectives).Lines(3, 8).
						Placeholder("proxy_timeout 1h; —— 引擎能识别的指令会生效，其余会在应用时提示")
				})
				// Quick inserts for the directives the engine
				// honors: a click appends one to the box, so the
				// common cases need no typing.
				ui.Row(c).Gap(8).Children(func() {
					for _, chip := range directiveChips {
						if ui.Button(c, chip.label).FontSize(CaptionSize).
							Tooltip("插入 " + chip.directive).Clicked() {
							f.ExtraDirectives = appendDirective(f.ExtraDirectives, chip.directive)
							a.SetForm(f)
						}
					}
				})
			})
		})

		if n := len(errs); n > 0 {
			ui.Textf(c, "还有 %d 处需要修正", n).FontSize(CaptionSize).TextColor(t.Danger)
		}

		ui.Divider(c)
		// 保存还在跑时两个按钮禁用。⌘S 仍会走到忙碌保护，由它说明这一步没有执行。
		// 未命名的动作忙碌时不报名字，所以看 busy 位而不是 BusyAction。
		// 每帧只取这一位：整份状态的副本会把规则、日志和配置快照都复制一遍。
		busy := a.Busy()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "「保存」只入库；「应用配置」保存并生效").FontSize(CaptionSize).TextColor(t.Muted)
			ui.Spacer(c)
			if SecondaryAction(c, t, "取消", false).Clicked() {
				a.CloseForm()
			}
			if PrimaryAction(c, t, "保存", busy).Clicked() || c.Shortcut(ui.Cmd, ui.KeyS) {
				f := f
				a.SetForm(f)
				a.RunAction("save", a.SaveForm)
			}
			if ui.PrimaryButton(c, "应用配置").
				Tooltip("保存规则并应用配置").Disabled(busy).Clicked() {
				f := f
				a.SetForm(f)
				a.RunBackground(a.SaveFormAndApply)
			}
		})
	})
	a.SetForm(f)

	// Escape or a click outside sets open to false: close the dialog.
	if !open {
		a.CloseForm()
	}
}

// Autocomplete only matches options when the input contains non-space text.
func suggestionsForInput(query string, load func() []string) []string {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	return load()
}

// directiveChip is a quick-insert for the extra-directives box.
type directiveChip struct {
	label     string
	directive string
}

// directiveChips are the directives the engine honors, which is also what
// makes them worth a button.
var directiveChips = []directiveChip{
	{"超时 1 小时", "proxy_timeout 1h;"},
	{"WebSocket", "proxy_http_version 1.1;"},
	{"不缓冲", "proxy_buffering off;"},
}

// appendDirective adds a directive to the box, on its own line, skipping
// one that is already there.
func appendDirective(existing, directive string) string {
	trimmed := strings.TrimSpace(existing)
	if trimmed != "" && strings.Contains(trimmed, strings.Split(directive, " ")[0]) {
		return existing
	}
	if trimmed == "" {
		return directive
	}
	return trimmed + "\n" + directive
}

// isWeb reports whether a protocol label is HTTP or HTTPS, the two that
// reverse-proxy and therefore take the web fields.
func isWeb(protocol string) bool {
	return protocol == ProtocolChoices[2] || protocol == ProtocolChoices[3]
}

// templateDialog lists the templates a new mapping can start from.
func (v *View) templateDialog(c *ui.Context, t Tokens) {
	a := v.App
	open := true
	dialog(c, t, &open, 680, 12, func() {
		ui.Text(c, "从模板新建").FontSize(HeadSize).Bold().TextColor(t.FG)
		ui.Text(c, "选一个模板，表单会预先填好常用端口和指令。").FontSize(NoteSize).TextColor(t.Muted)
		ui.Scroll(c).Children(func() {
			ui.Column(c).Gap(6).Children(func() {
				for _, tpl := range a.Tpl.List() {
					tpl := tpl
					ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(10, 12).Radius(RadiusChip).
						Background(t.Surface2).Border(1, t.Border).Children(func() {
						ui.Text(c, tpl.Name).FontSize(BodySize).Bold().TextColor(t.FG).Width(160)
						ui.Text(c, tpl.Category).FontSize(CaptionSize).TextColor(t.Muted).Width(70)
						ui.Text(c, tpl.Description).FontSize(CaptionSize).TextColor(t.FG2).Grow(1).SingleLine()
						// Each row's buttons name their template: a list of
						// identical "使用" buttons is ambiguous to a
						// screen reader, and to the tests.
						if ui.Button(c, "使用 "+tpl.Name).FontSize(CaptionSize).Label("使用 " + tpl.Name).Clicked() {
							a.SetTemplatePicker(false)
							a.OpenFormFromTemplate(tpl)
						}
						if !tpl.Builtin {
							if DangerQuietButton(c, t, "删除 "+tpl.Name).FontSize(CaptionSize).Label("删除模板 " + tpl.Name).Clicked() {
								if err := a.Tpl.Delete(tpl.ID); err != nil {
									a.Fail("%v", err)
								} else {
									a.Info("已删除模板「%s」", tpl.Name)
								}
							}
						}
					})
				}
			})
		}).Height(380)
		ui.Row(c).Justify(ui.End).Children(func() {
			if SecondaryAction(c, t, "关闭", false).Clicked() {
				a.SetTemplatePicker(false)
			}
		})
	})
	if !open && a.TemplatePickerOpen() {
		a.SetTemplatePicker(false)
	}
}

// confirmDialog asks a question with an OK and a cancel.
func (v *View) confirmDialog(c *ui.Context, q *Confirm, t Tokens) {
	open := true
	dialog(c, t, &open, 420, 12, func() {
		ui.Text(c, q.Title).FontSize(HeadSize).Bold().TextColor(t.FG).Balance()
		ui.Text(c, q.Body).FontSize(NoteSize).TextColor(t.FG2)
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if SecondaryAction(c, t, "取消", false).Clicked() {
				v.App.ResolveConfirm(false)
			}
			// The label names the confirmation apart from the button
			// that opened it: both say 清空 or 回滚, and a test
			// clicking the first match would hit the opener.
			// Destructive confirms answer in the danger color, the
			// same step every destructive page button takes — and only
			// the one button is built, so the click finds it.
			var btn ui.Element
			if q.Destructive {
				btn = DangerButton(c, t, q.Label).Label("确认" + q.Label)
			} else {
				btn = ui.PrimaryButton(c, q.Label).Label("确认" + q.Label)
			}
			if btn.Clicked() {
				v.App.ResolveConfirm(true)
			}
		})
	})
	if !open && v.App.ConfirmState() != nil {
		v.App.ResolveConfirm(false)
	}
}

// snapshotDialog shows what rolling back to a saved configuration would
// change: the rules as they stand against the snapshot, as a diff. The
// generated header carries the time it was written, which would show as a
// change on every snapshot, so that one line is blanked on both sides
// before they are compared.
func (v *View) snapshotDialog(c *ui.Context, t Tokens, sn *model.Snapshot) {
	a := v.App
	current, _, err := a.NginxExport()
	if err != nil {
		current = ""
	}
	diff := &editor.DiffState{
		Old:          editor.NewBuffer(stripConfTimestamp(current)),
		New:          editor.NewBuffer(stripConfTimestamp(sn.Content)),
		Layout:       editor.DiffUnified,
		Inline:       editor.DiffInlineWordAlt,
		ContextLines: 3,
		// The same long directives the config viewer wraps: a diff that
		// made the reader scroll sideways would hide the one thing it is
		// there to show, which is where in the line the change is.
		Wrap: true,
		// And the last hunk can come to the middle of the view rather
		// than sticking to the bottom edge.
		ScrollPastEnd: true,
	}
	added, deleted := diff.Stats()

	open := true
	dialog(c, t, &open, 760, 12, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "配置快照").FontSize(HeadSize).Bold().TextColor(t.FG)
			ui.Text(c, fmt.Sprintf("差异 +%d −%d", added, deleted)).FontSize(CaptionSize).TextColor(t.Meta)
			ui.Spacer(c)
			ui.Text(c, formatTime(sn.CreatedAt)).FontSize(CaptionSize).TextColor(t.Muted)
		})
		ui.Scroll(c).Height(460).Children(func() {
			editor.DiffView(c, diff)
		})
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if SecondaryAction(c, t, "关闭", false).Clicked() {
				a.SetSnapshotView(nil)
			}
			// The button used to roll back the moment it was clicked, with
			// nothing to confirm against. The diff above is what the
			// question refers to. Rolling back replaces the running
			// configuration: a destructive main action, so the danger
			// face; the confirm it opens still asks before it acts.
			if DangerButton(c, t, "回滚到此配置").Clicked() {
				snap := *sn
				a.SetSnapshotView(nil)
				a.Ask(&Confirm{
					Title: "回滚配置",
					Body: fmt.Sprintf("回滚到 %s 的配置，相对当前 %+d −%d 行。当前配置会先存为一条快照。",
						formatTime(snap.CreatedAt), added, deleted),
					Label: "回滚",
					Run:   func() error { return a.RollbackSnapshot(snap) },
				})
			}
		})
	})
	if !open && a.SnapshotView() != nil {
		a.SetSnapshotView(nil)
	}
}

// stripConfTimestamp blanks the generated header's timestamp, which changes
// on every write and would otherwise be the only difference between two
// identical rule sets. The line is kept, so the rest of the file stays on
// the same line numbers.

// snapshotDiffStats is the added and deleted line count the dialog shows,
// computed the same way, so a test can check the numbers without a window.
func snapshotDiffStats(current, snapshot string) (added, deleted int) {
	d := &editor.DiffState{
		Old: editor.NewBuffer(stripConfTimestamp(current)),
		New: editor.NewBuffer(stripConfTimestamp(snapshot)),
	}
	return d.Stats()
}
func stripConfTimestamp(conf string) string {
	const prefix = "# 生成时间: "
	lines := strings.Split(conf, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			lines[i] = prefix
		}
	}
	return strings.Join(lines, "\n")
}

// toast draws the last action's outcome.
//
// It is shown once per status: the toolkit re-shows a toast added with an
// existing ID, so calling it every frame would restart the countdown and
// the message would never leave.
func (v *View) toast(c *ui.Context, t Tokens) {
	st, ok := v.App.Status()
	if !ok || st.Text == "" {
		return
	}
	if st.At.Equal(v.shownStatusAt) && st.Text == v.shownStatusText {
		return
	}
	v.shownStatusAt, v.shownStatusText = st.At, st.Text
	text := toastText(st.Text)
	// A toast that carries an undo is the app's answer to "should I ask
	// first": the change already happened, and the way back sits beside the
	// news of it. It holds longer than a plain report, because reading it
	// and deciding is the point.
	if st.Undo != nil && st.Undo.Label != "" {
		c.ToastAction(text, st.Undo.Label, func() { v.App.undo(st.Undo) })
		c.After(8 * time.Second)
		v.App.ClearStatusSoon(st.At)
		return
	}
	c.Toast(text)
	// The status is dropped after its time, so that the next frame does
	// not add it again.
	c.After(5 * time.Second)
	v.App.ClearStatusSoon(st.At)
}

const (
	// toastWordLimit is how long a run of word characters may be to stay as
	// it is; toastWordChunk is the distance between the breaks put into a
	// longer one.
	toastWordLimit = 32
	toastWordChunk = 16
)

// toastText gives the toolkit a status text it can wrap. A toast never
// breaks a line inside a word and never shrinks its text below its widest
// one, so a reason carrying a token wider than the toast — a hash, base64,
// a long identifier — runs out of the window, hiding its end and the undo
// button. A zero-width space is a break opportunity that takes no room, so
// one goes into every long word every toastWordChunk characters. A text
// without such a word comes back as it is.
func toastText(s string) string {
	run := 0
	for _, r := range s {
		if !toastWordRune(r) {
			run = 0
		} else if run++; run > toastWordLimit {
			return breakToastWords(s)
		}
	}
	return s
}

// toastWordRune reports whether a line holds r to its neighbours: everything
// but breaking whitespace and the characters of Han, kana and Hangul, whose
// lines break between characters. Dots, equals signs, CJK punctuation and
// no-break spaces glue as well, so a hash, base64 or a path is one word to
// the toolkit.
func toastWordRune(r rune) bool {
	switch r {
	case '\u00a0', '\u2007', '\u202f': // spaces no line breaks at
		return true
	}
	if unicode.IsSpace(r) {
		return false
	}
	return !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// breakToastWords puts a zero-width space into each long word of s before
// every toastWordChunk-th letter or digit, so that a line never starts with
// the dot or underscore of a broken identifier.
func breakToastWords(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/toastWordChunk*len("\u200b"))
	run, pending := 0, false
	for _, r := range s {
		if !toastWordRune(r) {
			run, pending = 0, false
		} else {
			if run++; run%toastWordChunk == 0 {
				pending = true
			}
			if pending && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
				b.WriteString("\u200b")
				pending = false
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// formPreviewLocal is the left side of the form's live forward path.
func formPreviewLocal(f FormValues) string {
	port := strings.TrimSpace(f.ListenPort)
	if port == "" {
		if f.Protocol == ProtocolChoices[3] {
			port = "443"
		} else if isWeb(f.Protocol) {
			port = "80"
		} else {
			port = "?"
		}
	}
	if name := strings.TrimSpace(f.ServerNames); name != "" {
		return name + ":" + port
	}
	return "本机:" + port
}

// formPreviewUpstream is the right side of the form's live forward path.
func formPreviewUpstream(f FormValues) string {
	host := strings.TrimSpace(f.UpstreamHost)
	port := strings.TrimSpace(f.UpstreamPort)
	if host == "" {
		host = "?"
	}
	if port == "" {
		port = "?"
	}
	return host + ":" + port
}

// formatTime renders a millisecond timestamp as a short local time.
func formatTime(ms int64) string {
	if ms == 0 {
		return "—"
	}
	return timeAt(ms).Format("2006-01-02 15:04")
}

// confViewDialog shows the rules as they stand, as the configuration the
// engine runs, in a read-only editor. It is the "what is my nginx.conf
// right now" answer on the settings page: the text is regenerated each
// frame from the mappings, so nothing is cached and a change made while
// the viewer is open shows on the next frame. The buffer is the view's
// own, so the caret and scroll survive the refresh; the language is
// LanguageNamed("shell") — .conf is the syntax this file really is, not
// the TOML that LanguageFor aliases it to.
func (v *View) confViewDialog(c *ui.Context, t Tokens) {
	a := v.App
	if v.confEditor == nil {
		v.confEditor = &editor.State{
			Buffer:   editor.NewBuffer(""),
			ReadOnly: true,
			Label:    "当前 nginx 配置",
			// A generated nginx.conf is full of long lines — one
			// proxy_set_header with several values runs past any window
			// — and this view cannot be edited, so there is no reason to
			// make the reader drag sideways to reach the end of a line.
			SoftWrap: true,
		}
		v.confEditor.Buffer.SetLanguage(editor.LanguageNamed("shell"))
	}
	conf, n, err := a.NginxExport()
	if err != nil {
		conf = "# " + err.Error() + "\n"
	} else if conf == "" {
		conf = "# 还没有映射，应用一次配置后这里才有内容。\n"
	}
	if v.confEditor.Buffer.String() != conf {
		buf := editor.NewBuffer(conf)
		buf.SetLanguage(editor.LanguageNamed("shell"))
		v.confEditor.Buffer = buf
	}

	open := true
	dialog(c, t, &open, 860, 12, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "当前配置").FontSize(HeadSize).Bold().TextColor(t.FG)
			ui.Textf(c, "%d 条规则", n).FontSize(CaptionSize).TextColor(t.Meta)
			ui.Spacer(c)
			ui.Text(c, "只读").FontSize(CaptionSize).TextColor(t.Muted)
			if ui.Button(c, "复制全文").FontSize(CaptionSize).
				Tooltip("把这份配置复制到剪贴板").Clicked() {
				a.RunBackground(func() error { return a.CopyText(conf) })
			}
		})
		ui.Box(c).Height(520).Clip().Children(func() {
			editor.View(c, v.confEditor).Grow(1).FillWidth()
		})
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if SecondaryAction(c, t, "关闭", false).Clicked() {
				a.SetConfViewOpen(false)
			}
		})
	})
	if !open {
		a.SetConfViewOpen(false)
	}
}

// pasteDialog shows what an import would do before it does it: the kind
// the pasted text turned out to be, how many mappings it touches, and for
// a backup, the plain warning that everything now in the app is replaced.
// Nothing is imported until 导入 runs, so a copy of the wrong thing costs
// nothing. The same dialog serves a clipboard paste and a dropped file, so
// its words — and its button's label — stay source-neutral.
func (v *View) pasteDialog(c *ui.Context, t Tokens, pv *PastePreview) {
	a := v.App
	open := true
	title := "粘贴导入"
	dialog(c, t, &open, 520, 12, func() {
		ui.Text(c, title).FontSize(HeadSize).Bold().TextColor(t.FG).Balance()
		kind := "nginx 配置"
		if pv.Replace {
			kind = "JumpBoard 备份"
		}
		ui.Text(c, "剪贴板内容是 "+kind).FontSize(NoteSize).TextColor(t.FG2)
		ui.Box(c).FillWidth().Padding(10, 12).Radius(RadiusChip).
			Background(t.Surface2).Border(1, t.Border).Children(func() {
			ui.Text(c, pv.Detail).FontSize(NoteSize).TextColor(t.FG).Wrap().Pretty()
		})
		if pv.Replace {
			ui.Text(c, "现有映射会被备份中的替换，不可撤销（备份前可先导出当前配置）。").
				FontSize(CaptionSize).TextColor(t.Warning).Wrap()
		} else {
			ui.Text(c, "与现有规则合并，只新增，不改动已有的映射。").
				FontSize(CaptionSize).TextColor(t.Muted).Wrap()
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if SecondaryAction(c, t, "取消", false).Clicked() {
				a.CancelPasteImport()
			}
			// Replacing everything is the destructive path, so its
			// button answers in the danger color; either way one
			// button is built, so the click finds it. The label names
			// the click, which is the same wherever the preview came
			// from — the clipboard or a dropped file.
			var btn ui.Element
			if pv.Replace {
				btn = DangerButton(c, t, "导入").Label("确认导入")
			} else {
				btn = ui.PrimaryButton(c, "导入").Label("确认导入")
			}
			if btn.Clicked() {
				a.RunBackground(a.ConfirmPasteImport)
			}
		})
	})
	if !open {
		a.CancelPasteImport()
	}
}
