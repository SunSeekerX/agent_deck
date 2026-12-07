package windrv

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IsValidOEMInfName 严格校验已发布驱动名称必须满足 ^oem[0-9]+\.inf$（大小写不敏感），杜绝参数注入。
func IsValidOEMInfName(name string) bool {
	s := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(s, "oem") || !strings.HasSuffix(s, ".inf") {
		return false
	}
	num := s[3 : len(s)-4]
	if num == "" || len(num) > 8 {
		return false
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return false
		}
	}
	return true
}

func oemNumber(name string) int {
	s := strings.ToLower(strings.TrimSpace(name))
	if !IsValidOEMInfName(s) {
		return 1 << 30
	}
	n, err := strconv.Atoi(s[3 : len(s)-4])
	if err != nil {
		return 1 << 30
	}
	return n
}

// MakeProtectionKey 生成三元组保护键 oemNN|original_inf|version，防止 Windows 复用 oemNN 编号导致错锁。
func MakeProtectionKey(publishedName, originalName string, ver DriverVersion) string {
	return strings.ToLower(strings.TrimSpace(publishedName)) + "|" +
		strings.ToLower(strings.TrimSpace(originalName)) + "|" +
		strings.ToLower(ver.String())
}

// IsPermanentlyExemptInf 永久豁免不得自动勾选删除的特殊系统关键驱动（如 ntprint.inf 由打印假脱机非 PnP 引用）。
func IsPermanentlyExemptInf(originalName string) bool {
	return strings.EqualFold(strings.TrimSpace(originalName), "ntprint.inf")
}

type driverGroupKey struct {
	class       string
	extensionID string
	provider    string
	originalInf string
}

// ClassifyPackages 按严格偏序模型对全部 DriverStore 第三方驱动包进行分类并计算可自动勾选标志：
// - 同组四元组: (Class, ExtensionID, Provider, OriginalName)
// - 严格取代 (OldSuperseded): 存在同组包 c 满足 c.Version >= p.Version && c.Date >= p.Date 且至少一项严格更大
// - 重复包 (OldDuplicate): 同组同 Version 且同 Date，保留在用（或 oemNN 编号最小）者，其余标旧
// - 冲突复核 (Review): 同组存在版本更高但日期更早（或反之）的倒挂包，绝不自动判旧
// - AutoSelectable 门禁: 仅限 (OldSuperseded || OldDuplicate) && !InUse && !BootCritical && !Protected && !ntprint.inf
func ClassifyPackages(pkgs []DriverPackage, protectedKeys map[string]bool) {
	groups := make(map[driverGroupKey][]int, len(pkgs))
	for i := range pkgs {
		p := &pkgs[i]
		p.ProtectionKey = MakeProtectionKey(p.PublishedName, p.OriginalName, p.Version)
		if protectedKeys != nil && protectedKeys[p.ProtectionKey] {
			p.Protected = true
		}
		p.ActiveDeviceCount = 0
		p.DisconnectedDeviceCount = 0
		for _, dev := range p.Devices {
			if dev.Present {
				p.ActiveDeviceCount++
			} else {
				p.DisconnectedDeviceCount++
			}
		}
		p.InUse = p.ActiveDeviceCount > 0 || p.DisconnectedDeviceCount > 0

		k := driverGroupKey{
			class:       strings.ToLower(strings.TrimSpace(p.Class)),
			extensionID: strings.ToLower(strings.TrimSpace(p.ExtensionID)),
			provider:    strings.ToLower(strings.TrimSpace(p.Provider)),
			originalInf: strings.ToLower(strings.TrimSpace(p.OriginalName)),
		}
		groups[k] = append(groups[k], i)
	}

	for _, idxs := range groups {
		if len(idxs) == 1 {
			p := &pkgs[idxs[0]]
			assignSingleStatus(p)
			continue
		}

		// 先识别完全同版同日期重复包，确定每份签名的保留胜者
		type verDateKey struct {
			ver  DriverVersion
			date int64
		}
		dupBuckets := map[verDateKey][]int{}
		for _, idx := range idxs {
			p := pkgs[idx]
			dk := verDateKey{ver: p.Version, date: truncateDayUnix(p.Date)}
			dupBuckets[dk] = append(dupBuckets[dk], idx)
		}
		duplicateLosers := map[int]string{}
		for _, b := range dupBuckets {
			if len(b) <= 1 {
				continue
			}
			sort.Slice(b, func(i, j int) bool {
				pi, pj := pkgs[b[i]], pkgs[b[j]]
				if pi.ActiveDeviceCount != pj.ActiveDeviceCount {
					return pi.ActiveDeviceCount > pj.ActiveDeviceCount
				}
				if pi.InUse != pj.InUse {
					return pi.InUse
				}
				return oemNumber(pi.PublishedName) < oemNumber(pj.PublishedName)
			})
			winner := pkgs[b[0]].PublishedName
			for _, loserIdx := range b[1:] {
				duplicateLosers[loserIdx] = winner
			}
		}

		// 逐包执行严格偏序比较
		for _, idx := range idxs {
			p := &pkgs[idx]
			pDate := truncateDayUnix(p.Date)

			var supersededBy string
			hasConflict := false
			for _, otherIdx := range idxs {
				if otherIdx == idx {
					continue
				}
				c := pkgs[otherIdx]
				cDate := truncateDayUnix(c.Date)
				vCmp := c.Version.Compare(p.Version)
				dCmp := cmpInt64(cDate, pDate)

				// 仅在双方日期都有效时才检查版本/日期冲突；缺失日期时按版本比较
				if pDate == 0 || cDate == 0 {
					if vCmp > 0 {
						supersededBy = c.PublishedName
					}
					continue
				}
				if (vCmp > 0 && dCmp >= 0) || (vCmp >= 0 && dCmp > 0) {
					if supersededBy == "" {
						supersededBy = c.PublishedName
					}
				} else if (vCmp > 0 && dCmp < 0) || (vCmp < 0 && dCmp > 0) {
					hasConflict = true
				}
			}

			switch {
			case p.ActiveDeviceCount > 0:
				p.Status = StatusActive
				p.SupersededBy = supersededBy
			case p.DisconnectedDeviceCount > 0:
				p.Status = StatusDisconnectedOnly
				p.SupersededBy = supersededBy
			case supersededBy != "":
				p.Status = StatusOldSuperseded
				p.SupersededBy = supersededBy
			case duplicateLosers[idx] != "":
				p.Status = StatusOldDuplicate
				p.SupersededBy = duplicateLosers[idx]
			case hasConflict:
				p.Status = StatusReview
			default:
				p.Status = StatusUnusedLatest
			}

			p.AutoSelectable = (p.Status == StatusOldSuperseded || p.Status == StatusOldDuplicate) &&
				!p.InUse &&
				!p.BootCritical &&
				!p.Protected &&
				!IsPermanentlyExemptInf(p.OriginalName)
		}
	}
}

