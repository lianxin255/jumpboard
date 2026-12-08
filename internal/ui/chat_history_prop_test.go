package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/ai"
	"github.com/lianxin255/jumpboard/internal/appt"
)

// TestPropHistoricalBubblesExplainTheirOwnTurn 守的是 49acf12：
// 那之前每个只有草稿的历史气泡都写死「（这条回复只有配置草稿，见下方预览）」，
// 而且每条历史气泡画的是最新一轮的草稿预览——第 n 轮的气泡里会出现第 m 轮的
// 服务名和端口。现在正文只用本轮的 turn.Content，卡片只在 turn.Card != nil 时画，
// 说明只画 turn.Note。
func TestPropHistoricalBubblesExplainTheirOwnTurn(t *testing.T) {
	var kindSeen [4]int
	historical, sixDrafts := 0, 0
	rapid.Check(t, func(t *rapid.T) {
		a := a3App(t)
		fake := &a1ChatFake{status: 200}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		if err := a.SetAI(srv.URL, "test-model"); err != nil {
			t.Fatalf("配置假 AI 服务：%v", err)
		}
		rounds := rapid.IntRange(2, 5).Draw(t, "rounds")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1500).Draw(t, "height")
		dark := rapid.Bool().Draw(t, "dark")

		// 每轮的回复种类、服务名和端口区间都按轮分开：第 i 轮叫 svc{i}-{j}，
		// 监听端口 20000+50i+j，所以别的轮的标记不会是这一轮的子串。
		rs := make([]a1Round, rounds)
		for i := range rs {
			r := a1Round{kind: rapid.IntRange(0, 3).Draw(t, fmt.Sprintf("kind%d", i))}
			base := 20000 + 50*i
			port := func(j int) string { return fmt.Sprint(base + j) }
			name := func(j int) string { return fmt.Sprintf("svc%d-%d", i, j) }
			var reply string
			switch r.kind {
			case 0:
				r.drafts = rapid.IntRange(1, 6).Draw(t, fmt.Sprintf("drafts%d", i))
				items := make([]string, r.drafts)
				for j := range items {
					items[j] = a1DraftJSON(name(j), base+j, "192.168.1.10")
				}
				reply = "```json\n{\"drafts\":[" + strings.Join(items, ",") + "]}\n```"
				for j := 0; j < r.drafts; j++ {
					r.names = append(r.names, name(j))
					r.ports = append(r.ports, port(j))
				}
			case 1:
				n := rapid.IntRange(1, 3).Draw(t, fmt.Sprintf("drafts%d", i))
				items := make([]string, n)
				for j := range items {
					// 没有上游地址的草稿会被丢弃
					items[j] = a1DraftJSON(name(j), base+j, "")
					r.names = append(r.names, name(j))
					r.ports = append(r.ports, port(j))
				}
				reply = "```json\n{\"drafts\":[" + strings.Join(items, ",") + "]}\n```"
				r.drafts = n
			case 2:
				reply = `{"drafts":[]}`
			default:
				r.names, r.ports = []string{name(0)}, []string{port(0)}
				reply = fmt.Sprintf("本轮只说 %s，监听端口 %s，没有草稿。", name(0), port(0))
			}
			rs[i] = r
			fake.setReply(reply)
			if err := a.RunChatSync(fmt.Sprintf("第 %d 轮", i)); err != nil {
				t.Fatalf("第 %d 轮（%dx%d）对话：%v", i, width, height, err)
			}
		}
		view := a.AIChatView()
		if len(view.Turns) != 2*rounds {
			t.Fatalf("应有 %d 个回合，实际 %d（%v）", 2*rounds, len(view.Turns), a3TurnShape(view.Turns))
		}
		choice := appt.ThemeLight
		if dark {
			choice = appt.ThemeDark
		}
		a.SetTheme(choice)
		v := NewViewForTest(a)
		for idx, turn := range view.Turns {
			if turn.Role != ai.RoleUser {
				continue
			}
			i := idx / 2
			reply := view.Turns[idx+1]
			r := rs[i]
			where := fmt.Sprintf("第 %d 轮（种类 %d，%dx%d，主题 %v）", i, r.kind, width, height, choice)
			// 单独把这一轮的气泡画满整个窗口，列表的虚拟滚动不会把别的行混进来；
			// 传进去的是完整对话视图，所以「拿到最新一轮的草稿」这类错误逃不掉。
			tt := ui.NewTester(func(c *ui.Context) {
				tk := TokensFor(a.Theme(), c.Theme().Dark)
				c.SetTheme(theme(tk))
				v.chatRow(c, tk, view, chatTurnView{ChatTurn: reply})
			}, width, height)
			tt.SetDark(dark)
			tt.Frame()
			shown := strings.Join(tt.Texts(), "\n")

			// 主断言：别的轮的服务名和端口一个都不出现。
			for m := range rs {
				if m == i {
					continue
				}
				for _, marker := range append(append([]string{}, rs[m].names...), rs[m].ports...) {
					if strings.Contains(shown, marker) {
						t.Fatalf("%s 的气泡里出现了第 %d 轮的 %q：%q", where, m, marker, a3OneLine(shown))
					}
				}
			}
			// 这一条也要说出自己这一轮的事，不能是一张白纸。
			a1AssertOwnTurn(t, r, shown, where)
			if strings.Contains(shown, "见下方预览") {
				t.Fatalf("%s 的气泡还在让人去看别处的预览：%q", where, a3OneLine(shown))
			}
			entries := a1DraftEntries(tt)
			// 每条新回复都会把此前的待审草稿降为历史（internal/appt/ai_chat.go:774），
			// 所以只有最后一轮可能还是待审。
			pending := r.kind == 0 && i == rounds-1
			switch {
			case pending:
				// 最新一轮有待审草稿时才有入口
				if reply.Card == nil || reply.Card.State != appt.ChatDraftPending {
					t.Fatalf("%s 应该是待审草稿，实际卡片 %s", where, a1CardShape(reply.Card))
				}
				if len(entries) != 1 || entries[0] != "审阅草稿" {
					t.Fatalf("%s 的入口应是「审阅草稿」，实际 %q", where, entries)
				}
			case r.kind == 0:
				historical++
				if reply.Card == nil || reply.Card.State != appt.ChatDraftHistory {
					t.Fatalf("%s 已被后面的回复盖过，应该是历史草稿，实际卡片 %s", where, a1CardShape(reply.Card))
				}
				if len(entries) != 0 {
					t.Fatalf("%s 是历史气泡，不该有草稿入口，实际 %q", where, entries)
				}
			case len(entries) != 0:
				t.Fatalf("%s 没有草稿卡片，不该有草稿入口，实际 %q", where, entries)
			}
			if r.kind == 0 && r.drafts == 6 {
				sixDrafts++
			}
			kindSeen[r.kind]++
		}

		// 真实的对话页也要成立：没有「见下方预览」这种把人支走的说明。
		a.SetPage(appt.PageAIChat)
		tt := ui.NewTester(v.Draw, width, height)
		tt.SetDark(dark)
		tt.Frame()
		if tt.HasText("见下方预览") {
			t.Fatalf("对话页（%dx%d，主题 %v）出现了「见下方预览」：%q", width, height, choice, a3OneLine(strings.Join(tt.Texts(), "\n")))
		}
		if !tt.HasText("JumpBoard 助手") {
			t.Fatalf("对话页（%dx%d，主题 %v）没有画出对话：%q", width, height, choice, a3OneLine(strings.Join(tt.Texts(), "\n")))
		}
	})
	for k, n := range kindSeen {
		if n == 0 {
			t.Fatalf("空洞：回复种类 %d 一次都没出现", k)
		}
	}
	if historical == 0 {
		t.Fatal("空洞：没有出现过后来的回复盖过草稿的历史气泡")
	}
	t.Logf("种类出现次数 %v，历史气泡 %d 次，六条草稿 %d 次", kindSeen, historical, sixDrafts)
}

