package termkit

import (
	"strings"
	"testing"
)

func TestValidateTerminalLinkControlCharsBlocked(t *testing.T) {
	cases := []string{
		"https://example.com/\x00evil",
		"https://example.com/\x1b[31mred",
		"https://example.com/\nline2",
		"file:///C:/Users/ssx/a%00.txt",
		"C:\\Users\\ssx\\a\u009bb.txt",
	}
	for _, raw := range cases {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkBlocked || got.ReasonCode != "control_char" {
			t.Fatalf("ValidateTerminalLink(%q) = (%v, %q), want (LinkBlocked, control_char)", raw, got.Risk, got.ReasonCode)
		}
	}
}

func TestValidateTerminalLinkRemoteUNCBlockedAndWSLAllowed(t *testing.T) {
	// 远程 UNC 与远程 file:// 主机均被拦截
	for _, raw := range []string{
		`\\evil.example.com\share\report.pdf`,
		`\\192.168.1.50\c$\Windows\win.ini`,
		`//fileserver/public/readme.txt`,
		`file://evil.example.com/share/doc.txt`,
		`\\?\C:\Windows\System32\cmd.exe`,
	} {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkBlocked || got.ReasonCode != "remote_unc" {
			t.Fatalf("ValidateTerminalLink(%q) = (%v, %q), want (LinkBlocked, remote_unc)", raw, got.Risk, got.ReasonCode)
		}
	}

	// \\wsl.localhost 与 \\wsl$ 放行（普通文档为 LinkSafe，可执行文件为 LinkNeedsConfirm）
	for _, raw := range []string{
		`\\wsl.localhost\Ubuntu-24.04\home\ssx\main.go`,
		`\\wsl$\Ubuntu\home\ssx\notes.md`,
		`file://wsl.localhost/Ubuntu-24.04/home/ssx/app.go`,
	} {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkSafe || !got.IsLocalPath || got.ReasonCode != "" {
			t.Fatalf("expected WSL UNC %q to be safe local path, got %+v", raw, got)
		}
	}

	wslExec := ValidateTerminalLink(`\\wsl.localhost\Ubuntu-24.04\home\ssx\deploy.bat.`, nil, "")
	if wslExec.Risk != LinkNeedsConfirm || wslExec.ReasonCode != "executable_ext" || !wslExec.IsLocalPath {
		t.Fatalf("expected WSL UNC executable to require confirm, got %+v", wslExec)
	}
}

func TestValidateTerminalLinkFileURIRelativeAndDecoded(t *testing.T) {
	for _, raw := range []string{
		"file:relative/path.txt",
		"file:./local.txt",
		"file:///C:/Users/ssx/../secret.txt",
		"file:///C:relative.txt",
		"file:///",
	} {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkBlocked || got.ReasonCode != "relative_file_uri" {
			t.Fatalf("ValidateTerminalLink(%q) = (%v, %q), want (LinkBlocked, relative_file_uri)", raw, got.Risk, got.ReasonCode)
		}
	}

	okDoc := ValidateTerminalLink("file:///C:/Users/ssx/my%20docs/readme.md", nil, "")
	if okDoc.Risk != LinkSafe || !okDoc.IsLocalPath || okDoc.Normalized != `C:\Users\ssx\my docs\readme.md` {
		t.Fatalf("unexpected valid file URI result: %+v", okDoc)
	}

	execFileURI := ValidateTerminalLink("file:///C:/Windows/System32/calc.exe", nil, "")
	if execFileURI.Risk != LinkNeedsConfirm || execFileURI.ReasonCode != "executable_ext" {
		t.Fatalf("expected file URI exe to require confirm, got %+v", execFileURI)
	}
}

