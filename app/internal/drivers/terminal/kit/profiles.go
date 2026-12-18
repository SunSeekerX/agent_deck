package termkit

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

// Profile 描述一个可在内嵌终端或外部 Windows Terminal 中启动的 Shell 环境配置
type Profile struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Source       string   `json:"source"` // wt | wt_fragment | wsl | vs | ssh_config | builtin
	Kind         string   `json:"kind"`   // windows | wsl | unix
	CommandLine  string   `json:"commandLine,omitempty"`
	Program      string   `json:"program"`
	Args         []string `json:"args,omitempty"`
	StartingDir  string   `json:"startingDir,omitempty"`
	Distro       string   `json:"distro,omitempty"`
	User         string   `json:"user,omitempty"`
	OSFamily     string   `json:"osFamily,omitempty"`
	WTGuid       string   `json:"wtGuid,omitempty"`
	WTName       string   `json:"wtName,omitempty"`
	IsDefault    bool     `json:"isDefault,omitempty"`
	Elevate      bool     `json:"elevate,omitempty"`
	TabColor     string   `json:"tabColor,omitempty"`
	OriginSource string   `json:"originSource,omitempty"`
}

// ProfileDiscoveryOptions 控制终端 Profile 自动发现的扩展探测开关
type ProfileDiscoveryOptions struct {
	IncludeWTFragments bool
	IncludeVS          bool
	IncludeOpenSSH     bool
}

// ProfilePatch 描述 WT JSON Fragment 通过 "updates": "{guid}" 对已有 Profile 的字段级覆写补丁
type ProfilePatch struct {
	TargetGUID   string   `json:"targetGuid"`
	Name         string   `json:"name,omitempty"`
	CommandLine  string   `json:"commandLine,omitempty"`
	Program      string   `json:"program,omitempty"`
	Args         []string `json:"args,omitempty"`
	StartingDir  string   `json:"startingDir,omitempty"`
	TabColor     string   `json:"tabColor,omitempty"`
	Elevate      *bool    `json:"elevate,omitempty"`
	Hidden       *bool    `json:"hidden,omitempty"`
	OriginSource string   `json:"originSource,omitempty"`
}

// WTSettingsMeta 保存从 Windows Terminal settings.json 提取的附加元信息
type WTSettingsMeta struct {
	SettingsPath string
	DefaultGUID  string
	DefaultFont  string
	FontSize     float32
	HiddenGUIDs  []string
}

// LaunchSpec 描述可直接传给 mygo/plugins/terminal.New 的最终启动参数
type LaunchSpec struct {
	Command     []string
	Dir         string
	Env         []string
	DisplayDir  string
	ProfileName string
	OSFamily    string
	IsWSL       bool
	Distro      string
	WTProfile   string
}

type wtRawSettings struct {
	DefaultProfile string        `json:"defaultProfile"`
	Profiles       wtRawProfiles `json:"profiles"`
}

type wtRawProfiles struct {
	Defaults wtRawProfileEntry   `json:"defaults"`
	List     []wtRawProfileEntry `json:"list"`
}

type wtRawProfileEntry struct {
	GUID              string     `json:"guid"`
	Name              string     `json:"name"`
	Commandline       string     `json:"commandline"`
	StartingDirectory string     `json:"startingDirectory"`
	Source            string     `json:"source"`
	Hidden            bool       `json:"hidden"`
	Elevate           bool       `json:"elevate"`
	TabColor          string     `json:"tabColor"`
	Updates           string     `json:"updates"`
	Font              *wtRawFont `json:"font"`
}

type wtRawFont struct {
	Face string  `json:"face"`
	Size float32 `json:"size"`
}

// ParseWindowsTerminalSettings 解析 Windows Terminal 的 JSONC settings.json（只读，不修改原文件）
func ParseWindowsTerminalSettings(raw string, lookupEnv func(string) (string, bool)) ([]Profile, WTSettingsMeta, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	trimmed := strings.TrimPrefix(raw, "\uFEFF")
	cleaned := formats.StripJSONCComments(trimmed)
	if strings.TrimSpace(cleaned) == "" {
		return nil, WTSettingsMeta{}, fmt.Errorf("Windows Terminal 配置为空")
	}

	var doc wtRawSettings
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, WTSettingsMeta{}, fmt.Errorf("解析 Windows Terminal settings.json 失败: %w", err)
	}

	meta := WTSettingsMeta{
		DefaultGUID: strings.TrimSpace(doc.DefaultProfile),
	}
	if doc.Profiles.Defaults.Font != nil {
		meta.DefaultFont = strings.TrimSpace(doc.Profiles.Defaults.Font.Face)
		meta.FontSize = doc.Profiles.Defaults.Font.Size
	}

	defaultDir := expandWindowsEnvVars(strings.TrimSpace(doc.Profiles.Defaults.StartingDirectory), lookupEnv)
	defaultElevate := doc.Profiles.Defaults.Elevate
	defaultTabColor := ""
	if c, ok := NormalizeHexColor(doc.Profiles.Defaults.TabColor); ok {
		defaultTabColor = c
	}
	profiles := make([]Profile, 0, len(doc.Profiles.List))

	for i, entry := range doc.Profiles.List {
		if entry.Hidden {
			if g := normalizeWTGuidKey(entry.GUID); g != "" {
				meta.HiddenGUIDs = append(meta.HiddenGUIDs, g)
			}
			continue
		}
		name := strings.TrimSpace(entry.Name)
		cmdline := strings.TrimSpace(entry.Commandline)
		originSource := strings.TrimSpace(entry.Source)
		source := strings.ToLower(originSource)

		// 动态 Profile（如 PowerShell Core / WSL / Azure）可能不写 commandline
		if cmdline == "" {
			cmdline = inferDynamicWTCommandLine(name, source)
		}
		if cmdline == "" {
			continue
		}

		expandedCmd := expandWindowsEnvVars(cmdline, lookupEnv)
		parts := SplitWindowsCommandLine(expandedCmd)
		if len(parts) == 0 {
			continue
		}
		program := strings.TrimSpace(parts[0])
		if program == "" || IsWindowsTerminalAlias(program) {
			continue
		}
		args := parts[1:]

		startDir := expandWindowsEnvVars(strings.TrimSpace(entry.StartingDirectory), lookupEnv)
		if startDir == "" {
			startDir = defaultDir
		}
		if name == "" {
			name = filepath.Base(program)
		}

		isWSL := isWSLProgram(program) || strings.Contains(source, "wsl")
		distro := extractWSLDistroFromArgs(args)
		if isWSL && distro == "" && name != "" && !strings.EqualFold(name, "wsl") {
			distro = name
			if len(args) == 0 {
				args = []string{"-d", distro}
			}
		}

		kind := "windows"
		osFamily := "windows11"
		if isWSL {
			if isInternalWSLDistro(distro) {
				continue
			}
			kind = "wsl"
			osFamily = inferOSFamilyFromName(firstNonEmpty(distro, name))
		}

		guid := strings.TrimSpace(entry.GUID)
		id := "wt:" + strings.ToLower(guid)
		if guid == "" {
			id = fmt.Sprintf("wt:idx-%d-%s", i, strings.ToLower(strings.ReplaceAll(name, " ", "-")))
		}

		tabColor := defaultTabColor
		if c, ok := NormalizeHexColor(entry.TabColor); ok {
			tabColor = c
		}
		elevate := entry.Elevate || defaultElevate

		isDefault := meta.DefaultGUID != "" && guid != "" && strings.EqualFold(guid, meta.DefaultGUID)
		profiles = append(profiles, Profile{
			ID:           id,
			Name:         name,
			Source:       "wt",
			Kind:         kind,
			CommandLine:  expandedCmd,
			Program:      program,
			Args:         args,
			StartingDir:  startDir,
			Distro:       distro,
			OSFamily:     osFamily,
			WTGuid:       guid,
			WTName:       name,
			IsDefault:    isDefault,
			Elevate:      elevate,
			TabColor:     tabColor,
			OriginSource: originSource,
		})
	}
	return deduplicateProfiles(profiles), meta, nil
}

// isInternalWSLDistro 识别 Docker Desktop 等内部托管发行版（非交互开发 Shell，应与 envscan 保持一致过滤）。
func isInternalWSLDistro(distro string) bool {
	d := strings.ToLower(strings.TrimSpace(distro))
	return d != "" && strings.HasPrefix(d, "docker-desktop")
}

