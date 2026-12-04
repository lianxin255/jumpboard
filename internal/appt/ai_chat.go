// The AI chat's state machine. A scene keeps conversations; a
// conversation keeps turns and, under the reply that proposed them, a set
// of drafts. The page draws a copy (AIChatView) and acts through the
// methods here; every change is written to the store under the
// conversation's own identity, so a reply that arrives after the user
// has moved to another conversation or scene lands there, not on screen.
package appt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
)

const (
	chatTimeout = 60 * time.Second
	// chatKeepTurns is how many messages a conversation keeps locally.
	chatKeepTurns = 50
)

// How a reply ended. One that ran to its end has no state.
const (
	ChatTurnStopped = "stopped"
	ChatTurnFailed  = "failed"
)

// Where a reply's set of drafts stands.
const (
	ChatDraftPending  = "pending"
	ChatDraftImported = "imported"
	ChatDraftHistory  = "history"
	ChatDraftDropped  = "dropped"
)

// ChatCard is the set of drafts one reply proposed and where it stands:
// pending a decision, imported into the scene, history once a later
// reply proposed a new set, or dropped by the user.
type ChatCard struct {
	State  string
	Drafts []AIDraft
}

// ChatTurn is one message of the open conversation as the page shows it.
type ChatTurn struct {
	ID      int64
	Role    string
	Content string
	State   string // "", ChatTurnStopped, ChatTurnFailed
	Err     string
	Note    string
	Card    *ChatCard
}

// ChatSession is one conversation of a scene.
type ChatSession struct {
	ID        string
	Title     string
	UpdatedAt int64
}

// ChatView is everything the chat page draws. It is a snapshot: the page
// may mark and edit its copies freely, nothing it writes reaches the app.
type ChatView struct {
	Scene     string
	Sessions  []ChatSession
	Current   string // the open conversation; "" before the scene has one
	Turns     []ChatTurn
	Partial   string // the reply on its way
	Streaming bool
	Busy      bool
	Started   time.Time
	ErrText   string // why the last reply failed, when it did
	Note      string // what the last reply's drafts had dropped or capped
	Drafts    []AIDraft
	Recovered []AIDraft // drafts from before conversations existed whose reply is gone: read-only, droppable
}

// chatRequest identifies the reply being generated, so a fragment or a
// failure that arrives late can be told from the one on screen.
type chatRequest struct {
	gen     uint64
	scene   string
	session string
	stop    chan struct{}
	cancel  context.CancelFunc
}

// AIChatView returns a snapshot of the page's state, loading the open scene
// first when it changed.
func (a *App) AIChatView() ChatView {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureChatSceneLocked()
	v := ChatView{
		Scene:     a.chatScene,
		Current:   a.chatSession,
		Partial:   a.chatPartial,
		Busy:      a.chatBusy,
		Started:   a.chatStarted,
		Drafts:    copyChatDrafts(a.chatDrafts),
		Recovered: copyChatDrafts(a.chatRecovered),
	}
	for _, s := range a.chatSessions {
		v.Sessions = append(v.Sessions, ChatSession{ID: s.ID, Title: s.Title, UpdatedAt: s.UpdatedAt})
	}
	v.Turns = make([]ChatTurn, len(a.chatTurns))
	for i, t := range a.chatTurns {
		v.Turns[i] = t
		if t.Card != nil {
			v.Turns[i].Card = &ChatCard{State: t.Card.State, Drafts: copyChatDrafts(t.Card.Drafts)}
		}
	}
	v.Streaming = v.Busy && v.Partial != ""
	for i := len(a.chatTurns) - 1; i >= 0; i-- {
		if t := a.chatTurns[i]; t.Role == ai.RoleAssistant {
			v.ErrText, v.Note = t.Err, t.Note
			break
		}
	}
	if a.chatBusy {
		v.ErrText = ""
	}
	return v
}

// copyChatDrafts copies a draft set deeply enough that a page holding the
// copy cannot reach the app's mappings through it.
func copyChatDrafts(ds []AIDraft) []AIDraft {
	if len(ds) == 0 {
		return nil
	}
	out := make([]AIDraft, len(ds))
	for i, d := range ds {
		if d.Original != nil {
			orig := *d.Original
			d.Original = &orig
		}
		out[i] = d
	}
	return out
}

// ChatContextTurns is how many turns of the open conversation the next
// request carries — the window as it is actually cut, with the question
// about to be sent counted in, so the page states the wire's number, not
// a cap: a reply the cut lands on is dropped with the rest, and the count
// follows.
func (a *App) ChatContextTurns() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	var next *ai.ChatTurn
	if !a.chatBusy {
		next = &ai.ChatTurn{Role: ai.RoleUser}
	}
	return len(a.chatWindowTurnsLocked(next))
}

// ChatContextHasSummary reports whether requests carry the scene's
// redacted mapping summary (they do while the scene has rules).
func (a *App) ChatContextHasSummary() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.mappings) > 0
}

// chatWindowLocked is the one place the request window is decided: the
// configured count, never above the client's own cap, minus the summary's
// slot when a summary goes out. The caller holds a.mu.
func (a *App) chatWindowLocked() (limit int, summary bool) {
	limit = a.AIChatTurns()
	if limit > ai.ChatTurnsMax {
		limit = ai.ChatTurnsMax
	}
	if len(a.mappings) > 0 {
		limit--
		return limit, true
	}
	return limit, false
}

// AIChatState is the chat page's state in the shape the earlier page and
// the tests read: the open conversation's turns, the reply on its way,
// and the pending drafts.
func (a *App) AIChatState() (turns []ChatTurn, partial string, streaming, busy bool, errText, note string, drafts []AIDraft) {
	v := a.AIChatView()
	return v.Turns, v.Partial, v.Streaming, v.Busy, v.ErrText, v.Note, v.Drafts
}

