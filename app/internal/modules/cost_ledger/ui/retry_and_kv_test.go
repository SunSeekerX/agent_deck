package ui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/cockroachdb/pebble/v2"
	"github.com/egoist/mygo/ui"
)

func TestCostLedgerFirstFailureNoInfiniteRetryLoop(t *testing.T) {
	adb, err := storage.OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	// 立即关闭隔离内存库，使首次账本查询必然失败。
	if err := adb.Close(); err != nil {
		t.Fatalf("Close analytics db failed: %v", err)
	}

	h := newStubCostHost(t.TempDir(), false)
	h.hub = &storage.Hub{Analytics: adb}

	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mod.Shutdown(context.Background())
	})

	pal := uikit.PaletteFor(false)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)
		mod.Render(pal)
	}, 1280, 900, ui.TesterOptions{Dark: false})

	// 首次渲染触发第 1 次查询，并等待该失败回调执行完毕。
	tt.Frame()
	h.waitOneUIUpdate(t)

	st := mod.ensureState()
	if st.LoadError == "" {
		t.Fatal("expected non-empty LoadError after closed DB failure")
	}
	if st.LastFailedFingerprint == "" {
		t.Fatal("expected LastFailedFingerprint recorded after failure")
	}
	if got := st.computeAttempts.Load(); got != 1 {
		t.Fatalf("initial computeAttempts = %d, want 1", got)
	}

	// 连续驱动 10 轮回调派发检查 + 无头渲染，绝不能再触发任何自动重试风暴。
	for round := 0; round < 10; round++ {
		tt.Frame()
		select {
		case fn := <-h.updateCh:
			fn()
			t.Fatalf("unexpected auto-retry callback fired on render round %d (attempts=%d)", round+1, st.computeAttempts.Load())
		case <-time.After(15 * time.Millisecond):
		}
	}
	if got := st.computeAttempts.Load(); got != 1 {
		t.Fatalf("computeAttempts after 10 render rounds = %d, want 1 (no retry storm)", got)
	}
	if !tt.HasText(i18n.T("t_cost_load_failed_title")) || !tt.HasText(i18n.T("t_cost_btn_retry")) {
		t.Fatal("expected explicit error card and retry button rendered on failure")
	}

	// 1. 用户显式点击重试按钮 -> 仅触发 1 次新查询（总计第 2 次）。
	if err := tt.Click(i18n.T("t_cost_btn_retry")); err != nil {
		t.Fatalf("click retry button failed: %v", err)
	}
	h.waitOneUIUpdate(t)
	tt.Frame()
	if got := st.computeAttempts.Load(); got != 2 {
		t.Fatalf("computeAttempts after explicit retry = %d, want 2", got)
	}
	for round := 0; round < 3; round++ {
		tt.Frame()
		select {
		case fn := <-h.updateCh:
			fn()
			t.Fatalf("unexpected retry storm after explicit retry round %d", round+1)
		case <-time.After(15 * time.Millisecond):
		}
	}
	if got := st.computeAttempts.Load(); got != 2 {
		t.Fatalf("computeAttempts stabilized = %d, want 2", got)
	}

	// 2. 用户切换筛选条件（如切换数据源页签） -> 仅再触发 1 次查询（总计第 3 次）。
	if err := tt.Click(i18n.T("t_cost_source_sessions")); err != nil {
		t.Fatalf("click source filter chip failed: %v", err)
	}
	h.waitOneUIUpdate(t)
	tt.Frame()
	if got := st.computeAttempts.Load(); got != 3 {
		t.Fatalf("computeAttempts after switching source filter = %d, want 3", got)
	}

	// 3. 恢复健康分析库后点击重试，账本应正常恢复加载并清除错误态。
	healthyADB, err := storage.OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB(healthy) failed: %v", err)
	}
	t.Cleanup(func() { _ = healthyADB.Close() })
	h.hub.Analytics = healthyADB

	mod.RetryLoad()
	h.waitOneUIUpdate(t)
	tt.Frame()
	if st.LoadError != "" || !st.HasSummary {
		t.Fatalf("expected ledger recovered after retry on healthy DB: err=%q hasSummary=%v", st.LoadError, st.HasSummary)
	}
	if got := st.computeAttempts.Load(); got != 4 {
		t.Fatalf("computeAttempts after recovery = %d, want 4", got)
	}
}

type countingSessionDetailReader struct {
	loads atomic.Int64
}

func (r *countingSessionDetailReader) LoadAllSessions() ([]model.SessionMeta, error) { return nil, nil }
func (r *countingSessionDetailReader) Search(model.SearchQuery) ([]model.SearchResult, error) {
	return nil, nil
}
func (r *countingSessionDetailReader) LoadDetail(meta model.SessionMeta) (*model.SessionDetail, error) {
	n := r.loads.Add(1)
	return &model.SessionDetail{
		UsageRecords: []model.ResponseUsage{
			{
				ResponseID:   fmt.Sprintf("resp_%s_%d", meta.Key, n),
				Timestamp:    meta.LastActiveAt,
				Model:        "claude-sonnet-4-6",
				InputTokens:  1000 + n*10,
				OutputTokens: 200 + n,
			},
		},
	}, nil
}