// deduplicateProfiles 去除指向同一 WSL 发行版的重复条目（优先保留 IsDefault 与带显式命令行的条目）
func deduplicateProfiles(in []Profile) []Profile {
	seenDistro := map[string]int{}
	seenGenericWSL := false
	out := make([]Profile, 0, len(in))
	for _, p := range in {
		if p.Kind == "wsl" {
			key := strings.ToLower(strings.TrimSpace(p.Distro))
			if key == "" {
				if seenGenericWSL {
					continue
				}
				seenGenericWSL = true
			} else {
				if prevIdx, exists := seenDistro[key]; exists {
					if p.IsDefault && !out[prevIdx].IsDefault {
						out[prevIdx] = p
					}
					continue
				}
				seenDistro[key] = len(out)
			}
		}
		out = append(out, p)
	}
	return out
}

// MergeWTFragmentProfiles 将 Windows Terminal Fragment 新增条目与 updates 补丁合并到基础配置列表：
// 1. 跳过 GUID / ID 已存在或已在 settings.json 中显式 hidden 的 Fragment 条目；
// 2. 跳过指向同一 WSL 发行版（如 Canonical Store 条目与 Microsoft.WSL Fragment 共存）的重复条目；
// 3. 应用 updates 补丁并再次执行 WSL 发行版去重。
func MergeWTFragmentProfiles(base []Profile, hiddenGUIDs []string, fragProfiles []Profile, fragPatches map[string]ProfilePatch) []Profile {
	out := append([]Profile(nil), base...)
	if len(fragProfiles) > 0 {
		existingGuids := map[string]bool{}
		existingIDs := map[string]bool{}
		existingDistros := map[string]bool{}
		for _, g := range hiddenGUIDs {
			if norm := normalizeWTGuidKey(g); norm != "" {
				existingGuids[norm] = true
			}
		}
		for _, p := range out {
			if g := normalizeWTGuidKey(p.WTGuid); g != "" {
				existingGuids[g] = true
			}
			existingIDs[strings.ToLower(p.ID)] = true
			if p.Kind == "wsl" {
				if key := strings.ToLower(strings.TrimSpace(p.Distro)); key != "" {
					existingDistros[key] = true
				}
			}
		}
		for _, fp := range fragProfiles {
			g := normalizeWTGuidKey(fp.WTGuid)
			if (g != "" && existingGuids[g]) || existingIDs[strings.ToLower(fp.ID)] {
				continue
			}
			if fp.Kind == "wsl" {
				if isInternalWSLDistro(fp.Distro) {
					continue
				}
				if key := strings.ToLower(strings.TrimSpace(fp.Distro)); key != "" && existingDistros[key] {
					continue
				}
			}
			out = append(out, fp)
			if g != "" {
				existingGuids[g] = true
			}
			existingIDs[strings.ToLower(fp.ID)] = true
			if fp.Kind == "wsl" {
				if key := strings.ToLower(strings.TrimSpace(fp.Distro)); key != "" {
					existingDistros[key] = true
				}
			}
		}
	}
	if len(fragPatches) > 0 {
		out = ApplyProfilePatches(out, fragPatches)
	}
	return deduplicateProfiles(out)
}

// inferDynamicWTCommandLine 为 Windows Terminal 自动生成的动态 Profile 补全真实启动命令
func inferDynamicWTCommandLine(name, source string) string {
	lowerName := strings.ToLower(strings.TrimSpace(name))
	switch {
	case source == "windows.terminal.powershellcore":
		return "pwsh.exe"
	case strings.Contains(source, "wsl"):
		if name != "" && !strings.EqualFold(name, "wsl") {
			return fmt.Sprintf(`wsl.exe -d "%s"`, name)
		}
		return "wsl.exe"
	case source == "windows.terminal.azure" || source == "windows.terminal.visualstudio":
		return "" // Azure Cloud Shell 与动态 VS DevShell 需要专属环境脚本，无显式命令行时跳过
	case strings.Contains(lowerName, "powershell") && strings.Contains(lowerName, "7"):
		return "pwsh.exe"
	case strings.Contains(lowerName, "powershell"):
		return "powershell.exe"
	case strings.Contains(lowerName, "command prompt") || strings.Contains(lowerName, "cmd") || strings.Contains(name, "命令提示符"):
		return "cmd.exe"
	case strings.Contains(lowerName, "git bash"):
		return "bash.exe --login -i"
	case strings.Contains(lowerName, "ubuntu") || strings.Contains(lowerName, "debian") || strings.Contains(lowerName, "arch") || strings.Contains(lowerName, "kali") || strings.Contains(lowerName, "fedora"):
		return fmt.Sprintf(`wsl.exe -d "%s"`, name)
	default:
		return ""
	}
}

// IsWindowsTerminalAlias 判断程序路径是否指向 wt / wt.exe 自身（严禁在 ConPTY 内嵌套拉起 WT 宿主）
func IsWindowsTerminalAlias(program string) bool {
	p := strings.TrimSpace(program)
	p = strings.Trim(p, `"'`)
	if p == "" {
		return false
	}
	base := p
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	return strings.EqualFold(base, "wt") || strings.EqualFold(base, "wt.exe")
}

// expandWindowsEnvVars 展开字符串中的 %VAR% 环境变量（保留未定义或未闭合的占位符）
func expandWindowsEnvVars(s string, lookup func(string) (string, bool)) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	rest := s
	for {
		start := strings.IndexByte(rest, '%')
		if start < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:start])
		after := rest[start+1:]
		end := strings.IndexByte(after, '%')
		if end < 0 {
			out.WriteString(rest[start:])
			break
		}
		name := after[:end]
		if name != "" {
			if val, ok := lookup(name); ok {
				out.WriteString(val)
				rest = after[end+1:]
				continue
			}
		}
		out.WriteByte('%')
		out.WriteString(name)
		out.WriteByte('%')
		rest = after[end+1:]
	}
	return out.String()
}

// SplitWindowsCommandLine 按 Windows 命令行规则拆解带引号程序与参数，保留路径中的空格与反斜杠；
// 同时兼容 Windows Terminal 中常见“无引号但含空格的完整可执行路径”（如 C:\Program Files\Git\bin\bash.exe -i -l）。
func SplitWindowsCommandLine(cmdline string) []string {
	trimmed := strings.TrimSpace(cmdline)
	if trimmed == "" {
		return nil
	}
	if prog, rest, ok := splitUnquotedExecutablePrefix(trimmed); ok {
		out := []string{prog}
		if rest != "" {
			out = append(out, splitWindowsArgsRaw(rest)...)
		}
		return out
	}
	return splitWindowsArgsRaw(trimmed)
}

