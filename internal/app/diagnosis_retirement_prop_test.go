package app

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/engine"
	"github.com/lianxin255/jumpboard/internal/model"
)

// 诊断只属于已经落地的那次失败，下一次引擎失败不能继续显示它。
func TestPropNewEngineFailureRetiresLandedDiagnosis(t *testing.T) {
	for _, next := range []string{"apply", "check"} {
		t.Run(next, func(t *testing.T) {
			rapid.Check(t, func(t *rapid.T) {
				a := propApp(t)
				ln, err := net.Listen("tcp", ":0")
				if err != nil {
					t.Fatalf("占住监听端口：%v", err)
				}
				t.Cleanup(func() { _ = ln.Close() })
				port := ln.Addr().(*net.TCPAddr).Port
				if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), model.Mapping{
					Name: "诊断目标", Protocol: model.TCP, Enabled: true,
					ListenPort: port, UpstreamHost: "127.0.0.1", UpstreamPort: 3306,
				}); err != nil {
					t.Fatalf("创建规则：%v", err)
				}
				fail := func(kind string) {
					t.Helper()
					var err error
					if kind == "apply" {
						err = a.Apply()
					} else {
						err = a.TestConfig()
					}
					var bind *engine.ErrBind
					if err == nil || (kind == "apply" && !errors.As(err, &bind)) || !strings.Contains(a.ApplyError(), fmt.Sprint(port)) {
						t.Fatalf("%s 应在占用端口 %d 上失败并保留原因：%v", kind, port, err)
					}
				}
				var gatewayFails atomic.Bool
				g := &replyGateway{reply: diagnosisReply}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if gatewayFails.Load() {
						http.Error(w, "diagnosis unavailable", http.StatusInternalServerError)
						return
					}
					g.handler(w, r)
				}))
				t.Cleanup(srv.Close)
				if err := a.SetAI(srv.URL, "test-model"); err != nil {
					t.Fatalf("配置诊断网关：%v", err)
				}
				fail(rapid.SampledFrom([]string{"apply", "check"}).Draw(t, "firstFailure"))
				for i, rounds := 0, rapid.IntRange(1, 4).Draw(t, "rounds"); i < rounds; i++ {
					bad := rapid.Bool().Draw(t, fmt.Sprintf("diagnosisFails%d", i))
					gatewayFails.Store(bad)
					err := a.DiagnoseFailure(next)
					busy, diagErr, advice := a.Diagnosis()
					if busy || (bad && (err == nil || diagErr == "" || advice != nil)) || (!bad && (err != nil || diagErr != "" || advice == nil)) {
						t.Fatalf("诊断必须先落地：gatewayFails=%v busy=%v err=%v diagErr=%q advice=%v", bad, busy, err, diagErr, advice)
					}
					fail(next)
					busy, diagErr, advice = a.Diagnosis()
					if busy || diagErr != "" || advice != nil {
						t.Fatalf("新 %s 失败仍带着上一轮诊断：busy=%v err=%q advice=%v", next, busy, diagErr, advice)
					}
				}
			})
		})
	}
}
