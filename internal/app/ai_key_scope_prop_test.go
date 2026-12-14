package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

// modelGateway answers a model listing and keeps the bearer token of
// every request that reached it — "" for a request that carried none.
type modelGateway struct {
	server *httptest.Server
	mu     sync.Mutex
	tokens []string
}

// fixtureTB is what a fixture needs from *testing.T and *rapid.T alike.
type fixtureTB interface {
	Helper()
	Cleanup(func())
}

func newModelGateway(tb fixtureTB) *modelGateway {
	tb.Helper()
	g := &modelGateway{}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.tokens = append(g.tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		g.mu.Unlock()
		fmt.Fprint(w, `{"data":[{"id":"a-model"}]}`)
	}))
	tb.Cleanup(g.server.Close)
	return g
}

// tokensSeen lists what the requests carried, in arrival order.
func (g *modelGateway) tokensSeen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.tokens)
}

// tokensSince lists what the requests carried since mark, a length
// tokensSeen reported earlier.
func (g *modelGateway) tokensSince(mark int) []string {
	return g.tokensSeen()[mark:]
}

// spellAddress writes root as a person may: with spaces around it, with
// trailing /v1 segments in either case, and with trailing slashes.
func spellAddress(q *rapid.T, root string) string {
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", rapid.IntRange(0, 2).Draw(q, "spaces before")))
	b.WriteString(root)
	for i, n := 0, rapid.IntRange(0, 3).Draw(q, "v1 segments"); i < n; i++ {
		b.WriteString("/" + rapid.SampledFrom([]string{"v1", "V1"}).Draw(q, fmt.Sprintf("v1 segment %d", i)))
	}
	b.WriteString(strings.Repeat("/", rapid.IntRange(0, 2).Draw(q, "trailing slashes")))
	b.WriteString(strings.Repeat(" ", rapid.IntRange(0, 2).Draw(q, "spaces after")))
	return b.String()
}

// blankAddresses spell an address that names no host.
var blankAddresses = []string{"", " ", "/", "//", "/v1/", " /V1 ", "\t"}

// The two keys a listing may carry, spelled so that neither can pass
// for the other.
const (
	savedKey = "sk-saved-at-the-stored-endpoint"
	typedKey = "sk-typed-in-the-settings-form"
)

// TestPropStoredKeyGoesOnlyToItsStoredEndpoint states which key may
// travel when the settings page lists models. The saved key belongs to
// the endpoint it was saved with (ddd28e5): an address the user typed is
// that endpoint by its spelling — spaces, trailing /v1 segments and
// slashes around the same scheme, host, port and path — and only then is
// the saved key offered to it. Any other address gets the key typed
// beside it, or none. Two real gateways stand at the two endpoints, and
// what arrived at each is what is checked.
func TestPropStoredKeyGoesOnlyToItsStoredEndpoint(t *testing.T) {
	a := newTestApp(t)
	home, away := newModelGateway(t), newModelGateway(t)
	prev := storedAIKey
	storedAIKey = func() (string, error) { return savedKey, nil }
	t.Cleanup(func() { storedAIKey = prev })

	rapid.Check(t, func(q *rapid.T) {
		path := rapid.SampledFrom([]string{"", "", "/api", "/gateway/openai", "/v10"}).Draw(q, "path")
		if err := a.SetAI(home.server.URL+path, "stored-model"); err != nil {
			q.Fatal(err)
		}

		typed := ""
		if rapid.Bool().Draw(q, "a key is typed") {
			typed = typedKey
		}
		namesHome := rapid.Bool().Draw(q, "the typed address names the saved endpoint")
		target := away
		if namesHome {
			target = home
		}
		typedBase, blank := "", rapid.Bool().Draw(q, "the typed address names no host")
		if blank {
			typedBase = rapid.SampledFrom(blankAddresses).Draw(q, "typed address")
		} else {
			typedBase = spellAddress(q, target.server.URL+path)
		}

		homeMark, awayMark := len(home.tokensSeen()), len(away.tokensSeen())
		_, err := a.FetchModels(typedBase, typed)
		if !blank && err != nil {
			q.Fatalf("FetchModels(%q, %q): %v", typedBase, typed, err)
		}
		if blank && err == nil {
			q.Fatalf("FetchModels(%q, %q) listed models from an address with no host", typedBase, typed)
		}

		// The one key the wire may carry for this listing.
		want := typed
		if typed == "" && namesHome && !blank {
			want = savedKey
		}
		listings := 0
		for name, tokens := range map[string][]string{
			"the saved endpoint": home.tokensSince(homeMark),
			"another endpoint":   away.tokensSince(awayMark),
		} {
			listings += len(tokens)
			for _, token := range tokens {
				if token != want {
					q.Fatalf("FetchModels(%q, %q) handed the key %q to %s; only %q may travel", typedBase, typed, token, name, want)
				}
			}
		}
		wantListings := 1
		if blank {
			wantListings = 0
		}
		if listings != wantListings {
			q.Fatalf("FetchModels(%q, %q) led to %d model listings, want %d", typedBase, typed, listings, wantListings)
		}
	})
}

