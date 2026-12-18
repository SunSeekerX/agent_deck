//go:build !windows && !linux

package assistant

import "os"

// Do not fall back to a rename which can replace an existing file.
func fileIdentity(*os.File) (string, error)                    { return "", ErrScope }
func moveNoReplace(*os.File, *os.File, *os.File, string) error { return ErrScope }
