package sessions

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

var benchSampleStringSink string

func BenchmarkSampleSessionBodyUTF8(b *testing.B) {
	var rawBuilder strings.Builder
	rawBuilder.Grow(54 * 1024)
	for i := 0; rawBuilder.Len() < 50*1024; i++ {
		fmt.Fprintf(&rawBuilder,
			`{"type":"assistant","turn":%d,"message":{"role":"assistant","content":"分析第 %03d 轮日志：网关协议转发延迟稳定在 14.2ms，完成 DuckDB 批量写入与 UTF-8 采样边界裁剪检查 worker=pool-%02d path=app/internal/modules/sessions/body_sampling.go"}}`+"\n",
			i, i, i%8,
		)
	}
	baseBytes := []byte(rawBuilder.String())[:50*1024]

	// Force partial multi-byte UTF-8 fragments at both cut edges to exercise O(1) boundary trimming.
	headBuf := make([]byte, 0, len(baseBytes)+2)
	headBuf = append(headBuf, baseBytes...)
	headBuf = append(headBuf, 0xe4, 0xb8) // incomplete 3-byte CJK rune prefix

	tailBuf := make([]byte, 0, len(baseBytes)+2)
	tailBuf = append(tailBuf, 0xb8, 0xad) // orphan UTF-8 continuation bytes
	tailBuf = append(tailBuf, baseBytes...)

	headStr := trimValidUTF8Prefix(headBuf)
	tailStr := trimValidUTF8Suffix(tailBuf)
	if !utf8.ValidString(headStr) || !utf8.ValidString(tailStr) {
		b.Fatal("trimmed UTF-8 windows must be valid UTF-8")
	}
	var verifySB strings.Builder
	appendSampledWindow(&verifySB, headStr)
	if verifySB.Len() == 0 {
		b.Fatal("expected non-empty sampled window text")
	}

	b.Run("TrimUTF8_50KB", func(b *testing.B) {
		b.SetBytes(int64(len(headBuf) + len(tailBuf)))
		b.ReportAllocs()
		b.ResetTimer()
		var s string
		for i := 0; i < b.N; i++ {
			s = trimValidUTF8Prefix(headBuf)
			s = trimValidUTF8Suffix(tailBuf)
		}
		benchSampleStringSink = s
	})

	b.Run("SampleWindow_50KB", func(b *testing.B) {
		b.SetBytes(int64(len(headBuf)))
		b.ReportAllocs()
		b.ResetTimer()
		var s string
		for i := 0; i < b.N; i++ {
			var sb strings.Builder
			sb.Grow(len(headBuf) / 2)
			appendSampledWindow(&sb, trimValidUTF8Prefix(headBuf))
			s = sb.String()
		}
		benchSampleStringSink = s
	})
}
