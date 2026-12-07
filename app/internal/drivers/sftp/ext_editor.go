package sftpdrv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/ssh"
	"github.com/google/uuid"
)

const (
	defaultExternalEditPollInterval = 1200 * time.Millisecond
	alwaysHashThresholdBytes        = 512 * 1024
)

// ExternalEditConflict 描述回写前检测到远端文件已被他人修改的冲突详情
type ExternalEditConflict struct {
	SessionID     string    `json:"sessionId"`
	RemotePath    string    `json:"remotePath"`
	LocalPath     string    `json:"localPath"`
	ExpectedMtime time.Time `json:"expectedMtime"`
	ActualMtime   time.Time `json:"actualMtime"`
}

// ExternalEditSession 描述一条活跃的外部编辑器热同步会话快照
type ExternalEditSession struct {
	ID          string    `json:"id"`
	HostID      string    `json:"hostId"`
	RemotePath  string    `json:"remotePath"`
	LocalPath   string    `json:"localPath"`
	EditorCmd   string    `json:"editorCmd"`
	RemoteMtime time.Time `json:"remoteMtime"`
	LastSyncAt  time.Time `json:"lastSyncAt"`
	SyncCount   int       `json:"syncCount"`
	LastErr     string    `json:"lastErr,omitempty"`
	Active      bool      `json:"active"`
}

// ExternalEditorOption 描述本机探测到的可用外部编辑器选项
type ExternalEditorOption struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Found   bool   `json:"found"`
}

// RemoteFileOps defines injectable remote file I/O callbacks for testing external edit lifecycle.
type RemoteFileOps struct {
	ResolvePath func(ctx context.Context, rawPath string) (string, error)
	ReadFile    func(ctx context.Context, remotePath string) ([]byte, time.Time, error)
	StatMtime   func(ctx context.Context, remotePath string) (time.Time, error)
	WriteFile   func(ctx context.Context, remotePath string, content []byte) (time.Time, error)
}

type remoteFileOps struct {
	resolvePath func(ctx context.Context, rawPath string) (string, error)
	readFile    func(ctx context.Context, remotePath string) ([]byte, time.Time, error)
	statMtime   func(ctx context.Context, remotePath string) (time.Time, error)
	writeFile   func(ctx context.Context, remotePath string, content []byte) (time.Time, error)
}

// SetTestHooks configures isolated temp dir, poll interval, editor launcher, and remote ops factory for tests.
func (m *ExternalEditManager) SetTestHooks(
	baseTempDir string,
	pollInterval time.Duration,
	launchFn func(editorCmd, localPath string) error,
	opsFactory func(mgr *Manager, lease *sshcore.Lease) RemoteFileOps,
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if baseTempDir != "" {
		m.baseTempDir = baseTempDir
	}
	if pollInterval > 0 {
		m.pollInterval = pollInterval
	}
	if launchFn != nil {
		m.launchFn = launchFn
	}
	if opsFactory != nil {
		m.opsFactory = func(mgr *Manager, lease *sshcore.Lease) remoteFileOps {
			ext := opsFactory(mgr, lease)
			return remoteFileOps{
				resolvePath: ext.ResolvePath,
				readFile:    ext.ReadFile,
				statMtime:   ext.StatMtime,
				writeFile:   ext.WriteFile,
			}
		}
	}
}

type externalEditEntry struct {
	opMu sync.Mutex // 串行化本会话的轮询回写、强推与拉取，防止并发交错

	mu             sync.Mutex
	session        ExternalEditSession
	createdAt      time.Time
	tempDir        string
	lastLocalHash  string
	lastLocalMtime time.Time
	lastLocalSize  int64
	conflictHash   string
	preservedPath  string

	ops        remoteFileOps
	onSync     func(ExternalEditSession, error)
	onConflict func(ExternalEditConflict)

	cancel     context.CancelFunc
	stopCh     chan struct{}
	doneCh     chan struct{}
	stopOnce   sync.Once
	inCallback atomic.Bool
}

