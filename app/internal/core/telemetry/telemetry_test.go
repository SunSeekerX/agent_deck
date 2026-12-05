package telemetry

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCollectorTrackPersistExportAndClear(t *testing.T) {
	dir := t.TempDir()
	c := NewCollector(dir, "0.9.0", "ai_coder", true)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				c.Track(CategoryWorkspace, "workspace.file.open", "workspace", map[string]string{"env": "win"})
			}
		}()
	}
	wg.Wait()
	c.Track(CategorySwitch, "agents.profile.switch", "agents", nil)
	c.EnterModule("workspace")
	c.EnterModule("agents")
	c.Close()

	// 重新打开磁盘数据，核验统计与队列持久化完整无丢
	c2 := NewCollector(dir, "0.9.0", "", true)
	defer c2.Close()

	snap := c2.Snapshot()
	if snap.UserRole != "ai_coder" {
		t.Fatalf("expected persisted role ai_coder, got %q", snap.UserRole)
	}
	if snap.TotalEvents < 101 {
		t.Fatalf("expected >=101 persisted events, got %d", snap.TotalEvents)
	}
	if len(snap.Features) == 0 || snap.Features[0].TargetID != "workspace.file.open" || snap.Features[0].TotalCount != 100 {
		t.Fatalf("expected top feature workspace.file.open=100, got %+v", snap.Features)
	}
	if snap.PendingQueueLen < 101 {
		t.Fatalf("expected pending queue >= 101, got %d", snap.PendingQueueLen)
	}

	rawJSON, err := c2.ExportJSON()
	if err != nil || len(rawJSON) == 0 {
		t.Fatalf("ExportJSON failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		t.Fatalf("exported JSON invalid: %v", err)
	}
	if parsed["userRole"] != "ai_coder" {
		t.Fatalf("expected userRole ai_coder in export, got %v", parsed["userRole"])
	}

	if err := c2.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	after := c2.Snapshot()
	if after.TotalEvents != 0 || after.PendingQueueLen != 0 || len(after.Features) != 0 {
		t.Fatalf("expected clean state after Clear, got %+v", after)
	}
	if after.InstallID == "" || after.UserRole != "ai_coder" {
		t.Fatalf("expected InstallID and UserRole preserved after Clear, got %+v", after)
	}
}

func TestUploadPendingBatchGzipAndFailureRetention(t *testing.T) {
	dir := t.TempDir()
	c := NewCollector(dir, "0.9.0", "devops_ssh", true)
	defer c.Close()

	for i := 0; i < 5; i++ {
		c.Track(CategoryLaunch, "workspace.launch.wsl_claude", "workspace", map[string]string{"env": "wsl"})
	}
	c.Flush()

	var failMode atomic.Bool
	failMode.Store(true)

	var (
		gotAuth    string
		gotEnc     string
		gotSchema  string
		gotPayload UploadBatchPayload
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotEnc = r.Header.Get("Content-Encoding")
		gotSchema = r.Header.Get("X-AgentDeck-Schema")
		gr, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gr.Close()
		if err := json.NewDecoder(gr).Decode(&gotPayload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	cfg := UploadConfig{
		Enabled:   true,
		Endpoint:  srv.URL,
		AuthToken: "secret_tok",
		BatchSize: 3,
	}

	// 1. 服务端 500 时队列必须完整保留不丢失
	resFail, err := c.UploadPendingBatch(context.Background(), cfg, srv.Client())
	if err == nil || resFail.Remaining != 5 {
		t.Fatalf("expected error and 5 remaining on HTTP 500, got res=%+v err=%v", resFail, err)
	}

	// 2. 服务端恢复 202：按 BatchSize=3 精确裁剪队首，剩余 2 条
	failMode.Store(false)
	res1, err := c.UploadPendingBatch(context.Background(), cfg, srv.Client())
	if err != nil {
		t.Fatalf("first upload failed: %v", err)
	}
	if res1.Uploaded != 3 || res1.Remaining != 2 {
		t.Fatalf("expected 3 uploaded / 2 remaining, got %+v", res1)
	}
	if gotAuth != "Bearer secret_tok" || gotEnc != "gzip" || gotSchema != SchemaVersion {
		t.Fatalf("unexpected headers auth=%q enc=%q schema=%q", gotAuth, gotEnc, gotSchema)
	}
	if gotPayload.UserRole != "devops_ssh" || len(gotPayload.Events) != 3 {
		t.Fatalf("unexpected payload: role=%q events=%d", gotPayload.UserRole, len(gotPayload.Events))
	}

	// 3. 第二批传完剩余 2 条，队列归零
	res2, err := c.UploadPendingBatch(context.Background(), cfg, srv.Client())
	if err != nil || res2.Uploaded != 2 || res2.Remaining != 0 {
		t.Fatalf("expected 2 uploaded / 0 remaining, got res=%+v err=%v", res2, err)
	}
}
