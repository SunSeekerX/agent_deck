package ui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/pkg/sftp"
)

type remoteFileReader struct {
	io.Reader
	once    sync.Once
	cleanup func() error
	err     error
}

func (r *remoteFileReader) Close() error {
	r.once.Do(func() { r.err = r.cleanup() })
	return r.err
}

func (m *Module) OpenRemoteFile(ctx context.Context, hostID, remotePath string) (io.ReadCloser, error) {
	hid, rp := normalizeRemoteFileTarget(hostID, remotePath)
	if hid == "" || rp == "" {
		return nil, fmt.Errorf("remote host and path are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.isDemo() {
		raw, _, _, err := m.ReadRemoteFile(ctx, hid, rp)
		return io.NopCloser(strings.NewReader(string(raw))), err
	}
	lease, owned, err := m.acquireRemoteFileLease(ctx, hid)
	if err != nil {
		return nil, err
	}
	ws := m.sshWS
	release := func() {
		if owned {
			ws.pool.Release(lease.HostID, false)
		}
	}
	session, err := lease.NewAuxiliarySession(ctx)
	if err != nil {
		release()
		return nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = session.Close() })
	failed := true
	defer func() {
		if failed {
			stopCancel()
			_ = session.Close()
			release()
		}
	}()
	input, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := session.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = session.RequestSubsystem("sftp"); err != nil {
		return nil, err
	}
	cli, err := sftp.NewClientPipe(output, &remoteSessionWriter{Writer: input, close: session.Close})
	if err != nil {
		return nil, err
	}
	f, err := cli.Open(sftpResolvePath(rp, "/"))
	if err != nil {
		_ = cli.Close()
		return nil, err
	}
	failed = false
	return &remoteFileReader{Reader: f, cleanup: func() error { stopCancel(); err := cli.Close(); release(); return err }}, nil
}

type remoteSessionWriter struct {
	io.Writer
	close func() error
}

func (w *remoteSessionWriter) Close() error { return w.close() }
