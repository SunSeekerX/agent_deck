package ui

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/google/uuid"
	"github.com/pkg/sftp"
)

const (
	defaultRemoteArchiveTimeout = 2 * time.Minute
	remoteCopyStreamBufBytes    = 32 * 1024
)

func validateRemoteShellArg(raw string) error {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return fmt.Errorf("invalid control character in remote path")
	}
	return nil
}

// buildRemoteCompressCmd 构造防注入的远端压缩 POSIX shell 命令（支持 tar.gz / tgz / tar / zip）
func buildRemoteCompressCmd(srcPaths []string, archivePath, format string) (string, error) {
	cleaned := make([]string, 0, len(srcPaths))
	for _, raw := range srcPaths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if err := validateRemoteShellArg(p); err != nil {
			return "", err
		}
		cleaned = append(cleaned, p)
	}
	if len(cleaned) == 0 {
		return "", fmt.Errorf("no source paths specified for compression")
	}

	arc := strings.TrimSpace(archivePath)
	if arc == "" {
		return "", fmt.Errorf("archive path is required")
	}
	if err := validateRemoteShellArg(arc); err != nil {
		return "", err
	}

	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	if fmtNorm == "" {
		low := strings.ToLower(arc)
		switch {
		case strings.HasSuffix(low, ".zip"):
			fmtNorm = "zip"
		case strings.HasSuffix(low, ".tar"):
			fmtNorm = "tar"
		default:
			fmtNorm = "tar.gz"
		}
	}

	var toolPrefix string
	switch fmtNorm {
	case "tar.gz", "tgz", "gz":
		toolPrefix = "tar -czf"
	case "tar":
		toolPrefix = "tar -cf"
	case "zip":
		toolPrefix = "zip -r -q"
	default:
		return "", fmt.Errorf("unsupported archive format %q", format)
	}

	// 若全部源路径位于同一父目录，则切换至该父目录并仅传入相对 basename，避免归档包内携带冗长绝对前缀
	commonDir := ""
	useRelative := true
	relNames := make([]string, 0, len(cleaned))
	for i, p := range cleaned {
		trimmed := strings.TrimRight(p, "/")
		if trimmed == "" || trimmed == "~" || trimmed == "." {
			useRelative = false
			break
		}
		dir := path.Dir(trimmed)
		base := path.Base(trimmed)
		if base == "" || base == "." || base == "/" || base == ".." {
			useRelative = false
			break
		}
		if i == 0 {
			commonDir = dir
		} else if dir != commonDir {
			useRelative = false
			break
		}
		relNames = append(relNames, base)
	}

	arcDir := path.Dir(strings.TrimRight(arc, "/"))
	var sb strings.Builder
	if arcDir != "" && arcDir != "." && arcDir != "/" {
		sb.WriteString("mkdir -p -- ")
		sb.WriteString(shellPathExpr(arcDir))
		sb.WriteString(" && ")
	}

	if useRelative && commonDir != "" && commonDir != "." {
		sb.WriteString("cd -- ")
		sb.WriteString(shellPathExpr(commonDir))
		sb.WriteString(" && ")
		sb.WriteString(toolPrefix)
		sb.WriteString(" ")
		sb.WriteString(shellPathExpr(arc))
		sb.WriteString(" --")
		for _, rel := range relNames {
			sb.WriteString(" ")
			if strings.HasPrefix(rel, "-") {
				sb.WriteString(shellSingleQuote("./" + rel))
			} else {
				sb.WriteString(shellSingleQuote(rel))
			}
		}
		return sb.String(), nil
	}

	sb.WriteString(toolPrefix)
	sb.WriteString(" ")
	sb.WriteString(shellPathExpr(arc))
	sb.WriteString(" --")
	for _, p := range cleaned {
		sb.WriteString(" ")
		sb.WriteString(shellPathExpr(p))
	}
	return sb.String(), nil
}

