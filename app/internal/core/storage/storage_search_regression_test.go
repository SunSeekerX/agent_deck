package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

// TestAudit20_01_OnlineBackupWhileDuckDBOpen 验证问题 #1：
// DuckDB 保持打开（Windows 独占文件锁）时调用 hub.CreateBackup("pre_update") 不再报错，
// 备份后 Hub 可继续正常读写 DuckDB，且备份包可完整还原。
func TestAudit20_01_OnlineBackupWhileDuckDBOpen(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatalf("ResolveLayout failed: %v", err)
	}
	hub, err := OpenHub(layout, HubOptions{
		AppVersion: "1.0.0",
		HotCacheMB: 16,
		MaxBackups: 5,
		EnableZvec: false,
	})
	if err != nil {
		t.Fatalf("OpenHub failed: %v", err)
	}
	defer hub.Close()

	if err := hub.Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:       "chg_online_1",
		Category: "config",
		Action:   "save",
		Summary:  "online backup check",
	}, 100); err != nil {
		t.Fatalf("InsertChangeRecord failed: %v", err)
	}
	if err := hub.Analytics.AppendGatewayLog(GatewayLogRecord{
		Timestamp:      time.Now().UnixMilli(),
		AgentID:        "claude",
		RouteMode:      "routing",
		SourceProtocol: "anthropic_messages",
		TargetProtocol: "openai_responses",
		UpstreamName:   "up1",
		RequestModel:   "claude-sonnet",
		UpstreamModel:  "gpt-5",
		StatusCode:     200,
		LatencyMs:      180,
		InputTokens:    120,
		OutputTokens:   60,
	}); err != nil {
		t.Fatalf("AppendGatewayLog failed: %v", err)
	}

	// 核心断言：在 DuckDB 打开且有写入的在线状态下直接执行 CreateBackup 必须成功
	bk, err := hub.CreateBackup("pre_update_to_v1.1.0")
	if err != nil {
		t.Fatalf("online CreateBackup failed while DuckDB open: %v", err)
	}
	if bk.ID == "" || len(bk.Files) == 0 {
		t.Fatalf("expected non-empty backup manifest, got %+v", bk)
	}
	if _, err := VerifyBackup(bk.DirPath); err != nil {
		t.Fatalf("VerifyBackup failed: %v", err)
	}

	// 备份完成后 DuckDB 应无缝重连并可继续写入和查询
	if err := hub.Analytics.AppendGatewayLog(GatewayLogRecord{
		Timestamp:    time.Now().UnixMilli() + 1000,
		AgentID:      "codex",
		StatusCode:   200,
		LatencyMs:    220,
		InputTokens:  50,
		OutputTokens: 30,
	}); err != nil {
		t.Fatalf("AppendGatewayLog after online backup failed: %v", err)
	}
	gs, err := hub.Analytics.GatewayStats()
	if err != nil || gs.TotalRequests != 2 {
		t.Fatalf("expected 2 gateway requests after reopen, got %+v err=%v", gs, err)
	}

	// 验证在线备份还原到全新目录后 Turso 与 DuckDB 均有 1 条记录
	restoreRoot := t.TempDir()
	restoreLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: restoreRoot})
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(restoreLayout, bk.DirPath); err != nil {
		t.Fatalf("RestoreBackupToLayout failed: %v", err)
	}
	rhub, err := OpenHub(restoreLayout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub on restored layout failed: %v", err)
	}
	defer rhub.Close()

	rLogs, err := rhub.Core.ListChangeRecords(10)
	if err != nil || len(rLogs) != 1 || rLogs[0].ID != "chg_online_1" {
		t.Fatalf("restored Turso records mismatch: len=%d err=%v", len(rLogs), err)
	}
	rStats, err := rhub.Analytics.GatewayStats()
	if err != nil || rStats.TotalRequests != 1 {
		t.Fatalf("restored DuckDB stats mismatch: %+v err=%v", rStats, err)
	}
}