// ExternalEditManager 管理远端文件拉取到本地外部编辑器并保守热同步回写的生命周期
type ExternalEditManager struct {
	mu           sync.Mutex
	sessions     map[string]*externalEditEntry
	baseTempDir  string
	pollInterval time.Duration
	launchFn     func(editorCmd, localPath string) error
	opsFactory   func(mgr *Manager, lease *sshcore.Lease) remoteFileOps
}

// NewExternalEditManager 创建外部编辑器热同步管理器
func NewExternalEditManager() *ExternalEditManager {
	return &ExternalEditManager{
		sessions:     map[string]*externalEditEntry{},
		pollInterval: defaultExternalEditPollInterval,
		launchFn:     launchExternalEditorProcess,
		opsFactory:   defaultRemoteFileOpsFactory,
	}
}

func defaultRemoteFileOpsFactory(mgr *Manager, lease *sshcore.Lease) remoteFileOps {
	return remoteFileOps{
		resolvePath: func(ctx context.Context, rawPath string) (string, error) {
			if mgr == nil {
				return "", i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, nil)
			}
			_, home, err := mgr.Client(ctx, lease)
			if err != nil {
				return "", err
			}
			return ResolvePath(rawPath, home), nil
		},
		readFile: func(ctx context.Context, remotePath string) ([]byte, time.Time, error) {
			if mgr == nil {
				return nil, time.Time{}, i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, nil)
			}
			text, info, err := mgr.ReadTextFile(ctx, lease, remotePath, DefaultMaxEditBytes)
			if err != nil {
				return nil, time.Time{}, err
			}
			var mt time.Time
			if info != nil {
				mt = info.ModTime()
			}
			return []byte(text), mt, nil
		},
		statMtime: func(ctx context.Context, remotePath string) (time.Time, error) {
			if mgr == nil {
				return time.Time{}, i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, nil)
			}
			cli, home, err := mgr.Client(ctx, lease)
			if err != nil {
				return time.Time{}, err
			}
			st, err := cli.Stat(ResolvePath(remotePath, home))
			if err != nil {
				return time.Time{}, i18n.NewError("t_err_sftp_stat_failed", "Failed to inspect remote file", nil, err)
			}
			return st.ModTime(), nil
		},
		writeFile: func(ctx context.Context, remotePath string, content []byte) (time.Time, error) {
			if mgr == nil {
				return time.Time{}, i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, nil)
			}
			if err := mgr.WriteTextFileAtomic(ctx, lease, remotePath, string(content)); err != nil {
				return time.Time{}, err
			}
			cli, home, err := mgr.Client(ctx, lease)
			if err != nil {
				return time.Now(), nil
			}
			if st, serr := cli.Stat(ResolvePath(remotePath, home)); serr == nil {
				return st.ModTime(), nil
			}
			return time.Now(), nil
		},
	}
}

