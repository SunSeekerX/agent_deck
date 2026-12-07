package sftpdrv

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"

	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/pkg/sftp"
)

// transferSessionWriter 让 SFTP Close 关闭本任务的双向 SSH 通道，而不是只发送 stdin EOF。
type transferSessionWriter struct {
	io.Writer
	closeSession func()
	stopCancel   func() bool
}

func (w *transferSessionWriter) Close() error {
	w.stopCancel()
	w.closeSession()
	return nil
}

// OpenTransferClient 为传输和清理创建独立子通道，context 覆盖握手及后续全部 I/O。
// 通道不足时返回错误，不借用可能仍被浏览器或其他任务使用的共享客户端。
func (m *Manager) OpenTransferClient(ctx context.Context, lease *sshcore.Lease) (*sftp.Client, string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if lease == nil || lease.IsClosed() {
		return nil, "", false, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, 15*time.Second)
	defer cancelSetup()
	session, err := lease.NewAuxiliarySession(setupCtx)
	if err != nil {
		return nil, "", false, err
	}
	closeSession := sync.OnceFunc(func() { _ = session.Close() })
	stopCancel := context.AfterFunc(ctx, closeSession)
	stopSetup := context.AfterFunc(setupCtx, closeSession)
	defer stopSetup()

	ready := false
	defer func() {
		if !ready {
			stopCancel()
			closeSession()
		}
	}()
	stdin, err := session.StdinPipe()
	if err != nil {
		return nil, "", false, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return nil, "", false, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return nil, "", false, err
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	if err := session.RequestSubsystem("sftp"); err != nil {
		if setupCtx.Err() != nil {
			return nil, "", false, setupCtx.Err()
		}
		return nil, "", false, i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, err)
	}
	cli, err := sftp.NewClientPipe(stdout, &transferSessionWriter{stdin, closeSession, stopCancel},
		sftp.MaxPacketChecked(32768), sftp.UseConcurrentReads(true),
		sftp.UseConcurrentWrites(true), sftp.MaxConcurrentRequestsPerFile(maxSFTPPipelineConcurrency))
	if err != nil {
		if setupCtx.Err() != nil {
			return nil, "", false, setupCtx.Err()
		}
		return nil, "", false, i18n.NewError("t_err_sftp_init_failed", "Failed to initialize SFTP subsystem", nil, err)
	}
	home := ""
	m.mu.Lock()
	if cc := m.clients[lease.HostID]; cc != nil && cc.lease == lease {
		home = cc.home
	}
	m.mu.Unlock()
	if home == "" {
		home, err = cli.Getwd()
		if err != nil || strings.TrimSpace(home) == "" {
			home = "/"
		}
	}
	if setupCtx.Err() != nil {
		_ = cli.Close()
		return nil, "", false, setupCtx.Err()
	}
	ready = true
	return cli, home, true, nil
}
