package app

import (
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
)

// propFreePort returns a port nothing is listening on, so a saved rule
// passes the conflict probe rather than tripping over the machine. It
// draws from below the ephemeral range, which the kernel does not hand out
// to other processes behind the test's back, and still asks the engine's
// probe: a port held on one address only (127.0.0.1) passes a wildcard
// bind and the save is refused all the same.
func propFreePort(t *rapid.T, label string, avoid ...int) int {
	for i := 0; i < 50; i++ {
		port := rapid.IntRange(1024, 32000).Draw(t, label+"Port")
		clash := false
		for _, a := range avoid {
			if a == port {
				clash = true
			}
		}
		if clash {
			continue
		}
		if !engine.PortFree(port, false) {
			continue
		}
		return port
	}
	t.Fatalf("could not find a free %s port", label)
	return 0
}

// propStoredRule creates one rule in the active scene and returns it.
func propStoredRule(t *rapid.T, a *App, listen int) model.Mapping {
	m, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
		Name:         "规则-" + rapid.StringMatching(`[A-Za-z]{2,6}`).Draw(t, "name"),
		Group:        rapid.SampledFrom([]string{"", "内网", "数据库"}).Draw(t, "group"),
		Protocol:     model.TCP,
		Enabled:      true,
		ListenPort:   listen,
		UpstreamHost: "10.0.0.7",
		UpstreamPort: 6379,
		ProxyMode:    model.ProxyStandard,
	})
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	return m
}

// TestPropUpdateDraftOpensAsAnEditAndSavesInPlace pins the promise the
// form makes when it opens an update draft: it is the rule the user is
// looking at, so saving changes that rule. Opening it as a new mapping
// saved a second copy and left the original untouched.
func TestPropUpdateDraftOpensAsAnEditAndSavesInPlace(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		ws := a.ActiveWorkspace()
		orig := propStoredRule(t, a, propFreePort(t, "listen"))
		newHost := rapid.SampledFrom([]string{"10.0.0.8", "10.0.0.9"}).Draw(t, "newHost")
		newPort := rapid.IntRange(5000, 6000).Draw(t, "newPort")

		drafts, note := a.chatDraftsOf(ws, propUpdateReply(orig.ID, newHost, newPort))
		if len(drafts) != 1 {
			t.Fatalf("got %d drafts (note %q), want 1", len(drafts), note)
		}
		a.OpenDraftForm(drafts[0])

		open, editing, _, _ := a.FormState()
		if !open {
			t.Fatal("the draft did not open a form")
		}
		if editing == nil {
			t.Fatal("an update draft opened as a new mapping: saving it would add a second copy of the rule")
		}
		if editing.ID != orig.ID {
			t.Fatalf("the form edits %q, want the draft's target %q", editing.ID, orig.ID)
		}

		if err := a.SaveForm(); err != nil {
			t.Fatalf("save: %v", err)
		}
		list, err := a.Store.ListMappings(ws)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("%d rules after saving an update draft, want 1: %+v", len(list), list)
		}
		got := list[0]
		if got.ID != orig.ID {
			t.Fatalf("the saved rule is a different row (%q, want %q)", got.ID, orig.ID)
		}
		if got.UpstreamHost != newHost || got.UpstreamPort != newPort {
			t.Fatalf("upstream = %s:%d, want the change %s:%d", got.UpstreamHost, got.UpstreamPort, newHost, newPort)
		}
		if got.ListenPort != orig.ListenPort || got.Name != orig.Name {
			t.Fatalf("an omitted field changed: %+v, original %+v", got, orig)
		}
	})
}

// TestPropCreateDraftOpensAsANewMapping pins the other half: a create
// draft has no row behind it, so saving it adds exactly one rule and
// leaves the rules already stored alone.
func TestPropCreateDraftOpensAsANewMapping(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		ws := a.ActiveWorkspace()
		first := propFreePort(t, "stored")
		orig := propStoredRule(t, a, first)
		listen := propFreePort(t, "draft", first)
		a.OpenDraftForm(AIDraft{
			Operation: "create",
			Mapping: model.Mapping{
				Name: "新规则", Protocol: model.TCP, Enabled: true,
				ListenPort:   listen,
				UpstreamHost: "10.0.2.1", UpstreamPort: 8080,
				ProxyMode: model.ProxyStandard,
			},
		})
		open, editing, _, _ := a.FormState()
		if !open {
			t.Fatal("the draft did not open a form")
		}
		if editing != nil {
			t.Fatalf("a create draft opened as an edit of %q", editing.ID)
		}
		if err := a.SaveForm(); err != nil {
			_, _, _, errs := a.FormState()
			t.Fatalf("save: %v (%v)", err, errs)
		}
		list, err := a.Store.ListMappings(ws)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(list) != 2 {
			t.Fatalf("%d rules after saving a create draft, want 2", len(list))
		}
		var kept *model.Mapping
		for i := range list {
			if list[i].ID == orig.ID {
				kept = &list[i]
			}
		}
		if kept == nil {
			t.Fatal("the rule that was already stored is gone")
		}
		if kept.UpstreamHost != orig.UpstreamHost || kept.ListenPort != orig.ListenPort {
			t.Fatalf("the stored rule was changed by a create draft: %+v", *kept)
		}
	})
}
