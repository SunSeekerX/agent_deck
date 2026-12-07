//go:build windows

package termkit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
)

const profileDiscoveryCacheTTL = 15 * time.Second

var profileDiscoveryCache struct {
	mu       sync.Mutex
	key      string
	at       time.Time
	profiles []Profile
	meta     WTSettingsMeta
}

// InvalidateProfileDiscoveryCache 清空进程内终端 Profile 探测缓存，供用户手动刷新时触发全新扫描。
func InvalidateProfileDiscoveryCache() {
	profileDiscoveryCache.mu.Lock()
	profileDiscoveryCache.key = ""
	profileDiscoveryCache.at = time.Time{}
	profileDiscoveryCache.profiles = nil
	profileDiscoveryCache.meta = WTSettingsMeta{}
	profileDiscoveryCache.mu.Unlock()
}

func profileDiscoveryCacheKey(envs []envscan.Environment, opts ProfileDiscoveryOptions) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%t|%t|%t|", opts.IncludeWTFragments, opts.IncludeVS, opts.IncludeOpenSSH)
	b.WriteString(os.Getenv("LOCALAPPDATA"))
	b.WriteByte('|')
	b.WriteString(os.Getenv("USERPROFILE"))
	b.WriteByte('|')
	b.WriteString(os.Getenv("PROGRAMDATA"))
	b.WriteByte('|')
	b.WriteString(os.Getenv("ProgramFiles"))
	b.WriteByte('|')
	b.WriteString(os.Getenv("ProgramFiles(x86)"))
	b.WriteByte('|')
	b.WriteString(os.Getenv("PATH"))
	for _, e := range envs {
		if e.Kind == envscan.KindWSL {
			b.WriteByte('|')
			b.WriteString(e.ID)
			b.WriteByte(':')
			b.WriteString(e.Distro)
			b.WriteByte(':')
			b.WriteString(e.HomeDir)
		}
	}
	return b.String()
}

func cloneProfiles(in []Profile) []Profile {
	if len(in) == 0 {
		return nil
	}
	out := make([]Profile, len(in))
	for i, p := range in {
		if len(p.Args) > 0 {
			p.Args = append([]string(nil), p.Args...)
		}
		out[i] = p
	}
	return out
}

// DiscoverProfiles 自动发现本机 Windows Terminal Profiles、WT Fragments、系统 Shell、VS DevPrompt、OpenSSH 与 WSL 发行版
func DiscoverProfiles(envs []envscan.Environment) ([]Profile, WTSettingsMeta) {
	return DiscoverProfilesWithOptions(envs, ProfileDiscoveryOptions{
		IncludeWTFragments: true,
		IncludeVS:          true,
		IncludeOpenSSH:     true,
	})
}

