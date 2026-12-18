package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/modules/gateway"
)

func TestPebbleLogSpillQueueFIFOFrontAndCrashRecovery(t *testing.T) {
	kv, err := storage.OpenKV(t.TempDir())
	if err != nil {
		t.Fatalf("OpenKV failed: %v", err)
	}
	t.Cleanup(func() { _ = kv.Close() })

	q := newPebbleLogSpillQueue(kv)
	if q.HasPending() {
		t.Fatal("expected empty spill queue initially")
	}

	if err := q.EnqueueBatch([]model.GatewayLogRow{{ResponseID: "r2"}, {ResponseID: "r3"}}); err != nil {
		t.Fatalf("EnqueueBatch failed: %v", err)
	}
	if err := q.EnqueueFront([]model.GatewayLogRow{{ResponseID: "r1"}}); err != nil {
		t.Fatalf("EnqueueFront failed: %v", err)
	}

	// 模拟崩溃前写入了一个未提交到 meta.tail 的额外尾批键。
	uncommittedSeq := q.tail
	rawTail, err := json.Marshal([]model.GatewayLogRow{{ResponseID: "r4"}})
	if err != nil {
		t.Fatalf("marshal uncommitted batch failed: %v", err)
	}
	if err := kv.PutCompressed(gwLogSpillNamespace, formatGatewayLogSpillKey(uncommittedSeq), rawTail); err != nil {
		t.Fatalf("put uncommitted batch failed: %v", err)
	}

	// 重建队列实例验证重启自愈（前探找回 r4）及严格 FIFO 消费顺序 r1 -> r2,r3 -> r4。
	qRecovered := newPebbleLogSpillQueue(kv)
	if !qRecovered.HasPending() || qRecovered.PendingBatches() != 3 {
		t.Fatalf("expected 3 recovered batches, got pending=%v batches=%d", qRecovered.HasPending(), qRecovered.PendingBatches())
	}

	var gotIDs []string
	for {
		seq, rows, ok, perr := qRecovered.PeekOldest()
		if perr != nil {
			t.Fatalf("PeekOldest failed: %v", perr)
		}
		if !ok {
			break
		}
		reopened := newPebbleLogSpillQueue(kv)
		_, replay, pending, err := reopened.PeekOldest()
		if err != nil || !pending || len(replay) != len(rows) {
			t.Fatalf("restart before ACK lost journal rows: %v", err)
		}
		for i := range rows {
			if rows[i].EventID == "" || rows[i].EventID != replay[i].EventID {
				t.Fatal("pre-EventID journal replay did not preserve its assigned ID")
			}
		}
		for _, r := range rows {
			gotIDs = append(gotIDs, r.ResponseID)
		}
		if err := qRecovered.AckOldest(seq); err != nil {
			t.Fatalf("AckOldest(%d) failed: %v", seq, err)
		}
	}
	want := []string{"r1", "r2", "r3", "r4"}
	if len(gotIDs) != len(want) {
		t.Fatalf("recovered IDs = %v, want %v", gotIDs, want)
	}
	for i := range want {
		if gotIDs[i] != want[i] {
			t.Fatalf("recovered order[%d] = %q, want %q (all=%v)", i, gotIDs[i], want[i], gotIDs)
		}
	}
	if qRecovered.HasPending() {
		t.Fatal("expected spill queue empty after acking all batches")
	}
}

