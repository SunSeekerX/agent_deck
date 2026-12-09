package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	_ "github.com/mattn/go-sqlite3"
	zvec "github.com/zvec-ai/zvec-go"
)

const (
	embeddingDim     = 128
	rrfK             = 60.0
	ftsSchemaVersion = "v4_compact_body_tokens"
	zvecSchemaMarker = ".schema_v2_vec_only"
	searchBatchBytes = 4 * 1024 * 1024
)

// SearchDoc 描述写入混合搜索引擎的一条可检索文档（会话、规则或技能）
type SearchDoc struct {
	Key          string
	DocType      string // session | rule | skill
	AgentID      string
	EnvID        string
	Title        string
	Summary      string
	ProjectDir   string
	Body         string
	PreserveBody bool      // 仅更新元数据时保留已有正文倒排；false 表示替换正文，包括显式清空
	Embedding    []float32 // 留空时自动使用本地多语种语义特征哈希向量化
}

// HybridQuery 描述混合全文 + 语义向量检索条件
type HybridQuery struct {
	Text       string
	DocType    string // 留空表示不限
	AgentID    string
	EnvID      string
	EnvPrefix  string
	ProjectDir string
	Limit      int
	Embedding  []float32 // 可选外部向量，留空时基于 Text 自动生成
}

// SearchHit 描述混合检索的一条排序命中结果
type SearchHit struct {
	Key       string
	Score     float64
	MatchKind string // hybrid | fts | vector
}

// SearchDocMeta 描述搜索引擎中存储的文档基础元数据（用于会话、规则与技能统一展示）
type SearchDocMeta struct {
	Key        string
	DocType    string
	AgentID    string
	EnvID      string
	Title      string
	Summary    string
	ProjectDir string
}

// SessionMirrorRow 描述同步写入标准 SQLite WAL 镜像表的会话元数据（供跨进程 SharedReadOnly MCP 在 CoreDB 被 MVCC 锁定时实时读取最新会话）
type SessionMirrorRow struct {
	Key               string
	AgentID           string
	AgentName         string
	EnvID             string
	EnvLabel          string
	SessionID         string
	Title             string
	Summary           string
	FirstMessage      string
	LastMessage       string
	LastMessageRole   string
	EndStatus         string
	MetaVersion       int
	ProjectDir        string
	Model             string
	CreatedAt         int64
	LastActiveAt      int64
	MessageCount      int
	TotalInputTokens  int64
	TotalOutputTokens int64
	SourcePath        string
	SourceSize        int64
	SourceMtime       int64
	ResumeCommand     string
	Format            string
}

// EmbeddingProvider 描述可选外部语义向量生成器（返回任意维度向量，出错或空结果时自动回退内置 EmbedText128）
type EmbeddingProvider func(ctx context.Context, text string) ([]float32, error)

var (
	zvecInitOnce sync.Once
	zvecInitOK   bool
	zvecInitErr  error
	zvecLibDir   string
)

// locateZvecDLL 按优先级探测 zvec_c_api.dll 所在目录
func locateZvecDLL() string {
	candidates := make([]string, 0, 8)
	if envPath := strings.TrimSpace(os.Getenv("ZVEC_LIBRARY_PATH")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "lib"),
			exeDir,
			filepath.Join(exeDir, "native_libs", "windows_amd64"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		cur := wd
		for i := 0; i < 4; i++ {
			candidates = append(candidates,
				filepath.Join(cur, "lib"),
				filepath.Join(cur, "app", "lib"),
				cur,
				filepath.Join(cur, "app"),
				filepath.Join(cur, "native_libs", "windows_amd64"),
				filepath.Join(cur, "app", "native_libs", "windows_amd64"),
			)
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, "zvec_c_api.dll")); err == nil && !info.IsDir() {
			return dir
		}
	}
	return ""
}

func ensureZvecInitialized() (bool, error) {
	zvecInitOnce.Do(func() {
		dir := locateZvecDLL()
		if dir == "" {
			zvecInitErr = fmt.Errorf("zvec_c_api.dll not found; falling back to native SQLite FTS5 trigram + local vector mode")
			return
		}
		zvecLibDir = dir
		_ = os.Setenv("ZVEC_LIBRARY_PATH", dir)
		cfg := zvec.NewConfigData()
		if err := zvec.Initialize(cfg); err != nil {
			zvecInitErr = err
			return
		}
		zvecInitOK = true
	})
	return zvecInitOK, zvecInitErr
}

// SearchEngine 封装轻量高速双引擎混合检索层（V2）：
//   - 精确全文/子串引擎：元数据与完整正文独立的 contentless FTS5 倒排，按 rowid 精确删改；
//     trigram 覆盖任意位置子串，流式去重词项覆盖全部中英文关键词。
//   - 语义向量引擎：Alibaba Zvec (Proxima C++/SIMD HNSW 128 维 Cosine 向量 + 标量预过滤)，不再冗余存储大段原文到 RocksDB/IPC。
//
// 两者通过 RRF (Reciprocal Rank Fusion) 融合排序，兼顾极低磁盘 I/O 与高精度中英检索。
type SearchEngine struct {
	zvecDir       string
	ftsPath       string
	zvecCol       *zvec.Collection
	zvecEnabled   bool
	zvecActive    bool
	rebuilt       bool
	readOnly      bool
	ftsDB         *sql.DB
	mu            sync.RWMutex
	closed        bool
	embedMu       sync.RWMutex
	embedProvider EmbeddingProvider
}

// OpenSearchEngine 打开混合搜索引擎（若 enableZvec 且存在 zvec_c_api.dll 则自动启用 Proxima 引擎）
func OpenSearchEngine(zvecDir, ftsDBPath string, enableZvec bool) (*SearchEngine, error) {
	if strings.TrimSpace(ftsDBPath) == "" {
		return nil, fmt.Errorf("FTS index database path cannot be empty")
	}
	if ftsDBPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(ftsDBPath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create search index directory: %w", err)
		}
	}

	rebuilt := false
	migrationDeferred := false
	var preservedDocs []preservedSearchDoc
	if ftsDBPath != ":memory:" {
		if needsFTSRebuild(ftsDBPath) {
			var snapErr error
			preservedDocs, snapErr = snapshotNonSessionDocsFromPath(ftsDBPath)
			if snapErr != nil {
				// 无法安全恢复非会话正文词项时绝不删除旧库，延迟到下次启动再迁移
				migrationDeferred = true
			} else if rebuildErr := replaceCompactFTSFile(ftsDBPath, preservedDocs); rebuildErr == nil {
				rebuilt = true
			} else {
				// 旧库被占用删除失败时保持原 schema_version，避免误标 v4 导致永久跳过迁移
				migrationDeferred = true
			}
		}
	}

	ftsDB, err := openFTSDB(ftsDBPath)
	if err != nil {
		return nil, err
	}

	se := &SearchEngine{
		zvecDir:     zvecDir,
		ftsPath:     ftsDBPath,
		ftsDB:       ftsDB,
		zvecEnabled: enableZvec && strings.TrimSpace(zvecDir) != "" && ftsDBPath != ":memory:",
		rebuilt:     rebuilt,
	}
	if err := se.initFTSSchemaWithVersion(!migrationDeferred); err != nil {
		_ = ftsDB.Close()
		return nil, err
	}

	if se.zvecEnabled {
		if ok, _ := ensureZvecInitialized(); ok {
			col, zRebuilt, zerr := openOrCreateZvecCollection(zvecDir)
			if zerr == nil && col != nil {
				se.zvecCol = col
				se.zvecActive = true
				if zRebuilt {
					se.rebuilt = true
				}
			}
		}
	}

	if rebuilt {
		se.restorePreservedVectors(preservedDocs)
	}

	return se, nil
}

// OpenSearchEngineReadOnly 以共享只读模式挂载原生 SQLite FTS5 索引，跳过 Zvec 排他锁、
// 跳过旧版重建删库与表 DDL 写入；索引文件尚不存在时返回安全空降级实例而不报错。
func OpenSearchEngineReadOnly(ftsDBPath string) (*SearchEngine, error) {
	cleanPath := strings.TrimSpace(ftsDBPath)
	if cleanPath == "" || cleanPath == ":memory:" {
		return &SearchEngine{
			ftsPath:  cleanPath,
			readOnly: true,
		}, nil
	}
	info, statErr := os.Stat(cleanPath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return &SearchEngine{
				ftsPath:  cleanPath,
				readOnly: true,
			}, nil
		}
		return nil, fmt.Errorf("failed to stat FTS index database %s: %w", cleanPath, statErr)
	}
	if info.IsDir() || info.Size() == 0 {
		return &SearchEngine{
			ftsPath:  cleanPath,
			readOnly: true,
		}, nil
	}

	dsn := sqliteReadOnlyURI(cleanPath)
	ftsDB, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open read-only SQLite FTS5 index database: %w", err)
	}
	ftsDB.SetMaxOpenConns(4)
	ftsDB.SetMaxIdleConns(2)
	var schemaCount int
	if qErr := ftsDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&schemaCount); qErr != nil {
		_ = ftsDB.Close()
		return nil, fmt.Errorf("failed to verify read-only SQLite FTS5 index database: %w", qErr)
	}
	return &SearchEngine{
		ftsPath:  cleanPath,
		ftsDB:    ftsDB,
		readOnly: true,
	}, nil
}

// ReadOnly 返回当前搜索引擎是否处于共享只读模式
func (s *SearchEngine) ReadOnly() bool {
	return s != nil && s.readOnly
}

