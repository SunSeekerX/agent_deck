package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"agent_deck/internal/core/env"
)

type envScannerFunc func(env envscan.Environment, cache *scanCache) []SessionMeta

type scanCache struct {
	byPath      map[string]SessionMeta
	byMultiPath map[string][]SessionMeta // 支持单文件/单 SQLite 库对应多条会话（如 Cursor state.vscdb / opencode.db / hermes state.db / aider.md）
}

func extractMultiSourceFilePath(item SessionMeta) string {
	src := strings.TrimSpace(item.SourcePath)
	if src == "" {
		return ""
	}
	if dbPath, _, ok := parseCursorVSCDBSource(src, item.SessionID); ok {
		return dbPath
	}
	if dbPath, _, ok := parseOpenCodeSQLiteSource(src, item.SessionID); ok {
		return dbPath
	}
	if dbPath, ok := parseGenericSQLiteSource(src, item.SessionID); ok {
		return dbPath
	}
	if item.Format == "aider-md" {
		return src
	}
	return ""
}

// parseGenericSQLiteSource 解析形如 "sqlite:<dbPath>:<sessionID>" 的共享 SQLite 源路径（如 hermes state.db）
func parseGenericSQLiteSource(src, sessionID string) (string, bool) {
	const prefix = "sqlite:"
	if !strings.HasPrefix(src, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(src, prefix)
	if sessionID != "" {
		suffix := ":" + sessionID
		if strings.HasSuffix(rest, suffix) {
			dbPath := strings.TrimSpace(strings.TrimSuffix(rest, suffix))
			if dbPath != "" {
				return dbPath, true
			}
		}
	}
	idx := strings.LastIndex(rest, ":")
	if idx <= 1 {
		return "", false
	}
	dbPath := strings.TrimSpace(rest[:idx])
	if dbPath == "" {
		return "", false
	}
	return dbPath, true
}

// effectiveSQLiteStat 合并主库文件与可选 -wal 文件的 size/mtime，保证 WAL 活跃写入能即时穿透缓存
func effectiveSQLiteStat(dbPath string) (size, mtimeMs int64, ok bool) {
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() {
		return 0, 0, false
	}
	size = info.Size()
	mtimeMs = info.ModTime().UnixMilli()
	if walInfo, werr := os.Stat(dbPath + "-wal"); werr == nil && !walInfo.IsDir() {
		size += walInfo.Size()
		if wm := walInfo.ModTime().UnixMilli(); wm > mtimeMs {
			mtimeMs = wm
		}
	}
	return size, mtimeMs, true
}

func newScanCache(cached []SessionMeta) *scanCache {
	if len(cached) == 0 {
		return nil
	}
	byPath := make(map[string]SessionMeta, len(cached))
	byMulti := make(map[string][]SessionMeta)
	for _, item := range cached {
		if item.SourceMtime <= 0 {
			continue
		}
		if multiPath := extractMultiSourceFilePath(item); multiPath != "" {
			mk := normalizeCachePath(multiPath) + "\x00" + item.AgentID
			byMulti[mk] = append(byMulti[mk], item)
			continue
		}
		if key := normalizeCachePath(item.SourcePath); key != "" {
			byPath[key] = item
		}
	}
	if len(byPath) == 0 && len(byMulti) == 0 {
		return nil
	}
	return &scanCache{byPath: byPath, byMultiPath: byMulti}
}

func (c *scanCache) hit(env envscan.Environment, path string, size, mtimeMs int64) (SessionMeta, bool) {
	if c == nil || mtimeMs <= 0 {
		return SessionMeta{}, false
	}
	m, ok := c.byPath[normalizeCachePath(path)]
	if !ok {
		return SessionMeta{}, false
	}
	if m.SourceSize != size || m.SourceMtime != mtimeMs {
		return SessionMeta{}, false
	}
	if m.MetaVersion > 0 && m.MetaVersion < requiredSessionMetaVersion(m.AgentID) {
		return SessionMeta{}, false
	}
	normalizeCachedMeta(env, &m)
	return m, true
}

// fallbackPath 在底层单文件或 SQLite 库临时读取失败/被占用时回退返回缓存条目，避免误删已有索引
func (c *scanCache) fallbackPath(env envscan.Environment, path string) (SessionMeta, bool) {
	if c == nil {
		return SessionMeta{}, false
	}
	m, ok := c.byPath[normalizeCachePath(path)]
	if !ok {
		return SessionMeta{}, false
	}
	normalizeCachedMeta(env, &m)
	return m, true
}

// hitMulti 命中单库/单文件多会话缓存（所有条目共享同一个底层文件 size + mtime）
func (c *scanCache) hitMulti(env envscan.Environment, agentID, filePath string, size, mtimeMs int64) ([]SessionMeta, bool) {
	if c == nil || mtimeMs <= 0 || len(c.byMultiPath) == 0 {
		return nil, false
	}
	mk := normalizeCachePath(filePath) + "\x00" + agentID
	items, ok := c.byMultiPath[mk]
	if !ok || len(items) == 0 {
		return nil, false
	}
	for _, it := range items {
		if it.SourceSize != size || it.SourceMtime != mtimeMs {
			return nil, false
		}
		if it.MetaVersion > 0 && it.MetaVersion < CurrentSessionMetaVersion {
			return nil, false
		}
	}
	out := make([]SessionMeta, len(items))
	for i, m := range items {
		normalizeCachedMeta(env, &m)
		out[i] = m
	}
	return out, true
}

// fallbackMulti 在多会话 SQLite 库/历史文件临时加锁或不可读时保留既有缓存，避免清空整个 Agent 的历史索引
func (c *scanCache) fallbackMulti(env envscan.Environment, agentID, filePath string) []SessionMeta {
	if c == nil || len(c.byMultiPath) == 0 {
		return nil
	}
	mk := normalizeCachePath(filePath) + "\x00" + agentID
	items, ok := c.byMultiPath[mk]
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]SessionMeta, len(items))
	for i, m := range items {
		normalizeCachedMeta(env, &m)
		out[i] = m
	}
	return out
}