// buildRemoteExtractCmd 根据归档后缀构造防注入的远端解压 POSIX shell 命令
func buildRemoteExtractCmd(archivePath, destDir string) (string, error) {
	arc := strings.TrimSpace(archivePath)
	if arc == "" {
		return "", fmt.Errorf("archive path is required")
	}
	if err := validateRemoteShellArg(arc); err != nil {
		return "", err
	}

	dest := strings.TrimSpace(destDir)
	if dest == "" {
		dest = path.Dir(strings.TrimRight(arc, "/"))
		if dest == "" || dest == "." {
			dest = "~"
		}
	}
	if err := validateRemoteShellArg(dest); err != nil {
		return "", err
	}

	low := strings.ToLower(arc)
	arcExpr := shellPathExpr(arc)
	destExpr := shellPathExpr(dest)

	var extractCmd string
	switch {
	case strings.HasSuffix(low, ".tar.gz"), strings.HasSuffix(low, ".tgz"):
		extractCmd = fmt.Sprintf("tar -xzf %s -C %s", arcExpr, destExpr)
	case strings.HasSuffix(low, ".tar.bz2"), strings.HasSuffix(low, ".tbz2"):
		extractCmd = fmt.Sprintf("tar -xjf %s -C %s", arcExpr, destExpr)
	case strings.HasSuffix(low, ".tar.xz"), strings.HasSuffix(low, ".txz"):
		extractCmd = fmt.Sprintf("tar -xJf %s -C %s", arcExpr, destExpr)
	case strings.HasSuffix(low, ".tar"):
		extractCmd = fmt.Sprintf("tar -xf %s -C %s", arcExpr, destExpr)
	case strings.HasSuffix(low, ".zip"):
		extractCmd = fmt.Sprintf("unzip -o %s -d %s", arcExpr, destExpr)
	default:
		return "", fmt.Errorf("unsupported archive extension: %s", path.Base(arc))
	}

	return fmt.Sprintf("mkdir -p -- %s && %s", destExpr, extractCmd), nil
}

// RemoteCompress 通过安全单引号转义的 SSH 辅助通道在远端打包压缩文件或目录（支持 tar.gz / zip / tar）
func sftpRemoteCompress(ctx context.Context, lease *sshcore.Lease, srcPaths []string, archivePath string, format string) error {
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	cmd, err := buildRemoteCompressCmd(srcPaths, archivePath, format)
	if err != nil {
		return err
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, defaultRemoteArchiveTimeout)
		defer cancel()
	}
	stdout, stderr, runErr := runAuxCommandLimited(runCtx, lease, cmd, 512*1024, 64*1024)
	if runErr != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg != "" {
			return fmt.Errorf("remote compress failed: %w (%s)", runErr, msg)
		}
		return fmt.Errorf("remote compress failed: %w", runErr)
	}
	return nil
}

// RemoteExtract 按压缩包后缀安全调用远端 tar / unzip 解压至目标目录
func sftpRemoteExtract(ctx context.Context, lease *sshcore.Lease, archivePath, destDir string) error {
	if lease == nil || lease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	cmd, err := buildRemoteExtractCmd(archivePath, destDir)
	if err != nil {
		return err
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		runCtx, cancel = context.WithTimeout(ctx, defaultRemoteArchiveTimeout)
		defer cancel()
	}
	stdout, stderr, runErr := runAuxCommandLimited(runCtx, lease, cmd, 512*1024, 64*1024)
	if runErr != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg != "" {
			return fmt.Errorf("remote extract failed: %w (%s)", runErr, msg)
		}
		return fmt.Errorf("remote extract failed: %w", runErr)
	}
	return nil
}

// RemoteSearch 通过有界超时远端 find / grep 按文件名或内容检索远端目录
func sftpRemoteSearch(ctx context.Context, lease *sshcore.Lease, rootDir, query string, searchContent bool, maxHits int) ([]sftpRemoteSearchHit, error) {
	return sftpSearchRemoteFiles(ctx, lease, rootDir, query, searchContent, maxHits)
}