// HasSessionsMirror 检测当前搜索引擎 SQLite WAL 库中是否包含 sessions_meta 跨进程只读镜像表。
func (s *SearchEngine) HasSessionsMirror() bool {
	if s == nil || s.ftsDB == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return false
	}
	var name string
	return s.ftsDB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='sessions_meta'`).Scan(&name) == nil && name == "sessions_meta"
}

// SessionsMirrorDB 返回持有标准 SQLite WAL sessions_meta 镜像表的 *sql.DB（缺失表或未初始化时返回 nil）。
func (s *SearchEngine) SessionsMirrorDB() *sql.DB {
	if !s.HasSessionsMirror() {
		return nil
	}
	return s.ftsDB
}

// SessionsMirrorCount 返回跨进程 SQLite WAL 镜像表中当前已同步的会话行数。
func (s *SearchEngine) SessionsMirrorCount() int64 {
	if !s.HasSessionsMirror() {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return 0
	}
	var cnt int64
	_ = s.ftsDB.QueryRow(`SELECT COUNT(*) FROM sessions_meta`).Scan(&cnt)
	return cnt
}

// UpsertSessionsMirrorBatch 在单个 SQLite WAL 事务内原子同步会话元数据到跨进程只读镜像表。
func (s *SearchEngine) UpsertSessionsMirrorBatch(rows []SessionMirrorRow) error {
	return s.PublishSessionsMirror(rows, nil, false)
}

func (s *SearchEngine) PublishSessionsMirror(rows []SessionMirrorRow, removed []string, replace bool) error {
	if s == nil {
		return ErrSessionsMirrorUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ftsDB == nil || s.readOnly {
		return ErrSessionsMirrorUnavailable
	}
	tx, err := s.ftsDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if replace {
		if _, err := tx.Exec(`DELETE FROM sessions_meta`); err != nil {
			return err
		}
	} else {
		for _, key := range removed {
			if _, err := tx.Exec(`DELETE FROM sessions_meta WHERE session_key = ?`, key); err != nil {
				return err
			}
		}
	}
	stmt, err := tx.Prepare(`
		INSERT INTO sessions_meta (
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, first_message, last_message, last_message_role, end_status, meta_ver,
			project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_key) DO UPDATE SET
			agent_id = excluded.agent_id,
			agent_name = excluded.agent_name,
			env_id = excluded.env_id,
			env_label = excluded.env_label,
			session_id = excluded.session_id,
			title = excluded.title,
			summary = excluded.summary,
			first_message = excluded.first_message,
			last_message = excluded.last_message,
			last_message_role = excluded.last_message_role,
			end_status = excluded.end_status,
			meta_ver = excluded.meta_ver,
			project_dir = excluded.project_dir,
			model = excluded.model,
			created_at = excluded.created_at,
			last_active_at = excluded.last_active_at,
			message_count = excluded.message_count,
			total_input_tokens = excluded.total_input_tokens,
			total_output_tokens = excluded.total_output_tokens,
			source_path = excluded.source_path,
			source_size = excluded.source_size,
			source_mtime = excluded.source_mtime,
			resume_command = excluded.resume_command,
			format = excluded.format
	`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, r := range rows {
		if strings.TrimSpace(r.Key) == "" {
			continue
		}
		if _, err := stmt.Exec(
			r.Key, r.AgentID, r.AgentName, r.EnvID, r.EnvLabel, r.SessionID,
			r.Title, r.Summary, r.FirstMessage, r.LastMessage, r.LastMessageRole, r.EndStatus, r.MetaVersion,
			r.ProjectDir, r.Model, r.CreatedAt, r.LastActiveAt,
			r.MessageCount, r.TotalInputTokens, r.TotalOutputTokens,
			r.SourcePath, r.SourceSize, r.SourceMtime, r.ResumeCommand, r.Format,
		); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO search_meta(key,val) VALUES('sessions_mirror_ready','1') ON CONFLICT(key) DO UPDATE SET val=excluded.val`); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteSessionsMirrorBatch 在单个 SQLite WAL 事务内清理已删除会话的跨进程只读镜像行。
func (s *SearchEngine) DeleteSessionsMirrorBatch(keys []string) error {
	return s.PublishSessionsMirror(nil, keys, false)
}

// WasRebuilt 返回本次打开是否因旧版膨胀 schema 升级而自动重建了轻量 V2 索引
func (s *SearchEngine) WasRebuilt() bool {
	if s == nil {
		return false
	}
	return s.rebuilt
}

func openFTSDB(ftsDBPath string) (*sql.DB, error) {
	dsn := ftsDBPath
	if ftsDBPath != ":memory:" {
		dsn = ftsDBPath + "?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=4000"
	}
	ftsDB, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open native SQLite FTS5 index database: %w", err)
	}
	ftsDB.SetMaxOpenConns(1)
	if ftsDBPath != ":memory:" {
		_, _ = ftsDB.Exec(`PRAGMA auto_vacuum = INCREMENTAL;`)
		_, _ = ftsDB.Exec(`PRAGMA temp_store = MEMORY;`)
		_, _ = ftsDB.Exec(`PRAGMA cache_size = -16000;`)
		_, _ = ftsDB.Exec(`PRAGMA journal_size_limit = 8388608;`)
		_, _ = ftsDB.Exec(`PRAGMA wal_autocheckpoint = 1000;`)
	}
	return ftsDB, nil
}

func needsFTSRebuild(ftsDBPath string) bool {
	info, err := os.Stat(ftsDBPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	db, err := sql.Open("sqlite3", sqliteReadOnlyURI(ftsDBPath))
	if err != nil {
		return true
	}
	defer db.Close()
	var ver string
	if err := db.QueryRow(`SELECT val FROM search_meta WHERE key = 'schema_version'`).Scan(&ver); err != nil {
		return true
	}
	if ver != ftsSchemaVersion {
		return true
	}
	var legacyTable string
	if db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='search_fts_body'`).Scan(&legacyTable) == nil && legacyTable != "" {
		return true
	}
	return false
}

func (s *SearchEngine) initFTSSchema() error {
	return s.initFTSSchemaWithVersion(true)
}

func (s *SearchEngine) initFTSSchemaWithVersion(markCurrent bool) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS search_meta (
			key TEXT PRIMARY KEY,
			val TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS search_docs (
			doc_id INTEGER PRIMARY KEY AUTOINCREMENT,
			doc_key TEXT NOT NULL UNIQUE,
			doc_type TEXT NOT NULL DEFAULT 'session',
			agent_id TEXT NOT NULL DEFAULT '',
			env_id TEXT NOT NULL DEFAULT '',
			project_dir TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			embedding BLOB
		);`,
		`CREATE INDEX IF NOT EXISTS idx_search_docs_filter ON search_docs(doc_type, agent_id, env_id);`,
		// 无原文副本 trigram 倒排表：rowid 与 search_docs.doc_id 1:1 绑定，DELETE WHERE rowid = ? 为 O(1) 零全表扫
		`CREATE VIRTUAL TABLE IF NOT EXISTS search_fts_trigram USING fts5(
			title,
			summary,
			project_dir,
			snippet,
			tokenize='trigram',
			content='',
			contentless_delete=1
		);`,
		// 无原文副本去重 CJK 2-gram + 英文词项倒排表：detail=none 消除位置表写放大，rowid O(1) 删改
		`CREATE VIRTUAL TABLE IF NOT EXISTS search_fts_tokens USING fts5(
			tokens,
			tokenize='unicode61',
			content='',
			contentless_delete=1,
			detail=none
		);`,
		`CREATE TABLE IF NOT EXISTS sessions_meta (
			session_key TEXT PRIMARY KEY,
			agent_id TEXT NOT NULL DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT '',
			env_id TEXT NOT NULL DEFAULT '',
			env_label TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			first_message TEXT NOT NULL DEFAULT '',
			last_message TEXT NOT NULL DEFAULT '',
			last_message_role TEXT NOT NULL DEFAULT '',
			end_status TEXT NOT NULL DEFAULT '',
			meta_ver INTEGER NOT NULL DEFAULT 0,
			project_dir TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0,
			last_active_at INTEGER NOT NULL DEFAULT 0,
			message_count INTEGER NOT NULL DEFAULT 0,
			total_input_tokens INTEGER NOT NULL DEFAULT 0,
			total_output_tokens INTEGER NOT NULL DEFAULT 0,
			source_path TEXT NOT NULL DEFAULT '',
			source_size INTEGER NOT NULL DEFAULT 0,
			source_mtime INTEGER NOT NULL DEFAULT 0,
			resume_command TEXT NOT NULL DEFAULT '',
			format TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_mirror_sessions_active ON sessions_meta(last_active_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_mirror_sessions_agent_env ON sessions_meta(agent_id, env_id);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_meta_session_id ON sessions_meta(session_id);`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS search_fts_body_tokens USING fts5(
			tokens, tokenize='unicode61', content='', contentless_delete=1, detail=none
		);`,
		// 仅保存非 session 文档（如 ssh_log / rule / skill）的紧凑正文词项，确保瘦身重建时不丢失无外部源文件的检索记录。
		`CREATE TABLE IF NOT EXISTS search_preserved_bodies (
			doc_key TEXT PRIMARY KEY,
			body_tokens TEXT NOT NULL DEFAULT ''
		);`,
	}
	for _, stmt := range stmts {
		if _, err := s.ftsDB.Exec(stmt); err != nil {
			return fmt.Errorf("failed to initialize FTS5 search tables: %w", err)
		}
	}
	if err := s.ensureSessionsMirrorColumns(); err != nil {
		return err
	}
	if markCurrent {
		var legacyTable string
		hasLegacy := s.ftsDB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='search_fts_body'`).Scan(&legacyTable) == nil && legacyTable != ""
		if !hasLegacy {
			if _, err := s.ftsDB.Exec(`INSERT INTO search_meta(key, val) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET val = excluded.val;`, ftsSchemaVersion); err != nil {
				return fmt.Errorf("failed to update FTS5 schema version: %w", err)
			}
		}
	}
	return nil
}

