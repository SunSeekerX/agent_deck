package sessions

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/storage"
)

const (
	detailKVNamespace          = "sdet"
	resumeCommandRepairVersion = "resume_repair_v1"
)

// Store 封装基于统一五层存储中枢（Turso MVCC + Otter/FastCache + Pebble zstd + DuckDB 2.0 + Zvec/FTS5）
// 的会话元数据索引、多级详情缓存、混合全文语义检索与网关分析存储
type Store struct {
	hub                 *storage.Hub
	ownsHub             bool
	mutationMu          sync.Mutex
	bodyIndexStatsCalls atomic.Int64
}

// OpenStoreWithHub 基于已有统一存储中枢挂载会话与网关数据门面（生产入口）
func OpenStoreWithHub(hub *storage.Hub) *Store {
	if hub == nil {
		return nil
	}
	st := &Store{
		hub:     hub,
		ownsHub: false,
	}
	repaired := st.repairLegacyResumeCommands()
	st.syncRebuiltSearchState(repaired)
	return st
}

// OpenStore 创建独立 Store（用于单元测试或隔离路径，支持 ":memory:" 内存模式）
func OpenStore(dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("数据库路径不能为空")
	}
	if dbPath == ":memory:" {
		layout := appcfg.DataLayout{Root: ":memory:", Mode: appcfg.DataModeCustom}
		hub, err := storage.OpenHub(layout, storage.HubOptions{
			AppVersion: "1.0.0",
			HotCacheMB: 16,
			InMemory:   true,
		})
		if err != nil {
			return nil, err
		}
		st := &Store{hub: hub, ownsHub: true}
		repaired := st.repairLegacyResumeCommands()
		st.syncRebuiltSearchState(repaired)
		return st, nil
	}
	root := filepath.Dir(dbPath)
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: root})
	if err != nil {
		return nil, err
	}
	hub, err := storage.OpenHub(layout, storage.HubOptions{
		AppVersion: "1.0.0",
		HotCacheMB: 32,
		EnableZvec: true,
	})
	if err != nil {
		return nil, err
	}
	st := &Store{hub: hub, ownsHub: true}
	repaired := st.repairLegacyResumeCommands()
	st.syncRebuiltSearchState(repaired)
	return st, nil
}

// syncRebuiltSearchState 当搜索引擎重建或搜索库丢失变成空库（核心库仍有会话而搜索文档为 0）时：
// 1. 重置 sessions_meta 正文完成标记，恢复自动与手动正文索引重建入口；
// 2. 立即批量回填全部既有会话的标题/摘要/路径元数据到搜索引擎，确保未变化会话立即可搜索；
// 3. 仅在重建、修复改写、镜像未就绪或与核心库签名不一致时重建跨进程 SQLite WAL 镜像，消除稳态冷启动整表擦写。
func (s *Store) syncRebuiltSearchState(repaired bool) {
	if s == nil || s.hub == nil || s.hub.Search == nil || s.hub.Search.ReadOnly() {
		return
	}
	db := s.DB()
	if db == nil {
		return
	}
	var coreCnt int64
	coreCntErr := db.QueryRow(`SELECT COUNT(*) FROM sessions_meta`).Scan(&coreCnt)

	needsSync := s.hub.Search.WasRebuilt()
	if !needsSync && s.hub.Search.DocCount() == 0 && coreCntErr == nil && coreCnt > 0 {
		needsSync = true
	}
	if needsSync {
		_, _ = db.Exec(`UPDATE sessions_meta SET body_indexed_mtime = 0, body_index_kind = '' WHERE body_indexed_mtime <> 0 OR body_index_kind <> ''`)
		if all, err := s.LoadAllSessions(); err == nil && len(all) > 0 {
			docs := make([]storage.SearchDoc, 0, len(all))
			for _, m := range all {
				docs = append(docs, storage.SearchDoc{
					Key:        m.Key,
					DocType:    "session",
					AgentID:    m.AgentID,
					EnvID:      m.EnvID,
					Title:      m.Title,
					Summary:    sessionSearchSummaryText(m.Summary, m.FirstMessage, m.LastMessage),
					ProjectDir: m.ProjectDir,
				})
			}
			_ = s.hub.Search.UpsertDocsBatch(docs)
		}
	}

	needsMirror := needsSync || repaired || s.hub.Search.SessionsMirrorReady() != nil || !s.sessionMirrorMatchesCoreLocked(db)
	if needsMirror {
		_ = s.rebuildSessionMirrorLocked()
	}
}

func sessionMetasToMirrorRows(metas []SessionMeta) []storage.SessionMirrorRow {
	rows := make([]storage.SessionMirrorRow, 0, len(metas))
	for _, m := range metas {
		rows = append(rows, storage.SessionMirrorRow{
			Key:               m.Key,
			AgentID:           m.AgentID,
			AgentName:         m.AgentName,
			EnvID:             m.EnvID,
			EnvLabel:          m.EnvLabel,
			SessionID:         m.SessionID,
			Title:             m.Title,
			Summary:           m.Summary,
			FirstMessage:      m.FirstMessage,
			LastMessage:       m.LastMessage,
			LastMessageRole:   m.LastMessageRole,
			EndStatus:         m.EndStatus,
			MetaVersion:       m.MetaVersion,
			ProjectDir:        m.ProjectDir,
			Model:             m.Model,
			CreatedAt:         m.CreatedAt,
			LastActiveAt:      m.LastActiveAt,
			MessageCount:      m.MessageCount,
			TotalInputTokens:  m.TotalInputTokens,
			TotalOutputTokens: m.TotalOutputTokens,
			SourcePath:        m.SourcePath,
			SourceSize:        m.SourceSize,
			SourceMtime:       m.SourceMtime,
			ResumeCommand:     m.ResumeCommand,
			Format:            m.Format,
		})
	}
	return rows
}

// repairLegacyResumeCommands 在打开索引库时按版本标记一次性升级历史残留的不安全/过时恢复命令（如旧 Kiro --resume、未转义参数、WSL UNC 路径）。
func (s *Store) repairLegacyResumeCommands() bool {
	if s == nil || s.hub == nil || s.hub.Core == nil || s.hub.Core.ReadOnly() {
		return false
	}
	db := s.DB()
	if db == nil {
		return false
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS sessions_store_meta (key TEXT PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		return false
	}
	var marker string
	if db.QueryRow(`SELECT val FROM sessions_store_meta WHERE key = 'resume_command_repair'`).Scan(&marker) == nil && marker == resumeCommandRepairVersion {
		return false
	}
	type pendingFix struct {
		key     string
		safeCmd string
	}
	rows, err := db.Query(`SELECT session_key, agent_id, env_id, env_label, session_id, source_path, resume_command, format FROM sessions_meta`)
	if err != nil {
		return false
	}
	var fixes []pendingFix
	for rows.Next() {
		var m SessionMeta
		var oldCmd string
		if rows.Scan(&m.Key, &m.AgentID, &m.EnvID, &m.EnvLabel, &m.SessionID, &m.SourcePath, &oldCmd, &m.Format) != nil {
			continue
		}
		m.ResumeCommand = oldCmd
		safeCmd := BuildSafeResumeCommand(inferEnvFromMeta(m), m)
		if safeCmd != oldCmd {
			fixes = append(fixes, pendingFix{key: m.Key, safeCmd: safeCmd})
		}
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return false
	}
	tx, err := db.Begin()
	if err != nil {
		return false
	}
	if len(fixes) > 0 {
		stmt, err := tx.Prepare(`UPDATE sessions_meta SET resume_command = ? WHERE session_key = ?`)
		if err != nil {
			_ = tx.Rollback()
			return false
		}
		for _, f := range fixes {
			if _, err := stmt.Exec(f.safeCmd, f.key); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return false
			}
		}
		_ = stmt.Close()
	}
	if _, err := tx.Exec(`INSERT INTO sessions_store_meta(key, val) VALUES('resume_command_repair', ?) ON CONFLICT(key) DO UPDATE SET val = excluded.val`, resumeCommandRepairVersion); err != nil {
		_ = tx.Rollback()
		return false
	}
	if err := tx.Commit(); err != nil {
		return false
	}
	return len(fixes) > 0
}

