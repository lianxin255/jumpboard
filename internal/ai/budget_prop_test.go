package ai

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// What a gateway may cost in memory: one non-SSE JSON body, and the reply
// text a stream accumulates.
const (
	plainBodyBudget  = 8 << 20
	streamTextBudget = 16 << 20
)

// patternBody yields total bytes of a fixed pattern without holding them,
// and counts what was taken.
type patternBody struct {
	total int
	read  int
}

func (b *patternBody) Read(p []byte) (int, error) {
	if b.read >= b.total {
		return 0, io.EOF
	}
	n := min(len(p), b.total-b.read)
	for i := range p[:n] {
		p[i] = byte((b.read+i)*31 + 7)
	}
	b.read += n
	return n, nil
}

func (b *patternBody) Close() error { return nil }

func patternBytes(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i*31 + 7)
	}
	return out
}

// oneResponse answers every request with the same response, so the
// transport is exercised without a network.
type oneResponse struct {
	status      int
	contentType string
	body        *patternBody
}

func (r oneResponse) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: r.status,
		Header:     http.Header{"Content-Type": []string{r.contentType}},
		Body:       r.body,
	}, nil
}

func captureRoundTrip(status int, contentType string, size int) (*http.Response, *plainCompletionCapture, *patternBody, error) {
	body := &patternBody{total: size}
	capture := new(plainCompletionCapture)
	ctx := context.WithValue(context.Background(), plainCompletionContextKey{}, capture)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://gateway.invalid/v1/chat/completions", nil)
	if err != nil {
		return nil, nil, nil, err
	}
	resp, err := plainCompletionTransport{base: oneResponse{status: status, contentType: contentType, body: body}}.RoundTrip(req)
	return resp, capture, body, err
}

// A successful JSON body within the budget is captured whole and replayable.
func TestPropPlainJSONBodyWithinTheBudgetIsCapturedVerbatim(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		size := rapid.IntRange(0, 64<<10).Draw(t, "size")
		contentType := rapid.SampledFrom([]string{"application/json", "application/json; charset=utf-8", "APPLICATION/JSON"}).Draw(t, "contentType")
		resp, capture, body, err := captureRoundTrip(http.StatusOK, contentType, size)
		if err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		want := patternBytes(size)
		if !bytes.Equal(capture.body, want) {
			t.Fatalf("captured %d bytes, want the %d the gateway sent", len(capture.body), size)
		}
		if body.read != size {
			t.Fatalf("read %d of %d bytes", body.read, size)
		}
		replay, err := io.ReadAll(resp.Body)
		if err != nil || !bytes.Equal(replay, want) {
			t.Fatalf("replay: %v, %d bytes", err, len(replay))
		}
	})
}

// No body, however long, is read past the budget.
func TestPlainJSONBodyIsNeverReadPastTheBudget(t *testing.T) {
	sizes := []int{0, 1, plainBodyBudget - 1, plainBodyBudget, plainBodyBudget + 1, plainBodyBudget + 1<<20, 2 * plainBodyBudget}
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%d bytes", size), func(t *testing.T) {
			_, capture, body, err := captureRoundTrip(http.StatusOK, "application/json", size)
			if err != nil {
				t.Fatalf("RoundTrip: %v", err)
			}
			if body.read > plainBodyBudget {
				t.Fatalf("read %d bytes of a %d-byte body: past the %d budget", body.read, size, plainBodyBudget)
			}
			if size <= plainBodyBudget && !bytes.Equal(capture.body, patternBytes(size)) {
				t.Fatalf("captured %d bytes of a %d-byte body", len(capture.body), size)
			}
		})
	}
}

// Event streams and error bodies reach the stream reader as they are.
func TestPropStreamsAndErrorBodiesPassThroughUntouched(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		status := rapid.SampledFrom([]int{200, 201, 204, 301, 400, 401, 429, 500, 503}).Draw(t, "status")
		contentType := rapid.SampledFrom([]string{
			"text/event-stream", "text/plain", "application/octet-stream", "",
			"application/json", "application/json; charset=utf-8", "application/jsonx", "text/json",
		}).Draw(t, "contentType")
		if status >= 200 && status < 300 && strings.HasPrefix(strings.ToLower(contentType), "application/json") {
			t.Skip("a successful JSON body is the captured case")
		}
		size := rapid.IntRange(0, 8<<10).Draw(t, "size")
		resp, capture, body, err := captureRoundTrip(status, contentType, size)
		if err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		if capture.body != nil {
			t.Fatalf("captured %d bytes of a body that must pass through", len(capture.body))
		}
		if body.read != 0 {
			t.Fatalf("the transport read %d bytes before the stream reader did", body.read)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil || !bytes.Equal(got, patternBytes(size)) {
			t.Fatalf("read %d bytes with %v, want the %d the gateway sent", len(got), err, size)
		}
	})
}

// A stream's reply text stops at the budget, whatever shape its events have.
func TestStreamTextNeverOutgrowsTheBudget(t *testing.T) {
	cases := []struct {
		name    string
		frag    int
		events  int
		wantErr bool
	}{
		{"one fragment exactly at the budget", streamTextBudget, 1, false},
		{"one fragment one byte over", streamTextBudget + 1, 1, true},
		{"sixteen megabytes in one-megabyte events", 1 << 20, 16, false},
		{"seventeen megabytes in one-megabyte events", 1 << 20, 17, true},
		{"twenty megabytes in four-megabyte events", 4 << 20, 5, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				line := "data: {\"choices\":[{\"delta\":{\"content\":\"" + strings.Repeat("x", tc.frag) + "\"}}]}\n\n"
				for i := 0; i < tc.events; i++ {
					if _, err := io.WriteString(w, line); err != nil {
						return
					}
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			t.Cleanup(srv.Close)
			c := New(Settings{BaseURL: srv.URL, Model: "m", APIKey: "k", Timeout: 60 * time.Second})

			text, err := c.Chat(context.Background(), []ChatTurn{{Role: RoleUser, Content: "一句话"}})
			if len(text) > streamTextBudget {
				t.Fatalf("kept %d bytes of reply text: past the %d budget", len(text), streamTextBudget)
			}
			if tc.wantErr {
				// An over-budget stream is never handed back whole. A single
				// oversized event is dropped before any fragment is shown, so
				// postChatAuto's fallback answers instead and its error
				// replaces the reason; either way the long answer is gone.
				if err == nil || len(text) >= tc.frag*tc.events {
					t.Fatalf("a %d-byte stream gave %d bytes and %v", tc.frag*tc.events, len(text), err)
				}
				return
			}
			if err != nil || len(text) != tc.frag*tc.events {
				t.Fatalf("a %d-byte stream gave %d bytes and %v", tc.frag*tc.events, len(text), err)
			}
		})
	}
}
