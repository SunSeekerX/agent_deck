package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
)

// AgentInstallLocation 描述在目标环境中探测到的单个 Agent 安装副本及其卸载方案。
type AgentInstallLocation struct {
	ID                   string              `json:"id"`
	Kind                 string              `json:"kind"`    // cli | desktop | extension | custom
	Channel              string              `json:"channel"` // npm | pnpm | bun | winget | scoop | uv | pipx | pip | brew_formula | brew_cask | hermes | native | desktop_reg | desktop_msix | vscode_ext | custom | unknown
	SourceLabel          string              `json:"sourceLabel"`
	Path                 string              `json:"path"`
	RealPath             string              `json:"realPath,omitempty"`
	Version              string              `json:"version,omitempty"`
	HostIDE              string              `json:"hostIde,omitempty"`
	ExtensionID          string              `json:"extensionId,omitempty"`
	ProfileName          string              `json:"profileName,omitempty"`
	IsDefault            bool                `json:"isDefault,omitempty"`
	ShadowedByPath       string              `json:"shadowedByPath,omitempty"`
	ReinstalledByUpdater bool                `json:"reinstalledByUpdater,omitempty"`
	UnavailableReason    string              `json:"unavailableReason,omitempty"`
	Plan                 *AgentUninstallPlan `json:"plan,omitempty"`
}

// UninstallCommandStep 描述单步经核验的结构化卸载命令（避免字符串拼接引发的 CMD %VAR% 二次展开与 PowerShell 语法冲突）。
type UninstallCommandStep struct {
	Executable string   `json:"executable"`
	Args       []string `json:"args,omitempty"`
}

// AgentUninstallPlan 描述经归属核验后的精确卸载计划（执行前二次校验，杜绝盲猜与 TOCTOU）。
type AgentUninstallPlan struct {
	AgentID              string                 `json:"agentId"`
	EnvID                string                 `json:"envId"`
	EnvKind              envscan.Kind           `json:"envKind"`
	WSLDistro            string                 `json:"wslDistro,omitempty"`
	WSLUser              string                 `json:"wslUser,omitempty"`
	Kind                 string                 `json:"kind"` // cli | desktop | extension | custom
	Channel              string                 `json:"channel"`
	Path                 string                 `json:"path"`
	RealPath             string                 `json:"realPath,omitempty"`
	Command              string                 `json:"command"`
	Executable           string                 `json:"executable,omitempty"`
	Args                 []string               `json:"args,omitempty"`
	Steps                []UninstallCommandStep `json:"steps,omitempty"`
	ShellScript          string                 `json:"shellScript,omitempty"` // WSL 复合验证脚本（仅限已核验命令）
	Native               bool                   `json:"native,omitempty"`
	NativeRemovalPaths   []string               `json:"nativeRemovalPaths,omitempty"`
	RequiresElevation    bool                   `json:"requiresElevation,omitempty"`
	CanRunSilent         bool                   `json:"canRunSilent,omitempty"`
	CanRunInTerminal     bool                   `json:"canRunInTerminal,omitempty"`
	DesktopAppName       string                 `json:"desktopAppName,omitempty"`
	DesktopRegistryKey   string                 `json:"desktopRegistryKey,omitempty"`
	MSIXPackageFullName  string                 `json:"msixPackageFullName,omitempty"`
	ScoopGlobalPackage   string                 `json:"scoopGlobalPackage,omitempty"`
	ExtensionDir         string                 `json:"extensionDir,omitempty"`
	ExtensionID          string                 `json:"extensionId,omitempty"`
	ExtensionRoot        string                 `json:"extensionRoot,omitempty"`
	ExtensionProfileID   string                 `json:"extensionProfileId,omitempty"`
	ExtensionProfileName string                 `json:"extensionProfileName,omitempty"`
	ExtensionManifest    string                 `json:"extensionManifest,omitempty"`
	ExtensionUserData    string                 `json:"extensionUserData,omitempty"`
	Notes                []string               `json:"notes,omitempty"`
}

// EqualForConfirmation 严格校验用户确认过的卸载计划与当前重算计划一致，防执行前安装源漂移。
func (p AgentUninstallPlan) EqualForConfirmation(other AgentUninstallPlan) bool {
	if p.AgentID != other.AgentID ||
		p.EnvID != other.EnvID ||
		p.EnvKind != other.EnvKind ||
		p.WSLDistro != other.WSLDistro ||
		p.WSLUser != other.WSLUser ||
		p.Kind != other.Kind ||
		p.Channel != other.Channel ||
		p.Path != other.Path ||
		p.RealPath != other.RealPath ||
		p.Command != other.Command ||
		p.Executable != other.Executable ||
		p.ShellScript != other.ShellScript ||
		p.DesktopRegistryKey != other.DesktopRegistryKey ||
		p.MSIXPackageFullName != other.MSIXPackageFullName ||
		p.ScoopGlobalPackage != other.ScoopGlobalPackage ||
		p.ExtensionDir != other.ExtensionDir ||
		p.ExtensionID != other.ExtensionID ||
		p.ExtensionRoot != other.ExtensionRoot ||
		p.ExtensionProfileID != other.ExtensionProfileID ||
		p.ExtensionProfileName != other.ExtensionProfileName ||
		p.ExtensionManifest != other.ExtensionManifest ||
		p.ExtensionUserData != other.ExtensionUserData ||
		p.RequiresElevation != other.RequiresElevation ||
		p.Native != other.Native {
		return false
	}
	if len(p.Args) != len(other.Args) {
		return false
	}
	for i := range p.Args {
		if p.Args[i] != other.Args[i] {
			return false
		}
	}
	if len(p.Steps) != len(other.Steps) {
		return false
	}
	for i := range p.Steps {
		if p.Steps[i].Executable != other.Steps[i].Executable || len(p.Steps[i].Args) != len(other.Steps[i].Args) {
			return false
		}
		for j := range p.Steps[i].Args {
			if p.Steps[i].Args[j] != other.Steps[i].Args[j] {
				return false
			}
		}
	}
	if len(p.NativeRemovalPaths) != len(other.NativeRemovalPaths) {
		return false
	}
	for i := range p.NativeRemovalPaths {
		if p.NativeRemovalPaths[i] != other.NativeRemovalPaths[i] {
			return false
		}
	}
	return true
}

// SameTarget distinguishes profile registrations that share one physical extension directory.
func (p AgentUninstallPlan) SameTarget(other AgentUninstallPlan) bool {
	return p.AgentID == other.AgentID && p.EnvID == other.EnvID &&
		p.Path == other.Path && p.Kind == other.Kind && p.Channel == other.Channel &&
		p.DesktopRegistryKey == other.DesktopRegistryKey &&
		p.ExtensionProfileID == other.ExtensionProfileID &&
		p.ExtensionManifest == other.ExtensionManifest && p.ExtensionID == other.ExtensionID
}

// EffectiveSteps 返回当前卸载计划的结构化执行步骤（兼容仅填写 Executable/Args 的单步计划）。
func (p AgentUninstallPlan) EffectiveSteps() []UninstallCommandStep {
	if len(p.Steps) > 0 {
		return p.Steps
	}
	if strings.TrimSpace(p.Executable) != "" {
		return []UninstallCommandStep{{
			Executable: p.Executable,
			Args:       p.Args,
		}}
	}
	return nil
}

// ManualUninstallItem 描述单条官方手动卸载参考命令（无法自动确认归属时降级展示）。
type ManualUninstallItem struct {
	Channel  string `json:"channel"`
	Label    string `json:"label"`
	Variant  string `json:"variant,omitempty"`
	Command  string `json:"command"`
	Platform string `json:"platform"` // all | windows | unix
	Hint     string `json:"hint,omitempty"`
}

// CleanupTarget 描述单个可选的专属配置/缓存清理项（默认绝不勾选，兄弟共享项硬锁保护）。
type CleanupTarget struct {
	ID                  string `json:"id"`
	Label               string `json:"label"`
	Path                string `json:"path"`
	Kind                string `json:"kind"` // config_file | config_dir | oauth_file
	SizeBytes           int64  `json:"sizeBytes"`
	Exists              bool   `json:"exists"`
	SharedWithSibling   bool   `json:"sharedWithSibling,omitempty"`
	LockedBySiblingName string `json:"lockedBySiblingName,omitempty"`
	Selected            bool   `json:"selected"`
}

// AgentUninstallInspection 汇总某个 Agent 在当前环境下的全部安装副本、运行进程、手动参考与可选清理项。
type AgentUninstallInspection struct {
	AgentKey             string                  `json:"agentKey"`
	AgentID              string                  `json:"agentId"`
	AgentName            string                  `json:"agentName"`
	Env                  envscan.Environment     `json:"env"`
	Installations        []AgentInstallLocation  `json:"installations"`
	HasMultipleInstalls  bool                    `json:"hasMultipleInstalls,omitempty"`
	RunningClients       []AffectedRunningClient `json:"runningClients,omitempty"`
	ManualCommands       []ManualUninstallItem   `json:"manualCommands,omitempty"`
	CleanupTargets       []CleanupTarget         `json:"cleanupTargets,omitempty"`
	SoftwareManagerQuery string                  `json:"softwareManagerQuery,omitempty"`
	InspectedAt          time.Time               `json:"inspectedAt"`
	Error                string                  `json:"error,omitempty"`
}

// HasAnyAutoPlan 报告是否至少存在一处可自动安全卸载的安装副本。
func (ins AgentUninstallInspection) HasAnyAutoPlan() bool {
	for _, loc := range ins.Installations {
		if loc.Plan != nil {
			return true
		}
	}
	return false
}

