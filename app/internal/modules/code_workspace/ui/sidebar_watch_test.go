package ui

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSidebarTreeAutoGitBadges(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com")
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, data)
		}
	}
	git("init", "-b", "main")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("file_a.go", "aaa")
	write("file_b.go", "bbb")
	git("add", "file_a.go", "file_b.go")
	git("commit", "-m", "base")
	s := mountLiveSidebar(t, root)
	s.await(t, "git baseline", func() bool {
		g := s.cachedGitStatus(root)
		return g != nil && !g.Loading && g.Status.IsRepo && s.shows("file_b.go")
	})
	badgeAt := func(name string) bool {
		label, ok1 := s.tt.Find(name)
		badge, ok2 := s.tt.Find("M")
		return ok1 && ok2 && math.Abs(float64(label.Center().Y-badge.Center().Y)) < 0.01
	}
	write("file_a.go", "xxx")
	s.await(t, "same-size edit", func() bool { return badgeAt("file_a.go") })
	write("file_a.go", "aaa")
	write("file_b.go", "yyy")
	s.await(t, "same number of changed files, different badge", func() bool { return badgeAt("file_b.go") })
	write("file_b.go", "bbb")
	s.await(t, "back to clean", func() bool { return !s.shows("M") })
}

type liveSidebar struct {
	*Module
	tt      *ui.Tester
	updates chan func()
}

func mountLiveSidebar(t *testing.T, root string) *liveSidebar {
	t.Helper()
	m, _ := newTestCodeWSModule(t, false)
	f := codews.WorkspaceFolder{ID: "project", Name: "workspace", Path: root}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID
	m.codeWS.Data.ExpandedDirs[root] = true
	m.codeWS.Data.DisableCompactFolders = true
	// Avoid probing the enclosing checkout when TEMP is inside the project.
	if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		m.ensureGitUI().StatusCache[normalizeGitFolderKey(root)] = newGitFolderCacheEntry(root, gitops.RepoStatus{}, time.Now())
	}
	s := &liveSidebar{Module: m, updates: make(chan func(), 256)}
	m.uiUpdateHook = func(fn func()) { s.updates <- fn }
	s.tt = ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { m.RenderSidebar(uikit.PaletteFor(true)) })
	}, 380, 620)
	t.Cleanup(s.tt.Close)
	s.tt.Frame()
	s.tt.Frame()
	return s
}

