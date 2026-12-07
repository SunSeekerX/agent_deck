package sftpfs

import sftpdrv "agent_deck/internal/drivers/sftp"

// ExternalEditConflict aliases the canonical L2 drivers/sftp ExternalEditConflict type.
type ExternalEditConflict = sftpdrv.ExternalEditConflict

// ExternalEditSession aliases the canonical L2 drivers/sftp ExternalEditSession type.
type ExternalEditSession = sftpdrv.ExternalEditSession

// ExternalEditorOption aliases the canonical L2 drivers/sftp ExternalEditorOption type.
type ExternalEditorOption = sftpdrv.ExternalEditorOption

// RemoteFileOps aliases the canonical L2 drivers/sftp RemoteFileOps type.
type RemoteFileOps = sftpdrv.RemoteFileOps

// ExternalEditManager aliases the canonical L2 drivers/sftp ExternalEditManager type.
type ExternalEditManager = sftpdrv.ExternalEditManager

// NewExternalEditManager constructs a shared L2 external edit manager.
func NewExternalEditManager() *ExternalEditManager {
	return sftpdrv.NewExternalEditManager()
}

// DetectAvailableExternalEditors detects locally installed external editors.
func DetectAvailableExternalEditors() []ExternalEditorOption {
	return sftpdrv.DetectAvailableExternalEditors()
}

// IsExternalEditConflict checks whether err indicates an external edit conflict.
func IsExternalEditConflict(err error) bool {
	return sftpdrv.IsExternalEditConflict(err)
}
