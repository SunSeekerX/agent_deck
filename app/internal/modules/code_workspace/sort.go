package codews

import (
	"sort"
	"strings"
	"unicode"
)

// NaturalLess 实现 VS Code Explorer 风格的自然数字排序（大小写不敏感优先，数字段按数值比较，如 file2 < file10）
func NaturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ca, cb := a[ia], b[ib]
		if ca >= 0x80 || cb >= 0x80 {
			return naturalLessUnicode(a, b)
		}
		if ca >= '0' && ca <= '9' && cb >= '0' && cb <= '9' {
			// 提取连续数字段并忽略前导零比较数值大小
			sa, sb := ia, ib
			for ia < len(a) && a[ia] >= '0' && a[ia] <= '9' {
				ia++
			}
			for ib < len(b) && b[ib] >= '0' && b[ib] <= '9' {
				ib++
			}
			if (ia < len(a) && a[ia] >= 0x80) || (ib < len(b) && b[ib] >= 0x80) {
				return naturalLessUnicode(a, b)
			}
			da, db := a[sa:ia], b[sb:ib]
			ta := trimLeadingZeroBytes(da)
			tb := trimLeadingZeroBytes(db)
			if len(ta) != len(tb) {
				return len(ta) < len(tb)
			}
			for k := 0; k < len(ta); k++ {
				if ta[k] != tb[k] {
					return ta[k] < tb[k]
				}
			}
			// 数值相等时，较短字面量（更少前导零）靠前
			if len(da) != len(db) {
				return len(da) < len(db)
			}
			continue
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return ca < cb
		}
		ia++
		ib++
	}
	if ia < len(a) || ib < len(b) {
		return ia == len(a)
	}
	return a < b
}

func trimLeadingZeroBytes(s string) string {
	i := 0
	for i < len(s)-1 && s[i] == '0' {
		i++
	}
	return s[i:]
}

func naturalLessUnicode(a, b string) bool {
	ra := []rune(a)
	rb := []rune(b)
	ia, ib := 0, 0
	for ia < len(ra) && ib < len(rb) {
		ca, cb := ra[ia], rb[ib]
		if unicode.IsDigit(ca) && unicode.IsDigit(cb) {
			// 提取连续数字段并忽略前导零比较数值大小
			sa, sb := ia, ib
			for ia < len(ra) && unicode.IsDigit(ra[ia]) {
				ia++
			}
			for ib < len(rb) && unicode.IsDigit(rb[ib]) {
				ib++
			}
			da, db := ra[sa:ia], rb[sb:ib]
			ta := trimLeadingZeroRunes(da)
			tb := trimLeadingZeroRunes(db)
			if len(ta) != len(tb) {
				return len(ta) < len(tb)
			}
			for k := 0; k < len(ta); k++ {
				if ta[k] != tb[k] {
					return ta[k] < tb[k]
				}
			}
			// 数值相等时，较短字面量（更少前导零）靠前
			if len(da) != len(db) {
				return len(da) < len(db)
			}
			continue
		}
		la := unicode.ToLower(ca)
		lb := unicode.ToLower(cb)
		if la != lb {
			return la < lb
		}
		ia++
		ib++
	}
	if len(ra) != len(rb) {
		return len(ra) < len(rb)
	}
	return a < b
}

func trimLeadingZeroRunes(rs []rune) []rune {
	i := 0
	for i < len(rs)-1 && rs[i] == '0' {
		i++
	}
	return rs[i:]
}

// SortWorkspaceFolders 按指定排序模式返回有序副本（始终保持已置顶分组在前，手动模式下严格保留原顺序）
func SortWorkspaceFolders(folders []WorkspaceFolder, mode FolderSortMode) []WorkspaceFolder {
	out := append([]WorkspaceFolder(nil), folders...)
	if len(out) <= 1 {
		return out
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		switch mode {
		case FolderSortNameAsc:
			if !strings.EqualFold(out[i].Name, out[j].Name) {
				return NaturalLess(out[i].Name, out[j].Name)
			}
			return NaturalLess(out[i].Path, out[j].Path)
		case FolderSortNameDesc:
			if !strings.EqualFold(out[i].Name, out[j].Name) {
				return NaturalLess(out[j].Name, out[i].Name)
			}
			return NaturalLess(out[j].Path, out[i].Path)
		case FolderSortRecent:
			if out[i].LastOpenedAt != out[j].LastOpenedAt {
				return out[i].LastOpenedAt > out[j].LastOpenedAt
			}
			return NaturalLess(out[i].Name, out[j].Name)
		case FolderSortPath:
			return NaturalLess(out[i].Path, out[j].Path)
		default:
			// 手动模式严格维持原有顺序
			return false
		}
	})
	return out
}

