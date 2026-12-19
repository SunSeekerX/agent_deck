package gitops

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func runWorktreeAdvTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func initWorktreeAdvTestRepo(t *testing.T, repoDir string) {
	t.Helper()
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runWorktreeAdvTestGit(t, repoDir, "init")
	runWorktreeAdvTestGit(t, repoDir, "symbolic-ref", "HEAD", "refs/heads/main")
	runWorktreeAdvTestGit(t, repoDir, "config", "user.email", "tester@example.com")
	runWorktreeAdvTestGit(t, repoDir, "config", "user.name", "Tester")
	runWorktreeAdvTestGit(t, repoDir, "config", "commit.gpgsign", "false")
	runWorktreeAdvTestGit(t, repoDir, "config", "core.autocrlf", "false")

	gitignore := "node_modules\nwebsite/node_modules\n.venv\n"
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(gitignore), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "website"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "website", "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runWorktreeAdvTestGit(t, repoDir, "add", ".")
	runWorktreeAdvTestGit(t, repoDir, "commit", "-m", "chore: initial commit")
}

func TestWorktreeAdvancedValidationHelpers(t *testing.T) {
	t.Parallel()

	validDirs := []string{"node_modules", "website/node_modules", ".venv", `website\node_modules`, "packages/ui/node_modules/"}
	for _, d := range validDirs {
		if _, err := validateDepRelDir(d); err != nil {
			t.Fatalf("validateDepRelDir(%q) unexpected error: %v", d, err)
		}
	}

	invalidDirs := []string{
		"",
		"   ",
		".",
		"..",
		"../node_modules",
		"a/../node_modules",
		`a\..\b`,
		"/etc/passwd",
		`\Windows\System32`,
		`C:\node_modules`,
		"C:node_modules",
		".git",
		".git/hooks",
		"sub/.git",
		"bad\x00dir",
		"bad\tdir",
		"bad\ndir",
	}
	for _, d := range invalidDirs {
		if got, err := validateDepRelDir(d); err == nil {
			t.Fatalf("validateDepRelDir(%q) expected rejection, got %q", d, got)
		}
	}

	for _, br := range []string{"main", "feat/auth-v2", "wt/t1_fix", "Release/v1.0"} {
		if !isSafeBranchName(br) {
			t.Fatalf("isSafeBranchName(%q) = false, want true", br)
		}
	}
	for _, br := range []string{"", "-f", "--delete", "HEAD", "@", "a..b", "a@{0}", "a//b", "/a", "a/", "a.", "a/.b", "a.lock", "a b", "a~1", "a^2"} {
		if isSafeBranchName(br) {
			t.Fatalf("isSafeBranchName(%q) = true, want false", br)
		}
	}
}

