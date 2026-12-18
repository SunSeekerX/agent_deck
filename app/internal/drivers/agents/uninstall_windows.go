//go:build windows

package registry

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/winelev"
	"agent_deck/internal/kit/winfs"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

// OpUninstallVerifiedAgent 是经 L0 kit/winelev 注册的白名单提权操作：
// 仅接受结构化 AgentID + 已核验注册表键或 Scoop 全局包名，由提权子进程自行重读注册表并在 KILL_ON_JOB_CLOSE Job 内受控执行。
const OpUninstallVerifiedAgent = "agents.uninstall_verified"

type elevatedAgentUninstallReq struct {
	AgentID        string `json:"agentId"`
	RegistryKey    string `json:"registryKey,omitempty"`
	ScoopGlobalPkg string `json:"scoopGlobalPkg,omitempty"`
}

func init() {
	winelev.RegisterHandler(OpUninstallVerifiedAgent, handleElevatedAgentUninstall)
}

func recycleFileBestEffort(path string) error {
	return winfs.MoveToRecycleBin(path)
}

func inspectAgentInstallLocations(ctx context.Context, ag DiscoveredAgent, us contract.UninstallSpec) ([]AgentInstallLocation, error) {
	if ag.Env.Kind == envscan.KindWSL {
		return inspectWSLAgentInstallLocations(ctx, ag, us)
	}
	if strings.EqualFold(strings.TrimSpace(ag.Spec.Category), "Extension") {
		locs, err := inspectWindowsExtensionLocations(ag, us)
		if len(specCLICommands(ag.Spec)) > 0 {
			cliLocs := inspectWindowsCLILocations(ag, us)
			locs = append(locs, cliLocs...)
		}
		return locs, err
	}
	if isDesktopOrIDECategory(ag.Spec.Category) {
		return inspectWindowsDesktopLocations(ag, us), nil
	}
	return inspectWindowsCLILocations(ag, us), nil
}

// --- Windows CLI 多处安装枚举与归属校验 ---