// TestHelperAudit20CrashAfterCommit 供 TestAudit20_02 以子进程方式模拟真实崩溃：
// 提交 Turso 与 DuckDB 事务后直接 os.Exit(0)，跳过 Close/CHECKPOINT，真实留下 WAL/恢复日志。
func TestHelperAudit20CrashAfterCommit(t *testing.T) {
	root := os.Getenv("AUDIT20_CRASH_HELPER_ROOT")
	if root == "" {
		return
	}
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		os.Exit(2)
	}
	hub, err := OpenHub(layout, HubOptions{
		AppVersion: "1.0.0",
		HotCacheMB: 16,
		MaxBackups: 5,
	})
	if err != nil {
		os.Exit(3)
	}
	if err := hub.Core.InsertChangeRecord(appcfg.ChangeRecord{
		ID:       "chg_crash_commit_1",
		Category: "config",
		Action:   "commit_before_crash",
		Summary:  "must survive crash pre-upgrade backup",
	}, 100); err != nil {
		os.Exit(4)
	}
	if err := hub.Analytics.AppendGatewayLog(GatewayLogRecord{
		Timestamp:    time.Now().UnixMilli(),
		AgentID:      "claude",
		StatusCode:   200,
		LatencyMs:    345,
		InputTokens:  100,
		OutputTokens: 200,
	}); err != nil {
		os.Exit(5)
	}
	// 模拟进程突然崩溃退出（不执行 Close / CHECKPOINT，由 OS 直接释放文件句柄）
	os.Exit(0)
}

// TestAudit20_02_CrashRecoveryPreUpgradeBackupPreservesCommittedData 验证问题 #2：
// 崩溃留下未 checkpoint 的 Turso/DuckDB 恢复日志后，新版本启动生成的升级前备份必须完整纳入恢复日志，
// 还原到全新目录打开后 Turso 与 DuckDB 的已提交记录均保持为 1（绝不归零）。
func TestAudit20_02_CrashRecoveryPreUpgradeBackupPreservesCommittedData(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperAudit20CrashAfterCommit$")
	cmd.Env = append(os.Environ(), "AUDIT20_CRASH_HELPER_ROOT="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("crash helper failed: %v\noutput: %s", err, string(out))
	}

	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}

	// 新版本 1.1.0 启动，触发数据库打开前的自动升级前备份
	hub, err := OpenHub(layout, HubOptions{
		AppVersion:          "1.1.0",
		HotCacheMB:          16,
		MaxBackups:          5,
		BackupBeforeUpgrade: true,
	})
	if err != nil {
		t.Fatalf("OpenHub v1.1.0 upgrade after crash failed: %v", err)
	}
	bkID := hub.PreUpgradeBackupID()
	if bkID == "" {
		hub.Close()
		t.Fatal("expected non-empty PreUpgradeBackupID after version upgrade")
	}

	origLogs, err := hub.Core.ListChangeRecords(10)
	if err != nil || len(origLogs) != 1 {
		hub.Close()
		t.Fatalf("expected 1 Turso record in upgraded hub, got len=%d err=%v", len(origLogs), err)
	}
	origStats, err := hub.Analytics.GatewayStats()
	if err != nil || origStats.TotalRequests != 1 {
		hub.Close()
		t.Fatalf("expected 1 DuckDB record in upgraded hub, got %+v err=%v", origStats, err)
	}
	_ = hub.Close()

	// 将升级前备份还原到全新目录并重新打开：已提交记录必须完整恢复（Turso=1, DuckDB=1）
	backupDir := filepath.Join(layout.BackupsDir, bkID)
	restoreRoot := t.TempDir()
	restoreLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: restoreRoot})
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(restoreLayout, backupDir); err != nil {
		t.Fatalf("RestoreBackupToLayout failed: %v", err)
	}
	rhub, err := OpenHub(restoreLayout, HubOptions{
		AppVersion: "1.0.0",
		HotCacheMB: 16,
	})
	if err != nil {
		t.Fatalf("OpenHub on crash backup restore failed: %v", err)
	}
	defer rhub.Close()

	restoredLogs, err := rhub.Core.ListChangeRecords(10)
	if err != nil || len(restoredLogs) != 1 || restoredLogs[0].ID != "chg_crash_commit_1" {
		t.Fatalf("crash pre-upgrade backup lost committed Turso data: got len=%d err=%v", len(restoredLogs), err)
	}
	restoredStats, err := rhub.Analytics.GatewayStats()
	if err != nil || restoredStats.TotalRequests != 1 {
		t.Fatalf("crash pre-upgrade backup lost committed DuckDB data: got %+v err=%v", restoredStats, err)
	}
}