// a1AssertOwnTurn 检查第 r 轮的气泡确实说了自己这一轮的事。
func a1AssertOwnTurn(t *rapid.T, r a1Round, shown, where string) {
	t.Helper()
	for _, marker := range append(append([]string{}, r.names...), r.ports...) {
		if r.kind == 1 && strings.Contains(shown, marker) {
			// 丢弃的草稿不该再被画出来
			t.Fatalf("%s 画出了已丢弃的草稿 %q：%q", where, marker, a3OneLine(shown))
		}
	}
	switch r.kind {
	case 0:
		// 超过上限的那一条不画
		for j, marker := range r.names {
			if j < 5 && !strings.Contains(shown, marker) {
				t.Fatalf("%s 的气泡里没有自己这一轮的 %q：%q", where, marker, a3OneLine(shown))
			}
			if j >= 5 && strings.Contains(shown, marker) {
				t.Fatalf("%s 画出了超出上限的草稿 %q：%q", where, marker, a3OneLine(shown))
			}
		}
		if !strings.Contains(shown, "（这条回复只有配置草稿）") {
			t.Fatalf("%s 的气泡没有说明这条回复只有草稿：%q", where, a3OneLine(shown))
		}
	case 1:
		if !strings.Contains(shown, fmt.Sprintf("已丢弃 %d 条不完整的草稿", r.drafts)) {
			t.Fatalf("%s 的气泡没有说明丢弃了 %d 条草稿：%q", where, r.drafts, a3OneLine(shown))
		}
	case 2:
		if !strings.Contains(shown, "没有可用草稿") {
			t.Fatalf("%s 的气泡没有说明模型没给草稿：%q", where, a3OneLine(shown))
		}
	default:
		if !strings.Contains(shown, r.names[0]) || !strings.Contains(shown, r.ports[0]) {
			t.Fatalf("%s 的纯文字回复不见了：%q", where, a3OneLine(shown))
		}
	}
}

