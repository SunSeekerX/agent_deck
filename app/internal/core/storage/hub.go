package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/applog"
)

// MetaManifest 持久化保存于 <DataRoot>/meta.json，记录数据目录布局与版本升级轨迹
type MetaManifest struct {
	LayoutVersion   int             `json:"layoutVersion"`
	AppVersion      string          `json:"appVersion"`
	Mode            appcfg.DataMode `json:"mode"`
	CoreEngine      string          `json:"coreEngine"`
	AnalyticsEngine string          `json:"analyticsEngine"`
	KVEngine        string          `json:"kvEngine"`
	SearchEngine    string          `json:"searchEngine"`
	CoreSchema      int             `json:"coreSchema"`
	AnalyticsSchema int             `json:"analyticsSchema"`
	CreatedAt       time.Time       `json:"createdAt"`
	LastUpgradedAt  time.Time       `json:"lastUpgradedAt,omitempty"`
	LastBackupID    string          `json:"lastBackupId,omitempty"`
}

// HubOptions 控制统一存储中心初始化参数
type HubOptions struct {
	AppVersion          string
	HotCacheMB          int
	MaxBackups          int
	EnableZvec          bool
	BackupBeforeUpgrade bool
	InMemory            bool // 测试快速模式：跳过磁盘持久化与自动备份
	// SharedReadOnly 轻量共享只读模式：供 mcp-serve 等伴随 CLI 子进程与运行中的桌面实例或并发子进程共享同一数据目录，
	// 跳过排他锁引擎 Pebble KV / DuckDB Analytics / Zvec，仅只读挂载 CoreDB 与 SQLite FTS5。
	SharedReadOnly bool
}

// HubStats 汇总五层本地高性能数据引擎的实时运行状态与磁盘占用
type HubStats struct {
	DataRoot       string
	Mode           appcfg.DataMode
	AppVersion     string
	CoreEngine     string
	CoreBytes      int64
	KVEngine       string
	KVBytes        int64
	AnalyticsName  string
	AnalyticsBytes int64
	SearchName     string
	SearchBytes    int64
	ZvecActive     bool
	IndexedDocs    int64
	SnapshotsBytes int64
	BackupsBytes   int64
	LogsBytes      int64
	OtherBytes     int64
	BackupCount    int
	Cache          CacheStats
}

// TotalDiskBytes 返回各存储层总磁盘占用
func (s HubStats) TotalDiskBytes() int64 {
	return s.CoreBytes + s.KVBytes + s.AnalyticsBytes + s.SearchBytes + s.SnapshotsBytes + s.BackupsBytes + s.LogsBytes + s.OtherBytes
}

// Hub 是 AgentDeck 统一五层高性能本地数据中枢：
// Cache (Otter v2 + FastCache) + Core (Turso Rust MVCC) + KV (CockroachDB Pebble v2)
// + Analytics (DuckDB 2.0 LTS) + Search (Alibaba Zvec Proxima + SQLite FTS5 trigram)
type Hub struct {
	Layout    appcfg.DataLayout
	Meta      MetaManifest
	Cache     *HotCache
	Core      *CoreDB
	KV        *KVStore
	Analytics *AnalyticsDB
	Search    *SearchEngine

	appVersion          string
	maxBackups          int
	upgradedFromVersion string
	preUpgradeBackupID  string
	readOnly             bool
	backupMu             sync.Mutex
	searchRebuildMu      sync.RWMutex
	beforeBackfillHookFn func()
}

// AcquireSearchWriteLock 供后台会话正文增量索引获取读锁，与 RebuildSearchIndex 互斥，
// 防止瘦身重建与后台正文写回交错导致正文被擦除或完成标记不一致。
func (h *Hub) AcquireSearchWriteLock() func() {
	if h == nil {
		return func() {}
	}
	h.searchRebuildMu.RLock()
	return h.searchRebuildMu.RUnlock
}

