//go:build !windows

package codews

import "os"

func openWorkspaceDirectory(dir string) (*os.File, error) { return os.Open(dir) }