func TestGatewayLogSlowWriteBoundedMemorySpillAndRestartResume(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{
		AppVersion: "1",
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	kv, err := storage.OpenKV(t.TempDir())
	if err != nil {
		_ = hub.Close()
		t.Fatalf("OpenKV failed: %v", err)
	}
	hub.KV = kv
	t.Cleanup(func() {
		_ = hub.Close()
	})

	const (
		memLimit   = 64
		totalRows  = 500
		slowWriteD = 70 * time.Millisecond
		drainGrace = 160 * time.Millisecond
	)

	h1 := newStubGatewayHost(false, hub)
	m1 := New()
	m1.gwLogOverflowLimit = memLimit
	m1.gwLogDrainTimeout = drainGrace

	var m1BatchesWritten atomic.Int64
	m1.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
		time.Sleep(slowWriteD)
		m1BatchesWritten.Add(1)
		return m1.Store().AppendLogsBatch(rows)
	}

	if err := m1.Init(h1); err != nil {
		t.Fatalf("m1.Init failed: %v", err)
	}

	baseTs := time.Now().Add(-10 * time.Minute).UnixMilli()
	for i := 0; i < totalRows; i++ {
		m1.enqueueGatewayLog(model.GatewayLogRow{
			ResponseID:    fmt.Sprintf("resp-%04d", i),
			Timestamp:     baseTs + int64(i*10),
			AgentID:       "claude",
			RouteMode:     "routing",
			UpstreamName:  "SlowDuckDB",
			RequestModel:  "claude-sonnet-4-6",
			UpstreamModel: "claude-sonnet-4-6",
			StatusCode:    200,
			LatencyMs:     42,
			InputTokens:   100,
			OutputTokens:  20,
		})
	}

	// 在宽限期 160ms 内触发优雅退出：已溢写及内存未写完批次应被安全转存至 Pebble KV 后迅速返回。
	shutdownStart := time.Now()
	if err := m1.Shutdown(context.Background()); err != nil {
		t.Fatalf("m1.Shutdown failed: %v", err)
	}
	shutdownElapsed := time.Since(shutdownStart)

	if peak := m1.gwLogOverflowPeak.Load(); peak > memLimit {
		t.Fatalf("memory overflow queue peak %d exceeded hard limit %d", peak, memLimit)
	}
	if spilled := m1.gwLogSpilledRows.Load(); spilled == 0 {
		t.Fatalf("expected logs spilled to Pebble KV under slow writes, got spilled=0")
	}
	if dropped := m1.gwLogDroppedRows.Load(); dropped != 0 {
		t.Fatalf("expected zero dropped rows with Pebble KV enabled, got %d", dropped)
	}
	// 退出时间应严格受宽限期控制，不会阻塞等待全部慢写完成。
	if shutdownElapsed > 2*time.Second {
		t.Fatalf("m1.Shutdown took too long (%v), expected bounded graceful exit", shutdownElapsed)
	}

	// 验证退出后仍有未排空批次持久化保存在 Pebble KV 中等待重启续排。
	checkSpill := newPebbleLogSpillQueue(kv)
	if !checkSpill.HasPending() {
		t.Fatalf("expected remaining spilled batches persisted in Pebble KV after bounded shutdown (m1BatchesWritten=%d)", m1BatchesWritten.Load())
	}

	// 模拟应用重启：构造全新网关模块实例 m2，连接同一 Pebble KV 与同一 DuckDB（恢复正常写速）。
	h2 := newStubGatewayHost(false, hub)
	m2 := New()
	if err := m2.Init(h2); err != nil {
		t.Fatalf("m2.Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m2.Shutdown(context.Background())
	})

	// 不发送任何新请求，等待 m2 自动检测并排空上次遗留的 Pebble KV 队列。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sp := m2.currentGatewayLogSpill(); sp != nil && !sp.HasPending() {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if err := m2.Shutdown(context.Background()); err != nil {
		t.Fatalf("m2.Shutdown failed: %v", err)
	}

	if sp := newPebbleLogSpillQueue(kv); sp.HasPending() {
		t.Fatalf("expected Pebble KV spill queue completely drained after restart, remaining batches=%d", sp.PendingBatches())
	}
	if m2.gwLogRecoveredRows.Load() == 0 {
		t.Fatal("expected m2 to recover spilled rows from Pebble KV on startup")
	}
	if m2.gwLogDroppedRows.Load() != 0 {
		t.Fatalf("expected zero dropped rows in m2, got %d", m2.gwLogDroppedRows.Load())
	}

	// 核验 DuckDB 中总记录数严格等于 500，且每一条 ResponseID 唯一、零丢失、零重复。
	st, err := m2.Store().Stats()
	if err != nil {
		t.Fatalf("Store.Stats failed: %v", err)
	}
	if st.TotalRequests != totalRows {
		t.Fatalf("DuckDB TotalRequests = %d, want %d (lossless)", st.TotalRequests, totalRows)
	}

	persisted, err := m2.Store().RecentLogs(totalRows + 50)
	if err != nil {
		t.Fatalf("Store.RecentLogs failed: %v", err)
	}
	if len(persisted) != totalRows {
		t.Fatalf("DuckDB RecentLogs count = %d, want %d", len(persisted), totalRows)
	}
	seen := make(map[string]int, totalRows)
	for _, r := range persisted {
		seen[r.ResponseID]++
	}
	if len(seen) != totalRows {
		t.Fatalf("unique ResponseID count = %d, want %d", len(seen), totalRows)
	}
	for i := 0; i < totalRows; i++ {
		id := fmt.Sprintf("resp-%04d", i)
		if seen[id] != 1 {
			t.Fatalf("ResponseID %s count = %d, want 1", id, seen[id])
		}
	}
}

