package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
	_ "turso.tech/database/tursogo"
)

// ErrCoreDBLockedByMVCC 表示核心库处于 Turso MVCC 跨进程排他锁或存在未刷盘 MVCC 日志，
// 无法由外部进程安全地直接通过 SQLite 回退读取最新数据。
var ErrCoreDBLockedByMVCC = errors.New("core database is locked by active Turso MVCC writer")

const (
	CoreSchemaVersion = 5
	oauthVaultDomain  = "agent_deck.oauth.v1"
)

var (
	tursoDriverOnce sync.Once
	tursoDriver     driver.Driver
	tursoDriverErr  error
)

func getTursoDriver() (driver.Driver, error) {
	tursoDriverOnce.Do(func() {
		db, err := sql.Open("turso", ":memory:")
		if err != nil {
			tursoDriverErr = err
			return
		}
		tursoDriver = db.Driver()
		_ = db.Close()
	})
	return tursoDriver, tursoDriverErr
}

type pragmaConnector struct {
	drv    driver.Driver
	inner  driver.Connector
	dsn    string
	pragma string
}

func (c *pragmaConnector) Connect(ctx context.Context) (driver.Conn, error) {
	var (
		conn driver.Conn
		err  error
	)
	if c.inner != nil {
		conn, err = c.inner.Connect(ctx)
	} else {
		conn, err = c.drv.Open(c.dsn)
	}
	if err != nil {
		return nil, err
	}
	execInitPragma(ctx, conn, c.pragma)
	return conn, nil
}

func (c *pragmaConnector) Driver() driver.Driver {
	return c.drv
}

func (c *pragmaConnector) Close() error {
	if closer, ok := c.inner.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

func execInitPragma(ctx context.Context, conn driver.Conn, pragma string) {
	if pragma == "" {
		return
	}
	if execer, ok := conn.(driver.ExecerContext); ok {
		if _, err := execer.ExecContext(ctx, pragma, nil); err == nil || !errors.Is(err, driver.ErrSkip) {
			return
		}
	}
	if execer, ok := conn.(driver.Execer); ok { //nolint:staticcheck
		if _, err := execer.Exec(pragma, nil); err == nil || !errors.Is(err, driver.ErrSkip) {
			return
		}
	}
	if prepCtx, ok := conn.(driver.ConnPrepareContext); ok {
		if stmt, err := prepCtx.PrepareContext(ctx, pragma); err == nil {
			if stmtExec, ok := stmt.(driver.StmtExecContext); ok {
				_, _ = stmtExec.ExecContext(ctx, nil)
			} else {
				_, _ = stmt.Exec(nil) //nolint:staticcheck
			}
			_ = stmt.Close()
			return
		}
	}
	if stmt, err := conn.Prepare(pragma); err == nil {
		_, _ = stmt.Exec(nil) //nolint:staticcheck
		_ = stmt.Close()
	}
}

// openTursoDB 通过 driver.Connector 包装在连接池中每条新建连接上自动应用 PRAGMA busy_timeout，
// 避免多连接并发读写时仅首条连接生效 busy_timeout。
func openTursoDB(dbPath string, busyTimeoutMs int) (*sql.DB, error) {
	drv, err := getTursoDriver()
	if err != nil {
		return nil, err
	}
	var inner driver.Connector
	if dc, ok := drv.(driver.DriverContext); ok {
		inner, err = dc.OpenConnector(dbPath)
		if err != nil {
			return nil, err
		}
	}
	pragma := ""
	if busyTimeoutMs > 0 {
		pragma = fmt.Sprintf("PRAGMA busy_timeout = %d;", busyTimeoutMs)
	}
	return sql.OpenDB(&pragmaConnector{
		drv:    drv,
		inner:  inner,
		dsn:    dbPath,
		pragma: pragma,
	}), nil
}

// OAuthAccountRow 描述核心库中持久化存储的一条多账号收藏记录（凭据文件包经 DPAPI 加密）
type OAuthAccountRow struct {
	ID          string
	AgentID     string
	AgentName   string
	EnvID       string
	EnvLabel    string
	Provider    string
	Account     string
	DisplayName string
	Plan        string
	AuthMethod  string
	Note        string
	ExpiresAt   time.Time
	Fingerprint string
	SavedAt     time.Time
	LastUsedAt  time.Time
	FilesJSON   string // 内存态明文 JSON，落盘时自动经 secretvault DPAPI 加密存入 files_enc
}

// CoreDB 封装基于 Turso Rust (tursogo) MVCC 模式的核心关系事务主库
type CoreDB struct {
	path     string
	db       *sql.DB
	mvccMode bool
	readOnly bool
	sqliteRO bool
}

// OpenCoreDB 打开或初始化 Turso Rust 核心主库，文件模式下启用 MVCC 并发写
func OpenCoreDB(dbPath string) (*CoreDB, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("core database path cannot be empty")
	}
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create core database directory: %w", err)
		}
	}

	db, err := openTursoDB(dbPath, 5000)
	if err != nil {
		return nil, fmt.Errorf("failed to open Turso core database: %w", err)
	}
	// MVCC 允许真多连接并发读写
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)

	mvccEnabled := false
	if dbPath != ":memory:" {
		var jm string
		if err := db.QueryRow(`PRAGMA journal_mode = 'mvcc'`).Scan(&jm); err == nil && strings.EqualFold(strings.TrimSpace(jm), "mvcc") {
			mvccEnabled = true
		}
	}

	c := &CoreDB{
		path:     dbPath,
		db:       db,
		mvccMode: mvccEnabled,
	}
	if err := c.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return c, nil
}