func splitUnquotedExecutablePrefix(s string) (prog, rest string, ok bool) {
	if s == "" || s[0] == '"' || s[0] == '\'' {
		return "", "", false
	}
	// 仅处理形如 C:\Program Files\...\foo.exe 的含盘符/路径分隔符与空格的无引号前缀
	if !strings.ContainsAny(s, `/\`) || !strings.ContainsAny(s, " \t") {
		return "", "", false
	}
	lower := strings.ToLower(s)
	exts := []string{".exe", ".cmd", ".bat", ".com"}
	bestIdx := -1
	bestExtLen := 0
	for _, ext := range exts {
		offset := 0
		for {
			idx := strings.Index(lower[offset:], ext)
			if idx < 0 {
				break
			}
			pos := offset + idx
			end := pos + len(ext)
			if end == len(s) || s[end] == ' ' || s[end] == '\t' {
				if bestIdx < 0 || pos < bestIdx {
					bestIdx = pos
					bestExtLen = len(ext)
				}
				break
			}
			offset = end
		}
	}
	if bestIdx <= 0 {
		return "", "", false
	}
	end := bestIdx + bestExtLen
	prog = strings.TrimSpace(s[:end])
	if !strings.ContainsAny(prog, " \t") {
		return "", "", false
	}
	rest = strings.TrimSpace(s[end:])
	return prog, rest, true
}

func splitWindowsArgsRaw(cmdline string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	inQuote := false
	n := len(cmdline)

	for i := 0; i < n; i++ {
		ch := cmdline[i]
		if !inQuote && (ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		inToken = true
		if ch == '"' {
			// 处理连续双引号转义或引号开合
			if inQuote && i+1 < n && cmdline[i+1] == '"' {
				cur.WriteByte('"')
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if ch == '\\' {
			// 仅在后跟引号时按 Windows 规则转义反斜杠
			bs := 0
			for i+bs < n && cmdline[i+bs] == '\\' {
				bs++
			}
			if i+bs < n && cmdline[i+bs] == '"' {
				for k := 0; k < bs/2; k++ {
					cur.WriteByte('\\')
				}
				if bs%2 == 1 {
					cur.WriteByte('"')
					i += bs
				} else {
					i += bs - 1
				}
				continue
			}
		}
		cur.WriteByte(ch)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// LaunchOptions 控制内嵌终端启动策略（默认交互式终端；常驻服务启用退出即结束与严格目录校验）
type LaunchOptions struct {
	ExitOnComplete  bool   // 命令结束即退出终端进程（供常驻开发服务准确触发 OnExit 与退出码）
	StrictWorkDir   bool   // 禁止在目录不存在时回退到父目录或用户主目录
	SanitizeEnv     bool   // 脱敏环境启动：剥离云凭据、GitHub/npm/PyPI 令牌与其他 Agent 密钥
	SanitizeAgentID string // 脱敏启动时保留该目标 Agent 自身所需的 API 环境变量
	ShellScrub      bool   // 外部终端（如复用 Windows Terminal 实例）在目标 Shell 启动后主动清零敏感环境变量
}

// BuildLaunchSpec 根据 Profile、工作目录、可选初始命令与目标环境生成可直接启动内嵌终端的 LaunchSpec
func BuildLaunchSpec(prof Profile, workDir, command string, env envscan.Environment) LaunchSpec {
	return BuildLaunchSpecWithOptions(prof, workDir, command, env, LaunchOptions{})
}

// BuildLaunchSpecWithOptions 按显式启动选项构建内嵌终端 LaunchSpec
func BuildLaunchSpecWithOptions(prof Profile, workDir, command string, env envscan.Environment, opts LaunchOptions) LaunchSpec {
	workDir = strings.TrimSpace(workDir)
	command = strings.TrimSpace(command)

	isWSL := prof.Kind == "wsl" || isWSLProgram(prof.Program) || env.Kind == envscan.KindWSL || (env.Kind != envscan.KindWindows && prof.Kind != "windows" && envscan.IsWSLPath(workDir))
	if isWSL {
		return buildWSLLaunchSpec(prof, workDir, command, env, opts)
	}
	return buildLocalLaunchSpec(prof, workDir, command, env, opts)
}

func buildWSLLaunchSpec(prof Profile, workDir, command string, env envscan.Environment, opts LaunchOptions) LaunchSpec {
	distro := firstNonEmpty(prof.Distro, strings.TrimSpace(env.Distro))
	unixDir := ""

	if d, u, ok := envscan.ToWSLUnixPath(workDir); ok {
		if distro == "" {
			distro = d
		}
		unixDir = u
	} else if workDir != "" && strings.HasPrefix(workDir, "/") {
		unixDir = workDir
	} else if d, u, ok := envscan.ToWSLUnixPath(prof.StartingDir); ok {
		if distro == "" {
			distro = d
		}
		unixDir = u
	} else if prof.StartingDir != "" && strings.HasPrefix(prof.StartingDir, "/") {
		unixDir = prof.StartingDir
	} else if d, u, ok := envscan.ToWSLUnixPath(env.HomeDir); ok {
		if distro == "" {
			distro = d
		}
		unixDir = u
	}

	user := firstNonEmpty(prof.User, extractWSLUserFromEnv(env))
	prog := "wsl.exe"
	if isWSLProgram(prof.Program) && prof.Program != "" {
		prog = prof.Program
	}

	args := make([]string, 0, 12)
	if distro != "" {
		args = append(args, "-d", distro)
	}
	if user != "" {
		args = append(args, "-u", user)
	}
	if unixDir != "" {
		args = append(args, "--cd", unixDir)
	} else {
		args = append(args, "--cd", "~")
	}
	interactiveExec := `exec "${SHELL:-/bin/bash}" -i`
	if opts.SanitizeEnv {
		// Hand off to the final interactive shell WITHOUT re-sourcing ~/.bashrc / ~/.zshrc / $ENV,
		// so startup scripts cannot restore credentials that were just scrubbed.
		interactiveExec = sanitizedPOSIXInteractiveExec("wsl")
		unsetPrefix := WSLUnsetEnvPrefix(opts.SanitizeAgentID)
		if command != "" {
			command = unsetPrefix + command
		} else {
			command = strings.TrimRight(strings.TrimSpace(unsetPrefix), "; ")
		}
	}
	if opts.StrictWorkDir {
		// 登录配置可能改变 cwd；启动用户命令前重新校验，目录失效时禁止回退执行。
		quotedDir := "'" + strings.ReplaceAll(unixDir, "'", "'\"'\"'") + "'"
		shellCmd := "cd -- " + quotedDir + " || exit $?\n" + command
		if command != "" && opts.ExitOnComplete {
			args = append(args, "--", "bash", "-lc", shellCmd)
		} else {
			shellCmd += "\n" + interactiveExec
			args = append(args, "--", "bash", "-lic", shellCmd)
		}
	} else if command != "" {
		if opts.ExitOnComplete {
			args = append(args, "--", "bash", "-lc", command)
		} else {
			cleanCmd := strings.TrimRight(strings.TrimSpace(command), "; ")
			shellCmd := cleanCmd + "; " + interactiveExec
			args = append(args, "--", "bash", "-lic", shellCmd)
		}
	}

	displayDir := unixDir
	if displayDir == "" {
		displayDir = "~"
	}
	osFam := firstNonEmpty(prof.OSFamily, env.OSFamily, inferOSFamilyFromName(distro))
	profName := firstNonEmpty(prof.Name, "WSL · "+distro, "WSL")

	var specEnv []string
	if opts.SanitizeEnv {
		specEnv, _ = SanitizeLaunchEnv(os.Environ(), opts.SanitizeAgentID)
	}
	return LaunchSpec{
		Command:     append([]string{prog}, args...),
		Dir:         "", // WSL 路径归属 Linux 侧，通过 --cd 传递，不传给 Windows CreateProcess
		Env:         specEnv,
		DisplayDir:  displayDir,
		ProfileName: profName,
		OSFamily:    osFam,
		IsWSL:       true,
		Distro:      distro,
		WTProfile:   prof.WTName,
	}
}

func buildLocalLaunchSpec(prof Profile, workDir, command string, env envscan.Environment, opts LaunchOptions) LaunchSpec {
	dir := workDir
	if dir == "" {
		dir = strings.TrimSpace(prof.StartingDir)
	}
	if dir == "" {
		dir = strings.TrimSpace(env.HomeDir)
	}
	if opts.StrictWorkDir || strings.HasPrefix(dir, `\\`) {
		if strings.TrimSpace(dir) != "" {
			dir = filepath.Clean(dir)
		}
	} else {
		dir = sanitizeExistingDir(dir)
	}

	prog := strings.TrimSpace(prof.Program)
	baseArgs := append([]string(nil), prof.Args...)
	if prog == "" {
		prog = defaultFallbackShell()
	}

	shellFam := detectShellFamily(prog)
	var specEnv []string
	var scrubPrefix string
	if opts.SanitizeEnv {
		specEnv, _ = SanitizeLaunchEnv(os.Environ(), opts.SanitizeAgentID)
		// Always inject in-shell scrub when SanitizeEnv is enabled so shell startup profiles
		// (~/.bashrc, ~/.bash_profile, PowerShell $PROFILE) cannot re-introduce stripped secrets.
		scrubPrefix = ShellSanitizeEnvPrefix(shellFam, opts.SanitizeAgentID)
	}

	cmdSlice := []string{prog}
	if command == "" && !opts.SanitizeEnv {
		cmdSlice = append(cmdSlice, baseArgs...)
	} else {
		switch shellFam {
		case "pwsh", "powershell":
			keptFlags, profCmd, profExit, profIsFile := extractPowerShellBaseArgs(baseArgs)
			effectiveCmd := command
			fromProfFile := false
			exitOnComplete := opts.ExitOnComplete
			if effectiveCmd == "" && profCmd != "" {
				effectiveCmd = profCmd
				fromProfFile = profIsFile
				exitOnComplete = exitOnComplete || profExit
			}
			psScrub := scrubPrefix
			if psScrub != "" && !strings.HasSuffix(psScrub, "\n") {
				psScrub += "\n"
			}
			if psScrub != "" {
				if effectiveCmd != "" {
					effectiveCmd = psScrub + effectiveCmd
				} else {
					effectiveCmd = strings.TrimRight(strings.TrimSpace(psScrub), "&; \n")
				}
			}
			for _, f := range keptFlags {
				if exitOnComplete && strings.EqualFold(strings.TrimSpace(f), "-noexit") {
					continue
				}
				cmdSlice = append(cmdSlice, f)
			}
			if !hasFlagCI(keptFlags, "-nologo") {
				cmdSlice = append(cmdSlice, "-NoLogo")
			}
			if exitOnComplete {
				if fromProfFile {
					// Match native `powershell -File`: dot-sourcing at top level preserves explicit
					// `exit N` codes (via $? == $false && $LASTEXITCODE == N) and terminating errors (1),
					// while returning 0 when the script completes normally after handling a non-zero native cmd.
					wrapped := psScrub + "$global:LASTEXITCODE = 0\n" + profCmd + "\nif (-not $?) { if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; exit 1 }"
					cmdSlice = append(cmdSlice, "-Command", wrapped)
				} else {
					// 用户命令可能以行注释结束，闭合括号与退出状态处理必须另起一行。
					wrapped := "& {\n" + effectiveCmd + "\n}\n$__ad_ok = $?\nif ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\nif (-not $__ad_ok) { exit 1 }"
					cmdSlice = append(cmdSlice, "-Command", wrapped)
				}
			} else {
				if !hasFlagCI(keptFlags, "-noexit") {
					cmdSlice = append(cmdSlice, "-NoExit")
				}
				cmdSlice = append(cmdSlice, "-Command", effectiveCmd)
			}
		case "cmd":
			keptFlags, profCmd, profExit := extractCmdBaseArgs(baseArgs)
			effectiveCmd := command
			exitOnComplete := opts.ExitOnComplete
			if effectiveCmd == "" && profCmd != "" {
				effectiveCmd = profCmd
				exitOnComplete = exitOnComplete || profExit
			}
			if scrubPrefix != "" {
				if effectiveCmd != "" {
					effectiveCmd = scrubPrefix + effectiveCmd
				} else {
					effectiveCmd = strings.TrimRight(strings.TrimSpace(scrubPrefix), "&; \n")
				}
			}
			cmdSlice = append(cmdSlice, keptFlags...)
			if exitOnComplete {
				cmdSlice = append(cmdSlice, "/C", effectiveCmd)
			} else {
				cmdSlice = append(cmdSlice, "/K", effectiveCmd)
			}
		case "bash", "zsh", "sh":
			keptFlags, profCmd, profTail, profScript, profScriptArgs, profHasC, profStdin, _, profLogin, profInteractive := extractPOSIXBaseArgs(baseArgs)
			login := (profLogin || len(baseArgs) == 0) && !hasFlagCI(keptFlags, "--login")
			effectiveCmd := command
			fromProfC := false
			fromProfScript := false
			fromProfStdin := false
			exitOnComplete := opts.ExitOnComplete
			if effectiveCmd == "" && profHasC {
				effectiveCmd = profCmd
				fromProfC = true
				exitOnComplete = true
			} else if effectiveCmd == "" && profScript != "" {
				fromProfScript = true
				exitOnComplete = true
			} else if effectiveCmd == "" && profStdin {
				fromProfStdin = true
			}
			if fromProfScript || fromProfStdin {
				scriptFlags := append([]string(nil), keptFlags...)
				if profInteractive {
					scriptFlags = append(scriptFlags, "-i")
				}
				scriptExec := posixSanitizedScriptExec(shellFam, scriptFlags, fromProfStdin)
				effectiveCmd = scrubPrefix + "unset BASH_ENV ENV ZDOTDIR; " + scriptExec
				cmdSlice = append(cmdSlice, keptFlags...)
				arg0 := profScript
				if fromProfStdin {
					arg0 = prog
				}
				cmdSlice = append(cmdSlice, posixCommandFlag(login, profInteractive), effectiveCmd, arg0)
				cmdSlice = append(cmdSlice, profScriptArgs...)
			} else {
				if scrubPrefix != "" {
					if effectiveCmd != "" {
						effectiveCmd = scrubPrefix + effectiveCmd
					} else {
						effectiveCmd = strings.TrimRight(strings.TrimSpace(scrubPrefix), "; \n")
					}
				}
				cmdSlice = append(cmdSlice, keptFlags...)
				if fromProfC {
					cmdSlice = append(cmdSlice, posixCommandFlag(login, profInteractive), effectiveCmd)
					cmdSlice = append(cmdSlice, profTail...)
				} else if exitOnComplete {
					cmdSlice = append(cmdSlice, posixCommandFlag(login, profInteractive), effectiveCmd)
				} else {
					interactiveExec := `exec "${SHELL:-/bin/bash}" -i`
					if opts.SanitizeEnv {
						interactiveExec = sanitizedPOSIXInteractiveExec(shellFam)
					}
					cleanCmd := strings.TrimRight(strings.TrimSpace(effectiveCmd), "; ")
					shellCmd := cleanCmd + "; " + interactiveExec
					cmdSlice = append(cmdSlice, posixCommandFlag(login, true), shellCmd)
				}
			}
		default:
			cmdSlice = append(cmdSlice, baseArgs...)
		}
	}

	osFam := firstNonEmpty(prof.OSFamily, env.OSFamily, "windows11")
	profName := firstNonEmpty(prof.Name, filepath.Base(prog))

	return LaunchSpec{
		Command:     cmdSlice,
		Dir:         dir,
		Env:         specEnv,
		DisplayDir:  dir,
		ProfileName: profName,
		OSFamily:    osFam,
		IsWSL:       false,
		WTProfile:   prof.WTName,
	}
}

// MatchProfileForEnv 按目标环境（Windows 或特定 WSL 发行版）与用户偏好挑选最合适的 Profile
func MatchProfileForEnv(profiles []Profile, preferredID string, env envscan.Environment) Profile {
	if env.Kind == envscan.KindWSL {
		targetDistro := strings.TrimSpace(env.Distro)
		if targetDistro != "" {
			for _, p := range profiles {
				if p.Kind == "wsl" && strings.EqualFold(p.Distro, targetDistro) {
					return p
				}
			}
			return Profile{
				ID:       "wsl:" + strings.ToLower(targetDistro),
				Name:     "WSL · " + targetDistro,
				Source:   "wsl",
				Kind:     "wsl",
				Program:  "wsl.exe",
				Args:     []string{"-d", targetDistro},
				Distro:   targetDistro,
				User:     extractWSLUserFromEnv(env),
				OSFamily: firstNonEmpty(env.OSFamily, inferOSFamilyFromName(targetDistro)),
			}
		}
		for _, p := range profiles {
			if p.Kind == "wsl" {
				return p
			}
		}
	}

	if preferredID != "" {
		for _, p := range profiles {
			if strings.EqualFold(p.ID, preferredID) {
				return p
			}
		}
	}
	for _, p := range profiles {
		if p.IsDefault {
			return p
		}
	}
	if len(profiles) > 0 {
		return profiles[0]
	}
	return fallbackDefaultProfile()
}

func detectShellFamily(program string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(program)))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "pwsh":
		return "pwsh"
	case "powershell":
		return "powershell"
	case "cmd":
		return "cmd"
	case "bash", "git-bash":
		return "bash"
	case "zsh":
		return "zsh"
	case "sh":
		return "sh"
	default:
		return base
	}
}

func SupportsUNCWorkingDir(prof Profile) bool {
	family := detectShellFamily(prof.Program)
	return prof.Kind != "wsl" && (family == "pwsh" || family == "powershell")
}

func isWSLProgram(program string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(program)))
	return base == "wsl" || base == "wsl.exe"
}

func extractWSLDistroFromArgs(args []string) string {
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if (a == "-d" || a == "--distribution") && i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
		if strings.HasPrefix(a, "--distribution=") {
			return strings.TrimSpace(strings.TrimPrefix(a, "--distribution="))
		}
	}
	return ""
}

func extractWSLUserFromEnv(env envscan.Environment) string {
	parts := strings.Split(strings.TrimSpace(env.ID), ":")
	if len(parts) >= 3 && strings.EqualFold(parts[0], "wsl") && parts[2] != "" {
		return parts[2]
	}
	if _, unixHome, ok := envscan.ToWSLUnixPath(env.HomeDir); ok {
		if unixHome == "/root" || strings.HasPrefix(unixHome, "/root/") {
			return "root"
		}
		if strings.HasPrefix(unixHome, "/home/") {
			rest := strings.TrimPrefix(unixHome, "/home/")
			if u, _, _ := strings.Cut(rest, "/"); u != "" {
				return u
			}
		}
	}
	return ""
}

func inferOSFamilyFromName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lower, "ubuntu"):
		return "ubuntu"
	case strings.Contains(lower, "debian"):
		return "debian"
	case strings.Contains(lower, "arch"):
		return "arch"
	case strings.Contains(lower, "fedora"):
		return "fedora"
	case strings.Contains(lower, "kali"):
		return "kali"
	case strings.Contains(lower, "alpine"):
		return "alpine"
	case strings.Contains(lower, "suse"):
		return "opensuse"
	case strings.Contains(lower, "nixos"):
		return "nixos"
	case strings.Contains(lower, "rocky"):
		return "rocky"
	case strings.Contains(lower, "alma"):
		return "almalinux"
	case strings.Contains(lower, "centos"):
		return "centos"
	case strings.Contains(lower, "docker"):
		return "docker"
	default:
		return "linux"
	}
}

func sanitizeExistingDir(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
		return ""
	}
	clean := filepath.Clean(trimmed)
	if info, err := os.Stat(clean); err == nil {
		if info.IsDir() {
			return clean
		}
		return filepath.Dir(clean)
	}
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur || parent == "." || parent == "" {
			break
		}
		if info, err := os.Stat(parent); err == nil && info.IsDir() {
			return parent
		}
		cur = parent
	}
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// --- WT JSON Fragment Extensions / Multi-channel PowerShell / VS DevPrompt / OpenSSH 纯逻辑引擎 ---

type wtRawFragmentDoc struct {
	Profiles []wtRawFragmentProfile `json:"profiles"`
	Schemes  []any                  `json:"schemes"`
	// 严格忽略 keybindings / actions 字段，禁止第三方 Fragment 注入或劫持终端快捷键
}

type wtRawFragmentProfile struct {
	GUID              string `json:"guid"`
	Updates           string `json:"updates"`
	Name              string `json:"name"`
	Commandline       string `json:"commandline"`
	StartingDirectory string `json:"startingDirectory"`
	Source            string `json:"source"`
	TabColor          string `json:"tabColor"`
	Elevate           *bool  `json:"elevate"`
	Hidden            *bool  `json:"hidden"`
}

// isUNCPath 判断路径是否为 UNC 远程或网络共享路径（\\server\share、//server/share、\\?\UNC\...）。
func isUNCPath(p string) bool {
	s := strings.TrimSpace(p)
	s = strings.Trim(s, `"'`)
	if len(s) < 2 {
		return false
	}
	return (s[0] == '\\' && s[1] == '\\') || (s[0] == '/' && s[1] == '/')
}

func normalizeWTGuidKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "{") && !strings.HasSuffix(s, "}") {
		return "{" + s + "}"
	}
	return s
}

