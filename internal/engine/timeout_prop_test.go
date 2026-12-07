package engine

import (
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// 超时解析与「认识哪些指令」的两张表：一条规则安静多久断线、哪些指令会被
// 默默忽略，都是用户看不见但能感觉到的行为。

func propDurationValue(t *rapid.T) string {
	n := rapid.IntRange(1, 3600).Draw(t, "n")
	unit := rapid.SampledFrom([]string{"", "ms", "s", "m", "h"}).Draw(t, "unit")
	return itoa(n) + unit
}

// TestPropParseTimeoutIsPositiveWhenItParses: 能解析出值时必须是正时长。
// idleFor 靠 d > 0 兜底；一旦某处把符号弄反，socket 的读截止时间会落在
// 过去，连接刚建立就被切断。
func TestPropParseTimeoutIsPositiveWhenItParses(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		value := propDurationValue(t)
		line := "proxy_timeout " + value + ";"
		if d := parseTimeout(line); d <= 0 {
			t.Fatalf("parseTimeout(%q) = %v: a parsed timeout must be positive", line, d)
		}
	})
}

// TestPropParseTimeoutIgnoresWhatItCannotRead: 缺分号、缺值、非数字、零
// 都读成 0，交给调用方回落默认值。注释掉的行也不算。
func TestPropParseTimeoutIgnoresWhatItCannotRead(t *testing.T) {
	for _, line := range []string{
		"", "proxy_timeout;", "proxy_timeout 1h", "proxy_timeout 0s;",
		"proxy_timeout -5s;", "proxy_timeout abc;", "# proxy_timeout 1h;",
		"  # proxy_timeout 1h;",
	} {
		if d := parseTimeout(line); d != 0 {
			t.Errorf("parseTimeout(%q) = %v, want 0", line, d)
		}
	}
}

// TestPropTrailingJunkAfterTheDirectiveDoesNotChangeTheValue: 一条完整指令
// 之后多出来的分号不改变读到的时长。
func TestPropTrailingJunkAfterTheDirectiveDoesNotChangeTheValue(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		value := propDurationValue(t)
		base := parseTimeout("proxy_timeout " + value + ";")
		for _, tail := range []string{";", " ;", " # note", "; gzip on;"} {
			line := "proxy_timeout " + value + ";" + tail
			if got := parseTimeout(line); got != base {
				t.Fatalf("parseTimeout(%q) = %v, want %v as without the trailing %q", line, got, base, tail)
			}
		}
	})
}

// TestPropParseTimeoutUnitIsHonored: 同一数字换单位，读出的时长按单位换算。
func TestPropParseTimeoutUnitIsHonored(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 1000).Draw(t, "n")
		base := time.Duration(n) * time.Second
		for unit, want := range map[string]time.Duration{
			"":   base,
			"s":  base,
			"m":  time.Duration(n) * time.Minute,
			"h":  time.Duration(n) * time.Hour,
			"ms": time.Duration(n) * time.Millisecond,
		} {
			line := "proxy_timeout " + itoa(n) + unit + ";"
			if got := parseTimeout(line); got != want {
				t.Fatalf("parseTimeout(%q) = %v, want %v", line, got, want)
			}
		}
	})
}

// TestPropIdleForIsAlwaysPositive: 不管规则和 Spec 怎么写，安静多久断线
// 必须是一个正数；零或负会把连接立刻掐掉。
func TestPropIdleForIsAlwaysPositive(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		extra := rapid.SampledFrom([]string{
			"", "proxy_timeout 1h;", "proxy_timeout 0s;", "proxy_timeout garbage;",
			"proxy_read_timeout 30s;", "proxy_timeout 999999999999h;",
		}).Draw(t, "extra")
		idle := rapid.SampledFrom([]time.Duration{0, -time.Second, time.Second}).Draw(t, "specIdle")
		spec := Spec{IdleTimeout: idle}
		if d := idleFor(model.Mapping{ExtraDirectives: extra}, spec); d <= 0 {
			t.Fatalf("idleFor(extra=%q, spec=%v) = %v: a non-positive idle closes every connection at once", extra, spec.IdleTimeout, d)
		}
	})
}

// TestPropAKnownDirectiveIsNeverReported: 引擎认识的指令不能被报成「被忽略」。
// 两张表分处两个函数，最容易出现「引擎默默忽略但不告诉用户」或反过来的
// 假警告。
func TestPropAKnownDirectiveIsNeverReported(t *testing.T) {
	known := []string{
		"proxy_timeout 1h;",
		"proxy_read_timeout 30s;",
		"proxy_connect_timeout 5s;",
		"proxy_http_version 1.1;",
		"proxy_buffering off;",
		"proxy_set_header X-Source internal;",
	}
	for _, line := range known {
		warnings := unsupportedDirectives([]model.Mapping{{
			ID: "1", Name: "规则", ExtraDirectives: line,
		}})
		if len(warnings) != 0 {
			t.Errorf("%q is honored but was reported: %v", line, warnings)
		}
	}
}

// TestPropAnUnknownDirectiveIsReportedWithItsName: 不认识的指令必须点名报出，
// 且报的是指令名而不是整行。
func TestPropAnUnknownDirectiveIsReportedWithItsName(t *testing.T) {
	known := map[string]bool{
		"proxy_timeout": true, "proxy_read_timeout": true, "proxy_connect_timeout": true,
		"proxy_http_version": true, "proxy_buffering": true, "proxy_set_header": true,
	}
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-z][a-z_]{2,20}`).Draw(t, "name")
		if known[name] {
			t.Skip("drew a known directive name")
		}
		warnings := unsupportedDirectives([]model.Mapping{{ID: "1", Name: "规则", ExtraDirectives: name + " on;"}})
		if len(warnings) != 1 {
			t.Fatalf("unsupportedDirectives(%q) = %v, want one warning", name, warnings)
		}
		if !strings.Contains(warnings[0], name) {
			t.Fatalf("warning %q does not name the directive %q", warnings[0], name)
		}
	})
}

// TestPropBlankLinesAreNeverReported: 空行和只有空白行的额外指令不是指令，
// 不能报。
func TestPropBlankLinesAreNeverReported(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		blank := strings.Repeat(rapid.SampledFrom([]string{" ", "\t", "\n"}).Draw(t, "blank"), rapid.IntRange(1, 5).Draw(t, "n"))
		if warnings := unsupportedDirectives([]model.Mapping{{ID: "1", Name: "规则", ExtraDirectives: blank}}); len(warnings) != 0 {
			t.Fatalf("unsupportedDirectives(%q) = %v, want nothing", blank, warnings)
		}
	})
}
