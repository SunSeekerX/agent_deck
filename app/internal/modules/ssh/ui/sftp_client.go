package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/pkg/sftp"
)

const sftpDefaultMaxEditBytes = 2 * 1024 * 1024 // 2 MB 远程直编保护上限

// Entry 表示远端 SFTP 目录中的一条文件或文件夹记录
type sftpEntry struct {
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	IsDir     bool        `json:"isDir"`
	IsSymlink bool        `json:"isSymlink"`
	Size      int64       `json:"size"`
	Mode      fs.FileMode `json:"mode"`
	ModTime   time.Time   `json:"modTime"`
}

type cachedClient struct {
	lease  *sshcore.Lease
	client *sftp.Client
	home   string
}

// Manager 复用 sshcore.Lease 维护按主机缓存的 SFTP 客户端，并提供原子文件操作
type sftpManager struct {
	mu      sync.Mutex
	clients map[string]*cachedClient
}

// NewManager 创建 SFTP 客户端管理器
func sftpNewManager() *sftpManager {
	return &sftpManager{
		clients: map[string]*cachedClient{},
	}
}

// Client 获取或建立目标主机的 SFTP 会话（自动等待 PrimarySessionGate 避免吞掉终端 MOTD）
func (m *sftpManager) Client(ctx context.Context, lease *sshcore.Lease) (*sftp.Client, string, error) {
	if lease == nil || lease.IsClosed() {
		return nil, "", i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}

	m.mu.Lock()
	if cc, ok := m.clients[lease.HostID]; ok && cc.lease == lease && !lease.IsClosed() {
		// 轻量探活，若通道已断开则重建
		if _, err := cc.client.Getwd(); err == nil {
			cli, home := cc.client, cc.home
			m.mu.Unlock()
			return cli, home, nil
		}
		_ = cc.client.Close()
		delete(m.clients, lease.HostID)
	}
	m.mu.Unlock()

	lease.WaitPrimarySession(ctx)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}

	cli, err := sftp.NewClient(lease.Client, sftp.MaxPacketChecked(32768))
	if err != nil {
		return nil, "", i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, err)
	}
	home, err := cli.Getwd()
	if err != nil || strings.TrimSpace(home) == "" {
		home = "/"
	}

	m.mu.Lock()
	if old, ok := m.clients[lease.HostID]; ok {
		_ = old.client.Close()
	}
	m.clients[lease.HostID] = &cachedClient{lease: lease, client: cli, home: home}
	m.mu.Unlock()
	return cli, home, nil
}

// CloseHost 关闭指定主机的 SFTP 缓存连接
func (m *sftpManager) CloseHost(hostID string) {
	m.mu.Lock()
	cc := m.clients[hostID]
	delete(m.clients, hostID)
	m.mu.Unlock()
	if cc != nil && cc.client != nil {
		_ = cc.client.Close()
	}
}

