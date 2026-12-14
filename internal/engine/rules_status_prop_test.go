package engine

import (
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// TestPropUnbuildableRuleIsNotReportedListening：构建失败的规则如实出现在
// Rules() 里——Err 写明原因、Listening 为假，哪怕同一端口上别的规则在跑；
// 构建成功的规则不受影响，照常服务。
func TestPropUnbuildableRuleIsNotReportedListening(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 3).Draw(t, "goodRules")
		goodShare := rapid.Bool().Draw(t, "goodRulesShareAPort")
		badShares := rapid.Bool().Draw(t, "brokenRuleSharesAPort")
		position := rapid.IntRange(0, n).Draw(t, "brokenRulePosition")
		unparseable := rapid.SampledFrom([]string{"://no-scheme", "http://up stream/", "http://%zz"}).Draw(t, "brokenProxyPass")

		auditRun(t, n+1, func(e *Local, ports []int) error {
			type good struct {
				host, body string
				listen     int
			}
			goods := make([]good, n)
			mappings := make([]model.Mapping, 0, n+1)
			for i := range goods {
				listen := ports[i]
				if goodShare {
					listen = ports[0]
				}
				goods[i] = good{host: fmt.Sprintf("g%d.example.test", i), body: "upstream " + itoa(i), listen: listen}
				_, up := auditRecordingUpstream(t, &auditRecorder{}, goods[i].body)
				mappings = append(mappings, model.Mapping{
					ID: itoa(i), Name: "good" + itoa(i), Enabled: true, Protocol: model.HTTP,
					ListenPort: listen, ServerNames: goods[i].host, UpstreamHost: "127.0.0.1", UpstreamPort: up,
				})
			}
			badListen := ports[n]
			if badShares {
				badListen = ports[0]
			}
			broken := model.Mapping{
				ID: "broken", Name: "broken", Enabled: true, Protocol: model.HTTP,
				ListenPort: badListen, ServerNames: "broken.example.test", UpstreamHost: "127.0.0.1", UpstreamPort: 1,
				ProxyPassURL: unparseable,
			}
			res, err := e.Apply(Spec{Mappings: slices.Insert(mappings, position, broken)})
			if err != nil {
				return err
			}

			rows := map[string]RuleStatus{}
			for _, row := range e.Rules() {
				rows[row.MappingID] = row
			}
			row, ok := rows[broken.ID]
			if !ok {
				return fmt.Errorf("the rule that could not be built (proxy_pass %q on %s) is missing from Rules(); warnings %q", unparseable, listenAddr(badListen), res.Warnings)
			}
			if row.Err == "" {
				return fmt.Errorf("the rule that could not be built (proxy_pass %q on %s) is reported without a reason: %+v; warnings %q", unparseable, listenAddr(badListen), row, res.Warnings)
			}
			if row.Listening {
				return fmt.Errorf("the rule that could not be built (proxy_pass %q on %s) is reported listening: err=%q listening=true; nothing serves it", unparseable, listenAddr(badListen), row.Err)
			}
			for i, g := range goods {
				row, ok := rows[itoa(i)]
				if !ok {
					return fmt.Errorf("rule %d is missing from Rules()", i)
				}
				if row.Err != "" || !row.Listening {
					return fmt.Errorf("rule %d, which built, reports err=%q listening=%t", i, row.Err, row.Listening)
				}
				status, body, err := auditGet(fmt.Sprintf("http://127.0.0.1:%d/", g.listen), g.host)
				if err != nil {
					return fmt.Errorf("GET %s through the proxy: %w", g.host, err)
				}
				if status != http.StatusOK || body != g.body {
					return fmt.Errorf("GET %s through the proxy: status %d, body %q; want 200 and %q", g.host, status, body, g.body)
				}
			}
			return nil
		})
	})
}

// 重复 ID 的第一行决定查询结果。第二次重建时，上次有而这次没有的 ID 也必须消失。
func TestPropRuleIndexUsesFirstRow(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := NewLocal()
		ids := []string{"a", "b", "c", "d"}
		for range 2 {
			e.rules = nil
			count := rapid.IntRange(0, 15).Draw(t, "rows")
			for range count {
				id := rapid.SampledFrom(ids).Draw(t, "id")
				problem := rapid.SampledFrom([]string{"invalid route", "invalid port", "unavailable"}).Draw(t, "reason")
				e.rules = append(e.rules, ruleEntry{status: RuleStatus{MappingID: id, Err: problem}})
			}
			e.updateRuleStates()
			for _, id := range ids {
				want := "未应用"
				for _, row := range e.rules {
					if row.status.MappingID == id {
						want = row.status.Err
						break
					}
				}
				if active, got := e.RuleState(id); active || got != want {
					t.Fatalf("RuleState(%q) = %t, %q; first matching row gives %q", id, active, got, want)
				}
			}
		}
	})
}

