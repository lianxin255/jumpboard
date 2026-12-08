package appt

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/services"
)

// wantListenPort 把承诺写成数字，不从被测代码读回来：监听端口留空的 Web 规则
// 监听协议默认端口；留空的 TCP/UDP 规则不监听任何端口。
func wantListenPort(m model.Mapping) int {
	switch {
	case m.ListenPort != 0:
		return m.ListenPort
	case m.Protocol == model.HTTPS:
		return 443
	case m.Protocol == model.HTTP:
		return 80
	}
	return 0
}

// propStoreRule 按各功能自己的方式把 m 写进被测场景，返回带 id 的库行。
func propStoreRule(t *rapid.T, a *App, m model.Mapping) model.Mapping {
	t.Helper()
	m.ID = ""
	created, err := a.Store.CreateMapping(a.ActiveWorkspace(), m)
	if err != nil {
		t.Fatalf("create %q: %v", m.Name, err)
	}
	return created
}

// propRules 抽一组规则，覆盖这里要紧的每种组合：四种协议、端口留空或显式、启用或停用。
func propRules(t *rapid.T) []model.Mapping {
	n := rapid.IntRange(1, 6).Draw(t, "rules")
	base := rapid.IntRange(20000, 50000).Draw(t, "base")
	rules := make([]model.Mapping, 0, n)
	for i := 0; i < n; i++ {
		proto := propProtocol(t, fmt.Sprintf("rules[%d].protocol", i))
		m := model.Mapping{
			Name:         fmt.Sprintf("规则%d", i),
			Protocol:     proto,
			Enabled:      rapid.Bool().Draw(t, fmt.Sprintf("rules[%d].enabled", i)),
			UpstreamHost: "10.0.0.9",
			UpstreamPort: 8080,
			TLSCertPath:  "/etc/ssl/a.pem",
			TLSKeyPath:   "/etc/ssl/a.key",
		}
		if !rapid.Bool().Draw(t, fmt.Sprintf("rules[%d].blankPort", i)) {
			m.ListenPort = base + i
		}
		if !proto.IsStream() {
			m.ServerNames = fmt.Sprintf("site%d.example.com", i)
		}
		rules = append(rules, m)
	}
	return rules
}

// checkSpec 以写路径留下的库为准核对承诺：每条启用且有端口的规则在 spec 里恰好一条、
// 端口就是它监听的端口（留空的 Web 规则是默认端口），条目其余内容就是库里那条；
// 停用或没有端口的规则不在 spec 里；库里的端口没有被改写。
func checkSpec(t *rapid.T, a *App, path string) {
	t.Helper()
	stored, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatalf("[%s] list mappings: %v", path, err)
	}
	spec, err := a.Spec()
	if err != nil {
		t.Fatalf("[%s] spec: %v", path, err)
	}
	inSpec := make(map[string]model.Mapping, len(spec.Mappings))
	for _, m := range spec.Mappings {
		inSpec[m.ID] = m
	}
	want := 0
	for _, m := range stored {
		port := wantListenPort(m)
		if !m.Enabled || port == 0 {
			if _, ok := inSpec[m.ID]; ok {
				t.Fatalf("[%s]「%s」（%s，启用 %t，监听端口 %d）不该进 spec，却进去了", path, m.Name, m.Protocol, m.Enabled, m.ListenPort)
			}
			continue
		}
		want++
		got, ok := inSpec[m.ID]
		if !ok {
			t.Fatalf("[%s] spec 丢掉了「%s」（%s，库里监听端口 %d，应监听 %d）：引擎不会为它监听", path, m.Name, m.Protocol, m.ListenPort, port)
		}
		if got.ListenPort != port {
			t.Fatalf("[%s]「%s」（库里监听端口 %d）在 spec 里监听 %d，应为 %d", path, m.Name, m.ListenPort, got.ListenPort, port)
		}
		rest := got
		rest.ListenPort = m.ListenPort
		if !reflect.DeepEqual(rest, m) {
			t.Fatalf("[%s]「%s」进了 spec 就变了：\n spec  %+v\n 库里 %+v", path, m.Name, rest, m)
		}
	}
	if len(spec.Mappings) != want {
		t.Fatalf("[%s] spec 里有 %d 条规则，库里能监听的有 %d 条", path, len(spec.Mappings), want)
	}
	again, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatalf("[%s] list mappings again: %v", path, err)
	}
	for _, m := range again {
		for _, before := range stored {
			if before.ID == m.ID && before.ListenPort != m.ListenPort {
				t.Fatalf("[%s]「%s」的监听端口被写回了：库里先是 %d，现在 %d", path, m.Name, before.ListenPort, m.ListenPort)
			}
		}
	}
}

