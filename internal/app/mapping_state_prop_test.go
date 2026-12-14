package app

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// TestPropMappingStateKeepsPublishedGenerations 在读取方遍历期间反复
// 发布新一代规则。每次读取必须只看到完整的一代，先前拿到的切片也不被改写。
func TestPropMappingStateKeepsPublishedGenerations(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		count := rapid.IntRange(1, 20).Draw(t, "mappings")
		initial := make([]model.Mapping, count)
		replacement := make([]model.Mapping, count)
		for i := range count {
			initial[i] = model.Mapping{ID: fmt.Sprintf("initial-%d", i)}
			replacement[i] = model.Mapping{ID: fmt.Sprintf("replacement-%d", i)}
		}
		a := &App{mappings: initial}
		first, _, _, _ := a.MappingState()
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 100 {
				a.mu.Lock()
				if a.mappings[0].ID == initial[0].ID {
					a.mappings = replacement
				} else {
					a.mappings = initial
				}
				a.mu.Unlock()
			}
		}()
		for {
			mappings, _, _, _ := a.MappingState()
			generation := strings.HasPrefix(mappings[0].ID, "initial-")
			for i := range mappings {
				if isInitial := strings.HasPrefix(mappings[i].ID, "initial-"); isInitial != generation {
					t.Fatalf("mixed generations: %+v", mappings)
				}
			}
			select {
			case <-done:
				for i := range first {
					if first[i].ID != initial[i].ID {
						t.Fatalf("published slice changed at %d: %q", i, first[i].ID)
					}
				}
				return
			default:
			}
		}
	})
}