// UninstallExecOptions 控制卸载执行的流式输出回调、超时、回收站与可选清理行为。
type UninstallExecOptions struct {
	Timeout           time.Duration
	OnOutput          func(line string)
	DisableRecycleBin bool
	SnapDir           string
	MaxSnaps          int
	CleanupPaths      []string
	AllAgents         []DiscoveredAgent
	SkipReverifyPlan  bool // 仅用于隔离单元测试注入自定义计划
}

// AgentUninstallResult 汇总一次安全卸载与可选配置清理的执行结果。
type AgentUninstallResult struct {
	Success         bool     `json:"success"`
	VerifiedRemoved bool     `json:"verifiedRemoved"`
	Output          string   `json:"output,omitempty"`
	Error           string   `json:"error,omitempty"`
	BackupPaths     []string `json:"backupPaths,omitempty"`
	CleanedPaths    []string `json:"cleanedPaths,omitempty"`
	SkippedPaths    []string `json:"skippedPaths,omitempty"`
	ElapsedMs       int64    `json:"elapsedMs"`
}

// InvalidateDiscoveryCaches 失效本地 CLI 版本缓存与 WSL 目录索引缓存，确保卸载或安装后重扫即时生效。
func InvalidateDiscoveryCaches() {
	ClearLocalVersionProbeCache()
	invalidateWSLCLIIndexCache()
}

// UninstallSpecForAgent 返回指定 Agent 注册的官方卸载元数据。
func UninstallSpecForAgent(agentID string) (contract.UninstallSpec, bool) {
	return contract.DefaultRegistry.UninstallSpecFor(agentID)
}

// BuildManualUninstallCommands 基于驱动注册的官方卸载规格，按目标平台生成手动卸载命令参考。
func BuildManualUninstallCommands(spec AgentSpec, isWSL bool) []ManualUninstallItem {
	us, ok := UninstallSpecForAgent(spec.ID)
	if !ok {
		return nil
	}
	var out []ManualUninstallItem
	add := func(ch, label, variant, cmd, plat, hint string) {
		if strings.TrimSpace(cmd) == "" {
			return
		}
		if isWSL && plat == "windows" {
			return
		}
		if !isWSL && plat == "unix" {
			return
		}
		for _, ex := range out {
			if ex.Command == cmd {
				return
			}
		}
		out = append(out, ManualUninstallItem{
			Channel:  ch,
			Label:    label,
			Variant:  variant,
			Command:  cmd,
			Platform: plat,
			Hint:     hint,
		})
	}

	if len(us.SelfUninstallArgs) > 0 && strings.TrimSpace(spec.CLICommand) != "" {
		cmd := strings.TrimSpace(spec.CLICommand) + " " + strings.Join(us.SelfUninstallArgs, " ")
		add("self", spec.Name+" CLI", "", cmd, "all", "")
	}

	preSvc := ""
	if len(us.PreUninstallSvcArgs) > 0 && strings.TrimSpace(spec.CLICommand) != "" {
		preSvc = strings.TrimSpace(spec.CLICommand) + " " + strings.Join(us.PreUninstallSvcArgs, " ")
	}

	for _, pkg := range us.NPMPackages {
		variant := ""
		if strings.EqualFold(spec.ID, "opencode") {
			if pkg == "opencode-ai" {
				variant = "1.x"
			} else if pkg == "@opencode/cli" {
				variant = "2.x"
			}
		}
		cmd := "npm uninstall -g " + pkg
		if preSvc != "" {
			cmd = preSvc + " && " + cmd
		}
		add("npm", "npm", variant, cmd, "all", "")
	}
	for _, pkg := range us.PNPMPackages {
		variant := ""
		if strings.EqualFold(spec.ID, "opencode") {
			if pkg == "opencode-ai" {
				variant = "1.x"
			} else if pkg == "@opencode/cli" {
				variant = "2.x"
			}
		}
		cmd := "pnpm remove -g " + pkg
		if preSvc != "" {
			cmd = preSvc + " && " + cmd
		}
		add("pnpm", "pnpm", variant, cmd, "all", "")
	}
	for _, pkg := range us.BunPackages {
		variant := ""
		if strings.EqualFold(spec.ID, "opencode") {
			if pkg == "opencode-ai" {
				variant = "1.x"
			} else if pkg == "@opencode/cli" {
				variant = "2.x"
			}
		}
		cmd := "bun remove -g " + pkg
		if preSvc != "" {
			cmd = preSvc + " && " + cmd
		}
		add("bun", "Bun", variant, cmd, "all", "")
	}
	for _, wid := range us.WingetIDs {
		add("winget", "WinGet", "", "winget uninstall --id "+wid+" --exact", "windows", "")
	}
	for _, sid := range us.MSStoreIDs {
		add("msstore", "Microsoft Store / WinGet", "", "winget uninstall --id "+sid+" --source msstore", "windows", "")
	}
	for _, pkg := range us.ScoopPackages {
		add("scoop", "Scoop", "", "scoop uninstall "+pkg, "windows", "")
	}
	for _, pkg := range us.UVToolPackages {
		add("uv", "uv tool", "", "uv tool uninstall "+pkg, "all", "")
	}
	for _, pkg := range us.PipxPackages {
		add("pipx", "pipx", "", "pipx uninstall "+pkg, "all", "")
	}
	for _, pkg := range us.PipPackages {
		add("pip", "pip", "", "pip uninstall -y "+pkg, "all", "")
	}
	for _, formula := range us.BrewFormulae {
		add("brew_formula", "Homebrew (formula)", formula, "brew uninstall --formula "+formula, "unix", "")
	}
	for _, cask := range us.BrewCasks {
		add("brew_cask", "Homebrew (cask)", cask, "brew uninstall --cask "+cask, "unix", "")
	}
	for _, extID := range us.VSCodeExtensionIDs {
		add("vscode_ext", "VS Code CLI", "", "code --uninstall-extension "+extID, "all", "")
	}
	return out
}

// InspectAgentUninstall 全面探测目标 Agent 在当前环境下的全部安装位置、运行进程、卸载计划与可选清理项。
func InspectAgentUninstall(ctx context.Context, ag DiscoveredAgent, allAgents []DiscoveredAgent) AgentUninstallInspection {
	if ctx == nil {
		ctx = context.Background()
	}
	isWSL := ag.Env.Kind == envscan.KindWSL
	us, _ := UninstallSpecForAgent(ag.Spec.ID)

	ins := AgentUninstallInspection{
		AgentKey:             ag.Key,
		AgentID:              ag.Spec.ID,
		AgentName:            ag.Spec.Name,
		Env:                  ag.Env,
		ManualCommands:       BuildManualUninstallCommands(ag.Spec, isWSL),
		SoftwareManagerQuery: strings.TrimSpace(us.SoftwareManagerQuery),
		InspectedAt:          time.Now().UTC(),
	}

	if ag.Env.Kind == envscan.KindSSH {
		ins.Error = "remote SSH agent uninstall is not supported automatically; use manual commands on the remote host"
		return ins
	}

	// 自定义纳管配置项：仅解除 AgentDeck 纳管，绝不删除磁盘原文件
	if strings.HasPrefix(ag.Spec.ID, "custom:") {
		plan := &AgentUninstallPlan{
			AgentID:      ag.Spec.ID,
			EnvID:        ag.Env.ID,
			EnvKind:      ag.Env.Kind,
			Kind:         "custom",
			Channel:      "custom",
			Path:         ag.PrimaryConfigPath,
			Command:      "remove custom config entry from AgentDeck (file on disk is preserved)",
			CanRunSilent: true,
		}
		ins.Installations = []AgentInstallLocation{
			{
				ID:          "custom:" + ag.Key,
				Kind:        "custom",
				Channel:     "custom",
				SourceLabel: "Custom Config",
				Path:        ag.PrimaryConfigPath,
				IsDefault:   true,
				Plan:        plan,
			},
		}
		ins.CleanupTargets = nil
		return ins
	}

	// 检测运行中进程（复用 client_reload 探测能力）
	ins.RunningClients = detectRunningClientsForUninstall(ag)

	// 平台与形态枚举（必须在扫描可选清理项之前完成，以便在存在多副本或探测失败时锁定共享配置）
	locs, err := inspectLocationsForUninstall(ctx, ag, us)
	if err != nil {
		ins.Error = err.Error()
	}
	ins.Installations = locs
	ins.HasMultipleInstalls = len(locs) > 1

	if err != nil {
		// 探测失败时按 fail-closed 原则锁定清理项，防止未知剩余副本被误删
		unknownLock := []AgentInstallLocation{{ID: "unknown-probe-error", SourceLabel: ag.Spec.Name + " (unverified)"}}
		ins.CleanupTargets = ScanAgentCleanupTargetsWithLocations(ag, allAgents, unknownLock, "")
	} else {
		singleLocID := ""
		if len(locs) == 1 {
			singleLocID = locs[0].ID
		}
		ins.CleanupTargets = ScanAgentCleanupTargetsWithLocations(ag, allAgents, locs, singleLocID)
	}
	return ins
}

