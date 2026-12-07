package termemu

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var benchEmuSnapSink FrameSnapshot

func BenchmarkEmuLiveSnapshot(b *testing.B) {
	st := newPipeMockStream()
	sess := NewSession("bench-emu-120x40", st, 120, 40, SessionHooks{})
	defer sess.Close()

	var payload strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(
			&payload,
			"\x1b[1;32mINFO\x1b[0m 2026-12-06T12:00:%02dZ \x1b[36mworker=%02d\x1b[0m batch=%04d latency=8.3ms status=\x1b[33mOK\x1b[0m 终端帧缓冲压测 host=10.24.0.%d\r\n",
			i%60, i, i*13, (i%250)+1,
		)
	}
	st.feed(payload.String())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sess.TailPlainText(5), "worker=49") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(sess.TailPlainText(5), "worker=49") {
		b.Fatal("timed out waiting for mock stream output in 120x40 emulator")
	}

	initSnap := sess.liveSnapshot()
	if initSnap.Cols != 120 || initSnap.Rows != 40 || len(initSnap.Lines) != 40 {
		b.Fatalf("unexpected snapshot dimensions: %dx%d lines=%d", initSnap.Cols, initSnap.Rows, len(initSnap.Lines))
	}

	b.Run("Uncached_120x40", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		var snap FrameSnapshot
		for i := 0; i < b.N; i++ {
			sess.markDirty()
			snap = sess.liveSnapshot()
		}
		benchEmuSnapSink = snap
	})

	b.Run("Cached_120x40", func(b *testing.B) {
		_ = sess.liveSnapshot()
		b.ReportAllocs()
		b.ResetTimer()
		var snap FrameSnapshot
		for i := 0; i < b.N; i++ {
			snap = sess.liveSnapshot()
		}
		benchEmuSnapSink = snap
	})
}
