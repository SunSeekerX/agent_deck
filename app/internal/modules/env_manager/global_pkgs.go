package envmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// GlobalPkgManagerDef 描述某种开发语言关联的全局包管理器（如 npm / pnpm / pip / uv tool / cargo）
type GlobalPkgManagerDef struct {
	ID        string `json:"id"` // npm | pnpm | pip | uv_tool | cargo
	RuntimeID string `json:"runtimeId"`
	Label     string `json:"label"`
	ToolID    string `json:"toolId"` // 对应 EnvReport.Tools.ID
}

// GlobalPackage 表示一个已安装的全局包及其当前版本与可更新状态
type GlobalPackage struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	LatestVersion string `json:"latestVersion,omitempty"`
	Outdated      bool   `json:"outdated,omitempty"`
	UpdateChecked bool   `json:"updateChecked,omitempty"`
	ManagerID     string `json:"managerId"`
	Homepage      string `json:"homepage,omitempty"`
	Binaries      string `json:"binaries,omitempty"`
}

// GlobalPackageVersionOption 表示单个包拉取到的可选版本或 dist-tag（如 latest / next / 具体版本号）
type GlobalPackageVersionOption struct {
	Value string `json:"value"` // 写入命令的版本或 tag，如 "0.175.0" 或 "latest"
	Label string `json:"label"` // 展示标签，如 "latest (0.175.0)" 或 "0.174.0"
	IsTag bool   `json:"isTag,omitempty"`
}

// GlobalPackagesReport 汇总指定环境下某个包管理器的全部全局包
type GlobalPackagesReport struct {
	Env                envscan.Environment `json:"env"`
	RuntimeID          string              `json:"runtimeId"`
	ManagerID          string              `json:"managerId"`
	ListCmd            string              `json:"listCmd"`
	OutdatedCmd        string              `json:"outdatedCmd,omitempty"`
	CheckedUpdate      bool                `json:"checkedUpdate"`
	UpdateError        string              `json:"updateError,omitempty"`
	UpdateCheckedCount int                 `json:"updateCheckedCount"`
	OutdatedCount      int                 `json:"outdatedCount"`
	Packages           []GlobalPackage     `json:"packages"`
	Error              string              `json:"error,omitempty"`
	ElapsedMs          int64               `json:"elapsedMs"`
	ScannedAt          time.Time           `json:"scannedAt"`
}

// GlobalPkgActionSpec 描述批量执行时单个包的目标版本选择
type GlobalPkgActionSpec struct {
	Name          string
	TargetVersion string // 空或 "latest" 表示更新至最新版，具体版本号如 "0.175.0" 表示锁定安装该版本
}

// RuntimeGlobalManagers 返回指定语言运行时支持的全局包管理器列表
func RuntimeGlobalManagers(runtimeID string) []GlobalPkgManagerDef {
	switch runtimeID {
	case "node":
		return []GlobalPkgManagerDef{
			{ID: "npm", RuntimeID: "node", Label: "npm (-g)", ToolID: "npm"},
			{ID: "pnpm", RuntimeID: "node", Label: "pnpm (-g)", ToolID: "pnpm"},
		}
	case "python":
		return []GlobalPkgManagerDef{
			{ID: "pip", RuntimeID: "python", Label: "pip", ToolID: "python"},
			{ID: "uv_tool", RuntimeID: "python", Label: "uv tool", ToolID: "uv"},
		}
	case "rust":
		return []GlobalPkgManagerDef{
			{ID: "cargo", RuntimeID: "rust", Label: "Cargo", ToolID: "cargo"},
		}
	default:
		return nil
	}
}

// RuntimeCompanionToolIDs 返回某语言运行时关联展示在概览卡上的核心包管理器与工具链 ID
func RuntimeCompanionToolIDs(runtimeID string) []string {
	switch runtimeID {
	case "node":
		return []string{"npm", "pnpm", "yarn", "nvm"}
	case "python":
		return []string{"uv", "pipx"}
	case "rust":
		return []string{"cargo", "rustup"}
	case "php":
		return []string{"composer"}
	case "cpp":
		return []string{"gcc", "clang", "cmake"}
	case "android":
		return []string{"adb"}
	default:
		return nil
	}
}

