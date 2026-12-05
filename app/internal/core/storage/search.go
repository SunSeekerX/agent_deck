package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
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

	_ "github.com/mattn/go-sqlite3"
	zvec "github.com/zvec-ai/zvec-go"
)

const (
	embeddingDim     = 128
	rrfK             = 60.0
	ftsSchemaVersion = "v3_complete_body"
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
	if ftsDBPath != ":memory:" {
		if needsFTSRebuild(ftsDBPath) {
			removeSQLiteFiles(ftsDBPath)
			rebuilt = true
		}
	}

	ftsDB, err := openFTSDB(ftsDBPath)
	if err != nil {
		return nil, err
	}

	se := &SearchEngine{
		zvecDir: zvecDir,
		ftsPath: ftsDBPath,
		ftsDB:   ftsDB,
		rebuilt: rebuilt,
	}
	if err := se.initFTSSchema(); err != nil {
		_ = ftsDB.Close()
		return nil, err
	}

	if enableZvec && strings.TrimSpace(zvecDir) != "" && ftsDBPath != ":memory:" {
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
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_key) DO UPDATE SET
			agent_id = excluded.agent_id,
			agent_name = excluded.agent_name,
			env_id = excluded.env_id,
			env_label = excluded.env_label,
			session_id = excluded.session_id,
			title = excluded.title,
			summary = excluded.summary,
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
			r.Title, r.Summary, r.ProjectDir, r.Model, r.CreatedAt, r.LastActiveAt,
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
	db, err := sql.Open("sqlite3", ftsDBPath+"?mode=ro&_busy_timeout=2000")
	if err != nil {
		return true
	}
	defer db.Close()
	var ver string
	if err := db.QueryRow(`SELECT val FROM search_meta WHERE key = 'schema_version'`).Scan(&ver); err != nil {
		return true
	}
	return ver != ftsSchemaVersion
}

func removeSQLiteFiles(dbPath string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(dbPath + suffix)
	}
}