func (s *SearchEngine) ensureSessionsMirrorColumns() error {
	if s == nil || s.ftsDB == nil || s.readOnly {
		return nil
	}
	cols := []struct {
		name string
		ddl  string
	}{
		{"first_message", `ALTER TABLE sessions_meta ADD COLUMN first_message TEXT NOT NULL DEFAULT ''`},
		{"last_message", `ALTER TABLE sessions_meta ADD COLUMN last_message TEXT NOT NULL DEFAULT ''`},
		{"last_message_role", `ALTER TABLE sessions_meta ADD COLUMN last_message_role TEXT NOT NULL DEFAULT ''`},
		{"end_status", `ALTER TABLE sessions_meta ADD COLUMN end_status TEXT NOT NULL DEFAULT ''`},
		{"meta_ver", `ALTER TABLE sessions_meta ADD COLUMN meta_ver INTEGER NOT NULL DEFAULT 0`},
	}
	for _, col := range cols {
		hasCol, err := tableHasColumn(s.ftsDB, "sessions_meta", col.name)
		if err != nil {
			return fmt.Errorf("inspect mirror sessions_meta.%s: %w", col.name, err)
		}
		if !hasCol {
			if _, err := s.ftsDB.Exec(col.ddl); err != nil {
				return fmt.Errorf("migrate mirror sessions_meta.%s: %w", col.name, err)
			}
		}
	}
	return nil
}

func openOrCreateZvecCollection(colDir string) (*zvec.Collection, bool, error) {
	if err := os.MkdirAll(filepath.Dir(colDir), 0o755); err != nil {
		return nil, false, err
	}
	markerPath := filepath.Join(colDir, zvecSchemaMarker)
	rebuilt := false

	// 若目录已存在但缺少 V2 轻量向量标记（说明是旧版含巨型 content RocksDB FTS 的膨胀集合），清理重建
	if entries, err := os.ReadDir(colDir); err == nil && len(entries) > 0 {
		if _, merr := os.Stat(markerPath); merr == nil {
			if col, oerr := zvec.Open(colDir, nil); oerr == nil {
				return col, false, nil
			}
		}
		_ = os.RemoveAll(colDir)
		rebuilt = true
	}

	schema := zvec.NewCollectionSchema("agent_deck_vec_v2")
	defer schema.Destroy()

	addInvertField := func(name string) {
		f := zvec.NewFieldSchema(name, zvec.DataTypeString, false, 0)
		if p, err := zvec.NewInvertIndexParams(false, false); err == nil {
			f.SetIndexParams(p)
		}
		schema.AddField(f)
	}
	addInvertField("doc_type")
	addInvertField("agent_id")
	addInvertField("env_id")

	// Zvec V2 专注 128 维 Proxima HNSW 语义向量，不再把大段全文写入 Arrow IPC / RocksDB FTS
	embField := zvec.NewFieldSchema("embedding", zvec.DataTypeVectorFP32, false, embeddingDim)
	if hnswParams, err := zvec.NewHNSWIndexParams(zvec.MetricTypeCosine, 16, 128); err == nil {
		embField.SetIndexParams(hnswParams)
	}
	schema.AddField(embField)

	col, err := zvec.CreateAndOpen(colDir, schema, nil)
	if err != nil {
		return nil, rebuilt, err
	}
	_ = os.WriteFile(markerPath, []byte("v2\n"), 0o600)
	return col, rebuilt, nil
}

// ZvecActive 返回 Alibaba Zvec Proxima 原生引擎是否已成功激活
func (s *SearchEngine) ZvecActive() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.zvecActive
}

// EngineName 返回搜索引擎展示名称
func (s *SearchEngine) EngineName() string {
	if s != nil && s.readOnly {
		return "SQLite FTS5 (Read-Only)"
	}
	if s != nil && s.ZvecActive() {
		return "Alibaba Zvec (Proxima) + SQLite FTS5 trigram"
	}
	return "SQLite FTS5 (trigram + CJK 2-gram)"
}

// SetEmbeddingProvider 线程安全地注入或清除可选外部语义向量生成器（传 nil 恢复内置 EmbedText128）
func (s *SearchEngine) SetEmbeddingProvider(fn func(ctx context.Context, text string) ([]float32, error)) {
	if s == nil {
		return
	}
	s.embedMu.Lock()
	s.embedProvider = fn
	s.embedMu.Unlock()
}

// HasEmbeddingProvider 返回当前是否已配置外部语义向量生成器
func (s *SearchEngine) HasEmbeddingProvider() bool {
	if s == nil {
		return false
	}
	s.embedMu.RLock()
	ok := s.embedProvider != nil
	s.embedMu.RUnlock()
	return ok
}

func (s *SearchEngine) getEmbeddingProvider() EmbeddingProvider {
	if s == nil {
		return nil
	}
	s.embedMu.RLock()
	fn := s.embedProvider
	s.embedMu.RUnlock()
	return fn
}