// ensureChatSceneLocked loads the open scene's conversations when the
// scene changed, ending a reply that belongs to the scene being left
// (its part stays saved under that scene's conversation). The caller
// holds a.mu.
func (a *App) ensureChatSceneLocked() {
	if a.chatLoaded && a.chatScene == a.activeWS {
		return
	}
	a.cancelChatLocked()
	if a.chatLoaded {
		a.pruneEmptyChatSessionLocked()
	}
	a.chatScene, a.chatLoaded = a.activeWS, true
	a.chatTurns, a.chatDrafts, a.chatRecovered, a.chatPartial, a.chatErr = nil, nil, nil, "", ""
	a.chatBusy, a.chatDropped = false, 0
	a.chatSession = ""
	sessions, err := a.Store.ListAIChatSessions(a.chatScene)
	if err != nil {
		a.Log.Warn("读取 AI 对话列表失败: %v", err)
	}
	a.chatSessions = sessions
	if len(sessions) > 0 {
		a.chatSession = sessions[0].ID
		a.loadChatTurnsLocked()
	}
}

// pruneEmptyChatSessionLocked forgets the open conversation when it was
// opened and never used: no message, no draft, no request. Anything with
// content stays. Run it while the conversation is still the open one, right
// before leaving it. The caller holds a.mu.
func (a *App) pruneEmptyChatSessionLocked() {
	id := a.chatSession
	if id == "" || len(a.chatTurns) != 0 || len(a.chatDrafts) != 0 || len(a.chatRecovered) != 0 || a.chatBusy {
		return
	}
	// Decided on the store, not only on what is in memory: a conversation
	// that gained content behind the page's back is content all the same.
	if turns, err := a.Store.ListAIChatTurns(a.chatScene, id, 1); err != nil || len(turns) > 0 {
		return
	}
	if drafts, err := a.Store.ListAIChatDrafts(a.chatScene, id); err != nil || len(drafts) > 0 {
		return
	}
	if err := a.Store.DeleteAIChatSession(id); err != nil {
		a.Log.Warn("删除空的 AI 对话失败: %v", err)
		return
	}
	kept := a.chatSessions[:0]
	for _, s := range a.chatSessions {
		if s.ID != id {
			kept = append(kept, s)
		}
	}
	a.chatSessions = kept
}

// loadChatTurnsLocked mirrors the open conversation from the store: its
// turns, each with the card its own drafts form, the pending set, and the
// drafts left over from before conversations existed whose reply is gone.
// Those are recovered as read-only history — never pending, never attached
// to a reply that did not produce them. The caller holds a.mu.
func (a *App) loadChatTurnsLocked() {
	a.chatTurns, a.chatDrafts, a.chatRecovered = nil, nil, nil
	if a.chatSession == "" {
		return
	}
	turns, err := a.Store.ListAIChatTurns(a.chatScene, a.chatSession, chatKeepTurns)
	if err != nil {
		a.Log.Warn("读取 AI 对话失败: %v", err)
		return
	}
	drafts, _ := a.Store.ListAIChatDrafts(a.chatScene, a.chatSession)
	byTurn := map[int64][]AIDraft{}
	for _, d := range drafts {
		ad := chatDraftFrom(d)
		if d.TurnID == 0 {
			ad.State = ChatDraftHistory
			a.chatRecovered = append(a.chatRecovered, ad)
			continue
		}
		byTurn[d.TurnID] = append(byTurn[d.TurnID], ad)
	}
	a.chatTurns = make([]ChatTurn, 0, len(turns))
	for _, t := range turns {
		ct := ChatTurn{ID: t.ID, Role: t.Role, Content: t.Content, State: t.State, Err: t.Error, Note: t.Note}
		if own := byTurn[t.ID]; len(own) > 0 {
			ct.Card = &ChatCard{State: own[0].State, Drafts: own}
		}
		a.chatTurns = append(a.chatTurns, ct)
	}
	for _, t := range a.chatTurns {
		if t.Card != nil && t.Card.State == ChatDraftPending {
			a.chatDrafts = append(a.chatDrafts, t.Card.Drafts...)
		}
	}
}

// chatDraftFrom turns a stored draft into the page's shape.
func chatDraftFrom(d store.AIChatDraft) AIDraft {
	ad := AIDraft{ID: d.ID, TurnID: d.TurnID, State: d.State, Operation: d.Operation, TargetID: d.TargetID, Explanation: d.Explanation}
	_ = json.Unmarshal(d.Proposed, &ad.Mapping)
	if d.Original != nil {
		var orig model.Mapping
		if json.Unmarshal(*d.Original, &orig) == nil {
			ad.Original = &orig
		}
	}
	if ad.Operation == "" {
		ad.Operation = "create"
	}
	ad.Problems = chatDraftProblems(ad.Mapping)
	return ad
}

// chatDraftProblems is what the full form still refuses in a draft, by
// field — the part of it the review panel does not edit (TLS paths,
// domains, upstream, proxy address, health checks). A draft that reads
// fine in the panel can still be refused here; the panel must say so and
// hand the draft to the form instead of hiding the way out. Empty when
// the draft would save as it stands.
func chatDraftProblems(m model.Mapping) map[string]string {
	form := FormFromMapping(m)
	_, errs, ok := form.Validate()
	if ok || len(errs) == 0 {
		return nil
	}
	return errs
}

// chatCardOf reads one reply's card back from the store. The caller
// holds a.mu.
func (a *App) chatCardOf(scene, session string, turnID int64) *ChatCard {
	drafts, err := a.Store.ListAIChatDrafts(scene, session)
	if err != nil {
		return nil
	}
	var card *ChatCard
	for _, d := range drafts {
		if d.TurnID != turnID {
			continue
		}
		if card == nil {
			card = &ChatCard{State: d.State}
		}
		card.Drafts = append(card.Drafts, chatDraftFrom(d))
	}
	return card
}

