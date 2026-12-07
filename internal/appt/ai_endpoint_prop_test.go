package appt

import (
	"net/url"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// propEndpoint draws an address a user might paste into the AI settings:
// a scheme that may or may not be http(s), a host that may be missing or
// malformed, and sometimes surrounding spaces.
func propEndpoint(t *rapid.T) string {
	scheme := rapid.SampledFrom([]string{
		"http", "https", "HTTP", "ftp", "file", "ws", "",
	}).Draw(t, "scheme")
	host := rapid.SampledFrom([]string{
		"127.0.0.1:3425", "api.example.com", "a b", "", "例.子",
	}).Draw(t, "host")
	path := rapid.SampledFrom([]string{"", "/", "/v1"}).Draw(t, "path")
	raw := host + path
	if scheme != "" {
		raw = scheme + "://" + raw
	}
	if rapid.Bool().Draw(t, "padded") {
		raw = "  " + raw + "  "
	}
	return raw
}

// TestPropAIEndpointAcceptsOnlyHTTPWithAHost pins the gate in front of the
// setting that carries the API key: only an http or https address with a
// host is stored, so the key can never be sent to a file, a bare hostname
// the client would guess a scheme for, or nowhere at all.
func TestPropAIEndpointAcceptsOnlyHTTPWithAHost(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		raw := propEndpoint(t)
		err := a.SetAI(raw, "gpt-4o")

		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if err != nil {
				t.Fatalf("an empty address clears the setting, got %v", err)
			}
			return
		}
		u, parseErr := url.Parse(trimmed)
		want := parseErr == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
		if want && err != nil {
			t.Fatalf("SetAI(%q) refused an http(s) address with a host: %v", raw, err)
		}
		if !want && err == nil {
			t.Fatalf("SetAI(%q) accepted an address the key must never go to", raw)
		}
	})
}
