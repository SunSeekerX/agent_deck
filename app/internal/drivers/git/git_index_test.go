package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func gitIndexCommand(t *testing.T, root string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return out
}

func TestGitIndexTrackedPathsFormatsAndSplitChanges(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		for _, version := range []string{"2", "3", "4"} {
			t.Run(format+"/v"+version, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				gitIndexCommand(t, root, "init", "--quiet", "--object-format="+format)
				write := func(name, contents string) {
					t.Helper()
					if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				for _, name := range []string{"kept.log", "removed.log", "untouched.log"} {
					write(name, "first\n")
				}
				gitIndexCommand(t, root, "add", ".")
				gitIndexCommand(t, root, "update-index", "--index-version="+version)
				if version != "2" {
					gitIndexCommand(t, root, "update-index", "--skip-worktree", "untouched.log")
				}
				verify := func() {
					t.Helper()
					want := strings.Split(strings.TrimSuffix(string(gitIndexCommand(t, root, "ls-files", "-z")), "\x00"), "\x00")
					files, _ := loadGitIndexTrackedPaths(filepath.Join(root, ".git", "index"), detectGitIndexHashLen(filepath.Join(root, ".git")), true)
					if len(files) != len(want) {
						t.Fatalf("tracked=%v, Git=%v", files, want)
					}
					for _, name := range want {
						if _, ok := files[name]; !ok {
							t.Fatalf("missing tracked path %q: %v", name, files)
						}
					}
				}
				verify()
				gitIndexCommand(t, root, "update-index", "--split-index")
				verify()
				gitIndexCommand(t, root, "update-index", "--force-remove", "removed.log")
				write("kept.log", "replacement contents\n")
				write("new.log", "new\n")
				gitIndexCommand(t, root, "add", "kept.log", "new.log")
				verify()
			})
		}
	}
}

func TestIgnoreMatcherRefreshTrackedPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for name, contents := range map[string]string{".gitignore": "*.log\n", "tracked.log": "content\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := NewIgnoreMatcher(root, true)
	if !m.Match("tracked.log", false) {
		t.Fatal("untracked file must initially be ignored")
	}
	gitIndexCommand(t, root, "init", "--quiet")
	gitIndexCommand(t, root, "add", "-f", "tracked.log")
	m.RefreshTrackedPaths()
	if m.Match("tracked.log", false) {
		t.Fatal("newly tracked file must stop being ignored")
	}
	gitIndexCommand(t, root, "update-index", "--force-remove", "tracked.log")
	m.RefreshTrackedPaths()
	if !m.Match("tracked.log", false) {
		t.Fatal("removed index entry must be ignored again")
	}
}

func TestGitMetadataPathsFromWSL(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path translation")
	}
	t.Parallel()
	for _, tc := range []struct{ base, target, want string }{
		{`\\wsl.localhost\Ubuntu\home\ssx\work`, "/home/ssx/main/.git/worktrees/feature", `\\wsl.localhost\Ubuntu\home\ssx\main\.git\worktrees\feature`},
		{`\\wsl$\Debian\home\ssx\work`, "/mnt/d/code/main/.git", `\\wsl.localhost\Debian\mnt\d\code\main\.git`},
		{`D:\code\work`, "/mnt/d/code/main/.git", `D:\code\main\.git`},
		{`D:\code\work`, `..\main\.git`, `D:\code\main\.git`},
	} {
		if got := resolveGitMetadataPath(tc.base, tc.target); !strings.EqualFold(got, tc.want) {
			t.Errorf("resolve(%q, %q)=%q, want %q", tc.base, tc.target, got, tc.want)
		}
	}
}
