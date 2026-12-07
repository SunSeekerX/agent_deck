package sftpfs

import sftpdrv "agent_deck/internal/drivers/sftp"

// RemoteMCPServer aliases the canonical L2 drivers/sftp RemoteMCPServer type.
type RemoteMCPServer = sftpdrv.RemoteMCPServer

// RemoteDiscoveryResult aliases the canonical L2 drivers/sftp RemoteDiscoveryResult type.
type RemoteDiscoveryResult = sftpdrv.RemoteDiscoveryResult

const RemotePathPrefix = sftpdrv.RemotePathPrefix

// FormatRemoteURI builds an ssh://<hostID>/abs/path URI.
func FormatRemoteURI(hostID, remotePath string) string {
	return sftpdrv.FormatRemoteURI(hostID, remotePath)
}

// ParseRemoteURI parses an ssh://<hostID>/abs/path URI.
func ParseRemoteURI(uri string) (hostID, remotePath string, ok bool) {
	return sftpdrv.ParseRemoteURI(uri)
}
