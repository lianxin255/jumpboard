package appt

import (
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// propUpdateReply is a model reply that changes only the upstream of the
// rule with the given id, so every other field is "not mentioned".
func propUpdateReply(targetID, host string, port int) string {
	return "改一下上游。\n```json\n{\"drafts\":[{\"operation\":\"update\",\"targetId\":\"" + targetID +
		"\",\"protocol\":\"tcp\",\"upstreamHost\":\"" + host + "\",\"upstreamPort\":" + itoa(port) + "}]}\n```"
}

// TestPropUpdateDraftKeepsEveryOmittedField pins what "not mentioned"
// means in an update draft: unchanged, not cleared. The reply names the
// upstream only, so the name, the port the rule listens on and the
// tuning fields all have to come back exactly as stored.
func TestPropUpdateDraftKeepsEveryOmittedField(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		ws := a.ActiveWorkspace()
		orig, err := a.Store.CreateMapping(ws, model.Mapping{
			Name:            "生产 " + rapid.StringMatching(`[A-Za-z]{1,6}`).Draw(t, "name"),
			Group:           rapid.SampledFrom([]string{"", "内网", "数据库"}).Draw(t, "group"),
			Protocol:        model.TCP,
			Enabled:         rapid.Bool().Draw(t, "enabled"),
			ListenPort:      rapid.IntRange(1024, 65535).Draw(t, "listen"),
			ServerNames:     rapid.SampledFrom([]string{"", "a.example.com"}).Draw(t, "names"),
			ListenPath:      rapid.SampledFrom([]string{"/", "/api"}).Draw(t, "path"),
			UpstreamHost:    "10.0.0.7",
			UpstreamPort:    6379,
			ProxyMode:       model.ProxyStandard,
			ExtraDirectives: rapid.SampledFrom([]string{"", "proxy_read_timeout 1h;"}).Draw(t, "extra"),
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		newHost := rapid.SampledFrom([]string{"10.0.0.8", "10.0.0.9"}).Draw(t, "newHost")
		drafts, note := a.chatDraftsOf(ws, propUpdateReply(orig.ID, newHost, 6380))
		if len(drafts) != 1 {
			t.Fatalf("got %d drafts (note %q), want 1", len(drafts), note)
		}
		got := drafts[0].Mapping
		if got.Name != orig.Name {
			t.Fatalf("name = %q, want the original %q", got.Name, orig.Name)
		}
		if got.ListenPort != orig.ListenPort {
			t.Fatalf("listen port = %d, want the original %d", got.ListenPort, orig.ListenPort)
		}
		if got.Group != orig.Group || got.ServerNames != orig.ServerNames ||
			got.ListenPath != orig.ListenPath || got.ProxyMode != orig.ProxyMode ||
			got.ExtraDirectives != orig.ExtraDirectives || got.Enabled != orig.Enabled {
			t.Fatalf("an omitted field changed: got %+v, original %+v", got, orig)
		}
		if got.UpstreamHost != newHost || got.UpstreamPort != 6380 {
			t.Fatalf("the named change was lost: %s:%d", got.UpstreamHost, got.UpstreamPort)
		}
	})
}

// TestPropDraftNeverReachesAnotherScene pins the boundary the conversation
// keeps: an update draft belongs to the scene it was asked in, so an id
// naming a rule of another scene is dropped, not applied.
func TestPropDraftNeverReachesAnotherScene(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		own := a.ActiveWorkspace()
		other, err := a.Store.CreateWorkspace("另一个场景")
		if err != nil {
			t.Fatalf("create scene: %v", err)
		}
		foreign, err := a.Store.CreateMapping(other.ID, model.Mapping{
			Name: "别人的规则", Protocol: model.TCP, Enabled: true,
			ListenPort:   15000 + rapid.IntRange(0, 999).Draw(t, "port"),
			UpstreamHost: "10.1.1.1", UpstreamPort: 80,
		})
		if err != nil {
			t.Fatalf("create foreign rule: %v", err)
		}
		drafts, note := a.chatDraftsOf(own, propUpdateReply(foreign.ID, "10.1.1.2", 81))
		if len(drafts) != 0 {
			t.Fatalf("a draft from another scene came through: %+v", drafts)
		}
		if note == "" {
			t.Fatalf("the drop must be reported, not silent")
		}
		if !strings.Contains(note, "目标规则") {
			t.Fatalf("the note does not say why: %q", note)
		}
	})
}
