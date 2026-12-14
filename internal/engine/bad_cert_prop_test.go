package engine

import (
	"bytes"
	"crypto/tls"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// Apply 是事务性的：证书读不到的那条规则不能把正在服务的站点带走。修前
// 阶段二先关旧 listener 再加载证书，证书一失败端口就空了；修复把
// prepareTLS 提到阶段一，证书先加载，失败时任何运行中的规则都不碰。
//
// 这里先用一张能用的证书把站点跑起来，再随机选一种坏法重新 Apply：
// Apply 必须失败，端口仍在服务，握手拿到的仍是原来那张证书，请求仍到
// 原来的上游，同一批里的 HTTP 和 TCP 规则也没变。

// propTLSRule is one HTTPS rule on listen forwarding to up.
func propTLSRule(listen, up int, certPath, keyPath string) model.Mapping {
	return model.Mapping{
		ID: "tls", Name: "tls", Protocol: model.HTTPS, Enabled: true,
		ListenPort: listen, UpstreamHost: "127.0.0.1", UpstreamPort: up,
		ServerNames: "secure.example.com", TLSCertPath: certPath, TLSKeyPath: keyPath,
	}
}

// propHTTPRule is one HTTP rule on listen forwarding to up.
func propHTTPRule(listen, up int) model.Mapping {
	return model.Mapping{
		ID: "http", Name: "http", Protocol: model.HTTP, Enabled: true,
		ListenPort: listen, UpstreamHost: "127.0.0.1", UpstreamPort: up,
	}
}

// propStartSite starts an HTTPS, an HTTP and a TCP rule on three free ports
// and returns the engine and the ports it settled on. A port can be taken
// between its probe and Apply's bind — this machine runs several suites at
// once — so a failed attempt draws fresh ports instead of failing the
// property for a reason that has nothing to do with Apply.
func propStartSite(t *rapid.T, certPath, keyPath string, upTLS, upHTTP, upTCP int) (*Local, int, int, int) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		ports := propDistinctPorts(t, 3)
		e := NewLocal()
		_, err := e.Apply(Spec{Mappings: []model.Mapping{
			propTLSRule(ports[0], upTLS, certPath, keyPath),
			propHTTPRule(ports[1], upHTTP),
			propRule("tcp", ports[2], upTCP),
		}})
		if err == nil {
			t.Cleanup(func() { _ = e.Stop() })
			return e, ports[0], ports[1], ports[2]
		}
		_ = e.Stop()
		lastErr = err
	}
	t.Fatalf("could not start the site in 5 tries: %v", lastErr)
	return nil, 0, 0, 0
}

// propTLSCert performs one handshake and returns the certificate the port
// served, so a caller can compare it with the certificate on disk.
func propTLSCert(t *rapid.T, port int) []byte {
	t.Helper()
	conn, err := tls.Dial("tcp", "127.0.0.1:"+itoa(port),
		&tls.Config{InsecureSkipVerify: true, ServerName: "secure.example.com"})
	if err != nil {
		t.Fatalf("TLS handshake on port %d: %v", port, err)
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		t.Fatalf("the TLS handshake on port %d returned no certificate", port)
	}
	return certs[0].Raw
}

// propHTTPSGet fetches / through the TLS port and returns the body.
func propHTTPSGet(t *rapid.T, port int) string {
	t.Helper()
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "secure.example.com"},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodGet, "https://127.0.0.1:"+itoa(port)+"/", nil)
	if err != nil {
		t.Fatalf("build the HTTPS request: %v", err)
	}
	req.Host = "secure.example.com"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET https://127.0.0.1:%d/: %v", port, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the HTTPS response: %v", err)
	}
	return string(body)
}

