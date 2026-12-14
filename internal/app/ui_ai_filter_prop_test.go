package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// 守的是 b0bbae6：AI 筛选失败后，结果行只画一句红字，没有「清除筛选」——
// 失败已经把筛选清掉了，可这条失败提示没有入口收场。现在失败行上带按钮：
// 点它，失败提示退掉、筛选状态全空，表格照旧列出全部映射。
func TestPropAIFilterFailureCanBeCleared(t *testing.T) {
	for kind := range 7 {
		fail := rapid.Custom(func(t *rapid.T) a3FilterFailure { return a3FilterFailureGen(t, kind) }).Example(42)
		t.Run(fail.name, func(t *testing.T) {
			checkAIFilterFailure(t, newTestApp(t), 2, 1200, 760, ThemeLight, fail, !fail.refused)
		})
	}
	// 固定示例已经报了失败时外层已标红，rapid 不肯再在一个失败的 T 上跑。
	if t.Failed() {
		return
	}
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(2, 8).Draw(t, "mappings")
		width := rapid.IntRange(960, 1800).Draw(t, "width")
		height := rapid.IntRange(640, 1100).Draw(t, "height")
		theme := ThemeLight
		if rapid.Bool().Draw(t, "dark") {
			theme = ThemeDark
		}
		fail := a3FilterFailureGen(t, rapid.IntRange(0, 6).Draw(t, "failureKind"))
		// 连不上时没有服务可挂，先成功后失败的那条路走不了。
		hadFilter := rapid.Bool().Draw(t, "hadFilter") && !fail.refused
		checkAIFilterFailure(t, a3App(t), n, width, height, theme, fail, hadFilter)
	})
}