func TestMaterializeAndUnlinkWorktreeDeps(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "deps_repo")
	initWorktreeAdvTestRepo(t, repoDir)

	// Populate shared dependency directories in repoRoot with sentinel files.
	rootNM := filepath.Join(repoDir, "node_modules")
	if err := os.MkdirAll(rootNM, 0o755); err != nil {
		t.Fatal(err)
	}
	rootSentinel := filepath.Join(rootNM, "sentinel.txt")
	if err := os.WriteFile(rootSentinel, []byte("keep-me-intact\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	webNM := filepath.Join(repoDir, "website", "node_modules")
	if err := os.MkdirAll(webNM, 0o755); err != nil {
		t.Fatal(err)
	}
	webSentinel := filepath.Join(webNM, "web_sentinel.txt")
	if err := os.WriteFile(webSentinel, []byte("keep-web-intact\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/materialize_deps",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}

	// Reject traversal / absolute relDirs before touching filesystem.
	if _, err := MaterializeWorktreeDeps(ctx, repoDir, wt.WorktreePath, []string{"../escape"}); err == nil {
		t.Fatalf("expected MaterializeWorktreeDeps to reject '..' traversal")
	}
	if _, err := MaterializeWorktreeDeps(ctx, repoDir, wt.WorktreePath, []string{"/abs/node_modules"}); err == nil {
		t.Fatalf("expected MaterializeWorktreeDeps to reject absolute path")
	}

	// Default relDirs should link node_modules + website/node_modules and skip missing .venv.
	res, err := MaterializeWorktreeDeps(ctx, repoDir, wt.WorktreePath, nil)
	if err != nil {
		t.Fatalf("MaterializeWorktreeDeps failed: %v", err)
	}
	if !slices.Equal(res.Linked, []string{"node_modules", "website/node_modules"}) {
		t.Fatalf("Linked = %v, want [node_modules website/node_modules]", res.Linked)
	}
	if !slices.Equal(res.Skipped, []string{".venv"}) {
		t.Fatalf("Skipped = %v, want [.venv]", res.Skipped)
	}

	wtNM := filepath.Join(wt.WorktreePath, "node_modules")
	wtWebNM := filepath.Join(wt.WorktreePath, "website", "node_modules")
	if !isSafeLinkToUnlink(wtNM) {
		t.Fatalf("expected %s to be a verified junction/symlink", wtNM)
	}
	if !isSafeLinkToUnlink(wtWebNM) {
		t.Fatalf("expected %s to be a verified junction/symlink", wtWebNM)
	}
	if isSafeLinkToUnlink(rootNM) {
		t.Fatalf("regular directory %s must NEVER satisfy isSafeLinkToUnlink", rootNM)
	}

	// Sentinel file must be readable through the materialized link.
	gotViaLink, err := os.ReadFile(filepath.Join(wtNM, "sentinel.txt"))
	if err != nil || string(gotViaLink) != "keep-me-intact\n" {
		t.Fatalf("read via materialized link = (%q, %v), want keep-me-intact", string(gotViaLink), err)
	}

	// Manifest must live inside the worktree's own gitdir (ZERO untracked files in worktree).
	gitDirHost, err := resolveWorktreeGitDir(ctx, resolveGitTarget(wt.WorktreePath))
	if err != nil {
		t.Fatalf("resolveWorktreeGitDir failed: %v", err)
	}
	manifestPath := filepath.Join(gitDirHost, worktreeLinksManifestName)
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("expected manifest at %s, err=%v", manifestPath, err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, worktreeLinksManifestName)); !os.IsNotExist(err) {
		t.Fatalf("manifest must not be created inside worktree working directory")
	}

	// Worktree git status must remain completely clean.
	wtStatus := strings.TrimSpace(runWorktreeAdvTestGit(t, wt.WorktreePath, "status", "--porcelain=v1"))
	if wtStatus != "" {
		t.Fatalf("expected clean worktree git status after materializing deps, got:\n%s", wtStatus)
	}

	// Second call is idempotent: skips already-linked dirs while preserving manifest.
	res2, err := MaterializeWorktreeDeps(ctx, repoDir, wt.WorktreePath, nil)
	if err != nil {
		t.Fatalf("second MaterializeWorktreeDeps failed: %v", err)
	}
	if len(res2.Linked) != 0 || len(res2.Skipped) != 3 {
		t.Fatalf("unexpected second MaterializeWorktreeDeps result: %+v", res2)
	}

	// UnlinkMaterializedDeps removes ONLY the links and leaves source sentinel files 100% intact.
	if err := UnlinkMaterializedDeps(ctx, wt.WorktreePath); err != nil {
		t.Fatalf("UnlinkMaterializedDeps failed: %v", err)
	}
	if _, err := os.Lstat(wtNM); !os.IsNotExist(err) {
		t.Fatalf("expected %s link removed, lstat err=%v", wtNM, err)
	}
	if _, err := os.Lstat(wtWebNM); !os.IsNotExist(err) {
		t.Fatalf("expected %s link removed, lstat err=%v", wtWebNM, err)
	}
	if _, err := os.Stat(manifestPath); !os.IsNotExist(err) {
		t.Fatalf("expected manifest %s deleted after unlink, err=%v", manifestPath, err)
	}
	gotSrc, err := os.ReadFile(rootSentinel)
	if err != nil || string(gotSrc) != "keep-me-intact\n" {
		t.Fatalf("source node_modules/sentinel.txt damaged after unlink: got=%q err=%v", string(gotSrc), err)
	}
	gotWebSrc, err := os.ReadFile(webSentinel)
	if err != nil || string(gotWebSrc) != "keep-web-intact\n" {
		t.Fatalf("source website/node_modules/web_sentinel.txt damaged after unlink: got=%q err=%v", string(gotWebSrc), err)
	}

	// Critical safety check: even if a regular directory sits at a manifest path, UnlinkMaterializedDeps MUST NOT delete it.
	realDir := filepath.Join(wt.WorktreePath, "real_local_deps")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realKeep := filepath.Join(realDir, "important.txt")
	if err := os.WriteFile(realKeep, []byte("never-delete-real-dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tampered, err := json.Marshal(worktreeLinkManifest{
		Version: 1,
		Links: []worktreeLinkEntry{{
			RelDir:     "real_local_deps",
			TargetPath: rootNM,
			LinkPath:   realDir,
			Kind:       "junction",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UnlinkMaterializedDeps(ctx, wt.WorktreePath); err != nil {
		t.Fatalf("UnlinkMaterializedDeps on regular dir manifest failed: %v", err)
	}
	gotReal, err := os.ReadFile(realKeep)
	if err != nil || string(gotReal) != "never-delete-real-dir\n" {
		t.Fatalf("UnlinkMaterializedDeps must NEVER delete a regular directory, got=%q err=%v", string(gotReal), err)
	}
}

func TestPauseAndResumeWorktreeLifecycle(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "pause_repo")
	initWorktreeAdvTestRepo(t, repoDir)

	// Prepare shared node_modules in repoRoot.
	rootNM := filepath.Join(repoDir, "node_modules")
	if err := os.MkdirAll(rootNM, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(rootNM, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("pause-sentinel\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fail closed when target directory lacks .git.
	noGitDir := filepath.Join(repoDir, "plain_subdir")
	if err := os.MkdirAll(noGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := PauseWorktreeToBranch(ctx, repoDir, noGitDir, "main"); err == nil {
		t.Fatalf("expected PauseWorktreeToBranch to fail closed without .git marker")
	}

	const branch = "feat/pause-resume"
	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  branch,
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if wt.Branch != branch {
		t.Fatalf("CreateWorktree branch = %q, want %q", wt.Branch, branch)
	}
	if _, err := MaterializeWorktreeDeps(ctx, repoDir, wt.WorktreePath, nil); err != nil {
		t.Fatalf("MaterializeWorktreeDeps failed: %v", err)
	}

	// Create uncommitted WIP file + tracked modification inside worktree.
	wipFileRel := "wip_feature.txt"
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, wipFileRel), []byte("work in progress\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "README.md"), []byte("# demo updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	paused, err := PauseWorktreeToBranch(ctx, repoDir, wt.WorktreePath, branch)
	if err != nil {
		t.Fatalf("PauseWorktreeToBranch failed: %v", err)
	}
	if paused.Branch != branch || !paused.WasDirty || paused.WIPCommitSHA == "" || paused.RemovedPath == "" {
		t.Fatalf("unexpected PausedWorktreeInfo: %+v", paused)
	}
	if _, err := os.Stat(wt.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected paused worktree dir removed, stat err=%v", err)
	}

	// Source node_modules must remain intact after pause unlinking + removal.
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "pause-sentinel\n" {
		t.Fatalf("source sentinel damaged after pause: %q err=%v", string(raw), err)
	}

	// Verify WIP commit message and SHA on preserved branch.
	tipSHA := strings.TrimSpace(runWorktreeAdvTestGit(t, repoDir, "rev-parse", "refs/heads/"+branch))
	if tipSHA != paused.WIPCommitSHA {
		t.Fatalf("branch %s tip = %q, want %q", branch, tipSHA, paused.WIPCommitSHA)
	}
	tipMsg := strings.TrimSpace(runWorktreeAdvTestGit(t, repoDir, "log", "-1", "--format=%s", branch))
	if tipMsg != pauseWIPCommitMessage {
		t.Fatalf("WIP commit subject = %q, want %q", tipMsg, pauseWIPCommitMessage)
	}

	// Main repo can now check out the paused branch directly!
	runWorktreeAdvTestGit(t, repoDir, "checkout", branch)
	gotInMain, err := os.ReadFile(filepath.Join(repoDir, wipFileRel))
	if err != nil || string(gotInMain) != "work in progress\n" {
		t.Fatalf("expected WIP file present after main checkout: got=%q err=%v", string(gotInMain), err)
	}

	// Resume MUST be blocked while main repo is still checked out on branch.
	if _, err := ResumeWorktreeFromBranch(ctx, repoDir, branch, true); err == nil {
		t.Fatalf("expected ResumeWorktreeFromBranch to block while repoRoot is on %s", branch)
	}

	// Switch main repo back to main, then resume worktree with dep materialization.
	runWorktreeAdvTestGit(t, repoDir, "checkout", "main")
	resumed, err := ResumeWorktreeFromBranch(ctx, repoDir, branch, true)
	if err != nil {
		t.Fatalf("ResumeWorktreeFromBranch failed: %v", err)
	}
	if resumed.Branch != branch || resumed.IsMain || !resumed.Clean || resumed.Path == "" {
		t.Fatalf("unexpected resumed WorktreeInfo: %+v", resumed)
	}

	gotResumedWIP, err := os.ReadFile(filepath.Join(resumed.Path, wipFileRel))
	if err != nil || string(gotResumedWIP) != "work in progress\n" {
		t.Fatalf("expected WIP file restored in resumed worktree: got=%q err=%v", string(gotResumedWIP), err)
	}
	resumedNM := filepath.Join(resumed.Path, "node_modules")
	if !isSafeLinkToUnlink(resumedNM) {
		t.Fatalf("expected materialized node_modules link restored at %s", resumedNM)
	}
	gotResumedDep, err := os.ReadFile(filepath.Join(resumedNM, "sentinel.txt"))
	if err != nil || string(gotResumedDep) != "pause-sentinel\n" {
		t.Fatalf("expected materialized dep readable in resumed worktree: got=%q err=%v", string(gotResumedDep), err)
	}

	// Pausing the now-clean resumed worktree should NOT create another WIP commit.
	pausedClean, err := PauseWorktreeToBranch(ctx, repoDir, resumed.Path, branch)
	if err != nil {
		t.Fatalf("PauseWorktreeToBranch(clean) failed: %v", err)
	}
	if pausedClean.WasDirty || pausedClean.WIPCommitSHA != "" || pausedClean.Branch != branch {
		t.Fatalf("unexpected clean pause info: %+v", pausedClean)
	}
	if tipAfterClean := strings.TrimSpace(runWorktreeAdvTestGit(t, repoDir, "rev-parse", "refs/heads/"+branch)); tipAfterClean != paused.WIPCommitSHA {
		t.Fatalf("clean pause should not advance branch tip: got %q want %q", tipAfterClean, paused.WIPCommitSHA)
	}
}

func TestRemoveWorktreeSafelyProtectsExistingBranch(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "safe_remove_repo")
	initWorktreeAdvTestRepo(t, repoDir)

	rootNM := filepath.Join(repoDir, "node_modules")
	if err := os.MkdirAll(rootNM, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(rootNM, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("remove-safe-sentinel\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-create an existing branch before attaching a worktree to it.
	const existingBranch = "feat/existing-keep"
	runWorktreeAdvTestGit(t, repoDir, "branch", existingBranch)

	wtExisting, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  existingBranch,
	})
	if err != nil {
		t.Fatalf("CreateWorktree(existing) failed: %v", err)
	}
	if wtExisting.Branch != existingBranch {
		t.Fatalf("CreateWorktree(existing) branch = %q, want %q", wtExisting.Branch, existingBranch)
	}
	if _, err := MaterializeWorktreeDeps(ctx, repoDir, wtExisting.WorktreePath, nil); err != nil {
		t.Fatalf("MaterializeWorktreeDeps(existing) failed: %v", err)
	}

	// Even when deleteBranch=true, isExistingBranch=true MUST protect the branch from deletion.
	if err := RemoveWorktreeSafely(ctx, repoDir, wtExisting.WorktreePath, existingBranch, true, true); err != nil {
		t.Fatalf("RemoveWorktreeSafely(existing) failed: %v", err)
	}
	if _, err := os.Stat(wtExisting.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected existing-branch worktree dir removed, stat err=%v", err)
	}
	runWorktreeAdvTestGit(t, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+existingBranch)

	// New branch with deleteBranch=true and isExistingBranch=false SHOULD be deleted cleanly.
	const ephemeralBranch = "feat/ephemeral-drop"
	wtEphemeral, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  ephemeralBranch,
	})
	if err != nil {
		t.Fatalf("CreateWorktree(ephemeral) failed: %v", err)
	}
	if wtEphemeral.Branch != ephemeralBranch {
		t.Fatalf("CreateWorktree(ephemeral) branch = %q, want %q", wtEphemeral.Branch, ephemeralBranch)
	}
	if _, err := MaterializeWorktreeDeps(ctx, repoDir, wtEphemeral.WorktreePath, nil); err != nil {
		t.Fatalf("MaterializeWorktreeDeps(ephemeral) failed: %v", err)
	}
	if err := RemoveWorktreeSafely(ctx, repoDir, wtEphemeral.WorktreePath, ephemeralBranch, true, false); err != nil {
		t.Fatalf("RemoveWorktreeSafely(ephemeral) failed: %v", err)
	}
	if _, err := os.Stat(wtEphemeral.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected ephemeral worktree dir removed, stat err=%v", err)
	}
	checkCmd := exec.Command("git", "-C", repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+ephemeralBranch)
	if err := checkCmd.Run(); err == nil {
		t.Fatalf("expected ephemeral branch %s to be deleted", ephemeralBranch)
	}

	// Source node_modules/sentinel.txt MUST survive both removals untouched.
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "remove-safe-sentinel\n" {
		t.Fatalf("source sentinel damaged after RemoveWorktreeSafely: got=%q err=%v", string(raw), err)
	}

	// Removing main repo must always be refused.
	if err := RemoveWorktreeSafely(ctx, repoDir, repoDir, "main", false, true); err == nil {
		t.Fatalf("expected RemoveWorktreeSafely on main repo to be refused")
	}
}

func TestRemoveWorktreeSafelyPreservesSwitchedUserBranch(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "switched_branch_repo")
	initWorktreeAdvTestRepo(t, repoDir)

	const expectedBranch = "feat/auto-task-wt"
	const userBranch = "user-branch"

	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  expectedBranch,
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}

	// Simulate user switching the worktree away from expectedBranch to user-branch with unmerged work.
	runWorktreeAdvTestGit(t, wt.WorktreePath, "checkout", "-b", userBranch)
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "user_work.txt"), []byte("precious user commit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runWorktreeAdvTestGit(t, wt.WorktreePath, "add", "user_work.txt")
	runWorktreeAdvTestGit(t, wt.WorktreePath, "commit", "-m", "feat: precious user work")

	// Even with deleteBranch=true and isExistingBranch=false, RemoveWorktreeSafely MUST NOT delete user-branch!
	if err := RemoveWorktreeSafely(ctx, repoDir, wt.WorktreePath, expectedBranch, true, false); err != nil {
		t.Fatalf("RemoveWorktreeSafely failed: %v", err)
	}
	if _, err := os.Stat(wt.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected switched worktree directory removed, stat err=%v", err)
	}

	// Both user-branch (switched-to) and expectedBranch (not currently checked out) MUST remain intact.
	runWorktreeAdvTestGit(t, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+userBranch)
	runWorktreeAdvTestGit(t, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+expectedBranch)
}

func TestPauseAndResumePreservesGitignoredFiles(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "pause_ignored_repo")
	initWorktreeAdvTestRepo(t, repoDir)

	// Ignore .env.local and *.local.json in addition to default materialized dep dirs.
	gitignore := "node_modules\nwebsite/node_modules\n.venv\n.env.local\n*.local.json\n"
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(gitignore), 0o644); err != nil {
		t.Fatal(err)
	}
	runWorktreeAdvTestGit(t, repoDir, "add", ".gitignore")
	runWorktreeAdvTestGit(t, repoDir, "commit", "-m", "chore: ignore local env and json")

	rootNM := filepath.Join(repoDir, "node_modules")
	if err := os.MkdirAll(rootNM, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(rootNM, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("ignored-pause-sentinel\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const branch = "feat/preserve-ignored"
	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  branch,
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if _, err := MaterializeWorktreeDeps(ctx, repoDir, wt.WorktreePath, nil); err != nil {
		t.Fatalf("MaterializeWorktreeDeps failed: %v", err)
	}

	// Write gitignored local files inside the worktree.
	const envLocalContent = "API_KEY=super_secret_local_123\nPORT=3109\n"
	const nestedCfgContent = "{\"debug\":true,\"note\":\"local\"}\n"
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, ".env.local"), []byte(envLocalContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wt.WorktreePath, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "config", "dev.local.json"), []byte(nestedCfgContent), 0o600); err != nil {
		t.Fatal(err)
	}

	paused, err := PauseWorktreeToBranch(ctx, repoDir, wt.WorktreePath, branch)
	if err != nil {
		t.Fatalf("PauseWorktreeToBranch failed: %v", err)
	}
	if paused.Branch != branch {
		t.Fatalf("paused.Branch = %q, want %q", paused.Branch, branch)
	}
	if _, err := os.Stat(wt.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected paused worktree dir removed, stat err=%v", err)
	}

	// Verify backup manifest exists under <gitCommonDir>/agent_deck_paused_ignored/<safeBranch>/manifest.json
	// and does NOT include unlinked materialized node_modules.
	backupDir := filepath.Join(repoDir, ".git", pausedIgnoredDirName, pausedIgnoredBranchDirName(branch))
	manifestRaw, err := os.ReadFile(filepath.Join(backupDir, pausedIgnoredManifestName))
	if err != nil {
		t.Fatalf("expected paused ignored manifest at %s: %v", backupDir, err)
	}
	var manifest pausedIgnoredManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("parse paused ignored manifest: %v", err)
	}
	backedRels := make([]string, 0, len(manifest.Files))
	for _, f := range manifest.Files {
		backedRels = append(backedRels, f.RelPath)
	}
	if !slices.Equal(backedRels, []string{".env.local", "config/dev.local.json"}) {
		t.Fatalf("backed up ignored rels = %v, want [.env.local config/dev.local.json]", backedRels)
	}

	// Resume worktree -> MUST restore .env.local & config/dev.local.json with identical contents and clean backup dir!
	resumed, err := ResumeWorktreeFromBranch(ctx, repoDir, branch, true)
	if err != nil {
		t.Fatalf("ResumeWorktreeFromBranch failed: %v", err)
	}

	gotEnv, err := os.ReadFile(filepath.Join(resumed.Path, ".env.local"))
	if err != nil || string(gotEnv) != envLocalContent {
		t.Fatalf("restored .env.local = (%q, %v), want %q", string(gotEnv), err, envLocalContent)
	}
	gotCfg, err := os.ReadFile(filepath.Join(resumed.Path, "config", "dev.local.json"))
	if err != nil || string(gotCfg) != nestedCfgContent {
		t.Fatalf("restored config/dev.local.json = (%q, %v), want %q", string(gotCfg), err, nestedCfgContent)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatalf("expected backup dir %s removed after restore, stat err=%v", backupDir, err)
	}
	// Materialized node_modules must also be restored and source sentinel untouched.
	if raw, err := os.ReadFile(filepath.Join(resumed.Path, "node_modules", "sentinel.txt")); err != nil || string(raw) != "ignored-pause-sentinel\n" {
		t.Fatalf("expected materialized node_modules restored, got=%q err=%v", string(raw), err)
	}

	// Verify restore rejects '..' path traversal in a tampered manifest without touching parent dirs.
	tamperedDir := filepath.Join(repoDir, ".git", pausedIgnoredDirName, pausedIgnoredBranchDirName(branch))
	if err := os.MkdirAll(filepath.Join(tamperedDir, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tamperedDir, "blobs", "000000"), []byte("bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tamperedManifest, err := json.Marshal(pausedIgnoredManifest{
		Version: 1,
		Branch:  branch,
		Files: []pausedIgnoredFileEntry{{
			RelPath: "../escape_outside_wt.env",
			Stored:  "blobs/000000",
			Size:    4,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tamperedDir, pausedIgnoredManifestName), tamperedManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := restorePausedIgnoredFilesLocal(ctx, resolveGitTarget(repoDir), resumed.Path, pausedIgnoredBranchDirName(branch)); err == nil {
		t.Fatalf("expected restorePausedIgnoredFilesLocal to reject '..' traversal in tampered manifest")
	}
}

func TestCreateWorktreeRelativizesDotGitForCrossOS(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "cross_os_wt_repo")
	initWorktreeAdvTestRepo(t, repoDir)

	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/cross-os-gitdir",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}

	rawDotGit, err := os.ReadFile(filepath.Join(wt.WorktreePath, ".git"))
	if err != nil {
		t.Fatalf("read worktree .git: %v", err)
	}
	dotGitLine := strings.TrimSpace(string(rawDotGit))
	if !strings.HasPrefix(dotGitLine, "gitdir: ../") {
		t.Fatalf("expected relative POSIX gitdir in linked worktree .git, got %q", dotGitLine)
	}
	if strings.Contains(dotGitLine, `\`) || strings.Contains(dotGitLine, ":/") {
		t.Fatalf("expected no Windows backslash or drive prefix in linked worktree .git, got %q", dotGitLine)
	}

	out := runWorktreeAdvTestGit(t, wt.WorktreePath, "rev-parse", "--is-inside-work-tree")
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("git rev-parse --is-inside-work-tree = %q, want true", out)
	}

	list, err := ListWorktrees(ctx, repoDir)
	if err != nil {
		t.Fatalf("ListWorktrees: %v", err)
	}
	matched := findMatchingWorktree(list, wt.WorktreePath)
	if matched == nil || matched.Prunable {
		t.Fatalf("expected non-prunable linked worktree in ListWorktrees, got %+v", matched)
	}

	// Optional live cross-OS WSL Linux git verification when AGENT_DECK_LIVE_WIRE_TEST=1 on Windows.
	if runtime.GOOS == "windows" && os.Getenv("AGENT_DECK_LIVE_WIRE_TEST") == "1" {
		if wslPath, ok := windowsDriveToWSLForTest(wt.WorktreePath); ok {
			wslCmd := exec.CommandContext(ctx, "wsl.exe", "-e", "git", "-C", wslPath, "rev-parse", "--is-inside-work-tree")
			wslOut, werr := wslCmd.CombinedOutput()
			if werr != nil || strings.TrimSpace(string(wslOut)) != "true" {
				t.Fatalf("WSL git rev-parse inside Windows-created linked worktree failed: out=%q err=%v", string(wslOut), werr)
			}
			if err := os.WriteFile(filepath.Join(wt.WorktreePath, "wsl_probe.txt"), []byte("cross-os\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			addCmd := exec.CommandContext(ctx, "wsl.exe", "-e", "git", "-C", wslPath, "add", "wsl_probe.txt")
			if out, err := addCmd.CombinedOutput(); err != nil {
				t.Fatalf("WSL git add failed: %s (%v)", string(out), err)
			}
			commitCmd := exec.CommandContext(ctx, "wsl.exe", "-e", "git", "-C", wslPath, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "wsl cross-os commit")
			if out, err := commitCmd.CombinedOutput(); err != nil {
				t.Fatalf("WSL git commit failed: %s (%v)", string(out), err)
			}
			winLog := runWorktreeAdvTestGit(t, wt.WorktreePath, "log", "-1", "--pretty=%s")
			if strings.TrimSpace(winLog) != "wsl cross-os commit" {
				t.Fatalf("Windows git log after WSL commit = %q, want %q", winLog, "wsl cross-os commit")
			}
		}
	}
}

func windowsDriveToWSLForTest(winPath string) (string, bool) {
	cleaned := filepath.Clean(winPath)
	if len(cleaned) < 3 || cleaned[1] != ':' || (cleaned[2] != '\\' && cleaned[2] != '/') {
		return "", false
	}
	drive := strings.ToLower(cleaned[:1])
	rest := filepath.ToSlash(cleaned[2:])
	return "/mnt/" + drive + rest, true
}
