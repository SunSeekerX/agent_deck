package registry

import (
	"errors"
	"os"
	"os/exec"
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
		idx  int
		env  envscan.Environment
		spec AgentSpec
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
					builtInResults[job.idx] = discoverSingleAgent(job.env, job.spec, pathOverrides, procSnapshot, appSnapshot, realHomeClean)
				}
			}()
		}

		idx := 0
		for _, env := range envs {
			for _, spec := range specs {
				jobs <- scanJob{idx: idx, env: env, spec: spec}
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
	override := resolveAgentOverride(env, spec.ID, pathOverrides)
	files := make([]DiscoveredFile, 0, len(spec.ConfigFiles))
	primaryPath := ""
	anyExists := false

	for _, cf := range spec.ConfigFiles {
		df := probeConfigFile(env, cf, override)
		if df.Exists {
			anyExists = true
		}
		if cf.Primary && primaryPath == "" {
			primaryPath = df.AbsPath
		}
		files = append(files, df)
	}
	if primaryPath == "" && len(files) > 0 {
		primaryPath = files[0].AbsPath
	}

	isHostEnv := isHostEnvironment(env, realHomeClean)
	isExtension := strings.EqualFold(strings.TrimSpace(spec.Category), "Extension")
	var runningPIDs []int
	if isHostEnv && len(spec.ProcessNames) > 0 {
		runningPIDs = matchRunningPIDsForSpec(procSnapshot, spec)
	}

	probe := probeAgentInstallRuntime(env, spec, files, primaryPath, runningPIDs, isHostEnv, procSnapshot, appSnapshot)

	// 插件类 Agent（如 Cline / Roo / Continue）共用宿主编辑器进程（Code.exe），绝不能把宿主运行或安装当成插件已安装证据
	installed := anyExists
	if !installed && probe.HasCLI {
		installed = true
	}
	if !installed && !isExtension {
		installed = len(runningPIDs) > 0 || probe.HasDesktopApp
	}
	if !installed {
		installed = detectInstalledByDirsOrCLI(env, spec, primaryPath, isHostEnv)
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

func detectInstalledByDirsOrCLI(env envscan.Environment, spec AgentSpec, primaryPath string, isHostEnv bool) bool {
	if spec.ID == "antigravity" {
		if isExistingDir(env.JoinHome(".gemini", "antigravity-cli")) || isExistingDir(env.JoinHome(".gemini", "antigravity")) {
			return true
		}
	} else if spec.ID != "gemini" && primaryPath != "" {
		parent := filepath.Dir(primaryPath)
		if isDedicatedAgentDir(parent, env) && isExistingDir(parent) {
			return true
		}
	}

	if isHostEnv && strings.TrimSpace(spec.CLICommand) != "" {
		if _, err := exec.LookPath(spec.CLICommand); err == nil {
			return true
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
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}
