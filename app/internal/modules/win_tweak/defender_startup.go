package wintweak

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

const (
	RollbackKindDefenderExclusions = "win_defender_exclusion_snapshot"
	DefenderExclusionTargetPath    = "windows://defender/exclusions"

	RollbackKindStartupItem = "win_startup_item_snapshot"
	StartupItemTargetPath   = "windows://startup/items"

	dsRegHKCURun         = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	dsRegHKCUDisabledRun = `HKCU\Software\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`
	dsRegHKLMRun         = `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	dsRegHKLMDisabledRun = `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`
)

// DefenderExclusionState 描述当前本机 Windows Defender 排除目录的探测结果
type DefenderExclusionState struct {
	Supported  bool     `json:"supported"`
	Exclusions []string `json:"exclusions"`
	NeedsAdmin bool     `json:"needsAdmin"`
	Error      string   `json:"error,omitempty"`
}

// RecommendedExclusion 描述推荐加入 Defender 排除的开发/构建加速目录
type RecommendedExclusion struct {
	Path            string `json:"path"`
	Category        string `json:"category"` // workspace | cargo | gradle | go_build | agent_deck
	ReasonKey       string `json:"reasonKey"`
	Exists          bool   `json:"exists"`
	AlreadyExcluded bool   `json:"alreadyExcluded"`
}

// DefenderExclusionSnapshot 持久化变更前的 Defender 排除列表，用于可逆一键回退
type DefenderExclusionSnapshot struct {
	Version            int       `json:"version"`
	CreatedAt          time.Time `json:"createdAt"`
	PreviousExclusions []string  `json:"previousExclusions"`
	Added              []string  `json:"added,omitempty"`
	Removed            []string  `json:"removed,omitempty"`
}

// DefenderApplyResult 描述单次 UAC 批量变更 Defender 排除项的执行反馈
type DefenderApplyResult struct {
	Added        []string            `json:"added,omitempty"`
	Removed      []string            `json:"removed,omitempty"`
	SnapshotMeta appcfg.SnapshotMeta `json:"snapshotMeta"`
	UsedElevated bool                `json:"usedElevated"`
}

// StartupScope 表示 Windows 开机启动项作用域（当前用户或本机全部用户）
type StartupScope string

const (
	StartupScopeUser    StartupScope = "user"
	StartupScopeMachine StartupScope = "machine"
)

// StartupSource 表示 Windows 开机启动项来源类型
type StartupSource string

const (
	StartupSourceRegistryRun   StartupSource = "registry_run"
	StartupSourceStartupFolder StartupSource = "startup_folder"
)

// StartupItem 描述单条 Windows 开机启动项及其可逆启停元数据
type StartupItem struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Command     string        `json:"command"`
	Location    string        `json:"location"`
	Scope       StartupScope  `json:"scope"`
	Source      StartupSource `json:"source"`
	Enabled     bool          `json:"enabled"`
	FilePath    string        `json:"filePath,omitempty"`
	RegistryKey string        `json:"registryKey,omitempty"`
}

// StartupItemSnapshot 持久化单条开机启动项变更前的状态，供可逆回滚使用
type StartupItemSnapshot struct {
	Version         int         `json:"version"`
	CreatedAt       time.Time   `json:"createdAt"`
	Item            StartupItem `json:"item"`
	PreviousEnabled bool        `json:"previousEnabled"`
	TargetEnabled   bool        `json:"targetEnabled"`
}

type dsPSResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

var dsExecElevatedPS = dsRunElevatedPowerShell

func init() {
	appcfg.RegisterRollbackHandler(RollbackKindDefenderExclusions, func(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := RestoreDefenderExclusionsFromSnapshot(ctx, entry.SnapshotPath, snapDir)
		if err != nil {
			return appcfg.RollbackFileEntry{}, err
		}
		return appcfg.RollbackFileEntry{
			TargetPath:    DefenderExclusionTargetPath,
			SnapshotPath:  res.SnapshotMeta.SnapPath,
			ExistedBefore: res.SnapshotMeta.SnapPath != "",
			Kind:          RollbackKindDefenderExclusions,
		}, nil
	}, ".defender_excl.json")

	appcfg.RegisterRollbackHandler(RollbackKindStartupItem, func(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		meta, err := RestoreStartupItemFromSnapshot(ctx, entry.SnapshotPath, snapDir)
		if err != nil {
			return appcfg.RollbackFileEntry{}, err
		}
		return appcfg.RollbackFileEntry{
			TargetPath:    StartupItemTargetPath,
			SnapshotPath:  meta.SnapPath,
			ExistedBefore: meta.SnapPath != "",
			Kind:          RollbackKindStartupItem,
		}, nil
	}, ".startup_item.json")
}

// ListDefenderExclusions 只读获取本机 Windows Defender 排除目录列表（纯 Win32 注册表直读并合并组策略键，无权限时精准标注 NeedsAdmin）
func ListDefenderExclusions(ctx context.Context) DefenderExclusionState {
	if runtime.GOOS != "windows" {
		return DefenderExclusionState{Supported: false}
	}
	return dsListDefenderExclusionsPlatform(ctx)
}

// mergeDefenderExclusionReads 合并主 Defender Exclusions\Paths 与 Policies 组策略键的读取结果，
// 并将 ERROR_ACCESS_DENIED / os.ErrPermission 精准映射为 NeedsAdmin=true，同时保留任何可读路径。
func mergeDefenderExclusionReads(primaryPaths []string, primaryErr error, policyPaths []string, policyErr error) DefenderExclusionState {
	merged := dsDedupePaths(append(append([]string(nil), primaryPaths...), policyPaths...))

	primaryDenied := isDefenderAccessDenied(primaryErr)
	policyDenied := isDefenderAccessDenied(policyErr)
	if primaryDenied || policyDenied {
		errMsg := ""
		if primaryDenied {
			errMsg = primaryErr.Error()
		} else {
			errMsg = policyErr.Error()
		}
		return DefenderExclusionState{
			Supported:  true,
			Exclusions: merged,
			NeedsAdmin: true,
			Error:      errMsg,
		}
	}

	if primaryErr != nil && !isDefenderNotExist(primaryErr) {
		return DefenderExclusionState{
			Supported:  true,
			Exclusions: merged,
			Error:      primaryErr.Error(),
		}
	}
	if policyErr != nil && !isDefenderNotExist(policyErr) && len(merged) == 0 {
		return DefenderExclusionState{
			Supported:  true,
			Exclusions: merged,
			Error:      policyErr.Error(),
		}
	}

	return DefenderExclusionState{
		Supported:  true,
		Exclusions: merged,
	}
}

func isDefenderAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(5)) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "access is denied") ||
		strings.Contains(low, "access denied") ||
		strings.Contains(low, "permission") ||
		strings.Contains(low, "0x80070005") ||
		strings.Contains(low, "not enough") ||
		strings.Contains(low, "拒绝访问")
}

func isDefenderNotExist(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.Errno(2)) ||
		errors.Is(err, syscall.Errno(3))
}

// RecommendedDevExclusions 基于工作区项目目录 + .cargo + .gradle + go-build + AgentDeck 目录生成去重推荐列表
func RecommendedDevExclusions(workspaceFolders []string) []RecommendedExclusion {
	seen := map[string]bool{}
	out := make([]RecommendedExclusion, 0, len(workspaceFolders)+5)

	addCandidate := func(rawPath, category, reasonKey string, requireNonEmpty bool) {
		cleaned := dsCleanLocalPath(rawPath)
		if cleaned == "" && requireNonEmpty {
			return
		}
		if cleaned == "" || dsIsRootPath(cleaned) {
			return
		}
		key := dsNormPathKey(cleaned)
		if seen[key] {
			return
		}
		seen[key] = true
		info, err := os.Stat(cleaned)
		exists := err == nil && info.IsDir()
		out = append(out, RecommendedExclusion{
			Path:      cleaned,
			Category:  category,
			ReasonKey: reasonKey,
			Exists:    exists,
		})
	}

	for _, wf := range workspaceFolders {
		addCandidate(wf, "workspace", "t_sysops_def_reason_workspace", true)
	}

	home, _ := os.UserHomeDir()
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localApp == "" && home != "" && runtime.GOOS == "windows" {
		localApp = filepath.Join(home, "AppData", "Local")
	}

	cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME"))
	if cargoHome == "" && home != "" {
		cargoHome = filepath.Join(home, ".cargo")
	}
	addCandidate(cargoHome, "cargo", "t_sysops_def_reason_cargo", true)

	gradleHome := strings.TrimSpace(os.Getenv("GRADLE_USER_HOME"))
	if gradleHome == "" && home != "" {
		gradleHome = filepath.Join(home, ".gradle")
	}
	addCandidate(gradleHome, "gradle", "t_sysops_def_reason_gradle", true)

	goBuild := strings.TrimSpace(os.Getenv("GOCACHE"))
	if goBuild == "" {
		if localApp != "" {
			goBuild = filepath.Join(localApp, "go-build")
		} else if home != "" {
			goBuild = filepath.Join(home, ".cache", "go-build")
		}
	}
	addCandidate(goBuild, "go_build", "t_sysops_def_reason_gobuild", true)

	if localApp != "" {
		addCandidate(filepath.Join(localApp, "Programs", "agent_deck"), "agent_deck", "t_sysops_def_reason_agentdeck", true)
	}

	return out
}

// MarkRecommendedExclusionStatus 根据当前已生效排除清单标记推荐列表中的 AlreadyExcluded 状态
func MarkRecommendedExclusionStatus(recs []RecommendedExclusion, existing []string) []RecommendedExclusion {
	existSet := make(map[string]bool, len(existing))
	for _, p := range existing {
		if k := dsNormPathKey(p); k != "" {
			existSet[k] = true
		}
	}
	out := make([]RecommendedExclusion, len(recs))
	copy(out, recs)
	for i := range out {
		out[i].AlreadyExcluded = existSet[dsNormPathKey(out[i].Path)]
	}
	return out
}

// BuildDefenderExclusionPSScript 生成严格防注入的单次提权 PowerShell 批量配置脚本
func BuildDefenderExclusionPSScript(addPaths, removePaths []string, resultPath string) (string, error) {
	if strings.TrimSpace(resultPath) == "" || strings.ContainsAny(resultPath, "\r\n\x00") {
		return "", fmt.Errorf("invalid result file path")
	}
	var cleanAdd, cleanRem []string
	seenAdd := map[string]bool{}
	for _, p := range addPaths {
		cp, err := dsValidateExclusionPath(p)
		if err != nil {
			return "", err
		}
		k := dsNormPathKey(cp)
		if !seenAdd[k] {
			seenAdd[k] = true
			cleanAdd = append(cleanAdd, cp)
		}
	}
	seenRem := map[string]bool{}
	for _, p := range removePaths {
		cp, err := dsValidateExclusionPath(p)
		if err != nil {
			return "", err
		}
		k := dsNormPathKey(cp)
		if !seenRem[k] {
			seenRem[k] = true
			cleanRem = append(cleanRem, cp)
		}
	}

	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\r\n")
	b.WriteString("$resFile = '" + dsPSQuote(resultPath) + "'\r\n")
	b.WriteString("try {\r\n")
	for _, p := range cleanAdd {
		b.WriteString("  Add-MpPreference -ExclusionPath '" + dsPSQuote(p) + "'\r\n")
	}
	for _, p := range cleanRem {
		b.WriteString("  Remove-MpPreference -ExclusionPath '" + dsPSQuote(p) + "'\r\n")
	}
	b.WriteString("  @{ ok = $true } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resFile -Encoding UTF8\r\n")
	b.WriteString("} catch {\r\n")
	b.WriteString("  @{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resFile -Encoding UTF8\r\n")
	b.WriteString("  exit 1\r\n")
	b.WriteString("}\r\n")
	return b.String(), nil
}

// ApplyDefenderExclusions 留档变更前 JSON 快照后，合并为单次 UAC 提权批量执行 Add/Remove-MpPreference
func ApplyDefenderExclusions(ctx context.Context, addPaths, removePaths []string, snapDir string) (DefenderApplyResult, error) {
	if runtime.GOOS != "windows" {
		return DefenderApplyResult{}, i18n.NewError("t_err_wintweak_windows_only", "This operation is only supported on Windows", nil, nil)
	}
	cleanAdd, err := dsValidatePathList(addPaths)
	if err != nil {
		return DefenderApplyResult{}, err
	}
	cleanRem, err := dsValidatePathList(removePaths)
	if err != nil {
		return DefenderApplyResult{}, err
	}
	if len(cleanAdd) == 0 && len(cleanRem) == 0 {
		return DefenderApplyResult{}, nil
	}

	// 1. 留档变更前快照，供回滚使用
	curState := ListDefenderExclusions(ctx)
	snap := DefenderExclusionSnapshot{
		Version:            1,
		CreatedAt:          time.Now().UTC(),
		PreviousExclusions: curState.Exclusions,
		Added:              cleanAdd,
		Removed:            cleanRem,
	}
	var snapMeta appcfg.SnapshotMeta
	if strings.TrimSpace(snapDir) != "" {
		raw, merr := json.MarshalIndent(snap, "", "  ")
		if merr != nil {
			return DefenderApplyResult{}, merr
		}
		meta, serr := appcfg.CreateRawSnapshotBytes(snapDir, "win11_tweak", DefenderExclusionTargetPath, ".defender_excl.json", raw, 20)
		if serr != nil {
			return DefenderApplyResult{}, serr
		}
		snapMeta = meta
	}

	// 2. 生成单次提权 PowerShell 脚本并执行
	scriptFile, err := appcfg.CreateTemp("agent_deck_defender_*.ps1")
	if err != nil {
		return DefenderApplyResult{SnapshotMeta: snapMeta}, err
	}
	scriptPath := scriptFile.Name()
	_ = scriptFile.Close()
	defer os.Remove(scriptPath)

	resPath := scriptPath + ".result.json"
	defer os.Remove(resPath)

	psBody, err := BuildDefenderExclusionPSScript(cleanAdd, cleanRem, resPath)
	if err != nil {
		return DefenderApplyResult{SnapshotMeta: snapMeta}, err
	}
	// 写入 UTF-8 BOM 保证 Windows PowerShell 5.1 正确解析中文路径
	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(psBody)...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return DefenderApplyResult{SnapshotMeta: snapMeta}, err
	}

	if err := appcfg.RecordTemporaryFiles(scriptPath); err != nil {
		return DefenderApplyResult{SnapshotMeta: snapMeta}, err
	}
	if err := dsExecElevatedPS(ctx, scriptPath, resPath); err != nil {
		return DefenderApplyResult{SnapshotMeta: snapMeta}, err
	}
	return DefenderApplyResult{
		Added:        cleanAdd,
		Removed:      cleanRem,
		SnapshotMeta: snapMeta,
		UsedElevated: true,
	}, nil
}

// PlanDefenderRollback 根据当前排除清单与快照计算恢复所需的精确增删集合
func PlanDefenderRollback(current []string, snap DefenderExclusionSnapshot) (toAdd, toRemove []string) {
	curMap := map[string]string{}
	for _, p := range current {
		if k := dsNormPathKey(p); k != "" {
			curMap[k] = p
		}
	}
	prevMap := map[string]string{}
	for _, p := range snap.PreviousExclusions {
		if k := dsNormPathKey(p); k != "" {
			prevMap[k] = p
		}
	}
	// 若变更前读取因未提权拿到空列表，则直接逆转本次 Added / Removed
	if len(prevMap) == 0 && (len(snap.Added) > 0 || len(snap.Removed) > 0) {
		return append([]string(nil), snap.Removed...), append([]string(nil), snap.Added...)
	}
	for k, p := range prevMap {
		if _, ok := curMap[k]; !ok {
			toAdd = append(toAdd, p)
		}
	}
	for k, p := range curMap {
		if _, ok := prevMap[k]; !ok {
			toRemove = append(toRemove, p)
		}
	}
	sort.Strings(toAdd)
	sort.Strings(toRemove)
	return toAdd, toRemove
}

// RestoreDefenderExclusionsFromSnapshot 读取 Defender 排除快照并经单次 UAC 精确还原
func RestoreDefenderExclusionsFromSnapshot(ctx context.Context, snapPath, snapDir string) (DefenderApplyResult, error) {
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		return DefenderApplyResult{}, err
	}
	var snap DefenderExclusionSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return DefenderApplyResult{}, err
	}
	cur := ListDefenderExclusions(ctx)
	toAdd, toRemove := PlanDefenderRollback(cur.Exclusions, snap)
	return ApplyDefenderExclusions(ctx, toAdd, toRemove, snapDir)
}

// --- Windows 开机启动项扫描与可逆启停 ---

// ListStartupItems 扫描 HKCU/HKLM Run 注册表键与用户/公共启动文件夹（含已可逆禁用项）
func ListStartupItems(ctx context.Context) ([]StartupItem, error) {
	if runtime.GOOS != "windows" {
		return nil, nil
	}
	var items []StartupItem

	// 1. 纯 Win32 注册表直读 HKCU / HKLM Run 与 AgentDeck 可逆禁用备份键（零 reg.exe 子进程）
	items = append(items, dsListStartupRegistryItemsPlatform(ctx)...)

	// 2. 用户启动文件夹
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		userDir := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
		items = append(items, dsScanStartupFolder(userDir, StartupScopeUser)...)
	}

	// 3. 系统公共启动文件夹
	progData := strings.TrimSpace(os.Getenv("ProgramData"))
	if progData == "" {
		progData = `C:\ProgramData`
	}
	commonDir := filepath.Join(progData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
	items = append(items, dsScanStartupFolder(commonDir, StartupScopeMachine)...)

	sort.Slice(items, func(i, j int) bool {
		if items[i].Scope != items[j].Scope {
			return items[i].Scope == StartupScopeUser
		}
		if items[i].Enabled != items[j].Enabled {
			return items[i].Enabled
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	return items, nil
}

// SetStartupItemEnabled 可逆启用或禁用单条启动项（写前自动快照；注册表通过搬迁备份键、启动文件夹通过 .disabled 后缀实现无损可逆）
func SetStartupItemEnabled(ctx context.Context, item StartupItem, enabled bool, snapDir string) (appcfg.SnapshotMeta, error) {
	if strings.TrimSpace(item.Name) == "" {
		return appcfg.SnapshotMeta{}, fmt.Errorf("startup item name cannot be empty")
	}

	snap := StartupItemSnapshot{
		Version:         1,
		CreatedAt:       time.Now().UTC(),
		Item:            item,
		PreviousEnabled: item.Enabled,
		TargetEnabled:   enabled,
	}
	var snapMeta appcfg.SnapshotMeta
	if strings.TrimSpace(snapDir) != "" {
		raw, err := json.MarshalIndent(snap, "", "  ")
		if err != nil {
			return appcfg.SnapshotMeta{}, err
		}
		meta, err := appcfg.CreateRawSnapshotBytes(snapDir, "win11_tweak", StartupItemTargetPath, ".startup_item.json", raw, 20)
		if err != nil {
			return appcfg.SnapshotMeta{}, err
		}
		snapMeta = meta
	}

	if item.Source == StartupSourceStartupFolder {
		if err := dsToggleStartupFolderItem(ctx, item, enabled); err != nil {
			return snapMeta, err
		}
		return snapMeta, nil
	}

	if runtime.GOOS != "windows" {
		return snapMeta, i18n.NewError("t_err_wintweak_windows_only", "This operation is only supported on Windows", nil, nil)
	}
	if err := dsToggleStartupRegistryItem(ctx, item, enabled); err != nil {
		return snapMeta, err
	}
	return snapMeta, nil
}

// RestoreStartupItemFromSnapshot 从启动项快照可逆恢复其原先的启停状态
func RestoreStartupItemFromSnapshot(ctx context.Context, snapPath, snapDir string) (appcfg.SnapshotMeta, error) {
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		return appcfg.SnapshotMeta{}, err
	}
	var snap StartupItemSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return appcfg.SnapshotMeta{}, err
	}
	// 还原时推导当前实际文件路径（若为启动文件夹项，此前已切换过 .disabled）
	restItem := snap.Item
	if restItem.Source == StartupSourceStartupFolder && restItem.FilePath != "" {
		if snap.TargetEnabled != snap.PreviousEnabled {
			restItem.FilePath = dsStartupTargetFilePath(snap.Item.FilePath, snap.TargetEnabled)
		}
		restItem.Enabled = snap.TargetEnabled
	}
	return SetStartupItemEnabled(ctx, restItem, snap.PreviousEnabled, snapDir)
}

func dsStartupTargetFilePath(curPath string, targetEnabled bool) string {
	const disabledExt = ".disabled"
	lower := strings.ToLower(curPath)
	if targetEnabled {
		if strings.HasSuffix(lower, disabledExt) {
			return curPath[:len(curPath)-len(disabledExt)]
		}
		return curPath
	}
	if strings.HasSuffix(lower, disabledExt) {
		return curPath
	}
	return curPath + disabledExt
}

func dsToggleStartupFolderItem(ctx context.Context, item StartupItem, enabled bool) error {
	src := strings.TrimSpace(item.FilePath)
	if src == "" {
		return fmt.Errorf("missing startup file path")
	}
	dst := dsStartupTargetFilePath(src, enabled)
	if strings.EqualFold(src, dst) {
		return nil
	}
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}
	if runtime.GOOS != "windows" || item.Scope != StartupScopeMachine {
		return err
	}
	// 系统公共启动文件夹遇权限拒绝时走单次 UAC 提权搬迁
	return dsRunElevatedMoveFile(ctx, src, dst)
}

func dsRunElevatedMoveFile(ctx context.Context, src, dst string) error {
	if strings.ContainsAny(src+dst, "\r\n\x00") {
		return fmt.Errorf("invalid startup file path")
	}
	scriptFile, err := appcfg.CreateTemp("agent_deck_startup_mv_*.ps1")
	if err != nil {
		return err
	}
	scriptPath := scriptFile.Name()
	_ = scriptFile.Close()
	defer os.Remove(scriptPath)
	resPath := scriptPath + ".result.json"
	defer os.Remove(resPath)

	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\r\n")
	b.WriteString("$resFile = '" + dsPSQuote(resPath) + "'\r\n")
	b.WriteString("try {\r\n")
	b.WriteString("  Move-Item -LiteralPath '" + dsPSQuote(src) + "' -Destination '" + dsPSQuote(dst) + "' -Force\r\n")
	b.WriteString("  @{ ok = $true } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resFile -Encoding UTF8\r\n")
	b.WriteString("} catch {\r\n")
	b.WriteString("  @{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resFile -Encoding UTF8\r\n")
	b.WriteString("  exit 1\r\n")
	b.WriteString("}\r\n")

	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(b.String())...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return err
	}
	if err := appcfg.RecordTemporaryFiles(scriptPath); err != nil {
		return err
	}
	return dsExecElevatedPS(ctx, scriptPath, resPath)
}

// BuildStartupRegTogglePSScript 生成可逆搬迁注册表 Run / AgentDeck_DisabledRun 值的安全 PowerShell 脚本
func BuildStartupRegTogglePSScript(scope StartupScope, valueName, fallbackCommand string, enable bool, resultPath string) (string, error) {
	if strings.TrimSpace(valueName) == "" || strings.ContainsAny(valueName, "\r\n\x00") {
		return "", fmt.Errorf("invalid startup registry value name")
	}
	if strings.ContainsAny(fallbackCommand, "\r\n\x00") {
		return "", fmt.Errorf("invalid startup command")
	}
	if strings.TrimSpace(resultPath) == "" || strings.ContainsAny(resultPath, "\r\n\x00") {
		return "", fmt.Errorf("invalid result path")
	}

	psActive := `HKCU:\Software\Microsoft\Windows\CurrentVersion\Run`
	psDisabled := `HKCU:\Software\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`
	if scope == StartupScopeMachine {
		psActive = `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
		psDisabled = `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\AgentDeck_DisabledRun`
	}
	srcKey, dstKey := psActive, psDisabled
	if enable {
		srcKey, dstKey = psDisabled, psActive
	}

	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\r\n")
	b.WriteString("$resFile = '" + dsPSQuote(resultPath) + "'\r\n")
	b.WriteString("$src = '" + dsPSQuote(srcKey) + "'\r\n")
	b.WriteString("$dst = '" + dsPSQuote(dstKey) + "'\r\n")
	b.WriteString("$name = '" + dsPSQuote(valueName) + "'\r\n")
	b.WriteString("$fallback = '" + dsPSQuote(fallbackCommand) + "'\r\n")
	b.WriteString("try {\r\n")
	b.WriteString("  $val = $fallback\r\n")
	b.WriteString("  if (Test-Path -LiteralPath $src) {\r\n")
	b.WriteString("    $prop = Get-ItemProperty -LiteralPath $src -Name $name -ErrorAction SilentlyContinue\r\n")
	b.WriteString("    if ($null -ne $prop) { $val = [string]$prop.$name }\r\n")
	b.WriteString("  }\r\n")
	b.WriteString("  if (-not (Test-Path -LiteralPath $dst)) { New-Item -Path $dst -Force | Out-Null }\r\n")
	b.WriteString("  if ($val -ne '') { Set-ItemProperty -LiteralPath $dst -Name $name -Value $val }\r\n")
	b.WriteString("  if (Test-Path -LiteralPath $src) { Remove-ItemProperty -LiteralPath $src -Name $name -ErrorAction SilentlyContinue }\r\n")
	b.WriteString("  @{ ok = $true } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resFile -Encoding UTF8\r\n")
	b.WriteString("} catch {\r\n")
	b.WriteString("  @{ ok = $false; error = $_.Exception.Message } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resFile -Encoding UTF8\r\n")
	b.WriteString("  exit 1\r\n")
	b.WriteString("}\r\n")
	return b.String(), nil
}

