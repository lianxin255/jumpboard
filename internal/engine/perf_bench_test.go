package engine

// 本文件只做测量，不改生产代码。基准覆盖引擎真正吃性能的路径：
//
//   - 控制面：Apply / Check / Rules / RuleState 在规则数为 1、10、100、500
//     时的耗时与分配；
//   - 数据面：TCP、UDP 转发的吞吐与每连接延迟，HTTP 反向代理的吞吐与延迟，
//     以及同一负载不经引擎（直连上游）的基线，二者之比就是引擎的开销。
//
// 端口来自基准专用区间 17000–19999：包内测试用 21000–29999，应用测试用固定
// 端口，同机并行跑的测试因此不会和这里的监听撞车。

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/lianxin255/jumpboard/internal/model"
)

// benchSizes 是每个控制面基准都跑的规则数。
var benchSizes = []int{1, 10, 100, 500}

// ---------------------------------------------------------------- 端口池 ---

const (
	benchPortBase = 17000
	benchPortEnd  = 20000
)

var (
	benchPortMu   sync.Mutex
	benchPortNext = benchPortBase
	benchPortFree = map[string][]int{}
	benchPortBad  = map[string]map[int]bool{}
)

// benchListen 探测用：绑定一个地址，返回关闭函数。
func benchListen(network string) func(addr string) (func() error, error) {
	return func(addr string) (func() error, error) {
		if network == "udp" || network == "udp4" {
			c, err := net.ListenPacket(network, addr)
			if err != nil {
				return nil, err
			}
			return c.Close, nil
		}
		l, err := net.Listen(network, addr)
		if err != nil {
			return nil, err
		}
		return l.Close, nil
	}
}

// benchPortsTake 从基准专用区间取 n 个空闲端口。用过的端口由
// benchPortsRelease 归还，下一次取用直接复用，所以区间不会被耗尽。
func benchPortsTake(b *testing.B, n int, family string) []int {
	benchPortMu.Lock()
	defer benchPortMu.Unlock()
	if benchPortBad[family] == nil {
		benchPortBad[family] = map[int]bool{}
	}
	out := make([]int, 0, n)
	free := benchPortFree[family]
	for len(out) < n && len(free) > 0 {
		out = append(out, free[len(free)-1])
		free = free[:len(free)-1]
	}
	benchPortFree[family] = free
	dual, single := benchListen(family), benchListen(family+"4")
	for len(out) < n && benchPortNext < benchPortEnd {
		port := benchPortNext
		benchPortNext++
		if benchPortBad[family][port] {
			continue
		}
		ok, _ := bindsFree(port, dual, single)
		if !ok {
			benchPortBad[family][port] = true
			continue
		}
		out = append(out, port)
	}
	if len(out) < n {
		b.Fatalf("基准端口池（%d–%d）不够用：要 %d 个 %s 端口，只拿到 %d 个",
			benchPortBase, benchPortEnd-1, n, family, len(out))
	}
	return out
}

func benchPortsRelease(family string, ports []int) {
	benchPortMu.Lock()
	benchPortFree[family] = append(benchPortFree[family], ports...)
	benchPortMu.Unlock()
}

// ------------------------------------------------------------ 控制面夹具 ---

func benchFamily(proto model.Protocol) string {
	if proto == model.UDP {
		return "udp"
	}
	return "tcp"
}

// benchMappings 造 n 条规则：每条一个监听端口，上游是 127.0.0.1 上的不同
// 端口（控制面基准不往上游发数据，所以那里不需要真的有监听）。
func benchMappings(n int, proto model.Protocol, ports []int, cert, key string) []model.Mapping {
	ms := make([]model.Mapping, n)
	for i := range ms {
		ms[i] = model.Mapping{
			ID:           "bench-" + itoa(i),
			Name:         "bench" + itoa(i),
			Enabled:      true,
			Protocol:     proto,
			ListenPort:   ports[i],
			UpstreamHost: "127.0.0.1",
			UpstreamPort: 40000 + i,
		}
		if proto == model.HTTP || proto == model.HTTPS {
			ms[i].ServerNames = "r" + itoa(i) + ".example.test"
		}
		if proto == model.HTTPS {
			ms[i].TLSCertPath, ms[i].TLSKeyPath = cert, key
		}
	}
	return ms
}

