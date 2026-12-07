package sftpdrv

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
)

func setupTestSFTPFixture(t *testing.T) (remoteHome string, lease *sshcore.Lease, mgr *Manager, cleanup func()) {
	t.Helper()
	remoteHome = t.TempDir()
	host, port, stopSrv := startTestSFTPServer(t, remoteHome, "extpass")

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		stopSrv()
		t.Fatal(err)
	}
	prof, err := store.SaveHost(sshcore.HostProfile{
		Name:     "ext-test-host",
		Host:     host,
		Port:     port,
		User:     "tester",
		AuthType: sshcore.AuthPassword,
		Password: "extpass",
		OSFamily: "ubuntu",
	})
	if err != nil {
		_ = store.Close()
		stopSrv()
		t.Fatal(err)
	}

	pool := sshcore.NewPool(store)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	lease, err = pool.Acquire(ctx, prof)
	if err != nil {
		pool.CloseAll()
		_ = store.Close()
		stopSrv()
		t.Fatalf("pool.Acquire failed: %v", err)
	}

	mgr = NewManager()
	return remoteHome, lease, mgr, func() {
		mgr.CloseAll()
		pool.CloseAll()
		_ = store.Close()
		stopSrv()
	}
}

func TestConflictPoliciesAndRenameNaming(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	tOlder := t0.Add(-5 * time.Minute)
	tNewer := t0.Add(5 * time.Minute)

	// 1. 纯函数策略矩阵验证
	if got := evaluateConflict(ConflictSkip, false, tOlder, t0); got != conflictActionWrite {
		t.Fatalf("non-existing dst should always write, got %v", got)
	}
	if got := evaluateConflict(ConflictSkip, true, tNewer, t0); got != conflictActionSkip {
		t.Fatalf("ConflictSkip should skip, got %v", got)
	}
	if got := evaluateConflict(ConflictRename, true, tNewer, t0); got != conflictActionRename {
		t.Fatalf("ConflictRename should rename, got %v", got)
	}
	if got := evaluateConflict(ConflictOverwrite, true, tOlder, t0); got != conflictActionWrite {
		t.Fatalf("ConflictOverwrite should write, got %v", got)
	}
	if got := evaluateConflict(ConflictOverwriteNewer, true, tOlder, t0); got != conflictActionSkip {
		t.Fatalf("ConflictOverwriteNewer should skip older src, got %v", got)
	}
	if got := evaluateConflict(ConflictOverwriteNewer, true, t0, t0); got != conflictActionSkip {
		t.Fatalf("ConflictOverwriteNewer should skip equal mtime, got %v", got)
	}
	if got := evaluateConflict(ConflictOverwriteNewer, true, tNewer, t0); got != conflictActionWrite {
		t.Fatalf("ConflictOverwriteNewer should overwrite when src is newer, got %v", got)
	}

	// 2. 重命名命名边界验证
	if got := formatRenamedFileName("report.txt", 1); got != "report_1.txt" {
		t.Fatalf("unexpected renamed file: %q", got)
	}
	if got := formatRenamedFileName("Makefile", 2); got != "Makefile_2" {
		t.Fatalf("unexpected extensionless rename: %q", got)
	}
	if got := formatRenamedFileName(".env", 1); got != ".env_1" {
		t.Fatalf("unexpected hidden file rename: %q", got)
	}
	if got := formatRenamedFileName("archive.tar.gz", 3); got != "archive.tar_3.gz" {
		t.Fatalf("unexpected multi-ext rename: %q", got)
	}

	// 3. 端到端 SFTP 上传/下载冲突策略验证
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()

	tq := NewTransferQueue(mgr, 2)
	tq.SetDefaultOptions(TransferOptions{Conflict: ConflictSkip})
	if opts := tq.DefaultOptions(); opts.Conflict != ConflictSkip || opts.PackThreshold != DefaultPackThreshold {
		t.Fatalf("unexpected default options: %+v", opts)
	}
	tq.SetDefaultOptions(DefaultTransferOptions())

	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "config.json")
	remoteFile := filepath.Join(remoteHome, "config.json")

	// 预置远端文件
	if err := os.WriteFile(remoteFile, []byte("REMOTE_ORIG"), 0o644); err != nil {
		t.Fatal(err)
	}
	baseTime := time.Now().Add(-1 * time.Hour).Truncate(time.Second)
	_ = os.Chtimes(remoteFile, baseTime, baseTime)

	// 上传 ConflictSkip
	if err := os.WriteFile(localFile, []byte("LOCAL_SKIP_ME"), 0o644); err != nil {
		t.Fatal(err)
	}
	it, err := tq.EnqueueUploadWithOptions(lease, localFile, "~", TransferOptions{Conflict: ConflictSkip})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(remoteFile); string(got) != "REMOTE_ORIG" {
		t.Fatalf("ConflictSkip modified remote file: %q", string(got))
	}

	// 上传 ConflictRename
	if err := os.WriteFile(localFile, []byte("LOCAL_RENAMED"), 0o644); err != nil {
		t.Fatal(err)
	}
	it, err = tq.EnqueueUploadWithOptions(lease, localFile, "~", TransferOptions{Conflict: ConflictRename})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(remoteFile); string(got) != "REMOTE_ORIG" {
		t.Fatalf("ConflictRename modified original remote file: %q", string(got))
	}
	if got, err := os.ReadFile(filepath.Join(remoteHome, "config_1.json")); err != nil || string(got) != "LOCAL_RENAMED" {
		t.Fatalf("ConflictRename did not create config_1.json: got=%q err=%v", string(got), err)
	}

	// 上传 ConflictOverwriteNewer（本地较旧应跳过）
	if err := os.WriteFile(localFile, []byte("LOCAL_OLDER"), 0o644); err != nil {
		t.Fatal(err)
	}
	olderTime := baseTime.Add(-10 * time.Minute)
	_ = os.Chtimes(localFile, olderTime, olderTime)
	it, err = tq.EnqueueUploadWithOptions(lease, localFile, "~", TransferOptions{Conflict: ConflictOverwriteNewer})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(remoteFile); string(got) != "REMOTE_ORIG" {
		t.Fatalf("ConflictOverwriteNewer overwrote with older file: %q", string(got))
	}

	// 上传 ConflictOverwriteNewer（本地较新应覆盖）
	if err := os.WriteFile(localFile, []byte("LOCAL_NEWER_WINS"), 0o644); err != nil {
		t.Fatal(err)
	}
	newerTime := baseTime.Add(10 * time.Minute)
	_ = os.Chtimes(localFile, newerTime, newerTime)
	it, err = tq.EnqueueUploadWithOptions(lease, localFile, "~", TransferOptions{Conflict: ConflictOverwriteNewer})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(remoteFile); string(got) != "LOCAL_NEWER_WINS" {
		t.Fatalf("ConflictOverwriteNewer did not update with newer file: %q", string(got))
	}

	// 下载冲突策略（skip / rename / overwrite_newer / overwrite）
	dlDir := t.TempDir()
	dlFile := filepath.Join(dlDir, "config.json")
	if err := os.WriteFile(dlFile, []byte("LOCAL_DL_KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	futureTime := time.Now().Add(2 * time.Minute).Truncate(time.Second)
	_ = os.Chtimes(dlFile, futureTime, futureTime)

	// 下载 Skip
	it, err = tq.EnqueueDownloadWithOptions(lease, "~/config.json", dlDir, 16, TransferOptions{Conflict: ConflictSkip})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(dlFile); string(got) != "LOCAL_DL_KEEP" {
		t.Fatalf("download ConflictSkip overwrote local file: %q", string(got))
	}

	// 下载 OverwriteNewer（本地较新应跳过）
	it, err = tq.EnqueueDownloadWithOptions(lease, "~/config.json", dlDir, 16, TransferOptions{Conflict: ConflictOverwriteNewer})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(dlFile); string(got) != "LOCAL_DL_KEEP" {
		t.Fatalf("download ConflictOverwriteNewer overwrote newer local file: %q", string(got))
	}

	// 下载 Rename
	it, err = tq.EnqueueDownloadWithOptions(lease, "~/config.json", dlDir, 16, TransferOptions{Conflict: ConflictRename})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, err := os.ReadFile(filepath.Join(dlDir, "config_1.json")); err != nil || string(got) != "LOCAL_NEWER_WINS" {
		t.Fatalf("download ConflictRename failed: got=%q err=%v", string(got), err)
	}

	// 下载 Overwrite
	it, err = tq.EnqueueDownloadWithOptions(lease, "~/config.json", dlDir, 16, TransferOptions{Conflict: ConflictOverwrite})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, it.ID)
	if got, _ := os.ReadFile(dlFile); string(got) != "LOCAL_NEWER_WINS" {
		t.Fatalf("download ConflictOverwrite failed: %q", string(got))
	}
}

