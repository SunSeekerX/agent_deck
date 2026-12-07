package ui

import (
	"context"
	"io"
	"io/fs"

	sftpdrv "agent_deck/internal/drivers/sftp"
	sshcore "agent_deck/internal/drivers/ssh"
)

// Thin L3->L2 bridge to the canonical internal/drivers/sftp driver package.
// Eliminates the duplicated SFTP protocol implementation while keeping all SSH UI callers intact.

const (
	sftpDefaultMaxEditBytes  = sftpdrv.DefaultMaxEditBytes
	sftpDefaultPackThreshold = sftpdrv.DefaultPackThreshold
	sftpRemotePathPrefix     = sftpdrv.RemotePathPrefix

	sftpDirectionUpload     = sftpdrv.DirectionUpload
	sftpDirectionDownload   = sftpdrv.DirectionDownload
	sftpDirectionRemoteCopy = sftpdrv.DirectionRemoteCopy

	sftpStateQueued    = sftpdrv.StateQueued
	sftpStateRunning   = sftpdrv.StateRunning
	sftpStateCompleted = sftpdrv.StateCompleted
	sftpStateFailed    = sftpdrv.StateFailed
	sftpStateCanceled  = sftpdrv.StateCanceled

	sftpConflictOverwrite      = sftpdrv.ConflictOverwrite
	sftpConflictSkip           = sftpdrv.ConflictSkip
	sftpConflictRename         = sftpdrv.ConflictRename
	sftpConflictOverwriteNewer = sftpdrv.ConflictOverwriteNewer

	sftpDiffLocalOnly   = sftpdrv.DiffLocalOnly
	sftpDiffRemoteOnly  = sftpdrv.DiffRemoteOnly
	sftpDiffLocalNewer  = sftpdrv.DiffLocalNewer
	sftpDiffRemoteNewer = sftpdrv.DiffRemoteNewer
	sftpDiffSizeDiff    = sftpdrv.DiffSizeDiff
	sftpDiffSame        = sftpdrv.DiffSame
)

type (
	sftpEntry                 = sftpdrv.Entry
	sftpManager               = sftpdrv.Manager
	sftpTransferDirection     = sftpdrv.TransferDirection
	sftpTransferState         = sftpdrv.TransferState
	sftpConflictPolicy        = sftpdrv.ConflictPolicy
	sftpTransferOptions       = sftpdrv.TransferOptions
	sftpTransferItem          = sftpdrv.TransferItem
	sftpTransferQueue         = sftpdrv.TransferQueue
	sftpRemoteSearchHit       = sftpdrv.RemoteSearchHit
	sftpTailStream            = sftpdrv.TailStream
	sftpSyncDiffKind          = sftpdrv.SyncDiffKind
	sftpDirDiffItem           = sftpdrv.DirDiffItem
	sftpDiffLine              = sftpdrv.DiffLine
	sftpExternalEditConflict  = sftpdrv.ExternalEditConflict
	sftpExternalEditSession   = sftpdrv.ExternalEditSession
	sftpExternalEditorOption  = sftpdrv.ExternalEditorOption
	sftpExternalEditManager   = sftpdrv.ExternalEditManager
	sftpRemoteFileOps         = sftpdrv.RemoteFileOps
	sftpRemoteMCPServer       = sftpdrv.RemoteMCPServer
	sftpRemoteDiscoveryResult = sftpdrv.RemoteDiscoveryResult
	sftpRemoteReplacer        = sftpdrv.RemoteReplacer
)

func sftpNewManager() *sftpManager {
	return sftpdrv.NewManager()
}

func sftpResolvePath(raw, home string) string {
	return sftpdrv.ResolvePath(raw, home)
}

func sftpParsePOSIXOctalMode(raw string) (fs.FileMode, error) {
	return sftpdrv.ParsePOSIXOctalMode(raw)
}

func sftpFormatPOSIXOctalMode(mode fs.FileMode) string {
	return sftpdrv.FormatPOSIXOctalMode(mode)
}

func sftpDefaultTransferOptions() sftpTransferOptions {
	return sftpdrv.DefaultTransferOptions()
}

func sftpNewTransferQueue(mgr *sftpManager, maxConcurrent int) *sftpTransferQueue {
	return sftpdrv.NewTransferQueue(mgr, maxConcurrent)
}

func sftpNewExternalEditManager() *sftpExternalEditManager {
	return sftpdrv.NewExternalEditManager()
}

func sftpDetectAvailableExternalEditors() []sftpExternalEditorOption {
	return sftpdrv.DetectAvailableExternalEditors()
}

func sftpIsExternalEditConflict(err error) bool {
	return sftpdrv.IsExternalEditConflict(err)
}

func sftpFormatRemoteURI(hostID, remotePath string) string {
	return sftpdrv.FormatRemoteURI(hostID, remotePath)
}

func sftpParseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	return sftpdrv.ParseRemoteURI(uri)
}

func sftpSearchRemoteFiles(ctx context.Context, lease *sshcore.Lease, rootDir, query string, searchContent bool, maxResults int) ([]sftpRemoteSearchHit, error) {
	return sftpdrv.SearchRemoteFiles(ctx, lease, rootDir, query, searchContent, maxResults)
}

func sftpReadRemoteTailLines(ctx context.Context, lease *sshcore.Lease, remotePath string, lines int) (string, error) {
	return sftpdrv.ReadRemoteTailLines(ctx, lease, remotePath, lines)
}

func sftpStartRemoteTailFollow(ctx context.Context, lease *sshcore.Lease, remotePath string, lines int, onLine func(string)) (*sftpTailStream, error) {
	return sftpdrv.StartRemoteTailFollow(ctx, lease, remotePath, lines, onLine)
}

func sftpCompareLocalAndRemoteDir(ctx context.Context, mgr *sftpManager, lease *sshcore.Lease, localDir, remoteDir string, maxDepth int) ([]sftpDirDiffItem, error) {
	return sftpdrv.CompareLocalAndRemoteDir(ctx, mgr, lease, localDir, remoteDir, maxDepth)
}

func sftpComputeUnifiedDiff(oldLabel, newLabel, oldText, newText string) ([]sftpDiffLine, string) {
	return sftpdrv.ComputeUnifiedDiff(oldLabel, newLabel, oldText, newText)
}

func sftpSafeReplaceRemoteFile(cli sftpRemoteReplacer, tmpPath, dstPath string, dstExists bool) error {
	return sftpdrv.SafeReplaceRemoteFile(cli, tmpPath, dstPath, dstExists)
}

func verifyReaderPrefixMatch(ctx context.Context, src, dst io.Reader, n int64) (bool, error) {
	return sftpdrv.VerifyReaderPrefixMatch(ctx, src, dst, n)
}

func extractTarGzipSafe(ctx context.Context, r io.Reader, destDir, stripPrefix string, progressFn func(done, total int64)) error {
	return sftpdrv.ExtractTarGzipSafe(ctx, r, destDir, stripPrefix, progressFn)
}