func normalizeCachedMeta(env envscan.Environment, m *SessionMeta) {
	if env.ID != "" {
		m.EnvID = env.ID
	}
	if env.Label != "" {
		m.EnvLabel = env.Label
	}
	// 始终按最新安全规则重建恢复命令，防止旧缓存绕过 Kiro/Shell 转义/WSL 路径修复
	m.ResumeCommand = BuildSafeResumeCommand(env, *m)
}

func requiredSessionMetaVersion(agentID string) int {
	if agentID == "kimi" {
		return max(CurrentSessionMetaVersion, 4)
	}
	return CurrentSessionMetaVersion
}

func normalizeCachePath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(s))
}

var allScanners = []envScannerFunc{
	scanClaudeCached,
	scanCodexCached,
	scanGeminiCached,
	scanGrokCached,
	scanOpenCodeCached,
	scanKiroCached,
	scanCursorCached,
	scanAntigravityCached,
	scanExtraCached,
}

// ScanReport 描述一次全量/增量扫描的结果以及环境可达性，用于安全增量同步而不误删临时断连环境的索引
type ScanReport struct {
	Sessions       []SessionMeta
	ScannedEnvIDs  map[string]bool // 本轮可达且完成扫描的环境 ID（仅这些环境可裁剪已删除文件）
	PreserveEnvIDs map[string]bool // 本轮不可用或主目录不可达的环境 ID（保留其已有缓存与全文索引）
}

// ScanAll 并发扫描所有可用环境下的全部 Agent 会话并按最近活跃时间降序返回
func ScanAll(envs []envscan.Environment) []SessionMeta {
	return ScanAllWithCache(envs, nil)
}

// ScanAllWithCache 使用基于 (SourcePath, SourceSize, SourceMtime) 的增量缓存并发扫描全部会话，
// 未修改的历史文件直接零 I/O 复用缓存，极大降低冷/热启动与 WSL 9P 扫描耗时。
func ScanAllWithCache(envs []envscan.Environment, cached []SessionMeta) []SessionMeta {
	return ScanAllWithCacheReport(envs, cached).Sessions
}

