package sftpdrv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/pkg/sftp"
)

const (
	DefaultMaxEditBytes = 2 * 1024 * 1024 // 2 MB 远程直编保护上限

	clientHealthTTL            = 3 * time.Second
	maxSFTPPipelineConcurrency = 64
	maxSymlinkStatWorkers      = 16
)

// Entry 表示远端 SFTP 目录中的一条文件或文件夹记录
type Entry struct {
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	IsDir     bool        `json:"isDir"`
	IsSymlink bool        `json:"isSymlink"`
	Size      int64       `json:"size"`
	Mode      fs.FileMode `json:"mode"`
	ModTime   time.Time   `json:"modTime"`
}

type cachedClient struct {
	lease            *sshcore.Lease
	client           *sftp.Client
	home             string
	lastVerifiedNano atomic.Int64
}

// Manager 复用 sshcore.Lease 维护按主机缓存的 SFTP 客户端，并提供原子文件操作
type Manager struct {
	mu      sync.Mutex
	clients map[string]*cachedClient
}

// NewManager 创建 SFTP 客户端管理器
func NewManager() *Manager {
	return &Manager{
		clients: map[string]*cachedClient{},
	}
}

// Client 获取或建立目标主机的 SFTP 会话（自动等待 PrimarySessionGate 避免吞掉终端 MOTD，
// 开启 64 并发读写流水线，并将轻量探活移出全局锁避免跨主机阻塞）
func (m *Manager) Client(ctx context.Context, lease *sshcore.Lease) (*sftp.Client, string, error) {
	if lease == nil || lease.IsClosed() {
		return nil, "", i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}

	var stale *cachedClient
	m.mu.Lock()
	cc, ok := m.clients[lease.HostID]
	if ok {
		if cc.lease == lease && !lease.IsClosed() {
			lastNS := cc.lastVerifiedNano.Load()
			if lastNS > 0 && time.Since(time.Unix(0, lastNS)) < clientHealthTTL {
				cli, home := cc.client, cc.home
				m.mu.Unlock()
				return cli, home, nil
			}
			// 超过 TTL 后在锁外执行 Getwd 探活，严禁持全局锁发网络 RTT
			cli, home := cc.client, cc.home
			m.mu.Unlock()
			if _, err := cli.Getwd(); err == nil {
				cc.lastVerifiedNano.Store(time.Now().UnixNano())
				return cli, home, nil
			}
			m.mu.Lock()
			if cur, still := m.clients[lease.HostID]; still && cur == cc {
				delete(m.clients, lease.HostID)
			}
			m.mu.Unlock()
			_ = cli.Close()
		} else {
			stale = cc
			delete(m.clients, lease.HostID)
			m.mu.Unlock()
		}
	} else {
		m.mu.Unlock()
	}
	if stale != nil && stale.client != nil {
		_ = stale.client.Close()
	}

	lease.WaitPrimarySession(ctx)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}

	cli, err := sftp.NewClient(
		lease.Client,
		sftp.MaxPacketChecked(32768),
		sftp.UseConcurrentReads(true),
		sftp.UseConcurrentWrites(true),
		sftp.MaxConcurrentRequestsPerFile(maxSFTPPipelineConcurrency),
	)
	if err != nil {
		return nil, "", i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, err)
	}
	home, err := cli.Getwd()
	if err != nil || strings.TrimSpace(home) == "" {
		home = "/"
	}

	nextCC := &cachedClient{lease: lease, client: cli, home: home}
	nextCC.lastVerifiedNano.Store(time.Now().UnixNano())

	var replaced *cachedClient
	m.mu.Lock()
	if old, exists := m.clients[lease.HostID]; exists {
		if old.lease == lease && !lease.IsClosed() && old.lastVerifiedNano.Load() > 0 &&
			time.Since(time.Unix(0, old.lastVerifiedNano.Load())) < clientHealthTTL {
			// 另一协程已并发建立同一 lease 的健康会话，直接复用并释放多余会话
			existingCli, existingHome := old.client, old.home
			m.mu.Unlock()
			_ = cli.Close()
			return existingCli, existingHome, nil
		}
		replaced = old
	}
	m.clients[lease.HostID] = nextCC
	m.mu.Unlock()

	if replaced != nil && replaced.client != nil {
		_ = replaced.client.Close()
	}
	return cli, home, nil
}

// CloseHost 关闭指定主机的 SFTP 缓存连接
func (m *Manager) CloseHost(hostID string) {
	m.mu.Lock()
	cc := m.clients[hostID]
	delete(m.clients, hostID)
	m.mu.Unlock()
	if cc != nil && cc.client != nil {
		_ = cc.client.Close()
	}
}

