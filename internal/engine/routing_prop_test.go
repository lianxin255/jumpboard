package engine

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// 路由判定：把请求送到错误的规则比拒绝更糟。这里钉住 pathMatches、
// hostMatches 与 splitNames 的承诺，而不是重写一遍同样的判断。

func propPath(t *rapid.T, label string) string {
	return rapid.StringMatching(`/[a-zA-Z0-9_.\-/]{0,24}`).Draw(t, label)
}

// TestPropPathPrefixIsReflexive: 一条规则的路径前缀总能匹配它自己。
func TestPropPathPrefixIsReflexive(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propPath(t, "prefix")
		if !pathMatches(p, p) {
			t.Fatalf("pathMatches(%q, %q) = false: a rule cannot serve its own path", p, p)
		}
	})
}

// TestPropPathPrefixNeverMatchesOutsideThePrefix: 路径不以该前缀开头时，
// 任何非通配前缀都不能匹配。
func TestPropPathPrefixNeverMatchesOutsideThePrefix(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prefix := propPath(t, "prefix")
		if prefix == "" || prefix == "/" {
			t.Skip("the root prefix matches everything by design")
		}
		path := rapid.StringMatching(`[a-zA-Z0-9_.\-/]{0,24}`).Draw(t, "path")
		if strings.HasPrefix(path, prefix) {
			t.Skip("this draw is inside the prefix")
		}
		if pathMatches(prefix, path) {
			t.Fatalf("pathMatches(%q, %q) = true, yet %q does not start with %q", prefix, path, path, prefix)
		}
	})
}

// TestPropPathPrefixMatchesWholeSegmentsOnly: 不以斜杠结尾的前缀只认整段，
// /api 不能吞下 /apix。
func TestPropPathPrefixMatchesWholeSegmentsOnly(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prefix := "/" + rapid.StringMatching(`[a-zA-Z0-9_.\-]{1,12}`).Draw(t, "prefix")
		suffix := rapid.StringMatching(`[a-zA-Z0-9_.\-]{1,12}`).Draw(t, "suffix")
		joined := prefix + suffix
		if pathMatches(prefix, joined) {
			t.Fatalf("pathMatches(%q, %q) = true: %q is a different segment, not a child of %q",
				prefix, joined, joined, prefix)
		}
		if !pathMatches(prefix, prefix+"/"+suffix) {
			t.Fatalf("pathMatches(%q, %q) = false: a child path must match its prefix",
				prefix, prefix+"/"+suffix)
		}
	})
}

// TestPropPathPrefixIsMonotone: 前缀匹配后，往下加段仍然匹配。
func TestPropPathPrefixIsMonotone(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prefix := propPath(t, "prefix")
		path := propPath(t, "path")
		if !pathMatches(prefix, path) {
			t.Skip("this draw does not match to begin with")
		}
		extra := rapid.StringMatching(`[a-zA-Z0-9_.\-]{0,12}`).Draw(t, "extra")
		deeper := strings.TrimSuffix(path, "/") + "/" + extra
		if !pathMatches(prefix, deeper) {
			t.Fatalf("pathMatches(%q, %q) = true but pathMatches(%q, %q) = false: a deeper path is still under the prefix",
				prefix, path, prefix, deeper)
		}
	})
}

// TestPropHostWithoutNamesTakesEveryHost: 没有 server_name 的规则是端口的
// 默认服务，任何 Host 都落到它上面。
func TestPropHostWithoutNamesTakesEveryHost(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		host := rapid.StringMatching(`[a-z0-9.\-]{0,30}`).Draw(t, "host")
		if !hostMatches(nil, host) {
			t.Fatalf("hostMatches(nil, %q) = false: a rule with no server_name must be the default", host)
		}
		if !hostMatches([]string{}, host) {
			t.Fatalf("hostMatches([], %q) = false: an empty name list is the default too", host)
		}
	})
}

