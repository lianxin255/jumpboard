package model

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func without(s, drop string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(drop, r) {
			return -1
		}
		return r
	}, s)
}

func TestPropStripInjectLeavesNoDirectiveBreaker(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.String().Draw(t, "s")
		got := StripInject(s)
		if strings.ContainsAny(got, ";{}#\r\n") {
			t.Fatalf("StripInject(%q) = %q still holds a directive breaker", s, got)
		}
		if got != strings.TrimSpace(got) {
			t.Fatalf("StripInject(%q) = %q has edge whitespace", s, got)
		}
		if again := StripInject(got); again != got {
			t.Fatalf("StripInject is not idempotent: %q -> %q -> %q", s, got, again)
		}
		if want := strings.TrimSpace(without(s, ";{}#\r\n")); got != want {
			t.Fatalf("StripInject(%q) = %q, want %q", s, got, want)
		}
	})
}

func TestPropStripProxyHeadersKeepsDirectiveEnds(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.String().Draw(t, "s")
		got := StripProxyHeaders(s)
		if strings.ContainsAny(got, "{}#\r") {
			t.Fatalf("StripProxyHeaders(%q) = %q can still escape the block", s, got)
		}
		if again := StripProxyHeaders(got); again != got {
			t.Fatalf("StripProxyHeaders is not idempotent: %q -> %q -> %q", s, got, again)
		}
		if want := without(s, "{}#\r"); got != want {
			t.Fatalf("StripProxyHeaders(%q) = %q, want %q", s, got, want)
		}
		if strings.Count(got, "\n") != strings.Count(s, "\n") || strings.Count(got, ";") != strings.Count(s, ";") {
			t.Fatalf("StripProxyHeaders(%q) = %q dropped a newline or a semicolon", s, got)
		}
	})
}

var cleanURLRunes = []rune("abcXYZ09.-_/:@?=&%中文")

func TestPropValidProxyPassURLAcceptsCleanHTTPURLs(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		scheme := rapid.SampledFrom([]string{"http://", "https://"}).Draw(t, "scheme")
		body := rapid.StringOfN(rapid.RuneFrom(cleanURLRunes), 0, 30, 120).Draw(t, "body")
		s := scheme + body
		if !ValidProxyPassURL(s) {
			t.Fatalf("%q should be accepted", s)
		}
	})
}

func TestPropValidProxyPassURLRejectsEveryDirectiveBreaker(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		body := rapid.String().Draw(t, "body")
		breaker := rapid.SampledFrom([]string{";", "{", "}", "#", "\r", "\n"}).Draw(t, "breaker")
		pos := rapid.IntRange(0, len(body)).Draw(t, "pos")
		s := "http://" + body[:pos] + breaker + body[pos:]
		if ValidProxyPassURL(s) {
			t.Fatalf("%q holds %q and was accepted", s, breaker)
		}
	})
}

func TestPropValidProxyPassURLRejectsOtherSchemesAndOverlong(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		scheme := rapid.SampledFrom([]string{"", "ftp://", "ws://", "//", "HTTP://", "http:/", "xhttp://"}).Draw(t, "scheme")
		body := rapid.StringOfN(rapid.RuneFrom(cleanURLRunes), 0, 20, 80).Draw(t, "body")
		s := scheme + body
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			t.Skip("the pieces happen to spell a valid prefix")
		}
		if ValidProxyPassURL(s) {
			t.Fatalf("%q should be refused", s)
		}
		long := "http://" + strings.Repeat("a", rapid.IntRange(494, 600).Draw(t, "extra"))
		if ValidProxyPassURL(long) {
			t.Fatalf("a URL of %d bytes should be refused", len(long))
		}
	})
}

func drawOctet(t *rapid.T, name string) string {
	if rapid.Bool().Draw(t, name+"Zero") {
		return "0"
	}
	return strconv.Itoa(rapid.IntRange(1, 255).Draw(t, name))
}

func drawQuad(t *rapid.T) string {
	return strings.Join([]string{drawOctet(t, "a"), drawOctet(t, "b"), drawOctet(t, "c"), drawOctet(t, "d")}, ".")
}

func TestPropValidIPOrCIDRAcceptsDottedQuads(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := drawQuad(t)
		if rapid.Bool().Draw(t, "withCIDR") {
			s += "/" + strconv.Itoa(rapid.IntRange(1, 32).Draw(t, "bits"))
		}
		if !ValidIPOrCIDR(s) {
			t.Fatalf("%q should be accepted", s)
		}
	})
}

// Historical whitelist entries allow leading zeroes in the decimal mask.
func TestPropPaddedIPv4MaskKeepsItsValue(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		addr := drawQuad(t)
		bits := rapid.IntRange(0, 255).Draw(t, "mask")
		padding := strings.Repeat("0", rapid.IntRange(1, 80).Draw(t, "padding"))
		s := addr + "/" + padding + strconv.Itoa(bits)
		if got, want := ValidIPOrCIDR(s), bits > 0 && bits <= 32; got != want {
			t.Fatalf("ValidIPOrCIDR(%q) = %v, want %v", s, got, want)
		}
	})
}

