package ui

import (
	"testing"

	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
)

func TestWorkspaceFolderIndexPathRepresentations(t *testing.T) {
	for _, tc := range []struct {
		name, parent, child, cwd, distro string
	}{
		{"windows_unicode", `D:\work`, `D:\work\Ärea`, `d:\WORK\ärea\src`, ""},
		{"windows_cyrillic", `D:\work`, `D:\work\Проект`, `D:\work\проект\src`, ""},
		{"mount_mixed_depth", `\\wsl.localhost\Ubuntu\mnt\d\repo`, `D:\repo\x`, "/mnt/d/repo/x/src", "Ubuntu"},
		{"mount_reverse_depth", `D:\repo`, `\\wsl.localhost\Ubuntu\mnt\d\repo\x`, "/mnt/d/repo/x/src", "Ubuntu"},
		{"mount_unc_cwd", `D:\repo`, `D:\repo\x`, `\\wsl.localhost\Ubuntu\mnt\d\repo\x\src`, "Ubuntu"},
		{"ordinary_unc_wsl_prefix", `\\wslfiles\repo`, `\\wslfiles\repo\child`, `\\wslfiles\repo\child\src`, ""},
		{"ordinary_unc_server", `\\files\repo`, `\\files\repo\child`, `\\FILES\repo\child\src`, ""},
		{"native_wsl_case", `\\wsl.localhost\Ubuntu\home\ssx\Repo`, `\\wsl.localhost\Ubuntu\home\ssx\repo`, "/home/ssx/repo/src", "Ubuntu"},
		{"native_wsl_distro", `\\wsl.localhost\Ubuntu\home\ssx\repo`, `\\wsl.localhost\Debian\home\ssx\repo`, "/home/ssx/repo/src", "Debian"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New()
			m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "parent", Path: tc.parent}, {ID: "child", Path: tc.child}}
			s := &embeddedTermSession{ID: "term", Profile: termkit.Profile{Distro: tc.distro}, ActivePaneID: "pane", Panes: map[string]*embeddedTermPane{"pane": {ID: "pane", ReportedCWD: tc.cwd}}}
			for i := 0; i < 2; i++ {
				if got := m.ownerFolderIDForSession(s); got != "child" {
					t.Fatalf("lookup %d: owner=%q, want child", i, got)
				}
			}
			m.codeWS.Data.Folders[1].ID = "renamed_child"
			if got := m.ownerFolderIDForSession(s); got != "renamed_child" {
				t.Fatalf("index did not invalidate after folder replacement: %s", got)
			}
		})
	}
}

func TestWSLUNCRequiresExactServerName(t *testing.T) {
	for _, s := range []string{`\\wsl$\Ubuntu\home`, `\\WSL.LOCALHOST\Ubuntu\home`, "//wsl.localhost/Ubuntu/home"} {
		if !isWSLUNCFast(s) {
			t.Errorf("rejected WSL path %q", s)
		}
	}
	for _, s := range []string{`\\wslfiles\share`, `\\wsl.localhost.backup\share`, `\\wsl$backup\share`, `\\wsl.localhost\`, "", "/home"} {
		if isWSLUNCFast(s) {
			t.Errorf("ordinary or incomplete path classified as WSL: %q", s)
		}
	}
}
