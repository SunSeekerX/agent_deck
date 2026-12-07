package gitops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIgnoreMatcherGitIgnoreSemantics(t *testing.T) {
	t.Parallel()

	rootRules := []byte(`
# comment line
*.log
!important.log
dist/
!dist/keep.js
/root_only.txt
build/**/cache/*.tmp
docs/*.md
foo\ 
\#literal_hash
`)
	subRules := []byte(`
!debug.log
generated_*.go
`)

	m := NewIgnoreMatcherFromRules(false, map[string][]byte{
		"":    rootRules,
		"sub": subRules,
	})

	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"app.log", false, true},
		{"a/b/error.log", false, true},
		{"important.log", false, false},
		{"a/important.log", false, false},
		{"sub/debug.log", false, false},       // nested .gitignore re-includes debug.log
		{"sub/generated_api.go", false, true}, // nested .gitignore ignores local pattern
		{"other/generated_api.go", false, false},
		{"dist", true, true},                   // trailing slash matches directory
		{"dist", false, false},                 // trailing slash does NOT match file
		{"dist/keep.js", false, true},          // cannot re-include inside ignored parent dir
		{"dist/nested/a.js", false, true},      // ancestor dir ignored -> descendants ignored
		{"root_only.txt", false, true},         // anchored to root
		{"sub/root_only.txt", false, false},    // anchored rule must not match deeper
		{"build/cache/x.tmp", false, true},     // /**/ matches zero dirs
		{"build/a/b/cache/x.tmp", false, true}, // /**/ matches multiple dirs
		{"docs/readme.md", false, true},        // slash in middle -> anchored
		{"sub/docs/readme.md", false, false},
		{"foo ", false, true},          // escaped trailing space
		{"#literal_hash", false, true}, // escaped leading #
		{".git", true, true},           // .git always ignored
		{".git/config", false, true},
		{"main.go", false, false},
	}

	for _, tc := range cases {
		if got := m.Match(tc.rel, tc.isDir); got != tc.want {
			t.Errorf("Match(%q, isDir=%v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
		}
	}
}

func TestIgnoreMatcherDiskExcludeAndCaseFold(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "web", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("*.local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("node_modules/\n.env.local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "web", ".gitignore"), []byte("dist/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewIgnoreMatcher(repo, true) // Windows case-insensitive
	m.LoadDirRules("web")

	if !m.Match("secret.LOCAL", false) {
		t.Fatal("expected .git/info/exclude rule to match case-insensitively")
	}
	if !m.Match("NODE_MODULES", true) {
		t.Fatal("expected root .gitignore node_modules/ to match")
	}
	if !m.Match("web/dist/app.js", false) {
		t.Fatal("expected nested web/.gitignore dist/ to ignore web/dist/app.js")
	}
	if m.Match("web/src/app.tsx", false) {
		t.Fatal("did not expect web/src/app.tsx to be ignored")
	}
}

func TestIgnoreMatcherTrailingDoubleStarReinclude(t *testing.T) {
	t.Parallel()

	m := NewIgnoreMatcherFromRules(false, map[string][]byte{
		"": []byte("dist/**\n!dist/keep.txt\n"),
	})
	if m.Match("dist", true) {
		t.Fatal("dist directory itself must NOT be ignored by dist/**")
	}
	if m.Match("dist/keep.txt", false) {
		t.Fatal("dist/keep.txt must be re-included by !dist/keep.txt")
	}
	if !m.Match("dist/other.txt", false) {
		t.Fatal("dist/other.txt must still be ignored by dist/**")
	}
	if !m.Match("dist/sub/nested.txt", false) {
		t.Fatal("dist/sub/nested.txt must still be ignored by dist/**")
	}
}

func TestIgnoreMatcherLinkedWorktreeCommonExclude(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	common := filepath.Join(root, "main", ".git")
	admin := filepath.Join(common, "worktrees", "feature")
	work := filepath.Join(root, "feature")
	for _, p := range []string{admin, filepath.Join(common, "info"), work} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for p, body := range map[string]string{
		filepath.Join(work, ".git"):              "gitdir: " + filepath.ToSlash(admin) + "\n",
		filepath.Join(admin, "commondir"):        "../..\n",
		filepath.Join(common, "info", "exclude"): "secret.local\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := NewIgnoreMatcher(work, true)
	if !m.Match("secret.local", false) {
		t.Fatal("linked worktree did not load shared commondir info/exclude")
	}
}

func TestIgnoreMatcherNoExponentialDoubleStarBacktracking(t *testing.T) {
	t.Parallel()

	rule := strings.Repeat("**/a/", 16) + "missing"
	target := strings.Repeat("a/", 32) + "present"
	m := NewIgnoreMatcherFromRules(false, map[string][]byte{"": []byte(rule + "\n")})
	start := time.Now()
	if m.Match(target, false) {
		t.Fatal("expected mismatch")
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("multi-** glob took %s, expected O(P*S) < 20ms", elapsed)
	}
}

func TestIgnoreMatcherTrackedCleanFileNotIgnored(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "--quiet", repo},
		{"-C", repo, "config", "core.autocrlf", "false"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s: %v", args, out, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(repo, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked.log"), []byte("already tracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "logs", "kept.log"), []byte("tracked inside ignored dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "add", "tracked.log", "logs/kept.log").CombinedOutput(); err != nil {
		t.Fatalf("git add failed: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.log\nlogs/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.log"), []byte("ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewIgnoreMatcher(repo, true)
	if m.Match("tracked.log", false) {
		t.Fatal("tracked.log is in .git/index and must NOT be treated as ignored")
	}
	if m.Match("logs", true) {
		t.Fatal("logs directory contains tracked file and must NOT be treated as ignored")
	}
	if m.Match("logs/kept.log", false) {
		t.Fatal("logs/kept.log is tracked and must NOT be treated as ignored")
	}
	if !m.Match("untracked.log", false) {
		t.Fatal("untracked.log should still be ignored")
	}
	if !m.Match("logs/untracked.txt", false) {
		t.Fatal("tracking one file in logs must not unignore other files under logs/")
	}
}

func BenchmarkGitIgnoreMatch(b *testing.B) {
	m := NewIgnoreMatcherFromRules(true, map[string][]byte{
		"": []byte("node_modules/\ndist/\n*.log\n.agent_tmp/\ndev_data/\n**/*.tmp\n!important.log\n"),
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.Match("app/internal/modules/code_workspace/ui/sidebar_tree.go", false)
		_ = m.Match("dist/agent_deck/app.exe", false)
	}
}
