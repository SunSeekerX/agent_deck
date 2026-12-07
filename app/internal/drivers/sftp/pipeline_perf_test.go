package sftpdrv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestComputeLocalPrefixSHA256AndRemoteFallback(t *testing.T) {
	payload := bytes.Repeat([]byte("AGENTDECK_PREFIX_RESUME_HASH_0123456789!"), 4000) // ~160 KB
	offset := int64(98765)
	wantSum := sha256.Sum256(payload[:offset])
	wantHex := hex.EncodeToString(wantSum[:])

	gotHex, err := ComputeLocalPrefixSHA256(context.Background(), bytes.NewReader(payload), offset)
	if err != nil || gotHex != wantHex {
		t.Fatalf("ComputeLocalPrefixSHA256 = (%q, %v), want %q", gotHex, err, wantHex)
	}
	zeroHex, err := ComputeLocalPrefixSHA256(context.Background(), bytes.NewReader(payload), 0)
	if err != nil || zeroHex != emptySHA256Hex {
		t.Fatalf("ComputeLocalPrefixSHA256(0) = (%q, %v)", zeroHex, err)
	}

	// 含换行/NUL 路径拒绝远端 exec，平滑返回 available=false
	if _, avail, err := ComputeRemotePrefixSHA256(context.Background(), nil, "/tmp/a\nb", 10); err != nil || avail {
		t.Fatalf("expected newline path to fallback smoothly, got avail=%v err=%v", avail, err)
	}

	// 纯 SFTP 测试服务器拒绝 exec 时，ComputeRemotePrefixSHA256 返回 available=false 以触发平滑回退
	remoteHome, lease, _, cleanup := setupTestSFTPFixture(t)
	defer cleanup()
	if err := os.WriteFile(filepath.Join(remoteHome, "pref.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	_, avail, err := ComputeRemotePrefixSHA256(context.Background(), lease, filepath.ToSlash(filepath.Join(remoteHome, "pref.bin")), offset)
	if err != nil || avail {
		t.Fatalf("expected non-exec test server to return available=false, got avail=%v err=%v", avail, err)
	}
}

func TestParseFindSnapshotOutputAndConcurrentFallback(t *testing.T) {
	// 1. NUL-delimited GNU find 输出解析（含空格、引号、换行文件名）
	raw := strings.Join([]string{
		"__FIND_OK__",
		"d", "4096", "1764800100.5", "sub dir",
		"f", "1024", "1764800200.0", "sub dir/it's a\nfile.log",
		"l", "12", "1764800300", "link_item",
		"",
	}, "\x00")
	parsed, ok := parseFindSnapshotOutput([]byte(raw))
	if !ok || len(parsed) != 3 {
		t.Fatalf("parseFindSnapshotOutput failed: ok=%v len=%d map=%+v", ok, len(parsed), parsed)
	}
	if !parsed["sub dir"].IsDir || parsed["sub dir"].Size != 0 {
		t.Fatalf("unexpected dir entry: %+v", parsed["sub dir"])
	}
	fMeta := parsed["sub dir/it's a\nfile.log"]
	if fMeta.IsDir || fMeta.Size != 1024 || fMeta.ModTime.Unix() != 1764800200 {
		t.Fatalf("unexpected file entry: %+v", fMeta)
	}

	// 截断或无标记输入必须返回 ok=false 触发并发 SFTP 回退
	if _, ok := parseFindSnapshotOutput([]byte("__NO_FIND__\x00")); ok {
		t.Fatal("expected __NO_FIND__ to return ok=false")
	}
	if _, ok := parseFindSnapshotOutput([]byte("__FIND_OK__\x00f\x0010\x001764800100\x00truncated")); ok {
		t.Fatal("expected non-NUL-terminated output to return ok=false")
	}

	// 2. 多分支深层目录 8 协程并发 SFTP 回退快照验证
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()
	for d := 0; d < 12; d++ {
		sub := filepath.Join(remoteHome, fmt.Sprintf("branch_%02d", d), "leaf")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "data.txt"), []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, home, err := mgr.Client(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := snapshotRemoteDir(ctx, cli, home, 4)
	if err != nil {
		t.Fatalf("concurrent snapshotRemoteDir failed: %v", err)
	}
	for d := 0; d < 12; d++ {
		key := fmt.Sprintf("branch_%02d/leaf/data.txt", d)
		if meta, exists := snap[key]; !exists || meta.IsDir || meta.Size != 7 {
			t.Fatalf("missing or invalid snapshot entry %q: exists=%v meta=%+v", key, exists, meta)
		}
	}
}

func TestAdaptivePackSmallFilesHeuristics(t *testing.T) {
	opts := DefaultTransferOptions()
	if !opts.PackSmallFiles {
		t.Fatal("expected DefaultTransferOptions().PackSmallFiles == true")
	}
	// 小文件满足阈值且覆盖模式 -> 启用打包
	if !shouldPackUploadDir(25, 25*4096, 8192, true, opts) {
		t.Fatal("expected small files under ConflictOverwrite to pack")
	}
	// 非覆盖且远端已存在 -> 尊重冲突策略不打包
	skipOpts := opts
	skipOpts.Conflict = ConflictSkip
	if shouldPackUploadDir(25, 25*4096, 8192, true, skipOpts) {
		t.Fatal("expected ConflictSkip with existing remote dir NOT to pack")
	}
	// 远端不存在时即使 ConflictSkip 也可安全打包
	if !shouldPackUploadDir(25, 25*4096, 8192, false, skipOpts) {
		t.Fatal("expected clean destination dir to allow packing even under ConflictSkip")
	}
	// 断点续传模式下含大文件(>16MB) -> 跳过打包保留单文件续传
	resOpts := opts
	resOpts.Resume = true
	if shouldPackUploadDir(20, 20*20*1024*1024, 25*1024*1024, false, resOpts) {
		t.Fatal("expected Resume mode with large files NOT to pack")
	}
}

func TestPipelinedTransferStreamingSHA256AndClientTTL(t *testing.T) {
	remoteHome, lease, mgr, cleanup := setupTestSFTPFixture(t)
	defer cleanup()

	// 验证 Client TTL 快速路径复用同一 *sftp.Client
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c1, _, err := mgr.Client(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := mgr.Client(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatal("expected Client within 3s TTL to reuse cached *sftp.Client")
	}

	// 验证 512 KB 文件走并发流水线（ReadFrom/WriteTo）上传下载及边传边算 SHA-256
	localDir := t.TempDir()
	payload := bytes.Repeat([]byte("PIPELINE_64_IN_FLIGHT_CHUNK_DATA_"), 16000) // ~528 KB
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])

	srcLocal := filepath.Join(localDir, "pipeline.bin")
	if err := os.WriteFile(srcLocal, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	tq := NewTransferQueue(mgr, 2)
	opts := DefaultTransferOptions()
	opts.VerifySHA256 = true

	upItem, err := tq.EnqueueUploadWithOptions(lease, srcLocal, "~", opts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, upItem.ID)

	remoteFile := filepath.Join(remoteHome, "pipeline.bin")
	gotRemote, err := os.ReadFile(remoteFile)
	if err != nil || !bytes.Equal(gotRemote, payload) {
		t.Fatalf("uploaded pipelined payload mismatch: err=%v len=%d want=%d", err, len(gotRemote), len(payload))
	}
	var upSnap TransferItem
	for _, it := range tq.Snapshot() {
		if it.ID == upItem.ID {
			upSnap = it
		}
	}
	if upSnap.VerifiedSHA256 != wantHex {
		t.Fatalf("expected streaming upload SHA-256 %q, got %q (status=%q)", wantHex, upSnap.VerifiedSHA256, upSnap.IntegrityStatus)
	}

	dlDir := t.TempDir()
	downItem, err := tq.EnqueueDownloadWithOptions(lease, "~/pipeline.bin", dlDir, int64(len(payload)), opts)
	if err != nil {
		t.Fatal(err)
	}
	waitTransferDone(t, tq, downItem.ID)

	gotLocal, err := os.ReadFile(filepath.Join(dlDir, "pipeline.bin"))
	if err != nil || !bytes.Equal(gotLocal, payload) {
		t.Fatalf("downloaded pipelined payload mismatch: err=%v len=%d want=%d", err, len(gotLocal), len(payload))
	}
	var dlSnap TransferItem
	for _, it := range tq.Snapshot() {
		if it.ID == downItem.ID {
			dlSnap = it
		}
	}
	if dlSnap.VerifiedSHA256 != wantHex {
		t.Fatalf("expected streaming download SHA-256 %q, got %q (status=%q)", wantHex, dlSnap.VerifiedSHA256, dlSnap.IntegrityStatus)
	}

	// 并行 symlink Stat 解析测试（非 Windows 无权限限制环境下验证多链接目录识别）
	if runtime.GOOS != "windows" {
		targetDir := filepath.Join(remoteHome, "real_dir")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4; i++ {
			_ = os.Symlink(targetDir, filepath.Join(remoteHome, fmt.Sprintf("sym_dir_%d", i)))
		}
		_, entries, lerr := mgr.ListDir(ctx, lease, "~")
		if lerr != nil {
			t.Fatalf("ListDir failed: %v", lerr)
		}
		symDirs := 0
		for _, e := range entries {
			if strings.HasPrefix(e.Name, "sym_dir_") && e.IsSymlink && e.IsDir {
				symDirs++
			}
		}
		if symDirs != 4 {
			t.Fatalf("expected 4 symlink dirs resolved in parallel, got %d", symDirs)
		}
	}
}
