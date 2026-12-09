package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestGitMetadataBeforeMutationCannotRestoreDeletedStash(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
	}
	run("init", "-b", "main")
	file := filepath.Join(repo, "file.txt")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("base")
	run("add", "file.txt")
	run("commit", "-m", "base")
	for _, label := range []string{"old", "new"} {
		write(label)
		run("stash", "push", "-m", label)
	}
	updates := make(chan func(), 64)
	m.uiUpdateHook = func(fn func()) { updates <- fn }
	next := func() func() {
		t.Helper()
		select {
		case fn := <-updates:
			return fn
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Git UI completion")
			return nil
		}
	}
	rm := &m.ensureGitUI().Review
	rm.RepoRoot, rm.FolderPath = repo, repo
	m.loadGitReviewMetaAsync(repo)
	oldMetadata := next()
	m.runGitStashOpAsync("drop", "stash@{0}", "", false)
	next()()
	if len(rm.Stashes) != 1 {
		t.Fatalf("stash deletion did not refresh list: %+v", rm.Stashes)
	}
	wantRef, wantMessage := rm.Stashes[0].Ref, rm.Stashes[0].Message
	oldMetadata()
	if len(rm.Stashes) != 1 || rm.Stashes[0].Ref != wantRef || rm.Stashes[0].Message != wantMessage {
		t.Fatalf("old metadata restored stale stash identities: %+v", rm.Stashes)
	}
	// Callback delivery remains isolated while the status refresh runners finish at shutdown.
}
