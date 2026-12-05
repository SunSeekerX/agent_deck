package registry

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildVSCodeArgsPreservesExplicitWSLAndPreventsInjection(t *testing.T) {
	// #10: 显式传入 WSL 环境与发行版时，即使路径在 /mnt/<drive>/... 也必须保留 --remote wsl+<distro>
	args, err := BuildVSCodeArgs(VSCodeOpenOptions{
		Path:   "/mnt/d/code/ssx/agent_deck",
		IsWSL:  true,
		Distro: "Ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"--remote", "wsl+Ubuntu-24.04", "/mnt/d/code/ssx/agent_deck"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("explicit WSL /mnt path args = %#v, want %#v", args, want)
	}

	// #10: 显式 WSL + 行列号跳转也必须保留 --remote wsl+<distro> -g <unix>:<line>:<col>
	argsGoto, err := BuildVSCodeArgs(VSCodeOpenOptions{
		Path:   "/mnt/d/code/ssx/agent_deck/app/main.go",
		Line:   88,
		Col:    4,
		IsWSL:  true,
		Distro: "Ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("unexpected goto error: %v", err)
	}
	wantGoto := []string{"--remote", "wsl+Ubuntu-24.04", "-g", "/mnt/d/code/ssx/agent_deck/app/main.go:88:4"}
	if !reflect.DeepEqual(argsGoto, wantGoto) {
		t.Fatalf("explicit WSL goto args = %#v, want %#v", argsGoto, wantGoto)
	}

	// 非 WSL 明确调用（IsWSL=false）才将 /mnt/d/... 还原为本地 Windows 盘符路径
	argsWin, err := BuildVSCodeArgs(VSCodeOpenOptions{
		Path:  "/mnt/d/code/ssx/agent_deck",
		IsWSL: false,
	})
	if err != nil {
		t.Fatalf("unexpected win error: %v", err)
	}
	if len(argsWin) != 1 || !strings.HasPrefix(argsWin[0], `D:\`) {
		t.Fatalf("non-WSL /mnt path args = %#v, want Windows drive path", argsWin)
	}

	// \\wsl.localhost\<distro>\... 自动切换 WSL Remote
	argsUNC, err := BuildVSCodeArgs(VSCodeOpenOptions{
		Path: `\\wsl.localhost\Ubuntu-24.04\home\ssx\proj`,
	})
	if err != nil {
		t.Fatalf("unexpected UNC error: %v", err)
	}
	wantUNC := []string{"--remote", "wsl+Ubuntu-24.04", "/home/ssx/proj"}
	if !reflect.DeepEqual(argsUNC, wantUNC) {
		t.Fatalf("UNC WSL args = %#v, want %#v", argsUNC, wantUNC)
	}

	// #1: 含 & 等 CMD 元字符的合法路径作为普通 argv 透传（不经 cmd.exe 解释）
	argsAmp, err := BuildVSCodeArgs(VSCodeOpenOptions{
		Path: `D:\code\a&b\main.go`,
		Line: 12,
	})
	if err != nil {
		t.Fatalf("unexpected ampersand path error: %v", err)
	}
	if len(argsAmp) != 2 || argsAmp[0] != "-g" || !strings.Contains(argsAmp[1], "a&b") || !strings.HasSuffix(argsAmp[1], ":12") {
		t.Fatalf("ampersand path args = %#v", argsAmp)
	}

	// #1: 拒绝空路径、控制字符、前导 '-' 选项注入与含危险元字符的 WSL 发行版名
	badCases := []VSCodeOpenOptions{
		{Path: "   "},
		{Path: "D:\\code\\a\ncalc.go"},
		{Path: "D:\\code\\a\rcalc.go"},
		{Path: "D:\\code\\a\x00.go"},
		{Path: "--user-data-dir=C:\\evil"},
		{Path: "/home/ssx/proj", IsWSL: true, Distro: "Ubuntu&calc"},
		{Path: "/home/ssx/proj", IsWSL: true, Distro: "-evil"},
		{Path: "/home/ssx/proj", IsWSL: true, Distro: "Ubuntu|cmd"},
	}
	for i, tc := range badCases {
		if got, err := BuildVSCodeArgs(tc); err == nil {
			t.Fatalf("case %d (%+v): expected error, got args %#v", i, tc, got)
		}
	}
}

func TestParseVSCodeCmdWrapper(t *testing.T) {
	cmdPath := filepath.Join(`C:\Users\ssx\AppData\Local\Programs\Microsoft VS Code\bin`, "code.cmd")
	official := "@echo off\r\nsetlocal\r\nset VSCODE_DEV=\r\nset ELECTRON_RUN_AS_NODE=1\r\n\"%~dp0..\\Code.exe\" \"%~dp0..\\69047191fc\\resources\\app\\out\\cli.js\" %*\r\nendlocal\r\n"
	exe, cliJS, ok := ParseVSCodeCmdWrapper(cmdPath, []byte(official))
	if !ok {
		t.Fatal("expected official code.cmd to parse")
	}
	if !strings.HasSuffix(strings.ToLower(exe), "code.exe") {
		t.Fatalf("unexpected exe: %q", exe)
	}
	if !strings.HasSuffix(strings.ToLower(cliJS), "cli.js") || !strings.Contains(cliJS, "69047191fc") {
		t.Fatalf("unexpected cli.js: %q", cliJS)
	}

	// 兼容带前导 @ 的包装行
	atLine := "@\"%~dp0..\\Code.exe\" \"%~dp0..\\resources\\app\\out\\cli.js\" %*\r\n"
	if exe2, cliJS2, ok2 := ParseVSCodeCmdWrapper(cmdPath, []byte(atLine)); !ok2 || !strings.HasSuffix(strings.ToLower(exe2), "code.exe") || !strings.HasSuffix(strings.ToLower(cliJS2), "cli.js") {
		t.Fatalf("expected @-prefixed wrapper to parse, got (%q, %q, %v)", exe2, cliJS2, ok2)
	}

	// 任意未知批处理不得被识别为 VS Code 包装脚本
	if _, _, ok := ParseVSCodeCmdWrapper(cmdPath, []byte("@echo off\r\ncalc.exe %*\r\n")); ok {
		t.Fatal("unexpectedly parsed arbitrary batch file")
	}
}
