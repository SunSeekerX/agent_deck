//go:build windows

package envmgr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

const (
	winMachineEnvRegPath = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	winUserEnvRegPath    = `Environment`

	seeMaskNoCloseProc  = 0x00000040
	swHide              = 0
	errCancelledWindows = 1223
)

var (
	shell32EnvDLL       = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = shell32EnvDLL.NewProc("ShellExecuteExW")
)

type envShellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

// EnvVarChange 表示对单个 Windows 注册表环境变量的设置或删除意图
type EnvVarChange struct {
	Scope    EnvVarScope          `json:"scope"`
	Name     string               `json:"name"`
	Delete   bool                 `json:"delete,omitempty"`
	Value    string               `json:"value,omitempty"`
	RegType  string               `json:"regType,omitempty"` // REG_SZ | REG_EXPAND_SZ
	Expected *EnvSnapshotVarState `json:"expected,omitempty"`
}

func init() {
	appcfg.RegisterRollbackHandler(EnvSnapshotKind, rollbackWinEnvSnapshot, ".envsnap.json")
}

// IsWindowsAdmin 判断当前进程是否具备管理员权限
func IsWindowsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ReadWinEnvState 纯 Go 零子进程读取 Windows 用户与系统级环境变量及 PATH 健康状态
func ReadWinEnvState() WinEnvState {
	machineRawMap, machineTypes := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userRawMap, userTypes := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)

	// 构建用于展开 %VAR% 的合并环境字典（进程默认系统变量 + Machine + User）
	expandMap := buildExpansionEnvMap(machineRawMap, userRawMap)

	userNameSet := make(map[string]bool, len(userRawMap))
	for k := range userRawMap {
		userNameSet[strings.ToLower(k)] = true
	}

	var machinePathRaw, userPathRaw string
	vars := make([]EnvVarEntry, 0, len(machineRawMap)+len(userRawMap))

	appendVars := func(scope EnvVarScope, rawMap map[string]string, typeMap map[string]uint32) {
		for name, val := range rawMap {
			if strings.EqualFold(name, "Path") {
				if scope == ScopeMachine {
					machinePathRaw = val
				} else {
					userPathRaw = val
				}
				continue
			}
			exp := ExpandWindowsEnvString(val, expandMap)
			pathLike := IsPathLikeValue(exp)
			pathExists := false
			if pathLike {
				if _, err := os.Stat(exp); err == nil {
					pathExists = true
				}
			}
			regType := "REG_SZ"
			if typeMap[name] == winreg.EXPAND_SZ {
				regType = "REG_EXPAND_SZ"
			}
			overridden := scope == ScopeMachine && userNameSet[strings.ToLower(name)]
			vars = append(vars, EnvVarEntry{
				Name:             name,
				Value:            val,
				Expanded:         exp,
				Scope:            scope,
				RegType:          regType,
				IsPathLike:       pathLike,
				PathExists:       pathExists,
				OverriddenByUser: overridden,
				IsSecret:         IsSensitiveEnvName(name),
			})
		}
	}

	appendVars(ScopeUser, userRawMap, userTypes)
	appendVars(ScopeMachine, machineRawMap, machineTypes)

	sort.Slice(vars, func(i, j int) bool {
		ni := strings.ToLower(vars[i].Name)
		nj := strings.ToLower(vars[j].Name)
		if ni != nj {
			return ni < nj
		}
		return vars[i].Scope == ScopeUser && vars[j].Scope != ScopeUser
	})

	pathItems, invalidCnt, dupCnt := BuildPathItems(machinePathRaw, userPathRaw, expandMap, nil)
	psSync, cmdHint := BuildEnvRefreshScripts()

	return WinEnvState{
		IsAdmin:        IsWindowsAdmin(),
		Vars:           vars,
		PathItems:      pathItems,
		UserPathRaw:    userPathRaw,
		MachinePathRaw: machinePathRaw,
		UserPathLen:    len(userPathRaw),
		MachinePathLen: len(machinePathRaw),
		InvalidPathCnt: invalidCnt,
		DupPathCnt:     dupCnt,
		PowerShellSync: psSync,
		CMDSyncHint:    cmdHint,
	}
}