// CloseAll 关闭全部 SFTP 缓存连接
func (m *sftpManager) CloseAll() {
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

// ResolvePath 将空路径、~ 或相对路径规范化为远端绝对 POSIX 路径
func sftpResolvePath(raw, home string) string {
	p := strings.TrimSpace(raw)
	if home == "" {
		home = "/"
	}
	switch {
	case p == "" || p == "~":
		return path.Clean(home)
	case strings.HasPrefix(p, "~/"):
		return path.Clean(path.Join(home, strings.TrimPrefix(p, "~/")))
	case strings.HasPrefix(p, "/"):
		return path.Clean(p)
	default:
		return path.Clean(path.Join(home, p))
	}
}

// ListDir 列出远端目录内容（目录优先，按名称不区分大小写排序）
func (m *sftpManager) ListDir(ctx context.Context, lease *sshcore.Lease, dir string) (string, []sftpEntry, error) {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return "", nil, err
	}
	target := sftpResolvePath(dir, home)
	infos, err := cli.ReadDir(target)
	if err != nil {
		return target, nil, i18n.NewError("t_err_sftp_read_dir_failed", "Failed to read remote directory {path}", i18n.Args{"path": target}, err)
	}
	entries := make([]sftpEntry, 0, len(infos))
	for _, info := range infos {
		name := info.Name()
		if name == "." || name == ".." {
			continue
		}
		full := path.Join(target, name)
		isSym := info.Mode()&fs.ModeSymlink != 0
		isDir := info.IsDir()
		if isSym && !isDir {
			if st, serr := cli.Stat(full); serr == nil && st.IsDir() {
				isDir = true
			}
		}
		entries = append(entries, sftpEntry{
			Name:      name,
			Path:      full,
			IsDir:     isDir,
			IsSymlink: isSym,
			Size:      info.Size(),
			Mode:      info.Mode(),
			ModTime:   info.ModTime(),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return target, entries, nil
}

// ReadTextFile 读取远端文本文件（带大小保护，避免大二进制文件撑爆编辑器）
func (m *sftpManager) ReadTextFile(ctx context.Context, lease *sshcore.Lease, remotePath string, maxBytes int64) (string, fs.FileInfo, error) {
	if maxBytes <= 0 {
		maxBytes = sftpDefaultMaxEditBytes
	}
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return "", nil, err
	}
	target := sftpResolvePath(remotePath, home)
	info, err := cli.Stat(target)
	if err != nil {
		return "", nil, i18n.NewError("t_err_sftp_stat_failed", "Failed to inspect remote file", nil, err)
	}
	if info.IsDir() {
		return "", info, i18n.NewError("t_err_sftp_is_directory", "{path} is a directory, not a file", i18n.Args{"path": target}, nil)
	}
	if info.Size() > maxBytes {
		return "", info, i18n.NewError("t_err_sftp_file_too_large", "File is too large ({size} bytes; online edit limit is {limit} bytes). Download it locally to edit.", i18n.Args{"size": info.Size(), "limit": maxBytes}, nil)
	}
	f, err := cli.Open(target)
	if err != nil {
		return "", info, i18n.NewError("t_err_sftp_open_failed", "Failed to open remote file", nil, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", info, i18n.NewError("t_err_sftp_read_failed", "Failed to read remote file content", nil, err)
	}
	if int64(len(data)) > maxBytes {
		return "", info, i18n.NewError("t_err_sftp_content_too_large", "File content exceeds the online edit size limit", nil, nil)
	}
	return string(data), info, nil
}

// WriteTextFileAtomic 使用同目录临时文件 + PosixRename 原子覆盖远端文件，保持原文件权限不丢失
func (m *sftpManager) WriteTextFileAtomic(ctx context.Context, lease *sshcore.Lease, remotePath, content string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	target := sftpResolvePath(remotePath, home)
	parent := path.Dir(target)
	if parent != "" && parent != "/" && parent != "." {
		_ = cli.MkdirAll(parent)
	}

	var origMode fs.FileMode = 0o644
	hasOrig := false
	if st, serr := cli.Stat(target); serr == nil {
		origMode = st.Mode().Perm()
		hasOrig = true
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmpPath := path.Join(parent, fmt.Sprintf(".agentdeck_tmp_%s_%s", path.Base(target), hex.EncodeToString(rnd[:])))

	tf, err := cli.Create(tmpPath)
	if err != nil {
		return i18n.NewError("t_err_sftp_write_tmp_failed", "Failed to write remote temporary file", nil, err)
	}
	if _, err := io.WriteString(tf, content); err != nil {
		_ = tf.Close()
		_ = cli.Remove(tmpPath)
		return i18n.NewError("t_err_sftp_write_tmp_failed", "Failed to write remote temporary file", nil, err)
	}
	if err := tf.Close(); err != nil {
		_ = cli.Remove(tmpPath)
		return i18n.NewError("t_err_sftp_flush_tmp_failed", "Failed to flush remote temporary file", nil, err)
	}
	if hasOrig && origMode != 0 {
		if err := cli.Chmod(tmpPath, origMode); err != nil {
			_ = cli.Remove(tmpPath)
			return err
		}
	}
	if err := sftpSafeReplaceRemoteFile(cli, tmpPath, target, hasOrig); err != nil {
		return err
	}
	return nil
}

// Mkdir 创建远端目录
func (m *sftpManager) Mkdir(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	return cli.MkdirAll(sftpResolvePath(remotePath, home))
}

// CreateEmptyFile 在远端创建空文件（若已存在则不覆盖）
func (m *sftpManager) CreateEmptyFile(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	target := sftpResolvePath(remotePath, home)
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
func sftpParsePOSIXOctalMode(raw string) (fs.FileMode, error) {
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
func sftpFormatPOSIXOctalMode(mode fs.FileMode) string {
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
func (m *sftpManager) Chmod(ctx context.Context, lease *sshcore.Lease, remotePath string, mode fs.FileMode) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	const posixSpecialMask = fs.FileMode(0o7000)
	cleanMode := mode & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky | posixSpecialMask)
	return cli.Chmod(sftpResolvePath(remotePath, home), cleanMode)
}

// Rename 重命名或移动远端路径（防静默覆盖：目标路径已存在时明确拒绝并返回 os.ErrExist）
func (m *sftpManager) Rename(ctx context.Context, lease *sshcore.Lease, oldPath, newPath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	o := sftpResolvePath(oldPath, home)
	n := sftpResolvePath(newPath, home)
	if o == n {
		return nil
	}
	if _, serr := cli.Lstat(n); serr == nil {
		return fmt.Errorf("destination path already exists: %s: %w", n, os.ErrExist)
	}
	return cli.Rename(o, n)
}

// Remove 删除远端文件或递归删除非空目录（禁止删除根目录 /）
func (m *sftpManager) Remove(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	cli, home, err := m.Client(ctx, lease)
	if err != nil {
		return err
	}
	target := sftpResolvePath(remotePath, home)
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