func detectRunningClientsForUninstall(ag DiscoveredAgent) []AffectedRunningClient {
	if ag.Env.Kind == envscan.KindSSH || strings.HasPrefix(ag.Spec.ID, "custom:") {
		return nil
	}
	plan := EvaluateClientReload(ClientReloadRequest{
		AgentID:    ag.Spec.ID,
		AgentName:  ag.Spec.Name,
		Env:        ag.Env,
		ChangeKind: ChangeKindConfig,
		ChangedAt:  time.Now().Add(time.Hour), // 任何正在运行的该 Agent 进程均视为需提醒
	})
	var out []AffectedRunningClient
	for _, c := range plan.Clients {
		// 卸载 CLI/Desktop 时仅列出直接相关的进程（跳过无关宿主编辑器提示，除非目标本身就是 IDE）
		if strings.EqualFold(ag.Spec.Category, "Extension") {
			out = append(out, c)
			continue
		}
		if c.Kind == ClientKindIDEHost && !isDesktopOrIDECategory(ag.Spec.Category) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// --- 跨平台纯逻辑归属校验引擎（Windows & POSIX 通用，便于 100% 单元测试覆盖） ---

// isNativeExecutable 通过魔数头判定文件是否为真实原生可执行二进制（PE / ELF / Mach-O），拒绝用户自定义脚本。
func isNativeExecutable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && n < 2 {
		return false
	}
	// Windows PE: "MZ"
	if n >= 2 && hdr[0] == 'M' && hdr[1] == 'Z' {
		return true
	}
	if n < 4 {
		return false
	}
	// Linux ELF: \x7fELF
	if hdr[0] == 0x7f && hdr[1] == 'E' && hdr[2] == 'L' && hdr[3] == 'F' {
		return true
	}
	// macOS Mach-O / Fat binary
	if (hdr[0] == 0xfe && hdr[1] == 0xed && hdr[2] == 0xfa && (hdr[3] == 0xce || hdr[3] == 0xcf)) ||
		((hdr[0] == 0xce || hdr[0] == 0xcf) && hdr[1] == 0xfa && hdr[2] == 0xed && hdr[3] == 0xfe) ||
		(hdr[0] == 0xca && hdr[1] == 0xfe && hdr[2] == 0xba && hdr[3] == 0xbe) {
		return true
	}
	return false
}

// verifyNPMPrefixForLayout 校验启动入口是否归属全局 npm 安装（核验 package.json 的 name 与入口引用/软链归属），
// 拒绝项目本地 node_modules/.bin 与无关包装脚本，返回命中的精确包名与 npm prefix 目录。
func verifyNPMPrefixForLayout(packages []string, launcherPath, realPath string, isWindows bool) (pkgName string, prefix string, ok bool) {
	if len(packages) == 0 || strings.TrimSpace(launcherPath) == "" {
		return "", "", false
	}
	for _, pkg := range packages {
		if p, matched := verifySingleNPMPackageForLayout(pkg, launcherPath, realPath, isWindows); matched {
			return pkg, p, true
		}
	}
	return "", "", false
}

func verifySingleNPMPackageForLayout(pkg, launcherPath, realPath string, isWindows bool) (string, bool) {
	cleanLauncher := filepath.Clean(launcherPath)
	binDir := filepath.Dir(cleanLauncher)
	if binDir == "" || binDir == "." || binDir == cleanLauncher {
		return "", false
	}

	var prefixDir string
	if isWindows {
		// 本地 node_modules/.bin 绝非全局 npm 入口
		if strings.EqualFold(filepath.Base(binDir), ".bin") {
			return "", false
		}
		prefixDir = binDir
	} else {
		if filepath.Base(binDir) != "bin" {
			return "", false
		}
		prefixDir = filepath.Dir(binDir)
		if prefixDir == "" || prefixDir == binDir {
			return "", false
		}
	}

	var modulesDir string
	if isWindows {
		modulesDir = filepath.Join(prefixDir, "node_modules")
	} else {
		modulesDir = filepath.Join(prefixDir, "lib", "node_modules")
	}
	pkgDir := filepath.Join(modulesDir, filepath.FromSlash(pkg))
	canonPkgDir, err := evalSymlinksOrClean(pkgDir)
	if err != nil {
		return "", false
	}
	rawPkgJSON, err := os.ReadFile(filepath.Join(canonPkgDir, "package.json"))
	if err != nil {
		return "", false
	}
	var meta struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(rawPkgJSON, &meta) != nil || meta.Name != pkg {
		return "", false
	}

	canonReal := realPath
	if canonReal == "" {
		canonReal, _ = evalSymlinksOrClean(cleanLauncher)
	}
	ownsTarget := pathStartsWithDir(canonReal, canonPkgDir, isWindows)
	if ownsTarget {
		return prefixDir, true
	}

	// Windows npm 全局 shim 是 .cmd / .ps1 文本包装，而非符号链接：校验其明确指向 node_modules/<pkg>/
	if isWindows && !isNativeExecutable(cleanLauncher) {
		rawShim, rerr := os.ReadFile(cleanLauncher)
		if rerr == nil {
			normShim := strings.ReplaceAll(string(rawShim), `\`, "/")
			if strings.Contains(strings.ToLower(normShim), strings.ToLower("node_modules/"+pkg+"/")) {
				return prefixDir, true
			}
		}
	}
	return "", false
}

// verifyBunGlobalPackage 校验启动入口是否归属 Bun 全局安装目录（~/.bun/bin + ~/.bun/install/global/node_modules/<pkg>/package.json）。
func verifyBunGlobalPackage(packages []string, launcherPath, realPath, homeDir string, isWindows bool) (string, bool) {
	if len(packages) == 0 {
		return "", false
	}
	normLauncher := strings.ToLower(strings.ReplaceAll(launcherPath, `\`, "/"))
	normReal := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))
	if !strings.Contains(normLauncher, "/.bun/bin/") && !strings.Contains(normReal, "/.bun/") {
		return "", false
	}
	bunGlobalModules := filepath.Join(homeDir, ".bun", "install", "global", "node_modules")
	if bunHome := strings.TrimSpace(os.Getenv("BUN_INSTALL")); bunHome != "" {
		if _, err := os.Stat(filepath.Join(bunHome, "install", "global", "node_modules")); err == nil {
			bunGlobalModules = filepath.Join(bunHome, "install", "global", "node_modules")
		}
	}
	for _, pkg := range packages {
		pkgDir := filepath.Join(bunGlobalModules, filepath.FromSlash(pkg))
		raw, err := os.ReadFile(filepath.Join(pkgDir, "package.json"))
		if err != nil {
			continue
		}
		var meta struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.Name == pkg {
			return pkg, true
		}
	}
	return "", false
}

// verifyPNPMGlobalPackage 校验启动入口是否归属 pnpm 全局安装（验证位于 pnpm 全局 bin 且 shim/目标指向该包）。
func verifyPNPMGlobalPackage(packages []string, launcherPath, realPath string, isWindows bool) (string, bool) {
	if len(packages) == 0 {
		return "", false
	}
	normLauncher := strings.ToLower(strings.ReplaceAll(launcherPath, `\`, "/"))
	normReal := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))
	if !strings.Contains(normLauncher, "/pnpm/") && !strings.Contains(normLauncher, "/.local/share/pnpm/") && !strings.Contains(normReal, "/pnpm/") {
		return "", false
	}
	var shimContent string
	if !isNativeExecutable(launcherPath) {
		if raw, err := os.ReadFile(launcherPath); err == nil {
			shimContent = strings.ToLower(strings.ReplaceAll(string(raw), `\`, "/"))
		}
	}
	for _, pkg := range packages {
		needle := strings.ToLower(pkg)
		if strings.Contains(normReal, "/"+needle+"/") || (shimContent != "" && strings.Contains(shimContent, needle)) {
			return pkg, true
		}
	}
	return "", false
}

// verifyBrewUninstallCommand 校验路径归属 Homebrew Cellar/Caskroom 且包名命中驱动白名单。
func verifyBrewUninstallCommand(us contract.UninstallSpec, realPath string) (channel, token, brewBin, cmd string, err error) {
	norm := strings.ReplaceAll(realPath, `\`, "/")
	type checkSpec struct {
		marker  string
		flag    string
		channel string
		owners  []string
	}
	checks := []checkSpec{
		{"/Caskroom/", "--cask", "brew_cask", us.BrewCasks},
		{"/Cellar/", "--formula", "brew_formula", us.BrewFormulae},
	}
	for _, c := range checks {
		prefix, rest, found := strings.Cut(norm, c.marker)
		if !found {
			continue
		}
		tok := strings.SplitN(rest, "/", 2)[0]
		if tok == "" {
			continue
		}
		owned := false
		for _, allowed := range c.owners {
			short := allowed
			if idx := strings.LastIndex(short, "/"); idx >= 0 {
				short = short[idx+1:]
			}
			if strings.EqualFold(tok, allowed) || strings.EqualFold(tok, short) {
				owned = true
				break
			}
		}
		if !owned {
			return "", "", "", "", fmt.Errorf("Homebrew package %q is not a verified owner; use brew directly", tok)
		}
		brew := strings.TrimRight(prefix, "/") + "/bin/brew"
		return c.channel, tok, brew, fmt.Sprintf("%s uninstall %s %s", shSingleQuote(brew), c.flag, shSingleQuote(tok)), nil
	}
	return "", "", "", "", nil
}

// verifyWingetInstall 校验路径位于 WinGet 包目录或链接目录并匹配驱动声明的官方 WinGet ID。
func verifyWingetInstall(us contract.UninstallSpec, launcherPath, realPath string) (string, bool) {
	if len(us.WingetIDs) == 0 {
		return "", false
	}
	normL := strings.ToLower(strings.ReplaceAll(launcherPath, `\`, "/"))
	normR := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))
	isWinGetPath := strings.Contains(normL, "/winget/packages/") ||
		strings.Contains(normR, "/winget/packages/") ||
		strings.Contains(normL, "/microsoft/winget/links/")
	if !isWinGetPath {
		return "", false
	}
	for _, wid := range us.WingetIDs {
		lowID := strings.ToLower(strings.TrimSpace(wid))
		if lowID == "" {
			continue
		}
		if strings.Contains(normR, "/winget/packages/"+lowID) || strings.Contains(normL, "/winget/packages/"+lowID) {
			return wid, true
		}
	}
	// WinGet Links 目录下的二进制重解析点在 canonicalize 失败时，若驱动仅声明唯一 WinGet ID 则仍需确认指向 Packages
	if strings.Contains(normR, "/winget/packages/") && len(us.WingetIDs) == 1 {
		return us.WingetIDs[0], true
	}
	return "", false
}

// verifyScoopInstall 校验路径位于 Scoop 目录（支持默认路径与自定义 SCOOP / SCOOP_GLOBAL 环境变量）且对应 app 目录真实存在，
// 同时准确区分用户级与全局级（--global）安装。
func verifyScoopInstall(us contract.UninstallSpec, launcherPath, realPath string) (pkg string, isGlobal bool, ok bool) {
	if len(us.ScoopPackages) == 0 {
		return "", false, false
	}
	normL := strings.ToLower(strings.ReplaceAll(launcherPath, `\`, "/"))
	normR := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))

	type scoopRootSpec struct {
		root     string
		isGlobal bool
	}
	var knownRoots []scoopRootSpec
	addRoot := func(raw string, global bool) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		knownRoots = append(knownRoots, scoopRootSpec{root: filepath.Clean(trimmed), isGlobal: global})
	}
	addRoot(os.Getenv("SCOOP_GLOBAL"), true)
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		addRoot(filepath.Join(pd, "scoop"), true)
	}
	addRoot(os.Getenv("SCOOP"), false)

	// 从已知 SCOOP_GLOBAL / ProgramData\scoop / SCOOP 根路径精准判定归属与全局标记
	matchedRoot := ""
	matchedGlobal := false
	for _, kr := range knownRoots {
		if pathStartsWithDir(launcherPath, kr.root, true) || pathStartsWithDir(realPath, kr.root, true) {
			matchedRoot = kr.root
			matchedGlobal = kr.isGlobal
			break
		}
	}
	// 回退识别标准 /scoop/shims/ 与 /scoop/apps/ 目录形态（无需依赖环境变量已设置）
	if matchedRoot == "" {
		if idx := strings.Index(normL, "/scoop/shims/"); idx > 0 {
			matchedRoot = filepath.Clean(launcherPath[:idx+len("/scoop")])
		} else if idx := strings.Index(normR, "/scoop/apps/"); idx > 0 {
			matchedRoot = filepath.Clean(realPath[:idx+len("/scoop")])
		} else if idx := strings.Index(normL, "/scoop/apps/"); idx > 0 {
			matchedRoot = filepath.Clean(launcherPath[:idx+len("/scoop")])
		}
		if matchedRoot != "" {
			matchedGlobal = strings.Contains(normL, "/programdata/scoop/") || strings.Contains(normR, "/programdata/scoop/")
		}
	}
	if matchedRoot == "" {
		return "", false, false
	}

	for _, candidate := range us.ScoopPackages {
		lowPkg := strings.ToLower(strings.TrimSpace(candidate))
		if lowPkg == "" {
			continue
		}
		if strings.Contains(normR, "/apps/"+lowPkg+"/") || strings.Contains(normL, "/apps/"+lowPkg+"/") {
			return candidate, matchedGlobal, true
		}
		if isExistingDir(filepath.Join(matchedRoot, "apps", candidate)) {
			return candidate, matchedGlobal, true
		}
	}
	return "", false, false
}

// verifyUVToolInstall 校验路径归属 uv tool 隔离安装（检查对应 uv tools 目录存在）。
func verifyUVToolInstall(us contract.UninstallSpec, launcherPath, realPath, homeDir string) (string, bool) {
	if len(us.UVToolPackages) == 0 {
		return "", false
	}
	normL := strings.ToLower(strings.ReplaceAll(launcherPath, `\`, "/"))
	normR := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))
	uvToolDirs := []string{
		filepath.Join(homeDir, ".local", "share", "uv", "tools"),
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		uvToolDirs = append(uvToolDirs, filepath.Join(appData, "uv", "tools"))
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		uvToolDirs = append(uvToolDirs, filepath.Join(localApp, "uv", "tools"))
	}
	if custom := strings.TrimSpace(os.Getenv("UV_TOOL_DIR")); custom != "" {
		uvToolDirs = append(uvToolDirs, custom)
	}
	inBinOrUV := strings.Contains(normL, "/.local/bin/") || strings.Contains(normR, "/uv/tools/") || strings.Contains(normL, "/uv/tools/")
	if !inBinOrUV {
		return "", false
	}
	for _, pkg := range us.UVToolPackages {
		lowPkg := strings.ToLower(pkg)
		if strings.Contains(normR, "/uv/tools/"+lowPkg+"/") {
			return pkg, true
		}
		for _, td := range uvToolDirs {
			if isExistingDir(filepath.Join(td, pkg)) {
				return pkg, true
			}
		}
	}
	return "", false
}

// verifyPipxInstall 校验路径归属 pipx 隔离安装（检查 pipx venvs 目录存在）。
func verifyPipxInstall(us contract.UninstallSpec, launcherPath, realPath, homeDir string) (string, bool) {
	if len(us.PipxPackages) == 0 {
		return "", false
	}
	normL := strings.ToLower(strings.ReplaceAll(launcherPath, `\`, "/"))
	normR := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))
	pipxHomes := []string{
		filepath.Join(homeDir, ".local", "pipx"),
		filepath.Join(homeDir, "pipx"),
	}
	if custom := strings.TrimSpace(os.Getenv("PIPX_HOME")); custom != "" {
		pipxHomes = append([]string{custom}, pipxHomes...)
	}
	for _, pkg := range us.PipxPackages {
		lowPkg := strings.ToLower(pkg)
		if strings.Contains(normR, "/pipx/venvs/"+lowPkg+"/") || strings.Contains(normL, "/pipx/venvs/"+lowPkg+"/") {
			return pkg, true
		}
		if strings.Contains(normL, "/.local/bin/") {
			for _, ph := range pipxHomes {
				if isExistingDir(filepath.Join(ph, "venvs", pkg)) {
					return pkg, true
				}
			}
		}
	}
	return "", false
}

// --- 官方原生二进制安装器白名单校验（严格对标官方安装脚本与 cc-switch 审计规则） ---

var grokPlatformSuffixes = []string{
	"macos-aarch64",
	"macos-x86_64",
	"linux-aarch64",
	"linux-x86_64",
	"windows-aarch64.exe",
	"windows-x86_64.exe",
}

func isGrokVersionToken(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '.' || c == '-' || c == '+') {
			return false
		}
	}
	return true
}

func isGrokBinaryName(dirKind, name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(low, "grok-") {
		return dirKind == "bin" && (low == "grok" || low == "grok.exe")
	}
	rest := strings.TrimPrefix(low, "grok-")
	switch dirKind {
	case "bin":
		return isGrokVersionToken(strings.TrimSuffix(rest, ".exe"))
	case "downloads":
		for _, plat := range grokPlatformSuffixes {
			if rest == plat {
				return true
			}
			if strings.HasSuffix(rest, "-"+plat) {
				ver := strings.TrimSuffix(rest, "-"+plat)
				if isGrokVersionToken(ver) {
					return true
				}
			}
		}
	}
	return false
}

func grokNativeRoot(realPath string) (string, bool) {
	clean := filepath.Clean(realPath)
	name := filepath.Base(clean)
	dir := filepath.Dir(clean)
	kind := strings.ToLower(filepath.Base(dir))
	root := filepath.Dir(dir)
	if strings.EqualFold(filepath.Base(root), ".grok") && isGrokBinaryName(kind, name) {
		return root, true
	}
	return "", false
}

// grokUpdaterUsesNPM 检测 ~/.grok/config.toml 中是否显式配置了 [cli] installer = "npm"。
func grokUpdaterUsesNPM(env envscan.Environment) bool {
	raw, err := os.ReadFile(env.JoinHome(".grok", "config.toml"))
	if err != nil {
		return false
	}
	inCLI := false
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			inCLI = strings.EqualFold(strings.TrimSpace(t[1:len(t)-1]), "cli")
			continue
		}
		if !inCLI {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "installer") {
			continue
		}
		if idx := strings.IndexByte(v, '#'); idx >= 0 {
			v = v[:idx]
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		return strings.EqualFold(v, "npm")
	}
	return false
}

// isKnownNativeInstall 校验目标文件是否为官方原生安装器落盘的原生二进制（魔数 + 白名单布局）。
func isKnownNativeInstall(layoutKind, realPath string) bool {
	if layoutKind == "" || strings.TrimSpace(realPath) == "" {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(realPath, `\`, "/"))
	if strings.Contains(norm, "/node_modules/") || !isNativeExecutable(realPath) {
		return false
	}
	return matchesNativeInstallLayout(layoutKind, norm)
}

// matchesNativeInstallLayout 仅校验路径布局（供本地与 WSL 共用；调用方须先验证原生二进制魔数）。
func matchesNativeInstallLayout(layoutKind, normLowerPath string) bool {
	switch layoutKind {
	case "claude":
		if _, tail, ok := strings.Cut(normLowerPath, "/.local/share/claude/versions/"); ok {
			return tail != "" && !strings.Contains(tail, "/")
		}
		return strings.HasSuffix(normLowerPath, "/.local/bin/claude") ||
			strings.HasSuffix(normLowerPath, "/.local/bin/claude.exe")
	case "codex":
		if _, rest, ok := strings.Cut(normLowerPath, "/packages/standalone/releases/"); ok {
			ver, bin, ok2 := strings.Cut(rest, "/")
			if ok2 && ver != "" {
				return bin == "bin/codex" || bin == "bin/codex.exe" || bin == "codex" || bin == "codex.exe"
			}
		}
		return false
	case "grok":
		_, ok := grokNativeRoot(normLowerPath)
		return ok
	case "opencode":
		return strings.HasSuffix(normLowerPath, "/.opencode/bin/opencode") ||
			strings.HasSuffix(normLowerPath, "/.opencode/bin/opencode.exe")
	case "antigravity_cli":
		return strings.HasSuffix(normLowerPath, "/.local/bin/agy") ||
			strings.HasSuffix(normLowerPath, "/agy/bin/agy.exe") ||
			strings.HasSuffix(normLowerPath, "/.gemini/antigravity-cli/bin/agy") ||
			strings.HasSuffix(normLowerPath, "/.gemini/antigravity-cli/bin/agy.exe")
	case "omp":
		return strings.HasSuffix(normLowerPath, "/.local/bin/omp") ||
			strings.HasSuffix(normLowerPath, "/omp/omp.exe")
	case "kiro_cli":
		return strings.HasSuffix(normLowerPath, "/kiro-cli/kiro-cli.exe") ||
			strings.HasSuffix(normLowerPath, "/.local/bin/kiro-cli")
	case "cursor_cli":
		return strings.HasSuffix(normLowerPath, "/cursor-agent/cursor-agent.exe") ||
			strings.HasSuffix(normLowerPath, "/.local/bin/cursor-agent")
	default:
		return false
	}
}

// collectNativeRemovalPaths 收集原生安装器拥有的精确待删文件清单（launcher 在前，本体在后，严禁目录递归删除）。
func collectNativeRemovalPaths(layoutKind, launcherPath, realPath string, extraSearchDirs []string, cliCmds []string) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		key := cleanComparePath(clean)
		if seen[key] {
			return
		}
		seen[key] = true
		paths = append(paths, clean)
	}

	// 1. 选中的入口最先删除（防止中途报错留下悬空命令）
	add(launcherPath)

	// 2. 搜索目录内指向同一真身的其他符号链接 launcher
	canonTarget, _ := evalSymlinksOrClean(realPath)
	for _, dir := range extraSearchDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		for _, cmd := range cliCmds {
			for _, ext := range []string{"", ".exe"} {
				cand := filepath.Join(dir, cmd+ext)
				fi, err := os.Lstat(cand)
				if err != nil || fi.Mode()&os.ModeSymlink == 0 {
					continue
				}
				if resolved, rerr := evalSymlinksOrClean(cand); rerr == nil && cleanComparePath(resolved) == cleanComparePath(canonTarget) {
					add(cand)
				}
			}
		}
	}

	// 3. 真身可执行文件
	add(realPath)

	// 4. Grok 官方安装器会同时保留多版本二进制与 grok/agent 软链，一并精确清理（保留 ~/.grok/config.toml 等配置）
	if layoutKind == "grok" {
		if root, ok := grokNativeRoot(realPath); ok {
			for _, p := range collectGrokInstallerFiles(root) {
				add(p)
			}
		}
	}

	// 5. OpenCode 2.x 安装器精确写入的 opencode2 / opencode2.cmd 别名包装（内容完全匹配才删，绝不误删用户自定义脚本）
	if layoutKind == "opencode" {
		for _, p := range collectOpenCodeV2LegacyShims(realPath) {
			add(p)
		}
	}

	return paths
}

func collectGrokInstallerFiles(grokRoot string) []string {
	var launchers, binaries []string
	canonRoot, _ := evalSymlinksOrClean(grokRoot)
	for _, kind := range []string{"bin", "downloads"} {
		entries, err := os.ReadDir(filepath.Join(grokRoot, kind))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(grokRoot, kind, entry.Name())
			fi, err := os.Lstat(full)
			if err != nil {
				continue
			}
			lowName := strings.ToLower(entry.Name())
			if fi.Mode()&os.ModeSymlink != 0 {
				if kind == "bin" && (lowName == "grok" || lowName == "grok.exe" || lowName == "agent" || lowName == "agent.exe") {
					if target, terr := evalSymlinksOrClean(full); terr == nil {
						if tRoot, ok := grokNativeRoot(target); ok && cleanComparePath(tRoot) == cleanComparePath(canonRoot) {
							launchers = append(launchers, full)
						}
					}
				}
			} else if fi.Mode().IsRegular() && isGrokBinaryName(kind, lowName) && isNativeExecutable(full) {
				binaries = append(binaries, full)
			}
		}
	}
	sort.Strings(launchers)
	sort.Strings(binaries)
	return append(launchers, binaries...)
}

func collectOpenCodeV2LegacyShims(realPath string) []string {
	dir := filepath.Dir(realPath)
	if dir == "" || dir == "." {
		return nil
	}
	shims := []struct {
		name string
		body string
	}{
		{"opencode2", "#!/bin/sh\nexec \"$(dirname \"$0\")/opencode\" \"$@\"\n"},
		{"opencode2.cmd", "@echo off\n\"%~dp0opencode.exe\" %*\nexit /b %errorlevel%\n"},
	}
	var out []string
	for _, sh := range shims {
		p := filepath.Join(dir, sh.name)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		norm := strings.ReplaceAll(string(raw), "\r\n", "\n")
		if norm == sh.body {
			out = append(out, p)
		}
	}
	return out
}

func formatNativeRemovalPreview(paths []string, isWindows bool) string {
	if len(paths) == 0 {
		return ""
	}
	if isWindows {
		quoted := make([]string, len(paths))
		for i, p := range paths {
			quoted[i] = "'" + strings.ReplaceAll(p, "'", "''") + "'"
		}
		return "Remove-Item -LiteralPath " + strings.Join(quoted, ", ")
	}
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = shSingleQuote(p)
	}
	return "rm -- " + strings.Join(quoted, " ")
}

// removeNativeInstallFiles 仅删除已核验的文件与符号链接，绝不递归删目录，并在删除前再次校验 canonical 路径防 TOCTOU。
func removeNativeInstallFiles(launcherPath, expectedReal string, removalPaths []string, useRecycleBin bool) error {
	if strings.TrimSpace(launcherPath) == "" || len(removalPaths) == 0 {
		return errors.New("empty native removal list")
	}
	curReal, err := evalSymlinksOrClean(launcherPath)
	if err != nil {
		return fmt.Errorf("cannot verify installation at %s: %w", launcherPath, err)
	}
	if expectedReal != "" && cleanComparePath(curReal) != cleanComparePath(expectedReal) {
		return errors.New("installation changed since uninstall preview; refresh and confirm again")
	}
	for _, p := range removalPaths {
		fi, lerr := os.Lstat(p)
		if errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		if lerr != nil {
			return fmt.Errorf("cannot inspect %s: %w", p, lerr)
		}
		if fi.IsDir() {
			return fmt.Errorf("refusing to delete directory %s during native binary uninstall", p)
		}
		isSym := fi.Mode()&os.ModeSymlink != 0
		if !isSym && useRecycleBin {
			if rerr := recycleFileBestEffort(p); rerr == nil {
				continue
			}
		}
		if rerr := os.Remove(p); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return fmt.Errorf("cannot remove %s: %w", p, rerr)
		}
	}
	return nil
}

// verifyPathRemoved 使用 Lstat（不跟随符号链接）验证入口文件已真实移除，避免残留悬空 shim 被误判成功。
func verifyPathRemoved(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot verify removal of %s: %w", path, err)
	}
	return fmt.Errorf("executable still exists at %s; use the original package manager or installer", path)
}

// isVSCodeExtensionRemoved 按 VS Code 官方扩展存储规范验证扩展是否已卸载：
// 1) 扩展物理目录已不存在；
// 2) 目录已写入同级 .obsolete 清单（等待延迟物理清理）；
// 3) 同级 extensions.json 有效且不再包含该扩展记录（兼容延迟清理或被其他 Profile 共享物理目录）。
func isVSCodeExtensionRemoved(extDir, extID string) bool {
	cleanDir := filepath.Clean(strings.TrimSpace(extDir))
	if cleanDir == "" || cleanDir == "." {
		return false
	}
	if _, err := os.Stat(cleanDir); errors.Is(err, os.ErrNotExist) {
		return true
	}
	extRoot := filepath.Dir(cleanDir)
	folder := filepath.Base(cleanDir)

	// 检查 .obsolete 延迟删除标记
	if rawObs, err := os.ReadFile(filepath.Join(extRoot, ".obsolete")); err == nil {
		var obs map[string]bool
		if json.Unmarshal(rawObs, &obs) == nil {
			for k, v := range obs {
				if v && strings.EqualFold(strings.TrimSpace(k), folder) {
					return true
				}
			}
		}
	}

	// 检查默认 Profile 扩展清单 extensions.json
	if rawManifest, err := os.ReadFile(filepath.Join(extRoot, "extensions.json")); err == nil {
		var entries []struct {
			Identifier struct {
				ID string `json:"id"`
			} `json:"identifier"`
			RelativeLocation string `json:"relativeLocation"`
			Location         struct {
				Path string `json:"path"`
			} `json:"location"`
		}
		if json.Unmarshal(rawManifest, &entries) == nil {
			cleanExtID := strings.TrimSpace(extID)
			for _, ent := range entries {
				if cleanExtID != "" && strings.EqualFold(strings.TrimSpace(ent.Identifier.ID), cleanExtID) {
					return false
				}
				if strings.TrimSpace(ent.RelativeLocation) != "" && strings.EqualFold(strings.TrimSpace(ent.RelativeLocation), folder) {
					return false
				}
				if p := strings.TrimSpace(ent.Location.Path); p != "" && strings.EqualFold(filepath.Base(p), folder) {
					return false
				}
			}
			// extensions.json 有效且不再包含该扩展：官方 CLI 已完成当前 Profile 卸载
			return true
		}
	}

	return false
}

// --- WSL 探测与卸载脚本构造（零二次展开、执行前二次核验、卸载后验证移除） ---

const wslUninstallProbeMarker = "__AD_UNINSTALL_ITEM__"

func buildWSLUninstallProbeScript(cmds []string, runtimePath string) string {
	var sb strings.Builder
	if strings.TrimSpace(runtimePath) != "" {
		sb.WriteString("export PATH=" + shSingleQuote(runtimePath) + ":\"$PATH\"\n")
	}
	sb.WriteString("def=\"\"\n")
	for _, cmd := range cmds {
		if !isSafeCommandToken(cmd) {
			continue
		}
		sb.WriteString("if [ -z \"$def\" ]; then def=$(command -v " + shSingleQuote(cmd) + " 2>/dev/null || true); fi\n")
	}
	sb.WriteString("seen=\"|\"\n")
	sb.WriteString("emit_one() {\n")
	sb.WriteString("  p=\"$1\"\n")
	sb.WriteString("  [ -n \"$p\" ] || return 0\n")
	sb.WriteString("  [ -e \"$p\" ] || [ -L \"$p\" ] || return 0\n")
	sb.WriteString("  [ -d \"$p\" ] && return 0\n")
	sb.WriteString("  case \"$seen\" in *\"|$p|\"*) return 0 ;; esac\n")
	sb.WriteString("  seen=\"${seen}${p}|\"\n")
	sb.WriteString("  real=$(readlink -f -- \"$p\" 2>/dev/null || printf '%s' \"$p\")\n")
	sb.WriteString("  [ -f \"$real\" ] || return 0\n")
	sb.WriteString("  is_def=0\n")
	sb.WriteString("  [ \"$p\" = \"$def\" ] && is_def=1\n")
	sb.WriteString("  is_elf=0\n")
	sb.WriteString("  hdr=$(od -An -tx1 -N4 \"$real\" 2>/dev/null | tr -d ' \\n\\r')\n")
	sb.WriteString("  [ \"$hdr\" = \"7f454c46\" ] && is_elf=1\n")
	sb.WriteString("  printf '%s|%s|%s|%s|%s\\n' " + shSingleQuote(wslUninstallProbeMarker) + " \"$p\" \"$real\" \"$is_def\" \"$is_elf\"\n")
	sb.WriteString("}\n")
	sb.WriteString("emit_one \"$def\"\n")
	sb.WriteString("OLDIFS=$IFS; IFS=':'\n")
	sb.WriteString("for d in $PATH \"$HOME/.local/bin\" \"$HOME/.grok/bin\" \"$HOME/.opencode/bin\" \"$HOME/.gemini/antigravity-cli/bin\" \"$HOME/.bun/bin\" \"$HOME/.local/share/pnpm\" \"$HOME/.npm-global/bin\" \"$HOME/.volta/bin\" \"$HOME/.cargo/bin\" /usr/local/bin /usr/bin; do\n")
	sb.WriteString("  [ -n \"$d\" ] && [ -d \"$d\" ] || continue\n")
	for _, cmd := range cmds {
		if !isSafeCommandToken(cmd) {
			continue
		}
		sb.WriteString("  emit_one \"$d/" + cmd + "\"\n")
	}
	sb.WriteString("done\n")
	sb.WriteString("IFS=$OLDIFS\n")
	return sb.String()
}

type wslProbedBinary struct {
	Path      string
	RealPath  string
	IsDefault bool
	IsELF     bool
}

func parseWSLUninstallProbeOutput(raw string) []wslProbedBinary {
	var out []wslProbedBinary
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, wslUninstallProbeMarker+"|") {
			continue
		}
		parts := strings.SplitN(line, "|", 5)
		if len(parts) < 5 {
			continue
		}
		p := strings.TrimSpace(parts[1])
		r := strings.TrimSpace(parts[2])
		if !strings.HasPrefix(p, "/") || !strings.HasPrefix(r, "/") || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, wslProbedBinary{
			Path:      p,
			RealPath:  r,
			IsDefault: parts[3] == "1",
			IsELF:     parts[4] == "1",
		})
	}
	return out
}

// buildWSLUninstallPlanForBinary 按 WSL Linux 真实路径严格校验包归属或官方原生布局，构造带执行前/后双重校验的卸载计划。
func buildWSLUninstallPlanForBinary(ag DiscoveredAgent, us contract.UninstallSpec, bin wslProbedBinary) (*AgentUninstallPlan, string, string) {
	distro := strings.TrimSpace(ag.Env.Distro)
	user := extractWSLUserFromEnv(ag.Env)
	path := bin.Path
	real := bin.RealPath
	normReal := strings.ToLower(real)

	// 1. Homebrew (Linuxbrew) 优先于 npm 检查，避免公式内 lib/node_modules 被 npm 误接管
	if strings.Contains(real, "/Cellar/") || strings.Contains(real, "/Caskroom/") {
		ch, tok, _, cmd, err := verifyBrewUninstallCommand(us, real)
		if err != nil {
			return nil, "unknown", err.Error()
		}
		if cmd != "" {
			script := wrapWSLVerifiedUninstallScript(path, real, cmd)
			return &AgentUninstallPlan{
				AgentID:          ag.Spec.ID,
				EnvID:            ag.Env.ID,
				EnvKind:          ag.Env.Kind,
				WSLDistro:        distro,
				WSLUser:          user,
				Kind:             "cli",
				Channel:          ch,
				Path:             path,
				RealPath:         real,
				Command:          cmd,
				ShellScript:      script,
				CanRunSilent:     true,
				CanRunInTerminal: true,
			}, ch, "Homebrew (" + tok + ")"
		}
		return nil, "unknown", "Use Homebrew to uninstall this WSL installation"
	}

	// 2. 官方自卸载（Hermes）
	if len(us.SelfUninstallArgs) > 0 {
		cmd := shSingleQuote(path) + " " + strings.Join(us.SelfUninstallArgs, " ")
		script := wrapWSLVerifiedUninstallScript(path, real, cmd)
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			WSLDistro:        distro,
			WSLUser:          user,
			Kind:             "cli",
			Channel:          "hermes",
			Path:             path,
			RealPath:         real,
			Command:          cmd,
			ShellScript:      script,
			CanRunSilent:     true,
			CanRunInTerminal: true,
		}, "hermes", ag.Spec.Name + " Uninstaller"
	}

	wrapPreSvc := func(inner string) string {
		if len(us.PreUninstallSvcArgs) == 0 {
			return inner
		}
		return shSingleQuote(path) + " " + strings.Join(us.PreUninstallSvcArgs, " ") + " && " + inner
	}

	// 3. npm 全局安装（校验 <prefix>/lib/node_modules/<pkg>/ 且入口为 <prefix>/bin/<cmd>，并在脚本执行前解析 package.json 严格核对顶层 name）
	for _, pkg := range us.NPMPackages {
		marker := "/lib/node_modules/" + pkg + "/"
		if prefix, _, ok := strings.Cut(real, marker); ok && prefix != "" {
			cmdBase := filepath.Base(path)
			if path == prefix+"/bin/"+cmdBase {
				cmd := wrapPreSvc(fmt.Sprintf("npm uninstall -g --prefix %s %s", shSingleQuote(prefix), shSingleQuote(pkg)))
				pkgJSONPath := prefix + "/lib/node_modules/" + pkg + "/package.json"
				preCheck := buildWSLPackageJSONNameGuard(prefix, pkgJSONPath, pkg)
				script := wrapWSLVerifiedUninstallScriptWithGuard(path, real, preCheck, cmd)
				return &AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					WSLDistro:        distro,
					WSLUser:          user,
					Kind:             "cli",
					Channel:          "npm",
					Path:             path,
					RealPath:         real,
					Command:          cmd,
					ShellScript:      script,
					CanRunSilent:     true,
					CanRunInTerminal: true,
				}, "npm", "npm (" + pkg + ")"
			}
		}
	}

	// 4. Bun 全局安装（~/.bun/bin 且 real 指向 ~/.bun/install/global/node_modules/<pkg>）
	if strings.Contains(path, "/.bun/bin/") {
		for _, pkg := range us.BunPackages {
			if strings.Contains(normReal, "/node_modules/"+strings.ToLower(pkg)+"/") {
				cmd := wrapPreSvc("bun remove -g " + shSingleQuote(pkg))
				script := wrapWSLVerifiedUninstallScript(path, real, cmd)
				return &AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					WSLDistro:        distro,
					WSLUser:          user,
					Kind:             "cli",
					Channel:          "bun",
					Path:             path,
					RealPath:         real,
					Command:          cmd,
					ShellScript:      script,
					CanRunSilent:     true,
					CanRunInTerminal: true,
				}, "bun", "Bun (" + pkg + ")"
			}
		}
	}

	// 5. pnpm 全局安装
	if strings.Contains(path, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		for _, pkg := range us.PNPMPackages {
			if strings.Contains(normReal, "/"+strings.ToLower(pkg)+"/") {
				cmd := wrapPreSvc("pnpm remove -g " + shSingleQuote(pkg))
				script := wrapWSLVerifiedUninstallScript(path, real, cmd)
				return &AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					WSLDistro:        distro,
					WSLUser:          user,
					Kind:             "cli",
					Channel:          "pnpm",
					Path:             path,
					RealPath:         real,
					Command:          cmd,
					ShellScript:      script,
					CanRunSilent:     true,
					CanRunInTerminal: true,
				}, "pnpm", "pnpm (" + pkg + ")"
			}
		}
	}

	// 6. uv tool / pipx
	for _, pkg := range us.UVToolPackages {
		if strings.Contains(normReal, "/uv/tools/"+strings.ToLower(pkg)+"/") {
			cmd := "uv tool uninstall " + shSingleQuote(pkg)
			script := wrapWSLVerifiedUninstallScript(path, real, cmd)
			return &AgentUninstallPlan{
				AgentID:          ag.Spec.ID,
				EnvID:            ag.Env.ID,
				EnvKind:          ag.Env.Kind,
				WSLDistro:        distro,
				WSLUser:          user,
				Kind:             "cli",
				Channel:          "uv",
				Path:             path,
				RealPath:         real,
				Command:          cmd,
				ShellScript:      script,
				CanRunSilent:     true,
				CanRunInTerminal: true,
			}, "uv", "uv tool (" + pkg + ")"
		}
	}
	for _, pkg := range us.PipxPackages {
		if strings.Contains(normReal, "/pipx/venvs/"+strings.ToLower(pkg)+"/") {
			cmd := "pipx uninstall " + shSingleQuote(pkg)
			script := wrapWSLVerifiedUninstallScript(path, real, cmd)
			return &AgentUninstallPlan{
				AgentID:          ag.Spec.ID,
				EnvID:            ag.Env.ID,
				EnvKind:          ag.Env.Kind,
				WSLDistro:        distro,
				WSLUser:          user,
				Kind:             "cli",
				Channel:          "pipx",
				Path:             path,
				RealPath:         real,
				Command:          cmd,
				ShellScript:      script,
				CanRunSilent:     true,
				CanRunInTerminal: true,
			}, "pipx", "pipx (" + pkg + ")"
		}
	}

	// 7. 官方原生 ELF 二进制
	if us.NativeLayoutKind != "" && bin.IsELF && !strings.Contains(normReal, "/node_modules/") && matchesNativeInstallLayout(us.NativeLayoutKind, normReal) {
		rmTargets := []string{path}
		if real != path {
			rmTargets = append(rmTargets, real)
		}
		quoted := make([]string, len(rmTargets))
		for i, t := range rmTargets {
			quoted[i] = shSingleQuote(t)
		}
		cmd := "rm -f -- " + strings.Join(quoted, " ")
		preCheck := fmt.Sprintf(`[ ! -d "$entry" ] && [ "$(od -An -tx1 -N4 %s 2>/dev/null | tr -d ' \n\r')" = "7f454c46" ]`, shSingleQuote(real))
		script := wrapWSLVerifiedUninstallScriptWithGuard(path, real, preCheck, cmd)
		return &AgentUninstallPlan{
			AgentID:            ag.Spec.ID,
			EnvID:              ag.Env.ID,
			EnvKind:            ag.Env.Kind,
			WSLDistro:          distro,
			WSLUser:            user,
			Kind:               "cli",
			Channel:            "native",
			Path:               path,
			RealPath:           real,
			Command:            cmd,
			ShellScript:        script,
			Native:             true,
			NativeRemovalPaths: rmTargets,
			CanRunSilent:       true,
			CanRunInTerminal:   true,
		}, "native", "Native Binary"
	}

	return nil, "unknown", fmt.Sprintf("Cannot verify installer ownership for %s; use manual uninstall commands", path)
}

// buildWSLPackageJSONNameGuard 构造在 WSL 内严格解析 package.json 并校验顶层 name === pkg 的 POSIX 守卫命令。
// 优先使用同 prefix 下的 node 或 PATH 上的 node/python3 进行 JSON 解析，若均不可用则 fail-closed 拒绝执行，杜绝依赖字段误匹配。
func buildWSLPackageJSONNameGuard(prefix, pkgJSONPath, pkg string) string {
	nodeInPrefix := strings.TrimRight(prefix, "/") + "/bin/node"
	jsCheck := `const fs=require("fs");const j=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));process.exit(j&&typeof j==="object"&&!Array.isArray(j)&&j.name===process.argv[2]?0:1)`
	pyCheck := `import json,sys;d=json.load(open(sys.argv[1],encoding="utf-8"));sys.exit(0 if isinstance(d,dict) and d.get("name")==sys.argv[2] else 1)`
	return fmt.Sprintf(
		`[ -f %s ] && { if [ -x %s ]; then %s -e %s %s %s; elif command -v node >/dev/null 2>&1; then node -e %s %s %s; elif command -v python3 >/dev/null 2>&1; then python3 -c %s %s %s; else echo 'Cannot parse package.json to verify npm package ownership' >&2; exit 1; fi; }`,
		shSingleQuote(pkgJSONPath),
		shSingleQuote(nodeInPrefix),
		shSingleQuote(nodeInPrefix), shSingleQuote(jsCheck), shSingleQuote(pkgJSONPath), shSingleQuote(pkg),
		shSingleQuote(jsCheck), shSingleQuote(pkgJSONPath), shSingleQuote(pkg),
		shSingleQuote(pyCheck), shSingleQuote(pkgJSONPath), shSingleQuote(pkg),
	)
}

// inspectLocationsOverrideHook 仅用于隔离单元测试注入探测结果或错误。
var inspectLocationsOverrideHook func(context.Context, DiscoveredAgent, contract.UninstallSpec) ([]AgentInstallLocation, error)

func inspectLocationsForUninstall(ctx context.Context, ag DiscoveredAgent, us contract.UninstallSpec) ([]AgentInstallLocation, error) {
	if inspectLocationsOverrideHook != nil {
		return inspectLocationsOverrideHook(ctx, ag, us)
	}
	return inspectAgentInstallLocations(ctx, ag, us)
}

func wrapWSLVerifiedUninstallScript(entryPath, realPath, removalCmd string) string {
	return wrapWSLVerifiedUninstallScriptWithGuard(entryPath, realPath, "", removalCmd)
}

func wrapWSLVerifiedUninstallScriptWithGuard(entryPath, realPath, extraGuard, removalCmd string) string {
	guard := fmt.Sprintf(`[ "$(readlink -f -- "$entry")" = %s ]`, shSingleQuote(realPath))
	if strings.TrimSpace(extraGuard) != "" {
		guard += " && " + extraGuard
	}
	return fmt.Sprintf(
		"entry=%s && %s && %s && { { [ ! -e \"$entry\" ] && [ ! -L \"$entry\" ]; } || { echo 'Executable still exists after uninstall' >&2; exit 1; }; }",
		shSingleQuote(entryPath),
		guard,
		removalCmd,
	)
}

// VerifyAgentUninstallPlan 在后台卸载或终端卸载执行前统一重算安装归属与卸载计划，阻断预览后的归属/路径/命令漂移。
func VerifyAgentUninstallPlan(ctx context.Context, ag DiscoveredAgent, confirmed AgentUninstallPlan, allAgents []DiscoveredAgent) (AgentUninstallPlan, error) {
	if confirmed.Kind == "custom" {
		return confirmed, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fresh := InspectAgentUninstall(ctx, ag, allAgents)
	var matched *AgentUninstallPlan
	for i := range fresh.Installations {
		loc := fresh.Installations[i]
		if loc.Plan != nil && loc.Plan.SameTarget(confirmed) {
			if confirmed.DesktopRegistryKey != "" && loc.Plan.DesktopRegistryKey != confirmed.DesktopRegistryKey {
				continue
			}
			matched = loc.Plan
			break
		}
	}
	if matched == nil || !matched.EqualForConfirmation(confirmed) {
		return AgentUninstallPlan{}, errors.New("installation changed since uninstall preview; refresh and confirm again")
	}
	return *matched, nil
}

// IsUninstallPlanTargetGone 检查给定卸载计划对应的真实程序/扩展/注册表项是否已经移除（不依赖配置文件是否保留）。
func IsUninstallPlanTargetGone(ctx context.Context, plan AgentUninstallPlan) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	ok, err := verifyUninstallPlanRemoved(ctx, plan)
	return err == nil && ok
}

// ExecuteAgentUninstall 执行经用户确认的卸载计划（先重算核验防漂移，再执行卸载与严格移除核验，最后按需清理显式勾选的专属配置）。
func ExecuteAgentUninstall(ctx context.Context, ag DiscoveredAgent, confirmed AgentUninstallPlan, opts UninstallExecOptions) AgentUninstallResult {
	start := time.Now()
	res := AgentUninstallResult{}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 180 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	emit := func(line string) {
		if opts.OnOutput != nil && strings.TrimSpace(line) != "" {
			opts.OnOutput(line)
		}
	}

	// 自定义配置仅从 AgentDeck 纳管列表中移除（调用方负责更新 config.toml）
	if confirmed.Kind == "custom" {
		res.Success = true
		res.VerifiedRemoved = true
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res
	}

	activePlan := confirmed
	if !opts.SkipReverifyPlan {
		verifiedPlan, verr := VerifyAgentUninstallPlan(runCtx, ag, confirmed, opts.AllAgents)
		if verr != nil {
			res.Error = verr.Error()
			res.ElapsedMs = time.Since(start).Milliseconds()
			return res
		}
		activePlan = verifiedPlan
	}

	var outBuf bytes.Buffer
	appendOut := func(line string) {
		if outBuf.Len() > 0 {
			outBuf.WriteByte('\n')
		}
		outBuf.WriteString(line)
		emit(line)
	}

	var execErr error
	switch {
	case activePlan.EnvKind == envscan.KindWSL:
		execErr = executeWSLUninstallPlan(runCtx, activePlan, appendOut)
	case activePlan.Native:
		appendOut("Removing verified native installation files...")
		execErr = removeNativeInstallFiles(activePlan.Path, activePlan.RealPath, activePlan.NativeRemovalPaths, !opts.DisableRecycleBin)
		if execErr == nil {
			execErr = verifyPathRemoved(activePlan.Path)
		}
	default:
		execErr = executeLocalUninstallPlan(runCtx, activePlan, appendOut)
	}

	res.Output = strings.TrimSpace(outBuf.String())
	if execErr != nil {
		res.Error = execErr.Error()
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res
	}

	// 严格验证目标已真实移除：verified == false 或 verifyErr != nil 均视为未完成，绝不继续删除配置或误报成功
	verified, verifyErr := verifyUninstallPlanRemoved(runCtx, activePlan)
	res.VerifiedRemoved = verified
	if verifyErr != nil || !verified {
		if verifyErr != nil {
			res.Error = verifyErr.Error()
		} else {
			res.Error = "target installation is still present after uninstall; skipped optional config cleanup"
		}
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res
	}

	// 可选清理显式勾选的专属配置文件/目录（卸载后复查同 Agent 剩余副本 + fail-closed 拦截重扫失败 + 兄弟共享硬锁 + 强制快照备份 + 回收站/WSL Trash）
	if len(opts.CleanupPaths) > 0 {
		var remainingLocs []AgentInstallLocation
		var rescanErr error
		if !opts.SkipReverifyPlan || inspectLocationsOverrideHook != nil {
			us, _ := UninstallSpecForAgent(ag.Spec.ID)
			remainingLocs, rescanErr = inspectLocationsForUninstall(runCtx, ag, us)
		}
		if rescanErr != nil {
			// Fail-closed：重扫剩余副本失败时绝不放行配置清理，防止另一副本正在使用的配置被误删
			res.SkippedPaths = append(res.SkippedPaths, opts.CleanupPaths...)
			appendOut("Config cleanup skipped: failed to verify remaining installations: " + rescanErr.Error())
			res.Output = strings.TrimSpace(outBuf.String())
		} else {
			cleanRes := ExecuteAgentCleanupTargetsWithLocations(ag, opts.AllAgents, remainingLocs, "", opts.CleanupPaths, opts.SnapDir, opts.MaxSnaps, !opts.DisableRecycleBin)
			res.BackupPaths = cleanRes.BackupPaths
			res.CleanedPaths = cleanRes.CleanedPaths
			res.SkippedPaths = cleanRes.SkippedPaths
			if cleanRes.Error != "" {
				appendOut("Config cleanup note: " + cleanRes.Error)
				res.Output = strings.TrimSpace(outBuf.String())
			}
		}
	}

	InvalidateDiscoveryCaches()
	res.Success = true
	res.ElapsedMs = time.Since(start).Milliseconds()
	return res
}

// FormatUninstallPlanForShell 将结构化卸载计划精准格式化为指定 Shell 族的可执行命令，杜绝 PowerShell 语法错误与 CMD 变量注入。
func FormatUninstallPlanForShell(plan AgentUninstallPlan, shellFamily string) string {
	fam := strings.ToLower(strings.TrimSpace(shellFamily))
	if plan.EnvKind == envscan.KindWSL {
		if strings.TrimSpace(plan.ShellScript) != "" {
			return strings.TrimSpace(plan.ShellScript)
		}
		return strings.TrimSpace(plan.Command)
	}
	steps := plan.EffectiveSteps()
	if len(steps) == 0 {
		return strings.TrimSpace(plan.Command)
	}

	switch fam {
	case "cmd":
		parts := make([]string, 0, len(steps))
		for _, st := range steps {
			parts = append(parts, formatWinCmdInteractiveStep(st))
		}
		return strings.Join(parts, " && ")
	case "bash", "zsh", "sh", "gitbash":
		parts := make([]string, 0, len(steps))
		for _, st := range steps {
			parts = append(parts, formatPOSIXStep(st))
		}
		return strings.Join(parts, " && ")
	default:
		// Windows 默认 PowerShell 5.1 / pwsh 兼容语法：使用 & '...' 单引号原样传参，多步用 ; if ($LASTEXITCODE -eq 0) { ... } 串联
		return formatPowerShellSteps(steps)
	}
}

func quotePowerShellLiteral(v string) string {
	return "'" + strings.ReplaceAll(v, "'", "''") + "'"
}

func formatPowerShellStep(st UninstallCommandStep) string {
	exe := strings.TrimSpace(st.Executable)
	var b strings.Builder
	// 带路径或空格或特殊字符时统一使用 PowerShell 调用运算符 & '...'
	b.WriteString("& ")
	b.WriteString(quotePowerShellLiteral(exe))
	for _, a := range st.Args {
		b.WriteByte(' ')
		b.WriteString(quotePowerShellLiteral(a))
	}
	return b.String()
}

func formatPowerShellSteps(steps []UninstallCommandStep) string {
	if len(steps) == 0 {
		return ""
	}
	if len(steps) == 1 {
		return formatPowerShellStep(steps[0])
	}
	// 兼容 Windows PowerShell 5.1（不支持 &&）与 PowerShell 7+
	var b strings.Builder
	b.WriteString(formatPowerShellStep(steps[0]))
	for i := 1; i < len(steps); i++ {
		b.WriteString("; if ($LASTEXITCODE -eq 0) { ")
		b.WriteString(formatPowerShellStep(steps[i]))
		b.WriteString(" }")
	}
	return b.String()
}

func formatPOSIXStep(st UninstallCommandStep) string {
	exe := strings.ReplaceAll(strings.TrimSpace(st.Executable), `\`, "/")
	parts := make([]string, 0, 1+len(st.Args))
	parts = append(parts, shSingleQuote(exe))
	for _, a := range st.Args {
		parts = append(parts, shSingleQuote(a))
	}
	return strings.Join(parts, " ")
}

func quoteWinCmdInteractiveArg(v string) string {
	if v == "" {
		return `""`
	}
	// 在交互式 CMD 中，双引号内 %VAR% 仍会被展开；将 % 拆到引号外并用 ^% 转义可防止变量替换
	if strings.ContainsRune(v, '%') {
		segs := strings.Split(v, "%")
		for i, seg := range segs {
			segs[i] = `"` + strings.ReplaceAll(seg, `"`, `""`) + `"`
		}
		return strings.Join(segs, "^%")
	}
	if !strings.ContainsAny(v, " \t&()^|<>\"!") {
		return v
	}
	return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
}

