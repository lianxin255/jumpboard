package ai

import (
	"strconv"
	"strings"
	"testing"
)

func BenchmarkDiagnosisLogContext(b *testing.B) {
	for _, width := range []int{128, 64 << 10, 1 << 20} {
		b.Run(strconv.Itoa(width), func(b *testing.B) {
			line := strings.Repeat("a", width)
			input := DiagnoseInput{AccessLog: []string{line}}
			want := Truncate(line, 2048)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if !strings.Contains(input.userMessage(), want) {
					b.Fatal("missing access log")
				}
			}
		})
	}
}