// cancelChatLocked ends the reply in flight, keeping what arrived. The
// caller holds a.mu.
func (a *App) cancelChatLocked() {
	if a.chatReq == nil {
		return
	}
	close(a.chatReq.stop)
	a.chatReq.cancel()
	a.chatReq = nil
}

// StopChat ends the reply on its way; the part that arrived stays on
// screen as a stopped reply and is saved with the conversation.
func (a *App) StopChat() {
	a.mu.Lock()
	a.cancelChatLocked()
	a.mu.Unlock()
	a.notify()
}

// NewChatSession opens a fresh conversation in the open scene. A reply
// still on its way is stopped and kept under the conversation it
// belonged to. Nothing happens when the open conversation is already
// empty and idle.
func (a *App) NewChatSession() {
	a.mu.Lock()
	a.ensureChatSceneLocked()
	if a.chatSession != "" && len(a.chatTurns) == 0 && len(a.chatDrafts) == 0 && len(a.chatRecovered) == 0 && !a.chatBusy {
		a.mu.Unlock()
		return
	}
	a.cancelChatLocked()
	a.pruneEmptyChatSessionLocked()
	sess, err := a.Store.CreateAIChatSession(a.chatScene, "", time.Now().UnixMilli())
	if err != nil {
		a.Log.Warn("新建 AI 对话失败: %v", err)
		a.mu.Unlock()
		return
	}
	a.chatSessions = append([]store.AIChatSession{sess}, a.chatSessions...)
	a.openChatSessionLocked(sess.ID)
	a.mu.Unlock()
	a.notify()
}

// openChatSessionLocked makes a conversation the open one. The reply
// that was on its way, if any, has been stopped by the caller; the busy
// state belonged to the conversation being left. The caller holds a.mu.
func (a *App) openChatSessionLocked(id string) {
	a.chatSession = id
	a.chatBusy, a.chatPartial, a.chatErr = false, "", ""
	a.chatDropped = 0
	a.loadChatTurnsLocked()
}

// SelectChatSession opens another conversation of the open scene,
// stopping the reply on its way first. A conversation that was never used
// is not kept once it is left.
func (a *App) SelectChatSession(id string) {
	a.mu.Lock()
	a.ensureChatSceneLocked()
	if id == a.chatSession || !a.ownsChatSessionLocked(id) {
		a.mu.Unlock()
		return
	}
	a.cancelChatLocked()
	a.pruneEmptyChatSessionLocked()
	a.openChatSessionLocked(id)
	a.mu.Unlock()
	a.notify()
}

// ownsChatSessionLocked says whether a conversation belongs to the open
// scene. The caller holds a.mu.
func (a *App) ownsChatSessionLocked(id string) bool {
	for _, s := range a.chatSessions {
		if s.ID == id {
			return true
		}
	}
	return false
}

// SendChatMessage asks the model in the background; a failure reaches
// the user as a status line.
func (a *App) SendChatMessage(text string) {
	a.runChat(func() error { return a.sendChat(text, false) })
}

// runChat runs a chat request on its own goroutine, tracked so Close
// waits for it. It is not a RunBackground action: a reply may stream for
// a minute, and applying or stopping rules must not queue behind it, nor
// must the question be dropped because another action happens to run.
func (a *App) runChat(fn func() error) {
	if !a.trackBackground() {
		return
	}
	go func() {
		defer a.bg.Done()
		if err := fn(); err != nil {
			a.setStatus(err.Error(), true)
		}
	}()
}

// RunChatSync asks the model on the calling thread (tests and the
// screenshot tool); the page uses SendChatMessage.
func (a *App) RunChatSync(text string) error {
	return a.sendChat(text, false)
}

// RetryChat asks the model again after a failed reply, from the question
// that is already on screen.
func (a *App) RetryChat() {
	_ = a.startChatInBackground(func() error { return a.regenerateChat(0, "") })
}

// RegenerateChat replaces a reply — 重新生成 — with a fresh one to the
// same question. The reply and everything after it is removed first, so
// its drafts go with it.
func (a *App) RegenerateChat(turnID int64) error {
	return a.startChatInBackground(func() error { return a.regenerateChat(turnID, "") })
}

// EditChatMessage replaces a question — 修改问题 — and asks again: the
// question's text changes in place and everything after it is removed
// and regenerated.
func (a *App) EditChatMessage(turnID int64, text string) error {
	return a.startChatInBackground(func() error { return a.regenerateChat(turnID, text) })
}

// startChatInBackground runs a retry, regenerate or edit off the page's
// thread once the conversation is idle; the request itself then streams
// in that goroutine.
func (a *App) startChatInBackground(fn func() error) error {
	a.mu.Lock()
	a.ensureChatSceneLocked()
	busy := a.chatBusy
	a.mu.Unlock()
	if busy {
		return errors.New("上一条回复还在路上")
	}
	a.runChat(fn)
	return nil
}