// OpenForExternalEdit 下载远端文件到隔离临时目录、启动外部编辑器并开启保守热同步轮询
func (m *ExternalEditManager) OpenForExternalEdit(
	ctx context.Context,
	mgr *Manager,
	lease *sshcore.Lease,
	hostID, remotePath, editorCmd string,
	onSync func(ExternalEditSession, error),
	onConflict func(ExternalEditConflict),
) (*ExternalEditSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(remotePath) == "" {
		return nil, i18n.NewError("t_err_ext_edit_empty_path", "Remote file path cannot be empty", nil, nil)
	}

	m.mu.Lock()
	opsFactory := m.opsFactory
	launchFn := m.launchFn
	baseTempDir := m.baseTempDir
	pollInterval := m.pollInterval
	m.mu.Unlock()

	if opsFactory == nil {
		opsFactory = defaultRemoteFileOpsFactory
	}
	if launchFn == nil {
		launchFn = launchExternalEditorProcess
	}
	if baseTempDir == "" {
		baseTempDir = appcfg.TempSubDir("agentdeck_extedit")
	}
	if pollInterval <= 0 {
		pollInterval = defaultExternalEditPollInterval
	}

	ops := opsFactory(mgr, lease)
	resolvedRemote := strings.TrimSpace(remotePath)
	if ops.resolvePath != nil {
		rp, err := ops.resolvePath(ctx, resolvedRemote)
		if err != nil {
			return nil, err
		}
		resolvedRemote = rp
	}

	if hostID == "" && lease != nil {
		hostID = lease.HostID
	}

	// 若同一主机的同一远端文件已有活跃外部编辑会话，直接复并用编辑器重新聚焦
	m.mu.Lock()
	var existing *externalEditEntry
	for _, entry := range m.sessions {
		entry.mu.Lock()
		match := entry.session.Active && entry.session.HostID == hostID && entry.session.RemotePath == resolvedRemote
		entry.mu.Unlock()
		if match {
			existing = entry
			break
		}
	}
	m.mu.Unlock()

	if existing != nil {
		existing.mu.Lock()
		localPath := existing.session.LocalPath
		cmdToRun := editorCmd
		if strings.TrimSpace(cmdToRun) == "" {
			cmdToRun = existing.session.EditorCmd
		} else {
			existing.session.EditorCmd = cmdToRun
		}
		if onSync != nil {
			existing.onSync = onSync
		}
		if onConflict != nil {
			existing.onConflict = onConflict
		}
		snap := existing.session
		existing.mu.Unlock()

		if err := launchFn(cmdToRun, localPath); err != nil {
			return nil, i18n.NewError("t_err_ext_edit_launch_failed", "Failed to launch external editor", nil, err)
		}
		return &snap, nil
	}

	content, remoteMtime, err := ops.readFile(ctx, resolvedRemote)
	if err != nil {
		return nil, err
	}

	sessionID := "ext-" + uuid.NewString()[:8]
	tempDir := filepath.Join(baseTempDir, sessionID)
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return nil, i18n.NewError("t_err_ext_edit_temp_failed", "Failed to prepare temporary edit directory", nil, err)
	}
	safeName := sanitizeExternalEditFileName(path.Base(resolvedRemote))
	localPath := filepath.Join(tempDir, safeName)
	if err := os.WriteFile(localPath, content, 0o600); err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, i18n.NewError("t_err_ext_edit_temp_failed", "Failed to write temporary edit file", nil, err)
	}

	st, err := os.Stat(localPath)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, err
	}

	if err := launchFn(editorCmd, localPath); err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, i18n.NewError("t_err_ext_edit_launch_failed", "Failed to launch external editor", nil, err)
	}

	loopCtx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	sess := ExternalEditSession{
		ID:          sessionID,
		HostID:      hostID,
		RemotePath:  resolvedRemote,
		LocalPath:   localPath,
		EditorCmd:   strings.TrimSpace(editorCmd),
		RemoteMtime: remoteMtime,
		LastSyncAt:  now,
		SyncCount:   0,
		Active:      true,
	}
	entry := &externalEditEntry{
		session:        sess,
		createdAt:      now,
		tempDir:        tempDir,
		lastLocalHash:  sha256Hex(content),
		lastLocalMtime: st.ModTime(),
		lastLocalSize:  st.Size(),
		ops:            ops,
		onSync:         onSync,
		onConflict:     onConflict,
		cancel:         cancel,
		stopCh:         make(chan struct{}),
		doneCh:         make(chan struct{}),
	}

	m.mu.Lock()
	if m.sessions == nil {
		m.sessions = map[string]*externalEditEntry{}
	}
	m.sessions[sessionID] = entry
	m.mu.Unlock()

	go m.watchLoop(loopCtx, entry, pollInterval)

	snap := sess
	return &snap, nil
}

func entryHasUnsyncedChanges(entry *externalEditEntry) bool {
	if entry == nil {
		return false
	}
	entry.mu.Lock()
	localPath := entry.session.LocalPath
	lastHash := entry.lastLocalHash
	conflictHash := entry.conflictHash
	lastErr := entry.session.LastErr
	entry.mu.Unlock()

	if strings.TrimSpace(localPath) == "" {
		return false
	}
	st, err := os.Stat(localPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		return true
	}
	if st.IsDir() {
		return true
	}
	if conflictHash != "" || strings.TrimSpace(lastErr) != "" {
		return true
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return true
	}
	return sha256Hex(data) != lastHash
}