func benchCert(b *testing.B) (cert, key string) {
	dir := b.TempDir()
	cert, key = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := writeTestCert(cert, key); err != nil {
		b.Fatal(err)
	}
	return cert, key
}

// startBenchEngine 起一台已经应用了 n 条规则的引擎。规则返回后引擎停掉、
// 端口归还。
func startBenchEngine(b *testing.B, n int, proto model.Protocol) (*Local, Spec) {
	family := benchFamily(proto)
	ports := benchPortsTake(b, n, family)
	var cert, key string
	if proto == model.HTTPS {
		cert, key = benchCert(b)
	}
	return applyBenchMappings(b, benchMappings(n, proto, ports, cert, key), family, ports)
}

// 多条 HTTP 路由共用一个监听端口；清理时只归还实际借用的端口。
func startBenchHTTPRoutes(b *testing.B, n int) (*Local, Spec) {
	ports := benchPortsTake(b, 1, "tcp")
	return applyBenchMappings(b, benchMappings(n, model.HTTP, repeatPort(ports[0], n), "", ""), "tcp", ports)
}

func applyBenchMappings(b *testing.B, mappings []model.Mapping, family string, ports []int) (*Local, Spec) {
	b.Helper()
	spec := Spec{Mappings: mappings}
	e := NewLocal()
	b.Cleanup(func() {
		_ = e.Stop()
		benchPortsRelease(family, ports)
	})
	applyOrFail(b, e, spec)
	return e, spec
}

func applyOrFail(b *testing.B, e *Local, spec Spec) {
	if _, err := e.Apply(spec); err != nil {
		b.Fatal(err)
	}
}

// benchSink 接住结果，免得调用被优化掉。
var benchSink []RuleStatus

// ------------------------------------------------------------------ Apply ---

// BenchmarkApplyTCPKeep：规则原样再应用一次——用户改了别的东西再点「应用」
// 时，每条 TCP 规则走的就是这条「原样保留」路径。
func BenchmarkApplyTCPKeep(b *testing.B) {
	benchApplyKeep(b, model.TCP)
}

func benchApplyKeep(b *testing.B, proto model.Protocol) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, proto)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				applyOrFail(b, e, spec)
			}
		})
	}
}

// BenchmarkApplyTCPFresh：从停止状态应用——每次迭代开关全部 n 个监听。
func BenchmarkApplyTCPFresh(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, model.TCP)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := e.Stop(); err != nil {
					b.Fatal(err)
				}
				applyOrFail(b, e, spec)
			}
		})
	}
}

// BenchmarkApplyTCPRetargetOne：每次迭代只改一条规则的上游端口——用户编辑
// 一条规则时走的那条路径（一条规则换上游，其余原样保留）。
func BenchmarkApplyTCPRetargetOne(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, model.TCP)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ms := make([]model.Mapping, n)
				copy(ms, spec.Mappings)
				ms[0].UpstreamPort += 1 + i%2
				applyOrFail(b, e, Spec{Mappings: ms})
			}
		})
	}
}

// BenchmarkApplyTCPRetargetAll：每次迭代改全部 n 条规则的上游端口。每条规则
// 的键都对不上，于是每条都要在运行表里线性找自己的监听——这是 Apply 里
// 唯一的 O(规则数 × 运行中的转发器数) 路径，按最坏情况量它。
func BenchmarkApplyTCPRetargetAll(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, model.TCP)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ms := make([]model.Mapping, n)
				copy(ms, spec.Mappings)
				for j := range ms {
					ms[j].UpstreamPort += 1 + i%2
				}
				applyOrFail(b, e, Spec{Mappings: ms})
			}
		})
	}
}

// BenchmarkApplyHTTPKeep：n 条 HTTP 规则、各占一个端口，原样再应用。每次
// Apply 都为每条规则重建反向代理（哪怕端口的服务器随后被保留），并且每
// 个端口都要在运行表里找一次自己的服务器。
func BenchmarkApplyHTTPKeep(b *testing.B) {
	benchApplyKeep(b, model.HTTP)
}

// BenchmarkApplyHTTPRoutesKeep：n 条 HTTP 路由共用一个端口，原样再应用。
func BenchmarkApplyHTTPRoutesKeep(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchHTTPRoutes(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				applyOrFail(b, e, spec)
			}
		})
	}
}

