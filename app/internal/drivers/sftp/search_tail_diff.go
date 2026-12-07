package sftpdrv

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/ssh"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	defaultSearchMaxResults = 100
	hardSearchMaxResults    = 500
	defaultSearchTimeout    = 20 * time.Second
	defaultTailLines        = 200
	maxTailLines            = 50000
	maxTailOutputBytes      = 16 * 1024 * 1024
	maxTailSingleLineBytes  = 64 * 1024
	defaultCompareMaxDepth  = 6
	maxMyersDiffSteps       = 2000
)

// RemoteSearchHit 表示远端文件或内容搜索的一条命中结果
type RemoteSearchHit struct {
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Snippet string `json:"snippet,omitempty"`
	IsDir   bool   `json:"isDir"`
}

// TailStream 管理远端大日志的实时流式追踪会话（tail -F）
type TailStream struct {
	remotePath string
	sess       *ssh.Session
	cancel     context.CancelFunc
	done       chan struct{}
	closeOnce  sync.Once
	errMu      sync.Mutex
	err        error
}

// Close 干净终止远端 tail 进程并关闭底层 SSH 辅助通道
func (ts *TailStream) Close() error {
	if ts == nil {
		return nil
	}
	var closeErr error
	ts.closeOnce.Do(func() {
		if ts.cancel != nil {
			ts.cancel()
		}
		if ts.sess != nil {
			_ = ts.sess.Signal(ssh.SIGTERM)
			_ = ts.sess.Signal(ssh.SIGINT)
			closeErr = ts.sess.Close()
		}
	})
	return closeErr
}

// Done 在流式追踪退出后关闭，可用于等待后台读取协程彻底回收
func (ts *TailStream) Done() <-chan struct{} {
	if ts == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return ts.done
}

// Err 返回流式追踪结束时的错误（正常 Close 返回 nil）
func (ts *TailStream) Err() error {
	if ts == nil {
		return nil
	}
	ts.errMu.Lock()
	defer ts.errMu.Unlock()
	return ts.err
}

// RemotePath 返回正在追踪的远端路径
func (ts *TailStream) RemotePath() string {
	if ts == nil {
		return ""
	}
	return ts.remotePath
}

// SyncDiffKind 描述本地与远端同名路径的增量对比结论
type SyncDiffKind string

const (
	DiffLocalOnly   SyncDiffKind = "local_only"
	DiffRemoteOnly  SyncDiffKind = "remote_only"
	DiffLocalNewer  SyncDiffKind = "local_newer"
	DiffRemoteNewer SyncDiffKind = "remote_newer"
	DiffSizeDiff    SyncDiffKind = "size_diff"
	DiffSame        SyncDiffKind = "same"
)

// DirDiffItem 描述本地与远端目录对比后的单条差异项
type DirDiffItem struct {
	RelPath     string       `json:"relPath"`
	IsDir       bool         `json:"isDir"`
	LocalSize   int64        `json:"localSize"`
	RemoteSize  int64        `json:"remoteSize"`
	LocalMtime  time.Time    `json:"localMtime"`
	RemoteMtime time.Time    `json:"remoteMtime"`
	Kind        SyncDiffKind `json:"kind"`
}

// DiffLine 描述文本行级 Diff 的单行视图（Kind 为 ' '、'+' 或 '-'）
type DiffLine struct {
	Kind    byte   `json:"kind"`
	OldLine int    `json:"oldLine"`
	NewLine int    `json:"newLine"`
	Text    string `json:"text"`
}

// shellSingleQuote 将任意字符串安全转义为 POSIX shell 单引号字面量
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellPathExpr 将远端路径（支持 ~ 与 ~/...）构造为防注入的 POSIX shell 路径表达式
func shellPathExpr(raw string) string {
	p := strings.TrimSpace(raw)
	switch {
	case p == "" || p == "~":
		return `"$HOME"`
	case strings.HasPrefix(p, "~/"):
		rest := strings.TrimPrefix(p, "~/")
		if rest == "" {
			return `"$HOME"`
		}
		return `"$HOME/"` + shellSingleQuote(rest)
	default:
		if strings.HasPrefix(p, "-") {
			p = "./" + p
		}
		return shellSingleQuote(p)
	}
}