func (m *ExternalEditManager) watchLoop(ctx context.Context, entry *externalEditEntry, pollInterval time.Duration) {
	defer func() {
		entry.opMu.Lock()
		entry.mu.Lock()
		entry.session.Active = false
		tempDir := entry.tempDir
		localPath := entry.session.LocalPath
		entry.mu.Unlock()

		if entryHasUnsyncedChanges(entry) {
			entry.mu.Lock()
			entry.preservedPath = localPath
			entry.mu.Unlock()
		} else if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
		entry.opMu.Unlock()
		close(entry.doneCh)
	}()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-entry.stopCh:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.pollOnce(ctx, entry)
		}
	}
}

func (m *ExternalEditManager) pollOnce(ctx context.Context, entry *externalEditEntry) {
	entry.opMu.Lock()
	defer entry.opMu.Unlock()

	select {
	case <-entry.stopCh:
		return
	case <-ctx.Done():
		return
	default:
	}

	entry.mu.Lock()
	if !entry.session.Active {
		entry.mu.Unlock()
		return
	}
	localPath := entry.session.LocalPath
	remotePath := entry.session.RemotePath
	lastHash := entry.lastLocalHash
	lastMtime := entry.lastLocalMtime
	lastSize := entry.lastLocalSize
	expectedMtime := entry.session.RemoteMtime
	conflictHash := entry.conflictHash
	sessionID := entry.session.ID
	onSync := entry.onSync
	onConflict := entry.onConflict
	entry.mu.Unlock()

	st, err := os.Stat(localPath)
	if err != nil {
		// 编辑器执行原子替换期间文件可能短暂不可见，等待下次轮询
		return
	}
	if st.Size() > alwaysHashThresholdBytes && st.ModTime().Equal(lastMtime) && st.Size() == lastSize {
		return
	}
	if st.Size() > DefaultMaxEditBytes {
		return
	}

	data, err := os.ReadFile(localPath)
	if err != nil {
		return
	}
	newHash := sha256Hex(data)
	if newHash == lastHash {
		entry.mu.Lock()
		entry.lastLocalMtime = st.ModTime()
		entry.lastLocalSize = st.Size()
		entry.mu.Unlock()
		return
	}
	if conflictHash != "" && newHash == conflictHash {
		return
	}

	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	actualMtime, statErr := entry.ops.statMtime(opCtx, remotePath)
	if statErr != nil {
		if ctx.Err() != nil {
			return
		}
		entry.mu.Lock()
		entry.session.LastErr = statErr.Error()
		snap := entry.session
		entry.mu.Unlock()
		invokeSyncCallback(entry, onSync, snap, statErr)
		return
	}

	// 保守冲突检测：若远端 mtime 已改变则严禁盲目覆盖，立即通知调用方处理冲突
	if !expectedMtime.IsZero() && !actualMtime.Equal(expectedMtime) {
		conflictErr := i18n.NewError("t_err_ext_edit_conflict", "Remote file was modified externally; sync paused to avoid overwriting", nil, nil)
		entry.mu.Lock()
		entry.conflictHash = newHash
		entry.session.LastErr = conflictErr.Error()
		entry.mu.Unlock()
		invokeConflictCallback(entry, onConflict, ExternalEditConflict{
			SessionID:     sessionID,
			RemotePath:    remotePath,
			LocalPath:     localPath,
			ExpectedMtime: expectedMtime,
			ActualMtime:   actualMtime,
		})
		return
	}

	newRemoteMtime, writeErr := entry.ops.writeFile(opCtx, remotePath, data)
	if writeErr != nil {
		if ctx.Err() != nil {
			return
		}
		entry.mu.Lock()
		entry.session.LastErr = writeErr.Error()
		snap := entry.session
		entry.mu.Unlock()
		invokeSyncCallback(entry, onSync, snap, writeErr)
		return
	}

	entry.mu.Lock()
	entry.lastLocalHash = newHash
	entry.lastLocalMtime = st.ModTime()
	entry.lastLocalSize = st.Size()
	entry.conflictHash = ""
	entry.session.RemoteMtime = newRemoteMtime
	entry.session.LastSyncAt = time.Now()
	entry.session.SyncCount++
	entry.session.LastErr = ""
	snap := entry.session
	entry.mu.Unlock()

	invokeSyncCallback(entry, onSync, snap, nil)
}

