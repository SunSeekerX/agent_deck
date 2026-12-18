package registry

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// DiscoverAll 并发扫描全部环境与内置 Agent，并将用户自定义配置纳入 TierCustom 列表
func DiscoverAll(envs []envscan.Environment, customEntries []appcfg.CustomConfigEntry, pathOverrides map[string]string) []DiscoveredAgent {
	specs := Catalog()
	procSnapshot := snapshotRunningProcesses()
	appSnapshot := snapshotInstalledDesktopApps()
	realHome, _ := os.UserHomeDir()
	realHomeClean := cleanComparePath(realHome)

	type scanJob struct {
		idx        int
		env        envscan.Environment
		spec       AgentSpec
		extensions map[string]string
	}

	totalBuiltIn := len(envs) * len(specs)
	builtInResults := make([]DiscoveredAgent, totalBuiltIn)

	if totalBuiltIn > 0 {
		workerCount := runtime.NumCPU() * 2
		if workerCount < 4 {
			workerCount = 4
		}
		if workerCount > 16 {
			workerCount = 16
		}
		if workerCount > totalBuiltIn {
			workerCount = totalBuiltIn
		}

		jobs := make(chan scanJob, totalBuiltIn)
		var wg sync.WaitGroup
		for w := 0; w < workerCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobs {
					builtInResults[job.idx] = discoverAgentWithExtensions(job.env, job.spec, pathOverrides, procSnapshot, appSnapshot, realHomeClean, job.extensions)
				}
			}()
		}

		idx := 0
		for _, env := range envs {
			extensions := installedExtensions(env, specs)
			for _, spec := range specs {
				jobs <- scanJob{idx: idx, env: env, spec: spec, extensions: extensions}
				idx++
			}
		}
		close(jobs)
		wg.Wait()
	}

	customResults := make([]DiscoveredAgent, 0, len(customEntries))
	for _, entry := range customEntries {
		customResults = append(customResults, discoverCustomEntry(entry, envs))
	}

	out := make([]DiscoveredAgent, 0, len(builtInResults)+len(customResults))
	out = append(out, builtInResults...)
	out = append(out, customResults...)
	return out
}

func discoverSingleAgent(
	env envscan.Environment,
	spec AgentSpec,
	pathOverrides map[string]string,
	procSnapshot map[string][]int,
	appSnapshot *installedDesktopSnapshot,
	realHomeClean string,
) DiscoveredAgent {
	return discoverAgentWithExtensions(env, spec, pathOverrides, procSnapshot, appSnapshot, realHomeClean, installedExtensions(env, []AgentSpec{spec}))
}

