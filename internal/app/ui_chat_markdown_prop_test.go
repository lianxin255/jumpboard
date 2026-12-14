package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/ai"
)

// 2ac93fe：已经收齐的历史正文立即显示，正在接收的正文逐步显示。
// 两者内容相同也必须分别保留各自的显示状态。
func FuzzChatMarkdownReveal(f *testing.F) {
	for _, same := range []bool{false, true} {
		for _, size := range []uint8{0, 31, 127, 255} {
			f.Add(size, same)
		}
	}
	f.Fuzz(func(t *testing.T, size uint8, same bool) {
		const end = "ReplyEndMarker"
		partial := "Start " + strings.Repeat("word ", 32+int(size)) + "**" + end
		history := "Stored reply"
		if same {
			history = partial
		}
		v := &View{}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				v.chatMsgs(c, Light(), ChatView{
					Turns:   []ChatTurn{{ID: 1, Role: ai.RoleAssistant, Content: history}},
					Partial: partial, Streaming: true, Busy: true,
				})
			})
		}, 1100, 1500)
		// 按聊天列表的渲染顺序分别读两行；合计末尾数量会漏掉两行显示状态互换。
		replyBodies := func() (string, string) {
			t.Helper()
			rows := strings.Split(strings.Join(tt.Texts(), "\n"), "JumpBoard 助手")
			if len(rows) != 3 {
				t.Fatalf("期望两条助手回复，画面文字为 %q", tt.Texts())
			}
			return rows[1], rows[2]
		}
		tt.Frame()
		stored, live := replyBodies()
		storedEnd := history
		if same {
			storedEnd = end
		}
		if !strings.Contains(stored, storedEnd) || strings.Contains(live, end) {
			t.Fatalf("首帧应完整显示历史回复，逐步显示新回复：历史 %q，新回复 %q", stored, live)
		}
		for i := 0; i < 100 && !strings.Contains(live, end); i++ {
			tt.Advance(25 * time.Millisecond)
			tt.Frame()
			stored, live = replyBodies()
			if !strings.Contains(stored, storedEnd) {
				t.Fatal("新回复显示期间，历史回复的末尾消失")
			}
		}
		if !strings.Contains(live, end) {
			t.Fatal("推进显示后，新回复仍缺少末尾")
		}
	})
}
