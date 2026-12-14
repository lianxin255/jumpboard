package app

import (
	"fmt"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/store"
	"pgregory.net/rapid"
)

// TestPropMappingCountsSnapshotTracksReload compares the counts published
// with the scene list against an independent one-scene query. A direct
// write followed by Reload must become visible, and disabled rules count.
func TestPropMappingCountsSnapshotTracksReload(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		scenes := []string{store.DefaultWorkspaceID}
		for i := rapid.IntRange(0, 6).Draw(t, "extraScenes"); i > 0; i-- {
			workspace, err := a.Store.CreateWorkspace(fmt.Sprintf("scene-%d", i))
			if err != nil {
				t.Fatal(err)
			}
			scenes = append(scenes, workspace.ID)
		}
		for i := rapid.IntRange(0, 30).Draw(t, "mappings"); i > 0; i-- {
			workspace := rapid.SampledFrom(scenes).Draw(t, "workspace")
			if _, err := a.Store.CreateMapping(workspace, model.Mapping{
				Name: fmt.Sprintf("rule-%d", i), Protocol: model.TCP,
				ListenPort: 20000 + i, UpstreamHost: "127.0.0.1", UpstreamPort: 30000 + i,
				Enabled: rapid.Bool().Draw(t, "enabled"),
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Ensure the scene chosen below has a row, even when the random
		// sample generated no mappings at all.
		workspace := rapid.SampledFrom(scenes).Draw(t, "directWriteScene")
		if _, err := a.Store.CreateMapping(workspace, model.Mapping{
			Name: "baseline", Protocol: model.TCP, ListenPort: 19000,
			UpstreamHost: "127.0.0.1", UpstreamPort: 19001, Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := a.Reload(); err != nil {
			t.Fatal(err)
		}

		counts := a.MappingCountsByWorkspace()
		for _, workspace := range scenes {
			want, err := a.Store.CountMappings(workspace)
			if err != nil {
				t.Fatal(err)
			}
			if got := counts[workspace]; got != want {
				t.Fatalf("scene %q: snapshot=%d, direct=%d", workspace, got, want)
			}
		}

		before := counts[workspace]
		if _, err := a.Store.CreateMapping(workspace, model.Mapping{
			Name: "after-snapshot", Protocol: model.TCP, ListenPort: 19002,
			UpstreamHost: "127.0.0.1", UpstreamPort: 19003, Enabled: false,
		}); err != nil {
			t.Fatal(err)
		}
		if got := a.MappingCountsByWorkspace()[workspace]; got != before {
			t.Fatalf("snapshot changed before Reload: got %d, want %d", got, before)
		}
		if err := a.Reload(); err != nil {
			t.Fatal(err)
		}
		if got := a.MappingCountsByWorkspace()[workspace]; got != before+1 {
			t.Fatalf("scene %q after Reload: snapshot=%d, want %d", workspace, got, before+1)
		}
	})
}
