package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// TestAudit25UploadPreservesInFlightEvents 验证上传请求在途期间后台新增的事件绝不会被 2xx 裁剪覆盖丢弃（#7）
func TestAudit25UploadPreservesInFlightEvents(t *testing.T) {
	dir := t.TempDir()
	col := NewCollector(dir, "1.0.0", "ai_coder", true)
	defer col.Close()

	col.Track(CategoryClick, "feat.initial", "workspace", nil)
	col.Flush()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 模拟上传 HTTP 往返期间后台又有 2 条新事件产生并落盘
		col.Track(CategoryClick, "feat.inflight.1", "workspace", nil)
		col.Track(CategoryClick, "feat.inflight.2", "workspace", nil)
		col.Flush()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	res, err := col.UploadPendingBatch(context.Background(), UploadConfig{
		Endpoint:  srv.URL,
		BatchSize: 100,
	}, srv.Client())
	if err != nil {
		t.Fatalf("UploadPendingBatch failed: %v", err)
	}
	if res.Uploaded != 1 {
		t.Fatalf("expected 1 uploaded initial event, got %d", res.Uploaded)
	}
	if res.Remaining != 2 {
		t.Fatalf("expected 2 in-flight events preserved in queue, got remaining=%d", res.Remaining)
	}

	pendingPath := filepath.Join(dir, "telemetry", pendingFileName)
	lines, err := readJSONLLines(pendingPath)
	if err != nil {
		t.Fatalf("readJSONLLines failed: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("expected 2 surviving lines on disk, got %d: %v", len(lines), lines)
	}
}

// TestAudit25DisabledTelemetryStopsDwellCollection 验证关闭遥测开关后模块停留时长立即停止累计（#22）
func TestAudit25DisabledTelemetryStopsDwellCollection(t *testing.T) {
	dir := t.TempDir()
	col := NewCollector(dir, "1.0.0", "ai_coder", true)

	col.EnterModule("workspace")
	col.SetEnabled(false)

	// 模拟禁用后经过 60 秒再触发 Snapshot / Flush / Close
	col.mu.Lock()
	if !col.activeModuleAt.IsZero() {
		t.Fatalf("expected activeModuleAt cleared immediately when telemetry disabled")
	}
	// 即使强行写入历史时间戳，禁用态下的 Snapshot/Flush/Close 也不应继续计入停留秒数
	col.activeModuleAt = time.Now().UTC().Add(-60 * time.Second)
	col.mu.Unlock()

	snapBefore := col.Snapshot()
	if got := snapBefore.ModuleDwellSec["workspace"]; got != 0 {
		t.Fatalf("disabled Snapshot must not add dwell seconds, got %d", got)
	}
	col.Flush()
	col.Close()

	if got := col.Snapshot().ModuleDwellSec["workspace"]; got != 0 {
		t.Fatalf("disabled Flush/Close must not accumulate dwell seconds, got %d", got)
	}
}
