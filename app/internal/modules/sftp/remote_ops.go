package sftpfs

import (
	"context"

	sftpdrv "agent_deck/internal/drivers/sftp"
	"agent_deck/internal/drivers/ssh"
)

// RemoteReplacer aliases the canonical L2 drivers/sftp RemoteReplacer interface.
type RemoteReplacer = sftpdrv.RemoteReplacer

// RemoteCompress compresses remote paths into an archive via auxiliary SSH channel.
func RemoteCompress(ctx context.Context, lease *sshcore.Lease, srcPaths []string, archivePath string, format string) error {
	return sftpdrv.RemoteCompress(ctx, lease, srcPaths, archivePath, format)
}

// RemoteExtract extracts a remote archive into destDir via auxiliary SSH channel.
func RemoteExtract(ctx context.Context, lease *sshcore.Lease, archivePath, destDir string) error {
	return sftpdrv.RemoteExtract(ctx, lease, archivePath, destDir)
}

// RemoteSearch searches remote filenames or contents via auxiliary SSH channel.
func RemoteSearch(ctx context.Context, lease *sshcore.Lease, rootDir, query string, searchContent bool, maxHits int) ([]RemoteSearchHit, error) {
	return sftpdrv.RemoteSearch(ctx, lease, rootDir, query, searchContent, maxHits)
}

// CopyRemoteToRemote streams a file or directory between two remote SFTP hosts.
func CopyRemoteToRemote(
	ctx context.Context,
	srcMgr *Manager,
	srcLease *sshcore.Lease,
	srcPath string,
	dstLease *sshcore.Lease,
	dstPath string,
	progressFn func(done, total int64),
) error {
	return sftpdrv.CopyRemoteToRemote(ctx, srcMgr, srcLease, srcPath, dstLease, dstPath, progressFn)
}

// CopyRemoteToRemoteWithOptions streams a file or directory between two remote SFTP hosts with transfer options.
func CopyRemoteToRemoteWithOptions(
	ctx context.Context,
	srcMgr *Manager,
	srcLease *sshcore.Lease,
	srcPath string,
	dstLease *sshcore.Lease,
	dstPath string,
	opts TransferOptions,
	progressFn func(done, total int64),
) error {
	return sftpdrv.CopyRemoteToRemoteWithOptions(ctx, srcMgr, srcLease, srcPath, dstLease, dstPath, opts, progressFn)
}

// SafeReplaceRemoteFile atomically replaces dstPath with tmpPath with backup-and-rollback safety.
func SafeReplaceRemoteFile(cli RemoteReplacer, tmpPath, dstPath string, dstExists bool) error {
	return sftpdrv.SafeReplaceRemoteFile(cli, tmpPath, dstPath, dstExists)
}