func discoverAgentWithExtensions(env envscan.Environment, spec AgentSpec, pathOverrides map[string]string, procSnapshot map[string][]int, appSnapshot *installedDesktopSnapshot, realHomeClean string, extensions map[string]string) DiscoveredAgent {
	override := resolveAgentOverride(env, spec.ID, pathOverrides)
	files := make([]DiscoveredFile, 0, len(spec.ConfigFiles))
	primaryPath := ""
	primaryShared := false
	anyExists := false
	anyOwnFileExists := false

	for _, cf := range spec.ConfigFiles {
		df := probeConfigFile(env, cf, override)
		if df.Exists {
			anyExists = true
			if !cf.SharedWithSibling {
				anyOwnFileExists = true
			}
		}
		if cf.Primary && primaryPath == "" {
			primaryPath = df.AbsPath
			primaryShared = cf.SharedWithSibling
		}
		files = append(files, df)
	}
	if primaryPath == "" && len(files) > 0 {
		primaryPath = files[0].AbsPath
		primaryShared = files[0].Spec.SharedWithSibling
	}

	isHostEnv := isHostEnvironment(env, realHomeClean)
	isExtension := strings.EqualFold(strings.TrimSpace(spec.Category), "Extension")
	isDeskOrIDE := isDesktopOrIDECategory(spec.Category)
	var runningPIDs []int
	if isHostEnv && len(spec.ProcessNames) > 0 {
		runningPIDs = matchRunningPIDsForSpec(procSnapshot, spec)
	}

	probe := probeAgentInstallRuntime(env, spec, files, primaryPath, runningPIDs, isHostEnv, procSnapshot, appSnapshot)

	// 严格单形态安装判定：
	// 1) IDE/Desktop 在非宿主环境（如 WSL/SSH）绝不因为兄弟 CLI 的共享配置被误判已安装（除非用户显式路径覆盖且自有文件存在）；
	// 2) IDE/Desktop 在宿主环境仅凭自身专属配置、真实桌面程序或运行中桌面进程判定，绝不受兄弟 CLI 共享配置污染；
	// 3) 插件类 Agent（如 Cline / Roo / Continue）共用宿主编辑器进程（Code.exe），绝不能把宿主运行或安装当成插件已安装证据。
	var installed bool
	if isDeskOrIDE {
		if !isHostEnv {
			installed = override != "" && anyOwnFileExists
		} else {
			installed = anyOwnFileExists || probe.HasDesktopApp || len(runningPIDs) > 0
		}
	} else {
		installed = anyOwnFileExists || (override != "" && anyExists)
		if version, registered := extensions[spec.ID]; isExtension && registered {
			installed = true
			probe.AppVersion = version
		}
		if !installed && probe.HasCLI {
			installed = true
		}
		if !installed && !isExtension {
			installed = len(runningPIDs) > 0 || probe.HasDesktopApp
		}
		if !installed {
			installed = detectInstalledByDirsOrCLI(env, spec, primaryPath, primaryShared, isHostEnv)
		}
	}
	if !installed {
		runningPIDs = nil
	}

	agent := DiscoveredAgent{
		Key:               env.ID + ":" + spec.ID,
		Spec:              spec,
		Env:               env,
		Installed:         installed,
		InstallKind:       probe.Kind,
		HasDesktopApp:     probe.HasDesktopApp,
		AppExePath:        probe.AppExePath,
		AppDisplayName:    probe.AppDisplayName,
		AppVersion:        probe.AppVersion,
		HasCLI:            probe.HasCLI,
		CLIPath:           probe.CLIPath,
		Running:           len(runningPIDs) > 0,
		RunningPIDs:       runningPIDs,
		Files:             files,
		PrimaryConfigPath: primaryPath,
	}

	if anyExists {
		agent.Visual = ReadVisualConfig(agent)
	}
	if installed {
		agent.OAuth = DetectOAuthAccount(env, spec.ID)
		agent.AuthInfo = DetectEndpointAuth(agent)
		RefreshAgentConfigFingerprint(&agent)
	}
	return agent
}

func discoverCustomEntry(entry appcfg.CustomConfigEntry, envs []envscan.Environment) DiscoveredAgent {
	env := matchCustomEnvironment(entry.EnvironmentID, envs)
	absPath := resolveCustomPath(entry.Path, env)
	fmtType := formats.Format(strings.ToLower(strings.TrimSpace(entry.Format)))
	if fmtType == "" {
		fmtType = formats.Detect(absPath)
	}

	name := strings.TrimSpace(entry.Name)
	if name == "" {
		name = filepath.Base(absPath)
	}
	vendor := strings.TrimSpace(entry.Group)
	if vendor == "" {
		vendor = i18n.T("t_err_discovery_custom_vendor")
	}

	reloadKind := ReloadManual
	reloadHint := strings.TrimSpace(entry.Notes)
	reloadCmd := strings.TrimSpace(entry.ReloadCommand)
	if reloadCmd != "" {
		reloadKind = ReloadCLIRestart
		if reloadHint == "" {
			reloadHint = i18n.Tf("t_err_discovery_custom_reload_cmd_hint", i18n.Args{"cmd": reloadCmd})
		}
	} else if reloadHint == "" {
		reloadHint = i18n.T("t_err_discovery_custom_reload_manual_hint")
	}

	fileSpec := ConfigFileSpec{
		Role:            "config",
		Label:           filepath.Base(absPath),
		RelPath:         absPath,
		BaseDir:         "absolute",
		Format:          fmtType,
		Editable:        true,
		ContainsSecrets: true,
		Primary:         true,
	}
	df := statDiscoveredFile(fileSpec, absPath, fmtType)

	specID := "custom:" + strings.TrimSpace(entry.ID)
	spec := AgentSpec{
		ID:          specID,
		Name:        name,
		Vendor:      vendor,
		Category:    "Custom",
		Tier:        TierCustom,
		ReloadKind:  reloadKind,
		ReloadHint:  reloadHint,
		CLICommand:  reloadCmd,
		ConfigFiles: []ConfigFileSpec{fileSpec},
		MCPTarget:   false,
	}

	entryCopy := entry
	hasCLI := reloadCmd != ""
	agent := DiscoveredAgent{
		Key:               env.ID + ":" + specID,
		Spec:              spec,
		Env:               env,
		Installed:         df.Exists,
		InstallKind:       classifyInstallKind(spec, false, hasCLI),
		HasCLI:            hasCLI,
		Files:             []DiscoveredFile{df},
		PrimaryConfigPath: absPath,
		CustomEntry:       &entryCopy,
	}
	if df.Exists {
		agent.Visual = ReadVisualConfig(agent)
		agent.AuthInfo = DetectEndpointAuth(agent)
		RefreshAgentConfigFingerprint(&agent)
	}
	return agent
}