// OpenHub 初始化全新 v1 规范数据目录树，若检测到版本升级则自动执行升级前全量备份，随后启动全部五层引擎
func OpenHub(layout appcfg.DataLayout, opts HubOptions) (*Hub, error) {
	appVer := strings.TrimSpace(opts.AppVersion)
	if appVer == "" {
		appVer = "1.0.0"
	}
	maxBackups := opts.MaxBackups
	if maxBackups <= 0 {
		maxBackups = 10
	}

	if opts.SharedReadOnly {
		var meta MetaManifest
		if !opts.InMemory {
			if existing, ok := readMetaManifest(layout.MetaFile); ok {
				meta = existing
			}
		}
		roCacheMB := opts.HotCacheMB
		if roCacheMB < 16 {
			// 共享只读伴随进程（如 mcp-serve）默认跳过 64MB 堆外 FastCache，仅保留轻量 Otter v2 对象缓存
			roCacheMB = 0
		}
		cache, err := NewHotCache(1024, roCacheMB)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize hot cache layer: %w", err)
		}
		corePath := layout.CoreDBPath
		if opts.InMemory {
			corePath = ":memory:"
		}
		ftsPath := layout.FallbackFTSPath
		if opts.InMemory {
			ftsPath = ":memory:"
		}
		searchEng, serr := OpenSearchEngineReadOnly(ftsPath)
		if serr != nil {
			cache.Close()
			return nil, serr
		}
		coreDB, cerr := OpenCoreDBReadOnly(corePath)
		if cerr != nil {
			// 若桌面 GUI 进程持有 Turso MVCC 跨进程排他锁，禁止静默回退到看不见 MVCC 日志的旧 core.db；
			// 若同目录标准 SQLite WAL 搜索引擎已维护实时同步的 sessions_meta 镜像，则无缝由 WAL 镜像提供跨进程只读会话查询。
			if errors.Is(cerr, ErrCoreDBLockedByMVCC) && searchEng.HasSessionsMirror() {
				coreDB = nil
			} else {
				_ = searchEng.Close()
				cache.Close()
				return nil, cerr
			}
		}

		if meta.LayoutVersion == 0 {
			meta.LayoutVersion = appcfg.LayoutVersion
		}
		if meta.AppVersion == "" {
			meta.AppVersion = appVer
		}
		meta.Mode = layout.Mode
		if coreDB != nil {
			meta.CoreEngine = coreDB.EngineName()
		} else {
			meta.CoreEngine = "SQLite WAL Mirror (Read-Only)"
		}
		meta.AnalyticsEngine = "disabled (read-only)"
		meta.KVEngine = "disabled (read-only)"
		meta.SearchEngine = searchEng.EngineName()

		return &Hub{
			Layout:     layout,
			Meta:       meta,
			Cache:      cache,
			Core:       coreDB,
			KV:         nil,
			Analytics:  nil,
			Search:     searchEng,
			appVersion: appVer,
			maxBackups: maxBackups,
			readOnly:   true,
		}, nil
	}

	if !opts.InMemory {
		if err := layout.EnsureDirs(); err != nil {
			return nil, err
		}
	}

	// 读取已有 meta.json，检测是否跨版本升级并在打开引擎前自动触发全量安全备份
	var meta MetaManifest
	upgradedFrom := ""
	preBackupID := ""
	if !opts.InMemory {
		if existing, ok := readMetaManifest(layout.MetaFile); ok {
			meta = existing
			if existing.AppVersion != "" && existing.AppVersion != appVer {
				upgradedFrom = existing.AppVersion
				if opts.BackupBeforeUpgrade {
					reason := fmt.Sprintf("pre_upgrade_v%s_to_v%s", existing.AppVersion, appVer)
					applog.L("storage.hub").Info("creating pre-upgrade backup", "from_version", existing.AppVersion, "to_version", appVer)
					bk, berr := createBackupFromLayout(layout, existing.AppVersion, reason, maxBackups)
					if berr != nil {
						applog.L("storage.hub").Error("pre-upgrade backup failed", "from_version", existing.AppVersion, "to_version", appVer, "error", berr)
						return nil, fmt.Errorf("pre-upgrade backup failed, refusing to migrate database from v%s to v%s: %w", existing.AppVersion, appVer, berr)
					}
					applog.L("storage.hub").Info("pre-upgrade backup completed", "backup_id", bk.ID, "files", len(bk.Files), "bytes", bk.TotalBytes)
					preBackupID = bk.ID
					meta.LastBackupID = bk.ID
				}
				meta.LastUpgradedAt = time.Now().UTC()
			}
		} else {
			meta.CreatedAt = time.Now().UTC()
		}
	} else {
		meta.CreatedAt = time.Now().UTC()
	}

	openStarted := time.Now()
	cacheMB := opts.HotCacheMB
	if cacheMB < 16 {
		cacheMB = 64
	}
	cache, err := NewHotCache(4096, cacheMB)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize hot cache layer: %w", err)
	}

	corePath := layout.CoreDBPath
	analyticsPath := layout.AnalyticsDBPath
	archiveDir := layout.ArchiveDir
	ftsPath := layout.FallbackFTSPath
	zvecDir := layout.ZvecDir
	if opts.InMemory {
		corePath = ":memory:"
		analyticsPath = ":memory:"
		archiveDir = ""
		ftsPath = ":memory:"
		zvecDir = ""
	}

	// 四大存储引擎目录彼此完全隔离，启动期并发打开以将串行耗时压缩为最慢单个引擎耗时
	var (
		coreDB      *CoreDB
		coreErr     error
		kvStore     *KVStore
		kvErr       error
		analyticsDB *AnalyticsDB
		anaErr      error
		searchEng   *SearchEngine
		searchErr   error
		openWG      sync.WaitGroup
	)
	openWG.Add(3)
	go func() {
		defer openWG.Done()
		coreDB, coreErr = OpenCoreDB(corePath)
	}()
	go func() {
		defer openWG.Done()
		analyticsDB, anaErr = OpenAnalyticsDB(analyticsPath, archiveDir)
	}()
	go func() {
		defer openWG.Done()
		searchEng, searchErr = OpenSearchEngine(zvecDir, ftsPath, opts.EnableZvec && !opts.InMemory)
	}()
	if !opts.InMemory {
		openWG.Add(1)
		go func() {
			defer openWG.Done()
			kvStore, kvErr = OpenKV(layout.KVDir)
		}()
	}
	openWG.Wait()

	closeOpened := func() {
		if searchEng != nil {
			_ = searchEng.Close()
		}
		if analyticsDB != nil {
			_ = analyticsDB.Close()
		}
		if kvStore != nil {
			_ = kvStore.Close()
		}
		if coreDB != nil {
			_ = coreDB.Close()
		}
		cache.Close()
	}
	if coreErr != nil {
		applog.L("storage.hub").Error("open core db failed", "path", corePath, "error", coreErr)
		closeOpened()
		return nil, coreErr
	}
	if kvErr != nil {
		applog.L("storage.hub").Error("open pebble kv failed", "dir", layout.KVDir, "error", kvErr)
		closeOpened()
		return nil, kvErr
	}
	if anaErr != nil {
		applog.L("storage.hub").Error("open analytics db failed", "path", analyticsPath, "error", anaErr)
		closeOpened()
		return nil, anaErr
	}
	if searchErr != nil {
		applog.L("storage.hub").Error("open search engine failed", "fts_path", ftsPath, "error", searchErr)
		closeOpened()
		return nil, searchErr
	}

	meta.LayoutVersion = appcfg.LayoutVersion
	meta.AppVersion = appVer
	meta.Mode = layout.Mode
	meta.CoreEngine = coreDB.EngineName()
	meta.AnalyticsEngine = analyticsDB.EngineName()
	meta.KVEngine = "CockroachDB Pebble v2"
	meta.SearchEngine = searchEng.EngineName()
	meta.CoreSchema = CoreSchemaVersion
	meta.AnalyticsSchema = AnalyticsSchemaVersion

	if !opts.InMemory {
		_ = writeMetaManifest(layout.MetaFile, meta)
		// 将核心主库挂载为全局配置变更记录后端，彻底替代散落 JSONL 文件
		appcfg.RegisterChangeLogBackend(layout.Root, coreDB)
		applog.L("storage.hub").Info("storage hub opened",
			"mode", string(layout.Mode),
			"core", meta.CoreEngine,
			"analytics", meta.AnalyticsEngine,
			"search", meta.SearchEngine,
			"zvec_active", searchEng.ZvecActive(),
			"elapsed_ms", time.Since(openStarted).Milliseconds(),
		)
	}

	return &Hub{
		Layout:              layout,
		Meta:                meta,
		Cache:               cache,
		Core:                coreDB,
		KV:                  kvStore,
		Analytics:           analyticsDB,
		Search:              searchEng,
		appVersion:          appVer,
		maxBackups:          maxBackups,
		upgradedFromVersion: upgradedFrom,
		preUpgradeBackupID:  preBackupID,
	}, nil
}

