package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNestedProjectResolutionSurvivesIdle(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	nested := filepath.Join(base, "project")
	src := filepath.Join(nested, "src")
	if err := os.MkdirAll(src, 0755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, nested} {
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	parent, closeParent := startMockLSPServer(t, base)
	defer closeParent()
	child, closeChild := startMockLSPServer(t, nested)
	defer closeChild()
	mgr := NewManager(filepath.Join(base, "servers"))
	mgr.InjectClientForTest("gopls", base, parent)
	mgr.InjectClientForTest("gopls", nested, child)
	file := filepath.Join(src, "main.go")
	if c, _ := mgr.RunningClientForFileCached(file, base); c != nil {
		t.Fatal("cache miss guessed an ancestor")
	}
	if c, _ := mgr.RunningClientForFile(file, base); c != child {
		t.Fatal("resolved the wrong project")
	}
	key := mgr.rootCacheKey("gopls", src, base)
	cache := mgr.rootCache[key]
	cache.expiresAt = time.Now().Add(-time.Minute)
	mgr.rootCache[key] = cache
	if c, _ := mgr.RunningClientForFileCached(file, base); c != child {
		t.Fatal("idle nested client lost its binding")
	}
	next, closeNext := startMockLSPServer(t, nested)
	defer closeNext()
	mgr.InjectClientForTest("gopls", nested, next)
	if mgr.OwnsClient(child) || !mgr.OwnsClient(next) || !mgr.OwnsClient(parent) {
		t.Fatal("manager confused replaced and current clients")
	}
}

func TestStagedInstallationPostSwapRollback(t *testing.T) {
	t.Parallel()
	for _, failRestore := range []bool{false, true} {
		root := t.TempDir()
		dir, staged := filepath.Join(root, "server"), filepath.Join(root, "stage")
		for folder, body := range map[string]string{dir: "before", staged: "replacement"} {
			if err := os.Mkdir(folder, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(folder, "test.exe"), []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
		}
		swapped := false
		_, err := swapServerDir(root, "server", dir, staged, func(path string) string {
			if path == staged {
				return filepath.Join(path, "test.exe")
			}
			contents, err := os.ReadFile(filepath.Join(dir, "test.exe"))
			if err != nil || string(contents) != "replacement" {
				t.Fatalf("did not reach verification after swap: %v", err)
			}
			swapped = true
			if failRestore {
				if err := os.Mkdir(staged, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(staged, "busy"), nil, 0644); err != nil {
					t.Fatal(err)
				}
			}
			return ""
		})
		if err == nil || !swapped {
			t.Fatalf("final validation failure swallowed: %v", err)
		}
		backups, _ := filepath.Glob(filepath.Join(root, ".backup_*"))
		old := dir
		if failRestore {
			if len(backups) != 1 || !strings.Contains(err.Error(), "rollback failed") || !strings.Contains(err.Error(), backups[0]) {
				t.Fatalf("lost recovery path: %v (%v)", err, backups)
			}
			old = backups[0]
		} else if len(backups) != 0 {
			t.Fatalf("backup not restored: %v", backups)
		}
		if body, err := os.ReadFile(filepath.Join(old, "test.exe")); err != nil || string(body) != "before" {
			t.Fatalf("previous installation lost: %q %v", body, err)
		}
	}
}

func TestStopServersWithinDirScopesToTargetTree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	projA := filepath.Join(root, "proj_a")
	projASub := filepath.Join(projA, "packages", "web")
	projB := filepath.Join(root, "proj_a_sibling")
	for _, d := range []string{projA, projASub, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cA, closeA := startMockLSPServer(t, projA)
	defer closeA()
	cASub, closeASub := startMockLSPServer(t, projASub)
	defer closeASub()
	cB, closeB := startMockLSPServer(t, projB)
	defer closeB()

	mgr := NewManager(filepath.Join(root, "servers"))
	mgr.InjectClientForTest("gopls", projA, cA)
	mgr.InjectClientForTest("vtsls", projASub, cASub)
	mgr.InjectClientForTest("gopls", projB, cB)

	withinA := mgr.ActiveServersWithinDir(projA)
	if len(withinA) != 2 {
		t.Fatalf("expected 2 servers within projA (root + subpackage), got %d: %+v", len(withinA), withinA)
	}
	stopped := mgr.StopServersWithinDir(projA)
	if stopped != 2 {
		t.Fatalf("StopServersWithinDir(projA) stopped=%d, want 2", stopped)
	}
	if !cA.IsClosed() || !cASub.IsClosed() {
		t.Fatal("expected projA and subpackage LSP clients to be closed")
	}
	if cB.IsClosed() || !mgr.OwnsClient(cB) {
		t.Fatal("sibling project proj_a_sibling LSP client must remain untouched")
	}
}

func TestSingleServerStopStartingVisibilityAndBlockDirStarts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	projA := filepath.Join(root, "proj_a")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}

	cGopls, closeGopls := startMockLSPServer(t, projA)
	defer closeGopls()
	cVtsls, closeVtsls := startMockLSPServer(t, projA)
	defer closeVtsls()

	mgr := NewManager(filepath.Join(root, "servers"))
	mgr.InjectClientForTest("gopls", projA, cGopls)
	mgr.InjectClientForTest("vtsls", projA, cVtsls)

	// 模拟一个正在启动中的 in-flight LSP 任务（#16）
	doneCh := make(chan struct{})
	canceled := false
	mgr.mu.Lock()
	mgr.starting["rust_analyzer\x00"+normalizeRootKey(projA)] = &startFlight{
		serverID: "rust_analyzer",
		rootDir:  projA,
		done:     doneCh,
		cancel: func() {
			if !canceled {
				canceled = true
				close(doneCh)
			}
		},
	}
	mgr.mu.Unlock()
	defer func() {
		if !canceled {
			close(doneCh)
		}
	}()

	active := mgr.ActiveServersWithinDir(projA)
	if len(active) != 3 {
		t.Fatalf("expected 2 running + 1 starting LSP servers, got %d: %+v", len(active), active)
	}

	// 单行停止 gopls：不得误杀同项目下的 vtsls 与 rust_analyzer（#15）
	var goplsKey string
	for _, s := range active {
		if s.ServerID == "gopls" {
			goplsKey = s.PoolKey
			break
		}
	}
	if !mgr.StopServerInstance(goplsKey, "gopls", projA) {
		t.Fatal("expected StopServerInstance(gopls) to return true")
	}
	if !cGopls.IsClosed() {
		t.Fatal("expected gopls to be stopped")
	}
	if cVtsls.IsClosed() || canceled {
		t.Fatal("single-row StopServerInstance(gopls) must NOT stop vtsls or cancel starting rust_analyzer")
	}

	// 目录删除封锁：应立即取消启动中任务、关闭剩余服务并阻断后续启动（#16）
	mgr.BlockDirStarts(projA)
	defer mgr.UnblockDirStarts(projA)
	if !cVtsls.IsClosed() || !canceled {
		t.Fatalf("BlockDirStarts must close remaining vtsls (closed=%v) and cancel starting rust_analyzer (canceled=%v)", cVtsls.IsClosed(), canceled)
	}
	mgr.mu.RLock()
	blocked := mgr.isDirBlockedLocked(filepath.Join(projA, "main.go"))
	mgr.mu.RUnlock()
	if !blocked {
		t.Fatal("expected files inside projA to be blocked from starting new LSP instances during deletion")
	}
}
