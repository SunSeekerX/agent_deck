package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	appcfg "agent_deck/internal/core/config"
)

// makeMinimalTestPE 构造最小合法 Windows PE32+ 可执行文件（1024 字节，含真实 .rsrc / RT_VERSION / VS_FIXEDFILEINFO），
// 可被原生 Windows version.dll (GetFileVersionInfoW / VerQueryValueW) 真实解析主版本号。
func makeMinimalTestPE(major uint16) []byte {
	buf := make([]byte, 0x400)
	// DOS Header
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[0x3C:0x40], 0x80)
	// PE\0\0 Signature
	copy(buf[0x80:0x84], []byte{'P', 'E', 0, 0})
	// COFF Header (20 bytes @ 0x84)
	binary.LittleEndian.PutUint16(buf[0x84:0x86], 0x8664) // AMD64
	binary.LittleEndian.PutUint16(buf[0x86:0x88], 1)      // NumberOfSections
	binary.LittleEndian.PutUint16(buf[0x94:0x96], 0xF0)   // SizeOfOptionalHeader (240)
	binary.LittleEndian.PutUint16(buf[0x96:0x98], 0x0022) // EXECUTABLE_IMAGE | LARGE_ADDRESS_AWARE
	// Optional Header PE32+ (240 bytes @ 0x98)
	binary.LittleEndian.PutUint16(buf[0x98:0x9A], 0x020B) // PE32+
	binary.LittleEndian.PutUint32(buf[0xB8:0xBC], 0x1000) // SectionAlignment
	binary.LittleEndian.PutUint32(buf[0xBC:0xC0], 0x200)  // FileAlignment
	binary.LittleEndian.PutUint32(buf[0xD0:0xD4], 0x2000) // SizeOfImage
	binary.LittleEndian.PutUint32(buf[0xD4:0xD8], 0x200)  // SizeOfHeaders
	binary.LittleEndian.PutUint16(buf[0xDC:0xDE], 2)      // WINDOWS_GUI
	binary.LittleEndian.PutUint32(buf[0x104:0x108], 16)   // NumberOfRvaAndSizes
	// DataDirectory[2] Resource Table @ 0x118
	binary.LittleEndian.PutUint32(buf[0x118:0x11C], 0x1000) // RVA
	binary.LittleEndian.PutUint32(buf[0x11C:0x120], 0x200)  // Size
	// Section Header ".rsrc" @ 0x188
	copy(buf[0x188:0x190], []byte(".rsrc\x00\x00\x00"))
	binary.LittleEndian.PutUint32(buf[0x190:0x194], 0x200)      // VirtualSize
	binary.LittleEndian.PutUint32(buf[0x194:0x198], 0x1000)     // VirtualAddress
	binary.LittleEndian.PutUint32(buf[0x198:0x19C], 0x200)      // SizeOfRawData
	binary.LittleEndian.PutUint32(buf[0x19C:0x1A0], 0x200)      // PointerToRawData
	binary.LittleEndian.PutUint32(buf[0x1AC:0x1B0], 0x40000040) // INITIALIZED_DATA | MEM_READ

	// .rsrc raw data @ 0x200 (RVA 0x1000)
	r := buf[0x200:]
	// Level 1 dir @ 0x00: RT_VERSION (16) -> subdir 0x18
	binary.LittleEndian.PutUint16(r[0x0E:0x10], 1)
	binary.LittleEndian.PutUint32(r[0x10:0x14], 16)
	binary.LittleEndian.PutUint32(r[0x14:0x18], 0x80000018)
	// Level 2 dir @ 0x18: ID 1 -> subdir 0x30
	binary.LittleEndian.PutUint16(r[0x26:0x28], 1)
	binary.LittleEndian.PutUint32(r[0x28:0x2C], 1)
	binary.LittleEndian.PutUint32(r[0x2C:0x30], 0x80000030)
	// Level 3 dir @ 0x30: Lang 0x0409 -> data entry 0x48
	binary.LittleEndian.PutUint16(r[0x3E:0x40], 1)
	binary.LittleEndian.PutUint32(r[0x40:0x44], 0x0409)
	binary.LittleEndian.PutUint32(r[0x44:0x48], 0x00000048)
	// IMAGE_RESOURCE_DATA_ENTRY @ 0x48 -> RVA 0x1060, Size 92
	binary.LittleEndian.PutUint32(r[0x48:0x4C], 0x1060)
	binary.LittleEndian.PutUint32(r[0x4C:0x50], 92)
	// VS_VERSION_INFO @ 0x60 (92 bytes)
	v := r[0x60:]
	binary.LittleEndian.PutUint16(v[0:2], 92)
	binary.LittleEndian.PutUint16(v[2:4], 52)
	binary.LittleEndian.PutUint16(v[4:6], 0)
	key := "VS_VERSION_INFO\x00"
	for i := 0; i < len(key); i++ {
		binary.LittleEndian.PutUint16(v[6+i*2:8+i*2], uint16(key[i]))
	}
	// VS_FIXEDFILEINFO @ 40 (52 bytes)
	fi := v[40:]
	binary.LittleEndian.PutUint32(fi[0:4], 0xFEEF04BD)
	binary.LittleEndian.PutUint32(fi[4:8], 0x00010000)
	binary.LittleEndian.PutUint32(fi[8:12], uint32(major)<<16)
	binary.LittleEndian.PutUint32(fi[16:20], uint32(major)<<16)
	binary.LittleEndian.PutUint32(fi[24:28], 0x3F)
	binary.LittleEndian.PutUint32(fi[32:36], 0x00040004)
	binary.LittleEndian.PutUint32(fi[36:40], 1)
	return buf
}

func TestEd25519SigningAndVerification(t *testing.T) {
	t.Parallel()
	pubB64, privB64, err := GenerateSigningKeyPair()
	if err != nil {
		t.Fatalf("GenerateSigningKeyPair failed: %v", err)
	}
	priv, err := ParsePrivateKey(privB64)
	if err != nil {
		t.Fatalf("ParsePrivateKey failed: %v", err)
	}
	sum := sha256.Sum256([]byte("agent-deck-release-payload"))
	shaHex := hex.EncodeToString(sum[:])

	sig, err := SignReleaseAsset(priv, "6", "portable", "", shaHex)
	if err != nil {
		t.Fatalf("SignReleaseAsset failed: %v", err)
	}
	if err := VerifyReleaseAssetSignature("6", "portable", "", shaHex, sig, pubB64); err != nil {
		t.Fatalf("VerifyReleaseAssetSignature failed on valid sig: %v", err)
	}
	// 防跨版本重放降级：v6 合法签名拿去冒充 v7 必须拒绝
	if err := VerifyReleaseAssetSignature("7", "portable", "", shaHex, sig, pubB64); err == nil {
		t.Fatal("expected version replay attack (v6 sig used for v7) to be rejected")
	}
	// 防资产类型混淆：portable 签名冒充 installer 或 delta 必须拒绝
	if err := VerifyReleaseAssetSignature("6", "installer", "", shaHex, sig, pubB64); err == nil {
		t.Fatal("expected asset kind confusion (portable sig used for installer) to be rejected")
	}
	deltaSig, err := SignReleaseAsset(priv, "6", "delta", "5", shaHex)
	if err != nil {
		t.Fatalf("SignReleaseAsset delta failed: %v", err)
	}
	if err := VerifyReleaseAssetSignature("6", "delta", "5", shaHex, deltaSig, pubB64); err != nil {
		t.Fatalf("valid delta signature rejected: %v", err)
	}
	if err := VerifyReleaseAssetSignature("6", "delta", "4", shaHex, deltaSig, pubB64); err == nil {
		t.Fatal("expected delta fromVersion mismatch to be rejected")
	}
	if err := VerifyReleaseAssetSignature("6", "portable", "", shaHex, "", pubB64); err == nil {
		t.Fatal("expected error when signature is missing under configured public key")
	}
	badSum := sha256.Sum256([]byte("tampered-payload"))
	if err := VerifyReleaseAssetSignature("6", "portable", "", hex.EncodeToString(badSum[:]), sig, pubB64); err == nil {
		t.Fatal("expected error when digest does not match signature")
	}
	// 无公钥时允许跳过非对称验签（兼容未配公钥的旧源）
	if err := VerifyReleaseAssetSignature("6", "portable", "", shaHex, "", ""); err != nil {
		t.Fatalf("expected empty public key to skip asymmetric check, got %v", err)
	}
}