// TestAudit20_03_FullBackupIncludesUserDataAndExternalConfig 验证问题 #3：
// 全量备份必须包含配置方案库、配置快照、Rules、Parquet 归档及外部 --config 文件，
// 同时排除可重建缓存（kv/、search/）与日志（logs/），并能完整还原。
func TestAudit20_03_FullBackupIncludesUserDataAndExternalConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	externalCfgDir := t.TempDir()
	externalCfg := filepath.Join(externalCfgDir, "custom_agent_deck.toml")
	externalCfgBody := "# external custom config\n[general]\ntheme = \"dark\"\n"
	if err := os.WriteFile(externalCfg, []byte(externalCfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
		DataDir:    root,
		ConfigPath: externalCfg,
	})
	if err != nil {
		t.Fatal(err)
	}

	mustWrite := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("profiles/config_profiles.json", `[{"id":"prof-1","name":"Prod Claude"}]`)
	mustWrite("snapshots/claude/snap_01.json", `{"version":1,"backup":"ok"}`)
	mustWrite("rules/global_rule.md", "# Always use Chinese\n")
	mustWrite("analytics/archive/gateway_logs_20250101.parquet", "PAR1-ARCHIVE-PAYLOAD")
	mustWrite("config/code_workspace.json", `{"groups":["g1"]}`)
	// 以下为可重建/运行期日志，不应打包进备份
	mustWrite("logs/runtime.log", "noisy log")
	mustWrite("kv/dummy.sst", "rebuildable kv")
	mustWrite("search/dummy.idx", "rebuildable search")

	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub failed: %v", err)
	}
	defer hub.Close()

	bk, err := hub.CreateBackup("full_userdata_check")
	if err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}

	gotPaths := map[string]BackupFileDigest{}
	for _, f := range bk.Files {
		gotPaths[f.RelPath] = f
	}

	required := []string{
		"profiles/config_profiles.json",
		"snapshots/claude/snap_01.json",
		"rules/global_rule.md",
		"analytics/archive/gateway_logs_20250101.parquet",
		"config/code_workspace.json",
		"_external/config.toml",
	}
	for _, req := range required {
		if _, ok := gotPaths[req]; !ok {
			t.Fatalf("full backup missing required user file %q; got keys: %+v", req, gotPaths)
		}
	}
	if !gotPaths["_external/config.toml"].IsConfigFile {
		t.Fatal("expected _external/config.toml to have IsConfigFile=true")
	}
	for rel := range gotPaths {
		if strings.HasPrefix(rel, "logs/") || strings.HasPrefix(rel, "kv/") || strings.HasPrefix(rel, "search/") {
			t.Fatalf("unexpected excluded path included in backup: %q", rel)
		}
	}

	// 还原到全新数据目录 + 新的外部 ConfigFile 路径
	dstRoot := t.TempDir()
	dstExternalCfg := filepath.Join(t.TempDir(), "restored_custom.toml")
	dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
		DataDir:    dstRoot,
		ConfigPath: dstExternalCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(dstLayout, bk.DirPath); err != nil {
		t.Fatalf("RestoreBackupToLayout failed: %v", err)
	}

	checkFile := func(path, want string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("expected restored file %s: %v", path, err)
		}
		if string(raw) != want {
			t.Fatalf("restored file %s mismatch: got %q want %q", path, string(raw), want)
		}
	}
	checkFile(filepath.Join(dstRoot, "profiles", "config_profiles.json"), `[{"id":"prof-1","name":"Prod Claude"}]`)
	checkFile(filepath.Join(dstRoot, "snapshots", "claude", "snap_01.json"), `{"version":1,"backup":"ok"}`)
	checkFile(filepath.Join(dstRoot, "rules", "global_rule.md"), "# Always use Chinese\n")
	checkFile(filepath.Join(dstRoot, "analytics", "archive", "gateway_logs_20250101.parquet"), "PAR1-ARCHIVE-PAYLOAD")
	checkFile(dstExternalCfg, externalCfgBody)
}

