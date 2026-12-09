package winopt

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type chromiumLocalState struct {
	BackgroundMode struct {
		Enabled *bool `json:"enabled"`
	} `json:"background_mode"`
	StartupBoostEnabled *bool `json:"startup_boost_enabled"`
	PerformanceTuning   struct {
		HighEfficiencyMode struct {
			State *int `json:"state"`
		} `json:"high_efficiency_mode"`
	} `json:"performance_tuning"`
}

type chromiumPreferences struct {
	Edge struct {
		SleepingTabs struct {
			Enabled *bool `json:"enabled"`
		} `json:"sleeping_tabs"`
	} `json:"edge"`
	Extensions struct {
		Settings map[string]chromiumExtSetting `json:"settings"`
	} `json:"extensions"`
}

type chromiumExtSetting struct {
	State          *int  `json:"state"`
	DisableReasons []any `json:"disable_reasons"`
	Manifest       struct {
		Name           string `json:"name"`
		ContentScripts []struct {
			Matches []string `json:"matches"`
		} `json:"content_scripts"`
	} `json:"manifest"`
}

var (
	walletExtKeywords = []string{
		"wallet", "metamask", "phantom", "keplr", "tronlink", "unisat", "okx",
		"talisman", "braavos", "bitmask", "xverse", "leather", "ronin", "backpack",
		"polkadot", "alby", "lobstr", "magic eden", "tokenpocket", "plug",
	}
	adBlockKeywords = []string{
		"ublock", "adblock", "ad blocker", "ghostery", "duckduckgo", "adguard", "stands",
	}
	bwShareKeywords = []string{
		"grass", "honeygain", "pawns", "nodepay", "gradient sentry",
	}
)

