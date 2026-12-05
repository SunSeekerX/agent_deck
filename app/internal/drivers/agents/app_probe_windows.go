//go:build windows

package registry

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
	"golang.org/x/sys/windows/registry"
)

// installedDesktopSnapshot 在单次 DiscoverAll 期间缓存 Windows 注册表已安装桌面程序路径与版本，避免重复读取注册表
type installedDesktopSnapshot struct {
	byExeName     map[string]string // lowercase exe name (e.g. "cursor.exe") -> full path
	byDisplayHint map[string]string // lowercase display name -> exe path
	verByExeName  map[string]string // lowercase exe name -> DisplayVersion
	verByDisplay  map[string]string // lowercase display name -> DisplayVersion
}

type desktopCandidateSpec struct {
	displayName   string
	exeNames      []string
	knownRelPaths []string // prefixes: LOCALAPPDATA:, PROGRAMFILES:, PROGRAMFILESX86:, APPDATA:
	displayTokens []string
	requireGUI    bool
}

var desktopCandidatesByID = map[string]desktopCandidateSpec{
	"claude_desktop": {
		displayName: "Claude Desktop",
		exeNames:    []string{"claude.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:AnthropicClaude\claude.exe`,
			`LOCALAPPDATA:Programs\claude-desktop\Claude.exe`,
			`LOCALAPPDATA:Microsoft\WindowsApps\claude.exe`,
		},
		displayTokens: []string{"claude"},
		requireGUI:    true,
	},
	"cursor": {
		displayName: "Cursor",
		exeNames:    []string{"cursor.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\cursor\Cursor.exe`,
			`PROGRAMFILES:cursor\Cursor.exe`,
		},
		displayTokens: []string{"cursor"},
		requireGUI:    true,
	},
	"kiro": {
		displayName: "Kiro",
		exeNames:    []string{"kiro.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Kiro\Kiro.exe`,
			`PROGRAMFILES:Kiro\Kiro.exe`,
		},
		displayTokens: []string{"kiro"},
		requireGUI:    true,
	},
	"antigravity": {
		displayName: "Antigravity",
		exeNames:    []string{"antigravity.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Antigravity\Antigravity.exe`,
			`PROGRAMFILES:Antigravity\Antigravity.exe`,
		},
		displayTokens: []string{"antigravity"},
		requireGUI:    true,
	},
	"windsurf": {
		displayName: "Windsurf",
		exeNames:    []string{"windsurf.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Windsurf\Windsurf.exe`,
			`PROGRAMFILES:Windsurf\Windsurf.exe`,
		},
		displayTokens: []string{"windsurf"},
		requireGUI:    true,
	},
	"zed": {
		displayName: "Zed",
		exeNames:    []string{"zed.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Zed\Zed.exe`,
			`LOCALAPPDATA:Zed\Zed.exe`,
			`PROGRAMFILES:Zed\Zed.exe`,
		},
		displayTokens: []string{"zed"},
		requireGUI:    true,
	},
	"workbuddy": {
		displayName: "WorkBuddy",
		exeNames:    []string{"workbuddy.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\WorkBuddy\WorkBuddy.exe`,
			`LOCALAPPDATA:WorkBuddy\WorkBuddy.exe`,
			`PROGRAMFILES:WorkBuddy\WorkBuddy.exe`,
		},
		displayTokens: []string{"workbuddy"},
		requireGUI:    true,
	},
	"zcode": {
		displayName: "ZCode",
		exeNames:    []string{"zcode.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\ZCode\ZCode.exe`,
			`PROGRAMFILES:ZCode\ZCode.exe`,
		},
		displayTokens: []string{"zcode"},
		requireGUI:    true,
	},
	"opencode": {
		displayName: "OpenCode",
		exeNames:    []string{"opencode.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\OpenCode\OpenCode.exe`,
			`LOCALAPPDATA:OpenCode\OpenCode.exe`,
			`PROGRAMFILES:OpenCode\OpenCode.exe`,
		},
		displayTokens: []string{"opencode"},
		requireGUI:    true,
	},
	"goose": {
		displayName: "Goose",
		exeNames:    []string{"goose.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Goose\Goose.exe`,
			`PROGRAMFILES:Goose\Goose.exe`,
		},
		displayTokens: []string{"goose"},
		requireGUI:    true,
	},
	"codex": {
		displayName: "ChatGPT / Codex Desktop",
		exeNames:    []string{"chatgpt.exe", "codex.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Microsoft\WindowsApps\chatgpt-desktop.exe`,
			`LOCALAPPDATA:Programs\Codex\Codex.exe`,
			`PROGRAMFILES:Codex\Codex.exe`,
		},
		displayTokens: []string{"codex", "chatgpt"},
		requireGUI:    true,
	},
	"openclaw": {
		displayName: "OpenClaw",
		exeNames:    []string{"openclaw.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\OpenClaw\OpenClaw.exe`,
			`PROGRAMFILES:OpenClaw\OpenClaw.exe`,
		},
		displayTokens: []string{"openclaw"},
		requireGUI:    true,
	},
	// 扩展插件常用宿主 IDE
	"host_vscode": {
		displayName: "VS Code",
		exeNames:    []string{"code.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Microsoft VS Code\Code.exe`,
			`PROGRAMFILES:Microsoft VS Code\Code.exe`,
			`PROGRAMFILESX86:Microsoft VS Code\Code.exe`,
		},
		displayTokens: []string{"visual studio code"},
		requireGUI:    true,
	},
	"host_vscode_insiders": {
		displayName: "VS Code Insiders",
		exeNames:    []string{"code - insiders.exe"},
		knownRelPaths: []string{
			`LOCALAPPDATA:Programs\Microsoft VS Code Insiders\Code - Insiders.exe`,
			`PROGRAMFILES:Microsoft VS Code Insiders\Code - Insiders.exe`,
		},
		displayTokens: []string{"visual studio code insiders"},
		requireGUI:    true,
	},
}

