package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/lianxin255/jumpboard/internal/model"
	"pgregory.net/rapid"
)

// TestMappingsFrameDoesNotRefilter pins the page's cost between inputs. A
// frame that redraws the same search must not filter and copy the rule
// book again: with a search word up, ten thousand rules cost four
// megabytes per frame before the table kept its filtered rows.
func TestMappingsFrameDoesNotRefilter(t *testing.T) {
	a := newTestApp(t)
	mappings := frameCacheRules(4000)
	if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), mappings); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	v := NewViewForTest(a)
	v.query = "rule-1"
	tt := ui.NewTester(v.Draw, 1280, 900)
	tt.Frame()
	if got := testing.AllocsPerRun(5, func() { tt.Frame() }); got > 3000 {
		t.Fatalf("an unchanged search filtered the rule book again: %.0f allocations per frame", got)
	}
}

// TestMappingsFrameWithAIFilterDoesNotRefilter is the same bound with a
// landed AI filter naming every rule: a frame that redraws it must
// neither copy the id set nor narrow the rows again.
func TestMappingsFrameWithAIFilterDoesNotRefilter(t *testing.T) {
	a := newTestApp(t)
	mappings := frameCacheRules(4000)
	if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), mappings); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	// Every rule is kept, so the id set and the row list a wasteful frame
	// would copy are at their largest.
	landAIFilter(t, a, 1)
	v := NewViewForTest(a)
	tt := ui.NewTester(v.Draw, 1280, 900)
	tt.Frame()
	// One copy of the id set and one rebuilt row list are each a single
	// allocation, so this bound counts bytes where the test above counts
	// allocations. A warm frame costs about a tenth of the bound.
	if got := bytesPerFrame(5, tt.Frame); got > 64<<10 {
		t.Fatalf("an unchanged AI filter narrowed the rule book again: %.0f bytes per frame", got)
	}
}

// bytesPerFrame averages the bytes one frame allocates. AllocsPerRun
// cannot see a waste that is one large allocation, which a copied map or
// a rebuilt row list is.
func bytesPerFrame(runs int, frame func()) float64 {
	frame()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range runs {
		frame()
	}
	runtime.ReadMemStats(&after)
	return float64(after.TotalAlloc-before.TotalAlloc) / float64(runs)
}

// aiFilterGateway points the app at a stub model and returns the way to
// set the ids its next ask answers with.
func aiFilterGateway(t interface {
	Helper()
	Fatal(args ...any)
	Cleanup(func())
}, a *App) func(ids ...string) {
	t.Helper()
	var mu sync.Mutex
	var reply []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "test-model"); err != nil {
		t.Fatal(err)
	}
	return func(ids ...string) {
		data, err := json.Marshal(map[string]any{"ids": ids, "rationale": "测试用的理由"})
		if err != nil {
			t.Fatal(err)
		}
		envelope, err := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": string(data)}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		reply = envelope
		mu.Unlock()
	}
}

// landAIFilter lands a filter naming every n-th stored rule. The ids come
// from the store: the reply is intersected with the rows the ask sent, and
// a rule inserted without an id is given one there, so the ids the test
// seeded would name nothing.
func landAIFilter(t interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
	Cleanup(func())
}, a *App, every int) {
	t.Helper()
	answer := aiFilterGateway(t, a)
	stored, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range stored {
		if i%every == 0 {
			ids = append(ids, stored[i].ID)
		}
	}
	answer(ids...)
	if err := a.AskAIFilter("每隔一条"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, landed, _ := a.aiFilter(); len(landed) != len(ids) {
		t.Fatalf("the landed filter keeps %d rules, want the %d the stub named", len(landed), len(ids))
	}
}

// TestMappingsTypingDoesNotRebuildSearchText pins a keystroke's cost:
// with a large rule book searched, every new search word must match
// against text built once per rule, not build it again for every rule.
func TestMappingsTypingDoesNotRebuildSearchText(t *testing.T) {
	a := newTestApp(t)
	mappings := frameCacheRules(4000)
	if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), mappings); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	v := NewViewForTest(a)
	tt := ui.NewTester(v.Draw, 1280, 900)
	v.query = "rule-1"
	tt.Frame()
	words := []string{"rule-11", "rule-111", "nothing", "rule-1999"}
	at := 0
	if got := testing.AllocsPerRun(20, func() {
		v.query = words[at%len(words)]
		at++
		tt.Frame()
	}); got > 4000 {
		t.Fatalf("a new search word rebuilt every rule's search text: %.0f allocations per keystroke", got)
	}
}