// TestAudit20_04_PreUpgradeBackupFailureAbortsMigrationAndMetaUpdate 验证问题 #4：
// 升级前备份失败时，OpenHub 必须立即中止并返回错误，绝不迁移数据库或将 meta.json 改写为新版本。
func TestAudit20_04_PreUpgradeBackupFailureAbortsMigrationAndMetaUpdate(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub1, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub v1.0.0 failed: %v", err)
	}
	if err := hub1.Close(); err != nil {
		t.Fatal(err)
	}

	// 将 backups 目录替换为普通文件，强制备份目录创建失败
	_ = os.RemoveAll(layout.BackupsDir)
	if err := os.WriteFile(layout.BackupsDir, []byte("block-mkdir"), 0o600); err != nil {
		t.Fatal(err)
	}

	hub2, err := OpenHub(layout, HubOptions{
		AppVersion:          "1.1.0",
		HotCacheMB:          16,
		BackupBeforeUpgrade: true,
	})
	if err == nil {
		if hub2 != nil {
			_ = hub2.Close()
		}
		t.Fatal("expected OpenHub to fail when pre-upgrade backup fails")
	}
	if hub2 != nil {
		t.Fatal("expected nil Hub when OpenHub aborts on backup failure")
	}

	// 核验 meta.json 仍停留在旧版本 1.0.0，未被错误标成升级成功
	rawMeta, err := os.ReadFile(layout.MetaFile)
	if err != nil {
		t.Fatalf("read meta.json failed: %v", err)
	}
	var meta MetaManifest
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		t.Fatalf("parse meta.json failed: %v", err)
	}
	if meta.AppVersion != "1.0.0" {
		t.Fatalf("meta.json should remain at 1.0.0 after aborted upgrade, got %q", meta.AppVersion)
	}
}

// TestAudit20_14_KVDeletePrefix 验证问题 #14（Pebble 持久层前缀清理）。
func TestAudit20_14_KVDeletePrefix(t *testing.T) {
	t.Parallel()
	kv, err := OpenKV(filepath.Join(t.TempDir(), "kv"))
	if err != nil {
		t.Fatalf("OpenKVStore failed: %v", err)
	}
	defer kv.Close()

	if err := kv.PutCompressed("sdet", "win:claude:s1@100:50", []byte("v1")); err != nil {
		t.Fatal(err)
	}
	if err := kv.PutCompressed("sdet", "win:claude:s1@200:80", []byte("v2")); err != nil {
		t.Fatal(err)
	}
	if err := kv.PutCompressed("sdet", "win:claude:s2@100:50", []byte("other")); err != nil {
		t.Fatal(err)
	}

	if err := kv.DeletePrefix("sdet", "win:claude:s1@"); err != nil {
		t.Fatalf("DeletePrefix failed: %v", err)
	}

	for _, deleted := range []string{"win:claude:s1@100:50", "win:claude:s1@200:80"} {
		if _, ok, err := kv.GetCompressed("sdet", deleted); err != nil || ok {
			t.Fatalf("expected key %q deleted, got ok=%v err=%v", deleted, ok, err)
		}
	}
	got, ok, err := kv.GetCompressed("sdet", "win:claude:s2@100:50")
	if err != nil || !ok || string(got) != "other" {
		t.Fatalf("sibling key should remain intact, got ok=%v val=%q err=%v", ok, string(got), err)
	}
}

// TestAudit20_15_HotCacheLargeByteValuesHitL2 验证问题 #15：
// 超过 FastCache 普通 64 KiB 上限的大会话字节（如 128 KiB / 512 KiB）必须经 SetBig/GetBig 正常命中 L2 缓存。
func TestAudit20_15_HotCacheLargeByteValuesHitL2(t *testing.T) {
	t.Parallel()
	hc, err := NewHotCache(256, 16)
	if err != nil {
		t.Fatalf("NewHotCache failed: %v", err)
	}
	defer hc.Close()

	for _, size := range []int{128 * 1024, 512 * 1024} {
		payload := bytes.Repeat([]byte("ABCDEF0123456789"), size/16)
		key := "sdet:large_sess@" + string(rune('a'+size/(128*1024)))
		hc.TrackGroupKey("sdet:large_sess", key)
		hc.SetBytes(key, payload)

		got, ok := hc.GetBytes(key)
		if !ok {
			t.Fatalf("expected L2 FastCache hit for %d-byte payload, got miss", size)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("L2 FastCache payload corrupted for %d bytes: got len=%d", size, len(got))
		}
	}

	// 验证按组驱逐能同步清除大字节缓存
	hc.InvalidateGroup("sdet:large_sess")
	if _, ok := hc.GetBytes("sdet:large_sess@" + string(rune('a'+1))); ok {
		t.Fatal("expected large byte entry evicted after InvalidateGroup")
	}
}