func readRegEnvAll(root winreg.Key, subPath string) (map[string]string, map[string]uint32) {
	vals := map[string]string{}
	types := map[string]uint32{}
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return vals, types
	}
	defer k.Close()

	names, err := k.ReadValueNames(-1)
	if err != nil {
		return vals, types
	}
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			continue
		}
		v, vt, err := k.GetStringValue(n)
		if err != nil {
			continue
		}
		vals[n] = v
		types[n] = vt
	}
	return vals, types
}

func buildExpansionEnvMap(machineMap, userMap map[string]string) map[string]string {
	merged := map[string]string{}
	// 保留 Windows 核心动态环境变量（如 USERPROFILE / SystemRoot / ProgramFiles 等）
	for _, pair := range os.Environ() {
		k, v, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.EqualFold(k, "Path") {
			continue
		}
		merged[k] = v
	}
	for k, v := range machineMap {
		if !strings.EqualFold(k, "Path") {
			merged[k] = v
		}
	}
	for k, v := range userMap {
		if !strings.EqualFold(k, "Path") {
			merged[k] = v
		}
	}
	return merged
}

// RefreshWindowsEnvironment 向系统广播 WM_SETTINGCHANGE 并热同步当前 AgentDeck 进程的环境变量块（含合并 PATH）
func RefreshWindowsEnvironment() (syncedCount int) {
	broadcastEnvironmentChange()

	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	// 按 Windows 官方合并顺序同步非 Path 变量：Machine 在先，User 覆盖
	finalVars := map[string]string{}
	for k, v := range machineMap {
		if strings.EqualFold(k, "Path") {
			continue
		}
		finalVars[k] = ExpandWindowsEnvString(v, expandMap)
	}
	for k, v := range userMap {
		if strings.EqualFold(k, "Path") {
			continue
		}
		finalVars[k] = ExpandWindowsEnvString(v, expandMap)
	}
	for k, v := range finalVars {
		if os.Getenv(k) != v {
			_ = os.Setenv(k, v)
			syncedCount++
		}
	}

	// 合并 Machine Path + User Path 并立即回写当前进程 PATH
	var mPath, uPath string
	for k, v := range machineMap {
		if strings.EqualFold(k, "Path") {
			mPath = ExpandWindowsEnvString(v, expandMap)
			break
		}
	}
	for k, v := range userMap {
		if strings.EqualFold(k, "Path") {
			uPath = ExpandWindowsEnvString(v, expandMap)
			break
		}
	}
	var mergedSegs []string
	mergedSegs = append(mergedSegs, SplitRawPathEntries(mPath)...)
	mergedSegs = append(mergedSegs, SplitRawPathEntries(uPath)...)
	if len(mergedSegs) > 0 {
		newPath := strings.Join(mergedSegs, ";")
		if os.Getenv("PATH") != newPath {
			_ = os.Setenv("PATH", newPath)
			syncedCount++
		}
	}
	return syncedCount
}

var (
	winEnvMutationMu      sync.Mutex
	winReadSingleRegEnv   = readSingleRegEnv
	winIsAdmin            = IsWindowsAdmin
	winApplyRegDirect     = applyRegEnvChangesDirect
	winApplyRegElevated   = applyRegEnvChangesElevated
	winRefreshEnvironment = RefreshWindowsEnvironment
)