var (
	addressSchemes = []string{"http", "https"}
	addressHosts   = []string{"api.example.com", "127.0.0.1", "localhost", "gateway.internal", "[::1]"}
	addressPorts   = []string{"", ":3425", ":8443", ":9090"}
	addressPaths   = []string{"", "/api", "/gateway/openai", "/v10", "/v1beta"}
)

// addressParts is an address cut where one difference can be put.
type addressParts struct {
	scheme, host, port, path string
}

func (p addressParts) address() string {
	return p.scheme + "://" + p.host + p.port + p.path
}

// otherOption draws from options an entry other than current, which the
// options need not hold.
func otherOption(q *rapid.T, options []string, current, label string) string {
	q.Helper()
	drawn := rapid.IntRange(0, len(options)-1).Draw(q, label)
	if options[drawn] == current {
		drawn = (drawn + 1) % len(options)
	}
	return options[drawn]
}

// anotherAddress is the address with one difference: another scheme,
// host, port or path, a /v1 ahead of the path, a user, a query or a
// fragment — or no host at all. Every port is spelled out, so a
// difference in the port is another port, not the scheme's default.
func anotherAddress(q *rapid.T, p addressParts) string {
	switch rapid.SampledFrom([]string{"scheme", "host", "port", "path", "v1 ahead of the path", "user", "query", "fragment", "no host"}).Draw(q, "difference") {
	case "scheme":
		p.scheme = otherOption(q, addressSchemes, p.scheme, "another scheme")
	case "host":
		p.host = otherOption(q, addressHosts, p.host, "another host")
	case "port":
		p.port = otherOption(q, addressPorts[1:], p.port, "another port")
	case "path":
		p.path = otherOption(q, addressPaths, p.path, "another path")
	case "v1 ahead of the path":
		if p.path == "" {
			p.path = "/v1/proxy"
		} else {
			p.path = "/v1" + p.path
		}
	case "user":
		p.host = "someone:@" + p.host
	case "query":
		p.path += "?model=x"
	case "fragment":
		p.path += "#models"
	default:
		return rapid.SampledFrom(blankAddresses).Draw(q, "address without a host")
	}
	return spellAddress(q, p.address())
}

// TestPropSameEndpointToleratesOnlySpelling states the rule that
// decides whether a typed address is the saved endpoint. Two spellings
// of one address name one endpoint, whatever spaces, trailing /v1
// segments and slashes surround it. An address with one difference
// elsewhere — another scheme, host or port, another path, a user, a
// query, a fragment, or no host at all — is another endpoint, whichever
// of the two is asked about first. An address with no host is no
// endpoint at all, not even when both spellings are without one.
func TestPropSameEndpointToleratesOnlySpelling(t *testing.T) {
	rapid.Check(t, func(q *rapid.T) {
		parts := addressParts{
			scheme: rapid.SampledFrom(addressSchemes).Draw(q, "scheme"),
			host:   rapid.SampledFrom(addressHosts).Draw(q, "host"),
			port:   rapid.SampledFrom(addressPorts).Draw(q, "port"),
			path:   rapid.SampledFrom(addressPaths).Draw(q, "path"),
		}
		one := rapid.Bool().Draw(q, "the two spellings name one endpoint")
		a := spellAddress(q, parts.address())
		if !one && rapid.Bool().Draw(q, "the first address names no host") {
			a = rapid.SampledFrom(blankAddresses).Draw(q, "first address")
		}
		b := anotherAddress(q, parts)
		if one {
			b = spellAddress(q, parts.address())
		}
		for _, order := range [][2]string{{a, b}, {b, a}} {
			if got := sameEndpoint(order[0], order[1]); got != one {
				q.Fatalf("sameEndpoint(%q, %q) = %v, want %v", order[0], order[1], got, one)
			}
		}
	})
}