type failingSpillBackend struct {
	gwLogSpillBackend
}

func (failingSpillBackend) EnqueueBatch([]model.GatewayLogRow) error {
	return errors.New("mock spill failed")
}

func (failingSpillBackend) HasPending() bool {
	return false
}

func TestGatewayLogRestartReplayIdempotentNoDoubleCount(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{
		AppVersion: "1",
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	kv, err := storage.OpenKV(t.TempDir())
	if err != nil {
		_ = hub.Close()
		t.Fatalf("OpenKV failed: %v", err)
	}
	hub.KV = kv
	t.Cleanup(func() { _ = hub.Close() })

	q := newPebbleLogSpillQueue(kv)
	if err := q.EnqueueBatch([]model.GatewayLogRow{{
		Timestamp:     time.Now().UnixMilli(),
		ResponseID:    "one-request",
		AgentID:       "claude",
		RequestModel:  "claude-sonnet-4-6",
		UpstreamModel: "claude-sonnet-4-6",
		StatusCode:    200,
		LatencyMs:     45,
		InputTokens:   11,
		OutputTokens:  7,
	}}); err != nil {
		t.Fatalf("EnqueueBatch failed: %v", err)
	}

	_, rows, ok, err := q.PeekOldest()
	if err != nil || !ok || len(rows) != 1 {
		t.Fatalf("PeekOldest = (len=%d ok=%v err=%v), want 1 row", len(rows), ok, err)
	}
	if rows[0].EventID == "" {
		t.Fatal("expected Pebble spill EnqueueBatch to assign and persist non-empty EventID")
	}

	// 模拟 DuckDB 已提交但尚未执行 Pebble AckOldest 即进程崩溃。
	if err := gateway.OpenStore(hub).AppendLogsBatch(rows); err != nil {
		t.Fatalf("AppendLogsBatch failed: %v", err)
	}

	// 重启全新模块实例，保留同一 DuckDB 与 Pebble KV，触发启动自动续排。
	m := New()
	if err := m.Init(newStubGatewayHost(false, hub)); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	if sp := newPebbleLogSpillQueue(kv); sp.HasPending() {
		t.Fatalf("expected Pebble spill queue drained after idempotent replay, pending=%d", sp.PendingBatches())
	}

	stats, err := m.Store().Stats()
	if err != nil {
		t.Fatalf("Store.Stats failed: %v", err)
	}
	if stats.TotalRequests != 1 || stats.TotalInputTokens != 11 || stats.TotalOutputTokens != 7 {
		t.Fatalf("duplicate accounting after restart replay: stats=%+v, want requests=1 input=11 output=7", stats)
	}

	byAgent, err := m.Store().BreakdownByAgent(8)
	if err != nil {
		t.Fatalf("BreakdownByAgent failed: %v", err)
	}
	if len(byAgent) != 1 || byAgent[0].Key != "claude" || byAgent[0].Requests != 1 || byAgent[0].InputTokens != 11 {
		t.Fatalf("unexpected BreakdownByAgent after replay: %+v", byAgent)
	}

	buckets, err := m.Store().HourlyBuckets(24)
	if err != nil {
		t.Fatalf("HourlyBuckets failed: %v", err)
	}
	var bucketReqs, bucketIn int64
	for _, b := range buckets {
		bucketReqs += b.Requests
		bucketIn += b.InputTokens
	}
	if bucketReqs != 1 || bucketIn != 11 {
		t.Fatalf("unexpected HourlyBuckets totals after replay: reqs=%d input=%d", bucketReqs, bucketIn)
	}

	recent, err := m.Store().RecentLogs(10)
	if err != nil {
		t.Fatalf("RecentLogs failed: %v", err)
	}
	if len(recent) != 1 {
		t.Fatalf("RecentLogs count = %d, want 1", len(recent))
	}
}

func TestGatewayLogDoubleWriteFailureNeverSilentlyDrops(t *testing.T) {
	t.Run("ShutdownAccountsUndeliverableOverflow", func(t *testing.T) {
		m := New()
		m.gwLogSpillOverride = failingSpillBackend{}
		called := make(chan struct{}, 2)
		m.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
			called <- struct{}{}
			return errors.New("mock batch failed")
		}
		m.startGatewayLogWorker()
		m.gwLogMu.Lock()
		m.gwLogOverflow = []model.GatewayLogRow{{ResponseID: "missing"}}
		m.gwLogMu.Unlock()
		m.gwLogWake <- struct{}{}
		select {
		case <-called:
		case <-time.After(time.Second):
			t.Fatal("worker did not attempt overflow write")
		}
		m.stopAndDrainGatewayLogWorker()

		if dropped := m.gwLogDroppedRows.Load(); dropped != 1 {
			t.Fatalf("expected gwLogDroppedRows == 1 on double write failure, got %d (spilled=%d retries=%d)", dropped, m.gwLogSpilledRows.Load(), len(called))
		}
		if spilled := m.gwLogSpilledRows.Load(); spilled != 0 {
			t.Fatalf("expected gwLogSpilledRows == 0 with broken spill, got %d", spilled)
		}
		if len(called) == 0 {
			t.Fatal("expected failed overflow row to be requeued and retried during shutdown")
		}
	})

	t.Run("TransientDoubleFailureRecoversOnBackoffRetry", func(t *testing.T) {
		hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{AppVersion: "1", InMemory: true})
		if err != nil {
			t.Fatalf("OpenHub failed: %v", err)
		}
		t.Cleanup(func() { _ = hub.Close() })

		m := New()
		m.gwLogSpillOverride = failingSpillBackend{}
		m.gwLogRetryBaseBackoff = 15 * time.Millisecond
		var attempts atomic.Int32
		m.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
			if attempts.Add(1) <= 2 {
				return errors.New("transient duckdb error")
			}
			return m.Store().AppendLogsBatch(rows)
		}
		if err := m.Init(newStubGatewayHost(false, hub)); err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

		m.enqueueGatewayLog(model.GatewayLogRow{
			Timestamp:   time.Now().UnixMilli(),
			ResponseID:  "retry-ok",
			AgentID:     "claude",
			StatusCode:  200,
			InputTokens: 25,
		})

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			st, serr := m.Store().Stats()
			if serr == nil && st.TotalRequests == 1 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if err := m.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
		if attempts.Load() < 3 {
			t.Fatalf("expected at least 3 write attempts, got %d", attempts.Load())
		}
		if dropped := m.gwLogDroppedRows.Load(); dropped != 0 {
			t.Fatalf("expected 0 dropped rows after transient recovery, got %d", dropped)
		}
		st, err := m.Store().Stats()
		if err != nil {
			t.Fatalf("Store.Stats failed: %v", err)
		}
		if st.TotalRequests != 1 || st.TotalInputTokens != 25 {
			t.Fatalf("expected 1 persisted row with 25 input tokens, got %+v", st)
		}
	})

	t.Run("OverflowLimitExcessAccountedImmediately", func(t *testing.T) {
		m := New()
		m.gwLogSpillOverride = failingSpillBackend{}
		m.gwLogOverflowLimit = 3
		m.gwLogRetryBaseBackoff = 500 * time.Millisecond
		firstAttempt := make(chan struct{}, 4)
		m.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
			select {
			case firstAttempt <- struct{}{}:
			default:
			}
			return errors.New("duckdb unavailable")
		}
		m.startGatewayLogWorker()

		// 放入 5 条溢出记录：首次取出全部 5 条写盘失败、Pebble 也失败后，受 limit=3 约束仅保留 3 条，超限 2 条必须立刻计入 gwLogDroppedRows。
		m.gwLogMu.Lock()
		for i := 0; i < 5; i++ {
			m.gwLogOverflow = append(m.gwLogOverflow, model.GatewayLogRow{ResponseID: fmt.Sprintf("ov-%d", i)})
		}
		m.gwLogMu.Unlock()
		m.gwLogWake <- struct{}{}

		select {
		case <-firstAttempt:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for overflow write attempt")
		}

		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if m.gwLogDroppedRows.Load() >= 2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := m.gwLogDroppedRows.Load(); got != 2 {
			t.Fatalf("expected 2 excess rows immediately dropped when exceeding limit=3, got %d", got)
		}
		if peak := m.gwLogOverflowPeak.Load(); peak > 3 {
			t.Fatalf("expected overflow peak <= 3 after requeue, got %d", peak)
		}

		m.stopAndDrainGatewayLogWorker()
		if got := m.gwLogDroppedRows.Load(); got != 5 {
			t.Fatalf("expected all 5 undeliverable rows accounted as dropped after shutdown, got %d", got)
		}
	})

	t.Run("PersistentDoubleFailureStopsAfterBoundedRetries", func(t *testing.T) {
		m := New()
		m.gwLogSpillOverride = failingSpillBackend{}
		m.gwLogRetryBaseBackoff = 10 * time.Millisecond
		var attempts atomic.Int32
		m.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
			attempts.Add(1)
			return errors.New("permanent duckdb failure")
		}
		m.startGatewayLogWorker()
		t.Cleanup(func() { m.stopAndDrainGatewayLogWorker() })

		m.enqueueGatewayLog(model.GatewayLogRow{ResponseID: "perm-1"})
		m.enqueueGatewayLog(model.GatewayLogRow{ResponseID: "perm-2"})

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if m.gwLogDroppedRows.Load() == 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if got := m.gwLogDroppedRows.Load(); got != 2 {
			t.Fatalf("expected 2 dropped rows after exhausting bounded retries, got %d (attempts=%d)", got, attempts.Load())
		}
		if got := attempts.Load(); got != gwLogMaxDoubleWriteRetries {
			t.Fatalf("expected exactly %d bounded retry attempts, got %d", gwLogMaxDoubleWriteRetries, got)
		}
	})
}