func TestBinaryDiffAndBundleDeltaRoundTrip(t *testing.T) {
	t.Parallel()
	oldDir := filepath.Join(t.TempDir(), "old")
	newDir := filepath.Join(t.TempDir(), "new")
	for _, d := range []string{
		filepath.Join(oldDir, "lib"), filepath.Join(oldDir, "resources"), filepath.Join(oldDir, "data"),
		filepath.Join(newDir, "lib"), filepath.Join(newDir, "resources"), filepath.Join(newDir, "data"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 构造 256KB 模拟 EXE（95% 字节相同，中间移动并改动若干段）
	baseExe := bytes.Repeat([]byte("AGENTDECK-CODE-BLOCK-0123456789ABCDEF"), 7000)
	newExe := append([]byte(nil), baseExe...)
	copy(newExe[40000:], []byte("NEW-V6-FEATURE-PATCH-DATA"))
	newExe = append(newExe[:120000], append([]byte("INSERTED-SECTION-BYTES-XYZ"), newExe[120000:]...)...)

	unchangedDLL := bytes.Repeat([]byte("ZVEC-UNTOUCHED-NATIVE-LIB-30MB-SIM"), 2000)

	if err := os.WriteFile(filepath.Join(oldDir, "agent_deck.exe"), baseExe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "lib", "zvec_c_api.dll"), unchangedDLL, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "resources", "README.txt"), []byte("old-readme"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "portable.flag"), []byte("user-portable"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "data", "user.db"), []byte("user-secret-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(newDir, "agent_deck.exe"), newExe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "lib", "zvec_c_api.dll"), unchangedDLL, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "resources", "README.txt"), []byte("new-readme-v6"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "resources", "extra.txt"), []byte("added-file"), 0o644); err != nil {
		t.Fatal(err)
	}

	var deltaBuf bytes.Buffer
	if err := WriteDelta(&deltaBuf, "5", "6", oldDir, newDir); err != nil {
		t.Fatalf("WriteDelta failed: %v", err)
	}
	// 差分体积应远小于完整 EXE + DLL
	if deltaBuf.Len() >= len(newExe)/5 {
		t.Fatalf("delta too large: got %d bytes vs newExe %d bytes", deltaBuf.Len(), len(newExe))
	}

	outDir := filepath.Join(t.TempDir(), "rebuilt")
	if err := ApplyDelta(bytes.NewReader(deltaBuf.Bytes()), int64(deltaBuf.Len()), "5", "6", oldDir, outDir); err != nil {
		t.Fatalf("ApplyDelta failed: %v", err)
	}

	gotExe, err := os.ReadFile(filepath.Join(outDir, "agent_deck.exe"))
	if err != nil || !bytes.Equal(gotExe, newExe) {
		t.Fatalf("rebuilt agent_deck.exe mismatch (err=%v, len=%d vs %d)", err, len(gotExe), len(newExe))
	}
	gotDLL, err := os.ReadFile(filepath.Join(outDir, "lib", "zvec_c_api.dll"))
	if err != nil || !bytes.Equal(gotDLL, unchangedDLL) {
		t.Fatalf("rebuilt unchanged DLL mismatch: %v", err)
	}
	gotExtra, err := os.ReadFile(filepath.Join(outDir, "resources", "extra.txt"))
	if err != nil || string(gotExtra) != "added-file" {
		t.Fatalf("added file mismatch: %q err=%v", string(gotExtra), err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "data")); !os.IsNotExist(err) {
		t.Fatal("delta output must never include user data directory")
	}

	// 篡改旧目录中的文件后应用差分必须报错（让调用方自动回退全量包）
	if err := os.WriteFile(filepath.Join(oldDir, "agent_deck.exe"), bytes.Repeat([]byte("X"), len(baseExe)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDelta(bytes.NewReader(deltaBuf.Bytes()), int64(deltaBuf.Len()), "5", "6", oldDir, filepath.Join(t.TempDir(), "bad")); err == nil {
		t.Fatal("expected ApplyDelta to fail when source files were modified")
	}
}

func TestApplyInPlaceSkipsUnchangedPreservesUserDataAndRollsBackOnCrash(t *testing.T) {
	t.Parallel()
	appDir := filepath.Join(t.TempDir(), "app")
	stageDir := filepath.Join(t.TempDir(), "stage")
	dataDir := filepath.Join(appDir, "data")

	for _, d := range []string{
		filepath.Join(appDir, "lib"), filepath.Join(appDir, "resources"), dataDir,
		filepath.Join(stageDir, "lib"), filepath.Join(stageDir, "resources"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	unchangedDLL := []byte("SAME-ZVEC-DLL-CONTENT")
	v5Exe := makeMinimalTestPE(5)
	v6Exe := makeMinimalTestPE(6)
	if err := os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), v5Exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "lib", "zvec_c_api.dll"), unchangedDLL, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "portable.flag"), []byte("PORTABLE-KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "meta.json"), []byte(`{"appVersion":"5"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "user_note.txt"), []byte("do-not-touch"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(stageDir, "agent_deck.exe"), v6Exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "lib", "zvec_c_api.dll"), unchangedDLL, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "resources", "new.txt"), []byte("V6-RES"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := ApplyInPlace(stageDir, appDir, "5", "6", filepath.Join(dataDir, "logs", "updater.log"))
	if err != nil {
		t.Fatalf("ApplyInPlace failed: %v", err)
	}
	if res.SkippedUnchanged != 1 || res.ReplacedFiles != 1 || res.AddedFiles != 1 {
		t.Fatalf("unexpected ApplyInPlace result: %+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); !bytes.Equal(got, v6Exe) {
		t.Fatalf("expected v6 PE executable installed, len=%d", len(got))
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "portable.flag")); string(got) != "PORTABLE-KEEP" {
		t.Fatalf("portable.flag altered: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(dataDir, "meta.json")); !strings.Contains(string(got), `"5"`) {
		t.Fatalf("user data altered: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "user_note.txt")); string(got) != "do-not-touch" {
		t.Fatalf("user file altered: %q", string(got))
	}

	// 模拟新版本 v6 首次启动但在首屏确认前崩溃：
	// 1) 第一次 CheckUpdatedStart 标记 started=true 并持有锁
	if sr := CheckUpdatedStart(appDir, dataDir, "6"); sr.Action != StartActionContinue {
		t.Fatalf("first start should continue: %+v", sr)
	}
	// 模拟进程崩溃（释放 started.lock 但不调用 ConfirmHealthyStart）
	healthyWatchdog.mu.Lock()
	if healthyWatchdog.lock != nil {
		_ = healthyWatchdog.lock.Close()
		healthyWatchdog.lock = nil
	}
	healthyWatchdog.appDir = ""
	healthyWatchdog.version = ""
	healthyWatchdog.mu.Unlock()

	// 2) 下次启动时应检测到未确认崩溃，自动恢复旧版 v5 并记录拉黑与回滚提示
	prevDir := filepath.Join(appDir, updatePreviousDirName)
	st, err := readRollbackState(prevDir)
	if err != nil || !st.Started {
		t.Fatalf("expected started=true in rollback state: st=%+v err=%v", st, err)
	}
	if err := restoreFromPrevious(appDir, prevDir, st); err != nil {
		t.Fatalf("restoreFromPrevious failed: %v", err)
	}
	if err := writeRolledBackNotice(dataDir, RolledBackNotice{RolledBackVersion: "6", RestoredVersion: "5"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); !bytes.Equal(got, v5Exe) {
		t.Fatalf("expected rollback to v5 PE executable, len=%d", len(got))
	}
	if _, err := os.Stat(filepath.Join(appDir, "resources", "new.txt")); !os.IsNotExist(err) {
		t.Fatal("expected added v6 file removed after rollback")
	}
	if !IsRolledBackVersion(dataDir, "6") || IsRolledBackVersion(dataDir, "7") {
		t.Fatal("expected v6 marked as rolled back and v7 allowed")
	}
	notice, ok := ConsumeRolledBackNotice(dataDir)
	if !ok || notice.RolledBackVersion != "6" || notice.RestoredVersion != "5" {
		t.Fatalf("unexpected rollback notice: ok=%v %+v", ok, notice)
	}
	if _, ok2 := ConsumeRolledBackNotice(dataDir); ok2 {
		t.Fatal("rollback notice should only be consumed once")
	}
}

func TestDownloadAndVerifyResumeAndCacheReuse(t *testing.T) {
	t.Parallel()
	payload := bytes.Repeat([]byte("RESUME-TEST-PAYLOAD-0123456789"), 2000)
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	pubB64, privB64, err := GenerateSigningKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := ParsePrivateKey(privB64)
	sig, err := SignReleaseAsset(priv, "6", "portable", "", wantSHA)
	if err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
			part := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
			start, perr := strconv.Atoi(part)
			if perr == nil && start >= 0 && start < len(payload) {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)-start))
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start:])
				return
			}
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "pkg.zip")
	// 预先写入前一半 .part 验证 HTTP Range 断点续传
	half := len(payload) / 2
	if err := os.WriteFile(dst+".part", payload[:half], 0o600); err != nil {
		t.Fatal(err)
	}

	gotSHA, err := DownloadAndVerifySigned(context.Background(), DownloadSignedOptions{
		URL:            srv.URL + "/pkg.zip",
		ExpectedSHA256: wantSHA,
		SignatureB64:   sig,
		PublicKeyB64:   pubB64,
		TargetVersion:  "6",
		AssetKind:      "portable",
		DestPath:       dst,
	}, nil)
	if err != nil || gotSHA != wantSHA {
		t.Fatalf("DownloadAndVerifySigned with resume failed: err=%v sha=%q", err, gotSHA)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP request for resume, got %d", hits.Load())
	}

	// 二次调用应直接命中本地缓存（0 次网络请求）
	gotSHA2, err := DownloadAndVerifySigned(context.Background(), DownloadSignedOptions{
		URL:            srv.URL + "/pkg.zip",
		ExpectedSHA256: wantSHA,
		SignatureB64:   sig,
		PublicKeyB64:   pubB64,
		TargetVersion:  "6",
		AssetKind:      "portable",
		DestPath:       dst,
	}, nil)
	if err != nil || gotSHA2 != wantSHA {
		t.Fatalf("cache reuse failed: err=%v sha=%q", err, gotSHA2)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 0 extra HTTP requests on cache hit, got total %d", hits.Load())
	}

	// 尝试拿同一份 v6 签名包伪装为 v7 下载必须直接被拒（且不发网络请求）
	if _, err := DownloadAndVerifySigned(context.Background(), DownloadSignedOptions{
		URL:            srv.URL + "/pkg.zip",
		ExpectedSHA256: wantSHA,
		SignatureB64:   sig,
		PublicKeyB64:   pubB64,
		TargetVersion:  "7",
		AssetKind:      "portable",
		DestPath:       dst,
	}, nil); err == nil {
		t.Fatal("expected replayed v6 signature for v7 download to be rejected")
	}
	if hits.Load() != 1 {
		t.Fatalf("rejected signature must not issue HTTP requests, hits=%d", hits.Load())
	}
}