// ScanAllWithCacheReport 并发扫描所有环境并返回可达性报告；当某环境主目录暂时不可达（如 WSL/磁盘断连）时自动保留其缓存条目。
func ScanAllWithCacheReport(envs []envscan.Environment, cached []SessionMeta) ScanReport {
	report := ScanReport{
		ScannedEnvIDs:  make(map[string]bool),
		PreserveEnvIDs: make(map[string]bool),
	}
	if len(envs) == 0 {
		return report
	}
	cache := newScanCache(cached)

	cachedByEnv := make(map[string][]SessionMeta)
	for _, item := range cached {
		if item.EnvID != "" {
			cachedByEnv[item.EnvID] = append(cachedByEnv[item.EnvID], item)
		}
	}

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		raw       []SessionMeta
		preserved []SessionMeta
	)
	maxScanConcurrency := runtime.NumCPU() / 2
	if maxScanConcurrency < 2 {
		maxScanConcurrency = 2
	} else if maxScanConcurrency > 4 {
		maxScanConcurrency = 4
	}
	scanSem := make(chan struct{}, maxScanConcurrency)

	for _, env := range envs {
		reachable := env.Available && strings.TrimSpace(env.HomeDir) != ""
		if reachable {
			if info, err := os.Stat(env.HomeDir); err != nil || !info.IsDir() {
				reachable = false
			}
		}
		if !reachable {
			if env.ID != "" {
				report.PreserveEnvIDs[env.ID] = true
				for _, item := range cachedByEnv[env.ID] {
					normalizeCachedMeta(env, &item)
					preserved = append(preserved, item)
				}
			}
			continue
		}
		if env.ID != "" {
			report.ScannedEnvIDs[env.ID] = true
		}
		for _, fn := range allScanners {
			wg.Add(1)
			go func(target envscan.Environment, scanFn envScannerFunc) {
				defer wg.Done()
				scanSem <- struct{}{}
				found := scanFn(target, cache)
				<-scanSem
				if len(found) == 0 {
					return
				}
				mu.Lock()
				raw = append(raw, found...)
				mu.Unlock()
			}(env, fn)
		}
	}
	wg.Wait()
	if len(preserved) > 0 {
		raw = append(raw, preserved...)
	}
	if cache != nil {
		valid := raw[:0]
		for _, item := range raw {
			previous, cached := cache.byPath[normalizeCachePath(item.SourcePath)]
			if cached && (previous.SourceSize != item.SourceSize || previous.SourceMtime != item.SourceMtime) &&
				strings.EqualFold(filepath.Ext(item.SourcePath), ".jsonl") && !hasReadableJSONLRecord(item.SourcePath) {
				continue
			}
			valid = append(valid, item)
		}
		raw = valid
	}

	// 文件仍存在但未能解析时，保留上一次成功结果；只有确认文件已删除才裁剪。
	// 共享数据库的单条会话删除由对应解析器处理，不能仅凭数据库文件存在保留。
	parsedPaths := make(map[string]bool, len(raw))
	for _, item := range raw {
		parsedPaths[item.EnvID+"\x00"+normalizeCachePath(item.SourcePath)] = true
	}
	for _, env := range envs {
		if !report.ScannedEnvIDs[env.ID] {
			continue
		}
		for _, item := range cachedByEnv[env.ID] {
			if item.SourcePath == "" || (extractMultiSourceFilePath(item) != "" && item.Format != "aider-md") ||
				parsedPaths[env.ID+"\x00"+normalizeCachePath(item.SourcePath)] {
				continue
			}
			info, err := os.Stat(item.SourcePath)
			if errors.Is(err, os.ErrNotExist) {
				// WSL 在扫描途中断连也可能返回不存在，先确认环境仍可访问。
				if _, homeErr := os.Stat(env.HomeDir); homeErr == nil {
					continue
				}
			} else if err == nil && info.IsDir() {
				continue
			}
			normalizeCachedMeta(env, &item)
			raw = append(raw, item)
		}
	}

	// 按唯一 Key 去重，保留最近活跃的一份
	dedup := make(map[string]SessionMeta, len(raw))
	for _, m := range raw {
		if m.Key == "" {
			m.Key = makeSessionKey(m.EnvID, m.AgentID, m.SessionID)
		}
		if prev, exists := dedup[m.Key]; !exists || m.LastActiveAt > prev.LastActiveAt {
			dedup[m.Key] = m
		}
	}

	results := make([]SessionMeta, 0, len(dedup))
	for _, m := range dedup {
		results = append(results, m)
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].LastActiveAt != results[j].LastActiveAt {
			return results[i].LastActiveAt > results[j].LastActiveAt
		}
		if results[i].CreatedAt != results[j].CreatedAt {
			return results[i].CreatedAt > results[j].CreatedAt
		}
		return results[i].Key < results[j].Key
	})
	report.Sessions = results
	return report
}