func probeConfigFile(env envscan.Environment, cf ConfigFileSpec, override string) DiscoveredFile {
	if override != "" && cf.Primary {
		absPath := resolveOverrideTarget(override, cf)
		fmtType := cf.Format
		if detected := formats.Detect(absPath); detected != formats.FormatText {
			fmtType = detected
		}
		return statDiscoveredFile(cf, absPath, fmtType)
	}

	primaryAbs := joinSpecPath(env, cf.BaseDir, cf.RelPath)
	primaryDF := statDiscoveredFile(cf, primaryAbs, cf.Format)
	if primaryDF.Exists || len(cf.AltRelPaths) == 0 {
		return primaryDF
	}

	for _, altRel := range cf.AltRelPaths {
		altAbs := joinSpecPath(env, cf.BaseDir, altRel)
		if altAbs == "" {
			continue
		}
		altFmt := formats.Detect(altAbs)
		if altFmt == formats.FormatText && cf.Format != "" {
			altFmt = cf.Format
		}
		altDF := statDiscoveredFile(cf, altAbs, altFmt)
		if altDF.Exists {
			return altDF
		}
	}
	return primaryDF
}

func statDiscoveredFile(spec ConfigFileSpec, absPath string, fmtType formats.Format) DiscoveredFile {
	df := DiscoveredFile{
		Spec:    spec,
		AbsPath: absPath,
		Format:  fmtType,
	}
	if absPath == "" {
		return df
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			df.ReadError = err.Error()
		}
		return df
	}
	if info.IsDir() {
		return df
	}
	df.Exists = true
	df.Size = info.Size()
	df.ModTime = info.ModTime().UTC()
	return df
}

func resolveAgentOverride(env envscan.Environment, agentID string, overrides map[string]string) string {
	if len(overrides) == 0 {
		return ""
	}
	if v := strings.TrimSpace(overrides[env.ID+":"+agentID]); v != "" {
		return v
	}
	if env.IsPrimary {
		if v := strings.TrimSpace(overrides[agentID]); v != "" {
			return v
		}
	}
	return ""
}

func resolveOverrideTarget(override string, cf ConfigFileSpec) string {
	clean := filepath.Clean(override)
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		return filepath.Join(clean, filepath.Base(filepath.FromSlash(cf.RelPath)))
	}
	base := filepath.Base(clean)
	if filepath.Ext(base) == "" && base != ".env" && !strings.HasPrefix(base, ".env.") {
		return filepath.Join(clean, filepath.Base(filepath.FromSlash(cf.RelPath)))
	}
	return clean
}