// runAuxCommand 在辅助 SSH 通道上执行单次命令，分开捕获受限大小的 stdout 与 stderr，并严格响应 ctx 取消
func runAuxCommand(ctx context.Context, lease *sshcore.Lease, cmd string) ([]byte, []byte, error) {
	return runAuxCommandLimited(ctx, lease, cmd, 4*1024*1024, 64*1024)
}

func runAuxCommandLimited(ctx context.Context, lease *sshcore.Lease, cmd string, maxOut, maxErr int) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if lease == nil || lease.IsClosed() {
		return nil, nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { go func() { _ = sess.Close() }() }()

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	outBuf := &limitedBuffer{limit: maxOut}
	errBuf := &limitedBuffer{limit: maxErr}
	sess.Stdout = outBuf
	sess.Stderr = errBuf

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(cmd)
	}()

	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
		return nil, nil, ctx.Err()
	case runErr := <-done:
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		return outBuf.Bytes(), errBuf.Bytes(), runErr
	}
}

// SearchRemoteFiles 通过安全转义的远端 find / grep 搜索远端文件名或文本内容（带结果上限与超时保护）
func SearchRemoteFiles(ctx context.Context, lease *sshcore.Lease, rootDir, query string, searchContent bool, maxResults int) ([]RemoteSearchHit, error) {
	if lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if maxResults <= 0 {
		maxResults = defaultSearchMaxResults
	}
	if maxResults > hardSearchMaxResults {
		maxResults = hardSearchMaxResults
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, defaultSearchTimeout)
		defer cancel()
	}

	targetExpr := shellPathExpr(rootDir)
	var cmd string
	if searchContent {
		quotedQuery := shellSingleQuote(q)
		cmd = fmt.Sprintf(
			`target=%s; if grep --help 2>&1 | grep -q -- '--max-count'; then grep -rnIFH --max-count=5 --exclude-dir=.git --exclude-dir=node_modules -- %s "$target" 2>/dev/null; else grep -rnIF -- %s "$target" 2>/dev/null; fi | head -n %d`,
			targetExpr, quotedQuery, quotedQuery, maxResults,
		)
	} else {
		pattern := q
		if !strings.ContainsAny(pattern, "*?[]") {
			pattern = "*" + pattern + "*"
		}
		quotedPat := shellSingleQuote(pattern)
		cmd = fmt.Sprintf(
			`target=%s; if find "$target" -maxdepth 0 -printf '%%y\n' >/dev/null 2>&1; then find "$target" -maxdepth 8 \( -name .git -o -name node_modules \) -prune -o -iname %s -printf '%%y\t%%p\n' 2>/dev/null; else find "$target" -maxdepth 8 \( -name .git -o -name node_modules \) -prune -o -iname %s -print 2>/dev/null || find "$target" -maxdepth 8 -name %s -print 2>/dev/null; fi | head -n %d`,
			targetExpr, quotedPat, quotedPat, quotedPat, maxResults,
		)
	}

	stdout, stderr, err := runAuxCommand(runCtx, lease, cmd)
	if err != nil {
		if runCtx.Err() != nil {
			return nil, runCtx.Err()
		}
		// grep 无匹配（退出码 1）或 head 提前截断（SIGPIPE 141）均视为正常返回
		var exitErr *ssh.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitStatus()
			if len(stdout) == 0 && code == 1 {
				return nil, nil
			}
			if len(stdout) > 0 && (code == 1 || code == 141) {
				err = nil
			}
		}
		if err != nil && len(stdout) == 0 {
			cause := err
			if detail := strings.TrimSpace(string(stderr)); detail != "" {
				cause = fmt.Errorf("%s: %w", detail, err)
			}
			return nil, i18n.NewError("t_err_sftp_search_failed", "Remote search failed", nil, cause)
		}
	}

	if searchContent {
		return parseRemoteGrepOutput(string(stdout), rootDir, maxResults), nil
	}
	return parseRemoteFindOutput(string(stdout), maxResults), nil
}

