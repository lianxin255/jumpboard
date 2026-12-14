package model

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ValidPort reports whether p is a usable TCP/UDP port.
func ValidPort(p int) bool { return p >= 1 && p <= 65535 }

// LimitRunes keeps at most limit source runes, adding suffix only after a cut.
// An uncut string retains its original bytes. A cut prefix decodes invalid
// bytes as replacement runes, matching conversion through []rune.
func LimitRunes(s string, limit int, suffix string) string {
	if limit <= 0 {
		return ""
	}
	if len(s) > limit {
		for end := range s {
			if limit == 0 {
				prefix := s[:end]
				if !utf8.ValidString(prefix) {
					return string([]rune(prefix)) + suffix
				}
				if suffix == "" {
					return strings.Clone(prefix)
				}
				return prefix + suffix
			}
			limit--
		}
	}
	return s
}

// ClampInt limits n to [lo, hi].
func ClampInt(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// ValidIPOrCIDR reports whether s is an IPv4 address or an IPv4 CIDR block.
// Leading zeros are rejected, and so is 0.0.0.0/0, which would match every
// address and silently turn the whitelist off.
func ValidIPOrCIDR(s string) bool {
	ipPart, cidr, hasCIDR := strings.Cut(s, "/")
	addr, err := netip.ParseAddr(ipPart)
	if err != nil || !addr.Is4() {
		return false
	}
	if !hasCIDR {
		return true
	}
	// Historical backups allow zero padding on the mask, but never a sign.
	bits, err := strconv.ParseUint(cidr, 10, 8)
	return err == nil && bits >= 1 && bits <= 32
}

var (
	injectChars = strings.NewReplacer(";", "", "{", "", "}", "", "#", "", "\n", "", "\r", "")
	proxyInject = regexp.MustCompile(`[;{}#\r\n]`)
)

// StripInject removes the characters that would end the directive a value
// is written into, or escape its block: ; { } # and newlines.
func StripInject(s string) string {
	return strings.TrimSpace(injectChars.Replace(s))
}

// ValidProxyPassURL reports whether s may be written after proxy_pass: an
// http or https URL with no character that could end or escape the
// directive.
func ValidProxyPassURL(s string) bool {
	if s == "" || len(s) > 500 {
		return false
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return false
	}
	return !proxyInject.MatchString(s)
}

// StripProxyHeaders removes the characters that could escape a location
// block from user-written header directives, keeping the semicolons that
// end the directives.
func StripProxyHeaders(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '{', '}', '#', '\r':
			continue
		case '\n':
			b.WriteRune('\n')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
