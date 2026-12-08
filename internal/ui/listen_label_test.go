package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/paths"
)

// listenApp：建在一次性数据目录上、不用钥匙串的 App。
func listenApp(t *testing.T) *appt.App {
	t.Helper()
	t.Setenv("JUMPBOARD_NO_KEYCHAIN", "1")
	t.Setenv("JUMPBOARD_DATA_ROOT", t.TempDir())
	p, err := paths.Resolve()
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	a, err := appt.New(p)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	t.Cleanup(a.Close)
	return a
}

// countText：text 在这一帧上出现了几次。
func countText(texts []string, text string) int {
	n := 0
	for _, s := range texts {
		if s == text {
			n++
		}
	}
	return n
}

// TestRowsAndDraftCardsSayWhatTheLabelSays 对每种规则各画一条真实的表格行、草稿卡片
// 和审阅面板，核对它们说的话与标签一致：没有端口的 TCP 规则照实说明、不是一个
// 可复制的地址；留空的 Web 规则显示默认端口和标记；显式端口只显示端口本身。
func TestRowsAndDraftCardsSayWhatTheLabelSays(t *testing.T) {
	a := listenApp(t)
	rules := []model.Mapping{
		{Name: "没端口的库", Protocol: model.TCP, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 3306},
		{Name: "默认站", Protocol: model.HTTP, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 8080},
		{Name: "默认加密站", Protocol: model.HTTPS, Enabled: true, ServerNames: "sec.example.com", UpstreamHost: "10.0.0.9", UpstreamPort: 8443},
		{Name: "自选端口站", Protocol: model.HTTP, Enabled: true, ListenPort: 18080, UpstreamHost: "10.0.0.9", UpstreamPort: 8080},
	}
	for i := range rules {
		created, err := a.Store.CreateMapping(a.ActiveWorkspace(), rules[i])
		if err != nil {
			t.Fatal(err)
		}
		rules[i] = created
	}
	view := NewViewForTest(a)

	// 表格读的是应用上一轮载入的内容，保存之后也一样。
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}

	// 表格行。
	rows := ui.NewTester(view.Draw, 1280, 800)
	for i := 0; i < 5 && !rows.HasText("自选端口站"); i++ {
		rows.Frame()
	}
	if !rows.HasText("自选端口站") {
		t.Fatalf("the table does not show the rules: %q", rows.Texts())
	}
	// 测试器用控件的无障碍 Label 顶替可见文本，地址 chip 因此显示成它带的复制标签；
	// 它写的字到下面的卡片和面板里再核对，那里是纯文本。
	texts := rows.Texts()
	for text, want := range map[string]int{
		"未设置端口":      1,
		"（默认）":       2,
		"复制地址-默认站":   1,
		"复制地址-默认加密站": 1,
		"复制地址-自选端口站": 1,
	} {
		if got := countText(texts, text); got != want {
			t.Errorf("the table shows %q %d times, want %d:\n %q", text, got, want, texts)
		}
	}
	if _, ok := rows.Find("复制地址-没端口的库"); ok {
		t.Error("a rule without a port is drawn as an address to copy")
	}
	if _, ok := rows.Find("复制地址-默认站"); !ok {
		t.Error("a blank web port should still be an address to copy")
	}

	// 草稿卡片。
	tk := TokensFor(appt.ThemeLight, false)
	drafts := make([]appt.AIDraft, len(rules))
	for i := range rules {
		drafts[i] = appt.AIDraft{ID: int64(i + 1), Mapping: rules[i]}
	}
	card := ui.NewTester(func(c *ui.Context) {
		view.chatCardBody(c, tk, "草稿", "", ui.Color{}, ui.Color{}, drafts, "", "", nil)
	}, 900, 900)
	card.Frame()
	cardTexts := strings.Join(card.Texts(), "\n")
	for _, want := range []string{"未设置端口", "127.0.0.1:80（默认）", "sec.example.com:443（默认）", "127.0.0.1:18080"} {
		if !strings.Contains(cardTexts, want) {
			t.Errorf("the draft card does not say %q:\n %q", want, cardTexts)
		}
	}
	if strings.Contains(cardTexts, "127.0.0.1:18080（默认）") {
		t.Errorf("an explicit port should carry no marker on the card:\n %q", cardTexts)
	}
	for i := range rules {
		if want := listenAddress(rules[i]); countText(card.Texts(), want) != 1 {
			t.Errorf("the draft card of %q should show %q once:\n %q", rules[i].Name, want, cardTexts)
		}
	}

	// 审阅面板。
	for i, want := range []string{"未设置端口", "127.0.0.1:80（默认）", "sec.example.com:443（默认）", "127.0.0.1:18080 → 10.0.0.9:8080"} {
		review := ui.NewTester(func(c *ui.Context) {
			view.chatReviewDraft(c, tk, drafts[i], true)
		}, 900, 500)
		review.Frame()
		if !review.HasText(want) {
			t.Errorf("the review panel of %q does not say %q:\n %q", rules[i].Name, want, review.Texts())
		}
		if i == 3 && review.HasText("18080（默认）") {
			t.Errorf("an explicit port should carry no marker in the review panel:\n %q", review.Texts())
		}
		if want := listenAddress(rules[i]); countText(review.Texts(), want) != 1 {
			t.Errorf("the review panel of %q should show %q once:\n %q", rules[i].Name, want, review.Texts())
		}
	}

	// 详情弹层里的那一行。
	for i, want := range []string{
		"未设置端口 → 10.0.0.9:3306",
		"127.0.0.1:80（默认） → 10.0.0.9:8080",
		"127.0.0.1:443（默认） → 10.0.0.9:8443",
		"127.0.0.1:18080 → 10.0.0.9:8080",
	} {
		if got := forwardLine(rules[i]); got != want {
			t.Errorf("forwardLine = %q, want %q", got, want)
		}
	}
}