// CloseAll 关闭全部 SFTP 缓存连接
func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*cachedClient, 0, len(m.clients))
	for _, cc := range m.clients {
		all = append(all, cc)
	}
	m.clients = map[string]*cachedClient{}
	m.mu.Unlock()
	for _, cc := range all {
		if cc != nil && cc.client != nil {
			_ = cc.client.Close()
		}
	}
}

// ResolvePath 将空路径、~ 或相对路径规范化为远端绝对 POSIX 路径。
// 严禁对以 "/" 或 "~/" 开头的合法 POSIX 路径执行 TrimSpace，以免破坏含尾空格的 Linux 文件名（#21）。
func ResolvePath(raw, home string) string {
	if home == "" {
		home = "/"
	}
	if raw == "" {
		return path.Clean(home)
	}
	if strings.HasPrefix(raw, "/") {
		return path.Clean(raw)
	}
	if strings.HasPrefix(raw, "~/") {
		return path.Clean(path.Join(home, strings.TrimPrefix(raw, "~/")))
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "~" {
		return path.Clean(home)
	}
	return path.Clean(path.Join(home, raw))
}

func isRemoteNotExistErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
		return true
	}
	var se *sftp.StatusError
	if errors.As(err, &se) && se.FxCode() == sftp.ErrSSHFxNoSuchFile {
		return true
	}
	return false
}

// ListDir 列出远端目录内容（目录优先，按名称不区分大小写排序；对符号链接并发 Stat 解析目录属性）
func (m *Manager) ListDir(ctx context.Context, lease *sshcore.Lease, dir string) (string, []Entry, error) {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return "", nil, err
	}
	target := ResolvePath(dir, home)
	infos, err := cli.ReadDir(target)
	if err != nil {
		return target, nil, i18n.NewError("t_err_sftp_read_dir_failed", "Failed to read remote directory {path}", i18n.Args{"path": target}, err)
	}
	entries := make([]Entry, 0, len(infos))
	var symIndices []int
	for _, info := range infos {
		name := info.Name()
		if name == "." || name == ".." {
			continue
		}
		full := path.Join(target, name)
		isSym := info.Mode()&fs.ModeSymlink != 0
		isDir := info.IsDir()
		if isSym && !isDir {
			symIndices = append(symIndices, len(entries))
		}
		entries = append(entries, Entry{
			Name:      name,
			Path:      full,
			IsDir:     isDir,
			IsSymlink: isSym,
			Size:      info.Size(),
			Mode:      info.Mode(),
			ModTime:   info.ModTime(),
		})
	}
	if len(symIndices) == 1 {
		idx := symIndices[0]
		if st, serr := cli.Stat(entries[idx].Path); serr == nil && st.IsDir() {
			entries[idx].IsDir = true
		}
	} else if len(symIndices) > 1 {
		workers := len(symIndices)
		if workers > maxSymlinkStatWorkers {
			workers = maxSymlinkStatWorkers
		}
		var cursor atomic.Int64
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for {
					if ctx.Err() != nil {
						return
					}
					pos := int(cursor.Add(1) - 1)
					if pos >= len(symIndices) {
						return
					}
					idx := symIndices[pos]
					if st, serr := cli.Stat(entries[idx].Path); serr == nil && st.IsDir() {
						entries[idx].IsDir = true
					}
				}
			}()
		}
		wg.Wait()
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return target, entries, nil
}