// OpenCoreDBReadOnly 以共享只读安全方式打开核心关系库，跳过表迁移与 journal_mode 写入，
// 供 mcp-serve 等伴随 CLI 子进程与运行中的桌面实例并发共享同一数据目录。
func OpenCoreDBReadOnly(dbPath string) (*CoreDB, error) {
	cleanPath := strings.TrimSpace(dbPath)
	if cleanPath == "" {
		return nil, fmt.Errorf("core database path cannot be empty")
	}
	if cleanPath == ":memory:" {
		c, err := OpenCoreDB(":memory:")
		if err != nil {
			return nil, err
		}
		c.readOnly = true
		return c, nil
	}

	// 数据库文件尚未创建且不存在未 checkpoint 的 MVCC 日志时返回空内存只读视图，
	// 不向磁盘写入文件，并保证核心表查询安全返回空结果。
	info, statErr := os.Stat(cleanPath)
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("failed to stat core database %s: %w", cleanPath, statErr)
	}
	_, _, hasMVCCLog := hasUncheckpointedMVCCLog(cleanPath)
	if (os.IsNotExist(statErr) || info.IsDir() || info.Size() == 0) && !hasMVCCLog {
		c, err := OpenCoreDB(":memory:")
		if err != nil {
			return nil, err
		}
		c.path = cleanPath
		c.readOnly = true
		return c, nil
	}

	// 优先尝试 Turso 只读打开（不跑 migrate 与 PRAGMA journal_mode），直接可见未 checkpoint 的 MVCC 日志；
	// 若跨进程存在文件锁竞争，仅在不存在未 checkpoint 的非空 Turso MVCC 日志（-log）时，
	// 才允许回退到原生 C SQLite mode=ro&_query_only=1 共享只读，绝不静默返回过时数据。
	var tursoErr error
	if db, err := openTursoDB(cleanPath, 4000); err == nil {
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
		var schemaCount int
		if qErr := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&schemaCount); qErr == nil {
			return &CoreDB{
				path:     cleanPath,
				db:       db,
				readOnly: true,
			}, nil
		} else {
			tursoErr = qErr
			_ = db.Close()
		}
	} else {
		tursoErr = err
	}

	return openCoreDBSQLiteReadOnlyFallback(cleanPath, tursoErr)
}

// hasUncheckpointedMVCCLog 检测核心库路径旁是否存在非空的 Turso MVCC 逻辑日志（<dbPath>-log）。
// 原生 C SQLite (go-sqlite3) 无法读取 Turso 私有 MVCC 日志，因此存在未刷盘数据时必须禁止静默回退。
func hasUncheckpointedMVCCLog(dbPath string) (string, int64, bool) {
	clean := strings.TrimSpace(dbPath)
	if clean == "" || clean == ":memory:" {
		return "", 0, false
	}
	logPath := clean + "-log"
	info, err := os.Stat(logPath)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return "", 0, false
	}
	return logPath, info.Size(), true
}

