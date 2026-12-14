package app

import (
	"fmt"
	"slices"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
)

// Spec exposes the rule set the engine would run, for the export.
func (a *App) Spec() (engine.Spec, error) { return a.spec() }

// EffectiveListenPort 是规则实际监听的端口，也是「这条规则监听哪个端口」唯一的出处：
// 填了就是填的那个；留空的 Web 规则是协议默认端口（HTTP 80、HTTPS 443）；
// 留空的 TCP/UDP 规则没有端口，返回 0。
func EffectiveListenPort(m model.Mapping) int {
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

// spec builds the engine's rule set from the database.
//
// A whitelist that is on with no addresses is refused: it would block
// every client, including the administrator.
func (a *App) spec() (engine.Spec, error) {
	var wl []string
	if a.Store.WhitelistOn() {
		ips, err := a.Store.EnabledWhitelistIPs()
		if err != nil {
			return engine.Spec{}, err
		}
		if len(ips) == 0 {
			return engine.Spec{}, fmt.Errorf("白名单已开启但没有任何 IP，请先添加或在设置里关闭白名单")
		}
		wl = ips
	}
	mappings, err := a.Store.ListEnabledMappings(a.ActiveWorkspace())
	if err != nil {
		return engine.Spec{}, err
	}
	// 只改交给引擎的副本：留空的 Web 规则带着默认端口进 spec，库里仍是 0。
	for i := range mappings {
		mappings[i].ListenPort = EffectiveListenPort(mappings[i])
	}
	runnable := slices.DeleteFunc(mappings, func(m model.Mapping) bool { return m.ListenPort == 0 })
	if len(runnable) == 0 {
		runnable = []model.Mapping{}
	}
	return engine.Spec{
		Mappings:     runnable,
		WhitelistIPs: wl,
		LogDir:       a.Paths.LogsDir,
	}, nil
}