// computeProviderEmbedding 在不持有引擎锁的情况下调用外部 EmbeddingProvider，并安全投影/归一化为 128 维
func (s *SearchEngine) computeProviderEmbedding(text string) []float32 {
	fn := s.getEmbeddingProvider()
	if fn == nil {
		return nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	vec, err := fn(ctx, truncateEmbeddingInput(trimmed, 8192))
	if err != nil || len(vec) == 0 {
		return nil
	}
	norm, ok := projectAndNormalizeEmbedding(vec, embeddingDim)
	if !ok {
		return nil
	}
	return norm
}

// UpsertDoc 写入或更新单条文档到 FTS5 与 Zvec 混合索引
func (s *SearchEngine) UpsertDoc(doc SearchDoc) error {
	if s == nil || strings.TrimSpace(doc.Key) == "" {
		return nil
	}
	return s.UpsertDocsBatch([]SearchDoc{doc})
}

// UpsertDocsBatch 按正文大小限制每个事务的批次，单条会话始终完整且原子写入。
func (s *SearchEngine) UpsertDocsBatch(docs []SearchDoc) error {
	if s == nil {
		return fmt.Errorf("搜索引擎不可用")
	}
	prepared := docs
	if s.getEmbeddingProvider() != nil && len(docs) > 0 {
		// 外部语义 Embedding 生成严格在引擎写锁与数据库事务之外执行，避免阻塞并发检索
		prepared = make([]SearchDoc, len(docs))
		copy(prepared, docs)
		for i := range prepared {
			d := &prepared[i]
			if strings.TrimSpace(d.Key) == "" || len(d.Embedding) > 0 || d.PreserveBody {
				continue
			}
			embedInput := strings.TrimSpace(strings.Join([]string{d.Title, d.Summary, d.Body}, "\n"))
			if emb := s.computeProviderEmbedding(embedInput); len(emb) == embeddingDim {
				d.Embedding = emb
			}
		}
	}
	for start := 0; start < len(prepared); {
		end, size := start, 0
		maxBatch := 256
		for end < len(prepared) && end-start < maxBatch {
			d := prepared[end]
			if len(d.Body) > 0 && maxBatch > 32 {
				if end-start >= 32 {
					break
				}
				maxBatch = 32
			}
			n := len(d.Title) + len(d.Summary) + len(d.ProjectDir) + len(d.Body)
			if end > start && size+n > searchBatchBytes {
				break
			}
			size += n
			end++
		}
		if err := s.upsertDocsTransaction(prepared[start:end]); err != nil {
			return err
		}
		start = end
	}
	return nil
}

type preparedSearchDoc struct {
	doc        SearchDoc
	metaTokens string
	bodyTokens string
	bodyReady  bool
	emb        []float32
	embBytes   []byte
}

func (s *SearchEngine) upsertDocsTransaction(docs []SearchDoc) error {
	s.mu.RLock()
	readOnly, closed, dbNil := s.readOnly, s.closed, s.ftsDB == nil
	s.mu.RUnlock()
	if readOnly {
		return fmt.Errorf("search engine is opened in read-only mode")
	}
	if closed || dbNil {
		return fmt.Errorf("搜索引擎已关闭")
	}

	// 在写锁之外完成分词、去噪与 128 维特征向量计算，避免长会话正文预处理阻塞并发检索
	prepped := make([]preparedSearchDoc, 0, len(docs))
	for _, d := range docs {
		d.Key = strings.TrimSpace(d.Key)
		if d.Key == "" {
			continue
		}
		if d.DocType == "" {
			d.DocType = "session"
		}
		metaText := strings.Join([]string{d.Title, d.Summary, d.ProjectDir}, "\n")
		metaTokens := buildSearchTokens(metaText)

		var bodyTokens string
		bodyReady := false
		if !d.PreserveBody {
			bodyTokens = buildBodySearchTokens(d.Body)
			bodyReady = true
		} else if strings.TrimSpace(d.Body) == "" {
			bodyReady = true
		}

		var emb []float32
		var embBytes []byte
		if len(d.Embedding) > 0 {
			if norm, ok := projectAndNormalizeEmbedding(d.Embedding, embeddingDim); ok {
				emb = norm
			}
		}
		if len(emb) != embeddingDim && !d.PreserveBody {
			emb = EmbedText128(metaTokens + " " + bodyTokens)
		}
		if len(emb) == embeddingDim {
			embBytes = encodeSearchEmbedding(emb)
		}

		prepped = append(prepped, preparedSearchDoc{
			doc:        d,
			metaTokens: metaTokens,
			bodyTokens: bodyTokens,
			bodyReady:  bodyReady,
			emb:        emb,
			embBytes:   embBytes,
		})
	}
	if len(prepped) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("search engine is opened in read-only mode")
	}
	if s.closed || s.ftsDB == nil {
		return fmt.Errorf("搜索引擎已关闭")
	}
	tx, err := s.ftsDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmtSelect, err := tx.Prepare(`SELECT doc_id, embedding FROM search_docs WHERE doc_key = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtSelect.Close() }()

	stmtUpdateDoc, err := tx.Prepare(`UPDATE search_docs SET doc_type=?, agent_id=?, env_id=?, project_dir=?, title=?, summary=?, embedding=? WHERE doc_id=?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtUpdateDoc.Close() }()

	stmtInsertDoc, err := tx.Prepare(`INSERT INTO search_docs(doc_key,doc_type,agent_id,env_id,project_dir,title,summary,embedding) VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtInsertDoc.Close() }()

	stmtDelTrigram, err := tx.Prepare(`DELETE FROM search_fts_trigram WHERE rowid=?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtDelTrigram.Close() }()

	stmtDelTokens, err := tx.Prepare(`DELETE FROM search_fts_tokens WHERE rowid=?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtDelTokens.Close() }()

	stmtInsTrigram, err := tx.Prepare(`INSERT INTO search_fts_trigram(rowid,title,summary,project_dir,snippet) VALUES(?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtInsTrigram.Close() }()

	stmtInsTokens, err := tx.Prepare(`INSERT INTO search_fts_tokens(rowid,tokens) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtInsTokens.Close() }()

	stmtDelBodyTokens, err := tx.Prepare(`DELETE FROM search_fts_body_tokens WHERE rowid=?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtDelBodyTokens.Close() }()

	stmtInsBodyTokens, err := tx.Prepare(`INSERT INTO search_fts_body_tokens(rowid,tokens) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtInsBodyTokens.Close() }()

	stmtUpsertPreserved, err := tx.Prepare(`INSERT INTO search_preserved_bodies(doc_key, body_tokens) VALUES(?, ?) ON CONFLICT(doc_key) DO UPDATE SET body_tokens=excluded.body_tokens`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtUpsertPreserved.Close() }()

	stmtDelPreserved, err := tx.Prepare(`DELETE FROM search_preserved_bodies WHERE doc_key=?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmtDelPreserved.Close() }()

	var zdocs []*zvec.Doc
	if s.zvecActive && s.zvecCol != nil {
		zdocs = make([]*zvec.Doc, 0, len(prepped))
	}
	defer func() {
		for _, doc := range zdocs {
			doc.Destroy()
		}
	}()

	for i := range prepped {
		p := &prepped[i]
		d := p.doc

		var docID int64
		var oldEmbedding []byte
		err := stmtSelect.QueryRow(d.Key).Scan(&docID, &oldEmbedding)
		existed := err == nil
		if err != nil && err != sql.ErrNoRows {
			return err
		}

		bodyTokens := p.bodyTokens
		if (!d.PreserveBody || !existed) && !p.bodyReady {
			bodyTokens = buildBodySearchTokens(d.Body)
		}

		emb := p.emb
		embBytes := p.embBytes
		if len(emb) != embeddingDim && d.PreserveBody && existed {
			emb = decodeSearchEmbedding(oldEmbedding)
			if len(emb) == embeddingDim {
				embBytes = oldEmbedding
			}
		}
		if len(emb) != embeddingDim {
			emb = EmbedText128(p.metaTokens + " " + bodyTokens)
			embBytes = encodeSearchEmbedding(emb)
		}

		if existed {
			if _, err := stmtUpdateDoc.Exec(d.DocType, d.AgentID, d.EnvID, d.ProjectDir, d.Title, d.Summary, embBytes, docID); err != nil {
				return err
			}
			if _, err := stmtDelTrigram.Exec(docID); err != nil {
				return err
			}
			if _, err := stmtDelTokens.Exec(docID); err != nil {
				return err
			}
		} else {
			res, err := stmtInsertDoc.Exec(d.Key, d.DocType, d.AgentID, d.EnvID, d.ProjectDir, d.Title, d.Summary, embBytes)
			if err != nil {
				return err
			}
			docID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		}
		if _, err := stmtInsTrigram.Exec(docID, d.Title, d.Summary, d.ProjectDir, ""); err != nil {
			return err
		}
		if _, err := stmtInsTokens.Exec(docID, p.metaTokens); err != nil {
			return err
		}
		if !d.PreserveBody || !existed {
			if existed {
				if _, err := stmtDelBodyTokens.Exec(docID); err != nil {
					return err
				}
			}
			if _, err := stmtInsBodyTokens.Exec(docID, bodyTokens); err != nil {
				return err
			}
			if d.DocType != "session" {
				if bodyTokens != "" {
					if _, err := stmtUpsertPreserved.Exec(d.Key, bodyTokens); err != nil {
						return err
					}
				} else if existed {
					if _, err := stmtDelPreserved.Exec(d.Key); err != nil {
						return err
					}
				}
			}
		}
		if s.zvecActive && s.zvecCol != nil {
			zdoc := zvec.NewDoc()
			zdoc.SetPK(d.Key)
			_ = zdoc.AddStringField("doc_type", d.DocType)
			_ = zdoc.AddStringField("agent_id", d.AgentID)
			_ = zdoc.AddStringField("env_id", d.EnvID)
			_ = zdoc.AddVectorFP32Field("embedding", emb)
			zdocs = append(zdocs, zdoc)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(zdocs) > 0 {
		if _, err := s.zvecCol.Upsert(zdocs); err != nil {
			return err
		}
	}
	return nil
}

func encodeSearchEmbedding(embedding []float32) []byte {
	raw := make([]byte, len(embedding)*4)
	for i, value := range embedding {
		binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(value))
	}
	return raw
}

func decodeSearchEmbedding(raw []byte) []float32 {
	if len(raw) != embeddingDim*4 {
		return nil
	}
	embedding := make([]float32, embeddingDim)
	for i := range embedding {
		embedding[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return embedding
}

// DeleteDoc 从双引擎索引中移除指定文档
func (s *SearchEngine) DeleteDoc(key string) error {
	if s == nil || strings.TrimSpace(key) == "" {
		return nil
	}
	return s.DeleteDocsBatch([]string{key})
}

// DeleteDocsBatch 在一个事务中同时删除元数据和正文倒排。
func (s *SearchEngine) DeleteDocsBatch(keys []string) error {
	if s == nil || len(keys) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return fmt.Errorf("search engine is opened in read-only mode")
	}
	if s.closed || s.ftsDB == nil {
		return fmt.Errorf("搜索引擎已关闭")
	}
	tx, err := s.ftsDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var cleanKeys []string
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		cleanKeys = append(cleanKeys, key)
		var docID int64
		err := tx.QueryRow(`SELECT doc_id FROM search_docs WHERE doc_key=?`, key).Scan(&docID)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		for _, table := range []string{"search_fts_trigram", "search_fts_tokens", "search_fts_body_tokens"} {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE rowid=?", docID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM search_preserved_bodies WHERE doc_key=?`, key); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM search_docs WHERE doc_id=?`, docID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(cleanKeys) > 0 && s.zvecActive && s.zvecCol != nil {
		_, err := s.zvecCol.Delete(cleanKeys)
		return err
	}
	return nil
}

// Search 执行混合全文 + 语义向量检索，使用 RRF 融合排序（彻底消除 LIKE 全表扫）
func (s *SearchEngine) Search(q HybridQuery) ([]SearchHit, error) {
	if s == nil {
		return nil, nil
	}
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return nil, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	recallK := limit * 2
	if recallK < 60 {
		recallK = 60
	}

	// 若调用方传入了任意维度外部向量或配置了可选语义 EmbeddingProvider，在加读锁前完成投影/请求
	var precomputedQueryVec []float32
	if len(q.Embedding) > 0 {
		if norm, ok := projectAndNormalizeEmbedding(q.Embedding, embeddingDim); ok {
			precomputedQueryVec = norm
		}
	} else if s.ZvecActive() && s.getEmbeddingProvider() != nil {
		precomputedQueryVec = s.computeProviderEmbedding(text)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return nil, nil
	}

	type acc struct {
		score  float64
		hasFTS bool
		hasVec bool
	}
	scores := make(map[string]*acc, 64)
	addScore := func(key string, rank int, weight float64, isVec bool) {
		if key == "" {
			return
		}
		item := scores[key]
		if item == nil {
			item = &acc{}
			scores[key] = item
		}
		item.score += weight / (rrfK + float64(rank+1))
		if isVec {
			item.hasVec = true
		} else {
			item.hasFTS = true
		}
	}

	// 1. 原生 C SQLite FTS5 trigram（>=3 字符精确中文/代码子串）+ 去重 CJK 2-gram / 英文词项倒排
	ftsKeys := s.queryFTS5Locked(q, recallK)
	for i, k := range ftsKeys {
		addScore(k, i, 1.45, false)
	}

	// 2. Alibaba Zvec Proxima (128 维 HNSW Cosine 语义召回)
	if s.zvecActive && s.zvecCol != nil {
		filterExpr := buildZvecFilter(q)
		qVec := precomputedQueryVec
		if len(qVec) != embeddingDim {
			qVec = EmbedText128(buildSearchTokens(text))
		}
		vq := zvec.NewSearchQuery()
		_ = vq.SetFieldName("embedding")
		_ = vq.SetQueryVector(qVec)
		_ = vq.SetTopK(recallK)
		if filterExpr != "" {
			_ = vq.SetFilter(filterExpr)
		}
		if docs, err := s.zvecCol.Query(vq); err == nil {
			for i, d := range docs {
				// Zvec Cosine 距离越小越相似，过滤掉相似度过低的纯噪声召回
				if d.GetScore() <= 0.68 {
					addScore(d.GetPK(), i, 0.90, true)
				}
			}
			zvec.FreeDocs(docs)
		}
		vq.Destroy()
	}

	if len(scores) == 0 {
		return nil, nil
	}

	// queryFTS5Locked 已在同一把读锁下通过 JOIN search_docs + buildDocFilterSQL 完成存在性与标量过滤；
	// 仅对纯向量召回（!item.hasFTS）的键回查 search_docs，避免 !zvecActive 时冗余二次查询。
	var allowedVec map[string]bool
	if s.zvecActive && s.zvecCol != nil {
		var vecOnlyKeys []string
		for key, item := range scores {
			if !item.hasFTS {
				vecOnlyKeys = append(vecOnlyKeys, key)
			}
		}
		if len(vecOnlyKeys) > 0 {
			allowedVec = s.queryAllowedDocsLocked(q, vecOnlyKeys)
		}
	}

	hits := make([]SearchHit, 0, len(scores))
	for k, item := range scores {
		if !item.hasFTS && !allowedVec[k] {
			continue
		}
		kind := "fts"
		if item.hasFTS && item.hasVec {
			kind = "hybrid"
		} else if item.hasVec {
			kind = "vector"
		}
		hits = append(hits, SearchHit{
			Key:       k,
			Score:     item.score,
			MatchKind: kind,
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Key < hits[j].Key
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func (s *SearchEngine) queryFTS5Locked(q HybridQuery, limit int) []string {
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return nil
	}
	seen := make(map[string]bool, 32)
	var ordered []string
	whereMeta, metaArgs := buildDocFilterSQL("d", q)
	collect := func(query string, args []any) {
		rows, err := s.ftsDB.Query(query, args...)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			if rows.Scan(&key) == nil && !seen[key] {
				seen[key] = true
				ordered = append(ordered, key)
			}
		}
	}

	// 元数据（标题、摘要、路径）保留 trigram 任意子串索引；正文通过轻量去重词项表检索避免膨胀。
	if len([]rune(text)) >= 3 {
		expr := `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
		query := "SELECT d.doc_key FROM search_fts_trigram t JOIN search_docs d ON d.doc_id=t.rowid WHERE search_fts_trigram MATCH ?"
		args := []any{expr}
		if whereMeta != "" {
			query += " AND " + whereMeta
			args = append(args, metaArgs...)
		}
		query += " ORDER BY bm25(search_fts_trigram) ASC LIMIT ?"
		args = append(args, limit)
		collect(query, args)
	}

	// 每个词可位于标题或正文，按文档求交集，保留跨字段多词组合的语义。
	if expr := buildTokenFTSExpr(text); expr != "" {
		var terms []string
		var args []any
		for _, term := range strings.Split(expr, " AND ") {
			terms = append(terms, `SELECT doc_id FROM (
				SELECT rowid AS doc_id FROM search_fts_tokens WHERE search_fts_tokens MATCH ?
				UNION SELECT rowid AS doc_id FROM search_fts_body_tokens WHERE search_fts_body_tokens MATCH ?)`)
			args = append(args, term, term)
		}
		query := "SELECT d.doc_key FROM search_docs d JOIN (" + strings.Join(terms, " INTERSECT ") + ") m ON m.doc_id=d.doc_id"
		if whereMeta != "" {
			query += " WHERE " + whereMeta
			args = append(args, metaArgs...)
		}
		query += " ORDER BY d.doc_id DESC LIMIT ?"
		args = append(args, limit)
		collect(query, args)
	}
	return ordered
}

func (s *SearchEngine) queryAllowedDocsLocked(q HybridQuery, keys []string) map[string]bool {
	whereMeta, metaArgs := buildDocFilterSQL("d", q)
	out := make(map[string]bool, 64)
	for start := 0; start < len(keys); start += 256 {
		batch := keys[start:min(start+256, len(keys))]
		args := make([]any, 0, len(batch)+len(metaArgs))
		for _, key := range batch {
			args = append(args, key)
		}
		query := "SELECT d.doc_key FROM search_docs d WHERE d.doc_key IN (" + strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",") + ")"
		if whereMeta != "" {
			query += " AND " + whereMeta
			args = append(args, metaArgs...)
		}
		rows, err := s.ftsDB.Query(query, args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			var key string
			if rows.Scan(&key) == nil {
				out[key] = true
			}
		}
		_ = rows.Close()
	}
	return out
}

func buildDocFilterSQL(alias string, q HybridQuery) (string, []any) {
	var parts []string
	var args []any
	if v := strings.TrimSpace(q.DocType); v != "" {
		parts = append(parts, alias+".doc_type = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.AgentID); v != "" {
		parts = append(parts, alias+".agent_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.EnvID); v != "" {
		parts = append(parts, alias+".env_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.EnvPrefix); v != "" {
		parts = append(parts, "LOWER("+alias+".env_id) LIKE ?")
		args = append(args, strings.ToLower(v)+"%")
	}
	if v := strings.TrimSpace(q.ProjectDir); v != "" {
		parts = append(parts, "LOWER("+alias+".project_dir) LIKE ?")
		args = append(args, "%"+strings.ToLower(v)+"%")
	}
	return strings.Join(parts, " AND "), args
}

func buildZvecFilter(q HybridQuery) string {
	var parts []string
	quote := func(s string) string {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	if v := strings.TrimSpace(q.DocType); v != "" {
		parts = append(parts, "doc_type = "+quote(v))
	}
	if v := strings.TrimSpace(q.AgentID); v != "" {
		parts = append(parts, "agent_id = "+quote(v))
	}
	if v := strings.TrimSpace(q.EnvID); v != "" {
		parts = append(parts, "env_id = "+quote(v))
	}
	return strings.Join(parts, " AND ")
}

// GetDocsMeta 批量查询已索引文档的元数据（涵盖 session / rule / skill）
func (s *SearchEngine) GetDocsMeta(keys []string) (map[string]SearchDocMeta, error) {
	if s == nil || len(keys) == 0 {
		return map[string]SearchDocMeta{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return map[string]SearchDocMeta{}, nil
	}
	placeholders := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		clean := strings.TrimSpace(k)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		placeholders = append(placeholders, "?")
		args = append(args, clean)
	}
	if len(args) == 0 {
		return map[string]SearchDocMeta{}, nil
	}
	rows, err := s.ftsDB.Query(
		`SELECT doc_key, doc_type, agent_id, env_id, title, summary, project_dir FROM search_docs WHERE doc_key IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]SearchDocMeta, len(args))
	for rows.Next() {
		var m SearchDocMeta
		if err := rows.Scan(&m.Key, &m.DocType, &m.AgentID, &m.EnvID, &m.Title, &m.Summary, &m.ProjectDir); err != nil {
			return nil, err
		}
		out[m.Key] = m
	}
	return out, rows.Err()
}

// DocCount 返回已索引文档总数
func (s *SearchEngine) DocCount() int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.ftsDB == nil {
		return 0
	}
	var cnt int64
	_ = s.ftsDB.QueryRow(`SELECT COUNT(*) FROM search_docs`).Scan(&cnt)
	return cnt
}

// Optimize 主动刷盘、合并 FTS5 倒排段并收缩 WAL 体积
func (s *SearchEngine) Optimize() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readOnly {
		return nil
	}
	if s.zvecActive && s.zvecCol != nil {
		_ = s.zvecCol.Flush()
		_ = s.zvecCol.Optimize()
	}
	if s.ftsDB != nil {
		_, _ = s.ftsDB.Exec(`INSERT INTO search_fts_trigram(search_fts_trigram) VALUES('optimize');`)
		_, _ = s.ftsDB.Exec(`INSERT INTO search_fts_tokens(search_fts_tokens) VALUES('optimize');`)
		_, _ = s.ftsDB.Exec(`INSERT INTO search_fts_body_tokens(search_fts_body_tokens) VALUES('optimize');`)
		_, _ = s.ftsDB.Exec(`PRAGMA incremental_vacuum;`)
		_, _ = s.ftsDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	}
	return nil
}

type preservedSearchDoc struct {
	DocID      int64
	Key        string
	DocType    string
	AgentID    string
	EnvID      string
	ProjectDir string
	Title      string
	Summary    string
	Embedding  []byte
	BodyTokens string
}

// sqliteReadOnlyAllowTempURI 以 mode=ro 只读挂载主库文件，但刻意不设置 _query_only=1，
// 以便连接在内存 temp 库中创建临时 fts5vocab 虚拟表恢复旧版正文倒排词项，同时绝不修改主库文件。
func sqliteReadOnlyAllowTempURI(dbPath string) string {
	slashPath := filepath.ToSlash(dbPath)
	replacer := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")
	return "file:" + replacer.Replace(slashPath) + "?mode=ro&_busy_timeout=4000"
}

func snapshotNonSessionDocsFromPath(ftsDBPath string) ([]preservedSearchDoc, error) {
	db, err := sql.Open("sqlite3", sqliteReadOnlyAllowTempURI(ftsDBPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	// 强制单连接 + 内存临时库，确保 CREATE VIRTUAL TABLE temp._rebuild_body_vocab 与后续 SELECT 复用同一连接。
	db.SetMaxOpenConns(1)
	_, _ = db.Exec(`PRAGMA temp_store = MEMORY;`)
	return snapshotNonSessionDocsFromDB(db)
}

func snapshotNonSessionDocsFromDB(db *sql.DB) ([]preservedSearchDoc, error) {
	if db == nil {
		return nil, nil
	}
	var docsTable string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='search_docs'`).Scan(&docsTable); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		// 无法读取 sqlite_master（如损坏文件）时允许继续走重建流程
		return nil, nil
	}
	rows, err := db.Query(`SELECT doc_id, doc_key, doc_type, agent_id, env_id, project_dir, title, summary, embedding FROM search_docs WHERE doc_type <> 'session'`)
	if err != nil {
		return nil, fmt.Errorf("failed to query non-session search docs: %w", err)
	}
	var docs []preservedSearchDoc
	for rows.Next() {
		var d preservedSearchDoc
		if rows.Scan(&d.DocID, &d.Key, &d.DocType, &d.AgentID, &d.EnvID, &d.ProjectDir, &d.Title, &d.Summary, &d.Embedding) != nil {
			continue
		}
		if strings.TrimSpace(d.Key) != "" {
			docs = append(docs, d)
		}
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil, fmt.Errorf("failed to scan non-session search docs: %w", rowsErr)
	}
	if len(docs) == 0 {
		return nil, nil
	}

	// 1. 优先读取 search_preserved_bodies 中保存的精确正文词项
	savedBodies := make(map[string]string, len(docs))
	if bRows, bErr := db.Query(`SELECT doc_key, body_tokens FROM search_preserved_bodies`); bErr == nil {
		for bRows.Next() {
			var k, toks string
			if bRows.Scan(&k, &toks) == nil && k != "" {
				savedBodies[k] = toks
			}
		}
		_ = bRows.Close()
	}

	var missingIDs []int64
	for i := range docs {
		if toks, ok := savedBodies[docs[i].Key]; ok && toks != "" {
			docs[i].BodyTokens = toks
		} else {
			missingIDs = append(missingIDs, docs[i].DocID)
		}
	}

	// 2. 兼容升级自旧版（尚未建立 search_preserved_bodies）的数据库：通过 SQLite fts5vocab 恢复已有正文倒排词项
	if len(missingIDs) > 0 {
		recovered, recErr := recoverBodyTokensViaVocab(db, missingIDs)
		if recErr != nil {
			return nil, recErr
		}
		for i := range docs {
			if docs[i].BodyTokens == "" {
				if toks := recovered[docs[i].DocID]; toks != "" {
					docs[i].BodyTokens = toks
				}
			}
		}
	}
	return docs, nil
}

func recoverBodyTokensViaVocab(db *sql.DB, docIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(docIDs))
	if db == nil || len(docIDs) == 0 {
		return out, nil
	}
	var srcTables []string
	for _, cand := range []string{"search_fts_body_tokens", "search_fts_body"} {
		var name string
		if db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, cand).Scan(&name) == nil && name == cand {
			srcTables = append(srcTables, cand)
		}
	}
	if len(srcTables) == 0 {
		return out, nil
	}

	perDoc := make(map[int64][]string, len(docIDs))
	seen := make(map[int64]map[string]struct{}, len(docIDs))
	addTerm := func(id int64, term string) {
		if term == "" {
			return
		}
		m := seen[id]
		if m == nil {
			m = make(map[string]struct{}, 32)
			seen[id] = m
		}
		if _, dup := m[term]; dup {
			return
		}
		m[term] = struct{}{}
		perDoc[id] = append(perDoc[id], term)
	}

	recoverFromTable := func(srcTable string, targetIDs []int64) error {
		if len(targetIDs) == 0 {
			return nil
		}
		var schema string
		if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE name=?`, srcTable).Scan(&schema); err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(schema), "trigram") {
			return recoverTrigramBodyTokens(db, srcTable, targetIDs, addTerm)
		}
		placeholders := make([]string, len(targetIDs))
		idArgs := make([]any, len(targetIDs))
		for i, id := range targetIDs {
			placeholders[i] = "?"
			idArgs[i] = id
		}
		inClause := strings.Join(placeholders, ",")

		// 1. 优先尝试 fts5vocab(main, ..., instance)（适用于旧版 v3 等保留位置/列详情的 FTS5 表）
		_, _ = db.Exec(`DROP TABLE IF EXISTS temp._rebuild_body_vocab`)
		if _, err := db.Exec(`CREATE VIRTUAL TABLE temp._rebuild_body_vocab USING fts5vocab(main, ` + srcTable + `, instance)`); err == nil {
			defer func() { _, _ = db.Exec(`DROP TABLE IF EXISTS temp._rebuild_body_vocab`) }()
			q := `SELECT doc, term FROM temp._rebuild_body_vocab WHERE doc IN (` + inClause + `)`
			rows, qerr := db.Query(q, idArgs...)
			if qerr != nil {
				return fmt.Errorf("failed to query fts5vocab instance table for %s: %w", srcTable, qerr)
			}
			for rows.Next() {
				var id int64
				var term string
				if rows.Scan(&id, &term) == nil {
					addTerm(id, term)
				}
			}
			rerr := rows.Err()
			_ = rows.Close()
			if rerr != nil {
				return fmt.Errorf("failed to scan fts5vocab instance rows for %s: %w", srcTable, rerr)
			}
			return nil
		}

		// 2. detail=none（如 v4 search_fts_body_tokens）不支持 instance 视图：
		//    使用 row 视图枚举唯一词项，并通过批量 OR + 二分过滤精准反查目标非会话文档的倒排词项。
		if _, err := db.Exec(`CREATE VIRTUAL TABLE temp._rebuild_body_vocab USING fts5vocab(main, ` + srcTable + `, row)`); err != nil {
			return fmt.Errorf("failed to create temp fts5vocab table for %s: %w", srcTable, err)
		}
		defer func() { _, _ = db.Exec(`DROP TABLE IF EXISTS temp._rebuild_body_vocab`) }()

		tRows, err := db.Query(`SELECT term FROM temp._rebuild_body_vocab`)
		if err != nil {
			return fmt.Errorf("failed to query fts5vocab row table for %s: %w", srcTable, err)
		}
		var allTerms []string
		for tRows.Next() {
			var term string
			if tRows.Scan(&term) == nil && term != "" {
				allTerms = append(allTerms, term)
				if len(allTerms) >= 200000 {
					break
				}
			}
		}
		tErr := tRows.Err()
		_ = tRows.Close()
		if tErr != nil {
			return fmt.Errorf("failed to scan fts5vocab row table for %s: %w", srcTable, tErr)
		}
		if len(allTerms) == 0 {
			return nil
		}

		matchSQL := `SELECT rowid FROM ` + srcTable + ` WHERE ` + srcTable + ` MATCH ? AND rowid IN (` + inClause + `)`
		stmt, err := db.Prepare(matchSQL)
		if err != nil {
			return fmt.Errorf("failed to prepare fts5vocab match query for %s: %w", srcTable, err)
		}
		defer stmt.Close()

		matchBatch := func(terms []string) []int64 {
			var expr strings.Builder
			for i, t := range terms {
				if i > 0 {
					expr.WriteString(" OR ")
				}
				expr.WriteByte('"')
				expr.WriteString(strings.ReplaceAll(t, `"`, `""`))
				expr.WriteByte('"')
			}
			args := make([]any, 0, 1+len(idArgs))
			args = append(args, expr.String())
			args = append(args, idArgs...)
			rows, qerr := stmt.Query(args...)
			if qerr != nil {
				return nil
			}
			defer rows.Close()
			var matched []int64
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					matched = append(matched, id)
				}
			}
			return matched
		}

		var bisect func(terms []string)
		bisect = func(terms []string) {
			if len(terms) == 0 {
				return
			}
			hits := matchBatch(terms)
			if len(hits) == 0 {
				return
			}
			if len(terms) == 1 {
				for _, id := range hits {
					addTerm(id, terms[0])
				}
				return
			}
			mid := len(terms) / 2
			bisect(terms[:mid])
			bisect(terms[mid:])
		}

		const batchSize = 64
		for i := 0; i < len(allTerms); i += batchSize {
			end := i + batchSize
			if end > len(allTerms) {
				end = len(allTerms)
			}
			bisect(allTerms[i:end])
		}
		return nil
	}

	// 依次扫描现存的新旧正文倒排表（延迟迁移后可能同时存在 search_fts_body_tokens 与旧版 search_fts_body），
	// 对尚未恢复词项的文档继续回退扫描旧表，避免空新表遮蔽旧表词项。
	pendingIDs := docIDs
	for _, srcTable := range srcTables {
		if err := recoverFromTable(srcTable, pendingIDs); err != nil {
			return nil, err
		}
		nextPending := make([]int64, 0, len(pendingIDs))
		for _, id := range pendingIDs {
			if len(perDoc[id]) == 0 {
				nextPending = append(nextPending, id)
			}
		}
		pendingIDs = nextPending
		if len(pendingIDs) == 0 {
			break
		}
	}

	for id, terms := range perDoc {
		out[id] = strings.Join(terms, " ")
	}
	return out, nil
}