// blankPortWritePaths 是监听端口留空的规则进库的全部路径，各自走功能自己的代码：
// 被它的检查拒掉的不会入库，承诺对着实际写进去的内容核对。
var blankPortWritePaths = []struct {
	name  string
	write func(t *rapid.T, a *App, rules []model.Mapping) error
}{
	{"store", func(t *rapid.T, a *App, rules []model.Mapping) error {
		for _, m := range rules {
			propStoreRule(t, a, m)
		}
		return nil
	}},
	{"clone", func(t *rapid.T, a *App, rules []model.Mapping) error {
		// 克隆会把端口清空；用户随后填一个端口或继续留空，再把副本启用。
		for i, m := range rules {
			orig := m
			orig.ListenPort = 10000 + i
			orig.Enabled = true
			created := propStoreRule(t, a, orig)
			if err := a.CloneMapping(created.ID); err != nil {
				return err
			}
			clone, err := propNamedRule(t, a, m.Name+" 副本")
			if err != nil {
				return err
			}
			clone.ListenPort = m.ListenPort
			if err := a.Store.UpdateMapping(clone); err != nil {
				return err
			}
			if m.Enabled {
				if err := a.SetMappingEnabled(clone.ID, true); err != nil {
					return err
				}
			}
		}
		return nil
	}},
	{"chat drafts", func(t *rapid.T, a *App, rules []model.Mapping) error {
		// 对话路径在落库前就拒绝没有端口的 TCP/UDP 草稿；新建的 HTTPS 草稿
		// 带不上证书路径，所以它接受的 HTTPS 草稿是对完整规则的修改。
		drafts := make([]map[string]any, 0, len(rules))
		for i, m := range rules {
			if m.ListenPort == 0 && m.Protocol.IsStream() {
				continue
			}
			d := map[string]any{"listenPort": m.ListenPort}
			if m.Protocol == model.HTTPS {
				orig := m
				orig.ListenPort = 10000 + i
				orig.Enabled = true
				created := propStoreRule(t, a, orig)
				d["operation"], d["targetId"] = "update", created.ID
				if !m.Enabled {
					d["enabled"] = false
				}
			} else {
				d["name"], d["protocol"] = m.Name, string(m.Protocol)
				d["upstreamHost"], d["upstreamPort"] = m.UpstreamHost, m.UpstreamPort
				if !m.Protocol.IsStream() {
					d["serverNames"] = m.ServerNames
				}
			}
			drafts = append(drafts, d)
		}
		if len(drafts) == 0 {
			return nil
		}
		reply, err := json.Marshal(map[string]any{"drafts": drafts})
		if err != nil {
			return err
		}
		serveChatRapid(t, a, &chatGateway{reply: "```json\n" + string(reply) + "\n```"})
		if err := a.RunChatSync("加几条规则"); err != nil {
			return err
		}
		err = a.ImportChatDrafts()
		if err != nil && strings.Contains(err.Error(), "还不能导入") {
			t.Fatalf("the chat path found a complete draft incomplete: %v", err)
		}
		// 端口被拒时什么都没写——仍然是一个要核对的库。
		return nil
	}},
	{"backup import", func(t *rapid.T, a *App, rules []model.Mapping) error {
		data, err := json.Marshal(services.Payload{Version: 2, Mappings: rules})
		if err != nil {
			return err
		}
		return a.Import(data)
	}},
}

