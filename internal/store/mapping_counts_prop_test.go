package store

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// TestPropMappingCountsMatchOneSceneAtATime 比较一次分组查询与逐场景
// 查询。随机生成的场景中包含没有任何规则的场景，启用和禁用规则都计数。
func TestPropMappingCountsMatchOneSceneAtATime(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		scenes := []string{DefaultWorkspaceID}
		want := map[string]int{DefaultWorkspaceID: 0}
		for i := rapid.IntRange(0, 8).Draw(t, "extraScenes"); i > 0; i-- {
			workspace, err := s.CreateWorkspace(fmt.Sprintf("scene-%d", i))
			if err != nil {
				t.Fatal(err)
			}
			scenes = append(scenes, workspace.ID)
			want[workspace.ID] = 0
		}
		for i := rapid.IntRange(0, 40).Draw(t, "mappings"); i > 0; i-- {
			workspace := rapid.SampledFrom(scenes).Draw(t, "workspace")
			_, err := s.CreateMapping(workspace, model.Mapping{
				Name: fmt.Sprintf("rule-%d", i), Protocol: model.TCP,
				ListenPort: 20000 + i, UpstreamHost: "127.0.0.1", UpstreamPort: 30000 + i,
				Enabled: rapid.Bool().Draw(t, "enabled"),
			})
			if err != nil {
				t.Fatal(err)
			}
			want[workspace]++
		}

		counts, err := s.MappingCountsByWorkspace()
		if err != nil {
			t.Fatal(err)
		}
		for _, workspace := range scenes {
			one, err := s.CountMappings(workspace)
			if err != nil {
				t.Fatal(err)
			}
			if counts[workspace] != want[workspace] || one != want[workspace] {
				t.Fatalf("scene %q: grouped=%d single=%d, want %d", workspace, counts[workspace], one, want[workspace])
			}
		}
		for workspace, count := range counts {
			if count == 0 || count != want[workspace] {
				t.Fatalf("unexpected grouped count scene=%q count=%d, want counts only for nonempty scenes", workspace, count)
			}
		}
	})
}