// TestPropTableCacheMatchesRefilter compares the cached table inputs with
// the plain filter after every kind of change that can make them stale: a
// rule added, toggled or removed and reloaded, or the search, the status
// segment or the group chip replaced.
func TestPropTableCacheMatchesRefilter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		v := NewViewForTest(a)
		var ids, gone []string
		for step := rapid.IntRange(1, 30).Draw(t, "steps"); step > 0; step-- {
			var reloadErr error
			switch rapid.IntRange(0, 5).Draw(t, "change") {
			case 0:
				row, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
					Name:     "rule-" + fmt.Sprint(rapid.IntRange(0, 9).Draw(t, "name")),
					Protocol: model.TCP, Enabled: rapid.Bool().Draw(t, "enabled"),
					ListenPort: 30000 + step, UpstreamHost: "127.0.0.1", UpstreamPort: 8000,
					Group: rapid.SampledFrom([]string{"", "group-0", "group-1"}).Draw(t, "group"),
				})
				reloadErr = err
				if err == nil {
					ids = append(ids, row.ID)
				}
			case 1, 2:
				if len(ids) == 0 {
					continue
				}
				at := rapid.IntRange(0, len(ids)-1).Draw(t, "row")
				if rapid.Bool().Draw(t, "remove") {
					reloadErr = a.Store.DeleteMapping(ids[at])
					gone = append(gone, ids[at])
					ids = slices.Delete(ids, at, at+1)
					continue
				}
				reloadErr = a.Store.SetMappingEnabled(ids[at], rapid.Bool().Draw(t, "enabled"))
			default:
				v.query = rapid.SampledFrom([]string{"", "rule-1", "rule-", "nothing"}).Draw(t, "query")
				v.filter = rapid.IntRange(0, 2).Draw(t, "filter")
				v.groupFilter = rapid.SampledFrom([]string{"", "group-0", "group-1"}).Draw(t, "chip")
			}
			if reloadErr != nil {
				t.Fatal(reloadErr)
			}
			if err := a.Reload(); err != nil {
				t.Fatal(err)
			}
			mappings, generation := a.mappingSet()
			want := filterMappings(mappings, v.query, v.filter, v.groupFilter)
			if got := v.tableRows(mappings, generation); !sameRules(got, want) {
				t.Fatalf("step %d: the table holds %d rows, the filter keeps %d", step, len(got), len(want))
			}
			wantGroups := distinctGroups(mappings)
			if got := v.tableGroups(mappings, generation); !slices.Equal(got, wantGroups) {
				t.Fatalf("step %d: groups = %v, want %v", step, got, wantGroups)
			}
			live := v.liveMappingIDs(mappings, generation)
			for _, m := range mappings {
				if !live[m.ID] {
					t.Fatalf("step %d: rule %q is in the book and not live", step, m.ID)
				}
			}
			for _, id := range gone {
				if live[id] {
					t.Fatalf("step %d: deleted rule %q is still live", step, id)
				}
			}
		}
	})
}

// TestPropFrameCacheSurvivesConcurrentReloads reloads the rule book from
// another goroutine while the frame reads it. The generation must never
// go backwards, and the frame's rows must always match a plain filter of
// the slice it was handed.
func TestPropFrameCacheSurvivesConcurrentReloads(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		mappings := frameCacheRules(rapid.IntRange(1, 30).Draw(t, "rules"))
		if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), mappings); err != nil {
			t.Fatal(err)
		}
		if err := a.Reload(); err != nil {
			t.Fatal(err)
		}
		v := NewViewForTest(a)
		v.query = rapid.SampledFrom([]string{"", "rule-1"}).Draw(t, "query")
		v.filter = rapid.IntRange(0, 2).Draw(t, "filter")
		steps := rapid.IntRange(1, 30).Draw(t, "steps")
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; i < steps; i++ {
				if err := a.Store.SetMappingEnabled(mappings[i%len(mappings)].ID, i%2 == 0); err != nil {
					t.Error(err)
					return
				}
				if err := a.Reload(); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		var last uint64
		for first := true; ; first = false {
			current, generation := a.mappingSet()
			if !first && generation < last {
				t.Fatalf("generation went backwards: %d after %d", generation, last)
			}
			last = generation
			want := filterMappings(current, v.query, v.filter, v.groupFilter)
			if got := v.tableRows(current, generation); !sameRules(got, want) {
				t.Fatalf("generation %d: the table holds %d rows, the filter keeps %d", generation, len(got), len(want))
			}
			select {
			case <-done:
				return
			default:
			}
		}
	})
}