// TestAudit20_18_AnalyticsGatewayStatsPreAggAndBoundedQuantiles 验证问题 #18（分析层）：
// GatewayStats 利用小时预聚合表 + 有界最近窗口分位数，GatewayStatsCached 在有效窗口内复用内存缓存。
func TestAudit20_18_AnalyticsGatewayStatsPreAggAndBoundedQuantiles(t *testing.T) {
	t.Parallel()
	an, err := OpenAnalyticsDB(":memory:", "")
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer an.Close()

	base := time.Now().UnixMilli()
	latencies := []int64{100, 200, 300, 400, 500, 600, 700, 800, 900, 1000}
	for i, lat := range latencies {
		if err := an.AppendGatewayLog(GatewayLogRecord{
			Timestamp:    base + int64(i*100),
			AgentID:      "claude",
			StatusCode:   200,
			LatencyMs:    lat,
			InputTokens:  10,
			OutputTokens: 20,
		}); err != nil {
			t.Fatalf("AppendGatewayLog failed: %v", err)
		}
	}

	st, err := an.GatewayStatsCached(5 * time.Second)
	if err != nil {
		t.Fatalf("GatewayStatsCached failed: %v", err)
	}
	if st.TotalRequests != 10 || st.SuccessRequests != 10 || st.AvgLatencyMs != 550 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if st.P50LatencyMs < 500 || st.P50LatencyMs > 600 || st.P95LatencyMs < 900 {
		t.Fatalf("unexpected P50/P95 percentiles: P50=%.1f P95=%.1f", st.P50LatencyMs, st.P95LatencyMs)
	}

	// 写入第 11 条后，立即调用 GatewayStats() 强制刷新，应包含最新总量
	if err := an.AppendGatewayLog(GatewayLogRecord{
		Timestamp:  base + 2000,
		AgentID:    "codex",
		StatusCode: 500,
		LatencyMs:  2000,
	}); err != nil {
		t.Fatal(err)
	}
	// 在缓存期内调用 GatewayStatsCached 返回缓存（不阻断热路径），到期/强制刷新返回 11
	cached, err := an.GatewayStatsCached(5 * time.Second)
	if err != nil || cached.TotalRequests != 10 {
		t.Fatalf("expected cached stats inside maxAge window, got %+v err=%v", cached, err)
	}
	fresh, err := an.GatewayStats()
	if err != nil || fresh.TotalRequests != 11 || fresh.FailedRequests != 1 {
		t.Fatalf("expected fresh stats after GatewayStats(), got %+v err=%v", fresh, err)
	}
}

// TestAudit15_02_OnlineBackupConsistentUnderConcurrentCoreWrites 验证复核缺陷 #2：
// 在线热备份期间存在持续并发写入 Turso 核心库与检查点时，核心库通过 VACUUM INTO 生成事务级一致单文件快照
// （不包含易跨代撕裂的 -wal/-log），还原后同事务写入的成对记录严格保持原子一致性。
func TestAudit15_02_OnlineBackupConsistentUnderConcurrentCoreWrites(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16, MaxBackups: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; !stop.Load() && i <= 150; i++ {
			tx, err := hub.Core.DB().Begin()
			if err != nil {
				continue
			}
			nowMs := time.Now().UnixMilli()
			idA := fmt.Sprintf("pair_%04d_a", i)
			idB := fmt.Sprintf("pair_%04d_b", i)
			_, err1 := tx.Exec(`INSERT INTO change_logs (id, timestamp_ms, category, action, summary) VALUES (?, ?, 'config', 'pair', 'a')`, idA, nowMs)
			_, err2 := tx.Exec(`INSERT INTO change_logs (id, timestamp_ms, category, action, summary) VALUES (?, ?, 'config', 'pair', 'b')`, idB, nowMs)
			if err1 == nil && err2 == nil {
				_ = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
			if i%15 == 0 {
				_ = hub.Core.Checkpoint()
			}
		}
	}()

	time.Sleep(25 * time.Millisecond)
	bk, err := hub.CreateBackup("concurrent_turso_online")
	stop.Store(true)
	wg.Wait()
	if err != nil {
		t.Fatalf("concurrent online CreateBackup failed: %v", err)
	}

	// 验证在线备份只打包单文件一致快照 core/agent_deck.db，不含活跃的 -wal/-log
	hasCore := false
	for _, f := range bk.Files {
		if f.RelPath == "core/agent_deck.db" {
			hasCore = true
		}
		if strings.HasPrefix(f.RelPath, "core/agent_deck.db-") {
			t.Fatalf("online backup must use VACUUM INTO consistent snapshot instead of raw WAL/log %q", f.RelPath)
		}
	}
	if !hasCore {
		t.Fatal("expected core/agent_deck.db snapshot in online backup")
	}

	restoreRoot := t.TempDir()
	restoreLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: restoreRoot})
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(restoreLayout, bk.DirPath); err != nil {
		t.Fatalf("RestoreBackupToLayout failed: %v", err)
	}
	rhub, err := OpenHub(restoreLayout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub on restored snapshot failed: %v", err)
	}
	defer rhub.Close()

	rows, err := rhub.Core.DB().Query(`SELECT id FROM change_logs`)
	if err != nil {
		t.Fatalf("query restored change_logs failed: %v", err)
	}
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		seen[id] = true
	}
	_ = rows.Close()

	for id := range seen {
		if strings.HasSuffix(id, "_a") {
			mate := strings.TrimSuffix(id, "_a") + "_b"
			if !seen[mate] {
				t.Fatalf("torn transaction detected in online backup: found %q without %q", id, mate)
			}
		}
		if strings.HasSuffix(id, "_b") {
			mate := strings.TrimSuffix(id, "_b") + "_a"
			if !seen[mate] {
				t.Fatalf("torn transaction detected in online backup: found %q without %q", id, mate)
			}
		}
	}
}