func checkAIFilterFailure(t rapid.TB, a *App, n, width, height int, theme ThemeChoice, fail a3FilterFailure, hadFilter bool) {
	t.Helper()
	names := make([]string, n)
	firstID := ""
	for i := range names {
		names[i] = "svc-" + string(rune('a'+i))
		created, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
			Name: names[i], Protocol: model.TCP, Enabled: true,
			ListenPort: 20000 + 7*i, UpstreamHost: "10.0.0.1", UpstreamPort: 80,
		})
		if err != nil {
			t.Fatalf("建映射：%v", err)
		}
		if i == 0 {
			firstID = created.ID
		}
	}
	if err := a.Reload(); err != nil {
		t.Fatalf("载入映射：%v", err)
	}

	var gw *a3FilterGateway
	if fail.refused {
		// 没有服务能监听 0 端口，连接一定失败。
		if err := a.SetAI("http://127.0.0.1:0", "test-model"); err != nil {
			t.Fatalf("配置 AI 服务：%v", err)
		}
	} else {
		gw = &a3FilterGateway{ok: hadFilter, onlyID: firstID, fail: fail}
		srv := httptest.NewServer(http.HandlerFunc(gw.serveHTTP))
		defer srv.Close()
		if err := a.SetAI(srv.URL, "test-model"); err != nil {
			t.Fatalf("配置 AI 服务：%v", err)
		}
	}
	a.SetPage(PageMappings)
	v := NewViewForTest(a)
	tt := a3TesterFor(t, a, v, width, height, theme)

	if hadFilter {
		// 约定是「失败即清筛选、旧筛选不保留」：先让筛选生效，再看失败把它撤掉。
		a3RunFilter(t, v, "8080")
		a3Wait(t, tt, "筛选成功", func() bool {
			busy, errText, query, _, _ := a.AIFilterState()
			return !busy && errText == "" && query != ""
		})
		listed := a3NamesInTable(t, tt, names, width, height)
		for i, name := range names {
			if listed[name] != (i == 0) {
				t.Fatalf("%dx%d：筛选成功后表格里 %q 列出=%v，与只留第一条不符", width, height, name, listed[name])
			}
		}
		gw.succeed(false)
	}

	// 筛选状态比它的后台任务先落地：结果一发布表格就更新，任务却还要
	// 片刻才把「忙碌」放开。这期间点「开始筛选」会被忙碌守卫挡回，屏上
	// 是「没有执行这一步」，筛选状态不会再变。所以每次发之前都等后台
	// 空闲（没有前一次时立刻通过），这条属性守的才是「失败后能清除」。
	// 看的是 Busy：筛选是匿名任务，BusyAction 从头到尾都是空串。
	a3Wait(t, tt, "上一次筛选收尾", func() bool { return !a.Busy() })
	a3RunFilter(t, v, "8080")
	a3Wait(t, tt, "筛选失败", func() bool {
		busy, errText, _, _, _ := a.AIFilterState()
		return !busy && errText != ""
	})
	_, errText, query, _, ids := a.AIFilterState()
	if query != "" || len(ids) != 0 {
		t.Fatalf("%dx%d：%s 失败后筛选没清（query=%q ids=%v）", width, height, fail.name, query, ids)
	}

	// 护栏（修复前后都成立，不是这条属性证明的）：失败后表格列出全部映射。
	listed := a3NamesInTable(t, tt, names, width, height)
	for _, name := range names {
		if !listed[name] {
			t.Fatalf("%dx%d：%s 失败后表格里没有 %q", width, height, fail.name, name)
		}
	}
	// 修复前这里见红：失败行上没有「清除筛选」。
	if !tt.HasText("AI 筛选失败：") {
		t.Fatalf("%dx%d：%s 失败后屏上没有失败提示（状态里是 %q）", width, height, fail.name, errText)
	}
	if fail.msg != "" && !tt.HasText(fail.msg) {
		t.Fatalf("%dx%d：网关给的失败原因 %q 没有上屏", width, height, fail.msg)
	}
	r, ok := tt.Find("清除筛选")
	if !ok || r.W <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(width)+0.5 || r.Y+r.H > float32(height)+0.5 {
		t.Fatalf("%dx%d：%s 失败后屏上没有可点的「清除筛选」（find=%v 盒=%v）", width, height, fail.name, ok, r)
	}
	a3Click(t, tt, "清除筛选")

	busy, errText, query, rationale, ids := a.AIFilterState()
	if busy || errText != "" || query != "" || rationale != "" || len(ids) != 0 {
		t.Fatalf("%dx%d：点「清除筛选」后状态没清干净（busy=%v err=%q query=%q rationale=%q ids=%v）", width, height, busy, errText, query, rationale, ids)
	}
	if tt.HasText("AI 筛选失败") {
		t.Fatalf("%dx%d：点「清除筛选」后屏上还有失败提示", width, height)
	}
	listed = a3NamesInTable(t, tt, names, width, height)
	for _, name := range names {
		if !listed[name] {
			t.Fatalf("%dx%d：清除后表格里没有 %q", width, height, name)
		}
	}
}

// a3RunFilter 直接走筛选入口。输入框里打字、点「开始筛选」不是这条属性要守的
// （e2e/ai_filter_test.go 走的是真打字），这里省掉那串事件。
func a3RunFilter(t rapid.TB, v *View, prompt string) {
	t.Helper()
	v.aiFilterPrompt = prompt
	v.runAIFilter()
}

// a3FilterFailure 是一种已确认会落到 filterErr 的失败（internal/ai/ai.go 的
// mapOpenAIError 与 chatCompletionContent 把它们变成带原因的错误）。
// refused 为真时不挂假服务，直接配一个没人监听的地址。
type a3FilterFailure struct {
	name    string
	status  int
	body    string
	ctype   string
	abort   bool
	refused bool
	msg     string
}

var a3BadStatuses = []int{400, 401, 403, 404, 408, 429, 500, 502, 503}

