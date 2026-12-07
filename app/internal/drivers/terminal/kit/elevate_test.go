package termkit

import (
	"reflect"
	"testing"
)

func TestBuildAndParseElevatedTerminalArgsRoundTrip(t *testing.T) {
	spec := ElevatedLaunchSpec{
		ProfileID: "builtin:pwsh",
		Program:   `C:\Program Files\PowerShell\7\pwsh.exe`,
		Args:      []string{"-NoLogo", "-NoExit", "-Command", `Write-Host "hello world" --flag`},
		WorkDir:   `D:\code\my project\sub dir`,
		Title:     "Admin · PowerShell 7",
	}

	args := BuildElevatedTerminalArgs(spec)
	if len(args) == 0 || args[0] != "--elevated-terminal" {
		t.Fatalf("expected --elevated-terminal prefix, got %#v", args)
	}

	parsed, ok := ParseElevatedTerminalArgs(args)
	if !ok {
		t.Fatal("ParseElevatedTerminalArgs returned ok=false, want true")
	}
	if !reflect.DeepEqual(parsed, spec) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", parsed, spec)
	}

	// 验证携带 argv[0] 可执行文件路径时也能无损解析
	withExe := append([]string{`C:\Programs\agent_deck\agent_deck.exe`}, args...)
	parsedWithExe, ok := ParseElevatedTerminalArgs(withExe)
	if !ok || !reflect.DeepEqual(parsedWithExe, spec) {
		t.Fatalf("ParseElevatedTerminalArgs(os.Args) mismatch: ok=%v got=%+v", ok, parsedWithExe)
	}
}

func TestParseElevatedTerminalArgsEdgeCases(t *testing.T) {
	// 1. 缺少 --elevated-terminal 标记时应返回 false
	if _, ok := ParseElevatedTerminalArgs([]string{"agent_deck.exe", "--profile", "builtin:cmd"}); ok {
		t.Fatal("expected ok=false when --elevated-terminal is absent")
	}

	// 2. 支持 --flag=value 与 -- 尾随参数格式
	raw := []string{
		"--elevated-terminal",
		"--profile=vs:devcmd:2022",
		`--dir=D:\code\repo`,
		"--title=VS Admin",
		`--program=C:\Windows\System32\cmd.exe`,
		"--",
		"/k",
		"echo ok",
	}
	got, ok := ParseElevatedTerminalArgs(raw)
	if !ok {
		t.Fatal("expected ok=true for --flag=value format")
	}
	want := ElevatedLaunchSpec{
		ProfileID: "vs:devcmd:2022",
		WorkDir:   `D:\code\repo`,
		Title:     "VS Admin",
		Program:   `C:\Windows\System32\cmd.exe`,
		Args:      []string{"/k", "echo ok"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// 3. 验证 NUL 字符被安全清洗
	dirty := ElevatedLaunchSpec{
		ProfileID: "builtin:cmd\x00",
		WorkDir:   "C:\\Temp\x00",
		Title:     "Admin\x00Title",
		Args:      []string{"/k\x00"},
	}
	cleaned, ok := ParseElevatedTerminalArgs(BuildElevatedTerminalArgs(dirty))
	if !ok {
		t.Fatal("expected ok=true for sanitized spec")
	}
	if cleaned.ProfileID != "builtin:cmd" || cleaned.WorkDir != `C:\Temp` || cleaned.Title != "AdminTitle" || !reflect.DeepEqual(cleaned.Args, []string{"/k"}) {
		t.Fatalf("unexpected sanitized result: %+v", cleaned)
	}

	// 4. 仅校验 IsCurrentProcessElevated 可零错误调用
	_ = IsCurrentProcessElevated()
}