// Hub 返回底层五层统一存储中枢
func (s *Store) Hub() *storage.Hub {
	if s == nil {
		return nil
	}
	return s.hub
}

// DB 返回底层共享 Turso 核心连接，供同库不同域模块（如 sshcore）挂载域前缀表
func (s *Store) DB() *sql.DB {
	if s == nil || s.hub == nil || s.hub.Core == nil {
		return nil
	}
	return s.hub.Core.DB()
}

// Close 仅关闭自身独占创建的存储中枢
func (s *Store) Close() error {
	if s == nil || s.hub == nil || !s.ownsHub {
		return nil
	}
	return s.hub.Close()
}

// LoadAllSessions 快速载入 Turso 核心主库中缓存的全部会话元数据（按最近活跃降序），用于冷启动秒开首屏
func (s *Store) LoadAllSessions() ([]SessionMeta, error) {
	return s.loadSessionMetas(nil)
}

func (s *Store) loadSessionMetas(keys []string) ([]SessionMeta, error) {
	db := s.DB()
	if db == nil {
		return nil, nil
	}
	query := `
		SELECT
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, first_message, last_message, last_message_role, end_status, meta_ver,
			project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		FROM sessions_meta`
	var args []any
	if keys != nil {
		if len(keys) == 0 {
			return nil, nil
		}
		query += ` WHERE session_key IN (` + strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",") + `)`
		for _, key := range keys {
			args = append(args, key)
		}
	}
	query += ` ORDER BY last_active_at DESC, session_key ASC`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []SessionMeta
	for rows.Next() {
		var m SessionMeta
		if err := rows.Scan(
			&m.Key, &m.AgentID, &m.AgentName, &m.EnvID, &m.EnvLabel, &m.SessionID,
			&m.Title, &m.Summary, &m.FirstMessage, &m.LastMessage, &m.LastMessageRole, &m.EndStatus, &m.MetaVersion,
			&m.ProjectDir, &m.Model, &m.CreatedAt, &m.LastActiveAt,
			&m.MessageCount, &m.TotalInputTokens, &m.TotalOutputTokens,
			&m.SourcePath, &m.SourceSize, &m.SourceMtime, &m.ResumeCommand, &m.Format,
		); err != nil {
			return nil, err
		}
		m.ResumeCommand = BuildSafeResumeCommand(inferEnvFromMeta(m), m)
		results = append(results, m)
	}
	return results, rows.Err()
}

// SyncSessionsIncremental 增量同步最新扫描结果至 Turso 核心库与混合搜索引擎，仅更新变更项并清理过期缓存
func (s *Store) SyncSessionsIncremental(metas []SessionMeta) (upserted int, deleted int, err error) {
	return s.SyncSessionsIncrementalScoped(metas, nil, nil)
}

