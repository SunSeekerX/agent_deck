//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// init 在任何子系统加载原生动态库前，将 <exeDir>\lib 注册为最高优先级 DLL 搜索目录，
// 并自动绑定 ghostty-vt.dll 与 zvec_c_api.dll 路径，保持程序根目录干净整洁。
func init() {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return
	}
	exeDir := filepath.Dir(exePath)
	libDir := filepath.Join(exeDir, "lib")
	if info, serr := os.Stat(libDir); serr == nil && info.IsDir() {
		_ = windows.SetDllDirectory(libDir)

		if strings.TrimSpace(os.Getenv("MYGO_GHOSTTY_VT")) == "" {
			ghostty := filepath.Join(libDir, "ghostty-vt.dll")
			if st, gerr := os.Stat(ghostty); gerr == nil && !st.IsDir() {
				_ = os.Setenv("MYGO_GHOSTTY_VT", ghostty)
			}
		}
		if strings.TrimSpace(os.Getenv("ZVEC_LIBRARY_PATH")) == "" {
			zvecDLL := filepath.Join(libDir, "zvec_c_api.dll")
			if st, zerr := os.Stat(zvecDLL); zerr == nil && !st.IsDir() {
				_ = os.Setenv("ZVEC_LIBRARY_PATH", libDir)
			}
		}
	}
}
