package appt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/services"
)

// noToolHere 让冲突提示只关乎库里的规则：进程查询查不到任何人。
func noToolHere(t *testing.T) {
	t.Helper()
	t.Cleanup(withToolExecuter(func(context.Context, string, []string) ([]byte, error) {
		return nil, errors.New("no such tool on this machine")
	}))
}

// TestBlankWebRuleAnswersLikeTheDefaultPort 把端口冲突检查钉在同一条规则上：
// 库里两条 HTTP 规则都留空端口，与两条都写 80，站在同一个端口上。不管怎么写，
// 监听 80 的 TCP 转发撞上的都是它们，应用失败时点名的是它们，表单得到同样的
// 报错和同样的出路。
func TestBlankWebRuleAnswersLikeTheDefaultPort(t *testing.T) {
	type answer struct {
		claimant string
		hint     string
		errs     map[string]string
		fix      int
	}
	ask := func(blank bool) answer {
		a := droppedApp(t)
		noToolHere(t)
		site := model.Mapping{Name: "站点", Protocol: model.HTTP, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 80}
		other := model.Mapping{Name: "另一站", Protocol: model.HTTP, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 8081}
		if !blank {
			site.ListenPort, other.ListenPort = 80, 80
		}
		data, err := json.Marshal(services.Payload{Version: 2, Mappings: []model.Mapping{site, other}})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Import(data); err != nil {
			t.Fatalf("import: %v", err)
		}
		if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
			Name: "数据库", Protocol: model.TCP, Enabled: true, ListenPort: 80, UpstreamHost: "10.0.0.9", UpstreamPort: 3306,
		}); err != nil {
			t.Fatal(err)
		}

		var got answer
		if c := a.claimant(80, model.TCP, ""); c != nil {
			got.claimant = c.Name
		}
		got.hint = a.bindHint(&engine.ErrBind{Port: 80, Proto: protoName(model.TCP), Err: errors.New("address already in use")})

		a.OpenForm(nil)
		a.SetForm(FormFromMapping(model.Mapping{Name: "新转发", Protocol: model.TCP, ListenPort: 80, UpstreamHost: "10.0.0.9", UpstreamPort: 22}))
		_ = a.SaveForm()
		_, _, _, errs := a.FormState()
		got.errs, got.fix = errs, a.FormPortFix()
		return got
	}

	spelled := ask(false)
	if spelled.claimant != "站点" {
		t.Fatalf("the spelled-out rule should be the one a TCP forward on 80 runs into: %+v", spelled)
	}
	if want := "端口 80 被「站点」和「另一站」同时监听"; !strings.HasPrefix(spelled.hint, want) {
		t.Fatalf("apply's sentence should name both owners:\n got  %s\n want %s…", spelled.hint, want)
	}
	// 80 被别的程序占着时表单才会撞上库里的规则；没被占时表单没有什么可拒的。
	if want := "端口 80 已被映射「站点」使用"; !bindable(model.HTTP, 80) && spelled.errs["ListenPort"] != want {
		t.Fatalf("80 is busy, the form should name the rule that holds it:\n got  %q\n want %q", spelled.errs["ListenPort"], want)
	}

	blank := ask(true)
	if !reflect.DeepEqual(blank, spelled) {
		t.Fatalf("a blank web port and the spelled-out default answer differently:\n blank:   %+v\n spelled: %+v", blank, spelled)
	}
}

// needDefaultPort：端口被别的程序占着就跳过——那时证明不了引擎在它上面服务。
func needDefaultPort(t *testing.T, port int) {
	t.Helper()
	if bindable(model.HTTP, port) {
		return
	}
	t.Skipf("默认端口 %d 此刻被占用（%s），本机无法证明引擎在它上面服务", port, holdersText(whoHolds(port, "TCP")))
}

// upstreamServer 在自己的端口上应答 "upstream ok"。
func upstreamServer(t *testing.T) (host string, port int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "upstream ok")
	}))
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