// ReadOnly 返回存储中枢是否以轻量共享只读模式打开
func (h *Hub) ReadOnly() bool {
	return h != nil && h.readOnly
}

// SessionsReadDB 返回只读查询 sessions_meta 所使用的数据库连接：
// 优先返回 CoreDB 连接；当 CoreDB 因活体 GUI 持有 Turso MVCC 跨进程排他锁而降级时，
// 无缝返回标准 SQLite WAL 实时同步的 sessions_meta 镜像连接。
func (h *Hub) SessionsReadDB() *sql.DB {
	if h == nil {
		return nil
	}
	if h.Core != nil && h.Core.DB() != nil {
		return h.Core.DB()
	}
	if h.Search != nil {
		return h.Search.SessionsMirrorDB()
	}
	return nil
}

// UpgradedFromVersion 返回本次启动若触发跨版本升级时的旧版本号（未升级则为空）
func (h *Hub) UpgradedFromVersion() string {
	if h == nil {
		return ""
	}
	return h.upgradedFromVersion
}

// PreUpgradeBackupID 返回升级前自动生成的备份 ID
func (h *Hub) PreUpgradeBackupID() string {
	if h == nil {
		return ""
	}
	return h.preUpgradeBackupID
}

// CompactAll 对全部持久化引擎执行检查点刷盘与压实优化
func (h *Hub) CompactAll() error {
	if h == nil || h.readOnly {
		return nil
	}
	var firstErr error
	if h.Core != nil {
		if err := h.Core.Checkpoint(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.KV != nil {
		if err := h.KV.Compact(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.Analytics != nil {
		if err := h.Analytics.Checkpoint(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.Search != nil {
		if err := h.Search.Optimize(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// RebuildSearchIndex 重建紧凑版搜索索引（释放历史 trigram 膨胀体积、自动保留 ssh_log 等非会话文档），
// 重置会话正文索引标记，并以 PreserveBody 模式从 CoreDB 回填全部会话元数据与只读镜像表以保持即时检索与跨进程 MCP 可用。
func (h *Hub) RebuildSearchIndex() (beforeBytes, afterBytes int64, err error) {
	if h == nil || h.readOnly || h.Search == nil {
		return 0, 0, fmt.Errorf("search engine unavailable")
	}
	h.searchRebuildMu.Lock()
	defer h.searchRebuildMu.Unlock()

	beforeBytes, _, err = h.Search.RebuildCompact()
	if err != nil {
		return beforeBytes, h.Search.DiskBytes(), err
	}
	if h.Core != nil && h.Core.DB() != nil {
		db := h.Core.DB()
		_, _ = db.Exec(`UPDATE sessions_meta SET body_indexed_mtime = 0, body_index_kind = '' WHERE body_indexed_mtime <> 0 OR body_index_kind <> ''`)
		rows, qerr := db.Query(`
			SELECT
				session_key, agent_id, agent_name, env_id, env_label, session_id,
				title, summary, first_message, last_message, last_message_role, end_status, meta_ver,
				project_dir, model, created_at, last_active_at,
				message_count, total_input_tokens, total_output_tokens,
				source_path, source_size, source_mtime, resume_command, format
			FROM sessions_meta
			ORDER BY last_active_at DESC`)
		if qerr == nil {
			var docs []SearchDoc
			var mirrors []SessionMirrorRow
			for rows.Next() {
				var r SessionMirrorRow
				if rows.Scan(
					&r.Key, &r.AgentID, &r.AgentName, &r.EnvID, &r.EnvLabel, &r.SessionID,
					&r.Title, &r.Summary, &r.FirstMessage, &r.LastMessage, &r.LastMessageRole, &r.EndStatus, &r.MetaVersion,
					&r.ProjectDir, &r.Model, &r.CreatedAt, &r.LastActiveAt,
					&r.MessageCount, &r.TotalInputTokens, &r.TotalOutputTokens,
					&r.SourcePath, &r.SourceSize, &r.SourceMtime, &r.ResumeCommand, &r.Format,
				) != nil {
					continue
				}
				mirrors = append(mirrors, r)
				summaryParts := make([]string, 0, 3)
				for _, part := range [...]string{r.Summary, r.FirstMessage, r.LastMessage} {
					t := strings.TrimSpace(part)
					if t == "" {
						continue
					}
					dup := false
					for _, prev := range summaryParts {
						if prev == t {
							dup = true
							break
						}
					}
					if !dup {
						summaryParts = append(summaryParts, t)
					}
				}
				docs = append(docs, SearchDoc{
					Key:          r.Key,
					DocType:      "session",
					AgentID:      r.AgentID,
					EnvID:        r.EnvID,
					Title:        r.Title,
					Summary:      strings.Join(summaryParts, "\n"),
					ProjectDir:   r.ProjectDir,
					PreserveBody: true,
				})
			}
			_ = rows.Close()
			if h.beforeBackfillHookFn != nil {
				h.beforeBackfillHookFn()
			}
			if len(mirrors) > 0 {
				_ = h.Search.PublishSessionsMirror(mirrors, nil, true)
			}
			if len(docs) > 0 {
				_ = h.Search.UpsertDocsBatch(docs)
			}
		}
	}
	_ = h.Search.Optimize()
	afterBytes = h.Search.DiskBytes()
	return beforeBytes, afterBytes, nil
}

// Stats 采集五层数据引擎实时运行状态与磁盘占用
func (h *Hub) Stats() HubStats {
	if h == nil {
		return HubStats{}
	}
	backups, _ := ListBackups(h.Layout.BackupsDir)
	kvEngine := "CockroachDB Pebble v2"
	if h.KV == nil && h.readOnly {
		kvEngine = "disabled (read-only)"
	}
	otherBytes := dirSizeBytes(h.Layout.ConfigDir) +
		dirSizeBytes(h.Layout.RulesDir) +
		dirSizeBytes(h.Layout.WorkspacesDir) +
		dirSizeBytes(h.Layout.CacheDir) +
		dirSizeBytes(h.Layout.TempDir) +
		dirSizeBytes(h.Layout.RuntimesDir)
	st := HubStats{
		DataRoot:       h.Layout.Root,
		Mode:           h.Layout.Mode,
		AppVersion:     h.appVersion,
		KVEngine:       kvEngine,
		SnapshotsBytes: dirSizeBytes(h.Layout.SnapshotsDir),
		BackupsBytes:   dirSizeBytes(h.Layout.BackupsDir),
		LogsBytes:      dirSizeBytes(h.Layout.LogsDir),
		OtherBytes:     otherBytes,
		BackupCount:    len(backups),
	}
	if h.Cache != nil {
		st.Cache = h.Cache.Stats()
	}
	if h.Core != nil {
		st.CoreEngine = h.Core.EngineName()
		st.CoreBytes = h.Core.DiskBytes()
	}
	if h.KV != nil {
		st.KVBytes = h.KV.DiskBytes()
	}
	if h.Analytics != nil {
		st.AnalyticsName = h.Analytics.EngineName()
		st.AnalyticsBytes = h.Analytics.DiskBytes()
	}
	if h.Search != nil {
		st.SearchName = h.Search.EngineName()
		st.SearchBytes = h.Search.DiskBytes()
		st.ZvecActive = h.Search.ZvecActive()
		st.IndexedDocs = h.Search.DocCount()
	}
	return st
}

// Close 按安全顺序刷盘并关闭全部五层引擎
func (h *Hub) Close() error {
	if h == nil {
		return nil
	}
	if !h.readOnly && h.Layout.Root != "" {
		appcfg.RegisterChangeLogBackend(h.Layout.Root, nil)
	}
	var firstErr error
	if h.Search != nil {
		if err := h.Search.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.Analytics != nil {
		if err := h.Analytics.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.KV != nil {
		if err := h.KV.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.Core != nil {
		if err := h.Core.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.Cache != nil {
		h.Cache.Close()
	}
	if firstErr != nil {
		applog.L("storage.hub").Error("storage hub close completed with error", "error", firstErr)
	}
	return firstErr
}

func readMetaManifest(path string) (MetaManifest, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return MetaManifest{}, false
	}
	var m MetaManifest
	if json.Unmarshal(raw, &m) != nil {
		return MetaManifest{}, false
	}
	return m, true
}

func writeMetaManifest(path string, m MetaManifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(path, append(raw, '\n'), 0o600)
}