// isTursoMVCCDatabaseFile 检查 SQLite 文件头第 18/19 字节（读写格式版本），
// 标准 SQLite 回滚日志为 1、WAL 为 2；Turso MVCC 模式写入非 1/2 的专有格式标记，原生 C SQLite 无法直接打开。
func isTursoMVCCDatabaseFile(dbPath string) bool {
	f, err := os.Open(dbPath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var hdr [20]byte
	n, err := f.Read(hdr[:])
	if err != nil || n < 20 {
		return false
	}
	if string(hdr[:16]) != "SQLite format 3\x00" {
		return false
	}
	writeVer, readVer := hdr[18], hdr[19]
	return (writeVer != 1 && writeVer != 2) || (readVer != 1 && readVer != 2)
}

func openCoreDBSQLiteReadOnlyFallback(cleanPath string, tursoErr error) (*CoreDB, error) {
	if logPath, logSize, hasLog := hasUncheckpointedMVCCLog(cleanPath); hasLog {
		return nil, fmt.Errorf("%w: cannot safely fall back to SQLite read-only: active uncheckpointed Turso MVCC log detected (%s, %d bytes); enable local HTTP MCP proxy or use WAL session mirror (turso error: %v)", ErrCoreDBLockedByMVCC, logPath, logSize, tursoErr)
	}
	if isTursoMVCCDatabaseFile(cleanPath) {
		return nil, fmt.Errorf("%w: core database uses Turso MVCC format unreadable by plain SQLite fallback (turso error: %v)", ErrCoreDBLockedByMVCC, tursoErr)
	}
	roDSN := sqliteReadOnlyURI(cleanPath)
	db, err := sql.Open("sqlite3", roDSN)
	if err != nil {
		return nil, fmt.Errorf("failed to open core database read-only (turso: %v; sqlite3: %w)", tursoErr, err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	var schemaCount int
	if qErr := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&schemaCount); qErr != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to query core database read-only (turso: %v; sqlite3: %w)", tursoErr, qErr)
	}
	return &CoreDB{
		path:     cleanPath,
		db:       db,
		readOnly: true,
		sqliteRO: true,
	}, nil
}

// sqliteReadOnlyURI 构造保留 file: 前缀的 SQLite 真正只读 URI（确保 go-sqlite3 不剥离 mode=ro）。
func sqliteReadOnlyURI(dbPath string) string {
	slashPath := filepath.ToSlash(dbPath)
	replacer := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")
	return "file:" + replacer.Replace(slashPath) + "?mode=ro&_busy_timeout=4000&_query_only=1"
}

// ReadOnly 返回当前核心库是否处于共享只读模式
func (c *CoreDB) ReadOnly() bool {
	return c != nil && c.readOnly
}

// DB 返回底层 Turso *sql.DB 连接，供同库域模块（如 sshcore）挂载域前缀表
func (c *CoreDB) DB() *sql.DB {
	if c == nil {
		return nil
	}
	return c.db
}

// MVCCEnabled 返回当前是否运行在 Turso MVCC 并发写模式
func (c *CoreDB) MVCCEnabled() bool {
	return c != nil && c.mvccMode
}

// EngineName 返回展示用的核心引擎标识
func (c *CoreDB) EngineName() string {
	if c != nil && c.sqliteRO {
		return "SQLite (Read-Only)"
	}
	if c != nil && c.readOnly {
		return "Turso Rust (Read-Only)"
	}
	if c != nil && c.mvccMode {
		return "Turso Rust (MVCC)"
	}
	return "Turso Rust"
}

// Path 返回主库文件路径
func (c *CoreDB) Path() string {
	if c == nil {
		return ""
	}
	return c.path
}

// DiskBytes 返回主库及其 WAL/MVCC 日志文件的总磁盘占用
func (c *CoreDB) DiskBytes() int64 {
	if c == nil || c.path == "" || c.path == ":memory:" {
		return 0
	}
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm", "-log"} {
		if info, err := os.Stat(c.path + suffix); err == nil {
			total += info.Size()
		}
	}
	return total
}