func parseRemoteFindOutput(raw string, maxResults int) []RemoteSearchHit {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	hits := make([]RemoteSearchHit, 0, minInt(len(lines), maxResults))
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var hit RemoteSearchHit
		if kind, rest, ok := strings.Cut(line, "\t"); ok && len(kind) == 1 && rest != "" {
			hit.Path = rest
			hit.IsDir = kind == "d"
		} else {
			hit.Path = line
		}
		hits = append(hits, hit)
		if maxResults > 0 && len(hits) >= maxResults {
			break
		}
	}
	return hits
}

func parseRemoteGrepOutput(raw, fallbackPath string, maxResults int) []RemoteSearchHit {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	hits := make([]RemoteSearchHit, 0, minInt(len(lines), maxResults))
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		hit, ok := parseGrepLine(line, fallbackPath)
		if !ok {
			continue
		}
		hits = append(hits, hit)
		if maxResults > 0 && len(hits) >= maxResults {
			break
		}
	}
	return hits
}

func parseGrepLine(line, fallbackPath string) (RemoteSearchHit, bool) {
	// 优先解析标准 path:line:snippet 格式
	firstColon := strings.IndexByte(line, ':')
	if firstColon <= 0 {
		return RemoteSearchHit{}, false
	}
	firstPart := line[:firstColon]
	rest := line[firstColon+1:]

	// 兼容单文件无 -H 时的 line:snippet 格式
	if lineNum, err := strconv.Atoi(firstPart); err == nil && lineNum > 0 && fallbackPath != "" {
		return RemoteSearchHit{
			Path:    fallbackPath,
			Line:    lineNum,
			Snippet: truncateUTF8(strings.TrimSpace(rest), 240),
		}, true
	}

	secondColon := strings.IndexByte(rest, ':')
	if secondColon <= 0 {
		return RemoteSearchHit{}, false
	}
	lineNum, err := strconv.Atoi(rest[:secondColon])
	if err != nil || lineNum <= 0 {
		return RemoteSearchHit{}, false
	}
	snippet := truncateUTF8(strings.TrimSpace(rest[secondColon+1:]), 240)
	return RemoteSearchHit{
		Path:    firstPart,
		Line:    lineNum,
		Snippet: snippet,
	}, true
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return s[:maxBytes]
	}
	limit := maxBytes - 3
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "..."
}

// ReadRemoteTailLines 使用远端 tail -n 直接预览大文件尾部若干行，不下载整文件
func ReadRemoteTailLines(ctx context.Context, lease *sshcore.Lease, remotePath string, lines int) (string, error) {
	if lease == nil || lease.IsClosed() {
		return "", i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if strings.TrimSpace(remotePath) == "" {
		return "", i18n.NewError("t_err_sftp_tail_empty_path", "Remote file path cannot be empty", nil, nil)
	}
	if lines <= 0 {
		lines = defaultTailLines
	}
	if lines > maxTailLines {
		lines = maxTailLines
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}

	cmd := fmt.Sprintf("tail -n %d %s", lines, shellPathExpr(remotePath))
	stdout, stderr, err := runAuxCommandLimited(runCtx, lease, cmd, maxTailOutputBytes, 32*1024)
	if err != nil {
		if runCtx.Err() != nil {
			return "", runCtx.Err()
		}
		cause := err
		if detail := strings.TrimSpace(string(stderr)); detail != "" {
			cause = fmt.Errorf("%s: %w", detail, err)
		}
		return "", i18n.NewError("t_err_sftp_tail_failed", "Failed to read remote log tail", nil, cause)
	}
	return string(stdout), nil
}

// StartRemoteTailFollow 启动远端实时日志流追踪（tail -n N -F），支持通过 Close() 或 ctx 取消干净结束
func StartRemoteTailFollow(ctx context.Context, lease *sshcore.Lease, remotePath string, lines int, onLine func(string)) (*TailStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if strings.TrimSpace(remotePath) == "" {
		return nil, i18n.NewError("t_err_sftp_tail_empty_path", "Remote file path cannot be empty", nil, nil)
	}
	if lines <= 0 {
		lines = defaultTailLines
	}
	if lines > maxTailLines {
		lines = maxTailLines
	}

	streamCtx, cancel := context.WithCancel(ctx)
	sess, err := lease.NewAuxiliarySession(streamCtx)
	if err != nil {
		cancel()
		return nil, err
	}

	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		cancel()
		return nil, err
	}

	pathExpr := shellPathExpr(remotePath)
	cmd := fmt.Sprintf("if tail --help 2>&1 | grep -Eq '(^|[[:space:],])-F([[:space:],]|$)'; then exec tail -n %d -F %s; else exec tail -n %d -f %s; fi", lines, pathExpr, lines, pathExpr)
	if err := sess.Start(cmd); err != nil {
		_ = sess.Close()
		cancel()
		return nil, i18n.NewError("t_err_sftp_tail_failed", "Failed to start remote tail stream", nil, err)
	}

	ts := &TailStream{
		remotePath: remotePath,
		sess:       sess,
		cancel:     cancel,
		done:       make(chan struct{}),
	}

	// 监听外部取消，确保远端 tail 进程与读取协程同步干净退出
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-streamCtx.Done():
			_ = ts.Close()
		case <-watchDone:
		}
	}()

	go func() {
		defer close(ts.done)
		defer close(watchDone)
		defer cancel()

		reader := bufio.NewReaderSize(stdout, 32*1024)
		var readErr error
		for {
			line, lerr := readCappedLine(reader, maxTailSingleLineBytes)
			if line != "" || lerr == nil {
				cleaned := strings.TrimRight(line, "\r\n")
				if onLine != nil && (cleaned != "" || lerr == nil) {
					onLine(cleaned)
				}
			}
			if lerr != nil {
				if lerr != io.EOF {
					readErr = lerr
				}
				break
			}
		}

		waitErr := sess.Wait()
		_ = sess.Close()

		// 主动取消或 Close 结束时不记作异常错误
		if streamCtx.Err() == nil {
			finalErr := readErr
			if finalErr == nil {
				finalErr = waitErr
			}
			if finalErr != nil {
				ts.errMu.Lock()
				ts.err = finalErr
				ts.errMu.Unlock()
			}
		}
	}()

	return ts, nil
}