// ReadRawBytes 读取远端文件的原始字节切片（带大小保护），不破坏原始编码。
func (m *Manager) ReadRawBytes(ctx context.Context, lease *sshcore.Lease, remotePath string, maxBytes int64) ([]byte, fs.FileInfo, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxEditBytes
	}
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return nil, nil, err
	}
	target := ResolvePath(remotePath, home)
	info, err := cli.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, os.ErrNotExist
		}
		return nil, nil, i18n.NewError("t_err_sftp_stat_failed", "Failed to inspect remote file", nil, err)
	}
	if info.IsDir() {
		return nil, info, i18n.NewError("t_err_sftp_is_directory", "{path} is a directory, not a file", i18n.Args{"path": target}, nil)
	}
	if info.Size() > maxBytes {
		return nil, info, i18n.NewError("t_err_sftp_file_too_large", "File is too large ({size} bytes; online edit limit is {limit} bytes). Download it locally to edit.", i18n.Args{"size": info.Size(), "limit": maxBytes}, nil)
	}
	f, err := cli.Open(target)
	if err != nil {
		return nil, info, i18n.NewError("t_err_sftp_open_failed", "Failed to open remote file", nil, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, info, i18n.NewError("t_err_sftp_read_failed", "Failed to read remote file content", nil, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, info, i18n.NewError("t_err_sftp_content_too_large", "File content exceeds the online edit size limit", nil, nil)
	}
	return data, info, nil
}

// ReadTextFile 读取远端小文本文件（限制 maxBytes 避免大文件打爆内存）
func (m *Manager) ReadTextFile(ctx context.Context, lease *sshcore.Lease, remotePath string, maxBytes int64) (string, fs.FileInfo, error) {
	data, info, err := m.ReadRawBytes(ctx, lease, remotePath, maxBytes)
	if err != nil {
		return "", info, err
	}
	return string(data), info, nil
}

// WriteBytesAtomic 使用同目录临时文件 + PosixRename 原子写入原始字节，保留原文件权限；
// 当目标文件已存在且无法创建同目录临时文件时，严禁降级直接截断原文件。
func (m *Manager) WriteBytesAtomic(ctx context.Context, lease *sshcore.Lease, remotePath string, data []byte) (fs.FileInfo, error) {
	return m.writeBytes(ctx, lease, remotePath, data, false)
}

// CreateBytesAtomic refuses to replace a file that appeared during a restore.
func (m *Manager) CreateBytesAtomic(ctx context.Context, lease *sshcore.Lease, remotePath string, data []byte) (fs.FileInfo, error) {
	return m.writeBytes(ctx, lease, remotePath, data, true)
}

func (m *Manager) writeBytes(ctx context.Context, lease *sshcore.Lease, remotePath string, data []byte, createOnly bool) (fs.FileInfo, error) {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return nil, err
	}
	target := ResolvePath(remotePath, home)
	parent := path.Dir(target)
	if parent != "" && parent != "/" && parent != "." {
		_ = cli.MkdirAll(parent)
	}

	var origMode fs.FileMode = 0o644
	hasOrig := false
	targetDefinitelyMissing := false
	if st, serr := cli.Stat(target); serr == nil {
		if createOnly {
			return nil, os.ErrExist
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("not a regular file: %s", target)
		}
		origMode = st.Mode().Perm()
		hasOrig = true
	} else if isRemoteNotExistErr(serr) {
		targetDefinitelyMissing = true
	} else {
		// 权限错误、网络超时、服务端异常绝不能误判为“目标不存在”（#5）。
		return nil, i18n.NewError("t_err_sftp_stat_failed", "Failed to inspect remote file", nil, serr)
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmpPath := path.Join(parent, fmt.Sprintf(".agentdeck_tmp_%s_%s", path.Base(target), hex.EncodeToString(rnd[:])))

	tf, err := cli.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		// 仅当目标确凿不存在时才允许直接排他创建（O_EXCL），杜绝 TOCTOU 或 Stat 异常截断已有文件（#5）。
		if !targetDefinitelyMissing {
			return nil, i18n.NewError("t_err_sftp_write_tmp_failed", "Failed to create remote temporary file for atomic write", nil, err)
		}
		f, oerr := cli.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if oerr != nil {
			return nil, i18n.NewError("t_err_sftp_write_failed", "Failed to write remote file", nil, oerr)
		}
		if _, werr := f.Write(data); werr != nil {
			_ = f.Close()
			_ = cli.Remove(target)
			return nil, werr
		}
		if cerr := f.Close(); cerr != nil {
			_ = cli.Remove(target)
			return nil, cerr
		}
		st, _ := cli.Stat(target)
		return st, nil
	}
	if _, err := tf.Write(data); err != nil {
		_ = tf.Close()
		_ = cli.Remove(tmpPath)
		return nil, i18n.NewError("t_err_sftp_write_tmp_failed", "Failed to write remote temporary file", nil, err)
	}
	if err := tf.Close(); err != nil {
		_ = cli.Remove(tmpPath)
		return nil, i18n.NewError("t_err_sftp_flush_tmp_failed", "Failed to flush remote temporary file", nil, err)
	}
	if ctx.Err() != nil {
		_ = cli.Remove(tmpPath)
		return nil, ctx.Err()
	}
	if hasOrig {
		if err := cli.Chmod(tmpPath, origMode); err != nil {
			_ = cli.Remove(tmpPath)
			return nil, fmt.Errorf("preserve permissions for %s: %w", target, err)
		}
		if err := safeReplaceRemoteFile(cli, tmpPath, target, true); err != nil {
			return nil, err
		}
	} else {
		// SFTP v3 RENAME requires a free destination. PosixRename would replace it.
		if err := cli.Rename(tmpPath, target); err != nil {
			_ = cli.Remove(tmpPath)
			return nil, err
		}
	}
	st, _ := cli.Stat(target)
	return st, nil
}