func TestSelectUpdatePlanPrefersDeltaForWritableDir(t *testing.T) {
	t.Parallel()
	appDir := t.TempDir()
	rel := ReleaseInfo{
		Version:           "6",
		PortableURL:       "https://ossacc.itssx.com/releases/agent_deck/v6/agent_deck_v6_win64_portable.zip",
		PortableSHA256:    strings.Repeat("a", 64),
		PortableSizeBytes: 80 << 20,
		InstallerURL:      "https://ossacc.itssx.com/releases/agent_deck/v6/agent_deck_v6_win64_setup.exe",
		InstallerSHA256:   strings.Repeat("b", 64),
		Deltas: []DeltaAsset{
			{
				FromVersion: "5",
				URL:         "https://ossacc.itssx.com/releases/agent_deck/v6/agent_deck_v5_to_v6_win64.delta",
				SHA256:      strings.Repeat("c", 64),
				SizeBytes:   6 << 20,
			},
		},
	}
	plan, err := SelectUpdatePlan(rel, appcfg.DataModeInstalled, "5", appDir)
	if err != nil {
		t.Fatalf("SelectUpdatePlan failed: %v", err)
	}
	if !plan.InPlace || plan.RequiresElevation {
		t.Fatalf("expected writable install dir to use in-place update without UAC: %+v", plan)
	}
	if plan.Delta == nil || plan.Delta.Kind != "delta" || plan.Full.Kind != "portable" {
		t.Fatalf("expected delta + portable fallback plan: %+v", plan)
	}
	// 只读（不存在或无写权限）目录若有便携包，同样选 InPlace + RequiresElevation 以实现 UAC 原位升级
	roPlan, err := SelectUpdatePlan(rel, appcfg.DataModePortable, "5", filepath.Join(appDir, "nonexistent_readonly_dir"))
	if err != nil {
		t.Fatalf("SelectUpdatePlan readonly failed: %v", err)
	}
	if !roPlan.InPlace || !roPlan.RequiresElevation {
		t.Fatalf("expected readonly portable dir to require elevation in-place: %+v", roPlan)
	}
	if cmdLine := BuildNSISSilentDirCommandLine(`C:\tmp\setup.exe`, `C:\Program Files\agent_deck`); cmdLine != `"C:\tmp\setup.exe" /S /D=C:\Program Files\agent_deck` {
		t.Fatalf("unexpected NSIS /S /D= command line: %q", cmdLine)
	}
}