func TestValidateTerminalLinkExecutableExtensionsAndTrailingBypass(t *testing.T) {
	for _, raw := range []string{
		`C:\tools\setup.exe`,
		`C:\tools\setup.EXE.`,
		`C:\tools\run.bat. . / \`,
		`C:\scripts\deploy.ps1..`,
		`C:\scripts\install.msi `,
		`./build.cmd.`,
		`C:\tools\payload.exe:$DATA`,
	} {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkNeedsConfirm || got.ReasonCode != "executable_ext" || !got.IsLocalPath {
			t.Fatalf("ValidateTerminalLink(%q) = %+v, want LinkNeedsConfirm/executable_ext", raw, got)
		}
	}

	// 自定义 pathExtEnv 生效
	customHit := ValidateTerminalLink(`C:\scripts\run.py`, nil, ".PY;.RB")
	if customHit.Risk != LinkNeedsConfirm || customHit.ReasonCode != "executable_ext" {
		t.Fatalf("expected custom PATHEXT match, got %+v", customHit)
	}

	// 普通源码文件安全放行
	safeSrc := ValidateTerminalLink(`D:\code\ssx\agent_deck\app\main.go`, nil, "")
	if safeSrc.Risk != LinkSafe || !safeSrc.IsLocalPath || safeSrc.ReasonCode != "" {
		t.Fatalf("expected safe source file, got %+v", safeSrc)
	}
}

func TestValidateTerminalLinkSchemesAndIDNHomograph(t *testing.T) {
	// http / https / mailto 默认放行
	for _, raw := range []string{
		"http://example.com/docs",
		"https://GitHub.COM/microsoft/terminal",
		"mailto:dev@example.com",
	} {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkSafe || got.ReasonCode != "" || got.IDNWarning != "" {
			t.Fatalf("ValidateTerminalLink(%q) = %+v, want safe with no IDN warning", raw, got)
		}
	}

	// 自定义/非白名单 scheme 需确认
	for _, raw := range []string{
		"javascript:alert(1)",
		"ms-settings:windowsupdate",
		"vscode://file/C:/code/app.go",
		"customapp://open?id=1",
	} {
		got := ValidateTerminalLink(raw, nil, "")
		if got.Risk != LinkNeedsConfirm || got.ReasonCode != "untrusted_scheme" {
			t.Fatalf("ValidateTerminalLink(%q) = (%v, %q), want LinkNeedsConfirm/untrusted_scheme", raw, got.Risk, got.ReasonCode)
		}
	}

	// 显式白名单放行自定义 scheme
	allowedCustom := ValidateTerminalLink("vscode://file/C:/code/app.go", []string{"http", "https", "vscode"}, "")
	if allowedCustom.Risk != LinkSafe || allowedCustom.Scheme != "vscode" {
		t.Fatalf("expected whitelisted custom scheme to pass, got %+v", allowedCustom)
	}

	// IDN 同形字（西里尔字母 а U+0430 伪装 apple.com）检测生成 Punycode 警示
	spoofURL := "https://\u0430pple.com/login"
	idnRes := ValidateTerminalLink(spoofURL, nil, "")
	if idnRes.Risk != LinkSafe || idnRes.Scheme != "https" {
		t.Fatalf("unexpected https IDN validation risk: %+v", idnRes)
	}
	if !strings.HasPrefix(idnRes.IDNWarning, "xn--") || !strings.Contains(idnRes.IDNWarning, "\u0430pple.com") {
		t.Fatalf("expected Punycode IDNWarning, got %q", idnRes.IDNWarning)
	}
}

func TestFormatHoverLinkPreviewCleansControlsAndShowsIDN(t *testing.T) {
	display, warn := FormatHoverLinkPreview("  https://\u0430pple.com/auth\x1b[31m\n")
	if strings.ContainsAny(display, "\x1b\n\r") {
		t.Fatalf("hover preview still contains control chars: %q", display)
	}
	if !strings.HasPrefix(warn, "xn--") || !strings.Contains(warn, "\u0430pple.com") {
		t.Fatalf("expected Punycode warning from hover preview, got %q", warn)
	}

	cleanDisplay, cleanWarn := FormatHoverLinkPreview("https://example.com/path")
	if cleanDisplay != "https://example.com/path" || cleanWarn != "" {
		t.Fatalf("unexpected clean hover preview: (%q, %q)", cleanDisplay, cleanWarn)
	}
}