func assignSingleStatus(p *DriverPackage) {
	switch {
	case p.ActiveDeviceCount > 0:
		p.Status = StatusActive
	case p.DisconnectedDeviceCount > 0:
		p.Status = StatusDisconnectedOnly
	default:
		p.Status = StatusUnusedLatest
	}
	p.AutoSelectable = false
}

func truncateDayUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Unix()
}

func cmpInt64(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// VerifyTOCTOU 在执行删除前核验最新实时快照中的每个待删包未发生 oemNN 复用、版本漂移或重新绑定设备。
func VerifyTOCTOU(targets []DriverPackage, fresh []DriverPackage, allowInUse bool) (safe []DriverPackage, drifted map[string]string) {
	freshByPub := make(map[string]DriverPackage, len(fresh))
	for _, p := range fresh {
		freshByPub[strings.ToLower(strings.TrimSpace(p.PublishedName))] = p
	}
	drifted = make(map[string]string)
	for _, want := range targets {
		pub := strings.ToLower(strings.TrimSpace(want.PublishedName))
		if !IsValidOEMInfName(pub) {
			drifted[want.PublishedName] = "invalid oem inf name"
			continue
		}
		cur, ok := freshByPub[pub]
		if !ok {
			drifted[want.PublishedName] = "package no longer present in DriverStore"
			continue
		}
		if !strings.EqualFold(cur.OriginalName, want.OriginalName) ||
			cur.Version.Compare(want.Version) != 0 ||
			truncateDayUnix(cur.Date) != truncateDayUnix(want.Date) {
			drifted[want.PublishedName] = fmt.Sprintf("oem inf identity drifted (%s %s -> %s %s)",
				want.OriginalName, want.Version.String(), cur.OriginalName, cur.Version.String())
			continue
		}
		if cur.BootCritical {
			drifted[want.PublishedName] = "package is boot-critical"
			continue
		}
		if cur.Protected || want.Protected {
			drifted[want.PublishedName] = "package is protected by user lock"
			continue
		}
		if !allowInUse && cur.InUse {
			drifted[want.PublishedName] = "package became in-use by a device"
			continue
		}
		safe = append(safe, cur)
	}
	return safe, drifted
}
