package sftpfs

import (
	"io/fs"

	sftpdrv "agent_deck/internal/drivers/sftp"
)

const DefaultMaxEditBytes = sftpdrv.DefaultMaxEditBytes

// Entry aliases the canonical L2 drivers/sftp Entry type.
type Entry = sftpdrv.Entry

// Manager aliases the canonical L2 drivers/sftp Manager type.
type Manager = sftpdrv.Manager

// NewManager constructs a shared L2 SFTP client manager.
func NewManager() *Manager {
	return sftpdrv.NewManager()
}

// ResolvePath normalizes an empty, tilde, or relative POSIX remote path.
func ResolvePath(raw, home string) string {
	return sftpdrv.ResolvePath(raw, home)
}

// ParsePOSIXOctalMode parses a 3-4 digit POSIX octal mode string preserving special bits.
func ParsePOSIXOctalMode(raw string) (fs.FileMode, error) {
	return sftpdrv.ParsePOSIXOctalMode(raw)
}

// FormatPOSIXOctalMode formats a Go fs.FileMode as a POSIX octal string.
func FormatPOSIXOctalMode(mode fs.FileMode) string {
	return sftpdrv.FormatPOSIXOctalMode(mode)
}