func TestGatewayLogShutdownHardDeadlineRescuesInFlight(t *testing.T) {
	t.Run("BoundedExitWithoutSpillStore", func(t *testing.T) {
		m := New()
		m.gwLogDrainTimeout = 40 * time.Millisecond
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		m.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
			close(started)
			select {
			case <-release:
			case <-time.After(520 * time.Millisecond):
			}
			return nil
		}
		m.startGatewayLogWorker()
		m.enqueueGatewayLog(model.GatewayLogRow{ResponseID: "one"})

		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("worker did not start blocked write")
		}

		start := time.Now()
		m.stopAndDrainGatewayLogWorker()
		elapsed := time.Since(start)

		if elapsed > 150*time.Millisecond {
			t.Fatalf("40ms hard drain deadline exceeded: actual=%v", elapsed)
		}
		if dropped := m.gwLogDroppedRows.Load(); dropped != 1 {
			t.Fatalf("expected 1 in-flight row accounted as dropped without Pebble KV, got %d", dropped)
		}
	})

	t.Run("BoundedExitWithPebbleSpillLosslessAndIdempotent", func(t *testing.T) {
		hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{AppVersion: "1", InMemory: true})
		if err != nil {
			t.Fatalf("OpenHub failed: %v", err)
		}
		kv, err := storage.OpenKV(t.TempDir())
		if err != nil {
			_ = hub.Close()
			t.Fatalf("OpenKV failed: %v", err)
		}
		hub.KV = kv
		t.Cleanup(func() { _ = hub.Close() })

		m1 := New()
		m1.gwLogDrainTimeout = 40 * time.Millisecond
		started := make(chan struct{})
		allowFinish := make(chan struct{})
		writeDone := make(chan struct{})
		var firstCall atomic.Bool
		m1.gwLogWriteBatchFn = func(rows []model.GatewayLogRow) error {
			if firstCall.CompareAndSwap(false, true) {
				close(started)
				<-allowFinish
				err := m1.Store().AppendLogsBatch(rows)
				close(writeDone)
				return err
			}
			return m1.Store().AppendLogsBatch(rows)
		}
		if err := m1.Init(newStubGatewayHost(false, hub)); err != nil {
			t.Fatalf("m1.Init failed: %v", err)
		}

		baseTs := time.Now().UnixMilli()
		m1.enqueueGatewayLog(model.GatewayLogRow{
			Timestamp:    baseTs,
			ResponseID:   "in-flight-1",
			AgentID:      "claude",
			RequestModel: "claude-sonnet-4-6",
			StatusCode:   200,
			InputTokens:  33,
		})
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("m1 worker did not enter slow write")
		}

		// 在慢写阻塞期间继续入队 2 条记录，验证退出超时时连同在途批次一并抢救到 Pebble KV。
		m1.enqueueGatewayLog(model.GatewayLogRow{
			Timestamp:    baseTs + 10,
			ResponseID:   "queued-2",
			AgentID:      "claude",
			RequestModel: "claude-sonnet-4-6",
			StatusCode:   200,
			InputTokens:  33,
		})
		m1.enqueueGatewayLog(model.GatewayLogRow{
			Timestamp:    baseTs + 20,
			ResponseID:   "queued-3",
			AgentID:      "claude",
			RequestModel: "claude-sonnet-4-6",
			StatusCode:   200,
			InputTokens:  33,
		})

		if pending := newPebbleLogSpillQueue(kv).PendingBatches(); pending != 3 {
			close(allowFinish)
			t.Fatalf("expected all accepted logs journaled before shutdown, got %d", pending)
		}
		start := time.Now()
		if err := m1.Shutdown(context.Background()); err != nil {
			t.Fatalf("m1.Shutdown failed: %v", err)
		}
		elapsed := time.Since(start)
		if elapsed > 150*time.Millisecond {
			close(allowFinish)
			t.Fatalf("40ms hard drain deadline exceeded with Pebble KV: actual=%v", elapsed)
		}
		if dropped := m1.gwLogDroppedRows.Load(); dropped != 0 {
			close(allowFinish)
			t.Fatalf("expected 0 dropped rows with Pebble KV rescue, got %d", dropped)
		}
		if spilled := m1.gwLogSpilledRows.Load(); spilled != 3 {
			close(allowFinish)
			t.Fatalf("expected 3 rescued rows spilled to Pebble KV (1 in-flight + 2 queued), got %d", spilled)
		}

		// 模拟最坏竞态：后台慢写协程在退出瞬间刚好把在途批次提交进 DuckDB，随后重启新实例续排 Pebble KV。
		close(allowFinish)
		select {
		case <-writeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("stranded slow write did not finish")
		}

		m2 := New()
		if err := m2.Init(newStubGatewayHost(false, hub)); err != nil {
			t.Fatalf("m2.Init failed: %v", err)
		}
		if err := m2.Shutdown(context.Background()); err != nil {
			t.Fatalf("m2.Shutdown failed: %v", err)
		}

		if sp := newPebbleLogSpillQueue(kv); sp.HasPending() {
			t.Fatalf("expected Pebble spill queue empty after restart, pending=%d", sp.PendingBatches())
		}
		st, err := m2.Store().Stats()
		if err != nil {
			t.Fatalf("Store.Stats failed: %v", err)
		}
		if st.TotalRequests != 3 || st.TotalInputTokens != 99 {
			t.Fatalf("expected strictly 3 requests / 99 input tokens (zero loss, zero duplicate), got %+v", st)
		}
		recent, err := m2.Store().RecentLogs(10)
		if err != nil {
			t.Fatalf("RecentLogs failed: %v", err)
		}
		seen := make(map[string]int, len(recent))
		for _, r := range recent {
			seen[r.ResponseID]++
		}
		for _, id := range []string{"in-flight-1", "queued-2", "queued-3"} {
			if seen[id] != 1 {
				t.Fatalf("ResponseID %q count = %d, want 1 (all=%v)", id, seen[id], seen)
			}
		}
	})
}