// regenerateChat is the shared body of retry, regenerate and edit: the
// turn named is a reply to replace (turnID) or a question to rewrite
// (turnID with text); when text is set the question keeps its row and
// loses what followed, otherwise the reply and everything after it goes.
// The last question is then asked again without being added twice.
func (a *App) regenerateChat(turnID int64, text string) error {
	if err := a.errAINotReady(); err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureChatSceneLocked()
	if a.chatBusy {
		return errors.New("上一条回复还在路上")
	}
	idx := -1
	for i, t := range a.chatTurns {
		if t.ID == turnID {
			idx = i
			break
		}
	}
	if turnID == 0 {
		// A retry: the last reply must be a failed one.
		for i := len(a.chatTurns) - 1; i >= 0; i-- {
			if a.chatTurns[i].Role == ai.RoleAssistant {
				idx = i
				break
			}
		}
		if idx < 0 || a.chatTurns[idx].State != ChatTurnFailed {
			return errors.New("没有需要重试的回复")
		}
	}
	if idx < 0 {
		return fmt.Errorf("对话消息 %d 不在当前会话里", turnID)
	}
	if text != "" {
		if a.chatTurns[idx].Role != ai.RoleUser {
			return errors.New("只能修改提问")
		}
		if err := a.Store.UpdateAIChatTurn(turnID, text); err != nil {
			return err
		}
		if err := a.Store.DeleteAIChatTurnsAfter(a.chatSession, turnID); err != nil {
			return err
		}
		a.chatTurns[idx].Content = text
		a.chatTurns = a.chatTurns[:idx+1]
	} else {
		if a.chatTurns[idx].Role != ai.RoleAssistant {
			return errors.New("只能重新生成回复")
		}
		// A retry names no turn: the failed reply found above is the one
		// to replace.
		if err := a.Store.DeleteAIChatTurnsFrom(a.chatSession, a.chatTurns[idx].ID); err != nil {
			return err
		}
		a.chatTurns = a.chatTurns[:idx]
		idx--
	}
	for idx >= 0 && a.chatTurns[idx].Role != ai.RoleUser {
		idx--
	}
	if idx < 0 {
		return errors.New("找不到要重新生成的提问")
	}
	question := a.chatTurns[idx].Content
	a.chatDrafts = nil
	a.mu.Unlock()
	err := a.sendChat(question, true)
	a.mu.Lock()
	return err
}

// sendChat asks the model: the question joins the conversation unless it
// is already there (retry, regenerate, edit), the reply streams into
// chatPartial and is saved under the conversation's own identity when
// it ends.
func (a *App) sendChat(text string, retry bool) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("消息不能为空")
	}
	if err := a.errAINotReady(); err != nil {
		return err
	}
	// The request's deadline covers the whole streamed body; the client's
	// one-shot timeout would cut a long answer short.
	ctx, cancel := context.WithTimeout(context.Background(), chatTimeout)
	a.mu.Lock()
	a.ensureChatSceneLocked()
	if a.chatBusy {
		a.mu.Unlock()
		cancel()
		return errors.New("上一条回复还在路上")
	}
	scene := a.chatScene
	if !retry {
		if a.chatSession == "" {
			sess, err := a.Store.CreateAIChatSession(scene, "", time.Now().UnixMilli())
			if err != nil {
				a.mu.Unlock()
				cancel()
				return err
			}
			a.chatSessions = append([]store.AIChatSession{sess}, a.chatSessions...)
			a.openChatSessionLocked(sess.ID)
		}
		id, err := a.Store.AddAIChatTurn(scene, a.chatSession, ai.RoleUser, text, time.Now().UnixMilli())
		if err != nil {
			a.mu.Unlock()
			cancel()
			return err
		}
		if len(a.chatTurns) == 0 {
			// A conversation is named by its first question.
			title := store.ChatTitle(text)
			if err := a.Store.RenameAIChatSession(a.chatSession, title); err == nil {
				for i := range a.chatSessions {
					if a.chatSessions[i].ID == a.chatSession {
						a.chatSessions[i].Title = title
					}
				}
			}
		}
		a.chatTurns = append(a.chatTurns, ChatTurn{ID: id, Role: ai.RoleUser, Content: text})
	}
	req := &chatRequest{gen: a.chatGen + 1, scene: scene, session: a.chatSession, stop: make(chan struct{}), cancel: cancel}
	a.chatGen = req.gen
	a.chatReq = req
	a.chatBusy, a.chatPartial, a.chatErr = true, "", ""
	a.chatStarted = time.Now()
	a.chatLastRequest = text
	turns := a.wireTurnsLocked()
	a.mu.Unlock()
	a.notify()

	reply, err := a.aiClient().WithTimeout(chatTimeout).ChatStream(ctx, turns, func(frag string) {
		a.mu.Lock()
		if a.chatReq != req {
			a.mu.Unlock()
			return
		}
		a.chatPartial += frag
		a.mu.Unlock()
		a.notify()
	})
	report := a.finishChat(req, reply, err)
	cancel()
	return report
}

// wireTurnsLocked is what the model is sent: the conversation's turns
// (a reply that never arrived says nothing), cut to the newest whole
// pairs within the configured window, behind the scene's redacted
// mapping summary. The caller holds a.mu.
func (a *App) wireTurnsLocked() []ai.ChatTurn {
	// The question is already in the conversation at this point; the
	// window starts on it only when nothing else fits.
	turns := a.chatWindowTurnsLocked(nil)
	if len(a.mappings) > 0 {
		// The summary is a redacted projection, never the mappings
		// themselves: the full struct carries ProxyHeaders, ProxyPassURL
		// and the TLS paths, and a rule's proxy_set_header may hold a
		// bearer token. Only the fields a draft has to name go out.
		summary, err := json.Marshal(mappingSummaries(a.mappings))
		if err == nil {
			turns = append([]ai.ChatTurn{{Role: ai.RoleUser, Content: "当前场景的映射摘要（仅用于识别可修改规则；字段与 id 以此为准，不要猜）：" + string(summary)}}, turns...)
		}
	}
	return turns
}

// chatWindowTurnsLocked is the conversation as the next request carries
// it: every non-empty turn, cut to the window — the configured count,
// never above the client's own cap, minus the summary's slot when a
// summary goes out, so the client never trims the summary, which leads —
// and starting on a question: the reply a cut lands after is dropped
// with its question. next is the question about to be sent, when one is.
// The caller holds a.mu.
func (a *App) chatWindowTurnsLocked(next *ai.ChatTurn) []ai.ChatTurn {
	var turns []ai.ChatTurn
	for _, t := range a.chatTurns {
		if t.Role == ai.RoleAssistant && strings.TrimSpace(t.Content) == "" {
			continue
		}
		turns = append(turns, ai.ChatTurn{Role: t.Role, Content: t.Content})
	}
	if next != nil {
		turns = append(turns, *next)
	}
	limit, _ := a.chatWindowLocked()
	if len(turns) > limit {
		turns = turns[len(turns)-limit:]
		for len(turns) > 0 && turns[0].Role != ai.RoleUser {
			turns = turns[1:]
		}
	}
	return turns
}