// BenchmarkApplyHTTPSKeep：同 BenchmarkApplyHTTPKeep，但走 TLS——每次 Apply
// 都要为每个端口读一次证书。
func BenchmarkApplyHTTPSKeep(b *testing.B) {
	benchApplyKeep(b, model.HTTPS)
}

func repeatPort(port, n int) []int {
	ports := make([]int, n)
	for i := range ports {
		ports[i] = port
	}
	return ports
}

// ------------------------------------------------------------------ Check ---

// BenchmarkCheckIdle：引擎没在跑时的预检——每条 TCP 规则都要真的绑三次端口
// 再放开（通配双栈、单栈通配、单栈回环）。
func BenchmarkCheckIdle(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			ports := benchPortsTake(b, n, "tcp")
			b.Cleanup(func() { benchPortsRelease("tcp", ports) })
			spec := Spec{Mappings: benchMappings(n, model.TCP, ports, "", "")}
			e := NewLocal()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := e.Check(spec); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCheckRunning：规则都在跑时的预检——引擎自己占着端口，所以不绑
// 端口，但每条规则都要在运行表里线性找自己的监听。
func BenchmarkCheckRunning(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, model.TCP)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := e.Check(spec); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCheckHostname：上游写的是主机名（这里是本机 hosts 文件里的
// localhost）——每条规则一次解析，串行、不去重。真实的内网域名多一次
// DNS 往返，比这里的下界慢得多。
func BenchmarkCheckHostname(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, model.TCP)
			for i := range spec.Mappings {
				spec.Mappings[i].UpstreamHost = "localhost"
			}
			if _, err := e.Apply(spec); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := e.Check(spec); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// benchBlackholeDNS 把默认解析器指到一个只收不应答的地址上，结束时还原。
// 查询发出去石沉大海，LookupHost 只能等到调用方给的超时——这是「上游域名
// 暂时解析不出来」的最坏情况，又不依赖本机的搜索域和 DNS 劫持（本机就
// 把 bench.invalid 解析出来了）。
func benchBlackholeDNS(b *testing.B) {
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	// TCP 查询的连接收下但不回，客户端同样只能等超时。
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	old := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			var d net.Dialer
			target := udp.LocalAddr().String()
			if strings.HasPrefix(network, "tcp") {
				target, network = tcp.Addr().String(), "tcp"
			} else {
				network = "udp"
			}
			return d.DialContext(ctx, network, target)
		},
	}
	b.Cleanup(func() {
		net.DefaultResolver = old
		_ = udp.Close()
		_ = tcp.Close()
		mu.Lock()
		for _, c := range held {
			_ = c.Close()
		}
		mu.Unlock()
	})
}

// BenchmarkCheckUnresolvable：上游是解析不出来的名字。Check 遇到第一个就
// 返回，所以只量一条规则；每次迭代就是等满 3 秒超时，请用
// -benchtime=1x 跑。
func BenchmarkCheckUnresolvable(b *testing.B) {
	b.Run("N=1", func(b *testing.B) {
		benchBlackholeDNS(b)
		// Check 遇到解析不出就返回，轮不到绑端口；端口只是为了不写死一个数字。
		port := benchPortsTake(b, 1, "tcp")[0]
		b.Cleanup(func() { benchPortsRelease("tcp", []int{port}) })
		spec := Spec{Mappings: []model.Mapping{{
			ID: "bench-dns", Name: "bench-dns", Enabled: true, Protocol: model.TCP,
			ListenPort: port, UpstreamHost: "bench.invalid", UpstreamPort: 80,
		}}}
		e := NewLocal()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := e.Check(spec); err == nil {
				b.Fatal("上游居然解析出来了，这个基准的前提不成立")
			}
		}
	})
}

// ------------------------------------------------------- Rules / RuleState ---

// BenchmarkRules：读规则状态表。UI 的规则监视器每秒读一次，引擎每次有连接
// 进出也读一次。
func BenchmarkRules(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, _ := startBenchEngine(b, n, model.TCP)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchSink = e.Rules()
			}
		})
	}
}

// BenchmarkRulesHTTPRoutes：n 条 HTTP 路由共用一个端口时的读表。计时包含所有规则的流量统计。
func BenchmarkRulesHTTPRoutes(b *testing.B) {
	for _, n := range []int{1, 10, 100, 500, 5000} {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, _ := startBenchHTTPRoutes(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchSink = e.Rules()
			}
		})
	}
}

