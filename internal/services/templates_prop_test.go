package services

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// Exercise the four template operations against a fresh view of the on-disk
// library after each write. Replacing a template keeps exactly one copy.
func TestPropTemplateLibraryPersistsOnlyTheRequestedChange(test *testing.T) {
	rapid.Check(test, func(t *rapid.T) {
		dir := test.TempDir()
		builtin := map[string]model.Template{
			"web": {ID: "web", Category: "Web", Name: "API"},
			"db":  {ID: "db", Category: "DB", Name: "SQL"},
		}
		wantBuiltin := []model.Template{builtin["db"], builtin["web"]}
		for i := range wantBuiltin {
			wantBuiltin[i].Builtin = true
		}
		wantCustom := map[string]model.Template{}
		lib := NewTemplates(builtin, dir)
		steps := rapid.IntRange(2, 16).Draw(t, "steps")
		for step := range steps {
			id := rapid.SampledFrom([]string{"a", "b", "c"}).Draw(t, "custom id")
			if rapid.Bool().Draw(t, "save") {
				tpl := model.Template{ID: id, Name: fmt.Sprintf("配置 %02d", step), Mapping: model.TemplateMapping{Protocol: model.HTTP}}
				if err := lib.Save(tpl); err != nil {
					t.Fatal(err)
				}
				wantCustom[id] = tpl
			} else {
				if err := lib.Delete(id); err != nil {
					t.Fatal(err)
				}
				delete(wantCustom, id)
			}
			lib = NewTemplates(builtin, dir)
			all := lib.List()
			if !slices.Equal(lib.Builtin(), wantBuiltin) || len(all) < len(wantBuiltin) || !slices.Equal(all[:len(wantBuiltin)], wantBuiltin) {
				t.Fatalf("builtin group changed after operation %d: %v", step, all)
			}
			custom := all[len(wantBuiltin):]
			got := map[string]model.Template{}
			for i, tpl := range custom {
				if i > 0 && custom[i-1].Name > tpl.Name {
					t.Fatalf("unordered custom templates: %v", custom)
				}
				got[tpl.ID] = tpl
			}
			if len(custom) != len(wantCustom) || !maps.Equal(got, wantCustom) {
				t.Fatalf("after operation %d: reopened %v, want %v", step, custom, wantCustom)
			}
		}
	})
}
