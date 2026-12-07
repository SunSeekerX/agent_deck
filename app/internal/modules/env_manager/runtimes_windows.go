//go:build windows

package envmgr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	winreg "golang.org/x/sys/windows/registry"
)

// ManagedRuntimesRoot 返回 AgentDeck 托管的运行时下载与解压根目录：
// 便携/开发/自定义模式严格收口至 <DataRoot>\runtimes，标准安装模式使用 %LOCALAPPDATA%\agent_deck\runtimes。
func ManagedRuntimesRoot() string {
	return appcfg.ManagedRuntimesDir()
}

// DiscoverRuntimeGroups 并发深度扫描 Windows 本机所有主流开发语言与工具链的多版本实例
func DiscoverRuntimeGroups(ctx context.Context, env envscan.Environment, winEnv WinEnvState, extraScanDirs []string) []RuntimeGroup {
	if _, hasScope := ctx.Value(toolVersionCacheCtxKey{}).(*toolVersionCache); !hasScope {
		InvalidateToolVersionCache()
		ctx = withToolVersionCache(ctx)
	}
	pathSet := map[string]bool{}
	for _, it := range winEnv.PathItems {
		if norm := NormalizePathKey(it.Expanded); norm != "" {
			pathSet[norm] = true
		}
	}
	managedRoot := ManagedRuntimesRoot()

	type task struct {
		idx int
		fn  func() *RuntimeGroup
	}
	tasks := []task{
		{0, func() *RuntimeGroup { return discoverNodeGroup(ctx, env, winEnv, pathSet, managedRoot, extraScanDirs) }},
		{1, func() *RuntimeGroup { return discoverJavaGroup(ctx, env, winEnv, pathSet, managedRoot, extraScanDirs) }},
		{2, func() *RuntimeGroup { return discoverPythonGroup(ctx, env, winEnv, pathSet, managedRoot, extraScanDirs) }},
		{3, func() *RuntimeGroup { return discoverGoGroup(ctx, env, winEnv, pathSet, managedRoot, extraScanDirs) }},
		{4, func() *RuntimeGroup { return discoverRustGroup(ctx, env, pathSet) }},
		{5, func() *RuntimeGroup { return discoverPHPGroup(ctx, env, winEnv, pathSet, managedRoot, extraScanDirs) }},
		{6, func() *RuntimeGroup { return discoverDotnetGroup(ctx, env, pathSet) }},
		{7, func() *RuntimeGroup { return discoverSwiftGroup(ctx, env, winEnv, pathSet) }},
		{8, func() *RuntimeGroup { return discoverCPPGroup(ctx, env, winEnv, pathSet) }},
		{9, func() *RuntimeGroup { return discoverAndroidGroup(env, winEnv, pathSet) }},
		{10, func() *RuntimeGroup { return discoverBunGroup(ctx, env, pathSet) }},
	}

	results := make([]*RuntimeGroup, len(tasks))
	var wg sync.WaitGroup
	for _, tk := range tasks {
		wg.Add(1)
		go func(t task) {
			defer wg.Done()
			results[t.idx] = t.fn()
		}(tk)
	}
	wg.Wait()

	out := make([]RuntimeGroup, 0, len(results))
	for _, g := range results {
		if g == nil {
			continue
		}
		// 始终展示五大核心语言（Node / Java / Python / Go / Rust），其余仅当检出至少 1 个版本时展示避免空占位干扰
		isCore := g.ID == "node" || g.ID == "java" || g.ID == "python" || g.ID == "go" || g.ID == "rust"
		if isCore || len(g.Versions) > 0 || g.ActivePath != "" {
			out = append(out, *g)
		}
	}
	return out
}

func envVarLookup(winEnv WinEnvState, name string) string {
	// User 优先于 Machine
	for _, scope := range []EnvVarScope{ScopeUser, ScopeMachine} {
		for _, v := range winEnv.Vars {
			if v.Scope == scope && strings.EqualFold(v.Name, name) && strings.TrimSpace(v.Expanded) != "" {
				return strings.TrimSpace(v.Expanded)
			}
		}
	}
	return strings.TrimSpace(os.Getenv(name))
}

func resolveRealPath(p string) string {
	if p == "" {
		return ""
	}
	if realP, err := filepath.EvalSymlinks(p); err == nil && realP != "" {
		return filepath.Clean(realP)
	}
	return filepath.Clean(p)
}