// BenchmarkRuleState：问最后一条规则的状态——按规则 ID 线性查，取表尾的
// 最坏情况。表格每个可见行每帧问一次。
func BenchmarkRuleState(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			e, spec := startBenchEngine(b, n, model.TCP)
			last := spec.Mappings[n-1].ID
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, problem := e.RuleState(last); problem != "" {
					b.Fatal(problem)
				}
			}
		})
	}
}

// BenchmarkStructSize 把两个关键结构体的大小报出来，供算拷贝成本用。
func BenchmarkStructSize(b *testing.B) {
	b.ReportMetric(float64(unsafe.Sizeof(model.Mapping{})), "B/mapping")
	b.ReportMetric(float64(unsafe.Sizeof(RuleStatus{})), "B/rule-status")
	for i := 0; i < b.N; i++ {
	}
}

// ------------------------------------------------------------- 数据面夹具 ---

// benchDiscardUpstream 起一个只收不回的 TCP 上游，记下它收到的字节数——
// 吞吐基准等这个数凑齐才结束一次迭代，量的才是走完全程的时间。
func benchDiscardUpstream(b *testing.B) (int, *atomic.Int64) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	var got atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 64<<10)
				for {
					n, err := c.Read(buf)
					got.Add(int64(n))
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	b.Cleanup(func() { _ = ln.Close() })
	return benchPortOf(ln.Addr()), &got
}

// benchEchoUpstream 起一个回显一次就关连接的 TCP 上游。由上游先关，客户端
// 就是被动关闭的一方，不进 TIME_WAIT，连接延迟基准才不会被临时端口耗尽
// 打断。
func benchEchoUpstream(b *testing.B) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 4096)
				n, err := c.Read(buf)
				if err == nil && n > 0 {
					_, _ = c.Write(buf[:n])
				}
			}()
		}
	}()
	b.Cleanup(func() { _ = ln.Close() })
	return benchPortOf(ln.Addr())
}

// benchUDPEchoUpstream 起一个回显的 UDP 上游。
func benchUDPEchoUpstream(b *testing.B) int {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	go func() {
		buf := make([]byte, 65536)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if _, err := pc.WriteTo(buf[:n], addr); err != nil {
				return
			}
		}
	}()
	b.Cleanup(func() { _ = pc.Close() })
	return benchPortOf(pc.LocalAddr())
}

func benchPortOf(addr net.Addr) int {
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(port)
	return n
}

// startBenchPipe 起一台只带一条转发规则的引擎，返回它的监听端口。
func startBenchPipe(b *testing.B, proto model.Protocol, upstreamPort int, logDir string) int {
	family := benchFamily(proto)
	ports := benchPortsTake(b, 1, family)
	m := model.Mapping{
		ID: "bench", Name: "bench", Enabled: true, Protocol: proto,
		ListenPort: ports[0], UpstreamHost: "127.0.0.1", UpstreamPort: upstreamPort,
	}
	if proto == model.HTTP || proto == model.HTTPS {
		m.ServerNames = "r0.example.test"
	}
	e := NewLocal()
	b.Cleanup(func() {
		_ = e.Stop()
		benchPortsRelease(family, ports)
	})
	if _, err := e.Apply(Spec{Mappings: []model.Mapping{m}, LogDir: logDir}); err != nil {
		b.Fatal(err)
	}
	return ports[0]
}

// benchOneRound 连一次、写一个字节、读到连接被对端关掉为止。
func benchOneRound(b *testing.B, addr string) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := c.Write([]byte{'x'}); err != nil {
		b.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, c); err != nil {
		b.Fatal(err)
	}
	if err := c.Close(); err != nil {
		b.Fatal(err)
	}
}

func benchWaitFor(got *atomic.Int64, before, want int64) {
	for got.Load()-before < want {
		time.Sleep(20 * time.Microsecond)
	}
}

// ------------------------------------------------------------- TCP 数据面 ---

