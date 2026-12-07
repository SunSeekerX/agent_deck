package storage

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
)

func TestHubAllFiveTiersAndPreUpgradeBackup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout failed: %v", err)
	}

	hub, err := OpenHub(layout, HubOptions{
		AppVersion:          "1.0.0",
		HotCacheMB:          32,
		MaxBackups:          5,
		EnableZvec:          true,
		BackupBeforeUpgrade: true,
	})
	if err != nil {
		t.Fatalf("OpenHub v1.0.0 failed: %v", err)
	}

	// 1. 验证 Otter v2 + FastCache 热缓存层
	hub.Cache.SetObject("sess:1", "parsed-detail")
	if v, ok := hub.Cache.GetObject("sess:1"); !ok || v != "parsed-detail" {
		t.Fatalf("otter object cache mismatch: %v %v", v, ok)
	}
	hub.Cache.SetBytes("blob:1", []byte("compressed-payload"))
	if b, ok := hub.Cache.GetBytes("blob:1"); !ok || string(b) != "compressed-payload" {
		t.Fatalf("fastcache bytes mismatch: %q %v", string(b), ok)
	}
	if hub.Cache.Stats().HitRatio() < 0.9 {
		t.Fatalf("unexpected hit ratio: %.2f", hub.Cache.Stats().HitRatio())
	}

	// 2. 验证 CockroachDB Pebble v2 + zstd 压缩读写
	bigPayload := []byte(strings.Repeat("AgentDeck Pebble zstd 会话详情压缩缓存测试。", 500))
	if err := hub.KV.PutCompressed("sdet", "win:claude:s1", bigPayload); err != nil {
		t.Fatalf("pebble PutCompressed failed: %v", err)
	}
	gotBlob, ok, err := hub.KV.GetCompressed("sdet", "win:claude:s1")
	if err != nil || !ok || string(gotBlob) != string(bigPayload) {
		t.Fatalf("pebble GetCompressed failed: ok=%v err=%v len=%d", ok, err, len(gotBlob))
	}

	// 3. 验证 Turso Rust MVCC 并发写 + 变更日志入库（确认无散落 changelog.jsonl）+ DPAPI OAuth 账号库
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _ = appcfg.AppendChangeLog(root, appcfg.ChangeRecord{
				Category:  "config",
				Action:    "并发保存",
				AgentID:   "claude",
				AgentName: "Claude Code",
				Summary:   "MVCC 并发写入校验",
			})
		}(i)
	}
	wg.Wait()

	logs, err := appcfg.ListChangeLogs(root, 20)
	if err != nil || len(logs) != 6 {
		t.Fatalf("expected 6 change_logs in Turso, got len=%d err=%v", len(logs), err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "logs", "changelog.jsonl")); statErr == nil {
		t.Fatal("expected NO fallback changelog.jsonl when Turso backend is mounted")
	}

	if err := hub.Core.UpsertOAuthAccount(OAuthAccountRow{
		ID:         "acc_1",
		AgentID:    "claude",
		AgentName:  "Claude Code",
		EnvID:      "windows",
		EnvLabel:   "Win 11",
		Provider:   "anthropic",
		Account:    "dev@example.com",
		SavedAt:    time.Now().UTC(),
		LastUsedAt: time.Now().UTC(),
		FilesJSON:  `[{"relKey":"claude_credentials","content":"sk-secret-token-xyz"}]`,
	}); err != nil {
		t.Fatalf("UpsertOAuthAccount failed: %v", err)
	}
	// 确认磁盘列内不是明文 Token
	var rawEnc string
	if err := hub.Core.DB().QueryRow(`SELECT files_enc FROM oauth_accounts WHERE id = 'acc_1'`).Scan(&rawEnc); err != nil {
		t.Fatalf("query raw files_enc failed: %v", err)
	}
	if strings.Contains(rawEnc, "sk-secret-token-xyz") {
		t.Fatalf("expected DPAPI encrypted oauth payload, found plaintext in DB: %s", rawEnc)
	}
	accs, err := hub.Core.ListOAuthAccounts()
	if err != nil || len(accs) != 1 || !strings.Contains(accs[0].FilesJSON, "sk-secret-token-xyz") {
		t.Fatalf("ListOAuthAccounts decrypt mismatch: err=%v accs=%+v", err, accs)
	}

	// 4. 验证 DuckDB 2.0 LTS 网关流水、小时级预聚合、P50/P95 延迟、SSH 监控时序与 ZSTD Parquet 归档
	oldTS := time.Now().Add(-45 * 24 * time.Hour).UnixMilli()
	nowTS := time.Now().UnixMilli()
	for i, lat := range []int64{120, 250, 480, 920} {
		ts := nowTS + int64(i*1000)
		if i == 0 {
			ts = oldTS
		}
		if err := hub.Analytics.AppendGatewayLog(GatewayLogRecord{
			Timestamp:      ts,
			AgentID:        "claude",
			RouteMode:      "routing",
			SourceProtocol: "anthropic_messages",
			TargetProtocol: "openai_responses",
			UpstreamName:   "OpenRouter",
			RequestModel:   "claude-sonnet-4-5",
			UpstreamModel:  "claude-sonnet-4-5",
			StatusCode:     200,
			LatencyMs:      lat,
			InputTokens:    1000,
			OutputTokens:   500,
		}); err != nil {
			t.Fatalf("AppendGatewayLog failed: %v", err)
		}
	}
	gstats, err := hub.Analytics.GatewayStats()
	if err != nil || gstats.TotalRequests != 4 || gstats.TotalInputTokens != 4000 || gstats.P95LatencyMs <= 0 {
		t.Fatalf("unexpected DuckDB gateway stats: err=%v stats=%+v", err, gstats)
	}
	byAgent, err := hub.Analytics.GatewayBreakdownByAgent(5)
	if err != nil || len(byAgent) != 1 || byAgent[0].Key != "claude" {
		t.Fatalf("unexpected agent breakdown: err=%v list=%+v", err, byAgent)
	}
	if err := hub.Analytics.AppendSSHMetric(SSHMetricRecord{
		TimestampMs: oldTS,
		HostID:      "ssh-prod-1",
		CPUPercent:  36.5,
		MemUsedMB:   4096,
		MemTotalMB:  16384,
		Load1:       1.25,
	}); err != nil {
		t.Fatalf("AppendSSHMetric failed: %v", err)
	}
	archRes, err := hub.Analytics.ArchiveColdDataToParquet(30)
	if err != nil || archRes.GatewayRowsArchived != 1 || archRes.SSHRowsArchived != 1 {
		t.Fatalf("unexpected Parquet archive result: err=%v res=%+v", err, archRes)
	}
	pqCnt, err := hub.Analytics.CountArchivedParquetRows("gateway_logs_")
	if err != nil || pqCnt != 1 {
		t.Fatalf("expected 1 archived gateway row in parquet, got %d err=%v", pqCnt, err)
	}

	// 5. 验证 Zvec Proxima + SQLite FTS5 trigram/CJK 2-gram 混合检索（2 字中文、3 字中文子串、英文代码、维度过滤）
	if err := hub.Search.UpsertDoc(SearchDoc{
		Key:        "win:claude:s1",
		DocType:    "session",
		AgentID:    "claude",
		EnvID:      "windows",
		Title:      "排查配置文件占用锁与切号事务",
		Summary:    "使用 Windows Restart Manager 诊断文件锁并安全重试",
		ProjectDir: `D:\code\ssx\agent_deck`,
		Body:       "调用 rstrtmgr.dll 定位占用进程 PID，并在回退前留存不可变 baseline 快照。",
	}); err != nil {
		t.Fatalf("UpsertDoc 1 failed: %v", err)
	}
	if err := hub.Search.UpsertDoc(SearchDoc{
		Key:        "wsl:codex:s2",
		DocType:    "session",
		AgentID:    "codex",
		EnvID:      "wsl:Ubuntu",
		Title:      "DuckDB 列存分析与代理网关路由",
		Summary:    "Anthropic Messages SSE 流式转发与 Token 账单统计",
		ProjectDir: `/home/ssx/agent_deck`,
		Body:       "使用 DuckDB 2.0 LTS 对 gateway_request_logs 按小时预聚合，冷数据自动导出 ZSTD Parquet。",
	}); err != nil {
		t.Fatalf("UpsertDoc 2 failed: %v", err)
	}

	// 2 字中文短词（切号）
	h2, err := hub.Search.Search(HybridQuery{Text: "切号", Limit: 10})
	if err != nil || len(h2) == 0 || h2[0].Key != "win:claude:s1" {
		t.Fatalf("expected 2-char CJK search '切号' -> win:claude:s1, got err=%v hits=%+v", err, h2)
	}
	// 3 字中文子串（文件锁）
	h3, err := hub.Search.Search(HybridQuery{Text: "文件锁", Limit: 10})
	if err != nil || len(h3) == 0 || h3[0].Key != "win:claude:s1" {
		t.Fatalf("expected 3-char CJK trigram search '文件锁' -> win:claude:s1, got err=%v hits=%+v", err, h3)
	}
	// 英文 + 环境前缀过滤（wsl:）
	hwsl, err := hub.Search.Search(HybridQuery{Text: "Parquet", EnvPrefix: "wsl:", Limit: 10})
	if err != nil || len(hwsl) != 1 || hwsl[0].Key != "wsl:codex:s2" {
		t.Fatalf("expected WSL filtered search -> wsl:codex:s2, got err=%v hits=%+v", err, hwsl)
	}

	st := hub.Stats()
	t.Logf("Storage Hub Stats: core=%s (%dB), kv=%dB, analytics=%s (%dB), search=%s (zvec=%v, docs=%d, %dB)",
		st.CoreEngine, st.CoreBytes, st.KVBytes, st.AnalyticsName, st.AnalyticsBytes, st.SearchName, st.ZvecActive, st.IndexedDocs, st.SearchBytes)

	if err := hub.CompactAll(); err != nil {
		t.Fatalf("CompactAll failed: %v", err)
	}
	if err := hub.Close(); err != nil {
		t.Fatalf("Close v1.0.0 hub failed: %v", err)
	}

	// 6. 模拟软件升级至 v1.1.0：验证自动触发升级前全量安全备份 + SHA256 校验通过
	hub2, err := OpenHub(layout, HubOptions{
		AppVersion:          "1.1.0",
		HotCacheMB:          32,
		MaxBackups:          5,
		EnableZvec:          true,
		BackupBeforeUpgrade: true,
	})
	if err != nil {
		t.Fatalf("OpenHub v1.1.0 upgrade failed: %v", err)
	}
	defer hub2.Close()

	if hub2.UpgradedFromVersion() != "1.0.0" || hub2.PreUpgradeBackupID() == "" {
		t.Fatalf("expected automatic pre-upgrade backup from 1.0.0, got from=%q backup=%q", hub2.UpgradedFromVersion(), hub2.PreUpgradeBackupID())
	}
	backups, err := ListBackups(layout.BackupsDir)
	if err != nil || len(backups) == 0 {
		t.Fatalf("expected pre-upgrade backup listed, got err=%v len=%d", err, len(backups))
	}
	if _, err := VerifyBackup(backups[0].DirPath); err != nil {
		t.Fatalf("VerifyBackup SHA256 failed: %v", err)
	}
}

