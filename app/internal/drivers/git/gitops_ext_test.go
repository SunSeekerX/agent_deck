package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseUnifiedDiffHunks(t *testing.T) {
	t.Parallel()
	diff := strings.Join([]string{
		"diff --git a/demo.txt b/demo.txt",
		"index 1111111..2222222 100644",
		"--- a/demo.txt",
		"+++ b/demo.txt",
		"@@ -1,3 +1,4 @@ header1",
		" line1",
		"-line2",
		"+line2-mod",
		"+line2-extra",
		" line3",
		"@@ -10,2 +11,2 @@ header2",
		"-old10",
		"+new10",
		" keep11",
		"",
	}, "\n")

	hdr, hunks := ParseUnifiedDiffHunks(diff)
	if !strings.Contains(hdr, "+++ b/demo.txt") {
		t.Fatalf("unexpected file header: %q", hdr)
	}
	if len(hunks) != 2 {
		t.Fatalf("expected 2 hunks, got %d", len(hunks))
	}
	if hunks[0].OldStart != 1 || hunks[0].NewStart != 1 || hunks[0].Added != 2 || hunks[0].Removed != 1 {
		t.Fatalf("unexpected hunk[0]: %+v", hunks[0])
	}
	if !strings.Contains(hunks[0].Patch, "--- a/demo.txt") || !strings.Contains(hunks[0].Patch, "+line2-extra") {
		t.Fatalf("hunk[0] patch incomplete:\n%s", hunks[0].Patch)
	}
	if hunks[1].OldStart != 10 || hunks[1].NewStart != 11 || hunks[1].Added != 1 || hunks[1].Removed != 1 {
		t.Fatalf("unexpected hunk[1]: %+v", hunks[1])
	}
}

