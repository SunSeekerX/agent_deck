package ui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/modules/sessions"
)

func (m *Module) loadSessionDetail(meta sessions.SessionMeta, store *sessions.Store, cache bool) (sessions.SessionDetail, error) {
	if !strings.HasPrefix(meta.SourcePath, "ssh://") && !strings.HasPrefix(meta.SourcePath, "sftp://") {
		if cache && store != nil {
			return store.LoadDetailCached(meta)
		}
		return sessions.LoadDetail(meta)
	}
	_, rest, _ := strings.Cut(meta.SourcePath, "://")
	hostID, remotePath, ok := strings.Cut(rest, "/")
	if !ok || hostID == "" || remotePath == "" {
		return sessions.SessionDetail{}, fmt.Errorf("invalid remote session URI")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		select {
		case <-m.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	var source io.ReadCloser
	var err error
	if port, ok := host.UseService[sshcore.RemoteFileReaderPort](m.host); ok && port != nil {
		source, err = port.OpenRemoteFile(ctx, hostID, "/"+remotePath)
	} else if port, ok := host.UseService[sshcore.RemoteFilePort](m.host); ok && port != nil {
		var raw []byte
		raw, _, _, err = port.ReadRemoteFile(ctx, hostID, "/"+remotePath)
		source = io.NopCloser(bytes.NewReader(raw))
	} else {
		return sessions.SessionDetail{}, fmt.Errorf("remote session reader unavailable")
	}
	if err != nil {
		return sessions.SessionDetail{}, err
	}
	defer source.Close()
	detail, err := sessions.LoadJSONLDetail(meta, source)
	if ctx.Err() != nil {
		return sessions.SessionDetail{}, ctx.Err()
	}
	return detail, err
}