func sanitizeProfileSlug(raw string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('_')
			lastDash = true
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return "item"
	}
	return res
}

// ParseWTFragmentJSON 只读解析 Windows Terminal JSON Fragment Extension 文件：
// - 支持 profiles 新建条目与 "updates": "{guid}" 局部覆写补丁（名称/命令/目录/TabColor/Elevate）
// - 支持 schemes 配色方案提取（复用 themes.go ColorScheme）
// - 安全隔离：绝不导入 keybindings / actions，严格拒绝 UNC 远程路径与自循环 wt.exe
func ParseWTFragmentJSON(raw, sourceName string) (profiles []Profile, updates map[string]ProfilePatch, schemes []ColorScheme, err error) {
	return parseWTFragmentJSONWithEnv(raw, sourceName, os.LookupEnv)
}

func parseWTFragmentJSONWithEnv(raw, sourceName string, lookupEnv func(string) (string, bool)) ([]Profile, map[string]ProfilePatch, []ColorScheme, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	trimmed := strings.TrimPrefix(raw, "\uFEFF")
	cleaned := formats.StripJSONCComments(trimmed)
	if strings.TrimSpace(cleaned) == "" {
		return nil, nil, nil, fmt.Errorf("Windows Terminal Fragment 配置为空")
	}

	var doc wtRawFragmentDoc
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, nil, nil, fmt.Errorf("解析 Windows Terminal Fragment 失败: %w", err)
	}

	profiles := make([]Profile, 0, len(doc.Profiles))
	updates := make(map[string]ProfilePatch)
	srcDefault := strings.TrimSpace(sourceName)

	for _, entry := range doc.Profiles {
		origin := firstNonEmpty(srcDefault, strings.TrimSpace(entry.Source), "wt_fragment")

		// 1. updates 补丁模式：覆写已有 Profile 的部分属性
		if targetRaw := strings.TrimSpace(entry.Updates); targetRaw != "" {
			targetKey := normalizeWTGuidKey(targetRaw)
			if targetKey == "" {
				continue
			}

			var expandedCmd, program string
			var args []string
			if rawCmd := strings.TrimSpace(entry.Commandline); rawCmd != "" {
				expandedCmd = expandWindowsEnvVars(rawCmd, lookupEnv)
				if isUNCPath(expandedCmd) {
					continue
				}
				parts := SplitWindowsCommandLine(expandedCmd)
				if len(parts) > 0 {
					program = strings.TrimSpace(parts[0])
					if isUNCPath(program) || IsWindowsTerminalAlias(program) {
						continue
					}
					args = parts[1:]
				}
			}

			startDir := ""
			if rawDir := strings.TrimSpace(entry.StartingDirectory); rawDir != "" {
				startDir = expandWindowsEnvVars(rawDir, lookupEnv)
				if isUNCPath(startDir) {
					continue
				}
			}

			patch := updates[targetKey]
			patch.TargetGUID = targetKey
			if name := strings.TrimSpace(entry.Name); name != "" {
				patch.Name = name
			}
			if program != "" {
				patch.CommandLine = expandedCmd
				patch.Program = program
				patch.Args = args
			}
			if startDir != "" {
				patch.StartingDir = startDir
			}
			if c, ok := NormalizeHexColor(entry.TabColor); ok {
				patch.TabColor = c
			}
			if entry.Elevate != nil {
				v := *entry.Elevate
				patch.Elevate = &v
			}
			if entry.Hidden != nil {
				v := *entry.Hidden
				patch.Hidden = &v
			}
			patch.OriginSource = origin
			updates[targetKey] = patch
			continue
		}

		// 2. 新建 Profile 模式
		if entry.Hidden != nil && *entry.Hidden {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		cmdline := strings.TrimSpace(entry.Commandline)
		srcLower := strings.ToLower(strings.TrimSpace(entry.Source))
		if cmdline == "" {
			cmdline = inferDynamicWTCommandLine(name, srcLower)
		}
		if cmdline == "" {
			continue
		}

		expandedCmd := expandWindowsEnvVars(cmdline, lookupEnv)
		if isUNCPath(expandedCmd) {
			continue
		}
		parts := SplitWindowsCommandLine(expandedCmd)
		if len(parts) == 0 {
			continue
		}
		program := strings.TrimSpace(parts[0])
		if program == "" || isUNCPath(program) || IsWindowsTerminalAlias(program) {
			continue
		}
		args := parts[1:]

		startDir := ""
		if rawDir := strings.TrimSpace(entry.StartingDirectory); rawDir != "" {
			startDir = expandWindowsEnvVars(rawDir, lookupEnv)
			if isUNCPath(startDir) {
				continue
			}
		}
		if name == "" {
			name = filepath.Base(program)
		}

		isWSL := isWSLProgram(program) || strings.Contains(srcLower, "wsl")
		distro := extractWSLDistroFromArgs(args)
		if isWSL && distro == "" && name != "" && !strings.EqualFold(name, "wsl") {
			distro = name
			if len(args) == 0 {
				args = []string{"-d", distro}
			}
		}

		kind := "windows"
		osFamily := "windows11"
		if isWSL {
			if isInternalWSLDistro(distro) {
				continue
			}
			kind = "wsl"
			osFamily = inferOSFamilyFromName(firstNonEmpty(distro, name))
		}

		guid := strings.TrimSpace(entry.GUID)
		id := ""
		if guid != "" {
			id = "wt-frag:" + strings.ToLower(guid)
		} else {
			id = fmt.Sprintf("wt-frag:%s:%s", sanitizeProfileSlug(origin), sanitizeProfileSlug(name))
		}

		tabColor := ""
		if c, ok := NormalizeHexColor(entry.TabColor); ok {
			tabColor = c
		}
		elevate := entry.Elevate != nil && *entry.Elevate

		profiles = append(profiles, Profile{
			ID:           id,
			Name:         name,
			Source:       "wt_fragment",
			Kind:         kind,
			CommandLine:  expandedCmd,
			Program:      program,
			Args:         args,
			StartingDir:  startDir,
			Distro:       distro,
			OSFamily:     osFamily,
			WTGuid:       guid,
			WTName:       name,
			Elevate:      elevate,
			TabColor:     tabColor,
			OriginSource: origin,
		})
	}

	var schemes []ColorScheme
	if len(doc.Schemes) > 0 {
		schemes = parseWTSchemeArray(doc.Schemes)
	}
	return profiles, updates, schemes, nil
}

