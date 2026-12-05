package sshcore

import (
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
	db      *sql.DB
	ownsDB  bool
	mu      sync.Mutex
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

// Close 仅关闭自身独占打开的 SQLite 连接
func (s *Store) Close() error {
	if s == nil || s.db == nil || !s.ownsDB {
		return nil
	}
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

func (s *Store) ListFolders() ([]Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT id, parent_id, name, color, icon,
			default_env_tier, default_user, default_jump_host_id, default_key_id,
			default_proxy_type, default_proxy_host, default_proxy_port, default_proxy_user,
			default_proxy_pass_enc, default_proxy_command, expanded,
			sort_order, created_at, updated_at
		FROM ssh_folders
		ORDER BY sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Folder
	for rows.Next() {
		var (
			f           Folder
			proxyStr    string
			proxyPasEnc string
			expInt      int
		)
		if err := rows.Scan(
			&f.ID, &f.ParentID, &f.Name, &f.Color, &f.Icon,
			&f.DefaultEnvTier, &f.DefaultUser, &f.DefaultJumpHostID, &f.DefaultKeyID,
			&proxyStr, &f.DefaultProxyHost, &f.DefaultProxyPort, &f.DefaultProxyUser,
			&proxyPasEnc, &f.DefaultProxyCommand, &expInt,
			&f.SortOrder, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, err
		}
		f.DefaultProxyType = ProxyType(proxyStr)
		if f.DefaultProxyType == "" {
			f.DefaultProxyType = ProxyNone
		}
		f.Expanded = expInt != 0
		if proxyPasEnc != "" {
			if dec, derr := UnprotectSecret(proxyPasEnc); derr == nil {
				f.DefaultProxyPass = dec
			}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) SaveFolder(f Folder) (Folder, error) {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" {
		return f, i18n.NewError("t_err_ssh_folder_name_empty", "Folder name cannot be empty", nil, nil)
	}
	f.Color = strings.TrimSpace(f.Color)
	f.Icon = strings.TrimSpace(f.Icon)
	f.DefaultUser = strings.TrimSpace(f.DefaultUser)
	f.DefaultJumpHostID = strings.TrimSpace(f.DefaultJumpHostID)
	f.DefaultKeyID = strings.TrimSpace(f.DefaultKeyID)
	f.DefaultProxyHost = strings.TrimSpace(f.DefaultProxyHost)
	f.DefaultProxyUser = strings.TrimSpace(f.DefaultProxyUser)
	f.DefaultProxyCommand = strings.TrimSpace(f.DefaultProxyCommand)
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
	isNew := strings.TrimSpace(f.ID) == ""
	if isNew {
		f.ID = "fld-" + uuid.NewString()[:8]
		f.CreatedAt = now
		f.Expanded = true
	}
	f.UpdatedAt = now

	// 防成环检查
	if f.ParentID != "" {
		if f.ParentID == f.ID {
			return f, i18n.NewError("t_err_ssh_folder_move_self", "Folder cannot be moved into itself", nil, nil)
		}
		folders, err := s.ListFolders()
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

	s.mu.Lock()
	defer s.mu.Unlock()
	if isNew && f.SortOrder == 0 {
		var maxOrd int
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM ssh_folders WHERE parent_id = ?`, f.ParentID).Scan(&maxOrd)
		f.SortOrder = maxOrd + 10
	}
	_, err = s.db.Exec(`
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
	return f, err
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

func (s *Store) ListHosts() ([]HostProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + hostSelectCols + ` FROM ssh_hosts ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostProfile
	for rows.Next() {
		h, err := scanHostRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) GetHost(id string) (HostProfile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.db.QueryRow(`SELECT `+hostSelectCols+` FROM ssh_hosts WHERE id = ?`, id)
	h, err := scanHostRow(row)
	if err == sql.ErrNoRows {
		return HostProfile{}, false, nil
	}
	if err != nil {
		return HostProfile{}, false, err
	}
	return h, true, nil
}

type hostScanner interface {
	Scan(dest ...any) error
}

func scanHostRow(sc hostScanner) (HostProfile, error) {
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
	return h, nil
}

func (s *Store) SaveHost(h HostProfile) (HostProfile, error) {
	h.Protocol = h.EffectiveProtocol()
	h.FolderID = strings.TrimSpace(h.FolderID)
	h.Host = strings.TrimSpace(h.Host)
	h.Name = strings.TrimSpace(h.Name)
	h.User = strings.TrimSpace(h.User)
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
	if h.User == "" && h.Protocol == ProtocolSSH && !(h.InheritFolderDefaults && h.FolderID != "") {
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
	h.TermType = strings.TrimSpace(h.TermType)
	h.EnvVars = strings.TrimSpace(h.EnvVars)
	h.KeyID = strings.TrimSpace(h.KeyID)
	h.AutoMacroID = strings.TrimSpace(h.AutoMacroID)
	h.Color = strings.TrimSpace(h.Color)
	h.TmuxSession = strings.TrimSpace(h.TmuxSession)
	switch strings.ToLower(strings.TrimSpace(h.EnvTier)) {
	case "prod", "staging", "dev":
		h.EnvTier = strings.ToLower(strings.TrimSpace(h.EnvTier))
	default:
		h.EnvTier = ""
	}
	h.TOTPSecret = NormalizeTOTPSecret(h.TOTPSecret)
	now := time.Now().UnixMilli()
	isNew := strings.TrimSpace(h.ID) == ""
	if isNew {
		h.ID = "ssh-" + uuid.NewString()[:8]
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	if h.JumpHostID == h.ID {
		return h, i18n.NewError("t_err_ssh_jump_self", "Jump host cannot point to the host itself", nil, nil)
	}

	passEnc, err := ProtectSecret(h.Password)
	if err != nil {
		return h, err
	}
	keyContEnc, err := ProtectSecret(h.KeyContent)
	if err != nil {
		return h, err
	}
	passphrEnc, err := ProtectSecret(h.Passphrase)
	if err != nil {
		return h, err
	}
	totpEnc, err := ProtectSecret(h.TOTPSecret)
	if err != nil {
		return h, err
	}
	proxyPassEnc, err := ProtectSecret(h.ProxyPass)
	if err != nil {
		return h, err
	}
	tagsBytes, _ := json.Marshal(h.Tags)
	protoCfgBytes, _ := json.Marshal(h.ProtocolCfg)
	if len(protoCfgBytes) == 0 {
		protoCfgBytes = []byte("{}")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if isNew && h.SortOrder == 0 {
		var maxOrd int
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM ssh_hosts WHERE folder_id = ?`, h.FolderID).Scan(&maxOrd)
		h.SortOrder = maxOrd + 10
	}
	_, err = s.db.Exec(`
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
		passEnc, h.KeyID, h.KeyPath, keyContEnc, passphrEnc, totpEnc, h.EnvTier, h.TmuxSession,
		h.JumpHostID, string(h.ProxyType), h.ProxyHost, h.ProxyPort, h.ProxyUser, proxyPassEnc, h.ProxyCommand,
		h.KeepAliveSec, h.ConnectTimeoutSec, h.TermType, boolToInt(h.ForwardAgent), boolToInt(h.EnableX11), h.EnvVars,
		h.StartupCmd, h.AutoMacroID, boolToInt(h.FollowSFTP), boolToInt(h.Pinned), boolToInt(h.InheritFolderDefaults), h.Color, string(protoCfgBytes),
		string(tagsBytes), h.Notes, h.OSFamily,
		h.SortOrder, h.LastUsedAt, h.CreatedAt, h.UpdatedAt,
	)
	return h, err
}

func (s *Store) SetHostPinned(id string, pinned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE ssh_hosts SET pinned = ?, updated_at = ? WHERE id = ?`, boolToInt(pinned), time.Now().UnixMilli(), id)
	return err
}

func (s *Store) TouchHostUsed(id, osFamily string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	if strings.TrimSpace(osFamily) != "" {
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
	r.HostID = strings.TrimSpace(r.HostID)
	r.Name = strings.TrimSpace(r.Name)
	r.BindHost = strings.TrimSpace(r.BindHost)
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
		r.TargetHost = strings.TrimSpace(r.TargetHost)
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

func (s *Store) DeleteKnownHost(hostAddr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ssh_known_hosts WHERE host_addr = ?`, hostAddr)
	return err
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
	sn.Name = strings.TrimSpace(sn.Name)
	sn.Command = strings.TrimSpace(sn.Command)
	if sn.Name == "" || sn.Command == "" {
		return sn, i18n.NewError("t_err_ssh_snippet_empty", "Snippet name and command cannot be empty", nil, nil)
	}
	if strings.TrimSpace(sn.Category) == "" {
		sn.Category = i18n.T("t_err_ssh_snip_cat_default")
	}
	if strings.TrimSpace(sn.ID) == "" {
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

func (s *Store) ListKeys() ([]SSHKeyRecord, error) {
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
		out = append(out, k)
	}
	return out, rows.Err()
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

func (s *Store) SaveKey(k SSHKeyRecord) (SSHKeyRecord, error) {
	k.Name = strings.TrimSpace(k.Name)
	if k.Name == "" {
		return k, i18n.NewError("t_err_ssh_key_name_empty", "Key name cannot be empty", nil, nil)
	}
	now := time.Now().UnixMilli()
	if strings.TrimSpace(k.ID) == "" {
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
	cmd := strings.TrimSpace(command)
	if len(cmd) < 2 || len(cmd) > 600 || strings.ContainsAny(cmd, "\r\n") {
		return nil
	}
	now := time.Now().UnixMilli()
	id := "hist-" + uuid.NewString()[:8]
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO ssh_cmd_history(id, host_id, host_name, command, used_count, last_used_at)
		VALUES(?, ?, ?, ?, 1, ?)
		ON CONFLICT(command) DO UPDATE SET
			host_id = excluded.host_id,
			host_name = excluded.host_name,
			used_count = ssh_cmd_history.used_count + 1,
			last_used_at = excluded.last_used_at
	`, id, hostID, hostName, cmd, now)
	return err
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
		ORDER BY last_used_at DESC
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
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ClearCommandHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return m, i18n.NewError("t_err_ssh_macro_name_empty", "Macro name cannot be empty", nil, nil)
	}
	now := time.Now().UnixMilli()
	if strings.TrimSpace(m.ID) == "" {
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
	`, m.ID, m.Name, strings.TrimSpace(m.Category), strings.TrimSpace(m.HostID), strings.TrimSpace(m.Description), string(stepsBytes), m.SortOrder, m.CreatedAt, m.UpdatedAt)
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
	b.HostID = strings.TrimSpace(b.HostID)
	b.RemotePath = strings.TrimSpace(b.RemotePath)
	b.Name = strings.TrimSpace(b.Name)
	if b.HostID == "" || b.RemotePath == "" {
		return b, i18n.NewError("t_err_ssh_bookmark_invalid", "Bookmark host and path are required", nil, nil)
	}
	if b.Name == "" {
		b.Name = b.RemotePath
	}
	if strings.TrimSpace(b.ID) == "" {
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
	r.Name = strings.TrimSpace(r.Name)
	r.Pattern = strings.TrimSpace(r.Pattern)
	if r.Name == "" || r.Pattern == "" {
		return r, i18n.NewError("t_err_ssh_hl_rule_invalid", "Highlight rule name and pattern cannot be empty", nil, nil)
	}
	if strings.TrimSpace(r.ProfileName) == "" {
		r.ProfileName = "custom"
	}
	if strings.TrimSpace(r.ColorHex) == "" {
		r.ColorHex = "#38bdf8"
	}
	if strings.TrimSpace(r.ID) == "" {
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
	`, r.ID, r.ProfileName, r.Name, r.Pattern, r.ColorHex, strings.TrimSpace(r.BgHex), boolToInt(r.Bold), boolToInt(r.Enabled), r.SortOrder)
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
