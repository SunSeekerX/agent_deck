package winfs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestIsPathWithinRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sub := filepath.Join(root, "child", "a.tmp")
	sibling := root + "_other"

	if !IsPathWithinRoot(root, root) {
		t.Fatalf("root should be within root")
	}
	if !IsPathWithinRoot(root, sub) {
		t.Fatalf("sub should be within root")
	}
	if IsPathWithinRoot(root, sibling) {
		t.Fatalf("sibling prefix %q must NOT match root %q", sibling, root)
	}
	if got := NormalizeDOSPath(`\\?\C:\Temp\a.txt`); got != filepath.Clean(`C:\Temp\a.txt`) {
		t.Fatalf("NormalizeDOSPath failed: got %q", got)
	}
}

func TestDeleteTreeWithinRootRespectsAgeReadonlyAndKeepRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	oldFile := filepath.Join(root, "old.tmp")
	roFile := filepath.Join(root, "sub", "readonly.tmp")
	freshFile := filepath.Join(root, "fresh.tmp")
	protectedFile := filepath.Join(root, "keep.tmp")

	if err := os.MkdirAll(filepath.Dir(roFile), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{oldFile, roFile, freshFile, protectedFile} {
		if err := os.WriteFile(f, []byte("hello world"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldFile, oldTime, oldTime)
	_ = os.Chtimes(roFile, oldTime, oldTime)
	_ = os.Chtimes(filepath.Dir(roFile), oldTime, oldTime)
	_ = os.Chtimes(protectedFile, oldTime, oldTime)
	_ = os.Chmod(roFile, 0o444)

	stats := DeleteTreeWithinRoot(context.Background(), root, root, 24*time.Hour, true, func(p string) bool {
		return filepath.Clean(p) == filepath.Clean(protectedFile)
	})

	if stats.DeletedFiles != 2 {
		t.Fatalf("expected 2 deleted files (old + readonly), got %+v", stats)
	}
	if stats.SkippedRecent < 1 {
		t.Fatalf("expected fresh file skipped, got %+v", stats)
	}
	if stats.SkippedProtected != 1 {
		t.Fatalf("expected protected file skipped, got %+v", stats)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("keepRoot=true must preserve root dir: %v", err)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("old file should be deleted")
	}
	if _, err := os.Stat(roFile); !os.IsNotExist(err) {
		t.Fatalf("readonly file should be deleted")
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("fresh file should remain: %v", err)
	}
	if _, err := os.Stat(protectedFile); err != nil {
		t.Fatalf("protected file should remain: %v", err)
	}
}

func TestDeleteHandleSafeRejectsOutsideRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	other := t.TempDir()
	outsideFile := filepath.Join(other, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DeleteHandleSafe(root, outsideFile, false); err == nil {
		t.Fatalf("expected ErrPathOutsideRoot when deleting file outside allowed root")
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside file must remain untouched: %v", err)
	}
}

func TestWindowsRecycleBinReadOnlyProbe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()
	info, err := QueryRecycleBin("")
	if err != nil {
		t.Fatalf("QueryRecycleBin failed: %v", err)
	}
	if info.Items < 0 || info.Bytes < 0 {
		t.Fatalf("invalid recycle bin info: %+v", info)
	}
	tmp := t.TempDir()
	chk, err := CheckRecycleBinPolicy(tmp, 1024)
	if err != nil && !chk.NukeOnDelete {
		t.Logf("CheckRecycleBinPolicy(%s): %+v err=%v", tmp, chk, err)
	}
	if chk.VolumeRoot == "" {
		t.Fatalf("expected non-empty volume root for %s", tmp)
	}
}

func TestAncestorJunctionCannotBypassProtectedTree(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()
	base := t.TempDir()
	protectedDir := filepath.Join(base, "protected")
	subDir := filepath.Join(protectedDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(subDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("must-not-delete"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 在父级创建目录联接点 (Junction) 指向受保护目录
	linkDir := filepath.Join(base, "link_parent")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", linkDir, protectedDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}
	defer os.Remove(linkDir)

	viaLinkSub := filepath.Join(linkDir, "sub")
	viaLinkSecret := filepath.Join(viaLinkSub, "secret.txt")
	isProtected := func(p string) bool {
		return IsPathWithinRoot(protectedDir, p)
	}

	// 1. DeleteTreeWithinRoot 经由父级 Junction 绝不可删除受保护目录内的文件
	stats := DeleteTreeWithinRoot(context.Background(), viaLinkSub, viaLinkSub, 0, true, isProtected)
	if stats.DeletedFiles != 0 || stats.SkippedReparse == 0 {
		t.Fatalf("ancestor junction bypass must be blocked, got stats=%+v", stats)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatalf("protected file must survive ancestor junction traversal: %v", err)
	}

	// 2. DeleteHandleSafeWithGuard 亦必须直接拒绝经由父级 Junction 的删除请求
	if err := DeleteHandleSafeWithGuard(viaLinkSub, viaLinkSecret, false, isProtected); err == nil {
		t.Fatalf("DeleteHandleSafeWithGuard must reject ancestor junction target")
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatalf("protected file must survive direct DeleteHandleSafeWithGuard: %v", err)
	}
}

func TestDeleteTreeFilteredHonorsPatternsRecurseAndExcludes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sub := filepath.Join(root, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	matchTop := filepath.Join(root, "CbsPersist_01.cab")
	otherTop := filepath.Join(root, "CBS.log")
	excludedTop := filepath.Join(root, "CbsPersist_keep.cab")
	matchNested := filepath.Join(sub, "CbsPersist_nested.cab")
	for _, f := range []string{matchTop, otherTop, excludedTop, matchNested} {
		if err := os.WriteFile(f, []byte("abc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	st := DeleteTreeFiltered(context.Background(), DeleteTreeOptions{
		AllowedRoot:  root,
		TargetPath:   root,
		Patterns:     []string{"CbsPersist_*.cab"},
		Recurse:      false,
		KeepRoot:     true,
		DeleteMode:   "permanent",
		ExcludePaths: []string{excludedTop},
	})
	if st.DeletedFiles != 1 || st.FreedBytes != 3 {
		t.Fatalf("expected only 1 matching top-level file deleted, got %+v", st)
	}
	if _, err := os.Stat(matchTop); !os.IsNotExist(err) {
		t.Fatalf("matching top file should be deleted")
	}
	for _, keep := range []string{otherTop, excludedTop, matchNested} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("file %s must be preserved: %v", keep, err)
		}
	}
}

func TestProtectedSystemPathMatrix(t *testing.T) {
	t.Parallel()

	protectedCases := []struct {
		path  string
		isWSL bool
	}{
		{`C:`, false},
		{`C:\`, false},
		{`D:\`, false},
		{`C:\Windows`, false},
		{`C:\Windows\System32`, false},
		{`C:\Program Files`, false},
		{`C:\ProgramData`, false},
		{`C:\Users`, false},
		{`C:\Users\ssx`, false},
		{`C:\Users\ssx\Desktop`, false},
		{`C:\Users\ssx\AppData`, false},
		{`C:\Users\ssx\AppData\Local`, false},
		{`\\fileserver`, false},
		{`\\fileserver\shared_root`, false},
		{`\\fileserver\c$\Windows`, false},
		{`\\fileserver\c$\Users\ssx`, false},
		{`\\wsl.localhost\Ubuntu`, false},
		{`\\wsl.localhost\Ubuntu\home`, false},
		{`\\wsl.localhost\Ubuntu\home\ssx`, false},
		{`\\wsl.localhost\Ubuntu\mnt\c`, false},
		{`\\wsl.localhost\Ubuntu\mnt\d`, false},
		{`\\wsl.localhost\Ubuntu\mnt\c\Windows`, false},
		{`\\wsl.localhost\Ubuntu\mnt\c\Users\ssx`, false},
		{`/`, true},
		{`/home`, true},
		{`/home/ssx`, true},
		{`/home/ssx/.ssh`, true},
		{`/mnt`, true},
		{`/mnt/c`, true},
		{`/mnt/d`, true},
		{`/mnt/c/Windows`, true},
		{`/mnt/c/Users`, true},
		{`/mnt/c/Users/ssx`, true},
		{`/mnt/c/Users/ssx/AppData`, true},
	}
	for _, tc := range protectedCases {
		if !IsProtectedSystemPath(tc.path, tc.isWSL) {
			t.Errorf("expected IsProtectedSystemPath(%q, isWSL=%v) = true", tc.path, tc.isWSL)
		}
	}

	allowedCases := []struct {
		path  string
		isWSL bool
	}{
		{`D:\code\ssx\demo_project`, false},
		{`C:\Users\ssx\Desktop\demo_project`, false},
		{`\\fileserver\shared_root\team_repos\demo_project`, false},
		{`\\wsl.localhost\Ubuntu\home\ssx\code\demo_project`, false},
		{`/home/ssx/code/demo_project`, true},
		{`/mnt/d/code/ssx/demo_project`, true},
	}
	for _, tc := range allowedCases {
		if IsProtectedSystemPath(tc.path, tc.isWSL) {
			t.Errorf("expected IsProtectedSystemPath(%q, isWSL=%v) = false", tc.path, tc.isWSL)
		}
	}
}

func TestDeleteDirectoryAtomicPermanentZeroLossOnDeepFileLockAndJunctionSafety(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()

	base := t.TempDir()
	projDir := filepath.Join(base, "large_repo")
	gitPackDir := filepath.Join(projDir, ".git", "objects", "pack")
	srcDir := filepath.Join(projDir, "src")
	dbDir := filepath.Join(projDir, "data")
	nodeMods := filepath.Join(projDir, "node_modules")
	extStorePkg := filepath.Join(base, "pnpm_store_pkg")

	for _, d := range []string{gitPackDir, srcDir, dbDir, nodeMods, extStorePkg} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	roPack := filepath.Join(gitPackDir, "pack-abc.pack")
	srcA := filepath.Join(srcDir, "main.go")
	srcB := filepath.Join(srcDir, "service.go")
	dbFile := filepath.Join(dbDir, "local.db")
	extStoreFile := filepath.Join(extStorePkg, "index.js")
	for f, content := range map[string]string{
		roPack:       "pack-binary",
		srcA:         "package main",
		srcB:         "package main // service",
		dbFile:       "sqlite-data",
		extStoreFile: "module.exports = 42;",
	} {
		if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chmod(roPack, 0o444)

	// 在 node_modules 下创建真实 Junction 指向项目外部的共享包存储
	juncLink := filepath.Join(nodeMods, "linked_pkg")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", juncLink, extStorePkg).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
	}

	// Go os.OpenFile 在 Windows 上默认不带 FILE_SHARE_DELETE，精确复现外部进程独占/共享锁住深层数据库文件
	lockedFH, err := os.OpenFile(dbFile, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockedFH.Close() }()

	id, err := CapturePathIdentity(projDir)
	if err != nil {
		t.Fatalf("CapturePathIdentity: %v", err)
	}

	// 1. 深层文件被锁时永久删除必须失败，且项目内未锁定的源码与 .git 文件 100% 零丢失！
	if err := DeleteDirectoryAtomicPermanent(context.Background(), projDir, id, nil); err == nil {
		t.Fatal("expected DeleteDirectoryAtomicPermanent to fail while data/local.db is locked")
	}
	for _, mustExist := range []string{roPack, srcA, srcB, dbFile, extStoreFile} {
		if _, serr := os.Stat(mustExist); serr != nil {
			t.Fatalf("file %s was destroyed during failed permanent delete (partial wipeout bug!): %v", mustExist, serr)
		}
	}

	// 2. 释放文件锁后再次执行：项目目录（含只读 pack 与 Junction 链接本身）彻底清除，外部 Junction 目标内容完好无损
	_ = lockedFH.Close()
	if err := DeleteDirectoryAtomicPermanent(context.Background(), projDir, id, nil); err != nil {
		t.Fatalf("expected DeleteDirectoryAtomicPermanent to succeed after lock release: %v", err)
	}
	if _, serr := os.Stat(projDir); !os.IsNotExist(serr) {
		t.Fatalf("expected projDir removed, stat err=%v", serr)
	}
	if _, serr := os.Stat(extStoreFile); serr != nil {
		t.Fatalf("junction target file outside project must never be deleted: %v", serr)
	}
}

func TestDeleteDirectoryAtomicPermanentBlocksTOCTOUPathReplacement(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()

	base := t.TempDir()
	target := filepath.Join(base, "swap_target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	origID, err := CapturePathIdentity(target)
	if err != nil {
		t.Fatalf("CapturePathIdentity: %v", err)
	}

	// 模拟预检到提交期间原目录被重命名移走，同路径被另一个重要项目替换
	moved := filepath.Join(base, "moved_away")
	if err := os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	valuableFile := filepath.Join(target, "important_new_repo.go")
	if err := os.WriteFile(valuableFile, []byte("package valuable"), 0o644); err != nil {
		t.Fatal(err)
	}

	err = DeleteDirectoryAtomicPermanent(context.Background(), target, origID, nil)
	if err == nil {
		t.Fatal("expected TOCTOU replacement directory to be rejected by PathIdentity verification")
	}
	if _, serr := os.Stat(valuableFile); serr != nil {
		t.Fatalf("replacement directory contents must remain intact: %v", serr)
	}
}