func joinSpecPath(env envscan.Environment, baseDir, relPath string) string {
	rel := strings.TrimSpace(relPath)
	if rel == "" {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch strings.ToLower(strings.TrimSpace(baseDir)) {
	case "home":
		return env.JoinHome(parts...)
	case "appdata":
		return env.JoinAppData(parts...)
	case "local_appdata", "localappdata":
		return env.JoinLocalAppData(parts...)
	case "claurst":
		return resolveClaurstPath(env)
	case "platform_config":
		if env.Kind == envscan.KindWindows {
			return env.JoinAppData(parts...)
		}
		if env.OSFamily == "macos" {
			return env.JoinHome(append([]string{"Library", "Preferences"}, parts...)...)
		}
		return env.JoinXDGConfig(parts...)
	case "warp_cli":
		return warpCLIConfigPath(env, rel)
	case "xdg_config":
		return env.JoinXDGConfig(parts...)
	case "xdg_data":
		return env.JoinXDGData(parts...)
	case "absolute":
		return filepath.Clean(rel)
	default:
		return env.JoinHome(parts...)
	}
}

func warpCLIConfigPath(env envscan.Environment, file string) string {
	if env.OSFamily == "macos" {
		return env.JoinHome(".warp_cli", file)
	}
	var stable, oss string
	if env.Kind == envscan.KindWindows {
		stable = env.JoinLocalAppData("warp", "Warp", "config", "cli", file)
		oss = env.JoinLocalAppData("warp", "WarpOss", "config", "cli", file)
	} else {
		stable = env.JoinXDGConfig("warp-terminal", "cli", file)
		oss = env.JoinXDGConfig("warp-oss", "cli", file)
	}
	if !fileExists(stable) && (fileExists(oss) || (!isExistingDir(filepath.Dir(stable)) && isExistingDir(filepath.Dir(oss)))) {
		return oss
	}
	return stable
}

func AgentFilePath(env envscan.Environment, agentID, role string) string {
	spec, ok := FindSpec(agentID)
	if !ok {
		return ""
	}
	for _, cf := range spec.ConfigFiles {
		if cf.Role == role || (role == "" && cf.Primary) {
			if len(cf.AltRelPaths) == 0 {
				return joinSpecPath(env, cf.BaseDir, cf.RelPath)
			}
			return probeConfigFile(env, cf, "").AbsPath
		}
	}
	return ""
}

func detectInstalledByDirsOrCLI(env envscan.Environment, spec AgentSpec, primaryPath string, primaryShared bool, _ bool) bool {
	if isDesktopOrIDECategory(spec.Category) {
		return false
	}
	switch spec.ID {
	case "antigravity_cli":
		// ~/.gemini/antigravity 由 Antigravity IDE 使用，绝不能作为 CLI 已安装依据
		return isExistingDir(env.JoinHome(".gemini", "antigravity-cli"))
	case "kiro_cli":
		return kiroCLIDBPath(env) != ""
	case "gemini", "cursor_cli", "zcode_cli", "trae_cli", "qoder_cli", "amp", "auggie", "mimo_code", "kilo_cli", "zeroclaw":
		// 这些 CLI 与兄弟 IDE/桌面端/扩展共享父目录或配置文件（如 ~/.gemini、~/.cursor、~/.zcode、~/.trae、~/.qoder、~/.config/amp、~/.augment、~/.config/mimocode、~/.config/kilo、~/.zeroclaw），
		// 绝不能凭共享目录或共享配置存在误判 CLI 已安装，必须依赖专属配置文件或真实 CLI 可执行文件探测。
		return false
	default:
		if !primaryShared && primaryPath != "" {
			parent := filepath.Dir(primaryPath)
			if isDedicatedAgentDir(parent, env) && isExistingDir(parent) {
				return true
			}
		}
	}
	return false
}

func isDedicatedAgentDir(dir string, env envscan.Environment) bool {
	cleanDir := cleanComparePath(dir)
	if cleanDir == "" {
		return false
	}
	roots := []string{
		env.HomeDir,
		env.AppDataDir,
		env.LocalAppDataDir,
		env.XDGConfigDir,
		env.XDGDataDir,
		filepath.Join(env.HomeDir, ".config"),
		filepath.Join(env.HomeDir, ".local", "share"),
	}
	for _, root := range roots {
		if cleanComparePath(root) == cleanDir {
			return false
		}
	}
	return true
}

func isHostEnvironment(env envscan.Environment, realHomeClean string) bool {
	if !env.IsPrimary || env.Kind == envscan.KindWSL || env.Kind == envscan.KindSSH {
		return false
	}
	if realHomeClean == "" {
		return false
	}
	return cleanComparePath(env.HomeDir) == realHomeClean
}

func matchCustomEnvironment(envID string, envs []envscan.Environment) envscan.Environment {
	target := strings.TrimSpace(envID)
	if target != "" {
		for _, env := range envs {
			if strings.EqualFold(env.ID, target) {
				return env
			}
		}
	}
	for _, env := range envs {
		if env.IsPrimary {
			return env
		}
	}
	if len(envs) > 0 {
		return envs[0]
	}
	return envscan.Environment{
		ID:        "local",
		Kind:      envscan.KindWindows,
		Label:     i18n.T("t_err_discovery_local_env"),
		IsPrimary: true,
		Available: true,
	}
}

func resolveCustomPath(rawPath string, env envscan.Environment) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ""
	}
	if envscan.IsWSLPath(trimmed) || filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		rest := strings.TrimPrefix(strings.TrimPrefix(trimmed, "~/"), `~\`)
		parts := strings.Split(filepath.ToSlash(rest), "/")
		return env.JoinHome(parts...)
	}
	if env.HomeDir != "" {
		parts := strings.Split(filepath.ToSlash(trimmed), "/")
		return env.JoinHome(parts...)
	}
	return filepath.Clean(trimmed)
}

func isExistingDir(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func cleanComparePath(p string) string {
	return cleanComparePathForOS(p, runtime.GOOS == "windows")
}

func cleanComparePathForOS(p string, isWindows bool) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if isWindows {
		// WSL UNC 路径（\\wsl.localhost\<distro>\...、\\wsl$\<distro>\... 或 \\?\UNC\wsl...）
		// 映射到区分大小写的 Linux ext4 文件系统：仅对 UNC 主机名与发行版名小写归一，
		// 严格保留 Linux 路径尾段大小写，避免 /home/Alice 与 /home/alice 共享缓存键或被错误去重。
		if wslKey, ok := normalizeWSLUNCComparePath(trimmed); ok {
			return wslKey
		}
		// POSIX 绝对路径（如 /home/Alice/...）保持原样大小写。
		if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
			return filepath.Clean(trimmed)
		}
		return strings.ToLower(filepath.Clean(trimmed))
	}
	return filepath.Clean(trimmed)
}

func normalizeWSLUNCComparePath(raw string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), "/", `\`)
	low := strings.ToLower(norm)
	var host, rest string
	switch {
	case strings.HasPrefix(low, `\\?\unc\wsl.localhost\`):
		host = `\\wsl.localhost\`
		rest = norm[len(`\\?\unc\wsl.localhost\`):]
	case strings.HasPrefix(low, `\\?\unc\wsl$\`):
		host = `\\wsl$\`
		rest = norm[len(`\\?\unc\wsl$\`):]
	case strings.HasPrefix(low, `\\wsl.localhost\`):
		host = `\\wsl.localhost\`
		rest = norm[len(`\\wsl.localhost\`):]
	case strings.HasPrefix(low, `\\wsl$\`):
		host = `\\wsl$\`
		rest = norm[len(`\\wsl$\`):]
	default:
		return "", false
	}
	rest = strings.TrimLeft(rest, `\`)
	if rest == "" {
		return strings.TrimRight(host, `\`), true
	}
	sep := strings.IndexByte(rest, '\\')
	if sep < 0 {
		return host + strings.ToLower(rest), true
	}
	distro := strings.ToLower(rest[:sep])
	tail := rest[sep+1:]
	// 规范化 Linux 尾段中的 "." / ".." 与多余分隔符，同时保持所有路径段大小写不变。
	cleanTail := strings.ReplaceAll(filepath.Clean("/"+strings.ReplaceAll(tail, `\`, "/")), "/", `\`)
	cleanTail = strings.TrimLeft(cleanTail, `\`)
	if cleanTail == "" {
		return host + distro, true
	}
	return host + distro + `\` + cleanTail, true
}
