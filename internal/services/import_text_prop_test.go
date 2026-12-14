package services

import (
	"strings"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// Exercise each field at its own limit. In particular, removed separators
// can join UTF-8 fragments, and trailing whitespace can become internal.
func TestPropImportedFieldText(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		piece := rapid.SampledFrom([]string{"a", "🙂", "组", " ;", "\x80", "\xc3#\xa9", "　", "#\r\n"}).Draw(t, "piece")
		tail := rapid.OneOf(rapid.String(), rapid.SampledFrom([]string{"", "end", "\x80", "　"})).Draw(t, "tail")
		offset := rapid.IntRange(-3, 3).Draw(t, "offset")
		scale := rapid.IntRange(0, 5).Draw(t, "scale")
		text := func(limit int) string { return strings.Repeat(piece, max(0, scale*limit+offset)) + tail }
		m := model.Mapping{Protocol: model.TCP, Name: text(100), Group: text(50), ServerNames: text(500), ListenPath: text(200), UpstreamHost: text(255), TLSCertPath: "cert" + text(500), TLSKeyPath: "key" + text(500), HealthCheckTargetPath: "health" + text(500)}
		if rapid.Bool().Draw(t, "validHost") {
			m.UpstreamHost = "localhost"
		}
		got, ok := sanitizeImported(m)
		previous := func(raw string, limit int) string { return model.LimitRunes(model.StripInject(raw), limit, "") }
		if ok != (previous(m.UpstreamHost, 255) != "") {
			t.Fatal("host acceptance changed")
		}
		if !ok {
			return
		}
		for _, f := range []struct {
			label, raw, got, fallback string
			limit                     int
		}{
			{"name", m.Name, got.Name, "导入映射", 100}, {"group", m.Group, got.Group, "", 50},
			{"servers", m.ServerNames, got.ServerNames, "", 500}, {"path", m.ListenPath, got.ListenPath, "/", 200},
			{"upstream", m.UpstreamHost, got.UpstreamHost, "", 255}, {"cert", m.TLSCertPath, got.TLSCertPath, "", 500},
			{"key", m.TLSKeyPath, got.TLSKeyPath, "", 500}, {"health", m.HealthCheckTargetPath, got.HealthCheckTargetPath, "", 500},
		} {
			want := previous(f.raw, f.limit)
			if want == "" {
				want = f.fallback
			}
			if f.got != want {
				t.Fatalf("%s: got %q want %q", f.label, f.got, want)
			}
		}
	})
}