// TestAudit15_07_DotDataDirIncludesAllDatabases 验证复核缺陷 #7：
// 使用 --data-dir . 时，备份绝不能跳过根目录 "." 而遗漏全部数据库。
func TestAudit15_07_DotDataDirIncludesAllDatabases(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: "."})
	if err != nil {
		t.Fatalf("ResolveLayout('.') failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(layout.ConfigFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.ConfigFile, []byte("theme = \"dark\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	hub, err := OpenHub(layout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatalf("OpenHub('.') failed: %v", err)
	}
	defer hub.Close()

	bk, err := hub.CreateBackup("dot_root_check")
	if err != nil {
		t.Fatalf("CreateBackup with --data-dir . failed: %v", err)
	}
	found := map[string]bool{}
	for _, f := range bk.Files {
		found[f.RelPath] = true
	}
	for _, must := range []string{"core/agent_deck.db", "analytics/metrics.duckdb", "meta.json"} {
		if !found[must] {
			t.Fatalf("--data-dir . backup missed %q; got files: %+v", must, found)
		}
	}
}

// TestAudit15_10_AnalyticsQuantilesBoundedWithoutFullSeqScan 验证复核缺陷 #10：
// 大量历史流水下，gateway_recent_latencies 槽表行数严格 <= 2000，
// 重启冷查询与运行期分位计算均绝不扫描全表 gateway_request_logs。
func TestAudit15_10_AnalyticsQuantilesBoundedWithoutFullSeqScan(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "metrics.duckdb")
	an, err := OpenAnalyticsDB(dbPath, filepath.Join(dir, "archive"))
	if err != nil {
		t.Fatal(err)
	}
	// 先直接灌入 8000 条旧历史流水到主表（仅占主表），再通过 AppendGatewayLog 写入 2200 条最新流水（溢出 2000 窗口）
	if _, err := an.db.Exec(`
		INSERT INTO gateway_request_logs (timestamp_ms, agent_id, status_code, latency_ms)
		SELECT 1700000000000 + i, 'claude', 200, 99999
		FROM range(8000) t(i)
	`); err != nil {
		t.Fatalf("seed bulk rows failed: %v", err)
	}
	// 同步把 2200 条真实请求通过 AppendGatewayLog 写入（延迟 1..2200，最新 2000 条应为 201..2200）
	base := time.Now().UnixMilli()
	for i := 1; i <= 2200; i++ {
		if err := an.AppendGatewayLog(GatewayLogRecord{
			Timestamp:  base + int64(i),
			AgentID:    "claude",
			StatusCode: 200,
			LatencyMs:  int64(i),
		}); err != nil {
			t.Fatalf("AppendGatewayLog %d failed: %v", i, err)
		}
	}
	var slotCount int64
	if err := an.db.QueryRow(`SELECT COUNT(*) FROM gateway_recent_latencies`).Scan(&slotCount); err != nil {
		t.Fatal(err)
	}
	if slotCount != recentLatencyWindowSize {
		t.Fatalf("expected gateway_recent_latencies strictly bounded at %d rows, got %d", recentLatencyWindowSize, slotCount)
	}
	if err := an.Close(); err != nil {
		t.Fatal(err)
	}

	// 重开库模拟冷启动，验证分位数查询计划不触碰 gateway_request_logs，且 P50/P95 反映最新 2000 条 (201..2200)
	an2, err := OpenAnalyticsDB(dbPath, filepath.Join(dir, "archive"))
	if err != nil {
		t.Fatal(err)
	}
	defer an2.Close()

	var explainKey, explainVal string
	if err := an2.db.QueryRow(`EXPLAIN SELECT latency_ms FROM gateway_recent_latencies ORDER BY id ASC`).Scan(&explainKey, &explainVal); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(explainVal, "gateway_request_logs") {
		t.Fatalf("bounded quantile query must not scan gateway_request_logs:\n%s", explainVal)
	}

	st, err := an2.GatewayStats()
	if err != nil {
		t.Fatalf("GatewayStats after reopen failed: %v", err)
	}
	// 最新 2000 条延迟为 201..2200，P50 应约 1200.5，P95 应约 2100.05（绝不受旧表 99999 影响）
	if st.P50LatencyMs < 1190 || st.P50LatencyMs > 1210 {
		t.Fatalf("unexpected P50 from recent 2000 window: %.2f (want ~1200.5)", st.P50LatencyMs)
	}
	if st.P95LatencyMs < 2090 || st.P95LatencyMs > 2110 {
		t.Fatalf("unexpected P95 from recent 2000 window: %.2f (want ~2100.05)", st.P95LatencyMs)
	}
}

