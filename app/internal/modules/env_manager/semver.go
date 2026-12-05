package envmgr

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

var semverExtractRe = regexp.MustCompile(`(?i)(?:^|[^0-9.])v?(\d+)\.(\d+)(?:\.(\d+))?`)

// SemVer 表示三段式语义化版本号
type SemVer struct {
	Major int
	Minor int
	Patch int
}

// ExtractVersion 从工具 `--version` 原始输出中提取标准化的 `major.minor.patch` 版本串（兼容 Windows UTF-16LE 输出）
func ExtractVersion(raw string) string {
	// Windows 下 wsl.exe --version 等命令可能输出 UTF-16LE（带 \x00 与 FF FE BOM），轻量剥离便于正则提取
	cleaned := strings.ReplaceAll(raw, "\x00", "")
	cleaned = strings.TrimLeft(cleaned, "\xff\xfe\xef\xbb\xbf")
	text := strings.TrimSpace(cleaned)
	if text == "" {
		return ""
	}
	// 优先仅取前两行避免误匹配长版权文本中的年份或数字
	lines := strings.Split(text, "\n")
	head := strings.TrimSpace(lines[0])
	if len(lines) > 1 && !semverExtractRe.MatchString(head) {
		head = head + " " + strings.TrimSpace(lines[1])
	}
	m := semverExtractRe.FindStringSubmatch(head)
	if len(m) < 3 {
		return ""
	}
	if m[3] == "" {
		return m[1] + "." + m[2] + ".0"
	}
	return m[1] + "." + m[2] + "." + m[3]
}

// ParseSemVer 解析版本号为结构化三段整数
func ParseSemVer(raw string) (SemVer, bool) {
	v := ExtractVersion(raw)
	if v == "" {
		return SemVer{}, false
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return SemVer{}, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat := 0
	if len(parts) >= 3 {
		pat, _ = strconv.Atoi(parts[2])
	}
	if err1 != nil || err2 != nil {
		return SemVer{}, false
	}
	return SemVer{Major: maj, Minor: min, Patch: pat}, true
}

// CompareVersion 比较两个版本号（a < b 返回 -1，a == b 返回 0，a > b 返回 1）
func CompareVersion(a, b string) (int, bool) {
	va, okA := ParseSemVer(a)
	vb, okB := ParseSemVer(b)
	if !okA || !okB {
		return 0, false
	}
	if va.Major != vb.Major {
		if va.Major < vb.Major {
			return -1, true
		}
		return 1, true
	}
	if va.Minor != vb.Minor {
		if va.Minor < vb.Minor {
			return -1, true
		}
		return 1, true
	}
	if va.Patch != vb.Patch {
		if va.Patch < vb.Patch {
			return -1, true
		}
		return 1, true
	}
	return 0, true
}

// parseBoundSemVer 解析约束边界版本号（支持单段如 "25"、双段 "22.19"、三段 "24.16.0"）
func parseBoundSemVer(raw string) (SemVer, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(raw, "v"), "V"))
	if s == "" {
		return SemVer{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return SemVer{}, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return SemVer{}, false
	}
	min, pat := 0, 0
	if len(parts) >= 2 {
		min, err = strconv.Atoi(parts[1])
		if err != nil {
			return SemVer{}, false
		}
	}
	if len(parts) >= 3 {
		pat, err = strconv.Atoi(parts[2])
		if err != nil {
			return SemVer{}, false
		}
	}
	return SemVer{Major: maj, Minor: min, Patch: pat}, true
}

func cmpSemVerStruct(a, b SemVer) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	return 0
}