// finishChat saves the reply under the request's own identity — the page
// may have moved on to another conversation or scene while it was on
// its way — then mirrors it when it is still the one on screen. A reply
// that was stopped keeps the part that arrived, marked stopped; one
// that failed is kept with its reason so the page can offer a retry.
// Only a reply that ran to its end yields drafts. The error is what the
// caller reports: a stopped reply is not one.
func (a *App) finishChat(req *chatRequest, reply string, err error) error {
	stopped := false
	select {
	case <-req.stop:
		stopped = true
	default:
	}
	state, errMsg := "", ""
	switch {
	case err != nil && (stopped || errors.Is(err, context.Canceled)):
		state = ChatTurnStopped
	case err != nil:
		state = ChatTurnFailed
		errMsg = err.Error()
	}
	reply = strings.TrimSpace(reply)
	var drafts []AIDraft
	note := ""
	if state == "" {
		drafts, note = a.chatDraftsOf(req.scene, reply)
	}

	a.mu.Lock()
	turnID := int64(0)
	if reply != "" || state == ChatTurnFailed {
		if id, serr := a.Store.AddAIChatTurn(req.scene, req.session, ai.RoleAssistant, reply, time.Now().UnixMilli()); serr != nil {
			a.Log.Warn("保存 AI 回复失败: %v", serr)
		} else {
			turnID = id
			if state != "" || note != "" {
				_ = a.Store.SetAIChatTurnOutcome(id, state, errMsg, note)
			}
		}
	}
	var card *ChatCard
	if state == "" {
		if serr := a.saveChatDrafts(req.scene, req.session, turnID, drafts); serr != nil {
			a.Log.Warn("保存 AI 草稿失败: %v", serr)
		} else {
			card = a.chatCardOf(req.scene, req.session, turnID)
			drafts = nil
			if card != nil {
				drafts = card.Drafts
			}
		}
	}
	_ = a.Store.TrimAIChatTurns(req.scene, req.session, chatKeepTurns)
	now := time.Now().UnixMilli()
	if a.chatScene == req.scene {
		// The conversation was touched last by this reply, on screen or
		// not, and strictly after any conversation opened in the same
		// millisecond; the list mirrors the store's most-recent-first order.
		for _, s := range a.chatSessions {
			if s.ID != req.session && now <= s.UpdatedAt {
				now = s.UpdatedAt + 1
			}
		}
		for i := range a.chatSessions {
			if a.chatSessions[i].ID == req.session {
				a.chatSessions[i].UpdatedAt = now
			}
		}
		sort.SliceStable(a.chatSessions, func(i, j int) bool { return a.chatSessions[i].UpdatedAt > a.chatSessions[j].UpdatedAt })
	}
	_ = a.Store.TouchAIChatSession(req.session, now)
	if a.chatGen == req.gen && a.chatScene == req.scene && a.chatSession == req.session {
		a.chatReq = nil
		a.chatBusy, a.chatPartial = false, ""
		a.chatErr = errMsg
		if turnID > 0 {
			// The new set is the conversation's pending one; a reply that
			// held the earlier set keeps it as history.
			for i := range a.chatTurns {
				if c := a.chatTurns[i].Card; c != nil && c.State == ChatDraftPending {
					c.State = ChatDraftHistory
					for j := range c.Drafts {
						c.Drafts[j].State = ChatDraftHistory
					}
				}
			}
			a.chatTurns = append(a.chatTurns, ChatTurn{ID: turnID, Role: ai.RoleAssistant, Content: reply, State: state, Err: errMsg, Note: note, Card: card})
		}
		// The pending list is a copy: dropping from it in place must not
		// reshuffle the card that shows the same drafts.
		a.chatDrafts = append([]AIDraft(nil), drafts...)
		if len(a.chatTurns) > chatKeepTurns {
			a.loadChatTurnsLocked()
		}
	} else if a.chatScene == req.scene && a.chatSession == req.session {
		// The user came back to this conversation while the reply was
		// ending: what was saved is on screen again, from the store.
		a.loadChatTurnsLocked()
	}
	a.mu.Unlock()
	if err != nil && !stopped {
		a.Log.Warn("AI 对话失败: %v", err)
		return err
	}
	a.Log.Info("AI 对话回复：%d 字，%d 条草稿", len([]rune(reply)), len(drafts))
	a.notify()
	return nil
}

