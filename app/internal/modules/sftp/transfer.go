package sftpfs

import (
	"context"
	"io"

	sftpdrv "agent_deck/internal/drivers/sftp"
	"agent_deck/internal/drivers/ssh"
)

// TransferDirection aliases the canonical L2 drivers/sftp TransferDirection type.
type TransferDirection = sftpdrv.TransferDirection

const (
	DirectionUpload     = sftpdrv.DirectionUpload
	DirectionDownload   = sftpdrv.DirectionDownload
	DirectionRemoteCopy = sftpdrv.DirectionRemoteCopy
)

// TransferState aliases the canonical L2 drivers/sftp TransferState type.
type TransferState = sftpdrv.TransferState

const (
	StateQueued    = sftpdrv.StateQueued
	StateRunning   = sftpdrv.StateRunning
	StateCompleted = sftpdrv.StateCompleted
	StateFailed    = sftpdrv.StateFailed
	StateCanceled  = sftpdrv.StateCanceled
)

// ConflictPolicy aliases the canonical L2 drivers/sftp ConflictPolicy type.
type ConflictPolicy = sftpdrv.ConflictPolicy

const (
	ConflictOverwrite      = sftpdrv.ConflictOverwrite
	ConflictSkip           = sftpdrv.ConflictSkip
	ConflictRename         = sftpdrv.ConflictRename
	ConflictOverwriteNewer = sftpdrv.ConflictOverwriteNewer
)

const DefaultPackThreshold = sftpdrv.DefaultPackThreshold

// TransferOptions aliases the canonical L2 drivers/sftp TransferOptions type.
type TransferOptions = sftpdrv.TransferOptions

// DefaultTransferOptions returns the default L2 SFTP transfer options.
func DefaultTransferOptions() TransferOptions {
	return sftpdrv.DefaultTransferOptions()
}

// TransferItem aliases the canonical L2 drivers/sftp TransferItem type.
type TransferItem = sftpdrv.TransferItem

// TransferSpec aliases the canonical L2 drivers/sftp TransferSpec type.
type TransferSpec = sftpdrv.TransferSpec

// TransferQueue aliases the canonical L2 drivers/sftp TransferQueue type.
type TransferQueue = sftpdrv.TransferQueue

// NewTransferQueue constructs a shared L2 SFTP transfer queue.
func NewTransferQueue(mgr *Manager, maxConcurrent int) *TransferQueue {
	return sftpdrv.NewTransferQueue(mgr, maxConcurrent)
}

// ResolveUploadRemoteTarget computes remote target path and display filename for an upload without disk I/O.
func ResolveUploadRemoteTarget(localPath, remoteDir string) (string, string) {
	return sftpdrv.ResolveUploadRemoteTarget(localPath, remoteDir)
}

// ResolveDownloadLocalTarget computes local target path and display filename for a download.
func ResolveDownloadLocalTarget(remotePath, localDir string) (string, string) {
	return sftpdrv.ResolveDownloadLocalTarget(remotePath, localDir)
}

// ResolveRemoteCopyTarget computes remote destination path and display filename for a remote-to-remote copy.
func ResolveRemoteCopyTarget(srcPath, dstDir string) (string, string) {
	return sftpdrv.ResolveRemoteCopyTarget(srcPath, dstDir)
}

// PackAndUploadDir streams a local directory as tar.gz and extracts it remotely.
func PackAndUploadDir(ctx context.Context, lease *sshcore.Lease, localDir, remoteDir string, progressFn func(done, total int64)) error {
	return sftpdrv.PackAndUploadDir(ctx, lease, localDir, remoteDir, progressFn)
}

// PackAndDownloadDir streams a remote directory as tar.gz and extracts it safely locally.
func PackAndDownloadDir(ctx context.Context, lease *sshcore.Lease, remoteDir, localDir string, progressFn func(done, total int64)) error {
	return sftpdrv.PackAndDownloadDir(ctx, lease, remoteDir, localDir, progressFn)
}

// VerifyReaderPrefixMatch compares the first n bytes of src and dst.
func VerifyReaderPrefixMatch(ctx context.Context, src, dst io.Reader, n int64) (bool, error) {
	return sftpdrv.VerifyReaderPrefixMatch(ctx, src, dst, n)
}

// ExtractTarGzipSafe safely extracts a tar.gz stream into destDir.
func ExtractTarGzipSafe(ctx context.Context, r io.Reader, destDir, stripPrefix string, progressFn func(done, total int64)) error {
	return sftpdrv.ExtractTarGzipSafe(ctx, r, destDir, stripPrefix, progressFn)
}

// ReplaceLocalFileAtomic atomically replaces localPath with tmpLocal.
func ReplaceLocalFileAtomic(tmpLocal, localPath string) error {
	return sftpdrv.ReplaceLocalFileAtomic(tmpLocal, localPath)
}

func replaceLocalFileAtomic(tmpLocal, localPath string) error {
	return sftpdrv.ReplaceLocalFileAtomic(tmpLocal, localPath)
}