// ToolToRuntimeAndManager 将「运行时与工具链扫描」中的 ToolID 映射至对应的多版本运行时与全局包管理器，实现双向联动跳转
func ToolToRuntimeAndManager(toolID string) (runtimeID string, globalMgrID string) {
	switch toolID {
	case "node", "nvm":
		return "node", ""
	case "npm":
		return "node", "npm"
	case "pnpm":
		return "node", "pnpm"
	case "yarn":
		return "node", "npm"
	case "python":
		return "python", "pip"
	case "uv":
		return "python", "uv_tool"
	case "pipx":
		return "python", ""
	case "go":
		return "go", ""
	case "rustc", "rustup":
		return "rust", ""
	case "cargo":
		return "rust", "cargo"
	case "java":
		return "java", ""
	case "php", "composer":
		return "php", ""
	case "dotnet":
		return "dotnet", ""
	case "swift":
		return "swift", ""
	case "bun":
		return "bun", ""
	case "gcc", "clang", "cmake":
		return "cpp", ""
	case "adb":
		return "android", ""
	default:
		return "", ""
	}
}

// ListGlobalPackages 列出指定目标环境（Windows 或 WSL）下某全局包管理器已安装的全部全局包
func ListGlobalPackages(ctx context.Context, env envscan.Environment, managerID string) GlobalPackagesReport {
	start := time.Now()
	rtID := managerRuntimeID(managerID)
	rep := GlobalPackagesReport{
		Env:       env,
		RuntimeID: rtID,
		ManagerID: managerID,
		ScannedAt: start,
	}

	var out string
	var err error
	isWSL := env.Kind == envscan.KindWSL

	switch managerID {
	case "npm":
		rep.ListCmd = "npm list -g --depth=0 --json"
		if isWSL {
			out, err = runWSLCommandCross(ctx, 12*time.Second, env, wslInitManagersPrefix+"npm list -g --depth=0 --json --no-update-notifier --loglevel=error")
			rep.Packages = ParseNpmGlobalListJSON(out, "npm")
		} else if fastPkgs, ok := listNpmGlobalPackagesFast(env); ok {
			rep.Packages = fastPkgs
		} else if exe, lerr := exec.LookPath("npm"); lerr == nil {
			out, err = runCmdHiddenCross(ctx, 12*time.Second, exe, "list", "-g", "--depth=0", "--json", "--no-update-notifier", "--loglevel=error")
			rep.Packages = ParseNpmGlobalListJSON(out, "npm")
		} else {
			err = lerr
		}
	case "pnpm":
		rep.ListCmd = "pnpm list -g --depth=0 --json"
		if isWSL {
			out, err = runWSLCommandCross(ctx, 10*time.Second, env, wslInitManagersPrefix+rep.ListCmd)
			rep.Packages = ParsePnpmGlobalListJSON(out)
		} else if fastPkgs, ok := listPnpmGlobalPackagesFast(env); ok {
			rep.Packages = fastPkgs
		} else if exe, lerr := exec.LookPath("pnpm"); lerr == nil {
			out, err = runCmdHiddenCross(ctx, 10*time.Second, exe, "list", "-g", "--depth=0", "--json")
			rep.Packages = ParsePnpmGlobalListJSON(out)
		} else {
			err = lerr
		}
	case "pip":
		if isWSL {
			rep.ListCmd = "python3 -m pip list --format=json"
			out, err = runWSLCommandCross(ctx, 10*time.Second, env, wslInitManagersPrefix+rep.ListCmd)
			rep.Packages = ParsePipListJSON(out)
		} else {
			rep.ListCmd = "python -m pip list --format=json"
			if fastPkgs, ok := listPipGlobalPackagesFast(env); ok {
				rep.Packages = fastPkgs
			} else if exe, lerr := exec.LookPath("python"); lerr == nil {
				out, err = runCmdHiddenCross(ctx, 10*time.Second, exe, "-m", "pip", "list", "--format=json")
				rep.Packages = ParsePipListJSON(out)
			} else {
				err = lerr
			}
		}
	case "uv_tool":
		rep.ListCmd = "uv tool list"
		if isWSL {
			out, err = runWSLCommandCross(ctx, 10*time.Second, env, wslInitManagersPrefix+rep.ListCmd)
			rep.Packages = ParseUVToolList(out)
		} else if fastPkgs, ok := listUVToolGlobalPackagesFast(env); ok {
			rep.Packages = fastPkgs
		} else if exe, lerr := exec.LookPath("uv"); lerr == nil {
			out, err = runCmdHiddenCross(ctx, 10*time.Second, exe, "tool", "list")
			rep.Packages = ParseUVToolList(out)
		} else {
			err = lerr
		}
	case "cargo":
		rep.ListCmd = "cargo install --list"
		if isWSL {
			out, err = runWSLCommandCross(ctx, 10*time.Second, env, wslInitManagersPrefix+rep.ListCmd)
			rep.Packages = ParseCargoInstallList(out)
		} else if fastPkgs, ok := listCargoGlobalPackagesFast(env); ok {
			rep.Packages = fastPkgs
		} else if exe, lerr := exec.LookPath("cargo"); lerr == nil {
			out, err = runCmdHiddenCross(ctx, 10*time.Second, exe, "install", "--list")
			rep.Packages = ParseCargoInstallList(out)
		} else {
			err = lerr
		}
	}

	if err != nil && len(rep.Packages) == 0 {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 220 {
			msg = msg[:220] + "..."
		}
		rep.Error = msg
	}
	rep.ElapsedMs = time.Since(start).Milliseconds()
	return rep
}

