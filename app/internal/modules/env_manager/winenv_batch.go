package envmgr

import (
	"errors"
	"fmt"
	"strings"

	"agent_deck/internal/kit/i18n"
)

var ErrEnvChanged = errors.New("environment changed during operation")

func envChangedError(name string) error {
	return i18n.NewError("t_err_envmgr_changed", "{name} changed during this operation. External changes were preserved; refresh and confirm again.", i18n.Args{"name": name}, ErrEnvChanged)
}

// PathRemovalTarget 记录待删目录、出现序号与确认前的副本总数；副本数量变化时不得猜测目标身份。
type PathRemovalTarget struct {
	Scope       EnvVarScope `json:"scope"`
	Raw         string      `json:"raw"`
	Occurrence  int         `json:"occurrence"`
	Count       int         `json:"count"`
	ExpectedRaw string      `json:"expectedRaw"`
}

// PathRawMatchKey 返回用于精确识别 PATH 原文条目的规范化匹配键（不区分大小写、去除首尾空白）。
func PathRawMatchKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// PathItemIdentityKey 将副本数量纳入选择键，刷新后不把旧选择迁移到另一副本。
func PathItemIdentityKey(scope EnvVarScope, raw string, occurrence, count int) string {
	return fmt.Sprintf("%s|%s|#%d/%d", scope, PathRawMatchKey(raw), occurrence, count)
}

func BuildPathRemovalTargets(items []PathItem) []PathRemovalTarget {
	counts, seen := map[string]int{}, map[string]int{}
	for _, it := range items {
		counts[string(it.Scope)+"|"+PathRawMatchKey(it.Raw)]++
	}
	targets := make([]PathRemovalTarget, len(items))
	for i, it := range items {
		key := string(it.Scope) + "|" + PathRawMatchKey(it.Raw)
		targets[i] = PathRemovalTarget{Scope: it.Scope, Raw: it.Raw, Occurrence: seen[key], Count: counts[key]}
		seen[key]++
	}
	return targets
}

// BuildPathItemIdentities 遍历完整 PATH 条目列表，返回与每条记录一一对应的稳定身份键和同目录出现序号。
func BuildPathItemIdentities(items []PathItem) (keys []string, occurrences []int) {
	keys = make([]string, len(items))
	occurrences = make([]int, len(items))
	for i, target := range BuildPathRemovalTargets(items) {
		occurrences[i] = target.Occurrence
		keys[i] = PathItemIdentityKey(target.Scope, target.Raw, target.Occurrence, target.Count)
	}
	return keys, occurrences
}

// RemovePathEntriesByIndex 按原始下标集合精准剔除 PATH 条目，保持其余条目顺序不变并返回剩余与已移除切片。
func RemovePathEntriesByIndex(raw string, removeIdx map[int]bool) (after []string, removed []string) {
	entries := SplitRawPathEntries(raw)
	if len(entries) == 0 {
		return nil, nil
	}
	after = make([]string, 0, len(entries))
	for i, seg := range entries {
		if removeIdx[i] {
			removed = append(removed, seg)
			continue
		}
		after = append(after, seg)
	}
	return after, removed
}

// RemovePathTargetsFromRaw 基于最新实时 PATH 原文，仅移除指定身份（Raw + Occurrence）的目标条目，
// 完整保留确认期间新增的其他目录，也不会复活已被其他操作移除的旧目录。
func RemovePathTargetsFromRaw(currentRaw string, targets []PathRemovalTarget) (after []string, removed []string, err error) {
	for _, target := range targets {
		if target.ExpectedRaw == "" || currentRaw != target.ExpectedRaw {
			return nil, nil, envChangedError("PATH")
		}
	}
	entries := SplitRawPathEntries(currentRaw)
	counts := map[string]int{}
	for _, seg := range entries {
		counts[PathRawMatchKey(seg)]++
	}
	want := make(map[string]map[int]bool, len(targets))
	for _, t := range targets {
		mk := PathRawMatchKey(t.Raw)
		occ := t.Occurrence
		if mk == "" || t.Count <= 0 || occ < 0 || occ >= t.Count || (counts[mk] != 0 && counts[mk] != t.Count) {
			return nil, nil, envChangedError("PATH")
		}
		if want[mk] == nil {
			want[mk] = map[int]bool{}
		}
		want[mk][occ] = true
	}
	if len(want) == 0 {
		return entries, nil, nil
	}

	seen := make(map[string]int, len(entries))
	after = make([]string, 0, len(entries))
	for _, seg := range entries {
		mk := PathRawMatchKey(seg)
		occ := seen[mk]
		seen[mk] = occ + 1
		if occMap := want[mk]; occMap != nil && occMap[occ] {
			removed = append(removed, seg)
			continue
		}
		after = append(after, seg)
	}
	return after, removed, nil
}

// ValidateEnvVarDeletionTargets is also used by the isolated demo before any removal is applied.
func ValidateEnvVarDeletionTargets(vars []EnvVarEntry, targets []EnvVarChange) error {
	for _, target := range targets {
		if target.Expected == nil {
			continue
		}
		found := false
		for _, current := range vars {
			if current.Scope != target.Scope || !strings.EqualFold(current.Name, target.Name) {
				continue
			}
			kind := current.RegType
			if kind == "" {
				kind = "REG_SZ"
			}
			if !target.Expected.Existed || current.Value != target.Expected.Value || kind != target.Expected.RegType {
				return envChangedError(target.Name)
			}
			found = true
			break
		}
		if !found {
			return envChangedError(target.Name)
		}
	}
	return nil
}