func dsToggleStartupRegistryItem(ctx context.Context, item StartupItem, enabled bool) error {
	// HKCU 用户级（或当前进程已提权时的 HKLM）直接走纯 Go winreg API 搬迁键值，零 PowerShell 冷启；
	// 非管理员下的 HKLM 保持原有单次 UAC 提权 PowerShell 路径。
	if handled, err := dsToggleStartupRegistryDirectPlatform(item, enabled); handled {
		return err
	}

	scriptFile, err := appcfg.CreateTemp("agent_deck_startup_reg_*.ps1")
	if err != nil {
		return err
	}
	scriptPath := scriptFile.Name()
	_ = scriptFile.Close()
	defer os.Remove(scriptPath)
	resPath := scriptPath + ".result.json"
	defer os.Remove(resPath)

	psBody, err := BuildStartupRegTogglePSScript(item.Scope, item.Name, item.Command, enabled, resPath)
	if err != nil {
		return err
	}
	bomScript := append([]byte{0xEF, 0xBB, 0xBF}, []byte(psBody)...)
	if err := os.WriteFile(scriptPath, bomScript, 0o600); err != nil {
		return err
	}

	if err := appcfg.RecordTemporaryFiles(scriptPath); err != nil {
		return err
	}
	if item.Scope == StartupScopeMachine {
		return dsExecElevatedPS(ctx, scriptPath, resPath)
	}
	out, runErr := dsRunHiddenCmd(ctx, 15*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	return dsCheckPSResultFile(resPath, out, runErr)
}

func dsScanStartupFolder(dir string, scope StartupScope) []StartupItem {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var items []StartupItem
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		low := strings.ToLower(name)
		if low == "desktop.ini" || low == "thumbs.db" {
			continue
		}
		enabled := true
		displayName := name
		if strings.HasSuffix(low, ".disabled") {
			enabled = false
			displayName = name[:len(name)-len(".disabled")]
		}
		fullPath := filepath.Join(dir, name)
		items = append(items, StartupItem{
			ID:       fmt.Sprintf("folder:%s:%s", scope, strings.ToLower(displayName)),
			Name:     displayName,
			Command:  fullPath,
			Location: dir,
			Scope:    scope,
			Source:   StartupSourceStartupFolder,
			Enabled:  enabled,
			FilePath: fullPath,
		})
	}
	return items
}

