package sessions

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/storage"
)

// TestAudit20_13_MissingSearchDBResetsBodyStateAndBackfillsMetadata 验证问题 #13：
// 删除搜索库文件（fallback_fts.db / zvec）后重新打开：
// 1) body_indexed_mtime 自动清零，BodyIndexStats 恢复为 Pending=1（不再卡在 Indexed=1/Pending=0）；
// 2) 未变化会话的元数据索引自动回填，立即可按标题检索命中。
func TestAudit20_13_MissingSearchDBResetsBodyStateAndBackfillsMetadata(t *testing.T) {
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}

	sessPath := filepath.Join(t.TempDir(), "s1.jsonl")
	if err := os.WriteFile(sessPath, []byte(`{"type":"user","message":{"role":"user","content":"BodyNeedleToken_7788"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(sessPath)

	hub1, err := storage.OpenHub(layout, storage.HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub #1 failed: %v", err)
	}
	store1 := OpenStoreWithHub(hub1)

	meta := SessionMeta{
		Key:          "windows:claude:lostsearch1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Windows",
		SessionID:    "lostsearch1",
		Title:        "UniqueMetaTitle_Phoenix42",
		Summary:      "Summary about phoenix architecture",
		SourcePath:   sessPath,
		SourceSize:   info.Size(),
		SourceMtime:  info.ModTime().UnixMilli(),
		LastActiveAt: time.Now().UnixMilli(),
	}
	if _, _, err := store1.SyncSessionsIncremental([]SessionMeta{meta}); err != nil {
		t.Fatal(err)
	}
	if _, err := store1.IndexSessionBodiesBatch([]BodyIndexItem{
		{Meta: meta, PlainText: "BodyNeedleToken_7788"},
	}); err != nil {
		t.Fatal(err)
	}
	prog1, err := store1.BodyIndexStats()
	if err != nil || prog1.Indexed != 1 || prog1.Pending != 0 {
		t.Fatalf("expected initial Indexed=1 Pending=0, got %+v err=%v", prog1, err)
	}
	_ = hub1.Close()

	// 模拟搜索库丢失（彻底移除整个 search 目录）
	if err := os.RemoveAll(layout.SearchDir); err != nil {
		t.Fatalf("failed to remove SearchDir: %v", err)
	}

	// 重开中枢与 Store
	hub2, err := storage.OpenHub(layout, storage.HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub #2 failed: %v", err)
	}
	defer hub2.Close()
	store2 := OpenStoreWithHub(hub2)

	// 1. 正文完成标记必须被重置，恢复自动/手动重建队列
	prog2, err := store2.BodyIndexStats()
	if err != nil || prog2.Total != 1 || prog2.Indexed != 0 || prog2.Pending != 1 {
		t.Fatalf("expected body index reset to Indexed=0 Pending=1 after search DB loss, got %+v err=%v", prog2, err)
	}
	pending, err := store2.SessionsNeedingBodyIndex(10)
	if err != nil || len(pending) != 1 || pending[0].Key != meta.Key {
		t.Fatalf("expected lost session re-queued for body indexing, got len=%d err=%v", len(pending), err)
	}

	// 2. 元数据索引必须已自动回填，未变化会话在正文重建前即可按标题检索命中
	hits, err := store2.Search(SearchQuery{Text: "UniqueMetaTitle_Phoenix42"})
	if err != nil || len(hits) != 1 || hits[0].Key != meta.Key {
		t.Fatalf("expected metadata search hit immediately after search DB rebuild, got len=%d err=%v", len(hits), err)
	}
}

// TestAudit20_14_DeleteAndUpdateEvictAllCacheLayers 验证问题 #14：
// 1) 文件变更产生新 @mtime:size 缓存版本时，旧版本从 Pebble 和 Otter/FastCache 自动清退；
// 2) 删除会话时，全部 @mtime:size 版本从 Pebble、Otter 和 FastCache 彻底清除。
func TestAudit20_14_DeleteAndUpdateEvictAllCacheLayers(t *testing.T) {
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := storage.OpenHub(layout, storage.HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub failed: %v", err)
	}
	defer hub.Close()
	store := OpenStoreWithHub(hub)

	metaV1 := SessionMeta{
		Key:         "windows:claude:cache_evict_1",
		AgentID:     "claude",
		EnvID:       "windows",
		SessionID:   "cache_evict_1",
		Title:       "v1",
		SourcePath:  "/tmp/cache_evict_1.jsonl",
		SourceMtime: 1000,
		SourceSize:  120,
	}
	if _, _, err := store.SyncSessionsIncremental([]SessionMeta{metaV1}); err != nil {
		t.Fatal(err)
	}
	store.CacheDetail(SessionDetail{
		Meta:     metaV1,
		Messages: []SessionMessage{{Role: "user", PlainText: "version-1-content"}},
	})

	keyV1 := detailCacheKey(metaV1)
	if _, ok, _ := hub.KV.GetCompressed(detailKVNamespace, keyV1); !ok {
		t.Fatal("expected v1 detail present in Pebble")
	}
	if _, ok := hub.Cache.GetObject("sdet:" + keyV1); !ok {
		t.Fatal("expected v1 detail present in Otter")
	}
	if _, ok := hub.Cache.GetBytes("sdet:" + keyV1); !ok {
		t.Fatal("expected v1 detail present in FastCache")
	}

	// 模拟文件更新到 v2：先同步元数据，旧 v1 缓存版本必须自动清退
	metaV2 := metaV1
	metaV2.SourceMtime = 2000
	metaV2.SourceSize = 260
	if _, _, err := store.SyncSessionsIncremental([]SessionMeta{metaV2}); err != nil {
		t.Fatal(err)
	}
	store.CacheDetail(SessionDetail{
		Meta:     metaV2,
		Messages: []SessionMessage{{Role: "user", PlainText: "version-2-content"}},
	})
	if _, ok, _ := hub.KV.GetCompressed(detailKVNamespace, keyV1); ok {
		t.Fatal("expected stale v1 detail evicted from Pebble after v2 write")
	}
	if _, ok := hub.Cache.GetObject("sdet:" + keyV1); ok {
		t.Fatal("expected stale v1 detail evicted from Otter after v2 write")
	}
	if _, ok := hub.Cache.GetBytes("sdet:" + keyV1); ok {
		t.Fatal("expected stale v1 detail evicted from FastCache after v2 write")
	}

	// 复核缺陷 #14：更新到 v2 后，迟到的旧版 v1 CacheDetail 回填必须被拒绝
	store.CacheDetail(SessionDetail{
		Meta:     metaV1,
		Messages: []SessionMessage{{Role: "user", PlainText: "late-stale-v1"}},
	})
	if _, ok, _ := hub.KV.GetCompressed(detailKVNamespace, keyV1); ok {
		t.Fatal("stale late v1 CacheDetail must NOT revive v1 in Pebble")
	}
	if _, ok := hub.Cache.GetObject("sdet:" + keyV1); ok {
		t.Fatal("stale late v1 CacheDetail must NOT revive v1 in Otter")
	}

	keyV2 := detailCacheKey(metaV2)
	if _, ok, _ := hub.KV.GetCompressed(detailKVNamespace, keyV2); !ok {
		t.Fatal("expected v2 detail present in Pebble")
	}

	// 删除会话后，v2 缓存必须从三层缓存（Pebble + Otter + FastCache）全部清除
	if err := store.DeleteIndexedSession(metaV2.Key); err != nil {
		t.Fatalf("DeleteIndexedSession failed: %v", err)
	}
	if _, ok, _ := hub.KV.GetCompressed(detailKVNamespace, keyV2); ok {
		t.Fatal("expected deleted session detail evicted from Pebble")
	}
	if _, ok := hub.Cache.GetObject("sdet:" + keyV2); ok {
		t.Fatal("expected deleted session detail evicted from Otter")
	}
	if _, ok := hub.Cache.GetBytes("sdet:" + keyV2); ok {
		t.Fatal("expected deleted session detail evicted from FastCache")
	}

	// 复核缺陷 #14：删除完成后，正在加载的异步详情迟到调用 CacheDetail 绝不能把已删会话重新写回缓存
	store.CacheDetail(SessionDetail{
		Meta:     metaV2,
		Messages: []SessionMessage{{Role: "user", PlainText: "late-after-delete"}},
	})
	if _, ok, _ := hub.KV.GetCompressed(detailKVNamespace, keyV2); ok {
		t.Fatal("late CacheDetail after delete MUST NOT write back to Pebble")
	}
	if _, ok := hub.Cache.GetObject("sdet:" + keyV2); ok {
		t.Fatal("late CacheDetail after delete MUST NOT write back to Otter")
	}
	if _, ok := hub.Cache.GetBytes("sdet:" + keyV2); ok {
		t.Fatal("late CacheDetail after delete MUST NOT write back to FastCache")
	}
}

// TestAudit20_16_MultiFileGrokAndSharedAiderSampling 验证问题 #16：
// 1) Grok 多文件会话（小 summary.json + 大 chat_history.jsonl）按 chat_history.jsonl 判定与采样；
// 2) Aider 共享 Markdown 多会话按各会话字节区段独立采样，彻底杜绝跨会话内容串台误命中。
func TestAudit20_16_MultiFileGrokAndSharedAiderSampling(t *testing.T) {
	// 1. Grok 多文件会话
	grokDir := filepath.Join(t.TempDir(), "grok_sess_1")
	if err := os.MkdirAll(grokDir, 0o755); err != nil {
		t.Fatal(err)
	}
	summaryPath := filepath.Join(grokDir, "summary.json")
	if err := os.WriteFile(summaryPath, []byte(`{"id":"grok_sess_1","title":"Big Grok Chat"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var grokSB strings.Builder
	grokSB.WriteString(`{"role":"user","content":"GROK_HEAD_ANCHOR_1122"}` + "\n")
	for i := 0; i < 120; i++ {
		grokSB.WriteString(`{"role":"assistant","content":"GROK_MIDDLE_NOISE_` + strconv.Itoa(i) + ` ` + strings.Repeat("filler ", 20) + `"}` + "\n")
	}
	grokSB.WriteString(`{"role":"assistant","content":"GROK_TAIL_ANCHOR_8899"}` + "\n")
	chatPath := filepath.Join(grokDir, "chat_history.jsonl")
	if err := os.WriteFile(chatPath, []byte(grokSB.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	sumInfo, _ := os.Stat(summaryPath)
	grokMeta := SessionMeta{
		Key:         "windows:grok:grok_sess_1",
		AgentID:     grokAgentID,
		EnvID:       "windows",
		SessionID:   "grok_sess_1",
		Format:      "grok-jsonl",
		SourcePath:  summaryPath,
		SourceSize:  sumInfo.Size(),
		SourceMtime: sumInfo.ModTime().UnixMilli(),
	}
	_, grokText, grokSampled, err := extractSessionBodyForIndexWithThreshold(grokMeta, 4*1024, 1536)
	if err != nil {
		t.Fatalf("Grok sampling failed: %v", err)
	}
	if !grokSampled {
		t.Fatal("expected Grok large chat_history.jsonl to trigger sampling even though summary.json is tiny")
	}
	if !strings.Contains(grokText, "GROK_HEAD_ANCHOR_1122") || !strings.Contains(grokText, "GROK_TAIL_ANCHOR_8899") {
		t.Fatalf("expected Grok sampled text to preserve head & tail anchors, got len=%d", len(grokText))
	}

	// 2. Aider 共享 Markdown 多会话隔离采样
	aiderPath := filepath.Join(t.TempDir(), ".aider.chat.history.md")
	tsA, _ := time.Parse("2006-01-02 15:04:05", "2026-01-01 10:00:00")
	tsB, _ := time.Parse("2006-01-02 15:04:05", "2026-01-02 12:30:00")
	sidA := "aider-" + strconv.FormatInt(tsA.UnixMilli(), 10)
	sidB := "aider-" + strconv.FormatInt(tsB.UnixMilli(), 10)

	var aiderSB strings.Builder
	aiderSB.WriteString("# aider chat started at 2026-01-01 10:00:00\n\n")
	aiderSB.WriteString("#### AIDER_ALPHA_HEAD_SECRET\n\n")
	for i := 0; i < 80; i++ {
		aiderSB.WriteString("alpha middle discussion paragraph " + strconv.Itoa(i) + " " + strings.Repeat("alpha ", 12) + "\n")
	}
	aiderSB.WriteString("AIDER_ALPHA_TAIL_SECRET\n\n")
	aiderSB.WriteString("# aider chat started at 2026-01-02 12:30:00\n\n")
	aiderSB.WriteString("#### AIDER_BETA_HEAD_SECRET\n\n")
	for i := 0; i < 80; i++ {
		aiderSB.WriteString("beta middle discussion paragraph " + strconv.Itoa(i) + " " + strings.Repeat("beta ", 12) + "\n")
	}
	aiderSB.WriteString("AIDER_BETA_TAIL_SECRET\n")

	if err := os.WriteFile(aiderPath, []byte(aiderSB.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	aInfo, _ := os.Stat(aiderPath)

	metaA := SessionMeta{
		Key:         "windows:aider:" + sidA,
		AgentID:     "aider",
		EnvID:       "windows",
		SessionID:   sidA,
		Format:      "aider-md",
		SourcePath:  aiderPath,
		SourceSize:  aInfo.Size(),
		SourceMtime: aInfo.ModTime().UnixMilli(),
	}
	metaB := metaA
	metaB.Key = "windows:aider:" + sidB
	metaB.SessionID = sidB

	_, textA, sampledA, err := extractSessionBodyForIndexWithThreshold(metaA, 4*1024, 1536)
	if err != nil {
		t.Fatalf("Aider session A sampling failed: %v", err)
	}
	if !sampledA {
		t.Fatal("expected large Aider session A section to be sampled")
	}
	if !strings.Contains(textA, "AIDER_ALPHA_HEAD_SECRET") || !strings.Contains(textA, "AIDER_ALPHA_TAIL_SECRET") {
		t.Fatalf("expected Aider session A to contain its own head/tail, got:\n%s", textA)
	}
	if strings.Contains(textA, "AIDER_BETA_HEAD_SECRET") || strings.Contains(textA, "AIDER_BETA_TAIL_SECRET") {
		t.Fatalf("Aider session A leaked content from session B!")
	}

	_, textB, sampledB, err := extractSessionBodyForIndexWithThreshold(metaB, 4*1024, 1536)
	if err != nil {
		t.Fatalf("Aider session B sampling failed: %v", err)
	}
	if !sampledB {
		t.Fatal("expected large Aider session B section to be sampled")
	}
	if !strings.Contains(textB, "AIDER_BETA_HEAD_SECRET") || !strings.Contains(textB, "AIDER_BETA_TAIL_SECRET") {
		t.Fatalf("expected Aider session B to contain its own head/tail, got:\n%s", textB)
	}
	if strings.Contains(textB, "AIDER_ALPHA_HEAD_SECRET") || strings.Contains(textB, "AIDER_ALPHA_TAIL_SECRET") {
		t.Fatalf("Aider session B leaked content from session A!")
	}
}

// TestAudit15_11_OpenCodeSamplingIncludesPartDirectory 验证复核缺陷 #11：
// OpenCode 多文件会话必须把 part/<msgID>/*.json 的正文计入阈值判定并实际采样 part 正文，
// 不能因为 message/<sid> 很小而漏采样，也不能触发采样后只返回元数据而遗漏 part 正文。
func TestAudit15_11_OpenCodeSamplingIncludesPartDirectory(t *testing.T) {
	storageRoot := filepath.Join(t.TempDir(), "storage")
	sid := "ses_oc_large_1"
	sessFile := filepath.Join(storageRoot, "session", "proj1", sid+".json")
	msgDir := filepath.Join(storageRoot, "message", sid)
	partDir1 := filepath.Join(storageRoot, "part", "msg_001")
	partDir2 := filepath.Join(storageRoot, "part", "msg_002")
	for _, d := range []string{filepath.Dir(sessFile), msgDir, partDir1, partDir2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(sessFile, []byte(`{"id":"`+sid+`","title":"OpenCode Large"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// message 文件非常小（<100B），真正的大正文在 part/ 目录中
	if err := os.WriteFile(filepath.Join(msgDir, "001.json"), []byte(`{"id":"msg_001","role":"user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(msgDir, "002.json"), []byte(`{"id":"msg_002","role":"assistant"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bigPart1 := `{"type":"text","text":"OPENCODE_PART_HEAD_ANCHOR ` + strings.Repeat("middle-part-one ", 350) + `"}`
	bigPart2 := `{"type":"text","text":"` + strings.Repeat("middle-part-two ", 350) + ` OPENCODE_PART_TAIL_ANCHOR"}`
	if err := os.WriteFile(filepath.Join(partDir1, "p1.json"), []byte(bigPart1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partDir2, "p2.json"), []byte(bigPart2), 0o600); err != nil {
		t.Fatal(err)
	}

	sInfo, _ := os.Stat(sessFile)
	meta := SessionMeta{
		Key:         "windows:opencode:" + sid,
		AgentID:     opencodeAgentID,
		EnvID:       "windows",
		SessionID:   sid,
		SourcePath:  sessFile,
		SourceSize:  sInfo.Size(),
		SourceMtime: sInfo.ModTime().UnixMilli(),
	}

	_, text, sampled, err := extractSessionBodyForIndexWithThreshold(meta, 4*1024, 2048)
	if err != nil {
		t.Fatalf("OpenCode sampling failed: %v", err)
	}
	if !sampled {
		t.Fatal("expected large part/ files to trigger OpenCode sampling even when message/ files are tiny")
	}
	if !strings.Contains(text, "OPENCODE_PART_HEAD_ANCHOR") || !strings.Contains(text, "OPENCODE_PART_TAIL_ANCHOR") {
		t.Fatalf("expected OpenCode sampled output to contain actual part/ body anchors, got:\n%s", text)
	}
}

// TestAudit15_12_13_AiderNoTruncationOnCompleteSectionAndSinglePassIndexCache 验证复核缺陷 #12 和 #13：
// 1) Aider 共享大文件中未超过阈值的单会话区段返回 sampled=false 时，必须走无截断标准解析（保留 >8192 字节长行末尾关键词）；
// 2) 对同一共享 Aider 文件连续索引多条会话，区段偏移缓存使整份文件仅顺序扫描 1 遍，不再重复读盘 N 遍。
func TestAudit15_12_13_AiderNoTruncationOnCompleteSectionAndSinglePassIndexCache(t *testing.T) {
	aiderPath := filepath.Join(t.TempDir(), ".aider.chat.history.md")
	times := []string{
		"2026-02-01 10:00:00",
		"2026-02-02 10:00:00",
		"2026-02-03 10:00:00",
		"2026-02-04 10:00:00",
	}
	var sids []string
	var sb strings.Builder
	for i, tsStr := range times {
		parsed, _ := time.Parse("2006-01-02 15:04:05", tsStr)
		sids = append(sids, "aider-"+strconv.FormatInt(parsed.UnixMilli(), 10))
		sb.WriteString("# aider chat started at " + tsStr + "\n\n")
		if i == 0 {
			// Session 0 区段总长约 11KB（< 16KB 阈值），但包含一条超过 9500 字节的长行，行尾有唯一关键词
			sb.WriteString("#### long line check\n\n")
			sb.WriteString("LONG_LINE_START " + strings.Repeat("word ", 1950) + "LONG_LINE_END_NEEDLE_9999\n\n")
		} else {
			sb.WriteString("#### session " + strconv.Itoa(i) + "\n\n")
			sb.WriteString(strings.Repeat("session filler line "+strconv.Itoa(i)+" text content\n", 180) + "\n")
		}
	}
	if err := os.WriteFile(aiderPath, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(aiderPath)
	if info.Size() <= 16*1024 {
		t.Fatalf("expected combined Aider file > 16KB, got %d", info.Size())
	}

	aiderSectionFullScanCount.Store(0)
	for i, sid := range sids {
		meta := SessionMeta{
			Key:         "windows:aider:" + sid,
			AgentID:     "aider",
			EnvID:       "windows",
			SessionID:   sid,
			Format:      "aider-md",
			SourcePath:  aiderPath,
			SourceSize:  info.Size(),
			SourceMtime: info.ModTime().UnixMilli(),
		}
		_, text, sampled, err := extractSessionBodyForIndexWithThreshold(meta, 16*1024, 1024)
		if err != nil {
			t.Fatalf("extract Aider session %d failed: %v", i, err)
		}
		if i == 0 {
			if sampled {
				t.Fatal("expected Session 0 (< 16KB) to return sampled=false (complete section)")
			}
			if !strings.Contains(text, "LONG_LINE_END_NEEDLE_9999") {
				t.Fatalf("complete Aider section truncated >8192-byte line and dropped LONG_LINE_END_NEEDLE_9999 (len=%d)", len(text))
			}
		}
	}

	if scans := aiderSectionFullScanCount.Load(); scans != 1 {
		t.Fatalf("expected shared Aider file to be full-scanned only ONCE across 4 sessions, got %d scans", scans)
	}
}
