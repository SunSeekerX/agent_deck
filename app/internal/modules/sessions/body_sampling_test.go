package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/env"
)

func TestLargeSessionHeadTailSampling(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge_session.jsonl")

	// 构造含头部锚点、中间海量噪音与 base64 数据、尾部锚点的超大 JSONL 文件
	var sb strings.Builder
	sb.WriteString(`{"type":"user","message":{"role":"user","content":"HEAD_ANCHOR_中文首部关键词排查"}}` + "\n")
	base64Noise := strings.Repeat("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/", 30)
	for i := 0; i < 60; i++ {
		sb.WriteString(`{"type":"assistant","image":"data:image/png;base64,` + base64Noise + `","text":"MIDDLE_FILLER_LINE"}` + "\n")
	}
	sb.WriteString(`{"type":"assistant","message":{"role":"assistant","content":"TAIL_ANCHOR_最终排障定位结论_9988"}}` + "\n")

	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	meta := SessionMeta{
		Key:         "windows:claude:huge1",
		AgentID:     "claude",
		EnvID:       "windows",
		SessionID:   "huge1",
		SourcePath:  path,
		SourceSize:  info.Size(),
		SourceMtime: info.ModTime().UnixMilli(),
	}

	// 使用测试阈值 8KB、首尾各 2KB 验证超大单文件随机采样路径
	outMeta, text, sampled, err := extractSessionBodyForIndexWithThreshold(meta, 8*1024, 2*1024)
	if err != nil {
		t.Fatalf("extractSessionBodyForIndexWithThreshold failed: %v", err)
	}
	if !sampled {
		t.Fatalf("expected sampled=true for file size %d > 8KB", info.Size())
	}
	if !utf8.ValidString(text) {
		t.Fatal("sampled text must be valid UTF-8")
	}
	if !strings.Contains(text, "HEAD_ANCHOR_中文首部关键词排查") {
		t.Fatalf("missing head anchor in sampled text (len=%d)", len(text))
	}
	if !strings.Contains(text, "TAIL_ANCHOR_最终排障定位结论_9988") {
		t.Fatalf("missing tail anchor in sampled text (len=%d)", len(text))
	}
	if strings.Contains(text, "data:image/png;base64") {
		t.Fatal("expected base64 binary blob noise to be filtered out")
	}
	if outMeta.SourceSize != meta.SourceSize || outMeta.SourceMtime != meta.SourceMtime || outMeta.SourcePath != meta.SourcePath {
		t.Fatalf("expected source signature preserved, got %+v", outMeta)
	}
}

func TestTieredBodyIndexStatsAndRecentWindow(t *testing.T) {
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:) failed: %v", err)
	}
	defer store.Close()

	now := time.Now()
	recent1 := now.Add(-2 * time.Hour).UnixMilli()
	recent2 := now.Add(-5 * 24 * time.Hour).UnixMilli()
	old1 := now.Add(-60 * 24 * time.Hour).UnixMilli()

	metas := []SessionMeta{
		{Key: "win:codex:r1", AgentID: "codex", EnvID: "win", SessionID: "r1", Title: "Recent 1", SourcePath: "/tmp/r1.jsonl", SourceSize: 100, SourceMtime: recent1, LastActiveAt: recent1},
		{Key: "win:codex:r2", AgentID: "codex", EnvID: "win", SessionID: "r2", Title: "Recent 2", SourcePath: "/tmp/r2.jsonl", SourceSize: 100, SourceMtime: recent2, LastActiveAt: recent2},
		{Key: "win:codex:old", AgentID: "codex", EnvID: "win", SessionID: "old", Title: "Old 60d", SourcePath: "/tmp/old.jsonl", SourceSize: 100, SourceMtime: old1, LastActiveAt: old1},
	}
	if _, _, err := store.SyncSessionsIncremental(metas); err != nil {
		t.Fatalf("SyncSessionsIncremental failed: %v", err)
	}

	prog, err := store.BodyIndexStats()
	if err != nil || prog.Total != 3 || prog.Indexed != 0 || prog.Pending != 3 {
		t.Fatalf("unexpected initial BodyIndexStats: %+v err=%v", prog, err)
	}

	// 仅查询近 30 天待索引会话：应只返回 2 条，不触碰 60 天前的历史会话
	since30d := now.Add(-30 * 24 * time.Hour).UnixMilli()
	recentBatch, err := store.SessionsNeedingBodyIndexFiltered(10, since30d, nil)
	if err != nil || len(recentBatch) != 2 {
		t.Fatalf("expected 2 recent sessions in 30d window, got len=%d err=%v", len(recentBatch), err)
	}
	for _, m := range recentBatch {
		if m.Key == "win:codex:old" {
			t.Fatal("60d old session should not be returned by 30d recent window query")
		}
	}

	// 批量索引近 30 天的 2 条后，检查进度与剩余历史队列
	if n, err := store.IndexSessionBodiesBatch([]BodyIndexItem{
		{Meta: metas[0], PlainText: "近期会话一正文"},
		{Meta: metas[1], PlainText: "近期会话二正文"},
	}); err != nil || n != 2 {
		t.Fatalf("IndexSessionBodiesBatch failed: n=%d err=%v", n, err)
	}

	prog2, err := store.BodyIndexStats()
	if err != nil || prog2.Total != 3 || prog2.Indexed != 2 || prog2.Pending != 1 {
		t.Fatalf("unexpected post-recent BodyIndexStats: %+v err=%v", prog2, err)
	}

	// 切为全量查询（sinceUnixMs = 0）：精准只剩那 1 条 60 天前的老会话
	fullBatch, err := store.SessionsNeedingBodyIndexFiltered(10, 0, nil)
	if err != nil || len(fullBatch) != 1 || fullBatch[0].Key != "win:codex:old" {
		t.Fatalf("expected only old session remaining in full queue, got %+v err=%v", fullBatch, err)
	}
}

func TestScanCacheHermesMultiSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "state.db")
	meta := SessionMeta{
		Key:         "windows:hermes:h1",
		AgentID:     "hermes",
		EnvID:       "windows",
		SessionID:   "h1",
		Format:      "hermes-sqlite",
		SourcePath:  "sqlite:" + dbPath + ":h1",
		SourceSize:  4096,
		SourceMtime: 1733000000000,
	}
	gotPath := extractMultiSourceFilePath(meta)
	if gotPath != dbPath {
		t.Fatalf("expected hermes multi-source path %q, got %q", dbPath, gotPath)
	}
	sc := newScanCache([]SessionMeta{meta})
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"}
	cached, hit := sc.hitMulti(env, "hermes", dbPath, 4096, 1733000000000)
	if !hit || len(cached) != 1 || cached[0].SessionID != "h1" {
		t.Fatalf("expected hermes cache.hitMulti hit, got hit=%v items=%+v", hit, cached)
	}
}
