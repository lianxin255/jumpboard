package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/lianxin255/jumpboard/internal/services"
	"github.com/lianxin255/jumpboard/internal/store"
)

// 034b881：启用和停用都应在可能阻塞的日志写入之前标记配置为待应用。
func TestPropToggleMarksDirtyBeforeLogging(t *testing.T) {
	fixture := newTestApp(t)
	id := seedRules(t, fixture, "开关")[0]
	logStore, err := store.Open(filepath.Join(t.TempDir(), "log.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer logStore.Close()
	for _, enabled := range []bool{false, true} {
		a := &App{Store: fixture.Store, Log: services.NewLogger(logStore)}
		db := logStore.DB()
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		waits := db.Stats().WaitCount
		release := time.AfterFunc(5*time.Second, func() { conn.Close() })
		done := make(chan error, 1)
		go func() { done <- a.SetMappingEnabled(id, enabled) }()
		// 日志库仅有这条已借出的连接。WaitCount 增加表明请求确实到了写日志的位置。
		deadline := time.Now().Add(3 * time.Second)
		for db.Stats().WaitCount == waits && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		waiting := db.Stats().WaitCount > waits
		row, readErr := a.Store.GetMapping(id)
		dirty := a.Dirty()
		held := release.Stop()
		conn.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !held || !waiting || readErr != nil || row.Enabled != enabled || !dirty {
			t.Fatalf("target=%t waiting=%t held=%t row.Enabled=%t dirty=%t readErr=%v", enabled, waiting, held, row.Enabled, dirty, readErr)
		}
	}
}
