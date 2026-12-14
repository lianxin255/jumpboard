package engine

import (
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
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
	cert, key := testCert(t)
	rapid.Check(t, func(t *rapid.T) {
		up := propHTTPUpstream(t, "A")
		// A port can serve several web rules, told apart by server_name.
		n := rapid.IntRange(1, 2).Draw(t, "routes")
		names := []string{"a.example.com", "b.example.com"}[:n]

		proto := rapid.SampledFrom([]model.Protocol{model.HTTP, model.HTTPS}).Draw(t, "protocol")
		auditRun(t, 2, func(e *Local, ports []int) error {
			listen := ports[0]
			first := make([]model.Mapping, 0, n)
			for i, name := range names {
				m := propWebRule(itoa(i), listen, up, name)
				m.Protocol = proto
				if proto == model.HTTPS {
					m.TLSCertPath, m.TLSKeyPath = cert, key
				}
				first = append(first, m)
			}

			if _, err := e.Apply(Spec{Mappings: first}); err != nil {
				return err
			}

			transport := &http.Transport{TLSClientConfig: insecureTLS()}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport}
			url := string(proto) + "://127.0.0.1:" + itoa(listen) + "/"

			// One request leaves a connection idle in the pool.
			if body, _ := propWebGet(t, client, url, names[0]); body != "A" {
				t.Fatalf("setup: the port answered %q, want A", body)
			}

			// The edit is somewhere else in the table: a new TCP rule, another
			// port. The web port's own configuration is untouched.
			second := append(append([]model.Mapping{}, first...),
				propRule("tcp", ports[1], propMarker(t, "T")))
			res, err := e.Apply(Spec{Mappings: second})
			if err != nil {
				return err
			}

			addr := listenAddr(listen)
			if slices.Contains(res.Started, addr) || slices.Contains(res.Stopped, addr) {
				t.Fatalf("unchanged web port %s restarted: %+v", addr, res)
			}

			body, reused := propWebGet(t, client, url, names[0])
			if body != "A" {
				t.Fatalf("after the apply the port answered %q, want A", body)
			}
			if !reused {
				t.Fatalf("the web port %s closed the connection that was already open: the client had to dial again", addr)
			}
			return nil
		})
	})
}

// A certificate rotation at the same path must replace the listener.
func TestPropRotatedCertificateRebuildsThePort(t *testing.T) {
	cert, key := testCert(t)
	rapid.Check(t, func(t *rapid.T) {
		rotate := rapid.Bool().Draw(t, "rotate")
		auditRun(t, 1, func(e *Local, ports []int) error {
			m := propWebRule("1", ports[0], 1, "secure.example.com")
			m.Protocol, m.TLSCertPath, m.TLSKeyPath = model.HTTPS, cert, key
			spec := Spec{Mappings: []model.Mapping{m}}
			if _, err := e.Apply(spec); err != nil {
				return err
			}
			if rotate {
				if err := writeTestCert(cert, key); err != nil {
					t.Fatal(err)
				}
			}
			res, err := e.Apply(spec)
			if err != nil {
				return err
			}
			if restarted := slices.Contains(res.Started, listenAddr(ports[0])); restarted != rotate {
				t.Fatalf("rotate=%v restarted=%v", rotate, restarted)
			}
			want, err := tls.LoadX509KeyPair(cert, key)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := tls.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(ports[0])), insecureTLS())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if !bytes.Equal(conn.ConnectionState().PeerCertificates[0].Raw, want.Certificate[0]) {
				t.Fatal("the listener served a different certificate from the one on disk")
			}
			return nil
		})
	})
}
