package registry

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

func TestCatalogCountAndLocaleCachedSnapshot(t *testing.T) {
	prevLocale := i18n.Active()
	defer i18n.SetActive(prevLocale)

	i18n.SetActive("en")
	en1 := Catalog()
	en2 := Catalog()
	if CatalogCount() != len(en1) || len(en1) == 0 {
		t.Fatalf("CatalogCount()=%d len(Catalog())=%d", CatalogCount(), len(en1))
	}
	if &en1[0] != &en2[0] {
		t.Fatal("expected repeated Catalog() calls under same locale to reuse cached snapshot backing array")
	}

	i18n.SetActive("zh-Hans")
	zh := Catalog()
	if len(zh) != len(en1) {
		t.Fatalf("locale switch changed catalog length: en=%d zh=%d", len(en1), len(zh))
	}
	if &zh[0] == &en1[0] {
		t.Fatal("expected locale change to invalidate cached Catalog() snapshot")
	}

	// 验证驱动注册版本递增会触发缓存失效
	beforeVer := contract.DefaultRegistry.Version()
	if drv, ok := contract.DefaultRegistry.Get("claude"); ok {
		contract.DefaultRegistry.Register(drv)
		if contract.DefaultRegistry.Version() <= beforeVer {
			t.Fatalf("expected DefaultRegistry.Version() to increment on Register")
		}
		zhAfter := Catalog()
		if &zhAfter[0] == &zh[0] {
			t.Fatal("expected driver registration to invalidate cached Catalog() snapshot")
		}
	}
}

type stubMetaVaultBackend struct {
	mu            sync.Mutex
	accounts      []SavedOAuthAccount
	listFullCalls int
	listMetaCalls int
	saveCalls     int
}

func (b *stubMetaVaultBackend) ListSavedAccounts() ([]SavedOAuthAccount, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.listFullCalls++
	return append([]SavedOAuthAccount(nil), b.accounts...), nil
}

func (b *stubMetaVaultBackend) ListSavedAccountMetas() ([]SavedOAuthAccount, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.listMetaCalls++
	out := make([]SavedOAuthAccount, len(b.accounts))
	for i, acc := range b.accounts {
		acc.Files = nil
		out[i] = acc
	}
	return out, nil
}

func (b *stubMetaVaultBackend) SaveSavedAccount(acc SavedOAuthAccount) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.saveCalls++
	for i := range b.accounts {
		if b.accounts[i].ID == acc.ID {
			b.accounts[i] = acc
			return nil
		}
	}
	b.accounts = append(b.accounts, acc)
	return nil
}

func (b *stubMetaVaultBackend) UpdateSavedAccountNote(string, string) error   { return nil }
func (b *stubMetaVaultBackend) TouchSavedAccountUsed(string, time.Time) error { return nil }
func (b *stubMetaVaultBackend) DeleteSavedAccount(string) error               { return nil }

func TestListSavedAccountMetasZeroDPAPIAndDedup(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Now().UTC()
	backend := &stubMetaVaultBackend{
		accounts: []SavedOAuthAccount{
			{
				ID:          "acc-existing",
				AgentID:     "claude",
				EnvID:       "windows",
				Account:     "alice@example.com",
				Note:        "keep-note",
				Fingerprint: "fp-alice",
				SavedAt:     now,
				LastUsedAt:  now,
				Files:       []SavedOAuthFile{{RelKey: ".claude/.credentials.json", Content: "secret"}},
			},
		},
	}
	RegisterAccountVaultBackend(dataDir, backend)
	t.Cleanup(func() { RegisterAccountVaultBackend(dataDir, nil) })

	metas, err := ListSavedAccountMetas(dataDir)
	if err != nil {
		t.Fatalf("ListSavedAccountMetas: %v", err)
	}
	if len(metas) != 1 || metas[0].ID != "acc-existing" || metas[0].Files != nil {
		t.Fatalf("unexpected metas: %+v", metas)
	}
	if backend.listFullCalls != 0 || backend.listMetaCalls != 1 {
		t.Fatalf("expected meta-only query without full decryption: full=%d meta=%d", backend.listFullCalls, backend.listMetaCalls)
	}

	// upsertSavedAccounts 去重应走元数据查询路径，零全量解密，并保留原 ID 与备注
	err = upsertSavedAccounts(dataDir, []SavedOAuthAccount{
		{
			ID:          "acc-new-dup",
			AgentID:     "claude",
			EnvID:       "windows",
			Account:     "alice@example.com",
			Fingerprint: "fp-alice",
			SavedAt:     now.Add(time.Minute),
			LastUsedAt:  now.Add(time.Minute),
			Files:       []SavedOAuthFile{{RelKey: ".claude/.credentials.json", Content: "updated-secret"}},
		},
	})
	if err != nil {
		t.Fatalf("upsertSavedAccounts: %v", err)
	}
	if backend.listFullCalls != 0 {
		t.Fatalf("expected 0 full decrypt calls during upsert dedup, got %d", backend.listFullCalls)
	}
	if len(backend.accounts) != 1 || backend.accounts[0].ID != "acc-existing" || backend.accounts[0].Note != "keep-note" {
		t.Fatalf("expected deduped account preserving ID/Note, got %+v", backend.accounts)
	}
}

