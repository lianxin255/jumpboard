package store

import (
	"errors"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// A rule belongs to one scene. Reading it "in" another scene must come
// back empty-handed rather than handing over a rule the user is not
// looking at.
func TestPropARuleIsOnlyReadableInsideItsOwnScene(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := openProp(t)
		other, err := s.CreateWorkspace("other")
		if err != nil {
			t.Fatalf("creating the other scene: %v", err)
		}
		home := rapid.SampledFrom([]string{DefaultWorkspaceID, other.ID}).Draw(t, "home scene")
		created, err := s.CreateMapping(home, model.Mapping{
			Name:         rapid.StringN(1, 12, 24).Draw(t, "name"),
			Protocol:     model.TCP,
			ListenPort:   9200,
			UpstreamHost: "10.0.0.1",
			UpstreamPort: 22,
			Enabled:      true,
		})
		if err != nil {
			t.Fatalf("creating the rule: %v", err)
		}
		scene := rapid.SampledFrom([]string{DefaultWorkspaceID, other.ID}).Draw(t, "scene asked")

		got, err := s.GetMappingIn(scene, created.ID)
		if scene == home {
			if err != nil {
				t.Fatalf("reading a rule inside its own scene: %v", err)
			}
			if got != created {
				t.Fatalf("got %+v, want %+v", got, created)
			}
			return
		}
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("reading a rule of another scene returned (%+v, %v), want not found", got, err)
		}
		if got != (model.Mapping{}) {
			t.Fatalf("a rule of another scene leaked: %+v", got)
		}
		if _, err := s.GetMappingIn(scene, "no-such-rule"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a missing id returned %v, want not found", err)
		}
	})
}