// a3FilterFailureGen 生成失败：非 2xx（带或不带 {"error":{"message"}}）、2xx 但信封或内容
// 不是 JSON、服务端不回一个字节就断开、连不上。消息 0–200 个字符。
func a3FilterFailureGen(t *rapid.T, kind int) a3FilterFailure {
	msg := a3Breakable(t, "gatewayMessage", 0, 200)
	status := rapid.SampledFrom(a3BadStatuses).Draw(t, "status")
	switch kind {
	case 0:
		body, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg}})
		return a3FilterFailure{name: "非 2xx 带消息", status: status, ctype: "application/json", body: string(body), msg: msg}
	case 1:
		body := rapid.SampledFrom([]string{"", "upstream said no, but not in json", "<html>bad gateway</html>"}).Draw(t, "body")
		ctype := rapid.SampledFrom([]string{"", "text/plain", "text/html"}).Draw(t, "ctype")
		return a3FilterFailure{name: "非 2xx 无消息", status: status, ctype: ctype, body: body}
	case 2:
		body := rapid.SampledFrom([]string{"", "not json", "<html>ok?</html>", `{"choices":`}).Draw(t, "body")
		ctype := rapid.SampledFrom([]string{"application/json", "text/html"}).Draw(t, "ctype")
		return a3FilterFailure{name: "2xx 信封不是 JSON", status: 200, ctype: ctype, body: body}
	case 3:
		return a3FilterFailure{name: "2xx 没有内容", status: 200, ctype: "application/json", body: `{"id":"x","object":"chat.completion","choices":[]}`}
	case 4:
		content := rapid.SampledFrom([]string{"", "sure thing", "[1,2]"}).Draw(t, "content")
		body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}}})
		return a3FilterFailure{name: "2xx 内容不是 JSON", status: 200, ctype: "application/json", body: string(body)}
	case 5:
		return a3FilterFailure{name: "服务端断开", status: 200, abort: true}
	default:
		return a3FilterFailure{name: "连不上", refused: true}
	}
}

// a3FilterGateway 是 AI 筛选的假网关：ok 时只留 onlyID 这一条，否则按 fail 失败。
// 两次请求之间测试会改 ok，而处理函数在别的 goroutine 里读，所以加锁。
type a3FilterGateway struct {
	mu     sync.Mutex
	ok     bool
	onlyID string
	fail   a3FilterFailure
}

func (g *a3FilterGateway) succeed(ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ok = ok
}

func (g *a3FilterGateway) serveHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	ok, only, fail := g.ok, g.onlyID, g.fail
	g.mu.Unlock()
	if !ok {
		if fail.abort {
			panic(http.ErrAbortHandler)
		}
		if fail.ctype != "" {
			w.Header().Set("Content-Type", fail.ctype)
		}
		w.WriteHeader(fail.status)
		_, _ = w.Write([]byte(fail.body))
		return
	}
	content, _ := json.Marshal(map[string]any{"ids": []string{only}, "rationale": "只留第一条"})
	body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// a3Breakable 生成至多 max、至少 min 个字符的文字，每 24 个字符内必有一个空格或换行：
// 失败行不折行，没有断点的长串会把「清除筛选」挤出窗口（另一个缺陷，见交付）。
func a3Breakable(t *rapid.T, name string, min, max int) string {
	n := rapid.IntRange(min, max).Draw(t, name)
	if n == 0 {
		return ""
	}
	runes := rapid.RuneFrom(a3ErrRunes, unicode.Han)
	newlines := rapid.IntRange(0, 2).Draw(t, name+"Newlines")
	var b strings.Builder
	for b.Len() == 0 || len([]rune(b.String())) < n {
		chunk := rapid.IntRange(8, 24).Draw(t, name+"Chunk")
		b.WriteString(rapid.StringOfN(runes, chunk, chunk, 100).Draw(t, name+"Part"))
		if newlines > 0 && rapid.Bool().Draw(t, name+"Break") {
			b.WriteByte('\n')
			newlines--
		} else {
			b.WriteByte(' ')
		}
	}
	out := []rune(b.String())
	if len(out) > n {
		out = out[:n]
	}
	return strings.TrimRight(string(out), " \n")
}
