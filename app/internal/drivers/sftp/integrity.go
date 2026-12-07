package sftpdrv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
)

const (
	IntegrityVerified = "verified"
	IntegritySizeOnly = "size_only"

	emptySHA256Hex = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// ComputeLocalSHA256 流式计算本地文件的十六进制 SHA-256 摘要
func ComputeLocalSHA256(localPath string) (string, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ComputeLocalPrefixSHA256 流式计算可读本地源前 [0, offset) 字节的 SHA-256 摘要（用于断点续传零网络前缀校验）
func ComputeLocalPrefixSHA256(ctx context.Context, r io.ReadSeeker, offset int64) (string, error) {
	if offset < 0 {
		return "", fmt.Errorf("invalid prefix offset %d", offset)
	}
	if offset == 0 {
		return emptySHA256Hex, nil
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 64*1024)
	remaining := offset
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		want := int64(len(buf))
		if remaining < want {
			want = remaining
		}
		n, err := io.ReadFull(r, buf[:want])
		if n > 0 {
			_, _ = h.Write(buf[:n])
			remaining -= int64(n)
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ParseSHA256DigestLine 从 sha256sum / shasum / openssl 输出中严格解析 64 位十六进制 SHA-256 摘要
func ParseSHA256DigestLine(output string) (digest string, toolAvailable bool) {
	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if line == "__NO_SHA256__" {
			return "", false
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		cand := strings.TrimPrefix(fields[0], `\`)
		if isHexSHA256(cand) {
			return strings.ToLower(cand), true
		}
		// 兼容 openssl 默认格式: SHA256(path)= <64-hex>
		if idx := strings.LastIndex(line, "="); idx >= 0 {
			tail := strings.TrimSpace(line[idx+1:])
			if isHexSHA256(tail) {
				return strings.ToLower(tail), true
			}
		}
	}
	return "", false
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ComputeRemoteSHA256 通过常量 POSIX 脚本与 stdin 传入路径计算远端文件 SHA-256（零 shell 注入风险）；
// 若远端缺少 sha256sum/shasum/openssl，返回 available=false 以便上层降级标注为已校大小。
func ComputeRemoteSHA256(ctx context.Context, lease *sshcore.Lease, remotePath string) (digest string, available bool, err error) {
	if lease == nil || lease.IsClosed() {
		return "", false, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	if strings.ContainsAny(remotePath, "\r\n\x00") {
		return "", false, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	sess, err := lease.NewAuxiliarySession(runCtx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = sess.Close() }()

	var stdout, stderr bytes.Buffer
	sess.Stdin = strings.NewReader(remotePath + "\n")
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	const script = `sh -c 'IFS= read -r P; case "$P" in "~") P="$HOME" ;; "~/"*) P="$HOME/${P#\~/}" ;; esac; if command -v sha256sum >/dev/null 2>&1; then sha256sum -- "$P"; elif command -v shasum >/dev/null 2>&1; then shasum -a 256 -- "$P"; elif command -v openssl >/dev/null 2>&1; then openssl dgst -sha256 -r -- "$P"; else echo "__NO_SHA256__"; fi'`
	runDone := make(chan error, 1)
	go func() {
		runDone <- sess.Run(script)
	}()

	select {
	case <-runCtx.Done():
		_ = sess.Close()
		return "", false, runCtx.Err()
	case rerr := <-runDone:
		out := stdout.String()
		if dig, ok := ParseSHA256DigestLine(out); ok {
			return dig, true, nil
		}
		if strings.Contains(out, "__NO_SHA256__") {
			return "", false, nil
		}
		if rerr != nil {
			// 远端拒绝 exec 或受限设备（如纯 SFTP chroot / 交换机）降级为 size_only 而非误报损坏
			return "", false, nil
		}
		return "", false, nil
	}
}

// ComputeRemotePrefixSHA256 通过常量 POSIX 脚本与 stdin 传入 offset/路径在远端本地计算前 [0, offset) 字节 SHA-256（零 shell 注入风险）。
// 若远端拒绝 exec、不支持 head -c 或缺少 sha256sum/shasum/openssl，返回 available=false 以便上层平滑回退流式前缀比对。
func ComputeRemotePrefixSHA256(ctx context.Context, lease *sshcore.Lease, remotePath string, offset int64) (digest string, available bool, err error) {
	if offset < 0 || strings.ContainsAny(remotePath, "\r\n\x00") {
		return "", false, nil
	}
	if offset == 0 {
		return emptySHA256Hex, true, nil
	}
	if lease == nil || lease.IsClosed() {
		return "", false, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	runCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	sess, err := lease.NewAuxiliarySession(runCtx)
	if err != nil {
		return "", false, nil
	}
	defer func() { _ = sess.Close() }()

	var stdout, stderr bytes.Buffer
	sess.Stdin = strings.NewReader(strconv.FormatInt(offset, 10) + "\n" + remotePath + "\n")
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	const script = `sh -c 'IFS= read -r OFF; IFS= read -r P; case "$P" in "~") P="$HOME" ;; "~/"*) P="$HOME/${P#\~/}" ;; esac; test -r "$P" || exit 2; if printf x | head -c 1 >/dev/null 2>&1; then if command -v sha256sum >/dev/null 2>&1; then head -c "$OFF" -- "$P" | sha256sum; elif command -v shasum >/dev/null 2>&1; then head -c "$OFF" -- "$P" | shasum -a 256; elif command -v openssl >/dev/null 2>&1; then head -c "$OFF" -- "$P" | openssl dgst -sha256 -r; else echo "__NO_SHA256__"; fi; else echo "__NO_SHA256__"; fi'`
	runDone := make(chan error, 1)
	go func() {
		runDone <- sess.Run(script)
	}()

	select {
	case <-runCtx.Done():
		_ = sess.Close()
		return "", false, runCtx.Err()
	case rerr := <-runDone:
		out := stdout.String()
		if strings.Contains(out, "__NO_SHA256__") {
			return "", false, nil
		}
		if rerr != nil {
			return "", false, nil
		}
		if dig, ok := ParseSHA256DigestLine(out); ok {
			// POSIX sh 无 pipefail：若 offset>0 却得到 0 字节摘要说明 head 异常未输出数据，回退流式校验
			if offset > 0 && strings.EqualFold(dig, emptySHA256Hex) {
				return "", false, nil
			}
			return dig, true, nil
		}
		return "", false, nil
	}
}

// VerifyDualEndSHA256 校验本地与远端文件 SHA-256 摘要一致性；不一致时返回明确校验错误阻止原子提交
func VerifyDualEndSHA256(ctx context.Context, lease *sshcore.Lease, localPath, remotePath, knownLocalDigest string) (status, digest string, err error) {
	localHex := strings.ToLower(strings.TrimSpace(knownLocalDigest))
	if localHex == "" {
		localHex, err = ComputeLocalSHA256(localPath)
		if err != nil {
			return "", "", err
		}
	}
	remoteHex, available, rerr := ComputeRemoteSHA256(ctx, lease, remotePath)
	if rerr != nil {
		return "", "", rerr
	}
	if !available {
		return IntegritySizeOnly, localHex, nil
	}
	if !strings.EqualFold(localHex, remoteHex) {
		return "", "", fmt.Errorf("SHA-256 mismatch (local %s != remote %s)", shortHash12(localHex), shortHash12(remoteHex))
	}
	return IntegrityVerified, localHex, nil
}

// VerifyRemoteToRemoteSHA256 并发校验两台远端主机文件 SHA-256 摘要一致性；
// 若任一端缺少校验工具或不支持 exec 则降级为 size_only，摘要不一致时返回错误阻止提交。
func VerifyRemoteToRemoteSHA256(ctx context.Context, srcLease, dstLease *sshcore.Lease, srcPath, dstPath string) (status, digest string, err error) {
	if srcLease == nil || dstLease == nil {
		return IntegritySizeOnly, "", nil
	}
	var (
		srcHex, dstHex     string
		srcAvail, dstAvail bool
		srcErr, dstErr     error
		wg                 sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcHex, srcAvail, srcErr = ComputeRemoteSHA256(ctx, srcLease, srcPath)
	}()
	go func() {
		defer wg.Done()
		dstHex, dstAvail, dstErr = ComputeRemoteSHA256(ctx, dstLease, dstPath)
	}()
	wg.Wait()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if srcErr != nil {
		return "", "", srcErr
	}
	if dstErr != nil {
		return "", "", dstErr
	}
	if !srcAvail || !dstAvail {
		return IntegritySizeOnly, "", nil
	}
	if !strings.EqualFold(srcHex, dstHex) {
		return "", "", fmt.Errorf("SHA-256 mismatch (source %s != destination %s)", shortHash12(srcHex), shortHash12(dstHex))
	}
	return IntegrityVerified, srcHex, nil
}

func shortHash12(h string) string {
	if len(h) <= 12 {
		return h
	}
	return h[:12]
}