type countingReaderAt struct {
	data      []byte
	bytesRead int
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := bytes.NewReader(c.data).ReadAt(p, off)
	c.bytesRead += n
	return n, err
}

func buildSyntheticPE(magic, subsystem uint16) []byte {
	const peOffset = 0x80
	buf := make([]byte, peOffset+256)
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[0x3c:0x40], peOffset)
	copy(buf[peOffset:], []byte{'P', 'E', 0, 0})
	// SizeOfOptionalHeader at COFF offset 16 => PE offset 20
	binary.LittleEndian.PutUint16(buf[peOffset+20:peOffset+22], 112)
	opt := buf[peOffset+24:]
	binary.LittleEndian.PutUint16(opt[0:2], magic)
	binary.LittleEndian.PutUint16(opt[68:70], subsystem)
	return buf
}

func TestParsePESubsystemMinimalReaderAndCache(t *testing.T) {
	guiPE32 := buildSyntheticPE(peOptionalHeaderMagic32, peSubsystemWindowsGUI)
	r1 := &countingReaderAt{data: guiPE32}
	sub, ok := parsePESubsystem(r1)
	if !ok || sub != peSubsystemWindowsGUI {
		t.Fatalf("PE32 GUI parse failed: sub=%d ok=%v", sub, ok)
	}
	if r1.bytesRead > 160 {
		t.Fatalf("expected <=160 bytes read, got %d", r1.bytesRead)
	}

	cuiPE64 := buildSyntheticPE(peOptionalHeaderMagic64, 3)
	r2 := &countingReaderAt{data: cuiPE64}
	sub, ok = parsePESubsystem(r2)
	if !ok || sub != 3 {
		t.Fatalf("PE32+ CUI parse failed: sub=%d ok=%v", sub, ok)
	}
	if r2.bytesRead > 160 {
		t.Fatalf("expected <=160 bytes read, got %d", r2.bytesRead)
	}

	if _, ok := parsePESubsystem(bytes.NewReader([]byte("not a pe file"))); ok {
		t.Fatal("expected invalid data rejected")
	}

	exePath := filepath.Join(t.TempDir(), "sample.exe")
	if err := os.WriteFile(exePath, guiPE32, 0o600); err != nil {
		t.Fatal(err)
	}
	isGUI, known := isPEWindowsGUIExecutableCached(exePath)
	if !known || !isGUI {
		t.Fatalf("expected GUI=true known=true, got gui=%v known=%v", isGUI, known)
	}
	// 修改文件尺寸与时间戳后应重新解析为 CUI
	if err := os.WriteFile(exePath, append(cuiPE64, 0, 1, 2, 3), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(exePath, future, future)
	isGUI, known = isPEWindowsGUIExecutableCached(exePath)
	if !known || isGUI {
		t.Fatalf("expected GUI=false known=true after binary update, got gui=%v known=%v", isGUI, known)
	}
}

func TestBuildWSLEnvLookupSingleflight(t *testing.T) {
	InvalidateWSLEnvCache()
	defer InvalidateWSLEnvCache()

	origFn := probeLiveWSLEnvFn
	defer func() { probeLiveWSLEnvFn = origFn }()

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	probeLiveWSLEnvFn = func(env envscan.Environment) map[string]string {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return map[string]string{"PATH": "/usr/local/bin:/usr/bin"}
	}

	env := envscan.Environment{
		ID:      "wsl:Ubuntu:tester",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu",
		HomeDir: t.TempDir(),
	}

	const workers = 8
	var wg sync.WaitGroup
	results := make([]string, workers)
	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			lookup := buildWSLEnvLookup(env)
			if lookup != nil {
				results[idx] = lookup("PATH")
			}
		}()
	}

	<-started
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce %d concurrent probes into 1, got %d", workers, got)
	}
	for i, v := range results {
		if v != "/usr/local/bin:/usr/bin" {
			t.Fatalf("worker %d got unexpected PATH %q", i, v)
		}
	}
}

