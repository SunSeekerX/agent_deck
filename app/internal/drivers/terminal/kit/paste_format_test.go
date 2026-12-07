package termkit

import (
	"strings"
	"testing"
)

func TestFormatPathsForTerminalWindows(t *testing.T) {
	got := FormatPathsForTerminal([]string{
		`D:\code\ssx\agent_deck`,
		`C:\Users\ssx\My Projects\test file.txt`,
		"",
	}, false, "")
	want := `D:\code\ssx\agent_deck 'C:\Users\ssx\My Projects\test file.txt'`
	if got != want {
		t.Fatalf("Windows FormatPathsForTerminal mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestFormatPathsForPowerShellBlocksInjection(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "subexpression",
			in:   `C:\tmp\$(Write-Output INJECTED).txt`,
			want: `'C:\tmp\$(Write-Output INJECTED).txt'`,
		},
		{
			name: "variable_no_space",
			in:   `C:\tmp\$env:USERNAME.txt`,
			want: `'C:\tmp\$env:USERNAME.txt'`,
		},
		{
			name: "backtick",
			in:   "C:\\tmp\\`n.txt",
			want: "'C:\\tmp\\`n.txt'",
		},
		{
			name: "single_and_curly_quotes",
			in:   "C:\\tmp\\O'Reilly\u2019s.txt",
			want: "'C:\\tmp\\O''Reilly\u2019\u2019s.txt'",
		},
		{
			name: "strip_embedded_newlines",
			in:   "C:\\tmp\\a\r\nwhoami.txt",
			want: `C:\tmp\awhoami.txt`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatPathsForTerminal([]string{tc.in}, false, "")
			if got != tc.want {
				t.Fatalf("FormatPathsForTerminal(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// cmd.exe 显式启动规格：普通带空格路径双引号包裹，含 %VAR% 路径必须在引号外使用 ^% 阻止展开
	cmdGot := FormatPathsForShell([]string{`C:\My Projects\demo.txt`}, false, "", `C:\Windows\System32\cmd.exe`)
	if cmdGot != `"C:\My Projects\demo.txt"` {
		t.Fatalf("cmd.exe FormatPathsForShell = %q, want double-quoted path", cmdGot)
	}
	cmdPct := FormatPathsForShell([]string{`C:\tmp\%AD_REVIEW_LITERAL%.txt`}, false, "", `C:\Windows\System32\cmd.exe`)
	if cmdPct != `C:\tmp\^%AD_REVIEW_LITERAL^%.txt` {
		t.Fatalf("cmd.exe percent path = %q, want caret-escaped %%", cmdPct)
	}
	cmdSpacePct := FormatPathsForShell([]string{`C:\My Dir\%AD_REVIEW_LITERAL%.txt`}, false, "", `C:\Windows\System32\cmd.exe`)
	if cmdSpacePct != `"C:\My Dir"\^%AD_REVIEW_LITERAL^%.txt` {
		t.Fatalf("cmd.exe space+percent path = %q", cmdSpacePct)
	}

	// Git Bash / POSIX Shell on Windows：必须使用 POSIX 单引号转义而非 PowerShell 双写单引号
	bashGot := FormatPathsForShell([]string{`C:\tmp\O'Reilly.txt`}, false, "", `C:\Program Files\Git\bin\bash.exe`)
	if bashGot != `'C:\tmp\O'\''Reilly.txt'` {
		t.Fatalf("Git Bash FormatPathsForShell = %q, want POSIX single-quote escaping", bashGot)
	}
	gitBashGot := FormatPathsForShell([]string{`C:\My Projects\$(whoami)\O'Reilly.txt`}, false, "", `C:\Program Files\Git\git-bash.exe`)
	if gitBashGot != `'C:\My Projects\$(whoami)\O'\''Reilly.txt'` {
		t.Fatalf("git-bash.exe FormatPathsForShell = %q", gitBashGot)
	}
}

func TestFormatPathsForTerminalWSL(t *testing.T) {
	got := FormatPathsForTerminal([]string{
		`D:\code\ssx\agent_deck`,
		`C:\Users\ssx\My Projects\O'Reilly.md`,
		`\\wsl.localhost\Ubuntu\home\ssx\my repo`,
		`\\wsl$\Ubuntu\etc\hosts`,
	}, true, "Ubuntu")
	want := `/mnt/d/code/ssx/agent_deck '/mnt/c/Users/ssx/My Projects/O'\''Reilly.md' '/home/ssx/my repo' /etc/hosts`
	if got != want {
		t.Fatalf("WSL FormatPathsForTerminal mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestFormatPathsForTerminalCrossDistroWSL(t *testing.T) {
	// 跨发行版 UNC 路径绝不可剥离源发行版名误指到目标发行版的同名路径
	got := FormatPathsForTerminal([]string{`\\wsl.localhost\Debian\home\user\file.txt`}, true, "Ubuntu")
	if got == "/home/user/file.txt" || strings.HasPrefix(got, "/home/") {
		t.Fatalf("Debian file was incorrectly redirected into Ubuntu root: %q", got)
	}
	if !strings.Contains(got, "Debian") {
		t.Fatalf("expected source distro Debian preserved in %q", got)
	}

	// 目标发行版未知（空字符串）时也不得盲剥发行版名
	unknownGot := FormatPathsForTerminal([]string{`\\wsl$\Debian\etc\hosts`}, true, "")
	if unknownGot == "/etc/hosts" || !strings.Contains(unknownGot, "Debian") {
		t.Fatalf("expected Debian UNC preserved when target distro is empty, got %q", unknownGot)
	}

	// 大小写不敏感匹配同一发行版仍正常转换
	sameGot := FormatPathsForTerminal([]string{`\\wsl.localhost\ubuntu\home\user\file.txt`}, true, "Ubuntu")
	if sameGot != "/home/user/file.txt" {
		t.Fatalf("same distro case-insensitive match got %q, want /home/user/file.txt", sameGot)
	}
}

func TestCMDPathsRequireManualHandlingForExclamation(t *testing.T) {
	paths := []string{`C:\safe.txt`, `C:\My Dir\!USER!.txt`}
	for _, flag := range []string{"/V:ON", "/V:OFF"} {
		spec := LaunchSpec{Command: []string{"cmd.exe", flag}}
		if !NeedsCMDPathPasteWarning(paths, spec) || FormatPathsForLaunchSpec(paths, spec) != "" {
			t.Fatalf("CMD must not guess runtime expansion state for %s", flag)
		}
	}
	for _, spec := range []LaunchSpec{{Command: []string{"pwsh.exe"}}, {IsWSL: true, Command: []string{"wsl.exe"}, Distro: "Ubuntu"}} {
		if NeedsCMDPathPasteWarning(paths, spec) || FormatPathsForLaunchSpec(paths, spec) == "" {
			t.Fatalf("non-CMD shell was incorrectly blocked: %+v", spec)
		}
	}
}