func (s *SearchEngine) initFTSSchema() error {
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
		`CREATE VIRTUAL TABLE IF NOT EXISTS search_fts_body USING fts5(
			body, tokenize='trigram', content='', contentless_delete=1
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
		`CREATE VIRTUAL TABLE IF NOT EXISTS search_fts_body_tokens USING fts5(
			tokens, tokenize='unicode61', content='', contentless_delete=1, detail=none
		);`,
		`INSERT INTO search_meta(key, val) VALUES('schema_version', '` + ftsSchemaVersion + `')
		 ON CONFLICT(key) DO UPDATE SET val = excluded.val;`,
	}
	for _, stmt := range stmts {
		if _, err := s.ftsDB.Exec(stmt); err != nil {
			return fmt.Errorf("failed to initialize FTS5 search tables: %w", err)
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
		for end < len(prepared) && end-start < 32 {
			d := prepared[end]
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

func (s *SearchEngine) upsertDocsTransaction(docs []SearchDoc) error {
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

	var zdocs []*zvec.Doc
	defer func() {
		for _, doc := range zdocs {
			doc.Destroy()
		}
	}()
	for _, d := range docs {
		d.Key = strings.TrimSpace(d.Key)
		if d.Key == "" {
			continue
		}
		if d.DocType == "" {
			d.DocType = "session"
		}
		var docID int64
		var oldEmbedding []byte
		err := tx.QueryRow(`SELECT doc_id, embedding FROM search_docs WHERE doc_key = ?`, d.Key).Scan(&docID, &oldEmbedding)
		existed := err == nil
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		metaText := strings.Join([]string{d.Title, d.Summary, d.ProjectDir}, "\n")
		metaTokens := buildSearchTokens(metaText)
		var bodyTokens string
		if !d.PreserveBody || !existed {
			bodyTokens = buildSearchTokens(d.Body)
		}
		var emb []float32
		if len(d.Embedding) > 0 {
			if norm, ok := projectAndNormalizeEmbedding(d.Embedding, embeddingDim); ok {
				emb = norm
			}
		}
		if len(emb) != embeddingDim && d.PreserveBody && existed {
			emb = decodeSearchEmbedding(oldEmbedding)
		}
		if len(emb) != embeddingDim {
			emb = EmbedText128(metaTokens + " " + bodyTokens)
		}
		embBytes := encodeSearchEmbedding(emb)
		if existed {
			if _, err := tx.Exec(`UPDATE search_docs SET doc_type=?, agent_id=?, env_id=?, project_dir=?, title=?, summary=?, embedding=? WHERE doc_id=?`,
				d.DocType, d.AgentID, d.EnvID, d.ProjectDir, d.Title, d.Summary, embBytes, docID); err != nil {
				return err
			}
		} else {
			res, err := tx.Exec(`INSERT INTO search_docs(doc_key,doc_type,agent_id,env_id,project_dir,title,summary,embedding) VALUES(?,?,?,?,?,?,?,?)`,
				d.Key, d.DocType, d.AgentID, d.EnvID, d.ProjectDir, d.Title, d.Summary, embBytes)
			if err != nil {
				return err
			}
			docID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		}
		for _, table := range []string{"search_fts_trigram", "search_fts_tokens"} {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE rowid=?", docID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO search_fts_trigram(rowid,title,summary,project_dir,snippet) VALUES(?,?,?,?,?)`,
			docID, d.Title, d.Summary, d.ProjectDir, ""); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO search_fts_tokens(rowid,tokens) VALUES(?,?)`, docID, metaTokens); err != nil {
			return err
		}
		if !d.PreserveBody || !existed {
			for _, table := range []string{"search_fts_body", "search_fts_body_tokens"} {
				if _, err := tx.Exec("DELETE FROM "+table+" WHERE rowid=?", docID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`INSERT INTO search_fts_body(rowid,body) VALUES(?,?)`, docID, d.Body); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO search_fts_body_tokens(rowid,tokens) VALUES(?,?)`, docID, bodyTokens); err != nil {
				return err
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
		for _, table := range []string{"search_fts_trigram", "search_fts_tokens", "search_fts_body", "search_fts_body_tokens"} {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE rowid=?", docID); err != nil {
				return err
			}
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

	// 若指定了过滤维度，用 search_docs 元数据做一次精准二次过滤
	var allowed map[string]bool
	if strings.TrimSpace(q.EnvPrefix) != "" || strings.TrimSpace(q.ProjectDir) != "" ||
		strings.TrimSpace(q.AgentID) != "" || strings.TrimSpace(q.EnvID) != "" || strings.TrimSpace(q.DocType) != "" {
		allowed = s.queryAllowedDocsLocked(q)
	}

	hits := make([]SearchHit, 0, len(scores))
	for k, item := range scores {
		if allowed != nil && !allowed[k] {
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

	// 元数据与完整正文分别保留位置索引，任意位置的中文、代码和短语都可命中。
	if len([]rune(text)) >= 3 {
		expr := `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
		for _, table := range []string{"search_fts_trigram", "search_fts_body"} {
			query := "SELECT d.doc_key FROM " + table + " t JOIN search_docs d ON d.doc_id=t.rowid WHERE " + table + " MATCH ?"
			args := []any{expr}
			if whereMeta != "" {
				query += " AND " + whereMeta
				args = append(args, metaArgs...)
			}
			query += " ORDER BY bm25(" + table + ") ASC LIMIT ?"
			args = append(args, limit)
			collect(query, args)
		}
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

func (s *SearchEngine) queryAllowedDocsLocked(q HybridQuery) map[string]bool {
	whereMeta, metaArgs := buildDocFilterSQL("d", q)
	if whereMeta == "" {
		return nil
	}
	rows, err := s.ftsDB.Query("SELECT d.doc_key FROM search_docs d WHERE "+whereMeta, metaArgs...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[string]bool, 64)
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out[k] = true
		}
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
		_, _ = s.ftsDB.Exec(`INSERT INTO search_fts_body(search_fts_body) VALUES('optimize');`)
		_, _ = s.ftsDB.Exec(`INSERT INTO search_fts_body_tokens(search_fts_body_tokens) VALUES('optimize');`)
		_, _ = s.ftsDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	}
	return nil
}

// DiskBytes 返回检索索引总磁盘占用
func (s *SearchEngine) DiskBytes() int64 {
	if s == nil {
		return 0
	}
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

func visitSearchTokens(text string, emit func(string)) {
	var ascii strings.Builder
	var prevCJK rune
	cjkCount := 0
	flushASCII := func() {
		if ascii.Len() >= 2 && ascii.Len() <= 64 {
			emit(strings.ToLower(ascii.String()))
		}
		ascii.Reset()
	}
	flushCJK := func() {
		if cjkCount == 1 {
			emit(string(prevCJK))
		}
		cjkCount = 0
	}
	for _, r := range text {
		switch {
		case isCJK(r):
			flushASCII()
			if cjkCount > 0 {
				emit(string([]rune{prevCJK, r}))
			}
			prevCJK = r
			cjkCount++
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			flushCJK()
			if ascii.Len() <= 68 {
				ascii.WriteRune(r)
			}
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
}

func extractTokens(text string) []string {
	var tokens []string
	visitSearchTokens(text, func(token string) { tokens = append(tokens, token) })
	return tokens
}

// buildSearchTokens 流式去重，保留全部独特词；不缓存重复日志的逐词中间数组。
func buildSearchTokens(text string) string {
	seen := make(map[string]bool, 1024)
	var out strings.Builder
	visitSearchTokens(text, func(token string) {
		if seen[token] {
			return
		}
		seen[token] = true
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(token)
	})
	return out.String()
}

func buildTokenFTSExpr(query string) string {
	toks := extractTokens(query)
	if len(toks) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(toks))
	parts := make([]string, 0, len(toks))
	for _, t := range toks {
		if seen[t] {
			continue
		}
		seen[t] = true
		esc := strings.ReplaceAll(t, `"`, `""`)
		if esc != "" {
			parts = append(parts, `"`+esc+`"*`)
		}
		if len(parts) >= 12 {
			break
		}
	}
	return strings.Join(parts, " AND ")
}

// EmbedText128 生成离线确定性 128 维 L2 归一化特征向量（兼顾 CJK 2/3-gram 与英文词干子串）
func EmbedText128(text string) []float32 {
	vec := make([]float32, embeddingDim)
	toks := extractTokens(text)
	if len(toks) == 0 {
		vec[0] = 1
		return vec
	}
	addFeature := func(feat string, weight float32) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(feat))
		v := h.Sum64()
		idx := int(v % embeddingDim)
		sign := float32(1.0)
		if (v>>63)&1 == 1 {
			sign = -1.0
		}
		vec[idx] += sign * weight
	}
	for _, tok := range toks {
		addFeature(tok, 1.0)
		// 对长英文词补充 3-gram 字符特征，提升拼写变体与词根语义召回
		if len(tok) >= 5 && !isCJK(rune(tok[0])) {
			for i := 0; i <= len(tok)-3 && i < 12; i++ {
				addFeature("~"+tok[i:i+3], 0.35)
			}
		}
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