// TestPropAINarrowedMatchesPlainFilter lands and clears AI filters while
// the rules and the search change around them. The cached narrowing must
// always equal a plain cut of the rows by the landed set, the filter's
// generation must never go backwards, and a set the frame read earlier
// must survive every later change untouched.
func TestPropAINarrowedMatchesPlainFilter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propApp(t)
		if err := a.Store.ReplaceAllMappings(a.ActiveWorkspace(), frameCacheRules(rapid.IntRange(1, 12).Draw(t, "rules"))); err != nil {
			t.Fatal(err)
		}
		rules, err := a.Store.ListMappings(a.ActiveWorkspace())
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Reload(); err != nil {
			t.Fatal(err)
		}
		answer := aiFilterGateway(t, a)
		v := NewViewForTest(a)
		var last, heldGeneration uint64
		var held, heldCopy map[string]bool
		for step := rapid.IntRange(1, 14).Draw(t, "steps"); step > 0; step-- {
			switch rapid.IntRange(0, 4).Draw(t, "change") {
			case 0, 1:
				var ids []string
				for _, m := range rules {
					if rapid.Bool().Draw(t, "kept") {
						ids = append(ids, m.ID)
					}
				}
				if rapid.Bool().Draw(t, "ghost") {
					ids = append(ids, "ghost")
				}
				answer(ids...)
				if err := a.AskAIFilter("筛选"); err != nil {
					t.Fatal(err)
				}
			case 2:
				a.ClearAIFilter()
			case 3:
				at := rapid.IntRange(0, len(rules)-1).Draw(t, "rule")
				if err := a.Store.SetMappingEnabled(rules[at].ID, rapid.Bool().Draw(t, "enabled")); err != nil {
					t.Fatal(err)
				}
				if err := a.Reload(); err != nil {
					t.Fatal(err)
				}
			default:
				v.query = rapid.SampledFrom([]string{"", "rule-1", "nothing"}).Draw(t, "query")
			}
			if held != nil && !reflect.DeepEqual(held, heldCopy) {
				t.Fatalf("step %d: the filter published as %d was written in place", step, heldGeneration)
			}
			current, generation := a.mappingSet()
			rows := v.tableRows(current, generation)
			_, _, aiQuery, _, ids, aiGeneration := a.aiFilter()
			if aiGeneration < last {
				t.Fatalf("step %d: filter generation went backwards: %d after %d", step, aiGeneration, last)
			}
			last = aiGeneration
			if aiQuery != "" && aiGeneration != heldGeneration {
				held, heldCopy, heldGeneration = ids, maps.Clone(ids), aiGeneration
			}
			// The page narrows only while a filter has landed.
			shown := rows
			if aiQuery != "" {
				shown = v.aiNarrowed(rows, ids, aiGeneration)
			}
			var want []model.Mapping
			for _, m := range rows {
				if aiQuery == "" || ids[m.ID] {
					want = append(want, m)
				}
			}
			if !sameRules(shown, want) {
				t.Fatalf("step %d: the table holds %d rows, the filter keeps %d", step, len(shown), len(want))
			}
		}
	})
}

// sameRules compares two rule lists field by field; a list that was
// never appended to and one that ended empty are the same list.
func sameRules(x, y []model.Mapping) bool {
	return slices.EqualFunc(x, y, func(a, b model.Mapping) bool { return reflect.DeepEqual(a, b) })
}

// TestPropSearchIndexMatchesPlainFilter searches rule books of varied
// shapes — every protocol, default and explicit ports, domains, mixed
// case, Chinese names — with words taken from the rules' own fields and
// with junk. The page's indexed filter must keep exactly the rules the
// plain filter keeps, across new books and new words alike.
func TestPropSearchIndexMatchesPlainFilter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		v := &View{}
		var book []model.Mapping
		generation := uint64(0)
		for step := rapid.IntRange(1, 30).Draw(t, "steps"); step > 0; step-- {
			switch rapid.IntRange(0, 4).Draw(t, "change") {
			case 0, 1:
				generation++
				book = nil
				for i := range rapid.IntRange(0, 25).Draw(t, "rules") {
					book = append(book, model.Mapping{
						ID:           fmt.Sprintf("id-%d", i),
						Name:         rapid.SampledFrom([]string{"规则 MySQL", "Web API", "redis-cache", "内网服务"}).Draw(t, "name") + fmt.Sprint(i),
						Protocol:     rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP, model.HTTP, model.HTTPS}).Draw(t, "proto"),
						Enabled:      rapid.Bool().Draw(t, "enabled"),
						ListenPort:   rapid.SampledFrom([]int{0, 80, 443, 8080, 30000 + i}).Draw(t, "listen"),
						ServerNames:  rapid.SampledFrom([]string{"", "api.Example.COM", "a.test b.test"}).Draw(t, "names"),
						UpstreamHost: rapid.SampledFrom([]string{"127.0.0.1", "10.0.0.1", "Db.Internal"}).Draw(t, "host"),
						UpstreamPort: rapid.SampledFrom([]int{0, 80, 5432, 8000 + i}).Draw(t, "upstream"),
						Group:        rapid.SampledFrom([]string{"", "group-a", "组乙"}).Draw(t, "group"),
					})
				}
			default:
				v.filter = rapid.IntRange(0, 2).Draw(t, "filter")
				v.groupFilter = rapid.SampledFrom([]string{"", "group-a", "组乙"}).Draw(t, "chip")
				v.query = rapid.SampledFrom([]string{"", "nothing", "80", "默认", "未设置端口", "127.0.0.1:80"}).Draw(t, "junk")
				if len(book) > 0 && rapid.Bool().Draw(t, "fromRule") {
					m := book[rapid.IntRange(0, len(book)-1).Draw(t, "rule")]
					listen, _ := localListenLabel(m)
					words := []string{m.Name, m.ServerNames, m.UpstreamHost, listen,
						strconv.Itoa(m.ListenPort), strconv.Itoa(m.UpstreamPort), string(m.Protocol)}
					word := words[rapid.IntRange(0, len(words)-1).Draw(t, "field")]
					switch rapid.IntRange(0, 3).Draw(t, "shape") {
					case 0:
						word = strings.ToUpper(word)
					case 1:
						if at := rapid.IntRange(0, len(word)).Draw(t, "cut"); at < len(word) {
							word = strings.TrimSpace(word[at:])
						}
					case 2:
						word = " " + word + " "
					}
					v.query = word
				}
			}
			want := filterMappings(book, v.query, v.filter, v.groupFilter)
			if got := v.tableRows(book, generation); !sameRules(got, want) {
				t.Fatalf("step %d: query %q keeps %d rows, the plain filter keeps %d", step, v.query, len(got), len(want))
			}
		}
	})
}

