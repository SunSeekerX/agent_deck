package updater

import (
	"strconv"
	"strings"
)

// 以下构建元数据由 build.ps1 / package.ps1 通过 -ldflags 注入（采用单整数递增版本号：1, 2, 3...），
// 默认值与仓库根 package.json 保持同步（由 app/scripts/version.mjs 自动维护）。
var (
	BuildVersion         = "14"
	BuildChannel         = "stable"
	BuildCommit          = ""
	BuildTime            = ""
	BuildProfile         = ""
	BuildTags            = ""
	BuildCompiler        = ""
	BuildUpdatePublicKey = ""
)

// PEVersion 返回满足 Windows PE VS_FIXEDFILEINFO 规范的四段式映射版本号（如 v3 -> 3.0.0.0）
func PEVersion() string {
	parts, _ := splitVersion(BuildVersion)
	var nums [4]int
	for i := 0; i < 4 && i < len(parts); i++ {
		nums[i] = parts[i]
	}
	if nums[0] <= 0 {
		nums[0] = 1
	}
	return strconv.Itoa(nums[0]) + "." + strconv.Itoa(nums[1]) + "." + strconv.Itoa(nums[2]) + "." + strconv.Itoa(nums[3])
}

// DisplayVersion 返回带 v 前缀的规范版本号字符串
func DisplayVersion() string {
	v := strings.TrimSpace(BuildVersion)
	if v == "" {
		return "v1"
	}
	return "v" + strings.TrimPrefix(v, "v")
}

// CompareVersions 按完整 SemVer 2.0.0 规范比较两个版本号（支持带 v 前缀、多段数字与预发布数字段排序）；
// 返回 -1 (a < b), 0 (a == b), 1 (a > b)
func CompareVersions(a, b string) int {
	pa, preA := splitVersion(a)
	pb, preB := splitVersion(b)

	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	// 正式版高于同号预发布版（如 1.1.0 > 1.1.0-beta.1）
	if preA == "" && preB != "" {
		return 1
	}
	if preA != "" && preB == "" {
		return -1
	}
	if preA == "" && preB == "" {
		return 0
	}
	return comparePrerelease(preA, preB)
}

// comparePrerelease 按 SemVer 2.0.0 规则逐段比较预发布标识符：
// 1. 双纯数字标识符按整数比较（如 beta.9 < beta.10）；
// 2. 纯数字标识符优先级低于含字母的标识符；
// 3. 字母数字标识符按 ASCII 字典序比较；
// 4. 所有共同前缀相同时，段数更多的预发布版本优先级更高。
func comparePrerelease(a, b string) int {
	partsA := strings.Split(a, ".")
	partsB := strings.Split(b, ".")
	minLen := len(partsA)
	if len(partsB) < minLen {
		minLen = len(partsB)
	}
	for i := 0; i < minLen; i++ {
		sa, sb := partsA[i], partsB[i]
		if sa == sb {
			continue
		}
		na, isNumA := parseStrictUint(sa)
		nb, isNumB := parseStrictUint(sb)
		switch {
		case isNumA && isNumB:
			if na < nb {
				return -1
			}
			return 1
		case isNumA && !isNumB:
			return -1
		case !isNumA && isNumB:
			return 1
		default:
			if sa < sb {
				return -1
			}
			return 1
		}
	}
	if len(partsA) < len(partsB) {
		return -1
	}
	if len(partsA) > len(partsB) {
		return 1
	}
	return 0
}

func parseStrictUint(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func splitVersion(raw string) ([]int, string) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	pre := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = strings.ToLower(s[idx+1:])
		s = s[:idx]
	}
	if s == "" {
		return []int{0}, pre
	}
	parts := strings.Split(s, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			n = 0
		}
		nums = append(nums, n)
	}
	return nums, pre
}
