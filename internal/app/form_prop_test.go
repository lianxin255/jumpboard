package app

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// propPortGen is a port as the form's text field carries it.
func propPortGen() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		return itoa(rapid.IntRange(1, 65535).Draw(t, "port"))
	})
}

// propPort draws one such port.
func propPort(t *rapid.T, label string) string {
	return propPortGen().Draw(t, label)
}

// propForm draws a form that Validate accepts, whatever it is asked for.
// The protocol is drawn first so the fields it requires can follow it.
func propForm(t *rapid.T) FormValues {
	proto := rapid.SampledFrom([]model.Protocol{
		model.TCP, model.UDP, model.HTTP, model.HTTPS,
	}).Draw(t, "protocol")
	f := FormValues{
		Name:         "规则-" + itoa(rapid.IntRange(1, 999).Draw(t, "n")),
		Group:        rapid.SampledFrom([]string{"", "  内网  ", "数据库", ""}).Draw(t, "group"),
		Protocol:     ProtocolLabel(proto),
		ListenPort:   rapid.OneOf(rapid.Just(""), propPortGen()).Draw(t, "listenPort"),
		UpstreamHost: rapid.SampledFrom([]string{"10.0.0.1", "db.internal", "192.168.1.9"}).Draw(t, "host"),
		UpstreamPort: propPort(t, "upstreamPort"),
		ProxyMode:    rapid.SampledFrom(ProxyModes).Draw(t, "mode"),
	}
	if proto == model.HTTPS {
		f.TLSCertPath = "/etc/ssl/a.pem"
		f.TLSKeyPath = "/etc/ssl/a.key"
		f.ServerNames = "a.example.com"
	}
	if proto.IsStream() {
		// Stream rules have no default port, so an empty field would fail.
		if f.ListenPort == "" {
			f.ListenPort = propPort(t, "streamListen")
		}
	}
	if rapid.Bool().Draw(t, "health") {
		f.HealthCheckEnabled = true
		f.HealthCheckPath = "/healthz"
		f.HealthCheckInterval = itoa(rapid.IntRange(5, 3600).Draw(t, "interval"))
		f.HealthCheckCode = itoa(rapid.IntRange(100, 599).Draw(t, "code"))
	}
	return f
}

// TestPropValidatedRuleAlwaysHasAListenPort pins the promise the form
// makes when it says the port may be left empty: HTTP and HTTPS fall back
// to 80 and 443, stream rules are refused. A rule that validates but
// carries port 0 is one the engine silently drops.
func TestPropValidatedRuleAlwaysHasAListenPort(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := propForm(t)
		m, errs, ok := f.Validate()
		if !ok {
			t.Fatalf("a form the generator considers valid was refused: %v (%+v)", errs, f)
		}
		if m.ListenPort == 0 {
			t.Fatalf("%s rule with listen port %q validated to port 0, which never reaches the engine",
				m.Protocol, f.ListenPort)
		}
		if !model.ValidPort(m.ListenPort) {
			t.Fatalf("listen port %d is not a port", m.ListenPort)
		}
	})
}

// TestPropEmptyListenPortFollowsTheProtocol pins the two defaults one at
// a time, since the property above only says "some port".
func TestPropEmptyListenPortFollowsTheProtocol(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		proto := rapid.SampledFrom([]model.Protocol{
			model.TCP, model.UDP, model.HTTP, model.HTTPS,
		}).Draw(t, "protocol")
		f := FormValues{
			Name:         "规则",
			Protocol:     ProtocolLabel(proto),
			ListenPort:   rapid.SampledFrom([]string{"", "  ", "\t"}).Draw(t, "blank"),
			UpstreamHost: "10.0.0.1",
			UpstreamPort: "8080",
			TLSCertPath:  "/etc/ssl/a.pem",
			TLSKeyPath:   "/etc/ssl/a.key",
			ServerNames:  "a.example.com",
		}
		m, errs, ok := f.Validate()
		if proto.IsStream() {
			if ok || errs["ListenPort"] == "" {
				t.Fatalf("%s rule with a blank port must be refused: ok=%v errs=%v", proto, ok, errs)
			}
			return
		}
		if !ok {
			t.Fatalf("%s rule with a blank port must be accepted: %v", proto, errs)
		}
		want := 80
		if proto == model.HTTPS {
			want = 443
		}
		if m.ListenPort != want {
			t.Fatalf("%s rule with a blank port listened on %d, want %d", proto, m.ListenPort, want)
		}
	})
}

// TestPropFormRoundTripKeepsTheRule pins what the form shows against what
// it saves: a mapping that came out of Validate, put back into the form
// and validated again, is the same mapping. Anything that drifts here is
// a rule the user sees one way and the store keeps another.
func TestPropFormRoundTripKeepsTheRule(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := propForm(t)
		first, errs, ok := f.Validate()
		if !ok {
			t.Fatalf("a form the generator considers valid was refused: %v (%+v)", errs, f)
		}
		back := FormFromMapping(first)
		second, errs, ok := back.Validate()
		if !ok {
			t.Fatalf("a saved rule no longer validates in the form: %v", errs)
		}
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("the rule drifted through the form:\nfirst  = %+v\nsecond = %+v", first, second)
		}
	})
}

// TestPropGroupIsTrimmedAndCapped pins the one field the form rewrites on
// its way out: a group is trimmed and no longer than fifty runes, so a
// typed group and an imported one obey the same limit.
func TestPropGroupIsTrimmedAndCapped(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := propForm(t)
		group := rapid.OneOf(rapid.StringN(0, 80, 120), rapid.StringMatching("[甲é🙂a]{49,52}")).Draw(t, "group")
		f.Group = "　" + group + "\t"
		want := []rune(strings.TrimSpace(group))
		if len(want) > 50 {
			want = want[:50]
		}
		m, errs, ok := f.Validate()
		if !ok || m.Group != string(want) {
			t.Fatalf("group %q: got %q, want %q (errors: %v)", f.Group, m.Group, string(want), errs)
		}
	})
}

// Compare the text-field contract with the standard unsigned 16-bit parser.
// TCP requires an explicit port in both fields; web defaults are tested separately.
func TestPropTCPFormPortsMatchUnsignedDecimal(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		value := rapid.OneOf(
			rapid.SampledFrom([]string{"0", "1", "65535", "65536", "1000001", "9000.5", "+1", "１"}),
			rapid.StringMatching("[0-9]{1,80}"),
			rapid.String(),
		).Draw(t, "value")
		raw := "\t" + strings.Repeat("0", rapid.IntRange(0, 128).Draw(t, "padding")) + value + " "
		want, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 16)
		valid := err == nil && want != 0
		f := FormValues{Name: "port check", Protocol: ProtocolLabel(model.TCP), UpstreamHost: "127.0.0.1", ListenPort: raw, UpstreamPort: raw}
		m, errs, ok := f.Validate()
		if ok != valid || (errs["ListenPort"] == "") != valid || (errs["UpstreamPort"] == "") != valid {
			t.Fatalf("port %q: expected valid=%v, got ok=%v errors=%v", raw, valid, ok, errs)
		}
		if valid && (m.ListenPort != int(want) || m.UpstreamPort != int(want)) {
			t.Fatalf("port %q: expected %d, got listen=%d upstream=%d", raw, want, m.ListenPort, m.UpstreamPort)
		}
	})
}