func TestLaunchApplyScriptExecutesPowerShellFileOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "executed.txt")
	script := filepath.Join(dir, "probe.ps1")
	body := fmt.Sprintf("[System.IO.File]::WriteAllText(%s, 'RAN_OK', [System.Text.UTF8Encoding]::new($false))\r\n", psSingleQuote(marker))
	if err := os.WriteFile(script, append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := LaunchApplyScript(script); err != nil {
		t.Fatalf("LaunchApplyScript failed: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(marker); err == nil && string(raw) == "RAN_OK" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("LaunchApplyScript returned nil but PowerShell script never executed")
}

func TestPrepareStagedAppFromZipAndUpdateLock(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	zipPath := filepath.Join(root, "v6.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("agent_deck/agent_deck.exe")
	v6PE := makeMinimalTestPE(6)
	_, _ = w.Write(v6PE)
	_ = zw.Close()
	_ = f.Close()

	appRoot, err := PrepareStagedAppFromZipContext(context.Background(), zipPath, filepath.Join(root, "stage"), "6")
	if err != nil {
		t.Fatalf("PrepareStagedAppFromZipContext failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(appRoot, "agent_deck.exe")); !bytes.Equal(got, v6PE) {
		t.Fatalf("unexpected extracted exe len=%d", len(got))
	}

	// 验证目录更新互斥锁重入等待与释放
	appDir := filepath.Join(root, "locked_app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := AcquireUpdateLock(context.Background(), appDir)
	if err != nil {
		t.Fatalf("AcquireUpdateLock failed: %v", err)
	}
	lock.Release()
}

func TestApplyInPlaceWALRecoveryAndPartialRollbackPreservesBackup(t *testing.T) {
	t.Parallel()
	appDir := filepath.Join(t.TempDir(), "app")
	prevDir := filepath.Join(appDir, updatePreviousDirName)
	if err := os.MkdirAll(filepath.Join(appDir, "resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prevDir, "resources"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. 模拟替换中途断电（WAL phase="applying"，主程序已换为半截新版，旧版在 prevDir，新增文件尚未撤除）
	if err := os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), []byte("PARTIAL-V6"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "resources", "added.txt"), []byte("HALF-ADDED"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "agent_deck.exe"), []byte("GOOD-V5"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "resources", "removed.txt"), []byte("OLD-REMOVED"), 0o644); err != nil {
		t.Fatal(err)
	}
	wal := updateRollbackState{
		Phase:      updatePhaseApplying,
		FromVersion: "5",
		ToVersion:   "6",
		Replaced:   []string{"agent_deck.exe"},
		Added:      []string{"resources/added.txt"},
		Removed:    []string{"resources/removed.txt"},
	}
	if err := writeRollbackState(prevDir, wal); err != nil {
		t.Fatal(err)
	}
	if err := restoreFromPrevious(appDir, prevDir, wal); err != nil {
		t.Fatalf("WAL recovery failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); string(got) != "GOOD-V5" {
		t.Fatalf("expected GOOD-V5 restored from applying WAL, got %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "resources", "removed.txt")); string(got) != "OLD-REMOVED" {
		t.Fatalf("expected removed file restored, got %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(appDir, "resources", "added.txt")); !os.IsNotExist(err) {
		t.Fatal("expected partially added file removed during WAL recovery")
	}

	// 2. 模拟回滚部分失败（在目标路径制造非空目录阻挡 Removed 文件还原）-> 必须返回错误且绝不删除 .update_previous 备份！
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "blocked.dll"), []byte("VALUABLE-OLD-DLL"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 用非空同名目录占住目标路径，且让 rename 移出目录失败（或先放只读/非空阻挡）
	blockedTarget := filepath.Join(appDir, "blocked.dll")
	if err := os.MkdirAll(filepath.Join(blockedTarget, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 打开目录内的文件句柄在 Windows 上锁住目录无法被移走，使 restoreFromPrevious 必然失败
	lockFile, err := os.OpenFile(filepath.Join(blockedTarget, "nested", "hold.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lockFile.Close()

	stFail := updateRollbackState{
		Phase:       updatePhasePendingStart,
		FromVersion: "5",
		ToVersion:   "6",
		Removed:     []string{"blocked.dll"},
	}
	if err := writeRollbackState(prevDir, stFail); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if rerr := restoreFromPrevious(appDir, prevDir, stFail); rerr == nil {
			t.Fatal("expected restoreFromPrevious to fail when destination directory is locked")
		}
		// 关键断言：回滚失败后 .update_previous 中的旧文件备份绝不可被删除！
		if got, rerr := os.ReadFile(filepath.Join(prevDir, "blocked.dll")); rerr != nil || string(got) != "VALUABLE-OLD-DLL" {
			t.Fatalf("rollback failure deleted still-needed backup! err=%v got=%q", rerr, string(got))
		}
	}
}

func TestCleanupStaleUpdateStagesRespectsOwnerMarker(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	ownedDir := filepath.Join(tmpDir, "update_stage_4_1")
	userDir := filepath.Join(tmpDir, "update_stage_custom_user")

	if err := EnsureOwnedStageDir(ownedDir, "4"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedDir, "payload.bin"), []byte("old-stage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "important.txt"), []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(ownedDir, oldTime, oldTime)
	_ = os.Chtimes(userDir, oldTime, oldTime)

	CleanupStaleUpdateStages(tmpDir, "6", 7*24*time.Hour)

	if _, err := os.Stat(ownedDir); !os.IsNotExist(err) {
		t.Fatal("expected stale owned update_stage dir to be cleaned up")
	}
	if got, err := os.ReadFile(filepath.Join(userDir, "important.txt")); err != nil || string(got) != "keep-me" {
		t.Fatalf("unmarked user directory with matching prefix must NOT be deleted! err=%v got=%q", err, string(got))
	}
}

func TestFetchGitHubReleaseReadsManifestSignaturesAndDeltas(t *testing.T) {
	pubB64, privB64, err := GenerateSigningKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := ParsePrivateKey(privB64)
	zipPayload := []byte("MOCK-GITHUB-PORTABLE-ZIP")
	zipSum := sha256.Sum256(zipPayload)
	zipSHA := hex.EncodeToString(zipSum[:])
	zipSig, err := SignReleaseAsset(priv, "99", "portable", "", zipSHA)
	if err != nil {
		t.Fatal(err)
	}
	deltaSHA := strings.Repeat("d", 64)
	deltaSig, err := SignReleaseAsset(priv, "99", "delta", "5", deltaSHA)
	if err != nil {
		t.Fatal(err)
	}

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/releases/latest":
			_, _ = fmt.Fprintf(w, `{
				"tag_name": "v99",
				"body": "GitHub signed release",
				"html_url": "https://github.com/owner/repo/releases/tag/v99",
				"assets": [
					{"name": "update-windows-amd64.json", "browser_download_url": "%s/dl/update-windows-amd64.json"},
					{"name": "agent_deck_v99_win64_portable.zip", "browser_download_url": "%s/dl/agent_deck_v99_win64_portable.zip", "size": %d}
				]
			}`, srvURL, srvURL, len(zipPayload))
		case "/dl/update-windows-amd64.json":
			_, _ = fmt.Fprintf(w, `{
				"version": "99",
				"portableUrl": "agent_deck_v99_win64_portable.zip",
				"portableSha256": "%s",
				"portableSizeBytes": %d,
				"portableSignature": "%s",
				"deltas": [
					{"fromVersion": "5", "url": "agent_deck_v5_to_v99_win64.delta", "sha256": "%s", "sizeBytes": 12345, "signature": "%s"}
				]
			}`, zipSHA, len(zipPayload), zipSig, deltaSHA, deltaSig)
		case "/dl/agent_deck_v99_win64_portable.zip":
			_, _ = w.Write(zipPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	prevBase := githubAPIBaseURL
	githubAPIBaseURL = srv.URL
	t.Cleanup(func() { githubAPIBaseURL = prevBase })

	res, err := CheckUpdate(context.Background(), appcfg.UpdaterConfig{GitHubRepo: "owner/repo", Channel: "stable"})
	if err != nil {
		t.Fatalf("CheckUpdate GitHub failed: %v", err)
	}
	if res.Release == nil || res.Release.PortableSignature != zipSig || len(res.Release.Deltas) != 1 || res.Release.Deltas[0].Signature != deltaSig {
		t.Fatalf("expected GitHub release to preserve manifest signatures & deltas, got %+v", res.Release)
	}
	dst := filepath.Join(t.TempDir(), "gh.zip")
	if _, err := DownloadAndVerifySigned(context.Background(), DownloadSignedOptions{
		URL:            res.Release.PortableURL,
		ExpectedSHA256: res.Release.PortableSHA256,
		SignatureB64:   res.Release.PortableSignature,
		PublicKeyB64:   pubB64,
		TargetVersion:  res.Release.Version,
		AssetKind:      "portable",
		DestPath:       dst,
	}, nil); err != nil {
		t.Fatalf("expected GitHub signed download to succeed under mandatory Ed25519 key, got %v", err)
	}
}

func TestCheckUpdatedStartHonorsHealthyMarkerAndReturnsAbortOnFailure(t *testing.T) {
	t.Parallel()
	appDir := filepath.Join(t.TempDir(), "app")
	dataDir := filepath.Join(appDir, "data")
	prevDir := filepath.Join(appDir, updatePreviousDirName)
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), []byte("NEW-V6-EXE"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "agent_deck.exe"), []byte("OLD-V5-EXE"), 0o755); err != nil {
		t.Fatal(err)
	}
	// #2 回归：备份目录因占用未删掉，同时保留 Started=true 与 healthy.ok -> 下次启动绝不可误回滚！
	if err := writeRollbackState(prevDir, updateRollbackState{
		Phase:       updatePhasePendingStart,
		FromVersion: "5",
		ToVersion:   "6",
		Started:     true,
		Replaced:    []string{"agent_deck.exe"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, updateHealthyMarkerName), []byte("6\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sr := CheckUpdatedStart(appDir, dataDir, "6")
	if sr.Action != StartActionContinue {
		t.Fatalf("regression #2: confirmed healthy.ok update must NOT roll back, got %+v", sr)
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); string(got) != "NEW-V6-EXE" {
		t.Fatalf("regression #2: NEW-V6-EXE was rolled back despite healthy.ok! got %q", string(got))
	}

	// #12 回归：只读目录事务专属健康回执（位于用户可写 dataDir/state，绑定 TxID + AppDir + Version）确认健康
	appDir2 := filepath.Join(t.TempDir(), "app_ro")
	dataDir2 := filepath.Join(t.TempDir(), "data_ro")
	prevDir2 := filepath.Join(appDir2, updatePreviousDirName)
	if err := os.MkdirAll(prevDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	tx2 := "tx-ro-12345"
	receipt := txHealthReceiptPath(dataDir2, "6", tx2)
	if err := writeHealthReceipt(receipt, "6", tx2, appDir2); err != nil {
		t.Fatal(err)
	}
	stRO := updateRollbackState{
		TxID:              tx2,
		AppDir:            appDir2,
		Phase:             updatePhasePendingStart,
		FromVersion:       "5",
		ToVersion:         "6",
		HealthReceiptPath: receipt,
	}
	if !isUpdateConfirmedHealthy(appDir2, prevDir2, dataDir2, stRO) {
		t.Fatal("regression #12: expected user-writable tx-bound health receipt to confirm update health")
	}

	// #6 回归：回滚失败必须返回 StartActionAbort（带明确错误）并保留备份，绝不返回 Continue 继续开库
	if runtime.GOOS == "windows" {
		appDir3 := filepath.Join(t.TempDir(), "app_abort")
		prevDir3 := filepath.Join(appDir3, updatePreviousDirName)
		if err := os.MkdirAll(prevDir3, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prevDir3, "locked.dll"), []byte("OLD-LOCKED"), 0o644); err != nil {
			t.Fatal(err)
		}
		blocked := filepath.Join(appDir3, "locked.dll")
		if err := os.MkdirAll(filepath.Join(blocked, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		hold, err := os.OpenFile(filepath.Join(blocked, "sub", "lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer hold.Close()

		if err := writeRollbackState(prevDir3, updateRollbackState{
			Phase:       updatePhaseApplying,
			FromVersion: "5",
			ToVersion:   "6",
			Removed:     []string{"locked.dll"},
		}); err != nil {
			t.Fatal(err)
		}
		abortRes := CheckUpdatedStart(appDir3, "", "6")
		if abortRes.Action != StartActionAbort || abortRes.Err == nil {
			t.Fatalf("regression #6: expected StartActionAbort on rollback failure, got %+v", abortRes)
		}
		if got, err := os.ReadFile(filepath.Join(prevDir3, "locked.dll")); err != nil || string(got) != "OLD-LOCKED" {
			t.Fatalf("expected backup preserved after StartActionAbort, err=%v got=%q", err, string(got))
		}
	}
}

func TestApplyInPlaceRecoversIncompleteWALBeforeRetryInsteadOfOverwritingBackup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	prevDir := filepath.Join(appDir, updatePreviousDirName)
	stageV7 := filepath.Join(root, "stage_v7")
	for _, d := range []string{appDir, prevDir, stageV7} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// #3 回归：上次替换 v5->v6 中断，appDir 残留半截 HALF-V6，唯一健康旧版 GOOD-V5 存在 .update_previous
	v5PE := makeMinimalTestPE(5)
	v6PE := makeMinimalTestPE(6)
	v7PE := makeMinimalTestPE(7)
	if err := os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), v6PE, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "orphan_v6.txt"), []byte("ORPHAN"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "agent_deck.exe"), v5PE, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeRollbackState(prevDir, updateRollbackState{
		TxID:        "tx-interrupted-v6",
		AppDir:      appDir,
		Phase:       updatePhaseApplying,
		FromVersion: "5",
		ToVersion:   "6",
		Replaced:    []string{"agent_deck.exe"},
		Added:       []string{"orphan_v6.txt"},
	}); err != nil {
		t.Fatal(err)
	}

	// 用户重试升级到 v7：ApplyInPlace 必须先恢复 GOOD-V5 基线，再用 GOOD-V5 作为新的 .update_previous 备份，绝不把 HALF-V6 当备份！
	if err := os.WriteFile(filepath.Join(stageV7, "agent_deck.exe"), v7PE, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyInPlace(stageV7, appDir, "6", "7", ""); err != nil {
		t.Fatalf("ApplyInPlace retry failed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); !bytes.Equal(got, v7PE) {
		t.Fatalf("expected v7 PE installed, len=%d", len(got))
	}
	if _, err := os.Stat(filepath.Join(appDir, "orphan_v6.txt")); !os.IsNotExist(err) {
		t.Fatal("expected orphan file from interrupted v6 removed during pre-retry recovery")
	}
	if gotBak, _ := os.ReadFile(filepath.Join(prevDir, "agent_deck.exe")); !bytes.Equal(gotBak, v5PE) {
		t.Fatalf("regression #3: healthy v5 backup was overwritten!")
	}
	stNew, err := readRollbackState(prevDir)
	if err != nil || stNew.FromVersion != "5" || stNew.ToVersion != "7" {
		t.Fatalf("expected rollback state FromVersion=5 -> ToVersion=7, got %+v err=%v", stNew, err)
	}
}

func TestElevatedHandoffProtocolAndSecurityGuards(t *testing.T) {
	// #7 回归：两阶段 Commit/Cancel Handoff 协议（取消退出时助手立即中止，绝不等 30 秒后偷偷替换）
	stateRoot := t.TempDir()
	hf, err := PrepareElevatedHandoff(stateRoot)
	if err != nil {
		t.Fatalf("PrepareElevatedHandoff: %v", err)
	}
	if !HasPendingElevatedHandoff() {
		t.Fatal("expected pending elevated handoff")
	}
	CancelElevatedHandoff()
	if HasPendingElevatedHandoff() {
		t.Fatal("expected pending elevated handoff cleared after cancel")
	}
	start := time.Now()
	if err := waitForParentCommitAndExit(os.Getpid(), hf, 5*time.Second); err == nil {
		t.Fatal("regression #7: canceled handoff must abort elevated helper immediately")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("canceled handoff waited too long: %v", time.Since(start))
	}

	// 提交状态 + 无活跃父进程 PID(0) 立即放行
	hf2, err := PrepareElevatedHandoff(stateRoot)
	if err != nil {
		t.Fatal(err)
	}
	if cerr := CommitElevatedHandoff(); cerr != nil {
		t.Fatalf("CommitElevatedHandoff failed: %v", cerr)
	}
	if err := waitForParentCommitAndExit(0, hf2, 2*time.Second); err != nil {
		t.Fatalf("expected committed handoff to succeed, got %v", err)
	}

	// #8 & #11 回归：真实 MZ Windows PE 缺失 VS_FIXEDFILEINFO 或任意非 PE/空文件/错版本文件均必须被严格拒绝！
	if runtime.GOOS == "windows" {
		peTmp := t.TempDir()
		plainFile := filepath.Join(peTmp, "plain.exe")
		_ = os.WriteFile(plainFile, []byte("PLAIN-TEXT-NOT-AN-EXE"), 0o755)
		if err := VerifyExtractedBinaryVersion(plainFile, "6"); err == nil {
			t.Fatal("regression #11: plain text agent_deck.exe must be rejected by PE verification")
		}
		emptyFile := filepath.Join(peTmp, "empty.exe")
		_ = os.WriteFile(emptyFile, nil, 0o755)
		if err := VerifyExtractedBinaryVersion(emptyFile, "6"); err == nil {
			t.Fatal("regression #11: empty agent_deck.exe must be rejected by PE verification")
		}
		if err := VerifyExtractedBinaryVersion(filepath.Join(peTmp, "nonexistent.exe"), "6"); err == nil {
			t.Fatal("regression #11: unreadable/missing agent_deck.exe must be rejected")
		}
		wrongVerFile := filepath.Join(peTmp, "v5.exe")
		_ = os.WriteFile(wrongVerFile, makeMinimalTestPE(5), 0o755)
		if err := VerifyExtractedBinaryVersion(wrongVerFile, "6"); err == nil {
			t.Fatal("regression #11: v5 PE must be rejected when expecting v6")
		}
		goodVerFile := filepath.Join(peTmp, "v6.exe")
		_ = os.WriteFile(goodVerFile, makeMinimalTestPE(6), 0o755)
		if err := VerifyExtractedBinaryVersion(goodVerFile, "6"); err != nil {
			t.Fatalf("regression #11: valid v6 PE with VS_FIXEDFILEINFO rejected: %v", err)
		}

		selfExe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if _, hasVer := ReadPEFileVersionMajor(selfExe); !hasVer {
			prev := skipMissingPEVersionInTest
			skipMissingPEVersionInTest = false
			defer func() { skipMissingPEVersionInTest = prev }()
			if verr := VerifyExtractedBinaryVersion(selfExe, "6"); verr == nil {
				t.Fatal("regression #8: real MZ Windows PE missing VS_FIXEDFILEINFO must be rejected")
			}
		}

		// #8 回归：提权助手收到被篡改的归档文件时必须拒绝且不触碰目标目录
		tamperRoot := t.TempDir()
		badArchive := filepath.Join(tamperRoot, "tampered.zip")
		_ = os.WriteFile(badArchive, []byte("TAMPERED-BY-USER"), 0o644)
		targetApp := filepath.Join(tamperRoot, "protected_app")
		_ = os.MkdirAll(targetApp, 0o755)
		origPE := makeMinimalTestPE(5)
		_ = os.WriteFile(filepath.Join(targetApp, "agent_deck.exe"), origPE, 0o755)
		hf3, _ := PrepareElevatedHandoff(tamperRoot)
		if cerr := CommitElevatedHandoff(); cerr != nil {
			t.Fatal(cerr)
		}
		code := runElevatedInPlaceApply([]string{
			"--archive", badArchive,
			"--archive-kind", "portable",
			"--expected-sha256", strings.Repeat("a", 64),
			"--target", targetApp,
			"--from", "5",
			"--to", "6",
			"--parent-pid", "0",
			"--handoff-file", hf3,
		})
		if code == 0 {
			t.Fatal("regression #8: elevated apply must fail when archive SHA256 does not match")
		}
		if got, _ := os.ReadFile(filepath.Join(targetApp, "agent_deck.exe")); !bytes.Equal(got, origPE) {
			t.Fatalf("protected target modified after tampered archive rejection")
		}

		// #9 回归：resetFileACLToInheritParent 与提权强制拷贝模式正常运行
		aclDir := t.TempDir()
		aclStage := filepath.Join(t.TempDir(), "stage")
		_ = os.MkdirAll(aclStage, 0o755)
		_ = os.WriteFile(filepath.Join(aclDir, "agent_deck.exe"), makeMinimalTestPE(5), 0o755)
		_ = os.WriteFile(filepath.Join(aclStage, "agent_deck.exe"), makeMinimalTestPE(6), 0o755)
		if _, err := ApplyInPlaceWithOptions(aclStage, aclDir, "5", "6", "", InPlaceOptions{
			ForceCopyStage:    true,
			ResetInheritedACL: true,
		}); err != nil {
			t.Fatalf("regression #9: ApplyInPlaceWithOptions(ForceCopyStage+ResetInheritedACL) failed: %v", err)
		}

		// #10 回归：物理目录锁名不含用户 SID 且大小写不敏感指向同一目录得到同一把锁名
		n1, _, err1 := updateMutexNameForDir(aclDir)
		n2, _, err2 := updateMutexNameForDir(strings.ToUpper(aclDir))
		if err1 != nil || err2 != nil || n1 != n2 || !strings.HasPrefix(n1, `Local\agent_deck_upd_`) {
			t.Fatalf("regression #10: expected identical SID-independent physical mutex name, n1=%q n2=%q err1=%v err2=%v", n1, n2, err1, err2)
		}

		// #11 回归：提权助手及其看门狗回滚在降权失败时严禁回退为管理员 GUI，且看门狗参数必须携带 --must-deelevate
		wdArgs := buildWatchdogArgs(aclDir, tamperRoot, "5", "6", "tx-test", "", 1234, nil, true)
		hasMustDeElev := false
		for _, a := range wdArgs {
			if a == "--must-deelevate" {
				hasMustDeElev = true
				break
			}
		}
		if !hasMustDeElev {
			t.Fatalf("regression #11: expected elevated watchdog args to carry --must-deelevate, got %v", wdArgs)
		}
		prevElevFn := isProcessElevatedFn
		prevShellFn := launchWithDesktopShellTokenFn
		isProcessElevatedFn = func() bool { return true }
		launchWithDesktopShellTokenFn = func(string, string, []string) (int, error) { return 0, ErrDeElevationFailed }
		defer func() {
			isProcessElevatedFn = prevElevFn
			launchWithDesktopShellTokenFn = prevShellFn
		}()
		if _, rerr := relaunchGUIPID(filepath.Join(aclDir, "agent_deck.exe"), aclDir, nil, true); !errors.Is(rerr, ErrDeElevationFailed) {
			t.Fatalf("regression #11: expected ErrDeElevationFailed when elevated de-elevation fails, got %v", rerr)
		}
		rbDir := t.TempDir()
		rbData := filepath.Join(rbDir, "data")
		rbPrev := filepath.Join(rbDir, updatePreviousDirName)
		_ = os.MkdirAll(rbPrev, 0o755)
		_ = os.MkdirAll(rbData, 0o755)
		_ = os.WriteFile(filepath.Join(rbDir, "agent_deck.exe"), makeMinimalTestPE(6), 0o755)
		oldV5 := makeMinimalTestPE(5)
		_ = os.WriteFile(filepath.Join(rbPrev, "agent_deck.exe"), oldV5, 0o755)
		_ = writeRollbackState(rbPrev, updateRollbackState{
			Phase:       updatePhasePendingStart,
			FromVersion: "5",
			ToVersion:   "6",
			Replaced:    []string{"agent_deck.exe"},
		})
		if rerr := rollbackFromActiveOldProcess(rbDir, rbData, "5", "6", nil, true); !errors.Is(rerr, ErrDeElevationFailed) {
			t.Fatalf("regression #11: elevated rollback must restore disk and refuse elevated GUI with ErrDeElevationFailed, got %v", rerr)
		}
		if got, _ := os.ReadFile(filepath.Join(rbDir, "agent_deck.exe")); !bytes.Equal(got, oldV5) {
			t.Fatalf("regression #11: expected OLD-V5 restored on disk even when de-elevation fails")
		}
		if !IsRolledBackVersion(rbData, "6") {
			t.Fatal("regression #11: expected rolled-back version notice written even when de-elevation fails")
		}
	}
}

func TestRound3WALCorruptionMissingBackupReceiptBindingAndElevatedEdgeCases(t *testing.T) {
	// #1 回归：损坏的 WAL（state.json 非法 JSON）既不允许 CheckUpdatedStart 放行，也不允许 ApplyInPlace 覆盖旧版备份
	{
		root := t.TempDir()
		appDir := filepath.Join(root, "app")
		prevDir := filepath.Join(appDir, updatePreviousDirName)
		stageDir := filepath.Join(root, "stage")
		_ = os.MkdirAll(prevDir, 0o755)
		_ = os.MkdirAll(stageDir, 0o755)
		goodV5 := makeMinimalTestPE(5)
		_ = os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), makeMinimalTestPE(6), 0o755)
		_ = os.WriteFile(filepath.Join(prevDir, "agent_deck.exe"), goodV5, 0o755)
		_ = os.WriteFile(filepath.Join(prevDir, updateStateFileName), []byte("{corrupted-wal-json"), 0o644)
		_ = os.WriteFile(filepath.Join(stageDir, "agent_deck.exe"), makeMinimalTestPE(7), 0o755)

		sr := CheckUpdatedStart(appDir, "", "6")
		if sr.Action != StartActionAbort || sr.Err == nil {
			t.Fatalf("regression #1: corrupted WAL must return StartActionAbort, got %+v", sr)
		}
		if _, err := ApplyInPlace(stageDir, appDir, "6", "7", ""); err == nil {
			t.Fatal("regression #1: ApplyInPlace retry must fail when WAL is corrupted instead of overwriting backup")
		}
		if gotBak, err := os.ReadFile(filepath.Join(prevDir, "agent_deck.exe")); err != nil || !bytes.Equal(gotBak, goodV5) {
			t.Fatalf("regression #1: healthy backup in .update_previous was lost after corrupted WAL retry! err=%v", err)
		}
	}

	// #2 回归：WAL 登记的备份文件缺失时，回滚必须报错且绝不删除剩余备份和 state.json
	{
		root := t.TempDir()
		appDir := filepath.Join(root, "app")
		prevDir := filepath.Join(appDir, updatePreviousDirName)
		_ = os.MkdirAll(filepath.Join(appDir, "lib"), 0o755)
		_ = os.MkdirAll(filepath.Join(prevDir, "lib"), 0o755)
		_ = os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), makeMinimalTestPE(6), 0o755)
		_ = os.WriteFile(filepath.Join(appDir, "lib", "a.dll"), []byte("NEW-DLL"), 0o644)
		// 故意缺失 prevDir/agent_deck.exe，仅保留 prevDir/lib/a.dll
		_ = os.WriteFile(filepath.Join(prevDir, "lib", "a.dll"), []byte("OLD-DLL"), 0o644)
		stMissing := updateRollbackState{
			TxID:        "tx-missing-bak",
			AppDir:      appDir,
			Phase:       updatePhasePendingStart,
			FromVersion: "5",
			ToVersion:   "6",
			Replaced:    []string{"agent_deck.exe", "lib/a.dll"},
		}
		_ = writeRollbackState(prevDir, stMissing)
		if err := restoreFromPrevious(appDir, prevDir, stMissing); err == nil {
			t.Fatal("regression #2: restoreFromPrevious must fail when a registered backup file is missing")
		}
		if _, err := os.Stat(filepath.Join(prevDir, updateStateFileName)); err != nil {
			t.Fatalf("regression #2: state.json must NOT be deleted when rollback had missing backup: %v", err)
		}
	}

	// #3 回归：历史同版本/异目录/异事务健康回执不得认可新事务，且绝不可压过 applying WAL
	{
		root := t.TempDir()
		appDir := filepath.Join(root, "app_a")
		otherAppDir := filepath.Join(root, "app_b")
		dataDir := filepath.Join(root, "data")
		prevDir := filepath.Join(appDir, updatePreviousDirName)
		_ = os.MkdirAll(prevDir, 0o755)
		_ = os.MkdirAll(otherAppDir, 0o755)
		_ = os.MkdirAll(dataDir, 0o755)
		// 写入按版本命名的历史旧回执、异事务回执与异目录回执
		_ = writeHealthReceipt(defaultHealthReceiptPath(dataDir, "6"), "6", "", appDir)
		otherTxReceipt := txHealthReceiptPath(dataDir, "6", "tx-old")
		_ = writeHealthReceipt(otherTxReceipt, "6", "tx-old", appDir)
		otherDirReceipt := txHealthReceiptPath(dataDir, "6", "tx-cur")
		_ = writeHealthReceipt(otherDirReceipt, "6", "tx-cur", otherAppDir)

		stNewTx := updateRollbackState{
			TxID:              "tx-cur",
			AppDir:            appDir,
			Phase:             updatePhasePendingStart,
			FromVersion:       "5",
			ToVersion:         "6",
			HealthReceiptPath: otherDirReceipt,
		}
		if isUpdateConfirmedHealthy(appDir, prevDir, dataDir, stNewTx) {
			t.Fatal("regression #3: receipt from another install dir must NOT confirm this transaction")
		}
		stOldTxRef := stNewTx
		stOldTxRef.HealthReceiptPath = otherTxReceipt
		if isUpdateConfirmedHealthy(appDir, prevDir, dataDir, stOldTxRef) {
			t.Fatal("regression #3: receipt from earlier TxID must NOT confirm a new transaction")
		}
		// 即使回执完全匹配当前 TxID + AppDir，处于 applying 状态的 WAL 也绝不可被判定为健康！
		matchingReceipt := txHealthReceiptPath(dataDir, "6", "tx-applying")
		_ = writeHealthReceipt(matchingReceipt, "6", "tx-applying", appDir)
		stApplying := updateRollbackState{
			TxID:              "tx-applying",
			AppDir:            appDir,
			Phase:             updatePhaseApplying,
			FromVersion:       "5",
			ToVersion:         "6",
			HealthReceiptPath: matchingReceipt,
		}
		if isUpdateConfirmedHealthy(appDir, prevDir, dataDir, stApplying) {
			t.Fatal("regression #3: applying WAL must NEVER be overridden by any health receipt")
		}
	}

	// #4 & #5 回归：单步原子替换失败不丢失旧文件备份 + 预布恢复守卫在父进程崩溃于 applying 时恢复缺失的主 EXE
	{
		root := t.TempDir()
		appDir := filepath.Join(root, "app")
		stageDir := filepath.Join(root, "stage")
		_ = os.MkdirAll(appDir, 0o755)
		_ = os.MkdirAll(stageDir, 0o755)
		oldV5 := makeMinimalTestPE(5)
		newV6 := makeMinimalTestPE(6)
		_ = os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), oldV5, 0o755)
		_ = os.WriteFile(filepath.Join(appDir, "a.dll"), []byte("OLD-A"), 0o644)
		_ = os.WriteFile(filepath.Join(stageDir, "agent_deck.exe"), newV6, 0o755)
		_ = os.WriteFile(filepath.Join(stageDir, "a.dll"), []byte("NEW-A"), 0o644)

		prevAtomic := atomicMoveReplaceFn
		calls := 0
		atomicMoveReplaceFn = func(src, dst string) error {
			calls++
			if strings.EqualFold(filepath.Base(dst), "agent_deck.exe") {
				return errors.New("simulated atomic move failure on second file")
			}
			return prevAtomic(src, dst)
		}
		_, err := ApplyInPlace(stageDir, appDir, "5", "6", "")
		atomicMoveReplaceFn = prevAtomic
		if err == nil {
			t.Fatal("regression #4: expected ApplyInPlace to fail on injected atomic replace error")
		}
		if calls < 2 {
			t.Fatalf("regression #5: expected single-step atomicMoveReplaceFn called for both files including agent_deck.exe, got %d", calls)
		}
		if got, _ := os.ReadFile(filepath.Join(appDir, "a.dll")); string(got) != "OLD-A" {
			t.Fatalf("regression #4: expected first replaced file rolled back to OLD-A, got %q", string(got))
		}
		if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); !bytes.Equal(got, oldV5) {
			t.Fatal("regression #4: expected agent_deck.exe intact as OLD-V5 after rollback")
		}

		// 模拟主 EXE 在 applying 阶段缺失，由 --updater-apply-guard 恢复（使用已退出 PID=99999999）
		guardApp := filepath.Join(root, "guard_app")
		guardPrev := filepath.Join(guardApp, updatePreviousDirName)
		_ = os.MkdirAll(guardPrev, 0o755)
		_ = os.WriteFile(filepath.Join(guardPrev, "agent_deck.exe"), oldV5, 0o755)
		_ = writeRollbackState(guardPrev, updateRollbackState{
			TxID:        "tx-guard",
			AppDir:      guardApp,
			Phase:       updatePhaseApplying,
			FromVersion: "5",
			ToVersion:   "6",
			Replaced:    []string{"agent_deck.exe"},
		})
		if code := runApplyRecoveryGuard([]string{"--app-dir", guardApp, "--tx-id", "tx-guard", "--parent-pid", "99999999"}); code != 0 {
			t.Fatalf("regression #5: runApplyRecoveryGuard failed with exit code %d", code)
		}
		if got, err := os.ReadFile(filepath.Join(guardApp, "agent_deck.exe")); err != nil || !bytes.Equal(got, oldV5) {
			t.Fatalf("regression #5: recovery guard did not restore missing agent_deck.exe! err=%v", err)
		}
	}

	// #6, #8, #9 回归：零空窗锁交接 + 提交写盘失败绝不吞错 + 助手超时过期被父进程准确感知
	if runtime.GOOS == "windows" {
		stateRoot := t.TempDir()
		lockApp := filepath.Join(t.TempDir(), "lock_app")
		_ = os.MkdirAll(lockApp, 0o755)

		// #6: CommitElevatedHandoffAndWaitLock 必须等到助手真正持有 UpdateLock (state="locked") 才返回
		hfLock, err := PrepareElevatedHandoff(stateRoot)
		if err != nil {
			t.Fatal(err)
		}
		helperRelease := make(chan struct{})
		helperDone := make(chan error, 1)
		go func() {
			lk, lerr := waitForParentCommitAcquireLockAndExit(0, hfLock, lockApp, 5*time.Second)
			if lerr != nil {
				helperDone <- lerr
				return
			}
			<-helperRelease
			lk.Release()
			helperDone <- nil
		}()
		if err := CommitElevatedHandoffAndWaitLock(5 * time.Second); err != nil {
			close(helperRelease)
			t.Fatalf("regression #6: CommitElevatedHandoffAndWaitLock failed: %v", err)
		}
		// 此时助手必须已经持有 UpdateLock，因此外部抢锁应当超时失败（杜绝父退子未锁空窗！）
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		probeLock, probeErr := AcquireUpdateLock(probeCtx, lockApp)
		probeCancel()
		if probeErr == nil {
			probeLock.Release()
			close(helperRelease)
			t.Fatal("regression #6: UpdateLock was NOT held when CommitElevatedHandoffAndWaitLock returned!")
		}
		close(helperRelease)
		if herr := <-helperDone; herr != nil {
			t.Fatalf("helper failed: %v", herr)
		}

		// #8: CommitElevatedHandoff 写盘失败时必须返回错误且不得清空活动交接状态
		badDirPath := filepath.Join(t.TempDir(), "blocked_dir_as_file")
		_ = os.MkdirAll(badDirPath, 0o755)
		activeElevatedHandoff.mu.Lock()
		activeElevatedHandoff.handoffFile = badDirPath
		activeElevatedHandoff.createdAt = time.Now()
		activeElevatedHandoff.mu.Unlock()
		if err := CommitElevatedHandoff(); err == nil {
			t.Fatal("regression #8: expected CommitElevatedHandoff to return error when handoff path is unwritable")
		}
		if !HasPendingElevatedHandoff() {
			t.Fatal("regression #8: failed CommitElevatedHandoff must NOT clear pending handoff state")
		}
		CancelElevatedHandoff()

		// #9: 助手超时写出 expired 后，IsElevatedHandoffAlive 返回 false，Commit 返回 ErrElevatedHandoffUnavailable
		hfExp, err := PrepareElevatedHandoff(stateRoot)
		if err != nil {
			t.Fatal(err)
		}
		if err := waitForParentCommitAndExit(0, hfExp, 120*time.Millisecond); err == nil {
			t.Fatal("expected helper timeout on uncommitted handoff")
		}
		if IsElevatedHandoffAlive() {
			t.Fatal("regression #9: expected IsElevatedHandoffAlive=false after helper expired")
		}
		if err := CommitElevatedHandoff(); !errors.Is(err, ErrElevatedHandoffUnavailable) {
			t.Fatalf("regression #9: expected ErrElevatedHandoffUnavailable after helper expired, got %v", err)
		}
		CancelElevatedHandoff()

		// #7: 提权路径区分「降权失败（保留新版不回滚）」与「新版可执行文件真实启动失败（立即回滚恢复旧版）」
		buildSignedZip := func(ver uint16) (string, string, string, string) {
			pubB64, privB64, _ := GenerateSigningKeyPair()
			priv, _ := ParsePrivateKey(privB64)
			zp := filepath.Join(t.TempDir(), fmt.Sprintf("v%d.zip", ver))
			f, _ := os.Create(zp)
			zw := zip.NewWriter(f)
			w, _ := zw.Create("agent_deck/agent_deck.exe")
			_, _ = w.Write(makeMinimalTestPE(ver))
			_ = zw.Close()
			_ = f.Close()
			sha, _, _ := fileSHA256AndSize(zp)
			sig, _ := SignReleaseAsset(priv, strconv.Itoa(int(ver)), "portable", "", sha)
			return zp, sha, sig, pubB64
		}

		// 7a: 真实启动失败（如被杀软隔离 / ERROR_BAD_EXE_FORMAT）必须立即回滚旧版并写回滚通知！
		zp, sha, sig, pub := buildSignedZip(6)
		prevPub := BuildUpdatePublicKey
		BuildUpdatePublicKey = pub
		defer func() { BuildUpdatePublicKey = prevPub }()

		elevDir := filepath.Join(t.TempDir(), "elev_app")
		elevData := filepath.Join(t.TempDir(), "elev_data")
		_ = os.MkdirAll(elevDir, 0o755)
		_ = os.MkdirAll(elevData, 0o755)
		v5Orig := makeMinimalTestPE(5)
		_ = os.WriteFile(filepath.Join(elevDir, "agent_deck.exe"), v5Orig, 0o755)

		hf7, _ := PrepareElevatedHandoff(elevData)
		_ = CommitElevatedHandoff()
		prevElev := isProcessElevatedFn
		prevShell := launchWithDesktopShellTokenFn
		isProcessElevatedFn = func() bool { return true }
		launchCalls := 0
		launchWithDesktopShellTokenFn = func(exe, wd string, args []string) (int, error) {
			launchCalls++
			if launchCalls == 1 {
				return 0, errors.New("simulated AV quarantine ERROR_VIRUS_INFECTED")
			}
			return 0, ErrDeElevationFailed
		}
		code := runElevatedInPlaceApply([]string{
			"--archive", zp,
			"--archive-kind", "portable",
			"--expected-sha256", sha,
			"--signature", sig,
			"--target", elevDir,
			"--from", "5",
			"--to", "6",
			"--data-dir", elevData,
			"--parent-pid", "0",
			"--handoff-file", hf7,
		})
		isProcessElevatedFn = prevElev
		launchWithDesktopShellTokenFn = prevShell
		if code != 0 {
			t.Fatalf("regression #7: expected elevated rollback recovery to exit 0, got %d", code)
		}
		if got, _ := os.ReadFile(filepath.Join(elevDir, "agent_deck.exe")); !bytes.Equal(got, v5Orig) {
			t.Fatal("regression #7: elevated real launch failure did NOT roll back to old v5!")
		}
		if !IsRolledBackVersion(elevData, "6") {
			t.Fatal("regression #7: expected RolledBackNotice written after elevated launch failure rollback")
		}
	}
}

func TestRound4AtomicBackupPartialRollbackRetryLockRaceReexecAndUserEnv(t *testing.T) {
	// #1 回归：未登记/半截备份与 *.bak.tmp 绝不可覆盖完好原文件；登记的 BackupDigests 不匹配也必须拒绝覆盖
	{
		root := t.TempDir()
		appDir := filepath.Join(root, "app")
		prevDir := filepath.Join(appDir, updatePreviousDirName)
		_ = os.MkdirAll(prevDir, 0o755)
		intactV5 := makeMinimalTestPE(5)
		_ = os.WriteFile(filepath.Join(appDir, "agent_deck.exe"), intactV5, 0o755)
		// 模拟备份复制中途中断留下的未登记截断文件与 .bak.tmp，WAL 中 Replaced 为空
		_ = os.WriteFile(filepath.Join(prevDir, "agent_deck.exe"), []byte("TRUNCATED-HALF-BACKUP"), 0o755)
		_ = os.WriteFile(filepath.Join(prevDir, "a.dll.bak.tmp"), []byte("HALF-TMP"), 0o644)
		st := updateRollbackState{
			TxID:        "tx-half-bak",
			AppDir:      appDir,
			Phase:       updatePhaseApplying,
			FromVersion: "5",
			ToVersion:   "6",
		}
		_ = writeRollbackState(prevDir, st)
		if err := restoreFromPrevious(appDir, prevDir, st); err != nil {
			t.Fatalf("regression #1: unexpected error restoring applying WAL with intact original: %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); !bytes.Equal(got, intactV5) {
			t.Fatalf("regression #1: intact original file was overwritten by unregistered truncated backup! got len=%d", len(got))
		}

		// 若 WAL 已登记 BackupDigests 但磁盘备份被截断篡改，回滚必须报错且绝不覆盖原文件
		_ = os.MkdirAll(prevDir, 0o755)
		_ = os.WriteFile(filepath.Join(prevDir, "agent_deck.exe"), []byte("CORRUPTED-BACKUP"), 0o755)
		stBadDigest := updateRollbackState{
			TxID:          "tx-bad-digest",
			AppDir:        appDir,
			Phase:         updatePhaseApplying,
			FromVersion:   "5",
			ToVersion:     "6",
			Replaced:      []string{"agent_deck.exe"},
			BackupDigests: map[string]string{"agent_deck.exe": strings.Repeat("f", 64)},
		}
		_ = writeRollbackState(prevDir, stBadDigest)
		if err := restoreFromPrevious(appDir, prevDir, stBadDigest); err == nil {
			t.Fatal("regression #1: expected error when registered backup fails SHA256 digest verification")
		}
		if got, _ := os.ReadFile(filepath.Join(appDir, "agent_deck.exe")); !bytes.Equal(got, intactV5) {
			t.Fatal("regression #1: intact file overwritten despite backup digest mismatch")
		}
	}

	// #2 回归：部分回滚（A 成功、B 因占锁失败）持久化恢复进度 st.Restored；释放 B 锁后重试必须顺利完成！
	if runtime.GOOS == "windows" {
		root := t.TempDir()
		appDir := filepath.Join(root, "app")
		prevDir := filepath.Join(appDir, updatePreviousDirName)
		_ = os.MkdirAll(prevDir, 0o755)
		_ = os.WriteFile(filepath.Join(appDir, "a.dll"), []byte("NEW-A"), 0o644)
		_ = os.WriteFile(filepath.Join(prevDir, "a.dll"), []byte("OLD-A"), 0o644)
		_ = os.WriteFile(filepath.Join(prevDir, "b.dll"), []byte("OLD-B"), 0o644)

		// 用占锁的非空目录阻挡 appDir/b.dll，制造第 1 次回滚 A 成功而 B 失败
		bBlocked := filepath.Join(appDir, "b.dll")
		_ = os.MkdirAll(filepath.Join(bBlocked, "nested"), 0o755)
		lockFile, err := os.OpenFile(filepath.Join(bBlocked, "nested", "hold.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		st := updateRollbackState{
			TxID:        "tx-partial-retry",
			AppDir:      appDir,
			Phase:       updatePhasePendingStart,
			FromVersion: "5",
			ToVersion:   "6",
			Replaced:    []string{"a.dll", "b.dll"},
		}
		_ = writeRollbackState(prevDir, st)

		if err := restoreFromPrevious(appDir, prevDir, st); err == nil {
			_ = lockFile.Close()
			t.Fatal("regression #2: expected first partial rollback to fail while b.dll is locked")
		}
		if gotA, _ := os.ReadFile(filepath.Join(appDir, "a.dll")); string(gotA) != "OLD-A" {
			_ = lockFile.Close()
			t.Fatalf("regression #2: expected a.dll restored on attempt 1, got %q", string(gotA))
		}
		// 核验恢复进度已持久化写入 state.json
		stMid, rerr := readRollbackState(prevDir)
		if rerr != nil || len(stMid.Restored) != 1 || stMid.Restored[0] != "a.dll" {
			_ = lockFile.Close()
			t.Fatalf("regression #2: expected st.Restored=[a.dll] persisted after partial rollback, got st=%+v err=%v", stMid, rerr)
		}

		// 释放 b.dll 占用后重试：不得因 a.dll 备份已移除而报错，必须干净完成全部恢复并清理 .update_previous！
		_ = lockFile.Close()
		_ = os.RemoveAll(bBlocked)
		_ = os.WriteFile(bBlocked, []byte("NEW-B"), 0o644)
		if err := restoreFromPrevious(appDir, prevDir, stMid); err != nil {
			t.Fatalf("regression #2: retry rollback after lock release must succeed, got %v", err)
		}
		if gotB, _ := os.ReadFile(filepath.Join(appDir, "b.dll")); string(gotB) != "OLD-B" {
			t.Fatalf("regression #2: expected b.dll restored to OLD-B on retry, got %q", string(gotB))
		}
		if _, err := os.Stat(prevDir); !os.IsNotExist(err) {
			t.Fatalf("regression #2: expected prevDir cleaned after successful retry rollback, err=%v", err)
		}
	}

	// #3 回归：赢得单实例锁后二次更新锁核验（CheckPostPrimaryUpdateRace）阻止双击进程趁助手持锁抢先开库
	if runtime.GOOS == "windows" {
		appDir := filepath.Join(t.TempDir(), "app")
		_ = os.MkdirAll(appDir, 0o755)
		exePath := filepath.Join(appDir, "agent_deck.exe")
		_ = os.WriteFile(exePath, makeMinimalTestPE(5), 0o755)
		startID := SnapshotExeIdentity(exePath)

		// 模拟助手正持有目录更新锁（尚未写 WAL）
		lock, err := AcquireUpdateLock(context.Background(), appDir)
		if err != nil {
			t.Fatal(err)
		}
		primaryReleased := false
		doneCh := make(chan struct {
			act PostPrimaryAction
			err error
		}, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			act, perr := CheckPostPrimaryUpdateRace(ctx, exePath, startID, nil, func() {
				primaryReleased = true
			})
			doneCh <- struct {
				act PostPrimaryAction
				err error
			}{act: act, err: perr}
		}()

		// 在助手仍持锁的 200ms 内，CheckPostPrimaryUpdateRace 绝不能放行且必须先释放单实例锁
		select {
		case r := <-doneCh:
			lock.Release()
			t.Fatalf("regression #3: CheckPostPrimaryUpdateRace returned while helper still held UpdateLock! %+v", r)
		case <-time.After(220 * time.Millisecond):
		}
		if !primaryReleased {
			lock.Release()
			t.Fatal("regression #3: CheckPostPrimaryUpdateRace must release primary single-instance lock while waiting for active update")
		}
		lock.Release()
		res := <-doneCh
		if res.err != nil || res.act != PostPrimaryRetryPrimary {
			t.Fatalf("regression #3: expected PostPrimaryRetryPrimary after helper released lock without changing exe, got act=%v err=%v", res.act, res.err)
		}
	}

	// #4 回归：助手在等待更新锁期间收到父进程超时写入的 canceled，必须立即中止并绝不继续更新！
	if runtime.GOOS == "windows" {
		stateRoot := t.TempDir()
		appDir := filepath.Join(t.TempDir(), "app_cancel_lock")
		_ = os.MkdirAll(appDir, 0o755)

		// 先占住更新锁，使助手阻塞在 AcquireUpdateLock 等待中
		blocker, err := AcquireUpdateLock(context.Background(), appDir)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Release()

		hf, err := PrepareElevatedHandoff(stateRoot)
		if err != nil {
			t.Fatal(err)
		}
		if err := CommitElevatedHandoff(); err != nil {
			t.Fatal(err)
		}

		resCh := make(chan error, 1)
		go func() {
			lk, lerr := waitForParentCommitAcquireLockAndExit(0, hf, appDir, 10*time.Second)
			if lk != nil {
				lk.Release()
			}
			resCh <- lerr
		}()

		time.Sleep(120 * time.Millisecond)
		// 模拟父进程 12 秒超时，向交接文件写出 canceled
		if err := writeElevatedHandoffState(hf, handoffStateCanceled); err != nil {
			t.Fatal(err)
		}
		select {
		case herr := <-resCh:
			if herr == nil {
				t.Fatal("regression #4: helper must abort when canceled while waiting for UpdateLock!")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("regression #4: helper did not promptly abort after canceled written during UpdateLock wait")
		}
		if rec, ok := readElevatedHandoffHelper(hf); !ok || rec.State != handoffHelperStateAborted {
			t.Fatalf("regression #4: expected helper state=aborted, got ok=%v rec=%+v", ok, rec)
		}
	}

	// #5 & #7 回归：提权助手识别 targetDir 内主 EXE 自动脱离重执 + 目标用户环境块构造验证
	if runtime.GOOS == "windows" {
		targetDir := filepath.Join(t.TempDir(), "program_files_sim")
		_ = os.MkdirAll(targetDir, 0o755)
		if !isExeInsideTargetDir(filepath.Join(targetDir, "agent_deck.exe"), targetDir) {
			t.Fatal("regression #5: expected targetDir/agent_deck.exe detected inside targetDir")
		}
		if !isExeInsideTargetDir(filepath.Join(targetDir, "sub", "agent_deck.exe"), targetDir) {
			t.Fatal("regression #5: expected nested exe detected inside targetDir")
		}
		if isExeInsideTargetDir(filepath.Join(t.TempDir(), "other", "agent_deck.exe"), targetDir) {
			t.Fatal("regression #5: unrelated exe must not be treated as inside targetDir")
		}

		// 验证 createUserEnvironmentBlock 为非提权令牌生成包含 USERPROFILE 的独立 UTF-16 环境块（#7）
		envBlock, freeEnv, envErr := testCreateCurrentUserEnvBlock()
		if envErr != nil || envBlock == nil {
			t.Fatalf("regression #7: createUserEnvironmentBlock failed: err=%v", envErr)
		}
		defer freeEnv()
		if !utf16EnvBlockHasKey(envBlock, "USERPROFILE") {
			t.Fatal("regression #7: expected user environment block to contain USERPROFILE")
		}
	}
}

func utf16EnvBlockHasKey(block *uint16, wantKey string) bool {
	if block == nil {
		return false
	}
	prefix := strings.ToUpper(wantKey) + "="
	const maxWords = 1 << 20
	words := unsafe.Slice(block, maxWords)
	start := 0
	for i := 0; i < len(words); i++ {
		if words[i] != 0 {
			continue
		}
		if i == start {
			break // 双 NUL 结束
		}
		entry := decodeUTF16ASCIIPrefix(words[start:i])
		if strings.HasPrefix(strings.ToUpper(entry), prefix) {
			return true
		}
		start = i + 1
	}
	return false
}

func decodeUTF16ASCIIPrefix(u []uint16) string {
	b := make([]byte, 0, len(u))
	for _, c := range u {
		if c < 128 {
			b = append(b, byte(c))
		} else {
			b = append(b, '?')
		}
	}
	return string(b)
}