func invokeSyncCallback(entry *externalEditEntry, fn func(ExternalEditSession, error), snap ExternalEditSession, err error) {
	if fn == nil {
		return
	}
	entry.inCallback.Store(true)
	defer entry.inCallback.Store(false)
	fn(snap, err)
}

func invokeConflictCallback(entry *externalEditEntry, fn func(ExternalEditConflict), conflict ExternalEditConflict) {
	if fn == nil {
		return
	}
	entry.inCallback.Store(true)
	defer entry.inCallback.Store(false)
	fn(conflict)
}

// ForcePushSession 在冲突后按用户指令将本地最新版本强制原子覆写到远端
func (m *ExternalEditManager) ForcePushSession(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entry, ok := m.getEntry(sessionID)
	if !ok {
		return i18n.NewError("t_err_ext_edit_session_not_found", "External edit session not found", nil, nil)
	}

	entry.opMu.Lock()
	defer entry.opMu.Unlock()

	entry.mu.Lock()
	if !entry.session.Active {
		entry.mu.Unlock()
		return i18n.NewError("t_err_ext_edit_session_closed", "External edit session is no longer active", nil, nil)
	}
	localPath := entry.session.LocalPath
	remotePath := entry.session.RemotePath
	onSync := entry.onSync
	entry.mu.Unlock()

	data, err := os.ReadFile(localPath)
	if err != nil {
		return i18n.NewError("t_err_sftp_read_local_failed", "Failed to read local file", nil, err)
	}
	st, statErr := os.Stat(localPath)

	newRemoteMtime, err := entry.ops.writeFile(ctx, remotePath, data)
	if err != nil {
		entry.mu.Lock()
		entry.session.LastErr = err.Error()
		snap := entry.session
		entry.mu.Unlock()
		invokeSyncCallback(entry, onSync, snap, err)
		return err
	}

	entry.mu.Lock()
	entry.lastLocalHash = sha256Hex(data)
	if statErr == nil {
		entry.lastLocalMtime = st.ModTime()
		entry.lastLocalSize = st.Size()
	}
	entry.conflictHash = ""
	entry.session.RemoteMtime = newRemoteMtime
	entry.session.LastSyncAt = time.Now()
	entry.session.SyncCount++
	entry.session.LastErr = ""
	snap := entry.session
	entry.mu.Unlock()

	invokeSyncCallback(entry, onSync, snap, nil)
	return nil
}

// PullRemoteSession 在冲突后按用户指令拉取远端最新版本覆盖本地临时文件
func (m *ExternalEditManager) PullRemoteSession(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entry, ok := m.getEntry(sessionID)
	if !ok {
		return i18n.NewError("t_err_ext_edit_session_not_found", "External edit session not found", nil, nil)
	}

	entry.opMu.Lock()
	defer entry.opMu.Unlock()

	entry.mu.Lock()
	if !entry.session.Active {
		entry.mu.Unlock()
		return i18n.NewError("t_err_ext_edit_session_closed", "External edit session is no longer active", nil, nil)
	}
	localPath := entry.session.LocalPath
	remotePath := entry.session.RemotePath
	onSync := entry.onSync
	entry.mu.Unlock()

	data, newRemoteMtime, err := entry.ops.readFile(ctx, remotePath)
	if err != nil {
		entry.mu.Lock()
		entry.session.LastErr = err.Error()
		snap := entry.session
		entry.mu.Unlock()
		invokeSyncCallback(entry, onSync, snap, err)
		return err
	}
	if err := os.WriteFile(localPath, data, 0o600); err != nil {
		return i18n.NewError("t_err_ext_edit_temp_failed", "Failed to write temporary edit file", nil, err)
	}
	st, statErr := os.Stat(localPath)

	entry.mu.Lock()
	entry.lastLocalHash = sha256Hex(data)
	if statErr == nil {
		entry.lastLocalMtime = st.ModTime()
		entry.lastLocalSize = st.Size()
	}
	entry.conflictHash = ""
	entry.session.RemoteMtime = newRemoteMtime
	entry.session.LastSyncAt = time.Now()
	entry.session.LastErr = ""
	snap := entry.session
	entry.mu.Unlock()

	invokeSyncCallback(entry, onSync, snap, nil)
	return nil
}

