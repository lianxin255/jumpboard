package e2e

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// fakeOpenAI stands in for the model: the AI paths are tested end to end
// without a network or a bill.
func fakeOpenAI(t *testing.T, content string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fakeOpenAIHandler(content))
	t.Cleanup(srv.Close)
	return srv
}

// fakeOpenAIHandler also lets a multi-round test replace the next reply
// after the previous request has completely finished.
func fakeOpenAIHandler(content string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		})
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	})
}

// Both toolbar entries follow the current endpoint and model on every frame.
func TestAIEntryHiddenWithoutConfig(t *testing.T) {
	a := testApp(t)
	tt := tester(t, a, 1200, 760)
	if a.AIReady() || tt.HasText("AI 建映射") || tt.HasText("开始筛选") {
		t.Fatal("AI actions should be hidden out of the box")
	}
	for _, settings := range [][2]string{{"", ""}, {"http://localhost", ""}, {"http://localhost", "model"}, {"", "model"}} {
		if err := a.SetAI(settings[0], settings[1]); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		want := settings[0] != "" && settings[1] != ""
		for _, label := range []string{"AI 建映射", "开始筛选"} {
			if tt.HasText(label) != want {
				t.Errorf("endpoint=%q model=%q: expected %s visible=%t", settings[0], settings[1], label, want)
			}
		}
	}
}

// TestAIDraftFillsTheForm walks the AI path: configure, ask, get a draft,
// adopt it, save it — and check that only the draft's validated parts
// reach the database.
func TestAIDraftFillsTheForm(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, `{"name":"内网 MySQL","protocol":"tcp","listenPort":9000,
		"upstreamHost":"192.168.1.10","upstreamPort":3306,"proxyMode":"standard",
		"extraDirectives":"proxy_timeout 1h;","explanation":"把内网 MySQL 暴露到 9000"}`)

	// No key: the fake endpoint does not check one, and the system
	// credential store needs a running app, which a test is not.
	a.SetAI(srv.URL, "test-model")
	if !a.AIReady() {
		t.Fatal("AI should be ready once the endpoint and model are set")
	}

	// The chat page's synchronous round: a bare draft object is a reply
	// of one draft, read the way the page reads any reply.
	if err := a.RunChatSync("把内网 mysql 暴露到 9000"); err != nil {
		t.Fatalf("asking the model: %v", err)
	}
	_, _, _, _, _, _, drafts := a.AIChatState()
	if len(drafts) != 1 {
		t.Fatalf("drafts = %d, want one: %+v", len(drafts), drafts)
	}
	draft := drafts[0].Mapping
	if draft.Name != "内网 MySQL" || draft.ListenPort != 9000 || draft.UpstreamHost != "192.168.1.10" {
		t.Fatalf("draft: %+v", draft)
	}
	if draft.ExtraDirectives != "proxy_timeout 1h;" {
		t.Errorf("extra directives: %q", draft.ExtraDirectives)
	}

	// The draft reaches the form, and saving it goes through the same
	// validation as a typed one.
	a.OpenNewFormFrom(draft)
	if _, _, f, _ := a.FormState(); f.UpstreamHost != "192.168.1.10" {
		t.Fatalf("the form was not filled: %+v", f)
	}
	if err := a.SaveForm(); err != nil {
		t.Fatalf("saving the draft: %v", err)
	}
	list, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if list[0].Name != "内网 MySQL" || list[0].UpstreamPort != 3306 {
		t.Errorf("stored wrongly: %+v", list[0])
	}
}