// 部分解析器允许从文件名回退会话 ID；截断重写中的空/损坏 JSONL 不应替换成功缓存。
func hasReadableJSONLRecord(path string) bool {
	head, _, err := readHeadTailLines(path, 20, 0)
	if err != nil {
		return false
	}
	for _, line := range head {
		var record map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &record) == nil && len(record) > 0 {
			return true
		}
	}
	return false
}

// LoadDetail 按 AgentID 分发加载完整结构化消息与轮次大纲
func LoadDetail(meta SessionMeta) (SessionDetail, error) {
	if strings.TrimSpace(meta.SourcePath) == "" {
		return SessionDetail{}, errors.New("会话来源路径为空")
	}
	if strings.EqualFold(filepath.Ext(meta.SourcePath), ".jsonl") && !hasReadableJSONLRecord(meta.SourcePath) {
		return SessionDetail{}, fmt.Errorf("会话文件暂时不可读或尚无完整 JSONL 记录: %s", meta.SourcePath)
	}

	switch meta.AgentID {
	case claudeAgentID:
		return loadClaude(meta)
	case codexAgentID:
		return loadCodex(meta)
	case geminiAgentID:
		return loadGemini(meta)
	case grokAgentID:
		return loadGrok(meta)
	case opencodeAgentID:
		return loadOpenCode(meta)
	case kiroAgentID:
		return loadKiro(meta)
	case cursorAgentID:
		return loadCursor(meta)
	case antigravityAgentID:
		return loadAntigravity(meta)
	default:
		return loadExtra(meta)
	}
}

// DeleteSession 校验目标路径归属后安全删除对应会话文件及附属目录，拒绝越界路径
func DeleteSession(meta SessionMeta) error {
	src := strings.TrimSpace(meta.SourcePath)
	if src == "" {
		return errors.New("会话来源路径为空，拒绝删除")
	}
	if strings.HasPrefix(src, "sqlite:") || strings.HasPrefix(src, "cursor-vscdb:") {
		return fmt.Errorf("暂不支持直接删除共享 SQLite 数据库中的单条会话: %s", meta.AgentID)
	}
	if containsParentTraversal(src) {
		return fmt.Errorf("检测到非法越界路径段，拒绝删除: %s", src)
	}

	absPath, err := filepath.Abs(src)
	if err != nil {
		return fmt.Errorf("解析绝对路径失败: %w", err)
	}
	resolvedPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.ErrNotExist
		}
		return fmt.Errorf("解析真实路径失败: %w", err)
	}
	if !isAllowedSessionDeletePath(meta.AgentID, resolvedPath) {
		return fmt.Errorf("目标路径不在允许的 %s 会话目录范围内，拒绝删除: %s", meta.AgentID, resolvedPath)
	}

	info, err := os.Lstat(resolvedPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("拒绝直接删除目录路径: %s", resolvedPath)
	}

	switch meta.AgentID {
	case "kimi", "dsh", "mistral_vibe":
		if !isOriginalRecordPath(absPath, resolvedPath) {
			return ownershipError()
		}
		return deleteSessionRecords(meta, absPath)
	case claudeAgentID:
		// 同步清理同名的 Claude 会话附属目录（如 tool-results）
		stem := strings.TrimSuffix(resolvedPath, filepath.Ext(resolvedPath))
		if sidecarInfo, serr := os.Lstat(stem); serr == nil && sidecarInfo.IsDir() {
			_ = os.RemoveAll(stem)
		}
		return os.Remove(resolvedPath)

	case geminiAgentID:
		// 删除新版 .jsonl 时同步清理同名旧版 .json 避免列表复活
		if strings.EqualFold(filepath.Ext(resolvedPath), ".jsonl") {
			legacy := strings.TrimSuffix(resolvedPath, filepath.Ext(resolvedPath)) + ".json"
			if lInfo, lerr := os.Lstat(legacy); lerr == nil && !lInfo.IsDir() {
				_ = os.Remove(legacy)
			}
		}
		return os.Remove(resolvedPath)

	case grokAgentID:
		// Grok 会话以独立目录存放 summary.json 与 chat_history.jsonl，仅在目录名匹配 SessionID 时移除目录
		if filepath.Base(resolvedPath) != "summary.json" {
			return fmt.Errorf("非预期的 Grok 会话文件路径: %s", resolvedPath)
		}
		sessionDir := filepath.Dir(resolvedPath)
		if meta.SessionID != "" && filepath.Base(sessionDir) == meta.SessionID {
			return os.RemoveAll(sessionDir)
		}
		return os.Remove(resolvedPath)

	case "aider":
		return errors.New("Aider 历史文件包含多段共享记录，拒绝删除整个文件")

	default:
		return os.Remove(resolvedPath)
	}
}

