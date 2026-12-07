//go:build windows

package envmgr

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestProbePathsExistenceParallel(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(file, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "does_not_exist_12345")

	// requireDir = true: 仅目录返回 true
	resDir := probePathsExistenceParallel([]string{dir, file, missing, dir, ""}, true, 500*time.Millisecond)
	if !resDir[dir] {
		t.Fatalf("expected existing dir %q to return true", dir)
	}
	if resDir[file] {
		t.Fatalf("expected regular file %q to return false when requireDir=true", file)
	}
	if resDir[missing] {
		t.Fatalf("expected missing path %q to return false", missing)
	}

	// requireDir = false: 文件和目录都返回 true
	resAny := probePathsExistenceParallel([]string{dir, file, missing}, false, 500*time.Millisecond)
	if !resAny[dir] || !resAny[file] || resAny[missing] {
		t.Fatalf("unexpected requireDir=false result: %+v", resAny)
	}
}

func TestProbeTimeoutDoesNotDeleteExistingPath(t *testing.T) {
	root := t.TempDir()
	fastDir := filepath.Join(root, "fast_ok")
	slowDir := filepath.Join(root, "slow_network_dir")
	missingDir := filepath.Join(root, "confirmed_missing")
	if err := os.MkdirAll(fastDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(slowDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. 确定性模拟慢盘/网络目录超出探测超时：slowDir 保持 probeUnknown，不得进入删除计划
	release := make(chan struct{})
	origStat := statPathFn
	statPathFn = func(p string) (os.FileInfo, error) {
		if p == slowDir {
			<-release
		}
		return os.Stat(p)
	}
	defer func() {
		close(release)
		statPathFn = origStat
	}()

	raw := strings.Join([]string{fastDir, slowDir, missingDir}, ";")
	plan := planPathCleanupWithProbeTimeout(ScopeUser, raw, nil, true, true, 40*time.Millisecond)
	if len(plan.RemovedInvalid) != 1 || plan.RemovedInvalid[0] != missingDir {
		t.Fatalf("expected only confirmed missingDir in RemovedInvalid, got %+v", plan.RemovedInvalid)
	}
	kept := strings.Join(plan.AfterEntries, ";")
	if !strings.Contains(kept, fastDir) || !strings.Contains(kept, slowDir) {
		t.Fatalf("timed-out existing directory was wrongly removed from PATH plan: after=%+v", plan.AfterEntries)
	}

	// 2. 真实大量目录配极短超时：任何真实存在的目录均不得因排队超时被标为无效
	statPathFn = origStat
	dirs := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		d := filepath.Join(root, fmt.Sprintf("entry_%03d", i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, d)
	}
	bulkPlan := planPathCleanupWithProbeTimeout(ScopeUser, strings.Join(dirs, ";"), nil, true, false, time.Millisecond)
	if len(bulkPlan.RemovedInvalid) != 0 {
		t.Fatalf("timeout classified %d existing dirs as invalid: %v", len(bulkPlan.RemovedInvalid), bulkPlan.RemovedInvalid[:min(5, len(bulkPlan.RemovedInvalid))])
	}
}

func TestProbeTransientStatErrorsDoNotDeleteExistingPaths(t *testing.T) {
	root := t.TempDir()
	validDir := filepath.Join(root, "valid_dir")
	notReadyDir := filepath.Join(root, "drive_not_ready")
	sharingDir := filepath.Join(root, "sharing_violation")
	lockDir := filepath.Join(root, "lock_violation")
	netDownDir := filepath.Join(root, "net_unreachable")
	missingDir := filepath.Join(root, "confirmed_missing_dir")
	for _, d := range []string{validDir, notReadyDir, sharingDir, lockDir, netDownDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	origStat := statPathFn
	statPathFn = func(p string) (os.FileInfo, error) {
		switch p {
		case notReadyDir:
			return nil, &os.PathError{Op: "CreateFile", Path: p, Err: windows.ERROR_NOT_READY}
		case sharingDir:
			return nil, &os.PathError{Op: "CreateFile", Path: p, Err: windows.ERROR_SHARING_VIOLATION}
		case lockDir:
			return nil, &os.PathError{Op: "CreateFile", Path: p, Err: windows.ERROR_LOCK_VIOLATION}
		case netDownDir:
			return nil, &os.PathError{Op: "CreateFile", Path: p, Err: windows.ERROR_BAD_NETPATH}
		default:
			return os.Stat(p)
		}
	}
	defer func() { statPathFn = origStat }()

	raw := strings.Join([]string{validDir, notReadyDir, sharingDir, lockDir, netDownDir, missingDir}, ";")
	plan := planPathCleanupWithProbeTimeout(ScopeUser, raw, nil, true, true, 300*time.Millisecond)
	if len(plan.RemovedInvalid) != 1 || plan.RemovedInvalid[0] != missingDir {
		t.Fatalf("transient stat errors were wrongly treated as confirmed missing: removed=%+v", plan.RemovedInvalid)
	}
	kept := strings.Join(plan.AfterEntries, ";")
	for _, mustKeep := range []string{validDir, notReadyDir, sharingDir, lockDir, netDownDir} {
		if !strings.Contains(kept, mustKeep) {
			t.Fatalf("expected transiently inaccessible dir %q preserved, after=%+v", mustKeep, plan.AfterEntries)
		}
	}
}