func (c *CoreDB) migrate() error {
	var ver int
	if err := c.db.QueryRow(`PRAGMA user_version;`).Scan(&ver); err != nil {
		ver = 0
	}
	if ver >= CoreSchemaVersion {
		return ApplyRegisteredCoreMigrations(c.db)
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sessions_meta (
			session_key TEXT PRIMARY KEY,
			agent_id TEXT NOT NULL,
			agent_name TEXT NOT NULL,
			env_id TEXT NOT NULL,
			env_label TEXT NOT NULL,
			session_id TEXT NOT NULL,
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
			body_indexed_mtime INTEGER NOT NULL DEFAULT 0,
			body_index_kind TEXT NOT NULL DEFAULT '',
			resume_command TEXT NOT NULL DEFAULT '',
			format TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_meta_active ON sessions_meta(last_active_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_meta_agent_env ON sessions_meta(agent_id, env_id);`,
		`CREATE TABLE IF NOT EXISTS change_logs (
			id TEXT PRIMARY KEY,
			timestamp_ms INTEGER NOT NULL,
			category TEXT NOT NULL,
			action TEXT NOT NULL,
			action_code TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT '',
			env_id TEXT NOT NULL DEFAULT '',
			env_label TEXT NOT NULL DEFAULT '',
			target_path TEXT NOT NULL DEFAULT '',
			snapshot_path TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			summary TEXT NOT NULL DEFAULT '',
			added_lines INTEGER NOT NULL DEFAULT 0,
			removed_lines INTEGER NOT NULL DEFAULT 0,
			diff_preview TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_change_logs_ts ON change_logs(timestamp_ms DESC);`,
		`CREATE TABLE IF NOT EXISTS oauth_accounts (
			id TEXT PRIMARY KEY,
			agent_id TEXT NOT NULL,
			agent_name TEXT NOT NULL DEFAULT '',
			env_id TEXT NOT NULL,
			env_label TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT '',
			account TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT '',
			plan TEXT NOT NULL DEFAULT '',
			auth_method TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			expires_at_ms INTEGER NOT NULL DEFAULT 0,
			fingerprint TEXT NOT NULL DEFAULT '',
			saved_at_ms INTEGER NOT NULL DEFAULT 0,
			last_used_at_ms INTEGER NOT NULL DEFAULT 0,
			files_enc TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_accounts_agent_env ON oauth_accounts(agent_id, env_id);`,
	}
	for _, stmt := range stmts {
		if _, err := c.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to initialize Turso core tables: %w", err)
		}
	}
	if ver < 2 {
		rows, err := c.db.Query(`PRAGMA table_info(sessions_meta)`)
		if err != nil {
			return err
		}
		hasKind := false
		for rows.Next() {
			var cid, notNull, pk int
			var name, kind string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
				_ = rows.Close()
				return err
			}
			hasKind = hasKind || name == "body_index_kind"
		}
		readErr := rows.Err()
		_ = rows.Close()
		if readErr != nil {
			return readErr
		}
		if !hasKind {
			if _, err := c.db.Exec(`ALTER TABLE sessions_meta ADD COLUMN body_index_kind TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("migrate session body index coverage: %w", err)
			}
		}
		// 旧版本未区分采样和完整正文；超阈值的文件保守视为已采样，允许手动补全。
		if _, err := c.db.Exec(`UPDATE sessions_meta SET body_index_kind = CASE
			WHEN body_indexed_mtime <= 0 THEN ''
			WHEN source_size > 20971520 AND source_path NOT LIKE 'sqlite:%' AND source_path NOT LIKE 'cursor-vscdb:%' THEN 'sampled'
			ELSE 'complete' END WHERE body_index_kind = ''`); err != nil {
			return fmt.Errorf("classify legacy session body indexes: %w", err)
		}
	}
	if ver < 3 {
		rows, err := c.db.Query(`PRAGMA table_info(change_logs)`)
		if err != nil {
			return err
		}
		hasActionCode := false
		for rows.Next() {
			var cid, notNull, pk int
			var name, kind string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
				_ = rows.Close()
				return err
			}
			hasActionCode = hasActionCode || name == "action_code"
		}
		readErr := rows.Err()
		_ = rows.Close()
		if readErr != nil {
			return readErr
		}
		if !hasActionCode {
			if _, err := c.db.Exec(`ALTER TABLE change_logs ADD COLUMN action_code TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("migrate change_logs action_code: %w", err)
			}
		}
	}
	if ver < 4 {
		hasSessionID, err := tableHasColumn(c.db, "sessions_meta", "session_id")
		if err != nil {
			return err
		}
		if hasSessionID {
			if _, err := c.db.Exec(`CREATE INDEX IF NOT EXISTS idx_sessions_meta_session_id ON sessions_meta(session_id);`); err != nil {
				return fmt.Errorf("create sessions_meta session_id index: %w", err)
			}
		}
	}
	if ver < 5 {
		newCols := []struct {
			name string
			ddl  string
		}{
			{"first_message", `ALTER TABLE sessions_meta ADD COLUMN first_message TEXT NOT NULL DEFAULT ''`},
			{"last_message", `ALTER TABLE sessions_meta ADD COLUMN last_message TEXT NOT NULL DEFAULT ''`},
			{"last_message_role", `ALTER TABLE sessions_meta ADD COLUMN last_message_role TEXT NOT NULL DEFAULT ''`},
			{"end_status", `ALTER TABLE sessions_meta ADD COLUMN end_status TEXT NOT NULL DEFAULT ''`},
			{"meta_ver", `ALTER TABLE sessions_meta ADD COLUMN meta_ver INTEGER NOT NULL DEFAULT 0`},
		}
		addedMetaVer := false
		for _, col := range newCols {
			hasCol, err := tableHasColumn(c.db, "sessions_meta", col.name)
			if err != nil {
				return err
			}
			if !hasCol {
				if _, err := c.db.Exec(col.ddl); err != nil {
					return fmt.Errorf("migrate sessions_meta.%s: %w", col.name, err)
				}
				if col.name == "meta_ver" {
					addedMetaVer = true
				}
			}
		}
		if addedMetaVer || ver > 0 {
			// 将升级前已入库的旧会话标为 meta_ver=1，触发下一次增量扫描自动补齐首尾对话与结束状态（保留已有正文索引）
			if _, err := c.db.Exec(`UPDATE sessions_meta SET meta_ver = 1 WHERE meta_ver = 0`); err != nil {
				return fmt.Errorf("mark legacy sessions_meta rows for preview backfill: %w", err)
			}
		}
	}
	if _, err := c.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d;`, CoreSchemaVersion)); err != nil {
		return err
	}
	return ApplyRegisteredCoreMigrations(c.db)
}

func tableHasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	found := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			_ = rows.Close()
			return false, err
		}
		if name == column {
			found = true
		}
	}
	readErr := rows.Err()
	_ = rows.Close()
	if readErr != nil {
		return false, readErr
	}
	return found, nil
}

