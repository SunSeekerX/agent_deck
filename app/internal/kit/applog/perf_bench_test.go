package applog

import (
	"strings"
	"testing"
)

var benchRedactSink string

func BenchmarkRedactStringClean(b *testing.B) {
	const line = "2026-12-06T12:00:00.123Z INFO session.indexer synced workspace repository=/mnt/d/code/ssx/agent_deck files=482 changed=14 elapsed_ms=27.4 worker=pool-02 status=ok memory_mb=118.6 queue_depth=0 host=local"
	if got := RedactString(line); got != line {
		b.Fatalf("expected clean log line to remain unmodified, got %q", got)
	}
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	b.ResetTimer()
	var s string
	for i := 0; i < b.N; i++ {
		s = RedactString(line)
	}
	benchRedactSink = s
}

func BenchmarkRedactStringSecret(b *testing.B) {
	const line = "2026-12-06T12:00:00.123Z WARN gateway.proxy upstream retry failed url=https://api.anthropic.com/v1/messages Authorization: Bearer sk-ant-api03-9876543210abcdefABCDEF1234567890 status=401 retry=1"
	got := RedactString(line)
	if !strings.Contains(got, RedactedToken) || strings.Contains(got, "sk-ant-api03") {
		b.Fatalf("expected secret to be redacted, got %q", got)
	}
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	b.ResetTimer()
	var s string
	for i := 0; i < b.N; i++ {
		s = RedactString(line)
	}
	benchRedactSink = s
}
