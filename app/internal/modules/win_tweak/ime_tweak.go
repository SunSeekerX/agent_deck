package wintweak

import (
	"context"
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

const (
	RollbackKindIMECleanup = "win_ime_cleanup_snapshot"
	legacyIMETargetPath    = "windows://ime/extra_traditional"
	IMECleanupTargetPath   = legacyIMETargetPath + "/v2"
)

func init() {
	appcfg.RegisterRollbackHandler(RollbackKindIMECleanup, func(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		res, err := RestoreExtraTraditionalIMEFromSnapshot(ctx, entry.SnapshotPath, snapDir)
		if err != nil {
			return appcfg.RollbackFileEntry{}, err
		}
		if res.SnapshotMeta.SnapPath == "" {
			return appcfg.RollbackFileEntry{}, fmt.Errorf("%s", res.Notice())
		}
		return appcfg.RollbackFileEntry{
			Notice:        res.Notice(),
			TargetPath:    IMECleanupTargetPath,
			SnapshotPath:  res.SnapshotMeta.SnapPath,
			ExistedBefore: res.SnapshotMeta.SnapPath != "",
			Kind:          RollbackKindIMECleanup,
		}, nil
	}, ".ime_cleanup.json")
}

// IMEProbeInput 汇总判定当前用户是否混入多余繁体输入语言所需的只读系统信号。
type IMEProbeInput struct {
	UserLangsReadOK       bool
	UserLangs             []string
	ActiveUserUILangID    uint16
	DesktopPreferredUI    []string
	MachinePreferredUI    []string
	SystemDefaultLangID   string
	WindowsOverride       string
	InputMethodOverride   string
	PreloadKLIDs          []string
	CTFEnabledTradLangIDs []string
}

// IMECleanupState 描述「多余繁体输入语言清理」专项工具的探测结果。
type IMECleanupState struct {
	Supported            bool     `json:"supported"`
	UnsupportedReason    string   `json:"unsupportedReason,omitempty"` // non_windows | traditional_ui | no_simplified_chinese
	HasExtraTraditional  bool     `json:"hasExtraTraditional"`
	DetectedLangTags     []string `json:"detectedLangTags,omitempty"`
	DetectedPreloadIDs   []string `json:"detectedPreloadIds,omitempty"`
	DetectedCTFLangIDs   []string `json:"detectedCtfLangIds,omitempty"`
	KeptLangTags         []string `json:"keptLangTags,omitempty"`
	HasWinUIOverrideLock bool     `json:"hasWinUiOverrideLock"`
	InputMethodOverride  string   `json:"inputMethodOverride,omitempty"`
	Revision             string   `json:"revision,omitempty"`
	Error                string   `json:"error,omitempty"`
}

// IndexedStringItem 记录某条目在有序列表中的原始下标与值，用于增量回滚时保留后续新增项并按原顺位插回。
type IndexedStringItem struct {
	OriginalIndex int    `json:"originalIndex"`
	Value         string `json:"value"`
}

// IMERemovedLangEntry 记录从用户语言列表中移除的单条繁体语言完整配置。
type IMERemovedLangEntry struct {
	LanguageTag     string   `json:"languageTag"`
	OriginalIndex   int      `json:"originalIndex"`
	InputMethodTips []string `json:"inputMethodTips"`
	Handwriting     bool     `json:"handwriting"`
	Spellchecking   bool     `json:"spellchecking"`
}

// imeImage 只记录语言顺序、两个覆盖值、繁体输入项及其子键。其他语言的配置由系统保持。
type imeImage struct {
	Languages       []string              `json:"languages"`
	WindowsOverride *string               `json:"windowsOverride,omitempty"`
	InputOverride   *string               `json:"inputOverride,omitempty"`
	Preload         []string              `json:"preload,omitempty"`
	SortOrder       []string              `json:"sortOrder,omitempty"`
	Trees           map[string]imeTree    `json:"trees"`
	Tips            map[string]uint32     `json:"tips"`
	Win             []IMERemovedLangEntry `json:"win,omitempty"`
}

type imeTree struct {
	Registry RegTreeSnapshot   `json:"registry"`
	DACL     map[string]string `json:"dacl"`
}

type IMECleanupSnapshot struct {
	SchemaVersion int       `json:"schemaVersion"`
	CreatedAt     time.Time `json:"createdAt"`
	Owner         string    `json:"owner"`
	Cleanup       bool      `json:"cleanup"`
	Complete      bool      `json:"complete"`
	Reverts       string    `json:"reverts,omitempty"`
	Before        imeImage  `json:"before"`
	After         imeImage  `json:"after"`
}

// IMECleanupResult 汇总单次繁体输入语言清理或增量回滚的真实执行反馈。
type IMECleanupResult struct {
	RemovedItems         []string            `json:"removedItems,omitempty"`
	KeptLangTags         []string            `json:"keptLangTags,omitempty"`
	UnloadedLiveCount    int                 `json:"unloadedLiveCount"`
	StillLoadedCount     int                 `json:"stillLoadedCount"`
	ChangedWinUIOverride bool                `json:"changedWinUiOverride"`
	RequiresSignOut      bool                `json:"requiresSignOut"`
	SnapshotMeta         appcfg.SnapshotMeta `json:"snapshotMeta"`
	Skipped              []string            `json:"skipped,omitempty"`
	LayoutStatusUnknown  bool                `json:"layoutStatusUnknown,omitempty"`
}

func (r IMECleanupResult) Notice() string {
	var messages []string
	if len(r.Skipped) > 0 {
		messages = append(messages, i18n.Lookupf("t_sysops_ime_skipped", "以下项目后来有修改，已保留当前设置并跳过 {items}。", i18n.Args{"items": strings.Join(r.Skipped, ", ")}))
	}
	if r.LayoutStatusUnknown {
		messages = append(messages, i18n.Lookup("t_sysops_ime_layout_unknown", "无法核实已加载的键盘布局，请注销并重新登录。"))
	} else if r.RequiresSignOut {
		messages = append(messages, i18n.T("t_wintweak_ui_effect_banner_signout"))
	}
	return strings.Join(messages, "\n")
}

// IsTraditionalChineseLangTag 判断 BCP-47 语言标签是否属于繁体中文（与 PowerShell 正则严格同构）。
func IsTraditionalChineseLangTag(tag string) bool {
	t := strings.ToLower(strings.TrimSpace(tag))
	if t == "" {
		return false
	}
	for _, prefix := range []string{"zh-hant", "zh-tw", "zh-hk", "zh-mo", "zh-cht"} {
		if t == prefix || strings.HasPrefix(t, prefix+"-") {
			return true
		}
	}
	return false
}

// IsSimplifiedChineseLangTag 判断 BCP-47 语言标签是否属于简体中文（与 PowerShell 正则严格同构）。
func IsSimplifiedChineseLangTag(tag string) bool {
	t := strings.ToLower(strings.TrimSpace(tag))
	if t == "" {
		return false
	}
	for _, prefix := range []string{"zh-hans", "zh-cn", "zh-sg", "zh-chs"} {
		if t == prefix || strings.HasPrefix(t, prefix+"-") {
			return true
		}
	}
	return false
}

func normalizeKLIDLowLangID(klid string) string {
	s := strings.ToLower(strings.TrimSpace(klid))
	s = strings.TrimPrefix(s, "0x")
	if len(s) > 4 {
		s = s[len(s)-4:]
	}
	for len(s) > 0 && len(s) < 4 {
		s = "0" + s
	}
	return s
}

// IsTraditionalChineseKLID 判断键盘布局/语言 ID（如 00000404、0x00000c04、1404）是否对应繁体中文区域。
func IsTraditionalChineseKLID(klid string) bool {
	switch normalizeKLIDLowLangID(klid) {
	case "0404", "0c04", "1404":
		return true
	default:
		return false
	}
}

// IsSimplifiedChineseKLID 判断键盘布局/语言 ID（如 00000804、1004）是否对应简体中文区域。
func IsSimplifiedChineseKLID(klid string) bool {
	switch normalizeKLIDLowLangID(klid) {
	case "0804", "1004":
		return true
	default:
		return false
	}
}

func firstNonEmptyLang(list []string) string {
	for _, item := range list {
		if s := strings.TrimSpace(item); s != "" {
			return s
		}
	}
	return ""
}

func appendUniqueCI(dst []string, val string) []string {
	v := strings.TrimSpace(val)
	if v == "" {
		return dst
	}
	for _, existing := range dst {
		if strings.EqualFold(existing, v) {
			return dst
		}
	}
	return append(dst, v)
}

// EvaluateExtraTraditionalIME 纯函数判定当前用户是否处于「非繁体主界面 + 已配置简体中文语言列表」的安全清理范围，
// 拒绝仅凭 Preload 残留 0804 放行，防止在语言列表读取失败或原生繁体系统上误删。
func EvaluateExtraTraditionalIME(in IMEProbeInput) IMECleanupState {
	if in.ActiveUserUILangID != 0 && IsTraditionalChineseKLID(fmt.Sprintf("%04x", in.ActiveUserUILangID)) {
		return IMECleanupState{Supported: false, UnsupportedReason: "traditional_ui"}
	}
	if primaryDesktop := firstNonEmptyLang(in.DesktopPreferredUI); primaryDesktop != "" {
		if IsTraditionalChineseLangTag(primaryDesktop) {
			return IMECleanupState{Supported: false, UnsupportedReason: "traditional_ui"}
		}
	} else if primaryMachine := firstNonEmptyLang(in.MachinePreferredUI); primaryMachine != "" {
		if IsTraditionalChineseLangTag(primaryMachine) {
			return IMECleanupState{Supported: false, UnsupportedReason: "traditional_ui"}
		}
	} else if IsTraditionalChineseKLID(in.SystemDefaultLangID) {
		return IMECleanupState{Supported: false, UnsupportedReason: "traditional_ui"}
	}

	if !in.UserLangsReadOK || len(in.UserLangs) == 0 {
		return IMECleanupState{Supported: false, UnsupportedReason: "no_simplified_chinese"}
	}

	var keptLangs []string
	var detectedTradLangs []string
	hasSimpInKept := false
	for _, raw := range in.UserLangs {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if IsTraditionalChineseLangTag(tag) {
			detectedTradLangs = appendUniqueCI(detectedTradLangs, tag)
			continue
		}
		keptLangs = appendUniqueCI(keptLangs, tag)
		if IsSimplifiedChineseLangTag(tag) {
			hasSimpInKept = true
		}
	}
	if !hasSimpInKept {
		return IMECleanupState{Supported: false, UnsupportedReason: "no_simplified_chinese"}
	}

	var detectedPreloads []string
	for _, klid := range in.PreloadKLIDs {
		if IsTraditionalChineseKLID(klid) {
			detectedPreloads = appendUniqueCI(detectedPreloads, klid)
		}
	}
	var detectedCTF []string
	for _, lid := range in.CTFEnabledTradLangIDs {
		if IsTraditionalChineseKLID(lid) {
			detectedCTF = appendUniqueCI(detectedCTF, lid)
		}
	}
	hasWinOvLock := IsTraditionalChineseLangTag(in.WindowsOverride)
	inputOverride := ""
	if id, _, ok := strings.Cut(in.InputMethodOverride, ":"); ok && IsTraditionalChineseKLID(id) {
		inputOverride = in.InputMethodOverride
	}
	hasExtra := len(detectedTradLangs) > 0 || len(detectedPreloads) > 0 || len(detectedCTF) > 0 || hasWinOvLock || inputOverride != ""

	return IMECleanupState{
		Supported:            true,
		HasExtraTraditional:  hasExtra,
		DetectedLangTags:     detectedTradLangs,
		DetectedPreloadIDs:   detectedPreloads,
		DetectedCTFLangIDs:   detectedCTF,
		KeptLangTags:         keptLangs,
		HasWinUIOverrideLock: hasWinOvLock,
		InputMethodOverride:  inputOverride,
	}
}

// MergeOrderedIndexedItems 将快照记录的被删条目按原下标增量插回当前列表，保留其间用户新增的其他语言/键盘且不产生重复。
func MergeOrderedIndexedItems(current []string, removed []IndexedStringItem) []string {
	out := make([]string, 0, len(current)+len(removed))
	for _, c := range current {
		if s := strings.TrimSpace(c); s != "" {
			out = appendUniqueCI(out, s)
		}
	}
	items := append([]IndexedStringItem(nil), removed...)
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].OriginalIndex < items[i].OriginalIndex {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	for _, it := range items {
		val := strings.TrimSpace(it.Value)
		if val == "" {
			continue
		}
		// 若此前 WinRT Set-WinUserLanguageList 已将该项默认追加到末尾，先移除再按快照记录的原顺位插回
		filtered := out[:0]
		for _, cur := range out {
			if !strings.EqualFold(cur, val) {
				filtered = append(filtered, cur)
			}
		}
		out = filtered
		idx := it.OriginalIndex
		if idx < 0 {
			idx = 0
		}
		if idx >= len(out) {
			out = append(out, val)
			continue
		}
		out = append(out, "")
		copy(out[idx+1:], out[idx:len(out)-1])
		out[idx] = val
	}
	return out
}

func isKeyboardLayoutToggleOp(root, path string) bool {
	if isMachineRegRoot(root) {
		return false
	}
	norm := strings.Trim(strings.TrimSpace(path), `\`)
	return strings.EqualFold(norm, `Keyboard Layout\Toggle`)
}

func legacyIMESnapshotError() error {
	return i18n.NewError("t_sysops_ime_legacy", "旧版输入法快照无法安全回退，已保留原文件。", nil, nil)
}

func containsLegacyIMECleanup(payload SnapshotPayload) bool {
	for _, change := range payload.Changes {
		if change.SpecID == "remove_extra_cht_ime" {
			return true
		}
	}
	if _, ok := payload.SpecialBefore["extra_cht_ime"]; ok {
		return true
	}
	for _, tree := range payload.RegTrees {
		if !strings.EqualFold(tree.Root, "HKCU") && !strings.EqualFold(tree.Root, "HKEY_CURRENT_USER") {
			continue
		}
		switch strings.ToLower(strings.Trim(tree.Path, `\ `)) {
		case `control panel\international\user profile`, `keyboard layout\preload`, `software\microsoft\ctf`:
			return true
		}
	}
	return false
}