func TestAgentFileCacheAndPrecomputedProfileHashes(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "settings.json")
	if err := os.WriteFile(p, append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"model":"a"}`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	b1, err := readCachedFileTrimBOM(p)
	if err != nil || string(b1) != `{"model":"a"}` {
		t.Fatalf("readCachedFileTrimBOM 1: %q err=%v", string(b1), err)
	}
	b2, err := readCachedFileTrimBOM(p)
	if err != nil || string(b2) != `{"model":"a"}` {
		t.Fatalf("readCachedFileTrimBOM 2: %q err=%v", string(b2), err)
	}
	InvalidateAgentFileCache(p)
	if err := os.WriteFile(p, []byte(`{"model":"b"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b3, err := readCachedFileTrimBOM(p)
	if err != nil || string(b3) != `{"model":"b"}` {
		t.Fatalf("readCachedFileTrimBOM after invalidate: %q err=%v", string(b3), err)
	}

	prof := ConfigProfile{
		ID:      "p1",
		AgentID: "claude",
		EnvID:   "windows",
		Files: []ConfigProfileFile{
			{Role: "settings", RelPath: ".claude/settings.json", Format: formats.FormatJSON, Exists: true, Content: `{"model":"b"}`},
		},
	}
	populateConfigProfileFileHashes(&prof)
	if len(prof.FileHashes) != 1 {
		t.Fatalf("expected 1 precomputed file hash, got %+v", prof.FileHashes)
	}
	liveHashes := map[string]string{
		profileFileStableKey(prof.Files[0]): ComputeConfigFilesFingerprint(prof.Files),
	}
	if !profileMatchesPrecomputedFileHashes(prof, liveHashes) {
		t.Fatal("expected precomputed file hashes to match live hashes")
	}
	liveHashes[profileFileStableKey(prof.Files[0])] = "mismatch"
	if profileMatchesPrecomputedFileHashes(prof, liveHashes) {
		t.Fatal("expected mismatched live hash to return false")
	}
}

func TestLocalCLIVersionProbeCache(t *testing.T) {
	ClearLocalVersionProbeCache()
	defer ClearLocalVersionProbeCache()

	bin := filepath.Join(t.TempDir(), "fake_cli")
	if err := os.WriteFile(bin, []byte("v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, key, cacheable, hit := lookupLocalCLIVersionCache(bin)
	if !cacheable || hit {
		t.Fatalf("expected initial miss & cacheable=true, got cacheable=%v hit=%v", cacheable, hit)
	}
	storeLocalCLIVersionCache(key, "1.2.3", "fake_cli 1.2.3")

	ver, raw, _, _, hit2 := lookupLocalCLIVersionCache(bin)
	if !hit2 || ver != "1.2.3" || raw != "fake_cli 1.2.3" {
		t.Fatalf("expected cache hit, got hit=%v ver=%q raw=%q", hit2, ver, raw)
	}

	// 二进制更新后 mtime/size 变化必须自动失效
	if err := os.WriteFile(bin, []byte("v2-updated"), 0o700); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(bin, future, future)
	if _, _, _, _, hit3 := lookupLocalCLIVersionCache(bin); hit3 {
		t.Fatal("expected cache miss after binary modification")
	}

	ClearLatestVersionCache()
}

func TestAgentFileCachePreservesWSLCaseSensitivity(t *testing.T) {
	// Windows WSL UNC paths map to case-sensitive Linux ext4; host/distro fold, Linux tail keeps exact case.
	kUpper := cleanComparePathForOS(`\\wsl.localhost\Ubuntu\home\Alice\.claude\settings.json`, true)
	kLower := cleanComparePathForOS(`\\wsl.localhost\Ubuntu\home\alice\.claude\settings.json`, true)
	if kUpper == kLower {
		t.Fatalf("distinct case-sensitive WSL paths collided on one cache key: %q", kUpper)
	}

	kHostCase := cleanComparePathForOS(`\\WSL.LOCALHOST\ubuntu\home\Alice\.claude\settings.json`, true)
	if kHostCase != kUpper {
		t.Fatalf("WSL UNC host/distro casing should normalize to same key: got %q, want %q", kHostCase, kUpper)
	}

	kLegacyUpper := cleanComparePathForOS(`\\wsl$\Ubuntu-24.04\home\Alice\.codex\config.toml`, true)
	kLegacyLower := cleanComparePathForOS(`\\wsl$\Ubuntu-24.04\home\alice\.codex\config.toml`, true)
	if kLegacyUpper == kLegacyLower {
		t.Fatalf("distinct \\\\wsl$ paths collided on one cache key: %q", kLegacyUpper)
	}

	kExtUNCUpper := cleanComparePathForOS(`\\?\UNC\wsl.localhost\Ubuntu\home\Alice\.claude\settings.json`, true)
	if kExtUNCUpper != kUpper {
		t.Fatalf("extended WSL UNC path should normalize consistently: got %q, want %q", kExtUNCUpper, kUpper)
	}

	// Native Windows drive paths remain case-insensitive.
	winA := cleanComparePathForOS(`C:\Users\Alice\.claude\settings.json`, true)
	winB := cleanComparePathForOS(`c:\users\alice\.claude\settings.json`, true)
	if winA != winB {
		t.Fatalf("native Windows paths should normalize case-insensitively: %q vs %q", winA, winB)
	}
}