func TestCostLedgerUsagePointsKVInPlaceOverwriteAndLegacyCleanup(t *testing.T) {
	kvDir := t.TempDir()
	kv, err := storage.OpenKV(kvDir)
	if err != nil {
		t.Fatalf("OpenKV failed: %v", err)
	}

	// 预先注入多条旧格式 @mtime:size:v1 与遗留前缀键，验证一次性清理能全部回收。
	legacyKeys := []string{
		"s1@1000:100:v1",
		"s1@2000:200:v1",
		"s2@3000:300:v1",
		"cost_pts:s3@4000:400:v1",
		"legacy_sess@5000:500:v1",
	}
	for _, lk := range legacyKeys {
		if err := kv.PutCompressed(usagePointsKVNamespace, lk, []byte(`[]`)); err != nil {
			_ = kv.Close()
			t.Fatalf("seed legacy key %q failed: %v", lk, err)
		}
	}

	st := &costLedgerUIState{}
	reader := &countingSessionDetailReader{}
	nowMs := time.Now().UnixMilli()

	// 同一会话 s1 连续 20 次变更 mtime 与 size 并落盘 KV。
	for i := int64(1); i <= 20; i++ {
		meta := model.SessionMeta{
			Key:          "s1",
			LastActiveAt: nowMs + i*1000,
			SourceMtime:  1_700_000_000 + i,
			SourceSize:   1024 * i,
		}
		ptsMap := collectSessionUsagePointsCached(context.Background(), reader, kv, st, []model.SessionMeta{meta})
		pts := ptsMap["s1"]
		if len(pts) != 1 || pts[0].InputTokens != 1000+i*10 {
			t.Fatalf("iter %d: unexpected usage points %+v", i, pts)
		}
	}
	if got := reader.loads.Load(); got != 20 {
		_ = kv.Close()
		t.Fatalf("reader.loads = %d, want 20", got)
	}

	// 清空内存二级缓存后用最新 (mtime, size) 再读一次：必须直接命中 Pebble KV 的原地信封而不重读源文件。
	st.usageCacheMu.Lock()
	st.usageCache = nil
	st.usageCacheMu.Unlock()
	latestMeta := model.SessionMeta{
		Key:          "s1",
		LastActiveAt: nowMs + 20*1000,
		SourceMtime:  1_700_000_000 + 20,
		SourceSize:   1024 * 20,
	}
	cachedPtsMap := collectSessionUsagePointsCached(context.Background(), reader, kv, st, []model.SessionMeta{latestMeta})
	if len(cachedPtsMap["s1"]) != 1 || cachedPtsMap["s1"][0].InputTokens != 1200 {
		_ = kv.Close()
		t.Fatalf("expected KV hit on latest mtime/size, got %+v", cachedPtsMap["s1"])
	}
	if got := reader.loads.Load(); got != 20 {
		_ = kv.Close()
		t.Fatalf("expected KV cache hit without extra LoadDetail, loads=%d want 20", got)
	}

	if err := kv.Close(); err != nil {
		t.Fatalf("kv.Close failed: %v", err)
	}

	// 以只读模式直接核验 Pebble 底层物理键：旧格式键 0 残留，s1 严格仅占 1 个键。
	db, err := pebble.Open(kvDir, &pebble.Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("pebble.Open(ReadOnly) failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	prefix := []byte(usagePointsKVNamespace + "\x00")
	upper := []byte(usagePointsKVNamespace + "\x01")
	iter, err := db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upper})
	if err != nil {
		t.Fatalf("db.NewIter failed: %v", err)
	}
	defer func() { _ = iter.Close() }()

	var v2Keys []string
	var legacyRemaining []string
	var hasCleanupMark bool
	for iter.First(); iter.Valid(); iter.Next() {
		rawKey := string(iter.Key())
		k := strings.TrimPrefix(rawKey, usagePointsKVNamespace+"\x00")
		switch {
		case k == usagePointsLegacyCleanupMark:
			hasCleanupMark = true
		case strings.HasPrefix(k, usagePointsKVKeyPrefixV2):
			v2Keys = append(v2Keys, k)
		default:
			legacyRemaining = append(legacyRemaining, k)
		}
	}
	if !hasCleanupMark {
		t.Fatal("expected legacy cleanup marker key persisted in Pebble KV")
	}
	if len(legacyRemaining) != 0 {
		t.Fatalf("expected all legacy keys cleaned, remaining: %v", legacyRemaining)
	}
	if len(v2Keys) != 1 || v2Keys[0] != usagePointKVKey("s1") {
		t.Fatalf("expected exactly 1 in-place v2 key [%q], got %v", usagePointKVKey("s1"), v2Keys)
	}
}