// ApplyProfilePatches 将 Fragment 解析得到的 updates 补丁按 GUID 应用到已有 Profile 列表。
func ApplyProfilePatches(profiles []Profile, patches map[string]ProfilePatch) []Profile {
	if len(patches) == 0 || len(profiles) == 0 {
		return append([]Profile(nil), profiles...)
	}
	normPatches := make(map[string]ProfilePatch, len(patches))
	for k, patch := range patches {
		key := normalizeWTGuidKey(firstNonEmpty(k, patch.TargetGUID))
		if key != "" {
			normPatches[key] = patch
		}
	}
	out := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		key := normalizeWTGuidKey(p.WTGuid)
		if key != "" {
			if patch, ok := normPatches[key]; ok {
				if patch.Hidden != nil && *patch.Hidden {
					continue
				}
				if patch.Name != "" {
					p.Name = patch.Name
					p.WTName = patch.Name
				}
				if patch.Program != "" {
					p.Program = patch.Program
					p.Args = append([]string(nil), patch.Args...)
					p.CommandLine = patch.CommandLine
				}
				if patch.StartingDir != "" {
					p.StartingDir = patch.StartingDir
				}
				if patch.TabColor != "" {
					p.TabColor = patch.TabColor
				}
				if patch.Elevate != nil {
					p.Elevate = *patch.Elevate
				}
				if patch.OriginSource != "" && p.OriginSource == "" {
					p.OriginSource = patch.OriginSource
				}
			}
		}
		out = append(out, p)
	}
	return out
}