func TestSidebarTreeAutoCompactAndReopen(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "src")
	second := filepath.Join(first, "components")
	leaf := filepath.Join(second, "child")
	if err := os.MkdirAll(leaf, 0700); err != nil {
		t.Fatal(err)
	}
	s := mountLiveSidebar(t, root)
	s.codeWS.Data.DisableCompactFolders = false
	s.await(t, "show src", func() bool { return s.shows("src") })
	clickSidebarItem(t, s.tt, "src", 0)
	s.await(t, "first compact row", func() bool { return s.shows("src/components") })
	clickSidebarItem(t, s.tt, "src/components", 0)
	s.await(t, "second compact row", func() bool { return s.shows("src/components/child") })
	side := filepath.Join(second, "sibling")
	if err := os.Mkdir(side, 0700); err != nil {
		t.Fatal(err)
	}
	s.await(t, "break compact chain", func() bool { return s.shows("sibling") && s.shows("child") && !s.shows("src/components/child") })
	clickSidebarItem(t, s.tt, "src/components", 0)
	s.await(t, "collapse", func() bool { return !s.shows("sibling") })
	if err := os.WriteFile(filepath.Join(second, "after.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	clickSidebarItem(t, s.tt, "src/components", 0)
	s.await(t, "reopen", func() bool { return s.shows("after.txt") })
	w := s.treeWatches[root]
	if w == nil {
		t.Fatal("missing root watch")
	}
	s.CollapseAllWorkspaceDirs()
	s.tt.Frame()
	verifyWatchStopped(t, w)
	if len(s.treeWatches) > 0 {
		t.Fatal("collapsed root still watched")
	}
	if err := os.WriteFile(filepath.Join(root, "seen.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	clickSidebarItem(t, s.tt, "workspace", 0)
	s.await(t, "reopen whole project", func() bool { return s.shows("seen.txt") })
}

func verifyWatchStopped(t *testing.T, w *sidebarWatch) {
	t.Helper()
	if w == nil {
		t.Fatal("missing tree watcher")
	}
	select {
	case <-w.done:
	case <-time.After(4 * time.Second):
		t.Fatal("watcher did not release its handles")
	}
}

func TestSidebarTreeAutoLifecycle(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "one")
	other := filepath.Join(parent, "two")
	for _, d := range []string{root, other} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, filepath.Base(d)+".go"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := mountLiveSidebar(t, root)
	s.await(t, "initial load", func() bool { return s.shows("one.go") })
	old := s.treeWatches[root]
	s.codeWS.WorkspaceEpoch++
	s.codeWS.WorkspaceRevision++
	s.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "new", Path: other, Name: "second"}}
	s.codeWS.Data.ExpandedDirs = map[string]bool{other: true}
	s.codeWS.DirCache = map[string][]codews.DirEntry{}
	s.sidebarRev.Bump()
	s.await(t, "switch", func() bool { return s.shows("two.go") && !s.shows("one.go") })
	verifyWatchStopped(t, old)
	if s.currentSidebarWatch(old) {
		t.Fatal("old watch accepted after switch")
	}
	if err := os.WriteFile(filepath.Join(other, "new.go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "new root notification", func() bool { return s.shows("new.go") })
	if _, ok := s.codeWS.DirCache[root]; ok {
		t.Fatal("stale callback from old workspace")
	}
	cur := s.treeWatches[other]
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	verifyWatchStopped(t, cur)
}

func (s *liveSidebar) await(t *testing.T, description string, ok func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		s.tt.Frame()
		s.tt.Frame()
		if ok() {
			return
		}
		select {
		case fn := <-s.updates:
			uikit.RunCoalescedUI(fn)
		case <-deadline.C:
			t.Fatalf("waiting for %s; text=%q, pending=%v", description, s.tt.Texts(), s.codeWS.DirLoading)
		}
	}
}

func (s *liveSidebar) shows(name string) bool {
	_, ok := s.tt.Find(name)
	return ok
}

func TestSidebarTreeAutoRefresh(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "initial.go")
	if err := os.WriteFile(first, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	s := mountLiveSidebar(t, root)
	s.await(t, "initial load", func() bool { return s.shows("initial.go") })
	sub := filepath.Join(root, "added")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	s.await(t, "external folder create", func() bool { return s.shows("added") })
	clickSidebarItem(t, s.tt, "added", 0)
	s.await(t, "open empty folder", func() bool { _, ok := s.codeWS.DirCache[sub]; return ok })
	file := filepath.Join(sub, "child.txt")
	if err := os.WriteFile(file, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "nested file create", func() bool { return s.shows("child.txt") })
	if err := os.WriteFile(file, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "external file edit", func() bool {
		entries := s.codeWS.DirCache[sub]
		return len(entries) == 1 && entries[0].Size == 8 && s.shows("child.txt")
	})
	if err := os.Rename(file, filepath.Join(sub, "renamed.go")); err != nil {
		t.Fatal(err)
	}
	s.await(t, "nested rename", func() bool { return !s.shows("child.txt") && s.shows("renamed.go") })
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	s.await(t, "file removal", func() bool { return !s.shows("initial.go") && s.shows("renamed.go") })
	if s.codeWS.TreeSelectedPath != sub {
		t.Fatalf("refresh lost directory selection: %s", s.codeWS.TreeSelectedPath)
	}
	moved := filepath.Join(root, "moved")
	if err := os.Rename(sub, moved); err != nil {
		t.Fatal(err)
	}
	s.await(t, "folder rename", func() bool { return s.shows("moved") && !s.shows("added") && !s.shows("renamed.go") })
	if err := os.RemoveAll(moved); err != nil {
		t.Fatal(err)
	}
	s.await(t, "folder removal", func() bool { return !s.shows("moved") && len(s.codeWS.DirCache[root]) == 0 })
	if got := s.tt.Untracked(); len(got) > 0 {
		t.Fatalf("untracked reads %v", got)
	}
}

func TestSidebarTreeAutoIgnoreAndProjectMetadata(t *testing.T) {
	root := t.TempDir()
	logFile := filepath.Join(root, "tmp.log")
	ignore := filepath.Join(root, ".gitignore")
	for file, data := range map[string]string{logFile: "tmp", ignore: "*.log\n"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := mountLiveSidebar(t, root)
	s.await(t, "ignore rules", func() bool { return s.shows("tmp.log") && s.isPathGitIgnoredCached(root, logFile, false) })
	if err := os.WriteFile(ignore, []byte("*.tmp\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "same-size ignore change", func() bool {
		entry := s.gitUI.IgnoreCache[normalizeGitFolderKey(root)]
		return entry != nil && entry.Match("hello.tmp", false) && !entry.Match("tmp.log", false)
	})
	mod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(mod, []byte("module app"), 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "project marker creation", func() bool { return s.shows("go.mod") && !s.isDirProjectContainer(root) })
	if err := os.Remove(mod); err != nil {
		t.Fatal(err)
	}
	s.await(t, "project marker removal", func() bool { return !s.shows("go.mod") && s.isDirProjectContainer(root) })
}

func TestSidebarTreeWatchPaths(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"D:\\code\\app", "D:\\code\\app"},
		{"\\\\wsl$\\Ubuntu\\mnt\\d\\code\\App", "D:\\code\\App"},
		{"\\\\wsl.localhost\\Ubuntu\\home\\dev\\App", "\\\\wsl.localhost\\Ubuntu\\home\\dev\\App"},
	} {
		if got := sidebarNotificationRoot(tc.path); got != tc.want {
			t.Errorf("watch path %q, want %q", got, tc.want)
		}
	}
	hints := map[string]bool{codews.PathKey("D:\\code\\Src"): true, codews.PathKey("\\\\wsl.localhost\\Ubuntu\\home\\dev\\Src"): true}
	for _, d := range []string{"d:\\CODE\\src\\a", "\\\\wsl.localhost\\ubuntu\\home\\dev\\Src\\a"} {
		if !sidebarHintCovers(hints, d) {
			t.Errorf("missed %q", d)
		}
	}
	for _, d := range []string{"d:\\code\\src2", "\\\\wsl.localhost\\Ubuntu\\home\\dev\\src"} {
		if sidebarHintCovers(hints, d) {
			t.Errorf("unrelated %q", d)
		}
	}
}

func TestSidebarTreeAutoRootReplacement(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "before.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s := mountLiveSidebar(t, root)
	s.await(t, "native enrollment", func() bool {
		w := s.treeWatches[root]
		return w != nil && w.ready && !w.unavailable && s.shows("before.txt")
	})
	if err := os.Rename(root, root+"_moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "after.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "replace whole directory", func() bool { return !s.shows("before.txt") && s.shows("after.txt") })
	if err := os.WriteFile(filepath.Join(root, "later.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.await(t, "renewed notifications", func() bool { return s.shows("later.txt") })
}