// ApplyEnvBatchWithBackup captures a backup and conditionally commits each scope as one registry transaction.
func ApplyEnvBatchWithBackup(changes []EnvVarChange, summary, snapDir string) (EnvMutationResult, error) {
	winEnvMutationMu.Lock()
	defer winEnvMutationMu.Unlock()
	var effective, machine, user []EnvVarChange
	var before []EnvSnapshotVarState
	seen := map[string]bool{}
	for _, ch := range changes {
		ch.Name = strings.TrimSpace(ch.Name)
		if ch.Name == "" || strings.ContainsAny(ch.Name, "=\x00") || strings.ContainsRune(ch.Value, '\x00') {
			return EnvMutationResult{}, i18n.NewError("t_err_envmgr_var_name_invalid", "Invalid environment variable name: {name}", i18n.Args{"name": ch.Name}, nil)
		}
		if ch.Scope != ScopeUser && ch.Scope != ScopeMachine {
			ch.Scope = ScopeUser
		}
		key := string(ch.Scope) + ":" + strings.ToLower(ch.Name)
		if seen[key] {
			return EnvMutationResult{}, fmt.Errorf("duplicate environment change: %s", ch.Name)
		}
		seen[key] = true
		st, err := readWinEnvState(ch.Scope, ch.Name)
		if err != nil {
			return EnvMutationResult{}, err
		}
		if ch.Expected != nil && (ch.Expected.Scope != ch.Scope || !strings.EqualFold(ch.Expected.Name, ch.Name) || !sameEnvState(st, *ch.Expected)) {
			return EnvMutationResult{Detail: "conflict"}, envChangedError(ch.Name)
		}
		if ch.RegType == "" {
			ch.RegType = st.RegType
			if !st.Existed && (strings.Contains(ch.Value, "%") || strings.EqualFold(ch.Name, "Path")) {
				ch.RegType = "REG_EXPAND_SZ"
			}
		}
		if ch.RegType != "REG_SZ" && ch.RegType != "REG_EXPAND_SZ" {
			return EnvMutationResult{}, fmt.Errorf("unsupported environment registry type: %s", ch.RegType)
		}
		if sameEnvState(st, envStateAfter(ch)) {
			continue
		}
		ch.Expected = &st
		before = append(before, st)
		effective = append(effective, ch)
		if ch.Scope == ScopeMachine {
			machine = append(machine, ch)
		} else {
			user = append(user, ch)
		}
	}
	if len(effective) == 0 {
		return EnvMutationResult{Summary: summary}, nil
	}
	scopeLabel, targetPath := "user", `HKCU\Environment`
	if len(machine) > 0 {
		scopeLabel, targetPath = "machine", `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
		if len(user) > 0 {
			scopeLabel, targetPath = "mixed", `HKCU+HKLM\Environment`
		}
	}
	if len(effective) == 1 {
		targetPath += `\` + effective[0].Name
	}
	backup, err := SaveEnvSnapshot(snapDir, EnvSnapshotPayload{Timestamp: time.Now().UTC(), Summary: summary, Scope: scopeLabel, Entries: before})
	if err != nil || backup == "" {
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_snapshot_failed", "Failed to save environment backup snapshot", nil, err)
	}
	result := EnvMutationResult{Summary: summary, TargetPath: targetPath, BackupPath: backup}
	var committed [][]EnvVarChange
	for _, group := range [][]EnvVarChange{machine, user} {
		if len(group) == 0 {
			continue
		}
		elevated, applyErr := applyWinEnvScope(group)
		result.UsedElevated = result.UsedElevated || elevated
		if applyErr == nil {
			committed = append(committed, group)
			continue
		}
		var rollbackErr error
		for i := len(committed) - 1; i >= 0; i-- {
			var undo []EnvVarChange
			for _, ch := range committed[i] {
				current, readErr := readWinEnvState(ch.Scope, ch.Name)
				if readErr != nil {
					rollbackErr = errors.Join(rollbackErr, readErr)
					continue
				}
				if sameEnvState(current, *ch.Expected) {
					continue
				}
				after := envStateAfter(ch)
				if !sameEnvState(current, after) {
					rollbackErr = errors.Join(rollbackErr, envChangedError(ch.Name))
					continue
				}
				undo = append(undo, EnvVarChange{Scope: ch.Scope, Name: ch.Name, Delete: !ch.Expected.Existed, Value: ch.Expected.Value, RegType: ch.Expected.RegType, Expected: &after})
			}
			if len(undo) > 0 {
				elevated, undoErr := applyWinEnvScope(undo)
				result.UsedElevated = result.UsedElevated || elevated
				rollbackErr = errors.Join(rollbackErr, undoErr)
			}
		}
		// A lost elevated-process receipt or a failing writer must never hide a remaining mutation.
		for _, ch := range effective {
			current, readErr := readWinEnvState(ch.Scope, ch.Name)
			if readErr != nil || !sameEnvState(current, *ch.Expected) {
				result.Changed = true
			}
			rollbackErr = errors.Join(rollbackErr, readErr)
		}
		failure := errors.Join(applyErr, rollbackErr)
		if errors.Is(failure, ErrEnvChanged) {
			result.Detail = "conflict"
		} else if result.Changed {
			result.Detail = "partial"
		} else if len(committed) > 0 {
			result.Detail = "rolled_back"
		}
		if len(committed) > 0 || result.Changed {
			winRefreshEnvironment()
			result.Refreshed = true
		}
		if result.Changed {
			result.Summary = summary + " (failed; state differs from backup)"
			failure = errors.Join(failure, i18n.NewError("t_err_envmgr_batch_partial", "The operation failed and some values differ from the backup. External changes were preserved; review the current values before restoring.", nil, nil))
		}
		return result, failure
	}
	winRefreshEnvironment()
	result.Changed, result.Refreshed = true, true
	return result, nil
}

func sameEnvState(a, b EnvSnapshotVarState) bool {
	return a.Existed == b.Existed && (!a.Existed || (a.Value == b.Value && a.RegType == b.RegType))
}

func envStateAfter(ch EnvVarChange) EnvSnapshotVarState {
	return EnvSnapshotVarState{Scope: ch.Scope, Name: ch.Name, Existed: !ch.Delete, Value: ch.Value, RegType: ch.RegType}
}

func readWinEnvState(scope EnvVarScope, name string) (EnvSnapshotVarState, error) {
	exists, value, kind, err := winReadSingleRegEnv(scope, name)
	return EnvSnapshotVarState{Scope: scope, Name: name, Existed: exists, Value: value, RegType: regTypeName(kind)}, err
}

func applyWinEnvScope(changes []EnvVarChange) (bool, error) {
	if changes[0].Scope == ScopeMachine {
		if !winIsAdmin() {
			return true, winApplyRegElevated(changes)
		}
		return false, winApplyRegDirect(winreg.LOCAL_MACHINE, winMachineEnvRegPath, changes)
	}
	return false, winApplyRegDirect(winreg.CURRENT_USER, winUserEnvRegPath, changes)
}

// SetEnvVarWithBackup 安全设置或新增 Windows 环境变量（含备份、按需 UAC 与刷新）
func SetEnvVarWithBackup(scope EnvVarScope, name, value, regType, snapDir string) (EnvMutationResult, error) {
	summary := fmt.Sprintf("Set %s env %s", scope, strings.TrimSpace(name))
	return ApplyEnvBatchWithBackup([]EnvVarChange{{
		Scope:   scope,
		Name:    name,
		Value:   value,
		RegType: regType,
	}}, summary, snapDir)
}

// DeleteEnvVarWithBackup 安全删除指定作用域的 Windows 环境变量
func DeleteEnvVarWithBackup(scope EnvVarScope, name, snapDir string, expected ...*EnvSnapshotVarState) (EnvMutationResult, error) {
	if strings.EqualFold(strings.TrimSpace(name), "Path") {
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_cannot_delete_path", "Refusing to delete the entire Path variable", nil, nil)
	}
	summary := fmt.Sprintf("Delete %s env %s", scope, strings.TrimSpace(name))
	var before *EnvSnapshotVarState
	if len(expected) > 0 {
		before = expected[0]
	}
	return ApplyEnvBatchWithBackup([]EnvVarChange{{
		Scope:    scope,
		Name:     name,
		Delete:   true,
		Expected: before,
	}}, summary, snapDir)
}

// DeleteEnvVarsBatchWithBackup 在单次快照留档与按需一次 UAC 提权内批量删除多个环境变量（自动拒绝删除 Path）。
func DeleteEnvVarsBatchWithBackup(targets []EnvVarChange, snapDir string) (EnvMutationResult, error) {
	if len(targets) == 0 {
		return EnvMutationResult{Changed: false}, nil
	}
	seen := make(map[string]bool, len(targets))
	changes := make([]EnvVarChange, 0, len(targets))
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		if strings.EqualFold(name, "Path") {
			return EnvMutationResult{}, i18n.NewError("t_err_envmgr_cannot_delete_path", "Refusing to delete the entire Path variable", nil, nil)
		}
		scope := t.Scope
		if scope != ScopeUser && scope != ScopeMachine {
			scope = ScopeUser
		}
		dedupKey := string(scope) + ":" + strings.ToLower(name)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		changes = append(changes, EnvVarChange{
			Scope:    scope,
			Name:     name,
			Delete:   true,
			Expected: t.Expected,
		})
		names = append(names, fmt.Sprintf("%s(%s)", name, scope))
	}
	if len(changes) == 0 {
		return EnvMutationResult{Changed: false}, nil
	}
	summary := fmt.Sprintf("Batch delete %d env vars: %s", len(changes), strings.Join(names, ", "))
	if len(summary) > 160 {
		summary = fmt.Sprintf("Batch delete %d env vars", len(changes))
	}
	return ApplyEnvBatchWithBackup(changes, summary, snapDir)
}

// UpdatePathEntriesWithBackup 安全替换指定作用域（User 或 Machine）的完整 PATH 条目列表
func UpdatePathEntriesWithBackup(scope EnvVarScope, entries []string, summary, snapDir string) (EnvMutationResult, error) {
	if scope == ScopeMachine {
		return UpdateBothScopePathEntriesWithBackup(nil, &entries, summary, snapDir)
	}
	return UpdateBothScopePathEntriesWithBackup(&entries, nil, summary, snapDir)
}

// UpdateBothScopePathEntriesWithBackup 在单次快照与按需单次 UAC 内同时更新 User 和/或 Machine PATH 条目列表。
func UpdateBothScopePathEntriesWithBackup(userEntries, machineEntries *[]string, summary, snapDir string) (EnvMutationResult, error) {
	cleanList := func(entries []string) []string {
		cleaned := make([]string, 0, len(entries))
		for _, seg := range entries {
			if s := strings.TrimSpace(seg); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		return cleaned
	}
	var changes []EnvVarChange
	if machineEntries != nil {
		cleaned := cleanList(*machineEntries)
		if len(cleaned) == 0 {
			return EnvMutationResult{}, i18n.NewError("t_err_envmgr_machine_path_empty", "Refusing to clear all System PATH entries", nil, nil)
		}
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "Path",
			Value:   strings.Join(cleaned, ";"),
			RegType: "REG_EXPAND_SZ",
		})
	}
	if userEntries != nil {
		cleaned := cleanList(*userEntries)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "Path",
			Value:   strings.Join(cleaned, ";"),
			RegType: "REG_EXPAND_SZ",
		})
	}
	if len(changes) == 0 {
		return EnvMutationResult{Changed: false}, nil
	}
	if strings.TrimSpace(summary) == "" {
		summary = fmt.Sprintf("Update PATH (%d scope(s))", len(changes))
	}
	return ApplyEnvBatchWithBackup(changes, summary, snapDir)
}

// RemovePathTargetsWithBackup retains the read version so the actual transaction also checks it after UAC.
func RemovePathTargetsWithBackup(targets []PathRemovalTarget, summary, snapDir string) (EnvMutationResult, error) {
	var changes []EnvVarChange
	removedCount := 0
	for _, scope := range []EnvVarScope{ScopeMachine, ScopeUser} {
		var selected []PathRemovalTarget
		for _, target := range targets {
			if target.Scope != ScopeUser && target.Scope != ScopeMachine {
				return EnvMutationResult{Detail: "conflict"}, envChangedError("PATH")
			}
			if target.Scope == scope {
				selected = append(selected, target)
			}
		}
		if len(selected) == 0 {
			continue
		}
		state, err := readWinEnvState(scope, "Path")
		if err != nil {
			return EnvMutationResult{}, err
		}
		after, removed, err := RemovePathTargetsFromRaw(state.Value, selected)
		if err != nil {
			return EnvMutationResult{Detail: "conflict"}, err
		}
		if len(removed) == 0 {
			continue
		}
		if scope == ScopeMachine && len(after) == 0 {
			return EnvMutationResult{}, i18n.NewError("t_err_envmgr_machine_path_empty", "Refusing to clear all System PATH entries", nil, nil)
		}
		removedCount += len(removed)
		changes = append(changes, EnvVarChange{Scope: scope, Name: "Path", Value: strings.Join(after, ";"), RegType: state.RegType, Expected: &state})
	}
	if summary == "" {
		summary = fmt.Sprintf("Remove %d PATH entries", removedCount)
	}
	return ApplyEnvBatchWithBackup(changes, summary, snapDir)
}

// CleanupPathWithBackup 对指定作用域 PATH 执行去重与失效路径清理
func CleanupPathWithBackup(scope EnvVarScope, removeInvalid, removeDups bool, snapDir string) (PathCleanupPlan, EnvMutationResult, error) {
	state := ReadWinEnvState()
	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	raw := state.UserPathRaw
	if scope == ScopeMachine {
		raw = state.MachinePathRaw
	}
	plan := PlanPathCleanup(scope, raw, expandMap, nil, removeInvalid, removeDups)
	if len(plan.RemovedInvalid) == 0 && len(plan.RemovedDups) == 0 {
		return plan, EnvMutationResult{Changed: false}, nil
	}
	summary := fmt.Sprintf("Clean %s PATH (-%d invalid, -%d duplicate)", scope, len(plan.RemovedInvalid), len(plan.RemovedDups))
	res, err := UpdatePathEntriesWithBackup(scope, plan.AfterEntries, summary, snapDir)
	return plan, res, err
}

// RestoreEnvSnapshot 从指定的 .envsnap.json 快照文件精确恢复环境变量与 PATH，并自动先保存恢复前备份
func RestoreEnvSnapshot(snapshotPath, snapDir string) (EnvMutationResult, error) {
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return EnvMutationResult{}, err
	}
	var pl EnvSnapshotPayload
	if err := json.Unmarshal(raw, &pl); err != nil {
		return EnvMutationResult{}, err
	}
	if len(pl.Entries) == 0 {
		return EnvMutationResult{Changed: false}, nil
	}
	changes := make([]EnvVarChange, 0, len(pl.Entries))
	for _, e := range pl.Entries {
		if !e.Existed {
			changes = append(changes, EnvVarChange{
				Scope:  e.Scope,
				Name:   e.Name,
				Delete: true,
			})
		} else {
			changes = append(changes, EnvVarChange{
				Scope:   e.Scope,
				Name:    e.Name,
				Value:   e.Value,
				RegType: e.RegType,
			})
		}
	}
	summary := "Rollback: " + pl.Summary
	return ApplyEnvBatchWithBackup(changes, summary, snapDir)
}

func rollbackWinEnvSnapshot(snapDir, _ string, entry appcfg.RollbackFileEntry, _ int) (appcfg.RollbackFileEntry, error) {
	res, err := RestoreEnvSnapshot(entry.SnapshotPath, snapDir)
	if err != nil {
		return appcfg.RollbackFileEntry{}, err
	}
	return appcfg.RollbackFileEntry{
		TargetPath:    entry.TargetPath,
		SnapshotPath:  res.BackupPath,
		ExistedBefore: true,
		Kind:          EnvSnapshotKind,
	}, nil
}

func readSingleRegEnv(scope EnvVarScope, name string) (existed bool, val string, valType uint32, err error) {
	root := winreg.CURRENT_USER
	subPath := winUserEnvRegPath
	if scope == ScopeMachine {
		root = winreg.LOCAL_MACHINE
		subPath = winMachineEnvRegPath
	}
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return false, "", winreg.SZ, nil
		}
		return false, "", 0, err
	}
	defer k.Close()
	v, vt, err := k.GetStringValue(name)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return false, "", winreg.SZ, nil
		}
		return false, "", 0, err
	}
	return true, v, vt, nil
}

func regTypeName(t uint32) string {
	if t == winreg.EXPAND_SZ {
		return "REG_EXPAND_SZ"
	}
	return "REG_SZ"
}

func applyRegEnvChangesDirect(root winreg.Key, subPath string, changes []EnvVarChange) error {
	return withEnvRegistryTransaction(root, subPath, func(key winreg.Key) error {
		for _, ch := range changes {
			if err := checkEnvRegistryExpected(key, ch); err != nil {
				return err
			}
		}
		for _, ch := range changes {
			var err error
			if ch.Delete {
				err = key.DeleteValue(ch.Name)
				if errors.Is(err, winreg.ErrNotExist) {
					err = nil
				}
			} else if ch.RegType == "REG_EXPAND_SZ" {
				err = key.SetExpandStringValue(ch.Name, ch.Value)
			} else {
				err = key.SetStringValue(ch.Name, ch.Value)
			}
			if err != nil {
				return i18n.NewError("t_err_envmgr_write_env_var", "Failed to update environment variable {name}", i18n.Args{"name": ch.Name}, err)
			}
		}
		return nil
	})
}

func applyRegEnvChangesElevated(changes []EnvVarChange) error {
	tmpDir, err := appcfg.MkdirTemp("agent_deck_env_uac_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	payloadPath := filepath.Join(tmpDir, "changes.json")
	resultPath := filepath.Join(tmpDir, "result.json")
	scriptPath := filepath.Join(tmpDir, "apply_env.ps1")

	data, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	if err := os.WriteFile(payloadPath, data, 0o600); err != nil {
		return err
	}

	psScript := buildEnvRegistryApplyScript(payloadPath, resultPath, winreg.LOCAL_MACHINE, winMachineEnvRegPath)

	// UTF-8 BOM 确保 Windows PowerShell 5.1 正确按 UTF-8 解析中文路径
	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(psScript)...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return err
	}

	if err := appcfg.RecordTemporaryFiles(payloadPath, scriptPath); err != nil {
		return err
	}

	params := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s"`, scriptPath)
	if err := runElevatedHidden("powershell.exe", params, 45*time.Second); err != nil {
		return err
	}

	resBytes, err := os.ReadFile(resultPath)
	if err != nil {
		return i18n.NewError("t_err_envmgr_uac_no_result", "Elevated environment update did not return a result", nil, err)
	}
	resBytes = []byte(strings.TrimPrefix(string(resBytes), "\xef\xbb\xbf"))
	var res struct {
		OK       bool   `json:"ok"`
		Error    string `json:"error"`
		Conflict bool   `json:"conflict"`
		Name     string `json:"name"`
	}
	if err := json.Unmarshal(resBytes, &res); err != nil {
		return err
	}
	if !res.OK {
		if res.Conflict {
			return envChangedError(res.Name)
		}
		return i18n.NewError("t_err_envmgr_uac_apply_failed", "Elevated system environment update failed: {err}", i18n.Args{"err": res.Error}, nil)
	}
	return nil
}