func mergeProfilePatch(dst, src ProfilePatch) ProfilePatch {
	if dst.TargetGUID == "" {
		dst.TargetGUID = src.TargetGUID
	}
	if src.Name != "" {
		dst.Name = src.Name
	}
	if src.Program != "" {
		dst.Program = src.Program
		dst.Args = append([]string(nil), src.Args...)
		dst.CommandLine = src.CommandLine
	}
	if src.StartingDir != "" {
		dst.StartingDir = src.StartingDir
	}
	if src.TabColor != "" {
		dst.TabColor = src.TabColor
	}
	if src.Elevate != nil {
		v := *src.Elevate
		dst.Elevate = &v
	}
	if src.Hidden != nil {
		v := *src.Hidden
		dst.Hidden = &v
	}
	if src.OriginSource != "" {
		dst.OriginSource = src.OriginSource
	}
	return dst
}

func discoverWTFragmentsInRoots(roots []string, lookupEnv func(string) (string, bool)) ([]Profile, map[string]ProfilePatch, []ColorScheme) {
	var profiles []Profile
	profileIdxByKey := map[string]int{}
	updates := map[string]ProfilePatch{}
	var schemes []ColorScheme

	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" || isUNCPath(root) {
			continue
		}
		appEntries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, appDir := range appEntries {
			if !appDir.IsDir() {
				continue
			}
			sourceName := appDir.Name()
			subDir := filepath.Join(root, sourceName)
			files, err := os.ReadDir(subDir)
			if err != nil {
				continue
			}
			for _, f := range files {
				if f.IsDir() || !strings.EqualFold(filepath.Ext(f.Name()), ".json") {
					continue
				}
				fullPath := filepath.Join(subDir, f.Name())
				if isUNCPath(fullPath) {
					continue
				}
				info, statErr := f.Info()
				if statErr != nil || info.Size() <= 0 || info.Size() > 4*1024*1024 {
					continue
				}
				raw, readErr := os.ReadFile(fullPath)
				if readErr != nil {
					continue
				}
				fps, fups, fsch, perr := parseWTFragmentJSONWithEnv(string(raw), sourceName, lookupEnv)
				if perr != nil {
					continue
				}
				for _, fp := range fps {
					key := normalizeWTGuidKey(fp.WTGuid)
					if key == "" {
						key = strings.ToLower(fp.ID)
					}
					if idx, exists := profileIdxByKey[key]; exists {
						profiles[idx] = fp
					} else {
						profileIdxByKey[key] = len(profiles)
						profiles = append(profiles, fp)
					}
				}
				for k, patch := range fups {
					if prev, exists := updates[k]; exists {
						updates[k] = mergeProfilePatch(prev, patch)
					} else {
						updates[k] = patch
					}
				}
				if len(fsch) > 0 {
					schemes, _, _ = MergeColorSchemes(schemes, fsch)
				}
			}
		}
	}
	return profiles, updates, schemes
}

// --- 多渠道 PowerShell Core 版本解析与降序排序 ---

type pwshPathCandidate struct {
	path      string
	segs      []int
	hasVer    bool
	isPreview bool
	is64Bit   bool
}

func parsePwshVersionCandidate(p string) pwshPathCandidate {
	clean := filepath.Clean(p)
	cand := pwshPathCandidate{
		path:    clean,
		is64Bit: !strings.Contains(strings.ToLower(clean), "program files (x86)"),
	}
	parent := filepath.Dir(clean)
	grand := filepath.Base(filepath.Dir(parent))
	if strings.EqualFold(grand, "PowerShell") {
		verFolder := filepath.Base(parent)
		low := strings.ToLower(verFolder)
		if strings.Contains(low, "preview") || strings.Contains(low, "rc") || strings.Contains(low, "beta") || strings.Contains(low, "alpha") {
			cand.isPreview = true
		}
		if segs := parseNumericVersionSegments(verFolder); len(segs) > 0 {
			cand.segs = segs
			cand.hasVer = true
		}
	}
	return cand
}

func parseNumericVersionSegments(raw string) []int {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexAny(s, "-_ "); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ".")
	segs := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		segs = append(segs, n)
	}
	return segs
}

func compareIntSegmentsDesc(a, b []int) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(a) {
			va = a[i]
		}
		if i < len(b) {
			vb = b[i]
		}
		if va != vb {
			if va > vb {
				return -1
			}
			return 1
		}
	}
	return 0
}

func discoverPowerShellCorePathsFrom(lookPath, programFiles, programFilesX86, userProfile string) []string {
	var rawCandidates []string
	if p := strings.TrimSpace(lookPath); p != "" {
		rawCandidates = append(rawCandidates, p)
	}
	for _, root := range []string{strings.TrimSpace(programFiles), strings.TrimSpace(programFilesX86)} {
		if root == "" || isUNCPath(root) {
			continue
		}
		psBase := filepath.Join(root, "PowerShell")
		entries, err := os.ReadDir(psBase)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			rawCandidates = append(rawCandidates, filepath.Join(psBase, e.Name(), "pwsh.exe"))
		}
	}
	if up := strings.TrimSpace(userProfile); up != "" && !isUNCPath(up) {
		rawCandidates = append(rawCandidates,
			filepath.Join(up, ".dotnet", "tools", "pwsh.exe"),
			filepath.Join(up, "scoop", "shims", "pwsh.exe"),
		)
	}

	seen := map[string]bool{}
	cands := make([]pwshPathCandidate, 0, len(rawCandidates))
	for _, raw := range rawCandidates {
		if raw == "" || isUNCPath(raw) {
			continue
		}
		clean := filepath.Clean(raw)
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() {
			continue
		}
		seen[key] = true
		cands = append(cands, parsePwshVersionCandidate(clean))
	}

	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.hasVer != b.hasVer {
			return a.hasVer
		}
		if a.hasVer && b.hasVer {
			if cmp := compareIntSegmentsDesc(a.segs, b.segs); cmp != 0 {
				return cmp < 0
			}
			if a.isPreview != b.isPreview {
				return !a.isPreview
			}
		}
		if a.is64Bit != b.is64Bit {
			return a.is64Bit
		}
		return strings.ToLower(a.path) < strings.ToLower(b.path)
	})

	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.path
	}
	return out
}

func pwshProfileDisplayName(path string, isSupplement bool) string {
	clean := filepath.Clean(path)
	parent := filepath.Dir(clean)
	grand := filepath.Base(filepath.Dir(parent))
	if strings.EqualFold(grand, "PowerShell") {
		verFolder := filepath.Base(parent)
		name := "PowerShell " + verFolder
		if strings.Contains(strings.ToLower(clean), "program files (x86)") {
			name += " (x86)"
		}
		return name
	}
	if isSupplement {
		low := strings.ToLower(clean)
		if strings.Contains(low, ".dotnet") {
			return "PowerShell (.NET Tool)"
		}
		if strings.Contains(low, "scoop") {
			return "PowerShell (Scoop)"
		}
	}
	return "PowerShell 7"
}

