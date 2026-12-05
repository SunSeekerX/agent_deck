//go:build windows

package registry

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveVSCodeLaunchAvoidsCmdExe(t *testing.T) {
	// 1. 模拟官方 VS Code 目录结构（bin\code.cmd + ..\Code.exe + ..\<hash>\resources\app\out\cli.js）
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	outDir := filepath.Join(root, "69047191fc", "resources", "app", "out")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codeExe := filepath.Join(root, "Code.exe")
	cliJS := filepath.Join(outDir, "cli.js")
	codeCmd := filepath.Join(binDir, "code.cmd")
	if err := os.WriteFile(codeExe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliJS, []byte("// cli"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapper := "@echo off\r\nsetlocal\r\nset VSCODE_DEV=\r\nset ELECTRON_RUN_AS_NODE=1\r\n\"%~dp0..\\Code.exe\" \"%~dp0..\\69047191fc\\resources\\app\\out\\cli.js\" %*\r\nendlocal\r\n"
	if err := os.WriteFile(codeCmd, []byte(wrapper), 0o644); err != nil {
		t.Fatal(err)
	}

	inputArgs := []string{"-g", `D:\code\a&b\main.go:10:2`}
	exePath, launchArgs, extraEnv, err := ResolveVSCodeLaunch(codeCmd, inputArgs)
	if err != nil {
		t.Fatalf("ResolveVSCodeLaunch failed: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(exePath), filepath.Clean(codeExe)) {
		t.Fatalf("exePath = %q, want %q (must never invoke cmd.exe)", exePath, codeExe)
	}
	if strings.Contains(strings.ToLower(exePath), "cmd.exe") {
		t.Fatalf("exePath must not be cmd.exe: %q", exePath)
	}
	wantArgs := []string{filepath.Clean(cliJS), "-g", `D:\code\a&b\main.go:10:2`}
	if !reflect.DeepEqual(launchArgs, wantArgs) {
		t.Fatalf("launchArgs = %#v, want %#v", launchArgs, wantArgs)
	}
	hasNode := false
	for _, kv := range extraEnv {
		if kv == "ELECTRON_RUN_AS_NODE=1" {
			hasNode = true
		}
	}
	if !hasNode {
		t.Fatalf("expected ELECTRON_RUN_AS_NODE=1 in extraEnv, got %#v", extraEnv)
	}

	// 2. 独立未知 .cmd（无同源 Code.exe）必须被拒绝，严禁退回 cmd.exe /C 执行
	untrustedDir := filepath.Join(t.TempDir(), "nested", "bin")
	if err := os.MkdirAll(untrustedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evilCmd := filepath.Join(untrustedDir, "code.cmd")
	if err := os.WriteFile(evilCmd, []byte("@echo off\r\ncalc.exe %*\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if gotExe, _, _, err := ResolveVSCodeLaunch(evilCmd, inputArgs); err == nil {
		t.Fatalf("expected untrusted .cmd to be rejected, but resolved to %q", gotExe)
	}

	// 3. 若同安装包下存在 ..\Code.exe（但脚本未命中 cli.js），仍直接启动 Code.exe，零 cmd.exe 介入
	if err := os.Remove(cliJS); err != nil {
		t.Fatal(err)
	}
	exeFallback, fallbackArgs, _, err := ResolveVSCodeLaunch(codeCmd, inputArgs)
	if err != nil {
		t.Fatalf("sibling Code.exe fallback failed: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(exeFallback), filepath.Clean(codeExe)) {
		t.Fatalf("fallback exe = %q, want %q", exeFallback, codeExe)
	}
	if !reflect.DeepEqual(fallbackArgs, inputArgs) {
		t.Fatalf("fallback args = %#v, want %#v", fallbackArgs, inputArgs)
	}
}
