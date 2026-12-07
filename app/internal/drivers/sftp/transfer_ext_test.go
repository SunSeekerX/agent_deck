package sftpdrv

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/ssh"
)

func waitTransferState(t *testing.T, tq *TransferQueue, id string, want TransferState) TransferItem {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		for _, item := range tq.Snapshot() {
			if item.ID == id {
				if item.State == want {
					return item
				}
				if item.State == StateCompleted || item.State == StateFailed || item.State == StateCanceled {
					if item.State != want {
						t.Fatalf("transfer %s reached unexpected terminal state %s (want %s), err=%q", id, item.State, want, item.Error)
					}
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting transfer %s to reach state %s", id, want)
	return TransferItem{}
}

func TestTransferQueueRetryAndAtomicUpload(t *testing.T) {
	remoteHome := t.TempDir()
	host, port, stopSrv := startTestSFTPServer(t, remoteHome, "retrypass")
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof, err := store.SaveHost(sshcore.HostProfile{
		Name:     "retry-host",
		Host:     host,
		Port:     port,
		User:     "ops",
		AuthType: sshcore.AuthPassword,
		Password: "retrypass",
		OSFamily: "ubuntu",
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := sshcore.NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	lease, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatalf("pool.Acquire failed: %v", err)
	}

	mgr := NewManager()
	defer mgr.CloseAll()
	resolvedHome, _, err := mgr.ListDir(ctx, lease, "~")
	if err != nil {
		t.Fatalf("ListDir failed: %v", err)
	}

	tq := NewTransferQueue(mgr, 2)

	// 1. 原子上传与二次覆盖校验（确保无残留 .agentdeck.upload.*.tmp）
	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "atomic_payload.txt")
	if err := os.WriteFile(localFile, []byte("payload-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	up1, err := tq.EnqueueUpload(lease, localFile, resolvedHome)
	if err != nil {
		t.Fatalf("EnqueueUpload v1 failed: %v", err)
	}
	waitTransferDone(t, tq, up1.ID)

	if err := os.WriteFile(localFile, []byte("payload-v2-atomic-replace"), 0o644); err != nil {
		t.Fatal(err)
	}
	up2, err := tq.EnqueueUpload(lease, localFile, resolvedHome)
	if err != nil {
		t.Fatalf("EnqueueUpload v2 failed: %v", err)
	}
	waitTransferDone(t, tq, up2.ID)

	gotRemote, err := os.ReadFile(filepath.Join(remoteHome, "atomic_payload.txt"))
	if err != nil || string(gotRemote) != "payload-v2-atomic-replace" {
		t.Fatalf("atomic upload content mismatch: got %q err=%v", string(gotRemote), err)
	}
	dirEntries, err := os.ReadDir(remoteHome)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range dirEntries {
		if strings.HasPrefix(de.Name(), ".agentdeck.upload.") {
			t.Fatalf("leftover temporary upload file found: %s", de.Name())
		}
	}

	// 已完成任务不可重试，未知 ID 返回错误
	if _, err := tq.Retry(up2.ID); err == nil {
		t.Fatalf("expected Retry on completed task to fail")
	}
	if _, err := tq.Retry("non-existent-id"); err == nil {
		t.Fatalf("expected Retry on unknown task to fail")
	}

	// 2. 单条 Retry：先触发下载不存在文件失败，补齐远端文件后重试成功
	downDir := t.TempDir()
	missingRemote := path.Join(resolvedHome, "retry_single.txt")
	itemSingle, err := tq.EnqueueDownload(lease, missingRemote, downDir, 0)
	if err != nil {
		t.Fatalf("EnqueueDownload failed: %v", err)
	}
	waitTransferState(t, tq, itemSingle.ID, StateFailed)

	if err := os.WriteFile(filepath.Join(remoteHome, "retry_single.txt"), []byte("RETRY_SINGLE_OK"), 0o644); err != nil {
		t.Fatal(err)
	}
	retriedItem, err := tq.Retry(itemSingle.ID)
	if err != nil {
		t.Fatalf("Retry failed: %v", err)
	}
	if retriedItem.State != StateQueued {
		t.Fatalf("expected retried state queued, got %s", retriedItem.State)
	}
	waitTransferDone(t, tq, itemSingle.ID)
	rawSingle, err := os.ReadFile(filepath.Join(downDir, "retry_single.txt"))
	if err != nil || string(rawSingle) != "RETRY_SINGLE_OK" {
		t.Fatalf("retried download mismatch: %q err=%v", string(rawSingle), err)
	}

	// 3. RetryAllFailed：批量重试两条失败任务
	failA, err := tq.EnqueueDownload(lease, path.Join(resolvedHome, "batch_a.txt"), downDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	failB, err := tq.EnqueueDownload(lease, path.Join(resolvedHome, "batch_b.txt"), downDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, tq, failA.ID, StateFailed)
	waitTransferState(t, tq, failB.ID, StateFailed)

	if err := os.WriteFile(filepath.Join(remoteHome, "batch_a.txt"), []byte("BATCH_A"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, "batch_b.txt"), []byte("BATCH_B"), 0o644); err != nil {
		t.Fatal(err)
	}

	retriedCnt := tq.RetryAllFailed()
	if retriedCnt != 2 {
		t.Fatalf("expected RetryAllFailed to retry 2 jobs, got %d", retriedCnt)
	}
	waitTransferDone(t, tq, failA.ID)
	waitTransferDone(t, tq, failB.ID)

	rawA, err := os.ReadFile(filepath.Join(downDir, "batch_a.txt"))
	if err != nil || string(rawA) != "BATCH_A" {
		t.Fatalf("batch_a mismatch: %q err=%v", string(rawA), err)
	}
	rawB, err := os.ReadFile(filepath.Join(downDir, "batch_b.txt"))
	if err != nil || string(rawB) != "BATCH_B" {
		t.Fatalf("batch_b mismatch: %q err=%v", string(rawB), err)
	}
}

func TestRemoteCompressAndExtractCmdSafety(t *testing.T) {
	// 1. 同目录含特殊字符与潜在命令注入的路径，必须被单引号安全包裹且采用 -- 终止选项解析
	cmd, err := buildRemoteCompressCmd(
		[]string{
			"/data/work/it's a file; rm -rf .txt",
			"/data/work/-leading-dash$(id).log",
		},
		"/data/out/backup `uname`.tar.gz",
		"tar.gz",
	)
	if err != nil {
		t.Fatalf("buildRemoteCompressCmd failed: %v", err)
	}
	if !strings.Contains(cmd, "tar -czf") {
		t.Fatalf("expected tar -czf in cmd: %s", cmd)
	}
	if !strings.Contains(cmd, `'it'\''s a file; rm -rf .txt'`) {
		t.Fatalf("expected single-quote escaped filename, got: %s", cmd)
	}
	if !strings.Contains(cmd, `'./-leading-dash$(id).log'`) {
		t.Fatalf("expected leading-dash guarded relative filename, got: %s", cmd)
	}
	if !strings.Contains(cmd, `'/data/out/backup `+"`uname`"+`.tar.gz'`) {
		t.Fatalf("expected single-quoted archive path, got: %s", cmd)
	}

	// 2. zip 格式与跨目录路径
	zipCmd, err := buildRemoteCompressCmd([]string{"/var/log/a.log", "/etc/nginx/nginx.conf"}, "~/out.zip", "zip")
	if err != nil {
		t.Fatalf("zip buildRemoteCompressCmd failed: %v", err)
	}
	if !strings.Contains(zipCmd, "zip -r -q") || !strings.Contains(zipCmd, `"$HOME/"'out.zip'`) {
		t.Fatalf("unexpected zip command: %s", zipCmd)
	}

	// 3. 含换行/空字节的路径应被拒绝
	if _, err := buildRemoteCompressCmd([]string{"/tmp/bad\nrm -rf /"}, "/tmp/out.tar.gz", "tar.gz"); err == nil {
		t.Fatalf("expected newline injection path to be rejected")
	}
	if _, err := buildRemoteCompressCmd(nil, "/tmp/out.tar.gz", "tar.gz"); err == nil {
		t.Fatalf("expected empty source paths to fail")
	}

	// 4. RemoteExtract 按后缀分发与非法后缀拦截
	cases := []struct {
		arc  string
		want string
	}{
		{"/srv/release.tar.gz", "tar -xzf"},
		{"/srv/release.tgz", "tar -xzf"},
		{"/srv/release.tar.bz2", "tar -xjf"},
		{"/srv/release.tar.xz", "tar -xJf"},
		{"/srv/release.tar", "tar -xf"},
		{"/srv/release.zip", "unzip -o"},
	}
	for _, tc := range cases {
		extCmd, err := buildRemoteExtractCmd(tc.arc, "/srv/unpack dir")
		if err != nil {
			t.Fatalf("buildRemoteExtractCmd(%s) failed: %v", tc.arc, err)
		}
		if !strings.Contains(extCmd, tc.want) || !strings.Contains(extCmd, "'/srv/unpack dir'") {
			t.Fatalf("unexpected extract cmd for %s: %s", tc.arc, extCmd)
		}
	}
	if _, err := buildRemoteExtractCmd("/srv/unknown.7z", "/srv/out"); err == nil {
		t.Fatalf("expected unsupported .7z extension to fail")
	}
	if _, err := buildRemoteExtractCmd("/srv/bad\x00.zip", "/srv/out"); err == nil {
		t.Fatalf("expected NUL byte in archive path to fail")
	}
}

func TestRemoteSearchResultParsing(t *testing.T) {
	findRaw := strings.Join([]string{
		"d\t/home/deploy/projects/api",
		"f\t/home/deploy/projects/api/main.go",
		"f\t/home/deploy/projects/api/config.yaml",
		"",
	}, "\n")
	findHits := parseRemoteFindOutput(findRaw, 2)
	if len(findHits) != 2 {
		t.Fatalf("expected 2 find hits (truncated), got %d", len(findHits))
	}
	if !findHits[0].IsDir || findHits[0].Path != "/home/deploy/projects/api" {
		t.Fatalf("unexpected first find hit: %+v", findHits[0])
	}
	if findHits[1].IsDir || findHits[1].Path != "/home/deploy/projects/api/main.go" {
		t.Fatalf("unexpected second find hit: %+v", findHits[1])
	}

	grepRaw := strings.Join([]string{
		"/home/deploy/app.yaml:12:base_url: http://127.0.0.1:18787/proxy",
		"/home/deploy/app.yaml:45:  model: claude-sonnet-4-5",
		"malformed-line-without-colon",
	}, "\n")
	grepHits := parseRemoteGrepOutput(grepRaw, "/home/deploy", 10)
	if len(grepHits) != 2 {
		t.Fatalf("expected 2 grep hits, got %d", len(grepHits))
	}
	if grepHits[0].Path != "/home/deploy/app.yaml" || grepHits[0].Line != 12 || !strings.Contains(grepHits[0].Snippet, "18787") {
		t.Fatalf("unexpected grep hit[0]: %+v", grepHits[0])
	}
}

func TestCopyRemoteToRemoteStreaming(t *testing.T) {
	remoteA := t.TempDir()
	remoteB := t.TempDir()

	// 准备 A 机单文件与嵌套目录
	if err := os.WriteFile(filepath.Join(remoteA, "model.bin"), []byte(strings.Repeat("H100_WEIGHTS_", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedDir := filepath.Join(remoteA, "bundle", "sub")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteA, "bundle", "README.md"), []byte("# Bundle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "config.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	hostA, portA, stopA := startTestSFTPServer(t, remoteA, "passA")
	defer stopA()
	hostB, portB, stopB := startTestSFTPServer(t, remoteB, "passB")
	defer stopB()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	profA, err := store.SaveHost(sshcore.HostProfile{
		Name: "host-a", Host: hostA, Port: portA, User: "dev", AuthType: sshcore.AuthPassword, Password: "passA",
	})
	if err != nil {
		t.Fatal(err)
	}
	profB, err := store.SaveHost(sshcore.HostProfile{
		Name: "host-b", Host: hostB, Port: portB, User: "dev", AuthType: sshcore.AuthPassword, Password: "passB",
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	leaseA, err := pool.Acquire(ctx, profA)
	if err != nil {
		t.Fatal(err)
	}
	leaseB, err := pool.Acquire(ctx, profB)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	defer mgr.CloseAll()

	homeA, _, err := mgr.ListDir(ctx, leaseA, "~")
	if err != nil {
		t.Fatal(err)
	}
	homeB, _, err := mgr.ListDir(ctx, leaseB, "~")
	if err != nil {
		t.Fatal(err)
	}

	// 1. 单文件流式跨机透传 + 进度回调校验
	var lastDone, lastTotal int64
	err = CopyRemoteToRemote(ctx, mgr, leaseA, path.Join(homeA, "model.bin"), leaseB, path.Join(homeB, "model_copied.bin"), func(done, total int64) {
		lastDone = done
		lastTotal = total
	})
	if err != nil {
		t.Fatalf("CopyRemoteToRemote file failed: %v", err)
	}
	wantPayload := strings.Repeat("H100_WEIGHTS_", 4096)
	if lastTotal != int64(len(wantPayload)) || lastDone != lastTotal {
		t.Fatalf("progress mismatch: done=%d total=%d want=%d", lastDone, lastTotal, len(wantPayload))
	}
	gotCopied, err := os.ReadFile(filepath.Join(remoteB, "model_copied.bin"))
	if err != nil || string(gotCopied) != wantPayload {
		t.Fatalf("remote-to-remote copied file mismatch: len=%d err=%v", len(gotCopied), err)
	}

	// 2. 递归目录流式跨机透传（通过 TransferQueue.EnqueueRemoteCopy 验证队列集成）
	tq := NewTransferQueue(mgr, 2)
	rcItem, err := tq.EnqueueRemoteCopy(leaseA, leaseB, path.Join(homeA, "bundle"), homeB, 0)
	if err != nil {
		t.Fatalf("EnqueueRemoteCopy failed: %v", err)
	}
	waitTransferDone(t, tq, rcItem.ID)

	gotNested, err := os.ReadFile(filepath.Join(remoteB, "bundle", "sub", "config.json"))
	if err != nil || string(gotNested) != `{"ok":true}` {
		t.Fatalf("nested remote-to-remote file mismatch: %q err=%v", string(gotNested), err)
	}
}

func TestCopyRemoteToRemoteHonorsTransferOptions(t *testing.T) {
	remoteA := t.TempDir()
	remoteB := t.TempDir()

	hostA, portA, stopA := startTestSFTPServer(t, remoteA, "passA")
	defer stopA()
	hostB, portB, stopB := startTestSFTPServer(t, remoteB, "passB")
	defer stopB()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	profA, err := store.SaveHost(sshcore.HostProfile{
		Name: "host-a", Host: hostA, Port: portA, User: "dev", AuthType: sshcore.AuthPassword, Password: "passA",
	})
	if err != nil {
		t.Fatal(err)
	}
	profB, err := store.SaveHost(sshcore.HostProfile{
		Name: "host-b", Host: hostB, Port: portB, User: "dev", AuthType: sshcore.AuthPassword, Password: "passB",
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	leaseA, err := pool.Acquire(ctx, profA)
	if err != nil {
		t.Fatal(err)
	}
	leaseB, err := pool.Acquire(ctx, profB)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	defer mgr.CloseAll()

	homeA, _, err := mgr.ListDir(ctx, leaseA, "~")
	if err != nil {
		t.Fatal(err)
	}
	homeB, _, err := mgr.ListDir(ctx, leaseB, "~")
	if err != nil {
		t.Fatal(err)
	}

	tq := NewTransferQueue(mgr, 2)
	baseTime := time.Now().Add(-1 * time.Hour).Truncate(time.Second)

	// 准备单文件测试源与目标
	srcCfg := filepath.Join(remoteA, "cfg.txt")
	dstCfg := filepath.Join(remoteB, "cfg.txt")
	if err := os.WriteFile(srcCfg, []byte("SRC_V2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstCfg, []byte("DST_ORIG"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(dstCfg, baseTime, baseTime)
	_ = os.Chtimes(srcCfg, baseTime.Add(5*time.Minute), baseTime.Add(5*time.Minute))

	// 1. ConflictSkip：目标已存在时跳过，保持原内容不变
	itSkip, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "cfg.txt"), homeB, 6, TransferOptions{Conflict: ConflictSkip})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, itSkip.ID)
	if got, _ := os.ReadFile(dstCfg); string(got) != "DST_ORIG" {
		t.Fatalf("remote copy ConflictSkip modified dst: %q", string(got))
	}

	// 2. ConflictRename：目标已存在时自动重命名为 cfg_1.txt，不覆盖原文件且更新任务目标名
	itRename, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "cfg.txt"), homeB, 6, TransferOptions{Conflict: ConflictRename})
	if err != nil {
		t.Fatal(err)
	}
	doneRename := waitTransferState(t, tq, itRename.ID, StateCompleted)
	if got, _ := os.ReadFile(dstCfg); string(got) != "DST_ORIG" {
		t.Fatalf("remote copy ConflictRename modified original dst: %q", string(got))
	}
	if got, err := os.ReadFile(filepath.Join(remoteB, "cfg_1.txt")); err != nil || string(got) != "SRC_V2" {
		t.Fatalf("remote copy ConflictRename did not create cfg_1.txt: got=%q err=%v", string(got), err)
	}
	if doneRename.FileName != "cfg_1.txt" || !strings.HasSuffix(doneRename.RemotePath, "/cfg_1.txt") {
		t.Fatalf("expected TransferItem updated to renamed target, got file=%q path=%q", doneRename.FileName, doneRename.RemotePath)
	}

	// 3. ConflictOverwriteNewer：源较旧应跳过，源较新应覆盖
	olderTime := baseTime.Add(-15 * time.Minute)
	if err := os.WriteFile(srcCfg, []byte("SRC_OLDER"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(srcCfg, olderTime, olderTime)
	itNewerSkip, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "cfg.txt"), homeB, 9, TransferOptions{Conflict: ConflictOverwriteNewer})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, itNewerSkip.ID)
	if got, _ := os.ReadFile(dstCfg); string(got) != "DST_ORIG" {
		t.Fatalf("remote copy ConflictOverwriteNewer overwrote with older src: %q", string(got))
	}

	newerTime := baseTime.Add(15 * time.Minute)
	if err := os.WriteFile(srcCfg, []byte("SRC_NEWER_WINS"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(srcCfg, newerTime, newerTime)
	itNewerWin, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "cfg.txt"), homeB, 14, TransferOptions{Conflict: ConflictOverwriteNewer})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, itNewerWin.ID)
	if got, _ := os.ReadFile(dstCfg); string(got) != "SRC_NEWER_WINS" {
		t.Fatalf("remote copy ConflictOverwriteNewer failed to overwrite with newer src: %q", string(got))
	}

	// 4. ConflictOverwrite：即使源更旧也强制覆盖
	if err := os.WriteFile(srcCfg, []byte("SRC_FORCE_OVERWRITE"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(srcCfg, olderTime, olderTime)
	itOverwrite, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "cfg.txt"), homeB, 19, TransferOptions{Conflict: ConflictOverwrite})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, itOverwrite.ID)
	if got, _ := os.ReadFile(dstCfg); string(got) != "SRC_FORCE_OVERWRITE" {
		t.Fatalf("remote copy ConflictOverwrite failed: %q", string(got))
	}

	// 5. Resume（匹配前缀暂存后续传并原子提交；不匹配时安全全量替换）
	fullResume := "MATCH_PREFIX_16!" + strings.Repeat("REMOTE_RESUME_TAIL_", 8)
	if err := os.WriteFile(filepath.Join(remoteA, "res.bin"), []byte(fullResume), 0o644); err != nil {
		t.Fatal(err)
	}
	dstResPath := filepath.Join(remoteB, "res.bin")
	if err := os.WriteFile(dstResPath, []byte(fullResume[:16]), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeResStat, err := os.Stat(dstResPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.SameFile(beforeResStat, beforeResStat)
	itResMatch, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "res.bin"), homeB, int64(len(fullResume)), TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, itResMatch.ID)
	if got, _ := os.ReadFile(dstResPath); string(got) != fullResume {
		t.Fatalf("remote copy Resume (matching prefix) mismatch: %q", string(got))
	}
	afterResStat, err := os.Stat(dstResPath)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(beforeResStat, afterResStat) {
		t.Fatalf("expected remote copy matching-prefix Resume to commit a staged file")
	}

	if err := os.WriteFile(filepath.Join(remoteA, "mis.bin"), []byte("NEW_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstMisPath := filepath.Join(remoteB, "mis.bin")
	if err := os.WriteFile(dstMisPath, []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	itResMis, err := tq.EnqueueRemoteCopyWithOptions(leaseA, leaseB, path.Join(homeA, "mis.bin"), homeB, int64(len("NEW_CONTENT")), TransferOptions{
		Conflict: ConflictOverwrite,
		Resume:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, itResMis.ID)
	if got, _ := os.ReadFile(dstMisPath); string(got) != "NEW_CONTENT" {
		t.Fatalf("remote copy Resume (mismatched prefix) corrupted file: got=%q want=%q", string(got), "NEW_CONTENT")
	}

	// 6. 目录树拷贝同样遵守 ConflictSkip / ConflictRename / ConflictOverwriteNewer / ConflictOverwrite
	srcTree := filepath.Join(remoteA, "tree")
	dstTree := filepath.Join(remoteB, "tree")
	if err := os.MkdirAll(filepath.Join(srcTree, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dstTree, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "keep.txt"), []byte("NEW_KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "sub", "deep.txt"), []byte("NEW_DEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstTree, "keep.txt"), []byte("OLD_KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstTree, "sub", "deep.txt"), []byte("OLD_DEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(dstTree, "keep.txt"), baseTime, baseTime)
	_ = os.Chtimes(filepath.Join(dstTree, "sub", "deep.txt"), baseTime, baseTime)
	_ = os.Chtimes(filepath.Join(srcTree, "keep.txt"), newerTime, newerTime)
	_ = os.Chtimes(filepath.Join(srcTree, "sub", "deep.txt"), olderTime, olderTime)

	if err := CopyRemoteToRemoteWithOptions(ctx, mgr, leaseA, path.Join(homeA, "tree"), leaseB, path.Join(homeB, "tree"), TransferOptions{Conflict: ConflictSkip}, nil); err != nil {
		t.Fatalf("dir remote copy ConflictSkip failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dstTree, "keep.txt")); string(got) != "OLD_KEEP" {
		t.Fatalf("dir ConflictSkip overwrote keep.txt: %q", string(got))
	}

	if err := CopyRemoteToRemoteWithOptions(ctx, mgr, leaseA, path.Join(homeA, "tree"), leaseB, path.Join(homeB, "tree"), TransferOptions{Conflict: ConflictRename}, nil); err != nil {
		t.Fatalf("dir remote copy ConflictRename failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dstTree, "keep_1.txt")); err != nil || string(got) != "NEW_KEEP" {
		t.Fatalf("dir ConflictRename did not create keep_1.txt: got=%q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(dstTree, "sub", "deep_1.txt")); err != nil || string(got) != "NEW_DEEP" {
		t.Fatalf("dir ConflictRename did not create sub/deep_1.txt: got=%q err=%v", string(got), err)
	}

	if err := CopyRemoteToRemoteWithOptions(ctx, mgr, leaseA, path.Join(homeA, "tree"), leaseB, path.Join(homeB, "tree"), TransferOptions{Conflict: ConflictOverwriteNewer}, nil); err != nil {
		t.Fatalf("dir remote copy ConflictOverwriteNewer failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dstTree, "keep.txt")); string(got) != "NEW_KEEP" {
		t.Fatalf("dir ConflictOverwriteNewer did not update newer keep.txt: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(dstTree, "sub", "deep.txt")); string(got) != "OLD_DEEP" {
		t.Fatalf("dir ConflictOverwriteNewer overwrote newer dst deep.txt: %q", string(got))
	}

	if err := CopyRemoteToRemoteWithOptions(ctx, mgr, leaseA, path.Join(homeA, "tree"), leaseB, path.Join(homeB, "tree"), TransferOptions{Conflict: ConflictOverwrite}, nil); err != nil {
		t.Fatalf("dir remote copy ConflictOverwrite failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dstTree, "sub", "deep.txt")); string(got) != "NEW_DEEP" {
		t.Fatalf("dir ConflictOverwrite did not update deep.txt: %q", string(got))
	}
}

func TestRemoteMCPAndSessionsBatchDiscovery(t *testing.T) {
	// 1. 纯函数批处理会话输出解析
	batchRaw := strings.Join([]string{
		"__SESS_OK__",
		`claude	/home/deploy/.claude/projects/agent-deck/sess-001.jsonl	2048	1764800100	{"type":"user","sessionId":"sess-001","cwd":"/home/deploy/agent_deck","model":"claude-sonnet-4-5","message":{"role":"user","content":"Implement dual-pane SFTP manager"}}`,
		`codex	/home/deploy/.codex/sessions/2026/12/04/rollout-99.jsonl	4096	1764800500	{"type":"session_meta","payload":{"id":"codex-99","cwd":"/home/deploy/vllm","model":"gpt-5.4","summary":"Tune vLLM tensor parallel"}}`,
	}, "\n")

	metas := parseRemoteSessionsBatchOutput(batchRaw, "ssh-gpu-01", "SSH · prod-gpu-01")
	if len(metas) != 2 {
		t.Fatalf("expected 2 parsed remote sessions, got %d", len(metas))
	}
	// 按 LastActiveAt 降序：codex-99 更新在前
	if metas[0].AgentID != "codex" || metas[0].SessionID != "codex-99" || metas[0].EnvID != "ssh:ssh-gpu-01" {
		t.Fatalf("unexpected first session meta: %+v", metas[0])
	}
	if metas[0].SourcePath != "ssh://ssh-gpu-01/home/deploy/.codex/sessions/2026/12/04/rollout-99.jsonl" {
		t.Fatalf("unexpected source URI: %s", metas[0].SourcePath)
	}
	if metas[0].SourceMtime != 1764800500*1000 || metas[0].SourceSize != 4096 {
		t.Fatalf("unexpected size/mtime: size=%d mtime=%d", metas[0].SourceSize, metas[0].SourceMtime)
	}
	if metas[1].AgentID != "claude" || metas[1].EnvID != "ssh:ssh-gpu-01" || !strings.Contains(metas[1].Summary, "dual-pane SFTP") {
		t.Fatalf("unexpected second session meta: %+v", metas[1])
	}
	if !strings.Contains(metas[1].ResumeCommand, "claude --resume") {
		t.Fatalf("expected safe claude resume command, got %q", metas[1].ResumeCommand)
	}

	// 2. 纯函数远端 MCP JSON / TOML 解析
	env := envscan.Environment{ID: "ssh:ssh-gpu-01", Label: "SSH · prod-gpu-01"}
	claudeMCP := parseRemoteMCPJSON("claude", "ssh://ssh-gpu-01/home/deploy/.claude.json", env, `{
		"mcpServers": {
			"filesystem": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/data"]},
			"context7": {"type": "http", "url": "https://mcp.context7.com/mcp"}
		}
	}`)
	if len(claudeMCP) != 2 || claudeMCP[0].Name != "context7" || claudeMCP[0].Transport != "http" {
		t.Fatalf("unexpected claude MCP parse: %+v", claudeMCP)
	}

	codexMCP := parseRemoteCodexMCPTOML("ssh://ssh-gpu-01/home/deploy/.codex/config.toml", env, `
model = "gpt-5.4"

[mcp_servers.github]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-github"]
enabled = true
`)
	if len(codexMCP) != 1 || codexMCP[0].Name != "github" || codexMCP[0].Command != "npx" || codexMCP[0].Disabled {
		t.Fatalf("unexpected codex MCP parse: %+v", codexMCP)
	}

	// 3. 端到端 DiscoverRemoteHost（通过 SFTP 路径发现远端 MCP 与 JSONL 会话）
	remoteHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteHome, ".claude.json"), []byte(`{"mcpServers":{"fs":{"command":"npx","args":["-y","mcp-fs"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(remoteHome, ".codex", "sessions", "2026"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, ".codex", "config.toml"), []byte("model = \"gpt-5.4\"\n[mcp_servers.pg]\ncommand = \"uvx\"\nargs = [\"mcp-pg\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(remoteHome, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, ".gemini", "settings.json"), []byte(`{"mcpServers":{"docs":{"url":"https://docs.example.com/mcp"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(remoteHome, ".claude", "projects", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, ".claude", "projects", "demo", "c1.jsonl"), []byte(`{"type":"user","sessionId":"c1","cwd":"/srv/demo","message":{"content":"Hello remote claude"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, ".codex", "sessions", "2026", "x1.jsonl"), []byte(`{"type":"session_meta","payload":{"id":"x1","cwd":"/srv/demo","summary":"Hello remote codex"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	host, port, stopSrv := startTestSFTPServer(t, remoteHome, "discpass")
	defer stopSrv()

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prof, err := store.SaveHost(sshcore.HostProfile{
		Name: "disc-host", Host: host, Port: port, User: "dev", AuthType: sshcore.AuthPassword, Password: "discpass",
	})
	if err != nil {
		t.Fatal(err)
	}
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	defer mgr.CloseAll()
	resolvedHome, _, err := mgr.ListDir(ctx, lease, "~")
	if err != nil {
		t.Fatal(err)
	}

	disc, err := mgr.DiscoverRemoteHost(ctx, lease, &sshcore.RemoteStats{HomeDir: resolvedHome, OSFamily: "ubuntu"})
	if err != nil {
		t.Fatalf("DiscoverRemoteHost failed: %v", err)
	}
	if len(disc.MCPServers) != 3 {
		t.Fatalf("expected 3 remote MCP servers (claude+codex+gemini), got %d: %+v", len(disc.MCPServers), disc.MCPServers)
	}
	if len(disc.Sessions) != 2 {
		t.Fatalf("expected 2 remote sessions, got %d: %+v", len(disc.Sessions), disc.Sessions)
	}
	for _, sm := range disc.Sessions {
		if sm.EnvID != "ssh:"+prof.ID {
			t.Fatalf("expected EnvID ssh:%s, got %s", prof.ID, sm.EnvID)
		}
	}
}

type mockRemoteReplacer struct {
	files               map[string]string
	failPosixRename     bool
	failDirectOverwrite bool
	failBackupRename    bool
	failSecondRename    bool
	failRollbackRename  bool
	failAllRenames      bool
	removed             []string
}

func (m *mockRemoteReplacer) PosixRename(oldname, newname string) error {
	if m.failPosixRename {
		return errors.New("posix-rename unsupported")
	}
	val, ok := m.files[oldname]
	if !ok {
		return os.ErrNotExist
	}
	m.files[newname] = val
	delete(m.files, oldname)
	return nil
}

func (m *mockRemoteReplacer) Rename(oldname, newname string) error {
	if m.failAllRenames {
		return errors.New("rename denied")
	}
	val, ok := m.files[oldname]
	if !ok {
		return os.ErrNotExist
	}
	_, dstExists := m.files[newname]
	if dstExists && m.failDirectOverwrite {
		return errors.New("target already exists")
	}
	if strings.Contains(path.Base(newname), ".agentdeck.bak.") && m.failBackupRename {
		return errors.New("backup rename failed")
	}
	if strings.Contains(path.Base(oldname), ".agentdeck.bak.") && m.failRollbackRename {
		return errors.New("rollback rename failed")
	}
	if strings.Contains(path.Base(oldname), ".agentdeck.upload.") && !dstExists && m.failSecondRename {
		return errors.New("staged rename into target failed")
	}
	m.files[newname] = val
	delete(m.files, oldname)
	return nil
}

func (m *mockRemoteReplacer) Remove(p string) error {
	m.removed = append(m.removed, p)
	delete(m.files, p)
	return nil
}

func TestSafeReplaceRemoteFileBackupAndRollback(t *testing.T) {
	const (
		dstPath = "/srv/app/config.yaml"
		tmpPath = "/srv/app/.agentdeck.upload.deadbeef.tmp"
	)

	t.Run("posix_rename_succeeds", func(t *testing.T) {
		mock := &mockRemoteReplacer{
			files: map[string]string{
				dstPath: "OLD_V1",
				tmpPath: "NEW_V2",
			},
		}
		if err := safeReplaceRemoteFile(mock, tmpPath, dstPath, true); err != nil {
			t.Fatalf("safeReplaceRemoteFile failed: %v", err)
		}
		if got := mock.files[dstPath]; got != "NEW_V2" {
			t.Fatalf("dst content = %q, want NEW_V2", got)
		}
		if _, ok := mock.files[tmpPath]; ok {
			t.Fatalf("expected tmpPath removed after PosixRename")
		}
	})

	t.Run("fallback_backup_swap_succeeds_and_cleans_backup", func(t *testing.T) {
		mock := &mockRemoteReplacer{
			files: map[string]string{
				dstPath: "OLD_V1",
				tmpPath: "NEW_V2",
			},
			failPosixRename:     true,
			failDirectOverwrite: true,
		}
		if err := safeReplaceRemoteFile(mock, tmpPath, dstPath, true); err != nil {
			t.Fatalf("safeReplaceRemoteFile backup swap failed: %v", err)
		}
		if got := mock.files[dstPath]; got != "NEW_V2" {
			t.Fatalf("dst content = %q, want NEW_V2", got)
		}
		if len(mock.files) != 1 {
			t.Fatalf("expected only dstPath remaining (no leftover tmp/bak), got %+v", mock.files)
		}
	})

	t.Run("second_rename_fails_rolls_back_old_file_intact", func(t *testing.T) {
		mock := &mockRemoteReplacer{
			files: map[string]string{
				dstPath: "ORIGINAL_CRITICAL_DATA",
				tmpPath: "NEW_V2",
			},
			failPosixRename:     true,
			failDirectOverwrite: true,
			failSecondRename:    true,
		}
		err := safeReplaceRemoteFile(mock, tmpPath, dstPath, true)
		if err == nil {
			t.Fatal("expected error when staged rename fails")
		}
		if got := mock.files[dstPath]; got != "ORIGINAL_CRITICAL_DATA" {
			t.Fatalf("expected original file restored intact on rollback, got %q (files=%+v)", got, mock.files)
		}
		if _, ok := mock.files[tmpPath]; ok {
			t.Fatalf("expected tmpPath cleaned up after successful rollback")
		}
		for k := range mock.files {
			if strings.Contains(k, ".agentdeck.bak.") {
				t.Fatalf("unexpected leftover backup file after rollback: %s", k)
			}
		}
	})

	t.Run("rollback_also_fails_preserves_both_backup_and_staged_files", func(t *testing.T) {
		mock := &mockRemoteReplacer{
			files: map[string]string{
				dstPath: "ORIGINAL_CRITICAL_DATA",
				tmpPath: "NEW_V2",
			},
			failPosixRename:     true,
			failDirectOverwrite: true,
			failSecondRename:    true,
			failRollbackRename:  true,
		}
		err := safeReplaceRemoteFile(mock, tmpPath, dstPath, true)
		if err == nil {
			t.Fatal("expected error when both replace and rollback fail")
		}
		if len(mock.removed) != 0 {
			t.Fatalf("must NOT delete backup or staged file when rollback fails, removed=%+v", mock.removed)
		}
		if got := mock.files[tmpPath]; got != "NEW_V2" {
			t.Fatalf("expected staged file preserved, got %q", got)
		}
		var bakKey string
		for k, v := range mock.files {
			if strings.Contains(k, ".agentdeck.bak.") && v == "ORIGINAL_CRITICAL_DATA" {
				bakKey = k
			}
		}
		if bakKey == "" {
			t.Fatalf("expected backup file with original content preserved, files=%+v", mock.files)
		}
		errStr := err.Error()
		if !strings.Contains(errStr, bakKey) || !strings.Contains(errStr, tmpPath) {
			t.Fatalf("expected error to report both backup (%s) and staged (%s) paths, got: %s", bakKey, tmpPath, errStr)
		}
	})

	t.Run("backup_rename_fails_preserves_dst_and_cleans_tmp", func(t *testing.T) {
		mock := &mockRemoteReplacer{
			files: map[string]string{
				dstPath: "ORIGINAL_UNTOUCHED",
				tmpPath: "NEW_V2",
			},
			failPosixRename:     true,
			failDirectOverwrite: true,
			failBackupRename:    true,
		}
		if err := safeReplaceRemoteFile(mock, tmpPath, dstPath, true); err == nil {
			t.Fatal("expected error when backup rename fails")
		}
		if got := mock.files[dstPath]; got != "ORIGINAL_UNTOUCHED" {
			t.Fatalf("expected dstPath untouched, got %q", got)
		}
		if _, ok := mock.files[tmpPath]; ok {
			t.Fatalf("expected tmpPath cleaned up when backup rename fails")
		}
	})

	t.Run("nonexistent_dst_rename_fails_cleans_tmp", func(t *testing.T) {
		mock := &mockRemoteReplacer{
			files: map[string]string{
				tmpPath: "NEW_V1",
			},
			failPosixRename: true,
			failAllRenames:  true,
		}
		if err := safeReplaceRemoteFile(mock, tmpPath, dstPath, false); err == nil {
			t.Fatal("expected error when rename fails for new target")
		}
		if _, ok := mock.files[tmpPath]; ok {
			t.Fatalf("expected tmpPath cleaned up when dst did not exist")
		}
	})
}