// --- appcfg.ChangeLogBackend 实现 ---

// InsertChangeRecord 将一条配置变更记录持久化到 Turso change_logs 表并裁剪超量旧记录
func (c *CoreDB) InsertChangeRecord(rec appcfg.ChangeRecord, maxKeep int) error {
	if c == nil || c.db == nil {
		return nil
	}
	if c.readOnly {
		return fmt.Errorf("core database is opened in read-only mode")
	}
	filesRaw := "[]"
	if len(rec.Files) > 0 {
		if b, err := json.Marshal(rec.Files); err == nil {
			filesRaw = string(b)
		}
	}
	if rec.ActionCode == "" {
		rec.ActionCode = appcfg.NormalizeActionCode(rec.Action, rec.Category)
	}
	tsMs := rec.Timestamp.UTC().UnixMilli()
	_, err := c.db.Exec(`
		INSERT INTO change_logs (
			id, timestamp_ms, category, action, action_code, agent_id, agent_name,
			env_id, env_label, target_path, snapshot_path, files_json,
			summary, added_lines, removed_lines, diff_preview
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			timestamp_ms = excluded.timestamp_ms,
			category = excluded.category,
			action = excluded.action,
			action_code = excluded.action_code,
			summary = excluded.summary,
			files_json = excluded.files_json,
			diff_preview = excluded.diff_preview
	`,
		rec.ID, tsMs, rec.Category, rec.Action, rec.ActionCode, rec.AgentID, rec.AgentName,
		rec.EnvID, rec.EnvLabel, rec.TargetPath, rec.SnapshotPath, filesRaw,
		rec.Summary, rec.AddedLines, rec.RemovedLines, rec.DiffPreview,
	)
	if err != nil {
		return fmt.Errorf("failed to write change_logs: %w", err)
	}
	if maxKeep > 0 {
		_, _ = c.db.Exec(`
			DELETE FROM change_logs
			WHERE id NOT IN (
				SELECT id FROM change_logs ORDER BY timestamp_ms DESC, id DESC LIMIT ?
			)
		`, maxKeep)
	}
	return nil
}