func (s *SearchEngine) restorePreservedDocsLocked(docs []preservedSearchDoc) error {
	if s == nil || s.ftsDB == nil || len(docs) == 0 {
		return nil
	}
	tx, err := s.ftsDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var zdocs []*zvec.Doc
	defer func() {
		for _, doc := range zdocs {
			doc.Destroy()
		}
	}()

	for _, d := range docs {
		key := strings.TrimSpace(d.Key)
		if key == "" {
			continue
		}
		docType := strings.TrimSpace(d.DocType)
		if docType == "" {
			docType = "ssh_log"
		}
		metaText := strings.Join([]string{d.Title, d.Summary, d.ProjectDir}, "\n")
		metaTokens := buildSearchTokens(metaText)
		emb := decodeSearchEmbedding(d.Embedding)
		if len(emb) != embeddingDim {
			emb = EmbedText128(metaTokens + " " + d.BodyTokens)
		}
		embBytes := encodeSearchEmbedding(emb)

		res, err := tx.Exec(`INSERT INTO search_docs(doc_key,doc_type,agent_id,env_id,project_dir,title,summary,embedding) VALUES(?,?,?,?,?,?,?,?)`,
			key, docType, d.AgentID, d.EnvID, d.ProjectDir, d.Title, d.Summary, embBytes)
		if err != nil {
			return err
		}
		docID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO search_fts_trigram(rowid,title,summary,project_dir,snippet) VALUES(?,?,?,?,?)`,
			docID, d.Title, d.Summary, d.ProjectDir, ""); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO search_fts_tokens(rowid,tokens) VALUES(?,?)`, docID, metaTokens); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO search_fts_body_tokens(rowid,tokens) VALUES(?,?)`, docID, d.BodyTokens); err != nil {
			return err
		}
		if d.BodyTokens != "" {
			if _, err := tx.Exec(`INSERT INTO search_preserved_bodies(doc_key, body_tokens) VALUES(?, ?) ON CONFLICT(doc_key) DO UPDATE SET body_tokens=excluded.body_tokens`,
				key, d.BodyTokens); err != nil {
				return err
			}
		}
		if s.zvecActive && s.zvecCol != nil {
			zdoc := zvec.NewDoc()
			zdoc.SetPK(key)
			_ = zdoc.AddStringField("doc_type", docType)
			_ = zdoc.AddStringField("agent_id", d.AgentID)
			_ = zdoc.AddStringField("env_id", d.EnvID)
			_ = zdoc.AddVectorFP32Field("embedding", emb)
			zdocs = append(zdocs, zdoc)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(zdocs) > 0 {
		if _, err := s.zvecCol.Upsert(zdocs); err != nil {
			return err
		}
	}
	return nil
}

// RebuildCompact 删除并重建当前搜索索引为紧凑 v4 结构（无正文 trigram 写放大、启用 incremental auto_vacuum），
// 自动保留 ssh_log / rule / skill 等非会话检索文档；当底层数据库文件被其他进程（如 MCP 只读连接）占用导致无法删除时，
// 恢复原库连接并明确返回错误，绝不假报成功。
func (s *SearchEngine) RebuildCompact() (beforeBytes, afterBytes int64, err error) {
	if s == nil {
		return 0, 0, fmt.Errorf("search engine unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return 0, 0, fmt.Errorf("search engine is opened in read-only mode")
	}
	if s.closed {
		return 0, 0, fmt.Errorf("search engine closed")
	}
	beforeBytes = s.diskBytesLocked()
	preserved, snapErr := snapshotNonSessionDocsFromDB(s.ftsDB)
	if snapErr != nil {
		return beforeBytes, beforeBytes, fmt.Errorf("failed to snapshot non-session search docs before rebuild: %w", snapErr)
	}

	if s.ftsPath == "" || s.ftsPath == ":memory:" {
		if s.ftsDB != nil {
			for _, stmt := range []string{
				`DROP TABLE IF EXISTS search_fts_body;`,
				`DROP TABLE IF EXISTS search_fts_body_tokens;`,
				`DROP TABLE IF EXISTS search_fts_tokens;`,
				`DROP TABLE IF EXISTS search_fts_trigram;`,
				`DROP TABLE IF EXISTS search_preserved_bodies;`,
				`DROP TABLE IF EXISTS search_docs;`,
				`DROP TABLE IF EXISTS sessions_meta;`,
				`DROP TABLE IF EXISTS search_meta;`,
			} {
				_, _ = s.ftsDB.Exec(stmt)
			}
			if err := s.initFTSSchema(); err != nil {
				return beforeBytes, 0, err
			}
			if len(preserved) > 0 {
				if err := s.restorePreservedDocsLocked(preserved); err != nil {
					return beforeBytes, 0, err
				}
			}
			s.rebuilt = true
		}
		return beforeBytes, 0, nil
	}

	if s.ftsDB != nil {
		if err := s.ftsDB.Close(); err != nil {
			return beforeBytes, beforeBytes, err
		}
		s.ftsDB = nil
	}

	rebuildErr := replaceCompactFTSFile(s.ftsPath, preserved)
	ftsDB, openErr := openFTSDB(s.ftsPath)
	s.ftsDB = ftsDB
	if rebuildErr != nil {
		return beforeBytes, s.diskBytesLocked(), fmt.Errorf("search index rebuild failed; original database retained: %w", rebuildErr)
	}
	if openErr != nil {
		return beforeBytes, s.diskBytesLocked(), openErr
	}
	// 正文瘦身只替换 SQLite 索引；向量集合保持原有主键与数据，避免跨引擎失败时误删唯一副本。
	s.restorePreservedVectors(preserved)
	s.rebuilt = true
	afterBytes = s.diskBytesLocked()
	return beforeBytes, afterBytes, nil
}

// DiskBytes 返回检索索引总磁盘占用
func (s *SearchEngine) DiskBytes() int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.diskBytesLocked()
}

func (s *SearchEngine) diskBytesLocked() int64 {
	var total int64
	if s.ftsPath != "" && s.ftsPath != ":memory:" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if info, err := os.Stat(s.ftsPath + suffix); err == nil {
				total += info.Size()
			}
		}
	}
	if s.zvecDir != "" {
		total += dirSizeBytes(s.zvecDir)
	}
	return total
}

// Close 优雅刷盘并关闭 Zvec 集合与 FTS5 数据库
func (s *SearchEngine) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.zvecCol != nil {
		_ = s.zvecCol.Flush()
		_ = s.zvecCol.Close()
		s.zvecCol = nil
		s.zvecActive = false
	}
	if s.ftsDB != nil {
		if !s.readOnly {
			_, _ = s.ftsDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
		}
		return s.ftsDB.Close()
	}
	return nil
}

// --- 多语种去重切词与离线 128 维语义特征哈希 ---

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

const (
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

func fnv64aBytes(b []byte) uint64 {
	h := fnvOffset64
	for _, c := range b {
		h ^= uint64(c)
		h *= fnvPrime64
	}
	return h
}

func fnv64aTilde3(a, b, c byte) uint64 {
	h := fnvOffset64
	h ^= '~'
	h *= fnvPrime64
	h ^= uint64(a)
	h *= fnvPrime64
	h ^= uint64(b)
	h *= fnvPrime64
	h ^= uint64(c)
	h *= fnvPrime64
	return h
}

func visitSearchTokensBytes(text string, emit func(raw []byte, allASCII bool) bool) bool {
	var wordBuf [72]byte
	wordLen := 0
	wordASCII := true
	var cjkBuf [8]byte
	var prevCJK rune
	cjkCount := 0

	flushWord := func() bool {
		if wordLen >= 2 && wordLen <= 64 {
			if !emit(wordBuf[:wordLen], wordASCII) {
				wordLen = 0
				wordASCII = true
				return false
			}
		}
		wordLen = 0
		wordASCII = true
		return true
	}
	flushCJK := func() bool {
		if cjkCount == 1 {
			n := utf8.EncodeRune(cjkBuf[:], prevCJK)
			if !emit(cjkBuf[:n], false) {
				cjkCount = 0
				return false
			}
		}
		cjkCount = 0
		return true
	}

	for _, r := range text {
		if r < 0x80 {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				if !flushCJK() {
					return false
				}
				if wordLen <= 68 {
					wordBuf[wordLen] = byte(r)
					wordLen++
				}
			} else {
				if !flushWord() {
					return false
				}
				if !flushCJK() {
					return false
				}
			}
			continue
		}
		switch {
		case isCJK(r):
			if !flushWord() {
				return false
			}
			if cjkCount > 0 {
				n1 := utf8.EncodeRune(cjkBuf[:], prevCJK)
				n2 := utf8.EncodeRune(cjkBuf[n1:], r)
				if !emit(cjkBuf[:n1+n2], false) {
					return false
				}
			}
			prevCJK = r
			cjkCount++
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if !flushCJK() {
				return false
			}
			if wordLen <= 68 {
				wordASCII = false
				wordLen += utf8.EncodeRune(wordBuf[wordLen:], r)
			}
		default:
			if !flushWord() {
				return false
			}
			if !flushCJK() {
				return false
			}
		}
	}
	if !flushWord() {
		return false
	}
	return flushCJK()
}

func emitCamelSubTokensBytes(raw []byte, lowerBuf []byte, emit func(tok []byte) bool) bool {
	if len(raw) < 4 {
		return true
	}
	hasUpper := false
	hasLower := false
	for _, b := range raw {
		if b >= 0x80 {
			return true
		}
		if b >= 'A' && b <= 'Z' {
			hasUpper = true
		} else if b >= 'a' && b <= 'z' {
			hasLower = true
		}
	}
	if !hasUpper || !hasLower {
		return true
	}
	emitLowerSlice := func(seg []byte) bool {
		for i, b := range seg {
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			lowerBuf[i] = b
		}
		return emit(lowerBuf[:len(seg)])
	}
	start := 0
	for i := 1; i < len(raw); i++ {
		prev := raw[i-1]
		curr := raw[i]
		isBoundary := (prev >= 'a' && prev <= 'z' && curr >= 'A' && curr <= 'Z') ||
			((prev >= 'A' && prev <= 'Z' || prev >= 'a' && prev <= 'z') && curr >= '0' && curr <= '9') ||
			(prev >= '0' && prev <= '9' && (curr >= 'A' && curr <= 'Z' || curr >= 'a' && curr <= 'z'))
		if isBoundary {
			if i-start >= 2 {
				if !emitLowerSlice(raw[start:i]) {
					return false
				}
			}
			start = i
		}
	}
	if len(raw)-start >= 2 && start > 0 {
		return emitLowerSlice(raw[start:])
	}
	return true
}

// isBodyNoiseBytes 过滤长哈希、纯数字超长串、重复字符垃圾以及高熵 base64/JWT 噪声块，防止正文倒排表无界膨胀。
func isBodyNoiseBytes(tok []byte) bool {
	n := len(tok)
	if n < 10 {
		return false
	}
	allASCII := true
	allHex := true
	allDigit := true
	hasLetter := false
	hasDigit := false
	var distinct [2]byte
	distinctCnt := 0
	for i := 0; i < n; i++ {
		b := tok[i]
		if b >= 0x80 {
			allASCII = false
			break
		}
		if b >= '0' && b <= '9' {
			hasDigit = true
		} else {
			allDigit = false
			if b >= 'a' && b <= 'z' {
				hasLetter = true
				if b > 'f' {
					allHex = false
				}
			} else {
				allHex = false
			}
		}
		if distinctCnt == 0 {
			distinct[0] = b
			distinctCnt = 1
		} else if distinctCnt == 1 && b != distinct[0] {
			distinct[1] = b
			distinctCnt = 2
		} else if distinctCnt == 2 && b != distinct[0] && b != distinct[1] {
			distinctCnt = 3
		}
	}
	if !allASCII {
		return false
	}
	if distinctCnt <= 2 {
		return true
	}
	if allDigit && n >= 14 {
		return true
	}
	if allHex && n >= 24 {
		return true
	}
	if n >= 36 && hasLetter && hasDigit {
		return true
	}
	return false
}

// buildSearchTokens 流式去重，保留全部独特词；不缓存重复日志的逐词中间数组。
func buildSearchTokens(text string) string {
	seen := make(map[string]struct{}, 256)
	var out strings.Builder
	var lowerBuf [72]byte
	var subBuf [72]byte
	addBytes := func(tok []byte) bool {
		if _, dup := seen[string(tok)]; dup {
			return true
		}
		s := string(tok)
		seen[s] = struct{}{}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(s)
		return true
	}
	visitSearchTokensBytes(text, func(raw []byte, allASCII bool) bool {
		if allASCII {
			hasUpper := false
			hasLower := false
			for i, b := range raw {
				if b >= 'A' && b <= 'Z' {
					hasUpper = true
					lowerBuf[i] = b + ('a' - 'A')
				} else {
					if b >= 'a' && b <= 'z' {
						hasLower = true
					}
					lowerBuf[i] = b
				}
			}
			addBytes(lowerBuf[:len(raw)])
			if hasUpper && hasLower {
				emitCamelSubTokensBytes(raw, subBuf[:], addBytes)
			}
			return true
		}
		r0, _ := utf8.DecodeRune(raw)
		if isCJK(r0) {
			addBytes(raw)
			return true
		}
		low := strings.ToLower(string(raw))
		if _, dup := seen[low]; !dup {
			seen[low] = struct{}{}
			if out.Len() > 0 {
				out.WriteByte(' ')
			}
			out.WriteString(low)
		}
		return true
	})
	return out.String()
}

// buildBodySearchTokens 面向正文构建去噪、去重的紧凑词项集：
// 过滤哈希/长数字/高熵 base64 与重复字符噪声，流式去重保留全部有效正文词项（配合 detail=none 无位置表膨胀）。
func buildBodySearchTokens(body string) string {
	if strings.TrimSpace(body) == "" {
		return ""
	}
	seen := make(map[string]struct{}, 512)
	var out strings.Builder
	var lowerBuf [72]byte
	var subBuf [72]byte
	addBytes := func(tok []byte) bool {
		if isBodyNoiseBytes(tok) {
			return true
		}
		if _, dup := seen[string(tok)]; dup {
			return true
		}
		s := string(tok)
		seen[s] = struct{}{}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(s)
		return true
	}
	visitSearchTokensBytes(body, func(raw []byte, allASCII bool) bool {
		if allASCII {
			hasUpper := false
			hasLower := false
			for i, b := range raw {
				if b >= 'A' && b <= 'Z' {
					hasUpper = true
					lowerBuf[i] = b + ('a' - 'A')
				} else {
					if b >= 'a' && b <= 'z' {
						hasLower = true
					}
					lowerBuf[i] = b
				}
			}
			low := lowerBuf[:len(raw)]
			if isBodyNoiseBytes(low) {
				return true
			}
			addBytes(low)
			if hasUpper && hasLower {
				emitCamelSubTokensBytes(raw, subBuf[:], addBytes)
			}
			return true
		}
		r0, _ := utf8.DecodeRune(raw)
		if isCJK(r0) {
			addBytes(raw)
			return true
		}
		low := strings.ToLower(string(raw))
		if _, dup := seen[low]; !dup {
			seen[low] = struct{}{}
			if out.Len() > 0 {
				out.WriteByte(' ')
			}
			out.WriteString(low)
		}
		return true
	})
	return out.String()
}

func buildTokenFTSExpr(query string) string {
	var lowerBuf [72]byte
	seen := make(map[string]struct{}, 12)
	parts := make([]string, 0, 12)
	visitSearchTokensBytes(query, func(raw []byte, allASCII bool) bool {
		var (
			tokStr  string
			isCJKTk bool
		)
		if allASCII {
			for i, b := range raw {
				if b >= 'A' && b <= 'Z' {
					b += 'a' - 'A'
				}
				lowerBuf[i] = b
			}
			low := lowerBuf[:len(raw)]
			if _, dup := seen[string(low)]; dup {
				return true
			}
			tokStr = string(low)
		} else {
			r0, _ := utf8.DecodeRune(raw)
			if isCJK(r0) {
				isCJKTk = true
				if _, dup := seen[string(raw)]; dup {
					return true
				}
				tokStr = string(raw)
			} else {
				tokStr = strings.ToLower(string(raw))
				if _, dup := seen[tokStr]; dup {
					return true
				}
			}
		}
		seen[tokStr] = struct{}{}
		esc := strings.ReplaceAll(tokStr, `"`, `""`)
		if esc != "" {
			// CJK 1–2 字词项在倒排表中为精确词项，禁止追加前缀通配符 * 触发 FTS5 全词典前缀扫
			if isCJKTk {
				parts = append(parts, `"`+esc+`"`)
			} else {
				parts = append(parts, `"`+esc+`"*`)
			}
		}
		return len(parts) < 12
	})
	return strings.Join(parts, " AND ")
}

