package appt

import (
	"encoding/json"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// propSecret draws a credential the conversation must never carry out of
// the machine: a marker no other field could produce by accident.
func propSecret(t *rapid.T, label string) string {
	return "SECRET-" + label + "-" + rapid.StringMatching(`[0-9a-f]{12}`).Draw(t, label)
}

// propRuleWithSecrets draws a rule whose every secret-bearing field is
// filled in, so a projection that copies them is caught.
func propRuleWithSecrets(t *rapid.T) (model.Mapping, []string) {
	headers := propSecret(t, "headers")
	passURL := propSecret(t, "passurl")
	cert := propSecret(t, "cert")
	key := propSecret(t, "key")
	extra := propSecret(t, "extra")
	m := model.Mapping{
		ID:              rapid.StringMatching(`id-[0-9]{1,6}`).Draw(t, "id"),
		Name:            rapid.StringMatching(`规则-[0-9]{1,6}`).Draw(t, "name"),
		Group:           rapid.SampledFrom([]string{"", "内网", "数据库"}).Draw(t, "group"),
		Enabled:         rapid.Bool().Draw(t, "enabled"),
		Protocol:        rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP, model.HTTP, model.HTTPS}).Draw(t, "protocol"),
		ListenPort:      rapid.IntRange(1, 65535).Draw(t, "listen"),
		ServerNames:     rapid.SampledFrom([]string{"", "a.example.com", "b.example.com"}).Draw(t, "names"),
		ListenPath:      rapid.SampledFrom([]string{"", "/", "/api"}).Draw(t, "path"),
		UpstreamHost:    rapid.SampledFrom([]string{"10.0.0.5", "db.internal"}).Draw(t, "host"),
		UpstreamPort:    rapid.IntRange(1, 65535).Draw(t, "port"),
		TLSCertPath:     cert,
		TLSKeyPath:      key,
		ProxyHeaders:    "proxy_set_header Authorization \"Bearer " + headers + "\";",
		ProxyPassURL:    "http://10.0.0.9/" + passURL,
		ExtraDirectives: "proxy_set_header X-Api-Key \"" + extra + "\";",
	}
	return m, []string{headers, passURL, cert, key, extra}
}

// TestPropSummariesCarryNoCredential pins the promise the settings page
// makes: what the conversation sends about a rule is a projection, and a
// credential in a header, a pass URL, a TLS path or an extra directive
// never travels with it.
func TestPropSummariesCarryNoCredential(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 5).Draw(t, "rules")
		rules := make([]model.Mapping, 0, n)
		var secrets []string
		for i := 0; i < n; i++ {
			m, s := propRuleWithSecrets(t)
			rules = append(rules, m)
			secrets = append(secrets, s...)
		}
		raw, err := json.Marshal(mappingSummaries(rules))
		if err != nil {
			t.Fatalf("marshal summaries: %v", err)
		}
		got := string(raw)
		for _, s := range secrets {
			if strings.Contains(got, s) {
				t.Fatalf("the summary carries a credential (%q): %s", s, got)
			}
		}
		// And the readable form of one rule is no leakier.
		for _, m := range rules {
			line := mappingSummary(m)
			for _, s := range secrets {
				if strings.Contains(line, s) {
					t.Fatalf("the readable summary carries a credential (%q): %s", s, line)
				}
			}
		}
	})
}

// TestPropSummaryKeepsTheFieldsADraftNeeds pins the other side: dropping
// too much would make the model invent ids and ports. Everything a draft
// may name has to survive the projection unchanged.
func TestPropSummaryKeepsTheFieldsADraftNeeds(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m, _ := propRuleWithSecrets(t)
		out := mappingSummaries([]model.Mapping{m})
		if len(out) != 1 {
			t.Fatalf("one rule projected to %d summaries", len(out))
		}
		s := out[0]
		if s.ID != m.ID || s.Name != m.Name || s.Group != m.Group || s.Enabled != m.Enabled {
			t.Fatalf("identity drifted: %+v from %+v", s, m)
		}
		if s.Protocol != string(m.Protocol) || s.ListenPort != m.ListenPort {
			t.Fatalf("protocol or port drifted: %+v from %+v", s, m)
		}
		if s.ServerNames != m.ServerNames || s.ListenPath != m.ListenPath {
			t.Fatalf("names or path drifted: %+v from %+v", s, m)
		}
		if s.UpstreamHost != m.UpstreamHost || s.UpstreamPort != m.UpstreamPort {
			t.Fatalf("upstream drifted: %+v from %+v", s, m)
		}
		if s.ProxyMode != string(m.ProxyMode) {
			t.Fatalf("proxy mode drifted: %q from %q", s.ProxyMode, m.ProxyMode)
		}
	})
}

// TestPropWireTurnsKeepTheSummaryFirst pins how the summary travels: it
// leads the request, and the conversation follows it whole.
func TestPropWireTurnsKeepTheSummaryFirst(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		for i := 0; i < n; i++ {
			m, _ := propRuleWithSecrets(t)
			// The store hands out the ids; a drawn one can repeat.
			m.ID = ""
			if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
				t.Fatalf("create rule %d: %v", i, err)
			}
		}
		if err := a.Reload(); err != nil {
			t.Fatalf("reload: %v", err)
		}
		a.mu.Lock()
		turns := a.wireTurnsLocked()
		a.mu.Unlock()
		if len(turns) == 0 {
			t.Fatalf("the wire carries no turns")
		}
		if !strings.Contains(turns[0].Content, "映射摘要") {
			t.Fatalf("the summary must lead the request: %q", turns[0].Content)
		}
	})
}
