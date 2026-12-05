//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
)

func init() {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return
	}
	libDir := filepath.Join(filepath.Dir(exePath), "lib")
	if info, serr := os.Stat(libDir); serr == nil && info.IsDir() {
		if strings.TrimSpace(os.Getenv("ZVEC_LIBRARY_PATH")) == "" {
			_ = os.Setenv("ZVEC_LIBRARY_PATH", libDir)
		}
	}
}