// chatDraftsOf sanitizes the drafts a reply carries: each goes through
// Draft.Mapping's validators, and one that cannot become a mapping is
// dropped with a note rather than shown as a card whose import could
// only fail. A reply that parsed to more drafts than the page keeps
// says the cut too.
//
// The scene is a parameter, not a.chatScene: the reply belongs to the
// scene it was asked in, which the user may have left meanwhile.
func (a *App) chatDraftsOf(scene, reply string) (drafts []AIDraft, note string) {
	parsed, overCap, explicitlyEmpty := ai.ParseChatDrafts(reply)
	var dropped []string
	for _, d := range parsed {
		m, explanation, err := d.Mapping()
		if err != nil {
			dropped = append(dropped, err.Error())
			continue
		}
		if d.Operation == "update" {
			if d.TargetID == "" {
				dropped = append(dropped, "修改草稿缺少目标规则 ID")
				continue
			}
			// Scoped to the scene the conversation belongs to: a draft may
			// only update a rule of its own scene, never one whose id it
			// guessed from another.
			original, err := a.Store.GetMappingIn(scene, d.TargetID)
			if err != nil {
				dropped = append(dropped, "目标规则已不存在，不能应用旧修改草稿")
				continue
			}
			// An update starts from the full original, not from zero values:
			// omitted fields mean "unchanged", not "clear this setting".
			// Name and ListenPort are checked with Has, not against "": the
			// parser substitutes a placeholder name and 0 would move the
			// rule off its port.
			if !d.Has("name") {
				m.Name = original.Name
			}
			if !d.Has("listenPort") {
				m.ListenPort = original.ListenPort
			}
			if !d.Has("group") {
				m.Group = original.Group
			}
			if !d.Has("serverNames") {
				m.ServerNames = original.ServerNames
			}
			if !d.Has("listenPath") {
				m.ListenPath = original.ListenPath
			}
			if !d.Has("proxyMode") {
				m.ProxyMode = original.ProxyMode
			}
			if !d.Has("extraDirectives") {
				m.ExtraDirectives = original.ExtraDirectives
			}
			m.TLSCertPath, m.TLSKeyPath = original.TLSCertPath, original.TLSKeyPath
			m.ProxyHeaders, m.ProxyPassURL = original.ProxyHeaders, original.ProxyPassURL
			m.RedirectHTTP = original.RedirectHTTP
			m.HealthCheckEnabled, m.HealthCheckIntervalSec = original.HealthCheckEnabled, original.HealthCheckIntervalSec
			m.HealthCheckTargetPath, m.HealthCheckExpectedCode = original.HealthCheckTargetPath, original.HealthCheckExpectedCode
			m.HealthStatus, m.LastCheckedAt = original.HealthStatus, original.LastCheckedAt
			if d.Enabled != nil {
				m.Enabled = *d.Enabled
			} else {
				m.Enabled = original.Enabled
			}
			m.ID = original.ID
			m.CreatedAt, m.UpdatedAt, m.SortOrder = original.CreatedAt, original.UpdatedAt, original.SortOrder
			drafts = append(drafts, AIDraft{Mapping: m, Explanation: explanation, Operation: "update", TargetID: original.ID, Original: &original, Problems: chatDraftProblems(m)})
			continue
		}
		drafts = append(drafts, AIDraft{Mapping: m, Explanation: explanation, Operation: "create", Problems: chatDraftProblems(m)})
	}
	var notes []string
	if len(dropped) > 0 {
		// Keep the validators' concrete reasons beside usable cards too; a
		// count alone does not tell the user what to ask the model to fix.
		notes = append(notes, fmt.Sprintf("已丢弃 %d 条不完整的草稿：%s", len(dropped), strings.Join(dropped, "；")))
	}
	if explicitlyEmpty {
		notes = append(notes, "没有可用草稿，可继续描述服务、上游地址和端口")
	}
	if overCap {
		notes = append(notes, "草稿仅保留前 5 条")
	}
	return drafts, strings.Join(notes, "；")
}

// saveChatDrafts stores a reply's drafts as the conversation's pending
// set; the reply's own earlier set is replaced. The caller holds a.mu.
func (a *App) saveChatDrafts(scene, session string, turnID int64, drafts []AIDraft) error {
	saved := make([]store.AIChatDraft, 0, len(drafts))
	for _, d := range drafts {
		proposed, err := json.Marshal(d.Mapping)
		if err != nil {
			return fmt.Errorf("编码草稿「%s」: %w", d.Mapping.Name, err)
		}
		var original *json.RawMessage
		if d.Original != nil {
			raw, err := json.Marshal(*d.Original)
			if err != nil {
				return fmt.Errorf("编码原规则「%s」: %w", d.Original.Name, err)
			}
			original = (*json.RawMessage)(&raw)
		}
		saved = append(saved, store.AIChatDraft{SessionID: session, WorkspaceID: scene, TurnID: turnID, Operation: d.Operation, TargetID: d.TargetID, Original: original, Proposed: proposed, Explanation: d.Explanation})
	}
	return a.Store.SaveAIChatDrafts(scene, session, turnID, saved)
}

// syncChatCardLocked rebuilds the card that holds draftID from what is
// still pending, so a card emptied by the user says so. The caller
// holds a.mu.
func (a *App) syncChatCardLocked(draftID int64) {
	for i := range a.chatTurns {
		card := a.chatTurns[i].Card
		if card == nil {
			continue
		}
		holds := false
		for _, d := range card.Drafts {
			if d.ID == draftID {
				holds = true
			}
		}
		if !holds {
			continue
		}
		var keep []AIDraft
		for _, d := range a.chatDrafts {
			if d.TurnID == card.Drafts[0].TurnID {
				keep = append(keep, d)
			}
		}
		if len(keep) == 0 {
			a.chatTurns[i].Card = &ChatCard{State: ChatDraftDropped}
			a.chatDropped = a.chatTurns[i].ID
			return
		}
		a.chatTurns[i].Card = &ChatCard{State: ChatDraftPending, Drafts: keep}
		return
	}
}

// DropChatDraftByID drops one draft for good: a pending one, one kept as
// history on an earlier reply, or one recovered from before conversations
// existed. An imported card stays — it is the record of a write.
func (a *App) DropChatDraftByID(id int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureChatSceneLocked()
	for _, d := range a.chatDrafts {
		if d.ID != id {
			continue
		}
		if err := a.Store.DeleteAIChatDraft(id); err != nil {
			return err
		}
		// A fresh list, not an in-place splice: the card on the reply may
		// share the slice's backing array.
		next := make([]AIDraft, 0, len(a.chatDrafts)-1)
		for _, d := range a.chatDrafts {
			if d.ID != id {
				next = append(next, d)
			}
		}
		a.chatDrafts = next
		a.syncChatCardLocked(id)
		a.mu.Unlock()
		a.notify()
		a.mu.Lock()
		return nil
	}
	if a.dropKeptChatDraftLocked(id) {
		return nil
	}
	return errors.New("只能丢弃待审或历史草稿；已导入的草稿是写入记录，不能删除")
}