func managerRuntimeID(managerID string) string {
	switch managerID {
	case "npm", "pnpm":
		return "node"
	case "pip", "uv_tool":
		return "python"
	case "cargo":
		return "rust"
	default:
		return ""
	}
}

// decodeFirstJSON 从可能夹杂 stderr 警告/npm notice 的合并输出中安全解码首个合法 JSON 对象或数组
func decodeFirstJSON(raw string, openByte byte, dst any) bool {
	offset := 0
	for offset < len(raw) {
		idx := strings.IndexByte(raw[offset:], openByte)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		dec := json.NewDecoder(strings.NewReader(raw[pos:]))
		if err := dec.Decode(dst); err == nil {
			return true
		}
		offset = pos + 1
	}
	return false
}

// ParseNpmGlobalListJSON 解析 `npm list -g --depth=0 --json` 输出
func ParseNpmGlobalListJSON(raw, mgrID string) []GlobalPackage {
	var doc struct {
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if !decodeFirstJSON(raw, '{', &doc) {
		return nil
	}
	out := make([]GlobalPackage, 0, len(doc.Dependencies))
	for name, info := range doc.Dependencies {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		out = append(out, GlobalPackage{
			Name:      name,
			Version:   strings.TrimSpace(info.Version),
			ManagerID: mgrID,
			Homepage:  "https://www.npmjs.com/package/" + name,
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// ParsePnpmGlobalListJSON 解析 `pnpm list -g --depth=0 --json` 输出
func ParsePnpmGlobalListJSON(raw string) []GlobalPackage {
	var arr []struct {
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if !decodeFirstJSON(raw, '[', &arr) || len(arr) == 0 {
		return ParseNpmGlobalListJSON(raw, "pnpm")
	}
	seen := map[string]bool{}
	var out []GlobalPackage
	for _, entry := range arr {
		for name, info := range entry.Dependencies {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, GlobalPackage{
				Name:      name,
				Version:   strings.TrimSpace(info.Version),
				ManagerID: "pnpm",
				Homepage:  "https://www.npmjs.com/package/" + name,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// ParsePipListJSON 解析 `pip list --format=json` 输出
func ParsePipListJSON(raw string) []GlobalPackage {
	var arr []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if !decodeFirstJSON(raw, '[', &arr) {
		return nil
	}
	out := make([]GlobalPackage, 0, len(arr))
	for _, it := range arr {
		if n := strings.TrimSpace(it.Name); n != "" {
			out = append(out, GlobalPackage{
				Name:      n,
				Version:   strings.TrimSpace(it.Version),
				ManagerID: "pip",
				Homepage:  "https://pypi.org/project/" + n + "/",
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// ParseUVToolList 解析 `uv tool list` 文本输出
func ParseUVToolList(raw string) []GlobalPackage {
	var out []GlobalPackage
	for _, line := range strings.Split(raw, "\n") {
		trimEnd := strings.TrimRight(line, "\r\n")
		if trimEnd == "" {
			continue
		}
		if strings.HasPrefix(trimEnd, "-") || strings.HasPrefix(trimEnd, " ") || strings.HasPrefix(trimEnd, "\t") {
			bin := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(trimEnd), "-"))
			if bin != "" && len(out) > 0 {
				if out[len(out)-1].Binaries != "" {
					out[len(out)-1].Binaries += ", " + bin
				} else {
					out[len(out)-1].Binaries = bin
				}
			}
			continue
		}
		fields := strings.Fields(trimEnd)
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "v") {
			name := fields[0]
			ver := strings.TrimPrefix(fields[1], "v")
			out = append(out, GlobalPackage{
				Name:      name,
				Version:   ver,
				ManagerID: "uv_tool",
				Homepage:  "https://pypi.org/project/" + name + "/",
			})
		}
	}
	return out
}

// ParseCargoInstallList 解析 `cargo install --list` 文本输出
func ParseCargoInstallList(raw string) []GlobalPackage {
	var out []GlobalPackage
	for _, line := range strings.Split(raw, "\n") {
		trimEnd := strings.TrimRight(line, "\r\n")
		if trimEnd == "" {
			continue
		}
		if strings.HasPrefix(trimEnd, " ") || strings.HasPrefix(trimEnd, "\t") {
			bin := strings.TrimSpace(trimEnd)
			if bin != "" && len(out) > 0 {
				if out[len(out)-1].Binaries != "" {
					out[len(out)-1].Binaries += ", " + bin
				} else {
					out[len(out)-1].Binaries = bin
				}
			}
			continue
		}
		// 形如 `ripgrep v14.1.1:` 或 `foo v0.3.0 (D:\path):`
		if !strings.HasSuffix(trimEnd, ":") {
			continue
		}
		fields := strings.Fields(strings.TrimSuffix(trimEnd, ":"))
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "v") {
			name := fields[0]
			ver := strings.TrimPrefix(fields[1], "v")
			out = append(out, GlobalPackage{
				Name:      name,
				Version:   ver,
				ManagerID: "cargo",
				Homepage:  "https://crates.io/crates/" + name,
			})
		}
	}
	return out
}

// ParseNpmOutdatedJSON 解析 `npm outdated -g --json` 输出，返回 pkg -> latestVersion
func ParseNpmOutdatedJSON(raw string) map[string]string {
	var doc map[string]struct {
		Current string `json:"current"`
		Wanted  string `json:"wanted"`
		Latest  string `json:"latest"`
	}
	if !decodeFirstJSON(raw, '{', &doc) {
		return map[string]string{}
	}
	out := make(map[string]string, len(doc))
	for k, v := range doc {
		lat := strings.TrimSpace(v.Latest)
		if lat == "" {
			lat = strings.TrimSpace(v.Wanted)
		}
		if lat != "" {
			out[k] = lat
		}
	}
	return out
}

// ParsePipOutdatedJSON 解析 `pip list --outdated --format=json` 输出
func ParsePipOutdatedJSON(raw string) map[string]string {
	var arr []struct {
		Name          string `json:"name"`
		LatestVersion string `json:"latest_version"`
	}
	if !decodeFirstJSON(raw, '[', &arr) {
		return map[string]string{}
	}
	out := make(map[string]string, len(arr))
	for _, it := range arr {
		if n := strings.TrimSpace(it.Name); n != "" && it.LatestVersion != "" {
			out[strings.ToLower(n)] = strings.TrimSpace(it.LatestVersion)
		}
	}
	return out
}

// CheckGlobalPackagesOutdated 探测全部已安装全局包的最新可用版本，返回 map[pkgLower]latestVersion 与实际执行命令
func CheckGlobalPackagesOutdated(ctx context.Context, env envscan.Environment, managerID string, pkgs []GlobalPackage) (map[string]string, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	isWSL := env.Kind == envscan.KindWSL
	switch managerID {
	case "npm", "pnpm":
		res := checkNpmPackagesLatest(ctx, env, managerID, pkgs)
		return res, GlobalPackagesUpdateCommand(managerID), globalPackagesCheckError(ctx, pkgs, res)

	case "pip":
		cmdStr := "python -m pip list --outdated --format=json"
		var out string
		var err error
		if isWSL {
			cmdStr = "python3 -m pip list --outdated --format=json"
			out, err = runWSLCommandCross(ctx, 25*time.Second, env, wslInitManagersPrefix+cmdStr)
		} else if exe, lerr := exec.LookPath("python"); lerr == nil {
			out, err = runCmdHiddenCross(ctx, 25*time.Second, exe, "-m", "pip", "list", "--outdated", "--format=json")
		} else {
			err = lerr
		}
		res := ParsePipOutdatedJSON(out)
		var parsed []json.RawMessage
		if err != nil {
			return res, cmdStr, err
		}
		if !decodeFirstJSON(out, '[', &parsed) {
			return res, cmdStr, fmt.Errorf("invalid pip outdated JSON")
		}
		for _, pkg := range pkgs {
			key := strings.ToLower(pkg.Name)
			if res[key] == "" {
				res[key] = pkg.Version
			}
		}
		return res, cmdStr, globalPackagesCheckError(ctx, pkgs, res)
	case "uv_tool":
		res := checkPyPILatestConcurrent(ctx, pkgs)
		return res, "GET https://pypi.org/pypi/<pkg>/json", globalPackagesCheckError(ctx, pkgs, res)
	case "cargo":
		res := checkCratesLatestConcurrent(ctx, pkgs)
		return res, "GET https://crates.io/api/v1/crates/<crate>", globalPackagesCheckError(ctx, pkgs, res)

	default:
		return map[string]string{}, "", nil
	}
}

func globalPackagesCheckError(ctx context.Context, pkgs []GlobalPackage, versions map[string]string) error {
	failed := 0
	for _, pkg := range pkgs {
		if versions[strings.ToLower(pkg.Name)] == "" {
			failed++
		}
	}
	if failed > 0 {
		return i18n.NewError("t_err_env_gpkg_check_incomplete", "Update check incomplete: {failed} of {total} packages could not be checked", i18n.Args{"failed": failed, "total": len(pkgs)}, ctx.Err())
	}
	return ctx.Err()
}

// Native queries retain each environment's scoped registry, credentials and TLS configuration.
func runNpmView(ctx context.Context, env envscan.Environment, managerID, pkg string, fields ...string) (string, error) {
	if managerID != "npm" && managerID != "pnpm" {
		return "", fmt.Errorf("unsupported package manager")
	}
	name := strings.TrimSuffix(pkg, "@latest")
	if name == "" || name != safePkgToken(name) || strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("invalid package name")
	}
	args := append([]string{"view", pkg}, fields...)
	args = append(args, "--json")
	if managerID == "npm" {
		args = append(args, "--global", "--no-update-notifier", "--loglevel=error", "--fetch-retries=0", "--color=false")
	}
	if env.Kind == envscan.KindWSL {
		quoted := make([]string, len(args))
		for i, arg := range args {
			quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
		}
		return runWSLCommandCross(ctx, 12*time.Second, env, wslInitManagersPrefix+managerID+" "+strings.Join(quoted, " "))
	}
	exe, err := exec.LookPath(managerID)
	if err != nil {
		return "", err
	}
	return runCmdHiddenCross(ctx, 12*time.Second, exe, args...)
}

func GlobalPackagesUpdateCommand(managerID string) string {
	cmd := managerID + " view <pkg> dist-tags.latest --json"
	if managerID == "npm" {
		cmd += " --global"
	}
	return cmd
}

func checkNpmPackagesLatest(ctx context.Context, env envscan.Environment, managerID string, pkgs []GlobalPackage) map[string]string {
	res := map[string]string{}
	if len(pkgs) == 0 || ctx.Err() != nil {
		return res
	}

	useDirectHTTP := env.Kind != envscan.KindWSL
	var cfg npmrcConfig
	var client *http.Client
	if useDirectHTTP {
		cfg = loadNpmrcConfig(env, managerID)
		client = buildNpmRegistryHTTPClient(cfg, 8*time.Second)
		defer client.CloseIdleConnections()
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	httpSem := make(chan struct{}, 8)
	cliSem := make(chan struct{}, 4)

	for _, pkg := range pkgs {
		wg.Add(1)
		go func(pkg GlobalPackage) {
			defer wg.Done()
			var version string
			needCLI := !useDirectHTTP

			if useDirectHTTP {
				select {
				case httpSem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				v, fallback := fetchNpmPackageLatestHTTP(ctx, client, cfg, pkg.Name)
				<-httpSem
				version = v
				needCLI = fallback && version == ""
			}

			if needCLI && ctx.Err() == nil {
				select {
				case cliSem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				out, err := runNpmView(ctx, env, managerID, pkg.Name, "dist-tags.latest")
				<-cliSem
				if err == nil {
					version = parseNpmLatestVersion(out)
				}
			}

			if version == "" {
				return
			}
			mu.Lock()
			res[strings.ToLower(pkg.Name)] = strings.TrimSpace(version)
			mu.Unlock()
		}(pkg)
	}
	wg.Wait()
	return res
}

func parseNpmLatestVersion(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		var version string
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if json.Unmarshal([]byte(line), &version) == nil && isValidPackageSemVer(version) {
			return strings.TrimSpace(version)
		}
	}
	return ""
}

func checkPyPILatestConcurrent(ctx context.Context, pkgs []GlobalPackage) map[string]string {
	client := buildEnvHTTPClient(8 * time.Second)
	var mu sync.Mutex
	res := map[string]string{}
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, p := range pkgs {
		pkg := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			u := "https://pypi.org/pypi/" + url.PathEscape(pkg.Name) + "/json"
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var doc struct {
				Info struct {
					Version string `json:"version"`
				} `json:"info"`
			}
			if json.Unmarshal(body, &doc) == nil && doc.Info.Version != "" {
				mu.Lock()
				res[strings.ToLower(pkg.Name)] = strings.TrimSpace(doc.Info.Version)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return res
}

func checkCratesLatestConcurrent(ctx context.Context, pkgs []GlobalPackage) map[string]string {
	client := buildEnvHTTPClient(8 * time.Second)
	var mu sync.Mutex
	res := map[string]string{}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, p := range pkgs {
		pkg := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			u := "https://crates.io/api/v1/crates/" + url.PathEscape(pkg.Name)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", "AgentDeck-EnvManager/1.0")
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var doc struct {
				Crate struct {
					MaxStableVersion string `json:"max_stable_version"`
					NewestVersion    string `json:"newest_version"`
				} `json:"crate"`
			}
			if json.Unmarshal(body, &doc) == nil {
				v := strings.TrimSpace(doc.Crate.MaxStableVersion)
				if v == "" {
					v = strings.TrimSpace(doc.Crate.NewestVersion)
				}
				if v != "" {
					mu.Lock()
					res[strings.ToLower(pkg.Name)] = v
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return res
}

// FetchGlobalPackageVersions 拉取单个全局包的 dist-tags 与近期已发布版本（便于用户精准挑选版本）
func FetchGlobalPackageVersions(ctx context.Context, env envscan.Environment, managerID, pkgName string) ([]GlobalPackageVersionOption, string, error) {
	pkg := strings.TrimSpace(pkgName)
	if pkg == "" {
		return nil, "", nil
	}
	client := buildEnvHTTPClient(10 * time.Second)

	switch managerID {
	case "npm", "pnpm":
		cmd := managerID + " view " + quotePkgSpec(pkg) + " dist-tags versions --json"
		if managerID == "npm" {
			cmd += " --global"
		}
		out, err := runNpmView(ctx, env, managerID, pkg, "dist-tags", "versions")
		if err != nil {
			return nil, cmd, err
		}
		var doc struct {
			Tags     map[string]string `json:"dist-tags"`
			Versions []string          `json:"versions"`
		}
		if !decodeFirstJSON(out, '{', &doc) {
			return nil, cmd, fmt.Errorf("invalid package metadata JSON")
		}
		versions := make(map[string]json.RawMessage, len(doc.Versions))
		for _, v := range doc.Versions {
			versions[v] = json.RawMessage(`{}`)
		}
		raw, err := json.Marshal(struct {
			Tags     map[string]string          `json:"dist-tags"`
			Versions map[string]json.RawMessage `json:"versions"`
		}{doc.Tags, versions})
		if err != nil {
			return nil, cmd, err
		}
		return ParseNpmPackageMetadataVersions(raw), cmd, nil

	case "pip", "uv_tool":
		u := "https://pypi.org/pypi/" + url.PathEscape(pkg) + "/json"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, "GET " + u, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, "GET " + u, err
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if rerr != nil || resp.StatusCode != http.StatusOK {
			return nil, "GET " + u, fmt.Errorf("http %d", resp.StatusCode)
		}
		var doc struct {
			Info struct {
				Version string `json:"version"`
			} `json:"info"`
			Releases map[string]any `json:"releases"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			return nil, "GET " + u, err
		}
		var vers []string
		for v := range doc.Releases {
			low := strings.ToLower(v)
			if strings.Contains(low, "dev") || strings.Contains(low, "a") || strings.Contains(low, "b") || strings.Contains(low, "rc") {
				continue
			}
			vers = append(vers, v)
		}
		sort.Slice(vers, func(i, j int) bool {
			if cmp, ok := comparePythonVersions(vers[i], vers[j]); ok {
				return cmp > 0
			}
			return vers[i] > vers[j]
		})
		opts := make([]GlobalPackageVersionOption, 0, 16)
		if doc.Info.Version != "" {
			opts = append(opts, GlobalPackageVersionOption{
				Value: "latest",
				Label: fmt.Sprintf("latest (%s)", doc.Info.Version),
				IsTag: true,
			})
		}
		for i, v := range vers {
			if i >= 14 {
				break
			}
			opts = append(opts, GlobalPackageVersionOption{Value: v, Label: v})
		}
		return opts, "GET " + u, nil

	case "cargo":
		u := "https://crates.io/api/v1/crates/" + url.PathEscape(pkg) + "/versions?per_page=16"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, "GET " + u, err
		}
		req.Header.Set("User-Agent", "AgentDeck-EnvManager/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return nil, "GET " + u, err
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if rerr != nil || resp.StatusCode != http.StatusOK {
			return nil, "GET " + u, fmt.Errorf("http %d", resp.StatusCode)
		}
		var doc struct {
			Versions []struct {
				Num    string `json:"num"`
				Yanked bool   `json:"yanked"`
			} `json:"versions"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			return nil, "GET " + u, err
		}
		opts := []GlobalPackageVersionOption{{Value: "latest", Label: "latest", IsTag: true}}
		for _, v := range doc.Versions {
			if v.Yanked || v.Num == "" {
				continue
			}
			opts = append(opts, GlobalPackageVersionOption{Value: v.Num, Label: v.Num})
			if len(opts) >= 15 {
				break
			}
		}
		return opts, "GET " + u, nil
	}
	return nil, "", nil
}

// ParseNpmPackageMetadataVersions 解析 npm abbreviated packument JSON，提取 dist-tags 与近 14 个语义化版本
func ParseNpmPackageMetadataVersions(body []byte) []GlobalPackageVersionOption {
	var doc struct {
		DistTags map[string]string          `json:"dist-tags"`
		Versions map[string]json.RawMessage `json:"versions"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil
	}
	var opts []GlobalPackageVersionOption
	tagOrder := []string{"latest", "next", "beta", "canary", "lts"}
	seenTag := map[string]bool{}
	for _, t := range tagOrder {
		if v, ok := doc.DistTags[t]; ok && v != "" {
			seenTag[t] = true
			opts = append(opts, GlobalPackageVersionOption{
				Value: v,
				Label: fmt.Sprintf("%s (%s)", t, v),
				IsTag: true,
			})
		}
	}
	var vers []string
	for v := range doc.Versions {
		if strings.Contains(v, "-") {
			continue // 跳过海量 nightly/alpha 预发布噪音，预发布已通过 dist-tags 提供
		}
		vers = append(vers, v)
	}
	sortVersionStringsDesc(vers)
	seenVal := map[string]bool{}
	for _, o := range opts {
		seenVal[o.Value] = true
	}
	for _, v := range vers {
		if seenVal[v] {
			continue
		}
		seenVal[v] = true
		opts = append(opts, GlobalPackageVersionOption{Value: v, Label: v})
		if len(opts) >= 16 {
			break
		}
	}
	return opts
}

func sortVersionStringsDesc(vers []string) {
	sort.Slice(vers, func(i, j int) bool {
		if cmp, ok := CompareVersion(vers[i], vers[j]); ok && cmp != 0 {
			return cmp > 0
		}
		return vers[i] > vers[j]
	})
}

func safePkgToken(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '@' || r == '/' || r == '-' || r == '_' || r == '.' || r == '+' || r == '=' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// quotePkgSpec 对包含 @ 等字符的包规格加单引号，防止 Windows PowerShell 把 `@scope/pkg` 误解析为 splatting 操作符
func quotePkgSpec(spec string) string {
	if strings.ContainsAny(spec, "@ ") {
		return "'" + spec + "'"
	}
	return spec
}

// BuildGlobalPkgBatchCommand 按用户为每个已勾选包指定的目标版本构造单条可透明执行的原生批量安装/更新命令
func BuildGlobalPkgBatchCommand(env envscan.Environment, managerID string, specs []GlobalPkgActionSpec) string {
	if len(specs) == 0 {
		return ""
	}
	isWSL := env.Kind == envscan.KindWSL
	sep := "; "
	if isWSL {
		sep = " && "
	}

	switch managerID {
	case "npm", "pnpm":
		var tokens []string
		for _, sp := range specs {
			name := safePkgToken(sp.Name)
			if name == "" {
				continue
			}
			ver := safePkgToken(sp.TargetVersion)
			if ver == "" {
				ver = "latest"
			}
			tokens = append(tokens, quotePkgSpec(name+"@"+ver))
		}
		if len(tokens) == 0 {
			return ""
		}
		if managerID == "pnpm" {
			return "pnpm add -g " + strings.Join(tokens, " ")
		}
		return "npm install -g " + strings.Join(tokens, " ")

	case "pip":
		py := "python"
		if isWSL || runtime.GOOS != "windows" {
			py = "python3"
		}
		var tokens []string
		for _, sp := range specs {
			name := safePkgToken(sp.Name)
			if name == "" {
				continue
			}
			ver := safePkgToken(sp.TargetVersion)
			if ver == "" || strings.EqualFold(ver, "latest") {
				tokens = append(tokens, name)
			} else {
				tokens = append(tokens, name+"=="+ver)
			}
		}
		if len(tokens) == 0 {
			return ""
		}
		return py + " -m pip install --upgrade " + strings.Join(tokens, " ")

	case "uv_tool":
		var cmds []string
		for _, sp := range specs {
			name := safePkgToken(sp.Name)
			if name == "" {
				continue
			}
			ver := safePkgToken(sp.TargetVersion)
			if ver == "" || strings.EqualFold(ver, "latest") {
				cmds = append(cmds, "uv tool upgrade "+name)
			} else {
				cmds = append(cmds, fmt.Sprintf("uv tool install --force %s==%s", name, ver))
			}
		}
		return strings.Join(cmds, sep)

	case "cargo":
		var cmds []string
		for _, sp := range specs {
			name := safePkgToken(sp.Name)
			if name == "" {
				continue
			}
			ver := safePkgToken(sp.TargetVersion)
			if ver == "" || strings.EqualFold(ver, "latest") {
				cmds = append(cmds, "cargo install "+name)
			} else {
				cmds = append(cmds, fmt.Sprintf("cargo install %s --version %s --locked", name, ver))
			}
		}
		return strings.Join(cmds, sep)
	}
	return ""
}

// BuildGlobalPkgUninstallCommand 构造单个全局包的原生卸载命令
func BuildGlobalPkgUninstallCommand(env envscan.Environment, managerID, pkgName string) string {
	return BuildGlobalPkgBatchUninstallCommand(env, managerID, []string{pkgName})
}

// BuildGlobalPkgBatchUninstallCommand 构造多个已勾选全局包的单条原生批量卸载命令（自动去重并做安全过滤）
func BuildGlobalPkgBatchUninstallCommand(env envscan.Environment, managerID string, pkgNames []string) string {
	if len(pkgNames) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(pkgNames))
	names := make([]string, 0, len(pkgNames))
	for _, raw := range pkgNames {
		name := safePkgToken(raw)
		if name == "" {
			continue
		}
		lk := strings.ToLower(name)
		if seen[lk] {
			continue
		}
		seen[lk] = true
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	isWSL := env.Kind == envscan.KindWSL
	sep := "; "
	if isWSL {
		sep = " && "
	}

	switch managerID {
	case "npm":
		tokens := make([]string, 0, len(names))
		for _, n := range names {
			tokens = append(tokens, quotePkgSpec(n))
		}
		return "npm uninstall -g " + strings.Join(tokens, " ")
	case "pnpm":
		tokens := make([]string, 0, len(names))
		for _, n := range names {
			tokens = append(tokens, quotePkgSpec(n))
		}
		return "pnpm remove -g " + strings.Join(tokens, " ")
	case "pip":
		py := "python"
		if isWSL || runtime.GOOS != "windows" {
			py = "python3"
		}
		return py + " -m pip uninstall -y " + strings.Join(names, " ")
	case "uv_tool":
		cmds := make([]string, 0, len(names))
		for _, n := range names {
			cmds = append(cmds, "uv tool uninstall "+n)
		}
		return strings.Join(cmds, sep)
	case "cargo":
		return "cargo uninstall " + strings.Join(names, " ")
	default:
		return ""
	}
}