// MoveFolderRelative 将 srcID 移动到 dstID 之前或之后；若跨置顶/非置顶分区拖拽，自动对齐目标分区的置顶标记，保证落位所见即所得
func MoveFolderRelative(folders []WorkspaceFolder, srcID, dstID string, insertAfter bool) ([]WorkspaceFolder, bool) {
	if srcID == "" || dstID == "" || srcID == dstID {
		return folders, false
	}
	ordered := SortWorkspaceFolders(folders, FolderSortManual)
	srcIdx, dstIdx := -1, -1
	for i, f := range ordered {
		if f.ID == srcID {
			srcIdx = i
		}
		if f.ID == dstID {
			dstIdx = i
		}
	}
	if srcIdx < 0 || dstIdx < 0 {
		return folders, false
	}
	moved := ordered[srcIdx]
	targetPinned := ordered[dstIdx].Pinned
	moved.Pinned = targetPinned

	without := make([]WorkspaceFolder, 0, len(ordered)-1)
	without = append(without, ordered[:srcIdx]...)
	without = append(without, ordered[srcIdx+1:]...)

	// 重新定位目标在移除源之后的索引
	newDst := -1
	for i, f := range without {
		if f.ID == dstID {
			newDst = i
			break
		}
	}
	if newDst < 0 {
		return folders, false
	}
	insertAt := newDst
	if insertAfter {
		insertAt = newDst + 1
	}

	res := make([]WorkspaceFolder, 0, len(ordered))
	res = append(res, without[:insertAt]...)
	res = append(res, moved)
	res = append(res, without[insertAt:]...)
	res = SortWorkspaceFolders(res, FolderSortManual)
	return res, true
}

// MoveFolderToEdge 将指定文件夹移动到所属分组（置顶或普通）的最顶部或最底部
func MoveFolderToEdge(folders []WorkspaceFolder, folderID string, toTop bool) ([]WorkspaceFolder, bool) {
	ordered := SortWorkspaceFolders(folders, FolderSortManual)
	srcIdx := -1
	for i, f := range ordered {
		if f.ID == folderID {
			srcIdx = i
			break
		}
	}
	if srcIdx < 0 {
		return folders, false
	}
	pinned := ordered[srcIdx].Pinned
	firstSame, lastSame := -1, -1
	for i, f := range ordered {
		if f.Pinned == pinned {
			if firstSame < 0 {
				firstSame = i
			}
			lastSame = i
		}
	}
	if toTop {
		if srcIdx == firstSame {
			return ordered, false
		}
		return MoveFolderRelative(ordered, folderID, ordered[firstSame].ID, false)
	}
	if srcIdx == lastSame {
		return ordered, false
	}
	return MoveFolderRelative(ordered, folderID, ordered[lastSame].ID, true)
}

// StepMoveFolder 在所属分组内将指定文件夹向上（delta < 0）或向下（delta > 0）移动一位
func StepMoveFolder(folders []WorkspaceFolder, folderID string, delta int) ([]WorkspaceFolder, bool) {
	if delta == 0 {
		return folders, false
	}
	ordered := SortWorkspaceFolders(folders, FolderSortManual)
	srcIdx := -1
	for i, f := range ordered {
		if f.ID == folderID {
			srcIdx = i
			break
		}
	}
	if srcIdx < 0 {
		return folders, false
	}
	dstIdx := srcIdx + delta
	if dstIdx < 0 || dstIdx >= len(ordered) {
		return ordered, false
	}
	// 同分组内移动，避免误改置顶属性
	if ordered[dstIdx].Pinned != ordered[srcIdx].Pinned {
		return ordered, false
	}
	ordered[srcIdx], ordered[dstIdx] = ordered[dstIdx], ordered[srcIdx]
	return ordered, true
}

// MergeImportedFolders 将解析选中的条目按规范路径去重合并到既有文件夹列表（保留既有顺序与置顶标记）
func MergeImportedFolders(existing []WorkspaceFolder, incoming []WorkspaceFolder) ([]WorkspaceFolder, int) {
	out := make([]WorkspaceFolder, 0, len(existing)+len(incoming))
	seen := make(map[string]bool, len(existing)+len(incoming))
	for _, f := range existing {
		k := canonicalPathKey(f.Path)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}
	added := 0
	for _, f := range incoming {
		k := canonicalPathKey(f.Path)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if f.ID == "" {
			f.ID = FolderIDForPath(f.Path)
		}
		if strings.TrimSpace(f.Name) == "" {
			f.Name = DefaultFolderDisplayName(f.Path)
		}
		out = append(out, f)
		added++
	}
	return out, added
}
