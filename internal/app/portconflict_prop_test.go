package app

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
)

// propPortRule stores one rule on listen in the given scene, the smallest
// row the port helpers will read.
func propPortRule(t *rapid.T, a *App, ws, name string, listen int, proto model.Protocol, enabled bool) model.Mapping {
	m, err := a.Store.CreateMapping(ws, model.Mapping{
		Name:         name,
		Protocol:     proto,
		Enabled:      enabled,
		ListenPort:   listen,
		UpstreamHost: "10.0.0.9",
		UpstreamPort: 8080,
		ProxyMode:    model.ProxyStandard,
	})
	if err != nil {
		t.Fatalf("create rule in %s: %v", ws, err)
	}
	return m
}

// propProtocol draws one of the four rule kinds.
func propProtocol(t *rapid.T, label string) model.Protocol {
	return rapid.SampledFrom([]model.Protocol{
		model.TCP, model.UDP, model.HTTP, model.HTTPS,
	}).Draw(t, label)
}

// propNoTool makes the process lookup answer nothing, so a conflict
// message is decided by the rules alone and no system tool is run.
func propNoTool(t *rapid.T) {
	t.Cleanup(withToolExecuter(func(ctx context.Context, name string, args []string) ([]byte, error) {
		return nil, errors.New("no such tool on this machine")
	}))
}

// propHold binds the port the way the engine would and hands back the
// release. ok is false when this machine will not give the test the port —
// taken, or held on one address the wildcard bind stands next to — in which
// case the draw is not one the test can decide.
func propHold(proto model.Protocol, port int) (release func(), ok bool) {
	if !engine.PortFree(port, proto == model.UDP) {
		return nil, false
	}
	addr := ":" + strconv.Itoa(port)
	if proto == model.UDP {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return nil, false
		}
		return func() { _ = c.Close() }, true
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, false
	}
	return func() { _ = l.Close() }, true
}

// TestPropClaimantOnlyNamesARuleInTheSceneYouAreLookingAt pins what the
// port error means to the person reading it: the rule it names is one on
// their screen. A rule from another scene is not a conflict they can act
// on — they cannot even see it — so it must never be the answer.
func TestPropClaimantOnlyNamesARuleInTheSceneYouAreLookingAt(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		foreign, err := a.Store.CreateWorkspace("另一个场景")
		if err != nil {
			t.Fatalf("create scene: %v", err)
		}
		port := rapid.IntRange(1024, 65535).Draw(t, "port")
		proto := propProtocol(t, "proto")
		propPortRule(t, a, foreign.ID, "别人的规则", port, proto, true)

		if c := a.claimant(port, proto, ""); c != nil {
			t.Fatalf("port %d was reported as claimed by 「%s」, a rule in a scene the user is not looking at", port, c.Name)
		}
	})
}

// TestPropBindHintOnlyNamesRulesYouCanSee pins the same promise for the
// sentence under a bind failure: "被「甲」和「乙」同时监听" is only true
// of rules in the scene being applied, which is the scene the engine runs.
func TestPropBindHintOnlyNamesRulesYouCanSee(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		propNoTool(t)
		foreign, err := a.Store.CreateWorkspace("另一个场景")
		if err != nil {
			t.Fatalf("create scene: %v", err)
		}
		port := rapid.IntRange(1024, 65535).Draw(t, "port")
		proto := propProtocol(t, "proto")
		protoName := "TCP"
		if proto == model.UDP {
			protoName = "UDP"
		}
		propPortRule(t, a, foreign.ID, "甲", port, proto, true)
		propPortRule(t, a, foreign.ID, "乙", port, proto, true)

		hint := a.bindHint(&engine.ErrBind{Port: port, Proto: protoName, Err: errors.New("address already in use")})
		for _, name := range []string{"「甲」", "「乙」"} {
			if strings.Contains(hint, name) {
				t.Fatalf("the hint names %s, a rule in another scene: %q", name, hint)
			}
		}
	})
}

// TestPropClaimantNeverNamesTheRuleBeingEdited pins the everyday edit:
// a rule resaved on the port it already listens on is not in conflict
// with itself, so the form must not refuse the save over its own row.
func TestPropClaimantNeverNamesTheRuleBeingEdited(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		port := rapid.IntRange(1024, 65535).Draw(t, "port")
		proto := propProtocol(t, "proto")
		own := propPortRule(t, a, a.ActiveWorkspace(), "自己", port, proto, true)

		if c := a.claimant(port, proto, own.ID); c != nil {
			t.Fatalf("editing 「%s」 on its own port %d reported 「%s」 as the conflict", own.Name, port, c.Name)
		}
	})
}