// assertServesOnPort 应用规则并在 port 上取页面：规则在库里必须仍是留空端口，
// 处于监听中，并且应答的是上游的正文。
func assertServesOnPort(t *testing.T, a *App, id string, port int) {
	t.Helper()
	stored, err := a.Store.GetMapping(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ListenPort != 0 {
		t.Fatalf("the library should keep the blank port, it holds %d", stored.ListenPort)
	}
	if err := a.Apply(); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if listening, problem := a.RuleState(id); !listening {
		t.Fatalf("the rule is not listening on %d: %s", port, problem)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		t.Fatalf("request on port %d: %v", port, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "upstream ok" {
		t.Fatalf("port %d answered %q, want %q", port, body, "upstream ok")
	}
}

// TestBlankWebRuleServesOnTheDefaultPort 走完全程：监听端口留空的 Web 规则
// （克隆留下的样子）应用之后在 80 端口上应答。
func TestBlankWebRuleServesOnTheDefaultPort(t *testing.T) {
	needDefaultPort(t, 80)
	a := droppedApp(t)
	upHost, upPort := upstreamServer(t)
	orig, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
		Name: "站点", Protocol: model.HTTP, Enabled: true, ListenPort: 9001,
		UpstreamHost: upHost, UpstreamPort: upPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CloneMapping(orig.ID); err != nil {
		t.Fatalf("clone: %v", err)
	}
	rules, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	var clone *model.Mapping
	for i := range rules {
		if rules[i].Name == "站点 副本" {
			clone = &rules[i]
		}
	}
	if clone == nil {
		t.Fatal("the clone is not in the library")
	}
	if clone.ListenPort != 0 {
		t.Fatalf("the clone should keep the port blank, it has %d", clone.ListenPort)
	}
	if err := a.SetMappingEnabled(clone.ID, true); err != nil {
		t.Fatal(err)
	}
	assertServesOnPort(t, a, clone.ID, 80)
}

// TestImportedBlankWebDraftServesOnTheDefaultPort：模型没给端口的 Web 草稿导入后
// 端口仍是留空，应用之后和别的 Web 规则一样在默认端口上应答。
func TestImportedBlankWebDraftServesOnTheDefaultPort(t *testing.T) {
	needDefaultPort(t, 80)
	a := droppedApp(t)
	upHost, upPort := upstreamServer(t)
	drafts := map[string]any{"drafts": []map[string]any{{
		"name": "站点", "protocol": "http", "listenPort": 0,
		"upstreamHost": upHost, "upstreamPort": upPort, "explanation": "内网站点",
	}}}
	reply, err := json.Marshal(drafts)
	if err != nil {
		t.Fatal(err)
	}
	serveChat(t, a, &chatGateway{reply: "```json\n" + string(reply) + "\n```"})
	if err := a.RunChatSync("加一条站点规则"); err != nil {
		t.Fatalf("chat: %v", err)
	}
	if err := a.ImportChatDrafts(); err != nil {
		t.Fatalf("import drafts: %v", err)
	}
	rules, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 {
		t.Fatalf("the library should hold the one draft, it holds %d rules", len(rules))
	}
	assertServesOnPort(t, a, rules[0].ID, 80)
}

// TestImportChatDraftsRefusesABlankStreamDraft：对话路径从不写入没有端口的
// TCP/UDP 规则——表单的那条规则，在落库之前就生效。
func TestImportChatDraftsRefusesABlankStreamDraft(t *testing.T) {
	a := droppedApp(t)
	reply := "```json\n" + `{"drafts":[{"name":"数据库","protocol":"tcp","listenPort":0,"upstreamHost":"10.0.0.9","upstreamPort":3306,"explanation":"内网库"}]}` + "\n```"
	serveChat(t, a, &chatGateway{reply: reply})
	if err := a.RunChatSync("加一条数据库转发"); err != nil {
		t.Fatalf("chat: %v", err)
	}
	err := a.ImportChatDrafts()
	if err == nil {
		t.Fatal("a TCP draft without a port was imported")
	}
	if !strings.Contains(err.Error(), "请填写监听端口") {
		t.Fatalf("the refusal should say what is missing:\n got %q", err)
	}
	rules, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 0 {
		t.Fatalf("nothing should have been written, the library holds %d rules", len(rules))
	}
}

// TestAIFilterIsToldThePortARuleListensOn：交给筛选模型的规则表写的是规则实际的监听端口——
// 「监听 80」找得到留空端口的 Web 规则；没有端口的规则不会被写成在听某个端口。
func TestAIFilterIsToldThePortARuleListensOn(t *testing.T) {
	a := droppedApp(t)
	for _, m := range []model.Mapping{
		{Name: "默认站", Protocol: model.HTTP, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 8080},
		{Name: "没端口的库", Protocol: model.TCP, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 3306},
		{Name: "加密站", Protocol: model.HTTPS, Enabled: true, UpstreamHost: "10.0.0.9", UpstreamPort: 8443},
	} {
		if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
			t.Fatal(err)
		}
	}
	g := newFilterGateway(`{"ids":[],"rationale":"无"}`)
	srv := httptest.NewServer(http.HandlerFunc(g.handler))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "test-model"); err != nil {
		t.Fatal(err)
	}
	if err := a.AskAIFilter("监听 80 或 443 的规则"); err != nil {
		t.Fatalf("AskAIFilter: %v", err)
	}
	content := g.content(t)
	row := func(name string) string {
		for _, line := range strings.Split(content, "\n") {
			if strings.Contains(line, "名称="+name+" |") {
				return line
			}
		}
		t.Fatalf("the filter context has no row for %q:\n%s", name, content)
		return ""
	}
	for _, tc := range []struct{ name, want string }{
		{"默认站", " | 监听=80 | "},
		{"加密站", " | 监听=443 | "},
		{"没端口的库", ""},
	} {
		got := row(tc.name)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "监听=0") {
			t.Errorf("the row of %q is %q, want %q in it and no 监听=0", tc.name, got, tc.want)
		}
	}
}