type remoteCopyEntry struct {
	srcPath string
	dstPath string
	isDir   bool
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

// CopyRemoteToRemote 在两台（或同机不同目录）远端 SFTP 主机间直接流式透传文件或目录，不落本地大临时文件
func sftpCopyRemoteToRemote(
	ctx context.Context,
	srcMgr *sftpManager,
	srcLease *sshcore.Lease,
	srcPath string,
	dstLease *sshcore.Lease,
	dstPath string,
	progressFn func(done, total int64),
) error {
	return sftpCopyRemoteToRemoteWithOptions(ctx, srcMgr, srcLease, srcPath, dstLease, dstPath, sftpDefaultTransferOptions(), progressFn)
}

// sftpCopyRemoteToRemoteWithOptions 按指定传输策略（冲突处理与前缀校验断点续传）在远端主机间直接流式透传文件或目录
func sftpCopyRemoteToRemoteWithOptions(
	ctx context.Context,
	srcMgr *sftpManager,
	srcLease *sshcore.Lease,
	srcPath string,
	dstLease *sshcore.Lease,
	dstPath string,
	opts sftpTransferOptions,
	progressFn func(done, total int64),
) error {
	return sftpCopyRemoteToRemoteWithOptionsHook(ctx, srcMgr, srcLease, srcPath, dstLease, dstPath, opts, progressFn, nil)
}

func sftpCopyRemoteToRemoteWithOptionsHook(
	ctx context.Context,
	srcMgr *sftpManager,
	srcLease *sshcore.Lease,
	srcPath string,
	dstLease *sshcore.Lease,
	dstPath string,
	opts sftpTransferOptions,
	progressFn func(done, total int64),
	onSingleTargetResolved func(string),
) error {
	if srcMgr == nil {
		return fmt.Errorf("sftp manager is nil")
	}
	if srcLease == nil || srcLease.IsClosed() || dstLease == nil || dstLease.IsClosed() {
		return i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(dstPath) == "" {
		return fmt.Errorf("source and destination paths are required")
	}
	opts = normalizeTransferOptions(opts)

	srcCli, srcHome, err := srcMgr.Client(ctx, srcLease)
	if err != nil {
		return err
	}
	dstCli, dstHome, err := srcMgr.Client(ctx, dstLease)
	if err != nil {
		return err
	}

	resolvedSrc := sftpResolvePath(srcPath, srcHome)
	resolvedDst := sftpResolvePath(dstPath, dstHome)

	srcInfo, err := srcCli.Stat(resolvedSrc)
	if err != nil {
		return err
	}

	if srcLease.HostID == dstLease.HostID {
		if resolvedSrc == resolvedDst {
			return fmt.Errorf("source and destination are identical: %s", resolvedSrc)
		}
		if srcInfo.IsDir() && strings.HasPrefix(resolvedDst, strings.TrimRight(resolvedSrc, "/")+"/") {
			return fmt.Errorf("cannot copy directory %s into itself (%s)", resolvedSrc, resolvedDst)
		}
	}

	if !srcInfo.IsDir() {
		total := srcInfo.Size()
		var done int64
		if progressFn != nil {
			progressFn(0, total)
		}
		if err := streamRemoteSingleFileWithOptions(ctx, srcCli, dstCli, resolvedSrc, resolvedDst, total, srcInfo.Mode(), srcInfo.ModTime(), opts, func(n int64) {
			done += n
			if progressFn != nil {
				progressFn(done, total)
			}
		}, onSingleTargetResolved); err != nil {
			return err
		}
		if progressFn != nil && total > 0 && done < total {
			progressFn(total, total)
		}
		return nil
	}

	if onSingleTargetResolved != nil {
		onSingleTargetResolved(resolvedDst)
	}

	// 目录流式透传：先收集远端文件清单与总字节数，再逐个按传输选项直接跨 SFTP 流式拷贝
	var entries []remoteCopyEntry
	var totalBytes int64
	if err := collectRemoteCopyTree(ctx, srcCli, resolvedSrc, resolvedDst, &entries, &totalBytes); err != nil {
		return err
	}
	if err := dstCli.MkdirAll(resolvedDst); err != nil {
		return err
	}

	var doneBytes int64
	if progressFn != nil {
		progressFn(0, totalBytes)
	}
	for _, ent := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ent.isDir {
			if err := dstCli.MkdirAll(ent.dstPath); err != nil {
				return err
			}
			continue
		}
		if err := streamRemoteSingleFileWithOptions(ctx, srcCli, dstCli, ent.srcPath, ent.dstPath, ent.size, ent.mode, ent.modTime, opts, func(n int64) {
			doneBytes += n
			if progressFn != nil {
				progressFn(doneBytes, totalBytes)
			}
		}, nil); err != nil {
			return err
		}
	}
	if progressFn != nil && totalBytes > 0 && doneBytes < totalBytes {
		progressFn(totalBytes, totalBytes)
	}
	return nil
}

func collectRemoteCopyTree(ctx context.Context, srcCli *sftp.Client, srcDir, dstDir string, entries *[]remoteCopyEntry, total *int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	infos, err := srcCli.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, info := range infos {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := info.Name()
		if name == "." || name == ".." {
			continue
		}
		sChild := path.Join(srcDir, name)
		dChild := path.Join(dstDir, name)
		if info.IsDir() {
			*entries = append(*entries, remoteCopyEntry{
				srcPath: sChild,
				dstPath: dChild,
				isDir:   true,
				mode:    info.Mode(),
				modTime: info.ModTime(),
			})
			if err := collectRemoteCopyTree(ctx, srcCli, sChild, dChild, entries, total); err != nil {
				return err
			}
			continue
		}
		*total += info.Size()
		*entries = append(*entries, remoteCopyEntry{
			srcPath: sChild,
			dstPath: dChild,
			isDir:   false,
			size:    info.Size(),
			mode:    info.Mode(),
			modTime: info.ModTime(),
		})
	}
	return nil
}

func streamRemoteSingleFile(
	ctx context.Context,
	srcCli, dstCli *sftp.Client,
	srcPath, dstPath string,
	srcMode fs.FileMode,
	srcModTime time.Time,
	onChunk func(int64),
) error {
	var srcSize int64
	if st, err := srcCli.Stat(srcPath); err == nil {
		srcSize = st.Size()
	}
	return streamRemoteSingleFileWithOptions(ctx, srcCli, dstCli, srcPath, dstPath, srcSize, srcMode, srcModTime, sftpDefaultTransferOptions(), onChunk, nil)
}

func streamRemoteSingleFileWithOptions(
	ctx context.Context,
	srcCli, dstCli *sftp.Client,
	srcPath, dstPath string,
	srcSize int64,
	srcMode fs.FileMode,
	srcModTime time.Time,
	opts sftpTransferOptions,
	onChunk func(int64),
	onTargetResolved func(string),
) error {
	opts = normalizeTransferOptions(opts)
	if parent := path.Dir(dstPath); parent != "" && parent != "/" && parent != "." {
		if err := dstCli.MkdirAll(parent); err != nil {
			return err
		}
	}

	var dstInfo fs.FileInfo
	var dstModTime time.Time
	dstExists := false
	if st, serr := dstCli.Stat(dstPath); serr == nil && !st.IsDir() {
		dstInfo = st
		dstModTime = st.ModTime()
		dstExists = true
	}

	switch evaluateConflict(opts.Conflict, dstExists, srcModTime, dstModTime) {
	case conflictActionSkip:
		if onTargetResolved != nil {
			onTargetResolved(dstPath)
		}
		if onChunk != nil && srcSize > 0 {
			onChunk(srcSize)
		}
		return nil
	case conflictActionRename:
		renamed, rerr := findUniqueRemotePath(dstCli, dstPath)
		if rerr != nil {
			return rerr
		}
		dstPath = renamed
		dstInfo = nil
		dstExists = false
	}
	if onTargetResolved != nil {
		onTargetResolved(dstPath)
	}

	srcFile, err := srcCli.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = srcFile.Close() }()

	// 断点续传：目标文件已存在且小于源文件时，必须先流式校验前 [0, offset) 字节一致才续传，否则回退安全全量替换
	if opts.Resume && dstExists && dstInfo != nil && dstInfo.Size() > 0 && dstInfo.Size() < srcSize {
		offset := dstInfo.Size()
		prefixMatched := false
		if verifyDst, verr := dstCli.Open(dstPath); verr == nil {
			matched, merr := verifyReaderPrefixMatch(ctx, srcFile, verifyDst, offset)
			_ = verifyDst.Close()
			if merr != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			prefixMatched = merr == nil && matched
		}
		if prefixMatched {
			if _, serr := srcFile.Seek(offset, io.SeekStart); serr != nil {
				return serr
			}
			dstFile, oerr := dstCli.OpenFile(dstPath, os.O_WRONLY)
			if oerr != nil {
				return oerr
			}
			if _, serr := dstFile.Seek(offset, io.SeekStart); serr != nil {
				_ = dstFile.Close()
				return serr
			}
			if onChunk != nil {
				onChunk(offset)
			}
			if cerr := copyStreamWithContext(ctx, dstFile, srcFile, onChunk); cerr != nil {
				_ = dstFile.Close()
				return cerr
			}
			if cerr := dstFile.Close(); cerr != nil {
				return cerr
			}
			if !srcModTime.IsZero() {
				_ = dstCli.Chtimes(dstPath, time.Now(), srcModTime)
			}
			return nil
		}
		if _, serr := srcFile.Seek(0, io.SeekStart); serr != nil {
			return serr
		}
	}

	tmpDst := path.Join(path.Dir(dstPath), ".agentdeck.upload."+uuid.NewString()[:8]+".tmp")
	cleanupTmp := func() {
		_ = dstCli.Remove(tmpDst)
	}

	dstFile, err := dstCli.Create(tmpDst)
	if err != nil {
		return err
	}

	if err := copyStreamWithContext(ctx, dstFile, srcFile, onChunk); err != nil {
		_ = dstFile.Close()
		cleanupTmp()
		return err
	}

	if err := dstFile.Close(); err != nil {
		cleanupTmp()
		return err
	}
	if srcMode.Perm() != 0 {
		_ = dstCli.Chmod(tmpDst, srcMode.Perm())
	}
	if err := sftpSafeReplaceRemoteFile(dstCli, tmpDst, dstPath, dstExists); err != nil {
		return err
	}
	if !srcModTime.IsZero() {
		_ = dstCli.Chtimes(dstPath, time.Now(), srcModTime)
	}
	return nil
}