// TestAudit15_15_InRootCustomConfigMapsToTargetConfigFile 验证复核缺陷 #15：
// 使用 --config <root>/custom.toml（位于数据根目录内）创建的备份，还原到目标 Layout 时，
// 必须准确映射写入目标 layout.ConfigFile（即使备份中还存在未使用的默认 config/config.toml）。
func TestAudit15_15_InRootCustomConfigMapsToTargetConfigFile(t *testing.T) {
	t.Parallel()
	srcRoot := t.TempDir()
	customCfgPath := filepath.Join(srcRoot, "a_custom.toml")
	customBody := "# active custom config inside root\ntheme = \"ocean\"\n"
	if err := os.WriteFile(customCfgPath, []byte(customBody), 0o600); err != nil {
		t.Fatal(err)
	}
	// 故意放置一个位于字典序之后的干扰文件 config/config.toml，确保不会被它覆盖
	unusedDefault := filepath.Join(srcRoot, "config", "config.toml")
	if err := os.MkdirAll(filepath.Dir(unusedDefault), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unusedDefault, []byte("# stale unused default\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srcLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
		DataDir:    srcRoot,
		ConfigPath: customCfgPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := OpenHub(srcLayout, HubOptions{AppVersion: "1.0.0", HotCacheMB: 16})
	if err != nil {
		t.Fatal(err)
	}
	bk, err := hub.CreateBackup("inroot_custom_cfg")
	_ = hub.Close()
	if err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}

	markedCfg := false
	for _, f := range bk.Files {
		if f.RelPath == "a_custom.toml" && f.IsConfigFile {
			markedCfg = true
		}
	}
	if !markedCfg {
		t.Fatalf("expected in-root custom config a_custom.toml marked IsConfigFile=true, got %+v", bk.Files)
	}

	dstRoot := t.TempDir()
	dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackupToLayout(dstLayout, bk.DirPath); err != nil {
		t.Fatalf("RestoreBackupToLayout failed: %v", err)
	}
	gotCfg, err := os.ReadFile(dstLayout.ConfigFile)
	if err != nil {
		t.Fatalf("expected target ConfigFile %s to exist after restore: %v", dstLayout.ConfigFile, err)
	}
	if string(gotCfg) != customBody {
		t.Fatalf("restored target ConfigFile mismatch:\ngot:  %q\nwant: %q", string(gotCfg), customBody)
	}
}