// dropKeptChatDraftLocked removes a non-pending draft (history on a reply,
// or recovered) from the store and from the page's state. It reports
// whether the draft was one of those. The caller holds a.mu.
func (a *App) dropKeptChatDraftLocked(id int64) bool {
	kept := false
	for _, t := range a.chatTurns {
		if t.Card != nil && t.Card.State == ChatDraftHistory {
			for _, d := range t.Card.Drafts {
				if d.ID == id {
					kept = true
				}
			}
		}
	}
	for _, d := range a.chatRecovered {
		if d.ID == id {
			kept = true
		}
	}
	if !kept {
		return false
	}
	if err := a.Store.DeleteAIChatDraft(id); err != nil {
		a.Log.Warn("丢弃历史草稿失败: %v", err)
		return false
	}
	for i := range a.chatTurns {
		card := a.chatTurns[i].Card
		if card == nil || card.State != ChatDraftHistory {
			continue
		}
		var stay []AIDraft
		for _, d := range card.Drafts {
			if d.ID != id {
				stay = append(stay, d)
			}
		}
		if len(stay) == len(card.Drafts) {
			continue
		}
		if len(stay) == 0 {
			a.chatTurns[i].Card = &ChatCard{State: ChatDraftDropped}
			a.chatDropped = a.chatTurns[i].ID
		} else {
			a.chatTurns[i].Card = &ChatCard{State: ChatDraftHistory, Drafts: stay}
		}
	}
	recovered := make([]AIDraft, 0, len(a.chatRecovered))
	for _, d := range a.chatRecovered {
		if d.ID != id {
			recovered = append(recovered, d)
		}
	}
	a.chatRecovered = recovered
	a.mu.Unlock()
	a.notify()
	a.mu.Lock()
	return true
}

// DropAllChatDrafts drops the whole pending set.
func (a *App) DropAllChatDrafts() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureChatSceneLocked()
	for _, d := range a.chatDrafts {
		if err := a.Store.DeleteAIChatDraft(d.ID); err != nil {
			return err
		}
	}
	last := int64(0)
	for _, d := range a.chatDrafts {
		last = d.ID
	}
	a.chatDrafts = nil
	if last != 0 {
		a.syncChatCardLocked(last)
	}
	a.mu.Unlock()
	a.notify()
	a.mu.Lock()
	return nil
}

// UpdateChatDraft edits a pending draft's name, listen port and target
// the way the review panel does, checked with the mapping form's own
// rules. The panel's own fields must all pass before anything is written;
// the rest of the rule is then checked the way saving the form would, and
// whatever it still lacks (TLS paths, domains, upstream, …) comes back
// under the form's keys — shown, never a reason to drop the edit.
func (a *App) UpdateChatDraft(id int64, name string, listenPort int, target string) (map[string]string, error) {
	a.mu.Lock()
	a.ensureChatSceneLocked()
	var d AIDraft
	found := false
	for _, p := range a.chatDrafts {
		if p.ID == id {
			d, found = p, true
			break
		}
	}
	if !found {
		a.mu.Unlock()
		return nil, errors.New("只能修改待审草稿，历史草稿仅供回看")
	}
	a.mu.Unlock()

	errs := map[string]string{}
	name = strings.TrimSpace(name)
	if name == "" {
		errs["Name"] = "请填写名称"
	}
	// A blank port is the protocol's own default (443/80) the way the form
	// has it; a stream rule cannot do without one.
	switch {
	case listenPort == 0 && d.Mapping.Protocol != model.HTTP && d.Mapping.Protocol != model.HTTPS:
		errs["ListenPort"] = "请填写监听端口"
	case listenPort < 0 || listenPort > 65535:
		errs["ListenPort"] = "端口应为 1-65535"
	}
	host, portText, err := net.SplitHostPort(strings.TrimSpace(target))
	upstreamPort := 0
	if err != nil {
		errs["Target"] = "目标地址需为 主机:端口，例如 10.0.0.12:3306"
	} else if upstreamPort, err = strconv.Atoi(portText); err != nil || upstreamPort < 1 || upstreamPort > 65535 || strings.TrimSpace(host) == "" {
		errs["Target"] = "目标地址需为 主机:端口，例如 10.0.0.12:3306"
	}
	if len(errs) > 0 {
		return errs, nil
	}
	m := d.Mapping
	m.Name, m.ListenPort, m.UpstreamHost, m.UpstreamPort = name, listenPort, strings.TrimSpace(host), upstreamPort
	// The panel's fields are valid, so they are kept. What the full form
	// still refuses in the rest of the rule is reported, not hidden — and
	// the edit is not thrown away because of it.
	problems := chatDraftProblems(m)
	if len(problems) == 0 {
		form := FormFromMapping(m)
		validated, _, _ := form.Validate()
		enabled := m.Enabled
		m = validated
		m.Enabled = enabled
	}
	m.ID, m.CreatedAt, m.UpdatedAt, m.SortOrder = d.Mapping.ID, d.Mapping.CreatedAt, d.Mapping.UpdatedAt, d.Mapping.SortOrder

	a.mu.Lock()
	defer a.mu.Unlock()
	for i, p := range a.chatDrafts {
		if p.ID != id {
			continue
		}
		proposed, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		// An edit changes the proposal only: the original the import
		// compares against stays the one the reply was checked with.
		var original *json.RawMessage
		if p.Original != nil {
			raw, err := json.Marshal(*p.Original)
			if err != nil {
				return nil, err
			}
			original = (*json.RawMessage)(&raw)
		}
		if err := a.Store.UpdateAIChatDraft(store.AIChatDraft{ID: id, SessionID: a.chatSession, TurnID: p.TurnID, Operation: p.Operation, TargetID: p.TargetID, Original: original, Proposed: proposed, Explanation: p.Explanation}); err != nil {
			return nil, err
		}
		p.Mapping, p.Problems = m, problems
		a.chatDrafts[i] = p
		for j := range a.chatTurns {
			card := a.chatTurns[j].Card
			if card == nil {
				continue
			}
			for k, cd := range card.Drafts {
				if cd.ID == id {
					card.Drafts[k].Mapping, card.Drafts[k].Problems = m, problems
				}
			}
		}
		a.mu.Unlock()
		a.notify()
		a.mu.Lock()
		return problems, nil
	}
	return nil, errors.New("只能修改待审草稿，历史草稿仅供回看")
}

