package store

// 本文件只做测量，不改生产代码。每个基准各用一个临时目录里的 SQLite 文件，
// 走和应用一样的打开方式（WAL、单连接、默认同步级别），量的就是应用实际
// 付出的代价。

import (
	"strconv"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/nginx"
)

// benchSizes 是读表基准都跑的规则数；2000 是给「规则很多的人」留的。
var benchSizes = []int{1, 10, 100, 500, 2000}

// benchOpen 开一个空的临时库，和应用启动时做同样的初始化。
func benchOpen(b *testing.B) *Store {
	s, err := Open(b.TempDir() + "/data.db")
	if err != nil {
		b.Fatal(err)
	}
	if err := s.EnsureLocalHost(); err != nil {
		b.Fatal(err)
	}
	if err := s.EnsureWorkspaces(); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })
	return s
}

func benchMapping(i int) model.Mapping {
	return model.Mapping{
		ID:           "perf-mapping-" + strconv.Itoa(i),
		Name:         "perf" + strconv.Itoa(i),
		Group:        "group-" + strconv.Itoa(i%10),
		Enabled:      true,
		Protocol:     model.TCP,
		ListenPort:   20000 + i,
		UpstreamHost: "10." + strconv.Itoa(i/250) + "." + strconv.Itoa(i%250) + ".12",
		UpstreamPort: 8000 + i%1000,
	}
}

// benchSeeded 开库并建好 n 条映射，返回库、场景 ID 和建好的映射。
func benchSeeded(b *testing.B, n int) (*Store, string, []model.Mapping) {
	s := benchOpen(b)
	ws := s.ActiveWorkspace()
	ms := make([]model.Mapping, n)
	for i := range ms {
		m, err := s.CreateMapping(ws, benchMapping(i))
		if err != nil {
			b.Fatalf("建第 %d 条映射: %v", i, err)
		}
		ms[i] = m
	}
	return s, ws, ms
}

// benchLogLine 是一条有代表性的操作日志。
func benchLogLine(i int) string {
	return "应用规则：启动 3 条，停止 0 条，改指 1 条（第 " + strconv.Itoa(i) + " 次）"
}

// benchConf 使用与建库相同的规则和固定时间，使各版本读写同一份配置。
func benchConf(rules int) string {
	mappings := make([]model.Mapping, rules)
	for i := range mappings {
		mappings[i] = benchMapping(i)
	}
	return nginx.Generate(mappings, nginx.GenOptions{Now: time.Unix(0, 0).UTC()})
}

func benchSeedLogs(b *testing.B, s *Store, n int) {
	for i := 0; i < n; i++ {
		if err := s.AddLog(model.LogInfo, model.SourceApp, benchLogLine(i)); err != nil {
			b.Fatal(err)
		}
	}
}

func benchSeedSnapshots(b *testing.B, s *Store, n, rules int) {
	conf := benchConf(rules)
	for i := 0; i < n; i++ {
		if err := s.AddSnapshot(conf, "apply"); err != nil {
			b.Fatal(err)
		}
	}
}

var (
	benchMappingsSink []model.Mapping
	benchMappingSink  model.Mapping
	benchLogsSink     []model.LogEntry
	benchSnapsSink    []model.Snapshot
)

// ------------------------------------------------------------------- 读 ---

// BenchmarkListMappings：按场景列出全部规则——每次重载、每次应用前都要读。
func BenchmarkListMappings(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, ws, _ := benchSeeded(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				out, err := s.ListMappings(ws)
				if err != nil {
					b.Fatal(err)
				}
				benchMappingsSink = out
			}
		})
	}
}

// BenchmarkGetMapping：按 ID 取一条规则——每改一条规则前后各读一次。
func BenchmarkGetMapping(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, _, ms := benchSeeded(b, n)
			id := ms[n/2].ID
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m, err := s.GetMapping(id)
				if err != nil {
					b.Fatal(err)
				}
				benchMappingSink = m
			}
		})
	}
}

// BenchmarkReloadQueries：App.Reload 一次要问库的六个问题——活动场景、
// 全部规则、最近 500 条日志、最近 50 份快照、白名单、场景列表。每次改库和
// 每轮有结果的健康检查之后都会重载一次。
func BenchmarkReloadQueries(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, ws, _ := benchSeeded(b, n)
			benchSeedLogs(b, s, 500)
			benchSeedSnapshots(b, s, 50, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ws = s.ActiveWorkspace()
				ms, err := s.ListMappings(ws)
				if err != nil {
					b.Fatal(err)
				}
				logs, err := s.ListLogs(500)
				if err != nil {
					b.Fatal(err)
				}
				snaps, err := s.ListSnapshots(50)
				if err != nil {
					b.Fatal(err)
				}
				wl, err := s.ListWhitelist()
				if err != nil {
					b.Fatal(err)
				}
				wss, err := s.ListWorkspaces()
				if err != nil {
					b.Fatal(err)
				}
				benchMappingsSink, benchLogsSink, benchSnapsSink = ms, logs, snaps
				_ = wl
				_ = wss
			}
		})
	}
}