// StopSession 停止指定外部编辑会话；已同步会话清理临时目录，含未同步改动时保留本地副本防止丢失
func (m *ExternalEditManager) StopSession(sessionID string) {
	_, _ = m.StopSessionPreserved(sessionID)
}

// StopSessionPreserved 停止指定外部编辑会话；若存在未同步的本地改动则保留本地文件并返回 (preservedPath, true)
func (m *ExternalEditManager) StopSessionPreserved(sessionID string) (preservedPath string, ok bool) {
	m.mu.Lock()
	entry, exists := m.sessions[sessionID]
	if exists {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	if !exists || entry == nil {
		return "", false
	}
	preserved := stopEntry(entry)
	return preserved, preserved != ""
}

// StopAll 停止所有活跃外部编辑会话；已同步会话清理临时目录，含未同步改动时保留本地副本
func (m *ExternalEditManager) StopAll() {
	_ = m.StopAllPreserved()
}

// StopAllPreserved 停止所有活跃外部编辑会话，并返回全部因含未同步本地改动而保留的本地文件路径列表
func (m *ExternalEditManager) StopAllPreserved() []string {
	m.mu.Lock()
	all := make([]*externalEditEntry, 0, len(m.sessions))
	for _, entry := range m.sessions {
		all = append(all, entry)
	}
	m.sessions = map[string]*externalEditEntry{}
	m.mu.Unlock()

	var preserved []string
	for _, entry := range all {
		if p := stopEntry(entry); p != "" {
			preserved = append(preserved, p)
		}
	}
	sort.Strings(preserved)
	return preserved
}

func stopEntry(entry *externalEditEntry) string {
	entry.mu.Lock()
	entry.session.Active = false
	localPath := entry.session.LocalPath
	entry.mu.Unlock()

	entry.stopOnce.Do(func() {
		if entry.cancel != nil {
			entry.cancel()
		}
		close(entry.stopCh)
	})

	// 若不是在轮询回调栈内调用，等待轮询协程完成收尾（干净已同步则删临时目录，存在未同步改动则保留本地副本）
	if !entry.inCallback.Load() {
		<-entry.doneCh
		entry.mu.Lock()
		preserved := entry.preservedPath
		entry.mu.Unlock()
		return preserved
	}
	if entryHasUnsyncedChanges(entry) {
		entry.mu.Lock()
		entry.preservedPath = localPath
		entry.mu.Unlock()
		return localPath
	}
	return ""
}

// ListSessions 返回全部当前外部编辑会话快照（按最新创建倒序）
func (m *ExternalEditManager) ListSessions() []ExternalEditSession {
	m.mu.Lock()
	entries := make([]*externalEditEntry, 0, len(m.sessions))
	for _, entry := range m.sessions {
		entries = append(entries, entry)
	}
	m.mu.Unlock()

	type item struct {
		sess      ExternalEditSession
		createdAt time.Time
	}
	list := make([]item, 0, len(entries))
	for _, e := range entries {
		e.mu.Lock()
		list = append(list, item{sess: e.session, createdAt: e.createdAt})
		e.mu.Unlock()
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].createdAt.Equal(list[j].createdAt) {
			return list[i].createdAt.After(list[j].createdAt)
		}
		return list[i].sess.ID < list[j].sess.ID
	})

	out := make([]ExternalEditSession, len(list))
	for i, it := range list {
		out[i] = it.sess
	}
	return out
}

func (m *ExternalEditManager) getEntry(sessionID string) (*externalEditEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.sessions[sessionID]
	return e, ok
}

// DetectAvailableExternalEditors 快速探测本机已安装的 VS Code / Cursor / Notepad++ 与系统默认选项
func DetectAvailableExternalEditors() []ExternalEditorOption {
	var options []ExternalEditorOption

	if cmd := detectVSCodeCommand(); cmd != "" {
		options = append(options, ExternalEditorOption{
			ID:      "code",
			Name:    "VS Code",
			Command: cmd,
			Found:   true,
		})
	}
	if cmd := detectCursorCommand(); cmd != "" {
		options = append(options, ExternalEditorOption{
			ID:      "cursor",
			Name:    "Cursor",
			Command: cmd,
			Found:   true,
		})
	}
	if cmd := detectNotepadPlusPlusCommand(); cmd != "" {
		options = append(options, ExternalEditorOption{
			ID:      "notepad++",
			Name:    "Notepad++",
			Command: cmd,
			Found:   true,
		})
	}
	options = append(options, ExternalEditorOption{
		ID:      "system",
		Name:    "System Default",
		Command: "",
		Found:   true,
	})
	return options
}