func formatWinCmdInteractiveStep(st UninstallCommandStep) string {
	parts := make([]string, 0, 1+len(st.Args))
	exe := strings.TrimSpace(st.Executable)
	low := strings.ToLower(exe)
	if strings.HasSuffix(low, ".cmd") || strings.HasSuffix(low, ".bat") {
		parts = append(parts, "call", quoteWinCmdInteractiveArg(exe))
	} else {
		parts = append(parts, quoteWinCmdInteractiveArg(exe))
	}
	for _, a := range st.Args {
		parts = append(parts, quoteWinCmdInteractiveArg(a))
	}
	return strings.Join(parts, " ")
}

// formatStepDisplayCommand 生成简洁可读的预览命令（若路径含空格/特殊字符则带 PowerShell 安全引用）。
func formatStepDisplayCommand(steps []UninstallCommandStep) string {
	if len(steps) == 0 {
		return ""
	}
	parts := make([]string, 0, len(steps))
	for _, st := range steps {
		var segs []string
		exe := strings.TrimSpace(st.Executable)
		if strings.ContainsAny(exe, " \t&()^|<>\"'%!") {
			segs = append(segs, "& "+quotePowerShellLiteral(exe))
		} else {
			segs = append(segs, exe)
		}
		for _, a := range st.Args {
			if strings.ContainsAny(a, " \t&()^|<>\"'%!") {
				segs = append(segs, quotePowerShellLiteral(a))
			} else {
				segs = append(segs, a)
			}
		}
		parts = append(parts, strings.Join(segs, " "))
	}
	return strings.Join(parts, " && ")
}