// blankWebInLibrary：库里是否有监听端口留空的 Web 规则。
func blankWebInLibrary(t *rapid.T, a *App) bool {
	t.Helper()
	rules, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatalf("list mappings: %v", err)
	}
	for _, m := range rules {
		if m.ListenPort == 0 && m.IsHTTP() {
			return true
		}
	}
	return false
}

func propNamedRule(t *rapid.T, a *App, name string) (model.Mapping, error) {
	t.Helper()
	rules, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		return model.Mapping{}, err
	}
	for _, m := range rules {
		if m.Name == name {
			return m, nil
		}
	}
	return model.Mapping{}, fmt.Errorf("no rule named %q in the library", name)
}

// TestPropSpecGivesEveryRuleItsListenPort：对任意一组规则，不管从哪条路径进库，
// 交给引擎的 spec 都带着每条启用的规则，端口就是它监听的那个——留空的 Web 规则
// 在默认端口上、不被静默丢掉；留空的 TCP/UDP 规则不转发；显式端口原样；
// 条目其余内容与库里一致。
func TestPropSpecGivesEveryRuleItsListenPort(t *testing.T) {
	for _, path := range blankPortWritePaths {
		path := path
		t.Run(path.name, func(t *testing.T) {
			// 对话路径在端口被占时会拒绝留空端口的 Web 草稿：一次都没写进去的运行
			// 对它无可核对，照实说明并跳过。
			var rounds, noBlankWeb atomic.Int64
			rapid.Check(t, func(t *rapid.T) {
				rounds.Add(1)
				a := propApp(t)
				rules := propRules(t)
				if err := path.write(t, a, rules); err != nil {
					t.Fatalf("write through %s: %v", path.name, err)
				}
				checkSpec(t, a, path.name)
				if !blankWebInLibrary(t, a) {
					noBlankWeb.Add(1)
				}
			})
			if path.name == "chat drafts" && rounds.Load() == noBlankWeb.Load() {
				t.Skipf("%d 次检查里对话路径一次都没有把留空端口的 Web 草稿写进库（此刻 80 的占用者：%s；443 的占用者：%s），这一轮对它无可核对",
					rounds.Load(), holdersText(whoHolds(80, "TCP")), holdersText(whoHolds(443, "TCP")))
			}
		})
	}
}

// propSavedRules 抽保存新规则时库里已有的规则：Web 规则经常留空；显式端口
// 时不时正好落在默认端口上，让留空的和写明的规则碰在一起。
func propSavedRules(t *rapid.T) []model.Mapping {
	n := rapid.IntRange(0, 4).Draw(t, "saved")
	base := rapid.IntRange(20000, 50000).Draw(t, "base")
	rules := make([]model.Mapping, 0, n)
	for i := 0; i < n; i++ {
		proto := propProtocol(t, fmt.Sprintf("saved[%d].protocol", i))
		m := model.Mapping{
			Name:         fmt.Sprintf("规则%d", i),
			Protocol:     proto,
			Enabled:      rapid.Bool().Draw(t, fmt.Sprintf("saved[%d].enabled", i)),
			UpstreamHost: "10.0.0.9",
			UpstreamPort: 8080,
			TLSCertPath:  "/etc/ssl/a.pem",
			TLSKeyPath:   "/etc/ssl/a.key",
		}
		switch {
		case rapid.Bool().Draw(t, fmt.Sprintf("saved[%d].blankPort", i)) && !proto.IsStream():
			// 留空，克隆和备份导入留下的 Web 规则就是这个样子
		case rapid.Bool().Draw(t, fmt.Sprintf("saved[%d].onDefault", i)):
			// 落在默认端口上，让留空的规则和写明的规则碰在一起
			if proto == model.HTTPS {
				m.ListenPort = 443
			} else if proto == model.HTTP {
				m.ListenPort = 80
			} else {
				m.ListenPort = rapid.SampledFrom([]int{80, 443}).Draw(t, "default")
			}
		default:
			m.ListenPort = base + i
		}
		if !proto.IsStream() {
			m.ServerNames = fmt.Sprintf("site%d.example.com", i)
		}
		rules = append(rules, m)
	}
	return rules
}