// TestAIChatProseReplyStoresNothing checks the chat's reading of a plain
// answer: a reply without any drafts is a normal conversational turn — no
// error, nothing waiting to import, nothing stored.
func TestAIChatProseReplyStoresNothing(t *testing.T) {
	a := testApp(t)
	srv := fakeOpenAI(t, "I'm sorry, I can't help with that.")
	a.SetAI(srv.URL, "test-model")

	if err := a.RunChatSync("把 mysql 暴露到 9000"); err != nil {
		t.Fatalf("a prose reply is a normal answer, not an error: %v", err)
	}
	turns, _, _, busy, errText, note, drafts := a.AIChatState()
	if len(turns) != 2 || turns[1].Content != "I'm sorry, I can't help with that." {
		t.Fatalf("the reply should join the conversation: %+v", turns)
	}
	if busy || errText != "" || note != "" || len(drafts) != 0 {
		t.Fatalf("a prose reply leaves no drafts and no trouble: busy=%v err=%q note=%q drafts=%d",
			busy, errText, note, len(drafts))
	}
	if list, _ := a.Store.ListMappings(a.ActiveWorkspace()); len(list) != 0 {
		t.Error("nothing should have been saved")
	}
}

// TestAIPortConflictIsVisible checks that a port the machine already uses
// is not silently accepted.
func TestAIPortConflictIsVisible(t *testing.T) {
	a := testApp(t)
	// A listener on the port the model will propose.
	conflict := freePort(t)
	listener, err := net.Listen("tcp", ":"+itoa(conflict))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	reply := `{"name":"冲突","protocol":"tcp","listenPort":` + itoa(conflict) + `,
		"upstreamHost":"10.0.0.1","upstreamPort":3306,"explanation":"x"}`
	srv := fakeOpenAI(t, reply)
	a.SetAI(srv.URL, "test-model")
	if err := a.RunChatSync("x"); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, _, _, drafts := a.AIChatState()
	if len(drafts) != 1 {
		t.Fatalf("drafts = %d, want one: %+v", len(drafts), drafts)
	}
	draft := drafts[0].Mapping
	if !a.PortTaken(draft.ListenPort) {
		t.Errorf("port %d should read as taken", draft.ListenPort)
	}

	// The draft opens in the form; saving it is refused at the form, with
	// the occupier named and a free port offered — the save does not
	// succeed until the port is one the machine lets the app bind.
	a.OpenNewFormFrom(draft)
	if err := a.SaveForm(); err == nil {
		t.Fatal("saving a draft onto a taken port should be refused")
	}
	if list, _ := a.Store.ListMappings(a.ActiveWorkspace()); len(list) != 0 {
		t.Error("nothing should have been saved")
	}
	if fix := a.FormPortFix(); fix == 0 || fix == conflict {
		t.Errorf("a free port should be offered, got %d", fix)
	}
	_, _, _, errs := a.FormState()
	var text string
	for _, msg := range errs {
		text += msg + " "
	}
	if !strings.Contains(text, "占用") {
		t.Errorf("the error should name the occupier: %q", text)
	}
}

// itoa renders a port for the fake reply.
func itoa(n int) string { return strconv.Itoa(n) }