func snapshotInstalledDesktopApps() *installedDesktopSnapshot {
	snap := &installedDesktopSnapshot{
		byExeName:     make(map[string]string, 64),
		byDisplayHint: make(map[string]string, 128),
		verByExeName:  make(map[string]string, 64),
		verByDisplay:  make(map[string]string, 128),
	}
	scanAppPathsRegistry(snap, registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`)
	scanAppPathsRegistry(snap, registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`)
	scanUninstallRegistry(snap, registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`)
	scanUninstallRegistry(snap, registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`)
	scanUninstallRegistry(snap, registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`)
	return snap
}

func scanAppPathsRegistry(snap *installedDesktopSnapshot, root registry.Key, subPath string) {
	k, err := registry.OpenKey(root, subPath, registry.READ)
	if err != nil {
		return
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return
	}
	for _, name := range names {
		sk, serr := registry.OpenKey(k, name, registry.READ)
		if serr != nil {
			continue
		}
		rawVal, _, verr := sk.GetStringValue("")
		_ = sk.Close()
		if verr != nil {
			continue
		}
		exe := cleanRegistryExePath(rawVal)
		if exe == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if _, exists := snap.byExeName[key]; !exists {
			snap.byExeName[key] = exe
		}
		base := strings.ToLower(filepath.Base(exe))
		if _, exists := snap.byExeName[base]; !exists {
			snap.byExeName[base] = exe
		}
	}
}

func scanUninstallRegistry(snap *installedDesktopSnapshot, root registry.Key, subPath string) {
	k, err := registry.OpenKey(root, subPath, registry.READ)
	if err != nil {
		return
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return
	}
	for _, name := range names {
		sk, serr := registry.OpenKey(k, name, registry.READ)
		if serr != nil {
			continue
		}
		dispName, _, _ := sk.GetStringValue("DisplayName")
		dispIcon, _, _ := sk.GetStringValue("DisplayIcon")
		dispVer, _, _ := sk.GetStringValue("DisplayVersion")
		instLoc, _, _ := sk.GetStringValue("InstallLocation")
		_ = sk.Close()
		dispVer = strings.TrimSpace(dispVer)

		exe := cleanRegistryExePath(dispIcon)
		if exe != "" {
			base := strings.ToLower(filepath.Base(exe))
			if strings.HasSuffix(base, ".exe") && !strings.Contains(base, "unins") && !strings.Contains(base, "update") {
				if _, exists := snap.byExeName[base]; !exists {
					snap.byExeName[base] = exe
				}
				if dispVer != "" {
					if _, exists := snap.verByExeName[base]; !exists {
						snap.verByExeName[base] = dispVer
					}
				}
				if dn := strings.ToLower(strings.TrimSpace(dispName)); dn != "" {
					if _, exists := snap.byDisplayHint[dn]; !exists {
						snap.byDisplayHint[dn] = exe
					}
					if dispVer != "" {
						if _, exists := snap.verByDisplay[dn]; !exists {
							snap.verByDisplay[dn] = dispVer
						}
					}
				}
			}
		} else if dn := strings.ToLower(strings.TrimSpace(dispName)); dn != "" && strings.TrimSpace(instLoc) != "" {
			if _, exists := snap.byDisplayHint[dn]; !exists {
				snap.byDisplayHint[dn] = strings.TrimSpace(strings.Trim(instLoc, `"`))
			}
			if dispVer != "" {
				if _, exists := snap.verByDisplay[dn]; !exists {
					snap.verByDisplay[dn] = dispVer
				}
			}
		}
	}
}

func cleanRegistryExePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		if end := strings.Index(s[1:], `"`); end >= 0 {
			s = s[1 : 1+end]
		}
	}
	if idx := strings.LastIndex(s, ","); idx > 0 && idx > strings.LastIndexAny(s, `\/`) {
		s = s[:idx]
	}
	s = strings.TrimSpace(os.ExpandEnv(s))
	if !strings.HasSuffix(strings.ToLower(s), ".exe") {
		return ""
	}
	return filepath.Clean(s)
}

func expandKnownEnvPath(spec string) string {
	prefix, rest, ok := strings.Cut(spec, ":")
	if !ok {
		return ""
	}
	var base string
	switch prefix {
	case "LOCALAPPDATA":
		base = strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	case "APPDATA":
		base = strings.TrimSpace(os.Getenv("APPDATA"))
	case "PROGRAMFILES":
		base = strings.TrimSpace(os.Getenv("ProgramFiles"))
	case "PROGRAMFILESX86":
		base = strings.TrimSpace(os.Getenv("ProgramFiles(x86)"))
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, rest)
}

func probeDesktopAppExe(candidateID string, runningPIDs []int, snap *installedDesktopSnapshot) (exePath string, displayName string) {
	cand, ok := desktopCandidatesByID[strings.ToLower(strings.TrimSpace(candidateID))]
	if !ok {
		return "", ""
	}
	matchesExe := func(path string) bool {
		if !isRegularOrAppExecAlias(path) {
			return false
		}
		if cand.requireGUI && !isLikelyDesktopPath(path) {
			return false
		}
		return true
	}

	// 1. 正在运行的进程路径最准确（可命中 MSIX / WindowsApps / 自定义安装目录）
	for _, pid := range runningPIDs {
		p := queryWinProcessExePath(pid)
		if p == "" {
			continue
		}
		base := strings.ToLower(filepath.Base(p))
		for _, want := range cand.exeNames {
			if base == want && matchesExe(p) {
				return p, cand.displayName
			}
		}
	}

	// 2. 官方默认安装路径直查
	for _, rel := range cand.knownRelPaths {
		if p := expandKnownEnvPath(rel); p != "" && matchesExe(p) {
			return p, cand.displayName
		}
	}

	// 3. 注册表 App Paths 与 Uninstall 快照
	if snap != nil {
		for _, want := range cand.exeNames {
			if p, ok := snap.byExeName[want]; ok && matchesExe(p) {
				return p, cand.displayName
			}
		}
		for dn, val := range snap.byDisplayHint {
			matched := false
			for _, tok := range cand.displayTokens {
				if tok != "" && strings.Contains(dn, tok) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			if strings.HasSuffix(strings.ToLower(val), ".exe") {
				if matchesExe(val) {
					return val, cand.displayName
				}
			} else if val != "" {
				for _, want := range cand.exeNames {
					p := filepath.Join(val, want)
					if matchesExe(p) {
						return p, cand.displayName
					}
				}
			}
		}
	}
	return "", ""
}

func probeExtensionHostIDE(primaryPath string, procSnap map[string][]int, appSnap *installedDesktopSnapshot) (string, string) {
	norm := strings.ToLower(strings.ReplaceAll(primaryPath, `\`, "/"))
	order := []string{"host_vscode", "host_vscode_insiders", "cursor", "windsurf", "kiro", "antigravity"}
	switch {
	case strings.Contains(norm, "/cursor/"):
		order = []string{"cursor", "host_vscode", "host_vscode_insiders"}
	case strings.Contains(norm, "/code - insiders/"):
		order = []string{"host_vscode_insiders", "host_vscode", "cursor"}
	case strings.Contains(norm, "/windsurf/"):
		order = []string{"windsurf", "host_vscode", "cursor"}
	case strings.Contains(norm, "/kiro/"):
		order = []string{"kiro", "host_vscode", "cursor"}
	case strings.Contains(norm, "/antigravity/"):
		order = []string{"antigravity", "host_vscode", "cursor"}
	}
	for _, hostID := range order {
		cand := desktopCandidatesByID[hostID]
		var pids []int
		if procSnap != nil {
			pids = matchRunningPIDs(procSnap, cand.exeNames)
		}
		if exe, disp := probeDesktopAppExe(hostID, pids, appSnap); exe != "" {
			return exe, disp
		}
	}
	return "", ""
}

func probeHostWindowsCLI(spec AgentSpec, env envscan.Environment) string {
	cmd := strings.TrimSpace(spec.CLICommand)
	if cmd == "" {
		return ""
	}
	isAcceptableCLI := func(p string) bool {
		if !isRegularFile(p) {
			return false
		}
		// 杜绝把 Claude Desktop GUI 可执行文件误判为 Claude Code CLI
		if strings.EqualFold(spec.ID, "claude") && isLikelyDesktopPath(p) {
			return false
		}
		// 对于可能同时提供桌面版的 Agent（opencode/goose/codex/zcode/openclaw），若命中的是独立桌面 GUI .exe，不算作 CLI
		if strings.HasSuffix(strings.ToLower(p), ".exe") {
			if _, hasDeskCand := desktopCandidatesByID[strings.ToLower(spec.ID)]; hasDeskCand && isLikelyDesktopPath(p) {
				return false
			}
		}
		return true
	}

	if p, err := exec.LookPath(cmd); err == nil && isAcceptableCLI(p) {
		return filepath.Clean(p)
	}

	userBinDirs := []string{
		env.JoinHome(".local", "bin"),
		env.JoinHome(".bun", "bin"),
		env.JoinHome(".cargo", "bin"),
		env.JoinHome("scoop", "shims"),
		env.JoinHome("go", "bin"),
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		userBinDirs = append(userBinDirs, filepath.Join(appData, "npm"))
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		userBinDirs = append(userBinDirs, filepath.Join(localApp, "pnpm"))
	}
	exts := []string{".exe", ".cmd", ".bat", ".ps1", ""}
	for _, dir := range userBinDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, cmd+ext)
			if isAcceptableCLI(cand) {
				return filepath.Clean(cand)
			}
		}
	}
	return ""
}

func probeAgentInstallRuntime(
	env envscan.Environment,
	spec AgentSpec,
	files []DiscoveredFile,
	primaryPath string,
	runningPIDs []int,
	isHostEnv bool,
	procSnap map[string][]int,
	appSnap *installedDesktopSnapshot,
) installProbeResult {
	var res installProbeResult
	isExt := strings.EqualFold(strings.TrimSpace(spec.Category), "Extension")

	if isHostEnv {
		if isExt {
			res.AppExePath, res.AppDisplayName = probeExtensionHostIDE(primaryPath, procSnap, appSnap)
			res.HasDesktopApp = res.AppExePath != ""
		} else {
			res.AppExePath, res.AppDisplayName = probeDesktopAppExe(spec.ID, runningPIDs, appSnap)
			res.HasDesktopApp = res.AppExePath != ""
			if res.HasDesktopApp {
				res.AppVersion = probeDesktopAppVersion(spec.ID, res.AppExePath, appSnap)
			}
		}

		if cliPath := probeHostWindowsCLI(spec, env); cliPath != "" {
			// 纯编辑器唤起命令（如 cursor.cmd / zed.exe）在桌面 IDE 已安装且无独立 CLI 配置时不视为独立 CLI 形态
			if editorLauncherOnlyAgents[strings.ToLower(spec.ID)] && res.HasDesktopApp && !hasExistingFileRole(files, "cli_config") {
				res.HasCLI = false
			} else {
				res.HasCLI = true
				res.CLIPath = cliPath
			}
		}
	} else if env.Kind == envscan.KindWSL {
		if cliPath := probeWSLCLIPath(env, spec.CLICommand); cliPath != "" {
			res.HasCLI = true
			res.CLIPath = cliPath
		}
	} else if env.Kind == envscan.KindSSH {
		if strings.TrimSpace(spec.CLICommand) != "" {
			res.HasCLI = true
		}
	}

	res.Kind = classifyInstallKind(spec, res.HasDesktopApp, res.HasCLI)
	return res
}

// probeDesktopAppVersion 零子进程探测已安装桌面/IDE 客户端版本（优先 Electron resources/app/package.json，再查 Windows 卸载注册表 DisplayVersion）
func probeDesktopAppVersion(candidateID, exePath string, snap *installedDesktopSnapshot) string {
	// 1. Electron / VS Code 衍生 IDE（Cursor / Kiro / Antigravity / Windsurf / Claude Desktop）直接在目录内读取 package.json / product.json
	if dir := filepath.Dir(strings.TrimSpace(exePath)); dir != "" && dir != "." {
		for _, rel := range []string{
			filepath.Join("resources", "app", "package.json"),
			filepath.Join("resources", "app", "product.json"),
		} {
			if v := readJSONVersionField(filepath.Join(dir, rel)); v != "" {
				return v
			}
		}
	}
	// 2. 卸载注册表 DisplayVersion 缓存
	if snap != nil {
		if base := strings.ToLower(filepath.Base(strings.TrimSpace(exePath))); base != "" {
			if v := strings.TrimSpace(snap.verByExeName[base]); v != "" {
				return v
			}
		}
		if cand, ok := desktopCandidatesByID[strings.ToLower(strings.TrimSpace(candidateID))]; ok {
			for _, exeName := range cand.exeNames {
				if v := strings.TrimSpace(snap.verByExeName[exeName]); v != "" {
					return v
				}
			}
			for dn, v := range snap.verByDisplay {
				if strings.TrimSpace(v) == "" {
					continue
				}
				for _, tok := range cand.displayTokens {
					if tok != "" && strings.Contains(dn, tok) {
						return strings.TrimSpace(v)
					}
				}
			}
		}
	}
	return ""
}

func readJSONVersionField(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return ""
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		return strings.TrimSpace(doc.Version)
	}
	return ""
}

// RefreshAgentDesktopVersion 在用户完成桌面端/IDE 更新后按需重新读取最新已装版本号（零子进程）
func RefreshAgentDesktopVersion(ag *DiscoveredAgent) {
	if ag == nil || !ag.HasDesktopApp || ag.Env.Kind != envscan.KindWindows {
		return
	}
	snap := snapshotInstalledDesktopApps()
	if v := probeDesktopAppVersion(ag.Spec.ID, ag.AppExePath, snap); v != "" {
		ag.AppVersion = v
	}
}

// isRegularOrAppExecAlias 识别常规可执行文件与 Windows MSIX AppExecutionAlias（位于 LocalAppData\Microsoft\WindowsApps 的重解析点）
func isRegularOrAppExecAlias(p string) bool {
	if isRegularFile(p) {
		return true
	}
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	low := strings.ToLower(strings.ReplaceAll(trimmed, `\`, "/"))
	if !strings.Contains(low, "/microsoft/windowsapps/") {
		return false
	}
	info, err := os.Lstat(trimmed)
	return err == nil && !info.IsDir()
}