func isSubPathOf(child, parent string) bool {
	if child == "" || parent == "" {
		return false
	}
	cNorm := NormalizePathKey(child)
	pNorm := NormalizePathKey(parent)
	return strings.HasPrefix(cNorm, pNorm+`\`)
}

// --- 1. Node.js (nvm-windows / fnm / volta / scoop / system / managed) ---

func discoverNodeGroup(ctx context.Context, env envscan.Environment, winEnv WinEnvState, pathSet map[string]bool, managedRoot string, extraDirs []string) *RuntimeGroup {
	g := &RuntimeGroup{
		ID:                "node",
		Name:              "Node.js",
		Category:          "language",
		HomeEnvKey:        "NVM_SYMLINK",
		HomeEnvValue:      envVarLookup(winEnv, "NVM_SYMLINK"),
		SupportsRemote:    true,
		CanDirectDownload: true,
		VerifyCmd:         "node -v && npm -v",
		DocsURL:           "https://nodejs.org/en/download",
	}

	nvmHome := envVarLookup(winEnv, "NVM_HOME")
	if nvmHome == "" && env.LocalAppDataDir != "" {
		cand := filepath.Join(env.LocalAppDataDir, "nvm")
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			nvmHome = cand
		}
	}
	if nvmHome == "" && env.AppDataDir != "" {
		cand := filepath.Join(env.AppDataDir, "nvm")
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			nvmHome = cand
		}
	}

	nvmExe := ""
	if nvmHome != "" {
		cand := filepath.Join(nvmHome, "nvm.exe")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			nvmExe = cand
		}
	}
	if nvmExe == "" {
		if p, err := exec.LookPath("nvm.exe"); err == nil {
			nvmExe = p
		}
	}
	if nvmExe != "" {
		g.Manager = "nvm-windows"
		g.ManagerPath = nvmExe
		if _, v, err := probeBinaryVersionCached(ctx, 1500*time.Millisecond, nvmExe, "version"); err == nil && v != "" {
			g.Manager = "nvm-windows v" + v
		}
	} else if p, err := exec.LookPath("fnm.exe"); err == nil {
		g.Manager = "fnm"
		g.ManagerPath = p
	} else if p, err := exec.LookPath("volta.exe"); err == nil {
		g.Manager = "Volta"
		g.ManagerPath = p
	} else {
		g.Manager = "PATH / Direct"
	}

	// 解析当前生效 node.exe（解析符号链接以便准确命中 nvm 具体版本目录）
	activeExe, _ := exec.LookPath("node.exe")
	activeRealExe := resolveRealPath(activeExe)
	activeRealNorm := NormalizePathKey(activeRealExe)
	activeRawNorm := NormalizePathKey(activeExe)

	seen := map[string]bool{}
	addCandidate := func(rootDir, source, verHint string, canUninstall bool) {
		exe := filepath.Join(rootDir, "node.exe")
		if info, err := os.Stat(exe); err != nil || info.IsDir() {
			return
		}
		realExe := resolveRealPath(exe)
		key := NormalizePathKey(realExe)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true

		ver := ExtractVersion(verHint)
		if ver == "" {
			if _, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, exe, "--version"); err == nil && v != "" {
				ver = v
			}
		}
		if ver == "" {
			ver = filepath.Base(rootDir)
		}
		isActive := (activeRealNorm != "" && key == activeRealNorm) || (activeRawNorm != "" && NormalizePathKey(exe) == activeRawNorm)
		label := "v" + ver
		if source != "" {
			label += " (" + source + ")"
		}
		hint := "Update User PATH priority"
		needsAdmin := false
		if source == "nvm" && nvmExe != "" {
			hint = fmt.Sprintf("nvm use %s", ver)
			needsAdmin = !IsWindowsAdmin()
		}
		rv := RuntimeVersion{
			ID:           fmt.Sprintf("node:%s:%s", source, ver),
			RuntimeID:    "node",
			Version:      ver,
			Label:        label,
			Source:       source,
			RootDir:      filepath.Clean(rootDir),
			BinDir:       filepath.Clean(rootDir),
			Executable:   filepath.Clean(exe),
			Active:       isActive,
			InPath:       isActive || pathSet[NormalizePathKey(rootDir)],
			CanSwitch:    true,
			CanUninstall: canUninstall && !isActive,
			NeedsAdmin:   needsAdmin,
			SwitchHint:   hint,
		}
		if source == "nvm" && g.HomeEnvValue != "" {
			rv.EnvVars = map[string]string{"NVM_HOME": nvmHome, "NVM_SYMLINK": g.HomeEnvValue}
		}
		g.Versions = append(g.Versions, rv)
		if isActive {
			g.ActiveVersion = ver
			g.ActivePath = filepath.Clean(activeExe)
			if g.ActivePath == "" {
				g.ActivePath = rv.Executable
			}
		}
	}

	// 1. 若本机安装了 nvm-windows，优先直接调用原生 `nvm ls` 获取权威版本清单与激活标记
	nvmListed := false
	if nvmExe != "" {
		if out, err := runHiddenCommand(ctx, 2500*time.Millisecond, nvmExe, "ls"); err == nil && strings.TrimSpace(out) != "" {
			entries := ParseNVMLsOutput(out)
			for _, ent := range entries {
				verDir := ""
				if nvmHome != "" {
					for _, name := range []string{"v" + ent.Version, ent.Version} {
						cand := filepath.Join(nvmHome, name)
						if info, serr := os.Stat(filepath.Join(cand, "node.exe")); serr == nil && !info.IsDir() {
							verDir = cand
							break
						}
					}
				}
				if verDir != "" {
					addCandidate(verDir, "nvm", ent.Version, true)
					if ent.Active {
						// 以 nvm ls 的 * 标记作为权威激活状态
						for i := range g.Versions {
							if g.Versions[i].Source == "nvm" && g.Versions[i].Version == ent.Version {
								g.Versions[i].Active = true
								g.Versions[i].CanUninstall = false
								g.ActiveVersion = ent.Version
								if g.ActivePath == "" {
									g.ActivePath = g.Versions[i].Executable
								}
							}
						}
					}
					nvmListed = true
				}
			}
		}
	}
	// 兜底扫 NVM_HOME 目录（防止 nvm ls 超时或异常）
	if !nvmListed && nvmHome != "" {
		if ents, err := os.ReadDir(nvmHome); err == nil {
			for _, e := range ents {
				if !e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasPrefix(strings.ToLower(name), "v") || (len(name) > 0 && name[0] >= '0' && name[0] <= '9') {
					addCandidate(filepath.Join(nvmHome, name), "nvm", name, nvmExe != "")
				}
			}
		}
	}
	// 2. fnm 版本目录
	if env.AppDataDir != "" {
		fnmDir := filepath.Join(env.AppDataDir, "fnm", "node-versions")
		if ents, err := os.ReadDir(fnmDir); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					addCandidate(filepath.Join(fnmDir, e.Name(), "installation"), "fnm", e.Name(), false)
				}
			}
		}
	}
	// 3. Volta
	if env.LocalAppDataDir != "" {
		voltaDir := filepath.Join(env.LocalAppDataDir, "Volta", "tools", "image", "node")
		if ents, err := os.ReadDir(voltaDir); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					addCandidate(filepath.Join(voltaDir, e.Name()), "volta", e.Name(), false)
				}
			}
		}
	}
	// 4. AgentDeck 托管直下目录
	if managedRoot != "" {
		nodeMgd := filepath.Join(managedRoot, "node")
		if ents, err := os.ReadDir(nodeMgd); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					dir := filepath.Join(nodeMgd, e.Name())
					if _, err := os.Stat(filepath.Join(dir, "node.exe")); err == nil {
						addCandidate(dir, "managed", e.Name(), true)
					} else if nested := findSingleNestedDirWithFile(dir, "node.exe"); nested != "" {
						addCandidate(nested, "managed", e.Name(), true)
					}
				}
			}
		}
	}
	// 5. 系统默认与 Scoop
	addCandidate(`C:\Program Files\nodejs`, "system", "", false)
	if env.HomeDir != "" {
		addCandidate(filepath.Join(env.HomeDir, "scoop", "apps", "nodejs", "current"), "scoop", "", false)
		addCandidate(filepath.Join(env.HomeDir, "scoop", "apps", "nodejs-lts", "current"), "scoop", "", false)
	}
	// 6. 自定义扫描目录
	for _, extra := range extraDirs {
		scanExtraForBinary(extra, "node.exe", 2, func(dir string) {
			addCandidate(dir, "custom", filepath.Base(dir), false)
		})
	}
	// 7. 兜底当前活跃 node.exe
	if activeRealExe != "" {
		addCandidate(filepath.Dir(activeRealExe), "system", "", false)
	}

	sortRuntimeVersionsDesc(g.Versions)
	return g
}

// --- 2. Java / JDK (JAVA_HOME + C:\Program Files\Java + Adoptium + .jdks + managed) ---

func discoverJavaGroup(ctx context.Context, env envscan.Environment, winEnv WinEnvState, pathSet map[string]bool, managedRoot string, extraDirs []string) *RuntimeGroup {
	javaHome := envVarLookup(winEnv, "JAVA_HOME")
	g := &RuntimeGroup{
		ID:                "java",
		Name:              "Java (JDK)",
		Category:          "language",
		Manager:           "JAVA_HOME + PATH",
		HomeEnvKey:        "JAVA_HOME",
		HomeEnvValue:      javaHome,
		SupportsRemote:    true,
		CanDirectDownload: true,
		VerifyCmd:         "java -version",
		DocsURL:           "https://adoptium.net/temurin/releases/",
	}

	activeJavaExe, _ := exec.LookPath("java.exe")
	activeRealNorm := NormalizePathKey(resolveRealPath(activeJavaExe))
	javaHomeNorm := NormalizePathKey(javaHome)

	type rawCand struct {
		rootDir      string
		source       string
		canUninstall bool
	}
	var cands []rawCand
	seenRoot := map[string]bool{}
	pushCand := func(rootDir, source string, canUninstall bool) {
		javaExe := filepath.Join(rootDir, "bin", "java.exe")
		if info, err := os.Stat(javaExe); err != nil || info.IsDir() {
			return
		}
		cleanRoot := filepath.Clean(rootDir)
		key := NormalizePathKey(resolveRealPath(cleanRoot))
		if key == "" || seenRoot[key] {
			return
		}
		seenRoot[key] = true
		cands = append(cands, rawCand{rootDir: cleanRoot, source: source, canUninstall: canUninstall})
	}

	if javaHome != "" {
		pushCand(javaHome, "system", false)
	}
	scanParents := []struct {
		dir    string
		source string
	}{
		{`C:\Program Files\Java`, "system"},
		{`C:\Program Files\Eclipse Adoptium`, "system"},
		{`C:\Program Files\Microsoft`, "system"},
		{`C:\Program Files\Zulu`, "system"},
		{`C:\Program Files\Amazon Corretto`, "system"},
		{`C:\Program Files\BellSoft`, "system"},
		{`C:\Program Files\Oracle`, "system"},
		{`C:\Program Files (x86)\Java`, "system"},
	}
	if env.HomeDir != "" {
		scanParents = append(scanParents,
			struct{ dir, source string }{filepath.Join(env.HomeDir, ".jdks"), "jdks"},
			struct{ dir, source string }{filepath.Join(env.HomeDir, "scoop", "apps"), "scoop"},
		)
	}
	for _, sp := range scanParents {
		ents, err := os.ReadDir(sp.dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			sub := filepath.Join(sp.dir, e.Name())
			if sp.source == "scoop" {
				if !strings.Contains(strings.ToLower(e.Name()), "jdk") && !strings.Contains(strings.ToLower(e.Name()), "java") && !strings.Contains(strings.ToLower(e.Name()), "temurin") {
					continue
				}
				pushCand(filepath.Join(sub, "current"), "scoop", false)
				continue
			}
			pushCand(sub, sp.source, false)
		}
	}
	if managedRoot != "" {
		javaMgd := filepath.Join(managedRoot, "java")
		if ents, err := os.ReadDir(javaMgd); err == nil {
			for _, e := range ents {
				if !e.IsDir() {
					continue
				}
				dir := filepath.Join(javaMgd, e.Name())
				if _, err := os.Stat(filepath.Join(dir, "bin", "java.exe")); err == nil {
					pushCand(dir, "managed", true)
				} else if nested := findSingleNestedDirWithFile(dir, filepath.Join("bin", "java.exe")); nested != "" {
					pushCand(nested, "managed", true)
				}
			}
		}
	}
	for _, extra := range extraDirs {
		scanExtraForBinary(extra, filepath.Join("bin", "java.exe"), 2, func(dir string) {
			pushCand(dir, "custom", false)
		})
	}
	if activeJavaExe != "" {
		realDir := filepath.Dir(filepath.Dir(resolveRealPath(activeJavaExe)))
		pushCand(realDir, "system", false)
	}

	// 检测切换 JDK 是否需要动系统级环境变量
	machineHasJava := hasMachineJavaEnv(winEnv)

	vers := make([]RuntimeVersion, len(cands))
	var wg sync.WaitGroup
	for i, c := range cands {
		wg.Add(1)
		go func(idx int, rc rawCand) {
			defer wg.Done()
			binDir := filepath.Join(rc.rootDir, "bin")
			javaExe := filepath.Join(binDir, "java.exe")
			hasJavac := false
			if info, err := os.Stat(filepath.Join(binDir, "javac.exe")); err == nil && !info.IsDir() {
				hasJavac = true
			}
			ver, vendor := readJavaReleaseInfo(rc.rootDir)
			if ver == "" {
				if out, _, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, javaExe, "-version"); err == nil || strings.TrimSpace(out) != "" {
					ver = extractJavaVersionString(out)
				}
			}
			if ver == "" {
				ver = filepath.Base(rc.rootDir)
			}
			kind := "JRE"
			if hasJavac {
				kind = "JDK"
			}
			label := fmt.Sprintf("%s %s", kind, ver)
			if vendor != "" {
				label += " · " + vendor
			} else {
				label += " (" + filepath.Base(rc.rootDir) + ")"
			}
			isActive := (activeRealNorm != "" && NormalizePathKey(resolveRealPath(javaExe)) == activeRealNorm) ||
				(activeRealNorm == "" && javaHomeNorm != "" && NormalizePathKey(rc.rootDir) == javaHomeNorm)

			vers[idx] = RuntimeVersion{
				ID:           fmt.Sprintf("java:%s", NormalizePathKey(rc.rootDir)),
				RuntimeID:    "java",
				Version:      ver,
				Label:        label,
				Source:       rc.source,
				RootDir:      rc.rootDir,
				BinDir:       binDir,
				Executable:   javaExe,
				Active:       isActive,
				InPath:       isActive || pathSet[NormalizePathKey(binDir)],
				CanSwitch:    true,
				CanUninstall: rc.canUninstall && !isActive,
				NeedsAdmin:   machineHasJava && !IsWindowsAdmin(),
				SwitchHint:   "Update JAVA_HOME & PATH",
				EnvVars:      map[string]string{"JAVA_HOME": rc.rootDir},
			}
		}(i, c)
	}
	wg.Wait()

	for _, rv := range vers {
		if rv.Active {
			g.ActiveVersion = rv.Version
			g.ActivePath = rv.Executable
			break
		}
	}
	sortRuntimeVersionsDesc(vers)
	g.Versions = vers
	return g
}

func readJavaReleaseInfo(rootDir string) (version, vendor string) {
	b, err := os.ReadFile(filepath.Join(rootDir, "release"))
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		switch strings.TrimSpace(k) {
		case "JAVA_VERSION":
			version = v
		case "IMPLEMENTOR":
			if strings.Contains(v, "Oracle") {
				vendor = "Oracle"
			} else if strings.Contains(v, "Eclipse") || strings.Contains(v, "Temurin") {
				vendor = "Temurin"
			} else if strings.Contains(v, "JetBrains") {
				vendor = "JetBrains"
			} else if strings.Contains(v, "Microsoft") {
				vendor = "Microsoft"
			} else if strings.Contains(v, "Azul") {
				vendor = "Zulu"
			} else if strings.Contains(v, "Amazon") {
				vendor = "Corretto"
			} else if v != "" {
				vendor = v
			}
		}
	}
	return version, vendor
}

func extractJavaVersionString(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.IndexByte(line, '"'); idx >= 0 {
			rest := line[idx+1:]
			if end := strings.IndexByte(rest, '"'); end > 0 {
				return strings.TrimSpace(rest[:end])
			}
		}
	}
	return ExtractVersion(out)
}

func hasMachineJavaEnv(winEnv WinEnvState) bool {
	for _, v := range winEnv.Vars {
		if v.Scope == ScopeMachine && strings.EqualFold(v.Name, "JAVA_HOME") {
			return true
		}
	}
	for _, it := range winEnv.PathItems {
		if it.Scope == ScopeMachine && isJavaPathSegment(it.Raw, it.Expanded) {
			return true
		}
	}
	return false
}

func isJavaPathSegment(rawSeg, expandedSeg string) bool {
	lowRaw := strings.ToLower(strings.TrimSpace(rawSeg))
	if strings.Contains(lowRaw, "%java_home%") {
		return true
	}
	lowExp := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expandedSeg), "/", `\`))
	if strings.Contains(lowExp, `\java\`) || strings.Contains(lowExp, `\.jdks\`) || strings.Contains(lowExp, `\adoptium\`) || strings.Contains(lowExp, `\runtimes\java\`) {
		if strings.HasSuffix(lowExp, `\bin`) || strings.Contains(lowExp, `\jdk`) || strings.Contains(lowExp, `\jre`) {
			return true
		}
	}
	return false
}

// --- 3. Python (Official / uv / pyenv / conda / scoop / managed) ---

func discoverPythonGroup(ctx context.Context, env envscan.Environment, winEnv WinEnvState, pathSet map[string]bool, managedRoot string, extraDirs []string) *RuntimeGroup {
	g := &RuntimeGroup{
		ID:                "python",
		Name:              "Python",
		Category:          "language",
		Manager:           "PATH / py launcher",
		SupportsRemote:    true,
		CanDirectDownload: false,
		VerifyCmd:         "python --version && pip --version",
		DocsURL:           "https://www.python.org/downloads/",
	}
	if p, err := exec.LookPath("uv.exe"); err == nil {
		g.Manager = "uv + PATH"
		g.ManagerPath = p
	} else if p, err := exec.LookPath("pyenv.bat"); err == nil {
		g.Manager = "pyenv-win"
		g.ManagerPath = p
	} else if p, err := exec.LookPath("py.exe"); err == nil {
		g.Manager = "py launcher + PATH"
		g.ManagerPath = p
	}

	activePy := ""
	for _, name := range []string{"python.exe", "python3.exe"} {
		if p, err := exec.LookPath(name); err == nil && !isWindowsStoreAlias(p) {
			activePy = p
			break
		}
	}
	activeRealNorm := NormalizePathKey(resolveRealPath(activePy))

	type rawPy struct {
		rootDir      string
		exe          string
		source       string
		canUninstall bool
	}
	var cands []rawPy
	seen := map[string]bool{}
	pushPy := func(exe, source string, canUninstall bool) {
		if exe == "" || isWindowsStoreAlias(exe) {
			return
		}
		if info, err := os.Stat(exe); err != nil || info.IsDir() {
			return
		}
		realExe := resolveRealPath(exe)
		key := NormalizePathKey(realExe)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		cands = append(cands, rawPy{
			rootDir:      filepath.Dir(filepath.Clean(exe)),
			exe:          filepath.Clean(exe),
			source:       source,
			canUninstall: canUninstall,
		})
	}

	// 1. Official Windows Python (%LOCALAPPDATA%\Programs\Python\Python*)
	if env.LocalAppDataDir != "" {
		pyBase := filepath.Join(env.LocalAppDataDir, "Programs", "Python")
		if ents, err := os.ReadDir(pyBase); err == nil {
			for _, e := range ents {
				if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "python") {
					pushPy(filepath.Join(pyBase, e.Name(), "python.exe"), "official", false)
				}
			}
		}
	}
	// 2. uv 管理的独立 Python (%APPDATA%\uv\python\*)
	if env.AppDataDir != "" {
		uvPy := filepath.Join(env.AppDataDir, "uv", "python")
		if ents, err := os.ReadDir(uvPy); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					pushPy(filepath.Join(uvPy, e.Name(), "python.exe"), "uv", true)
				}
			}
		}
	}
	// 3. pyenv-win / conda / scoop / C:\Python*
	if env.HomeDir != "" {
		pyenvDir := filepath.Join(env.HomeDir, ".pyenv", "pyenv-win", "versions")
		if ents, err := os.ReadDir(pyenvDir); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					pushPy(filepath.Join(pyenvDir, e.Name(), "python.exe"), "pyenv", false)
				}
			}
		}
		for _, cdir := range []string{"miniconda3", "anaconda3", "miniforge3", "mambaforge"} {
			pushPy(filepath.Join(env.HomeDir, cdir, "python.exe"), "conda", false)
		}
		pushPy(filepath.Join(env.HomeDir, "scoop", "apps", "python", "current", "python.exe"), "scoop", false)
	}
	for _, root := range []string{`C:\`, `C:\Program Files`} {
		if ents, err := os.ReadDir(root); err == nil {
			for _, e := range ents {
				if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "python") {
					pushPy(filepath.Join(root, e.Name(), "python.exe"), "system", false)
				}
			}
		}
	}
	// 4. py -0p 补遗（防止自定义安装路径漏扫）
	if pyLauncher, err := exec.LookPath("py.exe"); err == nil {
		if out, err := runHiddenCommand(ctx, 2*time.Second, pyLauncher, "-0p"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if idx := strings.Index(line, `:\`); idx > 0 {
					candPath := strings.TrimSpace(line[idx-1:])
					pushPy(candPath, "official", false)
				}
			}
		}
	}
	// 5. 托管目录 & 自定义目录 & 当前活跃
	if managedRoot != "" {
		pyMgd := filepath.Join(managedRoot, "python")
		if ents, err := os.ReadDir(pyMgd); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					pushPy(filepath.Join(pyMgd, e.Name(), "python.exe"), "managed", true)
				}
			}
		}
	}
	for _, extra := range extraDirs {
		scanExtraForBinary(extra, "python.exe", 2, func(dir string) {
			pushPy(filepath.Join(dir, "python.exe"), "custom", false)
		})
	}
	if activePy != "" {
		pushPy(activePy, "system", false)
	}

	machineHasPy := false
	for _, it := range winEnv.PathItems {
		if it.Scope == ScopeMachine && isPythonPathSegment(it.Expanded) {
			machineHasPy = true
			break
		}
	}

	vers := make([]RuntimeVersion, len(cands))
	var wg sync.WaitGroup
	for i, c := range cands {
		wg.Add(1)
		go func(idx int, rc rawPy) {
			defer wg.Done()
			ver := ""
			if out, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, rc.exe, "--version"); err == nil || strings.TrimSpace(out) != "" {
				if v != "" {
					ver = v
				} else {
					ver = ExtractVersion(out)
				}
			}
			if ver == "" {
				ver = filepath.Base(rc.rootDir)
			}
			isActive := activeRealNorm != "" && NormalizePathKey(resolveRealPath(rc.exe)) == activeRealNorm
			label := fmt.Sprintf("Python %s (%s)", ver, rc.source)
			vers[idx] = RuntimeVersion{
				ID:           fmt.Sprintf("python:%s", NormalizePathKey(rc.exe)),
				RuntimeID:    "python",
				Version:      ver,
				Label:        label,
				Source:       rc.source,
				RootDir:      rc.rootDir,
				BinDir:       rc.rootDir,
				Executable:   rc.exe,
				Active:       isActive,
				InPath:       isActive || pathSet[NormalizePathKey(rc.rootDir)],
				CanSwitch:    true,
				CanUninstall: rc.canUninstall && !isActive,
				NeedsAdmin:   machineHasPy && !IsWindowsAdmin(),
				SwitchHint:   "Promote Python & Scripts in PATH",
			}
		}(i, c)
	}
	wg.Wait()

	for _, rv := range vers {
		if rv.Active {
			g.ActiveVersion = rv.Version
			g.ActivePath = rv.Executable
			break
		}
	}
	sortRuntimeVersionsDesc(vers)
	g.Versions = vers
	return g
}

func isPythonPathSegment(expanded string) bool {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expanded), "/", `\`))
	if strings.Contains(low, `\launcher`) || strings.Contains(low, `\windowsapps`) {
		return false
	}
	return strings.Contains(low, `\python`) || strings.Contains(low, `\uv\python`) || strings.Contains(low, `conda`)
}

// --- 4. Go (GOROOT / C:\Program Files\Go / ~/sdk/go* / scoop / managed) ---

func discoverGoGroup(ctx context.Context, env envscan.Environment, winEnv WinEnvState, pathSet map[string]bool, managedRoot string, extraDirs []string) *RuntimeGroup {
	gopath := envVarLookup(winEnv, "GOPATH")
	goroot := envVarLookup(winEnv, "GOROOT")
	homeKey := "GOPATH"
	homeVal := gopath
	if goroot != "" {
		homeKey = "GOROOT"
		homeVal = goroot
	}
	g := &RuntimeGroup{
		ID:                "go",
		Name:              "Go",
		Category:          "language",
		Manager:           "GOROOT + Official DL",
		HomeEnvKey:        homeKey,
		HomeEnvValue:      homeVal,
		SupportsRemote:    true,
		CanDirectDownload: true,
		VerifyCmd:         "go version",
		DocsURL:           "https://go.dev/dl/",
	}

	activeGoExe, _ := exec.LookPath("go.exe")
	activeRealNorm := NormalizePathKey(resolveRealPath(activeGoExe))

	seen := map[string]bool{}
	machineHasGo := false
	for _, it := range winEnv.PathItems {
		if it.Scope == ScopeMachine && isGoPathSegment(it.Raw, it.Expanded) {
			machineHasGo = true
			break
		}
	}

	addGo := func(rootDir, source string, canUninstall bool) {
		binDir := filepath.Join(rootDir, "bin")
		exe := filepath.Join(binDir, "go.exe")
		if info, err := os.Stat(exe); err != nil || info.IsDir() {
			return
		}
		realExe := resolveRealPath(exe)
		key := NormalizePathKey(realExe)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true

		ver := readGoVersionFile(rootDir)
		if ver == "" {
			if _, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, exe, "version"); err == nil && v != "" {
				ver = v
			}
		}
		if ver == "" {
			ver = filepath.Base(rootDir)
		}
		isActive := activeRealNorm != "" && key == activeRealNorm
		rv := RuntimeVersion{
			ID:           fmt.Sprintf("go:%s", NormalizePathKey(rootDir)),
			RuntimeID:    "go",
			Version:      ver,
			Label:        fmt.Sprintf("go%s (%s)", ver, source),
			Source:       source,
			RootDir:      filepath.Clean(rootDir),
			BinDir:       filepath.Clean(binDir),
			Executable:   filepath.Clean(exe),
			Active:       isActive,
			InPath:       isActive || pathSet[NormalizePathKey(binDir)],
			CanSwitch:    true,
			CanUninstall: canUninstall && !isActive,
			NeedsAdmin:   machineHasGo && !IsWindowsAdmin(),
			SwitchHint:   "Update GOROOT & PATH",
			EnvVars:      map[string]string{"GOROOT": filepath.Clean(rootDir)},
		}
		g.Versions = append(g.Versions, rv)
		if isActive {
			g.ActiveVersion = ver
			g.ActivePath = filepath.Clean(activeGoExe)
		}
	}

	if goroot != "" {
		addGo(goroot, "system", false)
	}
	addGo(`C:\Program Files\Go`, "system", false)
	addGo(`C:\Go`, "system", false)
	if env.HomeDir != "" {
		sdkDir := filepath.Join(env.HomeDir, "sdk")
		if ents, err := os.ReadDir(sdkDir); err == nil {
			for _, e := range ents {
				if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "go") {
					addGo(filepath.Join(sdkDir, e.Name()), "sdk", true)
				}
			}
		}
		addGo(filepath.Join(env.HomeDir, "scoop", "apps", "go", "current"), "scoop", false)
	}
	if managedRoot != "" {
		goMgd := filepath.Join(managedRoot, "go")
		if ents, err := os.ReadDir(goMgd); err == nil {
			for _, e := range ents {
				if !e.IsDir() {
					continue
				}
				dir := filepath.Join(goMgd, e.Name())
				if _, err := os.Stat(filepath.Join(dir, "bin", "go.exe")); err == nil {
					addGo(dir, "managed", true)
				} else if _, err := os.Stat(filepath.Join(dir, "go", "bin", "go.exe")); err == nil {
					addGo(filepath.Join(dir, "go"), "managed", true)
				}
			}
		}
	}
	for _, extra := range extraDirs {
		scanExtraForBinary(extra, filepath.Join("bin", "go.exe"), 2, func(dir string) {
			addGo(dir, "custom", false)
		})
	}
	if activeGoExe != "" {
		addGo(filepath.Dir(filepath.Dir(resolveRealPath(activeGoExe))), "system", false)
	}

	sortRuntimeVersionsDesc(g.Versions)
	return g
}

func readGoVersionFile(rootDir string) string {
	b, err := os.ReadFile(filepath.Join(rootDir, "VERSION"))
	if err != nil {
		return ""
	}
	return ExtractVersion(firstLine(string(b)))
}

func isGoPathSegment(rawSeg, expandedSeg string) bool {
	lowRaw := strings.ToLower(strings.TrimSpace(rawSeg))
	if strings.Contains(lowRaw, "%goroot%") {
		return true
	}
	lowExp := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expandedSeg), "/", `\`))
	// 注意不要把 GOPATH\bin (如 C:\Users\ssx\go\bin) 误判成 Go SDK 的 GOROOT\bin
	if strings.HasSuffix(lowExp, `\go\bin`) {
		if _, err := os.Stat(filepath.Join(expandedSeg, "go.exe")); err == nil {
			return true
		}
		return false
	}
	return strings.Contains(lowExp, `\sdk\go`) || strings.Contains(lowExp, `\runtimes\go\`)
}

// --- 5. Rust (rustup toolchains) ---

func discoverRustGroup(ctx context.Context, env envscan.Environment, pathSet map[string]bool) *RuntimeGroup {
	g := &RuntimeGroup{
		ID:             "rust",
		Name:           "Rust (rustup)",
		Category:       "language",
		Manager:        "rustup",
		SupportsRemote: true,
		VerifyCmd:      "rustc --version && cargo --version",
		DocsURL:        "https://rustup.rs",
	}

	rustupExe, err := exec.LookPath("rustup.exe")
	if err != nil && env.HomeDir != "" {
		cand := filepath.Join(env.HomeDir, ".cargo", "bin", "rustup.exe")
		if info, serr := os.Stat(cand); serr == nil && !info.IsDir() {
			rustupExe = cand
		}
	}
	if rustupExe != "" {
		g.ManagerPath = rustupExe
		if out, err := runHiddenCommand(ctx, 2500*time.Millisecond, rustupExe, "toolchain", "list", "-v"); err == nil {
			for _, rawLine := range strings.Split(out, "\n") {
				line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
				if line == "" || strings.HasPrefix(line, "no installed") {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) == 0 {
					continue
				}
				tcName := fields[0]
				isActive := strings.Contains(line, "(default)") || strings.Contains(line, "(active")
				// 解析最后出现的 Windows 路径（C:\...）
				tcPath := ""
				if idx := strings.Index(line, `:\`); idx > 0 {
					tcPath = strings.TrimSpace(line[idx-1:])
				}
				if tcPath == "" && env.HomeDir != "" {
					tcPath = filepath.Join(env.HomeDir, ".rustup", "toolchains", tcName)
				}
				binDir := filepath.Join(tcPath, "bin")
				rustcExe := filepath.Join(binDir, "rustc.exe")
				ver := ExtractVersion(tcName)
				if ver == "" {
					ver = strings.Split(tcName, "-")[0]
				}
				rv := RuntimeVersion{
					ID:           "rust:" + tcName,
					RuntimeID:    "rust",
					Version:      ver,
					Label:        tcName,
					Source:       "rustup",
					RootDir:      filepath.Clean(tcPath),
					BinDir:       filepath.Clean(binDir),
					Executable:   filepath.Clean(rustcExe),
					Active:       isActive,
					InPath:       isActive || pathSet[NormalizePathKey(filepath.Dir(rustupExe))],
					CanSwitch:    true,
					CanUninstall: !isActive,
					SwitchHint:   "rustup default " + tcName,
				}
				g.Versions = append(g.Versions, rv)
				if isActive {
					g.ActiveVersion = ver
					g.ActivePath = rv.Executable
					if _, exact, verr := probeBinaryVersionCached(ctx, 1800*time.Millisecond, rustcExe, "--version"); verr == nil && exact != "" {
						g.ActiveVersion = exact + " (" + strings.Split(tcName, "-")[0] + ")"
					}
				}
			}
		}
	} else if rustcPath, err := exec.LookPath("rustc.exe"); err == nil {
		ver := ""
		if _, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, rustcPath, "--version"); err == nil && v != "" {
			ver = v
		}
		g.ActiveVersion = ver
		g.ActivePath = rustcPath
		g.Versions = append(g.Versions, RuntimeVersion{
			ID:         "rust:system",
			RuntimeID:  "rust",
			Version:    ver,
			Label:      "rustc " + ver,
			Source:     "system",
			RootDir:    filepath.Dir(filepath.Dir(rustcPath)),
			BinDir:     filepath.Dir(rustcPath),
			Executable: rustcPath,
			Active:     true,
			InPath:     true,
		})
	}
	return g
}

// --- 6. PHP (XAMPP / Laragon / phpStudy / Scoop / PATH / custom) ---

func discoverPHPGroup(ctx context.Context, env envscan.Environment, winEnv WinEnvState, pathSet map[string]bool, managedRoot string, extraDirs []string) *RuntimeGroup {
	g := &RuntimeGroup{
		ID:             "php",
		Name:           "PHP",
		Category:       "language",
		Manager:        "PATH / XAMPP",
		SupportsRemote: true,
		VerifyCmd:      "php -v",
		DocsURL:        "https://windows.php.net/download/",
	}

	activePHP, _ := exec.LookPath("php.exe")
	activeRealNorm := NormalizePathKey(resolveRealPath(activePHP))

	type rawPHP struct {
		dir          string
		source       string
		canUninstall bool
	}
	var cands []rawPHP
	seen := map[string]bool{}
	pushPHP := func(dir, source string, canUninstall bool) {
		exe := filepath.Join(dir, "php.exe")
		if info, err := os.Stat(exe); err != nil || info.IsDir() {
			return
		}
		key := NormalizePathKey(resolveRealPath(exe))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		cands = append(cands, rawPHP{dir: filepath.Clean(dir), source: source, canUninstall: canUninstall})
	}

	// 1. 当前活跃 PHP 及其兄弟目录（例如 D:\app\code\xampp_7_3_33\php 自动发现同级 D:\app\code\xampp_7_4_33\php！）
	if activePHP != "" {
		actDir := filepath.Dir(activePHP)
		src := "system"
		if strings.Contains(strings.ToLower(actDir), "xampp") {
			src = "xampp"
		}
		pushPHP(actDir, src, false)
		// 扫描上两级目录中的兄弟 xampp* / php* 目录
		parent := filepath.Dir(actDir)
		grandParent := filepath.Dir(parent)
		for _, scanDir := range []string{parent, grandParent} {
			if scanDir == "" || len(scanDir) <= 3 {
				continue
			}
			if ents, err := os.ReadDir(scanDir); err == nil {
				for _, e := range ents {
					if !e.IsDir() {
						continue
					}
					low := strings.ToLower(e.Name())
					sub := filepath.Join(scanDir, e.Name())
					if strings.Contains(low, "xampp") {
						pushPHP(filepath.Join(sub, "php"), "xampp", false)
					} else if strings.HasPrefix(low, "php") {
						pushPHP(sub, "system", false)
					}
				}
			}
		}
	}
	// 2. 常见 Windows PHP 安装路径
	for _, base := range []string{`C:\`, `D:\app\code`, `C:\laragon\bin\php`, `C:\phpstudy_pro\Extensions\php`} {
		ents, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			low := strings.ToLower(e.Name())
			sub := filepath.Join(base, e.Name())
			if strings.Contains(low, "xampp") {
				pushPHP(filepath.Join(sub, "php"), "xampp", false)
			} else if strings.HasPrefix(low, "php") {
				pushPHP(sub, "system", false)
			}
		}
	}
	if env.HomeDir != "" {
		pushPHP(filepath.Join(env.HomeDir, "scoop", "apps", "php", "current"), "scoop", false)
	}
	if managedRoot != "" {
		phpMgd := filepath.Join(managedRoot, "php")
		if ents, err := os.ReadDir(phpMgd); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					pushPHP(filepath.Join(phpMgd, e.Name()), "managed", true)
				}
			}
		}
	}
	for _, extra := range extraDirs {
		scanExtraForBinary(extra, "php.exe", 2, func(dir string) {
			pushPHP(dir, "custom", false)
		})
	}

	machineHasPHP := false
	for _, it := range winEnv.PathItems {
		if it.Scope == ScopeMachine && isPHPPathSegment(it.Expanded) {
			machineHasPHP = true
			break
		}
	}

	vers := make([]RuntimeVersion, len(cands))
	var wg sync.WaitGroup
	for i, c := range cands {
		wg.Add(1)
		go func(idx int, rc rawPHP) {
			defer wg.Done()
			exe := filepath.Join(rc.dir, "php.exe")
			ver := ""
			if out, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, exe, "-v"); err == nil || strings.TrimSpace(out) != "" {
				if v != "" {
					ver = v
				} else {
					ver = ExtractVersion(out)
				}
			}
			if ver == "" {
				ver = filepath.Base(filepath.Dir(rc.dir))
			}
			isActive := activeRealNorm != "" && NormalizePathKey(resolveRealPath(exe)) == activeRealNorm
			vers[idx] = RuntimeVersion{
				ID:           fmt.Sprintf("php:%s", NormalizePathKey(rc.dir)),
				RuntimeID:    "php",
				Version:      ver,
				Label:        fmt.Sprintf("PHP %s (%s)", ver, rc.source),
				Source:       rc.source,
				RootDir:      rc.dir,
				BinDir:       rc.dir,
				Executable:   exe,
				Active:       isActive,
				InPath:       isActive || pathSet[NormalizePathKey(rc.dir)],
				CanSwitch:    true,
				CanUninstall: rc.canUninstall && !isActive,
				NeedsAdmin:   machineHasPHP && !IsWindowsAdmin(),
				SwitchHint:   "Update PHP directory in PATH",
			}
		}(i, c)
	}
	wg.Wait()

	for _, rv := range vers {
		if rv.Active {
			g.ActiveVersion = rv.Version
			g.ActivePath = rv.Executable
			break
		}
	}
	sortRuntimeVersionsDesc(vers)
	g.Versions = vers
	return g
}

func isPHPPathSegment(expanded string) bool {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expanded), "/", `\`))
	return strings.Contains(low, `xampp`) || strings.HasSuffix(low, `\php`) || strings.Contains(low, `\php\`) || strings.Contains(low, `\php-`)
}

// --- 7. .NET SDK ---

func discoverDotnetGroup(ctx context.Context, _ envscan.Environment, pathSet map[string]bool) *RuntimeGroup {
	dotnetExe, err := exec.LookPath("dotnet.exe")
	if err != nil {
		cand := `C:\Program Files\dotnet\dotnet.exe`
		if info, serr := os.Stat(cand); serr == nil && !info.IsDir() {
			dotnetExe = cand
		}
	}
	if dotnetExe == "" {
		return nil
	}
	g := &RuntimeGroup{
		ID:             "dotnet",
		Name:           ".NET SDK",
		Category:       "language",
		Manager:        "dotnet CLI",
		ManagerPath:    dotnetExe,
		ActivePath:     dotnetExe,
		SupportsRemote: true,
		VerifyCmd:      "dotnet --info",
		DocsURL:        "https://dotnet.microsoft.com/download",
	}

	activeVer := ""
	if out, _, err := probeBinaryVersionCached(ctx, 2*time.Second, dotnetExe, "--version"); err == nil {
		activeVer = strings.TrimSpace(firstLine(out))
		g.ActiveVersion = activeVer
	}
	if out, err := runHiddenCommand(ctx, 2*time.Second, dotnetExe, "--list-sdks"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
			if line == "" {
				continue
			}
			verPart, rest, ok := strings.Cut(line, " [")
			if !ok {
				continue
			}
			ver := strings.TrimSpace(verPart)
			sdkBase := strings.TrimRight(strings.TrimSpace(rest), "]")
			sdkDir := filepath.Join(sdkBase, ver)
			isActive := ver == activeVer
			g.Versions = append(g.Versions, RuntimeVersion{
				ID:         "dotnet:" + ver,
				RuntimeID:  "dotnet",
				Version:    ver,
				Label:      ".NET SDK " + ver,
				Source:     "dotnet",
				RootDir:    sdkDir,
				BinDir:     filepath.Dir(dotnetExe),
				Executable: dotnetExe,
				Active:     isActive,
				InPath:     pathSet[NormalizePathKey(filepath.Dir(dotnetExe))],
				CanSwitch:  false,
				SwitchHint: "Use global.json to pin per-project SDK",
			})
		}
	}
	sortRuntimeVersionsDesc(g.Versions)
	return g
}

// --- 8. Swift ---

func discoverSwiftGroup(ctx context.Context, env envscan.Environment, winEnv WinEnvState, pathSet map[string]bool) *RuntimeGroup {
	swiftExe, _ := exec.LookPath("swift.exe")
	tcBase := ""
	if env.LocalAppDataDir != "" {
		tcBase = filepath.Join(env.LocalAppDataDir, "Programs", "Swift", "Toolchains")
	}
	if swiftExe == "" && (tcBase == "" || !dirExists(tcBase)) {
		return nil
	}
	sdkRoot := envVarLookup(winEnv, "SDKROOT")
	g := &RuntimeGroup{
		ID:           "swift",
		Name:         "Swift",
		Category:     "language",
		Manager:      "Swift Toolchains",
		HomeEnvKey:   "SDKROOT",
		HomeEnvValue: sdkRoot,
		VerifyCmd:    "swift --version",
		DocsURL:      "https://www.swift.org/install/windows/",
	}
	activeRealNorm := NormalizePathKey(resolveRealPath(swiftExe))

	seen := map[string]bool{}
	addSwift := func(tcDir, source string) {
		binDir := filepath.Join(tcDir, "usr", "bin")
		exe := filepath.Join(binDir, "swift.exe")
		if info, err := os.Stat(exe); err != nil || info.IsDir() {
			return
		}
		key := NormalizePathKey(resolveRealPath(exe))
		if seen[key] {
			return
		}
		seen[key] = true
		ver := ExtractVersion(filepath.Base(tcDir))
		if ver == "" {
			if _, v, err := probeBinaryVersionCached(ctx, 2*time.Second, exe, "--version"); err == nil && v != "" {
				ver = v
			}
		}
		isActive := activeRealNorm != "" && key == activeRealNorm
		rv := RuntimeVersion{
			ID:         "swift:" + filepath.Base(tcDir),
			RuntimeID:  "swift",
			Version:    ver,
			Label:      "Swift " + filepath.Base(tcDir),
			Source:     source,
			RootDir:    tcDir,
			BinDir:     binDir,
			Executable: exe,
			Active:     isActive,
			InPath:     isActive || pathSet[NormalizePathKey(binDir)],
			CanSwitch:  true,
			SwitchHint: "Promote Swift toolchain bin in User PATH",
		}
		if sdkRoot != "" {
			rv.EnvVars = map[string]string{"SDKROOT": sdkRoot}
		}
		g.Versions = append(g.Versions, rv)
		if isActive {
			g.ActiveVersion = ver
			g.ActivePath = exe
		}
	}

	if tcBase != "" {
		if ents, err := os.ReadDir(tcBase); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					addSwift(filepath.Join(tcBase, e.Name()), "swift")
				}
			}
		}
	}
	if swiftExe != "" {
		addSwift(filepath.Dir(filepath.Dir(filepath.Dir(resolveRealPath(swiftExe)))), "system")
	}
	return g
}

// --- 9. C / C++ 工具链 (GCC MinGW-w64 / LLVM Clang / CMake) ---

func discoverCPPGroup(ctx context.Context, _ envscan.Environment, winEnv WinEnvState, pathSet map[string]bool) *RuntimeGroup {
	g := &RuntimeGroup{
		ID:           "cpp",
		Name:         "C / C++ Toolchains",
		Category:     "toolchain",
		Manager:      "GCC / LLVM / CMake",
		HomeEnvKey:   "LIBCLANG_PATH",
		HomeEnvValue: envVarLookup(winEnv, "LIBCLANG_PATH"),
		VerifyCmd:    "gcc --version && clang --version",
		DocsURL:      "https://winlibs.com/",
	}

	seen := map[string]bool{}
	addCompiler := func(exe, labelPrefix, source string, activeExe string) {
		if info, err := os.Stat(exe); err != nil || info.IsDir() {
			return
		}
		key := NormalizePathKey(resolveRealPath(exe))
		if seen[key] {
			return
		}
		seen[key] = true
		ver := ""
		if _, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, exe, "--version"); err == nil && v != "" {
			ver = v
		}
		isActive := activeExe != "" && NormalizePathKey(resolveRealPath(activeExe)) == key
		binDir := filepath.Dir(exe)
		rv := RuntimeVersion{
			ID:         fmt.Sprintf("cpp:%s:%s", labelPrefix, key),
			RuntimeID:  "cpp",
			Version:    ver,
			Label:      fmt.Sprintf("%s %s (%s)", labelPrefix, ver, source),
			Source:     source,
			RootDir:    filepath.Dir(binDir),
			BinDir:     binDir,
			Executable: exe,
			Active:     isActive,
			InPath:     isActive || pathSet[NormalizePathKey(binDir)],
			CanSwitch:  true,
			SwitchHint: "Promote toolchain bin in User PATH",
		}
		g.Versions = append(g.Versions, rv)
		if isActive && g.ActiveVersion == "" {
			g.ActiveVersion = labelPrefix + " " + ver
			g.ActivePath = exe
		}
	}

	actGCC, _ := exec.LookPath("gcc.exe")
	actClang, _ := exec.LookPath("clang.exe")
	actCMake, _ := exec.LookPath("cmake.exe")

	if actGCC != "" {
		src := "MinGW"
		if strings.Contains(strings.ToLower(actGCC), "winlibs") {
			src = "WinLibs UCRT"
		}
		addCompiler(actGCC, "GCC", src, actGCC)
	}
	if actClang != "" {
		src := "LLVM"
		if strings.Contains(strings.ToLower(actClang), "swift") {
			src = "Swift Clang"
		}
		addCompiler(actClang, "Clang", src, actClang)
	}
	// 检查独立 LLVM 目录（即使被 Swift Clang 遮蔽也能发现并允许一键置顶！）
	for _, llvmDir := range []string{`C:\Program Files\LLVM\bin`, envVarLookup(winEnv, "LIBCLANG_PATH")} {
		if llvmDir != "" {
			addCompiler(filepath.Join(llvmDir, "clang.exe"), "Clang", "LLVM", actClang)
		}
	}
	if actCMake != "" {
		addCompiler(actCMake, "CMake", "system", actCMake)
	}
	return g
}

// --- 10. Android SDK ---

func discoverAndroidGroup(_ envscan.Environment, winEnv WinEnvState, pathSet map[string]bool) *RuntimeGroup {
	sdkRoot := firstNonEmptyStr(envVarLookup(winEnv, "ANDROID_HOME"), envVarLookup(winEnv, "ANDROID_SDK_ROOT"))
	if sdkRoot == "" || !dirExists(sdkRoot) {
		return nil
	}
	g := &RuntimeGroup{
		ID:           "android",
		Name:         "Android SDK",
		Category:     "platform",
		Manager:      "ANDROID_HOME",
		HomeEnvKey:   "ANDROID_HOME",
		HomeEnvValue: sdkRoot,
		ActivePath:   sdkRoot,
		VerifyCmd:    "adb version",
		DocsURL:      "https://developer.android.com/studio",
	}

	ptBin := filepath.Join(sdkRoot, "platform-tools")
	adbExe := filepath.Join(ptBin, "adb.exe")
	if ents, err := os.ReadDir(filepath.Join(sdkRoot, "platforms")); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				g.Versions = append(g.Versions, RuntimeVersion{
					ID:         "android:platform:" + e.Name(),
					RuntimeID:  "android",
					Version:    e.Name(),
					Label:      "Platform " + e.Name(),
					Source:     "sdk",
					RootDir:    filepath.Join(sdkRoot, "platforms", e.Name()),
					BinDir:     ptBin,
					Executable: adbExe,
					Active:     true,
					InPath:     pathSet[NormalizePathKey(ptBin)],
				})
			}
		}
	}
	if ents, err := os.ReadDir(filepath.Join(sdkRoot, "build-tools")); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				g.Versions = append(g.Versions, RuntimeVersion{
					ID:         "android:bt:" + e.Name(),
					RuntimeID:  "android",
					Version:    e.Name(),
					Label:      "Build-Tools " + e.Name(),
					Source:     "sdk",
					RootDir:    filepath.Join(sdkRoot, "build-tools", e.Name()),
					BinDir:     filepath.Join(sdkRoot, "build-tools", e.Name()),
					Executable: filepath.Join(sdkRoot, "build-tools", e.Name(), "aapt2.exe"),
					Active:     false,
					InPath:     pathSet[NormalizePathKey(filepath.Join(sdkRoot, "build-tools", e.Name()))],
				})
			}
		}
	}
	if len(g.Versions) == 0 {
		g.Versions = append(g.Versions, RuntimeVersion{
			ID:         "android:root",
			RuntimeID:  "android",
			Version:    "SDK",
			Label:      "Android SDK",
			Source:     "sdk",
			RootDir:    sdkRoot,
			BinDir:     ptBin,
			Executable: adbExe,
			Active:     true,
			InPath:     pathSet[NormalizePathKey(ptBin)],
		})
	}
	g.ActiveVersion = fmt.Sprintf("%d packages", len(g.Versions))
	return g
}

// --- 11. Bun ---

func discoverBunGroup(ctx context.Context, env envscan.Environment, pathSet map[string]bool) *RuntimeGroup {
	bunExe, err := exec.LookPath("bun.exe")
	if err != nil && env.HomeDir != "" {
		cand := filepath.Join(env.HomeDir, ".bun", "bin", "bun.exe")
		if info, serr := os.Stat(cand); serr == nil && !info.IsDir() {
			bunExe = cand
		}
	}
	if bunExe == "" {
		return nil
	}
	ver := ""
	if _, v, err := probeBinaryVersionCached(ctx, 1800*time.Millisecond, bunExe, "--version"); err == nil && v != "" {
		ver = v
	}
	binDir := filepath.Dir(bunExe)
	return &RuntimeGroup{
		ID:            "bun",
		Name:          "Bun",
		Category:      "language",
		Manager:       "bun upgrade",
		ActiveVersion: ver,
		ActivePath:    bunExe,
		VerifyCmd:     "bun --version",
		DocsURL:       "https://bun.sh",
		Versions: []RuntimeVersion{{
			ID:         "bun:" + ver,
			RuntimeID:  "bun",
			Version:    ver,
			Label:      "Bun v" + ver,
			Source:     "system",
			RootDir:    filepath.Dir(binDir),
			BinDir:     binDir,
			Executable: bunExe,
			Active:     true,
			InPath:     pathSet[NormalizePathKey(binDir)],
		}},
	}
}

// --- 运行时切换与卸载引擎 ---

// SwitchRuntimeVersion 将本机默认激活版本切换到指定 RuntimeVersion，所有注册表修改自动备份、按需 UAC 并立即广播热刷新
func SwitchRuntimeVersion(ctx context.Context, rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	defer InvalidateToolVersionCache()
	if strings.TrimSpace(rv.RuntimeID) == "" || strings.TrimSpace(rv.Executable) == "" {
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_switch_invalid_target", "Invalid runtime version target", nil, nil)
	}
	switch rv.RuntimeID {
	case "node":
		return switchNodeVersion(ctx, rv, snapDir)
	case "java":
		return switchJavaVersion(rv, snapDir)
	case "python":
		return switchPythonVersion(rv, snapDir)
	case "go":
		return switchGoVersion(rv, snapDir)
	case "rust":
		return switchRustVersion(ctx, rv)
	case "php":
		return switchPHPVersion(rv, snapDir)
	case "swift", "cpp":
		return switchGenericUserPathVersion(rv, snapDir)
	default:
		return switchGenericUserPathVersion(rv, snapDir)
	}
}

func switchNodeVersion(ctx context.Context, rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	if rv.Source == "nvm" {
		nvmExe, _ := exec.LookPath("nvm.exe")
		if nvmExe == "" {
			if home := os.Getenv("NVM_HOME"); home != "" {
				nvmExe = filepath.Join(home, "nvm.exe")
			}
		}
		if nvmExe != "" {
			out, err := runHiddenCommand(ctx, 10*time.Second, nvmExe, "use", rv.Version)
			usedElevated := false
			lowOut := strings.ToLower(out)
			if err != nil || strings.Contains(lowOut, "access is denied") || strings.Contains(lowOut, "exit status") || strings.Contains(lowOut, "privileg") || strings.Contains(lowOut, "elevation") {
				usedElevated = true
				if eerr := runElevatedHidden(nvmExe, "use "+rv.Version, 20*time.Second); eerr != nil {
					return EnvMutationResult{}, eerr
				}
			}
			RefreshWindowsEnvironment()
			return EnvMutationResult{
				Summary:      fmt.Sprintf("Switched Node.js to v%s via nvm", rv.Version),
				TargetPath:   nvmExe,
				Changed:      true,
				UsedElevated: usedElevated,
				Refreshed:    true,
				Detail:       strings.TrimSpace(out),
			}, nil
		}
	}
	if rv.Source == "fnm" {
		if fnmExe, err := exec.LookPath("fnm.exe"); err == nil {
			out, err := runHiddenCommand(ctx, 10*time.Second, fnmExe, "default", rv.Version)
			if err != nil {
				return EnvMutationResult{}, fmt.Errorf("fnm default %s failed: %s (%w)", rv.Version, strings.TrimSpace(out), err)
			}
			RefreshWindowsEnvironment()
			return EnvMutationResult{
				Summary:    fmt.Sprintf("Switched Node.js to v%s via fnm", rv.Version),
				TargetPath: fnmExe,
				Changed:    true,
				Refreshed:  true,
				Detail:     strings.TrimSpace(out),
			}, nil
		}
	}
	return switchGenericUserPathVersion(rv, snapDir)
}

func switchJavaVersion(rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	state := ReadWinEnvState()
	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	machineHasJava := hasMachineJavaEnv(state)
	var changes []EnvVarChange

	if machineHasJava {
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "JAVA_HOME",
			Value:   rv.RootDir,
			RegType: "REG_SZ",
		})
		// 将 Machine PATH 中原有的具体 JDK bin 替换为 %JAVA_HOME%\bin，保证永远与 JAVA_HOME 同步
		newMachinePath, _ := ReplaceMatchingDirInPath(state.MachinePathRaw, `%JAVA_HOME%\bin`, expandMap, isJavaPathSegment)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "Path",
			Value:   newMachinePath,
			RegType: "REG_EXPAND_SZ",
		})
		// 若 User 级也设置了 JAVA_HOME，一并同步避免遮蔽
		for _, v := range state.Vars {
			if v.Scope == ScopeUser && strings.EqualFold(v.Name, "JAVA_HOME") {
				changes = append(changes, EnvVarChange{
					Scope:   ScopeUser,
					Name:    "JAVA_HOME",
					Value:   rv.RootDir,
					RegType: "REG_SZ",
				})
				break
			}
		}
	} else {
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "JAVA_HOME",
			Value:   rv.RootDir,
			RegType: "REG_SZ",
		})
		newUserPath, _ := ReplaceMatchingDirInPath(state.UserPathRaw, `%JAVA_HOME%\bin`, expandMap, isJavaPathSegment)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "Path",
			Value:   newUserPath,
			RegType: "REG_EXPAND_SZ",
		})
	}

	return ApplyEnvBatchWithBackup(changes, fmt.Sprintf("Switch Java (JDK) to %s (%s)", rv.Version, rv.RootDir), snapDir)
}

func switchPythonVersion(rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	state := ReadWinEnvState()
	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	dirs := []string{rv.BinDir}
	scriptsDir := filepath.Join(rv.RootDir, "Scripts")
	if dirExists(scriptsDir) {
		dirs = append(dirs, scriptsDir)
	}

	// 若 Machine PATH 中存在旧 Python 抢占，则需要置顶到 Machine PATH；否则全在 User PATH 免 UAC 即可生效
	machineHasPy := false
	for _, it := range state.PathItems {
		if it.Scope == ScopeMachine && isPythonPathSegment(it.Expanded) {
			machineHasPy = true
			break
		}
	}

	var changes []EnvVarChange
	if machineHasPy {
		newM := PromoteDirsInPath(state.MachinePathRaw, dirs, expandMap)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "Path",
			Value:   newM,
			RegType: "REG_EXPAND_SZ",
		})
	} else {
		newU := PromoteDirsInPath(state.UserPathRaw, dirs, expandMap)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "Path",
			Value:   newU,
			RegType: "REG_EXPAND_SZ",
		})
	}
	return ApplyEnvBatchWithBackup(changes, fmt.Sprintf("Switch Python to %s (%s)", rv.Version, rv.RootDir), snapDir)
}

func switchGoVersion(rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	state := ReadWinEnvState()
	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	machineHasGo := false
	for _, it := range state.PathItems {
		if it.Scope == ScopeMachine && isGoPathSegment(it.Raw, it.Expanded) {
			machineHasGo = true
			break
		}
	}

	var changes []EnvVarChange
	if machineHasGo {
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "GOROOT",
			Value:   rv.RootDir,
			RegType: "REG_SZ",
		})
		newM, _ := ReplaceMatchingDirInPath(state.MachinePathRaw, `%GOROOT%\bin`, expandMap, isGoPathSegment)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "Path",
			Value:   newM,
			RegType: "REG_EXPAND_SZ",
		})
	} else {
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "GOROOT",
			Value:   rv.RootDir,
			RegType: "REG_SZ",
		})
		newU, _ := ReplaceMatchingDirInPath(state.UserPathRaw, `%GOROOT%\bin`, expandMap, isGoPathSegment)
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "Path",
			Value:   newU,
			RegType: "REG_EXPAND_SZ",
		})
	}
	return ApplyEnvBatchWithBackup(changes, fmt.Sprintf("Switch Go to go%s (%s)", rv.Version, rv.RootDir), snapDir)
}

func switchRustVersion(ctx context.Context, rv RuntimeVersion) (EnvMutationResult, error) {
	rustupExe, err := exec.LookPath("rustup.exe")
	if err != nil {
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_rustup_missing", "rustup.exe not found in PATH", nil, err)
	}
	out, err := runHiddenCommand(ctx, 12*time.Second, rustupExe, "default", rv.Label)
	if err != nil {
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_rustup_switch_failed", "Failed to switch Rust toolchain ({output})", i18n.Args{"output": strings.TrimSpace(out)}, err)
	}
	return EnvMutationResult{
		Summary:    fmt.Sprintf("Switched Rust toolchain to %s", rv.Label),
		TargetPath: rustupExe,
		Changed:    true,
		Refreshed:  true,
		Detail:     strings.TrimSpace(out),
	}, nil
}

func switchPHPVersion(rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	state := ReadWinEnvState()
	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	machineHasPHP := false
	for _, it := range state.PathItems {
		if it.Scope == ScopeMachine && isPHPPathSegment(it.Expanded) {
			machineHasPHP = true
			break
		}
	}

	var changes []EnvVarChange
	if machineHasPHP {
		newM, _ := ReplaceMatchingDirInPath(state.MachinePathRaw, rv.BinDir, expandMap, func(_, exp string) bool {
			return isPHPPathSegment(exp)
		})
		changes = append(changes, EnvVarChange{
			Scope:   ScopeMachine,
			Name:    "Path",
			Value:   newM,
			RegType: "REG_EXPAND_SZ",
		})
	} else {
		newU, _ := ReplaceMatchingDirInPath(state.UserPathRaw, rv.BinDir, expandMap, func(_, exp string) bool {
			return isPHPPathSegment(exp)
		})
		changes = append(changes, EnvVarChange{
			Scope:   ScopeUser,
			Name:    "Path",
			Value:   newU,
			RegType: "REG_EXPAND_SZ",
		})
	}
	return ApplyEnvBatchWithBackup(changes, fmt.Sprintf("Switch PHP to %s (%s)", rv.Version, rv.BinDir), snapDir)
}

func switchGenericUserPathVersion(rv RuntimeVersion, snapDir string) (EnvMutationResult, error) {
	state := ReadWinEnvState()
	machineMap, _ := readRegEnvAll(winreg.LOCAL_MACHINE, winMachineEnvRegPath)
	userMap, _ := readRegEnvAll(winreg.CURRENT_USER, winUserEnvRegPath)
	expandMap := buildExpansionEnvMap(machineMap, userMap)

	newU := PromoteDirsInPath(state.UserPathRaw, []string{rv.BinDir}, expandMap)
	return ApplyEnvBatchWithBackup([]EnvVarChange{{
		Scope:   ScopeUser,
		Name:    "Path",
		Value:   newU,
		RegType: "REG_EXPAND_SZ",
	}}, fmt.Sprintf("Promote %s (%s) in User PATH", rv.Label, rv.BinDir), snapDir)
}

// UninstallRuntimeVersion 安全卸载受控版本（nvm / rustup / uv / AgentDeck 托管目录）
func UninstallRuntimeVersion(ctx context.Context, rv RuntimeVersion) error {
	defer InvalidateToolVersionCache()
	if rv.Active {
		return i18n.NewError("t_err_envmgr_uninstall_active", "Cannot uninstall the currently active version; switch to another version first", nil, nil)
	}
	switch {
	case rv.RuntimeID == "node" && rv.Source == "nvm":
		nvmExe, err := exec.LookPath("nvm.exe")
		if err != nil {
			return err
		}
		out, err := runHiddenCommand(ctx, 20*time.Second, nvmExe, "uninstall", rv.Version)
		if err != nil {
			return i18n.NewError("t_err_envmgr_uninstall_failed", "Failed to uninstall {label} ({output})", i18n.Args{"label": rv.Label, "output": strings.TrimSpace(out)}, err)
		}
		return nil
	case rv.RuntimeID == "rust" && rv.Source == "rustup":
		rustupExe, err := exec.LookPath("rustup.exe")
		if err != nil {
			return err
		}
		out, err := runHiddenCommand(ctx, 20*time.Second, rustupExe, "toolchain", "uninstall", rv.Label)
		if err != nil {
			return i18n.NewError("t_err_envmgr_uninstall_failed", "Failed to uninstall {label} ({output})", i18n.Args{"label": rv.Label, "output": strings.TrimSpace(out)}, err)
		}
		return nil
	case rv.RuntimeID == "python" && rv.Source == "uv":
		uvExe, err := exec.LookPath("uv.exe")
		if err != nil {
			return err
		}
		out, err := runHiddenCommand(ctx, 20*time.Second, uvExe, "python", "uninstall", rv.Version)
		if err != nil {
			return i18n.NewError("t_err_envmgr_uninstall_failed", "Failed to uninstall {label} ({output})", i18n.Args{"label": rv.Label, "output": strings.TrimSpace(out)}, err)
		}
		return nil
	case rv.Source == "managed":
		managedRoot := ManagedRuntimesRoot()
		target := rv.RootDir
		// 若解压带嵌套一层（如 runtimes\go\go1.24.2\go），删除版本目录而非仅子目录
		parent := filepath.Dir(target)
		if isSubPathOf(parent, filepath.Join(managedRoot, rv.RuntimeID)) {
			target = parent
		}
		if !isSubPathOf(target, managedRoot) {
			return i18n.NewError("t_err_envmgr_uninstall_unsafe_path", "Refusing to delete directory outside managed runtimes root: {dir}", i18n.Args{"dir": target}, nil)
		}
		return os.RemoveAll(target)
	default:
		return i18n.NewError("t_err_envmgr_uninstall_unsupported", "System-installed versions should be removed via Windows Settings or package manager", nil, nil)
	}
}

// --- 公共辅助 ---

func dirExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func findSingleNestedDirWithFile(dir, relFile string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		cand := filepath.Join(dir, e.Name())
		if info, err := os.Stat(filepath.Join(cand, relFile)); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func scanExtraForBinary(root, relFile string, maxDepth int, onFound func(dir string)) {
	root = strings.TrimSpace(root)
	if root == "" || !dirExists(root) {
		return
	}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if info, err := os.Stat(filepath.Join(dir, relFile)); err == nil && !info.IsDir() {
			onFound(dir)
			return
		}
		if depth >= maxDepth {
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range ents {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.EqualFold(e.Name(), "node_modules") {
				continue
			}
			walk(filepath.Join(dir, e.Name()), depth+1)
		}
	}
	walk(root, 0)
}

func sortRuntimeVersionsDesc(vers []RuntimeVersion) {
	sort.SliceStable(vers, func(i, j int) bool {
		if vers[i].Active != vers[j].Active {
			return vers[i].Active
		}
		if cmp, ok := CompareVersion(vers[i].Version, vers[j].Version); ok && cmp != 0 {
			return cmp > 0
		}
		return vers[i].Label > vers[j].Label
	})
}
