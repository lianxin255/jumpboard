package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/appt"
	"github.com/lianxin255/jumpboard/internal/paths"
)

// 本批属性测试（开机自启、AI 筛选、解读流式、历史气泡）共用的夹具：
// 独立数据目录的 App、固定尺寸的测试窗口、有上限的等待，以及受闸门控制的 SSE 假网关。
// 每条属性守的是哪次修复，写在各自的测试文件里。

// a3App 建一个数据目录独立、不碰钥匙串的 App，本轮检查结束时连同目录一起清掉。
func a3App(t *rapid.T) *appt.App {
	t.Helper()
	root, err := os.MkdirTemp("", "jb-ui-prop-")
	if err != nil {
		t.Fatalf("建临时数据目录：%v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	a3SetEnv(t, "JUMPBOARD_DATA_ROOT", root)
	a3SetEnv(t, "JUMPBOARD_NO_KEYCHAIN", "1")
	p, err := paths.Resolve()
	if err != nil {
		t.Fatalf("解析数据目录：%v", err)
	}
	a, err := appt.New(p)
	if err != nil {
		t.Fatalf("新建 App：%v", err)
	}
	t.Cleanup(a.Close)
	return a
}

// a3SetEnv 设一个环境变量，并在本轮检查结束时恢复原值。
func a3SetEnv(t *rapid.T, key, value string) {
	t.Helper()
	old, had := os.LookupEnv(key)
	if err := os.Setenv(key, value); err != nil {
		t.Fatalf("设置环境变量 %s：%v", key, err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

// a3TesterFor 用给定的 View 建测试器：定好主题、明暗，画一帧再交给调用者。
func a3TesterFor(t *rapid.T, a *appt.App, v *View, width, height int, theme appt.ThemeChoice) *ui.Tester {
	t.Helper()
	a.SetTheme(theme)
	tt := ui.NewTester(v.Draw, width, height)
	tt.SetDark(theme == appt.ThemeDark)
	tt.Frame()
	return tt
}

// a3Click 点一个文字目标，随后画一帧；点不到时把目标名和原因一起报出来。
func a3Click(t *rapid.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("点「%s」：%v", label, err)
	}
	tt.Frame()
}

// a3Wait 等一个后台动作：有上限地轮询状态，等到了画一帧再返回，让屏上跟上；
// 超过时限就失败。时限只是防挂死的护栏，断言不依赖真实时间。
func a3Wait(t *rapid.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等「%s」超时", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
}

// a3Reveal 把一个文字目标滚进窗口：已在窗口内就什么都不做，否则向下滚，
// 最多 30 次，滚不进来就失败。
func a3Reveal(t *rapid.T, tt *ui.Tester, label string, width, height int) {
	t.Helper()
	for i := 0; i < 30; i++ {
		r, ok := tt.Find(label)
		if ok && r.H > 0 && r.Y >= 0 && r.Y+r.H <= float32(height)+0.5 {
			return
		}
		tt.Scroll(float32(width)*0.7, float32(height)*0.5, 0, 120)
		tt.Frame()
	}
	t.Fatalf("%dx%d：把「%s」滚了 30 次也没进窗口", width, height, label)
}

// a3NamesInTable 返回映射表格里出现过的规则名：窗口矮、映射多时表格要滚动。
// 先滚回顶部，再向下滚着收集，每步都让虚拟时钟走一会儿把滚动动画走完；
// 画面不再变化就停，最多 len(names)+2 步。
func a3NamesInTable(t *rapid.T, tt *ui.Tester, names []string, width, height int) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	// inView 是「此刻表格里露出哪些行」的指纹，滚到底或到顶后它不再变。
	inView := func() string {
		var b strings.Builder
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleRow && info.Bounds.H > 0 {
				b.WriteString(info.Name)
				b.WriteByte('|')
			}
		}
		return b.String()
	}
	// 滚轮要落在表格自己的滚动区里：落在表头上表格不动。
	x, y := float32(width)/2, float32(height)/2
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTable && info.Bounds.W > 0 && info.Bounds.H > 0 {
			x, y = info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2
			break
		}
	}
	step := func(dy float32) {
		tt.Scroll(x, y, 0, dy)
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
	}
	allSeen := func() bool {
		for _, name := range names {
			if !seen[name] {
				return false
			}
		}
		return true
	}
	collect := func() {
		for _, s := range tt.Texts() {
			seen[s] = true
		}
	}
	collect()
	if allSeen() {
		// 都露在屏上就不用滚，省掉一串渲染。
		return seen
	}
	// 先滚回顶部（上一轮检查可能停在表格底部）。
	for i := 0; i <= len(names)+2; i++ {
		before := inView()
		step(-240)
		if inView() == before {
			break
		}
	}
	collect()
	for i := 0; i <= len(names)+2 && !allSeen(); i++ {
		before := inView()
		step(240)
		collect()
		if inView() == before {
			break
		}
	}
	return seen
}

// a3WriteDelta 写一个 SSE 片段，格式与 OpenAI 兼容网关一致。
func a3WriteDelta(w http.ResponseWriter, text string) {
	data, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": text}}},
	},
	)
	_, _ = w.Write([]byte("data: " + string(data) + "\n\n"))
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

// a3StreamGateway 是受闸门控制的 SSE 假网关：firstGate 放行后发 first，
// restGate 放行后发 rest 并以 [DONE] 收尾；abortRest 为真时 second 段放行后
// 不发正文，直接把连接掐断（服务端中途断流）。
type a3StreamGateway struct {
	first, rest string
	abortRest   bool
	firstGate   chan struct{}
	restGate    chan struct{}
	openFirst   sync.Once
	openRest    sync.Once
}

func newA3StreamGateway(first, rest string) *a3StreamGateway {
	return &a3StreamGateway{
		first:     first,
		rest:      rest,
		firstGate: make(chan struct{}),
		restGate:  make(chan struct{}),
	}
}

// releaseFirst 放行首片段。
func (g *a3StreamGateway) releaseFirst() { g.openFirst.Do(func() { close(g.firstGate) }) }

// releaseRest 放行其余片段。
func (g *a3StreamGateway) releaseRest() { g.openRest.Do(func() { close(g.restGate) }) }

func (g *a3StreamGateway) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	select {
	case <-g.firstGate:
	case <-r.Context().Done():
		return
	}
	a3WriteDelta(w, g.first)
	select {
	case <-g.restGate:
	case <-r.Context().Done():
		return
	}
	if g.abortRest {
		// ErrAbortHandler 让服务端不写结束块就关掉连接，客户端读到的是断流。
		panic(http.ErrAbortHandler)
	}
	a3WriteDelta(w, g.rest)
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

// a3ServeStream 把网关挂成假服务并配给 App；清理时先放行两道闸再关服务，
// 免得服务等着被扣住的请求。
func a3ServeStream(t *rapid.T, a *appt.App, g *a3StreamGateway) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(g.serveHTTP))
	t.Cleanup(func() {
		g.releaseFirst()
		g.releaseRest()
		srv.Close()
	})
	if err := a.SetAI(srv.URL, "test-model"); err != nil {
		t.Fatalf("配置 AI 服务：%v", err)
	}
}
