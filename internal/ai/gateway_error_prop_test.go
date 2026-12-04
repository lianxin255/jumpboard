package ai

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

const secretRunes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"

func runeString(alphabet string, minRunes, maxRunes int) *rapid.Generator[string] {
	return rapid.Map(rapid.SliceOfN(rapid.RuneFrom([]rune(alphabet)), minRunes, maxRunes),
		func(rs []rune) string { return string(rs) })
}

// closedPort is a port nothing listens on, so a request to it fails the way
// one to an unreachable gateway does.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// A gateway address may carry a password or a token; a connection failure
// must not repeat either.
func TestPropUnreachableGatewayErrorCarriesNoCredential(t *testing.T) {
	port := strconv.Itoa(closedPort(t))
	secret := runeString(secretRunes, 8, 24)

	rapid.Check(t, func(t *rapid.T) {
		user := secret.Draw(t, "user")
		password := secret.Draw(t, "password")
		token := secret.Draw(t, "token")
		tokenKey := rapid.SampledFrom([]string{"api-version", "key", "token", "access_token"}).Draw(t, "tokenKey")
		withUser := rapid.Bool().Draw(t, "withUser")
		withQuery := rapid.Bool().Draw(t, "withQuery")
		entry := rapid.SampledFrom([]string{"draft", "models"}).Draw(t, "entry")

		base := "http://127.0.0.1:" + port
		if withUser {
			base = "http://" + user + ":" + password + "@127.0.0.1:" + port
		}
		if withQuery {
			base += "?" + tokenKey + "=" + token
		}
		c := New(Settings{BaseURL: base, Model: "m", APIKey: "sk-redact-prop", Timeout: 5 * time.Second})

		var err error
		if entry == "models" {
			_, err = c.Models(context.Background())
		} else {
			_, err = c.Draft(context.Background(), "把内网 MySQL 暴露到 9000")
		}
		if err == nil {
			t.Fatalf("the gateway at %s answered", base)
		}
		msg := err.Error()
		var leaked []string
		if withUser && (strings.Contains(msg, password) || strings.Contains(msg, user)) {
			leaked = append(leaked, "userinfo")
		}
		if withQuery && strings.Contains(msg, token) {
			leaked = append(leaked, "query token")
		}
		if len(leaked) > 0 {
			t.Fatalf("the error for %s carries its %s: %q", base, strings.Join(leaked, " and "), msg)
		}
	})
}