// SyncSessionsIncrementalScoped 在指定可达环境范围内增量同步会话索引：
// 当 scannedEnvIDs 非空时，仅允许清理属于已成功扫描且未标记 preserveEnvIDs 的环境中的失效条目，
// 防止 WSL/远程磁盘临时断连时误清空其历史会话与正文索引。
func (s *Store) SyncSessionsIncrementalScoped(metas []SessionMeta, scannedEnvIDs, preserveEnvIDs map[string]bool) (upserted int, deleted int, err error) {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if s.hub != nil {
		unlockSearch := s.hub.AcquireSearchWriteLock()
		defer unlockSearch()
	}
	db := s.DB()
	if db == nil {
		return 0, 0, nil
	}
	if err := s.ensureSessionMirrorLocked(); err != nil {
		return 0, 0, err
	}

	type rowSig struct {
		envID           string
		sourcePath      string
		size            int64
		mtime           int64
		lastActive      int64
		title           string
		summary         string
		firstMessage    string
		lastMessage     string
		lastMessageRole string
		endStatus       string
		metaVer         int
		projectDir      string
		envLabel        string
		resumeCommand   string
	}
	existing := make(map[string]rowSig, len(metas))
	rows, qerr := db.Query(`SELECT session_key, env_id, source_path, source_size, source_mtime, last_active_at, title, summary, first_message, last_message, last_message_role, end_status, meta_ver, project_dir, env_label, resume_command FROM sessions_meta`)
	if qerr != nil {
		return 0, 0, qerr
	}
	for rows.Next() {
		var k string
		var sig rowSig
		if serr := rows.Scan(&k, &sig.envID, &sig.sourcePath, &sig.size, &sig.mtime, &sig.lastActive, &sig.title, &sig.summary, &sig.firstMessage, &sig.lastMessage, &sig.lastMessageRole, &sig.endStatus, &sig.metaVer, &sig.projectDir, &sig.envLabel, &sig.resumeCommand); serr == nil {
			existing[k] = sig
		} else {
			_ = rows.Close()
			return 0, 0, serr
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, err
	}
	_ = rows.Close()

	seen := make(map[string]bool, len(metas))
	changed := make([]SessionMeta, 0, 32)
	for _, m := range metas {
		if m.Key == "" {
			m.Key = makeSessionKey(m.EnvID, m.AgentID, m.SessionID)
		}
		seen[m.Key] = true
		if prev, ok := existing[m.Key]; ok &&
			prev.sourcePath == m.SourcePath &&
			prev.size == m.SourceSize &&
			prev.mtime == m.SourceMtime &&
			prev.lastActive == m.LastActiveAt &&
			prev.title == m.Title &&
			prev.summary == m.Summary &&
			prev.firstMessage == m.FirstMessage &&
			prev.lastMessage == m.LastMessage &&
			prev.lastMessageRole == m.LastMessageRole &&
			prev.endStatus == m.EndStatus &&
			prev.metaVer == m.MetaVersion &&
			prev.projectDir == m.ProjectDir &&
			prev.envLabel == m.EnvLabel &&
			prev.resumeCommand == m.ResumeCommand {
			continue
		}
		changed = append(changed, m)
	}

	scoped := scannedEnvIDs != nil
	var staleKeys []string
	for k, sig := range existing {
		if seen[k] {
			continue
		}
		if preserveEnvIDs[sig.envID] {
			continue
		}
		if scoped && !scannedEnvIDs[sig.envID] {
			continue
		}
		staleKeys = append(staleKeys, k)
	}

	if len(changed) == 0 && len(staleKeys) == 0 {
		return 0, 0, nil
	}
	if err := s.hub.Search.InvalidateSessionsMirror(); err != nil {
		return 0, 0, err
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if len(staleKeys) > 0 {
		delMeta, err := tx.Prepare(`DELETE FROM sessions_meta WHERE session_key = ?`)
		if err != nil {
			return 0, 0, err
		}
		for _, k := range staleKeys {
			if _, err := delMeta.Exec(k); err != nil {
				_ = delMeta.Close()
				return 0, 0, err
			}
		}
		_ = delMeta.Close()
	}

	if len(changed) > 0 {
		metaStmt, err := tx.Prepare(`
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
				first_message = CASE WHEN excluded.first_message <> '' THEN excluded.first_message ELSE sessions_meta.first_message END,
				last_message = CASE WHEN excluded.last_message <> '' THEN excluded.last_message ELSE sessions_meta.last_message END,
				last_message_role = CASE WHEN excluded.last_message_role <> '' THEN excluded.last_message_role ELSE sessions_meta.last_message_role END,
				end_status = CASE WHEN excluded.end_status <> '' THEN excluded.end_status ELSE sessions_meta.end_status END,
				meta_ver = CASE WHEN excluded.meta_ver > sessions_meta.meta_ver THEN excluded.meta_ver ELSE sessions_meta.meta_ver END,
				project_dir = excluded.project_dir,
				model = CASE WHEN excluded.model <> '' THEN excluded.model ELSE sessions_meta.model END,
				created_at = CASE WHEN excluded.created_at > 0 THEN excluded.created_at ELSE sessions_meta.created_at END,
				last_active_at = excluded.last_active_at,
				message_count = CASE WHEN excluded.message_count > 0 THEN excluded.message_count ELSE sessions_meta.message_count END,
				total_input_tokens = CASE WHEN excluded.total_input_tokens > 0 THEN excluded.total_input_tokens ELSE sessions_meta.total_input_tokens END,
				total_output_tokens = CASE WHEN excluded.total_output_tokens > 0 THEN excluded.total_output_tokens ELSE sessions_meta.total_output_tokens END,
				source_path = excluded.source_path,
				source_size = excluded.source_size,
				source_mtime = excluded.source_mtime,
				body_indexed_mtime = CASE WHEN sessions_meta.source_path = excluded.source_path AND sessions_meta.source_mtime = excluded.source_mtime AND sessions_meta.source_size = excluded.source_size THEN sessions_meta.body_indexed_mtime ELSE 0 END,
				body_index_kind = CASE WHEN sessions_meta.source_path = excluded.source_path AND sessions_meta.source_mtime = excluded.source_mtime AND sessions_meta.source_size = excluded.source_size THEN sessions_meta.body_index_kind ELSE '' END,
				resume_command = excluded.resume_command,
				format = excluded.format
		`)
		if err != nil {
			return 0, 0, err
		}
		for _, m := range changed {
			if _, err := metaStmt.Exec(
				m.Key, m.AgentID, m.AgentName, m.EnvID, m.EnvLabel, m.SessionID,
				m.Title, m.Summary, m.FirstMessage, m.LastMessage, m.LastMessageRole, m.EndStatus, m.MetaVersion,
				m.ProjectDir, m.Model, m.CreatedAt, m.LastActiveAt,
				m.MessageCount, m.TotalInputTokens, m.TotalOutputTokens,
				m.SourcePath, m.SourceSize, m.SourceMtime, m.ResumeCommand, m.Format,
			); err != nil {
				_ = metaStmt.Close()
				return 0, 0, err
			}
		}
		_ = metaStmt.Close()
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	keys := make([]string, 0, len(changed))
	for _, m := range changed {
		keys = append(keys, m.Key)
	}
	mirrorErr := s.publishSessionMirrorLocked(keys, staleKeys)

	// 清理已删会话及文件已变更会话的全部三级详情缓存（含 Otter/FastCache 与 Pebble 历史版本）
	for _, k := range staleKeys {
		s.evictDetailCache(k)
	}
	for _, m := range changed {
		if prev, existed := existing[m.Key]; existed && (prev.size != m.SourceSize || prev.mtime != m.SourceMtime || prev.sourcePath != m.SourcePath) {
			s.evictDetailCache(m.Key)
		}
	}

	// 同步批量清理已删会话的检索索引与 WAL 镜像，并对新增/变更会话批量建立基础元数据索引与 WAL 镜像（单事务，零逐条 fsync）
	if s.hub.Search != nil {
		if len(staleKeys) > 0 {
			_ = s.hub.Search.DeleteDocsBatch(staleKeys)
		}
		if len(changed) > 0 {
			batchDocs := make([]storage.SearchDoc, 0, len(changed))
			for _, m := range changed {
				prev, existed := existing[m.Key]
				batchDocs = append(batchDocs, storage.SearchDoc{
					Key:          m.Key,
					DocType:      "session",
					AgentID:      m.AgentID,
					EnvID:        m.EnvID,
					Title:        m.Title,
					Summary:      sessionSearchSummaryText(m.Summary, m.FirstMessage, m.LastMessage),
					ProjectDir:   m.ProjectDir,
					PreserveBody: existed && prev.sourcePath == m.SourcePath && prev.size == m.SourceSize && prev.mtime == m.SourceMtime,
				})
			}
			if err := s.hub.Search.UpsertDocsBatch(batchDocs); err != nil {
				// 核心库已提交，但搜索尚未完成；保留待重试状态。
				for _, m := range changed {
					_, _ = db.Exec(`UPDATE sessions_meta SET body_indexed_mtime = 0, body_index_kind = '' WHERE session_key = ?`, m.Key)
				}
				if s.hub != nil && s.hub.Core != nil {
					_ = s.hub.Core.Checkpoint()
				}
				return len(changed), len(staleKeys), err
			}
		}
	}

	return len(changed), len(staleKeys), mirrorErr
}

// UpsertSessions 更新指定会话的元数据，保留未包含在本批中的会话。
func (s *Store) UpsertSessions(metas []SessionMeta) error {
	_, _, err := s.SyncSessionsIncrementalScoped(metas, map[string]bool{}, nil)
	return err
}

func sessionSearchSummaryText(summary, firstMsg, lastMsg string) string {
	var parts []string
	add := func(s string) {
		t := strings.TrimSpace(s)
		if t == "" {
			return
		}
		for _, p := range parts {
			if p == t {
				return
			}
		}
		parts = append(parts, t)
	}
	add(summary)
	add(firstMsg)
	add(lastMsg)
	return strings.Join(parts, "\n")
}

// UpdateSessionPreviewMeta 在打开会话详情后回填首尾对话、角色与结束状态（仅在源文件版本未变化时更新，不触动正文索引状态）。
func (s *Store) UpdateSessionPreviewMeta(meta SessionMeta) error {
	if s == nil || meta.Key == "" {
		return nil
	}
	if meta.FirstMessage == "" && meta.LastMessage == "" && meta.EndStatus == "" && meta.MessageCount <= 0 {
		return nil
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if s.hub != nil {
		unlockSearch := s.hub.AcquireSearchWriteLock()
		defer unlockSearch()
	}
	db := s.DB()
	if db == nil {
		return nil
	}
	hasMirror := s.hub != nil && s.hub.Search != nil
	if hasMirror {
		if err := s.ensureSessionMirrorLocked(); err != nil {
			return err
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`
		UPDATE sessions_meta SET
			first_message = CASE WHEN ? <> '' THEN ? ELSE first_message END,
			last_message = CASE WHEN ? <> '' THEN ? ELSE last_message END,
			last_message_role = CASE WHEN ? <> '' THEN ? ELSE last_message_role END,
			end_status = CASE WHEN ? <> '' THEN ? ELSE end_status END,
			message_count = CASE WHEN ? > 0 THEN ? ELSE message_count END,
			total_input_tokens = CASE WHEN ? > 0 THEN ? ELSE total_input_tokens END,
			total_output_tokens = CASE WHEN ? > 0 THEN ? ELSE total_output_tokens END,
			model = CASE WHEN ? <> '' THEN ? ELSE model END
		WHERE session_key = ? AND source_path = ? AND source_mtime = ? AND source_size = ?
	`,
		meta.FirstMessage, meta.FirstMessage,
		meta.LastMessage, meta.LastMessage,
		meta.LastMessageRole, meta.LastMessageRole,
		meta.EndStatus, meta.EndStatus,
		meta.MessageCount, meta.MessageCount,
		meta.TotalInputTokens, meta.TotalInputTokens,
		meta.TotalOutputTokens, meta.TotalOutputTokens,
		meta.Model, meta.Model,
		meta.Key, meta.SourcePath, meta.SourceMtime, meta.SourceSize,
	)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		_ = tx.Rollback()
		return nil
	}
	if hasMirror {
		if err := s.hub.Search.InvalidateSessionsMirror(); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	var firstErr error
	if hasMirror {
		if err := s.publishSessionMirrorLocked([]string{meta.Key}, nil); err != nil {
			firstErr = err
		}
		if refreshed, lerr := s.loadSessionMetas([]string{meta.Key}); lerr == nil && len(refreshed) == 1 {
			cur := refreshed[0]
			if uerr := s.hub.Search.UpsertDocsBatch([]storage.SearchDoc{{
				Key:          cur.Key,
				DocType:      "session",
				AgentID:      cur.AgentID,
				EnvID:        cur.EnvID,
				Title:        cur.Title,
				Summary:      sessionSearchSummaryText(cur.Summary, cur.FirstMessage, cur.LastMessage),
				ProjectDir:   cur.ProjectDir,
				PreserveBody: true,
			}}); uerr != nil && firstErr == nil {
				firstErr = uerr
			}
		}
	}
	return firstErr
}

// IndexSessionContent 仅为仍存在且源文件版本未变化的会话更新正文。
func (s *Store) IndexSessionContent(meta SessionMeta, plainText string) error {
	_, err := s.IndexSessionBodyIfExists(meta, plainText)
	return err
}

// BodyIndexItem 描述待批量落盘的单条会话正文索引项
type BodyIndexItem struct {
	Meta      SessionMeta
	PlainText string
	Sampled   bool
}

// IndexSessionBodyIfExists 仅在目标会话仍存在于 sessions_meta 时更新其正文索引与 body_indexed_mtime，
// 防止后台低优先级索引并发复活已被用户删除的会话记录，同时锁定 body_indexed_mtime >= source_mtime 杜绝重复死循环。
func (s *Store) IndexSessionBodyIfExists(meta SessionMeta, plainText string) (bool, error) {
	n, err := s.IndexSessionBodiesBatch([]BodyIndexItem{{Meta: meta, PlainText: plainText}})
	return n > 0, err
}

// BodyIndexBatchDelta 记录单次批量正文索引提交对统计计数的精确增量，避免每批全表聚合扫描。
type BodyIndexBatchDelta struct {
	Committed     int
	CompleteDelta int
	SampledDelta  int
}

// IndexSessionBodiesBatch 串行校验源文件代际，搜索写入成功后才提交正文完成标记。
func (s *Store) IndexSessionBodiesBatch(items []BodyIndexItem) (int, error) {
	n, _, err := s.IndexSessionBodiesBatchWithDelta(items)
	return n, err
}

// IndexSessionBodiesBatchWithDelta 串行校验源文件代际并返回本次提交的统计增量，供进度条增量更新与周期校准。
func (s *Store) IndexSessionBodiesBatchWithDelta(items []BodyIndexItem) (int, BodyIndexBatchDelta, error) {
	if s == nil || len(items) == 0 {
		return 0, BodyIndexBatchDelta{}, nil
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if s.hub != nil {
		unlockSearch := s.hub.AcquireSearchWriteLock()
		defer unlockSearch()
	}
	db := s.DB()
	if db == nil || s.hub.Search == nil {
		return 0, BodyIndexBatchDelta{}, fmt.Errorf("会话索引存储不可用")
	}
	if err := s.ensureSessionMirrorLocked(); err != nil {
		return 0, BodyIndexBatchDelta{}, err
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, BodyIndexBatchDelta{}, err
	}
	defer func() { _ = tx.Rollback() }()

	selStmt, err := tx.Prepare(`SELECT title, summary, project_dir, agent_id, env_id, model, first_message, last_message, last_message_role, end_status, message_count, total_input_tokens, total_output_tokens, body_index_kind, body_indexed_mtime
		FROM sessions_meta WHERE session_key = ? AND source_path = ? AND source_mtime = ? AND source_size = ?`)
	if err != nil {
		return 0, BodyIndexBatchDelta{}, err
	}
	defer selStmt.Close()
	updStmt, err := tx.Prepare(`UPDATE sessions_meta SET
		model = CASE WHEN ? <> '' THEN ? ELSE model END,
		first_message = CASE WHEN ? <> '' THEN ? ELSE first_message END,
		last_message = CASE WHEN ? <> '' THEN ? ELSE last_message END,
		last_message_role = CASE WHEN ? <> '' THEN ? ELSE last_message_role END,
		end_status = CASE WHEN ? <> '' THEN ? ELSE end_status END,
		message_count = ?, total_input_tokens = ?, total_output_tokens = ?, body_indexed_mtime = ?, body_index_kind = ?
		WHERE session_key = ? AND source_path = ? AND source_mtime = ? AND source_size = ?`)
	if err != nil {
		return 0, BodyIndexBatchDelta{}, err
	}
	defer updStmt.Close()

	docs := make([]storage.SearchDoc, 0, len(items))
	var mirrorDirtyKeys []string
	var delta BodyIndexBatchDelta
	for _, item := range items {
		m := item.Meta
		if m.Key == "" {
			m.Key = makeSessionKey(m.EnvID, m.AgentID, m.SessionID)
		}
		doc := storage.SearchDoc{Key: m.Key, DocType: "session", Body: item.PlainText}
		var (
			curModel            string
			curFirstMsg         string
			curLastMsg          string
			curLastRole         string
			curEndStatus        string
			curMsgCount         int
			curInTokens         int64
			curOutTokens        int64
			currentKind         string
			currentIndexedMtime int64
		)
		err := selStmt.QueryRow(m.Key, m.SourcePath, m.SourceMtime, m.SourceSize).Scan(
			&doc.Title, &doc.Summary, &doc.ProjectDir, &doc.AgentID, &doc.EnvID,
			&curModel, &curFirstMsg, &curLastMsg, &curLastRole, &curEndStatus,
			&curMsgCount, &curInTokens, &curOutTokens, &currentKind, &currentIndexedMtime)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return 0, BodyIndexBatchDelta{}, err
		}
		if item.Sampled && currentKind == "complete" && currentIndexedMtime > 0 && currentIndexedMtime >= m.SourceMtime {
			continue
		}
		coverage := "complete"
		if item.Sampled {
			coverage = "sampled"
		}
		indexedMtime := m.SourceMtime
		if indexedMtime <= 0 {
			indexedMtime = 1
		}
		if _, err := updStmt.Exec(
			m.Model, m.Model,
			m.FirstMessage, m.FirstMessage,
			m.LastMessage, m.LastMessage,
			m.LastMessageRole, m.LastMessageRole,
			m.EndStatus, m.EndStatus,
			m.MessageCount, m.TotalInputTokens, m.TotalOutputTokens,
			indexedMtime, coverage, m.Key, m.SourcePath, m.SourceMtime, m.SourceSize,
		); err != nil {
			return 0, BodyIndexBatchDelta{}, err
		}
		wasCurrent := currentIndexedMtime > 0 && (m.SourceMtime == 0 || currentIndexedMtime >= m.SourceMtime)
		wasComplete := wasCurrent && currentKind == "complete"
		wasSampled := wasCurrent && currentKind == "sampled"
		if coverage == "complete" {
			if !wasComplete {
				delta.CompleteDelta++
			}
			if wasSampled {
				delta.SampledDelta--
			}
		} else if !wasSampled && !wasComplete {
			delta.SampledDelta++
		}
		effectiveModel := curModel
		if m.Model != "" {
			effectiveModel = m.Model
		}
		effectiveFirst := firstNonEmpty(m.FirstMessage, curFirstMsg)
		effectiveLast := firstNonEmpty(m.LastMessage, curLastMsg)
		effectiveRole := firstNonEmpty(m.LastMessageRole, curLastRole)
		effectiveStatus := firstNonEmpty(m.EndStatus, curEndStatus)
		doc.Summary = sessionSearchSummaryText(doc.Summary, effectiveFirst, effectiveLast)
		if effectiveModel != curModel || effectiveFirst != curFirstMsg || effectiveLast != curLastMsg ||
			effectiveRole != curLastRole || effectiveStatus != curEndStatus ||
			m.MessageCount != curMsgCount || m.TotalInputTokens != curInTokens || m.TotalOutputTokens != curOutTokens {
			mirrorDirtyKeys = append(mirrorDirtyKeys, m.Key)
		}
		docs = append(docs, doc)
	}
	if len(docs) == 0 {
		_ = tx.Rollback()
		return 0, BodyIndexBatchDelta{}, nil
	}
	// 尚未提交核心库事务。搜索失败会回滚完成标记，下一轮仍能重试。
	if err := s.hub.Search.UpsertDocsBatch(docs); err != nil {
		return 0, BodyIndexBatchDelta{}, err
	}
	if len(mirrorDirtyKeys) > 0 {
		if err := s.hub.Search.InvalidateSessionsMirror(); err != nil {
			return 0, BodyIndexBatchDelta{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, BodyIndexBatchDelta{}, err
	}
	delta.Committed = len(docs)
	if len(mirrorDirtyKeys) > 0 {
		if err := s.publishSessionMirrorLocked(mirrorDirtyKeys, nil); err != nil {
			return len(docs), delta, err
		}
	}
	return len(docs), delta, nil
}

// BodyIndexStatsCalls 返回本 Store 实例累计执行全表正文索引聚合统计的次数。
func (s *Store) BodyIndexStatsCalls() int64 {
	if s == nil {
		return 0
	}
	return s.bodyIndexStatsCalls.Load()
}

// BodyIndexProgress 描述当前会话正文全文索引的覆盖进度
type BodyIndexProgress struct {
	Total   int
	Indexed int
	Sampled int
	Pending int
}

// BodyIndexStats 统计当前核心库中全部会话正文索引的完成进度
func (s *Store) BodyIndexStats() (BodyIndexProgress, error) {
	db := s.DB()
	if db == nil {
		return BodyIndexProgress{}, nil
	}
	s.bodyIndexStatsCalls.Add(1)
	var total, indexed, sampled int
	err := db.QueryRow(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN body_index_kind = 'complete' AND body_indexed_mtime > 0 AND (source_mtime = 0 OR body_indexed_mtime >= source_mtime) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN body_index_kind = 'sampled' AND body_indexed_mtime > 0 AND (source_mtime = 0 OR body_indexed_mtime >= source_mtime) THEN 1 ELSE 0 END), 0)
		FROM sessions_meta
		WHERE source_path <> ''
	`).Scan(&total, &indexed, &sampled)
	if err != nil {
		return BodyIndexProgress{}, err
	}
	pending := total - indexed
	if pending < 0 {
		pending = 0
	}
	return BodyIndexProgress{
		Total:   total,
		Indexed: indexed,
		Sampled: sampled,
		Pending: pending,
	}, nil
}

// SessionsNeedingBodyIndex 返回尚未建立或已过期的正文索引会话批次（按最近活跃降序）
func (s *Store) SessionsNeedingBodyIndex(limit int) ([]SessionMeta, error) {
	return s.SessionsNeedingBodyIndexExcluding(limit, nil)
}

// SessionsNeedingBodyIndexExcluding 返回待索引会话批次并跳过当前轮次中临时读取失败的会话键，
// 既保证失败条目留在待索引队列以便后续重试，又避免阻塞队尾健康会话的索引进度。
func (s *Store) SessionsNeedingBodyIndexExcluding(limit int, exclude map[string]bool) ([]SessionMeta, error) {
	return s.SessionsNeedingBodyIndexFiltered(limit, 0, exclude)
}

// SessionsNeedingBodyIndexFiltered 返回满足最近活跃时间窗口（sinceUnixMs > 0 时过滤 last_active_at >= sinceUnixMs）
// 的待建正文索引会话批次，用于生产态分层热数据自动索引与全史手动补全。
func (s *Store) SessionsNeedingBodyIndexFiltered(limit int, sinceUnixMs int64, exclude map[string]bool) ([]SessionMeta, error) {
	return s.SessionsNeedingBodyIndexForMode(limit, sinceUnixMs, exclude, true)
}

// SessionsNeedingBodyIndexForMode 区分自动采样与手动完整补全；自动任务不重复采样同一代际。
func (s *Store) SessionsNeedingBodyIndexForMode(limit int, sinceUnixMs int64, exclude map[string]bool, requireComplete bool) ([]SessionMeta, error) {
	db := s.DB()
	if db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 25
	}
	queryLimit := limit + len(exclude)
	if queryLimit < limit {
		queryLimit = limit
	}
	coveragePending := "body_index_kind NOT IN ('sampled', 'complete')"
	if requireComplete {
		coveragePending = "body_index_kind <> 'complete'"
	}
	query := `SELECT
		session_key, agent_id, agent_name, env_id, env_label, session_id,
		title, summary, first_message, last_message, last_message_role, end_status, meta_ver,
		project_dir, model, created_at, last_active_at,
		message_count, total_input_tokens, total_output_tokens,
		source_path, source_size, source_mtime, resume_command, format
		FROM sessions_meta WHERE source_path <> ''
		AND (body_indexed_mtime = 0 OR (source_mtime > 0 AND body_indexed_mtime < source_mtime) OR ` + coveragePending + `)`
	var args []any
	if sinceUnixMs > 0 {
		query += " AND last_active_at >= ?"
		args = append(args, sinceUnixMs)
	}
	query += " ORDER BY last_active_at DESC, session_key ASC LIMIT ?"
	args = append(args, queryLimit)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []SessionMeta
	for rows.Next() {
		var m SessionMeta
		if err := rows.Scan(
			&m.Key, &m.AgentID, &m.AgentName, &m.EnvID, &m.EnvLabel, &m.SessionID,
			&m.Title, &m.Summary, &m.FirstMessage, &m.LastMessage, &m.LastMessageRole, &m.EndStatus, &m.MetaVersion,
			&m.ProjectDir, &m.Model, &m.CreatedAt, &m.LastActiveAt,
			&m.MessageCount, &m.TotalInputTokens, &m.TotalOutputTokens,
			&m.SourcePath, &m.SourceSize, &m.SourceMtime, &m.ResumeCommand, &m.Format,
		); err != nil {
			return nil, err
		}
		if len(exclude) > 0 && exclude[m.Key] {
			continue
		}
		m.ResumeCommand = BuildSafeResumeCommand(inferEnvFromMeta(m), m)
		results = append(results, m)
		if len(results) >= limit {
			break
		}
	}
	return results, rows.Err()
}

// --- 三级会话详情缓存：Otter v2 -> FastCache -> Pebble v2 (zstd) -> 磁盘解析 ---

func detailCacheKey(meta SessionMeta) string {
	return fmt.Sprintf("%s@%d:%d:usage_v2:meta_v%d:files_v1", meta.Key, meta.SourceMtime, meta.SourceSize, requiredSessionMetaVersion(meta.AgentID))
}

// LoadDetailCached 优先命中 Otter v2 / FastCache / Pebble zstd 缓存，未命中时再从磁盘解析并回填三级缓存
func (s *Store) LoadDetailCached(meta SessionMeta) (SessionDetail, error) {
	if s == nil || s.hub == nil || meta.Key == "" {
		return LoadDetail(meta)
	}
	ckey := detailCacheKey(meta)

	// L1: Otter v2 无锁纳秒级对象缓存
	if s.hub.Cache != nil {
		if v, ok := s.hub.Cache.GetObject("sdet:" + ckey); ok {
			if det, valid := v.(SessionDetail); valid {
				if det.Meta.FirstMessage == "" || det.Meta.LastMessage == "" || det.Meta.EndStatus == "" {
					enrichMetaPreviewFromMessages(&det.Meta, det.Messages)
				}
				return det, nil
			}
		}
		// L2: FastCache 堆外零 GC 字节缓存
		if raw, ok := s.hub.Cache.GetBytes("sdet:" + ckey); ok {
			var det SessionDetail
			if json.Unmarshal(raw, &det) == nil {
				if det.Meta.FirstMessage == "" || det.Meta.LastMessage == "" || det.Meta.EndStatus == "" {
					enrichMetaPreviewFromMessages(&det.Meta, det.Messages)
				}
				s.promoteDetailCacheIfCurrent(meta, ckey, det, nil)
				return det, nil
			}
		}
	}

	// L3: CockroachDB Pebble v2 zstd 持久化缓存（跨重启秒开大体积 JSONL 会话）
	if s.hub.KV != nil {
		if raw, ok, err := s.hub.KV.GetCompressed(detailKVNamespace, ckey); err == nil && ok {
			var det SessionDetail
			if json.Unmarshal(raw, &det) == nil {
				if det.Meta.FirstMessage == "" || det.Meta.LastMessage == "" || det.Meta.EndStatus == "" {
					enrichMetaPreviewFromMessages(&det.Meta, det.Messages)
				}
				s.promoteDetailCacheIfCurrent(meta, ckey, det, raw)
				return det, nil
			}
		}
	}

	// 磁盘解析并回填全部三级缓存
	detail, err := LoadDetail(meta)
	if err != nil {
		return detail, err
	}
	s.CacheDetail(detail)
	return detail, nil
}

func (s *Store) isSessionMetaCurrentLocked(meta SessionMeta) bool {
	db := s.DB()
	if db == nil {
		return true
	}
	var (
		curPath  string
		curMtime int64
		curSize  int64
	)
	if err := db.QueryRow(
		`SELECT source_path, source_mtime, source_size FROM sessions_meta WHERE session_key = ?`,
		meta.Key,
	).Scan(&curPath, &curMtime, &curSize); err != nil {
		return false
	}
	return curPath == meta.SourcePath && curMtime == meta.SourceMtime && curSize == meta.SourceSize
}

func (s *Store) promoteDetailCacheIfCurrent(meta SessionMeta, ckey string, det SessionDetail, raw []byte) {
	if s == nil || s.hub == nil || s.hub.Cache == nil {
		return
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if !s.isSessionMetaCurrentLocked(meta) {
		return
	}
	cacheKey := "sdet:" + ckey
	s.hub.Cache.TrackGroupKey("sdet:"+meta.Key, cacheKey)
	if len(raw) > 0 {
		s.hub.Cache.SetBytes(cacheKey, raw)
	}
	s.hub.Cache.SetObject(cacheKey, det)
}

// CacheDetail 将已解析的会话详情写入 Otter v2 + FastCache + Pebble zstd，并自动清理同一会话的旧版本缓存避免无限堆积；
// 严格与删除/元数据同步串行化，若该会话已被删除或文件版本已更新，直接丢弃迟到的缓存回填，防止已删会话复活。
func (s *Store) CacheDetail(detail SessionDetail) {
	if s == nil || s.hub == nil || detail.Meta.Key == "" {
		return
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return
	}

	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	if !s.isSessionMetaCurrentLocked(detail.Meta) {
		return
	}

	// 先驱逐该会话的历史 @mtime:size 版本，保证内存与 Pebble 均只保留最新版本
	s.evictDetailCache(detail.Meta.Key)

	ckey := detailCacheKey(detail.Meta)
	cacheKey := "sdet:" + ckey
	groupKey := "sdet:" + detail.Meta.Key
	if s.hub.Cache != nil {
		s.hub.Cache.TrackGroupKey(groupKey, cacheKey)
		s.hub.Cache.SetObject(cacheKey, detail)
		s.hub.Cache.SetBytes(cacheKey, raw)
	}
	if s.hub.KV != nil {
		_ = s.hub.KV.PutCompressed(detailKVNamespace, ckey, raw)
	}
}

func (s *Store) evictDetailCache(sessionKey string) {
	if s == nil || s.hub == nil || sessionKey == "" {
		return
	}
	if s.hub.Cache != nil {
		s.hub.Cache.InvalidateGroup("sdet:" + sessionKey)
	}
	if s.hub.KV != nil {
		_ = s.hub.KV.DeletePrefix(detailKVNamespace, sessionKey+"@")
		_ = s.hub.KV.Delete(detailKVNamespace, sessionKey)
	}
}

// ExtractDetailPlainText 保留完整正文，不按大小裁剪首尾或中段。
func ExtractDetailPlainText(detail SessionDetail) string {
	var sb strings.Builder
	writeChunk := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(text)
	}
	for _, msg := range detail.Messages {
		if msg.PlainText != "" {
			writeChunk(msg.PlainText)
			continue
		}
		for _, block := range msg.Blocks {
			writeChunk(block.Text)
			writeChunk(block.InputPreview)
			writeChunk(block.OutputPreview)
		}
	}
	return sb.String()
}

// SearchOptions 描述支持精确项目路径下推与前置键集合（如仅看收藏）约束的会话检索条件。
type SearchOptions struct {
	SearchQuery
	AllowedKeys     []string
	RestrictToKeys  bool
	ExactProjectDir bool
}

// Search 按关键词（Zvec Proxima + SQLite FTS5 trigram/CJK 2-gram RRF 混合检索）与维度筛选查询会话列表
func (s *Store) Search(q SearchQuery) ([]SessionMeta, error) {
	return s.SearchWithOptions(SearchOptions{SearchQuery: q})
}

// SearchWithOptions 执行支持项目路径下推与键集合前置过滤/自适应扩窗召回的会话检索，
// 防止指定项目或收藏会话在正文命中排在全局前 200 条之后时被截断漏检。
func (s *Store) SearchWithOptions(opts SearchOptions) ([]SessionMeta, error) {
	db := s.DB()
	if db == nil {
		return nil, nil
	}
	q := opts.SearchQuery
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	agentFilter := strings.TrimSpace(q.AgentID)
	envFilter := strings.TrimSpace(q.EnvID)
	envPrefix := strings.TrimSpace(q.EnvPrefix)
	projectFilter := strings.TrimSpace(q.ProjectDir)

	var (
		allowedSet    map[string]struct{}
		allowedKeys   []string
		commonAgent   string
		commonEnv     string
		commonProject string
	)
	if opts.RestrictToKeys {
		dedup := make(map[string]struct{}, len(opts.AllowedKeys))
		cleanKeys := make([]string, 0, len(opts.AllowedKeys))
		for _, k := range opts.AllowedKeys {
			ck := strings.TrimSpace(k)
			if ck == "" {
				continue
			}
			if _, ok := dedup[ck]; ok {
				continue
			}
			dedup[ck] = struct{}{}
			cleanKeys = append(cleanKeys, ck)
		}
		if len(cleanKeys) == 0 {
			return nil, nil
		}
		candMetas, err := s.loadSessionMetasChunked(cleanKeys)
		if err != nil {
			return nil, err
		}
		allowedSet = make(map[string]struct{}, len(candMetas))
		allowedKeys = make([]string, 0, len(candMetas))
		sameAgent, sameEnv, sameProject := true, true, true
		for _, m := range candMetas {
			if !sessionMetaMatchesFilter(m, agentFilter, envFilter, envPrefix, projectFilter, opts.ExactProjectDir) {
				continue
			}
			allowedSet[m.Key] = struct{}{}
			allowedKeys = append(allowedKeys, m.Key)
			if len(allowedKeys) == 1 {
				commonAgent = m.AgentID
				commonEnv = m.EnvID
				commonProject = m.ProjectDir
			} else {
				if commonAgent != m.AgentID {
					sameAgent = false
				}
				if commonEnv != m.EnvID {
					sameEnv = false
				}
				if commonProject != m.ProjectDir {
					sameProject = false
				}
			}
		}
		if len(allowedSet) == 0 {
			return nil, nil
		}
		if !sameAgent {
			commonAgent = ""
		}
		if !sameEnv {
			commonEnv = ""
		}
		if !sameProject {
			commonProject = ""
		}
	}

	var exactRawProjects []string
	if opts.ExactProjectDir && projectFilter != "" {
		rawDirs, err := s.matchingStoredProjectDirs(projectFilter)
		if err != nil {
			return nil, err
		}
		if len(rawDirs) == 0 {
			return nil, nil
		}
		exactRawProjects = rawDirs
	}

	queryText := strings.TrimSpace(q.Text)
	if queryText != "" && s.hub != nil && s.hub.Search != nil {
		baseHQ := storage.HybridQuery{
			Text:      queryText,
			DocType:   "session",
			AgentID:   agentFilter,
			EnvID:     envFilter,
			EnvPrefix: envPrefix,
		}
		if opts.RestrictToKeys {
			if baseHQ.AgentID == "" && commonAgent != "" {
				baseHQ.AgentID = commonAgent
			}
			if baseHQ.EnvID == "" && baseHQ.EnvPrefix == "" && commonEnv != "" {
				baseHQ.EnvID = commonEnv
			}
			if projectFilter == "" && commonProject != "" {
				baseHQ.ProjectDir = commonProject
			}
		}

		projectPushdowns := []string{projectFilter}
		if opts.ExactProjectDir && projectFilter != "" {
			projectPushdowns = exactRawProjects
		} else if projectFilter == "" && baseHQ.ProjectDir != "" {
			projectPushdowns = []string{baseHQ.ProjectDir}
		}

		need := offset + limit
		if opts.RestrictToKeys && len(allowedSet) < need {
			need = len(allowedSet)
		}
		needsPostFilter := opts.RestrictToKeys || (opts.ExactProjectDir && projectFilter != "") || len(projectPushdowns) > 1
		if !needsPostFilter {
			baseHQ.ProjectDir = projectPushdowns[0]
			baseHQ.Limit = need
			hits, err := s.hub.Search.Search(baseHQ)
			if err != nil {
				return nil, err
			}
			if len(hits) == 0 || offset >= len(hits) {
				return nil, nil
			}
			pageHits := hits[offset:]
			if len(pageHits) > limit {
				pageHits = pageHits[:limit]
			}
			keys := make([]string, 0, len(pageHits))
			for _, h := range pageHits {
				keys = append(keys, h.Key)
			}
			return s.loadSessionsByKeysOrdered(keys)
		}

		totalDocs := int(s.hub.Search.DocCount())
		fetchLimit := need
		if opts.RestrictToKeys {
			if fetchLimit < 512 {
				fetchLimit = 512
			}
		} else if fetchLimit < 256 {
			fetchLimit = 256
		}
		if totalDocs > 0 && fetchLimit > totalDocs {
			fetchLimit = totalDocs
		}
		if fetchLimit < 1 {
			fetchLimit = 1
		}

		var matchedKeys []string
		for {
			bestByKey := make(map[string]storage.SearchHit, fetchLimit)
			hitLimitReached := false
			for _, pdir := range projectPushdowns {
				hq := baseHQ
				hq.ProjectDir = pdir
				hq.Limit = fetchLimit
				hits, err := s.hub.Search.Search(hq)
				if err != nil {
					return nil, err
				}
				if len(hits) >= fetchLimit {
					hitLimitReached = true
				}
				for _, h := range hits {
					if prev, exists := bestByKey[h.Key]; !exists || h.Score > prev.Score {
						bestByKey[h.Key] = h
					}
				}
			}

			merged := make([]storage.SearchHit, 0, len(bestByKey))
			for _, h := range bestByKey {
				if opts.RestrictToKeys {
					if _, ok := allowedSet[h.Key]; !ok {
						continue
					}
				}
				merged = append(merged, h)
			}
			sort.Slice(merged, func(i, j int) bool {
				if merged[i].Score != merged[j].Score {
					return merged[i].Score > merged[j].Score
				}
				return merged[i].Key < merged[j].Key
			})

			if opts.ExactProjectDir && projectFilter != "" && len(merged) > 0 {
				candKeys := make([]string, len(merged))
				for i, h := range merged {
					candKeys[i] = h.Key
				}
				docMeta, merr := s.getDocsMetaChunked(candKeys)
				if merr != nil {
					return nil, merr
				}
				filtered := make([]string, 0, len(merged))
				for _, h := range merged {
					if dm, ok := docMeta[h.Key]; ok && equalSessionProjectPath(dm.ProjectDir, projectFilter) {
						filtered = append(filtered, h.Key)
					}
				}
				matchedKeys = filtered
			} else {
				matchedKeys = make([]string, len(merged))
				for i, h := range merged {
					matchedKeys[i] = h.Key
				}
			}

			if len(matchedKeys) >= need || !hitLimitReached || (totalDocs > 0 && fetchLimit >= totalDocs) {
				break
			}
			nextLimit := fetchLimit * 4
			if totalDocs > 0 && nextLimit > totalDocs {
				nextLimit = totalDocs
			}
			if nextLimit <= fetchLimit {
				break
			}
			fetchLimit = nextLimit
		}

		if len(matchedKeys) == 0 || offset >= len(matchedKeys) {
			return nil, nil
		}
		pageKeys := matchedKeys[offset:]
		if len(pageKeys) > limit {
			pageKeys = pageKeys[:limit]
		}
		return s.loadSessionsByKeysOrdered(pageKeys)
	}

	// 无文本关键词时直接走 Turso 核心索引按维度筛选
	var (
		where []string
		args  []any
	)
	if agentFilter != "" {
		where = append(where, "agent_id = ?")
		args = append(args, agentFilter)
	}
	if envFilter != "" {
		where = append(where, "env_id = ?")
		args = append(args, envFilter)
	}
	if envPrefix != "" {
		where = append(where, `LOWER(env_id) LIKE ? ESCAPE '\'`)
		args = append(args, escapeSQLLike(strings.ToLower(envPrefix))+"%")
	}
	if projectFilter != "" {
		if opts.ExactProjectDir {
			phs := strings.TrimSuffix(strings.Repeat("?,", len(exactRawProjects)), ",")
			where = append(where, "project_dir IN ("+phs+")")
			for _, dir := range exactRawProjects {
				args = append(args, dir)
			}
		} else {
			where = append(where, "LOWER(project_dir) LIKE ?")
			args = append(args, "%"+strings.ToLower(projectFilter)+"%")
		}
	}
	inSQLKeys := opts.RestrictToKeys && len(allowedKeys) <= 500
	if inSQLKeys {
		phs := strings.TrimSuffix(strings.Repeat("?,", len(allowedKeys)), ",")
		where = append(where, "session_key IN ("+phs+")")
		for _, k := range allowedKeys {
			args = append(args, k)
		}
	}

	sqlQuery := `
		SELECT
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, first_message, last_message, last_message_role, end_status, meta_ver,
			project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		FROM sessions_meta
	`
	if len(where) > 0 {
		sqlQuery += " WHERE " + strings.Join(where, " AND ")
	}
	sqlQuery += " ORDER BY last_active_at DESC, session_key ASC"
	if !opts.RestrictToKeys || inSQLKeys {
		sqlQuery += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}

	rows, err := db.Query(sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []SessionMeta
	skipped := 0
	for rows.Next() {
		var m SessionMeta
		if err := rows.Scan(
			&m.Key, &m.AgentID, &m.AgentName, &m.EnvID, &m.EnvLabel, &m.SessionID,
			&m.Title, &m.Summary, &m.FirstMessage, &m.LastMessage, &m.LastMessageRole, &m.EndStatus, &m.MetaVersion,
			&m.ProjectDir, &m.Model, &m.CreatedAt, &m.LastActiveAt,
			&m.MessageCount, &m.TotalInputTokens, &m.TotalOutputTokens,
			&m.SourcePath, &m.SourceSize, &m.SourceMtime, &m.ResumeCommand, &m.Format,
		); err != nil {
			return nil, err
		}
		if opts.RestrictToKeys && !inSQLKeys {
			if _, ok := allowedSet[m.Key]; !ok {
				continue
			}
			if skipped < offset {
				skipped++
				continue
			}
		}
		m.ResumeCommand = BuildSafeResumeCommand(inferEnvFromMeta(m), m)
		results = append(results, m)
		if opts.RestrictToKeys && !inSQLKeys && len(results) >= limit {
			break
		}
	}
	return results, rows.Err()
}

func (s *Store) getDocsMetaChunked(keys []string) (map[string]storage.SearchDocMeta, error) {
	if s == nil || s.hub == nil || s.hub.Search == nil || len(keys) == 0 {
		return map[string]storage.SearchDocMeta{}, nil
	}
	const chunkSize = 400
	if len(keys) <= chunkSize {
		return s.hub.Search.GetDocsMeta(keys)
	}
	out := make(map[string]storage.SearchDocMeta, len(keys))
	for start := 0; start < len(keys); start += chunkSize {
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		part, err := s.hub.Search.GetDocsMeta(keys[start:end])
		if err != nil {
			return nil, err
		}
		for k, v := range part {
			out[k] = v
		}
	}
	return out, nil
}

func (s *Store) loadSessionMetasChunked(keys []string) ([]SessionMeta, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	const chunkSize = 400
	if len(keys) <= chunkSize {
		return s.loadSessionMetas(keys)
	}
	out := make([]SessionMeta, 0, len(keys))
	for start := 0; start < len(keys); start += chunkSize {
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		part, err := s.loadSessionMetas(keys[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func (s *Store) matchingStoredProjectDirs(target string) ([]string, error) {
	db := s.DB()
	if db == nil {
		return nil, nil
	}
	rows, err := db.Query(`SELECT DISTINCT project_dir FROM sessions_meta WHERE project_dir <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs []string
	for rows.Next() {
		var dir string
		if serr := rows.Scan(&dir); serr == nil && equalSessionProjectPath(dir, target) {
			dirs = append(dirs, dir)
		}
	}
	return dirs, rows.Err()
}

func sessionMetaMatchesFilter(m SessionMeta, agentID, envID, envPrefix, projectDir string, exactProject bool) bool {
	if agentID != "" {
		a := strings.ToLower(strings.TrimSpace(m.AgentID))
		f := strings.ToLower(agentID)
		if a != f && !((f == "grokbuild" && a == "grok") || (f == "grok" && a == "grokbuild")) {
			return false
		}
	}
	if envID != "" && !strings.EqualFold(strings.TrimSpace(m.EnvID), envID) {
		return false
	}
	if envPrefix != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.EnvID)), strings.ToLower(envPrefix)) {
		return false
	}
	if projectDir != "" {
		if exactProject {
			if !equalSessionProjectPath(m.ProjectDir, projectDir) {
				return false
			}
		} else if !strings.Contains(strings.ToLower(m.ProjectDir), strings.ToLower(projectDir)) {
			return false
		}
	}
	return true
}

func equalSessionProjectPath(a, b string) bool {
	sa := strings.TrimSpace(a)
	sb := strings.TrimSpace(b)
	if sa == "" || sb == "" {
		return sa == sb
	}
	if dA, uA, okA := envscan.ToWSLUnixPath(sa); okA {
		dB, uB, okB := envscan.ToWSLUnixPath(sb)
		if !okB {
			return false
		}
		return strings.EqualFold(dA, dB) && path.Clean(uA) == path.Clean(uB)
	}
	if _, _, okB := envscan.ToWSLUnixPath(sb); okB {
		return false
	}
	ca := strings.TrimRight(filepath.ToSlash(filepath.Clean(sa)), "/")
	cb := strings.TrimRight(filepath.ToSlash(filepath.Clean(sb)), "/")
	return strings.EqualFold(ca, cb)
}

func (s *Store) loadSessionsByKeysOrdered(keys []string) ([]SessionMeta, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	loaded, err := s.loadSessionMetasChunked(keys)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]SessionMeta, len(loaded))
	for _, m := range loaded {
		byKey[m.Key] = m
	}
	ordered := make([]SessionMeta, 0, len(byKey))
	for _, k := range keys {
		if m, ok := byKey[k]; ok {
			ordered = append(ordered, m)
		}
	}
	return ordered, nil
}

func escapeSQLLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// DeleteIndexedSession 从 Turso 主库、Zvec/FTS5 检索索引及缓存中彻底移除指定会话
func (s *Store) DeleteIndexedSession(key string) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	return s.DeleteIndexedSessionsBatch([]string{key})
}

// DeleteIndexedSessionsBatch 在单事务内批量删除 Turso 主库、WAL 镜像、检索索引与三级详情缓存中的会话记录。
func (s *Store) DeleteIndexedSessionsBatch(keys []string) error {
	if s == nil || len(keys) == 0 {
		return nil
	}
	cleanKeys := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		cleanKeys = append(cleanKeys, k)
	}
	if len(cleanKeys) == 0 {
		return nil
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if s.hub != nil {
		unlockSearch := s.hub.AcquireSearchWriteLock()
		defer unlockSearch()
	}
	db := s.DB()
	if db == nil {
		return nil
	}
	if err := s.ensureSessionMirrorLocked(); err != nil {
		return err
	}
	if err := s.hub.Search.InvalidateSessionsMirror(); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`DELETE FROM sessions_meta WHERE session_key = ?`)
	if err != nil {
		return err
	}
	for _, k := range cleanKeys {
		if _, err := stmt.Exec(k); err != nil {
			_ = stmt.Close()
			return err
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		return err
	}
	mirrorErr := s.publishSessionMirrorLocked(nil, cleanKeys)
	if s.hub.Search != nil {
		_ = s.hub.Search.DeleteDocsBatch(cleanKeys)
	}
	for _, k := range cleanKeys {
		s.evictDetailCache(k)
	}
	return mirrorErr
}

// --- DuckDB 2.0 LTS 网关流水与多维分析委托 ---

// AppendGatewayLog 追加一条代理网关请求流水至 DuckDB 2.0 LTS（同时累加小时预聚合表）
func (s *Store) AppendGatewayLog(row GatewayLogRow) error {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil
	}
	return s.hub.Analytics.AppendGatewayLog(storage.GatewayLogRecord{
		ResponseID:       row.ResponseID,
		Timestamp:        row.Timestamp,
		AgentID:          row.AgentID,
		RouteMode:        row.RouteMode,
		SourceProtocol:   row.SourceProtocol,
		TargetProtocol:   row.TargetProtocol,
		UpstreamName:     row.UpstreamName,
		RequestModel:     row.RequestModel,
		UpstreamModel:    row.UpstreamModel,
		StatusCode:       row.StatusCode,
		LatencyMs:        row.LatencyMs,
		InputTokens:      row.InputTokens,
		OutputTokens:     row.OutputTokens,
		CacheReadTokens:  row.CacheReadTokens,
		CacheWriteTokens: row.CacheWriteTokens,
		ReasoningTokens:  row.ReasoningTokens,
		ErrorMsg:         row.ErrorMsg,
	})
}

// ListGatewayLogs 按时间倒序返回最近 limit 条代理网关请求记录
func (s *Store) ListGatewayLogs(limit int) ([]GatewayLogRow, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	recs, err := s.hub.Analytics.ListGatewayLogs(limit)
	if err != nil {
		return nil, err
	}
	list := make([]GatewayLogRow, 0, len(recs))
	for _, r := range recs {
		list = append(list, GatewayLogRow{
			ResponseID:       r.ResponseID,
			ID:               r.ID,
			Timestamp:        r.Timestamp,
			AgentID:          r.AgentID,
			RouteMode:        r.RouteMode,
			SourceProtocol:   r.SourceProtocol,
			TargetProtocol:   r.TargetProtocol,
			UpstreamName:     r.UpstreamName,
			RequestModel:     r.RequestModel,
			UpstreamModel:    r.UpstreamModel,
			StatusCode:       r.StatusCode,
			LatencyMs:        r.LatencyMs,
			InputTokens:      r.InputTokens,
			OutputTokens:     r.OutputTokens,
			CacheReadTokens:  r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens,
			ReasoningTokens:  r.ReasoningTokens,
			ErrorMsg:         r.ErrorMsg,
		})
	}
	return list, nil
}

// GatewayStats 返回 DuckDB 2.0 LTS 汇总指标（含 P50/P95 分位延迟）
func (s *Store) GatewayStats() (GatewayStatsSummary, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return GatewayStatsSummary{}, nil
	}
	st, err := s.hub.Analytics.GatewayStats()
	if err != nil {
		return GatewayStatsSummary{}, err
	}
	return GatewayStatsSummary{
		TotalRequests:         st.TotalRequests,
		SuccessRequests:       st.SuccessRequests,
		FailedRequests:        st.FailedRequests,
		TotalInputTokens:      st.TotalInputTokens,
		TotalOutputTokens:     st.TotalOutputTokens,
		TotalCacheReadTokens:  st.TotalCacheReadTokens,
		TotalCacheWriteTokens: st.TotalCacheWriteTokens,
		TotalReasoningTokens:  st.TotalReasoningTokens,
		AvgLatencyMs:          st.AvgLatencyMs,
		P50LatencyMs:          st.P50LatencyMs,
		P95LatencyMs:          st.P95LatencyMs,
	}, nil
}

// GatewayStatsCached 在 maxAge 窗口内复用 DuckDB 聚合缓存，避免热路径与定时轮询高频扫描流水表
func (s *Store) GatewayStatsCached(maxAge time.Duration) (GatewayStatsSummary, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return GatewayStatsSummary{}, nil
	}
	st, err := s.hub.Analytics.GatewayStatsCached(maxAge)
	if err != nil {
		return GatewayStatsSummary{}, err
	}
	return GatewayStatsSummary{
		TotalRequests:         st.TotalRequests,
		SuccessRequests:       st.SuccessRequests,
		FailedRequests:        st.FailedRequests,
		TotalInputTokens:      st.TotalInputTokens,
		TotalOutputTokens:     st.TotalOutputTokens,
		TotalCacheReadTokens:  st.TotalCacheReadTokens,
		TotalCacheWriteTokens: st.TotalCacheWriteTokens,
		TotalReasoningTokens:  st.TotalReasoningTokens,
		AvgLatencyMs:          st.AvgLatencyMs,
		P50LatencyMs:          st.P50LatencyMs,
		P95LatencyMs:          st.P95LatencyMs,
	}, nil
}

// GatewayBreakdownByAgent 返回按 Agent 维度的 DuckDB 列存聚合统计
func (s *Store) GatewayBreakdownByAgent(limit int) ([]storage.DimensionBreakdown, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	return s.hub.Analytics.GatewayBreakdownByAgent(limit)
}

// GatewayBreakdownByModel 返回按模型维度的 DuckDB 列存聚合统计
func (s *Store) GatewayBreakdownByModel(limit int) ([]storage.DimensionBreakdown, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	return s.hub.Analytics.GatewayBreakdownByModel(limit)
}