// --- 路径与参数辅助 ---

func evalSymlinksOrClean(p string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" {
		return "", errors.New("empty path")
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return clean, err
	}
	return stripWindowsVerbatimPrefix(filepath.Clean(resolved)), nil
}

func stripWindowsVerbatimPrefix(p string) string {
	if strings.HasPrefix(p, `\\?\UNC\`) || strings.HasPrefix(p, `\\?\unc\`) {
		return `\\` + p[8:]
	}
	if strings.HasPrefix(p, `\\?\`) {
		return p[4:]
	}
	return p
}

func pathStartsWithDir(candidate, dir string, caseInsensitive bool) bool {
	c := filepath.Clean(strings.TrimSpace(candidate))
	d := filepath.Clean(strings.TrimSpace(dir))
	if c == "" || d == "" {
		return false
	}
	if caseInsensitive {
		c = strings.ToLower(c)
		d = strings.ToLower(d)
	}
	if c == d {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(d, sep) {
		d += sep
	}
	return strings.HasPrefix(c, d)
}

func isSafeCommandToken(tok string) bool {
	if tok == "" {
		return false
	}
	return !strings.ContainsAny(tok, " \t\r\n;&|`$(){}[]'\"\\/")
}

func quoteWinBatchArg(v string) string {
	if v == "" {
		return `""`
	}
	// 在批处理文件中，% 必须转义为 %% 防止环境变量展开
	escaped := strings.ReplaceAll(v, "%", "%%")
	if !strings.ContainsAny(escaped, " \t&()^|<>\"%!") {
		return escaped
	}
	return `"` + strings.ReplaceAll(escaped, `"`, `""`) + `"`
}

func hostIsWindows() bool {
	return runtime.GOOS == "windows"
}