// --- Visual Studio Developer Command Prompt / PowerShell 自动发现 ---

type vsInstallCandidate struct {
	yearStr       string
	yearRank      int
	edition       string
	editionRank   int
	is64Bit       bool
	vsDevCmdPath  string
	launchPs1Path string
}

func vsYearSortRank(yearStr string) int {
	n, err := strconv.Atoi(strings.TrimSpace(yearStr))
	if err != nil || n <= 0 {
		return 0
	}
	// VS 2026+ 采用两位数主版本号目录（如 18），将其映射至高于 2022 的排序权重
	if n >= 18 && n < 100 {
		return 2008 + n
	}
	return n
}

func vsEditionSortRank(edition string) int {
	switch strings.ToLower(strings.TrimSpace(edition)) {
	case "enterprise":
		return 5
	case "professional":
		return 4
	case "community":
		return 3
	case "preview", "insiders":
		return 2
	case "buildtools":
		return 1
	default:
		return 0
	}
}

func discoverVisualStudioProfilesInRoots(roots []string, cmdExe, psExe string) []Profile {
	var cands []vsInstallCandidate
	seenTools := map[string]bool{}

	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" || isUNCPath(root) {
			continue
		}
		is64Bit := !strings.Contains(strings.ToLower(root), "(x86)")
		vsBase := filepath.Join(root, "Microsoft Visual Studio")
		years, err := os.ReadDir(vsBase)
		if err != nil {
			continue
		}
		for _, yEntry := range years {
			if !yEntry.IsDir() {
				continue
			}
			yearStr := yEntry.Name()
			editions, err := os.ReadDir(filepath.Join(vsBase, yearStr))
			if err != nil {
				continue
			}
			for _, edEntry := range editions {
				if !edEntry.IsDir() {
					continue
				}
				edition := edEntry.Name()
				toolsDir := filepath.Join(vsBase, yearStr, edition, "Common7", "Tools")
				devCmd := filepath.Join(toolsDir, "VsDevCmd.bat")
				info, err := os.Stat(devCmd)
				if err != nil || info.IsDir() {
					continue
				}
				key := strings.ToLower(filepath.Clean(devCmd))
				if seenTools[key] {
					continue
				}
				seenTools[key] = true

				launchPs1 := filepath.Join(toolsDir, "Launch-VsDevShell.ps1")
				if psInfo, psErr := os.Stat(launchPs1); psErr != nil || psInfo.IsDir() {
					launchPs1 = ""
				}
				cands = append(cands, vsInstallCandidate{
					yearStr:       yearStr,
					yearRank:      vsYearSortRank(yearStr),
					edition:       edition,
					editionRank:   vsEditionSortRank(edition),
					is64Bit:       is64Bit,
					vsDevCmdPath:  devCmd,
					launchPs1Path: launchPs1,
				})
			}
		}
	}
	if len(cands) == 0 {
		return nil
	}

	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.yearRank != b.yearRank {
			return a.yearRank > b.yearRank
		}
		if a.editionRank != b.editionRank {
			return a.editionRank > b.editionRank
		}
		if a.is64Bit != b.is64Bit {
			return a.is64Bit
		}
		if a.yearStr != b.yearStr {
			return a.yearStr > b.yearStr
		}
		return strings.ToLower(a.edition) < strings.ToLower(b.edition)
	})

	best := cands[0]
	yearSlug := sanitizeProfileSlug(best.yearStr)
	cmdProg := firstNonEmpty(cmdExe, "cmd.exe")
	out := make([]Profile, 0, 2)

	out = append(out, Profile{
		ID:           "vs:devcmd:" + yearSlug,
		Name:         fmt.Sprintf("Developer Command Prompt for VS %s", best.yearStr),
		Source:       "vs",
		OriginSource: "Windows.Terminal.VisualStudio",
		Kind:         "windows",
		CommandLine:  fmt.Sprintf(`"%s" /k call "%s" -startdir=none`, cmdProg, best.vsDevCmdPath),
		Program:      cmdProg,
		Args:         []string{"/k", "call", best.vsDevCmdPath, "-startdir=none"},
		OSFamily:     "windows11",
	})

	if best.launchPs1Path != "" && strings.TrimSpace(psExe) != "" {
		out = append(out, Profile{
			ID:           "vs:devps:" + yearSlug,
			Name:         fmt.Sprintf("Developer PowerShell for VS %s", best.yearStr),
			Source:       "vs",
			OriginSource: "Windows.Terminal.VisualStudio",
			Kind:         "windows",
			CommandLine:  fmt.Sprintf(`"%s" -NoLogo -NoExit -File "%s" -SkipAutomaticLocation`, psExe, best.launchPs1Path),
			Program:      psExe,
			Args:         []string{"-NoLogo", "-NoExit", "-File", best.launchPs1Path, "-SkipAutomaticLocation"},
			OSFamily:     "windows11",
		})
	}
	return out
}

// --- OpenSSH ~/.ssh/config 动态 Profile 解析 ---

// ParseOpenSSHConfig 只读解析 OpenSSH config 文本，为不含通配符（* / ?）的具体 Host 条目生成终端 Profile。
func ParseOpenSSHConfig(raw, sshExe string) []Profile {
	sshExe = strings.TrimSpace(sshExe)
	if sshExe == "" || strings.TrimSpace(raw) == "" {
		return nil
	}
	hosts := parseOpenSSHHostAliases(raw)
	if len(hosts) == 0 {
		return nil
	}
	out := make([]Profile, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, Profile{
			ID:           "ssh-cfg:" + host,
			Name:         "SSH · " + host,
			Source:       "ssh_config",
			OriginSource: "Windows.Terminal.SSH",
			Kind:         "windows",
			CommandLine:  fmt.Sprintf(`"%s" %s`, sshExe, host),
			Program:      sshExe,
			Args:         []string{host},
			OSFamily:     "linux",
		})
	}
	return out
}

func parseOpenSSHHostAliases(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = stripOpenSSHComment(line)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val := splitOpenSSHDirective(line)
		if !strings.EqualFold(key, "host") || val == "" {
			continue
		}
		for _, tok := range splitOpenSSHValues(val) {
			host := strings.TrimSpace(strings.Trim(tok, `"'`))
			if host == "" || strings.HasPrefix(host, "!") || strings.ContainsAny(host, "*?") {
				continue
			}
			lower := strings.ToLower(host)
			if seen[lower] {
				continue
			}
			seen[lower] = true
			out = append(out, host)
		}
	}
	return out
}

func stripOpenSSHComment(line string) string {
	line = strings.TrimRight(line, "\r")
	inQuote := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return line[:i]
			}
		}
	}
	return line
}

func splitOpenSSHDirective(line string) (string, string) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == ' ' || c == '\t' || c == '=' {
			key := strings.TrimSpace(line[:i])
			rest := strings.TrimSpace(line[i+1:])
			rest = strings.TrimPrefix(rest, "=")
			return key, strings.TrimSpace(rest)
		}
	}
	return line, ""
}