func TestParsePorcelainBlame(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"0123456789abcdef0123456789abcdef01234567 1 1 2",
		"author Alice",
		"author-mail <alice@example.com>",
		"author-time 1700000000",
		"author-tz +0000",
		"summary Initial commit",
		"filename main.go",
		"\tpackage main",
		"0123456789abcdef0123456789abcdef01234567 2 2",
		"filename main.go",
		"\tfunc main() {}",
		"",
	}, "\n")

	lines := ParsePorcelainBlame(raw)
	if len(lines) != 2 {
		t.Fatalf("expected 2 blame lines, got %d: %+v", len(lines), lines)
	}
	if lines[0].Line != 1 || lines[0].ShortSHA != "0123456" || lines[0].Author != "Alice" || lines[0].Summary != "Initial commit" || lines[0].Content != "package main" {
		t.Fatalf("unexpected blame line 0: %+v", lines[0])
	}
	// Second line repeats SHA without repeating author/summary headers; parser must reuse cached metadata.
	if lines[1].Line != 2 || lines[1].Author != "Alice" || lines[1].Summary != "Initial commit" || lines[1].Content != "func main() {}" {
		t.Fatalf("unexpected blame line 1 (metadata reuse): %+v", lines[1])
	}
}

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestGitOpsExt_BranchesStashHunksBlameHistory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()

	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "user.name", "Tester")
	runTestGit(t, repo, "config", "user.email", "tester@example.com")
	runTestGit(t, repo, "config", "core.autocrlf", "false")

	file := filepath.Join(repo, "app.txt")
	baseLines := []string{
		"line 1", "line 2", "line 3", "line 4", "line 5",
		"line 6", "line 7", "line 8", "line 9", "line 10",
		"line 11", "line 12",
	}
	if err := os.WriteFile(file, []byte(strings.Join(baseLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "app.txt")
	runTestGit(t, repo, "commit", "-m", "initial commit")

	// 1. ReadHeadFile
	headText, ok := ReadHeadFile(ctx, repo, "app.txt")
	if !ok || !strings.HasPrefix(headText, "line 1\n") {
		t.Fatalf("ReadHeadFile got ok=%v text=%q", ok, headText)
	}

	// 2. Branch create + list + switch back
	if err := CheckoutBranch(ctx, repo, "feat/demo", true); err != nil {
		t.Fatalf("CheckoutBranch create failed: %v", err)
	}
	branches, err := ListBranches(ctx, repo)
	if err != nil || len(branches) < 2 {
		t.Fatalf("ListBranches got %+v err=%v", branches, err)
	}
	foundCurrent := false
	for _, b := range branches {
		if b.Name == "feat/demo" && b.Current {
			foundCurrent = true
		}
	}
	if !foundCurrent {
		t.Fatalf("expected feat/demo to be current branch, got %+v", branches)
	}
	if err := CheckoutBranch(ctx, repo, "main", false); err != nil {
		t.Fatalf("CheckoutBranch back to main failed: %v", err)
	}

	// 3. Two separated hunks -> StageHunk(0), UnstageHunk(0), RevertHunk(1)
	modLines := append([]string(nil), baseLines...)
	modLines[0] = "line 1 MODIFIED"
	modLines[11] = "line 12 MODIFIED"
	if err := os.WriteFile(file, []byte(strings.Join(modLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hunks, err := FileDiffHunks(ctx, repo, "app.txt", false)
	if err != nil || len(hunks) != 2 {
		t.Fatalf("expected 2 unstaged hunks, got %d (err=%v)", len(hunks), err)
	}
	if err := StageHunk(ctx, repo, hunks[0].Patch); err != nil {
		t.Fatalf("StageHunk failed: %v", err)
	}
	stagedHunks, err := FileDiffHunks(ctx, repo, "app.txt", true)
	if err != nil || len(stagedHunks) != 1 {
		t.Fatalf("expected 1 staged hunk after StageHunk, got %d (err=%v)", len(stagedHunks), err)
	}
	if err := UnstageHunk(ctx, repo, stagedHunks[0].Patch); err != nil {
		t.Fatalf("UnstageHunk failed: %v", err)
	}
	afterUnstage, _ := FileDiffHunks(ctx, repo, "app.txt", true)
	if len(afterUnstage) != 0 {
		t.Fatalf("expected 0 staged hunks after UnstageHunk, got %d", len(afterUnstage))
	}
	if err := RevertHunk(ctx, repo, hunks[1].Patch); err != nil {
		t.Fatalf("RevertHunk failed: %v", err)
	}
	afterRevert, _ := FileDiffHunks(ctx, repo, "app.txt", false)
	if len(afterRevert) != 1 || afterRevert[0].OldStart != 1 {
		t.Fatalf("expected only hunk 1 remaining after reverting hunk 2, got %+v", afterRevert)
	}

	// 4. Stash push / list / apply / drop
	if err := PushStash(ctx, repo, "wip test", false); err != nil {
		t.Fatalf("PushStash failed: %v", err)
	}
	stashes, err := ListStashes(ctx, repo)
	if err != nil || len(stashes) != 1 || !strings.Contains(stashes[0].Message, "wip test") {
		t.Fatalf("ListStashes got %+v err=%v", stashes, err)
	}
	if err := ApplyStash(ctx, repo, stashes[0].Ref, false); err != nil {
		t.Fatalf("ApplyStash failed: %v", err)
	}
	if err := DropStash(ctx, repo, stashes[0].Ref); err != nil {
		t.Fatalf("DropStash failed: %v", err)
	}
	stashesAfter, _ := ListStashes(ctx, repo)
	if len(stashesAfter) != 0 {
		t.Fatalf("expected 0 stashes after DropStash, got %+v", stashesAfter)
	}

	// 5. Commit second revision -> test FileBlame, FileHistory, CommitFileDiff
	runTestGit(t, repo, "add", "app.txt")
	runTestGit(t, repo, "commit", "-m", "second edit")

	blame, err := FileBlame(ctx, repo, "app.txt")
	if err != nil || len(blame) != 12 {
		t.Fatalf("FileBlame got len=%d err=%v", len(blame), err)
	}
	if blame[0].Summary != "second edit" || blame[5].Summary != "initial commit" {
		t.Fatalf("unexpected blame summaries: line1=%q line6=%q", blame[0].Summary, blame[5].Summary)
	}

	hist, err := FileHistory(ctx, repo, "app.txt", 10)
	if err != nil || len(hist) != 2 {
		t.Fatalf("FileHistory got len=%d err=%v", len(hist), err)
	}
	if hist[0].Subject != "second edit" || hist[1].Subject != "initial commit" {
		t.Fatalf("unexpected history order: %+v", hist)
	}

	oldTxt, newTxt, err := CommitFileDiff(ctx, repo, hist[0].SHA, "app.txt")
	if err != nil {
		t.Fatalf("CommitFileDiff failed: %v", err)
	}
	if !strings.HasPrefix(oldTxt, "line 1\n") || !strings.HasPrefix(newTxt, "line 1 MODIFIED\n") {
		t.Fatalf("unexpected commit diff texts:\nold=%q\nnew=%q", oldTxt[:20], newTxt[:25])
	}
}

func TestGitOpsExt_CRLFHunkStageAndRevert(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()

	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "user.name", "Tester")
	runTestGit(t, repo, "config", "user.email", "tester@example.com")
	runTestGit(t, repo, "config", "core.autocrlf", "false")

	file := filepath.Join(repo, "crlf.txt")
	base := "a1\r\na2\r\na3\r\na4\r\na5\r\na6\r\na7\r\na8\r\na9\r\na10\r\n"
	if err := os.WriteFile(file, []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "crlf.txt")
	runTestGit(t, repo, "commit", "-m", "init crlf")

	modified := "a1_mod\r\na2\r\na3\r\na4\r\na5\r\na6\r\na7\r\na8\r\na9\r\na10_mod\r\n"
	if err := os.WriteFile(file, []byte(modified), 0o644); err != nil {
		t.Fatal(err)
	}
	hunks, err := FileDiffHunks(ctx, repo, "crlf.txt", false)
	if err != nil || len(hunks) != 2 {
		t.Fatalf("expected 2 CRLF hunks, got %d (err=%v)", len(hunks), err)
	}
	if err := StageHunk(ctx, repo, hunks[0].Patch); err != nil {
		t.Fatalf("StageHunk on CRLF file failed: %v", err)
	}
	if err := RevertHunk(ctx, repo, hunks[1].Patch); err != nil {
		t.Fatalf("RevertHunk on CRLF file failed: %v", err)
	}
	staged, err := FileDiffHunks(ctx, repo, "crlf.txt", true)
	if err != nil || len(staged) != 1 {
		t.Fatalf("expected 1 staged CRLF hunk, got %d (err=%v)", len(staged), err)
	}
	if err := UnstageHunk(ctx, repo, staged[0].Patch); err != nil {
		t.Fatalf("UnstageHunk on CRLF file failed: %v", err)
	}
}

func TestGitOpsExt_FileHistoryAndDiffAcrossRename(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()

	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "user.name", "Tester")
	runTestGit(t, repo, "config", "user.email", "tester@example.com")
	runTestGit(t, repo, "config", "core.autocrlf", "false")

	oldFile := filepath.Join(repo, "old.txt")
	newFile := filepath.Join(repo, "new.txt")
	if err := os.WriteFile(oldFile, []byte("v1 content\nline two\nline three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "old.txt")
	runTestGit(t, repo, "commit", "-m", "initial old.txt")

	runTestGit(t, repo, "mv", "old.txt", "new.txt")
	runTestGit(t, repo, "commit", "-m", "rename old to new")

	if err := os.WriteFile(newFile, []byte("v2 content\nline two\nline three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "new.txt")
	runTestGit(t, repo, "commit", "-m", "edit new.txt")

	hist, err := FileHistory(ctx, repo, "new.txt", 10)
	if err != nil || len(hist) != 3 {
		t.Fatalf("expected 3 history commits across rename, got %d (err=%v): %+v", len(hist), err, hist)
	}
	// Pre-rename commit is hist[2]; verify FilePath recorded "old.txt" AND CommitFileDiff works even when passed "new.txt"!
	if hist[2].FilePath != "old.txt" {
		t.Fatalf("expected pre-rename FilePath=old.txt, got %+v", hist[2])
	}
	preOld, preNew, err := CommitFileDiff(ctx, repo, hist[2].SHA, "new.txt")
	if err != nil {
		t.Fatalf("CommitFileDiff for pre-rename commit using current name failed: %v", err)
	}
	if preOld != "" || !strings.Contains(preNew, "v1 content") {
		t.Fatalf("unexpected pre-rename diff: old=%q new=%q", preOld, preNew)
	}
	// Rename commit (hist[1]) must resolve parent old.txt -> new.txt cleanly
	renOld, renNew, err := CommitFileDiff(ctx, repo, hist[1].SHA, "new.txt")
	if err != nil {
		t.Fatalf("CommitFileDiff for rename commit failed: %v", err)
	}
	if !strings.Contains(renOld, "v1 content") || !strings.Contains(renNew, "v1 content") {
		t.Fatalf("unexpected rename commit diff: old=%q new=%q", renOld, renNew)
	}
}
