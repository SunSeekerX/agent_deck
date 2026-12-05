//go:build !windows

package envmgr

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// EnvVarChange 表示对环境变量的修改意图
type EnvVarChange struct {
	Scope    EnvVarScope          `json:"scope"`
	Name     string               `json:"name"`
	Delete   bool                 `json:"delete,omitempty"`
	Value    string               `json:"value,omitempty"`
	RegType  string               `json:"regType,omitempty"`
	Expected *EnvSnapshotVarState `json:"expected,omitempty"`
}

// IsWindowsAdmin 在非 Windows 平台恒为 false
func IsWindowsAdmin() bool { return false }

// ReadWinEnvState 在非 Windows 平台返回当前进程环境变量只读快照（用于开发/测试）
func ReadWinEnvState() WinEnvState {
	var vars []EnvVarEntry
	for _, pair := range os.Environ() {
		k, v, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.EqualFold(k, "PATH") {
			continue
		}
		pathLike := IsPathLikeValue(v)
		pathExists := false
		if pathLike {
			if _, err := os.Stat(v); err == nil {
				pathExists = true
			}
		}
		vars = append(vars, EnvVarEntry{
			Name:       k,
			Value:      v,
			Expanded:   v,
			Scope:      ScopeUser,
			RegType:    "REG_SZ",
			IsPathLike: pathLike,
			PathExists: pathExists,
			IsSecret:   IsSensitiveEnvName(k),
		})
	}
	sort.Slice(vars, func(i, j int) bool {
		return strings.ToLower(vars[i].Name) < strings.ToLower(vars[j].Name)
	})
	rawPath := os.Getenv("PATH")
	var items []PathItem
	seen := map[string]bool{}
	invalidCnt, dupCnt := 0, 0
	for i, seg := range filepath.SplitList(rawPath) {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		info, err := os.Stat(seg)
		exists := err == nil && info.IsDir()
		dup := seen[seg]
		seen[seg] = true
		if !exists {
			invalidCnt++
		}
		if dup {
			dupCnt++
		}
		items = append(items, PathItem{
			Index:       i,
			Scope:       ScopeUser,
			Raw:         seg,
			Expanded:    seg,
			Exists:      exists,
			Duplicate:   dup,
			RuntimeHint: DetectPathRuntimeHint(seg),
		})
	}
	psSync, cmdHint := BuildEnvRefreshScripts()
	return WinEnvState{
		Vars:           vars,
		PathItems:      items,
		UserPathRaw:    rawPath,
		UserPathLen:    len(rawPath),
		InvalidPathCnt: invalidCnt,
		DupPathCnt:     dupCnt,
		PowerShellSync: psSync,
		CMDSyncHint:    cmdHint,
	}
}

// RefreshWindowsEnvironment 在非 Windows 平台为无操作
func RefreshWindowsEnvironment() int { return 0 }

func errWinOnly() error {
	return i18n.NewError("t_err_envmgr_path_windows_only", "Windows registry environment management is only supported on Windows", nil, nil)
}

func ApplyEnvBatchWithBackup(_ []EnvVarChange, _, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func SetEnvVarWithBackup(_ EnvVarScope, _, _, _, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func DeleteEnvVarWithBackup(_ EnvVarScope, _, _ string, _ ...*EnvSnapshotVarState) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func DeleteEnvVarsBatchWithBackup(_ []EnvVarChange, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func UpdatePathEntriesWithBackup(_ EnvVarScope, _ []string, _, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func UpdateBothScopePathEntriesWithBackup(_, _ *[]string, _, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func RemovePathTargetsWithBackup(_ []PathRemovalTarget, _, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

func CleanupPathWithBackup(_ EnvVarScope, _, _ bool, _ string) (PathCleanupPlan, EnvMutationResult, error) {
	return PathCleanupPlan{}, EnvMutationResult{}, errWinOnly()
}

func RestoreEnvSnapshot(_, _ string) (EnvMutationResult, error) {
	return EnvMutationResult{}, errWinOnly()
}

// ScanCommandShadows 在非 Windows 平台扫描 PATH 多命中
func ScanCommandShadows(state WinEnvState) []CommandShadow {
	watched := []string{"node", "npm", "python3", "python", "java", "go", "rustc", "php", "dotnet", "git", "bun", "uv"}
	var out []CommandShadow
	for _, cmd := range watched {
		var hits []string
		seen := map[string]bool{}
		for _, it := range state.PathItems {
			if !it.Exists {
				continue
			}
			cand := filepath.Join(it.Expanded, cmd)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				if !seen[cand] {
					seen[cand] = true
					hits = append(hits, cand)
				}
			}
		}
		if len(hits) > 0 {
			out = append(out, CommandShadow{
				Command:     cmd,
				ActivePath:  hits[0],
				Candidates:  hits,
				HasConflict: len(hits) > 1,
			})
		}
	}
	return out
}