// TestPropHostMatchesItsOwnName: 规则声明的每个名字都能命中它自己。
func TestPropHostMatchesItsOwnName(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-z0-9\-]{1,10}\.[a-z]{2,6}`).Draw(t, "name")
		if !hostMatches([]string{name}, name) {
			t.Fatalf("hostMatches([%q], %q) = false: the rule's own name must reach it", name, name)
		}
	})
}

// TestPropHostWildcardCoversSubdomainsButNotTheBareDomain: *.example.com
// 匹配子域，不匹配裸域，也不匹配只是后缀相同的别的域。
func TestPropHostWildcardCoversSubdomainsButNotTheBareDomain(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		domain := rapid.StringMatching(`[a-z0-9\-]{1,10}\.[a-z]{2,6}`).Draw(t, "domain")
		names := []string{"*." + domain}
		label := rapid.StringMatching(`[a-z0-9\-]{1,10}`).Draw(t, "label")

		if !hostMatches(names, label+"."+domain) {
			t.Fatalf("hostMatches([%q], %q) = false: the wildcard must cover a subdomain", "*."+domain, label+"."+domain)
		}
		if hostMatches(names, domain) {
			t.Fatalf("hostMatches([%q], %q) = true: the wildcard must not cover the bare domain", "*."+domain, domain)
		}
		if hostMatches(names, label+domain) {
			t.Fatalf("hostMatches([%q], %q) = true: %q only shares a suffix, it is not a subdomain",
				"*."+domain, label+domain, label+domain)
		}
	})
}

// TestPropSplitNamesYieldsUsableNames: 解析出的名字必须已经规范化，
// 并且能命中自己。
func TestPropSplitNamesYieldsUsableNames(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.StringMatching(`[a-zA-Z0-9._\- ]{0,40}`).Draw(t, "serverNames")
		names := splitNames(raw)
		for _, n := range names {
			if n == "" || n == "_" {
				t.Fatalf("splitNames(%q) kept %q, which names no host", raw, n)
			}
			if n != strings.ToLower(n) {
				t.Fatalf("splitNames(%q) kept %q in mixed case: host matching is case-sensitive", raw, n)
			}
			if strings.HasSuffix(n, ".") {
				t.Fatalf("splitNames(%q) kept the trailing dot in %q", raw, n)
			}
			if !hostMatches(names, n) {
				t.Fatalf("splitNames(%q) produced %q but hostMatches rejects it", raw, n)
			}
		}
	})
}

// TestPropSplitNamesIsIdempotent: 再拆一次不应改变结果。
func TestPropSplitNamesIsIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.StringMatching(`[a-zA-Z0-9._\- ]{0,40}`).Draw(t, "serverNames")
		once := splitNames(raw)
		twice := splitNames(strings.Join(once, " "))
		if strings.Join(once, " ") != strings.Join(twice, " ") {
			t.Fatalf("splitNames(%q) = %q, but re-splitting gives %q", raw, once, twice)
		}
	})
}

// A matching host outranks a fallback. Within that host class the longest
// matching prefix wins; fallback routes and equal prefixes keep their order.
func TestPropRouteSelectionPriority(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		hosts := []string{"", "one.example", "*.example", "other"}
		paths := []string{"", "/", "*", "x", "/a", "/a/", "/a/b", "/ab"}
		rt := router{routes: make([]route, rapid.IntRange(0, 12).Draw(t, "count"))}
		for i := range rt.routes {
			rt.routes[i].serverNames = splitNames(rapid.SampledFrom(hosts).Draw(t, "server"))
			rt.routes[i].path = rapid.SampledFrom(paths).Draw(t, "prefix")
		}
		for _, host := range []string{"one.example", "two.example", "unknown"} {
			for _, path := range paths {
				var want *route
				highest := -1
				for i := range rt.routes {
					r := &rt.routes[i]
					if !pathMatches(r.path, path) {
						continue
					}
					score := 0
					if hostMatches(r.serverNames, host) {
						score = 1 + len(r.path)
					}
					if score > highest {
						want, highest = r, score
					}
				}
				if got := rt.routeFor(host, path); got != want {
					t.Fatalf("host=%q path=%q: got %p, want %p", host, path, got, want)
				}
			}
		}
	})
}