// a1Round 是一轮生成出来的回复：种类、这一轮的服务名与端口、草稿条数。
// kind：0 可用草稿 1–6 条；1 全是坏草稿；2 显式空；3 纯文字。
type a1Round struct {
	kind   int
	drafts int
	names  []string
	ports  []string
}

// a1DraftEntries 返回气泡上与草稿有关的入口按钮名。
func a1DraftEntries(tt *ui.Tester) []string {
	var names []string
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (info.Name == "审阅草稿" || info.Name == "查看草稿") {
			names = append(names, info.Name)
		}
	}
	return names
}

// a1CardShape 把卡片状态写成一个词，报错用。
func a1CardShape(card *appt.ChatCard) string {
	if card == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%s/%d 条", card.State, len(card.Drafts))
}

// a3TurnShape 把回合的角色序列写出来，报错用。
func a3TurnShape(turns []appt.ChatTurn) string {
	parts := make([]string, len(turns))
	for i, turn := range turns {
		parts[i] = fmt.Sprintf("%d:%s", turn.ID, turn.Role)
	}
	return strings.Join(parts, " ")
}

func a1DraftJSON(name string, port int, host string) string {
	return fmt.Sprintf(`{"name":%q,"protocol":"tcp","listenPort":%d,"upstreamHost":%q,"upstreamPort":80,"explanation":"e"}`, name, port, host)
}

// a1ChatFake 是每次回同一段回复的假 OpenAI 服务；回复可以在两轮之间换。
type a1ChatFake struct {
	mu     sync.Mutex
	reply  string
	status int
}

func (f *a1ChatFake) setReply(reply string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply = reply
}

func (f *a1ChatFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	reply, status := f.reply, f.status
	f.mu.Unlock()
	body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, string(body))
}
