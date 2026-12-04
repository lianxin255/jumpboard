package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

type pathRecorder struct {
	mu   sync.Mutex
	path string
}

func (p *pathRecorder) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.path
}

func recordingGateway(t *testing.T) (*httptest.Server, *pathRecorder) {
	t.Helper()
	rec := &pathRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.path = r.URL.Path
		rec.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/models") {
			json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": "m"}}})
			return
		}
		w.Write(chatReply(`{"name":"x","protocol":"tcp","upstreamHost":"1.2.3.4","upstreamPort":80}`))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// basePrefixes 是网关常见的路径前缀。故意不含 v1：它只该出现在末尾。
var basePrefixes = []string{"api", "gateway", "openai", "v1beta", "v10", "apiv1"}

// drawBase 画出用户可能填的地址形态，返回地址与请求应有的路径前缀。
func drawBase(t *rapid.T, root string) (base, prefix string) {
	var segs []string
	for i := rapid.IntRange(0, 2).Draw(t, "prefixCount"); i > 0; i-- {
		segs = append(segs, rapid.SampledFrom(basePrefixes).Draw(t, fmt.Sprintf("prefix%d", i)))
	}
	if len(segs) > 0 {
		prefix = "/" + strings.Join(segs, "/")
	}
	var tail strings.Builder
	for i := rapid.IntRange(0, 3).Draw(t, "v1Count"); i > 0; i-- {
		tail.WriteString("/" + rapid.SampledFrom([]string{"v1", "V1"}).Draw(t, fmt.Sprintf("v1%d", i)))
	}
	tail.WriteString(strings.Repeat("/", rapid.IntRange(0, 2).Draw(t, "slashes")))
	pad := strings.Repeat(" ", rapid.IntRange(0, 2).Draw(t, "spaces"))
	return pad + root + prefix + tail.String() + pad, prefix
}

// 用户把地址写成哪种样子，请求都只落到一条路径上。
func TestPropBaseURLVariantsReachOneChatPath(t *testing.T) {
	srv, rec := recordingGateway(t)
	rapid.Check(t, func(t *rapid.T) {
		base, prefix := drawBase(t, srv.URL)
		if _, err := New(Settings{BaseURL: base, Model: "test"}).Draft(context.Background(), "x"); err != nil {
			t.Fatalf("base %q: %v", base, err)
		}
		if got, want := rec.last(), prefix+"/v1/chat/completions"; got != want {
			t.Fatalf("base %q: path %q, want %q", base, got, want)
		}
	})
}

func TestPropBaseURLVariantsReachOneModelsPath(t *testing.T) {
	srv, rec := recordingGateway(t)
	rapid.Check(t, func(t *rapid.T) {
		base, prefix := drawBase(t, srv.URL)
		if _, err := New(Settings{BaseURL: base, Model: "test"}).Models(context.Background()); err != nil {
			t.Fatalf("base %q: %v", base, err)
		}
		if got, want := rec.last(), prefix+"/v1/models"; got != want {
			t.Fatalf("base %q: path %q, want %q", base, got, want)
		}
	})
}
