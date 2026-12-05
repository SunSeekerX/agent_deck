package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildAgentPromptCommandAndInjectionDefense(t *testing.T) {
	cases := []struct {
		name    string
		agentID string
		prompt  string
		isPS    bool
		want    string
	}{
		{
			name:    "claude_posix",
			agentID: "claude",
			prompt:  "fix login bug",
			isPS:    false,
			want:    "claude -- 'fix login bug'",
		},
		{
			name:    "codex_posix",
			agentID: "codex",
			prompt:  "add unit tests",
			isPS:    false,
			want:    "codex 'add unit tests'",
		},
		{
			name:    "gemini_posix",
			agentID: "gemini",
			prompt:  "refactor router",
			isPS:    false,
			want:    "gemini -i 'refactor router'",
		},
		{
			name:    "opencode_posix",
			agentID: "opencode",
			prompt:  "audit sql queries",
			isPS:    false,
			want:    "opencode --prompt 'audit sql queries'",
		},
		{
			name:    "agy_posix",
			agentID: "agy",
			prompt:  "implement git worktree",
			isPS:    false,
			want:    "agy 'implement git worktree'",
		},
		{
			name:    "empty_prompt_returns_base_cli",
			agentID: "claude",
			prompt:  "   ",
			isPS:    false,
			want:    "claude",
		},
		{
			name:    "shell_never_executes_prompt",
			agentID: "shell",
			prompt:  "rm -rf /",
			isPS:    false,
			want:    "",
		},
		{
			name:    "posix_escapes_single_quote_and_newlines",
			agentID: "claude",
			prompt:  "don't run $(whoami)\n; rm -rf /",
			isPS:    false,
			want:    `claude -- 'don'\''t run $(whoami) ; rm -rf /'`,
		},
		{
			name:    "powershell_doubles_ascii_and_unicode_quotes",
			agentID: "codex",
			prompt:  "it's $(calc) \u2019; evil",
			isPS:    true,
			want:    "codex 'it''s $(calc) \u2019\u2019; evil'",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if !tc.isPS {
				got = BuildAgentPromptCommand(tc.agentID, tc.prompt)
			} else {
				got = BuildAgentPromptCommandForShell(tc.agentID, tc.prompt, true)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestComputeWorktreePathSiblingDirectory(t *testing.T) {
	hostWin, unixWin, err := ComputeWorktreePath(`D:\code\ssx\agent_deck`, "feat/auth-v2")
	if err != nil {
		t.Fatalf("ComputeWorktreePath windows failed: %v", err)
	}
	wantWin := `D:\code\ssx\agent_deck_worktrees\feat_auth_v2`
	if hostWin != wantWin || unixWin != "" {
		t.Fatalf("windows worktree path = (%q, %q), want (%q, \"\")", hostWin, unixWin, wantWin)
	}

	hostWSL, unixWSL, err := ComputeWorktreePath(`\\wsl.localhost\Ubuntu-24.04\home\ssx\agent_deck`, "wt/fix_login")
	if err != nil {
		t.Fatalf("ComputeWorktreePath WSL failed: %v", err)
	}
	wantHostWSL := `\\wsl.localhost\Ubuntu-24.04\home\ssx\agent_deck_worktrees\wt_fix_login`
	wantUnixWSL := `/home/ssx/agent_deck_worktrees/wt_fix_login`
	if hostWSL != wantHostWSL || unixWSL != wantUnixWSL {
		t.Fatalf("WSL worktree path = (%q, %q), want (%q, %q)", hostWSL, unixWSL, wantHostWSL, wantUnixWSL)
	}

	hostPOSIX, _, err := ComputeWorktreePath("/srv/projects/demo", "bugfix/port-offset")
	if err != nil {
		t.Fatalf("ComputeWorktreePath posix failed: %v", err)
	}
	wantPOSIX := "/srv/projects/demo_worktrees/bugfix_port_offset"
	if hostPOSIX != wantPOSIX {
		t.Fatalf("posix worktree path = %q, want %q", hostPOSIX, wantPOSIX)
	}

	// Non-ASCII task titles must yield unique valid branch names without colliding.
	b1 := BranchNameFromTask("优化订单导出流式分页", 1)
	b2 := BranchNameFromTask("补齐管理后台筛选与导出", 2)
	if b1 == b2 || !strings.HasPrefix(b1, "wt/") || !strings.HasPrefix(b2, "wt/") {
		t.Fatalf("expected distinct valid wt/ branches, got b1=%q b2=%q", b1, b2)
	}
}

func TestCopyEnvFilesAndPortOffset(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	envRaw := "# app config\r\nAPP_NAME=demo\r\nPORT=5173 # dev server\r\n"
	localRaw := "export PORT=\"8080\"\nAPI_KEY=secret\n"
	devRaw := "DEBUG=true\n"
	exampleRaw := "PORT=3000\n"

	if err := os.WriteFile(filepath.Join(srcDir, ".env"), []byte(envRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".env.local"), []byte(localRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".env.development.local"), []byte(devRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".env.example"), []byte(exampleRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	copied, basePort, assignedPort, extraEnv, err := CopyEnvFilesWithPortOffset(srcDir, dstDir, 20, true)
	if err != nil {
		t.Fatalf("CopyEnvFilesWithPortOffset failed: %v", err)
	}
	if len(copied) != 3 {
		t.Fatalf("expected 3 env files copied (skipping .env.example), got %v", copied)
	}
	if basePort != 5173 || assignedPort != 5193 {
		t.Fatalf("ports = (%d, %d), want (5173, 5193)", basePort, assignedPort)
	}
	if extraEnv["PORT"] != "5193" {
		t.Fatalf("ExtraEnv[PORT] = %q, want 5193", extraEnv["PORT"])
	}

	gotEnv, err := os.ReadFile(filepath.Join(dstDir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	wantEnv := "# app config\r\nAPP_NAME=demo\r\nPORT=5193 # dev server\r\n"
	if string(gotEnv) != wantEnv {
		t.Fatalf("rewritten .env = %q, want %q", string(gotEnv), wantEnv)
	}

	gotLocal, err := os.ReadFile(filepath.Join(dstDir, ".env.local"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotLocal), `export PORT="8100"`) {
		t.Fatalf("rewritten .env.local did not preserve export+quotes: %q", string(gotLocal))
	}

	if _, err := os.Stat(filepath.Join(dstDir, ".env.example")); !os.IsNotExist(err) {
		t.Fatalf(".env.example should not be copied")
	}
}

func TestParsePorcelainStatusAndWorktreeList(t *testing.T) {
	rawStatus := strings.Join([]string{
		"## feat/gitops...origin/feat/gitops [ahead 2, behind 1]",
		"MM app/main.go",
		"A  app/new_file.go",
		"R  old/path.go -> new/path.go",
		" D removed.txt",
		"?? scratch/notes.md",
	}, "\n")

	branch, upstream, ahead, behind, changes := ParsePorcelainStatus(rawStatus)
	if branch != "feat/gitops" || upstream != "origin/feat/gitops" || ahead != 2 || behind != 1 {
		t.Fatalf("unexpected header parse: branch=%q upstream=%q ahead=%d behind=%d", branch, upstream, ahead, behind)
	}
	// MM emits both staged + unstaged -> total 6 entries.
	if len(changes) != 6 {
		t.Fatalf("expected 6 change entries, got %d: %+v", len(changes), changes)
	}
	if changes[0].RelPath != "app/main.go" || !changes[0].Staged || changes[0].Code != "M" {
		t.Fatalf("unexpected staged MM entry: %+v", changes[0])
	}
	if changes[1].RelPath != "app/main.go" || changes[1].Staged || changes[1].Code != "M" {
		t.Fatalf("unexpected unstaged MM entry: %+v", changes[1])
	}
	if changes[3].Code != "R" || changes[3].OrigPath != "old/path.go" || changes[3].RelPath != "new/path.go" {
		t.Fatalf("unexpected rename entry: %+v", changes[3])
	}
	if changes[5].Code != "U" || changes[5].Staged || changes[5].RelPath != "scratch/notes.md" {
		t.Fatalf("unexpected untracked entry: %+v", changes[5])
	}

	rawNumstat := "12\t4\tapp/main.go\n-\t-\tassets/icon.png\n3\t1\t{old => new}/path.go\n"
	stats := ParseNumstat(rawNumstat)
	if stats["app/main.go"] != [2]int{12, 4} {
		t.Fatalf("unexpected numstat for app/main.go: %+v", stats)
	}
	if stats["new/path.go"] != [2]int{3, 1} {
		t.Fatalf("unexpected numstat for rename: %+v", stats)
	}

	rawWT := strings.Join([]string{
		"worktree /tmp/repo",
		"HEAD 1234567890abcdef",
		"branch refs/heads/main",
		"",
		"worktree /tmp/repo_worktrees/wt_feat",
		"HEAD abcdef1234567890",
		"branch refs/heads/wt/feat",
		"",
	}, "\n")
	wts := ParseWorktreeListPorcelain(rawWT)
	if len(wts) != 2 || !wts[0].IsMain || wts[0].Branch != "main" || wts[1].IsMain || wts[1].Branch != "wt/feat" {
		t.Fatalf("unexpected parsed worktrees: %+v", wts)
	}
}

func TestRealGitRepoAndWorktreeLifecycle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "sample_repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitHelper := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGitHelper(repoDir, "init")
	runGitHelper(repoDir, "config", "user.email", "tester@example.com")
	runGitHelper(repoDir, "config", "user.name", "Tester")

	readme := filepath.Join(repoDir, "README.md")
	if err := os.WriteFile(readme, []byte("# Sample\nline 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".env"), []byte("PORT=4000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(".env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitHelper(repoDir, "add", "README.md", ".gitignore")
	runGitHelper(repoDir, "commit", "-m", "chore: initial commit")

	st, err := DetectRepoStatus(ctx, repoDir)
	if err != nil {
		t.Fatalf("DetectRepoStatus failed: %v", err)
	}
	if !st.IsRepo || !st.Clean || st.Branch == "" {
		t.Fatalf("expected clean git repo, got %+v", st)
	}

	// Modify README and inspect diff + stage + unstage + commit.
	if err := os.WriteFile(readme, []byte("# Sample\nline 1\nline 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTxt, newTxt, unified, err := FileDiff(ctx, repoDir, "README.md", false)
	if err != nil {
		t.Fatalf("FileDiff failed: %v", err)
	}
	if !strings.Contains(oldTxt, "line 1") || !strings.Contains(newTxt, "line 2") || !strings.Contains(unified, "+line 2") {
		t.Fatalf("unexpected FileDiff result: old=%q new=%q unified=%q", oldTxt, newTxt, unified)
	}
	if err := StageFiles(ctx, repoDir, "README.md"); err != nil {
		t.Fatalf("StageFiles failed: %v", err)
	}
	if err := UnstageFiles(ctx, repoDir, "README.md"); err != nil {
		t.Fatalf("UnstageFiles failed: %v", err)
	}
	if err := RevertFile(ctx, repoDir, "README.md", false); err != nil {
		t.Fatalf("RevertFile failed: %v", err)
	}

	stAfterRevert, err := DetectRepoStatus(ctx, repoDir)
	if err != nil || !stAfterRevert.Clean {
		t.Fatalf("expected clean repo after revert, err=%v st=%+v", err, stAfterRevert)
	}

	// Create isolated sibling worktree with .env copy + PORT offset.
	wtRes, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir:    repoDir,
		Branch:     "feat/worktree_test",
		CopyEnv:    true,
		PortOffset: 15,
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if !strings.Contains(wtRes.WorktreePath, "sample_repo_worktrees") {
		t.Fatalf("expected sibling _worktrees directory, got %q", wtRes.WorktreePath)
	}
	if wtRes.ExtraEnv["PORT"] != "4015" {
		t.Fatalf("expected ExtraEnv PORT=4015, got %+v", wtRes.ExtraEnv)
	}

	wts, err := ListWorktrees(ctx, repoDir)
	if err != nil {
		t.Fatalf("ListWorktrees failed: %v", err)
	}
	if len(wts) != 2 {
		t.Fatalf("expected 2 worktrees, got %d: %+v", len(wts), wts)
	}

	// Commit a change inside worktree, merge back into main, then remove worktree & branch.
	wtFile := filepath.Join(wtRes.WorktreePath, "feature.txt")
	if err := os.WriteFile(wtFile, []byte("hello worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := StageFiles(ctx, wtRes.WorktreePath, "feature.txt"); err != nil {
		t.Fatalf("StageFiles in worktree failed: %v", err)
	}
	if _, err := Commit(ctx, wtRes.WorktreePath, "feat: add feature file"); err != nil {
		t.Fatalf("Commit in worktree failed: %v", err)
	}

	mergeRes, err := MergeWorktreeBranch(ctx, repoDir, wtRes.Branch)
	if err != nil || !mergeRes.Merged {
		t.Fatalf("MergeWorktreeBranch failed: res=%+v err=%v", mergeRes, err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "feature.txt")); err != nil {
		t.Fatalf("expected merged feature.txt in main repo: %v", err)
	}

	if err := RemoveWorktree(ctx, repoDir, wtRes.WorktreePath, true); err != nil {
		t.Fatalf("RemoveWorktree failed: %v", err)
	}
	wtsAfter, err := ListWorktrees(ctx, repoDir)
	if err != nil || len(wtsAfter) != 1 {
		t.Fatalf("expected 1 worktree after removal, got %d err=%v", len(wtsAfter), err)
	}
}
