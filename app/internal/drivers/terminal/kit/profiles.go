package termkit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

// Profile 描述一个可在内嵌终端或外部 Windows Terminal 中启动的 Shell 环境配置
type Profile struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Source      string   `json:"source"` // wt | wsl | builtin
	Kind        string   `json:"kind"`   // windows | wsl | unix
	CommandLine string   `json:"commandLine,omitempty"`
	Program     string   `json:"program"`
	Args        []string `json:"args,omitempty"`
	StartingDir string   `json:"startingDir,omitempty"`
	Distro      string   `json:"distro,omitempty"`
	User        string   `json:"user,omitempty"`
	OSFamily    string   `json:"osFamily,omitempty"`
	WTGuid      string   `json:"wtGuid,omitempty"`
	WTName      string   `json:"wtName,omitempty"`
	IsDefault   bool     `json:"isDefault,omitempty"`
}

// WTSettingsMeta 保存从 Windows Terminal settings.json 提取的附加元信息
type WTSettingsMeta struct {
	SettingsPath string
	DefaultGUID  string
	DefaultFont  string
	FontSize     float32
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
	profiles := make([]Profile, 0, len(doc.Profiles.List))

	for i, entry := range doc.Profiles.List {
		if entry.Hidden {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		cmdline := strings.TrimSpace(entry.Commandline)
		source := strings.ToLower(strings.TrimSpace(entry.Source))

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
			kind = "wsl"
			osFamily = inferOSFamilyFromName(firstNonEmpty(distro, name))
		}

		guid := strings.TrimSpace(entry.GUID)
		id := "wt:" + strings.ToLower(guid)
		if guid == "" {
			id = fmt.Sprintf("wt:idx-%d-%s", i, strings.ToLower(strings.ReplaceAll(name, " ", "-")))
		}

		isDefault := meta.DefaultGUID != "" && guid != "" && strings.EqualFold(guid, meta.DefaultGUID)
		profiles = append(profiles, Profile{
			ID:          id,
			Name:        name,
			Source:      "wt",
			Kind:        kind,
			CommandLine: expandedCmd,
			Program:     program,
			Args:        args,
			StartingDir: startDir,
			Distro:      distro,
			OSFamily:    osFamily,
			WTGuid:      guid,
			WTName:      name,
			IsDefault:   isDefault,
		})
	}
	return deduplicateProfiles(profiles), meta, nil
}

// deduplicateProfiles 去除指向同一 WSL 发行版的重复条目（优先保留 IsDefault 与带显式命令行的条目）
func deduplicateProfiles(in []Profile) []Profile {
	seenDistro := map[string]int{}
	out := make([]Profile, 0, len(in))
	for _, p := range in {
		if p.Kind == "wsl" && p.Distro != "" {
			key := strings.ToLower(strings.TrimSpace(p.Distro))
			if prevIdx, exists := seenDistro[key]; exists {
				if p.IsDefault && !out[prevIdx].IsDefault {
					out[prevIdx] = p
				}
				continue
			}
			seenDistro[key] = len(out)
		}
		out = append(out, p)
	}
	return out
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
	ExitOnComplete bool // 命令结束即退出终端进程（供常驻开发服务准确触发 OnExit 与退出码）
	StrictWorkDir  bool // 禁止在目录不存在时回退到父目录或用户主目录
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
	if opts.StrictWorkDir {
		// 登录配置可能改变 cwd；启动用户命令前重新校验，目录失效时禁止回退执行。
		quotedDir := "'" + strings.ReplaceAll(unixDir, "'", "'\"'\"'") + "'"
		shellCmd := "cd -- " + quotedDir + " || exit $?\n" + command
		if command != "" && opts.ExitOnComplete {
			args = append(args, "--", "bash", "-lc", shellCmd)
		} else {
			shellCmd += "\n" + `exec "${SHELL:-/bin/bash}" -i`
			args = append(args, "--", "bash", "-lic", shellCmd)
		}
	} else if command != "" {
		if opts.ExitOnComplete {
			args = append(args, "--", "bash", "-lc", command)
		} else {
			shellCmd := command + `; exec "${SHELL:-/bin/bash}" -i`
			args = append(args, "--", "bash", "-lic", shellCmd)
		}
	}

	displayDir := unixDir
	if displayDir == "" {
		displayDir = "~"
	}
	osFam := firstNonEmpty(prof.OSFamily, env.OSFamily, inferOSFamilyFromName(distro))
	profName := firstNonEmpty(prof.Name, "WSL · "+distro, "WSL")

	return LaunchSpec{
		Command:     append([]string{prog}, args...),
		Dir:         "", // WSL 路径归属 Linux 侧，通过 --cd 传递，不传给 Windows CreateProcess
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

	cmdSlice := []string{prog}
	if command == "" {
		cmdSlice = append(cmdSlice, baseArgs...)
	} else {
		switch detectShellFamily(prog) {
		case "pwsh", "powershell":
			if opts.ExitOnComplete {
				// 用户命令可能以行注释结束，闭合括号与退出状态处理必须另起一行。
				wrapped := "& {\n" + command + "\n}\n$__ad_ok = $?\nif ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\nif (-not $__ad_ok) { exit 1 }"
				cmdSlice = append(cmdSlice, "-NoLogo", "-Command", wrapped)
			} else {
				cmdSlice = append(cmdSlice, "-NoLogo", "-NoExit", "-Command", command)
			}
		case "cmd":
			if opts.ExitOnComplete {
				cmdSlice = append(cmdSlice, "/C", command)
			} else {
				cmdSlice = append(cmdSlice, "/K", command)
			}
		case "bash", "zsh", "sh":
			if opts.ExitOnComplete {
				cmdSlice = append(cmdSlice, "-lc", command)
			} else {
				shellCmd := command + `; exec "${SHELL:-/bin/bash}" -i`
				cmdSlice = append(cmdSlice, "-lic", shellCmd)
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
