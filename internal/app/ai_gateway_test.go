package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type replyGateway struct {
	mu    sync.Mutex
	body  []byte
	hits  int
	reply string
}

func (g *replyGateway) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	g.body = b
	g.hits++
	g.mu.Unlock()
	encoded, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": g.reply}}},
	})
	w.Header().Set("Content-Type", "application/json")
	w.Write(encoded)
}

// content returns the user message of the captured request.
func (g *replyGateway) content(t *testing.T) string {
	t.Helper()
	g.mu.Lock()
	body := g.body
	g.mu.Unlock()
	if body == nil {
		t.Fatal("the gateway saw no request")
	}
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	for _, m := range req.Messages {
		if m.Role == "user" {
			return m.Content
		}
	}
	t.Fatal("no user message in the request")
	return ""
}

// hitCount returns how many requests reached the gateway.
func (g *replyGateway) hitCount(t *testing.T) int {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hits
}

func serveAIReply(t *testing.T, a *App, reply string) *replyGateway {
	t.Helper()
	g := &replyGateway{reply: reply}
	srv := httptest.NewServer(http.HandlerFunc(g.handler))
	t.Cleanup(srv.Close)
	if err := a.SetAI(srv.URL, "test-model"); err != nil {
		t.Fatal(err)
	}
	return g
}