// SatisfiesVersionConstraint 检查当前版本号是否满足版本约束：
// 支持纯最低版本号（如 "22.19.0" 等价于 >=22.19.0）以及 npm 风格多区间组合（如 ">=24.16.0 <25 || >=26.1.0"）。
// 返回 (是否满足, 约束表达式与当前版本是否均合法)。
func SatisfiesVersionConstraint(current, constraint string) (bool, bool) {
	cur, ok := ParseSemVer(current)
	if !ok {
		return false, false
	}
	expr := strings.TrimSpace(constraint)
	if expr == "" {
		return true, true
	}
	// 无运算符的纯版本号按 >= 最低版本处理，保持向后兼容
	if !strings.ContainsAny(expr, "<>=| ") {
		bound, bok := parseBoundSemVer(expr)
		if !bok {
			return false, false
		}
		return cmpSemVerStruct(cur, bound) >= 0, true
	}

	orClauses := strings.Split(expr, "||")
	validClauseSeen := false
	for _, clause := range orClauses {
		tokens := strings.Fields(strings.TrimSpace(clause))
		if len(tokens) == 0 {
			continue
		}
		clauseOK := true
		for i := 0; i < len(tokens); i++ {
			tok := tokens[i]
			op := ""
			verStr := ""
			switch {
			case strings.HasPrefix(tok, ">="):
				op, verStr = ">=", strings.TrimPrefix(tok, ">=")
			case strings.HasPrefix(tok, "<="):
				op, verStr = "<=", strings.TrimPrefix(tok, "<=")
			case strings.HasPrefix(tok, ">"):
				op, verStr = ">", strings.TrimPrefix(tok, ">")
			case strings.HasPrefix(tok, "<"):
				op, verStr = "<", strings.TrimPrefix(tok, "<")
			case strings.HasPrefix(tok, "="):
				op, verStr = "=", strings.TrimPrefix(tok, "=")
			default:
				op, verStr = ">=", tok
			}
			// 兼容 ">= 22.19.0" 运算符与版本号间带空格的写法
			if verStr == "" && i+1 < len(tokens) {
				i++
				verStr = tokens[i]
			}
			bound, bok := parseBoundSemVer(verStr)
			if !bok {
				return false, false
			}
			validClauseSeen = true
			cmp := cmpSemVerStruct(cur, bound)
			switch op {
			case ">=":
				if cmp < 0 {
					clauseOK = false
				}
			case "<=":
				if cmp > 0 {
					clauseOK = false
				}
			case ">":
				if cmp <= 0 {
					clauseOK = false
				}
			case "<":
				if cmp >= 0 {
					clauseOK = false
				}
			case "=":
				if cmp != 0 {
					clauseOK = false
				}
			}
		}
		if clauseOK {
			return true, true
		}
	}
	if !validClauseSeen {
		return false, false
	}
	return false, true
}

// FormatMinVersionShort 将 "20.0.0" 格式化为更紧凑的 "20" / "22.19"，若为复合范围约束则原样返回
func FormatMinVersionShort(minVer string) string {
	trimmed := strings.TrimSpace(minVer)
	if strings.ContainsAny(trimmed, "<>=| ") {
		return trimmed
	}
	sv, ok := ParseSemVer(trimmed)
	if !ok {
		return trimmed
	}
	if sv.Patch == 0 && sv.Minor == 0 {
		return fmt.Sprintf("%d", sv.Major)
	}
	if sv.Patch == 0 {
		return fmt.Sprintf("%d.%d", sv.Major, sv.Minor)
	}
	return fmt.Sprintf("%d.%d.%d", sv.Major, sv.Minor, sv.Patch)
}

// IsVersionOutdated compares SemVer releases, including calendar versions and prereleases.
func IsVersionOutdated(current, latest string) bool {
	normalize := func(v string) string { return "v" + strings.TrimLeft(strings.TrimSpace(v), "vV") }
	cur, lat := normalize(current), normalize(latest)
	return semver.IsValid(cur) && semver.IsValid(lat) && semver.Compare(cur, lat) < 0
}

func isValidPackageSemVer(version string) bool {
	return semver.IsValid("v" + strings.TrimLeft(strings.TrimSpace(version), "vV"))
}

func IsPackageVersionOutdated(managerID, current, latest string) bool {
	if managerID == "pip" || managerID == "uv_tool" {
		cmp, ok := comparePythonVersions(current, latest)
		return ok && cmp < 0
	}
	return IsVersionOutdated(current, latest)
}