func splitOpenSSHValues(val string) []string {
	var tokens []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(val); i++ {
		c := val[i]
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (c == ' ' || c == '\t') {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func discoverOpenSSHProfilesFromFiles(files []string, sshExe string) []Profile {
	sshExe = strings.TrimSpace(sshExe)
	if sshExe == "" {
		return nil
	}
	var out []Profile
	seen := map[string]bool{}
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f == "" || isUNCPath(f) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, p := range ParseOpenSSHConfig(string(raw), sshExe) {
			key := strings.ToLower(p.ID)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, p)
		}
	}
	return out
}

// sanitizedPOSIXInteractiveExec hands off to the final interactive POSIX shell without re-sourcing
// user rc files (~/.bashrc, ~/.zshrc, $ENV, $ZDOTDIR) so startup scripts cannot restore scrubbed credentials.
// For local bash/zsh/sh profiles, it stays within the selected shell family rather than delegating to an
// arbitrary $SHELL wrapper that might ignore --norc/-f and reload credentials.
func sanitizedPOSIXInteractiveExec(shellFam string) string {
	switch shellFam {
	case "bash":
		return `unset BASH_ENV ENV ZDOTDIR; exec "${BASH:-/bin/bash}" --norc -i`
	case "zsh":
		return `unset BASH_ENV ENV ZDOTDIR; exec "${0:-zsh}" -f -i`
	case "sh":
		return `unset BASH_ENV ENV ZDOTDIR; exec sh -i`
	default:
		// WSL or generic POSIX: honor bash/zsh user shells with rc suppression, and fall back safely
		// to bash --norc -i for unknown shells/wrappers that cannot suppress startup credential loading.
		return `unset BASH_ENV ENV ZDOTDIR; _ad_sh="${SHELL:-${BASH:-/bin/bash}}"; case "$_ad_sh" in *[bB][aA][sS][hH]|*[bB][aA][sS][hH].[eE][xX][eE]) exec "$_ad_sh" --norc -i ;; *[zZ][sS][hH]|*[zZ][sS][hH].[eE][xX][eE]) exec "$_ad_sh" -f -i ;; *) exec "${BASH:-/bin/bash}" --norc -i ;; esac`
	}
}

func hasFlagCI(args []string, target string) bool {
	for _, a := range args {
		if strings.EqualFold(strings.TrimSpace(a), target) {
			return true
		}
	}
	return false
}

func extractPowerShellBaseArgs(baseArgs []string) (kept []string, cmd string, exitOnComplete bool, isFile bool) {
	hasNoExit := false
	for i := 0; i < len(baseArgs); i++ {
		a := baseArgs[i]
		al := strings.ToLower(strings.TrimSpace(a))
		switch al {
		case "-noexit", "/noexit":
			hasNoExit = true
			kept = append(kept, a)
		case "-command", "-c", "/command", "/c":
			if i+1 < len(baseArgs) {
				cmd = strings.Join(baseArgs[i+1:], " ")
			}
			return kept, cmd, !hasNoExit, false
		case "-file", "-f", "/file", "/f":
			if i+1 >= len(baseArgs) || baseArgs[i+1] == "-" {
				return kept, "throw 'A profile script file is required'", !hasNoExit, false
			}
			// Dot-source so `-NoExit -File` preserves functions/variables in the interactive global scope,
			// matching native PowerShell `-NoExit -File` semantics (and also preserving `exit N` via $?/$LASTEXITCODE).
			cmd = ". " + quotePowerShellProfileLiteral(baseArgs[i+1])
			for _, arg := range baseArgs[i+2:] {
				cmd += " " + powerShellProfileScriptArgument(arg)
			}
			return kept, cmd, !hasNoExit, true
		case "-encodedcommand", "-enc", "-ec", "-e":
			if i+1 < len(baseArgs) {
				if raw, err := base64.StdEncoding.DecodeString(baseArgs[i+1]); err == nil && len(raw)%2 == 0 {
					units := make([]uint16, len(raw)/2)
					for j := range units {
						units[j] = binary.LittleEndian.Uint16(raw[j*2:])
					}
					return kept, string(utf16.Decode(units)), !hasNoExit, false
				}
			}
			return kept, "throw 'Invalid encoded profile command'", !hasNoExit, false
		default:
			kept = append(kept, a)
		}
	}
	return kept, "", false, false
}

func quotePowerShellProfileLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func powerShellProfileScriptArgument(arg string) string {
	name, value, hasValue := strings.Cut(arg, ":")
	if strings.HasPrefix(name, "-") && len(name) > 1 {
		valid := true
		for i, r := range name[1:] {
			if !(unicode.IsLetter(r) || r == '_' || (i > 0 && (unicode.IsDigit(r) || r == '-'))) {
				valid = false
				break
			}
		}
		if valid {
			if !hasValue {
				return name
			}
			if strings.EqualFold(value, "$true") || strings.EqualFold(value, "$false") {
				return name + ":" + strings.ToLower(value)
			}
			return name + ":" + quotePowerShellProfileLiteral(value)
		}
	}
	return quotePowerShellProfileLiteral(arg)
}

func posixCommandFlag(login, interactive bool) string {
	flag := "-"
	if login {
		flag += "l"
	}
	if interactive {
		flag += "i"
	}
	return flag + "c"
}

func extractCmdBaseArgs(baseArgs []string) (kept []string, cmd string, exitOnComplete bool) {
	for i := 0; i < len(baseArgs); i++ {
		a := baseArgs[i]
		al := strings.ToLower(strings.TrimSpace(a))
		if al == "/c" || al == "-c" {
			if i+1 < len(baseArgs) {
				cmd = strings.Join(baseArgs[i+1:], " ")
			}
			return kept, cmd, true
		}
		if al == "/k" || al == "-k" {
			if i+1 < len(baseArgs) {
				cmd = strings.Join(baseArgs[i+1:], " ")
			}
			return kept, cmd, false
		}
		kept = append(kept, a)
	}
	return kept, "", false
}

func posixSanitizedScriptExec(shellFam string, keptFlags []string, stdin bool) string {
	var extra []string
	for i := 0; i < len(keptFlags); i++ {
		a := keptFlags[i]
		al := strings.ToLower(strings.TrimSpace(a))
		switch al {
		case "--noprofile", "--norc", "--login":
			continue
		case "--rcfile", "--init-file":
			i++ // skip paired value so rcfile is not re-sourced after scrub
			continue
		case "-o", "+o", "-O", "+O":
			extra = append(extra, quotePOSIXSingle(a))
			if i+1 < len(keptFlags) {
				i++
				extra = append(extra, quotePOSIXSingle(keptFlags[i]))
			}
			continue
		default:
			extra = append(extra, quotePOSIXSingle(a))
		}
	}
	extraPart := ""
	if len(extra) > 0 {
		extraPart = " " + strings.Join(extra, " ")
	}
	operands := ` -- "$0" "$@"`
	if stdin {
		operands = ` -s -- "$@"`
	}
	switch shellFam {
	case "zsh":
		return `exec zsh -f` + extraPart + operands
	case "sh":
		return `exec sh` + extraPart + operands
	default:
		return `exec "${BASH:-/bin/bash}" --noprofile --norc` + extraPart + operands
	}
}

func quotePOSIXSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func extractPOSIXBaseArgs(baseArgs []string) (kept []string, cmd string, tail []string, script string, scriptArgs []string, hasC, stdin, noProfile, login, interactive bool) {
	for i := 0; i < len(baseArgs); i++ {
		a := baseArgs[i]
		al := strings.ToLower(strings.TrimSpace(a))
		if a == "--" || a == "-" {
			if !stdin && i+1 < len(baseArgs) {
				script = baseArgs[i+1]
				if i+2 < len(baseArgs) {
					scriptArgs = append(scriptArgs, baseArgs[i+2:]...)
				}
			} else {
				scriptArgs = append(scriptArgs, baseArgs[i+1:]...)
			}
			break
		}
		switch al {
		case "--noprofile":
			noProfile = true
			kept = append(kept, a)
			continue
		case "--login":
			login = true
			kept = append(kept, a)
			continue
		case "--interactive":
			interactive = true
			continue
		case "--rcfile", "--init-file", "-o", "+o", "-O", "+O":
			kept = append(kept, a)
			if i+1 < len(baseArgs) {
				i++
				kept = append(kept, baseArgs[i])
			}
			continue
		}
		if al == "-c" && i+1 < len(baseArgs) {
			hasC = true
			cmd = baseArgs[i+1]
			if i+2 < len(baseArgs) {
				tail = append(tail, baseArgs[i+2:]...)
			}
			break
		}
		if len(a) >= 2 && a[0] == '-' && a[1] != '-' {
			flags := a[1:]
			var remaining strings.Builder
			hasFL, hasFI, hasFC := false, false, false
			for j := 0; j < len(flags); j++ {
				switch flags[j] {
				case 'l':
					hasFL = true
				case 'i':
					hasFI = true
				case 'c':
					hasFC = true
				case 's':
					stdin = true
				default:
					remaining.WriteByte(flags[j])
				}
			}
			if remaining.Len() > 0 {
				kept = append(kept, "-"+remaining.String())
			}
			if hasFL {
				login = true
			}
			if hasFI {
				interactive = true
			}
			if hasFC && i+1 < len(baseArgs) {
				hasC = true
				cmd = baseArgs[i+1]
				if i+2 < len(baseArgs) {
					tail = append(tail, baseArgs[i+2:]...)
				}
				break
			}
			continue
		}
		if len(a) >= 2 && (a[0] == '-' || a[0] == '+') {
			kept = append(kept, a)
			continue
		}
		// First non-option operand (when -s is not active) is the script file path;
		// all subsequent arguments belong to that script, not to the shell itself.
		if !stdin {
			script = a
			if i+1 < len(baseArgs) {
				scriptArgs = append(scriptArgs, baseArgs[i+1:]...)
			}
			break
		}
		scriptArgs = append(scriptArgs, baseArgs[i:]...)
		break
	}
	return kept, cmd, tail, script, scriptArgs, hasC, stdin, noProfile, login, interactive
}
