package app

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// flyoutHealths are the statuses a rule can carry into the panel, the
// zero value of one built in memory included: the panel reads whatever
// the last check left on a rule, and a rule the checker no longer looks
// at keeps what that was.
var flyoutHealths = []model.HealthStatus{
	"", model.HealthUnknown, model.HealthHealthy, model.HealthUnhealthy, model.HealthChecking, model.HealthOff,
}

// propFlyoutRules draws a rule book for the panel to summarize: rules on
// or off, with or without a listen port, each carrying one of the
// statuses.
func propFlyoutRules(t *rapid.T) []model.Mapping {
	n := rapid.IntRange(0, 12).Draw(t, "rules")
	rules := make([]model.Mapping, n)
	for i := range rules {
		var port int
		if rapid.Bool().Draw(t, "ported") {
			port = rapid.IntRange(1, 65535).Draw(t, "port")
		}
		rules[i] = model.Mapping{
			ID:           fmt.Sprintf("rule-%d", i),
			Name:         rapid.StringOfN(rapid.RuneFrom([]rune("规则映射库站abc")), 1, 8, 64).Draw(t, "name"),
			Enabled:      rapid.Bool().Draw(t, "enabled"),
			ListenPort:   port,
			HealthStatus: rapid.SampledFrom(flyoutHealths).Draw(t, "health"),
		}
	}
	return rules
}

// countIn reads the rule count out of the panel's headline,
// "<state> · <n> 条映射"; ok is false for a headline of any other shape.
func countIn(headline string) (n int, ok bool) {
	_, tail, found := strings.Cut(headline, " · ")
	if !found {
		return 0, false
	}
	tail, found = strings.CutSuffix(tail, " 条映射")
	if !found {
		return 0, false
	}
	n, err := strconv.Atoi(tail)
	return n, err == nil
}

// failuresIn reads the count out of the panel's failure line,
// "<n> 条映射健康检查失败"; ok is false for a detail of any other shape.
func failuresIn(detail string) (n int, ok bool) {
	head, found := strings.CutSuffix(detail, " 条映射健康检查失败")
	if !found {
		return 0, false
	}
	n, err := strconv.Atoi(head)
	return n, err == nil
}

// TestPropFlyoutSummaryCountsWhatCanRun pins the tray panel's two lines
// to the rule book they summarize, for any rule book. The headline's
// count is the number of rules that can run — on, with a listen port —
// whatever their health, and the rule count of two halves adds up to the
// whole. The detail line names the worst finding: the unhealthy rules by
// number, unsaved changes when none is unhealthy, calm otherwise.
//
// flyoutSummary has read this way since the panel was written (430a1b9)
// and no later commit changed it: this is an audit of a pure function,
// not the regression test of a fix.
func TestPropFlyoutSummaryCountsWhatCanRun(t *testing.T) {
	// Every one-rule book, so the cases a random draw may miss are still
	// checked: one rule is on or off, ported or not, in each status.
	for _, enabled := range []bool{false, true} {
		for _, port := range []int{0, 8443} {
			for _, health := range flyoutHealths {
				for _, dirty := range []bool{false, true} {
					rule := model.Mapping{Name: "唯一规则", Enabled: enabled, ListenPort: port, HealthStatus: health}
					assertFlyoutSummary(t, "one rule", []model.Mapping{rule}, "running", dirty)
				}
			}
		}
	}
	// The book with no rule at all, as a nil slice and as an empty one.
	assertFlyoutSummary(t, "no rule", nil, "stopped", false)
	assertFlyoutSummary(t, "no rule", []model.Mapping{}, "stopped", true)

	rapid.Check(t, func(t *rapid.T) {
		rules := propFlyoutRules(t)
		dirty := rapid.Bool().Draw(t, "dirty")
		engine := "stopped"
		if rapid.Bool().Draw(t, "running") {
			engine = "running"
		}
		assertFlyoutSummary(t, fmt.Sprintf("%d rules", len(rules)), rules, engine, dirty)

		// The count of the whole is the sum of the counts of two halves:
		// a count that depended on which rules sit beside a rule would
		// not add up.
		if len(rules) == 0 {
			return
		}
		split := rapid.IntRange(0, len(rules)).Draw(t, "split")
		whole, _ := flyoutSummary(engine, rules, dirty)
		head, _ := flyoutSummary(engine, rules[:split], dirty)
		tail, _ := flyoutSummary(engine, rules[split:], dirty)
		n, ok := countIn(whole)
		h, okH := countIn(head)
		k, okT := countIn(tail)
		if !ok || !okH || !okT || h+k != n {
			t.Fatalf("split at %d of %d rules: the halves count %d and %d rules, the whole counts %d",
				split, len(rules), h, k, n)
		}
	})
}

// assertFlyoutSummary checks the panel's two lines for one rule book
// against the book itself.
func assertFlyoutSummary(t rapid.TB, what string, rules []model.Mapping, engine string, dirty bool) {
	t.Helper()
	runnable, down := 0, 0
	for _, m := range rules {
		if m.Enabled && m.ListenPort != 0 {
			runnable++
		}
		if m.HealthStatus == model.HealthUnhealthy {
			down++
		}
	}
	headline, detail := flyoutSummary(engine, rules, dirty)
	state := "转发已停止"
	if engine == "running" {
		state = "转发运行中"
	}
	n, ok := countIn(headline)
	if !ok || headline != fmt.Sprintf("%s · %d 条映射", state, n) {
		t.Fatalf("%s, engine %q: headline %q is not %q with a count", what, engine, headline, state)
	}
	if n != runnable {
		t.Fatalf("%s, engine %q: %d of %d rules are on with a listen port, the headline counts %d: %+v",
			what, engine, runnable, len(rules), n, rules)
	}
	failed, isFailures := failuresIn(detail)
	if down == 0 {
		want := "规则与配置一致"
		if dirty {
			want = "有未应用的更改"
		}
		if isFailures || detail != want {
			t.Fatalf("%s: no rule is unhealthy and dirty=%v, the detail is %q, want %q", what, dirty, detail, want)
		}
		return
	}
	if !isFailures || failed != down {
		t.Fatalf("%s: %d rules are unhealthy, the detail is %q, want %d 条映射健康检查失败", what, down, detail, down)
	}
}
