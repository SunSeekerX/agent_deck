package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func runCheckpointTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func initTestRepoMain(t *testing.T, repoDir string) {
	t.Helper()
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "init")
	runCheckpointTestGit(t, repoDir, "symbolic-ref", "HEAD", "refs/heads/main")
	runCheckpointTestGit(t, repoDir, "config", "user.email", "tester@example.com")
	runCheckpointTestGit(t, repoDir, "config", "user.name", "Tester")
	runCheckpointTestGit(t, repoDir, "config", "commit.gpgsign", "false")
	runCheckpointTestGit(t, repoDir, "config", "core.autocrlf", "false")
}

func TestTruncateUTF8BytesAndSanitizeTaskID(t *testing.T) {
	t.Parallel()

	sample := "abc你好世界🚀end"
	for limit := 0; limit <= len(sample)+2; limit++ {
		got, trunc := truncateUTF8Bytes(sample, limit)
		if len(got) > limit {
			t.Fatalf("limit=%d: len(got)=%d exceeds limit", limit, len(got))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("limit=%d: truncated string is not valid UTF-8: %q", limit, got)
		}
		wantTrunc := limit < len(sample)
		if trunc != wantTrunc {
			t.Fatalf("limit=%d: truncated=%v, want %v (got=%q)", limit, trunc, wantTrunc, got)
		}
	}

	taskCases := []struct {
		in   string
		want string
	}{
		{in: "", want: "task"},
		{in: "   ", want: "task"},
		{in: "...", want: "task"},
		{in: "中文任务", want: "task"},
		{in: "task-123_v2", want: "task-123_v2"},
		{in: "feat/alpha..1.lock", want: "feat_alpha.1"},
		{in: "a.lock.lock", want: "a"},
		{in: "..leading.and.trailing..", want: "leading.and.trailing"},
	}
	for _, tc := range taskCases {
		if got := sanitizeCheckpointTaskID(tc.in); got != tc.want {
			t.Fatalf("sanitizeCheckpointTaskID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDiffAgainstBaseAndUntracked(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "diff_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "base.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "keep.txt"), []byte("keep1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: base commit")
	baseMainSHA := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "HEAD"))

	// Create feature branch with committed changes.
	runCheckpointTestGit(t, repoDir, "checkout", "-b", "feat/review_diff")
	if err := os.WriteFile(filepath.Join(repoDir, "base.txt"), []byte("line1\nline2_changed\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "committed.go"), []byte("package demo\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "feat: update base and add committed.go")
	headSHA := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "HEAD"))

	// Add unstaged change + multi-byte UTF-8 untracked file.
	if err := os.WriteFile(filepath.Join(repoDir, "keep.txt"), []byte("keep1\nkeep2_unstaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	untrackedContent := strings.Repeat("你好世界，测试截断边界🚀\n", 8)
	if err := os.WriteFile(filepath.Join(repoDir, "notes.md"), []byte(untrackedContent), 0o644); err != nil {
		t.Fatal(err)
	}

	mbExplicit, err := MergeBase(ctx, repoDir, "main")
	if err != nil || mbExplicit != baseMainSHA {
		t.Fatalf("MergeBase(main) = (%q, %v), want %q", mbExplicit, err, baseMainSHA)
	}
	mbAuto, err := MergeBase(ctx, repoDir, "")
	if err != nil || mbAuto != baseMainSHA {
		t.Fatalf("MergeBase('') = (%q, %v), want %q", mbAuto, err, baseMainSHA)
	}

	// Committed-only diff excludes working tree & untracked files.
	committedOnly, err := DiffAgainstBase(ctx, repoDir, "main", false, 0)
	if err != nil {
		t.Fatalf("DiffAgainstBase(committedOnly) failed: %v", err)
	}
	if committedOnly.BaseSHA != baseMainSHA || committedOnly.HeadSHA != headSHA {
		t.Fatalf("unexpected SHAs: base=%q head=%q", committedOnly.BaseSHA, committedOnly.HeadSHA)
	}
	if len(committedOnly.Untracked) != 0 {
		t.Fatalf("expected no untracked in committed-only diff, got %v", committedOnly.Untracked)
	}
	if len(committedOnly.Files) != 2 {
		t.Fatalf("expected 2 committed files, got %+v", committedOnly.Files)
	}

	// Working-tree diff includes committed + unstaged + untracked synthetic diff.
	fullDiff, err := DiffAgainstBase(ctx, repoDir, "main", true, 0)
	if err != nil {
		t.Fatalf("DiffAgainstBase(full) failed: %v", err)
	}
	if fullDiff.Truncated {
		t.Fatalf("expected full diff not to be truncated")
	}
	if !slices.Equal(fullDiff.Untracked, []string{"notes.md"}) {
		t.Fatalf("unexpected Untracked: %v", fullDiff.Untracked)
	}
	byPath := make(map[string]DiffFileStat, len(fullDiff.Files))
	for _, f := range fullDiff.Files {
		byPath[f.Path] = f
	}
	if byPath["base.txt"].Status != "M" || byPath["base.txt"].Additions != 2 || byPath["base.txt"].Deletions != 1 {
		t.Fatalf("unexpected base.txt stat: %+v", byPath["base.txt"])
	}
	if byPath["committed.go"].Status != "A" || byPath["committed.go"].Additions != 3 {
		t.Fatalf("unexpected committed.go stat: %+v", byPath["committed.go"])
	}
	if byPath["keep.txt"].Status != "M" || byPath["keep.txt"].Additions != 1 {
		t.Fatalf("unexpected keep.txt stat: %+v", byPath["keep.txt"])
	}
	if byPath["notes.md"].Status != "?" || byPath["notes.md"].Additions != 8 {
		t.Fatalf("unexpected notes.md stat: %+v", byPath["notes.md"])
	}
	if !strings.Contains(fullDiff.Patch, "+++ b/notes.md") || !strings.Contains(fullDiff.Patch, "+你好世界，测试截断边界🚀") {
		t.Fatalf("expected synthetic untracked diff in patch, got:\n%s", fullDiff.Patch)
	}

	// Truncation must respect maxPatchBytes without splitting multi-byte UTF-8 runes.
	untrackedIdx := strings.Index(fullDiff.Patch, "你好世界")
	if untrackedIdx <= 0 {
		t.Fatalf("expected multi-byte UTF-8 marker in full patch")
	}
	for delta := 1; delta <= 6; delta++ {
		budget := untrackedIdx + delta
		truncDiff, terr := DiffAgainstBase(ctx, repoDir, "main", true, budget)
		if terr != nil {
			t.Fatalf("DiffAgainstBase(budget=%d) failed: %v", budget, terr)
		}
		if !truncDiff.Truncated {
			t.Fatalf("budget=%d: expected Truncated=true", budget)
		}
		if len(truncDiff.Patch) > budget {
			t.Fatalf("budget=%d: len(Patch)=%d exceeds budget", budget, len(truncDiff.Patch))
		}
		if !utf8.ValidString(truncDiff.Patch) {
			t.Fatalf("budget=%d: truncated patch broke UTF-8 boundary", budget)
		}
	}
}

func TestTurnCheckpointCreateDiffAndRollbackSafety(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "ckpt_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: init")

	// Prepare mixed state: staged file + unstaged edit + untracked file.
	if err := os.WriteFile(filepath.Join(repoDir, "staged.txt"), []byte("staged_v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "draft.txt"), []byte("round1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	statusBefore := runCheckpointTestGit(t, repoDir, "--no-optional-locks", "status", "--porcelain=v1", "-uall")
	indexPath := filepath.Join(repoDir, ".git", "index")
	indexBefore, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index before checkpoint: %v", err)
	}

	ckpt1, err := CreateTurnCheckpoint(ctx, repoDir, "task/alpha..1.lock", 1)
	if err != nil {
		t.Fatalf("CreateTurnCheckpoint(r1) failed: %v", err)
	}
	wantRef1 := "refs/agent_deck/checkpoints/task_alpha.1/r1"
	if ckpt1.Ref != wantRef1 {
		t.Fatalf("ckpt1.Ref = %q, want %q", ckpt1.Ref, wantRef1)
	}
	if ckpt1.TreeSHA == "" || ckpt1.CommitSHA == "" || ckpt1.HeadSHA == "" || ckpt1.CreatedAt.IsZero() {
		t.Fatalf("incomplete ckpt1 metadata: %+v", ckpt1)
	}

	// Main .git/index, working tree status, and stash must remain 100% untouched.
	indexAfter, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index after checkpoint: %v", err)
	}
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("CreateTurnCheckpoint mutated main .git/index")
	}
	if statusAfter := runCheckpointTestGit(t, repoDir, "status", "--porcelain=v1", "-uall"); statusAfter != statusBefore {
		t.Fatalf("git status changed after checkpoint:\nbefore:\n%s\nafter:\n%s", statusBefore, statusAfter)
	}
	if stashList := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "stash", "list")); stashList != "" {
		t.Fatalf("expected empty stash list, got %q", stashList)
	}
	if resolved := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "--verify", wantRef1)); resolved != ckpt1.CommitSHA {
		t.Fatalf("hidden ref points to %q, want %q", resolved, ckpt1.CommitSHA)
	}

	// Round 2 edits: modify tracked.txt, remove draft.txt, add round2.txt.
	if err := os.WriteFile(filepath.Join(repoDir, "tracked.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repoDir, "draft.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "round2.txt"), []byte("added_r2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ckpt2, err := CreateTurnCheckpoint(ctx, repoDir, "task/alpha..1.lock", 2)
	if err != nil {
		t.Fatalf("CreateTurnCheckpoint(r2) failed: %v", err)
	}

	turnDiff, err := DiffCheckpoints(ctx, repoDir, ckpt1.Ref, ckpt2.Ref, 0)
	if err != nil {
		t.Fatalf("DiffCheckpoints failed: %v", err)
	}
	if turnDiff.BaseSHA != ckpt1.CommitSHA || turnDiff.HeadSHA != ckpt2.CommitSHA {
		t.Fatalf("DiffCheckpoints SHAs = (%q, %q), want (%q, %q)", turnDiff.BaseSHA, turnDiff.HeadSHA, ckpt1.CommitSHA, ckpt2.CommitSHA)
	}
	byPath := make(map[string]DiffFileStat, len(turnDiff.Files))
	for _, f := range turnDiff.Files {
		byPath[f.Path] = f
	}
	if byPath["tracked.txt"].Status != "M" || byPath["tracked.txt"].Additions != 1 || byPath["tracked.txt"].Deletions != 1 {
		t.Fatalf("unexpected tracked.txt turn diff: %+v", byPath["tracked.txt"])
	}
	if byPath["round2.txt"].Status != "A" || byPath["round2.txt"].Additions != 1 {
		t.Fatalf("unexpected round2.txt turn diff: %+v", byPath["round2.txt"])
	}
	if byPath["draft.txt"].Status != "D" || byPath["draft.txt"].Deletions != 1 {
		t.Fatalf("unexpected draft.txt turn diff: %+v", byPath["draft.txt"])
	}
	if !strings.Contains(turnDiff.Patch, "+v2") || !strings.Contains(turnDiff.Patch, "+added_r2") || !strings.Contains(turnDiff.Patch, "-round1") {
		t.Fatalf("unexpected turn diff patch:\n%s", turnDiff.Patch)
	}

	// Shared checkout rollback MUST be refused without modifying files.
	if err := RollbackToCheckpoint(ctx, repoDir, ckpt1.Ref, false); err == nil {
		t.Fatalf("expected RollbackToCheckpoint on shared checkout to be refused")
	}
	gotTracked, err := os.ReadFile(filepath.Join(repoDir, "tracked.txt"))
	if err != nil || string(gotTracked) != "v2\n" {
		t.Fatalf("shared checkout refusal should leave tracked.txt intact, got %q err=%v", string(gotTracked), err)
	}

	// #1 Driver-boundary main repo guard: RollbackToCheckpoint MUST refuse a main repository
	// (.git directory) even when the caller passes isIsolatedWorktree=true!
	if err := RollbackToCheckpoint(ctx, repoDir, ckpt1.Ref, true); err == nil {
		t.Fatalf("expected RollbackToCheckpoint to refuse main repo directory even with isIsolatedWorktree=true")
	}
	gotTracked, err = os.ReadFile(filepath.Join(repoDir, "tracked.txt"))
	if err != nil || string(gotTracked) != "v2\n" {
		t.Fatalf("main repo refusal should leave tracked.txt intact, got %q err=%v", string(gotTracked), err)
	}

	// Create a real linked worktree to verify isolated worktree rollback succeeds and non-checkpoint refs are refused.
	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/ckpt_rollback_wt",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "staged.txt"), []byte("staged_v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, wt.WorktreePath, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "tracked.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "draft.txt"), []byte("round1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtCkpt1, err := CreateTurnCheckpoint(ctx, wt.WorktreePath, "wt_task", 1)
	if err != nil {
		t.Fatalf("CreateTurnCheckpoint(wt r1) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "tracked.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt.WorktreePath, "draft.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "round2.txt"), []byte("added_r2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-checkpoint ref MUST be refused even on a real linked worktree.
	if err := RollbackToCheckpoint(ctx, wt.WorktreePath, "refs/heads/main", true); err == nil {
		t.Fatalf("expected RollbackToCheckpoint to refuse non-checkpoint ref")
	}

	// Linked worktree rollback MUST restore round 1 files and clean round 2 extras.
	if err := RollbackToCheckpoint(ctx, wt.WorktreePath, wtCkpt1.Ref, true); err != nil {
		t.Fatalf("RollbackToCheckpoint on linked worktree failed: %v", err)
	}
	gotTracked, err = os.ReadFile(filepath.Join(wt.WorktreePath, "tracked.txt"))
	if err != nil || string(gotTracked) != "v1\n" {
		t.Fatalf("expected tracked.txt restored to v1, got %q err=%v", string(gotTracked), err)
	}
	gotDraft, err := os.ReadFile(filepath.Join(wt.WorktreePath, "draft.txt"))
	if err != nil || string(gotDraft) != "round1\n" {
		t.Fatalf("expected draft.txt restored to round1, got %q err=%v", string(gotDraft), err)
	}
	gotStaged, err := os.ReadFile(filepath.Join(wt.WorktreePath, "staged.txt"))
	if err != nil || string(gotStaged) != "staged_v1\n" {
		t.Fatalf("expected staged.txt preserved, got %q err=%v", string(gotStaged), err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "round2.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected round2.txt removed by rollback, stat err=%v", err)
	}

	// Unborn repo (zero commits) should still create a valid root checkpoint cleanly.
	unbornDir := filepath.Join(t.TempDir(), "unborn_repo")
	initTestRepoMain(t, unbornDir)
	if err := os.WriteFile(filepath.Join(unbornDir, "hello.txt"), []byte("hello unborn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ckpt0, err := CreateTurnCheckpoint(ctx, unbornDir, "unborn_task", 0)
	if err != nil {
		t.Fatalf("CreateTurnCheckpoint on unborn repo failed: %v", err)
	}
	if ckpt0.HeadSHA != "" || ckpt0.TreeSHA == "" || ckpt0.CommitSHA == "" {
		t.Fatalf("unexpected unborn checkpoint info: %+v", ckpt0)
	}
}

func TestWorktreeFingerprintAndSafeMerge(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "safe_merge_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "shared.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: initial")

	// Fail-closed .git marker guard: subdirectory without .git must NOT climb into parent repo.
	subNoGit := filepath.Join(repoDir, "nested_without_git")
	if err := os.MkdirAll(subNoGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ComputeWorktreeFingerprint(ctx, subNoGit); err == nil {
		t.Fatalf("expected ComputeWorktreeFingerprint to fail closed when .git marker is missing")
	}

	// Create two isolated worktrees: one clean feature, one conflicting feature.
	wtClean, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/clean_merge",
	})
	if err != nil {
		t.Fatalf("CreateWorktree(clean) failed: %v", err)
	}
	wtConflict, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/conflict_merge",
	})
	if err != nil {
		t.Fatalf("CreateWorktree(conflict) failed: %v", err)
	}

	// Commit clean change on feature.txt in wtClean.
	if err := os.WriteFile(filepath.Join(wtClean.WorktreePath, "feature.txt"), []byte("feature_v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, wtClean.WorktreePath, "add", "feature.txt")
	runCheckpointTestGit(t, wtClean.WorktreePath, "commit", "-m", "feat: update feature.txt")

	// Fingerprint determinism and post-review drift detection.
	fpApproved, err := ComputeWorktreeFingerprint(ctx, wtClean.WorktreePath)
	if err != nil {
		t.Fatalf("ComputeWorktreeFingerprint failed: %v", err)
	}
	if len(fpApproved) != 64 {
		t.Fatalf("expected 64-char sha256 hex digest, got %q", fpApproved)
	}
	fpRepeat, err := ComputeWorktreeFingerprint(ctx, wtClean.WorktreePath)
	if err != nil || fpRepeat != fpApproved {
		t.Fatalf("fingerprint not deterministic: %q vs %q (err=%v)", fpApproved, fpRepeat, err)
	}

	// Simulate drift after approval by adding an untracked file.
	driftFile := filepath.Join(wtClean.WorktreePath, "post_approval_drift.txt")
	if err := os.WriteFile(driftFile, []byte("drifted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fpDrifted, err := ComputeWorktreeFingerprint(ctx, wtClean.WorktreePath)
	if err != nil || fpDrifted == fpApproved {
		t.Fatalf("expected fingerprint to change on untracked drift, got %q (err=%v)", fpDrifted, err)
	}
	if _, err := SafeMergeWorktree(ctx, repoDir, wtClean.WorktreePath, wtClean.Branch, "main", fpApproved); err == nil {
		t.Fatalf("expected SafeMergeWorktree to reject post-approval fingerprint drift")
	}
	// Even without expectedFingerprint, dirty worktree must be refused.
	if _, err := SafeMergeWorktree(ctx, repoDir, wtClean.WorktreePath, wtClean.Branch, "main", ""); err == nil {
		t.Fatalf("expected SafeMergeWorktree to refuse dirty worktree")
	}
	if err := os.Remove(driftFile); err != nil {
		t.Fatal(err)
	}

	// Create a conflicting change on shared.txt in both wtConflict and main.
	if err := os.WriteFile(filepath.Join(wtConflict.WorktreePath, "shared.txt"), []byte("worktree_side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, wtConflict.WorktreePath, "add", "shared.txt")
	runCheckpointTestGit(t, wtConflict.WorktreePath, "commit", "-m", "feat: edit shared.txt in worktree")

	if err := os.WriteFile(filepath.Join(repoDir, "shared.txt"), []byte("main_side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", "shared.txt")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: edit shared.txt on main")
	mainHeadBeforeConflict := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "HEAD"))

	// Stage A MUST catch the conflict inside wtConflict and leave main repo 100% untouched.
	fpConflict, err := ComputeWorktreeFingerprint(ctx, wtConflict.WorktreePath)
	if err != nil {
		t.Fatalf("ComputeWorktreeFingerprint(conflict) failed: %v", err)
	}
	conflictRes, err := SafeMergeWorktree(ctx, repoDir, wtConflict.WorktreePath, wtConflict.Branch, "main", fpConflict)
	if err != nil {
		t.Fatalf("SafeMergeWorktree(conflict) returned unexpected error: %v", err)
	}
	if conflictRes.Merged {
		t.Fatalf("expected conflictRes.Merged=false, got %+v", conflictRes)
	}
	if !slices.Contains(conflictRes.ConflictFiles, "shared.txt") {
		t.Fatalf("expected shared.txt in ConflictFiles, got %+v", conflictRes.ConflictFiles)
	}

	mainStatusAfterConflict, err := DetectRepoStatus(ctx, repoDir)
	if err != nil || !mainStatusAfterConflict.Clean {
		t.Fatalf("main repo must remain clean after Stage A conflict: err=%v status=%+v", err, mainStatusAfterConflict)
	}
	if gotMainHead := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "HEAD")); gotMainHead != mainHeadBeforeConflict {
		t.Fatalf("main repo HEAD changed during Stage A conflict: %q -> %q", mainHeadBeforeConflict, gotMainHead)
	}
	wtConflictStatus, err := DetectRepoStatus(ctx, wtConflict.WorktreePath)
	if err != nil || !wtConflictStatus.Clean {
		t.Fatalf("conflicted worktree should be cleanly aborted after Stage A: err=%v status=%+v", err, wtConflictStatus)
	}

	// Clean two-stage merge succeeds even though main advanced on non-conflicting shared.txt.
	mergeRes, err := SafeMergeWorktree(ctx, repoDir, wtClean.WorktreePath, wtClean.Branch, "main", fpApproved)
	if err != nil {
		t.Fatalf("SafeMergeWorktree(clean) failed: %v", err)
	}
	if !mergeRes.Merged || !mergeRes.FastForward || mergeRes.MergedSHA == "" {
		t.Fatalf("unexpected clean merge result: %+v", mergeRes)
	}

	gotFeature, err := os.ReadFile(filepath.Join(repoDir, "feature.txt"))
	if err != nil || string(gotFeature) != "feature_v1\n" {
		t.Fatalf("expected merged feature.txt in main repo, got %q err=%v", string(gotFeature), err)
	}
	gotShared, err := os.ReadFile(filepath.Join(repoDir, "shared.txt"))
	if err != nil || string(gotShared) != "main_side\n" {
		t.Fatalf("expected main repo shared.txt preserved, got %q err=%v", string(gotShared), err)
	}
	mainStatusAfterMerge, err := DetectRepoStatus(ctx, repoDir)
	if err != nil || !mainStatusAfterMerge.Clean {
		t.Fatalf("main repo should be clean after two-stage merge: err=%v status=%+v", err, mainStatusAfterMerge)
	}
}

func TestTreeContentFingerprintAndSafeMerge(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "tree_fp_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "app.txt"), []byte("v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: initial")

	// Fail closed when .git marker is missing.
	noGitSub := filepath.Join(repoDir, "plain_sub")
	if err := os.MkdirAll(noGitSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ComputeTreeContentFingerprint(ctx, noGitSub); err == nil {
		t.Fatalf("expected ComputeTreeContentFingerprint to fail closed without .git marker")
	}

	// Case 1 (#12): approving uncommitted worktree with "tree:<sha>", then user commits those exact files -> fingerprint stays identical and SafeMergeWorktree succeeds.
	wtCommitted, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/tree_fp_committed",
	})
	if err != nil {
		t.Fatalf("CreateWorktree(committed) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtCommitted.WorktreePath, "app.txt"), []byte("v1_reviewed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtCommitted.WorktreePath, "new_file.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fpBeforeCommit, err := ComputeTreeContentFingerprint(ctx, wtCommitted.WorktreePath)
	if err != nil {
		t.Fatalf("ComputeTreeContentFingerprint(before commit) failed: %v", err)
	}
	if !strings.HasPrefix(fpBeforeCommit, "tree:") || len(fpBeforeCommit) <= len("tree:") {
		t.Fatalf("expected tree:<sha> fingerprint, got %q", fpBeforeCommit)
	}

	runCheckpointTestGit(t, wtCommitted.WorktreePath, "add", "-A")
	runCheckpointTestGit(t, wtCommitted.WorktreePath, "commit", "-m", "feat: commit reviewed files")

	fpAfterCommit, err := ComputeTreeContentFingerprint(ctx, wtCommitted.WorktreePath)
	if err != nil {
		t.Fatalf("ComputeTreeContentFingerprint(after commit) failed: %v", err)
	}
	if fpAfterCommit != fpBeforeCommit {
		t.Fatalf("expected tree fingerprint invariant to committing exact files: before=%q after=%q", fpBeforeCommit, fpAfterCommit)
	}

	mergeCommitted, err := SafeMergeWorktree(ctx, repoDir, wtCommitted.WorktreePath, wtCommitted.Branch, "main", fpBeforeCommit)
	if err != nil || !mergeCommitted.Merged {
		t.Fatalf("SafeMergeWorktree after committing exact reviewed files failed: res=%+v err=%v", mergeCommitted, err)
	}

	// Case 2 (#5 & #12): approving an UNCOMMITTED worktree with "tree:<sha>":
	// - modifying any file MUST change tree fingerprint and be REJECTED (#5)
	// - restoring exact reviewed files MUST allow SafeMergeWorktree to auto-commit & merge cleanly!
	wtUncommitted, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/tree_fp_uncommitted",
	})
	if err != nil {
		t.Fatalf("CreateWorktree(uncommitted) failed: %v", err)
	}
	reviewedFile := filepath.Join(wtUncommitted.WorktreePath, "uncommitted_feature.txt")
	if err := os.WriteFile(reviewedFile, []byte("reviewed_payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fpApprovedTree, err := ComputeTreeContentFingerprint(ctx, wtUncommitted.WorktreePath)
	if err != nil {
		t.Fatalf("ComputeTreeContentFingerprint(uncommitted) failed: %v", err)
	}

	// Tamper after approval -> MUST detect drift and reject merge (#5).
	if err := os.WriteFile(reviewedFile, []byte("tampered_after_review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fpTampered, err := ComputeTreeContentFingerprint(ctx, wtUncommitted.WorktreePath)
	if err != nil || fpTampered == fpApprovedTree {
		t.Fatalf("expected modified file to change tree fingerprint: approved=%q tampered=%q err=%v", fpApprovedTree, fpTampered, err)
	}
	if _, err := SafeMergeWorktree(ctx, repoDir, wtUncommitted.WorktreePath, wtUncommitted.Branch, "main", fpApprovedTree); err == nil {
		t.Fatalf("expected SafeMergeWorktree to reject modified worktree against tree fingerprint")
	}

	// Restore exact reviewed content -> SafeMergeWorktree commits reviewed changes and merges cleanly.
	if err := os.WriteFile(reviewedFile, []byte("reviewed_payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mergeUncommitted, err := SafeMergeWorktree(ctx, repoDir, wtUncommitted.WorktreePath, wtUncommitted.Branch, "main", fpApprovedTree)
	if err != nil || !mergeUncommitted.Merged {
		t.Fatalf("SafeMergeWorktree on reviewed uncommitted worktree failed: res=%+v err=%v", mergeUncommitted, err)
	}
	gotPayload, err := os.ReadFile(filepath.Join(repoDir, "uncommitted_feature.txt"))
	if err != nil || string(gotPayload) != "reviewed_payload\n" {
		t.Fatalf("expected merged uncommitted_feature.txt in main repo, got %q err=%v", string(gotPayload), err)
	}
	commitSubject := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "log", "-1", "--format=%s"))
	if commitSubject != reviewedChangesCommitMessage {
		t.Fatalf("expected auto-commit subject %q, got %q", reviewedChangesCommitMessage, commitSubject)
	}
}

func TestSafeMergeRefusesMainRepoBranchMismatch(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "branch_guard_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "base.txt"), []byte("main_v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: initial")

	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/target_main",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "feat.txt"), []byte("feat_v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, wt.WorktreePath, "add", "feat.txt")
	runCheckpointTestGit(t, wt.WorktreePath, "commit", "-m", "feat: add feat.txt")

	fp, err := ComputeTreeContentFingerprint(ctx, wt.WorktreePath)
	if err != nil {
		t.Fatalf("ComputeTreeContentFingerprint failed: %v", err)
	}

	// Switch main repo onto a different branch ("release") while task baseRef is "main".
	runCheckpointTestGit(t, repoDir, "checkout", "-b", "release")
	releaseHeadBefore := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "HEAD"))

	if _, err := SafeMergeWorktree(ctx, repoDir, wt.WorktreePath, wt.Branch, "main", fp); err == nil {
		t.Fatalf("expected SafeMergeWorktree to refuse merge when main repo is on release instead of main")
	} else if !strings.Contains(err.Error(), "release") || !strings.Contains(err.Error(), "main") {
		t.Fatalf("expected error mentioning both release and main, got: %v", err)
	}

	// Verify release branch HEAD was untouched and feat.txt was NOT merged into release.
	if gotHead := strings.TrimSpace(runCheckpointTestGit(t, repoDir, "rev-parse", "HEAD")); gotHead != releaseHeadBefore {
		t.Fatalf("release HEAD changed despite refusal: %q -> %q", releaseHeadBefore, gotHead)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "feat.txt")); !os.IsNotExist(err) {
		t.Fatalf("feat.txt must not appear on release branch after refused merge")
	}

	// Detached HEAD in main repo MUST also be refused.
	runCheckpointTestGit(t, repoDir, "checkout", "--detach", "HEAD")
	if _, err := SafeMergeWorktree(ctx, repoDir, wt.WorktreePath, wt.Branch, "", fp); err == nil {
		t.Fatalf("expected SafeMergeWorktree to refuse detached HEAD in main repo")
	}
}

func TestCreateTurnCheckpointWithSeqMonotonic(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "seq_ckpt_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "work.txt"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: init")

	if err := os.WriteFile(filepath.Join(repoDir, "work.txt"), []byte("turn1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c1, err := CreateTurnCheckpointWithSeq(ctx, repoDir, "task_seq", 1, 1)
	if err != nil {
		t.Fatalf("CreateTurnCheckpointWithSeq(r1, t1) failed: %v", err)
	}
	if c1.Ref != "refs/agent_deck/checkpoints/task_seq/r1_t1" {
		t.Fatalf("c1.Ref = %q, want refs/agent_deck/checkpoints/task_seq/r1_t1", c1.Ref)
	}

	if err := os.WriteFile(filepath.Join(repoDir, "work.txt"), []byte("turn2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := CreateTurnCheckpointWithSeq(ctx, repoDir, "task_seq", 1, 2)
	if err != nil {
		t.Fatalf("CreateTurnCheckpointWithSeq(r1, t2) failed: %v", err)
	}
	if c2.Ref != "refs/agent_deck/checkpoints/task_seq/r1_t2" {
		t.Fatalf("c2.Ref = %q, want refs/agent_deck/checkpoints/task_seq/r1_t2", c2.Ref)
	}
	if c1.CommitSHA == c2.CommitSHA || c1.TreeSHA == c2.TreeSHA {
		t.Fatalf("expected distinct snapshots for r1_t1 and r1_t2")
	}

	// Verify r1_t1 was NOT overwritten and still holds "turn1\n".
	got1, exists1, err := ReadFileAtRef(ctx, repoDir, c1.Ref, "work.txt")
	if err != nil || !exists1 || got1 != "turn1\n" {
		t.Fatalf("ReadFileAtRef(r1_t1) = (%q, %v, %v), want (\"turn1\\n\", true, nil)", got1, exists1, err)
	}
	got2, exists2, err := ReadFileAtRef(ctx, repoDir, c2.Ref, "work.txt")
	if err != nil || !exists2 || got2 != "turn2\n" {
		t.Fatalf("ReadFileAtRef(r1_t2) = (%q, %v, %v), want (\"turn2\\n\", true, nil)", got2, exists2, err)
	}

	// seq <= 0 uses the legacy round-only ref format.
	cLegacy, err := CreateTurnCheckpointWithSeq(ctx, repoDir, "task_seq", 1, 0)
	if err != nil {
		t.Fatalf("CreateTurnCheckpointWithSeq(r1, 0) failed: %v", err)
	}
	if cLegacy.Ref != "refs/agent_deck/checkpoints/task_seq/r1" {
		t.Fatalf("cLegacy.Ref = %q, want refs/agent_deck/checkpoints/task_seq/r1", cLegacy.Ref)
	}
}

func TestCreateWorktreeRelativePOSIXGitDir(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "rel_gitdir_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# rel\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: init")

	wt, err := CreateWorktree(ctx, CreateWorktreeOptions{
		RepoDir: repoDir,
		Branch:  "feat/rel_gitdir",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}

	rawDotGit, err := os.ReadFile(filepath.Join(wt.WorktreePath, ".git"))
	if err != nil {
		t.Fatalf("read worktree .git file: %v", err)
	}
	line := strings.TrimSpace(string(rawDotGit))
	if !strings.HasPrefix(line, "gitdir: ") {
		t.Fatalf("expected .git to start with 'gitdir: ', got %q", line)
	}
	gitDirTarget := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !strings.HasPrefix(gitDirTarget, "../") {
		t.Fatalf("expected relative POSIX gitdir starting with '../', got %q", gitDirTarget)
	}
	if strings.Contains(gitDirTarget, `\`) || isWindowsDrivePath(gitDirTarget) {
		t.Fatalf("expected POSIX relative path without backslashes or drive letter, got %q", gitDirTarget)
	}

	inside := strings.TrimSpace(runCheckpointTestGit(t, wt.WorktreePath, "rev-parse", "--is-inside-work-tree"))
	if inside != "true" {
		t.Fatalf("expected rev-parse --is-inside-work-tree=true, got %q", inside)
	}
}

func TestDiffAgainstBaseUntrackedSymlinkNoLeak(t *testing.T) {
	t.Parallel()

	// Unit-verify synthetic symlink diff and WSL symlink preview parser unconditionally on all platforms.
	syn, added := buildSyntheticUntrackedSymlinkDiff("leak_link", "/etc/secret_outside")
	if added != 1 || !strings.Contains(syn, "new file mode 120000") || !strings.Contains(syn, "+/etc/secret_outside\n") {
		t.Fatalf("unexpected synthetic symlink diff (added=%d):\n%s", added, syn)
	}
	parsedWSL := make(map[string]wslUntrackedPreview)
	wslRaw := "__AD_ULINK__\tsecret.lnk\n" + base64.StdEncoding.EncodeToString([]byte("/outside/secret.txt\n")) + "\n__AD_UEND__\n"
	parseWSLUntrackedPreviews(wslRaw, parsedWSL)
	if p, ok := parsedWSL["secret.lnk"]; !ok || !p.isSymlink || p.linkTarget != "/outside/secret.txt" {
		t.Fatalf("unexpected parsed WSL symlink preview: %+v (ok=%v)", p, ok)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	outerDir := t.TempDir()
	outsideSecretPath := filepath.Join(outerDir, "outside_secret.txt")
	const secretPayload = "TOP_SECRET_LEAK_GUARD_9999"
	if err := os.WriteFile(outsideSecretPath, []byte(secretPayload+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(outerDir, "symlink_guard_repo")
	initTestRepoMain(t, repoDir)
	if err := os.WriteFile(filepath.Join(repoDir, "base.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: init")

	linkPath := filepath.Join(repoDir, "untracked_link.txt")
	if err := os.Symlink(outsideSecretPath, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("os.Symlink unavailable without developer mode/privilege on Windows: %v", err)
		}
		t.Fatalf("os.Symlink failed: %v", err)
	}

	diffRes, err := DiffAgainstBase(ctx, repoDir, "main", true, 0)
	if err != nil {
		t.Fatalf("DiffAgainstBase failed: %v", err)
	}
	if strings.Contains(diffRes.Patch, secretPayload) {
		t.Fatalf("SECURITY VIOLATION: DiffAgainstBase leaked target file content through untracked symlink:\n%s", diffRes.Patch)
	}
	if !strings.Contains(diffRes.Patch, "new file mode 120000") || !strings.Contains(diffRes.Patch, "+++ b/untracked_link.txt") {
		t.Fatalf("expected symlink mode 120000 synthetic diff in patch, got:\n%s", diffRes.Patch)
	}
}

func TestReadFileAtRefFromHiddenCheckpoint(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "read_ref_repo")
	initTestRepoMain(t, repoDir)

	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckpointTestGit(t, repoDir, "add", ".")
	runCheckpointTestGit(t, repoDir, "commit", "-m", "chore: init")

	subDir := filepath.Join(repoDir, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const wantContent = "line1\n你好世界\nline3\n"
	targetFile := filepath.Join(subDir, "snapshot.txt")
	if err := os.WriteFile(targetFile, []byte(wantContent), 0o644); err != nil {
		t.Fatal(err)
	}

	ckpt, err := CreateTurnCheckpointWithSeq(ctx, repoDir, "read_ref_task", 1, 1)
	if err != nil {
		t.Fatalf("CreateTurnCheckpointWithSeq failed: %v", err)
	}

	// Remove the file from working tree after checkpointing to prove ReadFileAtRef reads from git ref.
	if err := os.Remove(targetFile); err != nil {
		t.Fatal(err)
	}

	got, exists, err := ReadFileAtRef(ctx, repoDir, ckpt.Ref, "nested/snapshot.txt")
	if err != nil || !exists || got != wantContent {
		t.Fatalf("ReadFileAtRef(ckpt) = (%q, %v, %v), want (%q, true, nil)", got, exists, err, wantContent)
	}

	// Missing path at valid ref returns ("", false, nil).
	gotMissing, existsMissing, err := ReadFileAtRef(ctx, repoDir, ckpt.Ref, "nested/no_such_file.txt")
	if err != nil || existsMissing || gotMissing != "" {
		t.Fatalf("ReadFileAtRef(missing) = (%q, %v, %v), want (\"\", false, nil)", gotMissing, existsMissing, err)
	}

	// Path exists on disk only, not in main -> returns ("", false, nil).
	if err := os.WriteFile(filepath.Join(repoDir, "disk_only.txt"), []byte("only on disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotDiskOnly, existsDiskOnly, err := ReadFileAtRef(ctx, repoDir, "main", "disk_only.txt")
	if err != nil || existsDiskOnly || gotDiskOnly != "" {
		t.Fatalf("ReadFileAtRef(disk_only at main) = (%q, %v, %v), want (\"\", false, nil)", gotDiskOnly, existsDiskOnly, err)
	}

	// Reject traversal, leading slash, NUL/CR/LF, and invalid refs.
	for _, badPath := range []string{"", "../escape.txt", "a/../../escape.txt", "/abs/file.txt", "a\x00b", "a\nb", "a\rb"} {
		if _, _, err := ReadFileAtRef(ctx, repoDir, ckpt.Ref, badPath); err == nil {
			t.Fatalf("expected ReadFileAtRef to reject bad relPath %q", badPath)
		}
	}
	for _, badRef := range []string{"", "-HEAD", "main..HEAD", "HEAD:foo", "bad\nref"} {
		if _, _, err := ReadFileAtRef(ctx, repoDir, badRef, "README.md"); err == nil {
			t.Fatalf("expected ReadFileAtRef to reject bad ref %q", badRef)
		}
	}
}
