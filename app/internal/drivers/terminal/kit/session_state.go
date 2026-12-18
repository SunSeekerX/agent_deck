package termkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// CurrentTerminalLayoutVersion 是终端会话布局持久化文件格式版本号。
	CurrentTerminalLayoutVersion = 1
	// DefaultMaxPaneBufferBytes 是单个窗格滚动缓冲的默认落盘上限（2 MiB，保障重启恢复后长对话可检索）。
	DefaultMaxPaneBufferBytes = 2 * 1024 * 1024
	// MaxClosedHistory 是撤销关闭栈的容量上限，对齐 Windows Terminal TabManagement.cpp:396-404。
	MaxClosedHistory = 150
	// TrimmedClosedHistory 是撤销关闭栈溢出上限后裁剪保留的最新条目数。
	TrimmedClosedHistory = 100
	// AdaptiveScrollbackThresholdMedium 为中密度多终端阈值（1..16 个窗格保持 128 MiB，约 4 万行对齐 WT 32767 行）。
	AdaptiveScrollbackThresholdMedium = 8
	// AdaptiveScrollbackThresholdHigh 为高密度多终端降档阈值（>16 个窗格仍保底 64 MiB，约 2 万行）。
	AdaptiveScrollbackThresholdHigh = 16
	// DefaultScrollbackMB 是单窗格默认回滚缓冲区上限（MiB，libghostty 按需惰性分配页面）。
	DefaultScrollbackMB = 128
	// MinScrollbackMB 是允许配置的最小回滚缓冲区上限（MiB）。
	MinScrollbackMB = 4
	// MaxScrollbackMB 是允许配置的最大回滚缓冲区上限（MiB）。
	MaxScrollbackMB = 512
)

// AdaptiveScrollbackBytes 根据当前已打开的终端窗格总数自适应分配单窗格回滚缓冲上限：
// libghostty 按需惰性分配页面（空终端不预占内存），默认 1..16 窗格给 128 MiB（约 4 万行，强对齐 WT 32767 行），
// 17+ 窗格保底 64 MiB（约 2 万行），避免长对话被过早截断。
func AdaptiveScrollbackBytes(totalPanes int) int {
	if totalPanes > AdaptiveScrollbackThresholdHigh {
		return 64 << 20
	}
	return 128 << 20
}

// ResolveScrollbackBytes 按用户配置（MiB）与当前窗格数解析传给 terminal.Options.Scrollback 的字节数：
//   - configMB < 0：禁用回滚缓冲（返回 -1）；
//   - configMB > 0：严格遵守用户设定（裁剪至 [4, 512] MiB，不再静默降档）；
//   - configMB == 0：使用默认自适应策略（默认 128 MiB，17+ 窗格 64 MiB）。
func ResolveScrollbackBytes(configMB, totalPanes int) int {
	if configMB < 0 {
		return -1
	}
	if configMB > 0 {
		mb := configMB
		if mb < MinScrollbackMB {
			mb = MinScrollbackMB
		}
		if mb > MaxScrollbackMB {
			mb = MaxScrollbackMB
		}
		return mb << 20
	}
	return AdaptiveScrollbackBytes(totalPanes)
}

// PersistedPaneSpec 描述单个持久化终端窗格的元数据、滚动缓冲引用与本窗口命令历史。
type PersistedPaneSpec struct {
	PaneID         string   `json:"paneId"`
	ProfileID      string   `json:"profileId,omitempty"`
	Program        string   `json:"program,omitempty"`
	Args           []string `json:"args,omitempty"`
	WorkDir        string   `json:"workDir,omitempty"`
	DisplayDir     string   `json:"displayDir,omitempty"`
	Title          string   `json:"title,omitempty"`
	AgentID        string   `json:"agentId,omitempty"`
	EnvDistro      string   `json:"envDistro,omitempty"`
	TabColor       string   `json:"tabColor,omitempty"`
	Elevated       bool     `json:"elevated,omitempty"`
	BufferFile     string   `json:"bufferFile,omitempty"`
	RecentCommands []string `json:"recentCommands,omitempty"`
}