// DiscoverProfilesWithOptions 按指定选项探测终端 Profile 并完整去重（进程内短 TTL 缓存 + 并发子探测，消除启动期跨模块重复磁盘扫描）
func DiscoverProfilesWithOptions(envs []envscan.Environment, opts ProfileDiscoveryOptions) ([]Profile, WTSettingsMeta) {
	cacheKey := profileDiscoveryCacheKey(envs, opts)
	profileDiscoveryCache.mu.Lock()
	if profileDiscoveryCache.key == cacheKey && len(profileDiscoveryCache.profiles) > 0 && time.Since(profileDiscoveryCache.at) < profileDiscoveryCacheTTL {
		cached := cloneProfiles(profileDiscoveryCache.profiles)
		metaCopy := profileDiscoveryCache.meta
		profileDiscoveryCache.mu.Unlock()
		return cached, metaCopy
	}
	profileDiscoveryCache.mu.Unlock()

	var (
		fragProfiles []Profile
		fragPatches  map[string]ProfilePatch
		pwshPaths    []string
		vsProfiles   []Profile
		sshProfiles  []Profile
		gitBashPath  string
		probeWG      sync.WaitGroup
	)
	if opts.IncludeWTFragments {
		probeWG.Add(1)
		go func() {
			defer probeWG.Done()
			fragProfiles, fragPatches, _ = DiscoverWTFragments()
		}()
	}
	probeWG.Add(2)
	go func() {
		defer probeWG.Done()
		pwshPaths = DiscoverPowerShellCorePaths()
		if opts.IncludeVS {
			vsProfiles = discoverVisualStudioProfilesWithPWSH(pwshPaths)
		}
	}()
	go func() {
		defer probeWG.Done()
		gitBashPath = findGitBashPath()
	}()
	if opts.IncludeOpenSSH {
		probeWG.Add(1)
		go func() {
			defer probeWG.Done()
			sshProfiles = DiscoverOpenSSHProfiles()
		}()
	}

	var result []Profile
	var meta WTSettingsMeta

	// 1. 优先读取本机 Windows Terminal 配置文件（Store 正式版 / Preview / 非打包版）
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		candidates := []string{
			filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState", "settings.json"),
			filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState", "settings.json"),
			filepath.Join(localAppData, "Microsoft", "Windows Terminal", "settings.json"),
			filepath.Join(localAppData, "Microsoft", "Windows Terminal Preview", "settings.json"),
		}
		for _, path := range candidates {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			parsed, parsedMeta, err := ParseWindowsTerminalSettings(string(raw), os.LookupEnv)
			if err != nil || len(parsed) == 0 {
				continue
			}
			parsedMeta.SettingsPath = path
			meta = parsedMeta
			for i := range parsed {
				parsed[i].Program = resolveWindowsProgram(parsed[i].Program)
			}
			result = append(result, parsed...)
			break
		}
	}

	probeWG.Wait()

	// 1.5 合并 Windows Terminal JSON Fragment Extensions（新建条目去重 + updates 补丁覆写）
	if opts.IncludeWTFragments {
		if len(fragProfiles) > 0 {
			existingGuids := map[string]bool{}
			existingIDs := map[string]bool{}
			for _, p := range result {
				if g := normalizeWTGuidKey(p.WTGuid); g != "" {
					existingGuids[g] = true
				}
				existingIDs[strings.ToLower(p.ID)] = true
			}
			for _, fp := range fragProfiles {
				g := normalizeWTGuidKey(fp.WTGuid)
				if (g != "" && existingGuids[g]) || existingIDs[strings.ToLower(fp.ID)] {
					continue
				}
				fp.Program = resolveWindowsProgram(fp.Program)
				result = append(result, fp)
				if g != "" {
					existingGuids[g] = true
				}
				existingIDs[strings.ToLower(fp.ID)] = true
			}
		}
		if len(fragPatches) > 0 {
			result = ApplyProfilePatches(result, fragPatches)
			for i := range result {
				result[i].Program = resolveWindowsProgram(result[i].Program)
			}
		}
	}

	// 记录已存在的 Shell/WSL/ID/Name/可执行路径，避免重复追加
	seenShell := map[string]bool{}
	seenDistro := map[string]bool{}
	seenID := map[string]bool{}
	seenName := map[string]bool{}
	seenProg := map[string]bool{}
	hasDefault := false
	for _, p := range result {
		if p.IsDefault {
			hasDefault = true
		}
		seenID[strings.ToLower(p.ID)] = true
		seenName[strings.ToLower(strings.TrimSpace(p.Name))] = true
		if p.Kind == "wsl" && p.Distro != "" {
			seenDistro[strings.ToLower(p.Distro)] = true
		} else {
			seenShell[detectShellFamily(p.Program)] = true
			if prog := strings.TrimSpace(p.Program); prog != "" {
				seenProg[strings.ToLower(filepath.Clean(prog))] = true
			}
		}
	}

	// 2. 多渠道补充本机 PowerShell Core / Windows PowerShell / CMD / Git Bash
	for _, pwsh := range pwshPaths {
		norm := strings.ToLower(filepath.Clean(pwsh))
		if seenProg[norm] {
			continue
		}
		if !seenShell["pwsh"] {
			name := pwshProfileDisplayName(pwsh, false)
			result = append(result, Profile{
				ID:           "builtin:pwsh",
				Name:         name,
				Source:       "builtin",
				OriginSource: "Windows.Terminal.PowershellCore",
				Kind:         "windows",
				Program:      pwsh,
				Args:         []string{"-NoLogo"},
				OSFamily:     "windows11",
			})
			seenShell["pwsh"] = true
			seenProg[norm] = true
			seenID["builtin:pwsh"] = true
			seenName[strings.ToLower(name)] = true
			continue
		}
		// 发现多版本 / 额外渠道（如 Preview / .NET Tool / Scoop）时自动补充
		name := pwshProfileDisplayName(pwsh, true)
		baseID := "pwsh:" + sanitizeProfileSlug(name)
		id := baseID
		for seq := 2; seenID[strings.ToLower(id)]; seq++ {
			id = fmt.Sprintf("%s_%d", baseID, seq)
		}
		result = append(result, Profile{
			ID:           id,
			Name:         name,
			Source:       "builtin",
			OriginSource: "Windows.Terminal.PowershellCore",
			Kind:         "windows",
			Program:      pwsh,
			Args:         []string{"-NoLogo"},
			OSFamily:     "windows11",
		})
		seenProg[norm] = true
		seenID[strings.ToLower(id)] = true
		seenName[strings.ToLower(name)] = true
	}
	if !seenShell["powershell"] {
		psPath := resolveWindowsProgram("powershell.exe")
		result = append(result, Profile{
			ID:       "builtin:powershell",
			Name:     "Windows PowerShell",
			Source:   "builtin",
			Kind:     "windows",
			Program:  psPath,
			Args:     []string{"-NoLogo"},
			OSFamily: "windows11",
		})
		seenShell["powershell"] = true
		seenID["builtin:powershell"] = true
		seenName["windows powershell"] = true
	}
	if !seenShell["cmd"] {
		cmdPath := resolveWindowsProgram("cmd.exe")
		result = append(result, Profile{
			ID:       "builtin:cmd",
			Name:     "命令提示符 (CMD)",
			Source:   "builtin",
			Kind:     "windows",
			Program:  cmdPath,
			OSFamily: "windows11",
		})
		seenShell["cmd"] = true
		seenID["builtin:cmd"] = true
		seenName["命令提示符 (cmd)"] = true
	}
	if !seenShell["bash"] {
		if gitBashPath != "" {
			result = append(result, Profile{
				ID:       "builtin:git-bash",
				Name:     "Git Bash",
				Source:   "builtin",
				Kind:     "windows",
				Program:  gitBashPath,
				Args:     []string{"--login", "-i"},
				OSFamily: "windows11",
			})
			seenID["builtin:git-bash"] = true
			seenName["git bash"] = true
		}
	}

	// 3. 合并 envscan 已扫描到的全部 WSL 发行版
	for _, env := range envs {
		if env.Kind != envscan.KindWSL || strings.TrimSpace(env.Distro) == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(env.Distro))
		if seenDistro[key] {
			continue
		}
		seenDistro[key] = true
		user := extractWSLUserFromEnv(env)
		args := []string{"-d", env.Distro}
		if user != "" {
			args = append(args, "-u", user)
		}
		id := "wsl:" + key
		name := firstNonEmpty(env.Label, "WSL · "+env.Distro)
		result = append(result, Profile{
			ID:       id,
			Name:     name,
			Source:   "wsl",
			Kind:     "wsl",
			Program:  "wsl.exe",
			Args:     args,
			Distro:   env.Distro,
			User:     user,
			OSFamily: firstNonEmpty(env.OSFamily, inferOSFamilyFromName(env.Distro)),
		})
		seenID[strings.ToLower(id)] = true
		seenName[strings.ToLower(name)] = true
	}

	// 4. 自动发现 Visual Studio Developer Command Prompt / PowerShell
	if opts.IncludeVS {
		for _, vp := range vsProfiles {
			idKey := strings.ToLower(vp.ID)
			nameKey := strings.ToLower(strings.TrimSpace(vp.Name))
			if seenID[idKey] || seenName[nameKey] {
				continue
			}
			seenID[idKey] = true
			seenName[nameKey] = true
			result = append(result, vp)
		}
	}

	// 5. 自动发现 OpenSSH ~/.ssh/config 动态终端 Profile
	if opts.IncludeOpenSSH {
		for _, sp := range sshProfiles {
			idKey := strings.ToLower(sp.ID)
			nameKey := strings.ToLower(strings.TrimSpace(sp.Name))
			if seenID[idKey] || seenName[nameKey] {
				continue
			}
			seenID[idKey] = true
			seenName[nameKey] = true
			result = append(result, sp)
		}
	}

	if !hasDefault && len(result) > 0 {
		result[0].IsDefault = true
	}
	profileDiscoveryCache.mu.Lock()
	profileDiscoveryCache.key = cacheKey
	profileDiscoveryCache.at = time.Now()
	profileDiscoveryCache.profiles = cloneProfiles(result)
	profileDiscoveryCache.meta = meta
	profileDiscoveryCache.mu.Unlock()
	return result, meta
}

