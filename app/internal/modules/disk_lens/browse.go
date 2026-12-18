package disklens

import (
	"errors"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// BrowseEntry 表示普通文件管理模式下的单层实时目录项
type BrowseEntry struct {
	Name        string
	FullPath    string
	IsDir       bool
	Flags       uint16
	LogicalSize int64
	AllocSize   int64
	ModTime     int64
	Attr        *Attribution
}

// BrowseBreadcrumb 表示文件管理面包屑中的单级路径
type BrowseBreadcrumb struct {
	Name     string
	FullPath string
}

func RelativeTargetPath(target ScanTarget, base, candidate string) (string, bool) {
	base = NormalizeBrowsePath(target, base)
	candidate = NormalizeBrowsePath(target, candidate)
	sep := `\`
	if target.Kind == TargetWSL {
		sep = "/"
	}
	prefix := strings.TrimRight(base, sep) + sep
	if target.Kind == TargetWSL {
		if candidate == base {
			return "", true
		}
		if strings.HasPrefix(candidate, prefix) {
			return candidate[len(prefix):], true
		}
	} else {
		if strings.EqualFold(candidate, base) {
			return "", true
		}
		if rel, _, ok := trimWinRootPrefix(candidate, base); ok {
			return rel, true
		}
	}
	return "", false
}

// ContainsDeletePath compares names from a scan without folding distinct Windows siblings.
func ContainsDeletePath(target ScanTarget, base, candidate string) bool {
	if base == "" || candidate == "" {
		return false
	}
	if target.Kind == TargetWSL {
		if !strings.HasPrefix(base, "/") || !strings.HasPrefix(candidate, "/") {
			return false
		}
		base, candidate = path.Clean(base), path.Clean(candidate)
		return base == candidate || strings.HasPrefix(candidate, strings.TrimRight(base, "/")+"/")
	}
	base = WindowsDeletePath(base)
	candidate = WindowsDeletePath(candidate)
	return base == candidate || strings.HasPrefix(candidate, strings.TrimRight(base, "\\")+"\\")
}

func WindowsDeletePath(p string) string {
	clean := filepath.Clean(p)
	if len(clean) >= 2 && clean[1] == ':' && clean[0] >= 'a' && clean[0] <= 'z' {
		return strings.ToUpper(clean[:1]) + clean[1:]
	}
	return clean
}

func JoinTargetPath(target ScanTarget, base, relative string) string {
	if target.Kind == TargetWSL {
		return path.Join(base, relative)
	}
	return filepath.Join(base, relative)
}

func RelocatedFolderTarget(target ScanTarget, newPath string) ScanTarget {
	target.Path = NormalizeBrowsePath(target, newPath)
	if target.Kind == TargetWSL {
		target.ID = "wsl:" + strings.ToLower(target.Distro)
		target.Label = "WSL · " + target.Distro
		if target.Path != "/" {
			target.ID += ":" + target.Path
			target.Label = target.Distro + " · " + target.Path
		}
	} else if target.Kind == TargetFolder {
		target.ID = "folder:" + WindowsDeletePath(target.Path)
		target.Label = filepath.Base(target.Path)
	}
	return target
}

// NormalizeBrowsePath 规范化文件管理路径（Windows 驱动器根确保带尾部反斜杠；WSL 完整保留合法反斜杠与空格字符）
func NormalizeBrowsePath(target ScanTarget, raw string) string {
	if target.Kind == TargetWSL {
		if raw == "" {
			return "/"
		}
		p := raw
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		return path.Clean(p)
	}
	p := strings.TrimSpace(raw)
	if p == "" {
		p = target.Path
	}
	p = strings.ReplaceAll(p, "/", `\`)
	if len(p) == 2 && p[1] == ':' {
		return strings.ToUpper(p) + `\`
	}
	clean := filepath.Clean(p)
	if len(clean) == 2 && clean[1] == ':' {
		clean += `\`
	}
	return clean
}

// ParentDirPath 计算当前浏览路径的父目录；若已处于根目录则返回 ("", false)
func ParentDirPath(target ScanTarget, cur string) (string, bool) {
	norm := NormalizeBrowsePath(target, cur)
	if target.Kind == TargetWSL {
		if norm == "/" {
			return "", false
		}
		parent := path.Dir(norm)
		if parent == norm {
			return "", false
		}
		return parent, true
	}
	if len(norm) <= 3 && strings.HasSuffix(norm, `:\`) {
		return "", false
	}
	trimmed := strings.TrimRight(norm, `\`)
	idx := strings.LastIndexByte(trimmed, '\\')
	if idx < 0 {
		return "", false
	}
	parent := trimmed[:idx]
	if len(parent) == 2 && parent[1] == ':' {
		parent += `\`
	}
	if strings.EqualFold(parent, norm) {
		return "", false
	}
	return parent, true
}

// BrowseBreadcrumbs 将当前路径拆解为面包屑导航链
func BrowseBreadcrumbs(target ScanTarget, cur string) []BrowseBreadcrumb {
	norm := NormalizeBrowsePath(target, cur)
	if target.Kind == TargetWSL {
		rootLbl := "/"
		if target.Distro != "" {
			rootLbl = target.Distro + " /"
		}
		crumbs := []BrowseBreadcrumb{{Name: rootLbl, FullPath: "/"}}
		if norm == "/" {
			return crumbs
		}
		segs := splitCleanSegments(norm, '/')
		acc := ""
		for _, s := range segs {
			acc += "/" + s
			crumbs = append(crumbs, BrowseBreadcrumb{Name: s, FullPath: acc})
		}
		return crumbs
	}

	segs := splitCleanSegments(norm, '\\')
	if len(segs) == 0 {
		return []BrowseBreadcrumb{{Name: norm, FullPath: norm}}
	}
	var crumbs []BrowseBreadcrumb
	acc := ""
	for i, s := range segs {
		if i == 0 && len(s) == 2 && s[1] == ':' {
			root := strings.ToUpper(s) + `\`
			acc = root
			crumbs = append(crumbs, BrowseBreadcrumb{Name: root, FullPath: root})
		} else {
			if strings.HasSuffix(acc, `\`) {
				acc += s
			} else if acc == "" {
				acc = s
			} else {
				acc += `\` + s
			}
			crumbs = append(crumbs, BrowseBreadcrumb{Name: s, FullPath: acc})
		}
	}
	return crumbs
}

// ValidateEntryName 校验新建文件夹或重命名的文件名合法性，杜绝路径穿越与非法字符（WSL 保留合法反斜杠与尾随空格）
func ValidateEntryName(name string, isWSL bool) error {
	if isWSL {
		if name == "" || name == "." || name == ".." {
			return errors.New("invalid entry name")
		}
		if strings.ContainsRune(name, '/') || strings.ContainsRune(name, 0) {
			return errors.New("entry name cannot contain '/' or NUL")
		}
		return nil
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return errors.New("invalid entry name")
	}
	if strings.ContainsAny(trimmed, `/\`) || strings.ContainsRune(trimmed, 0) {
		return errors.New("entry name cannot contain path separators")
	}
	if strings.ContainsAny(trimmed, `:*?"<>|`) {
		return errors.New(`Windows name cannot contain : * ? " < > |`)
	}
	if strings.HasSuffix(trimmed, ".") {
		return errors.New("Windows name cannot end with a dot")
	}
	return nil
}

// SortBrowseEntries 对单层实时目录项排序（文件夹默认排在文件前，支持名称/大小/修改时间升降序）
func SortBrowseEntries(entries []BrowseEntry, col SortColumn, asc bool) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		var cmp int
		switch col {
		case SortByAlloc, SortByLogical, SortByPercent:
			switch {
			case a.AllocSize < b.AllocSize:
				cmp = -1
			case a.AllocSize > b.AllocSize:
				cmp = 1
			}
		case SortByModTime:
			switch {
			case a.ModTime < b.ModTime:
				cmp = -1
			case a.ModTime > b.ModTime:
				cmp = 1
			}
		}
		if cmp == 0 {
			al := strings.ToLower(a.Name)
			bl := strings.ToLower(b.Name)
			switch {
			case al < bl:
				cmp = -1
			case al > bl:
				cmp = 1
			default:
				cmp = strings.Compare(a.Name, b.Name)
			}
		}
		if asc {
			return cmp < 0
		}
		return cmp > 0
	})
}
