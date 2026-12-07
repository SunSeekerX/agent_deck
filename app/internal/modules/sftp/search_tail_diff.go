package sftpfs

import (
	"context"

	sftpdrv "agent_deck/internal/drivers/sftp"
	"agent_deck/internal/drivers/ssh"
)

// RemoteSearchHit aliases the canonical L2 drivers/sftp RemoteSearchHit type.
type RemoteSearchHit = sftpdrv.RemoteSearchHit

// TailStream aliases the canonical L2 drivers/sftp TailStream type.
type TailStream = sftpdrv.TailStream

// SyncDiffKind aliases the canonical L2 drivers/sftp SyncDiffKind type.
type SyncDiffKind = sftpdrv.SyncDiffKind

const (
	DiffLocalOnly   = sftpdrv.DiffLocalOnly
	DiffRemoteOnly  = sftpdrv.DiffRemoteOnly
	DiffLocalNewer  = sftpdrv.DiffLocalNewer
	DiffRemoteNewer = sftpdrv.DiffRemoteNewer
	DiffSizeDiff    = sftpdrv.DiffSizeDiff
	DiffSame        = sftpdrv.DiffSame
)

// DirDiffItem aliases the canonical L2 drivers/sftp DirDiffItem type.
type DirDiffItem = sftpdrv.DirDiffItem

// DiffLine aliases the canonical L2 drivers/sftp DiffLine type.
type DiffLine = sftpdrv.DiffLine

// SearchRemoteFiles searches remote files or contents via find/grep.
func SearchRemoteFiles(ctx context.Context, lease *sshcore.Lease, rootDir, query string, searchContent bool, maxResults int) ([]RemoteSearchHit, error) {
	return sftpdrv.SearchRemoteFiles(ctx, lease, rootDir, query, searchContent, maxResults)
}

// ReadRemoteTailLines reads the trailing lines of a remote file.
func ReadRemoteTailLines(ctx context.Context, lease *sshcore.Lease, remotePath string, lines int) (string, error) {
	return sftpdrv.ReadRemoteTailLines(ctx, lease, remotePath, lines)
}

// StartRemoteTailFollow streams real-time tail output from a remote file.
func StartRemoteTailFollow(ctx context.Context, lease *sshcore.Lease, remotePath string, lines int, onLine func(string)) (*TailStream, error) {
	return sftpdrv.StartRemoteTailFollow(ctx, lease, remotePath, lines, onLine)
}

// CompareLocalAndRemoteDir compares a local directory with a remote directory.
func CompareLocalAndRemoteDir(ctx context.Context, mgr *Manager, lease *sshcore.Lease, localDir, remoteDir string, maxDepth int) ([]DirDiffItem, error) {
	return sftpdrv.CompareLocalAndRemoteDir(ctx, mgr, lease, localDir, remoteDir, maxDepth)
}

// ComputeUnifiedDiff computes Myers line-level diff lines and unified diff text.
func ComputeUnifiedDiff(oldLabel, newLabel, oldText, newText string) ([]DiffLine, string) {
	return sftpdrv.ComputeUnifiedDiff(oldLabel, newLabel, oldText, newText)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
