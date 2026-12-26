package gate

import (
	"strings"
	"testing"
)

func BenchmarkCoverage(b *testing.B) {
	const record = "example.org/service with spaces/handler.go:10.3,15.4 12 1\n"
	profile := "mode: atomic\n" + strings.Repeat(record, 1_000_000)
	b.SetBytes(int64(len(profile)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := coverage(strings.NewReader(profile), 100)
		if err != nil || !strings.Contains(got, "12000000/12000000") {
			b.Fatal(got, err)
		}
	}
}

func BenchmarkLogTail(b *testing.B) {
	block := []byte(strings.Repeat("x", 1024))
	b.SetBytes(1024 * 1024)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var log tail
		for j := 0; j < 1024; j++ {
			if _, err := log.Write(block); err != nil {
				b.Fatal(err)
			}
		}
	}
}