// ListChangeRecords 按最新在前返回持久化变更记录（limit <= 0 时返回全部记录）
func (c *CoreDB) ListChangeRecords(limit int) ([]appcfg.ChangeRecord, error) {
	if c == nil || c.db == nil {
		return nil, nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	if limit > 0 {
		rows, err = c.db.Query(`
			SELECT
				id, timestamp_ms, category, action, action_code, agent_id, agent_name,
				env_id, env_label, target_path, snapshot_path, files_json,
				summary, added_lines, removed_lines, diff_preview
			FROM change_logs
			ORDER BY timestamp_ms DESC, id DESC
			LIMIT ?
		`, limit)
	} else {
		rows, err = c.db.Query(`
			SELECT
				id, timestamp_ms, category, action, action_code, agent_id, agent_name,
				env_id, env_label, target_path, snapshot_path, files_json,
				summary, added_lines, removed_lines, diff_preview
			FROM change_logs
			ORDER BY timestamp_ms DESC, id DESC
		`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanChangeRecordRows(rows)
}

func scanChangeRecordRows(rows *sql.Rows) ([]appcfg.ChangeRecord, error) {
	var out []appcfg.ChangeRecord
	for rows.Next() {
		var (
			rec      appcfg.ChangeRecord
			tsMs     int64
			filesRaw string
		)
		if err := rows.Scan(
			&rec.ID, &tsMs, &rec.Category, &rec.Action, &rec.ActionCode, &rec.AgentID, &rec.AgentName,
			&rec.EnvID, &rec.EnvLabel, &rec.TargetPath, &rec.SnapshotPath, &filesRaw,
			&rec.Summary, &rec.AddedLines, &rec.RemovedLines, &rec.DiffPreview,
		); err != nil {
			return nil, err
		}
		if rec.ActionCode == "" {
			rec.ActionCode = appcfg.NormalizeActionCode(rec.Action, rec.Category)
		}
		if tsMs > 0 {
			rec.Timestamp = time.UnixMilli(tsMs).UTC()
		}
		if strings.TrimSpace(filesRaw) != "" && filesRaw != "[]" {
			_ = json.Unmarshal([]byte(filesRaw), &rec.Files)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteChangeRecords 按 ID 批量删除持久化配置变更记录（分批事务执行，单批 ≤400 规避参数上限）
func (c *CoreDB) DeleteChangeRecords(ids []string) (int, error) {
	return c.DeleteAndUpdateChangeRecords(ids, nil)
}

// DeleteAndUpdateChangeRecords 在单一事务内先更新受影响前驱记录的 files_json，再按 ID 批量删除变更记录。
func (c *CoreDB) DeleteAndUpdateChangeRecords(ids []string, updates []appcfg.ChangeRecord) (int, error) {
	if c == nil || c.db == nil {
		return 0, nil
	}
	if c.readOnly {
		return 0, fmt.Errorf("core database is opened in read-only mode")
	}
	seen := make(map[string]struct{}, len(ids))
	clean := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) == 0 && len(updates) == 0 {
		return 0, nil
	}
	tx, err := c.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("failed to begin delete change_logs tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, upd := range updates {
		if strings.TrimSpace(upd.ID) == "" {
			continue
		}
		filesRaw := "[]"
		if len(upd.Files) > 0 {
			b, merr := json.Marshal(upd.Files)
			if merr != nil {
				return 0, fmt.Errorf("failed to marshal updated change_logs files: %w", merr)
			}
			filesRaw = string(b)
		}
		if _, err := tx.Exec(`UPDATE change_logs SET files_json = ? WHERE id = ?`, filesRaw, upd.ID); err != nil {
			return 0, fmt.Errorf("failed to update predecessor change_logs: %w", err)
		}
	}

	const batchSize = 400
	total := 0
	for start := 0; start < len(clean); start += batchSize {
		end := min(start+batchSize, len(clean))
		chunk := clean[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		res, err := tx.Exec("DELETE FROM change_logs WHERE id IN ("+placeholders+")", args...)
		if err != nil {
			return 0, fmt.Errorf("failed to delete change_logs: %w", err)
		}
		if n, rerr := res.RowsAffected(); rerr == nil {
			total += int(n)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit delete change_logs tx: %w", err)
	}
	return total, nil
}

// ClearChangeRecords 清空 change_logs 表中的全部变更记录
func (c *CoreDB) ClearChangeRecords() (int, error) {
	if c == nil || c.db == nil {
		return 0, nil
	}
	if c.readOnly {
		return 0, fmt.Errorf("core database is opened in read-only mode")
	}
	res, err := c.db.Exec(`DELETE FROM change_logs`)
	if err != nil {
		return 0, fmt.Errorf("failed to clear change_logs: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ClearChangeRecordsSnapshot 在单一事务内读取并清空 change_logs 表全部记录，确保返回列表与实际清空集合完全一致。
func (c *CoreDB) ClearChangeRecordsSnapshot() ([]appcfg.ChangeRecord, error) {
	if c == nil || c.db == nil {
		return nil, nil
	}
	if c.readOnly {
		return nil, fmt.Errorf("core database is opened in read-only mode")
	}
	tx, err := c.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("failed to begin clear change_logs tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(`
		SELECT
			id, timestamp_ms, category, action, action_code, agent_id, agent_name,
			env_id, env_label, target_path, snapshot_path, files_json,
			summary, added_lines, removed_lines, diff_preview
		FROM change_logs
		ORDER BY timestamp_ms DESC, id DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to snapshot change_logs before clear: %w", err)
	}
	deletedRecs, scanErr := scanChangeRecordRows(rows)
	_ = rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if _, err := tx.Exec(`DELETE FROM change_logs`); err != nil {
		return nil, fmt.Errorf("failed to clear change_logs: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit clear change_logs tx: %w", err)
	}
	return deletedRecs, nil
}

// --- DPAPI 加密 OAuth 多账号库 CRUD ---

// UpsertOAuthAccount 加密凭据文件包并写入核心主库 oauth_accounts 表
func (c *CoreDB) UpsertOAuthAccount(row OAuthAccountRow) error {
	if c == nil || c.db == nil {
		return fmt.Errorf("core database is not initialized")
	}
	if c.readOnly {
		return fmt.Errorf("core database is opened in read-only mode")
	}
	encFiles, err := secretvault.ProtectWithDomain(row.FilesJSON, oauthVaultDomain)
	if err != nil {
		return i18n.NewError("t_err_account_encrypt_vault", "Failed to encrypt OAuth credentials", nil, err)
	}
	var expMs, savedMs, usedMs int64
	if !row.ExpiresAt.IsZero() {
		expMs = row.ExpiresAt.UTC().UnixMilli()
	}
	if !row.SavedAt.IsZero() {
		savedMs = row.SavedAt.UTC().UnixMilli()
	}
	if !row.LastUsedAt.IsZero() {
		usedMs = row.LastUsedAt.UTC().UnixMilli()
	}
	_, err = c.db.Exec(`
		INSERT INTO oauth_accounts (
			id, agent_id, agent_name, env_id, env_label, provider, account,
			display_name, plan, auth_method, note, expires_at_ms, fingerprint,
			saved_at_ms, last_used_at_ms, files_enc
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			agent_id = excluded.agent_id,
			agent_name = excluded.agent_name,
			env_id = excluded.env_id,
			env_label = excluded.env_label,
			provider = excluded.provider,
			account = excluded.account,
			display_name = excluded.display_name,
			plan = excluded.plan,
			auth_method = excluded.auth_method,
			note = excluded.note,
			expires_at_ms = excluded.expires_at_ms,
			fingerprint = excluded.fingerprint,
			saved_at_ms = excluded.saved_at_ms,
			last_used_at_ms = excluded.last_used_at_ms,
			files_enc = excluded.files_enc
	`,
		row.ID, row.AgentID, row.AgentName, row.EnvID, row.EnvLabel, row.Provider, row.Account,
		row.DisplayName, row.Plan, row.AuthMethod, row.Note, expMs, row.Fingerprint,
		savedMs, usedMs, encFiles,
	)
	return err
}

// ListOAuthAccounts 读取并解密全部已收藏的 OAuth 账号记录
func (c *CoreDB) ListOAuthAccounts() ([]OAuthAccountRow, error) {
	if c == nil || c.db == nil {
		return nil, nil
	}
	rows, err := c.db.Query(`
		SELECT
			id, agent_id, agent_name, env_id, env_label, provider, account,
			display_name, plan, auth_method, note, expires_at_ms, fingerprint,
			saved_at_ms, last_used_at_ms, files_enc
		FROM oauth_accounts
		ORDER BY agent_id ASC, last_used_at_ms DESC, saved_at_ms DESC, account ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []OAuthAccountRow
	for rows.Next() {
		var (
			r                      OAuthAccountRow
			expMs, savedMs, usedMs int64
			filesEnc               string
		)
		if err := rows.Scan(
			&r.ID, &r.AgentID, &r.AgentName, &r.EnvID, &r.EnvLabel, &r.Provider, &r.Account,
			&r.DisplayName, &r.Plan, &r.AuthMethod, &r.Note, &expMs, &r.Fingerprint,
			&savedMs, &usedMs, &filesEnc,
		); err != nil {
			return nil, err
		}
		if expMs > 0 {
			r.ExpiresAt = time.UnixMilli(expMs).UTC()
		}
		if savedMs > 0 {
			r.SavedAt = time.UnixMilli(savedMs).UTC()
		}
		if usedMs > 0 {
			r.LastUsedAt = time.UnixMilli(usedMs).UTC()
		}
		if filesEnc != "" {
			if plain, derr := secretvault.UnprotectWithDomain(filesEnc, oauthVaultDomain); derr == nil {
				r.FilesJSON = plain
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateOAuthAccountNote 更新已收藏 OAuth 账号备注
func (c *CoreDB) UpdateOAuthAccountNote(id, note string) error {
	if c == nil || c.db == nil {
		return fmt.Errorf("core database is not initialized")
	}
	if c.readOnly {
		return fmt.Errorf("core database is opened in read-only mode")
	}
	res, err := c.db.Exec(`UPDATE oauth_accounts SET note = ? WHERE id = ?`, strings.TrimSpace(note), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return i18n.NewError("t_err_account_not_found", "Account record not found: {id}", i18n.Args{"id": id}, nil)
	}
	return nil
}

// TouchOAuthAccountUsed 刷新已收藏账号最近使用时间戳
func (c *CoreDB) TouchOAuthAccountUsed(id string, at time.Time) error {
	if c == nil || c.db == nil {
		return nil
	}
	if c.readOnly {
		return fmt.Errorf("core database is opened in read-only mode")
	}
	_, err := c.db.Exec(`UPDATE oauth_accounts SET last_used_at_ms = ? WHERE id = ?`, at.UTC().UnixMilli(), id)
	return err
}

// DeleteOAuthAccount 从主库移除指定 OAuth 收藏记录
func (c *CoreDB) DeleteOAuthAccount(id string) error {
	if c == nil || c.db == nil {
		return nil
	}
	if c.readOnly {
		return fmt.Errorf("core database is opened in read-only mode")
	}
	_, err := c.db.Exec(`DELETE FROM oauth_accounts WHERE id = ?`, id)
	return err
}

// Checkpoint 主动触发 WAL/MVCC 检查点刷盘，便于全量安全备份
func (c *CoreDB) Checkpoint() error {
	if c == nil || c.db == nil || c.path == ":memory:" || c.readOnly {
		return nil
	}
	_, err := c.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return err
}

// SnapshotToFile 在数据库保持在线且允许并发写入时，通过 Turso MVCC 事务级 VACUUM INTO
// 原子生成完整自包含的单文件一致快照，彻底避免主库文件与恢复日志分次复制造成的跨代撕裂。
func (c *CoreDB) SnapshotToFile(dstPath string) error {
	if c == nil || c.db == nil || c.path == ":memory:" {
		return fmt.Errorf("core database is not file-backed")
	}
	absDst, err := filepath.Abs(dstPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absDst), 0o755); err != nil {
		return err
	}
	_ = os.Remove(absDst)
	escaped := strings.ReplaceAll(filepath.ToSlash(absDst), "'", "''")
	if _, err := c.db.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, escaped)); err != nil {
		_ = os.Remove(absDst)
		return fmt.Errorf("failed to create consistent Turso snapshot via VACUUM INTO: %w", err)
	}
	return nil
}

// Close 关闭底层 Turso 数据库连接
func (c *CoreDB) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	return c.db.Close()
}