func windowsCLISearchDirs(env envscan.Environment) []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		norm := strings.ToLower(strings.ReplaceAll(clean, "/", `\`))
		if strings.HasSuffix(strings.TrimRight(norm, `\`), `\microsoft\windowsapps`) {
			return
		}
		if seen[norm] {
			return
		}
		seen[norm] = true
		dirs = append(dirs, clean)
	}

	// 1. 优先保留当前进程 PATH 顺序以精确判定 PATH 默认命中项
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		add(entry)
	}

	// 2. 官方原生安装器与常见包管理器目录（即使 GUI 进程继承了旧 PATH 也能发现）
	add(env.JoinHome(".local", "bin"))
	add(env.JoinHome(".grok", "bin"))
	add(env.JoinHome(".opencode", "bin"))
	add(env.JoinHome(".minimax-code"))
	add(env.JoinHome(".gemini", "antigravity-cli", "bin"))
	add(env.JoinHome(".bun", "bin"))
	add(env.JoinHome(".cargo", "bin"))
	add(env.JoinHome("scoop", "shims"))
	add(env.JoinHome("go", "bin"))

	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		add(filepath.Join(appData, "npm"))
		nvmDir := filepath.Join(appData, "nvm")
		add(nvmDir)
		if entries, err := os.ReadDir(nvmDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					add(filepath.Join(nvmDir, e.Name()))
				}
			}
		}
	}
	if nvmHome := strings.TrimSpace(os.Getenv("NVM_HOME")); nvmHome != "" {
		add(nvmHome)
		if entries, err := os.ReadDir(nvmHome); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					add(filepath.Join(nvmHome, e.Name()))
				}
			}
		}
	}
	add(os.Getenv("NVM_SYMLINK"))
	add(os.Getenv("PNPM_HOME"))
	if volta := strings.TrimSpace(os.Getenv("VOLTA_HOME")); volta != "" {
		add(filepath.Join(volta, "bin"))
	}
	if scoop := strings.TrimSpace(os.Getenv("SCOOP")); scoop != "" {
		add(filepath.Join(scoop, "shims"))
	}
	if scoopGlobal := strings.TrimSpace(os.Getenv("SCOOP_GLOBAL")); scoopGlobal != "" {
		add(filepath.Join(scoopGlobal, "shims"))
	}
	if progData := strings.TrimSpace(os.Getenv("ProgramData")); progData != "" {
		add(filepath.Join(progData, "scoop", "shims"))
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		add(filepath.Join(localApp, "pnpm"))
		add(filepath.Join(localApp, "Volta", "bin"))
		add(filepath.Join(localApp, "Yarn", "bin"))
		add(filepath.Join(localApp, "Kiro-Cli"))
		add(filepath.Join(localApp, "cursor-agent"))
		add(filepath.Join(localApp, "Programs", "OpenAI", "Codex", "bin"))
		add(filepath.Join(localApp, "omp"))
		add(filepath.Join(localApp, "agy", "bin"))
		add(filepath.Join(localApp, "Microsoft", "WinGet", "Links"))
	}
	if grokBin := strings.TrimSpace(os.Getenv("GROK_BIN_DIR")); grokBin != "" {
		add(grokBin)
	}
	if ocDir := strings.TrimSpace(os.Getenv("OPENCODE_INSTALL_DIR")); ocDir != "" {
		add(ocDir)
	}
	if mcodeDir := strings.TrimSpace(os.Getenv("MCODE_INSTALL_DIR")); mcodeDir != "" {
		add(mcodeDir)
	}
	return dirs
}

func preferredWindowsCLIExts() []string {
	pathext := strings.ToLower(os.Getenv("PATHEXT"))
	cmdPos := strings.Index(pathext, ".cmd")
	exePos := strings.Index(pathext, ".exe")
	if cmdPos >= 0 && (exePos < 0 || cmdPos < exePos) {
		return []string{".cmd", ".exe", ".bat", ".ps1", ""}
	}
	return []string{".exe", ".cmd", ".bat", ".ps1", ""}
}

func inspectWindowsCLILocations(ag DiscoveredAgent, us contract.UninstallSpec) []AgentInstallLocation {
	cmds := specCLICommands(ag.Spec)
	if len(cmds) == 0 && strings.TrimSpace(ag.CLIPath) == "" {
		return nil
	}
	searchDirs := windowsCLISearchDirs(ag.Env)
	exts := preferredWindowsCLIExts()

	// 计算 PATH 默认命中项
	defaultPath := ""
	for _, cmd := range cmds {
		if p, err := exec.LookPath(cmd); err == nil && isRegularFile(p) && !isLikelyDesktopPath(p) {
			defaultPath = cleanComparePath(filepath.Clean(p))
			break
		}
	}

	type rawCandidate struct {
		path string
		real string
	}
	var rawList []rawCandidate
	seenDirCmd := map[string]bool{}
	seenExact := map[string]bool{}

	addCandidate := func(p string) {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" || !isRegularFile(clean) {
			return
		}
		if strings.HasSuffix(strings.ToLower(clean), ".exe") && isLikelyDesktopPath(clean) {
			return
		}
		key := cleanComparePath(clean)
		if seenExact[key] {
			return
		}
		// 同一目录下同名扩展变体（如 codex.cmd 与 codex.ps1 / codex 无后缀 shim）按 PATHEXT 优先级合并为一个安装入口
		baseNoExt := strings.ToLower(strings.TrimSuffix(filepath.Base(clean), filepath.Ext(clean)))
		dirCmdKey := strings.ToLower(filepath.Dir(clean)) + "\x00" + baseNoExt
		if seenDirCmd[dirCmdKey] {
			return
		}
		seenExact[key] = true
		seenDirCmd[dirCmdKey] = true

		real, err := evalSymlinksOrClean(clean)
		if err != nil || real == "" {
			real = clean
		}
		rawList = append(rawList, rawCandidate{path: clean, real: real})
	}

	if strings.TrimSpace(ag.CLIPath) != "" {
		addCandidate(ag.CLIPath)
	}
	for _, dir := range searchDirs {
		for _, cmd := range cmds {
			for _, ext := range exts {
				addCandidate(filepath.Join(dir, cmd+ext))
			}
		}
	}

	if len(rawList) == 0 {
		return nil
	}

	// 检查是否存在 Grok 原生 + npm 双装且 updater 走 npm 的冲突场景
	hasGrokNative := strings.EqualFold(ag.Spec.ID, "grokbuild") && func() bool {
		for _, r := range rawList {
			if isKnownNativeInstall("grok", r.real) {
				return true
			}
		}
		return false
	}()
	grokNPMConflict := hasGrokNative && grokUpdaterUsesNPM(ag.Env)

	locs := make([]AgentInstallLocation, 0, len(rawList))
	defaultDisplayPath := ""
	for _, item := range rawList {
		plan, ch, srcLabel, reason := buildWindowsCLIUninstallPlan(ag, us, item.path, item.real, searchDirs, cmds)
		isDef := defaultPath != "" && cleanComparePath(item.path) == defaultPath
		if isDef && defaultDisplayPath == "" {
			defaultDisplayPath = item.path
		}
		reinstalledByUpdater := false
		if grokNPMConflict && (plan == nil || !plan.Native) {
			norm := strings.ToLower(strings.ReplaceAll(item.real, `\`, "/"))
			if strings.Contains(norm, "/node_modules/") || ch == "npm" {
				reinstalledByUpdater = true
			}
		}
		locs = append(locs, AgentInstallLocation{
			ID:                   "cli:" + cleanComparePath(item.path),
			Kind:                 "cli",
			Channel:              ch,
			SourceLabel:          srcLabel,
			Path:                 item.path,
			RealPath:             item.real,
			IsDefault:            isDef,
			ReinstalledByUpdater: reinstalledByUpdater,
			UnavailableReason:    reason,
			Plan:                 plan,
		})
	}

	// 将 PATH 默认命中项置顶，其余安装标注被遮蔽路径
	for i := range locs {
		if locs[i].IsDefault && i > 0 {
			picked := locs[i]
			copy(locs[1:i+1], locs[0:i])
			locs[0] = picked
			break
		}
	}
	if defaultDisplayPath != "" && len(locs) > 1 {
		for i := range locs {
			if !locs[i].IsDefault {
				locs[i].ShadowedByPath = defaultDisplayPath
			}
		}
	}
	return locs
}

func findWindowsNPMExecutable(launcherPath string) string {
	dir := filepath.Dir(strings.TrimSpace(launcherPath))
	for _, name := range []string{"npm.cmd", "npm.exe"} {
		cand := filepath.Join(dir, name)
		if isRegularFile(cand) {
			return stripWindowsVerbatimPrefix(filepath.Clean(cand))
		}
	}
	return findWindowsToolExe("npm.cmd", "npm.exe", "npm")
}

func findWindowsToolExe(names ...string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil && isRegularFile(p) {
			return stripWindowsVerbatimPrefix(filepath.Clean(p))
		}
	}
	return ""
}

func buildWindowsCLIUninstallPlan(
	ag DiscoveredAgent,
	us contract.UninstallSpec,
	launcherPath string,
	realPath string,
	searchDirs []string,
	cmds []string,
) (plan *AgentUninstallPlan, channel string, sourceLabel string, reason string) {
	wrapPreSvcSteps := func(mainStep UninstallCommandStep) []UninstallCommandStep {
		if len(us.PreUninstallSvcArgs) == 0 {
			return []UninstallCommandStep{mainStep}
		}
		return []UninstallCommandStep{
			{
				Executable: launcherPath,
				Args:       append([]string(nil), us.PreUninstallSvcArgs...),
			},
			mainStep,
		}
	}

	// 1. WinGet
	if wid, ok := verifyWingetInstall(us, launcherPath, realPath); ok {
		steps := []UninstallCommandStep{{
			Executable: "winget.exe",
			Args:       []string{"uninstall", "--id", wid, "--exact", "--accept-source-agreements"},
		}}
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "winget",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          "winget uninstall --id " + wid + " --exact",
			Executable:       steps[0].Executable,
			Args:             steps[0].Args,
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
		}, "winget", "WinGet (" + wid + ")", ""
	}

	// 2. Scoop（严格区分用户级与 --global 全局安装，全局安装需管理员提权）
	if pkg, isGlobal, ok := verifyScoopInstall(us, launcherPath, realPath); ok {
		scoopExe := firstNonEmptyStr(findWindowsToolExe("scoop.cmd", "scoop.ps1", "scoop"), "scoop")
		args := []string{"uninstall", pkg}
		disp := "scoop uninstall " + pkg
		srcLbl := "Scoop (" + pkg + ")"
		scoopGlobalPkg := ""
		if isGlobal {
			args = append(args, "--global")
			disp += " --global"
			srcLbl = "Scoop Global (" + pkg + ")"
			scoopGlobalPkg = pkg
		}
		steps := []UninstallCommandStep{{
			Executable: scoopExe,
			Args:       args,
		}}
		return &AgentUninstallPlan{
			AgentID:            ag.Spec.ID,
			EnvID:              ag.Env.ID,
			EnvKind:            ag.Env.Kind,
			Kind:               "cli",
			Channel:            "scoop",
			Path:               launcherPath,
			RealPath:           realPath,
			Command:            disp,
			Executable:         scoopExe,
			Args:               args,
			Steps:              steps,
			RequiresElevation:  isGlobal,
			ScoopGlobalPackage: scoopGlobalPkg,
			CanRunSilent:       true,
			CanRunInTerminal:   true,
		}, "scoop", srcLbl, ""
	}

	// 3. 官方自卸载（如 Hermes：`hermes uninstall --yes`，不带 --full 保留配置与记忆）
	if len(us.SelfUninstallArgs) > 0 {
		steps := []UninstallCommandStep{{
			Executable: launcherPath,
			Args:       append([]string(nil), us.SelfUninstallArgs...),
		}}
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "hermes",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          formatStepDisplayCommand(steps),
			Executable:       steps[0].Executable,
			Args:             steps[0].Args,
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
			Notes:            []string{"hermes_windows_hint"},
		}, "hermes", ag.Spec.Name + " Uninstaller", ""
	}

	// 4. npm 全局安装（校验 package.json + shim 归属，锚定 --prefix，使用结构化 Steps 杜绝 CMD %VAR% 二次展开）
	if pkg, prefix, ok := verifyNPMPrefixForLayout(us.NPMPackages, launcherPath, realPath, true); ok {
		npmExe := findWindowsNPMExecutable(launcherPath)
		if npmExe == "" {
			return nil, "npm", "npm (" + pkg + ")", "npm executable not found on PATH; run npm uninstall manually"
		}
		steps := wrapPreSvcSteps(UninstallCommandStep{
			Executable: npmExe,
			Args:       []string{"uninstall", "-g", "--prefix", prefix, pkg},
		})
		var notes []string
		if len(us.PreUninstallSvcArgs) > 0 {
			notes = append(notes, "openclaw_service_hint")
		}
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "npm",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          formatStepDisplayCommand(steps),
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
			Notes:            notes,
		}, "npm", "npm (" + pkg + ")", ""
	}

	// 5. pnpm 全局安装
	if pkg, ok := verifyPNPMGlobalPackage(us.PNPMPackages, launcherPath, realPath, true); ok {
		pnpmExe := firstNonEmptyStr(findWindowsToolExe("pnpm.cmd", "pnpm.exe", "pnpm"), "pnpm")
		steps := wrapPreSvcSteps(UninstallCommandStep{
			Executable: pnpmExe,
			Args:       []string{"remove", "-g", pkg},
		})
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "pnpm",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          formatStepDisplayCommand(steps),
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
		}, "pnpm", "pnpm (" + pkg + ")", ""
	}

	// 6. Bun 全局安装
	if pkg, ok := verifyBunGlobalPackage(us.BunPackages, launcherPath, realPath, ag.Env.HomeDir, true); ok {
		bunExe := firstNonEmptyStr(findWindowsToolExe("bun.exe", "bun"), "bun")
		steps := wrapPreSvcSteps(UninstallCommandStep{
			Executable: bunExe,
			Args:       []string{"remove", "-g", pkg},
		})
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "bun",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          formatStepDisplayCommand(steps),
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
		}, "bun", "Bun (" + pkg + ")", ""
	}

	// 7. uv tool / pipx
	if pkg, ok := verifyUVToolInstall(us, launcherPath, realPath, ag.Env.HomeDir); ok {
		uvExe := firstNonEmptyStr(findWindowsToolExe("uv.exe", "uv"), "uv.exe")
		steps := []UninstallCommandStep{{
			Executable: uvExe,
			Args:       []string{"tool", "uninstall", pkg},
		}}
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "uv",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          "uv tool uninstall " + pkg,
			Executable:       uvExe,
			Args:             steps[0].Args,
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
		}, "uv", "uv tool (" + pkg + ")", ""
	}
	if pkg, ok := verifyPipxInstall(us, launcherPath, realPath, ag.Env.HomeDir); ok {
		pipxExe := firstNonEmptyStr(findWindowsToolExe("pipx.exe", "pipx.cmd", "pipx"), "pipx")
		steps := []UninstallCommandStep{{
			Executable: pipxExe,
			Args:       []string{"uninstall", pkg},
		}}
		return &AgentUninstallPlan{
			AgentID:          ag.Spec.ID,
			EnvID:            ag.Env.ID,
			EnvKind:          ag.Env.Kind,
			Kind:             "cli",
			Channel:          "pipx",
			Path:             launcherPath,
			RealPath:         realPath,
			Command:          "pipx uninstall " + pkg,
			Executable:       pipxExe,
			Args:             steps[0].Args,
			Steps:            steps,
			CanRunSilent:     true,
			CanRunInTerminal: true,
		}, "pipx", "pipx (" + pkg + ")", ""
	}

	// 8. 官方原生二进制安装器（校验 PE 魔数与官方目录布局，仅删除验证过的文件清单）
	if us.NativeLayoutKind != "" && isKnownNativeInstall(us.NativeLayoutKind, realPath) {
		removals := collectNativeRemovalPaths(us.NativeLayoutKind, launcherPath, realPath, searchDirs, cmds)
		return &AgentUninstallPlan{
			AgentID:            ag.Spec.ID,
			EnvID:              ag.Env.ID,
			EnvKind:            ag.Env.Kind,
			Kind:               "cli",
			Channel:            "native",
			Path:               launcherPath,
			RealPath:           realPath,
			Command:            formatNativeRemovalPreview(removals, true),
			Native:             true,
			NativeRemovalPaths: removals,
			CanRunSilent:       true,
			CanRunInTerminal:   false,
			Notes:              []string{"native_preserve_config"},
		}, "native", "Native Binary", ""
	}

	return nil, "unknown", "Unverified Location", fmt.Sprintf("Cannot verify installer ownership for %s; use manual uninstall commands below", launcherPath)
}

// --- Windows IDE 扩展插件探测与卸载 ---

func resolveHostIDECLI(host ideHostSpec, appSnap *installedDesktopSnapshot) string {
	for _, name := range host.cliNames {
		if p, err := exec.LookPath(name); err == nil && isRegularFile(p) {
			return stripWindowsVerbatimPrefix(filepath.Clean(p))
		}
	}
	if exe, _ := probeDesktopAppExe(host.desktopID, nil, appSnap); exe != "" {
		cand := filepath.Join(filepath.Dir(exe), host.binRelPath)
		if isRegularFile(cand) {
			return filepath.Clean(cand)
		}
	}
	return ""
}

func inspectWindowsExtensionLocations(ag DiscoveredAgent, us contract.UninstallSpec) ([]AgentInstallLocation, error) {
	if len(us.VSCodeExtensionIDs) == 0 {
		return nil, nil
	}
	appSnap := snapshotInstalledDesktopApps()
	var locations []AgentInstallLocation
	var problems []error
	for _, host := range desktopIDEHosts {
		root := ag.Env.JoinHome(strings.Split(host.extDirRel, "/")...)
		data := ag.Env.JoinAppData(host.userDataRel)
		if data == "" && ag.Env.HomeDir != "" {
			data = ag.Env.JoinHome("AppData", "Roaming", host.userDataRel)
		}
		found, err := inspectIDEExtensionLocations(ag, host.id, host.label, root, data, resolveHostIDECLI(host, appSnap), us.VSCodeExtensionIDs)
		locations = append(locations, found...)
		if err != nil {
			problems = append(problems, err)
		}
	}
	return locations, errors.Join(problems...)
}

// --- Windows 桌面软件 / IDE 注册表（多副本枚举 + 真实路径归属 + MSI /I->/X 规范化）与 MSIX 零子进程探测 ---

type desktopUninstallRegMatch struct {
	rootName      string
	subKeyName    string
	subKeyPath    string
	displayName   string
	version       string
	iconExePath   string
	installLoc    string
	uninstExePath string
	uninstallStr  string
	quietUninst   string
	isMSI         bool
	requiresElev  bool
	matchPriority int
}

var msiProductGUIDRe = regexp.MustCompile(`\{[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\}`)

// normalizeWindowsDesktopUninstallCommand 规范化桌面程序卸载命令：
// 对 MSI 包强制将维护/安装标志 /I 转为正式卸载标志 /X（补齐 /qn /norestart），防止误进维护向导。
func normalizeWindowsDesktopUninstallCommand(uninstStr, quietStr, subKeyName string, isMSI bool) (exe string, args []string, displayCmd string) {
	preferred := strings.TrimSpace(quietStr)
	if preferred == "" {
		preferred = strings.TrimSpace(uninstStr)
	}
	if preferred == "" && !isMSI {
		return "", nil, ""
	}
	rawExe, rawArgs := splitWindowsCommandLine(preferred)
	msiDetected := isMSI || strings.EqualFold(filepath.Base(rawExe), "msiexec.exe") || strings.EqualFold(filepath.Base(rawExe), "msiexec")
	if msiDetected {
		guid := extractMSIGUID(quietStr, uninstStr, subKeyName)
		if guid != "" {
			normArgs := []string{"/x", guid, "/qn", "/norestart"}
			return "msiexec.exe", normArgs, "msiexec.exe /x " + guid + " /qn /norestart"
		}
		if rawExe == "" {
			rawExe = "msiexec.exe"
		}
		fixedArgs := make([]string, 0, len(rawArgs)+2)
		hasQuiet := false
		for _, a := range rawArgs {
			low := strings.ToLower(strings.TrimSpace(a))
			switch {
			case low == "/i" || low == "-i":
				fixedArgs = append(fixedArgs, "/x")
			case strings.HasPrefix(low, "/i{") || strings.HasPrefix(low, "-i{"):
				fixedArgs = append(fixedArgs, "/x"+a[2:])
			default:
				if low == "/qn" || low == "/quiet" || low == "/qb" || strings.HasPrefix(low, "/q") {
					hasQuiet = true
				}
				fixedArgs = append(fixedArgs, a)
			}
		}
		if !hasQuiet {
			fixedArgs = append(fixedArgs, "/qn", "/norestart")
		}
		return "msiexec.exe", fixedArgs, "msiexec.exe " + strings.Join(fixedArgs, " ")
	}
	if rawExe == "" {
		return "", nil, ""
	}
	disp := formatStepDisplayCommand([]UninstallCommandStep{{Executable: rawExe, Args: rawArgs}})
	return rawExe, rawArgs, disp
}

func extractMSIGUID(candidates ...string) string {
	for _, s := range candidates {
		if m := msiProductGUIDRe.FindString(s); m != "" {
			return m
		}
	}
	return ""
}

func desktopRegEntryOwnPath(m desktopUninstallRegMatch) string {
	if strings.TrimSpace(m.iconExePath) != "" {
		return filepath.Clean(m.iconExePath)
	}
	if strings.TrimSpace(m.installLoc) != "" {
		return filepath.Clean(m.installLoc)
	}
	if strings.TrimSpace(m.uninstExePath) != "" && !strings.EqualFold(filepath.Base(m.uninstExePath), "msiexec.exe") {
		return filepath.Dir(filepath.Clean(m.uninstExePath))
	}
	return m.rootName + `\` + m.subKeyPath
}

// desktopRegEntryOwnsExe 严格判断已发现的 ag.AppExePath 是否真实属于该注册表卸载项，避免便携版与安装版张冠李戴。
func desktopRegEntryOwnsExe(m desktopUninstallRegMatch, appExePath string) bool {
	cleanExe := filepath.Clean(strings.TrimSpace(appExePath))
	if cleanExe == "" || cleanExe == "." {
		return false
	}
	if strings.TrimSpace(m.iconExePath) != "" && strings.EqualFold(filepath.Clean(m.iconExePath), cleanExe) {
		return true
	}
	if strings.TrimSpace(m.installLoc) != "" && pathStartsWithDir(cleanExe, m.installLoc, true) {
		return true
	}
	if strings.TrimSpace(m.uninstExePath) != "" && !strings.EqualFold(filepath.Base(m.uninstExePath), "msiexec.exe") {
		uninstDir := filepath.Dir(filepath.Clean(m.uninstExePath))
		if uninstDir != "" && uninstDir != "." && pathStartsWithDir(cleanExe, uninstDir, true) {
			return true
		}
	}
	return false
}

func inspectWindowsDesktopLocations(ag DiscoveredAgent, us contract.UninstallSpec) []AgentInstallLocation {
	var locs []AgentInstallLocation
	matchedDiscoveredExe := false

	// 1. MSIX / Microsoft Store 应用（如 Codex Desktop / Store 版 Claude Desktop）
	normExe := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ag.AppExePath), `\`, "/"))
	isWindowsAppsExe := strings.Contains(normExe, "/microsoft/windowsapps/")
	if isWindowsAppsExe || len(us.MSStoreIDs) > 0 {
		if pkgFullName, dispName := findMatchingMSIXPackage(ag.Spec.ID, us); pkgFullName != "" {
			locPath := pkgFullName
			if isWindowsAppsExe && strings.TrimSpace(ag.AppExePath) != "" {
				locPath = ag.AppExePath
				matchedDiscoveredExe = true
			}
			psArgs := []string{"-NoProfile", "-NonInteractive", "-Command", fmt.Sprintf("Remove-AppxPackage -Package '%s'", strings.ReplaceAll(pkgFullName, "'", "''"))}
			steps := []UninstallCommandStep{{
				Executable: "powershell.exe",
				Args:       psArgs,
			}}
			locs = append(locs, AgentInstallLocation{
				ID:          "msix:" + pkgFullName,
				Kind:        "desktop",
				Channel:     "desktop_msix",
				SourceLabel: "Microsoft Store (MSIX)",
				Path:        locPath,
				Version:     ag.AppVersion,
				IsDefault:   true,
				Plan: &AgentUninstallPlan{
					AgentID:             ag.Spec.ID,
					EnvID:               ag.Env.ID,
					EnvKind:             ag.Env.Kind,
					Kind:                "desktop",
					Channel:             "desktop_msix",
					Path:                locPath,
					Command:             fmt.Sprintf(`powershell.exe -NoProfile -NonInteractive -Command "Remove-AppxPackage -Package '%s'"`, strings.ReplaceAll(pkgFullName, "'", "''")),
					Executable:          "powershell.exe",
					Args:                psArgs,
					Steps:               steps,
					MSIXPackageFullName: pkgFullName,
					CanRunSilent:        true,
					CanRunInTerminal:    true,
					DesktopAppName:      firstNonEmptyStr(dispName, ag.AppDisplayName, ag.Spec.Name),
				},
			})
		} else if len(us.MSStoreIDs) > 0 && isWindowsAppsExe {
			sid := us.MSStoreIDs[0]
			matchedDiscoveredExe = true
			steps := []UninstallCommandStep{{
				Executable: "winget.exe",
				Args:       []string{"uninstall", "--id", sid, "--source", "msstore"},
			}}
			locs = append(locs, AgentInstallLocation{
				ID:          "msstore:" + sid,
				Kind:        "desktop",
				Channel:     "desktop_msix",
				SourceLabel: "Microsoft Store (WinGet)",
				Path:        ag.AppExePath,
				Version:     ag.AppVersion,
				IsDefault:   true,
				Plan: &AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					Kind:             "desktop",
					Channel:          "desktop_msix",
					Path:             ag.AppExePath,
					Command:          "winget uninstall --id " + sid + " --source msstore",
					Executable:       "winget.exe",
					Args:             steps[0].Args,
					Steps:            steps,
					CanRunSilent:     true,
					CanRunInTerminal: true,
					DesktopAppName:   firstNonEmptyStr(ag.AppDisplayName, ag.Spec.Name),
				},
			})
		}
	}

	// 2. 枚举全部匹配的传统 Windows 卸载注册表项（HKCU / HKLM / WOW6432Node，不丢弃多安装副本，不张冠李戴路径）
	matches := findAllDesktopUninstallRegistryEntries(ag)
	for _, match := range matches {
		exe, args, dispCmd := normalizeWindowsDesktopUninstallCommand(match.uninstallStr, match.quietUninst, match.subKeyName, match.isMSI)
		ownsDiscovered := desktopRegEntryOwnsExe(match, ag.AppExePath)
		locPath := desktopRegEntryOwnPath(match)
		if ownsDiscovered {
			locPath = filepath.Clean(ag.AppExePath)
			matchedDiscoveredExe = true
		}
		srcLabel := firstNonEmptyStr(match.displayName, ag.Spec.Name) + " (" + match.rootName + ")"
		loc := AgentInstallLocation{
			ID:          "reg:" + match.rootName + `\` + match.subKeyPath,
			Kind:        "desktop",
			Channel:     "desktop_reg",
			SourceLabel: srcLabel,
			Path:        locPath,
			Version:     match.version,
			IsDefault:   ownsDiscovered || len(locs) == 0,
		}
		if exe != "" {
			steps := []UninstallCommandStep{{Executable: exe, Args: args}}
			loc.Plan = &AgentUninstallPlan{
				AgentID:            ag.Spec.ID,
				EnvID:              ag.Env.ID,
				EnvKind:            ag.Env.Kind,
				Kind:               "desktop",
				Channel:            "desktop_reg",
				Path:               locPath,
				Command:            dispCmd,
				Executable:         exe,
				Args:               args,
				Steps:              steps,
				RequiresElevation:  match.requiresElev,
				CanRunSilent:       true,
				CanRunInTerminal:   false,
				DesktopAppName:     firstNonEmptyStr(match.displayName, ag.AppDisplayName, ag.Spec.Name),
				DesktopRegistryKey: match.rootName + `\` + match.subKeyPath,
			}
		} else {
			loc.UnavailableReason = "UninstallString missing or invalid; use Software Manager to inspect this installation"
		}
		locs = append(locs, loc)
	}

	// 3. 若已发现的桌面可执行文件仍真实存在且未归属于任何 MSIX 或卸载注册表项（例如便携版与安装版并存），单独列出便携/未注册副本，绝不把已删除的程序当成剩余副本
	if strings.TrimSpace(ag.AppExePath) != "" && !matchedDiscoveredExe {
		cleanExe := filepath.Clean(ag.AppExePath)
		if isRegularFile(cleanExe) {
			loc := AgentInstallLocation{
				ID:          "desktop:" + cleanComparePath(cleanExe),
				Kind:        "desktop",
				Channel:     "desktop",
				SourceLabel: "Portable / Unregistered Desktop App",
				Path:        cleanExe,
				Version:     ag.AppVersion,
				IsDefault:   len(locs) == 0,
			}
			if len(locs) == 0 && len(us.WingetIDs) > 0 && !isLikelyPortableDesktopPath(cleanExe) {
				wid := us.WingetIDs[0]
				steps := []UninstallCommandStep{{
					Executable: "winget.exe",
					Args:       []string{"uninstall", "--id", wid, "--exact", "--accept-source-agreements"},
				}}
				loc.Channel = "winget"
				loc.SourceLabel = "WinGet (" + wid + ")"
				loc.Plan = &AgentUninstallPlan{
					AgentID:          ag.Spec.ID,
					EnvID:            ag.Env.ID,
					EnvKind:          ag.Env.Kind,
					Kind:             "desktop",
					Channel:          "winget",
					Path:             cleanExe,
					Command:          "winget uninstall --id " + wid + " --exact",
					Executable:       "winget.exe",
					Args:             steps[0].Args,
					Steps:            steps,
					CanRunSilent:     true,
					CanRunInTerminal: true,
					DesktopAppName:   firstNonEmptyStr(ag.AppDisplayName, ag.Spec.Name),
				}
			} else {
				loc.UnavailableReason = "This executable is not linked to a Windows installer registry entry (likely portable); remove its folder manually or select a registered installation"
			}
			locs = append(locs, loc)
		}
	}

	return locs
}

func isLikelyPortableDesktopPath(exePath string) bool {
	norm := strings.ToLower(strings.ReplaceAll(exePath, `\`, "/"))
	if strings.Contains(norm, "/portable") || strings.Contains(norm, "/green/") || strings.Contains(norm, "/tools/") {
		return true
	}
	return !strings.Contains(norm, "/program files/") &&
		!strings.Contains(norm, "/program files (x86)/") &&
		!strings.Contains(norm, "/appdata/local/programs/") &&
		!strings.Contains(norm, "/appdata/local/")
}

func scoreDesktopRegistryEntry(
	agentID string,
	appExePath string,
	dispName string,
	dispIcon string,
	instLoc string,
	uninstExe string,
) int {
	cand, hasCand := desktopCandidatesByID[strings.ToLower(strings.TrimSpace(agentID))]
	cleanAppExe := ""
	exeDir := ""
	exeBase := ""
	if strings.TrimSpace(appExePath) != "" {
		cleanAppExe = filepath.Clean(appExePath)
		exeDir = strings.ToLower(filepath.Dir(cleanAppExe))
		exeBase = strings.ToLower(filepath.Base(cleanAppExe))
	}
	cleanIcon := cleanRegistryExePath(dispIcon)
	cleanLoc := filepath.Clean(strings.Trim(strings.TrimSpace(instLoc), `"`))
	if cleanLoc == "." {
		cleanLoc = ""
	}

	// 1. 精确路径命中（最高置信度）
	if cleanIcon != "" && cleanAppExe != "" && strings.EqualFold(filepath.Clean(cleanIcon), cleanAppExe) {
		return 100
	}
	if cleanLoc != "" && exeDir != "" && pathStartsWithDir(cleanAppExe, cleanLoc, true) {
		return 90
	}
	if uninstExe != "" && cleanAppExe != "" && !strings.EqualFold(filepath.Base(uninstExe), "msiexec.exe") {
		uninstDir := filepath.Dir(filepath.Clean(uninstExe))
		if uninstDir != "" && uninstDir != "." && pathStartsWithDir(cleanAppExe, uninstDir, true) {
			return 85
		}
	}

	// 2. 名称归属匹配（绝不单凭通用 exeBase 匹配，必须由 DisplayName token 佐证）
	if hasCand {
		lowDisp := strings.ToLower(strings.TrimSpace(dispName))
		if lowDisp != "" {
			for _, tok := range cand.displayTokens {
				if tok == "" {
					continue
				}
				if lowDisp == tok || strings.HasPrefix(lowDisp, tok+" ") || strings.HasPrefix(lowDisp, tok+"(") || strings.Contains(lowDisp, " "+tok+" ") {
					if cleanIcon != "" && exeBase != "" && strings.EqualFold(filepath.Base(cleanIcon), exeBase) {
						return 75
					}
					return 65
				}
			}
		}
	}
	return 0
}

func findAllDesktopUninstallRegistryEntries(ag DiscoveredAgent) []desktopUninstallRegMatch {
	type hiveSpec struct {
		root     winreg.Key
		rootName string
		subPath  string
		elevated bool
	}
	hives := []hiveSpec{
		{winreg.CURRENT_USER, "HKCU", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, false},
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, true},
		{winreg.LOCAL_MACHINE, "HKLM", `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`, true},
	}

	var results []desktopUninstallRegMatch
	seenKeys := map[string]bool{}

	for _, hive := range hives {
		k, err := winreg.OpenKey(hive.root, hive.subPath, winreg.READ)
		if err != nil {
			continue
		}
		names, rerr := k.ReadSubKeyNames(-1)
		if rerr != nil {
			_ = k.Close()
			continue
		}
		for _, subName := range names {
			sk, serr := winreg.OpenKey(k, subName, winreg.READ)
			if serr != nil {
				continue
			}
			dispName, _, _ := sk.GetStringValue("DisplayName")
			dispIcon, _, _ := sk.GetStringValue("DisplayIcon")
			dispVer, _, _ := sk.GetStringValue("DisplayVersion")
			instLoc, _, _ := sk.GetStringValue("InstallLocation")
			uninstStr, _, _ := sk.GetStringValue("UninstallString")
			quietStr, _, _ := sk.GetStringValue("QuietUninstallString")
			winInst, _, _ := sk.GetIntegerValue("WindowsInstaller")
			_ = sk.Close()

			if strings.TrimSpace(uninstStr) == "" && strings.TrimSpace(quietStr) == "" {
				continue
			}
			uninstExe, _ := splitWindowsCommandLine(firstNonEmptyStr(quietStr, uninstStr))
			score := scoreDesktopRegistryEntry(ag.Spec.ID, ag.AppExePath, dispName, dispIcon, instLoc, uninstExe)
			if score < 65 {
				continue
			}
			fullKey := strings.ToLower(hive.rootName + `\` + hive.subPath + `\` + subName)
			if seenKeys[fullKey] {
				continue
			}
			seenKeys[fullKey] = true

			cleanLoc := strings.Trim(strings.TrimSpace(instLoc), `"`)
			results = append(results, desktopUninstallRegMatch{
				rootName:      hive.rootName,
				subKeyName:    subName,
				subKeyPath:    hive.subPath + `\` + subName,
				displayName:   strings.TrimSpace(dispName),
				version:       strings.TrimSpace(dispVer),
				iconExePath:   cleanRegistryExePath(dispIcon),
				installLoc:    cleanLoc,
				uninstExePath: uninstExe,
				uninstallStr:  strings.TrimSpace(uninstStr),
				quietUninst:   strings.TrimSpace(quietStr),
				isMSI:         winInst == 1 || strings.Contains(strings.ToLower(uninstStr), "msiexec") || strings.Contains(strings.ToLower(quietStr), "msiexec"),
				requiresElev:  hive.elevated,
				matchPriority: score,
			})
		}
		_ = k.Close()
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].matchPriority != results[j].matchPriority {
			return results[i].matchPriority > results[j].matchPriority
		}
		return strings.ToLower(results[i].subKeyPath) < strings.ToLower(results[j].subKeyPath)
	})
	return results
}

func findMatchingMSIXPackage(agentID string, _ contract.UninstallSpec) (fullName string, displayName string) {
	var tokens []string
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex_desktop":
		tokens = []string{"openai.codex", "openai.chatgpt"}
	case "claude_desktop":
		tokens = []string{"claude_"}
	default:
		return "", ""
	}
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`, winreg.READ)
	if err != nil {
		return "", ""
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return "", ""
	}
	for _, pkgName := range names {
		low := strings.ToLower(pkgName)
		for _, tok := range tokens {
			if strings.Contains(low, tok) {
				disp := pkgName
				if sk, serr := winreg.OpenKey(k, pkgName, winreg.READ); serr == nil {
					if d, _, derr := sk.GetStringValue("DisplayName"); derr == nil && strings.TrimSpace(d) != "" && !strings.HasPrefix(d, "@{") {
						disp = strings.TrimSpace(d)
					}
					_ = sk.Close()
				}
				return pkgName, disp
			}
		}
	}
	return "", ""
}

func msixPackageExistsWin(pkgFullName string) bool {
	name := strings.TrimSpace(pkgFullName)
	if name == "" {
		return false
	}
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages\`+name, winreg.READ)
	if err != nil {
		return false
	}
	_ = k.Close()
	return true
}

// --- WSL 探测与执行 ---

func inspectWSLAgentInstallLocations(ctx context.Context, ag DiscoveredAgent, us contract.UninstallSpec) ([]AgentInstallLocation, error) {
	distro := strings.TrimSpace(ag.Env.Distro)
	if distro == "" {
		return nil, errors.New("missing WSL distro name")
	}
	cmds := specCLICommands(ag.Spec)
	if len(cmds) == 0 {
		return nil, nil
	}
	runtimePath := ""
	if lookup := buildWSLEnvLookup(ag.Env); lookup != nil {
		runtimePath = lookup("PATH")
	}
	script := buildWSLUninstallProbeScript(cmds, runtimePath)
	user := extractWSLUserFromEnv(ag.Env)
	wslArgs := []string{"-d", distro}
	if user != "" {
		wslArgs = append(wslArgs, "-u", user)
	}
	wslArgs = append(wslArgs, "-e", "/bin/sh", "-s")
	raw, err := runHiddenCmdInJob(ctx, 12*time.Second, script, "wsl.exe", wslArgs...)
	bins := parseWSLUninstallProbeOutput(raw)
	if len(bins) == 0 {
		if err != nil {
			return nil, fmt.Errorf("failed to inspect WSL installations: %w", err)
		}
		return nil, nil
	}

	hasGrokNative := strings.EqualFold(ag.Spec.ID, "grokbuild") && func() bool {
		for _, b := range bins {
			if b.IsELF && matchesNativeInstallLayout("grok", strings.ToLower(b.RealPath)) {
				return true
			}
		}
		return false
	}()
	grokNPMConflict := hasGrokNative && grokUpdaterUsesNPM(ag.Env)

	var locs []AgentInstallLocation
	defaultPath := ""
	for _, b := range bins {
		plan, ch, srcOrReason := buildWSLUninstallPlanForBinary(ag, us, b)
		loc := AgentInstallLocation{
			ID:        "wsl:" + distro + ":" + b.Path,
			Kind:      "cli",
			Channel:   ch,
			Path:      b.Path,
			RealPath:  b.RealPath,
			IsDefault: b.IsDefault,
			Plan:      plan,
		}
		if b.IsDefault && defaultPath == "" {
			defaultPath = b.Path
		}
		if plan != nil {
			loc.SourceLabel = srcOrReason
			if grokNPMConflict && !plan.Native && strings.Contains(strings.ToLower(b.RealPath), "/node_modules/") {
				loc.ReinstalledByUpdater = true
			}
		} else {
			loc.SourceLabel = "WSL Executable"
			loc.UnavailableReason = srcOrReason
		}
		locs = append(locs, loc)
	}
	if defaultPath != "" && len(locs) > 1 {
		for i := range locs {
			if !locs[i].IsDefault {
				locs[i].ShadowedByPath = defaultPath
			}
		}
	}
	return locs, nil
}

func executeWSLUninstallPlan(ctx context.Context, plan AgentUninstallPlan, onLine func(string)) error {
	distro := strings.TrimSpace(plan.WSLDistro)
	if distro == "" || strings.TrimSpace(plan.ShellScript) == "" {
		return errors.New("invalid WSL uninstall plan")
	}
	var scriptBuilder strings.Builder
	scriptBuilder.WriteString(`export PATH="$HOME/.local/bin:$HOME/.bun/bin:$HOME/.local/share/pnpm:$HOME/.npm-global/bin:$HOME/.volta/bin:$HOME/.cargo/bin:/usr/local/bin:$PATH"` + "\n")
	scriptBuilder.WriteString(`if [ -d "$HOME/.nvm/versions/node" ]; then for _nd in "$HOME/.nvm/versions/node"/*/bin; do [ -d "$_nd" ] && PATH="$_nd:$PATH"; done; export PATH; fi` + "\n")
	scriptBuilder.WriteString(plan.ShellScript)
	scriptBuilder.WriteByte('\n')

	wslArgs := []string{"-d", distro}
	if strings.TrimSpace(plan.WSLUser) != "" {
		wslArgs = append(wslArgs, "-u", strings.TrimSpace(plan.WSLUser))
	}
	wslArgs = append(wslArgs, "-e", "/bin/sh", "-s")
	return runStreamingCmdInJobWin(ctx, scriptBuilder.String(), nil, onLine, "wsl.exe", wslArgs...)
}

// --- Windows 结构化本地卸载执行（零 CMD %VAR% 二次展开 + 全进程树等待 + winelev 白名单提权托管） ---

func executeLocalUninstallPlan(ctx context.Context, plan AgentUninstallPlan, onLine func(string)) error {
	steps := plan.EffectiveSteps()
	if len(steps) == 0 {
		return errors.New("empty uninstall command steps")
	}

	if plan.RequiresElevation && !winelev.IsElevated() {
		if onLine != nil {
			onLine("Requesting Windows UAC elevation via supervised helper...")
		}
		return runSupervisedElevatedUninstallWin(ctx, plan, onLine)
	}

	for _, step := range steps {
		if err := runWindowsStepInJobWin(ctx, onLine, step); err != nil {
			return err
		}
	}
	return nil
}

func runSupervisedElevatedUninstallWin(ctx context.Context, plan AgentUninstallPlan, onLine func(string)) error {
	if strings.TrimSpace(plan.DesktopRegistryKey) == "" && strings.TrimSpace(plan.ScoopGlobalPackage) == "" {
		return errors.New("elevated uninstall requires a verified Windows Registry key or Scoop global package")
	}
	payloadBytes, err := json.Marshal(elevatedAgentUninstallReq{
		AgentID:        plan.AgentID,
		RegistryKey:    plan.DesktopRegistryKey,
		ScoopGlobalPkg: plan.ScoopGlobalPackage,
	})
	if err != nil {
		return err
	}
	var timeoutMS int64 = 180_000
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl).Milliseconds(); rem > 5000 {
			timeoutMS = rem
		}
	}
	resp, err := winelev.Execute(ctx, winelev.Request{
		Op:        OpUninstallVerifiedAgent,
		Payload:   payloadBytes,
		TimeoutMS: timeoutMS,
	})
	if err != nil {
		return err
	}
	if len(resp.Payload) > 0 && onLine != nil {
		var out struct {
			Output string `json:"output"`
		}
		if json.Unmarshal(resp.Payload, &out) == nil && strings.TrimSpace(out.Output) != "" {
			for _, line := range strings.Split(out.Output, "\n") {
				if strings.TrimSpace(line) != "" {
					onLine(strings.TrimSpace(line))
				}
			}
		}
	}
	return nil
}

// handleElevatedAgentUninstall 在提权子进程（受 KILL_ON_JOB_CLOSE Job Object 托管）内重读受信任来源并执行卸载。
func handleElevatedAgentUninstall(ctx context.Context, rawPayload json.RawMessage) (json.RawMessage, bool, error) {
	var req elevatedAgentUninstallReq
	if err := json.Unmarshal(rawPayload, &req); err != nil {
		return nil, false, fmt.Errorf("invalid elevated uninstall payload: %w", err)
	}
	agentID := strings.TrimSpace(req.AgentID)
	if _, ok := FindSpec(agentID); !ok {
		return nil, false, fmt.Errorf("unknown agent %q", agentID)
	}
	us, ok := UninstallSpecForAgent(agentID)
	if !ok {
		return nil, false, fmt.Errorf("agent %q has no registered uninstall spec", agentID)
	}

	var outLines []string
	collectLine := func(line string) {
		if len(outLines) < 200 {
			outLines = append(outLines, line)
		}
	}

	if regKey := strings.TrimSpace(req.RegistryKey); regKey != "" {
		exe, args, err := readVerifiedRegistryUninstallCommand(agentID, regKey)
		if err != nil {
			return nil, false, err
		}
		if err := runWindowsStepInJobWin(ctx, collectLine, UninstallCommandStep{Executable: exe, Args: args}); err != nil {
			return nil, false, err
		}
	} else if scoopPkg := strings.TrimSpace(req.ScoopGlobalPkg); scoopPkg != "" {
		allowed := false
		for _, p := range us.ScoopPackages {
			if strings.EqualFold(strings.TrimSpace(p), scoopPkg) {
				allowed = true
				scoopPkg = p
				break
			}
		}
		if !allowed {
			return nil, false, fmt.Errorf("scoop package %q is not registered for agent %q", scoopPkg, agentID)
		}
		scoopExe := firstNonEmptyStr(findWindowsToolExe("scoop.cmd", "scoop.ps1", "scoop"), "scoop")
		if err := runWindowsStepInJobWin(ctx, collectLine, UninstallCommandStep{
			Executable: scoopExe,
			Args:       []string{"uninstall", scoopPkg, "--global"},
		}); err != nil {
			return nil, false, err
		}
	} else {
		return nil, false, errors.New("elevated uninstall request missing verified target")
	}

	respPayload, _ := json.Marshal(struct {
		Output string `json:"output,omitempty"`
	}{Output: strings.Join(outLines, "\n")})
	return respPayload, false, nil
}

func readVerifiedRegistryUninstallCommand(agentID, fullKey string) (exe string, args []string, err error) {
	rootStr, subPath, ok := strings.Cut(strings.TrimSpace(fullKey), `\`)
	if !ok || subPath == "" {
		return "", nil, errors.New("invalid registry key")
	}
	lowSub := strings.ToLower(subPath)
	if !strings.HasPrefix(lowSub, `software\microsoft\windows\currentversion\uninstall\`) &&
		!strings.HasPrefix(lowSub, `software\wow6432node\microsoft\windows\currentversion\uninstall\`) {
		return "", nil, errors.New("registry key outside Windows Uninstall hive")
	}
	var root winreg.Key
	switch strings.ToUpper(rootStr) {
	case "HKCU":
		root = winreg.CURRENT_USER
	case "HKLM":
		root = winreg.LOCAL_MACHINE
	default:
		return "", nil, errors.New("unsupported registry root")
	}
	sk, err := winreg.OpenKey(root, subPath, winreg.READ)
	if err != nil {
		return "", nil, fmt.Errorf("open uninstall registry key: %w", err)
	}
	dispName, _, _ := sk.GetStringValue("DisplayName")
	dispIcon, _, _ := sk.GetStringValue("DisplayIcon")
	instLoc, _, _ := sk.GetStringValue("InstallLocation")
	uninstStr, _, _ := sk.GetStringValue("UninstallString")
	quietStr, _, _ := sk.GetStringValue("QuietUninstallString")
	winInst, _, _ := sk.GetIntegerValue("WindowsInstaller")
	_ = sk.Close()

	uninstExe, _ := splitWindowsCommandLine(firstNonEmptyStr(quietStr, uninstStr))
	if scoreDesktopRegistryEntry(agentID, "", dispName, dispIcon, instLoc, uninstExe) < 65 {
		return "", nil, fmt.Errorf("registry entry %q does not match agent %q", dispName, agentID)
	}
	subKeyName := filepath.Base(subPath)
	isMSI := winInst == 1 || strings.Contains(strings.ToLower(uninstStr), "msiexec") || strings.Contains(strings.ToLower(quietStr), "msiexec")
	exe, args, _ = normalizeWindowsDesktopUninstallCommand(uninstStr, quietStr, subKeyName, isMSI)
	if exe == "" {
		return "", nil, errors.New("uninstall command missing in registry entry")
	}
	return exe, args, nil
}

// runWindowsStepInJobWin 按可执行类型执行单个结构化步骤：
// - 原生 .exe 直走 CreateProcess（零 cmd.exe）；
// - .cmd/.bat 通过子进程私有环境变量传参 + 单趟批处理无 call 调用（杜绝路径中 %TEMP% 等变量展开）；
// - .ps1 直走 powershell.exe -File。
func runWindowsStepInJobWin(ctx context.Context, onLine func(string), step UninstallCommandStep) error {
	exe := strings.TrimSpace(step.Executable)
	if exe == "" {
		return errors.New("empty step executable")
	}
	if strings.ContainsAny(exe, "\r\n") {
		return errors.New("invalid newline in executable path")
	}
	for _, a := range step.Args {
		if strings.ContainsAny(a, "\r\n") {
			return errors.New("invalid newline in uninstall argument")
		}
	}

	resolved := exe
	if !filepath.IsAbs(resolved) {
		if found, err := exec.LookPath(resolved); err == nil && found != "" {
			resolved = found
		}
	}
	lowExt := strings.ToLower(filepath.Ext(resolved))
	switch lowExt {
	case ".cmd", ".bat":
		return runWindowsCmdShimInJobWin(ctx, onLine, resolved, step.Args...)
	case ".ps1":
		psArgs := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", resolved}, step.Args...)
		return runStreamingCmdInJobWin(ctx, "", nil, onLine, "powershell.exe", psArgs...)
	default:
		return runStreamingCmdInJobWin(ctx, "", nil, onLine, resolved, step.Args...)
	}
}

// runWindowsCmdShimInJobWin 通过进程级私有环境变量传递可执行路径与全部参数，
// 在 DisableDelayedExpansion 且不使用 call 的单趟批处理中执行目标 .cmd/.bat，
// 保证路径/参数中的 %VAR%、!VAR!、&、|、^、空格 100% 字面透传、零二次展开。
func runWindowsCmdShimInJobWin(ctx context.Context, onLine func(string), shimPath string, args ...string) error {
	tmpFile, err := os.CreateTemp("", "agentdeck_shim_*.cmd")
	if err != nil {
		return fmt.Errorf("create temp shim wrapper: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	extraEnv := make(map[string]string, len(args)+1)
	extraEnv["AD_UNINST_EXE"] = shimPath
	var line strings.Builder
	line.WriteString(`"%AD_UNINST_EXE%"`)
	for i, a := range args {
		if strings.ContainsRune(a, '"') {
			_ = tmpFile.Close()
			return fmt.Errorf("refusing double quote in cmd shim argument %d", i)
		}
		k := fmt.Sprintf("AD_UNINST_ARG_%d", i)
		extraEnv[k] = a
		line.WriteString(` "%`)
		line.WriteString(k)
		line.WriteString(`%"`)
	}
	body := "@chcp 65001>nul\r\n@setlocal DisableDelayedExpansion\r\n@" + line.String() + "\r\n"
	if _, werr := tmpFile.WriteString(body); werr != nil {
		_ = tmpFile.Close()
		return werr
	}
	_ = tmpFile.Close()

	comSpec := strings.TrimSpace(os.Getenv("ComSpec"))
	if comSpec == "" {
		comSpec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	return runStreamingCmdInJobWin(ctx, "", extraEnv, onLine, comSpec, "/d", "/c", tmpPath)
}

func verifyUninstallPlanRemoved(ctx context.Context, plan AgentUninstallPlan) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	waitUntil := func(attempts int, interval time.Duration, check func() bool) (bool, error) {
		for i := 0; i < attempts; i++ {
			if check() {
				return true, nil
			}
			if i+1 < attempts {
				select {
				case <-ctx.Done():
					return false, ctx.Err()
				case <-time.After(interval):
				}
			}
		}
		return false, nil
	}

	switch plan.Kind {
	case "custom":
		return true, nil
	case "cli":
		if plan.EnvKind == envscan.KindWSL {
			return verifyWSLPathRemoved(ctx, plan)
		}
		if strings.TrimSpace(plan.Path) == "" {
			return false, errors.New("cannot verify CLI removal: empty executable path")
		}
		ok, err := waitUntil(6, 250*time.Millisecond, func() bool {
			return verifyPathRemoved(plan.Path) == nil
		})
		if err != nil {
			return false, err
		}
		if !ok {
			return false, verifyPathRemoved(plan.Path)
		}
		return true, nil
	case "extension":
		extDir := strings.TrimSpace(plan.ExtensionDir)
		if extDir == "" {
			extDir = strings.TrimSpace(plan.Path)
		}
		if extDir == "" {
			return false, errors.New("cannot verify extension removal: empty extension directory")
		}
		ok, err := waitUntil(8, 300*time.Millisecond, func() bool {
			return extensionRemovedFromProfile(plan)
		})
		if err != nil {
			return false, err
		}
		if !ok {
			return false, fmt.Errorf("extension still registered after uninstall: %s", extDir)
		}
		return true, nil
	case "desktop":
		if regKey := strings.TrimSpace(plan.DesktopRegistryKey); regKey != "" {
			ok, err := waitUntil(10, 350*time.Millisecond, func() bool {
				return !registryKeyExistsWin(regKey)
			})
			if err != nil {
				return false, err
			}
			if !ok {
				return false, fmt.Errorf("desktop uninstall registry entry still exists: %s", regKey)
			}
			return true, nil
		}
		if msix := strings.TrimSpace(plan.MSIXPackageFullName); msix != "" {
			ok, err := waitUntil(10, 350*time.Millisecond, func() bool {
				return !msixPackageExistsWin(msix)
			})
			if err != nil {
				return false, err
			}
			if !ok {
				return false, fmt.Errorf("MSIX package still installed: %s", msix)
			}
			return true, nil
		}
		if p := strings.TrimSpace(plan.Path); p != "" {
			ok, err := waitUntil(8, 350*time.Millisecond, func() bool {
				_, serr := os.Lstat(p)
				return errors.Is(serr, os.ErrNotExist)
			})
			if err != nil {
				return false, err
			}
			if !ok {
				return false, fmt.Errorf("desktop installation still exists after uninstall: %s", p)
			}
			return true, nil
		}
		return false, errors.New("cannot verify desktop removal: missing registry key, MSIX package, and target path")
	default:
		return false, fmt.Errorf("cannot verify unknown uninstall plan kind %q", plan.Kind)
	}
}

func verifyWSLPathRemoved(ctx context.Context, plan AgentUninstallPlan) (bool, error) {
	distro := strings.TrimSpace(plan.WSLDistro)
	entry := strings.TrimSpace(plan.Path)
	if distro == "" || entry == "" {
		return false, errors.New("cannot verify WSL removal: missing distro or path")
	}
	checkScript := fmt.Sprintf("[ ! -e %s ] && [ ! -L %s ]\n", shSingleQuote(entry), shSingleQuote(entry))
	wslArgs := []string{"-d", distro}
	if strings.TrimSpace(plan.WSLUser) != "" {
		wslArgs = append(wslArgs, "-u", strings.TrimSpace(plan.WSLUser))
	}
	wslArgs = append(wslArgs, "-e", "/bin/sh", "-s")
	_, err := runHiddenCmdInJob(ctx, 8*time.Second, checkScript, "wsl.exe", wslArgs...)
	if err != nil {
		return false, fmt.Errorf("WSL executable still exists at %s", entry)
	}
	return true, nil
}

func registryKeyExistsWin(fullKey string) bool {
	rootStr, subPath, ok := strings.Cut(strings.TrimSpace(fullKey), `\`)
	if !ok || subPath == "" {
		return false
	}
	var root winreg.Key
	switch strings.ToUpper(rootStr) {
	case "HKCU":
		root = winreg.CURRENT_USER
	case "HKLM":
		root = winreg.LOCAL_MACHINE
	default:
		return false
	}
	k, err := winreg.OpenKey(root, subPath, winreg.READ)
	if err != nil {
		return false
	}
	_ = k.Close()
	return true
}

// --- Windows Job Object 全进程树流式执行器（完整等待 NSIS 等自拷贝子进程树，超时/取消 100% 回收） ---

func jobActiveProcessCountWin(job windows.Handle) (uint32, error) {
	var info struct {
		UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
		PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return info.ActiveProcesses, err
}

func waitUninstallJobTreeEmpty(ctx context.Context, job windows.Handle) error {
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		n, err := jobActiveProcessCountWin(job)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func buildUTF16EnvBlock(extra map[string]string) ([]uint16, error) {
	if len(extra) == 0 {
		return nil, nil
	}
	base := os.Environ()
	merged := make([]string, 0, len(base)+len(extra))
	overrideKeys := make(map[string]bool, len(extra))
	for k := range extra {
		overrideKeys[strings.ToUpper(k)] = true
	}
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && overrideKeys[strings.ToUpper(k)] {
			continue
		}
		merged = append(merged, kv)
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		merged = append(merged, k+"="+extra[k])
	}
	var block []uint16
	for _, kv := range merged {
		if strings.ContainsRune(kv, '\x00') {
			return nil, errors.New("NUL byte in environment variable")
		}
		block = append(block, utf16.Encode([]rune(kv))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return block, nil
}

func runStreamingCmdInJobWin(ctx context.Context, stdinScript string, extraEnv map[string]string, onLine func(string), name string, args ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	appName, cmdLine, err := resolveVersionCommandLine(name, args)
	if err != nil {
		return err
	}
	appNameUTF16, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		return err
	}
	cmdLineUTF16, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return err
	}
	envBlock, err := buildUTF16EnvBlock(extraEnv)
	if err != nil {
		return err
	}

	job, err := createVersionJob()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)

	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		return err
	}
	if err := windows.SetHandleInformation(outW, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return err
	}

	if stdinScript != "" {
		if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return err
		}
		if err := windows.SetHandleInformation(inR, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			_ = windows.CloseHandle(inR)
			_ = windows.CloseHandle(inW)
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return err
		}
	} else {
		nulPath, _ := windows.UTF16PtrFromString("NUL")
		saInherit := windows.SecurityAttributes{
			Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			InheritHandle: 1,
		}
		inR, err = windows.CreateFile(nulPath, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &saInherit, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return err
		}
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(inR)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return err
	}
	defer attrList.Delete()

	inheritHandles := []windows.Handle{inR, outW}
	if err := attrList.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inheritHandles[0]), uintptr(len(inheritHandles))*unsafe.Sizeof(inheritHandles[0])); err != nil {
		_ = windows.CloseHandle(inR)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return err
	}

	var siEx windows.StartupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	siEx.StartupInfo.StdInput = inR
	siEx.StartupInfo.StdOutput = outW
	siEx.StartupInfo.StdErr = outW
	siEx.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	createFlags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.EXTENDED_STARTUPINFO_PRESENT)
	var envPtr *uint16
	if len(envBlock) > 0 {
		createFlags |= windows.CREATE_UNICODE_ENVIRONMENT
		envPtr = &envBlock[0]
	}
	createErr := windows.CreateProcess(appNameUTF16, cmdLineUTF16, nil, nil, true, createFlags, envPtr, nil, &siEx.StartupInfo, &pi)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(inheritHandles)
	runtime.KeepAlive(attrList)
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if createErr != nil {
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return createErr
	}
	defer windows.CloseHandle(pi.Process)

	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return err
	}
	if _, rerr := windows.ResumeThread(pi.Thread); rerr != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return rerr
	}
	_ = windows.CloseHandle(pi.Thread)

	inputDone := make(chan struct{})
	if inW != 0 {
		inFile := os.NewFile(uintptr(inW), "uninst_stdin")
		go func() {
			defer close(inputDone)
			_, _ = io.WriteString(inFile, stdinScript)
			_ = inFile.Close()
		}()
	} else {
		close(inputDone)
	}

	outFile := os.NewFile(uintptr(outR), "uninst_stdout")
	var closeOutOnce sync.Once
	closeOut := func(cancelIO bool) {
		closeOutOnce.Do(func() {
			if cancelIO {
				_ = windows.CancelIoEx(windows.Handle(outFile.Fd()), nil)
			}
			_ = outFile.Close()
		})
	}
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		sc := bufio.NewScanner(outFile)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(strings.TrimSuffix(sc.Text(), "\r"))
			if line != "" && onLine != nil {
				onLine(line)
			}
		}
		closeOut(false)
	}()

	waitRootCh := make(chan error, 1)
	go func() {
		_, werr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		if werr != nil {
			waitRootCh <- werr
			return
		}
		var code uint32
		if gerr := windows.GetExitCodeProcess(pi.Process, &code); gerr != nil {
			waitRootCh <- gerr
			return
		}
		if code == 1602 || code == 1223 {
			waitRootCh <- errors.New("uninstaller cancelled by user")
			return
		}
		if code != 0 && code != 3010 {
			waitRootCh <- fmt.Errorf("uninstaller exited with status %d", code)
			return
		}
		waitRootCh <- nil
	}()

	var runErr error
	select {
	case rootErr := <-waitRootCh:
		if rootErr != nil {
			runErr = rootErr
			_ = windows.TerminateJobObject(job, 1)
			_ = waitVersionJobEmpty(job, 2*time.Second)
		} else {
			// 主进程正常退出后，完整等待 Job Object 内全部后代进程退出（兼容 NSIS 复制到临时目录继续执行等交接模式）
			if treeErr := waitUninstallJobTreeEmpty(ctx, job); treeErr != nil {
				runErr = treeErr
				_ = windows.TerminateJobObject(job, 1)
				_ = waitVersionJobEmpty(job, 3*time.Second)
			}
		}
	case <-ctx.Done():
		runErr = ctx.Err()
		_ = windows.TerminateJobObject(job, 1)
		_ = waitVersionJobEmpty(job, 3*time.Second)
		select {
		case <-waitRootCh:
		case <-time.After(1500 * time.Millisecond):
		}
	}

	select {
	case <-outDone:
	case <-time.After(1200 * time.Millisecond):
		closeOut(true)
		<-outDone
	}
	<-inputDone
	return runErr
}

// --- 命令行解析辅助 ---

func splitWindowsCommandLine(raw string) (exe string, args []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	trimmed = os.ExpandEnv(trimmed)
	var tokens []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		switch {
		case c == '"':
			inQuote = !inQuote
		case (c == ' ' || c == '\t') && !inQuote:
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	if len(tokens) == 0 {
		return "", nil
	}
	// 处理未加引号的带空格 .exe 路径（如 C:\Program Files\App\unins000.exe /S）
	if !strings.HasPrefix(trimmed, `"`) && !isRegularFile(tokens[0]) {
		for end := 2; end <= len(tokens); end++ {
			joined := strings.Join(tokens[:end], " ")
			if strings.HasSuffix(strings.ToLower(joined), ".exe") && isRegularFile(joined) {
				return joined, tokens[end:]
			}
		}
	}
	return tokens[0], tokens[1:]
}
