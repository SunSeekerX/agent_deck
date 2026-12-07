package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMenuIconsAllResolveAndCache(t *testing.T) {
	svgs := []*ui.SVG{
		IconPlus, IconFilePlus, IconFolderPlus, IconFolderOpen,
		IconMoveUp, IconMoveDown, IconMoveTop, IconMoveBottom,
		IconSave, IconGitBranch, IconSortAsc, IconSortDesc,
		IconClipboard, IconPause, IconEraser,
		IconEdit, IconTrash, IconCopy, IconLink, IconPin,
		IconSplitH, IconSplitV, IconExternalLink, IconRefresh,
		IconFocus, IconBolt, IconSparkle, IconTerminal, IconClose,
	}
	for i, s := range svgs {
		ic1 := MenuIconForSVG(s)
		ic2 := MenuIconForSVG(s)
		if ic1 == nil || ic1.PlatformMenuIcon() == nil {
			t.Fatalf("MenuIconForSVG[%d] returned nil", i)
		}
		if ic1 != ic2 {
			t.Fatalf("MenuIconForSVG[%d] was not cached", i)
		}
	}

	for fam := range osIconRegistry {
		ic := MenuIconForOS(fam)
		if ic == nil || ic.PlatformMenuIcon() == nil {
			t.Fatalf("MenuIconForOS(%q) returned nil", fam)
		}
	}
	if MenuIconForOS("win") == nil || MenuIconForOS("WSL · Ubuntu-24.04") == nil {
		t.Fatalf("MenuIconForOS alias resolution failed")
	}

	for _, tool := range []string{"vscode", "powershell", "shell", "git", "cmd"} {
		ic := MenuIconForTool(tool)
		if ic == nil || ic.PlatformMenuIcon() == nil {
			t.Fatalf("MenuIconForTool(%q) returned nil", tool)
		}
	}

	for _, ag := range []string{"agy", "antigravity", "claude", "codex", "gemini", "opencode", "grok", "kiro", "cursor", "shell"} {
		ic := MenuIconForAgent(ag)
		if ic == nil || ic.PlatformMenuIcon() == nil {
			t.Fatalf("MenuIconForAgent(%q) returned nil", ag)
		}
	}

	cases := []struct {
		kind, name, prog, fam string
	}{
		{"windows", "Windows PowerShell", `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "windows11"},
		{"windows", "PowerShell 7", "pwsh.exe", "windows11"},
		{"windows", "Command Prompt", "cmd.exe", "windows11"},
		{"windows", "Git Bash", `C:\Program Files\Git\bin\bash.exe`, "windows11"},
		{"wsl", "Ubuntu-24.04", "wsl.exe", "ubuntu"},
		{"wsl", "Debian", "wsl.exe", ""},
	}
	for _, tc := range cases {
		ic := MenuIconForShellProfile(tc.kind, tc.name, tc.prog, tc.fam)
		if ic == nil || ic.PlatformMenuIcon() == nil {
			t.Fatalf("MenuIconForShellProfile(%+v) returned nil", tc)
		}
	}
}

func TestResolveOSFamilyFromName(t *testing.T) {
	tests := map[string]string{
		"win":                 "windows11",
		"Windows":             "windows11",
		"WSL · Ubuntu-24.04":  "ubuntu",
		"wsl:Debian":          "debian",
		"Arch":                "arch",
		"kali-linux":          "kali",
		"Fedora-40":           "fedora",
		"Alpine":              "alpine",
		"openSUSE-Tumbleweed": "opensuse",
		"unknown-distro":      "linux",
	}
	for in, want := range tests {
		if got := ResolveOSFamilyFromName(in); got != want {
			t.Errorf("ResolveOSFamilyFromName(%q) = %q, want %q", in, got, want)
		}
	}
}