// ScanChromiumUserData 只读扫描单个 Chromium 系浏览器（Chrome/Edge）的用户目录缓存、性能设置与扩展状态。
// 严格只读：绝不读取或修改 Cookies、Login Data、IndexedDB、Local Storage 或钱包私钥存储。
func ScanChromiumUserData(browserName, userDataDir string, policyStartupBoostOff bool) BrowserInstanceReport {
	rep := BrowserInstanceReport{
		Name: browserName,
	}
	if strings.TrimSpace(userDataDir) == "" {
		return rep
	}
	if _, err := os.Stat(userDataDir); err != nil {
		return rep
	}

	// 1. 读取 Local State 性能与后台标志
	if raw, err := os.ReadFile(filepath.Join(userDataDir, "Local State")); err == nil {
		var ls chromiumLocalState
		if json.Unmarshal(raw, &ls) == nil {
			if ls.BackgroundMode.Enabled != nil {
				rep.BackgroundModeEnabled = *ls.BackgroundMode.Enabled
			}
			if ls.PerformanceTuning.HighEfficiencyMode.State != nil && *ls.PerformanceTuning.HighEfficiencyMode.State > 0 {
				rep.MemorySaverEnabled = true
			}
			if ls.StartupBoostEnabled != nil {
				rep.StartupBoostEnabled = *ls.StartupBoostEnabled
			} else if strings.Contains(strings.ToLower(browserName), "edge") {
				rep.StartupBoostEnabled = !policyStartupBoostOff
			}
		}
	}
	if policyStartupBoostOff {
		rep.StartupBoostEnabled = false
	}

	// 2. 统计根目录安全可清缓存（Crashpad + GPU 着色器缓存）
	rep.CrashpadMB = dirSizeMBBounded(filepath.Join(userDataDir, "Crashpad", "reports"), 2000)
	rep.CleanableCacheMB += dirSizeMBBounded(filepath.Join(userDataDir, "GrShaderCache"), 3000)
	rep.CleanableCacheMB += dirSizeMBBounded(filepath.Join(userDataDir, "ShaderCache"), 2000)

	// 3. 遍历 Default 与 Profile N
	entries, err := os.ReadDir(userDataDir)
	if err != nil {
		return rep
	}

	enabledNameCount := map[string]int{}
	adBlockSet := map[string]bool{}
	bwShareSet := map[string]bool{}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dn := e.Name()
		if dn != "Default" && !strings.HasPrefix(dn, "Profile ") {
			continue
		}
		pDir := filepath.Join(userDataDir, dn)
		rep.UserDataTotalMB += dirSizeMBBounded(pDir, 25000)
		for _, sub := range []string{
			"Cache",
			"Code Cache",
			"GPUCache",
			filepath.Join("Service Worker", "CacheStorage"),
			filepath.Join("Service Worker", "ScriptCache"),
		} {
			rep.CleanableCacheMB += dirSizeMBBounded(filepath.Join(pDir, sub), 15000)
		}

		// 读取 Preferences 与 Secure Preferences（仅提取休眠标签标志与扩展启用/禁用状态）
		pref := readChromiumPrefs(filepath.Join(pDir, "Preferences"))
		secPref := readChromiumPrefs(filepath.Join(pDir, "Secure Preferences"))
		if pref.Edge.SleepingTabs.Enabled != nil && *pref.Edge.SleepingTabs.Enabled {
			rep.SleepingTabsEnabled = true
		}

		mergedExt := map[string]chromiumExtSetting{}
		for id, st := range pref.Extensions.Settings {
			mergedExt[id] = st
		}
		for id, st := range secPref.Extensions.Settings {
			mergedExt[id] = st
		}

		extDir := filepath.Join(pDir, "Extensions")
		extEntries, err := os.ReadDir(extDir)
		if err != nil {
			continue
		}
		for _, ex := range extEntries {
			if !ex.IsDir() || strings.EqualFold(ex.Name(), "Temp") {
				continue
			}
			id := ex.Name()
			rep.ExtensionsInstalled++
			st, has := mergedExt[id]
			enabled := isChromiumExtEnabled(st, has)
			if !enabled {
				continue
			}
			rep.ExtensionsEnabled++
			extName := strings.TrimSpace(st.Manifest.Name)
			if extName == "" || strings.HasPrefix(extName, "__MSG_") {
				extName = id
			}
			lowName := strings.ToLower(extName)
			enabledNameCount[extName]++

			// 检查 <all_urls> 内容脚本
			for _, cs := range st.Manifest.ContentScripts {
				matched := false
				for _, m := range cs.Matches {
					if strings.Contains(m, "<all_urls>") || strings.Contains(m, "://*/*") {
						matched = true
						break
					}
				}
				if matched {
					rep.AllURLsExtCount++
					break
				}
			}
			for _, wk := range walletExtKeywords {
				if strings.Contains(lowName, wk) {
					rep.EnabledWalletCount++
					break
				}
			}
			for _, ak := range adBlockKeywords {
				if strings.Contains(lowName, ak) {
					adBlockSet[extName] = true
					break
				}
			}
			for _, bk := range bwShareKeywords {
				if strings.Contains(lowName, bk) {
					bwShareSet[extName] = true
					break
				}
			}
		}
	}

	for name, cnt := range enabledNameCount {
		if cnt > 1 {
			rep.DuplicateEnabledNames = append(rep.DuplicateEnabledNames, name)
		}
	}
	sort.Strings(rep.DuplicateEnabledNames)
	for name := range bwShareSet {
		rep.BandwidthSharingExts = append(rep.BandwidthSharingExts, name)
	}
	sort.Strings(rep.BandwidthSharingExts)
	if len(adBlockSet) > 1 {
		for name := range adBlockSet {
			rep.OverlappingAdBlockers = append(rep.OverlappingAdBlockers, name)
		}
		sort.Strings(rep.OverlappingAdBlockers)
	}

	rep.UserDataTotalMB = round2(rep.UserDataTotalMB)
	rep.CleanableCacheMB = round2(rep.CleanableCacheMB)
	rep.CrashpadMB = round2(rep.CrashpadMB)
	return rep
}

func readChromiumPrefs(path string) chromiumPreferences {
	var p chromiumPreferences
	raw, err := os.ReadFile(path)
	if err != nil {
		return p
	}
	_ = json.Unmarshal(raw, &p)
	return p
}

func isChromiumExtEnabled(st chromiumExtSetting, exists bool) bool {
	if !exists {
		return false
	}
	if st.State != nil {
		return *st.State == 1
	}
	for _, r := range st.DisableReasons {
		if r != nil {
			return false
		}
	}
	return true
}

func dirSizeMBBounded(root string, maxFiles int) float64 {
	if strings.TrimSpace(root) == "" {
		return 0
	}
	if _, err := os.Stat(root); err != nil {
		return 0
	}
	var sum int64
	count := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		count++
		if maxFiles > 0 && count > maxFiles {
			return filepath.SkipAll
		}
		if info, ierr := d.Info(); ierr == nil {
			sum += info.Size()
		}
		return nil
	})
	return round2(float64(sum) / (1024.0 * 1024.0))
}

func round2(v float64) float64 {
	if v < 0 {
		return 0
	}
	return float64(int64(v*100+0.5)) / 100.0
}