// ImportChatDrafts writes the pending set into the scene through the
// store's own mapping checks — the same ones the form goes through —
// and marks the set imported. Nothing is applied: that stays with
// 「应用配置」.
func (a *App) ImportChatDrafts() error {
	a.mu.Lock()
	a.ensureChatSceneLocked()
	drafts := append([]AIDraft(nil), a.chatDrafts...)
	scene, session := a.chatScene, a.chatSession
	a.mu.Unlock()
	if len(drafts) == 0 {
		return fmt.Errorf("没有可导入的草稿")
	}
	if scene == "" || a.chatScene != scene {
		return fmt.Errorf("场景已切换，请在新场景重新生成草稿")
	}

	// A draft is held to what saving the form would require — all of it,
	// not only the fields the review panel edits. One that still lacks TLS
	// paths, a domain or an upstream is refused by name with the reason,
	// and the way out is the form, where the whole rule can be finished.
	var incomplete []string
	for _, d := range drafts {
		if problems := chatDraftProblems(d.Mapping); len(problems) > 0 {
			keys := make([]string, 0, len(problems))
			for k := range problems {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			reasons := make([]string, 0, len(keys))
			for _, k := range keys {
				reasons = append(reasons, problems[k])
			}
			incomplete = append(incomplete, fmt.Sprintf("「%s」还不能导入：%s", d.Mapping.Name, strings.Join(reasons, "，")))
		}
	}
	if len(incomplete) > 0 {
		return fmt.Errorf("%s；在审阅面板点「填入表单」补全后再保存", strings.Join(incomplete, "；"))
	}

	var conflicts []string
	seen := make(map[int]bool, len(drafts))
	for _, d := range drafts {
		m := d.Mapping
		if m.ListenPort == 0 {
			continue // left to the protocol's default, the form's own rule
		}
		if seen[m.ListenPort] {
			conflicts = append(conflicts, fmt.Sprintf("「%s」与其它草稿都要监听 %d", m.Name, m.ListenPort))
			continue
		}
		seen[m.ListenPort] = true
		exclude := ""
		if d.Operation == "update" {
			exclude = d.TargetID
		}
		if why, _ := a.probeListenPort(m.ListenPort, m.Protocol, exclude); why != "" {
			conflicts = append(conflicts, fmt.Sprintf("「%s」（监听 %d）：%s", m.Name, m.ListenPort, why))
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("有 %d 条草稿的监听端口不可用，本次都不写入：%s", len(conflicts), strings.Join(conflicts, "；"))
	}

	for _, d := range drafts {
		if d.Operation != "update" {
			continue
		}
		if d.Original == nil || d.TargetID == "" {
			return fmt.Errorf("「%s」缺少原规则版本，不能修改", d.Mapping.Name)
		}
		// Scoped to the scene: an id from another scene is not a rule this
		// conversation may rewrite, even though the id exists.
		current, err := a.Store.GetMappingIn(scene, d.TargetID)
		if err != nil {
			return fmt.Errorf("「%s」的原规则已不存在，请重新生成草稿", d.Mapping.Name)
		}
		if current.UpdatedAt != d.Original.UpdatedAt {
			return fmt.Errorf("「%s」已在对话后被修改，请重新生成草稿，避免覆盖你的改动", d.Mapping.Name)
		}
	}

	for _, d := range drafts {
		if d.Operation == "update" {
			if err := a.Store.UpdateMappingIfUnchanged(d.Mapping, *d.Original); err != nil {
				return fmt.Errorf("「%s」写入冲突：%w", d.Mapping.Name, err)
			}
			a.Log.Info("AI 对话修改映射「%s」", d.Mapping.Name)
			continue
		}
		if _, err := a.Store.CreateMapping(scene, d.Mapping); err != nil {
			return err
		}
		a.Log.Info("AI 对话导入映射「%s」", d.Mapping.Name)
	}
	a.mu.Lock()
	_ = a.Store.MarkAIChatDraftsImported(scene, session)
	a.chatDrafts = nil
	for i := range a.chatTurns {
		card := a.chatTurns[i].Card
		if card == nil || card.State != ChatDraftPending {
			continue
		}
		card.State = ChatDraftImported
		for j := range card.Drafts {
			card.Drafts[j].State = ChatDraftImported
		}
	}
	a.mu.Unlock()
	a.setStatus(fmt.Sprintf("已写入 %d 条草稿，点“应用配置”后生效", len(drafts)), false)
	a.markDirty()
	a.notify()
	return nil
}

// ClearChat empties the open conversation — its turns and drafts — and
// nothing else; imported mappings, other conversations and other scenes
// keep what they have.
func (a *App) ClearChat() error {
	a.mu.Lock()
	a.ensureChatSceneLocked()
	if a.chatBusy {
		a.mu.Unlock()
		return errors.New("回复还在生成，先停止再清空")
	}
	if a.chatSession == "" {
		a.mu.Unlock()
		return nil
	}
	if err := a.Store.ClearAIChatTurns(a.chatScene, a.chatSession); err != nil {
		a.mu.Unlock()
		return err
	}
	if err := a.Store.ClearAIChatDrafts(a.chatScene, a.chatSession); err != nil {
		a.mu.Unlock()
		return err
	}
	a.chatTurns, a.chatDrafts, a.chatPartial, a.chatErr, a.chatDropped = nil, nil, "", "", 0
	a.mu.Unlock()
	a.notify()
	return nil
}