func TestPropValidIPOrCIDRRejectsWhatWouldWeakenTheWhitelist(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		quad := drawQuad(t)
		octets := strings.Split(quad, ".")
		kind := rapid.IntRange(0, 9).Draw(t, "kind")
		var s string
		switch kind {
		case 0:
			s = strings.Join(append([]string{"0" + octets[0]}, octets[1:]...), ".")
		case 1:
			s = strings.Join(append([]string{"00" + octets[1]}, append(octets[2:], octets[0])...), ".")
		case 2:
			s = quad + "/0"
		case 3:
			s = quad + "/" + strconv.Itoa(rapid.IntRange(33, 128).Draw(t, "bits"))
		case 4:
			s = quad + "/" + rapid.SampledFrom([]string{"", "x", "-1", "+5", "1 ", " 1", "1/2"}).Draw(t, "badBits")
		case 5:
			s = strings.Join(octets[:3], ".")
		case 6:
			s = quad + "." + octets[0]
		case 7:
			s = rapid.SampledFrom([]string{"::1", "fe80::1", "2001:db8::/32", "::ffff:1.2.3.4"}).Draw(t, "ipv6")
		case 8:
			s = rapid.SampledFrom([]string{"", "example.com", "localhost", "1.2.3.*", "1.2.3.4 ", " 1.2.3.4", "1.2.3.4/32/32"}).Draw(t, "other")
		case 9:
			s = strings.Join(append([]string{strconv.Itoa(rapid.IntRange(256, 999).Draw(t, "big"))}, octets[1:]...), ".")
		}
		if ValidIPOrCIDR(s) {
			t.Fatalf("%q should be refused", s)
		}
	})
}

// 白名单接受的每个地址，标准库也认得：校验比引擎的解析更严，不会更松。
func TestPropValidIPOrCIDRNeverAcceptsWhatTheStdlibRejects(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := drawQuad(t)
		if rapid.Bool().Draw(t, "withCIDR") {
			s += "/" + strconv.Itoa(rapid.IntRange(0, 32).Draw(t, "bits"))
		}
		if rapid.Bool().Draw(t, "mutate") {
			// 只用数字、点、斜杠变异：变异后仍可能是合法地址，否则这条性质永远走不到接受分支。
			pos := rapid.IntRange(0, len(s)).Draw(t, "pos")
			s = s[:pos] + rapid.SampledFrom([]string{"0", "1", "9", ".", "/", "00", "255", "256"}).Draw(t, "piece") + s[pos:]
		}
		if !ValidIPOrCIDR(s) {
			return
		}
		ipPart, _, hasCIDR := strings.Cut(s, "/")
		if net.ParseIP(ipPart) == nil {
			t.Fatalf("%q was accepted but net.ParseIP rejects %q", s, ipPart)
		}
		if hasCIDR {
			if _, _, err := net.ParseCIDR(s); err != nil {
				t.Fatalf("%q was accepted but net.ParseCIDR fails: %v", s, err)
			}
		}
	})
}

func TestPropClampIntStaysInRange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		lo := rapid.IntRange(-1000, 1000).Draw(t, "lo")
		hi := lo + rapid.IntRange(0, 1000).Draw(t, "span")
		n := rapid.IntRange(-2000, 2000).Draw(t, "n")
		got := ClampInt(n, lo, hi)
		if got < lo || got > hi {
			t.Fatalf("ClampInt(%d, %d, %d) = %d, outside the range", n, lo, hi, got)
		}
		want := n
		if n < lo {
			want = lo
		}
		if n > hi {
			want = hi
		}
		if got != want {
			t.Fatalf("ClampInt(%d, %d, %d) = %d, want %d", n, lo, hi, got, want)
		}
	})
}

func TestPropValidPortIsTheUsableRange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := rapid.IntRange(-70000, 70000).Draw(t, "p")
		if got, want := ValidPort(p), p >= 1 && p <= 65535; got != want {
			t.Fatalf("ValidPort(%d) = %v, want %v", p, got, want)
		}
	})
}

func TestPropLimitRunesMatchesDecodedPrefix(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		input := string(rapid.SliceOf(rapid.Byte()).Draw(t, "left")) +
			rapid.SampledFrom([]string{"", "ab", "片段", "🎵", "e\u0301"}).Draw(t, "middle") +
			string(rapid.SliceOf(rapid.Byte()).Draw(t, "right"))
		runes := []rune(input)
		limit := rapid.IntRange(-1, len(runes)+2).Draw(t, "limit")
		suffix := rapid.SampledFrom([]string{"", "…"}).Draw(t, "suffix")
		want := input
		if limit <= 0 {
			want = ""
		} else if len(runes) > limit {
			want = string(runes[:limit]) + suffix
		}
		if got := LimitRunes(input, limit, suffix); got != want {
			t.Fatalf("LimitRunes(%q, %d, %q) = %q, want %q", input, limit, suffix, got, want)
		}
	})
}