func TestGatewayLogWorkerZeroIdleWakeupsAndThrottledStatsFlush(t *testing.T) {
	hub, err := storage.OpenHub(appcfg.DataLayout{}, storage.HubOptions{
		AppVersion: "1",
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub(InMemory) failed: %v", err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	var uiMu sync.Mutex
	h := newStubGatewayHost(false, hub)
	h.onUpdateUI = func(fn func()) {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	}
	m := New()
	readStats := func() model.GatewayStatsSummary {
		uiMu.Lock()
		defer uiMu.Unlock()
		return m.gatewayStats
	}
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	// 1. 完全空闲 2 秒（大于默认 1500ms 统计节流周期）：唤醒次数与统计定时器触发次数必须严格为 0。
	time.Sleep(2 * time.Second)
	if wakeups := m.gwLogWorkerWakeups.Load(); wakeups != 0 {
		t.Fatalf("expected 0 worker wakeups during 2s idle, got %d", wakeups)
	}
	if fires := m.gwLogStatsTimerFires.Load(); fires != 0 {
		t.Fatalf("expected 0 stats timer fires during 2s idle, got %d", fires)
	}

	// 2. 第 1 条请求落盘后首次统计立即刷新（无需等待 1500ms 定时器）。
	baseTs := time.Now().UnixMilli()
	m.enqueueGatewayLog(model.GatewayLogRow{
		Timestamp:   baseTs,
		ResponseID:  "idle-req-1",
		AgentID:     "claude",
		StatusCode:  200,
		InputTokens: 10,
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if readStats().TotalRequests == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := readStats().TotalRequests; got != 1 {
		t.Fatalf("expected immediate first stats flush to TotalRequests=1, got %d", got)
	}

	// 3. 在 1500ms 节流窗口内紧接着发送第 2 条请求：落盘后先被节流，随后由单次 statsTimer 触发刷新至 2。
	m.enqueueGatewayLog(model.GatewayLogRow{
		Timestamp:   baseTs + 100,
		ResponseID:  "idle-req-2",
		AgentID:     "claude",
		StatusCode:  200,
		InputTokens: 20,
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if readStats().TotalRequests == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got := readStats().TotalRequests; got != 2 {
		t.Fatalf("expected throttled stats timer to flush TotalRequests=2, got %d", got)
	}
	if fires := m.gwLogStatsTimerFires.Load(); fires != 1 {
		t.Fatalf("expected exactly 1 on-demand stats timer fire for throttled refresh, got %d", fires)
	}

	// 4. 统计刷净且队列空闲后再次静置 2 秒：必须立刻撤防停表回到 0 Hz 零唤醒静默态。
	wakeupsAfterFlush := m.gwLogWorkerWakeups.Load()
	firesAfterFlush := m.gwLogStatsTimerFires.Load()
	time.Sleep(2 * time.Second)
	if got := m.gwLogWorkerWakeups.Load(); got != wakeupsAfterFlush {
		t.Fatalf("expected 0 additional worker wakeups during post-flush 2s idle, delta=%d", got-wakeupsAfterFlush)
	}
	if got := m.gwLogStatsTimerFires.Load(); got != firesAfterFlush {
		t.Fatalf("expected 0 additional stats timer fires during post-flush 2s idle, delta=%d", got-firesAfterFlush)
	}
}