// TestAIProbeAnswers checks the settings page's 测试连接 path: the probe
// costs one small request, and what the endpoint answers decides the
// outcome the user sees.
func TestAIProbeAnswers(t *testing.T) {
	t.Run("a live endpoint answers", func(t *testing.T) {
		a := testApp(t)
		srv := fakeOpenAI(t, `{"name":"x","protocol":"tcp","upstreamHost":"10.0.0.1",
			"upstreamPort":3306,"listenPort":9000,"explanation":"ok"}`)
		a.SetAI(srv.URL, "test-model")
		if err := a.ProbeAI(); err != nil {
			t.Errorf("a reachable endpoint should probe clean: %v", err)
		}
	})
	t.Run("a refused endpoint says so", func(t *testing.T) {
		a := testApp(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		t.Cleanup(srv.Close)
		a.SetAI(srv.URL, "test-model")
		err := a.ProbeAI()
		if err == nil {
			t.Fatal("a 401 endpoint should fail the probe")
		}
		if !strings.Contains(err.Error(), "401") {
			t.Errorf("the error should name the status: %v", err)
		}
	})
	t.Run("an unconfigured endpoint is refused before the request", func(t *testing.T) {
		a := testApp(t)
		if err := a.ProbeAI(); err == nil {
			t.Fatal("probing without settings should fail")
		} else if !strings.Contains(err.Error(), "地址") {
			t.Errorf("the error should say what to fill: %v", err)
		}
	})
}

// TestAITestConnectionButton walks the button itself: the click hands the
// probe to the background, the app stays responsive, and a failure lands
// in the status line rather than a crash.
func TestAITestConnectionButton(t *testing.T) {
	a := testApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	a.SetAI(srv.URL, "test-model")

	tt := tester(t, a, 1200, 900)
	openSettings(t, tt, "")
	// The AI card sits below the fold of the window's default height; the
	// test scrolls to it, as a user would.
	clickScrolled(t, tt, "测试连接")
	// The probe runs in the background; the failure arrives as a status.
	waitFor(t, tt, "the probe result", func() bool {
		st, ok := a.Status()
		return ok && st.IsErr && strings.Contains(st.Text, "500")
	})
}

// fakeModels is an endpoint that answers GET /v1/models, so the 拉取模型
// path runs end to end without a network.
func fakeModels(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v1/models") {
			http.NotFound(w, r)
			return
		}
		data := make([]any, 0, len(models))
		for _, m := range models {
			data = append(data, map[string]any{"id": m})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// 拉取只给空字段建议排序后的首项；保存始终采用用户最后选中或输入的值。
func TestAIListModels(t *testing.T) {
	const first, second, manual = "deepseek-chat", "gpt-4o-mini", "my-private-model"
	for _, models := range [][]string{{first, second}, {second, first}} {
		for _, initial := range []string{"", manual} {
			t.Run(models[0]+"/initial="+initial, func(t *testing.T) {
				a := testApp(t)
				srv := fakeModels(t, models...)
				tt := tester(t, a, 1200, 900)
				openSettings(t, tt, "")
				fillFieldScrolled(t, tt, "接口地址", srv.URL)
				if initial != "" {
					fillFieldScrolled(t, tt, "模型", initial)
				}
				clickScrolled(t, tt, "拉取模型")
				waitFor(t, tt, "两个候选模型", func() bool { return tt.HasText("已拉取 2 个模型") })
				saveAndCheck := func(want string) {
					t.Helper()
					clickScrolled(t, tt, "保存")
					tt.Frame()
					if got := a.AIModel(); !a.AIReady() || got != want {
						t.Fatalf("保存后的模型为 %q，期望 %q", got, want)
					}
				}
				if initial == "" {
					saveAndCheck(first)
				} else {
					saveAndCheck(initial)
				}
				for _, choice := range []string{second, first} {
					clickScrolled(t, tt, "从列表选")
					tt.Frame()
					clickScrolled(t, tt, "选 "+choice)
					tt.Frame()
					saveAndCheck(choice)
				}
				fillFieldScrolled(t, tt, "模型", manual)
				saveAndCheck(manual)
			})
		}
	}
}

// TestAIListModelsReportsFailure checks the failure path: a gateway that
// refuses the list shows the reason, and no model picker appears.
func TestAIListModelsReportsFailure(t *testing.T) {
	a := testApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"message": "bad key"},
		})
	}))
	t.Cleanup(srv.Close)

	tt := tester(t, a, 1200, 900)
	openSettings(t, tt, "")
	fillFieldScrolled(t, tt, "接口地址", srv.URL)
	// The settings page has grown past the window's default height; the AI
	// card sits below the fold until the test scrolls to it.
	clickScrolled(t, tt, "拉取模型")
	waitFor(t, tt, "the failure", func() bool { return tt.HasText("拉取失败") })
	if !tt.HasText("401") {
		t.Errorf("the failure should name the status: %v", tt.Texts())
	}
}
