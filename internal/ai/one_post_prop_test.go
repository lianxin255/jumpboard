package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// plainRig is a gateway that ignores stream:true and answers every request
// with one JSON body.
type plainRig struct {
	mu          sync.Mutex
	status      int
	contentType string
	body        []byte
	posts       int
}

func (g *plainRig) answer(status int, contentType string, body []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.status, g.contentType, g.body = status, contentType, body
	g.posts = 0
}

func (g *plainRig) serve(w http.ResponseWriter, _ *http.Request) {
	g.mu.Lock()
	g.posts++
	status, contentType, body := g.status, g.contentType, g.body
	g.mu.Unlock()
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (g *plainRig) taken() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.posts
}

// A gateway that answers a stream request with plain JSON is asked once.
func TestPropGatewayThatIgnoresStreamCostsOneRequest(t *testing.T) {
	rig := &plainRig{}
	srv := httptest.NewServer(http.HandlerFunc(rig.serve))
	t.Cleanup(srv.Close)
	c := New(Settings{BaseURL: srv.URL, Model: "m", APIKey: "k", Timeout: 10 * time.Second})

	rapid.Check(t, func(t *rapid.T) {
		content := rapid.String().Draw(t, "content")
		shape := rapid.SampledFrom([]string{"completion", "completion", "no choices", "truncated", "array"}).Draw(t, "shape")
		contentType := rapid.SampledFrom([]string{
			"application/json", "application/json; charset=utf-8", "APPLICATION/JSON", "Application/Json;charset=UTF-8",
		}).Draw(t, "contentType")
		status := rapid.SampledFrom([]int{200, 201, 202}).Draw(t, "status")

		var body []byte
		switch shape {
		case "completion":
			body, _ = json.Marshal(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
			})
		case "no choices":
			body = []byte(`{}`)
		case "truncated":
			body = []byte(`{"choices":[{"message":{"content":"`)
		case "array":
			body = []byte(`[]`)
		}
		rig.answer(status, contentType, body)

		reply, err := c.Chat(context.Background(), []ChatTurn{{Role: RoleUser, Content: "一句话"}})
		if posts := rig.taken(); posts != 1 {
			t.Fatalf("the gateway was asked %d times for one reply (shape=%s status=%d contentType=%q)",
				posts, shape, status, contentType)
		}
		if shape == "completion" && strings.TrimSpace(content) != "" && (err != nil || reply != content) {
			t.Fatalf("reply %q with %v, want %q", reply, err, content)
		}
	})
}