func dsParseRegRunQuery(regOutput, baseRegKey string, scope StartupScope, enabled bool) []StartupItem {
	var items []StartupItem
	for _, rawLine := range strings.Split(strings.ReplaceAll(regOutput, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(strings.ToUpper(line), "HKEY_") || strings.HasPrefix(line, "End of search") {
			continue
		}
		// reg.exe 输出格式通常为: "    ValueName    REG_SZ    ValueData"
		var regType string
		var typeIdx int = -1
		for _, cand := range []string{"REG_EXPAND_SZ", "REG_SZ"} {
			if idx := strings.Index(line, "    "+cand); idx > 0 {
				regType = cand
				typeIdx = idx
				break
			}
			if idx := strings.Index(line, "\t"+cand); idx > 0 {
				regType = cand
				typeIdx = idx
				break
			}
		}
		if typeIdx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:typeIdx])
		if name == "" || name == "(Default)" || name == "(默认)" {
			continue
		}
		afterType := line[typeIdx:]
		pos := strings.Index(afterType, regType)
		val := strings.TrimSpace(afterType[pos+len(regType):])
		items = append(items, StartupItem{
			ID:          fmt.Sprintf("reg:%s:%s", scope, strings.ToLower(name)),
			Name:        name,
			Command:     val,
			Location:    baseRegKey,
			Scope:       scope,
			Source:      StartupSourceRegistryRun,
			Enabled:     enabled,
			RegistryKey: baseRegKey,
		})
	}
	return items
}