func TestSearchEngineV3CompleteBodyAndMetadataBatchUpdate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	se, err := OpenSearchEngine(filepath.Join(dir, "zvec"), filepath.Join(dir, "fallback_fts.db"), true)
	if err != nil {
		t.Fatalf("OpenSearchEngine failed: %v", err)
	}
	defer se.Close()

	// 模拟 150 条各 ~150KB 含海量重复日志的长会话（总输入 ~22.5MB）
	noise := strings.Repeat("普通控制台输出日志 repeated_log_segment_0123456789 ", 3000)
	docs := make([]SearchDoc, 0, 150)
	for i := 0; i < 150; i++ {
		docs = append(docs, SearchDoc{
			Key:        "win:codex:bulk_" + string(rune('a'+(i%26))) + "_" + time.Duration(i).String(),
			DocType:    "session",
			AgentID:    "codex",
			EnvID:      "windows",
			Title:      "批量会话检索压测标题",
			Summary:    "验证无副本 FTS5 与轻量 Zvec 向量索引",
			ProjectDir: `D:\code\ssx\agent_deck`,
			Body:       "HEAD_ANCHOR_START " + noise + " TAIL_ANCHOR_END_" + time.Duration(i).String(),
		})
	}
	docs[0].Body = "METADATA_PRESERVED_BODY_5511 " + noise
	docs[149].Key = "win:codex:tail_target"
	docs[149].Body = "HEAD_UNIQUE_ALPHA " + noise + " MIDDLE_UNIQUE_BODY_6644 " + noise + " 最终排障定位密钥 TAIL_UNIQUE_OMEGA_7788"

	start := time.Now()
	if err := se.UpsertDocsBatch(docs); err != nil {
		t.Fatalf("UpsertDocsBatch(150) failed: %v", err)
	}
	// 再重复更新 50 条，验证 O(1) rowid 删除无 O(N^2) 扫表退化
	for i := 0; i < 50; i++ {
		docs[i].Summary = "已更新摘要_" + time.Duration(i).String()
		docs[i].Body = ""
		docs[i].PreserveBody = true
	}
	if err := se.UpsertDocsBatch(docs[:50]); err != nil {
		t.Fatalf("UpsertDocsBatch(update 50) failed: %v", err)
	}
	elapsed := time.Since(start)
	diskBytes := se.DiskBytes()
	t.Logf("V3 complete SearchEngine 150 bodies + 50 metadata updates: elapsed=%v, totalDisk=%.2f MB (zvec=%v)",
		elapsed, float64(diskBytes)/(1024*1024), se.ZvecActive())

	if count := se.DocCount(); count != int64(len(docs)) {
		t.Fatalf("metadata updates duplicated documents: got %d want %d", count, len(docs))
	}
	// v4 紧凑索引已移除膨胀的 search_fts_body 正文 trigram 表，仅保留 detail=none 去重正文词项表
	var legacyTable int
	if err := se.ftsDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='search_fts_body'`).Scan(&legacyTable); err != nil || legacyTable != 0 {
		t.Fatalf("expected bloated search_fts_body to be absent in v4 schema, count=%d err=%v", legacyTable, err)
	}
	var bodyRows int
	if err := se.ftsDB.QueryRow(`SELECT COUNT(*) FROM search_fts_body_tokens`).Scan(&bodyRows); err != nil || bodyRows != len(docs) {
		t.Fatalf("body token row count changed during metadata updates: count=%d err=%v", bodyRows, err)
	}
	kept, err := se.Search(HybridQuery{Text: "METADATA_PRESERVED_BODY_5511", Limit: 5})
	if err != nil || len(kept) == 0 || kept[0].Key != docs[0].Key {
		t.Fatalf("metadata update lost body: %+v %v", kept, err)
	}

	// 完整正文的首尾、中段和中文子串均必须可精准命中。
	for _, q := range []string{"HEAD_UNIQUE_ALPHA", "MIDDLE_UNIQUE_BODY_6644", "TAIL_UNIQUE_OMEGA_7788", "排障定位"} {
		hits, err := se.Search(HybridQuery{Text: q, Limit: 5})
		if err != nil || len(hits) == 0 || hits[0].Key != "win:codex:tail_target" {
			t.Fatalf("query %q expected win:codex:tail_target, got err=%v hits=%+v", q, err, hits)
		}
	}

	// 验证 O(1) 删除后不再命中
	if err := se.DeleteDoc("win:codex:tail_target"); err != nil {
		t.Fatalf("DeleteDoc failed: %v", err)
	}
	hits, err := se.Search(HybridQuery{Text: "TAIL_UNIQUE_OMEGA_7788", Limit: 5})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected deleted doc not searchable, got err=%v hits=%+v", err, hits)
	}
}

func TestSearchEngineV4CompactNoiseFilterAndRebuild(t *testing.T) {
	t.Parallel()
	// 1. 校验正文去噪：过滤 SHA256/纯长数字/高熵 base64 噪声，保留真实标识符与驼峰拆分词
	body := strings.Join([]string{
		"a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90", // 64-char sha256 noise
		"1744000000123456789",                      // 19-digit ns timestamp noise
		"aaaaaaaaaaaaaaa",                          // repeated char noise
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9abc12345", // opaque JWT/base64 blob noise
		"RenderAppearanceInline",
		"MIDDLE_TOOL_RESULT_927461",
		"排障定位验证",
	}, " ")
	toks := buildBodySearchTokens(body)
	for _, dropped := range []string{"a1b2c3d4e5f60718293a4b5c", "1744000000123456789", "aaaaaaaaaaaaaaa", "eyjhbgcioijiuzi1niisinr5cci6ikpxvcj9abc12345"} {
		if strings.Contains(toks, dropped) {
			t.Fatalf("expected noise token %q to be filtered out, got %q", dropped, toks)
		}
	}
	for _, kept := range []string{"renderappearanceinline", "appearance", "middle", "927461", "排障", "定位"} {
		if !strings.Contains(toks, kept) {
			t.Fatalf("expected signal token %q to be retained, got %q", kept, toks)
		}
	}

	// 2. 校验旧版 v3 膨胀库自动升级重建与 Hub.RebuildSearchIndex 手动瘦身重建
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16, EnableZvec: false})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	nowMs := time.Now().UTC().UnixMilli()
	if _, err := hub.Core.DB().Exec(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, body_indexed_mtime, body_index_kind, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"win:claude:compact1", "claude", "Claude Code", "windows", "Windows", "compact1",
		"CompactRebuildTitle", "Verify search rebuild reclaims space", `D:\repo\demo`,
		"claude-sonnet", nowMs-1000, nowMs, 2, 100, 50, "", 0, 0, nowMs, "complete", "", "claude_jsonl",
	); err != nil {
		t.Fatal(err)
	}
	// 写入一批可观正文后再手动触发 RebuildSearchIndex
	var bigDocs []SearchDoc
	for i := 0; i < 40; i++ {
		bigDocs = append(bigDocs, SearchDoc{
			Key:   "win:claude:temp_" + time.Duration(i).String(),
			Title: "Temp Session",
			Body:  strings.Repeat("alpha beta gamma delta epsilon zeta eta theta iota kappa ", 100),
		})
	}
	if err := hub.Search.UpsertDocsBatch(bigDocs); err != nil {
		t.Fatal(err)
	}
	before, after, err := hub.RebuildSearchIndex()
	if err != nil {
		t.Fatalf("RebuildSearchIndex failed: %v", err)
	}
	if before <= 0 || after <= 0 {
		t.Fatalf("expected non-zero disk stats: before=%d after=%d", before, after)
	}
	// CoreDB 正文索引标记已清零，同时元数据已即时回填可搜
	var indexedMtime int64
	if err := hub.Core.DB().QueryRow(`SELECT body_indexed_mtime FROM sessions_meta WHERE session_key = ?`, "win:claude:compact1").Scan(&indexedMtime); err != nil || indexedMtime != 0 {
		t.Fatalf("expected body_indexed_mtime reset to 0, got %d err=%v", indexedMtime, err)
	}
	hits, err := hub.Search.Search(HybridQuery{Text: "CompactRebuildTitle", Limit: 5})
	if err != nil || len(hits) == 0 || hits[0].Key != "win:claude:compact1" {
		t.Fatalf("expected metadata backfilled immediately after rebuild, got hits=%+v err=%v", hits, err)
	}
}

func TestHubSharedReadOnlyConcurrentWithActiveReadWriteHub(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout failed: %v", err)
	}

	// 1. 打开完整可读写主 Hub（模拟运行中的桌面实例，持有 Pebble + DuckDB + CoreDB + FTS5/Zvec 全部锁）
	rwHub, err := OpenHub(layout, HubOptions{
		AppVersion:          "1",
		HotCacheMB:          16,
		MaxBackups:          5,
		EnableZvec:          true,
		BackupBeforeUpgrade: false,
	})
	if err != nil {
		t.Fatalf("OpenHub read-write failed: %v", err)
	}
	defer func() { _ = rwHub.Close() }()

	// 写入一条会话元数据和一条可检索文档，不关闭 rwHub
	nowMs := time.Now().UTC().UnixMilli()
	if _, err := rwHub.Core.DB().Exec(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"windows:claude:shared_ro_sess_1", "claude", "Claude Code", "windows", "Win 11", "shared_ro_sess_1",
		"Shared Stdio MCP Concurrent Read", "Verify SharedReadOnly hub coexists with running GUI hub",
		`D:\code\ssx\agent_deck`, "claude-sonnet-4-5", nowMs-60000, nowMs,
		4, 1200, 800, "", 0, 0, "", "claude_jsonl",
	); err != nil {
		t.Fatalf("insert test session into rwHub failed: %v", err)
	}
	if err := rwHub.Search.UpsertDoc(SearchDoc{
		Key:        "windows:claude:shared_ro_sess_1",
		DocType:    "session",
		AgentID:    "claude",
		EnvID:      "windows",
		Title:      "Shared Stdio MCP Concurrent Read",
		Summary:    "Concurrent read-only FTS5 retrieval without Pebble or DuckDB lock conflict",
		ProjectDir: `D:\code\ssx\agent_deck`,
		Body:       "UNIQUE_SHARED_RO_TOKEN_9481 共享只读检索测试",
	}); err != nil {
		t.Fatalf("UpsertDoc into rwHub failed: %v", err)
	}

	// 2. 不关闭 rwHub 且不手动调用 Checkpoint，同时并发打开 2 个 SharedReadOnly Hub，验证零排他锁冲突且均可查到最新 MVCC 提交数据
	const readers = 2
	roHubs := make([]*Hub, readers)
	roErrs := make([]error, readers)
	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			roHubs[idx], roErrs[idx] = OpenHub(layout, HubOptions{
				AppVersion:     "1",
				HotCacheMB:     8,
				EnableZvec:     false,
				SharedReadOnly: true,
			})
		}(i)
	}
	wg.Wait()

	for i, roErr := range roErrs {
		if roErr != nil {
			t.Fatalf("SharedReadOnly OpenHub[%d] failed while rwHub is open: %v", i, roErr)
		}
		ro := roHubs[i]
		if !ro.ReadOnly() || ro.KV != nil || ro.Analytics != nil || ro.Core == nil || ro.Search == nil {
			t.Fatalf("SharedReadOnly hub[%d] unexpected state: ro=%v kv=%v analytics=%v core=%v search=%v",
				i, ro.ReadOnly(), ro.KV, ro.Analytics, ro.Core, ro.Search)
		}
		if ro.Search.ZvecActive() {
			t.Fatalf("SharedReadOnly hub[%d] must skip Zvec exclusive lock", i)
		}
		t.Logf("SharedReadOnly hub[%d] CoreEngine=%s", i, ro.Core.EngineName())

		// 验证可读取 CoreDB 中刚刚写入的会话记录
		var gotTitle string
		if err := ro.Core.DB().QueryRow(`SELECT title FROM sessions_meta WHERE session_key = ?`, "windows:claude:shared_ro_sess_1").Scan(&gotTitle); err != nil || gotTitle != "Shared Stdio MCP Concurrent Read" {
			t.Fatalf("SharedReadOnly hub[%d] failed to query sessions_meta: title=%q err=%v", i, gotTitle, err)
		}

		// 验证可检索 FTS5 中刚刚写入的文档及元数据
		hits, err := ro.Search.Search(HybridQuery{Text: "UNIQUE_SHARED_RO_TOKEN_9481", Limit: 5})
		if err != nil || len(hits) == 0 || hits[0].Key != "windows:claude:shared_ro_sess_1" {
			t.Fatalf("SharedReadOnly hub[%d] search mismatch: hits=%+v err=%v", i, hits, err)
		}
		metaMap, err := ro.Search.GetDocsMeta([]string{hits[0].Key})
		if err != nil || metaMap[hits[0].Key].Title != "Shared Stdio MCP Concurrent Read" {
			t.Fatalf("SharedReadOnly hub[%d] GetDocsMeta mismatch: map=%+v err=%v", i, metaMap, err)
		}

		// 验证只读模式拒绝写操作
		if err := ro.Search.UpsertDoc(SearchDoc{Key: "deny_write", Title: "nope"}); err == nil {
			t.Fatalf("SharedReadOnly hub[%d] should refuse search writes", i)
		}
	}

	// 关闭全部只读 Hub 不得注销 rwHub 的 ChangeLogBackend 或影响 rwHub 正常运行
	for i, ro := range roHubs {
		if err := ro.Close(); err != nil {
			t.Fatalf("SharedReadOnly hub[%d] Close failed: %v", i, err)
		}
	}
	if _, err := appcfg.AppendChangeLog(root, appcfg.ChangeRecord{
		Category: "test",
		Action:   "after_ro_close",
		Summary:  "rwHub remains healthy after read-only hubs close",
	}); err != nil {
		t.Fatalf("AppendChangeLog on rwHub failed after closing ro hubs: %v", err)
	}
}

func TestHubSharedReadOnlyOnEmptyDirectoryDegradesSafely(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout failed: %v", err)
	}

	ro, err := OpenHub(layout, HubOptions{
		AppVersion:     "1",
		HotCacheMB:     8,
		SharedReadOnly: true,
	})
	if err != nil {
		t.Fatalf("SharedReadOnly OpenHub on empty directory failed: %v", err)
	}
	defer func() { _ = ro.Close() }()

	if _, statErr := os.Stat(layout.MetaFile); !os.IsNotExist(statErr) {
		t.Fatalf("SharedReadOnly should not create meta.json on empty directory")
	}
	var cnt int
	if err := ro.Core.DB().QueryRow(`SELECT COUNT(*) FROM sessions_meta`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected 0 sessions on empty read-only hub, got cnt=%d err=%v", cnt, err)
	}
	hits, err := ro.Search.Search(HybridQuery{Text: "anything", Limit: 5})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected empty search hits on empty read-only hub, got hits=%+v err=%v", hits, err)
	}
}

func TestCoreDBCrossProcessReaderHelper(t *testing.T) {
	dataDir := strings.TrimSpace(os.Getenv("AGENT_DECK_TEST_MVCC_DATADIR"))
	wantKey := strings.TrimSpace(os.Getenv("AGENT_DECK_TEST_MVCC_KEY"))
	if dataDir == "" || wantKey == "" {
		t.Skip("helper subprocess only")
	}
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	// 1. 验证直接 OpenCoreDBReadOnly 在父进程持有未刷盘 Turso MVCC 锁时绝不静默回退到过时 SQLite
	if directRO, derr := OpenCoreDBReadOnly(layout.CoreDBPath); derr == nil {
		isSQLite := directRO.sqliteRO
		_ = directRO.Close()
		if isSQLite {
			t.Fatalf("OpenCoreDBReadOnly silently fell back to plain SQLite while parent held active MVCC lock")
		}
	} else if !errors.Is(derr, ErrCoreDBLockedByMVCC) {
		t.Fatalf("expected ErrCoreDBLockedByMVCC on direct OpenCoreDBReadOnly, got: %v", derr)
	}

	// 2. 验证 OpenHub(SharedReadOnly) 无缝通过实时 SQLite WAL 镜像读取最新会话与 FTS5 索引（无需父进程手动 checkpoint）
	ro, err := OpenHub(layout, HubOptions{
		AppVersion:     "1",
		HotCacheMB:     8,
		EnableZvec:     false,
		SharedReadOnly: true,
	})
	if err != nil {
		t.Fatalf("subprocess OpenHub(SharedReadOnly): %v", err)
	}
	defer func() { _ = ro.Close() }()
	t.Logf("subprocess CoreEngine=%s", ro.Meta.CoreEngine)
	db := ro.SessionsReadDB()
	if db == nil {
		t.Fatalf("subprocess SessionsReadDB is nil")
	}
	var title string
	if err := db.QueryRow(`SELECT title FROM sessions_meta WHERE session_key = ?`, wantKey).Scan(&title); err != nil {
		t.Fatalf("subprocess query %q failed: %v", wantKey, err)
	}
	if title != "Uncheckpointed Cross-Process MVCC Row" {
		t.Fatalf("subprocess got title=%q, want %q", title, "Uncheckpointed Cross-Process MVCC Row")
	}
	hits, err := ro.Search.Search(HybridQuery{Text: "CROSS_PROC_WAL_TOKEN_7721", Limit: 5})
	if err != nil || len(hits) == 0 || hits[0].Key != wantKey {
		t.Fatalf("subprocess FTS search mismatch: hits=%+v err=%v", hits, err)
	}
}

func TestOpenCoreDBReadOnlyCrossProcessMVCC(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	rwHub, err := OpenHub(layout, HubOptions{
		AppVersion: "1",
		HotCacheMB: 16,
		MaxBackups: 3,
		EnableZvec: false,
	})
	if err != nil {
		t.Fatalf("OpenHub rw: %v", err)
	}
	defer func() { _ = rwHub.Close() }()

	nowMs := time.Now().UTC().UnixMilli()
	const key = "windows:claude:cross_proc_mvcc_1"
	if _, err := rwHub.Core.DB().Exec(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		key, "claude", "Claude Code", "windows", "Win 11", "cross_proc_mvcc_1",
		"Uncheckpointed Cross-Process MVCC Row", "no manual checkpoint", `D:\code\ssx\agent_deck`,
		"claude-sonnet-4-5", nowMs-1000, nowMs, 2, 100, 50, "", 0, 0, "", "claude_jsonl",
	); err != nil {
		t.Fatalf("insert row into CoreDB: %v", err)
	}
	// 同步写入标准 SQLite WAL 镜像与 FTS5 索引（模拟 sessions.Store 生产路径），故意不调用 rwHub.Core.Checkpoint()
	if err := rwHub.Search.UpsertSessionsMirrorBatch([]SessionMirrorRow{{
		Key: key, AgentID: "claude", AgentName: "Claude Code", EnvID: "windows", EnvLabel: "Win 11",
		SessionID: "cross_proc_mvcc_1", Title: "Uncheckpointed Cross-Process MVCC Row",
		Summary: "no manual checkpoint", ProjectDir: `D:\code\ssx\agent_deck`, Model: "claude-sonnet-4-5",
		CreatedAt: nowMs - 1000, LastActiveAt: nowMs, MessageCount: 2, TotalInputTokens: 100, TotalOutputTokens: 50, Format: "claude_jsonl",
	}}); err != nil {
		t.Fatalf("UpsertSessionsMirrorBatch: %v", err)
	}
	if err := rwHub.Search.UpsertDoc(SearchDoc{
		Key: key, DocType: "session", AgentID: "claude", EnvID: "windows",
		Title: "Uncheckpointed Cross-Process MVCC Row", Body: "CROSS_PROC_WAL_TOKEN_7721",
	}); err != nil {
		t.Fatalf("UpsertDoc: %v", err)
	}
	logPath, logSize, hasLog := hasUncheckpointedMVCCLog(layout.CoreDBPath)
	t.Logf("parent rwHub MVCCEnabled=%v logPath=%q logSize=%d hasLog=%v", rwHub.Core.MVCCEnabled(), logPath, logSize, hasLog)

	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestCoreDBCrossProcessReaderHelper$")
	cmd.Env = append(os.Environ(),
		"AGENT_DECK_TEST_MVCC_DATADIR="+root,
		"AGENT_DECK_TEST_MVCC_KEY="+key,
	)
	out, err := cmd.CombinedOutput()
	t.Logf("subprocess output:\n%s", string(out))
	if err != nil {
		t.Fatalf("cross-process SharedReadOnly read without checkpoint failed: %v", err)
	}
}

func TestOpenCoreDBReadOnlyRefusesStaleSQLiteFallbackWhenMVCCLogPresent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "core.db")

	// 1. 构造标准 SQLite 文件（模拟旧版或非 MVCC WAL 核心库）
	rawDB, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open sqlite3: %v", err)
	}
	if _, err := rawDB.Exec(`CREATE TABLE sessions_meta (session_key TEXT PRIMARY KEY, title TEXT NOT NULL)`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("create sqlite table: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO sessions_meta (session_key, title) VALUES (?, ?)`, "windows:claude:baseline_sess", "Baseline Session Title"); err != nil {
		_ = rawDB.Close()
		t.Fatalf("insert baseline row: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close sqlite db: %v", err)
	}

	logPath := dbPath + "-log"
	_ = os.Remove(logPath)
	if _, _, hasLog := hasUncheckpointedMVCCLog(dbPath); hasLog {
		t.Fatalf("expected hasUncheckpointedMVCCLog == false when -log does not exist")
	}

	roClean, err := openCoreDBSQLiteReadOnlyFallback(dbPath, errors.New("simulated turso lock"))
	if err != nil {
		t.Fatalf("expected SQLite read-only fallback to succeed without -log, got: %v", err)
	}
	if roClean.EngineName() != "SQLite (Read-Only)" {
		_ = roClean.Close()
		t.Fatalf("expected SQLite (Read-Only) engine name, got %q", roClean.EngineName())
	}
	var gotTitle string
	if err := roClean.DB().QueryRow(`SELECT title FROM sessions_meta WHERE session_key = ?`, "windows:claude:baseline_sess").Scan(&gotTitle); err != nil || gotTitle != "Baseline Session Title" {
		_ = roClean.Close()
		t.Fatalf("expected baseline session from SQLite fallback, got title=%q err=%v", gotTitle, err)
	}
	_ = roClean.Close()

	// 2. 写入非空 core.db-log 模拟未 checkpoint 的 Turso MVCC 事务：必须严格拒绝静默回退 SQLite
	sentinel := []byte("simulated-uncheckpointed-turso-mvcc-log-payload")
	if err := os.WriteFile(logPath, sentinel, 0o600); err != nil {
		t.Fatalf("write simulated -log: %v", err)
	}
	gotLogPath, gotLogSize, hasLog := hasUncheckpointedMVCCLog(dbPath)
	if !hasLog || gotLogPath != logPath || gotLogSize != int64(len(sentinel)) {
		t.Fatalf("hasUncheckpointedMVCCLog mismatch: path=%q size=%d has=%v", gotLogPath, gotLogSize, hasLog)
	}

	if roStale, err := openCoreDBSQLiteReadOnlyFallback(dbPath, errors.New("simulated turso lock")); err == nil {
		_ = roStale.Close()
		t.Fatalf("expected openCoreDBSQLiteReadOnlyFallback to refuse stale SQLite fallback when non-empty -log exists")
	} else if !strings.Contains(err.Error(), "uncheckpointed Turso MVCC log") || !strings.Contains(err.Error(), logPath) {
		t.Fatalf("unexpected error message when refusing stale fallback: %v", err)
	}

	// 同样验证顶层 OpenCoreDBReadOnly 绝不会在非空 -log 存在时静默回退到 sqliteRO
	if roDirect, err := OpenCoreDBReadOnly(dbPath); err == nil {
		isSQLiteRO := roDirect.sqliteRO
		_ = roDirect.Close()
		if isSQLiteRO {
			t.Fatalf("OpenCoreDBReadOnly silently fell back to SQLite while non-empty MVCC -log existed")
		}
	}

	// 3. 将 core.db-log 截断为 0 字节后（等同已 checkpoint 截断）：允许安全回退 SQLite 只读
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		t.Fatalf("truncate -log to 0 bytes: %v", err)
	}
	if _, _, hasLog := hasUncheckpointedMVCCLog(dbPath); hasLog {
		t.Fatalf("expected hasUncheckpointedMVCCLog == false for 0-byte -log")
	}
	roZero, err := openCoreDBSQLiteReadOnlyFallback(dbPath, errors.New("simulated turso lock"))
	if err != nil {
		t.Fatalf("expected SQLite read-only fallback to succeed with 0-byte -log, got: %v", err)
	}
	_ = roZero.Close()
}
