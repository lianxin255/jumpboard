package appt

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/nginx"
)

// 历史总量保持在裁剪阈值以内；回滚要留下被替换的配置，旧历史也要保留。
func TestPropRollbackKeepsTheConfigurationItReplaces(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		for i, n := 0, rapid.IntRange(1, 5).Draw(t, "rules"); i < n; i++ {
			if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
				Name: fmt.Sprintf("before-%d", i), Protocol: model.TCP, Enabled: true,
				ListenPort: 21000 + i, UpstreamHost: "127.0.0.1", UpstreamPort: 3306,
			}); err != nil {
				t.Fatal(err)
			}
		}
		previous, _, err := a.NginxExport()
		if err != nil {
			t.Fatal(err)
		}
		// 回到空规则，不绑定端口；回滚前的配置只导出，不启动监听。
		empty := nginx.Generate(nil, nginx.GenOptions{})
		for i, n := 0, rapid.IntRange(1, 8).Draw(t, "history"); i < n; i++ {
			if err := a.Store.AddSnapshot(fmt.Sprintf("# history-%d\n%s", i, empty), "manual"); err != nil {
				t.Fatal(err)
			}
		}
		before, err := a.Store.ListSnapshots(50)
		if err != nil {
			t.Fatal(err)
		}
		target := before[rapid.IntRange(0, len(before)-1).Draw(t, "target")]
		if err := a.RollbackSnapshot(target); err != nil {
			t.Fatalf("回滚：%v", err)
		}
		after, err := a.Store.ListSnapshots(50)
		if err != nil {
			t.Fatal(err)
		}
		byID := make(map[string]model.Snapshot, len(after))
		for _, sn := range after {
			byID[sn.ID] = sn
		}
		for _, sn := range before {
			if got, ok := byID[sn.ID]; !ok || got != sn {
				t.Fatalf("回滚丢失或改变旧快照 %s：got=%+v want=%+v", sn.ID, got, sn)
			}
		}
		withoutTimestamp := func(conf string) string {
			lines := strings.Split(conf, "\n")
			for i, line := range lines {
				if strings.HasPrefix(line, "# 生成时间: ") {
					lines[i] = "# 生成时间: <capture>"
				}
			}
			return strings.Join(lines, "\n")
		}
		kept := 0
		for _, sn := range after {
			if sn.Reason == "rollback" && withoutTimestamp(sn.Content) == withoutTimestamp(previous) {
				kept++
			}
		}
		if kept != 1 {
			t.Fatalf("回滚前配置应恰有一条 rollback 快照，得到 %d 条（历史 %d → %d）", kept, len(before), len(after))
		}
		mappings, err := a.Store.ListMappings(a.ActiveWorkspace())
		if err != nil || len(mappings) != 0 {
			t.Fatalf("空快照未恢复：mappings=%v err=%v", mappings, err)
		}
	})
}
