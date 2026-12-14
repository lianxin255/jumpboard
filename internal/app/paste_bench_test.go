package app

import (
	"fmt"
	"strings"
	"testing"
)

// Clipboard access is in memory; timing includes format detection, parsing,
// and retrieving the pending preview, before any confirmation or UI drawing.
func BenchmarkPasteNginxPreview(b *testing.B) {
	for _, headers := range []int{6, 500, 5000} {
		b.Run(fmt.Sprintf("headers=%d", headers), func(b *testing.B) {
			var config strings.Builder
			config.WriteString("http {\n  server {\n    listen 8080;\n    location / {\n")
			for i := range headers {
				fmt.Fprintf(&config, "      proxy_set_header X-Route-%d route-%d;\n", i, i)
			}
			config.WriteString("      proxy_pass http://localhost:8081;\n    }\n  }\n}\n")
			text := strings.TrimSpace(config.String())
			a := &App{ReadClipboard: func() (string, error) { return text, nil }}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := a.StartPasteImport(); err != nil {
					b.Fatal(err)
				}
				p := a.PastePreview()
				if p == nil || p.Kind != pasteConf || p.Count != 1 || len(p.Data) != len(text) {
					b.Fatal("missing nginx import preview")
				}
			}
		})
	}
}
