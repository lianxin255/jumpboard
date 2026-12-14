package app

import (
	"encoding/json"
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// draftField is a field of a rule that an update draft may give: how a
// value is drawn, how it is written into a rule, and how it is read back.
// The values are drawn already in the form the rule keeps them, so what
// the draft has to hold for a given field is the value itself.
type draftField struct {
	name string
	draw func(q *rapid.T, label string) any
	set  func(m *model.Mapping, v any)
	get  func(m model.Mapping) any
}

func textDraftField(name, pattern string, set func(*model.Mapping, string), get func(model.Mapping) string) draftField {
	return draftField{name, func(q *rapid.T, label string) any { return rapid.StringMatching(pattern).Draw(q, label) },
		func(m *model.Mapping, v any) { set(m, v.(string)) }, func(m model.Mapping) any { return get(m) }}
}

func portDraftField(name string, set func(*model.Mapping, int), get func(model.Mapping) int) draftField {
	return draftField{name, func(q *rapid.T, label string) any { return rapid.IntRange(1024, 65535).Draw(q, label) },
		func(m *model.Mapping, v any) { set(m, v.(int)) }, func(m model.Mapping) any { return get(m) }}
}

// optionalDraftFields may be given by the model or left out. The upstream
// is not among them: a draft that gives no upstream is dropped, and the
// protocol has to be given for the draft to be read at all.
var optionalDraftFields = []draftField{
	textDraftField("name", `[a-z]{2,8}`, func(m *model.Mapping, v string) { m.Name = v }, func(m model.Mapping) string { return m.Name }),
	textDraftField("group", `[a-z]{0,6}`, func(m *model.Mapping, v string) { m.Group = v }, func(m model.Mapping) string { return m.Group }),
	portDraftField("listenPort", func(m *model.Mapping, v int) { m.ListenPort = v }, func(m model.Mapping) int { return m.ListenPort }),
	textDraftField("serverNames", `[a-z]{1,6}\.example`, func(m *model.Mapping, v string) { m.ServerNames = v }, func(m model.Mapping) string { return m.ServerNames }),
	textDraftField("listenPath", `/[a-z]{1,6}`, func(m *model.Mapping, v string) { m.ListenPath = v }, func(m model.Mapping) string { return m.ListenPath }),
	{"proxyMode", func(q *rapid.T, label string) any {
		return rapid.SampledFrom([]string{"standard", "minimal"}).Draw(q, label)
	},
		func(m *model.Mapping, v any) { m.ProxyMode = model.ProxyMode(v.(string)) }, func(m model.Mapping) any { return string(m.ProxyMode) }},
	textDraftField("extraDirectives", `proxy_[a-z_]+ [0-9]+[smh];`, func(m *model.Mapping, v string) { m.ExtraDirectives = v }, func(m model.Mapping) string { return m.ExtraDirectives }),
	{"enabled", func(q *rapid.T, label string) any { return rapid.Bool().Draw(q, label) },
		func(m *model.Mapping, v any) { m.Enabled = v.(bool) }, func(m model.Mapping) any { return m.Enabled }},
}

// assertInherited checks what a draft carries over from the rule whatever
// the model says: the rule's identity and history, and the settings a
// draft has no field for.
func assertInherited(q *rapid.T, got, original model.Mapping) {
	pairs := []struct {
		name          string
		got, original any
	}{
		{"ID", got.ID, original.ID}, {"SortOrder", got.SortOrder, original.SortOrder},
		{"CreatedAt", got.CreatedAt, original.CreatedAt}, {"UpdatedAt", got.UpdatedAt, original.UpdatedAt},
		{"Protocol", got.Protocol, original.Protocol},
		{"TLSCertPath", got.TLSCertPath, original.TLSCertPath}, {"TLSKeyPath", got.TLSKeyPath, original.TLSKeyPath},
		{"ProxyHeaders", got.ProxyHeaders, original.ProxyHeaders}, {"ProxyPassURL", got.ProxyPassURL, original.ProxyPassURL},
		{"RedirectHTTP", got.RedirectHTTP, original.RedirectHTTP},
		{"HealthCheckEnabled", got.HealthCheckEnabled, original.HealthCheckEnabled},
		{"HealthCheckIntervalSec", got.HealthCheckIntervalSec, original.HealthCheckIntervalSec},
		{"HealthCheckTargetPath", got.HealthCheckTargetPath, original.HealthCheckTargetPath},
		{"HealthCheckExpectedCode", got.HealthCheckExpectedCode, original.HealthCheckExpectedCode},
	}
	for _, p := range pairs {
		if p.got != p.original {
			q.Fatalf("the draft's %s is %v, want the rule's %v: an update carries it over", p.name, p.got, p.original)
		}
	}
}

// TestPropAnUpdateDraftChangesOnlyTheFieldsTheModelGave states what an
// update draft keeps. It starts from the whole rule, and a field the
// model left out keeps the rule's value; a field the model gave holds
// what the model said (73add61, whose first form let an omitted name or
// listen port fall to a placeholder or to zero). Every optional field is
// given or left out on its own, over rules whose own values differ from
// what the model may say, so keeping and replacing are both told apart.
// What is expected is the value the model said or the rule as the store
// holds it, never a second reading of the parser.
//
// A change to production code that makes this fail: starting the update
// from the draft's mapping alone, or restoring an omitted field only when
// the draft's value is empty instead of when the model left the key out.
func TestPropAnUpdateDraftChangesOnlyTheFieldsTheModelGave(t *testing.T) {
	rapid.Check(t, func(q *rapid.T) {
		a := propApp(q)
		scene := a.ActiveWorkspace()
		rule := model.Mapping{Protocol: model.Protocol(rapid.SampledFrom([]string{"tcp", "udp", "http"}).Draw(q, "protocol of the rule"))}
		for _, f := range optionalDraftFields {
			f.set(&rule, f.draw(q, "the rule's "+f.name))
		}
		if rule.Protocol != model.HTTP {
			// Only a web rule has a server name and a path.
			rule.ServerNames, rule.ListenPath = "", ""
		}
		rule.UpstreamHost = fmt.Sprintf("10.0.0.%d", rapid.IntRange(1, 254).Draw(q, "the rule's upstreamHost"))
		rule.UpstreamPort = rapid.IntRange(1024, 65535).Draw(q, "the rule's upstreamPort")
		rule.RedirectHTTP = rapid.Bool().Draw(q, "the rule's redirectHttp")
		created, err := a.Store.CreateMapping(scene, rule)
		if err != nil {
			q.Fatalf("creating the rule: %v", err)
		}
		original, err := a.Store.GetMappingIn(scene, created.ID)
		if err != nil {
			q.Fatalf("reading the rule back: %v", err)
		}

		// What the model says: the protocol and a new upstream always, and
		// each optional field on its own.
		said := map[string]any{"operation": "update", "targetId": original.ID, "protocol": string(original.Protocol), "explanation": "改一下"}
		for _, f := range optionalDraftFields {
			if !rapid.Bool().Draw(q, "the model gives "+f.name) {
				continue
			}
			value := f.draw(q, "the model's "+f.name)
			said[f.name] = value
		}
		host := fmt.Sprintf("10.0.0.%d", rapid.IntRange(1, 254).Draw(q, "the model's upstreamHost"))
		upstreamPort := rapid.IntRange(1024, 65535).Draw(q, "the model's upstreamPort")
		said["upstreamHost"], said["upstreamPort"] = host, upstreamPort
		body, err := json.Marshal(map[string]any{"drafts": []any{said}})
		if err != nil {
			q.Fatalf("encoding the reply: %v", err)
		}
		drafts, note := a.chatDraftsOf(scene, "改一下。\n```json\n"+string(body)+"\n```")
		if len(drafts) != 1 {
			q.Fatalf("got %d drafts from %s, want 1; note: %s", len(drafts), body, note)
		}
		draft := drafts[0]
		if draft.Operation != "update" || draft.TargetID != original.ID {
			q.Fatalf("the draft is a %s of %q, want an update of %q", draft.Operation, draft.TargetID, original.ID)
		}
		if draft.Original == nil || *draft.Original != original {
			q.Fatalf("the draft does not carry the rule it updates: %+v", draft.Original)
		}
		for _, f := range optionalDraftFields {
			if given, ok := said[f.name]; ok {
				if got := f.get(draft.Mapping); got != given {
					q.Fatalf("the model gave %s as %v: the draft holds %v", f.name, given, got)
				}
			} else if got, kept := f.get(draft.Mapping), f.get(original); got != kept {
				q.Fatalf("the model left %s out: the draft holds %v, want the rule's %v", f.name, got, kept)
			}
		}
		if draft.Mapping.UpstreamHost != host || draft.Mapping.UpstreamPort != upstreamPort {
			q.Fatalf("the draft's upstream is %s:%d, want the model's %s:%d", draft.Mapping.UpstreamHost, draft.Mapping.UpstreamPort, host, upstreamPort)
		}
		assertInherited(q, draft.Mapping, original)
	})
}
