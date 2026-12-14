package app

import (
	"fmt"
	"net"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/testport"
	"pgregory.net/rapid"
)

// TestPropRuleInfoReturnsFirstMatchingRow publishes a run of snapshots —
// rows added, dropped, reordered and duplicated, then each one refreshed
// with its ids in place — and asks for ids that are in them and ids that
// are not. What comes back must be the first row carrying the id, as a
// scan of the rows would find it, and nothing at all for an absent id.
func TestPropRuleInfoReturnsFirstMatchingRow(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.SampledFrom([]string{"", "甲", "乙", "丙"})
		a := &App{}
		publish := func(rows []engine.RuleStatus) {
			t.Helper()
			a.mu.Lock()
			a.setRules(rows)
			a.mu.Unlock()
			ids := make([]string, len(rows))
			for i := range rows {
				ids[i] = rows[i].MappingID
			}
			for _, id := range append(slices.Clone(ids), "缺失", "丁") {
				var want engine.RuleStatus
				if i := slices.Index(ids, id); i >= 0 {
					want = rows[i]
				}
				if got := a.RuleInfo(id); got != want {
					t.Fatalf("RuleInfo(%q) = %+v, want %+v for %v", id, got, want, ids)
				}
			}
		}
		for range rapid.IntRange(0, 5).Draw(t, "snapshots") {
			ids := rapid.SliceOfN(key, 0, 24).Draw(t, "ids")
			rows := make([]engine.RuleStatus, len(ids))
			for i, id := range ids {
				rows[i] = engine.RuleStatus{MappingID: id, Connections: int64(i + 1)}
			}
			publish(rows)

			// Traffic moving the counters leaves every id where it was.
			moved := slices.Clone(rows)
			for i := range moved {
				moved[i].Connections += 100
			}
			publish(moved)
		}
	})
}

// TestSetRulesKeepsIndexAcrossCounterRefresh pins what the index is for.
// The watcher refreshes about once a second and traffic moves a counter
// most times, so a refresh like that has to publish without allocating;
// only a refresh that moves the ids pays for a new index.
func TestSetRulesKeepsIndexAcrossCounterRefresh(t *testing.T) {
	a := &App{}
	publish := func(rows []engine.RuleStatus) {
		a.mu.Lock()
		a.setRules(rows)
		a.mu.Unlock()
	}
	publish([]engine.RuleStatus{{MappingID: "a"}, {MappingID: "b"}})
	counters := []engine.RuleStatus{{MappingID: "a", Connections: 9}, {MappingID: "b", Active: 1}}
	if allocs := testing.AllocsPerRun(100, func() { publish(counters) }); allocs != 0 {
		t.Fatalf("a refresh that moved only counters allocated %v times, want 0", allocs)
	}
	first := []engine.RuleStatus{{MappingID: "a"}, {MappingID: "b"}}
	second := []engine.RuleStatus{{MappingID: "b"}, {MappingID: "a"}}
	flipped := false
	if allocs := testing.AllocsPerRun(100, func() {
		flipped = !flipped
		if flipped {
			publish(second)
		} else {
			publish(first)
		}
	}); allocs == 0 {
		t.Fatal("refreshes that kept swapping the ids built no index")
	}
	publish(nil)
	if allocs := testing.AllocsPerRun(100, func() { publish(nil) }); allocs != 0 {
		t.Fatalf("an empty refresh allocated %v times, want 0", allocs)
	}
}

// TestRuleInfoConcurrentPublication reads while two layouts of rows take
// turns publishing. Every answer has to be a row of one layout or the
// other, or the empty answer — never a mix of the two.
func TestRuleInfoConcurrentPublication(t *testing.T) {
	a := &App{}
	two := []engine.RuleStatus{{MappingID: "a", Connections: 1}, {MappingID: "b", Connections: 2}}
	one := []engine.RuleStatus{{MappingID: "b", Connections: 3}}
	a.mu.Lock()
	a.setRules(two)
	a.mu.Unlock()
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			a.mu.Lock()
			if i%2 == 0 {
				a.setRules(two)
			} else {
				a.setRules(one)
			}
			a.mu.Unlock()
		}
	}()
	defer func() {
		close(stop)
		writer.Wait()
	}()
	inTwo := engine.RuleStatus{MappingID: "b", Connections: 2}
	inOne := engine.RuleStatus{MappingID: "b", Connections: 3}
	for range 20000 {
		switch got := a.RuleInfo("b"); {
		case got == inTwo, got == inOne:
		default:
			t.Fatalf("RuleInfo(\"b\") = %+v, a row of neither layout", got)
		}
		if got := a.RuleInfo("a"); got.MappingID == "b" {
			t.Fatalf("RuleInfo(\"a\") answered with b: %+v", got)
		}
	}
}