// BenchmarkTCPThroughput：一条连接推 8 MiB 经过引擎到只收不回的上游；
// direct 是同一负载不经引擎直连上游。
func BenchmarkTCPThroughput(b *testing.B) {
	const total = 8 << 20
	for _, mode := range []string{"direct", "forwarded"} {
		b.Run(mode, func(b *testing.B) {
			up, got := benchDiscardUpstream(b)
			addr := "127.0.0.1:" + itoa(up)
			if mode == "forwarded" {
				addr = "127.0.0.1:" + itoa(startBenchPipe(b, model.TCP, up, ""))
			}
			chunk := make([]byte, 64<<10)
			b.ReportAllocs()
			b.SetBytes(total)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				before := got.Load()
				c, err := net.Dial("tcp", addr)
				if err != nil {
					b.Fatal(err)
				}
				for sent := 0; sent < total; sent += len(chunk) {
					if _, err := c.Write(chunk); err != nil {
						b.Fatal(err)
					}
				}
				benchWaitFor(got, before, total)
				if err := c.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkTCPConnect：每次迭代建一条连接、一个字节的往返、关连接。
// 建议用 -benchtime=20000x 跑，免得堆积过多连接。
func BenchmarkTCPConnect(b *testing.B) {
	for _, mode := range []string{"direct", "forwarded"} {
		b.Run(mode, func(b *testing.B) {
			up := benchEchoUpstream(b)
			addr := "127.0.0.1:" + itoa(up)
			if mode == "forwarded" {
				addr = "127.0.0.1:" + itoa(startBenchPipe(b, model.TCP, up, ""))
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchOneRound(b, addr)
			}
		})
	}
}

// BenchmarkTCPConnectAccessLog：同 forwarded，但开着访问日志——应用里
// LogDir 总是有值的，每条连接结束时写一行。
func BenchmarkTCPConnectAccessLog(b *testing.B) {
	up := benchEchoUpstream(b)
	addr := "127.0.0.1:" + itoa(startBenchPipe(b, model.TCP, up, b.TempDir()))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchOneRound(b, addr)
	}
}

// BenchmarkLoopbackRead：转发管道每读一次之前都会设一次读超时。这里在
// 一对回环连接上按 1 字节一读量「设超时再读」和「直接读」的差别。
func BenchmarkLoopbackRead(b *testing.B) {
	for _, withDeadline := range []bool{false, true} {
		name := "deadline=off"
		if withDeadline {
			name = "deadline=per-read"
		}
		b.Run(name, func(b *testing.B) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				b.Fatal(err)
			}
			defer ln.Close()
			stop := make(chan struct{})
			go func() {
				c, err := net.Dial("tcp", ln.Addr().String())
				if err != nil {
					return
				}
				defer c.Close()
				buf := make([]byte, 32<<10)
				for {
					select {
					case <-stop:
						return
					default:
					}
					if _, err := c.Write(buf); err != nil {
						return
					}
				}
			}()
			srv, err := ln.Accept()
			if err != nil {
				b.Fatal(err)
			}
			defer srv.Close()
			b.ReportAllocs()
			b.ResetTimer()
			one := make([]byte, 1)
			for i := 0; i < b.N; i++ {
				if withDeadline {
					if err := srv.SetReadDeadline(time.Now().Add(5 * time.Minute)); err != nil {
						b.Fatal(err)
					}
				}
				if _, err := srv.Read(one); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			close(stop)
		})
	}
}

// ------------------------------------------------------------- UDP 数据面 ---

// BenchmarkUDPThroughput：1200 字节的数据报一来一回（行话叫 ping-pong），
// 每次迭代算两个数据报的字节。direct 是直连上游。
func BenchmarkUDPThroughput(b *testing.B) {
	for _, size := range []int{64, 1200} {
		for _, mode := range []string{"direct", "forwarded"} {
			b.Run("size="+itoa(size)+"/"+mode, func(b *testing.B) {
				up := benchUDPEchoUpstream(b)
				addr := "127.0.0.1:" + itoa(up)
				if mode == "forwarded" {
					addr = "127.0.0.1:" + itoa(startBenchPipe(b, model.UDP, up, ""))
				}
				pc, err := net.Dial("udp", addr)
				if err != nil {
					b.Fatal(err)
				}
				defer pc.Close()
				payload := make([]byte, size)
				buf := make([]byte, 65536)
				b.ReportAllocs()
				b.SetBytes(int64(2 * size))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, err := pc.Write(payload); err != nil {
						b.Fatal(err)
					}
					_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
					n, err := pc.Read(buf)
					if err != nil {
						b.Fatal(err)
					}
					if n != size {
						b.Fatalf("收到 %d 字节，想要 %d", n, size)
					}
				}
			})
		}
	}
}

// ------------------------------------------------------------ HTTP 数据面 ---

func benchHTTPUpstream(b *testing.B, size int) *httptest.Server {
	body := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	b.Cleanup(s.Close)
	return s
}

func benchHTTPClient(b *testing.B) *http.Client {
	tr := &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 128}
	b.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

// benchGet 发一次请求并读完响应体。
func benchGet(b *testing.B, client *http.Client, url, host string) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		b.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := client.Do(req)
	if err != nil {
		b.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b.Fatalf("状态码 %d", resp.StatusCode)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		b.Fatal(err)
	}
	_ = resp.Body.Close()
}