func detectVSCodeCommand() string {
	switch runtime.GOOS {
	case "windows":
		candidates := windowsEditorCandidates(
			filepath.Join("Programs", "Microsoft VS Code", "Code.exe"),
			filepath.Join("Microsoft VS Code", "Code.exe"),
		)
		if p := firstExistingFile(candidates); p != "" {
			return p
		}
		if lp, err := exec.LookPath("code"); err == nil {
			if gui := resolveWindowsWrapperToGUI(lp, "Code.exe"); gui != "" {
				return gui
			}
			return lp
		}
	case "darwin":
		if p := firstExistingFile([]string{
			"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code",
		}); p != "" {
			return p
		}
		if lp, err := exec.LookPath("code"); err == nil {
			return lp
		}
	default:
		if lp, err := exec.LookPath("code"); err == nil {
			return lp
		}
		if p := firstExistingFile([]string{"/usr/bin/code", "/snap/bin/code"}); p != "" {
			return p
		}
	}
	return ""
}

func detectCursorCommand() string {
	switch runtime.GOOS {
	case "windows":
		candidates := windowsEditorCandidates(
			filepath.Join("Programs", "cursor", "Cursor.exe"),
			filepath.Join("cursor", "Cursor.exe"),
		)
		if p := firstExistingFile(candidates); p != "" {
			return p
		}
		if lp, err := exec.LookPath("cursor"); err == nil {
			if gui := resolveWindowsWrapperToGUI(lp, "Cursor.exe"); gui != "" {
				return gui
			}
			return lp
		}
	case "darwin":
		if p := firstExistingFile([]string{
			"/Applications/Cursor.app/Contents/Resources/app/bin/cursor",
		}); p != "" {
			return p
		}
		if lp, err := exec.LookPath("cursor"); err == nil {
			return lp
		}
	default:
		if lp, err := exec.LookPath("cursor"); err == nil {
			return lp
		}
		if p := firstExistingFile([]string{"/usr/bin/cursor"}); p != "" {
			return p
		}
	}
	return ""
}

func detectNotepadPlusPlusCommand() string {
	switch runtime.GOOS {
	case "windows":
		var candidates []string
		for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
				candidates = append(candidates, filepath.Join(base, "Notepad++", "notepad++.exe"))
			}
		}
		if p := firstExistingFile(candidates); p != "" {
			return p
		}
		if lp, err := exec.LookPath("notepad++"); err == nil {
			return lp
		}
	default:
		if lp, err := exec.LookPath("notepad++"); err == nil {
			return lp
		}
	}
	return ""
}

func windowsEditorCandidates(localAppDataRel, programFilesRel string) []string {
	var out []string
	if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" && localAppDataRel != "" {
		out = append(out, filepath.Join(lad, localAppDataRel))
	}
	for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if pf := strings.TrimSpace(os.Getenv(envName)); pf != "" && programFilesRel != "" {
			out = append(out, filepath.Join(pf, programFilesRel))
		}
	}
	return out
}