// Each field changes in isolation, in every slot and in both directions.
func TestRuleSnapshotChanged(t *testing.T) {
	at := time.Unix(100, 123).UTC()
	base := []engine.RuleStatus{{MappingID: "a"}, {MappingID: "b"}, {MappingID: "c"}}
	for i := range base {
		base[i].LastErrAt, base[i].LastCloseAt = at, at
	}
	check := func(name string, next []engine.RuleStatus, want bool) {
		t.Helper()
		forward, reverse := ruleSnapshotChanged(base, next), ruleSnapshotChanged(next, base)
		if forward != want || reverse != want {
			t.Errorf("%s: forward=%v reverse=%v, want %v", name, forward, reverse, want)
		}
	}
	check("same rows", slices.Clone(base), false)
	check("row count", base[:2], true)
	zone := time.FixedZone("UTC+8", 8*60*60)
	for _, tc := range []struct {
		name string
		news bool
		edit func(*engine.RuleStatus)
	}{
		{"mapping", true, func(r *engine.RuleStatus) { r.MappingID += "2" }},
		{"listening", true, func(r *engine.RuleStatus) { r.Listening = !r.Listening }},
		{"active", true, func(r *engine.RuleStatus) { r.Active++ }},
		{"connections", true, func(r *engine.RuleStatus) { r.Connections++ }},
		{"bytes in", true, func(r *engine.RuleStatus) { r.BytesIn++ }},
		{"bytes out", true, func(r *engine.RuleStatus) { r.BytesOut++ }},
		{"last close", true, func(r *engine.RuleStatus) { r.LastCloseAt = at.Add(time.Nanosecond) }},
		{"last error time", true, func(r *engine.RuleStatus) { r.LastErrAt = at.Add(time.Nanosecond) }},
		{"last error text", true, func(r *engine.RuleStatus) { r.LastErr = "refused" }},
		{"row error", true, func(r *engine.RuleStatus) { r.Err = "端口已占用" }},
		{"warning", true, func(r *engine.RuleStatus) { r.Warning = "配置未生效" }},
		{"name", false, func(r *engine.RuleStatus) { r.Name = "改名" }},
		{"listen address", false, func(r *engine.RuleStatus) { r.Listen = ":9001" }},
		{"backend", false, func(r *engine.RuleStatus) { r.Backend = "localhost:8080" }},
		{"close time zone", false, func(r *engine.RuleStatus) { r.LastCloseAt = at.In(zone) }},
		{"error time zone", false, func(r *engine.RuleStatus) { r.LastErrAt = at.In(zone) }},
	} {
		for i := range base {
			next := slices.Clone(base)
			tc.edit(&next[i])
			check(fmt.Sprintf("%s row %d", tc.name, i), next, tc.news)
		}
	}
}

// TestEveryRuleFieldAsksForAFrameOrIsIdentity keeps the comparison above
// whole as the status grows. A field the comparison leaves out is never a
// reason to ask for a frame, so a cell that came to draw it would keep its
// last value. Each field must move the comparison or be named here as an
// identity field, which moves only on a re-apply and is not drawn from the
// snapshot. A field added to the status fails here until it is put in one
// of the two.
func TestEveryRuleFieldAsksForAFrameOrIsIdentity(t *testing.T) {
	identity := map[string]bool{"Name": true, "Listen": true, "Backend": true}
	status := reflect.TypeFor[engine.RuleStatus]()
	for i := range status.NumField() {
		field := status.Field(i)
		before := []engine.RuleStatus{{MappingID: "a"}}
		after := []engine.RuleStatus{{MappingID: "a"}}
		moved := reflect.ValueOf(&after[0]).Elem().Field(i)
		switch field.Type.Kind() {
		case reflect.String:
			moved.SetString("x")
		case reflect.Bool:
			moved.SetBool(true)
		case reflect.Int, reflect.Int64:
			moved.SetInt(1)
		case reflect.Struct:
			if field.Type != reflect.TypeFor[time.Time]() {
				t.Fatalf("%s is a %s: teach this test how to move it", field.Name, field.Type)
			}
			moved.Set(reflect.ValueOf(time.Unix(1, 0)))
		default:
			t.Fatalf("%s is a %s: teach this test how to move it", field.Name, field.Type)
		}
		if want := !identity[field.Name]; ruleSnapshotChanged(before, after) != want {
			t.Errorf("%s moving makes the comparison say changed = %v, want %v: add it to ruleSnapshotChanged or name it an identity field",
				field.Name, !want, want)
		}
		delete(identity, field.Name)
	}
	for name := range identity {
		t.Errorf("%q is named an identity field but is no longer on the status", name)
	}
}

// TestWatcherLifecycle pins the loop's lifecycle: Stop ends it, waits for
// the goroutine, and is safe to call again.
func TestWatcherLifecycle(t *testing.T) {
	w := newRuleWatcher(engine.NewLocal(), func() bool { return false }, nil)
	w.Start()
	w.Stop()
	w.Stop()
}

// TestRuleWatcherRefreshesWithoutReload walks the live path the table now
// has: a connection through a rule moves the engine's counters, and the
// watcher copies them into the app — no Reload, no apply, nothing the user
// does. The dial refuses upstream on purpose: a refusal is recorded too.
func TestRuleWatcherRefreshesWithoutReload(t *testing.T) {
	a := newTestApp(t)
	listen := freePort(t)
	if _, err := a.Eng.Apply(engine.Spec{Mappings: []model.Mapping{{
		ID: "m1", Name: "探针", Protocol: model.TCP, Enabled: true,
		ListenPort: listen, UpstreamHost: "127.0.0.1", UpstreamPort: 1,
	}}}); err != nil {
		t.Fatal(err)
	}

	// Before anything: the snapshot the frame reads is what the apply left.
	if got := a.RuleInfo("m1").Connections; got != 0 {
		t.Fatalf("a fresh rule has served nobody, got %d", got)
	}

	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listen), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()

	// The watcher's fallback is a second, so a few of them are plenty.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		info := a.RuleInfo("m1")
		if info.Connections >= 1 && info.LastErr != "" && !info.LastCloseAt.IsZero() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the watcher never carried the counters into the app: %+v", a.RuleInfo("m1"))
}

// freePort asks the kernel for a port nothing holds.
func freePort(t *testing.T) int {
	t.Helper()
	port, err := testport.TCP()
	if err != nil {
		t.Fatal(err)
	}
	return port
}
