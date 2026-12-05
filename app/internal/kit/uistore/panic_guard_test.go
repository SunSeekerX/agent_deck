package uistore

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPanicGuardRecoversLatestRunnerAndSaveQueueWithoutDeadlock(t *testing.T) {
	var caught atomic.Int32
	SetPanicHandler(func(scope string, recovered any, stack []byte) {
		if scope != "" && recovered != nil && len(stack) > 0 {
			caught.Add(1)
		}
	})
	defer SetPanicHandler(nil)

	// 1. LatestRunner worker panic 必须回收 active 状态且不崩进程
	var lr LatestRunner
	RunLatest(&lr, context.Background(), nil, func(context.Context) int {
		panic("latest runner boom")
	}, func(int) {
		t.Errorf("onApply must not be called after panic")
	})

	deadline := time.Now().Add(2 * time.Second)
	for lr.Running() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if lr.Running() {
		t.Fatalf("LatestRunner stayed stuck in Running() after worker panic")
	}

	// 2. KeyedLatestRunner worker panic 必须清理槽位
	var klr KeyedLatestRunner[string]
	RunKeyedLatest(&klr, "k1", context.Background(), nil, func(context.Context) int {
		panic("keyed runner boom")
	}, nil)
	deadline = time.Now().Add(2 * time.Second)
	for klr.Running("k1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if klr.Running("k1") {
		t.Fatalf("KeyedLatestRunner stayed stuck in Running(k1) after worker panic")
	}

	// 3. SerialSaveQueue worker panic 必须转为错误返回，绝不死锁 SaveSync/Flush
	q := NewSerialSaveQueue[string](func(s string) error {
		panic("save fn boom: " + s)
	}, func(uint64, bool, error) {
		panic("onError callback boom")
	})
	err := q.SaveSync("snap1")
	if err == nil || !strings.Contains(err.Error(), "save worker panic") {
		t.Fatalf("expected SaveSync to return recovered panic error, got %v", err)
	}
	if flushErr := q.Flush(); flushErr == nil {
		t.Fatalf("expected Flush to complete and report latest error")
	}

	deadline = time.Now().Add(2 * time.Second)
	for caught.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if caught.Load() < 3 {
		t.Fatalf("expected >=3 panic handler callbacks, got %d", caught.Load())
	}
}