// BenchmarkHTTPProxyThroughput：不同大小的响应体经引擎反向代理的吞吐，
// direct 是同一个上游不经引擎。
func BenchmarkHTTPProxyThroughput(b *testing.B) {
	for _, size := range []int{4 << 10, 64 << 10, 1 << 20} {
		for _, mode := range []string{"direct", "forwarded"} {
			b.Run("body="+benchSizeLabel(size)+"/"+mode, func(b *testing.B) {
				up := benchHTTPUpstream(b, size)
				url, host := up.URL, ""
				if mode == "forwarded" {
					url = "http://127.0.0.1:" + itoa(startBenchPipe(b, model.HTTP, benchPortOf(up.Listener.Addr()), ""))
					host = "r0.example.test"
				}
				client := benchHTTPClient(b)
				benchGet(b, client, url, host) // 预热连接
				b.ReportAllocs()
				b.SetBytes(int64(size))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					benchGet(b, client, url, host)
				}
			})
		}
	}
}

// BenchmarkHTTPProxyAccessLog：同 forwarded（64 KiB 响应体），但开着访问
// 日志——应用里 LogDir 总是有值的，每个请求写一行。
func BenchmarkHTTPProxyAccessLog(b *testing.B) {
	const size = 64 << 10
	up := benchHTTPUpstream(b, size)
	url := "http://127.0.0.1:" + itoa(startBenchPipe(b, model.HTTP, benchPortOf(up.Listener.Addr()), b.TempDir()))
	client := benchHTTPClient(b)
	benchGet(b, client, url, "r0.example.test")
	b.ReportAllocs()
	b.SetBytes(size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchGet(b, client, url, "r0.example.test")
	}
}

// BenchmarkHTTPProxySmallRequest：4 KiB 响应体，多个连接并发，量的是并发
// 下每个请求的延迟和每秒请求数。
func BenchmarkHTTPProxySmallRequest(b *testing.B) {
	const size = 4 << 10
	for _, mode := range []string{"direct", "forwarded"} {
		b.Run(mode, func(b *testing.B) {
			up := benchHTTPUpstream(b, size)
			url, host := up.URL, ""
			if mode == "forwarded" {
				url = "http://127.0.0.1:" + itoa(startBenchPipe(b, model.HTTP, benchPortOf(up.Listener.Addr()), ""))
				host = "r0.example.test"
			}
			client := benchHTTPClient(b)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					benchGet(b, client, url, host)
				}
			})
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
		})
	}
}

// BenchmarkHTTPProxyRoutes：n 条路由共用一个端口时的一次小请求。请求的
// Host 命中最后一条路由，于是每个请求都要把路由表扫到底。
func BenchmarkHTTPProxyRoutes(b *testing.B) {
	for _, n := range benchSizes {
		b.Run("N="+itoa(n), func(b *testing.B) {
			up := benchHTTPUpstream(b, 4<<10)
			upPort := benchPortOf(up.Listener.Addr())
			ports := benchPortsTake(b, 1, "tcp")
			ms := benchMappings(n, model.HTTP, repeatPort(ports[0], n), "", "")
			for i := range ms {
				ms[i].UpstreamPort = upPort
			}
			e := NewLocal()
			b.Cleanup(func() {
				_ = e.Stop()
				benchPortsRelease("tcp", ports)
			})
			if _, err := e.Apply(Spec{Mappings: ms}); err != nil {
				b.Fatal(err)
			}
			url := "http://127.0.0.1:" + itoa(ports[0]) + "/"
			client := benchHTTPClient(b)
			benchGet(b, client, url, ms[n-1].ServerNames)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchGet(b, client, url, ms[n-1].ServerNames)
			}
		})
	}
}

func benchSizeLabel(size int) string {
	switch {
	case size >= 1<<20:
		return itoa(size>>20) + "M"
	case size >= 1<<10:
		return itoa(size>>10) + "K"
	}
	return itoa(size)
}