// --- 内部安全转义与单次 UAC 提权辅助 ---

func dsPSQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func dsCleanLocalPath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

func dsNormPathKey(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "/", `\`)
	s = strings.TrimRight(s, `\`)
	return strings.ToLower(s)
}

func dsIsRootPath(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" || s == "/" || s == `\` {
		return true
	}
	trimmed := strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`)
	return len(trimmed) == 2 && trimmed[1] == ':'
}

func dsValidateExclusionPath(p string) (string, error) {
	raw := strings.TrimSpace(p)
	if raw == "" {
		return "", i18n.NewError("t_err_defender_path_empty", "Exclusion path cannot be empty", nil, nil)
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", i18n.NewError("t_err_defender_path_invalid", "Exclusion path contains illegal control characters: {path}", i18n.Args{"path": raw}, nil)
	}
	if dsIsRootPath(raw) {
		return "", i18n.NewError("t_err_defender_path_root_denied", "Refusing to exclude an entire drive root for security reasons: {path}", i18n.Args{"path": raw}, nil)
	}
	return filepath.Clean(raw), nil
}

func dsValidatePathList(paths []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		cp, err := dsValidateExclusionPath(p)
		if err != nil {
			return nil, err
		}
		k := dsNormPathKey(cp)
		if !seen[k] {
			seen[k] = true
			out = append(out, cp)
		}
	}
	return out, nil
}