func TestVerifyReaderPrefixMatch(t *testing.T) {
	// 1. 多分块（>64KB）完全一致
	large := bytes.Repeat([]byte("PREFIX_CHUNK_DATA_0123456789ABCD"), 5000) // 160 KB
	ok, err := verifyReaderPrefixMatch(context.Background(), bytes.NewReader(large), bytes.NewReader(large[:130000]), 130000)
	if err != nil || !ok {
		t.Fatalf("expected matching multi-chunk prefix, ok=%v err=%v", ok, err)
	}

	// 2. 首个字节就不一致（OLD vs NEW_CONTENT）
	ok, err = verifyReaderPrefixMatch(context.Background(), strings.NewReader("NEW_CONTENT"), strings.NewReader("OLD"), 3)
	if err != nil || ok {
		t.Fatalf("expected mismatch for OLD vs NEW_CONTENT, ok=%v err=%v", ok, err)
	}

	// 3. 跨 64KB 块边界后半段不一致
	mutated := append([]byte(nil), large[:130000]...)
	mutated[70000] ^= 0xff
	ok, err = verifyReaderPrefixMatch(context.Background(), bytes.NewReader(large), bytes.NewReader(mutated), 130000)
	if err != nil || ok {
		t.Fatalf("expected mismatch in second 64KB chunk, ok=%v err=%v", ok, err)
	}

	// 4. 目标流提前 EOF
	ok, err = verifyReaderPrefixMatch(context.Background(), strings.NewReader("NEW_CONTENT"), strings.NewReader("NE"), 3)
	if err != nil || ok {
		t.Fatalf("expected mismatch when dst is shorter than n, ok=%v err=%v", ok, err)
	}

	// 5. 取消上下文立即中止并返回 ctx.Err()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ok, err = verifyReaderPrefixMatch(canceledCtx, strings.NewReader("NEW_CONTENT"), strings.NewReader("NEW"), 3)
	if !errors.Is(err, context.Canceled) || ok {
		t.Fatalf("expected context.Canceled, ok=%v err=%v", ok, err)
	}
}

