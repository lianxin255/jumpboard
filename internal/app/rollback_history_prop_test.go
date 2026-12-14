package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/nginx"
)

// 回滚和应用各创建一份快照，其余空间保留原历史的最新前缀。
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
		for i, n := 0, rapid.OneOf(rapid.IntRange(1, 8), rapid.IntRange(47, 52)).Draw(t, "history"); i < n; i++ {
			if err := a.Store.AddSnapshot(fmt.Sprintf("# history-%d\n%s", i, empty), "manual"); err != nil {
				t.Fatal(err)
			}
		}
		before, err := a.Store.ListSnapshots(-1)
		if err != nil {
			t.Fatal(err)
		}
		target := before[rapid.IntRange(0, len(before)-1).Draw(t, "target")]
		if err := a.RollbackSnapshot(target); err != nil {
			t.Fatalf("回滚：%v", err)
		}
		after, err := a.Store.ListSnapshots(-1)
		if err != nil {
			t.Fatal(err)
		}
		wantOld := before[:min(len(before), 48)]
		if len(after) != 2+len(wantOld) || after[0].Reason != "apply" || after[1].Reason != "rollback" {
			t.Fatalf("历史 %d → %d，期望前两份为 apply、rollback，总数 %d", len(before), len(after), 2+len(wantOld))
		}
		if !slices.Equal(after[2:], wantOld) {
			t.Fatalf("回滚后保留的 %d 份旧快照与原历史的最新前缀不符", len(wantOld))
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
		if withoutTimestamp(after[1].Content) != withoutTimestamp(previous) {
			t.Fatal("rollback 快照与回滚前的配置不符")
		}
		mappings, err := a.Store.ListMappings(a.ActiveWorkspace())
		if err != nil || len(mappings) != 0 {
			t.Fatalf("空快照未恢复：mappings=%v err=%v", mappings, err)
		}
	})
}
