package nginx

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
)

// 9aae2e0: the stream context needs its own named access-log format.
// Exercise the complete enable/disable matrix, including the HTTP-only control.
func TestPropStreamAccessLogHasItsOwnFormat(t *testing.T) {
	binary, _ := exec.LookPath("nginx")
	canParse := false
	if binary != "" {
		version, err := exec.Command(binary, "-V").CombinedOutput()
		canParse = err == nil && regexp.MustCompile(`--with-stream(\s|$)`).Match(version)
	}
	t.Logf("checking generated configurations with nginx -t: %t", canParse)
	prefix := t.TempDir()
	for _, name := range []string{"logs", "temp"} {
		if err := os.Mkdir(filepath.Join(prefix, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(prefix, "mime.types"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	logDirective := regexp.MustCompile(`(?m)^\s*access_log\s+logs/stream_access\.log\s+(\w+);$`)
	for mask := 0; mask < 8; mask++ {
		t.Run(fmt.Sprintf("enabled-%03b", mask), func(t *testing.T) {
			var rules []model.Mapping
			for i, proto := range []model.Protocol{model.TCP, model.UDP, model.HTTP} {
				rules = append(rules, model.Mapping{Protocol: proto, Enabled: mask&(1<<i) != 0,
					ListenPort: 20001 + i, UpstreamHost: "127.0.0.1", UpstreamPort: 21000})
			}
			conf := Generate(rules, GenOptions{})
			_, stream, found := strings.Cut(conf, "\nstream {")
			if found != (mask&3 != 0) {
				t.Fatalf("unexpected stream context: %t", found)
			}
			if found {
				match := logDirective.FindStringSubmatchIndex(stream)
				if match == nil || !strings.Contains(stream[:match[0]], "log_format "+stream[match[2]:match[3]]+" ") {
					t.Fatalf("stream access log has no previously declared format:\n%s", stream)
				}
			}
			if canParse {
				if err := os.WriteFile(filepath.Join(prefix, "nginx.conf"), []byte(conf), 0600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(binary, "-t", "-e", "stderr", "-p", prefix, "-c", "nginx.conf").CombinedOutput(); err != nil {
					t.Fatalf("nginx -t: %v\n%s", err, out)
				}
			}
		})
	}
}

// 每个启用且端口有效的 TCP/UDP 规则恰好贡献一个对应协议的监听项。
func TestPropStreamListenersFollowEnabledValidPorts(t *testing.T) {
	ports := []int{-1, 0, 1, 65535, 65536}
	withoutServer := 0
	for _, tcp := range ports {
		for _, udp := range ports {
			for mask := 0; mask < 4; mask++ {
				rows := []model.Mapping{
					{Protocol: model.TCP, Enabled: mask&1 != 0, ListenPort: tcp, UpstreamHost: "127.0.0.1", UpstreamPort: 80},
					{Protocol: model.UDP, Enabled: mask&2 != 0, ListenPort: udp, UpstreamHost: "127.0.0.1", UpstreamPort: 81},
				}
				var want []string
				for _, row := range rows {
					if row.Enabled && row.ListenPort >= 1 && row.ListenPort <= 65535 {
						suffix := ""
						if row.Protocol == model.UDP {
							suffix = " udp"
						}
						want = append(want, fmt.Sprintf("listen %d%s;", row.ListenPort, suffix))
					}
				}
				config := Generate(rows, GenOptions{})
				var got []string
				for line := range strings.SplitSeq(config, "\n") {
					if line = strings.TrimSpace(line); strings.HasPrefix(line, "listen ") {
						got = append(got, line)
					}
				}
				if !slices.Equal(got, want) || strings.Count(config, "\n  server {") != len(want) {
					t.Fatalf("tcp=%d udp=%d mask=%d: got %v want %v\n%s", tcp, udp, mask, got, want, config)
				}
				if len(want) == 0 && strings.Contains(config, "\nstream {") {
					withoutServer++
				}
			}
		}
	}
	t.Logf("100 combinations, %d stream contexts with no server", withoutServer)
}
