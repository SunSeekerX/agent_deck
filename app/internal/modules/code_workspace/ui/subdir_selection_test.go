package ui

import (
	"path/filepath"
	"testing"

	codews "agent_deck/internal/modules/code_workspace"
)

func TestWorkspaceActiveSubDirSelectionAndReset(t *testing.T) {
	rootDir := t.TempDir()
	subDir := filepath.Join(rootDir, "apps", "web")
	otherDir := t.TempDir()

	m := &Module{
		codeWS: codeWorkspaceUIState{
			Data: codews.CodeWorkspaceState{
				Folders: []codews.WorkspaceFolder{
					{ID: "f1", Name: "monorepo", Path: rootDir},
					{ID: "f2", Name: "other", Path: otherDir},
				},
				ActiveFolderID: "f1",
			},
			QuickCmdCache: map[string][]codews.ProjectQuickCommand{},
		},
	}

	if got := m.activeWorkingDir(); !equalPath(got, rootDir) {
		t.Fatalf("initial activeWorkingDir = %q, want %q", got, rootDir)
	}
	if rel := m.activeWorkingDirRel(); rel != "" {
		t.Fatalf("initial activeWorkingDirRel = %q, want empty", rel)
	}

	// 选中嵌套子目录
	m.setActiveSubDir("f1", subDir)
	if got := m.activeWorkingDir(); !equalPath(got, subDir) {
		t.Fatalf("after setActiveSubDir: got %q, want %q", got, subDir)
	}
	if rel := m.activeWorkingDirRel(); rel != "apps/web" {
		t.Fatalf("activeWorkingDirRel = %q, want apps/web", rel)
	}

	// 越界目录（不属于当前根目录）不得生效，自动回退根目录
	m.setActiveSubDir("f1", otherDir)
	if got := m.activeWorkingDir(); !equalPath(got, rootDir) {
		t.Fatalf("out-of-root subdir should fallback to root, got %q", got)
	}

	// 再次选中并清除
	m.setActiveSubDir("f1", subDir)
	m.clearActiveSubDir()
	if got := m.activeWorkingDir(); !equalPath(got, rootDir) || m.activeWorkingDirRel() != "" {
		t.Fatalf("clearActiveSubDir failed: dir=%q rel=%q", got, m.activeWorkingDirRel())
	}

	// WSL Unix 路径拼接不得变成反斜杠
	if got := joinWorkspaceSubPath("/home/ssx/repo", "website"); got != "/home/ssx/repo/website" {
		t.Fatalf("joinWorkspaceSubPath Unix got %q", got)
	}
}