// PersistedSessionSpec 描述单个持久化终端标签页/会话的分屏拓扑与全部窗格规格。
type PersistedSessionSpec struct {
	ID           string              `json:"id"`
	WorkspaceID  string              `json:"workspaceId,omitempty"`
	Title        string              `json:"title,omitempty"`
	TabColor     string              `json:"tabColor,omitempty"`
	ActivePaneID string              `json:"activePaneId,omitempty"`
	Root         *SplitNode          `json:"root,omitempty"`
	Panes        []PersistedPaneSpec `json:"panes,omitempty"`
	Pinned       bool                `json:"pinned,omitempty"`
	Order        int                 `json:"order"`
}

// PersistedTerminalLayout 描述终端工作台完整会话布局持久化文档。
type PersistedTerminalLayout struct {
	Version         int                    `json:"version"`
	SavedAt         time.Time              `json:"savedAt"`
	ActiveSessionID string                 `json:"activeSessionId,omitempty"`
	Sessions        []PersistedSessionSpec `json:"sessions,omitempty"`
}

// SessionStateStore 负责原子读写 <stateDir>/terminal_layout.json 与 <stateDir>/buffers/buf_<paneID>.vt，
// 强制执行提权窗格缓冲零落盘安全边界、单窗格字节上限截断及孤儿缓冲文件清理。
type SessionStateStore struct {
	stateDir string
	mu       sync.Mutex
}

// NewSessionStateStore 创建指向 stateDir 的终端会话持久化存储实例。
func NewSessionStateStore(stateDir string) *SessionStateStore {
	return &SessionStateStore{stateDir: strings.TrimSpace(stateDir)}
}

// LayoutPath 返回布局 JSON 文件的绝对/规范路径。
func (s *SessionStateStore) LayoutPath() string {
	if s == nil || s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "terminal_layout.json")
}

// BuffersDir 返回滚动缓冲文件所在目录路径。
func (s *SessionStateStore) BuffersDir() string {
	if s == nil || s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "buffers")
}

// SaveLayoutAndBuffers 原子落盘终端会话布局与各窗格 ANSI 滚动缓冲：
//   - 单窗格缓冲严格限制在 maxBytesPerPane（默认 512 KiB）以内，超限时从尾部截断并尽量对齐换行边界防断 UTF-8/转义序列；
//   - 若窗格 Elevated == true，严禁将滚动缓冲落盘（仅保留布局元数据并清空 BufferFile）；
//   - 先原子写缓冲与 terminal_layout.json，再按白名单清理 buffers/ 中不再被引用的孤儿 buf_*.vt 文件。
func (s *SessionStateStore) SaveLayoutAndBuffers(layout PersistedTerminalLayout, buffers map[string][]byte, maxBytesPerPane int) error {
	if s == nil || s.stateDir == "" {
		return fmt.Errorf("session state directory is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if maxBytesPerPane <= 0 {
		maxBytesPerPane = DefaultMaxPaneBufferBytes
	}

	bufDir := s.BuffersDir()
	if err := os.MkdirAll(bufDir, 0o755); err != nil {
		return err
	}

	out := clonePersistedLayout(layout)
	if out.Version <= 0 {
		out.Version = CurrentTerminalLayoutVersion
	}
	if out.SavedAt.IsZero() {
		out.SavedAt = time.Now().UTC()
	}

	referenced := make(map[string]bool)
	for si := range out.Sessions {
		for pi := range out.Sessions[si].Panes {
			pane := &out.Sessions[si].Panes[pi]
			// 安全边界：提权窗格绝不落盘滚动缓冲与命令历史，防止敏感管理员输出/命令泄露到磁盘
			if pane.Elevated {
				pane.BufferFile = ""
				pane.RecentCommands = nil
				continue
			}
			if len(pane.RecentCommands) > 0 {
				pane.RecentCommands = SanitizeWindowCommands(pane.RecentCommands, MaxWindowCommandHistory)
			}

			buf, hasEntry := buffers[pane.PaneID]
			if hasEntry {
				if len(buf) == 0 {
					pane.BufferFile = ""
					continue
				}
				trimmed := truncateVTBufferTail(StripOSC633Sequences(buf), maxBytesPerPane)
				fileName := bufferFileNameForPane(pane.PaneID)
				if err := writeBytesAtomic(filepath.Join(bufDir, fileName), trimmed); err != nil {
					return err
				}
				pane.BufferFile = fileName
				referenced[fileName] = true
				continue
			}

			// 未在本次 buffers map 中提供的新增/更新缓冲时，仅保留确实存在于 buffers/ 下的合法旧引用
			if cleanName, ok := normalizeBufferFileName(pane.BufferFile); ok {
				if info, err := os.Stat(filepath.Join(bufDir, cleanName)); err == nil && !info.IsDir() {
					pane.BufferFile = cleanName
					referenced[cleanName] = true
					continue
				}
			}
			pane.BufferFile = ""
		}
	}

	rawJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(s.LayoutPath(), rawJSON); err != nil {
		return err
	}

	// 原子写盘完成后按白名单清理过期孤儿 buf_*.vt 文件
	entries, err := os.ReadDir(bufDir)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, "buf_") && strings.HasSuffix(name, ".vt") && !referenced[name] {
				_ = os.Remove(filepath.Join(bufDir, name))
			}
		}
	}
	return nil
}

