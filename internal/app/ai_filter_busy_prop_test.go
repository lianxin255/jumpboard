package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// 清除已落地的结果不能放行并发请求；在任意一次清除之后，提交者仍拥有忙状态。
func TestPropClearKeepsInFlightFilterBusy(t *testing.T) {
	a := formApp(t)
	seedRules(t, a, "保留")
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	arrived, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-arrived:
			http.Error(w, "unexpected second request", http.StatusConflict)
			return
		default:
			close(arrived)
		}
		<-release
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"ids\":[],\"rationale\":\"无\"}"}}]}`)
	}))
	defer srv.Close()
	if err := a.SetAI(srv.URL, "model"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- a.AskAIFilter("原条件")
	}()
	defer func() {
		unblock()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-arrived:
	case err := <-done:
		t.Fatalf("首次请求未抵达网关: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("首次请求未抵达网关")
	}
	v := NewViewForTest(a)
	v.query = "没有这条规则"
	tt := ui.NewTester(v.Draw, 1200, 760)
	tt.Frame()
	if err := tt.Click("清除筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("保留") || !tt.HasText("筛选中…") {
		t.Fatal("清除文本条件后应同时显示规则和等待中的 AI 请求")
	}
	for clicks := 1; clicks <= 8; clicks++ {
		a.ClearAIFilter()
		if busy, _, _, _, _ := a.AIFilterState(); !busy {
			t.Fatalf("第 %d 次清除提前解除了忙状态", clicks)
		}
		if err := a.AskAIFilter("另一条件"); err == nil || !strings.Contains(err.Error(), "筛选还在进行中") {
			t.Fatalf("第 %d 次清除后未拒绝第二个请求: %v", clicks, err)
		}
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if busy, _, query, _, _ := a.AIFilterState(); busy || query != "原条件" {
		t.Fatalf("原请求返回后 busy=%v query=%q", busy, query)
	}
}