func copyStreamWithContext(ctx context.Context, dst io.Writer, src io.Reader, onChunk func(int64)) error {
	buf := make([]byte, remoteCopyStreamBufBytes)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			written := 0
			for written < n {
				wn, werr := dst.Write(buf[written:n])
				if wn > 0 {
					written += wn
					if onChunk != nil {
						onChunk(int64(wn))
					}
				}
				if werr != nil {
					return werr
				}
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}

type sftpRemoteReplacer interface {
	PosixRename(oldname, newname string) error
	Rename(oldname, newname string) error
	Remove(path string) error
}

// sftpSafeReplaceRemoteFile 使用原子换名将暂存文件 tmpPath 替换至 dstPath；
// 当远端 SFTP 不支持直接覆盖已存在目标时，先将旧文件同目录改名保全再就位新文件，
// 换名失败立即回滚旧文件，绝不通过先删旧文件导致新旧双失。
func sftpSafeReplaceRemoteFile(cli sftpRemoteReplacer, tmpPath, dstPath string, dstExists bool) error {
	if err := cli.PosixRename(tmpPath, dstPath); err == nil {
		return nil
	}
	rerr := cli.Rename(tmpPath, dstPath)
	if rerr == nil {
		return nil
	}
	if !dstExists {
		_ = cli.Remove(tmpPath)
		return i18n.NewError("t_err_sftp_atomic_replace_failed", "Failed to atomically replace remote file", nil, rerr)
	}

	bakPath := path.Join(
		path.Dir(dstPath),
		fmt.Sprintf(".agentdeck.bak.%d.%s.%s", time.Now().UnixNano(), uuid.NewString()[:8], path.Base(dstPath)),
	)
	if berr := cli.Rename(dstPath, bakPath); berr != nil {
		_ = cli.Remove(tmpPath)
		return i18n.NewError(
			"t_err_sftp_atomic_replace_failed",
			"Failed to atomically replace remote file",
			nil,
			fmt.Errorf("preserve existing target %s -> %s failed: %w", dstPath, bakPath, berr),
		)
	}
	if rerr2 := cli.Rename(tmpPath, dstPath); rerr2 != nil {
		if rbErr := cli.Rename(bakPath, dstPath); rbErr != nil {
			// 连回滚也失败：严禁删除 bakPath 与 tmpPath，保全双份数据并在错误中清晰报告路径
			return i18n.NewError(
				"t_err_sftp_atomic_replace_failed",
				"Failed to atomically replace remote file",
				nil,
				fmt.Errorf("replace failed (%w) and rollback failed (%v); preserved backup=%s staged=%s", rerr2, rbErr, bakPath, tmpPath),
			)
		}
		_ = cli.Remove(tmpPath)
		return i18n.NewError("t_err_sftp_atomic_replace_failed", "Failed to atomically replace remote file", nil, rerr2)
	}
	_ = cli.Remove(bakPath)
	return nil
}