// propHTTPGet fetches / through a plain HTTP port and returns the body.
func propHTTPGet(t *rapid.T, port int) string {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Get("http://127.0.0.1:" + itoa(port) + "/")
	if err != nil {
		t.Fatalf("GET http://127.0.0.1:%d/: %v", port, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the HTTP response: %v", err)
	}
	return string(body)
}

// propBadCert writes one broken certificate setup into dir and returns the
// paths the rule should point at. Every kind fails inside
// tls.LoadX509KeyPair, which is the call prepareTLS makes before any
// listener is touched.
func propBadCert(t *rapid.T, dir, goodCert, goodKey, kind string) (string, string) {
	t.Helper()
	switch kind {
	case "missing path":
		return filepath.Join(dir, "missing.pem"), goodKey
	case "directory":
		return dir, goodKey
	case "garbage bytes":
		path := filepath.Join(dir, "cert.pem")
		if err := os.WriteFile(path, []byte("this is not a certificate"), 0o644); err != nil {
			t.Fatalf("write the garbage certificate: %v", err)
		}
		return path, goodKey
	case "mismatched pair":
		otherCert := filepath.Join(dir, "other-cert.pem")
		otherKey := filepath.Join(dir, "other-key.pem")
		if err := writeTestCert(otherCert, otherKey); err != nil {
			t.Fatalf("write the second certificate: %v", err)
		}
		return goodCert, otherKey
	case "unreadable key":
		path := filepath.Join(dir, "key.pem")
		data, err := os.ReadFile(goodKey)
		if err != nil {
			t.Fatalf("read the good key: %v", err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write the unreadable key: %v", err)
		}
		if err := os.Chmod(path, 0); err != nil {
			t.Fatalf("chmod the unreadable key: %v", err)
		}
		return goodCert, path
	}
	t.Fatalf("unknown broken-certificate kind %q", kind)
	return "", ""
}

// TestPropAnUnreadableCertificateKeepsTheSiteServing: 证书读不到时，
// Apply 失败，运行中的 HTTPS 站点、它的证书、它的上游，以及同一批里的
// 其他规则都保持不变。
//
// 会让这个测试失败的生产代码改动：去掉「证书先加载」的顺序保证，让
// 旧 listener 先关（例如 prepareTLS 直接返回 nil，由 startHTTPForwarder
// 在绑定并关掉旧 listener 之后再加载证书）。
func TestPropAnUnreadableCertificateKeepsTheSiteServing(t *testing.T) {
	certPath, keyPath := testCert(t)
	good, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatalf("load the good certificate: %v", err)
	}
	wantCert := good.Certificate[0]
	root := t.TempDir()

	rapid.Check(t, func(t *rapid.T) {
		// Windows cannot make a file unreadable with chmod, and root reads
		// it anyway, so that kind is only drawn where it really fails.
		kinds := []string{"missing path", "directory", "garbage bytes", "mismatched pair"}
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			kinds = append(kinds, "unreadable key")
		}
		kind := rapid.SampledFrom(kinds).Draw(t, "badKind")

		upTLS := propHTTPUpstream(t, "A")
		upHTTP := propHTTPUpstream(t, "H")
		upTCP := propMarker(t, "T")
		e, portTLS, portHTTP, portTCP := propStartSite(t, certPath, keyPath, upTLS, upHTTP, upTCP)

		if got := propTLSCert(t, portTLS); !bytes.Equal(got, wantCert) {
			t.Fatalf("setup: the TLS port served a different certificate from the one on disk")
		}
		if got := propHTTPSGet(t, portTLS); got != "A" {
			t.Fatalf("setup: the TLS port answered %q, want A", got)
		}
		if got := propHTTPGet(t, portHTTP); got != "H" {
			t.Fatalf("setup: the HTTP port answered %q, want H", got)
		}
		if got, err := propDial(t, portTCP); got != "T" {
			if propStarved(err) || !propCarriesAnAnswer(upTCP) {
				t.Skip("this machine could not carry an answer to the marker, so the port proves nothing")
			}
			t.Fatalf("setup: the TCP port answered %q (%v), want T", got, err)
		}

		dir, err := os.MkdirTemp(root, "case")
		if err != nil {
			t.Fatalf("make a case directory: %v", err)
		}
		badCert, badKey := propBadCert(t, dir, certPath, keyPath, kind)
		second := []model.Mapping{
			propTLSRule(portTLS, upTLS, badCert, badKey),
			propHTTPRule(portHTTP, upHTTP),
			propRule("tcp", portTCP, upTCP),
		}
		if _, err := e.Apply(Spec{Mappings: second}); err == nil {
			t.Fatalf("an apply whose certificate is broken by %q succeeded", kind)
		}

		if got := propTLSCert(t, portTLS); !bytes.Equal(got, wantCert) {
			t.Fatalf("after the failed apply (%s) the TLS port served a different certificate: the old listener was replaced", kind)
		}
		if got := propHTTPSGet(t, portTLS); got != "A" {
			t.Fatalf("after the failed apply (%s) the TLS port answered %q, want A", kind, got)
		}
		if got := propHTTPGet(t, portHTTP); got != "H" {
			t.Fatalf("after the failed apply (%s) the HTTP port answered %q, want H: another rule in the same batch changed", kind, got)
		}
		if got, err := propDial(t, portTCP); got != "T" {
			if propStarved(err) || !propCarriesAnAnswer(upTCP) {
				t.Skip("this machine could not carry an answer to the marker, so the port proves nothing")
			}
			t.Fatalf("after the failed apply (%s) the TCP port answered %q (%v), want T: another rule in the same batch changed", kind, got, err)
		}
	})
}