// readCappedLine 读取单行并在超长行时截断剩余字节直至换行符，防止超长单行日志引发内存膨胀
func readCappedLine(r *bufio.Reader, maxBytes int) (string, error) {
	var sb strings.Builder
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 && sb.Len() < maxBytes {
			rem := maxBytes - sb.Len()
			if len(frag) > rem {
				sb.Write(frag[:rem])
			} else {
				sb.Write(frag)
			}
		}
		if err != nil {
			return sb.String(), err
		}
		if !isPrefix {
			return sb.String(), nil
		}
	}
}

type dirNodeMeta struct {
	IsDir   bool
	Size    int64
	ModTime time.Time
}

// CompareLocalAndRemoteDir 递归对比本地目录与远端 SFTP 目录的文件差异与修改时间
func CompareLocalAndRemoteDir(ctx context.Context, mgr *Manager, lease *sshcore.Lease, localDir, remoteDir string, maxDepth int) ([]DirDiffItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if mgr == nil || lease == nil || lease.IsClosed() {
		return nil, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if maxDepth <= 0 {
		maxDepth = defaultCompareMaxDepth
	}

	localInfo, err := os.Stat(localDir)
	if err != nil {
		return nil, i18n.NewError("t_err_sftp_read_local_failed", "Failed to read local directory", nil, err)
	}
	if !localInfo.IsDir() {
		return nil, i18n.NewError("t_err_sftp_not_directory", "{path} is not a directory", i18n.Args{"path": localDir}, nil)
	}

	cli, home, err := mgr.Client(ctx, lease)
	if err != nil {
		return nil, err
	}
	resolvedRemote := ResolvePath(remoteDir, home)
	remoteInfo, err := cli.Stat(resolvedRemote)
	if err != nil {
		return nil, i18n.NewError("t_err_sftp_read_dir_failed", "Failed to read remote directory {path}", i18n.Args{"path": resolvedRemote}, err)
	}
	if !remoteInfo.IsDir() {
		return nil, i18n.NewError("t_err_sftp_not_directory", "{path} is not a directory", i18n.Args{"path": resolvedRemote}, nil)
	}

	localMap, err := snapshotLocalDir(ctx, localDir, maxDepth)
	if err != nil {
		return nil, err
	}
	remoteMap, err := snapshotRemoteDirWithLease(ctx, lease, cli, resolvedRemote, maxDepth)
	if err != nil {
		return nil, err
	}
	return compareDirSnapshots(localMap, remoteMap), nil
}

func snapshotLocalDir(ctx context.Context, root string, maxDepth int) (map[string]dirNodeMeta, error) {
	result := make(map[string]dirNodeMeta)
	var walk func(absDir, relPrefix string, depth int) error
	walk = func(absDir, relPrefix string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxDepth {
			return nil
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return err
		}
		for _, de := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := de.Name()
			if name == "." || name == ".." {
				continue
			}
			info, ierr := de.Info()
			if ierr != nil {
				continue
			}
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			isDir := info.IsDir()
			size := info.Size()
			if isDir {
				size = 0
			}
			result[rel] = dirNodeMeta{
				IsDir:   isDir,
				Size:    size,
				ModTime: info.ModTime(),
			}
			if isDir && info.Mode()&fs.ModeSymlink == 0 && depth < maxDepth {
				if err := walk(filepath.Join(absDir, name), rel, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, "", 1); err != nil {
		return nil, err
	}
	return result, nil
}

const (
	remoteSnapshotFindMaxBytes   = 16 * 1024 * 1024
	remoteSnapshotSFTPMaxWorkers = 8
)

func snapshotRemoteDirWithLease(ctx context.Context, lease *sshcore.Lease, cli *sftp.Client, root string, maxDepth int) (map[string]dirNodeMeta, error) {
	if m, ok, err := snapshotRemoteDirViaFind(ctx, lease, root, maxDepth); err != nil {
		return nil, err
	} else if ok {
		return m, nil
	}
	return snapshotRemoteDir(ctx, cli, root, maxDepth)
}

// snapshotRemoteDirViaFind 优先通过单 RTT 常量脚本 + stdin 传参 + NUL 分隔的 GNU find 获取远端目录树元数据（零 shell 注入）。
// 当远端禁用 exec、非 GNU find 或输出触及上限时返回 ok=false，由调用方平滑回退 8 协程并发 SFTP ReadDir。
func snapshotRemoteDirViaFind(ctx context.Context, lease *sshcore.Lease, root string, maxDepth int) (map[string]dirNodeMeta, bool, error) {
	if lease == nil || lease.IsClosed() || maxDepth <= 0 || strings.ContainsAny(root, "\r\n\x00") {
		return nil, false, nil
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
	}

	sess, err := lease.NewAuxiliarySession(runCtx)
	if err != nil {
		return nil, false, nil
	}
	defer func() { go func() { _ = sess.Close() }() }()

	outBuf := &limitedBuffer{limit: remoteSnapshotFindMaxBytes}
	errBuf := &limitedBuffer{limit: 32 * 1024}
	sess.Stdin = strings.NewReader(strconv.Itoa(maxDepth) + "\n" + root + "\n")
	sess.Stdout = outBuf
	sess.Stderr = errBuf

	const script = `sh -c 'IFS= read -r MAXD; IFS= read -r ROOT; if find "$ROOT" -maxdepth 0 -printf "" >/dev/null 2>&1; then printf "__FIND_OK__\0"; find "$ROOT" -mindepth 1 -maxdepth "$MAXD" -printf "%y\0%s\0%T@\0%P\0" 2>/dev/null; else printf "__NO_FIND__\0"; fi'`
	done := make(chan error, 1)
	go func() {
		done <- sess.Run(script)
	}()

	select {
	case <-runCtx.Done():
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
		return nil, false, runCtx.Err()
	case runErr := <-done:
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		raw := outBuf.Bytes()
		if len(raw) == 0 || len(raw) >= remoteSnapshotFindMaxBytes {
			return nil, false, nil
		}
		if runErr != nil && !bytes.HasPrefix(raw, []byte("__FIND_OK__\x00")) {
			return nil, false, nil
		}
		parsed, ok := parseFindSnapshotOutput(raw)
		return parsed, ok, nil
	}
}

func parseFindSnapshotOutput(raw []byte) (map[string]dirNodeMeta, bool) {
	marker := []byte("__FIND_OK__\x00")
	if !bytes.HasPrefix(raw, marker) {
		return nil, false
	}
	body := raw[len(marker):]
	if len(body) == 0 {
		return make(map[string]dirNodeMeta), true
	}
	if body[len(body)-1] != 0 {
		// 末尾无 NUL 说明输出被截断
		return nil, false
	}
	body = body[:len(body)-1]
	fields := bytes.Split(body, []byte{0})
	if len(fields)%4 != 0 {
		return nil, false
	}
	result := make(map[string]dirNodeMeta, len(fields)/4)
	for i := 0; i < len(fields); i += 4 {
		kind := string(fields[i])
		sizeStr := string(fields[i+1])
		mtimeStr := string(fields[i+2])
		rel := strings.TrimPrefix(string(fields[i+3]), "./")
		if rel == "" || rel == "." || rel == ".." {
			continue
		}
		isDir := kind == "d"
		var size int64
		if !isDir {
			sz, err := strconv.ParseInt(strings.TrimSpace(sizeStr), 10, 64)
			if err != nil {
				return nil, false
			}
			size = sz
		}
		secStr := strings.TrimSpace(mtimeStr)
		if dot := strings.IndexByte(secStr, '.'); dot >= 0 {
			secStr = secStr[:dot]
		}
		sec, err := strconv.ParseInt(secStr, 10, 64)
		if err != nil {
			return nil, false
		}
		result[rel] = dirNodeMeta{
			IsDir:   isDir,
			Size:    size,
			ModTime: time.Unix(sec, 0),
		}
	}
	return result, true
}

func snapshotRemoteDir(ctx context.Context, cli *sftp.Client, root string, maxDepth int) (map[string]dirNodeMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if maxDepth <= 0 {
		return make(map[string]dirNodeMeta), nil
	}
	type dirTask struct {
		rDir      string
		relPrefix string
		depth     int
	}
	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		queue    = []dirTask{{rDir: root, relPrefix: "", depth: 1}}
		inFlight int
		firstErr error
		result   = make(map[string]dirNodeMeta)
	)

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			mu.Lock()
			cond.Broadcast()
			mu.Unlock()
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	var wg sync.WaitGroup
	wg.Add(remoteSnapshotSFTPMaxWorkers)
	for w := 0; w < remoteSnapshotSFTPMaxWorkers; w++ {
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				for len(queue) == 0 && inFlight > 0 && firstErr == nil && ctx.Err() == nil {
					cond.Wait()
				}
				if firstErr != nil || ctx.Err() != nil || (len(queue) == 0 && inFlight == 0) {
					mu.Unlock()
					return
				}
				task := queue[0]
				queue = queue[1:]
				inFlight++
				mu.Unlock()

				entries, err := cli.ReadDir(task.rDir)
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					inFlight--
					cond.Broadcast()
					mu.Unlock()
					return
				}

				type localItem struct {
					rel  string
					meta dirNodeMeta
				}
				items := make([]localItem, 0, len(entries))
				var children []dirTask
				for _, info := range entries {
					name := info.Name()
					if name == "." || name == ".." {
						continue
					}
					rel := name
					if task.relPrefix != "" {
						rel = task.relPrefix + "/" + name
					}
					isDir := info.IsDir()
					size := info.Size()
					if isDir {
						size = 0
					}
					items = append(items, localItem{
						rel: rel,
						meta: dirNodeMeta{
							IsDir:   isDir,
							Size:    size,
							ModTime: info.ModTime(),
						},
					})
					if isDir && info.Mode()&fs.ModeSymlink == 0 && task.depth < maxDepth {
						children = append(children, dirTask{
							rDir:      path.Join(task.rDir, name),
							relPrefix: rel,
							depth:     task.depth + 1,
						})
					}
				}

				mu.Lock()
				for _, it := range items {
					result[it.rel] = it.meta
				}
				if len(children) > 0 && firstErr == nil && ctx.Err() == nil {
					queue = append(queue, children...)
				}
				inFlight--
				cond.Broadcast()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return result, nil
}

// compareDirSnapshots 纯函数计算本地与远端目录快照之间的增量差异列表
func compareDirSnapshots(localMap, remoteMap map[string]dirNodeMeta) []DirDiffItem {
	keys := make([]string, 0, len(localMap)+len(remoteMap))
	seen := make(map[string]struct{}, len(localMap)+len(remoteMap))
	for k := range localMap {
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	for k := range remoteMap {
		if _, ok := seen[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	out := make([]DirDiffItem, 0, len(keys))
	for _, rel := range keys {
		lm, hasL := localMap[rel]
		rm, hasR := remoteMap[rel]
		switch {
		case hasL && !hasR:
			out = append(out, DirDiffItem{
				RelPath:    rel,
				IsDir:      lm.IsDir,
				LocalSize:  lm.Size,
				LocalMtime: lm.ModTime,
				Kind:       DiffLocalOnly,
			})
		case !hasL && hasR:
			out = append(out, DirDiffItem{
				RelPath:     rel,
				IsDir:       rm.IsDir,
				RemoteSize:  rm.Size,
				RemoteMtime: rm.ModTime,
				Kind:        DiffRemoteOnly,
			})
		default:
			item := DirDiffItem{
				RelPath:     rel,
				IsDir:       lm.IsDir && rm.IsDir,
				LocalSize:   lm.Size,
				RemoteSize:  rm.Size,
				LocalMtime:  lm.ModTime,
				RemoteMtime: rm.ModTime,
			}
			switch {
			case lm.IsDir && rm.IsDir:
				item.Kind = DiffSame
			case lm.IsDir != rm.IsDir:
				item.Kind = DiffSizeDiff
			default:
				// 按 SFTP v3 POSIX 秒级精度比较修改时间，避免亚秒截断误判
				lSec := lm.ModTime.Unix()
				rSec := rm.ModTime.Unix()
				switch {
				case lSec > rSec:
					item.Kind = DiffLocalNewer
				case rSec > lSec:
					item.Kind = DiffRemoteNewer
				case lm.Size != rm.Size:
					item.Kind = DiffSizeDiff
				default:
					item.Kind = DiffSame
				}
			}
			out = append(out, item)
		}
	}
	return out
}

// ComputeUnifiedDiff 使用 Myers 行级 Diff 算法计算行差异序列与标准 Unified Diff 文本
func ComputeUnifiedDiff(oldLabel, newLabel, oldText, newText string) ([]DiffLine, string) {
	a := splitDiffLines(oldText)
	b := splitDiffLines(newText)

	diffLines := computeMyersDiffLines(a, b)
	unified := formatUnifiedDiff(oldLabel, newLabel, diffLines, 3)
	return diffLines, unified
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		// 仅包含单个空行 "\n" 的文本视为 1 行空串
		return []string{""}
	}
	return strings.Split(norm, "\n")
}

func computeMyersDiffLines(a, b []string) []DiffLine {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}

	// 先剥离公共前缀与公共后缀，显著加速中小局部改动
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}

	aMid := a[prefix : n-suffix]
	bMid := b[prefix : m-suffix]
	midOps := myersMiddleDiff(aMid, bMid)

	out := make([]DiffLine, 0, prefix+len(midOps)+suffix)
	oldLine, newLine := 1, 1

	for i := 0; i < prefix; i++ {
		out = append(out, DiffLine{Kind: ' ', OldLine: oldLine, NewLine: newLine, Text: a[i]})
		oldLine++
		newLine++
	}
	for _, op := range midOps {
		switch op.kind {
		case ' ':
			out = append(out, DiffLine{Kind: ' ', OldLine: oldLine, NewLine: newLine, Text: op.text})
			oldLine++
			newLine++
		case '-':
			out = append(out, DiffLine{Kind: '-', OldLine: oldLine, NewLine: 0, Text: op.text})
			oldLine++
		case '+':
			out = append(out, DiffLine{Kind: '+', OldLine: 0, NewLine: newLine, Text: op.text})
			newLine++
		}
	}
	for i := n - suffix; i < n; i++ {
		out = append(out, DiffLine{Kind: ' ', OldLine: oldLine, NewLine: newLine, Text: a[i]})
		oldLine++
		newLine++
	}
	return out
}

type rawDiffOp struct {
	kind byte
	text string
}

func myersMiddleDiff(a, b []string) []rawDiffOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 {
		ops := make([]rawDiffOp, m)
		for i, s := range b {
			ops[i] = rawDiffOp{kind: '+', text: s}
		}
		return ops
	}
	if m == 0 {
		ops := make([]rawDiffOp, n)
		for i, s := range a {
			ops[i] = rawDiffOp{kind: '-', text: s}
		}
		return ops
	}

	maxD := n + m
	stepLimit := maxD
	if stepLimit > maxMyersDiffSteps {
		stepLimit = maxMyersDiffSteps
	}

	offset := stepLimit + 1
	v := make([]int, 2*(stepLimit+1)+1)
	trace := make([][]int, 0, minInt(stepLimit+1, 64))
	foundD := -1

	for d := 0; d <= stepLimit; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				foundD = d
				break
			}
		}
		snap := make([]int, 2*d+1)
		copy(snap, v[offset-d:offset+d+1])
		trace = append(trace, snap)
		if foundD >= 0 {
			break
		}
	}

	// 极端超大差异场景优雅回退，确保有界耗时与内存
	if foundD < 0 {
		ops := make([]rawDiffOp, 0, n+m)
		for _, s := range a {
			ops = append(ops, rawDiffOp{kind: '-', text: s})
		}
		for _, s := range b {
			ops = append(ops, rawDiffOp{kind: '+', text: s})
		}
		return ops
	}

	rev := make([]rawDiffOp, 0, n+m)
	x, y := n, m
	for d := foundD; d > 0; d-- {
		prev := trace[d-1]
		prevOff := d - 1
		k := x - y

		var prevK int
		if k == -d || (k != d && prev[prevOff+k-1] < prev[prevOff+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[prevOff+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, rawDiffOp{kind: ' ', text: a[x]})
		}
		if x == prevX {
			y--
			rev = append(rev, rawDiffOp{kind: '+', text: b[y]})
		} else {
			x--
			rev = append(rev, rawDiffOp{kind: '-', text: a[x]})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, rawDiffOp{kind: ' ', text: a[x]})
	}

	// 反转为正向编辑序列
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func formatUnifiedDiff(oldLabel, newLabel string, lines []DiffLine, contextLines int) string {
	if contextLines < 0 {
		contextLines = 3
	}
	type span struct{ start, end int }
	var hunks []span
	for i, dl := range lines {
		if dl.Kind == ' ' {
			continue
		}
		s := i - contextLines
		if s < 0 {
			s = 0
		}
		e := i + contextLines
		if e >= len(lines) {
			e = len(lines) - 1
		}
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end+1 {
			if e > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = e
			}
		} else {
			hunks = append(hunks, span{start: s, end: e})
		}
	}
	if len(hunks) == 0 {
		return ""
	}

	if oldLabel == "" {
		oldLabel = "a"
	}
	if newLabel == "" {
		newLabel = "b"
	}

	var sb strings.Builder
	sb.WriteString("--- ")
	sb.WriteString(oldLabel)
	sb.WriteByte('\n')
	sb.WriteString("+++ ")
	sb.WriteString(newLabel)
	sb.WriteByte('\n')

	for _, h := range hunks {
		oldStart, newStart := 0, 0
		oldCount, newCount := 0, 0
		for i := h.start; i <= h.end; i++ {
			dl := lines[i]
			if dl.Kind != '+' {
				if oldStart == 0 {
					oldStart = dl.OldLine
				}
				oldCount++
			}
			if dl.Kind != '-' {
				if newStart == 0 {
					newStart = dl.NewLine
				}
				newCount++
			}
		}
		if oldCount == 0 && h.start > 0 {
			for i := h.start - 1; i >= 0; i-- {
				if lines[i].OldLine > 0 {
					oldStart = lines[i].OldLine
					break
				}
			}
		}
		if newCount == 0 && h.start > 0 {
			for i := h.start - 1; i >= 0; i-- {
				if lines[i].NewLine > 0 {
					newStart = lines[i].NewLine
					break
				}
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for i := h.start; i <= h.end; i++ {
			dl := lines[i]
			sb.WriteByte(dl.Kind)
			sb.WriteString(dl.Text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