// filterMappings is the plain filter the page's caches are checked
// against: it builds every rule's search text on every call.
func filterMappings(all []model.Mapping, query string, filter int, group string) []model.Mapping {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" && filter == 0 && group == "" {
		return all
	}
	out := make([]model.Mapping, 0, len(all))
	for _, m := range all {
		if group != "" && m.Group != group {
			continue
		}
		switch filter {
		case 1:
			if !m.Enabled {
				continue
			}
		case 2:
			if m.Enabled {
				continue
			}
		}
		if q != "" {
			listen, _ := localListenLabel(m)
			hay := strings.ToLower(m.Name + " " + m.ServerNames + " " + m.UpstreamHost + " " +
				listen + " " + strconv.Itoa(m.UpstreamPort) + " " + string(m.Protocol))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func frameCacheRules(n int) []model.Mapping {
	mappings := make([]model.Mapping, n)
	for i := range mappings {
		mappings[i] = model.Mapping{
			Name: fmt.Sprintf("rule-%d", i), Protocol: model.TCP, Enabled: true,
			ListenPort: 20000 + i, UpstreamHost: "127.0.0.1", UpstreamPort: 8000, Group: "group",
		}
	}
	return mappings
}

// TestAIFilterGenerationMovesWithEveryPublication pins what the frame
// keys its derived filter state on: every publication of the filter — an
// ask starting, the answer landing or failing, and a clear — must move
// the generation. A publication that left it still would let a cache
// serve the answer before it.
func TestAIFilterGenerationMovesWithEveryPublication(t *testing.T) {
	a := newTestApp(t)
	port := sparePort(t)
	if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
		Name: "规则", Protocol: model.TCP, Enabled: true, ListenPort: port, UpstreamHost: "127.0.0.1", UpstreamPort: port,
	}); err != nil {
		t.Fatal(err)
	}
	rules, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules: %v %d", err, len(rules))
	}
	status := http.StatusOK
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		data, _ := json.Marshal(map[string]any{"ids": []string{rules[0].ID}, "rationale": "理由"})
		envelope, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": string(data)}}},
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(envelope)
	}))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "test-model"); err != nil {
		t.Fatal(err)
	}
	generation := func() uint64 {
		_, _, _, _, _, current := a.aiFilter()
		return current
	}
	ask := func() {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- a.AskAIFilter("筛选") }()
		<-started
		during := generation()
		release <- struct{}{}
		err := <-done
		if generation() == during {
			t.Fatalf("an answer landing (err=%v) did not publish a new filter state", err)
		}
		if (err == nil) != (status == http.StatusOK) {
			t.Fatalf("ask with status %d returned %v", status, err)
		}
	}

	a.ClearAIFilter()
	if cleared := generation(); cleared == 0 {
		t.Fatal("a clear did not publish a new filter state")
	}
	before := generation()
	ask()
	if during := generation(); during != before+2 {
		t.Fatalf("one ask publishes twice, start and landing: %d after %d", during, before)
	}
	status = http.StatusInternalServerError
	ask()
}
