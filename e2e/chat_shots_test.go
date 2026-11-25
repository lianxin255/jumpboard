package e2e

// The chat page's screenshots, for the before/after comparison the design
// review wants under one script. The test writes PNGs only when
// JUMPBOARD_CHAT_SHOTS_DIR names a directory, so the ordinary suite never
// touches the filesystem beyond its own temp dirs; the before shots come
// from the baseline commit and the after shots from the same test on the
// new page, with the same steps and sizes.
//
// The steps use the labels both layouts keep — the nav item, the field's
// accessible label and the send button — so the script itself does not
// change between the two runs.

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAIChatScreenshots(t *testing.T) {
	dir := os.Getenv("JUMPBOARD_CHAT_SHOTS_DIR")
	if dir == "" {
		t.Skip("JUMPBOARD_CHAT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shot := func(name string, tt *ui.Tester) {
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	a := testApp(t)
	srv := fakeOpenAI(t, chatReply())
	a.SetAI(srv.URL, "test-model")

	// Desktop, light: the conversation with a reply that carries drafts.
	tt := tester(t, a, 1280, 800)
	tt.SetDark(false)
	tt.Click("AI 对话")
	fillField(t, tt, "消息", "把内网 MySQL 和 Redis 分别暴露到 19105/19106")
	tt.Click("发送")
	waitFor(t, tt, "the reply", func() bool { return tt.HasText("两条映射如下") })
	shot("chat-desktop-light.png", tt)
	tt.SetDark(true)
	shot("chat-desktop-dark.png", tt)

	// Drafts reviewed on demand: the panel floats over the messages, the
	// composer keeps its place.
	tt.SetDark(false)
	tt.Click("审阅草稿")
	waitFor(t, tt, "the review panel", func() bool { return tt.HasText("导入 2 条") })
	shot("chat-review-light.png", tt)
	tt.Click("收起草稿面板")

	// The window's minimum: 960×640 is the narrowest the product can be;
	// there the conversation list lives behind the panel-left button.
	tt.SetSize(960, 640)
	tt.SetDark(false)
	shot("chat-narrow.png", tt)
	tt.Click("展开对话列表")
	waitFor(t, tt, "the conversation overlay", func() bool { return tt.HasText("历史按场景隔离，仅保存在本机") })
	shot("chat-narrow-conversations.png", tt)
}