// BenchmarkListLogs：读最近 500 条日志（重载时读的条数），日志表里分别有
// 500 条和 10000 条（应用保留的上限）。
func BenchmarkListLogs(b *testing.B) {
	for _, rows := range []int{500, 10000} {
		b.Run("rows="+strconv.Itoa(rows), func(b *testing.B) {
			s := benchOpen(b)
			benchSeedLogs(b, s, rows)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				out, err := s.ListLogs(500)
				if err != nil {
					b.Fatal(err)
				}
				benchLogsSink = out
			}
		})
	}
}

// ------------------------------------------------------------------- 写 ---

// BenchmarkCreateMapping：新建一条规则。表的大小保持不变：迭代之间把刚建
// 的那条删掉，删的过程不计入时间。
func BenchmarkCreateMapping(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, ws, _ := benchSeeded(b, n)
			next := n
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m, err := s.CreateMapping(ws, benchMapping(next))
				if err != nil {
					b.Fatal(err)
				}
				next++
				b.StopTimer()
				if err := s.DeleteMapping(m.ID); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
		})
	}
}

// BenchmarkUpdateMapping：保存一条改过的规则。
func BenchmarkUpdateMapping(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, _, ms := benchSeeded(b, n)
			m := ms[n/2]
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m.Name = "perf-renamed-" + strconv.Itoa(i%2)
				if err := s.UpdateMapping(m); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkSetMappingEnabled：开关一条规则（单条）。
func BenchmarkSetMappingEnabled(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, _, ms := benchSeeded(b, n)
			id := ms[0].ID
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.SetMappingEnabled(id, i%2 == 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkSetMappingEnabledBulk：一次应用里的「全部启用 / 全部停用」——
// 应用层是循环调 n 次单条开关，这里按原样量，另报每条规则的平均耗时。
func BenchmarkSetMappingEnabledBulk(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, _, ms := benchSeeded(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				on := i%2 == 0
				for _, m := range ms {
					if err := s.SetMappingEnabled(m.ID, on); err != nil {
						b.Fatal(err)
					}
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*n), "ns/rule")
		})
	}
}

// BenchmarkSetMappingHealthBulk：一轮健康检查过后的写回——每条规则一条
// 单行更新，哪怕状态没变。应用每 30 秒来一轮。
func BenchmarkSetMappingHealthBulk(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+strconv.Itoa(n), func(b *testing.B) {
			s, _, ms := benchSeeded(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				status := model.HealthHealthy
				if i%2 == 1 {
					status = model.HealthUnhealthy
				}
				at := time.Now().UnixMilli()
				for _, m := range ms {
					if err := s.SetMappingHealth(m.ID, status, at); err != nil {
						b.Fatal(err)
					}
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*n), "ns/rule")
		})
	}
}

// BenchmarkAddLog：写一条操作日志。每次应用都写。
func BenchmarkAddLog(b *testing.B) {
	s := benchOpen(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.AddLog(model.LogInfo, model.SourceApp, benchLogLine(i)); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkAddSnapshot：存一份配置快照（内容是 n 条规则的配置文本）。
func BenchmarkAddSnapshot(b *testing.B) {
	for _, rules := range []int{100, 500} {
		b.Run("rules="+strconv.Itoa(rules), func(b *testing.B) {
			s := benchOpen(b)
			conf := benchConf(rules)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.AddSnapshot(conf, "apply"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkApplySnapshotPair：应用规则时对快照表做的事——存一份新的，再把
// 超出 50 份的旧快照删掉。
func BenchmarkApplySnapshotPair(b *testing.B) {
	const rules = 500
	s := benchOpen(b)
	benchSeedSnapshots(b, s, 50, rules)
	conf := benchConf(rules)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.AddSnapshot(conf, "apply"); err != nil {
			b.Fatal(err)
		}
		if err := s.TrimSnapshots(50); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkTrimLogs：应用启动时把日志修到 10000 条——表里正好 10000 条，
// 所以量的是「一条都不用删」时的代价。
func BenchmarkTrimLogs(b *testing.B) {
	s := benchOpen(b)
	benchSeedLogs(b, s, 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.TrimLogs(10000); err != nil {
			b.Fatal(err)
		}
	}
}