// WriteTextFileAtomic 使用同目录临时文件 + PosixRename 原子覆盖远端文件，保持原文件权限不丢失
func (m *Manager) WriteTextFileAtomic(ctx context.Context, lease *sshcore.Lease, remotePath, content string) error {
	_, err := m.WriteBytesAtomic(ctx, lease, remotePath, []byte(content))
	return err
}

// Mkdir 创建远端目录
func (m *Manager) Mkdir(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	return cli.MkdirAll(ResolvePath(remotePath, home))
}

// CreateEmptyFile 在远端创建空文件（若已存在则不覆盖）
func (m *Manager) CreateEmptyFile(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	target := ResolvePath(remotePath, home)
	if _, serr := cli.Stat(target); serr == nil {
		return fmt.Errorf("remote file already exists: %s", target)
	}
	f, err := cli.Create(target)
	if err != nil {
		return err
	}
	return f.Close()
}

// ParsePOSIXOctalMode 将 3~4 位八进制权限字符串（如 755 / 0644 / 1777 / 2755 / 4755）转换为保留特殊位的 Go fs.FileMode
func ParsePOSIXOctalMode(raw string) (fs.FileMode, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("empty octal mode")
	}
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil || v > 0o7777 {
		return 0, fmt.Errorf("invalid POSIX octal mode %q", raw)
	}
	m := fs.FileMode(v & 0o777)
	if v&0o4000 != 0 {
		m |= fs.ModeSetuid
	}
	if v&0o2000 != 0 {
		m |= fs.ModeSetgid
	}
	if v&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m, nil
}

// FormatPOSIXOctalMode 将 Go fs.FileMode 格式化为八进制字符串（存在 setuid/setgid/sticky 时输出 4 位如 1777）
func FormatPOSIXOctalMode(mode fs.FileMode) string {
	var special uint32
	if mode&fs.ModeSetuid != 0 || uint32(mode)&0o4000 != 0 {
		special |= 4
	}
	if mode&fs.ModeSetgid != 0 || uint32(mode)&0o2000 != 0 {
		special |= 2
	}
	if mode&fs.ModeSticky != 0 || uint32(mode)&0o1000 != 0 {
		special |= 1
	}
	perm := uint32(mode.Perm())
	if special > 0 {
		return fmt.Sprintf("%o%03o", special, perm)
	}
	return fmt.Sprintf("%03o", perm)
}

// Chmod 修改远端文件或目录 POSIX 权限位（完整保留 setuid / setgid / sticky 特殊位与 rwx 位）
func (m *Manager) Chmod(ctx context.Context, lease *sshcore.Lease, remotePath string, mode fs.FileMode) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	const posixSpecialMask = fs.FileMode(0o7000)
	cleanMode := mode & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky | posixSpecialMask)
	return cli.Chmod(ResolvePath(remotePath, home), cleanMode)
}

// Rename 重命名或移动远端路径（防静默覆盖：目标路径已存在时明确拒绝并返回 os.ErrExist）
func (m *Manager) Rename(ctx context.Context, lease *sshcore.Lease, oldPath, newPath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	o := ResolvePath(oldPath, home)
	n := ResolvePath(newPath, home)
	if o == n {
		return nil
	}
	if _, serr := cli.Lstat(n); serr == nil {
		return fmt.Errorf("destination path already exists: %s: %w", n, os.ErrExist)
	}
	return cli.Rename(o, n)
}

// Remove 删除远端文件或递归删除非空目录（禁止删除根目录 /）
func (m *Manager) Remove(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	target := ResolvePath(remotePath, home)
	if target == "/" || target == "" || target == "." {
		return i18n.NewError("t_err_sftp_forbid_delete_root", "Safety protection: deleting remote root directory is forbidden", nil, nil)
	}
	info, err := cli.Lstat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return cli.Remove(target)
	}
	return removeDirRecursive(cli, target)
}

func removeDirRecursive(cli *sftp.Client, dir string) error {
	entries, err := cli.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, info := range entries {
		name := info.Name()
		if name == "." || name == ".." {
			continue
		}
		child := path.Join(dir, name)
		if info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
			if err := removeDirRecursive(cli, child); err != nil {
				return err
			}
		} else {
			if err := cli.Remove(child); err != nil {
				return err
			}
		}
	}
	return cli.RemoveDirectory(dir)
}