func dsParsePSStringListJSON(raw string) []string {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\uFEFF"))
	if s == "" || s == "null" || s == "[]" {
		return nil
	}
	var arr []string
	if err := json.Unmarshal([]byte(s), &arr); err == nil {
		return dsDedupePaths(arr)
	}
	var single string
	if err := json.Unmarshal([]byte(s), &single); err == nil && strings.TrimSpace(single) != "" {
		return []string{strings.TrimSpace(single)}
	}
	return nil
}

func dsDedupePaths(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, p := range in {
		c := strings.TrimSpace(p)
		if c == "" {
			continue
		}
		k := dsNormPathKey(c)
		if !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	return out
}

func dsRunHiddenPS(ctx context.Context, timeout time.Duration, command string) (string, error) {
	return dsRunHiddenCmd(ctx, timeout, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", command)
}

func dsRunHiddenCmd(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func dsRunElevatedPowerShell(ctx context.Context, scriptPath, resultPath string) error {
	if runtime.GOOS != "windows" {
		return i18n.NewError("t_err_wintweak_windows_only", "This operation is only supported on Windows", nil, nil)
	}
	// 通过 Start-Process -Verb RunAs 触发单次 Windows UAC 审批并等待提权脚本退出
	launcher := fmt.Sprintf(
		`$p = Start-Process -FilePath 'powershell.exe' -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ArgumentList @('-NoProfile','-NonInteractive','-WindowStyle','Hidden','-ExecutionPolicy','Bypass','-File','%s'); exit $p.ExitCode`,
		dsPSQuote(scriptPath),
	)
	out, runErr := dsRunHiddenPS(ctx, 90*time.Second, launcher)
	if runErr != nil {
		low := strings.ToLower(out + " " + runErr.Error())
		if strings.Contains(low, "canceled") || strings.Contains(low, "cancelled") || strings.Contains(low, "1223") || strings.Contains(low, "已取消") {
			return i18n.NewError("t_err_wintweak_uac_cancelled", "Administrator elevation (UAC) was cancelled by the user", nil, runErr)
		}
	}
	return dsCheckPSResultFile(resultPath, out, runErr)
}

func dsCheckPSResultFile(resultPath, rawOut string, runErr error) error {
	if data, err := os.ReadFile(resultPath); err == nil {
		var res dsPSResult
		clean := strings.TrimPrefix(string(data), "\uFEFF")
		if jerr := json.Unmarshal([]byte(clean), &res); jerr == nil {
			if res.OK {
				return nil
			}
			if res.Error != "" {
				return errors.New(res.Error)
			}
		}
	}
	if runErr != nil {
		msg := strings.TrimSpace(rawOut)
		if msg != "" {
			return fmt.Errorf("%s (%w)", msg, runErr)
		}
		return runErr
	}
	return nil
}