func discoverVisualStudioProfilesWithPWSH(pwshPaths []string) []Profile {
	roots := []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
	}
	cmdExe := resolveWindowsProgram("cmd.exe")
	psExe := ""
	if len(pwshPaths) > 0 {
		psExe = pwshPaths[0]
	} else {
		psExe = resolveWindowsProgram("powershell.exe")
	}
	return discoverVisualStudioProfilesInRoots(roots, cmdExe, psExe)
}

func resolveWindowsProgram(program string) string {
	p := strings.TrimSpace(program)
	if p == "" {
		return ""
	}
	if strings.ContainsAny(p, `/\`) {
		return p
	}
	if found, err := exec.LookPath(p); err == nil {
		return found
	}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		switch strings.ToLower(p) {
		case "cmd", "cmd.exe":
			cand := filepath.Join(sysRoot, "System32", "cmd.exe")
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		case "powershell", "powershell.exe":
			cand := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	return p
}

func findGitBashPath() string {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"),
	}
	for _, c := range candidates {
		if c != "" {
			if info, err := os.Stat(c); err == nil && !info.IsDir() {
				return c
			}
		}
	}
	return ""
}

func defaultFallbackShell() string {
	if pwshs := DiscoverPowerShellCorePaths(); len(pwshs) > 0 {
		return pwshs[0]
	}
	if pwsh, err := exec.LookPath("pwsh.exe"); err == nil {
		return pwsh
	}
	return resolveWindowsProgram("powershell.exe")
}

func fallbackDefaultProfile() Profile {
	prog := defaultFallbackShell()
	name := "Windows PowerShell"
	if detectShellFamily(prog) == "pwsh" {
		name = "PowerShell 7"
	}
	return Profile{
		ID:        "builtin:default",
		Name:      name,
		Source:    "builtin",
		Kind:      "windows",
		Program:   prog,
		Args:      []string{"-NoLogo"},
		OSFamily:  "windows11",
		IsDefault: true,
	}
}
