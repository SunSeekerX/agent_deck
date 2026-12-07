package sftpfs

import (
	"context"
	"os"

	sftpdrv "agent_deck/internal/drivers/sftp"
	"agent_deck/internal/drivers/ssh"
)

// IsSFTPSubsystemUnavailable 判断错误是否表明远端主机/网络设备未开启 SFTP 子系统（适合自动回退纯 Go SCP）
func IsSFTPSubsystemUnavailable(err error) bool {
	return sftpdrv.IsSFTPSubsystemUnavailable(err)
}

// QuoteSCPRemotePath 以安全 POSIX 单引号包裹远端 SCP 目标路径，支持前导 ~/ 主目录展开并拒绝换行与 NUL 字符防注入
func QuoteSCPRemotePath(remotePath string) (string, error) {
	return sftpdrv.QuoteSCPRemotePath(remotePath)
}

// ParseSCPFileHeader 严格校验 SCP 协议文件头（C<mode> <size> <name>）
func ParseSCPFileHeader(line string) (mode os.FileMode, size int64, name string, err error) {
	return sftpdrv.ParseSCPFileHeader(line)
}

// SCPUploadFile 通过现有 SSH 连接的独立 exec 通道执行纯 Go SCP 上传（scp -t）
func SCPUploadFile(
	ctx context.Context,
	lease *sshcore.Lease,
	localPath string,
	remotePath string,
	onProgress func(done, total int64),
) (localSHA256 string, err error) {
	return sftpdrv.SCPUploadFile(ctx, lease, localPath, remotePath, onProgress)
}

// SCPDownloadFile 通过现有 SSH 连接的独立 exec 通道执行纯 Go SCP 下载（scp -f）
func SCPDownloadFile(
	ctx context.Context,
	lease *sshcore.Lease,
	remotePath string,
	localPath string,
	onProgress func(done, total int64),
) (localSHA256 string, totalSize int64, err error) {
	return sftpdrv.SCPDownloadFile(ctx, lease, remotePath, localPath, onProgress)
}
