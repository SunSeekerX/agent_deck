package sshcore

import (
	"context"
	"io"
	"time"
)

// WorkspacePort 定义 L2 层的 SSH 运行时窄端口，供 SFTP / Terminal / CodeWorkspace 等 L3 模块通过 host.UseService 协作而无需 import modules/ssh。
type WorkspacePort interface {
	Pool() *Pool
	Store() *Store
	OpenHostTerminal(hostID string) error
	OpenRemoteFileInSFTP(hostID, remotePath string)
	HasFocusedTerminal() bool
}

// RemoteFilePort 定义 L2 层的远端 SFTP 文件读写端口，供配置编辑器抽屉直接读取与原子回传远端文件。
type RemoteFilePort interface {
	ReadRemoteFile(ctx context.Context, hostID, remotePath string) (content []byte, hostName string, mtime time.Time, err error)
	WriteRemoteFile(ctx context.Context, hostID, remotePath string, content []byte) (time.Time, error)
}

// RemoteFileReaderPort streams files whose size is unsuitable for the inline config editor.
type RemoteFileReaderPort interface {
	OpenRemoteFile(ctx context.Context, hostID, remotePath string) (io.ReadCloser, error)
}
