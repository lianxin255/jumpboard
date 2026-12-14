package engine

import (
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// The whitelist limits every rule, the ones already forwarding included.
// Changing it and applying is how the user closes or opens an address, and
// the running rules are reused rather than rebound to do it. The property
// asks each rule with real traffic: an address the new list refuses is cut
// off, one it lists gets through, on TCP and UDP alike.

// auditWhitelistEntry is one line of a whitelist, among the forms a user
// writes, with either answer to a client on 127.0.0.1.
var auditWhitelistEntry = rapid.Custom(func(dt *rapid.T) string {
	a := rapid.IntRange(1, 255).Draw(dt, "octetA")
	b := rapid.IntRange(0, 255).Draw(dt, "octetB")
	c := rapid.IntRange(0, 255).Draw(dt, "octetC")
	switch rapid.IntRange(0, 11).Draw(dt, "form") {
	case 0:
		return "127.0.0.1"
	case 1:
		return "127.0.0.1/32"
	case 2:
		return "127.0.0.0/24"
	case 3:
		return "127.0.0.0/16"
	case 4:
		return "127.0.0.0/8"
	case 5:
		return "0.0.0.0/0"
	case 6:
		// Host bits inside a shorter prefix still name the client's network.
		return fmt.Sprintf("127.0.0.1/%d", rapid.IntRange(1, 32).Draw(dt, "bits"))
	case 7:
		return fmt.Sprintf("127.%d.%d.0/24", a, b)
	case 8:
		return fmt.Sprintf("127.%d.0.0/16", a)
	case 9:
		return fmt.Sprintf("10.%d.%d.%d", a, b, c)
	case 10:
		return fmt.Sprintf("192.0.2.%d/24", c)
	default:
		return "::1"
	}
})

// auditEditedWhitelist is the list after the user changed it. With
// tighten, no entry that admits 127.0.0.1 is left and one that does not is
// in; with loosen, an entry that admits 127.0.0.1 is added. Either way the
// list is not the one it started from.
func auditEditedWhitelist(t *rapid.T, before []string) []string {
	loopback := net.IPv4(127, 0, 0, 1)
	if rapid.Bool().Draw(t, "tighten") {
		kept := make([]string, 0, len(before))
		for _, entry := range before {
			if !auditAdmits([]string{entry}, loopback) {
				kept = append(kept, entry)
			}
		}
		for {
			entry := auditWhitelistEntry.Draw(t, "entryAdded")
			if auditAdmits([]string{entry}, loopback) || slices.Contains(kept, entry) {
				continue
			}
			return append(kept, entry)
		}
	}
	for {
		entry := auditWhitelistEntry.Draw(t, "entryAdded")
		if auditAdmits([]string{entry}, loopback) {
			return append(slices.Clone(before), entry)
		}
	}
}

// auditWhitelistVerdict asks every rule whether 127.0.0.1 gets through and
// holds each answer against want.
func auditWhitelistVerdict(protos []model.Protocol, ports []int, want bool, list string) error {
	questions := make([]func() (bool, error), len(ports))
	for i, port := range ports {
		if protos[i] == model.TCP {
			questions[i] = func() (bool, error) { return auditTCPReachable(port) }
		} else {
			questions[i] = func() (bool, error) { return auditUDPReachable(port, 400*time.Millisecond) }
		}
	}
	got, err := auditAsk(questions)
	if err != nil {
		return fmt.Errorf("asking the rules about a client on 127.0.0.1: %w", err)
	}
	for i, reaches := range got {
		if reaches == want {
			continue
		}
		if want {
			return fmt.Errorf("rule %d (%s, port %d): 127.0.0.1 is refused under the whitelist %s, which lists it", i, protos[i], ports[i], list)
		}
		return fmt.Errorf("rule %d (%s, port %d): 127.0.0.1 is still forwarded under the whitelist %s, which leaves it out", i, protos[i], ports[i], list)
	}
	return nil
}

// TestPropNewWhitelistFiltersRunningStreamRules：一条已经在转发的流规则，
// 应用新白名单后，名单里的地址放行、被移除的地址被拒——流量上真的
// 放行/切断，监听器没有被重绑。
func TestPropNewWhitelistFiltersRunningStreamRules(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "rules")
		protos := make([]model.Protocol, n)
		for i := range protos {
			protos[i] = rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP}).Draw(t, fmt.Sprintf("proto%d", i))
		}
		before := rapid.SliceOfN(auditWhitelistEntry, 0, 3).Draw(t, "whitelistBefore")
		after := auditEditedWhitelist(t, before)
		wantBefore := auditAdmits(before, net.IPv4(127, 0, 0, 1))
		wantAfter := auditAdmits(after, net.IPv4(127, 0, 0, 1))

		auditRun(t, n, func(e *Local, ports []int) error {
			mappings := make([]model.Mapping, 0, n)
			for i, port := range ports {
				var host string
				var up int
				if protos[i] == model.TCP {
					host, up = auditMarkerUpstream(t, "served")
				} else {
					host, up = auditEchoUpstream(t)
				}
				mappings = append(mappings, model.Mapping{
					ID: itoa(i), Name: "rule" + itoa(i), Enabled: true, Protocol: protos[i],
					ListenPort: port, UpstreamHost: host, UpstreamPort: up,
				})
			}
			if _, err := e.Apply(Spec{Mappings: mappings, WhitelistIPs: before}); err != nil {
				return err
			}
			if err := auditWhitelistVerdict(protos, ports, wantBefore, fmt.Sprintf("the rules started with, %q", before)); err != nil {
				return err
			}
			res, err := e.Apply(Spec{Mappings: mappings, WhitelistIPs: after})
			if err != nil {
				return err
			}
			for i, port := range ports {
				addr := listenAddr(port)
				if slices.Contains(res.Started, addr) || slices.Contains(res.Stopped, addr) {
					return fmt.Errorf("rule %d: only the whitelist changed, from %q to %q, and its port %s was rebound (started %q, stopped %q)", i, before, after, addr, res.Started, res.Stopped)
				}
			}
			return auditWhitelistVerdict(protos, ports, wantAfter, fmt.Sprintf("the new one, %q", after))
		})
	})
}
