package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lianxin255/jumpboard/internal/model"
)

// Compare every pair, including a no-op and clearing the last directive.
func TestPropDraftReviewShowsProxyChanges(t *testing.T) {
	var mappings []model.Mapping
	for _, mode := range []model.ProxyMode{model.ProxyStandard, model.ProxyMinimal, model.ProxyCustom} {
		for _, extra := range []string{"", "proxy_read_timeout 5s;", "proxy_buffering off;"} {
			mappings = append(mappings, model.Mapping{ProxyMode: mode, ExtraDirectives: extra})
		}
	}
	tokens := TokensFor(ThemeLight, false)
	display := func(value string) string {
		if value == "" {
			return "(空)"
		}
		return value
	}
	for _, before := range mappings {
		for _, after := range mappings {
			draft := AIDraft{Original: &before, Mapping: after}
			frame := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Children(func() { (&View{}).chatDraftDiff(c, tokens, draft) })
			}, 800, 400)
			var want []string
			if before.ProxyMode != after.ProxyMode {
				want = append(want, "代理模式", before.ProxyMode.Label(), "→", after.ProxyMode.Label())
			}
			if before.ExtraDirectives != after.ExtraDirectives {
				want = append(want, "附加指令", display(before.ExtraDirectives), "→", display(after.ExtraDirectives))
			}
			if got := frame.Texts(); !slices.Equal(got, want) {
				t.Fatalf("mode %s → %s, directives %q → %q: rendered %q, want %q",
					before.ProxyMode, after.ProxyMode, before.ExtraDirectives, after.ExtraDirectives, got, want)
			}
		}
	}
}