// TestImportChatDraftsTreatsBlankWebPortsAsTheDefaultPort：两条都留空端口的 HTTP 草稿
// 导入时，得到的冲突提示与两条都写 80 的草稿一字不差，并且同样一条都不写入。
func TestImportChatDraftsTreatsBlankWebPortsAsTheDefaultPort(t *testing.T) {
	importTwo := func(listenPort int) (message string, written int) {
		a := droppedApp(t)
		draft := func(name string) map[string]any {
			d := map[string]any{
				"name": name, "protocol": "http",
				"upstreamHost": "10.0.0.9", "upstreamPort": 8080, "explanation": "内网站点",
			}
			if listenPort != 0 {
				d["listenPort"] = listenPort
			}
			return d
		}
		reply, err := json.Marshal(map[string]any{"drafts": []map[string]any{draft("甲站"), draft("乙站")}})
		if err != nil {
			t.Fatal(err)
		}
		serveChat(t, a, &chatGateway{reply: "```json\n" + string(reply) + "\n```"})
		if err := a.RunChatSync("加两条站点规则"); err != nil {
			t.Fatalf("chat: %v", err)
		}
		if err := a.ImportChatDrafts(); err != nil {
			message = err.Error()
		}
		rules, err := a.Store.ListMappings(a.ActiveWorkspace())
		if err != nil {
			t.Fatal(err)
		}
		return message, len(rules)
	}

	// 写明默认端口的草稿是对照：第二条与第一条抢 80，整批不写入。
	spelled, written := importTwo(80)
	if !strings.Contains(spelled, "「乙站」与其它草稿都要监听 80") || written != 0 {
		t.Fatalf("two drafts that both say 80 should be refused together:\n got  %q, %d written", spelled, written)
	}
	blank, written := importTwo(0)
	if blank != spelled || written != 0 {
		t.Fatalf("two blank web drafts are not answered like two that say 80:\n blank:   %q, %d written\n spelled: %q", blank, written, spelled)
	}
}
