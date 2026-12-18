//go:build windows

package wintweak

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

func validIMETag(tag string) bool {
	if len(tag) < 2 || len(tag) > 85 {
		return false
	}
	for _, p := range strings.Split(tag, "-") {
		if len(p) == 0 || len(p) > 8 {
			return false
		}
		for _, r := range p {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return false
			}
		}
	}
	return true
}

func validIMELayout(s string) bool {
	s = strings.TrimPrefix(strings.ToLower(s), "0x")
	if len(s) != 4 && len(s) != 8 {
		return false
	}
	_, err := strconv.ParseUint(s, 16, 32)
	return err == nil
}

func validIMELanguages(tags []string) bool {
	if len(tags) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, tag := range tags {
		k := strings.ToLower(tag)
		if !validIMETag(tag) || seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

func sameIMETags(a, b []string) bool { return slices.EqualFunc(a, b, strings.EqualFold) }

func imeProfileTag(scope imeCleanupScope, path string) string {
	parent, sub := splitIMEPath(path)
	if strings.EqualFold(parent, scope.UserProfilePath) && validIMETag(sub) && IsTraditionalChineseLangTag(sub) {
		return sub
	}
	return ""
}

func splitIMEPath(path string) (string, string) {
	if i := strings.LastIndexByte(path, '\\'); i > 0 {
		return path[:i], path[i+1:]
	}
	return "", path
}

func tagRegion(tag string) string {
	if !IsTraditionalChineseLangTag(tag) {
		return ""
	}
	for _, part := range strings.Split(strings.ToLower(tag), "-") {
		switch part {
		case "hk":
			return "0c04"
		case "mo":
			return "1404"
		}
	}
	return "0404"
}

func layoutRegion(s string) string {
	if validIMELayout(s) && IsTraditionalChineseKLID(s) {
		return normalizeKLIDLowLangID(s)
	}
	return ""
}

func treeRegion(scope imeCleanupScope, path string) string {
	if tag := imeProfileTag(scope, path); tag != "" {
		return tagRegion(tag)
	}
	parent, sub := splitIMEPath(path)
	if strings.EqualFold(parent, scope.CTFAssemblyPath) || strings.EqualFold(parent, scope.CTFAssembliesPath) {
		return layoutRegion(sub)
	}
	return ""
}

func tipRegion(scope imeCleanupScope, path string) string {
	prefix := strings.ToLower(scope.CTFTipPath) + `\`
	if !strings.HasPrefix(strings.ToLower(path), prefix) {
		return ""
	}
	parts := strings.Split(path[len(prefix):], `\`)
	if len(parts) != 4 || parts[0] == "" || parts[3] == "" || !strings.EqualFold(parts[1], "LanguageProfile") {
		return ""
	}
	return layoutRegion(parts[2])
}

func (img imeImage) validate(scope imeCleanupScope) error {
	if !validIMELanguages(img.Languages) || img.Trees == nil || img.Tips == nil {
		return imeUnsafeError()
	}
	seen := make(map[string]bool, len(img.Win))
	for _, row := range img.Win {
		if !IsTraditionalChineseLangTag(row.LanguageTag) || !validIMETag(row.LanguageTag) || row.OriginalIndex < 0 || row.OriginalIndex >= len(img.Languages) || !strings.EqualFold(img.Languages[row.OriginalIndex], row.LanguageTag) {
			return imeUnsafeError()
		}
		tag := strings.ToLower(row.LanguageTag)
		if seen[tag] {
			return imeUnsafeError()
		}
		seen[tag] = true
		for _, tip := range row.InputMethodTips {
			if !strings.Contains(tip, ":") || strings.ContainsAny(tip, "\x00\r\n|") {
				return imeUnsafeError()
			}
		}
	}
	if scope.UseWinLangCmdlets {
		for _, tag := range img.Languages {
			if IsTraditionalChineseLangTag(tag) && !seen[strings.ToLower(tag)] {
				return imeUnsafeError()
			}
		}
	}
	if img.WindowsOverride != nil && !validIMETag(*img.WindowsOverride) {
		return imeUnsafeError()
	}
	if img.InputOverride != nil && *img.InputOverride != "" {
		if id, tip, ok := strings.Cut(*img.InputOverride, ":"); !ok || !validIMELayout(id) || tip == "" || strings.ContainsAny(tip, "\x00\r\n") {
			return imeUnsafeError()
		}
	}
	for _, list := range [][]string{img.Preload, img.SortOrder} {
		for _, s := range list {
			if !validIMELayout(s) {
				return imeUnsafeError()
			}
		}
	}
	for path := range img.Tips {
		if tipRegion(scope, path) == "" {
			return imeUnsafeError()
		}
	}
	for key, tree := range img.Trees {
		r := tree.Registry
		if key != strings.ToLower(r.Path) || r.Root != "HKCU" || treeRegion(scope, r.Path) == "" || !r.Existed || len(r.Keys) == 0 || len(r.Keys) != len(tree.DACL) {
			return imeUnsafeError()
		}
		if _, err := regTreeRestoreOps(r); err != nil {
			return imeUnsafeError()
		}
		for _, node := range r.Keys {
			sddl := tree.DACL[node.Path]
			if !strings.HasPrefix(sddl, "D:") {
				return imeUnsafeError()
			}
			sd, err := windows.SecurityDescriptorFromString(sddl)
			if err != nil {
				return imeUnsafeError()
			}
			if d, _, err := sd.DACL(); err != nil || d == nil {
				return imeUnsafeError()
			}
		}
	}
	return nil
}

func (img imeImage) clone() imeImage {
	img.Trees = maps.Clone(img.Trees)
	img.Tips = maps.Clone(img.Tips)
	return img
}

func nonTraditionalLayouts(values []string) []string {
	return slices.DeleteFunc(slices.Clone(values), IsTraditionalChineseKLID)
}

func cleanedLayouts(values []string) []string {
	kept := nonTraditionalLayouts(values)
	if len(values) > 0 && len(kept) == 0 {
		return []string{"00000804"}
	}
	return kept
}

func imeCleanTarget(scope imeCleanupScope, before imeImage, state IMECleanupState, list []IMERemovedLangEntry) (imeImage, error) {
	to := before.clone()
	to.Languages = slices.Clone(state.KeptLangTags)
	to.Preload = cleanedLayouts(before.Preload)
	to.SortOrder = cleanedLayouts(before.SortOrder)
	to.Win = nil
	clear(to.Trees)
	for path := range to.Tips {
		to.Tips[path] = 0
	}
	if state.HasWinUIOverrideLock {
		lang, err := resolveNonTraditionalTargetUILang(scope)
		if err != nil {
			return imeImage{}, err
		}
		if scope.UseWinLangCmdlets && scope.languagePS == nil {
			switch strings.ToLower(lang) {
			case "zh-cn":
				lang = "zh-Hans-CN"
			case "zh-sg":
				lang = "zh-Hans-SG"
			}
		}
		to.WindowsOverride = &lang
	}
	if state.InputMethodOverride != "" {
		var input string
		for _, l := range list {
			if IsSimplifiedChineseLangTag(l.LanguageTag) {
				for _, tip := range l.InputMethodTips {
					if id, _, ok := strings.Cut(tip, ":"); ok && IsSimplifiedChineseKLID(id) {
						input = tip
						break
					}
				}
			}
			if input != "" {
				break
			}
		}
		if !scope.UseWinLangCmdlets {
			input = findFirstSimplifiedTipInReg(scope.UserProfilePath)
		}
		to.InputOverride = nil
		if input != "" {
			to.InputOverride = &input
		}
	}
	return to, nil
}

func imeRegionState(scope imeCleanupScope, img imeImage, region string) imeImage {
	var v imeImage
	for _, s := range img.Languages {
		if tagRegion(s) == region {
			v.Languages = append(v.Languages, s)
		}
	}
	for _, s := range img.Preload {
		if layoutRegion(s) == region {
			v.Preload = append(v.Preload, s)
		}
	}
	for _, s := range img.SortOrder {
		if layoutRegion(s) == region {
			v.SortOrder = append(v.SortOrder, s)
		}
	}
	for _, row := range img.Win {
		if tagRegion(row.LanguageTag) == region {
			row.OriginalIndex = 0
			v.Win = append(v.Win, row)
		}
	}
	v.Trees = map[string]imeTree{}
	for k, t := range img.Trees {
		if treeRegion(scope, k) == region {
			v.Trees[k] = t
		}
	}
	v.Tips = map[string]uint32{}
	for k, n := range img.Tips {
		if tipRegion(scope, k) == region {
			v.Tips[k] = n
		}
	}
	return v
}

// 仅修改本次记录涉及的布局；后装的其他语言保留当前相对次序。
func mergeIMEList(live, from, to []string, selected map[string]bool, lang bool) []string {
	region := layoutRegion
	if lang {
		region = tagRegion
	}
	if sameIMETags(from, to) {
		return live
	}
	var keep []string
	for _, v := range live {
		if selected[region(v)] {
			continue
		}
		if !lang && v == "00000804" && len(from) == 1 && from[0] == v && len(to) > 0 && len(nonTraditionalLayouts(to)) == 0 && sameIMETags(live, from) {
			continue
		}
		keep = append(keep, v)
	}
	var insert []IndexedStringItem
	for i, v := range to {
		if selected[region(v)] {
			insert = append(insert, IndexedStringItem{OriginalIndex: i, Value: v})
		}
	}
	out := MergeOrderedIndexedItems(keep, insert)
	if !lang && len(out) == 0 && len(from) > 0 && len(to) == 1 && to[0] == "00000804" {
		return []string{"00000804"}
	}
	return out
}

func imeRestoreTarget(scope imeCleanupScope, live imeImage, snap IMECleanupSnapshot) (imeImage, []string) {
	from, to := snap.After, snap.Before
	out := live.clone()
	selected := map[string]bool{}
	blocked := map[string]bool{}
	var skipped []string
	for _, reg := range []string{"0404", "0c04", "1404"} {
		a, b := imeRegionState(scope, from, reg), imeRegionState(scope, to, reg)
		if reflect.DeepEqual(a, b) {
			continue
		}
		if !reflect.DeepEqual(a, imeRegionState(scope, live, reg)) {
			blocked[reg] = true
			tag := map[string]string{"0404": "zh-Hant-TW", "0c04": "zh-Hant-HK", "1404": "zh-Hant-MO"}[reg]
			skipped = append(skipped, tag)
			continue
		}
		selected[reg] = true
		for k := range a.Trees {
			delete(out.Trees, k)
		}
		maps.Copy(out.Trees, b.Trees)
		for k := range a.Tips {
			delete(out.Tips, k)
		}
		maps.Copy(out.Tips, b.Tips)
	}
	if len(selected) > 0 {
		out.Languages = mergeIMEList(live.Languages, from.Languages, to.Languages, selected, true)
		out.Preload = mergeIMEList(live.Preload, from.Preload, to.Preload, selected, false)
		out.SortOrder = mergeIMEList(live.SortOrder, from.SortOrder, to.SortOrder, selected, false)
		out.Win = nil
		for i, tag := range out.Languages {
			if !IsTraditionalChineseLangTag(tag) {
				continue
			}
			rows := live.Win
			if selected[tagRegion(tag)] {
				rows = to.Win
			}
			for _, row := range rows {
				if strings.EqualFold(row.LanguageTag, tag) {
					row.OriginalIndex = i
					out.Win = append(out.Win, row)
					break
				}
			}
		}
	}
	for _, v := range []struct {
		name           string
		now, old, next *string
		dst            **string
	}{
		{"WindowsOverride", live.WindowsOverride, from.WindowsOverride, to.WindowsOverride, &out.WindowsOverride},
		{"InputMethodOverride", live.InputOverride, from.InputOverride, to.InputOverride, &out.InputOverride},
	} {
		if reflect.DeepEqual(v.old, v.next) {
			continue
		}
		reg := ""
		if v.next != nil {
			reg = tagRegion(*v.next)
			if id, _, ok := strings.Cut(*v.next, ":"); ok {
				reg = layoutRegion(id)
			}
		}
		oldRegion := ""
		if v.old != nil {
			oldRegion = tagRegion(*v.old)
			if id, _, ok := strings.Cut(*v.old, ":"); ok {
				oldRegion = layoutRegion(id)
			}
		}
		if !reflect.DeepEqual(v.now, v.old) || blocked[reg] || blocked[oldRegion] {
			skipped = append(skipped, v.name)
			continue
		}
		*v.dst = v.next
	}
	return out, skipped
}

func imeListRequest(before, after imeImage, rows []IMERemovedLangEntry, cleaning bool) (imeLanguageRequest, error) {
	req := imeLanguageRequest{
		Expected: rows, Cleaning: cleaning,
		ExpectedDisplay: before.WindowsOverride, ExpectedInput: before.InputOverride,
		SetDisplay: !reflect.DeepEqual(before.WindowsOverride, after.WindowsOverride),
		SetInput:   !reflect.DeepEqual(before.InputOverride, after.InputOverride),
		Display:    after.WindowsOverride, Input: after.InputOverride,
	}
	byTag := map[string]IMERemovedLangEntry{}
	for _, row := range after.Win {
		byTag[strings.ToLower(row.LanguageTag)] = row
	}
	for _, row := range rows {
		byTag[strings.ToLower(row.LanguageTag)] = row
	}
	for i, tag := range after.Languages {
		row, ok := byTag[strings.ToLower(tag)]
		if !ok {
			return req, fmt.Errorf("%w (%s)", imeChangedError(), tag)
		}
		row.OriginalIndex = i
		req.Target = append(req.Target, row)
	}
	return req, nil
}
