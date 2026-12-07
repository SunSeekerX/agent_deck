package disklens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestScanTreeFinalizeSortFlattenAndInstantDelete(t *testing.T) {
	target := ScanTarget{
		ID:       "drive:c:",
		Kind:     TargetDrive,
		Label:    "C:",
		Path:     `C:\`,
		OSFamily: "windows11",
	}
	tree := NewScanTree(target, EngineWalk, 32)
	users := tree.AddChild(0, "Users", FlagDir, 100, 0, 0)
	me := tree.AddChild(users, "ssx", FlagDir, 100, 0, 0)
	appData := tree.AddChild(me, "AppData", FlagDir, 100, 0, 0)
	local := tree.AddChild(appData, "Local", FlagDir, 100, 0, 0)
	nvidia := tree.AddChild(local, "NVIDIA", FlagDir, 100, 0, 0)
	dxcache := tree.AddChild(nvidia, "DXCache", FlagDir, 200, 0, 0)
	tree.AddChild(dxcache, "shader1.bin", 0, 200, 500<<20, 500<<20)
	tree.AddChild(dxcache, "shader2.bin", 0, 210, 300<<20, 300<<20)

	proj := tree.AddChild(me, "code", FlagDir, 150, 0, 0)
	nm := tree.AddChild(proj, "node_modules", FlagDir, 150, 0, 0)
	tree.AddChild(nm, "bundle.js", 0, 150, 1200<<20, 1200<<20)
	// 硬链接重复文件：逻辑 1200MB 但物理占用为 0
	tree.AddChild(nm, "bundle_hardlink.js", FlagHardlink, 150, 1200<<20, 0)

	tree.Finalize()

	// 验证自底向上聚合（硬链接不重复计物理占用）
	wantAlloc := int64(2000 << 20)
	if tree.Nodes[0].AllocSize != wantAlloc {
		t.Fatalf("root AllocSize = %d, want %d", tree.Nodes[0].AllocSize, wantAlloc)
	}
	if tree.Nodes[0].FileCount != 4 {
		t.Fatalf("root FileCount = %d, want 4", tree.Nodes[0].FileCount)
	}
	if got := tree.FullPath(dxcache); got != `C:\Users\ssx\AppData\Local\NVIDIA\DXCache` {
		t.Fatalf("FullPath = %q", got)
	}

	// 验证默认物理占用降序：me 下 code (1200MB) 应排在 AppData (800MB) 前面
	children := tree.ChildrenOf(me, SortByAlloc, false)
	if len(children) != 2 || tree.NodeName(children[0]) != "code" || tree.NodeName(children[1]) != "AppData" {
		t.Fatalf("unexpected child order under me: %v", children)
	}

	// 验证 TopFiles 自动排除次级硬链接
	if len(tree.TopFiles) != 3 || tree.TopFiles[0].Name != "bundle.js" {
		t.Fatalf("unexpected TopFiles: %+v", tree.TopFiles)
	}

	// 验证展开与 FlattenVisible
	expanded := map[uint32]bool{users: true, me: true}
	rows := tree.FlattenVisible(0, expanded, "", FilterSafetyAll, 0, SortByAlloc, false, "zh-Hans", 100)
	if len(rows) != 4 {
		t.Fatalf("expected 4 visible rows, got %d", len(rows))
	}

	// 验证删除 DXCache 后祖先链瞬时扣减，无需全盘重扫
	tree.MarkDeleted(dxcache)
	wantAfter := int64(1200 << 20)
	if tree.Nodes[0].AllocSize != wantAfter {
		t.Fatalf("after MarkDeleted root AllocSize = %d, want %d", tree.Nodes[0].AllocSize, wantAfter)
	}
	if tree.Nodes[0].FileCount != 2 {
		t.Fatalf("after MarkDeleted root FileCount = %d, want 2", tree.Nodes[0].FileCount)
	}
}

func TestWireProtocolRoundTrip(t *testing.T) {
	target := ScanTarget{
		ID:       "wsl:ubuntu",
		Kind:     TargetWSL,
		Label:    "WSL · Ubuntu",
		Path:     "/",
		Distro:   "Ubuntu",
		OSFamily: "ubuntu",
	}
	src := NewScanTree(target, EngineWSLHelper, 16)
	home := src.AddChild(0, "home", FlagDir, 100, 0, 0)
	user := src.AddChild(home, "ssx", FlagDir, 100, 0, 0)
	cache := src.AddChild(user, ".cache", FlagDir|FlagHidden, 200, 0, 0)
	src.AddChild(cache, "model.gguf", 0, 300, 4<<30, 4<<30)
	src.Finalize()

	var buf bytes.Buffer
	ww, err := NewWireWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	_ = ww.WriteProgress(1, 3, 4<<30, 0.5)
	if err := ww.WriteTree(src); err != nil {
		t.Fatal(err)
	}
	_ = ww.WriteVolume(100<<30, 40<<30, 2)
	if err := ww.WriteDone(42); err != nil {
		t.Fatal(err)
	}

	progCalls := 0
	dst, volTotal, volFree, err := ReadWireStream(&buf, target, EngineWSLHelper, func(p ScanProgress) {
		progCalls++
	})
	if err != nil {
		t.Fatal(err)
	}
	dst.Finalize()
	if progCalls != 1 {
		t.Fatalf("expected 1 progress callback, got %d", progCalls)
	}
	if volTotal != 100<<30 || volFree != 40<<30 || dst.SkippedDirs != 2 {
		t.Fatalf("volume metadata mismatch: total=%d free=%d skip=%d", volTotal, volFree, dst.SkippedDirs)
	}
	if dst.Nodes[0].AllocSize != 4<<30 {
		t.Fatalf("decoded root AllocSize = %d, want %d", dst.Nodes[0].AllocSize, int64(4<<30))
	}
	if dst.ElapsedMs != 42 {
		t.Fatalf("decoded ElapsedMs = %d, want 42", dst.ElapsedMs)
	}

	// 验证零序列化 Bulk Arena 传输帧（用于本地提权 MFT Named Pipe 直传，接收端无需再次 Finalize）
	var bulkBuf bytes.Buffer
	bww, err := NewWireWriter(&bulkBuf)
	if err != nil {
		t.Fatal(err)
	}
	if err := bww.WriteTreeBulk(src); err != nil {
		t.Fatal(err)
	}
	if err := bww.WriteDone(19); err != nil {
		t.Fatal(err)
	}
	bdst, _, _, bulkMode, err := readWireStreamEx(&bulkBuf, target, EngineMFT, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bulkMode {
		t.Fatalf("expected bulkFinalized=true for WriteTreeBulk")
	}
	if len(bdst.Nodes) != len(src.Nodes) || bdst.Nodes[0].AllocSize != 4<<30 || len(bdst.TopFiles) != 1 || bdst.ElapsedMs != 19 {
		t.Fatalf("bulk decoded mismatch: nodes=%d alloc=%d top=%d ms=%d", len(bdst.Nodes), bdst.Nodes[0].AllocSize, len(bdst.TopFiles), bdst.ElapsedMs)
	}
}

func TestRulesOnlineZstdManifestAndAttribution(t *testing.T) {
	tmpDir := t.TempDir()
	rm := NewRuleManager(tmpDir)
	st := rm.Status("")
	if st.BuiltinRules < 50 || st.BuiltinApps < 30 {
		t.Fatalf("builtin rules unexpectedly small: %+v", st)
	}

	// 准备一份在线 Zstd 压缩规则包 + manifest.json，验证 ETag 与 SHA256 闭环
	onlineBundle := RuleBundle{
		SchemaVersion: 1,
		Version:       "2026.12.99.1",
		Apps: map[string]AppMeta{
			"acme_studio": {
				Name:                map[string]string{"zh-Hans": "Acme 工作室", "en": "Acme Studio"},
				Vendor:              "Acme",
				Category:            "tool",
				Icon:                "tool",
				DetectUninstallKeys: []string{"Acme Studio"},
			},
		},
		Rules: []FolderRule{
			{
				ID:       "acme_cache_win",
				AppID:    "acme_studio",
				OS:       "windows",
				Paths:    []string{`C:\Users\tester\AppData\Local\AcmeStudio`},
				Role:     RoleCache,
				Safety:   SafetySafe,
				Leftover: true,
				Note:     map[string]string{"zh-Hans": "Acme 本地缓存", "en": "Acme local cache"},
			},
		},
	}
	rawJSON, _ := json.Marshal(onlineBundle)
	var zstBuf bytes.Buffer
	enc, _ := zstd.NewWriter(&zstBuf)
	_, _ = enc.Write(rawJSON)
	_ = enc.Close()
	sum := sha256.Sum256(zstBuf.Bytes())
	shaHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			if r.Header.Get("If-None-Match") == `"v99"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v99"`)
			_ = json.NewEncoder(w).Encode(RulesManifest{
				SchemaVersion: 1,
				Version:       "2026.12.99.1",
				RulesURL:      srv.URL + "/rules.json.zst",
				SHA256:        shaHex,
				EntryCount:    1,
			})
		case "/rules.json.zst":
			_, _ = w.Write(zstBuf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	updated, ver, err := rm.CheckAndFetchOnline(context.Background(), srv.URL+"/manifest.json")
	if err != nil || !updated || ver != "2026.12.99.1" {
		t.Fatalf("first CheckAndFetchOnline = (%v, %q, %v)", updated, ver, err)
	}
	// 第二次应命中 ETag 304
	updated2, _, err2 := rm.CheckAndFetchOnline(context.Background(), srv.URL+"/manifest.json")
	if err2 != nil || updated2 {
		t.Fatalf("second CheckAndFetchOnline expected 304 not updated, got (%v, %v)", updated2, err2)
	}

	// 添加一条用户自定义标注
	if err := rm.AddOrUpdateUserRule(UserRuleInput{
		Path:    `C:\Users\tester\CustomBox`,
		OS:      "windows",
		AppName: "My Custom Tool",
		Role:    RoleUserData,
		Safety:  SafetyCaution,
		Note:    "My local files",
	}); err != nil {
		t.Fatal(err)
	}

	// 构建模拟 Windows 树并执行归属 + 疑似卸载残留识别
	target := ScanTarget{Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(target, EngineWalk, 32)
	users := tree.AddChild(0, "Users", FlagDir, 0, 0, 0)
	tester := tree.AddChild(users, "tester", FlagDir, 0, 0, 0)
	appData := tree.AddChild(tester, "AppData", FlagDir, 0, 0, 0)
	local := tree.AddChild(appData, "Local", FlagDir, 0, 0, 0)
	acme := tree.AddChild(local, "AcmeStudio", FlagDir, 0, 0, 0)
	tree.AddChild(acme, "cache.bin", 0, 0, 200<<20, 200<<20)
	custom := tree.AddChild(tester, "CustomBox", FlagDir, 0, 0, 0)
	tree.AddChild(custom, "doc.zip", 0, 0, 50<<20, 50<<20)
	nm := tree.AddChild(tester, "node_modules", FlagDir, 0, 0, 0)
	tree.AddChild(nm, "a.js", 0, 0, 100<<20, 100<<20)
	tree.Finalize()

	// 模拟已构建注册表索引但未安装 Acme Studio -> 应标记为疑似卸载残留
	localIdx := &LocalAppIndex{Populated: true}
	ae := NewAttributionEngine(rm, localIdx, "windows")
	ae.ApplyToTree(tree)

	acmeAttr := tree.NodeAttr(acme)
	if acmeAttr == nil || acmeAttr.AppID != "acme_studio" || !acmeAttr.IsLeftover {
		t.Fatalf("expected AcmeStudio online leftover attribution, got %+v", acmeAttr)
	}
	if len(tree.Leftovers) != 1 || tree.Leftovers[0].NodeIdx != acme {
		t.Fatalf("expected 1 leftover entry, got %+v", tree.Leftovers)
	}
	customAttr := tree.NodeAttr(custom)
	if customAttr == nil || customAttr.Source != "user" || customAttr.AppName != "My Custom Tool" {
		t.Fatalf("expected user custom attribution, got %+v", customAttr)
	}
	nmAttr := tree.NodeAttr(nm)
	if nmAttr == nil || nmAttr.Role != RoleBuild || nmAttr.Safety != SafetySafe {
		t.Fatalf("expected node_modules heuristic attribution, got %+v", nmAttr)
	}

	// 验证 WSL 归属（含 ~ 展开与内置 WSL 规则）
	wslTarget := ScanTarget{Kind: TargetWSL, Path: "/", Distro: "Ubuntu"}
	wtree := NewScanTree(wslTarget, EngineWSLHelper, 16)
	h := wtree.AddChild(0, "home", FlagDir, 0, 0, 0)
	u := wtree.AddChild(h, "ssx", FlagDir, 0, 0, 0)
	vs := wtree.AddChild(u, ".vscode-server", FlagDir, 0, 0, 0)
	wtree.AddChild(vs, "bin.tar", 0, 0, 300<<20, 300<<20)
	wtree.Finalize()
	wae := NewAttributionEngine(rm, nil, "wsl")
	wae.ApplyToTree(wtree)
	if attr := wtree.NodeAttr(vs); attr == nil || attr.AppID != "vscode" || attr.Safety != SafetySafe {
		t.Fatalf("expected WSL .vscode-server attribution, got %+v", attr)
	}
}

func TestProtectedPathsAndLocalWalk(t *testing.T) {
	if !IsProtectedPath(`C:\`, false) || !IsProtectedPath(`C:\Windows`, false) || !IsProtectedPath(`C:\Users\ssx`, false) || !IsProtectedPath(`C:\Users\ssx\AppData\Local`, false) {
		t.Fatal("expected Windows critical roots to be protected")
	}
	if IsProtectedPath(`C:\Users\ssx\AppData\Local\Temp`, false) {
		t.Fatal("Temp folder should be deletable")
	}
	if !IsProtectedPath("/", true) || !IsProtectedPath("/usr", true) || !IsProtectedPath("/home/ssx", true) {
		t.Fatal("expected WSL critical roots to be protected")
	}
	if IsProtectedPath("/home/ssx/.cache/pip", true) {
		t.Fatal("WSL pip cache should be deletable")
	}

	// 实测本地临时目录并发遍历
	tmp := t.TempDir()
	sub := filepath.Join(tmp, "alpha", "beta")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "big.dat"), make([]byte, 128*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, err := ScanWindowsWalk(context.Background(), TargetForFolder(tmp), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if tree.Nodes[0].LogicalSize < 128*1024 || tree.Nodes[0].FileCount != 1 {
		t.Fatalf("walk result unexpected: logic=%d files=%d", tree.Nodes[0].LogicalSize, tree.Nodes[0].FileCount)
	}
}

func TestLiveWindowsAndWSLScanSmoke(t *testing.T) {
	if os.Getenv("RUN_LIVE_DISK_SMOKE") != "1" {
		t.Skip("set RUN_LIVE_DISK_SMOKE=1 to run live host Windows/WSL disk smoke benchmark")
	}
	targets := DiscoverTargets(true)
	if len(targets) == 0 {
		t.Fatal("DiscoverTargets returned 0 targets")
	}
	t.Logf("Discovered %d targets (elevated=%v):", len(targets), IsProcessElevated())
	for _, tg := range targets {
		t.Logf("  - [%s] %s path=%s fs=%s used=%s/%s vhdx=%s (%s) mft=%v",
			tg.Kind, tg.Label, tg.Path, tg.FileSystem,
			FormatBytes(tg.UsedBytes), FormatBytes(tg.TotalBytes),
			tg.VHDXPath, FormatBytes(tg.VHDXPhysical), tg.SupportsMFT)
	}

	rm := NewRuleManager("")
	localApps := BuildLocalAppIndex()
	t.Logf("LocalAppIndex loaded %d installed Windows apps", len(localApps.Apps))

	// 测试真实 Windows 图标提取（找一个带 DisplayIcon 的已装软件）
	extractedIcons := 0
	for _, app := range localApps.Apps {
		spec := firstNonEmptyTest(app.DisplayIcon, app.ExePath)
		if spec == "" {
			continue
		}
		if pngBytes, err := ExtractIconPNG(spec); err == nil && len(pngBytes) > 100 {
			t.Logf("Extracted real PNG icon for %q (%s): %d bytes", app.DisplayName, spec, len(pngBytes))
			extractedIcons++
			if extractedIcons >= 3 {
				break
			}
		}
	}
	if extractedIcons == 0 {
		t.Log("warning: no native exe icons extracted on this host")
	}

	// 测试真实 Windows Win32 并发遍历（扫当前仓库目录，安全快速）
	repoTarget := TargetForFolder(`D:\code\ssx\agent_deck`)
	winTree, err := ScanWindowsWalk(context.Background(), repoTarget, ScanOptions{})
	if err != nil {
		t.Fatalf("ScanWindowsWalk repo failed: %v", err)
	}
	aeWin := NewAttributionEngine(rm, localApps, "windows")
	aeWin.ApplyToTree(winTree)
	t.Logf("Win32 parallel walk of %s: %d nodes, %d files, alloc=%s, elapsed=%dms",
		repoTarget.Path, len(winTree.Nodes), winTree.Nodes[0].FileCount, FormatBytes(winTree.Nodes[0].AllocSize), winTree.ElapsedMs)

	// 测试真实 WSL 内嵌静态 Linux Helper 极速扫描（扫第一个非 docker 的 WSL 发行版的 /home，快速验证完整二进制管道）
	for _, tg := range targets {
		if tg.Kind == TargetWSL && !tg.IsDockerManaged {
			wslSub := tg
			wslSub.Path = "/home"
			wslTree, werr := ScanWSL(context.Background(), wslSub, ScanOptions{ExcludeWSLMnt: true})
			if werr != nil {
				t.Fatalf("ScanWSL(%s /home) failed: %v", tg.Distro, werr)
			}
			aeWSL := NewAttributionEngine(rm, nil, "wsl")
			aeWSL.ApplyToTree(wslTree)
			t.Logf("WSL native helper scan of %s /home: engine=%s nodes=%d files=%d alloc=%s elapsed=%dms attrs=%d warnings=%v",
				tg.Distro, wslTree.Engine, len(wslTree.Nodes), wslTree.Nodes[0].FileCount,
				FormatBytes(wslTree.Nodes[0].AllocSize), wslTree.ElapsedMs, len(wslTree.Attributions), wslTree.Warnings)
			if wslTree.Engine != EngineWSLHelper {
				t.Fatalf("expected EngineWSLHelper, got %s (warnings=%v)", wslTree.Engine, wslTree.Warnings)
			}
			if wslTree.VHDX != nil {
				t.Logf("  VHDX physical=%s, scanned=/home %s", FormatBytes(wslTree.VHDX.PhysicalBytes), FormatBytes(wslTree.Nodes[0].AllocSize))
			}
			break
		}
	}

	// 若当前测试进程已具备管理员权限，实测一块真实本地 NTFS 卷的 $MFT 直读性能（优先选最小容量的 NTFS 盘）
	if IsProcessElevated() {
		var smallestNTFS *ScanTarget
		for i := range targets {
			tg := &targets[i]
			if tg.Kind == TargetDrive && tg.SupportsMFT {
				if smallestNTFS == nil || tg.TotalBytes < smallestNTFS.TotalBytes {
					smallestNTFS = tg
				}
			}
		}
		if smallestNTFS != nil {
			mftTree, merr := ScanNTFSMFT(context.Background(), *smallestNTFS, ScanOptions{})
			if merr != nil {
				t.Fatalf("ScanNTFSMFT(%s) failed: %v", smallestNTFS.Path, merr)
			}
			aeMFT := NewAttributionEngine(rm, localApps, "windows")
			aeMFT.ApplyToTree(mftTree)
			t.Logf("REAL NTFS $MFT scan of %s (used=%s): nodes=%d files=%d dirs=%d alloc=%s logic=%s elapsed=%dms attrs=%d apps=%d leftovers=%d",
				smallestNTFS.Path, FormatBytes(smallestNTFS.UsedBytes),
				len(mftTree.Nodes), mftTree.Nodes[0].FileCount, mftTree.Nodes[0].DirCount,
				FormatBytes(mftTree.Nodes[0].AllocSize), FormatBytes(mftTree.Nodes[0].LogicalSize),
				mftTree.ElapsedMs, len(mftTree.Attributions), len(mftTree.AppAggregates), len(mftTree.Leftovers))
		}
	}
}

func TestLiveBrowseListCreateRenameAndSinglePathAttribution(t *testing.T) {
	tmp := t.TempDir()
	tgt := TargetForFolder(tmp)
	rm := NewRuleManager("")
	ae := NewAttributionEngine(rm, nil, "windows")

	createdDir, err := CreateFolder(context.Background(), tgt, tmp, "node_modules")
	if err != nil {
		t.Fatalf("CreateFolder failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "demo.bin"), make([]byte, 16*1024), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := ListDirectory(context.Background(), tgt, tmp, ae)
	if err != nil {
		t.Fatalf("ListDirectory failed: %v", err)
	}
	SortBrowseEntries(entries, SortByName, true)
	if len(entries) != 2 || !entries[0].IsDir || entries[0].Name != "node_modules" {
		t.Fatalf("unexpected browse entries: %+v", entries)
	}
	if entries[0].Attr == nil || entries[0].Attr.Safety != SafetySafe {
		t.Fatalf("expected node_modules attributed as SafetySafe in live browse mode, got %+v", entries[0].Attr)
	}

	renamed, err := RenameItem(context.Background(), tgt, createdDir, "vendor_cache")
	if err != nil {
		t.Fatalf("RenameItem failed: %v", err)
	}
	if filepath.Base(renamed) != "vendor_cache" {
		t.Fatalf("unexpected renamed path: %s", renamed)
	}

	if err := ValidateEntryName("../evil", false); err == nil {
		t.Fatalf("expected path traversal rejected")
	}
	if err := ValidateEntryName("bad:name", false); err == nil {
		t.Fatalf("expected illegal Windows char rejected")
	}

	crumbs := BrowseBreadcrumbs(ScanTarget{Kind: TargetDrive, Path: `C:\`}, `C:\Users\ssx\AppData`)
	if len(crumbs) != 4 || crumbs[0].FullPath != `C:\` || crumbs[3].FullPath != `C:\Users\ssx\AppData` {
		t.Fatalf("unexpected Windows breadcrumbs: %+v", crumbs)
	}
	if parent, ok := ParentDirPath(ScanTarget{Kind: TargetDrive, Path: `C:\`}, `C:\Users`); !ok || parent != `C:\` {
		t.Fatalf("unexpected parent dir: %q %v", parent, ok)
	}
	if _, ok := ParentDirPath(ScanTarget{Kind: TargetDrive, Path: `C:\`}, `C:\`); ok {
		t.Fatalf("expected root to have no parent")
	}

	wslTgt := ScanTarget{Kind: TargetWSL, Distro: "Ubuntu-22.04", Path: "/"}
	wslCrumbs := BrowseBreadcrumbs(wslTgt, "/home/ssx/.cache")
	if len(wslCrumbs) != 4 || wslCrumbs[0].FullPath != "/" || wslCrumbs[3].FullPath != "/home/ssx/.cache" {
		t.Fatalf("unexpected WSL breadcrumbs: %+v", wslCrumbs)
	}
}

func firstNonEmptyTest(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func TestAuditRulesToolchainSafetyNotSafe(t *testing.T) {
	rm := NewRuleManager("")
	winEnv := map[string]string{
		"USERPROFILE":  `C:\Users\tester`,
		"LOCALAPPDATA": `C:\Users\tester\AppData\Local`,
		"APPDATA":      `C:\Users\tester\AppData\Roaming`,
		"PROGRAMDATA":  `C:\ProgramData`,
	}
	aeWin := NewAttributionEngineWithEnv(rm, nil, "windows", winEnv)
	chocoLib := aeWin.MatchSinglePath(`C:\ProgramData\chocolatey\lib`, true, 100<<20)
	if chocoLib == nil || chocoLib.Safety == SafetySafe {
		t.Fatalf("chocolatey\\lib must NOT be SafetySafe, got %+v", chocoLib)
	}
	chocoCache := aeWin.MatchSinglePath(`C:\ProgramData\chocolatey\cache`, true, 100<<20)
	if chocoCache == nil || chocoCache.Safety != SafetySafe {
		t.Fatalf("chocolatey\\cache should remain SafetySafe, got %+v", chocoCache)
	}

	aeWSL := NewAttributionEngine(rm, nil, "wsl")
	nvmRoot := aeWSL.MatchSinglePath("/home/tester/.nvm", true, 500<<20)
	if nvmRoot == nil || nvmRoot.Safety == SafetySafe {
		t.Fatalf("~/.nvm must NOT be SafetySafe, got %+v", nvmRoot)
	}
	nvmCache := aeWSL.MatchSinglePath("/home/tester/.nvm/.cache", true, 50<<20)
	if nvmCache == nil || nvmCache.Safety != SafetySafe {
		t.Fatalf("~/.nvm/.cache should remain SafetySafe, got %+v", nvmCache)
	}
	uvEnv := aeWSL.MatchSinglePath("/home/tester/.local/share/uv", true, 500<<20)
	if uvEnv == nil || uvEnv.Safety == SafetySafe {
		t.Fatalf("~/.local/share/uv must NOT be SafetySafe, got %+v", uvEnv)
	}
	uvCache := aeWSL.MatchSinglePath("/home/tester/.cache/uv", true, 200<<20)
	if uvCache == nil || uvCache.Safety != SafetySafe {
		t.Fatalf("~/.cache/uv should remain SafetySafe, got %+v", uvCache)
	}
}

func TestAuditShortManifestSHANoPanic(t *testing.T) {
	tmpDir := t.TempDir()
	rm := NewRuleManager(tmpDir)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(RulesManifest{
				SchemaVersion: 1,
				Version:       "2026.12.99.2",
				RulesURL:      srv.URL + "/rules.json",
				SHA256:        "x",
				EntryCount:    1,
			})
		case "/rules.json":
			_, _ = w.Write([]byte(`{"schema_version":1,"version":"2026.12.99.2","apps":{},"rules":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	updated, _, err := rm.CheckAndFetchOnline(context.Background(), srv.URL+"/manifest.json")
	if err == nil || updated {
		t.Fatalf("expected SHA256 mismatch error without panic, got updated=%v err=%v", updated, err)
	}
}

func TestAuditHardlinkPrimaryDeletionTransfersAlloc(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineMFT, 16)
	dirA := tree.AddChild(0, "dirA", FlagDir, 100, 0, 0)
	dirB := tree.AddChild(0, "dirB", FlagDir, 100, 0, 0)
	link1 := tree.AddChild(dirA, "primary.bin", 0, 100, 100<<20, 100<<20)
	link2 := tree.AddChild(dirB, "secondary.bin", FlagHardlink, 100, 100<<20, 0)
	tree.RegisterHardlinkGroup([]uint32{link1, link2})
	tree.Finalize()

	if tree.Nodes[0].AllocSize != 100<<20 {
		t.Fatalf("initial root alloc = %d, want %d", tree.Nodes[0].AllocSize, int64(100<<20))
	}

	// 验证 Bulk Wire 协议完整保留 HardlinkGroups
	var bulkBuf bytes.Buffer
	ww, err := NewWireWriter(&bulkBuf)
	if err != nil {
		t.Fatal(err)
	}
	if err := ww.WriteTreeBulk(tree); err != nil {
		t.Fatal(err)
	}
	_ = ww.WriteDone(1)
	decoded, _, _, _, err := readWireStreamEx(&bulkBuf, tgt, EngineMFT, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 删除主计费路径 link1 后，物理占用应自动过户给尚存链接 link2，整树占用仍为 100 MiB
	decoded.MarkDeleted(link1)
	if decoded.Nodes[0].AllocSize != 100<<20 {
		t.Fatalf("after deleting primary hardlink, root alloc = %d, want %d", decoded.Nodes[0].AllocSize, int64(100<<20))
	}
	if decoded.Nodes[link2].AllocSize != 100<<20 || decoded.Nodes[link2].IsHardlink() {
		t.Fatalf("surviving hardlink should become primary with 100 MiB alloc, got alloc=%d hardlink=%v",
			decoded.Nodes[link2].AllocSize, decoded.Nodes[link2].IsHardlink())
	}
	if decoded.Nodes[dirB].AllocSize != 100<<20 {
		t.Fatalf("dirB alloc = %d, want %d", decoded.Nodes[dirB].AllocSize, int64(100<<20))
	}

	// 再删除最后一个存活链接 link2，整树占用归零
	decoded.MarkDeleted(link2)
	if decoded.Nodes[0].AllocSize != 0 {
		t.Fatalf("after deleting last hardlink, root alloc = %d, want 0", decoded.Nodes[0].AllocSize)
	}
}

func TestAuditZeroAllocSparseNotReplacedByLogical(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineWalk, 16)
	dir := tree.AddChild(0, "data", FlagDir, 100, 0, 0)
	sparse := tree.AddChild(dir, "sparse_1g.img", FlagSparse, 100, 1<<30, 0)
	realFile := tree.AddChild(dir, "real_1m.bin", 0, 100, 1<<20, 1<<20)
	tree.Finalize()

	if len(tree.TopFiles) < 2 {
		t.Fatalf("expected 2 TopFiles, got %d", len(tree.TopFiles))
	}
	if tree.TopFiles[0].NodeIdx != realFile {
		t.Fatalf("real 1 MiB file must rank above 0-alloc 1 GiB sparse file, got TopFiles[0]=%+v", tree.TopFiles[0])
	}
	if tree.TopFiles[1].NodeIdx != sparse || tree.TopFiles[1].AllocSize != 0 || tree.TopFiles[1].RootPercent != 0 {
		t.Fatalf("0-alloc sparse file must keep AllocSize=0 and RootPercent=0, got %+v", tree.TopFiles[1])
	}
}

func TestAuditMarkDeletedReplaceSubtreeResortAndMutations(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineWalk, 16)
	dirA := tree.AddChild(0, "dirA", FlagDir, 100, 0, 0)
	big := tree.AddChild(dirA, "big.bin", 0, 100, 999, 999)
	tree.AddChild(dirA, "tiny.bin", 0, 100, 1, 1)
	dirB := tree.AddChild(0, "dirB", FlagDir, 100, 0, 0)
	tree.AddChild(dirB, "mid.bin", 0, 100, 500, 500)
	tree.Finalize()

	chBefore := tree.ChildrenOf(0, SortByAlloc, false)
	if len(chBefore) != 2 || chBefore[0] != dirA || chBefore[1] != dirB {
		t.Fatalf("unexpected initial order: %v", chBefore)
	}

	// 删除 big.bin 后 dirA 变为 1，dirB 为 500，默认子链顺序必须自动重排为 [dirB, dirA]
	tree.MarkDeleted(big)
	chAfter := tree.ChildrenOf(0, SortByAlloc, false)
	if len(chAfter) != 2 || chAfter[0] != dirB || chAfter[1] != dirA {
		t.Fatalf("expected [dirB(%d), dirA(%d)] after MarkDeleted, got %v", dirB, dirA, chAfter)
	}

	// 验证 ReplaceSubtree 将 dirA 增大回 800 后再次自动重排为 [dirA, dirB]
	sub := NewScanTree(tgt, EngineWalk, 4)
	sub.AddChild(0, "huge.bin", 0, 200, 800, 800)
	sub.Finalize()
	tree.ReplaceSubtree(dirA, sub)
	chAfterReplace := tree.ChildrenOf(0, SortByAlloc, false)
	if len(chAfterReplace) != 2 || chAfterReplace[0] != dirA || chAfterReplace[1] != dirB {
		t.Fatalf("expected [dirA(%d), dirB(%d)] after ReplaceSubtree, got %v", dirA, dirB, chAfterReplace)
	}

	// 验证 FindNodeByPath + RenameNode + AddDirChild（包含根目录直接子项 parent==0）
	found, ok := tree.FindNodeByPath(`C:\dirB`)
	if !ok || found != dirB {
		t.Fatalf("FindNodeByPath(C:\\dirB) = (%d, %v), want (%d, true)", found, ok, dirB)
	}
	if !tree.RenameNode(dirB, "dirB_renamed") {
		t.Fatal("RenameNode failed")
	}
	if got := tree.FullPath(dirB); got != `C:\dirB_renamed` {
		t.Fatalf("after RenameNode FullPath = %q", got)
	}
	newChild, added := tree.AddDirChild(0, "fresh_root_dir", 300)
	if !added || tree.FullPath(newChild) != `C:\fresh_root_dir` {
		t.Fatalf("AddDirChild failed: idx=%d added=%v", newChild, added)
	}
}

func TestAuditSafeReclaimableBytesCachedO1(t *testing.T) {
	rm := NewRuleManager("")
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineWalk, 16)
	users := tree.AddChild(0, "Users", FlagDir, 0, 0, 0)
	u := tree.AddChild(users, "tester", FlagDir, 0, 0, 0)
	nm := tree.AddChild(u, "node_modules", FlagDir, 0, 0, 0)
	tree.AddChild(nm, "pkg.js", 0, 0, 200<<20, 200<<20)
	nestedNM := tree.AddChild(nm, "node_modules", FlagDir, 0, 0, 0)
	tree.AddChild(nestedNM, "inner.js", 0, 0, 50<<20, 50<<20)
	tree.Finalize()

	ae := NewAttributionEngine(rm, nil, "windows")
	ae.ApplyToTree(tree)

	want := int64(250 << 20)
	if tree.SafeReclaimableBytes != want {
		t.Fatalf("SafeReclaimableBytes = %d, want %d (must deduplicate nested safe dirs)", tree.SafeReclaimableBytes, want)
	}
	tree.MarkDeleted(nm)
	if tree.SafeReclaimableBytes != 0 {
		t.Fatalf("after MarkDeleted SafeReclaimableBytes = %d, want 0", tree.SafeReclaimableBytes)
	}
}

func TestAuditWSLPathPreservesBackslashWhitespaceAndCaseRules(t *testing.T) {
	wslTgt := ScanTarget{ID: "wsl:ubuntu", Kind: TargetWSL, Distro: "Ubuntu", Path: "/"}
	if err := ValidateEntryName(`foo\bar `, true); err != nil {
		t.Fatalf("WSL must allow backslash and trailing space in filename, got %v", err)
	}
	if got := NormalizeBrowsePath(wslTgt, `/home/u/foo\bar `); got != `/home/u/foo\bar ` {
		t.Fatalf("NormalizeBrowsePath mangled WSL path: %q", got)
	}

	tree := NewScanTree(wslTgt, EngineWSLHelper, 8)
	home := tree.AddChild(0, "home", FlagDir, 0, 0, 0)
	u := tree.AddChild(home, "u", FlagDir, 0, 0, 0)
	weird := tree.AddChild(u, `a\b `, 0, 0, 4096, 4096)
	tree.Finalize()
	if got := tree.FullPath(weird); got != `/home/u/a\b ` {
		t.Fatalf("WSL FullPath mangled: %q", got)
	}
	if idx, ok := tree.FindNodeByPath(`/home/u/a\b `); !ok || idx != weird {
		t.Fatalf("WSL FindNodeByPath failed: (%d, %v)", idx, ok)
	}

	// #25: WSL 用户规则严格区分大小写，不互相覆盖
	rm := NewRuleManager(t.TempDir())
	if err := rm.AddOrUpdateUserRule(UserRuleInput{
		Path:    "/home/u/Data",
		OS:      "wsl",
		AppName: "UpperData",
		Role:    RoleUserData,
		Safety:  SafetyCaution,
	}); err != nil {
		t.Fatal(err)
	}
	if err := rm.AddOrUpdateUserRule(UserRuleInput{
		Path:    "/home/u/data",
		OS:      "wsl",
		AppName: "LowerData",
		Role:    RoleCache,
		Safety:  SafetySafe,
	}); err != nil {
		t.Fatal(err)
	}
	st := rm.Status("")
	if st.UserRules != 2 {
		t.Fatalf("expected 2 distinct case-sensitive WSL user rules, got %d", st.UserRules)
	}
}

func TestAuditVHDXReclaimableSubdirNotInflated(t *testing.T) {
	// 扫描 WSL 子目录 /home/u/project（仅占 1 GiB），实际整个 ext4 卷已用 40 GiB，VHDX 物理 50 GiB
	subTgt := ScanTarget{
		ID: "wsl:ubuntu:/home/u/project", Kind: TargetWSL, Distro: "Ubuntu", Path: "/home/u/project",
		VHDXPhysical: 50 << 30,
		TotalBytes:   256 << 30,
		UsedBytes:    40 << 30,
		FreeBytes:    216 << 30,
	}
	tree := NewScanTree(subTgt, EngineWSLHelper, 8)
	tree.AddChild(0, "app.bin", 0, 0, 1<<30, 1<<30)
	tree.VHDX = &VHDXSummary{Distro: "Ubuntu"}
	tree.Finalize()
	if tree.VHDX.LogicalUsedBytes != 40<<30 {
		t.Fatalf("LogicalUsedBytes = %d, want 40 GiB from kernel ext4 stats", tree.VHDX.LogicalUsedBytes)
	}
	if tree.VHDX.ReclaimableBytes != 10<<30 {
		t.Fatalf("ReclaimableBytes = %d, want 10 GiB (not 49 GiB!)", tree.VHDX.ReclaimableBytes)
	}

	// 若未获取到卷级容量且扫描的是子目录，绝不能用子目录大小减去 VHDX 大小制造虚高可回收空间
	noVolTarget := subTgt
	noVolTarget.TotalBytes, noVolTarget.UsedBytes, noVolTarget.FreeBytes = 0, 0, 0
	treeNoVol := NewScanTree(noVolTarget, EngineWSLHelper, 8)
	treeNoVol.AddChild(0, "app.bin", 0, 0, 1<<30, 1<<30)
	treeNoVol.VHDX = &VHDXSummary{Distro: "Ubuntu"}
	treeNoVol.Finalize()
	if treeNoVol.VHDX.ReclaimableBytes != 0 {
		t.Fatalf("subdir scan without volume stats must not fabricate ReclaimableBytes, got %d", treeNoVol.VHDX.ReclaimableBytes)
	}
}

func TestFlattenVisibleSafetyFastPathRespectsRootIdx(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineWalk, 32)
	dirA := tree.AddChild(0, "dirA", FlagDir, 100, 0, 0)
	childA1 := tree.AddChild(dirA, "cacheA", FlagDir, 100, 0, 0)
	tree.AddChild(childA1, "a1.tmp", 0, 100, 50<<20, 50<<20)
	deletedA := tree.AddChild(dirA, "deletedCache", FlagDir, 100, 0, 0)
	tree.AddChild(deletedA, "gone.tmp", 0, 100, 80<<20, 80<<20)

	dirB := tree.AddChild(0, "dirB", FlagDir, 100, 0, 0)
	childB1 := tree.AddChild(dirB, "cacheB", FlagDir, 100, 0, 0)
	tree.AddChild(childB1, "b1.tmp", 0, 100, 90<<20, 90<<20)
	tree.Finalize()

	addAttr := func(idx uint32, safety SafetyLevel, name string) {
		ai := int32(len(tree.Attributions))
		tree.Attributions = append(tree.Attributions, Attribution{
			AppID:   "app_" + name,
			AppName: name,
			Safety:  safety,
		})
		tree.Nodes[idx].AttrIdx = ai
		tree.AttributedNodes = append(tree.AttributedNodes, idx)
	}
	// Mark dirA itself, its child, a deleted child, and sibling dirB's child all as SafetySafe
	addAttr(dirA, SafetySafe, "DirASafe")
	addAttr(childA1, SafetySafe, "ChildASafe")
	addAttr(deletedA, SafetySafe, "DeletedASafe")
	addAttr(childB1, SafetySafe, "SiblingBSafe")
	tree.MarkDeleted(deletedA)

	rows := tree.FlattenVisible(dirA, nil, "", FilterSafetySafe, 0, SortByAlloc, false, "en", 100)
	if len(rows) != 1 || rows[0].NodeIdx != childA1 {
		t.Fatalf("FlattenVisible(rootIdx=dirA, SafetySafe) leaked or missed nodes: got %+v, want only [%d]", rows, childA1)
	}

	// Root drill (rootIdx=0) should see dirA, childA1, and childB1 (but not deletedA)
	allRows := tree.FlattenVisible(0, nil, "", FilterSafetySafe, 0, SortByAlloc, false, "en", 100)
	if len(allRows) != 3 {
		t.Fatalf("FlattenVisible(rootIdx=0, SafetySafe) got %d rows: %+v, want 3", len(allRows), allRows)
	}
	for _, r := range allRows {
		if r.NodeIdx == deletedA {
			t.Fatalf("deleted node %d leaked into FlattenVisible", deletedA)
		}
	}
}

func TestFlattenVisibleSearchFoldAncestorAndPathSep(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineWalk, 32)
	alpha := tree.AddChild(0, "AlphaProject", FlagDir, 100, 0, 0)
	nested := tree.AddChild(alpha, "NestedDir", FlagDir, 100, 0, 0)
	leaf := tree.AddChild(nested, "Report.TXT", 0, 100, 4096, 4096)
	beta := tree.AddChild(0, "BetaOther", FlagDir, 100, 0, 0)
	tree.AddChild(beta, "other.bin", 0, 100, 8192, 8192)
	tree.Finalize()

	// Case-insensitive match on ancestor includes its descendants via ancestorMatched
	rows := tree.FlattenVisible(0, nil, "alphaproj", FilterSafetyAll, 0, SortByAlloc, false, "en", 100)
	found := map[uint32]bool{}
	for _, r := range rows {
		found[r.NodeIdx] = true
	}
	if !found[alpha] || !found[nested] || !found[leaf] || found[beta] {
		t.Fatalf("ancestorMatched search unexpected rows: %+v", rows)
	}

	// Path separator query matches full path across segments
	sepRows := tree.FlattenVisible(0, nil, `alphaproject\nesteddir`, FilterSafetyAll, 0, SortByAlloc, false, "en", 100)
	foundSep := map[uint32]bool{}
	for _, r := range sepRows {
		foundSep[r.NodeIdx] = true
	}
	if !foundSep[nested] || !foundSep[leaf] || foundSep[alpha] || foundSep[beta] {
		t.Fatalf("path-sep search unexpected rows: %+v", sepRows)
	}

	// Respects rootIdx boundary during filtered DFS
	subRows := tree.FlattenVisible(beta, nil, "report", FilterSafetyAll, 0, SortByAlloc, false, "en", 100)
	if len(subRows) != 0 {
		t.Fatalf("expected 0 matches under beta for 'report', got %+v", subRows)
	}
}