func TestTransferResumeUploadAndDownload(t *testing.T) {
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()

	tq := NewTransferQueue(mgr, 2)
	localDir := t.TempDir()

	// 1. 上传断点续传：暂存既有前缀后追加并原子提交，原目标在提交前保持不变。
	fullUpload := "LOCAL_PREFIX_16!" + strings.Repeat("UPLOAD_TAIL_DATA", 6)
	localSrc := filepath.Join(localDir, "resume_up.bin")
	if err := os.WriteFile(localSrc, []byte(fullUpload), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteDst := filepath.Join(remoteHome, "resume_up.bin")
	if err := os.WriteFile(remoteDst, []byte(fullUpload[:16]), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeUpStat, err := os.Stat(remoteDst)
	if err != nil {
		t.Fatal(err)
	}

	_ = os.SameFile(beforeUpStat, beforeUpStat)
	upItem, err := tq.EnqueueUploadWithOptions(lease, localSrc, "~", TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, upItem.ID)

	gotUp, err := os.ReadFile(remoteDst)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotUp) != fullUpload {
		t.Fatalf("upload resume (matching prefix) mismatch:\ngot:  %q\nwant: %q", string(gotUp), fullUpload)
	}
	afterUpStat, err := os.Stat(remoteDst)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(beforeUpStat, afterUpStat) {
		t.Fatalf("expected matching-prefix upload resume to commit a staged file")
	}

	// 2. 上传断点续传（前缀不匹配：远端为无关短文件 "OLD"，本地为 "NEW_CONTENT"）-> 必须完整覆盖，绝不拼成 "OLD_CONTENT"
	localMismatchUp := filepath.Join(localDir, "mismatch_up.txt")
	if err := os.WriteFile(localMismatchUp, []byte("NEW_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteMismatchUp := filepath.Join(remoteHome, "mismatch_up.txt")
	if err := os.WriteFile(remoteMismatchUp, []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	upMisItem, err := tq.EnqueueUploadWithOptions(lease, localMismatchUp, "~", TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, upMisItem.ID)
	if got, err := os.ReadFile(remoteMismatchUp); err != nil || string(got) != "NEW_CONTENT" {
		t.Fatalf("upload resume (mismatched prefix) corrupted file: got=%q want=%q err=%v", string(got), "NEW_CONTENT", err)
	}

	// 3. 下载断点续传（已有匹配前缀的半截目标文件）
	fullDownload := "REMOTE_HEAD_12" + strings.Repeat("DOWN_TAIL_CHUNK!", 5)
	remoteSrc := filepath.Join(remoteHome, "resume_down.bin")
	if err := os.WriteFile(remoteSrc, []byte(fullDownload), 0o644); err != nil {
		t.Fatal(err)
	}
	dlDir := t.TempDir()
	localDst := filepath.Join(dlDir, "resume_down.bin")
	if err := os.WriteFile(localDst, []byte(fullDownload[:12]), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeDownStat, err := os.Stat(localDst)
	if err != nil {
		t.Fatal(err)
	}

	downItem, err := tq.EnqueueDownloadWithOptions(lease, "~/resume_down.bin", dlDir, int64(len(fullDownload)), TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, downItem.ID)

	gotDown, err := os.ReadFile(localDst)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotDown) != fullDownload {
		t.Fatalf("download resume (matching existing dst) mismatch:\ngot:  %q\nwant: %q", string(gotDown), fullDownload)
	}
	afterDownStat, err := os.Stat(localDst)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeDownStat, afterDownStat) {
		t.Fatalf("expected matching-prefix download resume to append in-place")
	}

	// 4. 下载断点续传（已有不匹配的本地短文件 "OLD" vs 远端 "NEW_CONTENT"）-> 必须完整覆盖，绝不拼成 "OLD_CONTENT"
	remoteMismatchDown := filepath.Join(remoteHome, "mismatch_down.txt")
	if err := os.WriteFile(remoteMismatchDown, []byte("NEW_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	dlDirMis := t.TempDir()
	localMismatchDown := filepath.Join(dlDirMis, "mismatch_down.txt")
	if err := os.WriteFile(localMismatchDown, []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	downMisItem, err := tq.EnqueueDownloadWithOptions(lease, "~/mismatch_down.txt", dlDirMis, int64(len("NEW_CONTENT")), TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, downMisItem.ID)
	if got, err := os.ReadFile(localMismatchDown); err != nil || string(got) != "NEW_CONTENT" {
		t.Fatalf("download resume (mismatched existing dst) corrupted file: got=%q want=%q err=%v", string(got), "NEW_CONTENT", err)
	}

	// 5. 下载断点续传（匹配前缀的残留 .agentdeck.part 文件）
	dlDirPart := t.TempDir()
	partPath := filepath.Join(dlDirPart, "resume_down.bin.agentdeck.part")
	if err := os.WriteFile(partPath, []byte(fullDownload[:10]), 0o644); err != nil {
		t.Fatal(err)
	}
	beforePartStat, err := os.Stat(partPath)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 下 os.SameFile 惰性读取文件索引，重命名前先触发一次 SameFile 以缓存 fileId
	_ = os.SameFile(beforePartStat, beforePartStat)
	downPartItem, err := tq.EnqueueDownloadWithOptions(lease, "~/resume_down.bin", dlDirPart, int64(len(fullDownload)), TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, downPartItem.ID)

	finalPartDst := filepath.Join(dlDirPart, "resume_down.bin")
	gotPart, err := os.ReadFile(finalPartDst)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotPart) != fullDownload {
		t.Fatalf("download resume (matching .part) mismatch:\ngot:  %q\nwant: %q", string(gotPart), fullDownload)
	}
	afterPartDstStat, err := os.Stat(finalPartDst)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforePartStat, afterPartDstStat) {
		t.Fatalf("expected matching .part file to be resumed and renamed into destination")
	}
	if _, err := os.Stat(partPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .part file removed after rename, err=%v", err)
	}

	// 6. 下载断点续传（过期/不匹配的残留 .agentdeck.part："OLD" vs "NEW_CONTENT"）-> 丢弃旧分片并全新下载，绝不损坏
	dlDirStalePart := t.TempDir()
	stalePartPath := filepath.Join(dlDirStalePart, "mismatch_down.txt.agentdeck.part")
	if err := os.WriteFile(stalePartPath, []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	downStaleItem, err := tq.EnqueueDownloadWithOptions(lease, "~/mismatch_down.txt", dlDirStalePart, int64(len("NEW_CONTENT")), TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, downStaleItem.ID)

	gotStale, err := os.ReadFile(filepath.Join(dlDirStalePart, "mismatch_down.txt"))
	if err != nil || string(gotStale) != "NEW_CONTENT" {
		t.Fatalf("download resume (stale mismatched .part) corrupted file: got=%q want=%q err=%v", string(gotStale), "NEW_CONTENT", err)
	}
	if _, err := os.Stat(stalePartPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale .part file removed after fresh download, err=%v", err)
	}
}

func TestTarGzipPackAndSafeExtractRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	subDir := filepath.Join(srcDir, "nested", "deep")
	emptyDir := filepath.Join(srcDir, "empty_folder")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "root.txt"), []byte("ROOT_PAYLOAD"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "leaf.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	totalBytes, fileCount := calcLocalDirStats(srcDir)
	if fileCount != 2 || totalBytes != int64(len("ROOT_PAYLOAD")+len(`{"ok":true}`)) {
		t.Fatalf("unexpected dir stats: total=%d count=%d", totalBytes, fileCount)
	}

	var buf bytes.Buffer
	var lastDone int64
	if err := streamLocalDirToTarGzip(context.Background(), srcDir, &buf, totalBytes, func(done, total int64) {
		if done < lastDone {
			t.Errorf("progress moved backwards: %d < %d", done, lastDone)
		}
		lastDone = done
	}); err != nil {
		t.Fatalf("streamLocalDirToTarGzip failed: %v", err)
	}
	if lastDone != totalBytes {
		t.Fatalf("expected final progress %d, got %d", totalBytes, lastDone)
	}

	dstDir := t.TempDir()
	var extractDone int64
	if err := extractTarGzipSafe(context.Background(), bytes.NewReader(buf.Bytes()), dstDir, "", func(done, _ int64) {
		extractDone = done
	}); err != nil {
		t.Fatalf("extractTarGzipSafe failed: %v", err)
	}
	if extractDone != totalBytes {
		t.Fatalf("expected extracted bytes %d, got %d", totalBytes, extractDone)
	}
	if got, err := os.ReadFile(filepath.Join(dstDir, "root.txt")); err != nil || string(got) != "ROOT_PAYLOAD" {
		t.Fatalf("root.txt mismatch: %q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(dstDir, "nested", "deep", "leaf.json")); err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("leaf.json mismatch: %q err=%v", string(got), err)
	}
	if st, err := os.Stat(filepath.Join(dstDir, "empty_folder")); err != nil || !st.IsDir() {
		t.Fatalf("empty_folder not preserved: err=%v", err)
	}

	// 验证带 stripPrefix 的远端 tar -C parent base 格式解压
	prefixedArchive := buildTarGzBytes(t, []tarTestEntry{
		{Name: "proj/", Typeflag: tar.TypeDir},
		{Name: "proj/app.conf", Typeflag: tar.TypeReg, Body: "port=8080\n"},
		{Name: "proj/sub/a.txt", Typeflag: tar.TypeReg, Body: "hello"},
	})
	dstPrefixed := t.TempDir()
	if err := extractTarGzipSafe(context.Background(), bytes.NewReader(prefixedArchive), dstPrefixed, "proj", nil); err != nil {
		t.Fatalf("extract with stripPrefix failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dstPrefixed, "app.conf")); err != nil || string(got) != "port=8080\n" {
		t.Fatalf("prefixed extract mismatch: %q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(dstPrefixed, "sub", "a.txt")); err != nil || string(got) != "hello" {
		t.Fatalf("prefixed nested extract mismatch: %q err=%v", string(got), err)
	}
}

type tarTestEntry struct {
	Name     string
	Typeflag byte
	Body     string
	Linkname string
}

func buildTarGzBytes(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		tf := e.Typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.Name,
			Typeflag: tf,
			Mode:     0o644,
			Size:     int64(len(e.Body)),
			Linkname: e.Linkname,
			ModTime:  time.Now(),
		}
		if tf == tar.TypeDir {
			hdr.Mode = 0o755
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg && len(e.Body) > 0 {
			if _, err := tw.Write([]byte(e.Body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTarGzipZipSlipAndLinkEscapeBlocked(t *testing.T) {
	cases := []struct {
		name        string
		stripPrefix string
		entries     []tarTestEntry
	}{
		{
			name:    "dotdot_root",
			entries: []tarTestEntry{{Name: "../evil.txt", Typeflag: tar.TypeReg, Body: "x"}},
		},
		{
			name:    "dotdot_nested",
			entries: []tarTestEntry{{Name: "a/b/../../../evil.txt", Typeflag: tar.TypeReg, Body: "x"}},
		},
		{
			name:        "dotdot_with_strip_prefix",
			stripPrefix: "proj",
			entries:     []tarTestEntry{{Name: "proj/../../evil.txt", Typeflag: tar.TypeReg, Body: "x"}},
		},
		{
			name:    "absolute_posix",
			entries: []tarTestEntry{{Name: "/etc/passwd", Typeflag: tar.TypeReg, Body: "x"}},
		},
		{
			name:    "windows_backslash_dotdot",
			entries: []tarTestEntry{{Name: `sub\..\..\evil.txt`, Typeflag: tar.TypeReg, Body: "x"}},
		},
		{
			name:    "windows_drive_letter",
			entries: []tarTestEntry{{Name: `C:/Windows/evil.dll`, Typeflag: tar.TypeReg, Body: "x"}},
		},
		{
			name:    "symlink_escape_relative",
			entries: []tarTestEntry{{Name: "sub/link", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"}},
		},
		{
			name:    "symlink_escape_absolute",
			entries: []tarTestEntry{{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/shadow"}},
		},
		{
			name:    "hardlink_escape",
			entries: []tarTestEntry{{Name: "hl", Typeflag: tar.TypeLink, Linkname: "../outside.txt"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "extract_box")
			raw := buildTarGzBytes(t, tc.entries)
			err := extractTarGzipSafe(context.Background(), bytes.NewReader(raw), dest, tc.stripPrefix, nil)
			if err == nil {
				t.Fatalf("expected ZipSlip/escape error for case %s, got nil", tc.name)
			}
			if _, serr := os.Stat(filepath.Join(parent, "evil.txt")); serr == nil {
				t.Fatalf("escaped file created outside extraction root in case %s", tc.name)
			}
		})
	}
}

func createTestDirSymlinkOrJunction(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J %s -> %s failed: %v (%s)", linkPath, targetDir, err, string(out))
		}
		t.Cleanup(func() { _ = os.Remove(linkPath) })
		return
	}
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink %s -> %s failed: %v", linkPath, targetDir, err)
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func assertUnsafeArchivePathErr(t *testing.T, err error, contextMsg string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected unsafe archive path error, got nil", contextMsg)
	}
	var le *i18n.LocalizedError
	if !errors.As(err, &le) || le.Code != "t_err_sftp_unsafe_archive_path" {
		t.Fatalf("%s: expected t_err_sftp_unsafe_archive_path, got %v", contextMsg, err)
	}
}

func TestTarGzipExtractBlockedThroughExistingSymlinkOrJunction(t *testing.T) {
	t.Run("existing_dir_link_blocks_regular_file", func(t *testing.T) {
		outside := t.TempDir()
		dest := filepath.Join(t.TempDir(), "extract_box")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		createTestDirSymlinkOrJunction(t, filepath.Join(dest, "sub"), outside)

		raw := buildTarGzBytes(t, []tarTestEntry{
			{Name: "sub/evil.txt", Typeflag: tar.TypeReg, Body: "ESCAPED_PAYLOAD"},
		})
		err := extractTarGzipSafe(context.Background(), bytes.NewReader(raw), dest, "", nil)
		assertUnsafeArchivePathErr(t, err, "extract regular file through existing dir symlink/junction")

		if _, serr := os.Stat(filepath.Join(outside, "evil.txt")); serr == nil {
			t.Fatalf("evil.txt was written outside extraction root via dir symlink/junction")
		}
	})

	t.Run("existing_dir_link_blocks_dir_entry", func(t *testing.T) {
		outside := t.TempDir()
		dest := filepath.Join(t.TempDir(), "extract_box")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		createTestDirSymlinkOrJunction(t, filepath.Join(dest, "sub"), outside)

		raw := buildTarGzBytes(t, []tarTestEntry{
			{Name: "sub/", Typeflag: tar.TypeDir},
		})
		err := extractTarGzipSafe(context.Background(), bytes.NewReader(raw), dest, "", nil)
		assertUnsafeArchivePathErr(t, err, "extract dir entry over existing dir symlink/junction")
	})

	t.Run("existing_dir_link_blocks_hardlink_source", func(t *testing.T) {
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP_SECRET"), 0o644); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "extract_box")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		createTestDirSymlinkOrJunction(t, filepath.Join(dest, "sub"), outside)

		raw := buildTarGzBytes(t, []tarTestEntry{
			{Name: "leaked.txt", Typeflag: tar.TypeLink, Linkname: "sub/secret.txt"},
		})
		err := extractTarGzipSafe(context.Background(), bytes.NewReader(raw), dest, "", nil)
		assertUnsafeArchivePathErr(t, err, "extract hardlink whose source traverses symlink/junction")

		if _, serr := os.Stat(filepath.Join(dest, "leaked.txt")); serr == nil {
			t.Fatalf("hardlink to outside file was created via symlink/junction")
		}
	})

	t.Run("existing_file_symlink_target_blocked", func(t *testing.T) {
		outside := t.TempDir()
		victim := filepath.Join(outside, "victim.txt")
		if err := os.WriteFile(victim, []byte("ORIGINAL_OUTSIDE"), 0o644); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "extract_box")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dest, "victim.txt")); err != nil {
			t.Skipf("file symlink not supported in this environment: %v", err)
		}

		raw := buildTarGzBytes(t, []tarTestEntry{
			{Name: "victim.txt", Typeflag: tar.TypeReg, Body: "OVERWRITTEN"},
		})
		err := extractTarGzipSafe(context.Background(), bytes.NewReader(raw), dest, "", nil)
		assertUnsafeArchivePathErr(t, err, "extract regular file over existing file symlink")

		got, err := os.ReadFile(victim)
		if err != nil || string(got) != "ORIGINAL_OUTSIDE" {
			t.Fatalf("outside victim file was overwritten through file symlink: got=%q err=%v", string(got), err)
		}
	})

	t.Run("intra_archive_symlink_traversal_blocked", func(t *testing.T) {
		probeDir := t.TempDir()
		if err := os.Symlink(probeDir, filepath.Join(t.TempDir(), "probe_link")); err != nil {
			t.Skipf("symlink creation not permitted in this environment: %v", err)
		}
		dest := filepath.Join(t.TempDir(), "extract_box")
		raw := buildTarGzBytes(t, []tarTestEntry{
			{Name: "real_sub/", Typeflag: tar.TypeDir},
			{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "real_sub"},
			{Name: "alias/nested.txt", Typeflag: tar.TypeReg, Body: "THROUGH_SYMLINK"},
		})
		err := extractTarGzipSafe(context.Background(), bytes.NewReader(raw), dest, "", nil)
		assertUnsafeArchivePathErr(t, err, "extract regular file through intra-archive symlink")
	})
}

func TestPackSmallFilesGracefulFallbackToSFTP(t *testing.T) {
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()

	// 内存 SFTP 测试服务器不开放 exec 通道，模拟远端无 tar/禁用 exec 时无缝回退逐文件 SFTP
	localPackDir := filepath.Join(t.TempDir(), "many_small")
	if err := os.MkdirAll(localPackDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const fileCount = 18
	for i := 0; i < fileCount; i++ {
		name := fmt.Sprintf("f_%02d.txt", i)
		if err := os.WriteFile(filepath.Join(localPackDir, name), []byte(fmt.Sprintf("payload-%d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	tq := NewTransferQueue(mgr, 2)
	packOpts := TransferOptions{
		Conflict:       ConflictOverwrite,
		PackSmallFiles: true,
		PackThreshold:  15,
	}

	upItem, err := tq.EnqueueUploadWithOptions(lease, localPackDir, "~", packOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, upItem.ID)

	for i := 0; i < fileCount; i++ {
		got, rerr := os.ReadFile(filepath.Join(remoteHome, "many_small", fmt.Sprintf("f_%02d.txt", i)))
		if rerr != nil || string(got) != fmt.Sprintf("payload-%d", i) {
			t.Fatalf("fallback upload file %d mismatch: %q err=%v", i, string(got), rerr)
		}
	}

	// 下载同样触发打包尝试并无缝回退递归 SFTP
	dlParent := t.TempDir()
	downItem, err := tq.EnqueueDownloadWithOptions(lease, "~/many_small", dlParent, 0, packOpts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, downItem.ID)

	for i := 0; i < fileCount; i++ {
		got, rerr := os.ReadFile(filepath.Join(dlParent, "many_small", fmt.Sprintf("f_%02d.txt", i)))
		if rerr != nil || string(got) != fmt.Sprintf("payload-%d", i) {
			t.Fatalf("fallback download file %d mismatch: %q err=%v", i, string(got), rerr)
		}
	}
}

func TestComputeUnifiedDiff(t *testing.T) {
	// 1. 相同内容：无 unified 文本，但返回全部上下文行
	lines, uni := ComputeUnifiedDiff("local", "remote", "a\nb\nc\n", "a\nb\nc\n")
	if uni != "" {
		t.Fatalf("expected empty unified diff for identical text, got:\n%s", uni)
	}
	if len(lines) != 3 || lines[0].Kind != ' ' || lines[2].OldLine != 3 || lines[2].NewLine != 3 {
		t.Fatalf("unexpected identical diff lines: %+v", lines)
	}

	// 2. 空 -> 新增
	lines, uni = ComputeUnifiedDiff("a.txt", "b.txt", "", "one\ntwo\nthree\n")
	if len(lines) != 3 || !strings.Contains(uni, "@@ -0,0 +1,3 @@") {
		t.Fatalf("unexpected empty->nonempty diff: len=%d\n%s", len(lines), uni)
	}

	// 3. 删除至空
	lines, uni = ComputeUnifiedDiff("a.txt", "b.txt", "one\ntwo\n", "")
	if len(lines) != 2 || !strings.Contains(uni, "@@ -1,2 +0,0 @@") {
		t.Fatalf("unexpected nonempty->empty diff: len=%d\n%s", len(lines), uni)
	}

	// 4. 多处分散变更 + CRLF 兼容 + 完整重建不变式检验
	var oldSlice, newSlice []string
	for i := 1; i <= 25; i++ {
		line := fmt.Sprintf("line-%02d", i)
		oldSlice = append(oldSlice, line)
		switch i {
		case 3:
			newSlice = append(newSlice, "line-03-MODIFIED")
		case 4:
			// 删除第 4 行
		case 18:
			newSlice = append(newSlice, line, "inserted-after-18")
		default:
			newSlice = append(newSlice, line)
		}
	}
	oldText := strings.Join(oldSlice, "\r\n") + "\r\n"
	newText := strings.Join(newSlice, "\n") + "\n"

	diffLines, unified := ComputeUnifiedDiff("local.conf", "remote.conf", oldText, newText)
	if !strings.Contains(unified, "--- local.conf\n+++ remote.conf\n") {
		t.Fatalf("missing unified header:\n%s", unified)
	}
	if strings.Count(unified, "@@ ") != 2 {
		t.Fatalf("expected 2 separate hunks for distant edits, got:\n%s", unified)
	}

	var rebuiltOld, rebuiltNew []string
	expectedOldNo, expectedNewNo := 1, 1
	for _, dl := range diffLines {
		switch dl.Kind {
		case ' ':
			if dl.OldLine != expectedOldNo || dl.NewLine != expectedNewNo {
				t.Fatalf("line numbering drift at %+v (want %d/%d)", dl, expectedOldNo, expectedNewNo)
			}
			rebuiltOld = append(rebuiltOld, dl.Text)
			rebuiltNew = append(rebuiltNew, dl.Text)
			expectedOldNo++
			expectedNewNo++
		case '-':
			if dl.OldLine != expectedOldNo || dl.NewLine != 0 {
				t.Fatalf("delete line numbering drift at %+v", dl)
			}
			rebuiltOld = append(rebuiltOld, dl.Text)
			expectedOldNo++
		case '+':
			if dl.NewLine != expectedNewNo || dl.OldLine != 0 {
				t.Fatalf("insert line numbering drift at %+v", dl)
			}
			rebuiltNew = append(rebuiltNew, dl.Text)
			expectedNewNo++
		default:
			t.Fatalf("unexpected diff kind: %q", dl.Kind)
		}
	}
	if strings.Join(rebuiltOld, "\n") != strings.Join(oldSlice, "\n") {
		t.Fatalf("rebuilt old text mismatch")
	}
	if strings.Join(rebuiltNew, "\n") != strings.Join(newSlice, "\n") {
		t.Fatalf("rebuilt new text mismatch")
	}
}

func TestCompareDirSnapshotsAndLiveSFTP(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	localMap := map[string]dirNodeMeta{
		"only_local.txt":   {Size: 10, ModTime: base},
		"same.txt":         {Size: 20, ModTime: base.Add(400 * time.Millisecond)}, // 同秒亚秒偏移应判为 same
		"local_newer.txt":  {Size: 30, ModTime: base.Add(5 * time.Second)},
		"remote_newer.txt": {Size: 30, ModTime: base.Add(-5 * time.Second)},
		"size_diff.txt":    {Size: 100, ModTime: base},
		"shared_dir":       {IsDir: true, ModTime: base},
	}
	remoteMap := map[string]dirNodeMeta{
		"only_remote.txt":  {Size: 15, ModTime: base},
		"same.txt":         {Size: 20, ModTime: base},
		"local_newer.txt":  {Size: 30, ModTime: base},
		"remote_newer.txt": {Size: 30, ModTime: base},
		"size_diff.txt":    {Size: 200, ModTime: base},
		"shared_dir":       {IsDir: true, ModTime: base.Add(10 * time.Second)},
	}

	items := compareDirSnapshots(localMap, remoteMap)
	byPath := make(map[string]DirDiffItem, len(items))
	for _, it := range items {
		byPath[it.RelPath] = it
	}
	expected := map[string]SyncDiffKind{
		"only_local.txt":   DiffLocalOnly,
		"only_remote.txt":  DiffRemoteOnly,
		"same.txt":         DiffSame,
		"local_newer.txt":  DiffLocalNewer,
		"remote_newer.txt": DiffRemoteNewer,
		"size_diff.txt":    DiffSizeDiff,
		"shared_dir":       DiffSame,
	}
	for k, want := range expected {
		got, ok := byPath[k]
		if !ok || got.Kind != want {
			t.Fatalf("path %s: got %+v, want kind %q", k, got, want)
		}
	}

	// 端到端 SFTP CompareLocalAndRemoteDir（含 maxDepth 检验）
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()

	localRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(localRoot, "a.txt"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, "a.txt"), []byte("123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(localRoot, "a.txt"), base, base)
	_ = os.Chtimes(filepath.Join(remoteHome, "a.txt"), base, base)

	if err := os.MkdirAll(filepath.Join(localRoot, "d1", "d2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "d1", "d2", "too_deep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	liveItems, err := CompareLocalAndRemoteDir(context.Background(), mgr, lease, localRoot, "~", 2)
	if err != nil {
		t.Fatalf("CompareLocalAndRemoteDir failed: %v", err)
	}
	foundSizeDiff := false
	for _, it := range liveItems {
		if it.RelPath == "a.txt" && it.Kind == DiffSizeDiff {
			foundSizeDiff = true
		}
		if it.RelPath == "d1/d2/too_deep.txt" {
			t.Fatalf("maxDepth=2 should not descend into depth 3 file")
		}
	}
	if !foundSizeDiff {
		t.Fatalf("expected a.txt to be DiffSizeDiff, got %+v", liveItems)
	}
}

func TestShellQuoteAndSearchParsers(t *testing.T) {
	if got := shellSingleQuote("a'b $(rm -rf /)"); got != `'a'\''b $(rm -rf /)'` {
		t.Fatalf("unexpected shellSingleQuote: %q", got)
	}
	if got := shellPathExpr("~"); got != `"$HOME"` {
		t.Fatalf("unexpected shellPathExpr(~): %q", got)
	}
	if got := shellPathExpr("~/it's/dir"); got != `"$HOME/"'it'\''s/dir'` {
		t.Fatalf("unexpected shellPathExpr(~/...): %q", got)
	}
	if got := shellPathExpr("-weird.log"); got != `'./-weird.log'` {
		t.Fatalf("unexpected leading-dash protection: %q", got)
	}

	findHits := parseRemoteFindOutput("d\t/var/log/nginx\nf\t/var/log/nginx/access.log\n/var/log/plain.log\n", 10)
	if len(findHits) != 3 || !findHits[0].IsDir || findHits[0].Path != "/var/log/nginx" || findHits[1].IsDir || findHits[2].Path != "/var/log/plain.log" {
		t.Fatalf("unexpected find hits: %+v", findHits)
	}

	longCN := strings.Repeat("中文日志片段", 60)
	grepRaw := fmt.Sprintf("/app/main.go:42:  return fmt.Errorf(\"%s\")\n15:fallback single file match\n", longCN)
	grepHits := parseRemoteGrepOutput(grepRaw, "/app/single.log", 10)
	if len(grepHits) != 2 {
		t.Fatalf("expected 2 grep hits, got %+v", grepHits)
	}
	if grepHits[0].Path != "/app/main.go" || grepHits[0].Line != 42 || len(grepHits[0].Snippet) > 240 || !strings.HasSuffix(grepHits[0].Snippet, "...") {
		t.Fatalf("unexpected first grep hit: %+v", grepHits[0])
	}
	if grepHits[1].Path != "/app/single.log" || grepHits[1].Line != 15 {
		t.Fatalf("unexpected fallback grep hit: %+v", grepHits[1])
	}
}

func TestExternalEditManagerSyncConflictAndRecovery(t *testing.T) {
	// 内存态 Mock 远端文件存储，绝不拉起真实外部编辑器进程
	var remoteMu sync.Mutex
	remoteContent := []byte(`{"version":1}`)
	remoteMtime := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	var writeCount atomic.Int32
	var launchCount atomic.Int32

	em := NewExternalEditManager()
	em.baseTempDir = t.TempDir()
	em.pollInterval = 30 * time.Millisecond
	em.launchFn = func(editorCmd, localPath string) error {
		launchCount.Add(1)
		if _, err := os.Stat(localPath); err != nil {
			return err
		}
		return nil
	}
	em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
		return remoteFileOps{
			resolvePath: func(_ context.Context, rawPath string) (string, error) {
				return rawPath, nil
			},
			readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				cp := append([]byte(nil), remoteContent...)
				return cp, remoteMtime, nil
			},
			statMtime: func(_ context.Context, _ string) (time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				return remoteMtime, nil
			},
			writeFile: func(_ context.Context, _ string, content []byte) (time.Time, error) {
				remoteMu.Lock()
				defer remoteMu.Unlock()
				remoteContent = append([]byte(nil), content...)
				remoteMtime = remoteMtime.Add(2 * time.Second)
				writeCount.Add(1)
				return remoteMtime, nil
			},
		}
	}
	defer em.StopAll()

	syncCh := make(chan ExternalEditSession, 8)
	conflictCh := make(chan ExternalEditConflict, 8)

	sess, err := em.OpenForExternalEdit(
		context.Background(),
		nil,
		nil,
		"host-mock",
		"/etc/agent/settings.json",
		"code",
		func(s ExternalEditSession, syncErr error) {
			if syncErr == nil {
				syncCh <- s
			}
		},
		func(c ExternalEditConflict) {
			conflictCh <- c
		},
	)
	if err != nil {
		t.Fatalf("OpenForExternalEdit failed: %v", err)
	}
	if !strings.HasSuffix(sess.LocalPath, "settings.json") {
		t.Fatalf("expected preserved extension in temp path, got %q", sess.LocalPath)
	}
	if launchCount.Load() != 1 {
		t.Fatalf("expected 1 mock launch, got %d", launchCount.Load())
	}
	if len(em.ListSessions()) != 1 {
		t.Fatalf("expected 1 active session, got %d", len(em.ListSessions()))
	}

	// 1. 重复打开同一远端文件应复用原会话而非新建冲突协程
	reused, err := em.OpenForExternalEdit(context.Background(), nil, nil, "host-mock", "/etc/agent/settings.json", "cursor", nil, nil)
	if err != nil || reused.ID != sess.ID || len(em.ListSessions()) != 1 || launchCount.Load() != 2 {
		t.Fatalf("expected session reuse: reused=%+v count=%d launches=%d err=%v", reused, len(em.ListSessions()), launchCount.Load(), err)
	}

	// 2. 修改本地文件 -> 触发自动热同步回写
	if err := os.WriteFile(sess.LocalPath, []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case synced := <-syncCh:
		if synced.SyncCount != 1 {
			t.Fatalf("expected SyncCount=1, got %d", synced.SyncCount)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for auto hot-sync")
	}
	remoteMu.Lock()
	if string(remoteContent) != `{"version":2}` {
		remoteMu.Unlock()
		t.Fatalf("remote content not synced: %q", string(remoteContent))
	}
	remoteMu.Unlock()

	// 3. 写入相同内容（SHA256 未变）-> 不应触发额外写回
	if err := os.WriteFile(sess.LocalPath, []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(110 * time.Millisecond)
	if writeCount.Load() != 1 {
		t.Fatalf("identical content rewrite should not trigger upload, writes=%d", writeCount.Load())
	}

	// 4. 模拟远端被他人修改 -> 本地再改时必须拒绝盲覆写并触发 onConflict
	remoteMu.Lock()
	remoteContent = []byte(`{"version":"remote_other_user"}`)
	remoteMtime = remoteMtime.Add(30 * time.Second)
	expectedActualMtime := remoteMtime
	remoteMu.Unlock()

	if err := os.WriteFile(sess.LocalPath, []byte(`{"version":"local_v3"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-conflictCh:
		if c.SessionID != sess.ID || !c.ActualMtime.Equal(expectedActualMtime) {
			t.Fatalf("unexpected conflict payload: %+v", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for conflict detection")
	}
	remoteMu.Lock()
	if string(remoteContent) != `{"version":"remote_other_user"}` {
		remoteMu.Unlock()
		t.Fatalf("remote file was blindly overwritten despite conflict: %q", string(remoteContent))
	}
	remoteMu.Unlock()
	if writeCount.Load() != 1 {
		t.Fatalf("write should have been blocked on conflict, writes=%d", writeCount.Load())
	}

	// 5. 冲突后用户选择 ForcePushSession 强制覆盖远端
	if err := em.ForcePushSession(context.Background(), sess.ID); err != nil {
		t.Fatalf("ForcePushSession failed: %v", err)
	}
	select {
	case synced := <-syncCh:
		if synced.SyncCount != 2 || synced.LastErr != "" {
			t.Fatalf("unexpected state after ForcePushSession: %+v", synced)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ForcePushSession sync callback")
	}
	remoteMu.Lock()
	if string(remoteContent) != `{"version":"local_v3"}` {
		remoteMu.Unlock()
		t.Fatalf("ForcePushSession did not overwrite remote: %q", string(remoteContent))
	}
	remoteMu.Unlock()

	// 6. 再次制造远端修改后选择 PullRemoteSession 拉取远端最新版
	remoteMu.Lock()
	remoteContent = []byte(`{"version":"remote_v4_pulled"}`)
	remoteMtime = remoteMtime.Add(45 * time.Second)
	remoteMu.Unlock()

	if err := em.PullRemoteSession(context.Background(), sess.ID); err != nil {
		t.Fatalf("PullRemoteSession failed: %v", err)
	}
	select {
	case <-syncCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for PullRemoteSession callback")
	}
	localAfterPull, err := os.ReadFile(sess.LocalPath)
	if err != nil || string(localAfterPull) != `{"version":"remote_v4_pulled"}` {
		t.Fatalf("local file not updated by PullRemoteSession: %q err=%v", string(localAfterPull), err)
	}

	// 7. StopSession 停止协程并彻底清理临时目录
	tempDir := filepath.Dir(sess.LocalPath)
	em.StopSession(sess.ID)
	if len(em.ListSessions()) != 0 {
		t.Fatalf("expected 0 sessions after StopSession")
	}
	if _, err := os.Stat(tempDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp dir cleaned up after StopSession, err=%v", err)
	}

	// 8. 文件名清洗与本机编辑器探测基础验证
	if got := sanitizeExternalEditFileName(".env"); got != ".env" {
		t.Fatalf("hidden filename should be preserved: %q", got)
	}
	if got := sanitizeExternalEditFileName(`a:b*c?d.conf`); got != "a_b_c_d.conf" {
		t.Fatalf("unexpected sanitized filename: %q", got)
	}
	if got := sanitizeExternalEditFileName(".."); got != "remote_file.txt" {
		t.Fatalf("dotdot filename should fallback: %q", got)
	}
	opts := DetectAvailableExternalEditors()
	if len(opts) == 0 || opts[len(opts)-1].ID != "system" {
		t.Fatalf("DetectAvailableExternalEditors should always include system default, got %+v", opts)
	}
}

func TestExternalEditStopPreservesUnsyncedChangesAndCleansSynced(t *testing.T) {
	t.Run("synced_session_cleans_temp_dir", func(t *testing.T) {
		var remoteMu sync.Mutex
		remoteContent := []byte("v1")
		remoteMtime := time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC)

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 25 * time.Millisecond
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return append([]byte(nil), remoteContent...), remoteMtime, nil
				},
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					return remoteMtime, nil
				},
				writeFile: func(_ context.Context, _ string, data []byte) (time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					remoteContent = append([]byte(nil), data...)
					remoteMtime = remoteMtime.Add(time.Second)
					return remoteMtime, nil
				},
			}
		}

		syncCh := make(chan struct{}, 2)
		sess, err := em.OpenForExternalEdit(context.Background(), nil, nil, "h1", "/srv/synced.conf", "code", func(_ ExternalEditSession, syncErr error) {
			if syncErr == nil {
				select {
				case syncCh <- struct{}{}:
				default:
				}
			}
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sess.LocalPath, []byte("v2_synced"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-syncCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for sync")
		}

		tempDir := filepath.Dir(sess.LocalPath)
		preserved, ok := em.StopSessionPreserved(sess.ID)
		if ok || preserved != "" {
			t.Fatalf("expected no preserved path for cleanly synced session, got ok=%v path=%q", ok, preserved)
		}
		if _, err := os.Stat(tempDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected synced tempDir removed, err=%v", err)
		}
	})

	t.Run("unpolled_local_edit_preserved_on_stop_session", func(t *testing.T) {
		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 1 * time.Hour // 不触发轮询，模拟保存后立即关闭会话
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					return []byte("initial"), time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC), nil
				},
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					return time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC), nil
				},
				writeFile: func(_ context.Context, _ string, _ []byte) (time.Time, error) {
					return time.Now(), nil
				},
			}
		}

		sess, err := em.OpenForExternalEdit(context.Background(), nil, nil, "h1", "/srv/unpolled.conf", "code", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sess.LocalPath, []byte("UNPOLLED_LOCAL_WORK"), 0o600); err != nil {
			t.Fatal(err)
		}

		preserved, ok := em.StopSessionPreserved(sess.ID)
		if !ok || preserved != sess.LocalPath {
			t.Fatalf("expected unpolled edit preserved at %q, got ok=%v path=%q", sess.LocalPath, ok, preserved)
		}
		got, err := os.ReadFile(sess.LocalPath)
		if err != nil || string(got) != "UNPOLLED_LOCAL_WORK" {
			t.Fatalf("expected preserved file intact, got=%q err=%v", string(got), err)
		}
	})

	t.Run("upload_error_preserved_on_stop_session", func(t *testing.T) {
		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 25 * time.Millisecond
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
				readFile: func(_ context.Context, _ string) ([]byte, time.Time, error) {
					return []byte("initial"), time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC), nil
				},
				statMtime: func(_ context.Context, _ string) (time.Time, error) {
					return time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC), nil
				},
				writeFile: func(_ context.Context, _ string, _ []byte) (time.Time, error) {
					return time.Time{}, errors.New("simulated sftp write failure")
				},
			}
		}

		errCh := make(chan error, 4)
		sess, err := em.OpenForExternalEdit(context.Background(), nil, nil, "h1", "/srv/fail.conf", "code", func(_ ExternalEditSession, syncErr error) {
			if syncErr != nil {
				select {
				case errCh <- syncErr:
				default:
				}
			}
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sess.LocalPath, []byte("UPLOAD_FAILED_LOCAL_WORK"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for upload failure callback")
		}

		em.StopSession(sess.ID)
		got, err := os.ReadFile(sess.LocalPath)
		if err != nil || string(got) != "UPLOAD_FAILED_LOCAL_WORK" {
			t.Fatalf("StopSession destroyed local copy after upload failure: got=%q err=%v", string(got), err)
		}
	})

	t.Run("stop_all_preserves_conflict_paused_and_cleans_synced", func(t *testing.T) {
		var remoteMu sync.Mutex
		mtimeA := time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC)
		mtimeB := time.Date(2026, 7, 2, 10, 0, 0, 0, time.UTC)

		em := NewExternalEditManager()
		em.baseTempDir = t.TempDir()
		em.pollInterval = 25 * time.Millisecond
		em.launchFn = func(_, _ string) error { return nil }
		em.opsFactory = func(_ *Manager, _ *sshcore.Lease) remoteFileOps {
			return remoteFileOps{
				resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
				readFile: func(_ context.Context, p string) ([]byte, time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					if p == "/srv/clean.conf" {
						return []byte("clean"), mtimeA, nil
					}
					return []byte("conflict_init"), mtimeB, nil
				},
				statMtime: func(_ context.Context, p string) (time.Time, error) {
					remoteMu.Lock()
					defer remoteMu.Unlock()
					if p == "/srv/clean.conf" {
						return mtimeA, nil
					}
					return mtimeB, nil
				},
				writeFile: func(_ context.Context, _ string, _ []byte) (time.Time, error) {
					return time.Now(), nil
				},
			}
		}

		conflictCh := make(chan ExternalEditConflict, 2)
		sessClean, err := em.OpenForExternalEdit(context.Background(), nil, nil, "h1", "/srv/clean.conf", "code", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		sessConflict, err := em.OpenForExternalEdit(context.Background(), nil, nil, "h1", "/srv/conflict.conf", "code", nil, func(c ExternalEditConflict) {
			select {
			case conflictCh <- c:
			default:
			}
		})
		if err != nil {
			t.Fatal(err)
		}

		// 制造远端外部修改 + 本地修改 -> 触发冲突暂停
		remoteMu.Lock()
		mtimeB = mtimeB.Add(1 * time.Minute)
		remoteMu.Unlock()
		if err := os.WriteFile(sessConflict.LocalPath, []byte("CONFLICT_PAUSED_WORK"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-conflictCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conflict callback")
		}

		cleanTempDir := filepath.Dir(sessClean.LocalPath)
		preserved := em.StopAllPreserved()
		if len(preserved) != 1 || preserved[0] != sessConflict.LocalPath {
			t.Fatalf("expected only conflict session preserved (%q), got %+v", sessConflict.LocalPath, preserved)
		}
		if _, err := os.Stat(cleanTempDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected cleanly synced session tempDir removed, err=%v", err)
		}
		got, err := os.ReadFile(sessConflict.LocalPath)
		if err != nil || string(got) != "CONFLICT_PAUSED_WORK" {
			t.Fatalf("StopAll destroyed conflict-paused local copy: got=%q err=%v", string(got), err)
		}
	})
}