// LoadLayout 读取已持久化的终端会话布局；若布局文件尚不存在，返回零值布局与 nil 错误。
func (s *SessionStateStore) LoadLayout() (PersistedTerminalLayout, error) {
	if s == nil || s.stateDir == "" {
		return PersistedTerminalLayout{}, fmt.Errorf("session state directory is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.LayoutPath())
	if err != nil {
		if os.IsNotExist(err) {
			return PersistedTerminalLayout{}, nil
		}
		return PersistedTerminalLayout{}, err
	}
	var layout PersistedTerminalLayout
	if err := json.Unmarshal(raw, &layout); err != nil {
		return PersistedTerminalLayout{}, err
	}
	return layout, nil
}

// LoadBuffer 按缓冲文件名安全读取 buffers/ 目录下的 ANSI 滚动缓冲字节流（拒绝目录穿越路径）。
func (s *SessionStateStore) LoadBuffer(bufferFile string) ([]byte, error) {
	if s == nil || s.stateDir == "" {
		return nil, fmt.Errorf("session state directory is empty")
	}
	if strings.TrimSpace(bufferFile) == "" {
		return nil, nil
	}
	cleanName, ok := normalizeBufferFileName(bufferFile)
	if !ok {
		return nil, fmt.Errorf("invalid buffer file name: %q", bufferFile)
	}
	return os.ReadFile(filepath.Join(s.BuffersDir(), cleanName))
}

// FormatRestoredBanner 生成 Windows Terminal 风格的灰底白字会话恢复分隔条：
// "\x1b[100;37m  [label timestamp]\x1b[K\x1b[m\r\n"（label 由调用方经 i18n 传入）。
func (s *SessionStateStore) FormatRestoredBanner(savedAt time.Time, label string) []byte {
	return FormatRestoredBanner(savedAt, label)
}

// FormatRestoredBanner 生成 Windows Terminal 风格的灰底白字会话恢复分隔条：
// "\x1b[100;37m  [label timestamp]\x1b[K\x1b[m\r\n"（label 由调用方经 i18n 传入）。
func FormatRestoredBanner(savedAt time.Time, label string) []byte {
	cleanLabel := strings.TrimSpace(stripAllLinkControlChars(label))
	if cleanLabel == "" {
		cleanLabel = "Restored"
	}
	if savedAt.IsZero() {
		return []byte(fmt.Sprintf("\x1b[100;37m  [%s]\x1b[K\x1b[m\r\n", cleanLabel))
	}
	ts := savedAt.Format("2006-01-02 15:04:05")
	return []byte(fmt.Sprintf("\x1b[100;37m  [%s %s]\x1b[K\x1b[m\r\n", cleanLabel, ts))
}

// ClosedEntry 表示压入撤销关闭栈的一条已关闭会话或窗格快照。
type ClosedEntry struct {
	Kind      string // "session" | "pane"
	SessionID string
	Session   PersistedSessionSpec
	Pane      PersistedPaneSpec
	SplitAxis SplitAxis
	Buffer    []byte
	ClosedAt  time.Time
}

// ClosedHistoryStack 是线程安全的 LIFO 撤销关闭历史栈（上限 150，溢出时裁剪保留最新 100 条）。
type ClosedHistoryStack struct {
	mu      sync.Mutex
	entries []ClosedEntry
}

// NewClosedHistoryStack 创建空的线程安全撤销关闭历史栈。
func NewClosedHistoryStack() *ClosedHistoryStack {
	return &ClosedHistoryStack{}
}

// Push 将已关闭的会话或窗格深拷贝后压栈；超过 MaxClosedHistory (150) 时裁剪保留最新 100 条。
func (s *ClosedHistoryStack) Push(entry ClosedEntry) {
	if s == nil {
		return
	}
	cp := cloneClosedEntry(entry)
	if cp.ClosedAt.IsZero() {
		cp.ClosedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries = append(s.entries, cp)
	if len(s.entries) > MaxClosedHistory {
		kept := make([]ClosedEntry, TrimmedClosedHistory, MaxClosedHistory)
		copy(kept, s.entries[len(s.entries)-TrimmedClosedHistory:])
		s.entries = kept
	}
}

// Pop 弹出最近关闭的一条记录；栈空时返回 (zero, false)。
func (s *ClosedHistoryStack) Pop() (ClosedEntry, bool) {
	if s == nil {
		return ClosedEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(s.entries)
	if n == 0 {
		return ClosedEntry{}, false
	}
	top := s.entries[n-1]
	s.entries[n-1] = ClosedEntry{}
	s.entries = s.entries[:n-1]
	return top, true
}

// Len 返回当前撤销栈中保存的记录条数。
func (s *ClosedHistoryStack) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// Clear 清空撤销栈并释放全部历史缓冲引用。
func (s *ClosedHistoryStack) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = nil
}

// truncateVTBufferTail 在超过 maxBytes 时保留尾部数据，并优先对齐到首个换行边界（\n 或 \r），
// 无法找到行边界时跳过残缺 UTF-8 续字节，防止切断多字节字符或 ANSI 转义序列。
func truncateVTBufferTail(data []byte, maxBytes int) []byte {
	if maxBytes <= 0 || len(data) == 0 {
		return nil
	}
	if len(data) <= maxBytes {
		return data
	}
	tail := data[len(data)-maxBytes:]
	if nl := bytes.IndexByte(tail, '\n'); nl >= 0 && nl+1 < len(tail) {
		return tail[nl+1:]
	}
	if cr := bytes.IndexByte(tail, '\r'); cr >= 0 && cr+1 < len(tail) {
		return tail[cr+1:]
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}

func bufferFileNameForPane(paneID string) string {
	raw := strings.TrimSpace(paneID)
	if raw == "" {
		raw = "pane"
	}
	var b strings.Builder
	b.Grow(len(raw))
	mutated := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
			mutated = true
		}
	}
	safe := b.String()
	if mutated {
		h := fnv.New32a()
		_, _ = h.Write([]byte(raw))
		safe = fmt.Sprintf("%s_%08x", safe, h.Sum32())
	}
	return "buf_" + safe + ".vt"
}

func normalizeBufferFileName(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	norm = strings.TrimPrefix(norm, "buffers/")
	if norm == "" || norm == "." || norm == ".." || strings.Contains(norm, "/") || strings.Contains(norm, "..") {
		return "", false
	}
	return norm, true
}

func writeBytesAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func clonePersistedLayout(in PersistedTerminalLayout) PersistedTerminalLayout {
	out := in
	if len(in.Sessions) > 0 {
		out.Sessions = make([]PersistedSessionSpec, len(in.Sessions))
		for i, sess := range in.Sessions {
			out.Sessions[i] = clonePersistedSession(sess)
		}
	}
	return out
}

func clonePersistedSession(in PersistedSessionSpec) PersistedSessionSpec {
	out := in
	out.Root = in.Root.Clone()
	if len(in.Panes) > 0 {
		out.Panes = make([]PersistedPaneSpec, len(in.Panes))
		for i, p := range in.Panes {
			out.Panes[i] = clonePersistedPane(p)
		}
	}
	return out
}

func clonePersistedPane(in PersistedPaneSpec) PersistedPaneSpec {
	out := in
	if len(in.Args) > 0 {
		out.Args = append([]string(nil), in.Args...)
	}
	if len(in.RecentCommands) > 0 {
		out.RecentCommands = append([]string(nil), in.RecentCommands...)
	}
	return out
}

func cloneClosedEntry(in ClosedEntry) ClosedEntry {
	out := in
	out.Session = clonePersistedSession(in.Session)
	out.Pane = clonePersistedPane(in.Pane)
	if len(in.Buffer) > 0 {
		out.Buffer = append([]byte(nil), in.Buffer...)
	}
	return out
}