// propTypedRule 是刚填进表单、还没保存的规则。
func propTypedRule(t *rapid.T, base int) model.Mapping {
	t.Helper()
	proto := propProtocol(t, "typed.protocol")
	m := model.Mapping{
		Name:         "新规则",
		Protocol:     proto,
		UpstreamHost: "10.0.0.9",
		UpstreamPort: 8080,
		TLSCertPath:  "/etc/ssl/a.pem",
		TLSKeyPath:   "/etc/ssl/a.key",
	}
	switch rapid.IntRange(0, 2).Draw(t, "typed.port") {
	case 1:
		m.ListenPort = base
	case 2:
		m.ListenPort = rapid.SampledFrom([]int{80, 443}).Draw(t, "typed.default")
	}
	if proto.IsStream() {
		if m.ListenPort == 0 {
			m.ListenPort = base
		}
	} else {
		m.ServerNames = "new.example.com"
	}
	return m
}

type portAnswer struct {
	errs map[string]string
	fix  int
	hint string
	told string
}

// toldPorts：诊断交给模型的每条库内规则的监听端口，按表格顺序。
func toldPorts(t *rapid.T, a *App) string {
	t.Helper()
	var parts []string
	saved, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range saved {
		for _, s := range mappingSummaries([]model.Mapping{m}) {
			parts = append(parts, fmt.Sprintf("%s=%d", s.Protocol, s.ListenPort))
		}
	}
	return strings.Join(parts, " ")
}

// askThePort 在 saved 之上保存 typed，返回应用对监听端口的全部回答：
// 表单的报错、建议改用的端口、引擎绑不上时应用补的那句话，
// 以及诊断交给模型的库内规则端口。
func askThePort(t *rapid.T, saved []model.Mapping, typed model.Mapping) portAnswer {
	t.Helper()
	a := propApp(t)
	for _, m := range saved {
		propStoreRule(t, a, m)
	}
	told := toldPorts(t, a)
	a.OpenForm(nil)
	a.SetForm(FormFromMapping(typed))
	_ = a.SaveForm()
	_, _, _, errs := a.FormState()
	hint := a.bindHint(&engine.ErrBind{
		Port:  wantListenPort(typed),
		Proto: protoName(typed.Protocol),
		Err:   errors.New("address already in use"),
	})
	return portAnswer{errs: errs, fix: a.FormPortFix(), hint: hint, told: told}
}

// formDefaultPort：表单给留空 Web 规则补的端口——冲突检查必须与它一致。
func formDefaultPort(proto model.Protocol) int {
	f := FormFromMapping(model.Mapping{Protocol: proto})
	m, _, _ := f.Validate()
	return m.ListenPort
}

// TestPropBlankWebPortAnswersLikeTheDefaultPort：库里的 Web 规则留空监听端口，
// 与把它写成默认端口，保存新规则时得到的回答必须一样——同样的报错、同样的
// 建议端口、绑定失败时同样的话，诊断告诉模型的端口也一样。
func TestPropBlankWebPortAnswersLikeTheDefaultPort(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		propNoTool(t)
		saved := propSavedRules(t)
		base := rapid.IntRange(20000, 50000).Draw(t, "base")
		typed := propTypedRule(t, base)
		spelled := make([]model.Mapping, len(saved))
		for i, m := range saved {
			spelled[i] = m
			if m.ListenPort == 0 && !m.Protocol.IsStream() {
				spelled[i].ListenPort = formDefaultPort(m.Protocol)
			}
		}
		blank := askThePort(t, saved, typed)
		written := askThePort(t, spelled, typed)
		if !reflect.DeepEqual(blank, written) {
			t.Fatalf("a blank web port and the spelled-out default answer differently:\n blank:  %+v\n spelled: %+v", blank, written)
		}
	})
}
