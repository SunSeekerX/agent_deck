package sftpdrv

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
)

const maxSCPHeaderLineBytes = 4096

// IsSFTPSubsystemUnavailable 判断错误是否表明远端主机/网络设备未开启 SFTP 子系统（适合自动回退纯 Go SCP）
func IsSFTPSubsystemUnavailable(err error) bool {
	if err == nil {
		return false
	}
	lo := strings.ToLower(err.Error())
	return strings.Contains(lo, "subsystem request failed") ||
		strings.Contains(lo, "sftp subsystem") ||
		strings.Contains(lo, "ssh: subsystem") ||
		strings.Contains(lo, "failed to start sftp")
}

// QuoteSCPRemotePath 以安全 POSIX 单引号包裹远端 SCP 目标路径，支持前导 ~/ 主目录展开并拒绝换行与 NUL 字符防注入
func QuoteSCPRemotePath(remotePath string) (string, error) {
	p := remotePath
	if strings.TrimSpace(p) == "" {
		return "", i18n.NewError("t_err_sftp_scp_invalid_path", "Invalid SCP remote path", nil, nil)
	}
	if strings.ContainsAny(p, "\r\n\x00") {
		return "", i18n.NewError("t_err_sftp_scp_invalid_path", "Invalid SCP remote path", nil, nil)
	}
	if p == "~" {
		return "~", nil
	}
	if strings.HasPrefix(p, "~/") {
		rest := p[2:]
		if rest == "" {
			return "~/", nil
		}
		return "~/" + "'" + strings.ReplaceAll(rest, "'", `'\''`) + "'", nil
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'", nil
}

// ParseSCPFileHeader 严格校验 SCP 协议文件头（C<mode> <size> <name>），防止路径穿越、畸形长度与超长头攻击
func ParseSCPFileHeader(line string) (mode os.FileMode, size int64, name string, err error) {
	if len(line) == 0 || len(line) > maxSCPHeaderLineBytes {
		return 0, 0, "", fmt.Errorf("invalid SCP header length")
	}
	trimmed := strings.TrimRight(line, "\r\n")
	if len(trimmed) < 6 || trimmed[0] != 'C' {
		return 0, 0, "", fmt.Errorf("unexpected SCP header: %q", trimmed)
	}
	rest := trimmed[1:]
	sp1 := strings.IndexByte(rest, ' ')
	if sp1 <= 0 {
		return 0, 0, "", fmt.Errorf("malformed SCP mode field")
	}
	modeStr := rest[:sp1]
	rest2 := rest[sp1+1:]
	sp2 := strings.IndexByte(rest2, ' ')
	if sp2 <= 0 {
		return 0, 0, "", fmt.Errorf("malformed SCP size field")
	}
	sizeStr := rest2[:sp2]
	fileName := rest2[sp2+1:]

	modeVal, merr := strconv.ParseUint(modeStr, 8, 32)
	if merr != nil {
		return 0, 0, "", fmt.Errorf("invalid SCP file mode %q: %w", modeStr, merr)
	}
	sz, serr := strconv.ParseInt(sizeStr, 10, 64)
	if serr != nil || sz < 0 {
		return 0, 0, "", fmt.Errorf("invalid SCP file size %q", sizeStr)
	}
	if fileName == "" || fileName == "." || fileName == ".." ||
		strings.ContainsAny(fileName, "/\\\x00") {
		return 0, 0, "", fmt.Errorf("unsafe SCP filename %q", fileName)
	}
	return os.FileMode(modeVal & 0o777), sz, fileName, nil
}

func readSCPAck(r *bufio.Reader) error {
	b, err := r.ReadByte()
	if err != nil {
		return err
	}
	switch b {
	case 0:
		return nil
	case 1, 2:
		msg, _ := readBoundedSCPLine(r)
		return fmt.Errorf("remote SCP error (%d): %s", b, strings.TrimSpace(msg))
	default:
		return fmt.Errorf("unexpected SCP status byte: 0x%02x", b)
	}
}

func readBoundedSCPLine(r *bufio.Reader) (string, error) {
	var buf strings.Builder
	for buf.Len() < maxSCPHeaderLineBytes {
		b, err := r.ReadByte()
		if err != nil {
			return buf.String(), err
		}
		if b == '\n' {
			return buf.String(), nil
		}
		buf.WriteByte(b)
	}
	return "", fmt.Errorf("SCP protocol line exceeded %d bytes", maxSCPHeaderLineBytes)
}

// SCPUploadFile 通过现有 SSH 连接的独立 exec 通道执行纯 Go SCP 上传（scp -t），无需远端开启 SFTP 子系统
func SCPUploadFile(
	ctx context.Context,
	lease *sshcore.Lease,
	localPath string,
	remotePath string,
	onProgress func(done, total int64),
) (localSHA256 string, err error) {
	if lease == nil || lease.IsClosed() {
		return "", i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	fi, err := os.Stat(localPath)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return "", i18n.NewError("t_err_sftp_scp_dir_unsupported", "SCP fallback supports single file transfer only", nil, nil)
	}
	quoted, err := QuoteSCPRemotePath(remotePath)
	if err != nil {
		return "", err
	}

	src, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = sess.Close() }()

	// 取消监听协程在 sess.Start 之前启动，确保远端不响应 exec 请求时也能立即关闭通道释放传输槽位
	doneStop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-doneStop:
		}
	}()
	defer close(doneStop)

	stdin, err := sess.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := sess.Start("scp -t -- " + quoted); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}

	br := bufio.NewReaderSize(stdout, 8192)
	if err := readSCPAck(br); err != nil {
		return "", err
	}

	perm := fi.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	baseName := path.Base(strings.ReplaceAll(remotePath, `\`, "/"))
	if baseName == "" || baseName == "." || baseName == "/" || baseName == "~" {
		baseName = filepath.Base(localPath)
	}
	header := fmt.Sprintf("C%04o %d %s\n", perm, fi.Size(), baseName)
	if _, err := io.WriteString(stdin, header); err != nil {
		return "", err
	}
	if err := readSCPAck(br); err != nil {
		return "", err
	}

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var done int64
	lastEmit := time.Now()
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := stdin.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = hasher.Write(buf[:n])
			done += int64(n)
			if onProgress != nil && (time.Since(lastEmit) >= 120*time.Millisecond || done >= fi.Size()) {
				lastEmit = time.Now()
				onProgress(done, fi.Size())
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return "", rerr
		}
	}
	if _, err := stdin.Write([]byte{0}); err != nil {
		return "", err
	}
	if err := readSCPAck(br); err != nil {
		return "", err
	}
	_ = stdin.Close()
	if err := sess.Wait(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// SCPDownloadFile 通过现有 SSH 连接的独立 exec 通道执行纯 Go SCP 下载（scp -f），原子写入本地目标路径
func SCPDownloadFile(
	ctx context.Context,
	lease *sshcore.Lease,
	remotePath string,
	localPath string,
	onProgress func(done, total int64),
) (localSHA256 string, totalSize int64, err error) {
	tmpLocal := localPath + ".agentdeck.scp.part"
	localHex, size, mode, err := scpDownloadToTemp(ctx, lease, remotePath, tmpLocal, onProgress)
	if err != nil {
		return "", 0, err
	}
	if mode != 0 {
		_ = os.Chmod(tmpLocal, mode)
	}
	if err := replaceLocalFileAtomic(tmpLocal, localPath); err != nil {
		_ = os.Remove(tmpLocal)
		return "", 0, err
	}
	return localHex, size, nil
}

// scpDownloadToTemp 将远端文件经 SCP 下载至本地临时文件 tmpLocal，不提交覆盖最终路径（供上层先校验 SHA-256 再原子提交）
func scpDownloadToTemp(
	ctx context.Context,
	lease *sshcore.Lease,
	remotePath string,
	tmpLocal string,
	onProgress func(done, total int64),
) (localSHA256 string, totalSize int64, mode os.FileMode, err error) {
	if lease == nil || lease.IsClosed() {
		return "", 0, 0, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	quoted, err := QuoteSCPRemotePath(remotePath)
	if err != nil {
		return "", 0, 0, err
	}
	if err := os.MkdirAll(filepath.Dir(tmpLocal), 0o755); err != nil {
		return "", 0, 0, err
	}
	if err := ctx.Err(); err != nil {
		return "", 0, 0, err
	}

	sess, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _ = sess.Close() }()

	// 取消监听协程在 sess.Start 之前启动，确保远端挂起不回复 exec 请求时可立刻取消并释放槽位
	doneStop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-doneStop:
		}
	}()
	defer close(doneStop)

	stdin, err := sess.StdinPipe()
	if err != nil {
		return "", 0, 0, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return "", 0, 0, err
	}
	if err := sess.Start("scp -f -- " + quoted); err != nil {
		if ctx.Err() != nil {
			return "", 0, 0, ctx.Err()
		}
		return "", 0, 0, err
	}

	br := bufio.NewReaderSize(stdout, 32*1024)
	// 发送初始就绪 ACK
	if _, err := stdin.Write([]byte{0}); err != nil {
		return "", 0, 0, err
	}

	var size int64
	for {
		firstByte, rerr := br.ReadByte()
		if rerr != nil {
			if ctx.Err() != nil {
				return "", 0, 0, ctx.Err()
			}
			return "", 0, 0, rerr
		}
		if firstByte == 1 || firstByte == 2 {
			msg, _ := readBoundedSCPLine(br)
			return "", 0, 0, fmt.Errorf("remote SCP error (%d): %s", firstByte, strings.TrimSpace(msg))
		}
		restLine, lerr := readBoundedSCPLine(br)
		if lerr != nil {
			if ctx.Err() != nil {
				return "", 0, 0, ctx.Err()
			}
			return "", 0, 0, lerr
		}
		fullLine := string(firstByte) + restLine
		if firstByte == 'T' {
			// 时间戳记录：应答 0 继续读取 C 文件头
			if _, werr := stdin.Write([]byte{0}); werr != nil {
				return "", 0, 0, werr
			}
			continue
		}
		var perr error
		mode, size, _, perr = ParseSCPFileHeader(fullLine)
		if perr != nil {
			return "", 0, 0, perr
		}
		break
	}

	// 确认开始接收文件内容
	if _, err := stdin.Write([]byte{0}); err != nil {
		return "", 0, 0, err
	}

	dst, err := os.OpenFile(tmpLocal, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, 0, err
	}
	cleanup := func() {
		_ = dst.Close()
		_ = os.Remove(tmpLocal)
	}

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var done int64
	lastEmit := time.Now()
	for done < size {
		if ctx.Err() != nil {
			cleanup()
			return "", 0, 0, ctx.Err()
		}
		want := int64(len(buf))
		if rem := size - done; rem < want {
			want = rem
		}
		n, rerr := br.Read(buf[:want])
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				cleanup()
				return "", 0, 0, werr
			}
			_, _ = hasher.Write(buf[:n])
			done += int64(n)
			if onProgress != nil && (time.Since(lastEmit) >= 120*time.Millisecond || done >= size) {
				lastEmit = time.Now()
				onProgress(done, size)
			}
		}
		if rerr != nil {
			cleanup()
			if ctx.Err() != nil {
				return "", 0, 0, ctx.Err()
			}
			return "", 0, 0, rerr
		}
	}

	if err := readSCPAck(br); err != nil {
		cleanup()
		return "", 0, 0, err
	}
	_, _ = stdin.Write([]byte{0})
	_ = stdin.Close()

	if err := dst.Sync(); err != nil {
		cleanup()
		return "", 0, 0, err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpLocal)
		return "", 0, 0, err
	}
	if err := sess.Wait(); err != nil {
		_ = os.Remove(tmpLocal)
		if ctx.Err() != nil {
			return "", 0, 0, ctx.Err()
		}
		return "", 0, 0, err
	}
	return hex.EncodeToString(hasher.Sum(nil)), size, mode, nil
}

type remoteFileStat struct {
	exists  bool
	isDir   bool
	size    int64
	modTime time.Time
	known   bool
}

func runPOSIXExecWithStdin(ctx context.Context, lease *sshcore.Lease, script, stdinData string, timeout time.Duration) (string, error) {
	if lease == nil || lease.IsClosed() {
		return "", i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sess, err := lease.NewAuxiliarySession(runCtx)
	if err != nil {
		return "", err
	}
	defer func() { _ = sess.Close() }()

	var stdout, stderr bytes.Buffer
	sess.Stdin = strings.NewReader(stdinData)
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(script)
	}()

	select {
	case <-runCtx.Done():
		_ = sess.Close()
		return "", runCtx.Err()
	case rerr := <-done:
		if rerr != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return stdout.String(), fmt.Errorf("%w: %s", rerr, msg)
			}
			return stdout.String(), rerr
		}
		return stdout.String(), nil
	}
}

func statRemoteFilePOSIX(ctx context.Context, lease *sshcore.Lease, remotePath string) (remoteFileStat, error) {
	if strings.ContainsAny(remotePath, "\r\n\x00") {
		return remoteFileStat{}, i18n.NewError("t_err_sftp_scp_invalid_path", "Invalid SCP remote path", nil, nil)
	}
	const script = `sh -c 'IFS= read -r P; case "$P" in "~") P="$HOME" ;; "~/"*) P="$HOME/${P#\~/}" ;; esac; if [ ! -e "$P" ]; then echo "__MISSING__"; elif [ -d "$P" ]; then echo "__DIR__"; else MT=$(stat -c "%Y" -- "$P" 2>/dev/null || stat -f "%m" -- "$P" 2>/dev/null || date -r "$P" "+%s" 2>/dev/null || echo 0); SZ=$(stat -c "%s" -- "$P" 2>/dev/null || stat -f "%z" -- "$P" 2>/dev/null || echo 0); printf "__FILE__ %s %s\n" "$MT" "$SZ"; fi'`
	out, err := runPOSIXExecWithStdin(ctx, lease, script, remotePath+"\n", 15*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return remoteFileStat{}, ctx.Err()
		}
		return remoteFileStat{known: false}, nil
	}
	for _, raw := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "__MISSING__":
			return remoteFileStat{exists: false, known: true}, nil
		case line == "__DIR__":
			return remoteFileStat{exists: true, isDir: true, known: true}, nil
		case strings.HasPrefix(line, "__FILE__"):
			fields := strings.Fields(line)
			var mt int64
			var sz int64
			if len(fields) >= 2 {
				mt, _ = strconv.ParseInt(fields[1], 10, 64)
			}
			if len(fields) >= 3 {
				sz, _ = strconv.ParseInt(fields[2], 10, 64)
			}
			var modTime time.Time
			if mt > 0 {
				modTime = time.Unix(mt, 0)
			}
			return remoteFileStat{exists: true, size: sz, modTime: modTime, known: true}, nil
		}
	}
	return remoteFileStat{known: false}, nil
}

func findUniqueRemotePathPOSIX(ctx context.Context, lease *sshcore.Lease, target string) (string, error) {
	dir := path.Dir(target)
	base := path.Base(target)
	for i := 1; i <= 10000; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		cand := formatRenamedFileName(base, i)
		if dir != "" && dir != "." {
			cand = path.Join(dir, cand)
		}
		st, err := statRemoteFilePOSIX(ctx, lease, cand)
		if err != nil {
			return "", err
		}
		if !st.known {
			return "", fmt.Errorf("remote host does not support SCP conflict rename probing")
		}
		if !st.exists {
			return cand, nil
		}
	}
	return "", i18n.NewError("t_err_sftp_rename_exhausted", "Unable to generate a unique destination filename", nil, nil)
}

func moveRemoteFilePOSIX(ctx context.Context, lease *sshcore.Lease, srcRemote, dstRemote string) error {
	if strings.ContainsAny(srcRemote, "\r\n\x00") || strings.ContainsAny(dstRemote, "\r\n\x00") {
		return i18n.NewError("t_err_sftp_scp_invalid_path", "Invalid SCP remote path", nil, nil)
	}
	const script = `sh -c 'IFS= read -r S; IFS= read -r D; case "$S" in "~") S="$HOME" ;; "~/"*) S="$HOME/${S#\~/}" ;; esac; case "$D" in "~") D="$HOME" ;; "~/"*) D="$HOME/${D#\~/}" ;; esac; if [ -d "$D" ]; then echo "destination is a directory" >&2; exit 1; fi; mv -f -- "$S" "$D"'`
	_, err := runPOSIXExecWithStdin(ctx, lease, script, srcRemote+"\n"+dstRemote+"\n", 20*time.Second)
	return err
}

func removeRemoteFilePOSIX(ctx context.Context, lease *sshcore.Lease, remotePath string) error {
	if strings.ContainsAny(remotePath, "\r\n\x00") {
		return nil
	}
	const script = `sh -c 'IFS= read -r P; case "$P" in "~") P="$HOME" ;; "~/"*) P="$HOME/${P#\~/}" ;; esac; rm -f -- "$P"'`
	_, err := runPOSIXExecWithStdin(ctx, lease, script, remotePath+"\n", 15*time.Second)
	return err
}

func buildSCPRemoteTempPath(remotePath, jobID string) string {
	dir := path.Dir(remotePath)
	name := ".agentdeck.scp." + jobID + ".tmp"
	if dir == "" || dir == "." {
		return name
	}
	return path.Join(dir, name)
}
