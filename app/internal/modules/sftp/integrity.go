package sftpfs

import (
	"context"
	"io"

	sftpdrv "agent_deck/internal/drivers/sftp"
	"agent_deck/internal/drivers/ssh"
)

const (
	IntegrityVerified = sftpdrv.IntegrityVerified
	IntegritySizeOnly = sftpdrv.IntegritySizeOnly
)

// ComputeLocalSHA256 流式计算本地文件的十六进制 SHA-256 摘要
func ComputeLocalSHA256(localPath string) (string, error) {
	return sftpdrv.ComputeLocalSHA256(localPath)
}

// ComputeLocalPrefixSHA256 流式计算可读本地源前 [0, offset) 字节的 SHA-256 摘要
func ComputeLocalPrefixSHA256(ctx context.Context, r io.ReadSeeker, offset int64) (string, error) {
	return sftpdrv.ComputeLocalPrefixSHA256(ctx, r, offset)
}

// ParseSHA256DigestLine 从 sha256sum / shasum / openssl 输出中严格解析 64 位十六进制 SHA-256 摘要
func ParseSHA256DigestLine(output string) (digest string, toolAvailable bool) {
	return sftpdrv.ParseSHA256DigestLine(output)
}

// ComputeRemoteSHA256 通过常量 POSIX 脚本与 stdin 传入路径计算远端文件 SHA-256
func ComputeRemoteSHA256(ctx context.Context, lease *sshcore.Lease, remotePath string) (digest string, available bool, err error) {
	return sftpdrv.ComputeRemoteSHA256(ctx, lease, remotePath)
}

// ComputeRemotePrefixSHA256 计算远端文件前 [0, offset) 字节的 SHA-256 摘要
func ComputeRemotePrefixSHA256(ctx context.Context, lease *sshcore.Lease, remotePath string, offset int64) (digest string, available bool, err error) {
	return sftpdrv.ComputeRemotePrefixSHA256(ctx, lease, remotePath, offset)
}

// VerifyDualEndSHA256 校验本地与远端文件 SHA-256 摘要一致性
func VerifyDualEndSHA256(ctx context.Context, lease *sshcore.Lease, localPath, remotePath, knownLocalDigest string) (status, digest string, err error) {
	return sftpdrv.VerifyDualEndSHA256(ctx, lease, localPath, remotePath, knownLocalDigest)
}

// VerifyRemoteToRemoteSHA256 并发校验两台远端主机文件 SHA-256 摘要一致性
func VerifyRemoteToRemoteSHA256(ctx context.Context, srcLease, dstLease *sshcore.Lease, srcPath, dstPath string) (status, digest string, err error) {
	return sftpdrv.VerifyRemoteToRemoteSHA256(ctx, srcLease, dstLease, srcPath, dstPath)
}
