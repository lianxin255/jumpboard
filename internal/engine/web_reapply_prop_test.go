package engine

import (
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// 改一条规则不该惊动别的端口。修前阶段二对每个已在服务的 web 端口一律
// Close 再重建，于是改一条毫不相干的 TCP 规则，也会把别的端口上正在传输
// 的 HTTP 连接全部掐断：窗口里每敲一次「应用」都在断线。
//
// 这里钉住两句话：配置没变的 web 端口不出现在 Started/Stopped 里，且它
// 已经建立的连接仍然可用——复用同一条 TCP 连接而不是重新握手。

// propHTTPUpstream starts a server answering name on every path and returns
// its port.
func propHTTPUpstream(t *rapid.T, name string) int {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, name)
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("upstream: %v", err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

// propWebRule is one HTTP rule of a port that serves several of them.
func propWebRule(id string, listen, up int, serverName string) model.Mapping {
	return model.Mapping{
		ID: id, Name: "web" + id, Protocol: model.HTTP, Enabled: true,
		ListenPort: listen, ServerNames: serverName,
		UpstreamHost: "127.0.0.1", UpstreamPort: up,
	}
}

// propWebGet fetches url through a client that keeps connections alive, and
// reports whether the request rode an existing connection.
func propWebGet(t *rapid.T, client *http.Client, url, host string) (body string, reused bool) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Host = host
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused },
	}))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b), reused
}

// TestPropUnchangedWebPortKeepsServing: 表里别处改动时，配置没变的 web
// 端口既不重启，也不丢已经建立的连接。
func TestPropUnchangedWebPortKeepsServing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		up := propHTTPUpstream(t, "A")
		// A port can serve several web rules, told apart by server_name.
		n := rapid.IntRange(1, 2).Draw(t, "routes")
		names := []string{"a.example.com", "b.example.com"}[:n]

		listen := propFreeTCPPort(t)
		first := make([]model.Mapping, 0, n)
		for i, name := range names {
			first = append(first, propWebRule(itoa(i), listen, up, name))
		}

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })
		if _, err := e.Apply(Spec{Mappings: first}); err != nil {
			return // the port slipped away between the probe and the bind
		}

		transport := &http.Transport{Proxy: nil}
		t.Cleanup(transport.CloseIdleConnections)
		client := &http.Client{Transport: transport}
		url := "http://127.0.0.1:" + itoa(listen) + "/"

		// One request leaves a connection idle in the pool.
		if body, _ := propWebGet(t, client, url, names[0]); body != "A" {
			t.Fatalf("setup: the port answered %q, want A", body)
		}

		// The edit is somewhere else in the table: a new TCP rule, another
		// port. The web port's own configuration is untouched.
		second := append(append([]model.Mapping{}, first...),
			propRule("tcp", propFreeTCPPort(t), propMarker(t, "T")))
		res, err := e.Apply(Spec{Mappings: second})
		if err != nil {
			return // the new port slipped away; not this property's failure
		}

		addr := listenAddr(listen)
		for _, started := range res.Started {
			if started == addr {
				t.Fatalf("the web port %s was restarted by an edit that did not touch it: %+v", addr, res)
			}
		}
		for _, stopped := range res.Stopped {
			if stopped == addr {
				t.Fatalf("the web port %s was stopped by an edit that did not touch it: %+v", addr, res)
			}
		}

		body, reused := propWebGet(t, client, url, names[0])
		if body != "A" {
			t.Fatalf("after the apply the port answered %q, want A", body)
		}
		if !reused {
			t.Fatalf("the web port %s closed the connection that was already open: the client had to dial again", addr)
		}
	})
}

// TestPropRotatedCertificateRebuildsThePort: 换掉证书文件本身（规则字段
// 一字未改）必须让端口重建，否则新的证书永远不会被用上。指纹看文件，
// 不看路径。
func TestPropRotatedCertificateRebuildsThePort(t *testing.T) {
	certPath, keyPath := testCert(t)
	rapid.Check(t, func(t *rapid.T) {
		listen := propFreeTCPPort(t)
		rule := model.Mapping{
			ID: "1", Name: "https", Protocol: model.HTTPS, Enabled: true,
			ListenPort: listen, ServerNames: "secure.example.com",
			UpstreamHost: "127.0.0.1", UpstreamPort: 1,
			TLSCertPath: certPath, TLSKeyPath: keyPath,
		}

		e := NewLocal()
		t.Cleanup(func() { _ = e.Stop() })
		if _, err := e.Apply(Spec{Mappings: []model.Mapping{rule}}); err != nil {
			return
		}

		// Same rule, different certificate on disk.
		if err := writeTestCert(certPath, keyPath); err != nil {
			t.Fatalf("rewrite certificate: %v", err)
		}
		res, err := e.Apply(Spec{Mappings: []model.Mapping{rule}})
		if err != nil {
			t.Fatalf("reapplying with a rotated certificate: %v", err)
		}
		addr := listenAddr(listen)
		found := false
		for _, started := range res.Started {
			if started == addr {
				found = true
			}
		}
		if !found {
			t.Fatalf("the port %s kept serving after its certificate file was replaced: the old certificate would stay in use", addr)
		}
	})
}
