package sshcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
	"github.com/google/uuid"
	_ "turso.tech/database/tursogo"
)

// Store 负责 SSH 会话树、加密凭据、端口转发、KnownHosts 与快捷命令的 SQLite 持久化
type Store struct {
	db     *sql.DB
	ownsDB bool
	closed bool
	mu     sync.Mutex
}

// OpenStore 打开独立或共享的 Turso 核心数据库并自动创建 ssh_* 域前缀表
func OpenStore(dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, i18n.NewError("t_err_ssh_store_path_empty", "SSH database path cannot be empty", nil, nil)
	}
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, i18n.NewError("t_err_ssh_store_mkdir_failed", "Failed to create SSH database directory", nil, err)
		}
	}
	db, err := sql.Open("turso", dbPath)
	if err != nil {
		return nil, i18n.NewError("t_err_ssh_store_open_failed", "Failed to open SSH Turso database", nil, err)
	}
	if dbPath != ":memory:" {
		db.SetMaxOpenConns(4)
		var jm string
		_ = db.QueryRow(`PRAGMA journal_mode = 'mvcc'`).Scan(&jm)
		_, _ = db.Exec(`PRAGMA busy_timeout = 4000;`)
	} else {
		db.SetMaxOpenConns(1)
	}
	st := &Store{db: db, ownsDB: true}
	if err := st.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}

// AttachDB 复用到已有 SQLite 连接（如 agent_deck.db），统一收口单库文件
func AttachDB(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, i18n.NewError("t_err_ssh_store_conn_nil", "SQLite connection cannot be nil", nil, nil)
	}
	st := &Store{db: db, ownsDB: false}
	if err := st.migrate(); err != nil {
		return nil, err
	}
	return st, nil
}