func containsParentTraversal(p string) bool {
	norm := strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// isAllowedSessionDeletePath 验证真实路径是否落在该 Agent 的已知官方会话目录结构中
func isAllowedSessionDeletePath(agentID, resolvedPath string) bool {
	norm := strings.ToLower(filepath.ToSlash(filepath.Clean(resolvedPath)))
	ext := strings.ToLower(filepath.Ext(norm))

	switch agentID {
	case claudeAgentID:
		return strings.Contains(norm, "/.claude/projects/") && ext == ".jsonl"
	case codexAgentID:
		return (strings.Contains(norm, "/.codex/sessions/") || strings.Contains(norm, "/.codex/archived_sessions/")) && ext == ".jsonl"
	case geminiAgentID:
		return strings.Contains(norm, "/.gemini/tmp/") && strings.Contains(norm, "/chats/") && (ext == ".json" || ext == ".jsonl")
	case grokAgentID:
		return (strings.Contains(norm, "/.grok/sessions/") || strings.Contains(norm, "/.grok/archived_sessions/")) && filepath.Base(norm) == "summary.json"
	case opencodeAgentID:
		return strings.Contains(norm, "/opencode/storage/session/") && ext == ".json"
	case kiroAgentID:
		return (strings.Contains(norm, "/.kiro/sessions/") || strings.Contains(norm, "/kiro.kiroagent/")) && (ext == ".json" || ext == ".jsonl" || ext == ".chat")
	case cursorAgentID:
		return (strings.Contains(norm, "/.cursor/chats/") && filepath.Base(norm) == "store.db") ||
			(strings.Contains(norm, "/.cursor/projects/") && strings.Contains(norm, "/agent-transcripts/"))
	case antigravityAgentID:
		return strings.Contains(norm, "/.gemini/antigravity") && strings.Contains(norm, "/brain/") && strings.Contains(norm, "/.system_generated/logs/") && ext == ".jsonl"
	case "copilot":
		return strings.Contains(norm, "/.copilot/session-state/") && filepath.Base(norm) == "events.jsonl"
	case "cline", "roo", "kilocode":
		return strings.Contains(norm, "/tasks/") && filepath.Base(norm) == "api_conversation_history.json"
	case "hermes":
		return strings.Contains(norm, "/.hermes/sessions/") && ext == ".jsonl"
	case "pi":
		return strings.Contains(norm, "/.pi/") && strings.Contains(norm, "/sessions/") && ext == ".jsonl"
	case "omp":
		return strings.Contains(norm, "/.omp/") && strings.Contains(norm, "/sessions/") && ext == ".jsonl"
	case "kimi":
		base := filepath.Base(norm)
		return (strings.Contains(norm, "/.kimi-code/sessions/") || strings.Contains(norm, "/.kimi/sessions/")) && (base == "wire.jsonl" || base == "context.jsonl")
	case "openclaw":
		return (strings.Contains(norm, "/.openclaw/agents/") || strings.Contains(norm, "/.clawdbot/agents/")) && strings.Contains(norm, "/sessions/") && ext == ".jsonl"
	case "continue":
		return strings.Contains(norm, "/.continue/sessions/") && ext == ".json" && filepath.Base(norm) != "sessions.json"
	case "qwen_code":
		return strings.Contains(norm, "/.qwen/projects/") && strings.Contains(norm, "/chats/") && ext == ".jsonl"
	case "mistral_vibe":
		base := filepath.Base(norm)
		return strings.Contains(norm, "/.vibe/logs/session/") && (base == "messages.jsonl" || base == "meta.json" || (filepath.Base(filepath.Dir(norm)) == "logs" && vibeLogName.MatchString(base)))
	case "dsh":
		return strings.Contains(norm, "/.dsh/sessions/") && dshLogName.MatchString(filepath.Base(norm))
	default:
		return false
	}
}