// resolveWindowsWrapperToGUI 将 bin/code.cmd 或 resources/app/bin/cursor.cmd 解析为同安装目录的 GUI .exe 以避免黑框闪烁
func resolveWindowsWrapperToGUI(wrapperPath, exeName string) string {
	low := strings.ToLower(wrapperPath)
	if !strings.HasSuffix(low, ".cmd") && !strings.HasSuffix(low, ".bat") {
		return ""
	}
	dir := filepath.Dir(wrapperPath)
	for i := 0; i < 4; i++ {
		cand := filepath.Join(dir, exeName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func firstExistingFile(paths []string) string {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// launchExternalEditorProcess 启动用户指定或系统默认的外部编辑器（Windows 优先直启 GUI 可执行文件实现零黑框）
func launchExternalEditorProcess(editorCmd, localPath string) error {
	trimmed := strings.TrimSpace(editorCmd)
	trimmed = strings.Trim(trimmed, `"'`)

	var cmd *exec.Cmd
	if trimmed == "" || strings.EqualFold(trimmed, "system") {
		switch runtime.GOOS {
		case "windows":
			// explorer.exe 为 GUI 子系统程序，直接按文件关联打开且不闪控制台黑框
			cmd = exec.Command("explorer.exe", localPath)
		case "darwin":
			cmd = exec.Command("open", localPath)
		default:
			cmd = exec.Command("xdg-open", localPath)
		}
	} else {
		bin, extraArgs := resolveEditorCommand(trimmed)
		args := append(extraArgs, localPath)
		cmd = exec.Command(bin, args...)
	}

	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func resolveEditorCommand(raw string) (string, []string) {
	lower := strings.ToLower(raw)
	switch lower {
	case "code":
		if p := detectVSCodeCommand(); p != "" {
			return p, nil
		}
	case "cursor":
		if p := detectCursorCommand(); p != "" {
			return p, nil
		}
	case "notepad++":
		if p := detectNotepadPlusPlusCommand(); p != "" {
			return p, nil
		}
	}

	// 若整个字符串本身就是存在的本地可执行路径（如含空格的 Program Files 路径），直接作为可执行文件
	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		if runtime.GOOS == "windows" {
			if gui := resolveWindowsWrapperToGUI(raw, "Code.exe"); gui != "" {
				return gui, nil
			}
			if gui := resolveWindowsWrapperToGUI(raw, "Cursor.exe"); gui != "" {
				return gui, nil
			}
		}
		return raw, nil
	}

	parts := splitCommandArgs(raw)
	if len(parts) == 0 {
		return raw, nil
	}
	bin := parts[0]
	args := parts[1:]
	if runtime.GOOS == "windows" {
		if lp, err := exec.LookPath(bin); err == nil {
			if gui := resolveWindowsWrapperToGUI(lp, "Code.exe"); gui != "" {
				return gui, args
			}
			if gui := resolveWindowsWrapperToGUI(lp, "Cursor.exe"); gui != "" {
				return gui, args
			}
			bin = lp
		}
	}
	return bin, args
}

// splitCommandArgs 解析带双引号/单引号包裹的自定义编辑器命令行
func splitCommandArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range raw {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case unicode.IsSpace(r):
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// sanitizeExternalEditFileName 清洗远端文件名为跨平台安全文件名并保留原始后缀以维持编辑器语法高亮
func sanitizeExternalEditFileName(base string) string {
	clean := strings.TrimSpace(base)
	if clean == "" || clean == "." || clean == ".." || clean == "/" {
		return "remote_file.txt"
	}
	var sb strings.Builder
	for _, r := range clean {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			sb.WriteByte('_')
		default:
			sb.WriteRune(r)
		}
	}
	// 保留隐藏文件的前导点（如 .env），仅移除尾部点与空白以兼容 Windows 命名规范
	res := strings.TrimRight(strings.TrimSpace(sb.String()), ". ")
	if res == "" || res == "." || res == ".." {
		return "remote_file.txt"
	}
	// 防止过长文件名触发路径上限，按 UTF-8 字符安全裁剪主干并保留后缀
	if len(res) > 96 {
		stem, ext := splitFileNameStemExt(res)
		if len(ext) > 16 {
			ext = truncateUTF8Bytes(ext, 16)
		}
		maxStem := 96 - len(ext)
		if maxStem < 8 {
			maxStem = 8
		}
		if len(stem) > maxStem {
			stem = truncateUTF8Bytes(stem, maxStem)
		}
		res = stem + ext
	}
	return res
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	limit := maxBytes
	for limit > 0 && (s[limit]&0xC0) == 0x80 {
		limit--
	}
	return s[:limit]
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// IsExternalEditConflict 判断错误是否为外部编辑冲突提示
func IsExternalEditConflict(err error) bool {
	if err == nil {
		return false
	}
	var le *i18n.LocalizedError
	if errors.As(err, &le) {
		return le.Code == "t_err_ext_edit_conflict"
	}
	return fmt.Sprint(err) != "" && strings.Contains(err.Error(), "modified externally")
}