// Close 仅关闭自身独占打开的 SQLite 连接（幂等且并发安全）
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil || !s.ownsDB {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

func (s *Store) migrate() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS ssh_folders (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			color TEXT NOT NULL DEFAULT '',
			icon TEXT NOT NULL DEFAULT '',
			default_env_tier TEXT NOT NULL DEFAULT '',
			default_user TEXT NOT NULL DEFAULT '',
			default_jump_host_id TEXT NOT NULL DEFAULT '',
			default_key_id TEXT NOT NULL DEFAULT '',
			default_proxy_type TEXT NOT NULL DEFAULT 'none',
			default_proxy_host TEXT NOT NULL DEFAULT '',
			default_proxy_port INTEGER NOT NULL DEFAULT 0,
			default_proxy_user TEXT NOT NULL DEFAULT '',
			default_proxy_pass_enc TEXT NOT NULL DEFAULT '',
			default_proxy_command TEXT NOT NULL DEFAULT '',
			expanded INTEGER NOT NULL DEFAULT 1,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_hosts (
			id TEXT PRIMARY KEY,
			folder_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			protocol TEXT NOT NULL DEFAULT 'ssh',
			host TEXT NOT NULL,
			port INTEGER NOT NULL DEFAULT 22,
			username TEXT NOT NULL DEFAULT 'root',
			auth_type TEXT NOT NULL DEFAULT 'password',
			password_enc TEXT NOT NULL DEFAULT '',
			key_id TEXT NOT NULL DEFAULT '',
			key_path TEXT NOT NULL DEFAULT '',
			key_content_enc TEXT NOT NULL DEFAULT '',
			passphrase_enc TEXT NOT NULL DEFAULT '',
			totp_secret_enc TEXT NOT NULL DEFAULT '',
			env_tier TEXT NOT NULL DEFAULT '',
			tmux_session TEXT NOT NULL DEFAULT '',
			jump_host_id TEXT NOT NULL DEFAULT '',
			proxy_type TEXT NOT NULL DEFAULT 'none',
			proxy_host TEXT NOT NULL DEFAULT '',
			proxy_port INTEGER NOT NULL DEFAULT 0,
			proxy_user TEXT NOT NULL DEFAULT '',
			proxy_pass_enc TEXT NOT NULL DEFAULT '',
			proxy_command TEXT NOT NULL DEFAULT '',
			keep_alive_sec INTEGER NOT NULL DEFAULT 30,
			connect_timeout_sec INTEGER NOT NULL DEFAULT 0,
			term_type TEXT NOT NULL DEFAULT '',
			forward_agent INTEGER NOT NULL DEFAULT 0,
			enable_x11 INTEGER NOT NULL DEFAULT 0,
			env_vars TEXT NOT NULL DEFAULT '',
			startup_cmd TEXT NOT NULL DEFAULT '',
			auto_macro_id TEXT NOT NULL DEFAULT '',
			follow_sftp INTEGER NOT NULL DEFAULT 1,
			pinned INTEGER NOT NULL DEFAULT 0,
			inherit_folder_defaults INTEGER NOT NULL DEFAULT 1,
			color TEXT NOT NULL DEFAULT '',
			protocol_cfg_json TEXT NOT NULL DEFAULT '{}',
			tags_json TEXT NOT NULL DEFAULT '[]',
			notes TEXT NOT NULL DEFAULT '',
			os_family TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0,
			last_used_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_folder ON ssh_hosts(folder_id, sort_order, name);`,
		`CREATE TABLE IF NOT EXISTS ssh_tunnels (
			id TEXT PRIMARY KEY,
			host_id TEXT NOT NULL,
			name TEXT NOT NULL,
			mode TEXT NOT NULL DEFAULT 'local',
			bind_host TEXT NOT NULL DEFAULT '127.0.0.1',
			listen_port INTEGER NOT NULL DEFAULT 0,
			target_host TEXT NOT NULL DEFAULT '',
			target_port INTEGER NOT NULL DEFAULT 0,
			auto_start INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_tunnels_host ON ssh_tunnels(host_id);`,
		`CREATE TABLE IF NOT EXISTS ssh_known_hosts (
			host_addr TEXT PRIMARY KEY,
			key_type TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			public_key TEXT NOT NULL,
			added_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_snippets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '常用运维',
			command TEXT NOT NULL,
			auto_enter INTEGER NOT NULL DEFAULT 1,
			sort_order INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_keys (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			key_type TEXT NOT NULL DEFAULT 'ed25519',
			fingerprint TEXT NOT NULL DEFAULT '',
			public_key TEXT NOT NULL DEFAULT '',
			private_key_enc TEXT NOT NULL DEFAULT '',
			passphrase_enc TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_cmd_history (
			id TEXT PRIMARY KEY,
			host_id TEXT NOT NULL DEFAULT '',
			host_name TEXT NOT NULL DEFAULT '',
			command TEXT NOT NULL UNIQUE,
			used_count INTEGER NOT NULL DEFAULT 1,
			last_used_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_cmd_hist_last ON ssh_cmd_history(last_used_at DESC);`,
		`CREATE TABLE IF NOT EXISTS ssh_cmd_history_hosts (
			host_id TEXT NOT NULL,
			host_name TEXT NOT NULL DEFAULT '',
			command TEXT NOT NULL,
			used_count INTEGER NOT NULL DEFAULT 1,
			last_used_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(host_id, command)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_cmd_hist_hosts_host ON ssh_cmd_history_hosts(host_id, last_used_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_cmd_hist_command ON ssh_cmd_history_hosts(command, last_used_at DESC);`,
		`INSERT OR IGNORE INTO ssh_cmd_history_hosts(host_id, host_name, command, used_count, last_used_at)
			SELECT host_id, host_name, command, used_count, last_used_at
			FROM ssh_cmd_history
			WHERE host_id <> '';`,
		`CREATE TABLE IF NOT EXISTS ssh_tab_cmd_history (
			tab_key TEXT PRIMARY KEY,
			commands_json TEXT NOT NULL DEFAULT '[]',
			updated_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_macros (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '',
			host_id TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			steps_json TEXT NOT NULL DEFAULT '[]',
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_sftp_bookmarks (
			id TEXT PRIMARY KEY,
			host_id TEXT NOT NULL,
			name TEXT NOT NULL,
			remote_path TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_sftp_bm_host ON ssh_sftp_bookmarks(host_id, sort_order);`,
		`CREATE TABLE IF NOT EXISTS ssh_highlight_rules (
			id TEXT PRIMARY KEY,
			profile_name TEXT NOT NULL DEFAULT 'custom',
			name TEXT NOT NULL,
			pattern TEXT NOT NULL,
			color_hex TEXT NOT NULL DEFAULT '#38bdf8',
			bg_hex TEXT NOT NULL DEFAULT '',
			bold INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1,
			sort_order INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_vault_meta (
			meta_key TEXT PRIMARY KEY,
			meta_val TEXT NOT NULL DEFAULT ''
		);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return i18n.NewError("t_err_ssh_store_init_failed", "Failed to initialize SSH database tables", nil, err)
		}
	}
	// 幂等增量列迁移（兼容既有用户的旧版 ssh_folders / ssh_hosts 表）
	alterCols := []string{
		`ALTER TABLE ssh_folders ADD COLUMN color TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN icon TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_env_tier TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_user TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_jump_host_id TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_key_id TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_proxy_type TEXT NOT NULL DEFAULT 'none';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_proxy_host TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_proxy_port INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE ssh_folders ADD COLUMN default_proxy_user TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_proxy_pass_enc TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN default_proxy_command TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_folders ADD COLUMN expanded INTEGER NOT NULL DEFAULT 1;`,
		`ALTER TABLE ssh_hosts ADD COLUMN protocol TEXT NOT NULL DEFAULT 'ssh';`,
		`ALTER TABLE ssh_hosts ADD COLUMN connect_timeout_sec INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE ssh_hosts ADD COLUMN term_type TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN forward_agent INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE ssh_hosts ADD COLUMN enable_x11 INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE ssh_hosts ADD COLUMN env_vars TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN auto_macro_id TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE ssh_hosts ADD COLUMN inherit_folder_defaults INTEGER NOT NULL DEFAULT 1;`,
		`ALTER TABLE ssh_hosts ADD COLUMN color TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN protocol_cfg_json TEXT NOT NULL DEFAULT '{}';`,
		`ALTER TABLE ssh_hosts ADD COLUMN key_id TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN totp_secret_enc TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN env_tier TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE ssh_hosts ADD COLUMN tmux_session TEXT NOT NULL DEFAULT '';`,
	}
	for _, stmt := range alterCols {
		_, _ = s.db.Exec(stmt)
	}
	// 首次初始化写入若干高质量运维/Agent 快捷命令模板
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM ssh_snippets`).Scan(&cnt); err == nil && cnt == 0 {
		defaults := []QuickSnippet{
			{ID: "snip-sys", Name: i18n.T("t_err_ssh_snip_sys_name"), Category: i18n.T("t_err_ssh_snip_cat_ops"), Command: "uname -a && uptime && free -h && df -h /", AutoEnter: true, SortOrder: 1},
			{ID: "snip-ports", Name: i18n.T("t_err_ssh_snip_ports_name"), Category: i18n.T("t_err_ssh_snip_cat_net"), Command: "ss -tulpn 2>/dev/null || netstat -tulpn", AutoEnter: true, SortOrder: 2},
			{ID: "snip-docker", Name: i18n.T("t_err_ssh_snip_docker_name"), Category: i18n.T("t_err_ssh_snip_cat_container"), Command: "docker ps --format 'table {{.Names}}\t{{.Status}}\t{{.Ports}}'", AutoEnter: true, SortOrder: 3},
			{ID: "snip-gpu", Name: i18n.T("t_err_ssh_snip_gpu_name"), Category: i18n.T("t_err_ssh_snip_cat_gpu"), Command: "nvidia-smi", AutoEnter: true, SortOrder: 4},
			{ID: "snip-claude", Name: i18n.T("t_err_ssh_snip_claude_name"), Category: "AI Agent", Command: "claude", AutoEnter: true, SortOrder: 5},
			{ID: "snip-codex", Name: i18n.T("t_err_ssh_snip_codex_name"), Category: "AI Agent", Command: "codex", AutoEnter: true, SortOrder: 6},
		}
		for _, sn := range defaults {
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO ssh_snippets(id, name, category, command, auto_enter, sort_order) VALUES(?, ?, ?, ?, ?, ?)`,
				sn.ID, sn.Name, sn.Category, sn.Command, boolToInt(sn.AutoEnter), sn.SortOrder)
		}
	}
	return nil
}

// --- 文件夹 CRUD ---

const folderSelectCols = `id, parent_id, name, color, icon,
			default_env_tier, default_user, default_jump_host_id, default_key_id,
			default_proxy_type, default_proxy_host, default_proxy_port, default_proxy_user,
			default_proxy_pass_enc, default_proxy_command, expanded,
			sort_order, created_at, updated_at`

func scanFolderRow(sc hostScanner, decryptSecrets bool) (Folder, error) {
	var (
		f           Folder
		proxyStr    string
		proxyPasEnc string
		expInt      int
	)
	if err := sc.Scan(
		&f.ID, &f.ParentID, &f.Name, &f.Color, &f.Icon,
		&f.DefaultEnvTier, &f.DefaultUser, &f.DefaultJumpHostID, &f.DefaultKeyID,
		&proxyStr, &f.DefaultProxyHost, &f.DefaultProxyPort, &f.DefaultProxyUser,
		&proxyPasEnc, &f.DefaultProxyCommand, &expInt,
		&f.SortOrder, &f.CreatedAt, &f.UpdatedAt,
	); err != nil {
		return f, err
	}
	f.DefaultProxyType = ProxyType(proxyStr)
	if f.DefaultProxyType == "" {
		f.DefaultProxyType = ProxyNone
	}
	f.Expanded = expInt != 0
	f.HasDefaultProxyPass = proxyPasEnc != ""
	f.SecretsLoaded = decryptSecrets
	if decryptSecrets && proxyPasEnc != "" {
		if dec, derr := UnprotectSecret(proxyPasEnc); derr == nil {
			f.DefaultProxyPass = dec
		}
	}
	return f, nil
}

func (s *Store) listFoldersInternal(decryptSecrets bool) ([]Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + folderSelectCols + ` FROM ssh_folders ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Folder
	for rows.Next() {
		f, err := scanFolderRow(rows, decryptSecrets)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) ListFolders() ([]Folder, error) {
	return s.listFoldersInternal(true)
}

// ListFoldersMeta 仅加载文件夹元数据并标记 HasDefaultProxyPass，跳过 DPAPI 解密 RPC。
func (s *Store) ListFoldersMeta() ([]Folder, error) {
	return s.listFoldersInternal(false)
}

// GetFolderWithSecrets 按 ID 读取并按需解密单个文件夹（含 DefaultProxyPass）。
func (s *Store) GetFolderWithSecrets(id string) (Folder, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.db.QueryRow(`SELECT `+folderSelectCols+` FROM ssh_folders WHERE id = ?`, id)
	f, err := scanFolderRow(row, true)
	if err == sql.ErrNoRows {
		return Folder{}, false, nil
	}
	if err != nil {
		return Folder{}, false, err
	}
	return f, true, nil
}

// RenameFolder 仅原地更新文件夹名称与更新时间，零 DPAPI 加解密且不触碰既有加密代理口令。
func (s *Store) RenameFolder(id, newName string) error {
	id = sanitizeDBText(strings.TrimSpace(id))
	newName = sanitizeDBText(strings.TrimSpace(newName))
	if newName == "" {
		return i18n.NewError("t_err_ssh_folder_name_empty", "Folder name cannot be empty", nil, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE ssh_folders SET name = ?, updated_at = ? WHERE id = ?`, newName, time.Now().UnixMilli(), id)
	return err
}

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) SaveFolder(f Folder) (Folder, error) {
	return s.saveFolder(f, true)
}

func (s *Store) saveFolder(f Folder, defaultExpanded bool) (Folder, error) {
	f.ID = sanitizeDBText(strings.TrimSpace(f.ID))
	f.ParentID = sanitizeDBText(strings.TrimSpace(f.ParentID))
	f.Name = sanitizeDBText(strings.TrimSpace(f.Name))
	if f.Name == "" {
		return f, i18n.NewError("t_err_ssh_folder_name_empty", "Folder name cannot be empty", nil, nil)
	}
	f.Color = sanitizeDBText(strings.TrimSpace(f.Color))
	f.Icon = sanitizeDBText(strings.TrimSpace(f.Icon))
	f.DefaultUser = sanitizeDBText(strings.TrimSpace(f.DefaultUser))
	f.DefaultJumpHostID = sanitizeDBText(strings.TrimSpace(f.DefaultJumpHostID))
	f.DefaultKeyID = sanitizeDBText(strings.TrimSpace(f.DefaultKeyID))
	f.DefaultProxyHost = sanitizeDBText(strings.TrimSpace(f.DefaultProxyHost))
	f.DefaultProxyUser = sanitizeDBText(strings.TrimSpace(f.DefaultProxyUser))
	f.DefaultProxyCommand = sanitizeDBText(strings.TrimSpace(f.DefaultProxyCommand))
	switch strings.ToLower(strings.TrimSpace(f.DefaultEnvTier)) {
	case "prod", "staging", "dev":
		f.DefaultEnvTier = strings.ToLower(strings.TrimSpace(f.DefaultEnvTier))
	default:
		f.DefaultEnvTier = ""
	}
	if f.DefaultProxyType == "" {
		f.DefaultProxyType = ProxyNone
	}

	now := time.Now().UnixMilli()
	isNew := f.ID == ""
	if isNew {
		f.ID = "fld-" + uuid.NewString()[:8]
		f.CreatedAt = now
		f.Expanded = defaultExpanded
	}
	f.UpdatedAt = now

	// 防成环检查（仅需父子拓扑元数据，零 DPAPI 解密）
	if f.ParentID != "" {
		if f.ParentID == f.ID {
			return f, i18n.NewError("t_err_ssh_folder_move_self", "Folder cannot be moved into itself", nil, nil)
		}
		folders, err := s.ListFoldersMeta()
		if err != nil {
			return f, err
		}
		if IsFolderCycle(f.ID, f.ParentID, folders) {
			return f, i18n.NewError("t_err_ssh_folder_cycle", "Circular folder hierarchy detected", nil, nil)
		}
	}

	proxyPassEnc, err := ProtectSecret(f.DefaultProxyPass)
	if err != nil {
		return f, err
	}
	f.HasDefaultProxyPass = f.DefaultProxyPass != ""
	f.SecretsLoaded = true

	s.mu.Lock()
	defer s.mu.Unlock()
	if isNew && f.SortOrder == 0 {
		var maxOrd int
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM ssh_folders WHERE parent_id = ?`, f.ParentID).Scan(&maxOrd)
		f.SortOrder = maxOrd + 10
	}
	err = execSaveFolderSQL(s.db, f, proxyPassEnc)
	return f, err
}

func execSaveFolderSQL(ex sqlExecer, f Folder, proxyPassEnc string) error {
	_, err := ex.Exec(`
		INSERT INTO ssh_folders(
			id, parent_id, name, color, icon,
			default_env_tier, default_user, default_jump_host_id, default_key_id,
			default_proxy_type, default_proxy_host, default_proxy_port, default_proxy_user,
			default_proxy_pass_enc, default_proxy_command, expanded,
			sort_order, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_id = excluded.parent_id,
			name = excluded.name,
			color = excluded.color,
			icon = excluded.icon,
			default_env_tier = excluded.default_env_tier,
			default_user = excluded.default_user,
			default_jump_host_id = excluded.default_jump_host_id,
			default_key_id = excluded.default_key_id,
			default_proxy_type = excluded.default_proxy_type,
			default_proxy_host = excluded.default_proxy_host,
			default_proxy_port = excluded.default_proxy_port,
			default_proxy_user = excluded.default_proxy_user,
			default_proxy_pass_enc = excluded.default_proxy_pass_enc,
			default_proxy_command = excluded.default_proxy_command,
			sort_order = excluded.sort_order,
			updated_at = excluded.updated_at
	`,
		f.ID, f.ParentID, f.Name, f.Color, f.Icon,
		f.DefaultEnvTier, f.DefaultUser, f.DefaultJumpHostID, f.DefaultKeyID,
		string(f.DefaultProxyType), f.DefaultProxyHost, f.DefaultProxyPort, f.DefaultProxyUser,
		proxyPassEnc, f.DefaultProxyCommand, boolToInt(f.Expanded),
		f.SortOrder, f.CreatedAt, f.UpdatedAt,
	)
	return err
}

func (s *Store) SetFolderExpanded(id string, expanded bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE ssh_folders SET expanded = ? WHERE id = ?`, boolToInt(expanded), id)
	return err
}

func (s *Store) SetAllFoldersExpanded(expanded bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE ssh_folders SET expanded = ?`, boolToInt(expanded))
	return err
}

func (s *Store) DeleteFolder(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// 将被删文件夹下的主机与子目录提升到其父目录，避免误丢主机
	var parentID string
	_ = tx.QueryRow(`SELECT parent_id FROM ssh_folders WHERE id = ?`, id).Scan(&parentID)
	if _, err := tx.Exec(`UPDATE ssh_hosts SET folder_id = ? WHERE folder_id = ?`, parentID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE ssh_folders SET parent_id = ? WHERE parent_id = ?`, parentID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM ssh_folders WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// --- 主机 CRUD（自动 DPAPI 加密/解密） ---

const hostSelectCols = `id, folder_id, name, protocol, host, port, username, auth_type,
			password_enc, key_id, key_path, key_content_enc, passphrase_enc, totp_secret_enc, env_tier, tmux_session,
			jump_host_id, proxy_type, proxy_host, proxy_port, proxy_user, proxy_pass_enc, proxy_command,
			keep_alive_sec, connect_timeout_sec, term_type, forward_agent, enable_x11, env_vars,
			startup_cmd, auto_macro_id, follow_sftp, pinned, inherit_folder_defaults, color, protocol_cfg_json,
			tags_json, notes, os_family,
			sort_order, last_used_at, created_at, updated_at`

func (s *Store) listHostsInternal(decryptSecrets bool) ([]HostProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + hostSelectCols + ` FROM ssh_hosts ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostProfile
	for rows.Next() {
		h, err := scanHostRow(rows, decryptSecrets)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) ListHosts() ([]HostProfile, error) {
	return s.listHostsInternal(true)
}

// ListHostsMeta 仅加载主机非敏感元数据并填充 Has* 存在性标记，跳过全部 DPAPI LSASS RPC 解密。
func (s *Store) ListHostsMeta() ([]HostProfile, error) {
	return s.listHostsInternal(false)
}

func (s *Store) GetHost(id string) (HostProfile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.db.QueryRow(`SELECT `+hostSelectCols+` FROM ssh_hosts WHERE id = ?`, id)
	h, err := scanHostRow(row, true)
	if err == sql.ErrNoRows {
		return HostProfile{}, false, nil
	}
	if err != nil {
		return HostProfile{}, false, err
	}
	return h, true, nil
}

// GetHostWithSecrets 按需读取并解密单台主机的全部凭据（仅在建连、编辑或导出时调用）。
func (s *Store) GetHostWithSecrets(id string) (HostProfile, bool, error) {
	return s.GetHost(id)
}

type hostScanner interface {
	Scan(dest ...any) error
}

func scanHostRow(sc hostScanner, decryptSecrets bool) (HostProfile, error) {
	var (
		h            HostProfile
		protoStr     string
		authStr      string
		proxyStr     string
		passEnc      string
		keyContEnc   string
		passphrEnc   string
		totpEnc      string
		proxyPasEnc  string
		fwdAgentInt  int
		x11Int       int
		followInt    int
		pinnedInt    int
		inheritInt   int
		protoCfgJSON string
		tagsJSON     string
	)
	if err := sc.Scan(
		&h.ID, &h.FolderID, &h.Name, &protoStr, &h.Host, &h.Port, &h.User, &authStr,
		&passEnc, &h.KeyID, &h.KeyPath, &keyContEnc, &passphrEnc, &totpEnc, &h.EnvTier, &h.TmuxSession,
		&h.JumpHostID, &proxyStr, &h.ProxyHost, &h.ProxyPort, &h.ProxyUser, &proxyPasEnc, &h.ProxyCommand,
		&h.KeepAliveSec, &h.ConnectTimeoutSec, &h.TermType, &fwdAgentInt, &x11Int, &h.EnvVars,
		&h.StartupCmd, &h.AutoMacroID, &followInt, &pinnedInt, &inheritInt, &h.Color, &protoCfgJSON,
		&tagsJSON, &h.Notes, &h.OSFamily,
		&h.SortOrder, &h.LastUsedAt, &h.CreatedAt, &h.UpdatedAt,
	); err != nil {
		return h, err
	}
	h.Protocol = HostProtocol(protoStr)
	h.Protocol = h.EffectiveProtocol()
	h.ForwardAgent = fwdAgentInt != 0
	h.EnableX11 = x11Int != 0
	h.Pinned = pinnedInt != 0
	h.InheritFolderDefaults = inheritInt != 0
	h.AuthType = AuthType(authStr)
	if h.AuthType == "" {
		h.AuthType = AuthPassword
	}
	h.ProxyType = ProxyType(proxyStr)
	if h.ProxyType == "" {
		h.ProxyType = ProxyNone
	}
	h.FollowSFTP = followInt != 0
	if protoCfgJSON != "" && protoCfgJSON != "{}" {
		_ = json.Unmarshal([]byte(protoCfgJSON), &h.ProtocolCfg)
	}
	if tagsJSON != "" {
		_ = json.Unmarshal([]byte(tagsJSON), &h.Tags)
	}
	h.HasPassword = passEnc != ""
	h.HasKeyContent = keyContEnc != ""
	h.HasPassphrase = passphrEnc != ""
	h.HasTOTPSecret = totpEnc != ""
	h.HasProxyPass = proxyPasEnc != ""
	h.SecretsLoaded = decryptSecrets
	if decryptSecrets {
		if passEnc != "" {
			if dec, err := UnprotectSecret(passEnc); err == nil {
				h.Password = dec
			}
		}
		if keyContEnc != "" {
			if dec, err := UnprotectSecret(keyContEnc); err == nil {
				h.KeyContent = dec
			}
		}
		if passphrEnc != "" {
			if dec, err := UnprotectSecret(passphrEnc); err == nil {
				h.Passphrase = dec
			}
		}
		if totpEnc != "" {
			if dec, err := UnprotectSecret(totpEnc); err == nil {
				h.TOTPSecret = dec
			}
		}
		if proxyPasEnc != "" {
			if dec, err := UnprotectSecret(proxyPasEnc); err == nil {
				h.ProxyPass = dec
			}
		}
	}
	return h, nil
}

type preparedHostWrite struct {
	host         HostProfile
	isNew        bool
	passEnc      string
	keyContEnc   string
	passphrEnc   string
	totpEnc      string
	proxyPassEnc string
	protoCfgJSON string
	tagsJSON     string
}

func normalizeHostProfile(h HostProfile, hasFolder bool) (HostProfile, error) {
	h.Protocol = h.EffectiveProtocol()
	h.ID = sanitizeDBText(strings.TrimSpace(h.ID))
	h.FolderID = sanitizeDBText(strings.TrimSpace(h.FolderID))
	h.Host = sanitizeDBText(strings.TrimSpace(h.Host))
	h.Name = sanitizeDBText(strings.TrimSpace(h.Name))
	h.User = sanitizeDBText(strings.TrimSpace(h.User))
	h.KeyPath = sanitizeDBText(h.KeyPath)
	h.JumpHostID = sanitizeDBText(strings.TrimSpace(h.JumpHostID))
	h.ProxyHost = sanitizeDBText(strings.TrimSpace(h.ProxyHost))
	h.ProxyUser = sanitizeDBText(strings.TrimSpace(h.ProxyUser))
	h.ProxyCommand = sanitizeDBText(strings.TrimSpace(h.ProxyCommand))
	h.StartupCmd = sanitizeDBText(h.StartupCmd)
	h.Notes = sanitizeDBText(h.Notes)
	h.OSFamily = sanitizeDBText(strings.TrimSpace(h.OSFamily))
	if len(h.Tags) > 0 {
		tags := make([]string, len(h.Tags))
		for i := range h.Tags {
			tags[i] = sanitizeDBText(h.Tags[i])
		}
		h.Tags = tags
	}
	if h.ProtocolCfg.Serial != nil {
		sc := *h.ProtocolCfg.Serial
		sc.PortName = sanitizeDBText(strings.TrimSpace(sc.PortName))
		sc.Parity = sanitizeDBText(strings.TrimSpace(sc.Parity))
		sc.FlowControl = sanitizeDBText(strings.TrimSpace(sc.FlowControl))
		h.ProtocolCfg.Serial = &sc
	}
	if h.ProtocolCfg.RDP != nil {
		rc := *h.ProtocolCfg.RDP
		rc.Domain = sanitizeDBText(strings.TrimSpace(rc.Domain))
		h.ProtocolCfg.RDP = &rc
	}
	if h.ProtocolCfg.Exec != nil {
		ec := *h.ProtocolCfg.Exec
		ec.SSHHostID = sanitizeDBText(strings.TrimSpace(ec.SSHHostID))
		ec.Container = sanitizeDBText(strings.TrimSpace(ec.Container))
		ec.Namespace = sanitizeDBText(strings.TrimSpace(ec.Namespace))
		ec.Pod = sanitizeDBText(strings.TrimSpace(ec.Pod))
		ec.KubeContext = sanitizeDBText(strings.TrimSpace(ec.KubeContext))
		ec.Shell = sanitizeDBText(strings.TrimSpace(ec.Shell))
		h.ProtocolCfg.Exec = &ec
	}
	// 非 SSH 协议根据 ProtocolCfg 兜底主目标标识
	switch h.Protocol {
	case ProtocolSerial:
		if h.Host == "" && h.ProtocolCfg.Serial != nil {
			h.Host = strings.TrimSpace(h.ProtocolCfg.Serial.PortName)
		}
	case ProtocolDocker:
		if h.Host == "" && h.ProtocolCfg.Exec != nil {
			h.Host = strings.TrimSpace(h.ProtocolCfg.Exec.Container)
		}
	case ProtocolK8s:
		if h.Host == "" && h.ProtocolCfg.Exec != nil {
			h.Host = strings.TrimSpace(h.ProtocolCfg.Exec.Pod)
		}
	}
	if h.Host == "" {
		return h, i18n.NewError("t_err_ssh_host_empty", "Host address cannot be empty", nil, nil)
	}
	if h.Name == "" {
		h.Name = h.Host
	}
	if h.User == "" && h.Protocol == ProtocolSSH && !(h.InheritFolderDefaults && (hasFolder || h.FolderID != "")) {
		h.User = "root"
	}
	if h.Port <= 0 || h.Port > 65535 {
		h.Port = h.EffectivePort()
	}
	if h.AuthType == "" {
		if strings.TrimSpace(h.KeyPath) != "" || strings.TrimSpace(h.KeyContent) != "" || strings.TrimSpace(h.KeyID) != "" {
			h.AuthType = AuthKey
		} else {
			h.AuthType = AuthPassword
		}
	}
	if h.ProxyType == "" {
		h.ProxyType = ProxyNone
	}
	if h.KeepAliveSec < -1 {
		h.KeepAliveSec = -1
	}
	if h.ConnectTimeoutSec < 0 {
		h.ConnectTimeoutSec = 0
	}
	h.TermType = sanitizeDBText(strings.TrimSpace(h.TermType))
	h.EnvVars = sanitizeDBText(strings.TrimSpace(h.EnvVars))
	h.KeyID = sanitizeDBText(strings.TrimSpace(h.KeyID))
	h.AutoMacroID = sanitizeDBText(strings.TrimSpace(h.AutoMacroID))
	h.Color = sanitizeDBText(strings.TrimSpace(h.Color))
	h.TmuxSession = sanitizeDBText(strings.TrimSpace(h.TmuxSession))
	switch strings.ToLower(strings.TrimSpace(h.EnvTier)) {
	case "prod", "staging", "dev":
		h.EnvTier = strings.ToLower(strings.TrimSpace(h.EnvTier))
	default:
		h.EnvTier = ""
	}
	h.TOTPSecret = sanitizeDBText(NormalizeTOTPSecret(h.TOTPSecret))
	return h, nil
}

func prepareHostForSave(h HostProfile) (preparedHostWrite, error) {
	h, err := normalizeHostProfile(h, strings.TrimSpace(h.FolderID) != "")
	if err != nil {
		return preparedHostWrite{host: h}, err
	}
	now := time.Now().UnixMilli()
	isNew := h.ID == ""
	if isNew {
		h.ID = "ssh-" + uuid.NewString()[:8]
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	if h.JumpHostID == h.ID {
		return preparedHostWrite{host: h}, i18n.NewError("t_err_ssh_jump_self", "Jump host cannot point to the host itself", nil, nil)
	}

	passEnc, err := ProtectSecret(h.Password)
	if err != nil {
		return preparedHostWrite{host: h}, err
	}
	keyContEnc, err := ProtectSecret(h.KeyContent)
	if err != nil {
		return preparedHostWrite{host: h}, err
	}
	passphrEnc, err := ProtectSecret(h.Passphrase)
	if err != nil {
		return preparedHostWrite{host: h}, err
	}
	totpEnc, err := ProtectSecret(h.TOTPSecret)
	if err != nil {
		return preparedHostWrite{host: h}, err
	}
	proxyPassEnc, err := ProtectSecret(h.ProxyPass)
	if err != nil {
		return preparedHostWrite{host: h}, err
	}
	h.HasPassword = h.Password != ""
	h.HasKeyContent = h.KeyContent != ""
	h.HasPassphrase = h.Passphrase != ""
	h.HasTOTPSecret = h.TOTPSecret != ""
	h.HasProxyPass = h.ProxyPass != ""
	h.SecretsLoaded = true
	tagsBytes, _ := json.Marshal(h.Tags)
	if len(tagsBytes) == 0 {
		tagsBytes = []byte("[]")
	}
	protoCfgBytes, _ := json.Marshal(h.ProtocolCfg)
	if len(protoCfgBytes) == 0 {
		protoCfgBytes = []byte("{}")
	}
	return preparedHostWrite{
		host:         h,
		isNew:        isNew,
		passEnc:      passEnc,
		keyContEnc:   keyContEnc,
		passphrEnc:   passphrEnc,
		totpEnc:      totpEnc,
		proxyPassEnc: proxyPassEnc,
		protoCfgJSON: sanitizeDBText(string(protoCfgBytes)),
		tagsJSON:     sanitizeDBText(string(tagsBytes)),
	}, nil
}

func execSaveHostSQL(ex sqlExecer, pw *preparedHostWrite) error {
	h := &pw.host
	if pw.isNew && h.SortOrder == 0 {
		var maxOrd int
		_ = ex.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM ssh_hosts WHERE folder_id = ?`, h.FolderID).Scan(&maxOrd)
		h.SortOrder = maxOrd + 10
	}
	_, err := ex.Exec(`
		INSERT INTO ssh_hosts(
			id, folder_id, name, protocol, host, port, username, auth_type,
			password_enc, key_id, key_path, key_content_enc, passphrase_enc, totp_secret_enc, env_tier, tmux_session,
			jump_host_id, proxy_type, proxy_host, proxy_port, proxy_user, proxy_pass_enc, proxy_command,
			keep_alive_sec, connect_timeout_sec, term_type, forward_agent, enable_x11, env_vars,
			startup_cmd, auto_macro_id, follow_sftp, pinned, inherit_folder_defaults, color, protocol_cfg_json,
			tags_json, notes, os_family,
			sort_order, last_used_at, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			folder_id = excluded.folder_id,
			name = excluded.name,
			protocol = excluded.protocol,
			host = excluded.host,
			port = excluded.port,
			username = excluded.username,
			auth_type = excluded.auth_type,
			password_enc = excluded.password_enc,
			key_id = excluded.key_id,
			key_path = excluded.key_path,
			key_content_enc = excluded.key_content_enc,
			passphrase_enc = excluded.passphrase_enc,
			totp_secret_enc = excluded.totp_secret_enc,
			env_tier = excluded.env_tier,
			tmux_session = excluded.tmux_session,
			jump_host_id = excluded.jump_host_id,
			proxy_type = excluded.proxy_type,
			proxy_host = excluded.proxy_host,
			proxy_port = excluded.proxy_port,
			proxy_user = excluded.proxy_user,
			proxy_pass_enc = excluded.proxy_pass_enc,
			proxy_command = excluded.proxy_command,
			keep_alive_sec = excluded.keep_alive_sec,
			connect_timeout_sec = excluded.connect_timeout_sec,
			term_type = excluded.term_type,
			forward_agent = excluded.forward_agent,
			enable_x11 = excluded.enable_x11,
			env_vars = excluded.env_vars,
			startup_cmd = excluded.startup_cmd,
			auto_macro_id = excluded.auto_macro_id,
			follow_sftp = excluded.follow_sftp,
			pinned = excluded.pinned,
			inherit_folder_defaults = excluded.inherit_folder_defaults,
			color = excluded.color,
			protocol_cfg_json = excluded.protocol_cfg_json,
			tags_json = excluded.tags_json,
			notes = excluded.notes,
			os_family = excluded.os_family,
			sort_order = excluded.sort_order,
			last_used_at = excluded.last_used_at,
			updated_at = excluded.updated_at
	`,
		h.ID, h.FolderID, h.Name, string(h.Protocol), h.Host, h.Port, h.User, string(h.AuthType),
		pw.passEnc, h.KeyID, h.KeyPath, pw.keyContEnc, pw.passphrEnc, pw.totpEnc, h.EnvTier, h.TmuxSession,
		h.JumpHostID, string(h.ProxyType), h.ProxyHost, h.ProxyPort, h.ProxyUser, pw.proxyPassEnc, h.ProxyCommand,
		h.KeepAliveSec, h.ConnectTimeoutSec, h.TermType, boolToInt(h.ForwardAgent), boolToInt(h.EnableX11), h.EnvVars,
		h.StartupCmd, h.AutoMacroID, boolToInt(h.FollowSFTP), boolToInt(h.Pinned), boolToInt(h.InheritFolderDefaults), h.Color, pw.protoCfgJSON,
		pw.tagsJSON, h.Notes, h.OSFamily,
		h.SortOrder, h.LastUsedAt, h.CreatedAt, h.UpdatedAt,
	)
	return err
}

func (s *Store) SaveHost(h HostProfile) (HostProfile, error) {
	pw, err := prepareHostForSave(h)
	if err != nil {
		return pw.host, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = execSaveHostSQL(s.db, &pw)
	return pw.host, err
}

type batchHostWrite struct {
	Profile HostProfile
	IsNew   bool
}

// savePreparedHostsBatchTx 在单个数据库事务内写入已完成校验与凭据加密的主机批次。
func (s *Store) savePreparedHostsBatchTx(prepared []preparedHostWrite) ([]HostProfile, []error) {
	return s.savePreparedHostsBatchTxContext(context.Background(), prepared)
}

type importTxExecer struct {
	ctx context.Context
	tx  *sql.Tx
}

func (e importTxExecer) Exec(query string, args ...any) (sql.Result, error) {
	return e.tx.ExecContext(e.ctx, query, args...)
}

func (e importTxExecer) QueryRow(query string, args ...any) *sql.Row {
	return e.tx.QueryRowContext(e.ctx, query, args...)
}

func (s *Store) savePreparedHostsBatchTxContext(ctx context.Context, prepared []preparedHostWrite) ([]HostProfile, []error) {
	if len(prepared) == 0 {
		return nil, nil
	}
	errs := make([]error, len(prepared))
	out := make([]HostProfile, len(prepared))
	failBatch := func(err error) ([]HostProfile, []error) {
		for i := range prepared {
			out[i] = prepared[i].host
			if errs[i] == nil {
				errs[i] = err
			}
		}
		return out, errs
	}
	if err := ctx.Err(); err != nil {
		return failBatch(err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return failBatch(err)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return failBatch(err)
	}
	// Conn.Close 等待 context 触发的自动回滚结束，返回后才允许宿主关库。
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return failBatch(err)
	}
	defer tx.Rollback()
	ex := importTxExecer{ctx: ctx, tx: tx}

	maxOrderByFolder := make(map[string]int)
	assignedOrderByID := make(map[string]int, len(prepared))
	for idx := range prepared {
		if err := ctx.Err(); err != nil {
			return failBatch(err)
		}
		pw := &prepared[idx]
		if _, loaded := maxOrderByFolder[pw.host.FolderID]; !loaded {
			var maxOrd int
			if err := ex.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM ssh_hosts WHERE folder_id = ?`, pw.host.FolderID).Scan(&maxOrd); err != nil {
				return failBatch(err)
			}
			maxOrderByFolder[pw.host.FolderID] = maxOrd
		}
		if pw.host.SortOrder == 0 {
			if pw.isNew {
				pw.host.SortOrder = maxOrderByFolder[pw.host.FolderID] + 10
			} else if prevOrd := assignedOrderByID[pw.host.ID]; prevOrd > 0 {
				pw.host.SortOrder = prevOrd
			}
		}
		if pw.host.SortOrder > 0 {
			assignedOrderByID[pw.host.ID] = pw.host.SortOrder
			if pw.host.SortOrder > maxOrderByFolder[pw.host.FolderID] {
				maxOrderByFolder[pw.host.FolderID] = pw.host.SortOrder
			}
		}
		if err := execSaveHostSQL(ex, pw); err != nil {
			errs[idx] = err
		}
	}
	if err := ctx.Err(); err != nil {
		return failBatch(err)
	}
	if err := tx.Commit(); err != nil {
		return failBatch(err)
	}
	for i := range prepared {
		out[i] = prepared[i].host
	}
	return out, errs
}

// saveHostsBatchTx 在单个数据库事务内批量落库多台主机（DPAPI 加密在锁外完成），避免百/千台主机导入逐条刷盘。
func (s *Store) saveHostsBatchTx(items []batchHostWrite) ([]HostProfile, []error) {
	if len(items) == 0 {
		return nil, nil
	}
	prepared := make([]preparedHostWrite, 0, len(items))
	validIdx := make([]int, 0, len(items))
	errs := make([]error, len(items))
	out := make([]HostProfile, len(items))
	usedNewIDs := make(map[string]bool, len(items))
	for i, it := range items {
		pw, err := prepareHostForSave(it.Profile)
		if err != nil {
			errs[i] = err
			out[i] = pw.host
			continue
		}
		if it.IsNew {
			pw.isNew = true
			if pw.host.CreatedAt == 0 {
				pw.host.CreatedAt = pw.host.UpdatedAt
			}
			for usedNewIDs[pw.host.ID] {
				pw.host.ID = "ssh-" + uuid.NewString()[:8]
			}
			usedNewIDs[pw.host.ID] = true
		}
		prepared = append(prepared, pw)
		validIdx = append(validIdx, i)
	}
	if len(prepared) == 0 {
		return out, errs
	}
	saved, batchErrs := s.savePreparedHostsBatchTx(prepared)
	for j, idx := range validIdx {
		out[idx] = saved[j]
		errs[idx] = batchErrs[j]
	}
	return out, errs
}

func (s *Store) SetHostPinned(id string, pinned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE ssh_hosts SET pinned = ?, updated_at = ? WHERE id = ?`, boolToInt(pinned), time.Now().UnixMilli(), id)
	return err
}

func (s *Store) TouchHostUsed(id, osFamily string) error {
	id = sanitizeDBText(strings.TrimSpace(id))
	osFamily = sanitizeDBText(strings.TrimSpace(osFamily))
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	if osFamily != "" {
		_, err := s.db.Exec(`UPDATE ssh_hosts SET last_used_at = ?, os_family = ? WHERE id = ?`, now, osFamily, id)
		return err
	}
	_, err := s.db.Exec(`UPDATE ssh_hosts SET last_used_at = ? WHERE id = ?`, now, id)
	return err
}

func (s *Store) DeleteHost(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, _ = tx.Exec(`UPDATE ssh_hosts SET jump_host_id = '' WHERE jump_host_id = ?`, id)
	_, _ = tx.Exec(`UPDATE ssh_folders SET default_jump_host_id = '' WHERE default_jump_host_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM ssh_tunnels WHERE host_id = ?`, id)
	_, _ = tx.Exec(`DELETE FROM ssh_sftp_bookmarks WHERE host_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM ssh_hosts WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// --- 端口转发规则 CRUD ---

func (s *Store) ListTunnels() ([]TunnelRule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, host_id, name, mode, bind_host, listen_port, target_host, target_port, auto_start, created_at
		FROM ssh_tunnels ORDER BY created_at ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TunnelRule
	for rows.Next() {
		var r TunnelRule
		var modeStr string
		var autoInt int
		if err := rows.Scan(&r.ID, &r.HostID, &r.Name, &modeStr, &r.BindHost, &r.ListenPort, &r.TargetHost, &r.TargetPort, &autoInt, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Mode = TunnelMode(modeStr)
		r.AutoStart = autoInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveTunnel(r TunnelRule) (TunnelRule, error) {
	r.ID = sanitizeDBText(strings.TrimSpace(r.ID))
	r.HostID = sanitizeDBText(strings.TrimSpace(r.HostID))
	r.Name = sanitizeDBText(strings.TrimSpace(r.Name))
	r.BindHost = sanitizeDBText(strings.TrimSpace(r.BindHost))
	if r.HostID == "" {
		return r, i18n.NewError("t_err_ssh_tunnel_host_required", "Please select an SSH host for the tunnel", nil, nil)
	}
	if r.BindHost == "" {
		r.BindHost = "127.0.0.1"
	}
	if r.Mode == "" {
		r.Mode = TunnelLocal
	}
	if r.ListenPort <= 0 || r.ListenPort > 65535 {
		return r, i18n.NewError("t_err_ssh_tunnel_listen_port_range", "Listen port must be in range 1-65535", nil, nil)
	}
	if r.Mode != TunnelDynamic {
		r.TargetHost = sanitizeDBText(strings.TrimSpace(r.TargetHost))
		if r.TargetHost == "" {
			r.TargetHost = "127.0.0.1"
		}
		if r.TargetPort <= 0 || r.TargetPort > 65535 {
			return r, i18n.NewError("t_err_ssh_tunnel_target_port_range", "Target port must be in range 1-65535", nil, nil)
		}
	}
	if r.Name == "" {
		if r.Mode == TunnelDynamic {
			r.Name = fmt.Sprintf("SOCKS5 :%d", r.ListenPort)
		} else {
			r.Name = fmt.Sprintf("%s :%d -> %s:%d", strings.ToUpper(string(r.Mode)), r.ListenPort, r.TargetHost, r.TargetPort)
		}
	}
	if strings.TrimSpace(r.ID) == "" {
		r.ID = "tun-" + uuid.NewString()[:8]
		r.CreatedAt = time.Now().UnixMilli()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_tunnels(id, host_id, name, mode, bind_host, listen_port, target_host, target_port, auto_start, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			host_id = excluded.host_id,
			name = excluded.name,
			mode = excluded.mode,
			bind_host = excluded.bind_host,
			listen_port = excluded.listen_port,
			target_host = excluded.target_host,
			target_port = excluded.target_port,
			auto_start = excluded.auto_start
	`, r.ID, r.HostID, r.Name, string(r.Mode), r.BindHost, r.ListenPort, r.TargetHost, r.TargetPort, boolToInt(r.AutoStart), r.CreatedAt)
	return r, err
}

func (s *Store) DeleteTunnel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_tunnels WHERE id = ?`, id)
	return err
}

// --- Known Hosts (TOFU) ---

func (s *Store) GetKnownHost(hostAddr string) (KnownHostEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var e KnownHostEntry
	err := s.db.QueryRow(`SELECT host_addr, key_type, fingerprint, public_key, added_at FROM ssh_known_hosts WHERE host_addr = ?`, hostAddr).
		Scan(&e.HostAddr, &e.KeyType, &e.Fingerprint, &e.PublicKey, &e.AddedAt)
	if err == sql.ErrNoRows {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	return e, true, nil
}

func (s *Store) SaveKnownHost(e KnownHostEntry) error {
	e.HostAddr = sanitizeDBText(e.HostAddr)
	e.KeyType = sanitizeDBText(e.KeyType)
	e.Fingerprint = sanitizeDBText(e.Fingerprint)
	e.PublicKey = sanitizeDBText(e.PublicKey)
	if e.AddedAt == 0 {
		e.AddedAt = time.Now().UnixMilli()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_known_hosts(host_addr, key_type, fingerprint, public_key, added_at)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(host_addr) DO UPDATE SET
			key_type = excluded.key_type,
			fingerprint = excluded.fingerprint,
			public_key = excluded.public_key,
			added_at = excluded.added_at
	`, e.HostAddr, e.KeyType, e.Fingerprint, e.PublicKey, e.AddedAt)
	return err
}

// InsertKnownHostIfAbsent 仅在尚无记录时原子写入首次信任指纹；若并发已写入完全相同指纹则幂等返回 true，若已写入不同指纹则返回 false 不覆盖
func (s *Store) InsertKnownHostIfAbsent(e KnownHostEntry) (bool, error) {
	e.HostAddr = sanitizeDBText(e.HostAddr)
	e.KeyType = sanitizeDBText(e.KeyType)
	e.Fingerprint = sanitizeDBText(e.Fingerprint)
	e.PublicKey = sanitizeDBText(e.PublicKey)
	if e.AddedAt == 0 {
		e.AddedAt = time.Now().UnixMilli()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`
		INSERT OR IGNORE INTO ssh_known_hosts(host_addr, key_type, fingerprint, public_key, added_at)
		VALUES(?, ?, ?, ?, ?)
	`, e.HostAddr, e.KeyType, e.Fingerprint, e.PublicKey, e.AddedAt)
	if err != nil {
		return false, err
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		return true, nil
	}
	var curFP string
	if qerr := s.db.QueryRow(`SELECT fingerprint FROM ssh_known_hosts WHERE host_addr = ?`, e.HostAddr).Scan(&curFP); qerr != nil {
		if qerr == sql.ErrNoRows {
			return false, nil
		}
		return false, qerr
	}
	return curFP == e.Fingerprint, nil
}

// UpdateKnownHostIfFingerprintMatches 仅当库中当前指纹仍等于 expectedOldFP 时才原子更新为新指纹（CAS）；
// 若另一并发确认已写入完全相同的新指纹则幂等返回 true，若期间已被改为其他指纹或重置则返回 false 拒绝过期覆盖。
func (s *Store) UpdateKnownHostIfFingerprintMatches(e KnownHostEntry, expectedOldFP string) (bool, error) {
	e.HostAddr = sanitizeDBText(e.HostAddr)
	e.KeyType = sanitizeDBText(e.KeyType)
	e.Fingerprint = sanitizeDBText(e.Fingerprint)
	e.PublicKey = sanitizeDBText(e.PublicKey)
	if e.AddedAt == 0 {
		e.AddedAt = time.Now().UnixMilli()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`
		UPDATE ssh_known_hosts
		SET key_type = ?, fingerprint = ?, public_key = ?, added_at = ?
		WHERE host_addr = ? AND fingerprint = ?
	`, e.KeyType, e.Fingerprint, e.PublicKey, e.AddedAt, e.HostAddr, expectedOldFP)
	if err != nil {
		return false, err
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n > 0 {
		return true, nil
	}
	var curFP string
	if qerr := s.db.QueryRow(`SELECT fingerprint FROM ssh_known_hosts WHERE host_addr = ?`, e.HostAddr).Scan(&curFP); qerr != nil {
		if qerr == sql.ErrNoRows {
			return false, nil
		}
		return false, qerr
	}
	return curFP == e.Fingerprint, nil
}

func (s *Store) DeleteKnownHost(hostAddr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_known_hosts WHERE host_addr = ?`, hostAddr)
	return err
}

// ListKnownHosts 返回应用内置 TOFU 数据库中全部已信任主机公钥指纹记录（按最近更新倒序）
func (s *Store) ListKnownHosts() ([]KnownHostEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT host_addr, key_type, fingerprint, public_key, added_at FROM ssh_known_hosts ORDER BY added_at DESC, host_addr ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KnownHostEntry
	for rows.Next() {
		var e KnownHostEntry
		if err := rows.Scan(&e.HostAddr, &e.KeyType, &e.Fingerprint, &e.PublicKey, &e.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- 快捷命令片段 ---

func (s *Store) ListSnippets() ([]QuickSnippet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, name, category, command, auto_enter, sort_order FROM ssh_snippets ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QuickSnippet
	for rows.Next() {
		var sn QuickSnippet
		var autoInt int
		if err := rows.Scan(&sn.ID, &sn.Name, &sn.Category, &sn.Command, &autoInt, &sn.SortOrder); err != nil {
			return nil, err
		}
		sn.AutoEnter = autoInt != 0
		out = append(out, sn)
	}
	return out, rows.Err()
}

func (s *Store) SaveSnippet(sn QuickSnippet) (QuickSnippet, error) {
	sn.ID = sanitizeDBText(strings.TrimSpace(sn.ID))
	sn.Name = sanitizeDBText(strings.TrimSpace(sn.Name))
	sn.Command = sanitizeDBText(strings.TrimSpace(sn.Command))
	sn.Category = sanitizeDBText(strings.TrimSpace(sn.Category))
	if sn.Name == "" || sn.Command == "" {
		return sn, i18n.NewError("t_err_ssh_snippet_empty", "Snippet name and command cannot be empty", nil, nil)
	}
	if sn.Category == "" {
		sn.Category = i18n.T("t_err_ssh_snip_cat_default")
	}
	if sn.ID == "" {
		sn.ID = "snip-" + uuid.NewString()[:8]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_snippets(id, name, category, command, auto_enter, sort_order)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			category = excluded.category,
			command = excluded.command,
			auto_enter = excluded.auto_enter,
			sort_order = excluded.sort_order
	`, sn.ID, sn.Name, sn.Category, sn.Command, boolToInt(sn.AutoEnter), sn.SortOrder)
	return sn, err
}

func (s *Store) DeleteSnippet(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_snippets WHERE id = ?`, id)
	return err
}

// --- SSH 密钥库 CRUD（Windows DPAPI 加密托管私钥与口令） ---

func (s *Store) listKeysInternal(decryptSecrets bool) ([]SSHKeyRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, name, key_type, fingerprint, public_key, private_key_enc, passphrase_enc, notes, created_at, updated_at
		FROM ssh_keys ORDER BY created_at DESC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SSHKeyRecord
	for rows.Next() {
		var k SSHKeyRecord
		var privEnc, passEnc string
		if err := rows.Scan(&k.ID, &k.Name, &k.KeyType, &k.Fingerprint, &k.PublicKey, &privEnc, &passEnc, &k.Notes, &k.CreatedAt, &k.UpdatedAt); err != nil {
			return nil, err
		}
		k.HasPrivateKey = privEnc != ""
		k.HasPassphrase = passEnc != ""
		k.SecretsLoaded = decryptSecrets
		if decryptSecrets {
			if privEnc != "" {
				if dec, derr := UnprotectSecret(privEnc); derr == nil {
					k.PrivateKey = dec
				}
			}
			if passEnc != "" {
				if dec, derr := UnprotectSecret(passEnc); derr == nil {
					k.Passphrase = dec
				}
			}
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) ListKeys() ([]SSHKeyRecord, error) {
	return s.listKeysInternal(true)
}

// ListKeysMeta 仅加载密钥列表公开元数据（公钥/指纹/备注），跳过私钥与口令 DPAPI 解密 RPC。
func (s *Store) ListKeysMeta() ([]SSHKeyRecord, error) {
	return s.listKeysInternal(false)
}

func (s *Store) GetKey(id string) (SSHKeyRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var k SSHKeyRecord
	var privEnc, passEnc string
	err := s.db.QueryRow(`
		SELECT id, name, key_type, fingerprint, public_key, private_key_enc, passphrase_enc, notes, created_at, updated_at
		FROM ssh_keys WHERE id = ?
	`, id).Scan(&k.ID, &k.Name, &k.KeyType, &k.Fingerprint, &k.PublicKey, &privEnc, &passEnc, &k.Notes, &k.CreatedAt, &k.UpdatedAt)
	if err == sql.ErrNoRows {
		return k, false, nil
	}
	if err != nil {
		return k, false, err
	}
	k.HasPrivateKey = privEnc != ""
	k.HasPassphrase = passEnc != ""
	k.SecretsLoaded = true
	if privEnc != "" {
		if dec, derr := UnprotectSecret(privEnc); derr == nil {
			k.PrivateKey = dec
		}
	}
	if passEnc != "" {
		if dec, derr := UnprotectSecret(passEnc); derr == nil {
			k.Passphrase = dec
		}
	}
	return k, true, nil
}

// GetKeyWithSecrets 按需读取并解密单把托管密钥（含私钥与口令）。
func (s *Store) GetKeyWithSecrets(id string) (SSHKeyRecord, bool, error) {
	return s.GetKey(id)
}

func (s *Store) SaveKey(k SSHKeyRecord) (SSHKeyRecord, error) {
	k.ID = sanitizeDBText(strings.TrimSpace(k.ID))
	k.Name = sanitizeDBText(strings.TrimSpace(k.Name))
	k.KeyType = sanitizeDBText(strings.TrimSpace(k.KeyType))
	k.Fingerprint = sanitizeDBText(strings.TrimSpace(k.Fingerprint))
	k.PublicKey = sanitizeDBText(k.PublicKey)
	k.Notes = sanitizeDBText(strings.TrimSpace(k.Notes))
	if k.Name == "" {
		return k, i18n.NewError("t_err_ssh_key_name_empty", "Key name cannot be empty", nil, nil)
	}
	now := time.Now().UnixMilli()
	if k.ID == "" {
		k.ID = "key-" + uuid.NewString()[:8]
		k.CreatedAt = now
	}
	k.UpdatedAt = now
	privEnc, err := ProtectSecret(k.PrivateKey)
	if err != nil {
		return k, err
	}
	passEnc, err := ProtectSecret(k.Passphrase)
	if err != nil {
		return k, err
	}
	k.HasPrivateKey = k.PrivateKey != ""
	k.HasPassphrase = k.Passphrase != ""
	k.SecretsLoaded = true
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec(`
		INSERT INTO ssh_keys(id, name, key_type, fingerprint, public_key, private_key_enc, passphrase_enc, notes, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			key_type = excluded.key_type,
			fingerprint = excluded.fingerprint,
			public_key = excluded.public_key,
			private_key_enc = excluded.private_key_enc,
			passphrase_enc = excluded.passphrase_enc,
			notes = excluded.notes,
			updated_at = excluded.updated_at
	`, k.ID, k.Name, k.KeyType, k.Fingerprint, k.PublicKey, privEnc, passEnc, strings.TrimSpace(k.Notes), k.CreatedAt, k.UpdatedAt)
	return k, err
}

func (s *Store) DeleteKey(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, _ = tx.Exec(`UPDATE ssh_hosts SET key_id = '' WHERE key_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM ssh_keys WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// --- 跨主机命令历史 ---

func (s *Store) RecordCommandHistory(hostID, hostName, command string) error {
	hostID = sanitizeDBText(hostID)
	hostName = sanitizeDBText(hostName)
	cmd := sanitizeDBText(strings.TrimSpace(command))
	if len(cmd) < 2 || len(cmd) > 600 || strings.ContainsAny(cmd, "\r\n") {
		return nil
	}
	now := time.Now().UnixMilli()
	id := "hist-" + uuid.NewString()[:8]
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`
		INSERT INTO ssh_cmd_history(id, host_id, host_name, command, used_count, last_used_at)
		VALUES(?, ?, ?, ?, 1, ?)
		ON CONFLICT(command) DO UPDATE SET
			host_id = excluded.host_id,
			host_name = excluded.host_name,
			used_count = ssh_cmd_history.used_count + 1,
			last_used_at = excluded.last_used_at
	`, id, hostID, hostName, cmd, now); err != nil {
		return err
	}
	if hostID != "" {
		if _, err := tx.Exec(`
			INSERT INTO ssh_cmd_history_hosts(host_id, host_name, command, used_count, last_used_at)
			VALUES(?, ?, ?, 1, ?)
			ON CONFLICT(host_id, command) DO UPDATE SET
				host_name = excluded.host_name,
				used_count = ssh_cmd_history_hosts.used_count + 1,
				last_used_at = excluded.last_used_at
		`, hostID, hostName, cmd, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListCommandHistory(limit int) ([]CommandHistoryEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 150
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, host_id, host_name, command, used_count, last_used_at
		FROM ssh_cmd_history
		ORDER BY last_used_at DESC, rowid DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommandHistoryEntry
	for rows.Next() {
		var e CommandHistoryEntry
		if err := rows.Scan(&e.ID, &e.HostID, &e.HostName, &e.Command, &e.UsedCount, &e.LastUsedAt); err != nil {
			return nil, err
		}
		if e.HostID != "" {
			e.HostIDs = []string{e.HostID}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	// 批量聚合每条命令的历史主机归属集合，确保跨主机复用同一命令时绝不丢失原主机归属。
	args := make([]any, len(out))
	for i := range out {
		args[i] = out[i].Command
	}
	hRows, herr := s.db.Query(`SELECT host_id, command FROM ssh_cmd_history_hosts WHERE command IN (`+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+`) ORDER BY last_used_at DESC, rowid DESC`, args...)
	if herr != nil {
		return nil, herr
	}
	{
		defer hRows.Close()
		byCmd := make(map[string][]string, len(out))
		for hRows.Next() {
			var hid, c string
			if err := hRows.Scan(&hid, &c); err != nil {
				return nil, err
			}
			if hid != "" && c != "" {
				byCmd[c] = append(byCmd[c], hid)
			}
		}
		if err := hRows.Err(); err != nil {
			return nil, err
		}
		for i := range out {
			if list := byCmd[out[i].Command]; len(list) > 0 {
				out[i].HostIDs = list
			}
		}
	}
	return out, nil
}

// ListHostCommandHistory 按单台主机独立查询该主机执行过的命令历史（最新优先）。
func (s *Store) ListHostCommandHistory(hostID string, limit int) ([]CommandHistoryEntry, error) {
	hostID = sanitizeDBText(hostID)
	if hostID == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 150
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT host_id, host_name, command, used_count, last_used_at
		FROM ssh_cmd_history_hosts
		WHERE host_id = ?
		ORDER BY last_used_at DESC, rowid DESC
		LIMIT ?
	`, hostID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommandHistoryEntry
	idx := 0
	for rows.Next() {
		var e CommandHistoryEntry
		if err := rows.Scan(&e.HostID, &e.HostName, &e.Command, &e.UsedCount, &e.LastUsedAt); err != nil {
			return nil, err
		}
		e.ID = fmt.Sprintf("host-%s-%d", hostID, idx)
		e.HostIDs = []string{e.HostID}
		out = append(out, e)
		idx++
	}
	return out, rows.Err()
}

// SaveTabCommandHistory 持久化指定 SSH 标签页/主机上下文的最近窗口历史（最多 200 条），供重建标签页后恢复。
func (s *Store) SaveTabCommandHistory(tabKey string, cmds []string) error {
	tabKey = sanitizeDBText(tabKey)
	if tabKey == "" {
		return nil
	}
	if len(cmds) > 200 {
		cmds = cmds[:200]
	}
	raw, err := json.Marshal(cmds)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec(`
		INSERT INTO ssh_tab_cmd_history(tab_key, commands_json, updated_at)
		VALUES(?, ?, ?)
		ON CONFLICT(tab_key) DO UPDATE SET
			commands_json = excluded.commands_json,
			updated_at = excluded.updated_at
	`, tabKey, string(raw), now)
	return err
}

// LoadTabCommandHistory 读取指定 SSH 标签页/主机上次持久化的窗口历史命令列表（最新优先）。
func (s *Store) LoadTabCommandHistory(tabKey string) ([]string, error) {
	tabKey = sanitizeDBText(tabKey)
	if tabKey == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw string
	err := s.db.QueryRow(`SELECT commands_json FROM ssh_tab_cmd_history WHERE tab_key = ?`, tabKey).Scan(&raw)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	var cmds []string
	if err := json.Unmarshal([]byte(raw), &cmds); err != nil {
		return nil, err
	}
	return cmds, nil
}

func (s *Store) ClearCommandHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM ssh_cmd_history_hosts`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM ssh_tab_cmd_history`); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM ssh_cmd_history`)
	return err
}

// --- 终端宏录制与自动登录编排 CRUD ---

func (s *Store) ListMacros() ([]MacroRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, name, category, host_id, description, steps_json, sort_order, created_at, updated_at FROM ssh_macros ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MacroRecord
	for rows.Next() {
		var m MacroRecord
		var stepsJSON string
		if err := rows.Scan(&m.ID, &m.Name, &m.Category, &m.HostID, &m.Description, &stepsJSON, &m.SortOrder, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		if stepsJSON != "" {
			_ = json.Unmarshal([]byte(stepsJSON), &m.Steps)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) SaveMacro(m MacroRecord) (MacroRecord, error) {
	m.ID = sanitizeDBText(strings.TrimSpace(m.ID))
	m.Name = sanitizeDBText(strings.TrimSpace(m.Name))
	m.Category = sanitizeDBText(strings.TrimSpace(m.Category))
	m.HostID = sanitizeDBText(strings.TrimSpace(m.HostID))
	m.Description = sanitizeDBText(strings.TrimSpace(m.Description))
	if m.Name == "" {
		return m, i18n.NewError("t_err_ssh_macro_name_empty", "Macro name cannot be empty", nil, nil)
	}
	now := time.Now().UnixMilli()
	if m.ID == "" {
		m.ID = "mac-" + uuid.NewString()[:8]
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	stepsBytes, _ := json.Marshal(m.Steps)
	if len(stepsBytes) == 0 {
		stepsBytes = []byte("[]")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_macros(id, name, category, host_id, description, steps_json, sort_order, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			category = excluded.category,
			host_id = excluded.host_id,
			description = excluded.description,
			steps_json = excluded.steps_json,
			sort_order = excluded.sort_order,
			updated_at = excluded.updated_at
	`, m.ID, m.Name, m.Category, m.HostID, m.Description, sanitizeDBText(string(stepsBytes)), m.SortOrder, m.CreatedAt, m.UpdatedAt)
	return m, err
}

func (s *Store) DeleteMacro(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, _ = tx.Exec(`UPDATE ssh_hosts SET auto_macro_id = '' WHERE auto_macro_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM ssh_macros WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// --- SFTP 目录书签 CRUD ---

func (s *Store) ListSFTPBookmarks(hostID string) ([]SFTPBookmark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(hostID) == "" {
		rows, err = s.db.Query(`SELECT id, host_id, name, remote_path, sort_order, created_at FROM ssh_sftp_bookmarks ORDER BY sort_order ASC, name ASC`)
	} else {
		rows, err = s.db.Query(`SELECT id, host_id, name, remote_path, sort_order, created_at FROM ssh_sftp_bookmarks WHERE host_id = ? ORDER BY sort_order ASC, name ASC`, hostID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SFTPBookmark
	for rows.Next() {
		var b SFTPBookmark
		if err := rows.Scan(&b.ID, &b.HostID, &b.Name, &b.RemotePath, &b.SortOrder, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) SaveSFTPBookmark(b SFTPBookmark) (SFTPBookmark, error) {
	b.ID = sanitizeDBText(strings.TrimSpace(b.ID))
	b.HostID = sanitizeDBText(strings.TrimSpace(b.HostID))
	b.RemotePath = sanitizeDBText(strings.TrimSpace(b.RemotePath))
	b.Name = sanitizeDBText(strings.TrimSpace(b.Name))
	if b.HostID == "" || b.RemotePath == "" {
		return b, i18n.NewError("t_err_ssh_bookmark_invalid", "Bookmark host and path are required", nil, nil)
	}
	if b.Name == "" {
		b.Name = b.RemotePath
	}
	if b.ID == "" {
		b.ID = "bm-" + uuid.NewString()[:8]
		b.CreatedAt = time.Now().UnixMilli()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_sftp_bookmarks(id, host_id, name, remote_path, sort_order, created_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			host_id = excluded.host_id,
			name = excluded.name,
			remote_path = excluded.remote_path,
			sort_order = excluded.sort_order
	`, b.ID, b.HostID, b.Name, b.RemotePath, b.SortOrder, b.CreatedAt)
	return b, err
}

func (s *Store) DeleteSFTPBookmark(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_sftp_bookmarks WHERE id = ?`, id)
	return err
}

// --- 自定义日志语法高亮规则 CRUD ---

func (s *Store) ListHighlightRules() ([]HighlightRule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, profile_name, name, pattern, color_hex, bg_hex, bold, enabled, sort_order FROM ssh_highlight_rules ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HighlightRule
	for rows.Next() {
		var r HighlightRule
		var boldInt, enInt int
		if err := rows.Scan(&r.ID, &r.ProfileName, &r.Name, &r.Pattern, &r.ColorHex, &r.BgHex, &boldInt, &enInt, &r.SortOrder); err != nil {
			return nil, err
		}
		r.Bold = boldInt != 0
		r.Enabled = enInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveHighlightRule(r HighlightRule) (HighlightRule, error) {
	r.ID = sanitizeDBText(strings.TrimSpace(r.ID))
	r.Name = sanitizeDBText(strings.TrimSpace(r.Name))
	r.Pattern = sanitizeDBText(strings.TrimSpace(r.Pattern))
	r.ProfileName = sanitizeDBText(strings.TrimSpace(r.ProfileName))
	r.ColorHex = sanitizeDBText(strings.TrimSpace(r.ColorHex))
	r.BgHex = sanitizeDBText(strings.TrimSpace(r.BgHex))
	if r.Name == "" || r.Pattern == "" {
		return r, i18n.NewError("t_err_ssh_hl_rule_invalid", "Highlight rule name and pattern cannot be empty", nil, nil)
	}
	if r.ProfileName == "" {
		r.ProfileName = "custom"
	}
	if r.ColorHex == "" {
		r.ColorHex = "#38bdf8"
	}
	if r.ID == "" {
		r.ID = "hl-" + uuid.NewString()[:8]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_highlight_rules(id, profile_name, name, pattern, color_hex, bg_hex, bold, enabled, sort_order)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			profile_name = excluded.profile_name,
			name = excluded.name,
			pattern = excluded.pattern,
			color_hex = excluded.color_hex,
			bg_hex = excluded.bg_hex,
			bold = excluded.bold,
			enabled = excluded.enabled,
			sort_order = excluded.sort_order
	`, r.ID, r.ProfileName, r.Name, r.Pattern, r.ColorHex, r.BgHex, boolToInt(r.Bold), boolToInt(r.Enabled), r.SortOrder)
	return r, err
}

func (s *Store) DeleteHighlightRule(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_highlight_rules WHERE id = ?`, id)
	return err
}

// --- 主密码锁屏与安全元数据 KV ---

func (s *Store) GetVaultMeta(key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var val string
	err := s.db.QueryRow(`SELECT meta_val FROM ssh_vault_meta WHERE meta_key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *Store) SetVaultMeta(key, val string) error {
	key = sanitizeDBText(key)
	val = sanitizeDBText(val)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_vault_meta(meta_key, meta_val) VALUES(?, ?)
		ON CONFLICT(meta_key) DO UPDATE SET meta_val = excluded.meta_val
	`, key, val)
	return err
}

func (s *Store) DeleteVaultMeta(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_vault_meta WHERE meta_key = ?`, key)
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