func TestComputeTopFilesInlineHeapOrderAndCap(t *testing.T) {
	tgt := ScanTarget{ID: "drive:d:", Kind: TargetDrive, Path: `D:\`}
	tree := NewScanTree(tgt, EngineWalk, 512)
	dir := tree.AddChild(0, "bulk", FlagDir, 100, 0, 0)
	for i := 1; i <= 500; i++ {
		sz := int64((i * 37) % 500)
		if sz == 0 {
			sz = 500
		}
		tree.AddChild(dir, fmt.Sprintf("f_%03d.bin", i), 0, 100, sz*1024, sz*1024)
	}
	tree.Finalize()
	top := tree.ComputeTopFiles(10)

	if len(top) != 10 {
		t.Fatalf("len(TopFiles) = %d, want 10", len(top))
	}
	for i := 0; i < len(top); i++ {
		want := int64(500-i) * 1024
		if top[i].AllocSize != want {
			t.Fatalf("top[%d].AllocSize = %d, want %d", i, top[i].AllocSize, want)
		}
		if i > 0 && top[i-1].AllocSize < top[i].AllocSize {
			t.Fatalf("top not sorted descending at %d", i)
		}
	}
}

func TestMarkDeletedBatchOverlappingAndHardlinks(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineMFT, 32)
	dirA := tree.AddChild(0, "dirA", FlagDir, 100, 0, 0)
	fA1 := tree.AddChild(dirA, "a1.bin", 0, 100, 500, 500)
	fA2 := tree.AddChild(dirA, "a2.bin", 0, 100, 200, 200)
	dirB := tree.AddChild(0, "dirB", FlagDir, 100, 0, 0)
	hl1 := tree.AddChild(dirA, "hl_primary.bin", 0, 100, 1000, 1000)
	hl2 := tree.AddChild(dirB, "hl_second.bin", FlagHardlink, 100, 1000, 0)
	tree.RegisterHardlinkGroup([]uint32{hl1, hl2})
	keep := tree.AddChild(dirB, "keep.bin", 0, 100, 300, 300)
	tree.Finalize()

	if tree.Nodes[0].AllocSize != 2000 {
		t.Fatalf("initial alloc = %d, want 2000", tree.Nodes[0].AllocSize)
	}

	// Pass duplicate + overlapping ancestor/child indices in a single batch
	tree.MarkDeletedBatch([]uint32{fA1, dirA, dirA, fA2, hl1})

	// dirA (a1=500, a2=200) removed; hl1 transferred 1000 to surviving hl2 in dirB; keep=300 stays
	if tree.Nodes[0].AllocSize != 1300 {
		t.Fatalf("after MarkDeletedBatch root alloc = %d, want 1300", tree.Nodes[0].AllocSize)
	}
	if tree.Nodes[0].FileCount != 2 {
		t.Fatalf("after MarkDeletedBatch root FileCount = %d, want 2", tree.Nodes[0].FileCount)
	}
	if tree.Nodes[hl2].AllocSize != 1000 || tree.Nodes[hl2].IsHardlink() {
		t.Fatalf("hl2 should be promoted to primary 1000, got alloc=%d hardlink=%v", tree.Nodes[hl2].AllocSize, tree.Nodes[hl2].IsHardlink())
	}
	if len(tree.TopFiles) != 2 || tree.TopFiles[0].NodeIdx != hl2 || tree.TopFiles[1].NodeIdx != keep {
		t.Fatalf("TopFiles after batch delete = %+v, want [hl2(%d), keep(%d)]", tree.TopFiles, hl2, keep)
	}
}

func TestRenameNodePatchesTopFilesInPlace(t *testing.T) {
	tgt := ScanTarget{ID: "drive:c:", Kind: TargetDrive, Path: `C:\`}
	tree := NewScanTree(tgt, EngineWalk, 16)
	dir := tree.AddChild(0, "OldDir", FlagDir, 100, 0, 0)
	big := tree.AddChild(dir, "old_name.bin", 0, 100, 9000, 9000)
	small := tree.AddChild(0, "root_file.bin", 0, 100, 1000, 1000)
	tree.Finalize()

	if !tree.RenameNode(big, "new_name.bin") {
		t.Fatal("RenameNode(file) failed")
	}
	if tree.TopFiles[0].NodeIdx != big || tree.TopFiles[0].Name != "new_name.bin" || tree.TopFiles[0].Path != `C:\OldDir\new_name.bin` {
		t.Fatalf("TopFiles[0] not patched after file rename: %+v", tree.TopFiles[0])
	}

	if !tree.RenameNode(dir, "NewDir") {
		t.Fatal("RenameNode(dir) failed")
	}
	if tree.TopFiles[0].Path != `C:\NewDir\new_name.bin` {
		t.Fatalf("TopFiles[0] Path not patched after parent dir rename: %+v", tree.TopFiles[0])
	}
	if tree.TopFiles[1].NodeIdx != small || tree.TopFiles[1].Path != `C:\root_file.bin` {
		t.Fatalf("unrelated TopFiles[1] corrupted: %+v", tree.TopFiles[1])
	}
}

func TestCachedAttributionEngineReuseAndInvalidation(t *testing.T) {
	rm := NewRuleManager(t.TempDir())
	ae1 := CachedAttributionEngine(rm, nil, "windows")
	ae2 := CachedAttributionEngine(rm, nil, "windows")
	if ae1 == nil || ae1 != ae2 {
		t.Fatalf("expected identical cached AttributionEngine pointer for same version & osKind")
	}
	aeWSL := CachedAttributionEngine(rm, nil, "wsl")
	if aeWSL == nil || aeWSL == ae1 {
		t.Fatalf("expected distinct cached AttributionEngine for wsl vs windows")
	}

	// Mutating rules must bump version and invalidate cached engine
	vBefore := rm.Version()
	if err := rm.AddOrUpdateUserRule(UserRuleInput{
		Path:    `C:\CustomCacheTest`,
		OS:      "windows",
		AppName: "CustomCacheApp",
		Role:    RoleCache,
		Safety:  SafetySafe,
	}); err != nil {
		t.Fatal(err)
	}
	if rm.Version() <= vBefore {
		t.Fatalf("expected RuleManager version bump, before=%d after=%d", vBefore, rm.Version())
	}
	ae3 := CachedAttributionEngine(rm, nil, "windows")
	if ae3 == ae1 {
		t.Fatalf("expected cached AttributionEngine invalidated after AddOrUpdateUserRule")
	}
	if got := ae3.MatchSinglePath(`C:\CustomCacheTest`, true, 0); got == nil || got.AppName != "CustomCacheApp" {
		t.Fatalf("new cached engine missing newly added user rule: %+v", got)
	}

	// Distinct LocalAppIndex pointer must not alias nil cache entry
	localIdx := &LocalAppIndex{}
	aeWithApps := CachedAttributionEngine(rm, localIdx, "windows")
	if aeWithApps == ae3 {
		t.Fatalf("expected distinct engine for non-nil LocalAppIndex")
	}
}