// EmbedText128 生成离线确定性 128 维 L2 归一化特征向量（兼顾 CJK 2/3-gram 与英文词干子串）
func EmbedText128(text string) []float32 {
	vec := make([]float32, embeddingDim)
	var lowerBuf [72]byte
	hasTokens := false
	addHash := func(v uint64, weight float32) {
		idx := int(v % embeddingDim)
		sign := float32(1.0)
		if (v>>63)&1 == 1 {
			sign = -1.0
		}
		vec[idx] += sign * weight
	}
	visitSearchTokensBytes(text, func(raw []byte, allASCII bool) bool {
		hasTokens = true
		var tok []byte
		if allASCII {
			for i, b := range raw {
				if b >= 'A' && b <= 'Z' {
					b += 'a' - 'A'
				}
				lowerBuf[i] = b
			}
			tok = lowerBuf[:len(raw)]
		} else {
			r0, _ := utf8.DecodeRune(raw)
			if isCJK(r0) {
				tok = raw
			} else {
				tok = []byte(strings.ToLower(string(raw)))
			}
		}
		addHash(fnv64aBytes(tok), 1.0)
		// 对长英文词补充 3-gram 字符特征，提升拼写变体与词根语义召回
		if len(tok) >= 5 && !isCJK(rune(tok[0])) {
			for i := 0; i <= len(tok)-3 && i < 12; i++ {
				addHash(fnv64aTilde3(tok[i], tok[i+1], tok[i+2]), 0.35)
			}
		}
		return true
	})
	if !hasTokens {
		vec[0] = 1
		return vec
	}
	var normSq float64
	for _, x := range vec {
		normSq += float64(x) * float64(x)
	}
	if normSq <= 1e-12 {
		vec[0] = 1
		return vec
	}
	inv := float32(1.0 / math.Sqrt(normSq))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

// --- 可选外部语义 EmbeddingProvider（OpenAI /v1/embeddings 与 Ollama /api/embeddings）---

// NewHTTPEmbeddingProvider 构造通用 HTTP 语义向量提供者（兼容 OpenAI /v1/embeddings 与 Ollama /api/embeddings，带 3s 有界超时）
func NewHTTPEmbeddingProvider(endpoint, apiKey, model string) func(ctx context.Context, text string) ([]float32, error) {
	rawURL := strings.TrimSpace(endpoint)
	if rawURL == "" {
		return nil
	}
	lower := strings.ToLower(rawURL)
	isOllamaLegacy := strings.Contains(lower, "/api/embeddings")
	isOllamaEmbed := !isOllamaLegacy && strings.Contains(lower, "/api/embed")
	if !isOllamaLegacy && !isOllamaEmbed && !strings.Contains(lower, "/embeddings") {
		trimmed := strings.TrimRight(rawURL, "/")
		if strings.HasSuffix(strings.ToLower(trimmed), "/v1") {
			rawURL = trimmed + "/embeddings"
		} else {
			rawURL = trimmed + "/v1/embeddings"
		}
	}
	cleanKey := strings.TrimSpace(apiKey)
	cleanModel := strings.TrimSpace(model)
	client := &http.Client{Timeout: 3 * time.Second}

	return func(ctx context.Context, text string) ([]float32, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()

		inputText := truncateEmbeddingInput(strings.TrimSpace(text), 8192)
		if inputText == "" {
			return nil, fmt.Errorf("embedding input text is empty")
		}

		payload := map[string]any{}
		if cleanModel != "" {
			payload["model"] = cleanModel
		}
		if isOllamaLegacy {
			payload["prompt"] = inputText
		} else {
			payload["input"] = inputText
		}
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, rawURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if cleanKey != "" {
			req.Header.Set("Authorization", "Bearer "+cleanKey)
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(respRaw))
			if len(msg) > 200 {
				msg = msg[:200]
			}
			return nil, fmt.Errorf("embedding HTTP %d: %s", resp.StatusCode, msg)
		}

		var parsed struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
			Embedding  []float32   `json:"embedding"`
			Embeddings [][]float32 `json:"embeddings"`
		}
		if err := json.Unmarshal(respRaw, &parsed); err != nil {
			return nil, fmt.Errorf("decode embedding response: %w", err)
		}
		if len(parsed.Data) > 0 && len(parsed.Data[0].Embedding) > 0 {
			return parsed.Data[0].Embedding, nil
		}
		if len(parsed.Embedding) > 0 {
			return parsed.Embedding, nil
		}
		if len(parsed.Embeddings) > 0 && len(parsed.Embeddings[0]) > 0 {
			return parsed.Embeddings[0], nil
		}
		return nil, fmt.Errorf("embedding response contains no vector")
	}
}

func truncateEmbeddingInput(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count >= maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func splitMix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// projectAndNormalizeEmbedding 将任意维度向量确定性投影并 L2 归一化为 targetDim 维，确保与 Zvec 128 维索引零冲突
func projectAndNormalizeEmbedding(vec []float32, targetDim int) ([]float32, bool) {
	if len(vec) == 0 || targetDim <= 0 {
		return nil, false
	}
	out := make([]float32, targetDim)
	if len(vec) <= targetDim {
		for i, v := range vec {
			if !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) {
				out[i] = v
			}
		}
	} else {
		for i, v := range vec {
			if v == 0 || math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				continue
			}
			h := splitMix64(uint64(i))
			idx := int(h % uint64(targetDim))
			if (h>>63)&1 == 1 {
				out[idx] -= v
			} else {
				out[idx] += v
			}
		}
	}
	var normSq float64
	for _, x := range out {
		normSq += float64(x) * float64(x)
	}
	if normSq <= 1e-12 || math.IsNaN(normSq) || math.IsInf(normSq, 0) {
		return nil, false
	}
	inv := float32(1.0 / math.Sqrt(normSq))
	for i := range out {
		out[i] *= inv
	}
	return out, true
}
