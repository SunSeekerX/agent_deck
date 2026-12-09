package codews

import "errors"

// ErrRenameRequiresCopy means the filesystem cannot perform an atomic move between these paths.
var ErrRenameRequiresCopy = errors.New("rename requires a copy between filesystems")
