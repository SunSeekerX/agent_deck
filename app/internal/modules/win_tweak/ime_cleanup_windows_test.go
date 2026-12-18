//go:build windows

package wintweak

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	winreg "golang.org/x/sys/windows/registry"
)

func newIsolatedIMERegistryScope(t *testing.T) (string, imeCleanupScope) {
	t.Helper()
	base := fmt.Sprintf(`Software\AgentDeck_IMESandboxTest_%d_%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() {
		_ = deleteKeyRecursive(winreg.CURRENT_USER, base)
	})
	return base, imeCleanupScope{
		UserProfilePath:    base + `\User Profile`,
		PreloadPath:        base + `\Preload`,
		CTFTipPath:         base + `\CTF\TIP`,
		CTFAssemblyPath:    base + `\CTF\SortOrder\AssemblyItem`,
		CTFAssembliesPath:  base + `\CTF\Assemblies`,
		CTFSortLangPath:    base + `\CTF\SortOrder\Language`,
		DesktopPath:        base + `\Desktop`,
		DesktopMuiPath:     base + `\Desktop\MuiCached`,
		UseWinLangCmdlets:  false,
		UnloadLiveHKLs:     false,
		DisableActiveUIChk: true,
		OverrideActiveUIID: 0x0804,
	}
}

func TestRealWindowsRegistryIMECleanupAndIncrementalRollbackPreservesLaterSettings(t *testing.T) {
	_, scope := newIsolatedIMERegistryScope(t)
	wb := &windowsBackend{}
	ctx := context.Background()
	snapDir := t.TempDir()

	// 1. 写入真实 HKCU 隔离沙盒树：包含简体、英语、台湾繁体、zh-CHT、显示覆盖锁定及同键无关设置 HttpAcceptLanguageOptOut
	if err := writeRegMultiStringsChecked(winreg.CURRENT_USER, scope.UserProfilePath, "Languages", []string{
		"zh-Hans-CN", "zh-Hant-TW", "en-US", "zh-CHT",
	}); err != nil {
		t.Fatalf("seed Languages: %v", err)
	}
	if err := writeRegMultiStringsChecked(winreg.CURRENT_USER, scope.DesktopPath, "PreferredUILanguages", []string{"zh-CN"}); err != nil {
		t.Fatalf("seed PreferredUILanguages: %v", err)
	}
	tipTradPath := scope.CTFTipPath + `\{531FDEBF-9B4C-4A43-A2AA-960E8FCDC732}\LanguageProfile\0x00000404\{B2F9C502-1742-11D4-9790-0080C882687E}`
	tipSimpPath := scope.CTFTipPath + `\{81D4E9C9-1D3B-41BC-9E6C-4B40BF79E35E}\LanguageProfile\0x00000804\{FA550B04-5AD7-411F-A5AC-CA038EC515D7}`
	asmTradPath := scope.CTFAssemblyPath + `\0x00000404\{34745C63-B2F0-4784-8B67-5E12C8701A31}\00000000`

	seedOps := []RegOp{
		{Root: "HKCU", Path: scope.UserProfilePath, Name: "WindowsOverride", Kind: RegSZ, StringValue: "zh-Hant-TW"},
		{Root: "HKCU", Path: scope.UserProfilePath, Name: "InputMethodOverride", Kind: RegSZ, StringValue: "0404:{531FDEBF-9B4C-4A43-A2AA-960E8FCDC732}{B2F9C502-1742-11D4-9790-0080C882687E}"},
		{Root: "HKCU", Path: scope.UserProfilePath, Name: "HttpAcceptLanguageOptOut", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: scope.UserProfilePath + `\zh-Hans-CN`, Name: "0804:{81D4E9C9-1D3B-41BC-9E6C-4B40BF79E35E}{FA550B04-5AD7-411F-A5AC-CA038EC515D7}", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: scope.UserProfilePath + `\en-US`, Name: "0409:00000409", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: scope.UserProfilePath + `\zh-Hant-TW`, Name: "0404:{531FDEBF-9B4C-4A43-A2AA-960E8FCDC732}{B2F9C502-1742-11D4-9790-0080C882687E}", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: scope.UserProfilePath + `\zh-CHT`, Name: "0404:00000404", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: scope.PreloadPath, Name: "1", Kind: RegSZ, StringValue: "00000804"},
		{Root: "HKCU", Path: scope.PreloadPath, Name: "2", Kind: RegSZ, StringValue: "00000404"},
		{Root: "HKCU", Path: scope.PreloadPath, Name: "3", Kind: RegSZ, StringValue: "00000409"},
		{Root: "HKCU", Path: tipTradPath, Name: "Enable", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: tipSimpPath, Name: "Enable", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: asmTradPath, Name: "CLSID", Kind: RegSZ, StringValue: "{531FDEBF-9B4C-4A43-A2AA-960E8FCDC732}"},
		{Root: "HKCU", Path: scope.CTFSortLangPath, Name: "00000000", Kind: RegSZ, StringValue: "00000404"},
		{Root: "HKCU", Path: scope.CTFSortLangPath, Name: "00000001", Kind: RegSZ, StringValue: "00000804"},
		{Root: "HKCU", Path: scope.CTFSortLangPath, Name: "00000002", Kind: RegSZ, StringValue: "00000409"},
	}
	if err := wb.ApplyRegOps(seedOps); err != nil {
		t.Fatalf("seed winreg sandbox: %v", err)
	}

	// 2. 真实探测与执行增量清理
	stBefore := probeExtraTraditionalIMEScoped(scope)
	if !stBefore.Supported || !stBefore.HasExtraTraditional || !stBefore.HasWinUIOverrideLock {
		t.Fatalf("unexpected probe before clean: %+v", stBefore)
	}
	cleanRes, err := cleanExtraTraditionalIMEScoped(ctx, snapDir, scope, probeExtraTraditionalIMEScoped(scope))
	if err != nil {
		t.Fatalf("cleanExtraTraditionalIMEScoped: %v", err)
	}
	if cleanRes.SnapshotMeta.SnapPath == "" || !cleanRes.RequiresSignOut {
		t.Fatalf("expected snapshot and RequiresSignOut=true (due to WindowsOverride), got %+v", cleanRes)
	}

	stAfterClean := probeExtraTraditionalIMEScoped(scope)
	if !stAfterClean.Supported || stAfterClean.HasExtraTraditional {
		t.Fatalf("expected clean state after cleanup, got %+v", stAfterClean)
	}
	langsClean, _ := readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.UserProfilePath, "Languages")
	if strings.Join(langsClean, ",") != "zh-Hans-CN,en-US" {
		t.Fatalf("expected Languages=[zh-Hans-CN, en-US], got %v", langsClean)
	}
	winOvClean, _ := wb.ReadRegValue("HKCU", scope.UserProfilePath, "WindowsOverride")
	imOvClean, _ := wb.ReadRegValue("HKCU", scope.UserProfilePath, "InputMethodOverride")
	if winOvClean.StringValue != "zh-CN" || !strings.HasPrefix(imOvClean.StringValue, "0804:") {
		t.Fatalf("expected overrides switched to zh-CN / 0804:*, got winOv=%q imOv=%q", winOvClean.StringValue, imOvClean.StringValue)
	}
	if exists, _ := wb.RegKeyExists("HKCU", scope.UserProfilePath+`\zh-Hant-TW`); exists {
		t.Fatalf("expected zh-Hant-TW subkey deleted")
	}
	if exists, _ := wb.RegKeyExists("HKCU", scope.UserProfilePath+`\zh-CHT`); exists {
		t.Fatalf("expected zh-CHT subkey deleted (P2-10)")
	}
	tipEnAfter, _ := wb.ReadRegValue("HKCU", tipTradPath, "Enable")
	if !tipEnAfter.ValExisted || tipEnAfter.DWORDValue != 0 {
		t.Fatalf("expected Traditional CTF TIP Enable=0, got %+v", tipEnAfter)
	}

	// 3. 模拟次日用户新增日语输入法 ja-JP (00000411) 并修改同级隐私开关 HttpAcceptLanguageOptOut=0（P1-2 核心验证！）
	if err := writeRegMultiStringsChecked(winreg.CURRENT_USER, scope.UserProfilePath, "Languages", []string{
		"zh-Hans-CN", "en-US", "ja-JP",
	}); err != nil {
		t.Fatalf("add ja-JP to Languages: %v", err)
	}
	if err := wb.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: scope.UserProfilePath, Name: "HttpAcceptLanguageOptOut", Kind: RegDWORD, DWORDValue: 0},
		{Root: "HKCU", Path: scope.UserProfilePath + `\ja-JP`, Name: "0411:{03B5835F-F03C-411B-9CE2-AA23E1171E36}{A76C93D9-5523-4E90-AAFA-4DB112F9AC76}", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: scope.PreloadPath, Name: "3", Kind: RegSZ, StringValue: "00000411"},
		{Root: "HKCU", Path: scope.CTFSortLangPath, Name: "00000002", Kind: RegSZ, StringValue: "00000411"},
	}); err != nil {
		t.Fatalf("simulate next-day ja-JP & privacy edit: %v", err)
	}

	// 4. 执行真实增量回滚：繁体项必须按原顺位恢复，且次日新增的日语 ja-JP 与 HttpAcceptLanguageOptOut=0 必须 100% 完好保留！
	if _, err := restoreExtraTraditionalIMEScoped(ctx, cleanRes.SnapshotMeta.SnapPath, snapDir, scope); err != nil {
		t.Fatalf("restoreExtraTraditionalIMEScoped: %v", err)
	}

	langsRestored, _ := readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.UserProfilePath, "Languages")
	wantLangs := "zh-Hans-CN,zh-Hant-TW,en-US,zh-CHT,ja-JP"
	if strings.Join(langsRestored, ",") != wantLangs {
		t.Fatalf("P1-2 incremental rollback Languages=%v, want %s", langsRestored, wantLangs)
	}
	optOut, _ := wb.ReadRegValue("HKCU", scope.UserProfilePath, "HttpAcceptLanguageOptOut")
	if !optOut.ValExisted || optOut.DWORDValue != 0 {
		t.Fatalf("P1-2 regression: sibling HttpAcceptLanguageOptOut=0 was overwritten by rollback: %+v", optOut)
	}
	jaSub, _ := wb.RegKeyExists("HKCU", scope.UserProfilePath+`\ja-JP`)
	chtTwSub, _ := wb.RegKeyExists("HKCU", scope.UserProfilePath+`\zh-Hant-TW`)
	chtSub, _ := wb.RegKeyExists("HKCU", scope.UserProfilePath+`\zh-CHT`)
	if !jaSub || !chtTwSub || !chtSub {
		t.Fatalf("expected ja-JP, zh-Hant-TW, zh-CHT subkeys all present after rollback, got ja=%v tw=%v cht=%v", jaSub, chtTwSub, chtSub)
	}
	preloadsRestored, _ := readSortedNumericRegStrings(winreg.CURRENT_USER, scope.PreloadPath)
	var preloadVals []string
	for _, item := range preloadsRestored {
		preloadVals = append(preloadVals, item.Value)
	}
	if strings.Join(preloadVals, ",") != "00000804,00000404,00000409,00000411" {
		t.Fatalf("unexpected Preload after incremental rollback: %v", preloadVals)
	}
	tipEnRestored, _ := wb.ReadRegValue("HKCU", tipTradPath, "Enable")
	winOvRestored, _ := wb.ReadRegValue("HKCU", scope.UserProfilePath, "WindowsOverride")
	if tipEnRestored.DWORDValue != 1 || winOvRestored.StringValue != "zh-Hant-TW" {
		t.Fatalf("expected TIP Enable=1 and WindowsOverride=zh-Hant-TW restored, got tip=%+v winOv=%+v", tipEnRestored, winOvRestored)
	}
}

func TestRealWindowsRegistryResidual0C04AndAllTraditionalPreloadFallback(t *testing.T) {
	_, scope := newIsolatedIMERegistryScope(t)
	wb := &windowsBackend{}
	ctx := context.Background()
	snapDir := t.TempDir()

	// P2-7 + P2-10 真实沙盒回归：
	// 用户语言列表仅有简体 zh-Hans-CN（无任何繁体语言），但残留香港 CTF 0x00000c04，且 Preload 与 SortOrder 全是繁体项
	if err := writeRegMultiStringsChecked(winreg.CURRENT_USER, scope.UserProfilePath, "Languages", []string{"zh-Hans-CN"}); err != nil {
		t.Fatalf("seed Languages: %v", err)
	}
	tipHKPath := scope.CTFTipPath + `\{531FDEBF-9B4C-4A43-A2AA-960E8FCDC732}\LanguageProfile\0x00000c04\{B2F9C502-1742-11D4-9790-0080C882687E}`
	if err := wb.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: scope.PreloadPath, Name: "1", Kind: RegSZ, StringValue: "00000404"},
		{Root: "HKCU", Path: scope.CTFSortLangPath, Name: "00000000", Kind: RegSZ, StringValue: "00000c04"},
		{Root: "HKCU", Path: tipHKPath, Name: "Enable", Kind: RegDWORD, DWORDValue: 1},
	}); err != nil {
		t.Fatalf("seed residual 0c04 & all-trad preload: %v", err)
	}

	res, err := cleanExtraTraditionalIMEScoped(ctx, snapDir, scope, probeExtraTraditionalIMEScoped(scope))
	if err != nil {
		t.Fatalf("cleanExtraTraditionalIMEScoped: %v", err)
	}

	// P2-10：过滤后 Preload 与 SortOrder 不可跳过不改，必须安全回退为简体 00000804
	preloadsAfter, _ := readSortedNumericRegStrings(winreg.CURRENT_USER, scope.PreloadPath)
	sortAfter, _ := readSortedNumericRegStrings(winreg.CURRENT_USER, scope.CTFSortLangPath)
	if len(preloadsAfter) != 1 || preloadsAfter[0].Value != "00000804" {
		t.Fatalf("P2-10 regression: all-Traditional Preload must fallback to [00000804], got %+v", preloadsAfter)
	}
	if len(sortAfter) != 1 || sortAfter[0].Value != "00000804" {
		t.Fatalf("P2-10 regression: all-Traditional SortOrder must fallback to [00000804], got %+v", sortAfter)
	}

	// P2-7：回滚后绝不可凭空往语言列表中塞入台湾繁体 zh-Hant-TW，且 Preload/CTF 残留精确复原
	if _, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, snapDir, scope); err != nil {
		t.Fatalf("restoreExtraTraditionalIMEScoped: %v", err)
	}
	langsAfterRb, _ := readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.UserProfilePath, "Languages")
	if strings.Join(langsAfterRb, ",") != "zh-Hans-CN" {
		t.Fatalf("P2-7 regression: rollback fabricated unexpected language in Languages=%v", langsAfterRb)
	}
	preloadsRb, _ := readSortedNumericRegStrings(winreg.CURRENT_USER, scope.PreloadPath)
	if len(preloadsRb) != 1 || preloadsRb[0].Value != "00000404" {
		t.Fatalf("expected Preload restored to [00000404], got %+v", preloadsRb)
	}
	hkEn, _ := wb.ReadRegValue("HKCU", tipHKPath, "Enable")
	if hkEn.DWORDValue != 1 {
		t.Fatalf("expected 0x00000c04 TIP Enable=1 restored, got %+v", hkEn)
	}
}

func TestRealWindowsPowerShellEnvelopeAndRegexParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 真实调用 Windows powershell.exe 验证 UTF-8 BOM JSON 信封往返及 Go/PS 简繁正则严格同构（含 zh-CHT）
	samples := []string{
		"zh-Hans", "zh-Hans-CN", "zh-CN", "zh-SG", "zh-CHS",
		"zh-Hant", "zh-Hant-TW", "zh-Hant-HK", "zh-TW", "zh-HK", "zh-MO", "zh-CHT",
		"en-US", "ja-JP", "zh-Latn",
	}
	body := fmt.Sprintf(`
  $tags = @('zh-Hans','zh-Hans-CN','zh-CN','zh-SG','zh-CHS','zh-Hant','zh-Hant-TW','zh-Hant-HK','zh-TW','zh-HK','zh-MO','zh-CHT','en-US','ja-JP','zh-Latn')
  $res = @{}
  foreach ($tag in $tags) {
    $res[$tag] = @{
      trad = [bool]($tag -match %s)
      simp = [bool]($tag -match %s)
    }
  }
  $payload = $res
`, psQuote(psTradLangRegex), psQuote(psSimpLangRegex))

	var psOut map[string]struct {
		Trad bool `json:"trad"`
		Simp bool `json:"simp"`
	}
	if err := runUserContextPSJSON(ctx, body, &psOut); err != nil {
		t.Fatalf("runUserContextPSJSON on real powershell.exe failed: %v", err)
	}
	for _, tag := range samples {
		got, ok := psOut[tag]
		if !ok {
			t.Fatalf("missing tag %q in PowerShell output", tag)
		}
		goTrad := IsTraditionalChineseLangTag(tag)
		goSimp := IsSimplifiedChineseLangTag(tag)
		if got.Trad != goTrad || got.Simp != goSimp {
			t.Fatalf("Go vs PowerShell regex mismatch on %q: Go(trad=%v,simp=%v) != PS(trad=%v,simp=%v)",
				tag, goTrad, goSimp, got.Trad, got.Simp)
		}
	}

	// 只读探测当前宿主机真实状态（零写入），确保无报错且极速完成
	start := time.Now()
	hostState := ProbeExtraTraditionalIME()
	if hostState.Error != "" {
		t.Fatalf("ProbeExtraTraditionalIME on live host returned error: %s", hostState.Error)
	}
	t.Logf("Live host ProbeExtraTraditionalIME elapsed=%v supported=%v hasExtra=%v kept=%v",
		time.Since(start), hostState.Supported, hostState.HasExtraTraditional, hostState.KeptLangTags)

	// 验证原生 SystemParametersInfoW(SPI_SETLANGTOGGLE) 返回值检查在真实 Windows 会话下无报错（不改动任何注册表值）
	if err := reloadSystemLanguageToggleHotkeys(); err != nil {
		t.Fatalf("reloadSystemLanguageToggleHotkeys on live Windows session failed: %v", err)
	}
}