// runElevatedHidden 使用 Windows ShellExecuteExW("runas") 以最小化隐藏窗口弹出 UAC 执行提权任务
func runElevatedHidden(exe, params string, timeout time.Duration) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}

	sei := envShellExecuteInfoW{
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errCancelledWindows {
			return i18n.NewError("t_err_envmgr_uac_cancelled", "Administrator UAC prompt was cancelled", nil, nil)
		}
		return i18n.NewError("t_err_envmgr_uac_failed", "Failed to request administrator UAC elevation: {err}", i18n.Args{"err": callErr}, nil)
	}
	if sei.hProcess != 0 {
		defer windows.CloseHandle(sei.hProcess)
		ms := uint32(timeout.Milliseconds())
		if ms == 0 {
			ms = 45000
		}
		ev, werr := windows.WaitForSingleObject(sei.hProcess, ms)
		if werr != nil {
			return werr
		}
		if ev == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.TerminateProcess(sei.hProcess, 1)
			return i18n.NewError("t_err_envmgr_uac_timeout", "Elevated operation timed out", nil, nil)
		}
	}
	return nil
}

// ScanCommandShadows 纯 Go 扫描常用开发命令在合并 PATH 中的全部命中位置，快速发现多版本遮蔽冲突
func ScanCommandShadows(state WinEnvState) []CommandShadow {
	watched := []string{
		"node", "npm", "pnpm", "bun",
		"python", "pip",
		"java", "javac",
		"go",
		"rustc", "cargo",
		"php", "composer",
		"dotnet", "swift",
		"gcc", "clang", "cmake",
		"git", "docker", "uv",
	}
	exts := []string{".exe", ".cmd", ".bat"}
	// 去重合并按 Windows 优先级排列的目录（Machine -> User）
	dirs := make([]string, 0, len(state.PathItems))
	seenDir := map[string]bool{}
	for _, it := range state.PathItems {
		if !it.Exists {
			continue
		}
		norm := NormalizePathKey(it.Expanded)
		if norm == "" || seenDir[norm] {
			continue
		}
		seenDir[norm] = true
		dirs = append(dirs, it.Expanded)
	}

	out := make([]CommandShadow, 0, len(watched))
	for _, cmd := range watched {
		var hits []string
		seenHit := map[string]bool{}
		for _, dir := range dirs {
			for _, ext := range exts {
				cand := filepath.Join(dir, cmd+ext)
				info, err := os.Stat(cand)
				if err != nil || info.IsDir() {
					continue
				}
				// 跳过 WindowsApps 的 Python 空占位符
				if (cmd == "python" || cmd == "python3") && isWindowsStoreAlias(cand) {
					continue
				}
				norm := NormalizePathKey(cand)
				if !seenHit[norm] {
					seenHit[norm] = true
					hits = append(hits, cand)
				}
				break // 同一目录仅取优先级最高的扩展名
			}
		}
		if len(hits) == 0 {
			continue
		}
		out = append(out, CommandShadow{
			Command:     cmd,
			ActivePath:  hits[0],
			Candidates:  hits,
			HasConflict: len(hits) > 1,
		})
	}
	// 将存在多版本遮蔽冲突的命令排在前面，便于优先排查
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].HasConflict != out[j].HasConflict {
			return out[i].HasConflict
		}
		return false
	})
	return out
}