// TestPropSuggestionNeverLandsOnASavedRule pins the reason suggestPort
// steps over every saved listen port, disabled ones included: a port that
// collides with a stored rule only moves the error one save later, and a
// suggestion outside the walk's window is not a suggestion.
func TestPropSuggestionNeverLandsOnASavedRule(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		ws := a.ActiveWorkspace()
		start := rapid.IntRange(1024, 65535).Draw(t, "start")
		// Saved rules sit where the walk will look, so stepping over them
		// is what the test actually exercises.
		saved := map[int]bool{}
		for i, n := 0, rapid.IntRange(1, 6).Draw(t, "rules"); i < n; i++ {
			port := start + rapid.IntRange(-freePortWindow, freePortWindow).Draw(t, "offset")
			if !model.ValidPort(port) || saved[port] {
				continue
			}
			saved[port] = true
			propPortRule(t, a, ws, "规则"+strconv.Itoa(i), port, propProtocol(t, "ruleProto"),
				rapid.Bool().Draw(t, "enabled"))
		}
		proto := propProtocol(t, "proto")

		got := a.suggestPort(start, proto)
		if got == 0 {
			return
		}
		if !model.ValidPort(got) {
			t.Fatalf("the suggestion %d is not a port", got)
		}
		if saved[got] {
			t.Fatalf("the suggestion %d is a port a saved rule already listens on", got)
		}
		if d := got - start; d > freePortWindow || d < -freePortWindow {
			t.Fatalf("the suggestion %d sits %d away from %d, outside the walk's window", got, d, start)
		}
	})
}

// TestPropProbeNamesTheRuleThatHoldsThePort pins what the sentence under
// the port field is for: when a saved rule owns the port, the answer names
// that rule, so the person can go and change it. Stream rules are the
// kinds that cannot share a port with each other; two web rules of one
// protocol may, so they are not a claim. A port this test cannot take for
// itself is not a case it can decide, so those draws are left alone.
func TestPropProbeNamesTheRuleThatHoldsThePort(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		propNoTool(t)
		proto := rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP}).Draw(t, "proto")
		port := rapid.IntRange(1024, 65535).Draw(t, "port")
		name := "占用者" + strconv.Itoa(rapid.IntRange(1, 99).Draw(t, "n"))
		propPortRule(t, a, a.ActiveWorkspace(), name, port, proto, true)

		release, ok := propHold(proto, port)
		if !ok {
			return
		}
		defer release()

		why, suggest := a.probeListenPort(port, proto, "")
		if why == "" {
			t.Fatalf("port %d (%s) is held, yet the probe said nothing", port, proto)
		}
		if !strings.Contains(why, "「"+name+"」") {
			t.Fatalf("the saved rule 「%s」 holds port %d, yet the answer names no rule: %q", name, port, why)
		}
		if suggest != 0 && !model.ValidPort(suggest) {
			t.Fatalf("the offered port %d is not a port", suggest)
		}
	})
}

// TestPropProbeIsSilentOnAPortItCanTake pins the other half: a port this
// test just bound and let go is not worth a word, whatever rule is saved
// on it — a disabled rule on a free port is not a conflict.
func TestPropProbeIsSilentOnAPortItCanTake(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		propNoTool(t)
		proto := propProtocol(t, "proto")
		port := rapid.IntRange(1024, 65535).Draw(t, "port")
		propPortRule(t, a, a.ActiveWorkspace(), "已停用", port, proto, false)

		release, ok := propHold(proto, port)
		if !ok {
			return
		}
		release()

		if why, suggest := a.probeListenPort(port, proto, ""); why != "" || suggest != 0 {
			t.Fatalf("port %d (%s) is free, yet the probe answered why=%q suggest=%d", port, proto, why, suggest)
		}
	})
}

// TestPropFindFreePortIsTheNearestOneCountingUp pins the walk itself: the
// answer is free and inside the window, nothing nearer was free, and at
// equal distance the higher port wins so the number reads as "the next one".
func TestPropFindFreePortIsTheNearestOneCountingUp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		start := rapid.IntRange(freePortWindow+1, 65535-freePortWindow).Draw(t, "start")
		// Free ports sit inside the walk's window, so the nearest one and
		// the tie between the two directions are both reachable.
		free := map[int]bool{}
		for i, n := 0, rapid.IntRange(0, 8).Draw(t, "free"); i < n; i++ {
			free[start+rapid.IntRange(-freePortWindow, freePortWindow).Draw(t, "offset")] = true
		}
		isFree := func(p int) bool { return model.ValidPort(p) && free[p] }

		got := findFreePort(start, func(p int) bool { return free[p] })

		if got == 0 {
			for d := 1; d <= freePortWindow; d++ {
				if isFree(start+d) || isFree(start-d) {
					t.Fatalf("findFreePort(%d) said nothing is free, but %d is", start, start+d)
				}
			}
			return
		}
		if !isFree(got) {
			t.Fatalf("findFreePort(%d) = %d, which is not a free port", start, got)
		}
		dist := got - start
		if dist < 0 {
			dist = -dist
		}
		if dist > freePortWindow {
			t.Fatalf("findFreePort(%d) = %d, %d away, outside the window", start, got, dist)
		}
		for d := 1; d < dist; d++ {
			if isFree(start + d) {
				t.Fatalf("findFreePort(%d) = %d, but %d is nearer", start, got, start+d)
			}
			if isFree(start - d) {
				t.Fatalf("findFreePort(%d) = %d, but %d is nearer", start, got, start-d)
			}
		}
		if got < start && isFree(start+dist) {
			t.Fatalf("findFreePort(%d) = %d, but %d is free at the same distance and counting up comes first",
				start, got, start+dist)
		}
	})
}
