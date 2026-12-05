package ui

import (
	"context"
	"fmt"
	"os"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/formats"
)

const remoteFileSnapshotKind = "ssh_remote_file"
const remoteFileSnapshotSuffix = ".ssh_remote"

// Keep remote snapshots on the remote transport during history and baseline rollback.
func (m *Module) registerRemoteFileRollback() {
	appcfg.RegisterRollbackHandler(remoteFileSnapshotKind, func(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
		var undo appcfg.RollbackFileEntry
		hostID, remotePath, ok := parseRemoteURI(entry.TargetPath)
		if !ok || !entry.ExistedBefore {
			return undo, fmt.Errorf("invalid remote file snapshot target")
		}
		port, ok := host.UseService[sshcore.RemoteFilePort](m.host)
		if !ok || port == nil {
			return undo, fmt.Errorf("remote file service unavailable")
		}
		raw, err := os.ReadFile(entry.SnapshotPath)
		if err != nil {
			return undo, err
		}
		if err := formats.Validate(formats.Detect(remotePath), string(raw)); err != nil {
			return undo, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		current, _, _, err := port.ReadRemoteFile(ctx, hostID, remotePath)
		if err != nil {
			return undo, err
		}
		backup, err := appcfg.CreateRawSnapshotBytes(snapDir, agentID, entry.TargetPath, remoteFileSnapshotSuffix, current, maxKeep)
		if err != nil {
			return undo, err
		}
		if _, err := port.WriteRemoteFile(ctx, hostID, remotePath, raw); err != nil {
			return undo, err
		}
		return appcfg.RollbackFileEntry{TargetPath: entry.TargetPath, SnapshotPath: backup.SnapPath, ExistedBefore: true, Kind: remoteFileSnapshotKind}, nil
	}, remoteFileSnapshotSuffix)
}
