package wintweak

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
)

// TweakProfile 描述可跨机迁移、备份与分享的 Windows 调优方案 JSON 文件结构
type TweakProfile struct {
	SchemaVersion int               `json:"schemaVersion"`
	ExportedAt    time.Time         `json:"exportedAt"`
	OSBuild       string            `json:"osBuild,omitempty"`
	Tweaks        map[string]string `json:"tweaks"`
}

// AppXPreset 定义按场景一键勾选/批量清理预装应用的组合
type AppXPreset struct {
	ID          string
	LabelKey    string
	Fallback    string
	Categories  []string
	SafeOnly    bool
}

// BuiltinAppXPresets 返回内置预装应用批量精简预设
func BuiltinAppXPresets() []AppXPreset {
	return []AppXPreset{
		{ID: "safe_bloat", LabelKey: "t_wintweak_appx_preset_safe", Fallback: "微软冗余 (安全)", Categories: []string{"bloat"}, SafeOnly: true},
		{ID: "third_party", LabelKey: "t_wintweak_appx_preset_third_party", Fallback: "第三方推广应用", Categories: []string{"third_party"}, SafeOnly: true},
		{ID: "oem_bloat", LabelKey: "t_wintweak_appx_preset_oem", Fallback: "OEM 厂商预装", Categories: []string{"oem"}, SafeOnly: false},
		{ID: "gaming_xbox", LabelKey: "t_wintweak_appx_preset_gaming", Fallback: "Xbox 游戏组件", Categories: []string{"media"}, SafeOnly: false},
	}
}

// ExportTweakProfile 将当前扫描到的已修改项（或全部项）导出为规范缩进 JSON 方案
func ExportTweakProfile(sys SystemOverview, states map[string]TweakState, includeAll bool) ([]byte, error) {
	prof := TweakProfile{
		SchemaVersion: 1,
		ExportedAt:    time.Now().UTC(),
		OSBuild:       sys.FullBuild,
		Tweaks:        make(map[string]string),
	}
	for _, spec := range Catalog() {
		st, ok := states[spec.ID]
		if !ok || !st.Supported {
			continue
		}
		if !includeAll && !st.Modified {
			continue
		}
		val := strings.TrimSpace(st.CurrentValue)
		if val == "" {
			val = spec.DefaultValue
		}
		prof.Tweaks[spec.ID] = val
	}
	raw, err := json.MarshalIndent(prof, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// ParseTweakProfile 校验并解析导入的调优方案 JSON，返回有序合法项与被忽略的未知/非法条目说明
func ParseTweakProfile(raw []byte) (items []PresetItem, skipped []string, err error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil, i18n.NewError("t_wintweak_err_profile_empty", "调优方案内容为空", nil, nil)
	}
	var prof TweakProfile
	if uerr := json.Unmarshal([]byte(trimmed), &prof); uerr != nil {
		return nil, nil, i18n.NewError("t_wintweak_err_profile_parse", "解析调优方案 JSON 失败", nil, uerr)
	}
	if prof.SchemaVersion > 1 {
		return nil, nil, i18n.NewError("t_wintweak_err_profile_version", "不支持的调优方案版本: v{ver}", i18n.Args{"ver": prof.SchemaVersion}, nil)
	}
	if len(prof.Tweaks) == 0 {
		return nil, nil, i18n.NewError("t_wintweak_err_profile_no_items", "调优方案中不包含任何有效设置项", nil, nil)
	}

	keys := make([]string, 0, len(prof.Tweaks))
	for k := range prof.Tweaks {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, id := range keys {
		val := strings.TrimSpace(prof.Tweaks[id])
		spec, ok := FindSpec(id)
		if !ok {
			skipped = append(skipped, fmt.Sprintf("%s (unknown)", id))
			continue
		}
		validVal := false
		for _, opt := range spec.Options {
			if opt.Value == val {
				validVal = true
				break
			}
		}
		if !validVal {
			skipped = append(skipped, fmt.Sprintf("%s=%s (invalid)", id, val))
			continue
		}
		items = append(items, PresetItem{SpecID: id, Value: val})
	}
	if len(items) == 0 {
		return nil, skipped, i18n.NewError("t_wintweak_err_profile_no_items", "调优方案中不包含任何有效设置项", nil, nil)
	}
	return items, skipped, nil
}

// BatchAppXUninstallCommand 为多款已选非受保护预装应用合成单条透明 PowerShell 卸载命令
func BatchAppXUninstallCommand(apps []AppXApp, includeProvisioned bool) string {
	patterns := make([]string, 0, len(apps))
	seen := map[string]bool{}
	for _, app := range apps {
		if app.Protected {
			continue
		}
		pat := strings.TrimSpace(app.PackagePattern)
		if pat == "" || seen[pat] {
			continue
		}
		seen[pat] = true
		patterns = append(patterns, psQuote(pat))
	}
	if len(patterns) == 0 {
		return ""
	}
	listExpr := "@(" + strings.Join(patterns, ",") + ")"
	if includeProvisioned {
		return "foreach ($p in " + listExpr + ") { Write-Host \"Removing $p...\"; Get-AppxPackage -AllUsers \"*$p*\" | Remove-AppxPackage -ErrorAction SilentlyContinue; Get-AppxProvisionedPackage -Online | Where-Object DisplayName -like \"*$p*\" | Remove-AppxProvisionedPackage -Online -ErrorAction SilentlyContinue }"
	}
	return "foreach ($p in " + listExpr + ") { Write-Host \"Removing $p...\"; Get-AppxPackage \"*$p*\" | Remove-AppxPackage -ErrorAction SilentlyContinue }"
}

// FilterInstalledAppXForPreset 从当前扫描列表中提取命中指定预设且未受保护的已安装应用
func FilterInstalledAppXForPreset(all []AppXApp, preset AppXPreset) []AppXApp {
	catSet := map[string]bool{}
	for _, c := range preset.Categories {
		catSet[c] = true
	}
	var out []AppXApp
	for _, a := range all {
		if !a.Installed || a.Protected {
			continue
		}
		if !catSet[a.Category] {
			continue
		}
		if preset.SafeOnly && !a.SafeToRemove {
			continue
		}
		out = append(out, a)
	}
	return out
}

// BatchAppXInstallCommand 为多款带 WinGet ID 的预装应用合成顺序重装命令
func BatchAppXInstallCommand(apps []AppXApp) string {
	seen := map[string]bool{}
	var cmds []string
	for _, app := range apps {
		id := strings.TrimSpace(app.WingetID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cmds = append(cmds, AppXInstallCommand(app))
	}
	return strings.Join(cmds, "; ")
}

// BatchSoftwareWinGetCommand 为多款精选软件合成单条顺序 WinGet 批量安装或卸载命令
func BatchSoftwareWinGetCommand(items []CuratedSoftware, install bool) string {
	seen := map[string]bool{}
	var cmds []string
	for _, sw := range items {
		id := strings.TrimSpace(sw.WingetID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if install {
			cmds = append(cmds, SoftwareInstallCommand(sw))
		} else {
			cmds = append(cmds, SoftwareUninstallCommand(sw))
		}
	}
	return strings.Join(cmds, "; ")
}