func TestPropHTTPStatsReadTheFirstMatchingRoute(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ids := []string{"", "one", "two", "three"}
		routes := make([]route, rapid.IntRange(1, 15).Draw(t, "count"))
		for i := range routes {
			routes[i] = route{mapping: model.Mapping{ID: rapid.SampledFrom(ids).Draw(t, "id")}, traffic: &ruleTraffic{}}
		}
		server, err := newHTTPForwarder(0, model.HTTP, routes, Spec{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		server.conns.Store(47)
		server.active.Store(19)
		for i := range routes {
			// Counters change after binding on real requests.
			routes[i].traffic.in.Store(int64(i + 1))
			routes[i].traffic.conns.Store(int64(2*i + 3))
			routes[i].traffic.active.Store(int32(i + 2))
		}
		for _, id := range append(ids, "unknown") {
			var wantBytes int64
			wantConnections, wantActive := int64(47), 19
			for i, r := range routes {
				if r.mapping.ID == id {
					wantBytes = int64(i + 1)
					wantConnections, wantActive = int64(2*i+3), i+2
					break
				}
			}
			got := server.stats(id)
			if got.bytesIn != wantBytes || got.connections != wantConnections || got.active != wantActive {
				t.Fatalf("id %q: got %+v, want bytes=%d connections=%d active=%d", id, got, wantBytes, wantConnections, wantActive)
			}
		}
		if err := server.Close(); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if got := server.stats(id); got.bytesIn != 0 || got.connections != 47 || got.active != 19 {
				t.Fatalf("closed server retained route %q: %+v", id, got)
			}
		}
	})
}

// TestPropConnectionSnapshotReadsActiveBeforeArrivals 固定两次原子读取
// 之间的调度：到达先增加累计数，离开只减少活跃数。无论生成多少到达、
// 离开，快照中的活跃数都不能超过累计数。
func TestPropConnectionSnapshotReadsActiveBeforeArrivals(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		initialActive := rapid.IntRange(0, 5).Draw(t, "initialActive")
		initialTotal := rapid.IntRange(initialActive, 20).Draw(t, "initialTotal")
		arrivals := rapid.IntRange(0, 5).Draw(t, "arrivals")
		departures := rapid.IntRange(0, initialActive).Draw(t, "departures")
		var active atomic.Int32
		var total atomic.Int64
		active.Store(int32(initialActive))
		total.Store(int64(initialTotal))
		gotActive, gotTotal := connectionSnapshot(
			func() int { return int(active.Load()) },
			func() int64 {
				before := total.Load()
				for range arrivals {
					total.Add(1)
					active.Add(1)
				}
				for range departures {
					active.Add(-1)
				}
				return before
			},
		)
		if gotActive < 0 || int64(gotActive) > gotTotal {
			t.Fatalf("active %d exceeds total %d after %d arrivals and %d departures", gotActive, gotTotal, arrivals, departures)
		}
		if gotActive != initialActive || gotTotal != int64(initialTotal) {
			t.Fatalf("snapshot active=%d total=%d, want %d and %d", gotActive, gotTotal, initialActive, initialTotal)
		}
		if finalActive, finalTotal := int(active.Load()), total.Load(); finalActive != initialActive+arrivals-departures || finalTotal != int64(initialTotal+arrivals) {
			t.Fatalf("final active=%d total=%d, want %d and %d", finalActive, finalTotal, initialActive+arrivals-departures, initialTotal+arrivals)
		}
	})
}

// TestPropTrafficSnapshotReadsBytesBeforeConnections 把新连接安排在累计数
// 读取之后、字节读取之前。正确顺序下，快照保留旧字节和旧计数，不会把新
// 字节算到尚未计入的连接上。
func TestPropTrafficSnapshotReadsBytesBeforeConnections(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		initialIn := rapid.Int64Range(0, 20).Draw(t, "initialIn")
		initialOut := rapid.Int64Range(0, 20).Draw(t, "initialOut")
		initialActive := rapid.IntRange(0, 5).Draw(t, "initialActive")
		minTotal := int64(initialActive)
		if initialIn > 0 || initialOut > 0 {
			minTotal = max(1, minTotal)
		}
		initialTotal := rapid.Int64Range(minTotal, 20).Draw(t, "initialTotal")
		arrivals := rapid.Int64Range(1, 5).Draw(t, "arrivals")
		var in, out, total atomic.Int64
		var active atomic.Int32
		in.Store(initialIn)
		out.Store(initialOut)
		active.Store(int32(initialActive))
		total.Store(initialTotal)

		got := trafficSnapshot(
			func() (int64, int64) { return in.Load(), out.Load() },
			func() int { return int(active.Load()) },
			func() int64 {
				before := total.Load()
				total.Add(1)
				active.Add(1)
				in.Add(arrivals)
				out.Add(arrivals)
				return before
			},
		)
		if got.bytesIn != initialIn || got.bytesOut != initialOut || got.active != initialActive || got.connections != initialTotal {
			t.Fatalf("snapshot=%+v, want bytes=%d/%d active=%d total=%d", got, initialIn, initialOut, initialActive, initialTotal)
		}
		if (got.bytesIn != 0 || got.bytesOut != 0) && got.connections == 0 {
			t.Fatalf("bytes %d/%d arrived before the counted connection: %+v", got.bytesIn, got.bytesOut, got)
		}
		if in.Load() != initialIn+arrivals || out.Load() != initialOut+arrivals || active.Load() != int32(initialActive+1) || total.Load() != initialTotal+1 {
			t.Fatalf("writer final state in=%d out=%d active=%d total=%d", in.Load(), out.Load(), active.Load(), total.Load())
		}
	})
}
