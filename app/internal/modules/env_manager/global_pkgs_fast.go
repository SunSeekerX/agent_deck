package envmgr

import (
	"debug/pe"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"agent_deck/internal/core/env"
)

func resolveRealPathCross(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	if rp, err := filepath.EvalSymlinks(p); err == nil && rp != "" {
		return filepath.Clean(rp)
	}
	return filepath.Clean(p)
}

func resolveNpmGlobalPrefixFast(env envscan.Environment) string {
	cfg := loadNpmrcConfig(env, "npm")
	if strings.TrimSpace(cfg.Prefix) != "" {
		return filepath.Clean(cfg.Prefix)
	}
	if runtime.GOOS == "windows" {
		appData := env.AppDataDir
		if appData == "" {
			appData = os.Getenv("APPDATA")
		}
		if appData != "" {
			cand := filepath.Join(appData, "npm")
			if dirExistsCross(cand) {
				return cand
			}
		}
		if npmExe, err := exec.LookPath("npm"); err == nil {
			dir := filepath.Dir(resolveRealPathCross(npmExe))
			if dirExistsCross(filepath.Join(dir, "node_modules")) {
				return dir
			}
		}
		return ""
	}
	if npmExe, err := exec.LookPath("npm"); err == nil {
		realNpm := resolveRealPathCross(npmExe)
		// Usually <prefix>/bin/npm or <prefix>/lib/node_modules/npm/bin/npm-cli.js
		dir := filepath.Dir(filepath.Dir(realNpm))
		if dirExistsCross(filepath.Join(dir, "lib", "node_modules")) {
			return dir
		}
		// Walk up looking for lib/node_modules
		cur := filepath.Dir(realNpm)
		for i := 0; i < 5; i++ {
			if filepath.Base(cur) == "node_modules" {
				parent := filepath.Dir(cur)
				if filepath.Base(parent) == "lib" {
					return filepath.Dir(parent)
				}
				return parent
			}
			next := filepath.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}
	return ""
}

func listNpmGlobalPackagesFast(env envscan.Environment) ([]GlobalPackage, bool) {
	if _, err := exec.LookPath("npm"); err != nil {
		return nil, false
	}
	prefix := resolveNpmGlobalPrefixFast(env)
	if prefix == "" {
		return nil, false
	}
	var nmDir string
	if runtime.GOOS == "windows" {
		nmDir = filepath.Join(prefix, "node_modules")
	} else {
		nmDir = filepath.Join(prefix, "lib", "node_modules")
		if !dirExistsCross(nmDir) {
			nmDir = filepath.Join(prefix, "node_modules")
		}
	}
	return readNpmGlobalPackagesDir(nmDir, "npm")
}

// readNpmGlobalPackagesDir directly reads top-level package.json files from an npm node_modules directory
// (supporting both regular packages and @scope/* scoped packages) without spawning npm.
func readNpmGlobalPackagesDir(nodeModulesDir, managerID string) ([]GlobalPackage, bool) {
	entries, err := os.ReadDir(nodeModulesDir)
	if err != nil {
		return nil, false
	}
	out := make([]GlobalPackage, 0, len(entries))
	seen := make(map[string]bool, len(entries))

	addFromPkgDir := func(pkgDir, fallbackName string) {
		raw, rerr := os.ReadFile(filepath.Join(pkgDir, "package.json"))
		if rerr != nil {
			return
		}
		var meta struct {
			Name     string `json:"name"`
			Version  string `json:"version"`
			Homepage string `json:"homepage"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			return
		}
		name := strings.TrimSpace(meta.Name)
		if name == "" {
			name = fallbackName
		}
		ver := strings.TrimSpace(meta.Version)
		if name == "" || ver == "" {
			return
		}
		key := strings.ToLower(name)
		if seen[key] {
			return
		}
		seen[key] = true
		hp := strings.TrimSpace(meta.Homepage)
		if hp == "" {
			hp = "https://www.npmjs.com/package/" + name
		}
		out = append(out, GlobalPackage{
			Name:      name,
			Version:   ver,
			ManagerID: managerID,
			Homepage:  hp,
		})
	}

	for _, e := range entries {
		name := e.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(nodeModulesDir, name)
		if !e.IsDir() {
			info, serr := os.Stat(full)
			if serr != nil || !info.IsDir() {
				continue
			}
		}
		if strings.HasPrefix(name, "@") {
			subEntries, serr := os.ReadDir(full)
			if serr != nil {
				continue
			}
			for _, se := range subEntries {
				subName := se.Name()
				if subName == "" || strings.HasPrefix(subName, ".") {
					continue
				}
				subFull := filepath.Join(full, subName)
				if !se.IsDir() {
					info, stErr := os.Stat(subFull)
					if stErr != nil || !info.IsDir() {
						continue
					}
				}
				addFromPkgDir(subFull, name+"/"+subName)
			}
			continue
		}
		addFromPkgDir(full, name)
	}

	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, true
}

func resolvePnpmGlobalDirFast(env envscan.Environment) string {
	var bases []string
	if ph := strings.TrimSpace(os.Getenv("PNPM_HOME")); ph != "" {
		bases = append(bases, ph)
	}
	if runtime.GOOS == "windows" {
		localApp := env.LocalAppDataDir
		if localApp == "" {
			localApp = os.Getenv("LOCALAPPDATA")
		}
		if localApp != "" {
			bases = append(bases, filepath.Join(localApp, "pnpm"))
		}
	} else {
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			bases = append(bases, filepath.Join(xdg, "pnpm"))
		}
		home := env.HomeDir
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			bases = append(bases, filepath.Join(home, ".local", "share", "pnpm"))
		}
	}

	for _, base := range bases {
		globalRoot := filepath.Join(base, "global")
		entries, err := os.ReadDir(globalRoot)
		if err != nil {
			continue
		}
		bestVer := -1
		bestDir := ""
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			n, perr := strconv.Atoi(e.Name())
			if perr != nil {
				continue
			}
			cand := filepath.Join(globalRoot, e.Name())
			if _, serr := os.Stat(filepath.Join(cand, "package.json")); serr == nil && n > bestVer {
				bestVer = n
				bestDir = cand
			}
		}
		if bestDir != "" {
			return bestDir
		}
	}
	return ""
}

func listPnpmGlobalPackagesFast(env envscan.Environment) ([]GlobalPackage, bool) {
	if _, err := exec.LookPath("pnpm"); err != nil {
		return nil, false
	}
	globalDir := resolvePnpmGlobalDirFast(env)
	if globalDir == "" {
		return nil, false
	}
	return readPnpmGlobalPackagesDir(globalDir)
}

// readPnpmGlobalPackagesDir reads top-level global pnpm dependencies from <globalDir>/package.json
// and resolves exact installed versions from <globalDir>/node_modules/<pkg>/package.json.
func readPnpmGlobalPackagesDir(globalDir string) ([]GlobalPackage, bool) {
	raw, err := os.ReadFile(filepath.Join(globalDir, "package.json"))
	if err != nil {
		return nil, false
	}
	var rootPkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal(raw, &rootPkg) != nil {
		return nil, false
	}
	nmDir := filepath.Join(globalDir, "node_modules")
	out := make([]GlobalPackage, 0, len(rootPkg.Dependencies))
	for name, spec := range rootPkg.Dependencies {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		pkgParts := append([]string{nmDir}, strings.Split(name, "/")...)
		pkgJSONPath := filepath.Join(append(pkgParts, "package.json")...)
		ver := ""
		hp := ""
		if braw, rerr := os.ReadFile(pkgJSONPath); rerr == nil {
			var meta struct {
				Version  string `json:"version"`
				Homepage string `json:"homepage"`
			}
			if json.Unmarshal(braw, &meta) == nil {
				ver = strings.TrimSpace(meta.Version)
				hp = strings.TrimSpace(meta.Homepage)
			}
		}
		if ver == "" {
			ver = strings.TrimLeft(strings.TrimSpace(spec), "^~=")
		}
		if ver == "" {
			continue
		}
		if hp == "" {
			hp = "https://www.npmjs.com/package/" + name
		}
		out = append(out, GlobalPackage{
			Name:      name,
			Version:   ver,
			ManagerID: "pnpm",
			Homepage:  hp,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, true
}

func listCargoGlobalPackagesFast(env envscan.Environment) ([]GlobalPackage, bool) {
	if _, err := exec.LookPath("cargo"); err != nil {
		return nil, false
	}
	cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME"))
	if cargoHome == "" {
		home := env.HomeDir
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			cargoHome = filepath.Join(home, ".cargo")
		}
	}
	if cargoHome == "" {
		return nil, false
	}
	return readCargoCrates2File(filepath.Join(cargoHome, ".crates2.json"))
}

// readCargoCrates2File parses Cargo's ~/.cargo/.crates2.json directly without spawning `cargo install --list`.
func readCargoCrates2File(path string) ([]GlobalPackage, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var doc struct {
		Installs map[string]struct {
			Bins []string `json:"bins"`
		} `json:"installs"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Installs == nil {
		return nil, false
	}
	out := make([]GlobalPackage, 0, len(doc.Installs))
	for key, info := range doc.Installs {
		// Key format: "<name> <version> (<source>)"
		fields := strings.Fields(strings.TrimSpace(key))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimSpace(fields[0])
		ver := strings.TrimPrefix(strings.TrimSpace(fields[1]), "v")
		if name == "" || ver == "" {
			continue
		}
		bins := append([]string(nil), info.Bins...)
		sort.Strings(bins)
		out = append(out, GlobalPackage{
			Name:      name,
			Version:   ver,
			ManagerID: "cargo",
			Homepage:  "https://crates.io/crates/" + name,
			Binaries:  strings.Join(bins, ", "),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, true
}

func isWindowsStorePythonPath(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	return strings.Contains(low, `\microsoft\windowsapps\`)
}

func detectWindowsPythonUserSiteTag(pyRoot, realPy string) (string, bool) {
	entries, err := os.ReadDir(pyRoot)
	if err != nil {
		return "", false
	}
	var verDigits string
	var freeThreaded bool
	found := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		low := strings.ToLower(e.Name())
		// 仅匹配 python3XX.dll / python3XXt.dll，排除通用兼容层 python3.dll
		if !strings.HasPrefix(low, "python3") || !strings.HasSuffix(low, ".dll") || low == "python3.dll" {
			continue
		}
		mid := strings.TrimSuffix(strings.TrimPrefix(low, "python"), ".dll")
		ft := false
		if strings.HasSuffix(mid, "t") {
			ft = true
			mid = strings.TrimSuffix(mid, "t")
		}
		if len(mid) < 2 {
			continue
		}
		allDigits := true
		for i := 0; i < len(mid); i++ {
			if mid[i] < '0' || mid[i] > '9' {
				allDigits = false
				break
			}
		}
		if !allDigits {
			continue
		}
		found++
		verDigits = mid
		freeThreaded = ft
	}
	if found != 1 {
		return "", false
	}

	peFile, err := pe.Open(realPy)
	if err != nil {
		return "", false
	}
	machine := peFile.Machine
	_ = peFile.Close()

	var archSuffix string
	switch machine {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		archSuffix = ""
	case pe.IMAGE_FILE_MACHINE_I386:
		archSuffix = "-32"
	case pe.IMAGE_FILE_MACHINE_ARM64:
		archSuffix = "-arm64"
	default:
		return "", false
	}

	tag := "Python" + verDigits
	if freeThreaded {
		tag += "t"
	}
	tag += archSuffix
	return tag, true
}

func hasPythonSpecialSiteConfig(pyRoot string) bool {
	if _, err := os.Stat(filepath.Join(pyRoot, "pyvenv.cfg")); err == nil {
		return true
	}
	entries, err := os.ReadDir(pyRoot)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), "._pth") {
			return true
		}
	}
	return false
}

func parsePOSIXPythonMinorVersion(realPy string) (string, bool) {
	base := strings.ToLower(filepath.Base(realPy))
	if !strings.HasPrefix(base, "python3.") {
		return "", false
	}
	rest := strings.TrimPrefix(base, "python")
	rest = strings.TrimSuffix(rest, "t")
	parts := strings.Split(rest, ".")
	if len(parts) < 2 || parts[0] != "3" || parts[1] == "" {
		return "", false
	}
	for i := 0; i < len(parts[1]); i++ {
		if parts[1][i] < '0' || parts[1][i] > '9' {
			return "", false
		}
	}
	return "3." + parts[1], true
}

func listPipGlobalPackagesFast(env envscan.Environment) ([]GlobalPackage, bool) {
	// 存在自定义 PYTHONPATH 时回退到真实解释器，避免漏扫自定义搜索路径中的包
	if strings.TrimSpace(os.Getenv("PYTHONPATH")) != "" {
		return nil, false
	}

	var pyExe string
	if runtime.GOOS == "windows" {
		p, err := exec.LookPath("python")
		if err != nil || isWindowsStorePythonPath(p) {
			return nil, false
		}
		pyExe = p
	} else {
		p, err := exec.LookPath("python3")
		if err != nil {
			p, err = exec.LookPath("python")
			if err != nil {
				return nil, false
			}
		}
		pyExe = p
	}

	realPy := resolveRealPathCross(pyExe)
	pyDir := filepath.Dir(realPy)
	noUserSite := os.Getenv("PYTHONNOUSERSITE") != ""
	var siteDirs []string
	if runtime.GOOS == "windows" {
		pyRoot := pyDir
		if strings.EqualFold(filepath.Base(pyDir), "scripts") {
			pyRoot = filepath.Dir(pyDir)
		}
		if hasPythonSpecialSiteConfig(pyRoot) {
			return nil, false
		}
		if !noUserSite {
			tag, ok := detectWindowsPythonUserSiteTag(pyRoot, realPy)
			if !ok {
				return nil, false
			}
			userBase := strings.TrimSpace(os.Getenv("PYTHONUSERBASE"))
			if userBase == "" {
				roaming := firstNonEmptyStr(os.Getenv("APPDATA"), env.AppDataDir)
				if roaming == "" {
					return nil, false
				}
				userBase = filepath.Join(roaming, "Python")
			}
			// 按 CPython site.py 优先级将用户级 site-packages 置于系统 site-packages 之前
			siteDirs = append(siteDirs, filepath.Join(userBase, tag, "site-packages"))
		}
		siteDirs = append(siteDirs, filepath.Join(pyRoot, "Lib", "site-packages"))
	} else {
		prefix := filepath.Dir(pyDir)
		if hasPythonSpecialSiteConfig(prefix) {
			return nil, false
		}
		xy, ok := parsePOSIXPythonMinorVersion(realPy)
		if !ok {
			return nil, false
		}
		if !noUserSite {
			userBase := strings.TrimSpace(os.Getenv("PYTHONUSERBASE"))
			home := firstNonEmptyStr(os.Getenv("HOME"), env.HomeDir)
			if runtime.GOOS == "darwin" {
				if userBase == "" {
					if home == "" {
						return nil, false
					}
					userBase = filepath.Join(home, "Library", "Python", xy)
				}
				siteDirs = append(siteDirs, filepath.Join(userBase, "lib", "python", "site-packages"))
			} else {
				if userBase == "" {
					if home == "" {
						return nil, false
					}
					userBase = filepath.Join(home, ".local")
				}
				siteDirs = append(siteDirs, filepath.Join(userBase, "lib", "python"+xy, "site-packages"))
			}
		}
		siteDirs = append(siteDirs, filepath.Join(prefix, "lib", "python"+xy, "site-packages"))
		siteDirs = append(siteDirs, filepath.Join(prefix, "lib", "python3", "dist-packages"))
	}

	pkgs, ok := readPipSitePackagesDirs(siteDirs)
	if !ok || len(pkgs) == 0 {
		return nil, false
	}
	return pkgs, true
}

// readPipSitePackagesDirs scans *.dist-info/METADATA and *.egg-info metadata files directly in Python site-packages directories.
// If any .egg-link or directory-adding .pth file is found, it falls back safely (returns false) so pip resolves editable/custom paths accurately.
func readPipSitePackagesDirs(siteDirs []string) ([]GlobalPackage, bool) {
	seen := map[string]bool{}
	var out []GlobalPackage
	anyReadable := false

	for _, dir := range siteDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		anyReadable = true
		for _, e := range entries {
			lowName := strings.ToLower(e.Name())
			if !e.IsDir() && strings.HasSuffix(lowName, ".egg-link") {
				return nil, false
			}
			if !e.IsDir() && strings.HasSuffix(lowName, ".pth") {
				if pthAddsExtraDir(filepath.Join(dir, e.Name())) {
					return nil, false
				}
				continue
			}
			var metaPath string
			if e.IsDir() && strings.HasSuffix(lowName, ".dist-info") {
				metaPath = filepath.Join(dir, e.Name(), "METADATA")
			} else if strings.HasSuffix(lowName, ".egg-info") {
				if e.IsDir() {
					metaPath = filepath.Join(dir, e.Name(), "PKG-INFO")
				} else {
					metaPath = filepath.Join(dir, e.Name())
				}
			} else {
				continue
			}
			name, ver := readDistInfoMetadata(metaPath)
			if name == "" || ver == "" {
				continue
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, GlobalPackage{
				Name:      name,
				Version:   ver,
				ManagerID: "pip",
				Homepage:  "https://pypi.org/project/" + name + "/",
			})
		}
	}
	if !anyReadable {
		return nil, false
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, true
}

func pthAddsExtraDir(pthFile string) bool {
	raw, err := os.ReadFile(pthFile)
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// 可执行行也能修改 sys.path，不能静态证明安全时交给真实解释器。
		return true
	}
	return false
}

func readDistInfoMetadata(metaPath string) (name, version string) {
	f, err := os.Open(metaPath)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	if n <= 0 {
		return "", ""
	}
	text := string(buf[:n])
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if rawLine == "" {
			// RFC822 header ends at first blank line; description body follows.
			break
		}
		if name == "" && strings.HasPrefix(rawLine, "Name:") {
			name = strings.TrimSpace(strings.TrimPrefix(rawLine, "Name:"))
		} else if version == "" && strings.HasPrefix(rawLine, "Version:") {
			version = strings.TrimSpace(strings.TrimPrefix(rawLine, "Version:"))
		}
		if name != "" && version != "" {
			break
		}
	}
	return name, version
}

func normalizePyPkgName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	repl := strings.NewReplacer("-", "_", ".", "_")
	return repl.Replace(s)
}

func listUVToolGlobalPackagesFast(env envscan.Environment) ([]GlobalPackage, bool) {
	if _, err := exec.LookPath("uv"); err != nil {
		return nil, false
	}
	var candidates []string
	if dir := strings.TrimSpace(os.Getenv("UV_TOOL_DIR")); dir != "" {
		candidates = append(candidates, dir)
	}
	if runtime.GOOS == "windows" {
		if appData := firstNonEmptyStr(env.AppDataDir, os.Getenv("APPDATA")); appData != "" {
			candidates = append(candidates, filepath.Join(appData, "uv", "tools"))
		}
		if localApp := firstNonEmptyStr(env.LocalAppDataDir, os.Getenv("LOCALAPPDATA")); localApp != "" {
			candidates = append(candidates, filepath.Join(localApp, "uv", "tools"))
		}
	} else {
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			candidates = append(candidates, filepath.Join(xdg, "uv", "tools"))
		}
		if home := env.HomeDir; home != "" {
			candidates = append(candidates, filepath.Join(home, ".local", "share", "uv", "tools"))
		} else if h, err := os.UserHomeDir(); err == nil && h != "" {
			candidates = append(candidates, filepath.Join(h, ".local", "share", "uv", "tools"))
		}
	}
	for _, dir := range candidates {
		if dirExistsCross(dir) {
			return readUVToolsDir(dir)
		}
	}
	return nil, false
}

// readUVToolsDir reads uv tool receipts and venv dist-info METADATA directly without spawning `uv tool list`.
func readUVToolsDir(toolsDir string) ([]GlobalPackage, bool) {
	entries, err := os.ReadDir(toolsDir)
	if err != nil {
		return nil, false
	}
	out := make([]GlobalPackage, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		toolDir := filepath.Join(toolsDir, e.Name())
		receiptPath := filepath.Join(toolDir, "uv-receipt.toml")
		rawReceipt, rerr := os.ReadFile(receiptPath)
		if rerr != nil {
			continue
		}
		bins := parseUVReceiptEntrypoints(string(rawReceipt))
		wantNorm := normalizePyPkgName(e.Name())

		var siteDirs []string
		winSite := filepath.Join(toolDir, "Lib", "site-packages")
		if dirExistsCross(winSite) {
			siteDirs = append(siteDirs, winSite)
		}
		if unixSites, _ := filepath.Glob(filepath.Join(toolDir, "lib", "python*", "site-packages")); len(unixSites) > 0 {
			siteDirs = append(siteDirs, unixSites...)
		}

		pkgName, pkgVer := "", ""
		for _, sd := range siteDirs {
			sEntries, serr := os.ReadDir(sd)
			if serr != nil {
				continue
			}
			for _, se := range sEntries {
				if !se.IsDir() || !strings.HasSuffix(strings.ToLower(se.Name()), ".dist-info") {
					continue
				}
				n, v := readDistInfoMetadata(filepath.Join(sd, se.Name(), "METADATA"))
				if n != "" && v != "" && normalizePyPkgName(n) == wantNorm {
					pkgName = n
					pkgVer = v
					break
				}
			}
			if pkgVer != "" {
				break
			}
		}
		if pkgVer == "" {
			// Incomplete metadata; fall back to `uv tool list` for accuracy.
			return nil, false
		}
		if pkgName == "" {
			pkgName = e.Name()
		}
		sort.Strings(bins)
		out = append(out, GlobalPackage{
			Name:      pkgName,
			Version:   pkgVer,
			ManagerID: "uv_tool",
			Homepage:  "https://pypi.org/project/" + pkgName + "/",
			Binaries:  strings.Join(bins, ", "),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, true
}

func parseUVReceiptEntrypoints(raw string) []string {
	var bins []string
	inEntrypoint := false
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "#") {
			continue
		}
		if strings.HasPrefix(tr, "[") {
			inEntrypoint = tr == "[[tool.entrypoints]]"
			continue
		}
		if !inEntrypoint {
			continue
		}
		if k, v, ok := strings.Cut(tr, "="); ok && strings.TrimSpace(k) == "name" {
			val := strings.Trim(strings.TrimSpace(v), `"'`)
			if val != "" {
				bins = append(bins, val)
			}
		}
	}
	return bins
}
