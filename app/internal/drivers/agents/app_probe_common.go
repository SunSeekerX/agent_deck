package registry

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
)

type installProbeResult struct {
	Kind           InstallKind
	HasDesktopApp  bool
	AppExePath     string
	AppDisplayName string
	AppVersion     string
	HasCLI         bool
	CLIPath        string
}

// editorLauncherOnlyAgents 标识主命令仅用于唤起桌面编辑器窗口（而非独立交互式终端 Agent）的 IDE，
// 避免仅因为 PATH 中存在启动器命令就把纯 IDE 误标为 CLI。
var editorLauncherOnlyAgents = map[string]bool{
	"cursor":   true,
	"zed":      true,
	"windsurf": true,
	"trae":     true,
	"qoder":    true,
	"void":     true,
}

func isDesktopOrIDECategory(category string) bool {
	cat := strings.ToLower(strings.TrimSpace(category))
	return cat == "ide" || cat == "desktop"
}

func specCLICommands(spec AgentSpec) []string {
	cmds := make([]string, 0, 1+len(spec.CLICommandAliases))
	seen := make(map[string]bool, 1+len(spec.CLICommandAliases))
	add := func(raw string) {
		c := strings.TrimSpace(raw)
		if c == "" {
			return
		}
		k := strings.ToLower(c)
		if seen[k] {
			return
		}
		seen[k] = true
		cmds = append(cmds, c)
	}
	add(spec.CLICommand)
	for _, alias := range spec.CLICommandAliases {
		add(alias)
	}
	return cmds
}

func classifyInstallKind(spec AgentSpec, hasDesktop, hasCLI bool) InstallKind {
	cat := strings.ToLower(strings.TrimSpace(spec.Category))
	switch cat {
	case "extension":
		return InstallKindExtension
	case "ide":
		return InstallKindIDE
	case "desktop":
		return InstallKindDesktop
	case "cli":
		return InstallKindCLI
	case "agent":
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindDesktop
	}
	if hasDesktop && hasCLI {
		return InstallKindHybrid
	}
	if hasDesktop {
		return InstallKindDesktop
	}
	if hasCLI {
		return InstallKindCLI
	}
	switch cat {
	case "agent":
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindDesktop
	case "custom":
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindUnknown
	default:
		if strings.TrimSpace(spec.CLICommand) != "" {
			return InstallKindCLI
		}
		return InstallKindUnknown
	}
}

type wslCLICandidate struct {
	path      string
	needsStat bool
}

type wslCLIDirIndex struct {
	byName    map[string][]wslCLICandidate
	fetchedAt time.Time
}

type wslCLIIndexFlight struct {
	done chan struct{}
	idx  *wslCLIDirIndex
}

var (
	wslCLIIndexMu       sync.RWMutex
	wslCLIIndexCache    = map[string]*wslCLIDirIndex{}
	wslCLIIndexInFlight = map[string]*wslCLIIndexFlight{}
)

func invalidateWSLCLIIndexCache() {
	wslCLIIndexMu.Lock()
	wslCLIIndexCache = map[string]*wslCLIDirIndex{}
	wslCLIIndexInFlight = map[string]*wslCLIIndexFlight{}
	wslCLIIndexMu.Unlock()
}

func getOrBuildWSLCLIIndex(env envscan.Environment) *wslCLIDirIndex {
	var pathEnv string
	if root := wslUNCRootFromHome(env.HomeDir); root != "" {
		if lookup := buildWSLEnvLookup(env); lookup != nil {
			pathEnv = lookup("PATH")
		}
	}
	key := env.ID + "|" + filepath.Clean(env.HomeDir) + "|" + strings.TrimSpace(env.Distro) + "|" + pathEnv

	wslCLIIndexMu.RLock()
	cached, ok := wslCLIIndexCache[key]
	wslCLIIndexMu.RUnlock()
	if ok && cached != nil && time.Since(cached.fetchedAt) <= wslEnvCacheTTL {
		return cached
	}

	wslCLIIndexMu.Lock()
	if cached, ok := wslCLIIndexCache[key]; ok && cached != nil && time.Since(cached.fetchedAt) <= wslEnvCacheTTL {
		wslCLIIndexMu.Unlock()
		return cached
	}
	if fl, running := wslCLIIndexInFlight[key]; running {
		wslCLIIndexMu.Unlock()
		<-fl.done
		return fl.idx
	}
	fl := &wslCLIIndexFlight{done: make(chan struct{})}
	wslCLIIndexInFlight[key] = fl
	wslCLIIndexMu.Unlock()

	defer func() {
		wslCLIIndexMu.Lock()
		if wslCLIIndexInFlight[key] == fl {
			delete(wslCLIIndexInFlight, key)
		}
		wslCLIIndexMu.Unlock()
		close(fl.done)
	}()

	idx := buildWSLCLIDirIndex(env, pathEnv)
	fl.idx = idx
	wslCLIIndexMu.Lock()
	if wslCLIIndexInFlight[key] == fl {
		wslCLIIndexCache[key] = idx
	}
	wslCLIIndexMu.Unlock()
	return idx
}

func buildWSLCLIDirIndex(env envscan.Environment, pathEnv string) *wslCLIDirIndex {
	dirs := make([]string, 0, 24)
	seenDirs := make(map[string]bool, 24)
	addDir := func(d string) {
		trimmed := strings.TrimSpace(d)
		if trimmed == "" {
			return
		}
		cleaned := filepath.Clean(trimmed)
		norm := strings.ToLower(cleaned)
		if seenDirs[norm] {
			return
		}
		seenDirs[norm] = true
		dirs = append(dirs, cleaned)
	}

	if root := wslUNCRootFromHome(env.HomeDir); root != "" && pathEnv != "" {
		for _, dir := range strings.Split(pathEnv, ":") {
			if !strings.HasPrefix(dir, "/") {
				continue
			}
			addDir(filepath.Join(root, filepath.FromSlash(dir)))
		}
	}
	if nodeBin := preferredWSLNodeBin(env); nodeBin != "" {
		addDir(nodeBin)
	}
	for _, rel := range [][]string{
		{".gemini", "antigravity-cli", "bin"},
		{".gemini", "bin"},
		{".local", "bin"},
		{".grok", "bin"},
		{".opencode", "bin"},
		{".npm-global", "bin"},
		{".local", "share", "pnpm"},
		{".volta", "bin"},
		{".bun", "bin"},
		{".cargo", "bin"},
		{"go", "bin"},
	} {
		addDir(env.JoinHome(rel...))
	}
	if distro := strings.TrimSpace(env.Distro); distro != "" {
		root := `\\wsl.localhost\` + distro
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(env.HomeDir)), `\\wsl$\`) {
			root = `\\wsl$\` + distro
		}
		addDir(filepath.Join(root, "usr", "local", "bin"))
		addDir(filepath.Join(root, "usr", "bin"))
	}

	byName := make(map[string][]wslCLICandidate, 256)
	confirmed := make(map[string]bool, 256)
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if confirmed[name] {
				continue
			}
			typ := entry.Type()
			full := filepath.Join(dir, name)
			if typ.IsRegular() {
				byName[name] = append(byName[name], wslCLICandidate{path: full, needsStat: false})
				confirmed[name] = true
				continue
			}
			// Symlink 或未知类型：按优先级入列，命中目标命令名时再惰性 os.Stat 验证非目录
			byName[name] = append(byName[name], wslCLICandidate{path: full, needsStat: true})
		}
	}
	return &wslCLIDirIndex{
		byName:    byName,
		fetchedAt: time.Now(),
	}
}

func probeWSLCLIPathForSpec(env envscan.Environment, spec AgentSpec) string {
	for _, cmd := range specCLICommands(spec) {
		if p := probeWSLCLIPath(env, cmd); p != "" {
			if strings.EqualFold(spec.ID, "every_code") && strings.EqualFold(cmd, "code") {
				low := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
				if strings.Contains(low, "microsoft vs code") || strings.Contains(low, "/vscode/") || strings.Contains(low, "/vscode-server/") {
					continue
				}
			}
			return p
		}
	}
	return ""
}

// probeWSLCLIPath 纯 Go 通过每个 WSL 环境单次 os.ReadDir 目录索引探测 CLI 二进制，
// 替代按 Agent × 目录重复发起数百次 9P os.Stat（零子进程开销，保持原 PATH > Node > Home > /usr/local/bin > /usr/bin 优先级）
func probeWSLCLIPath(env envscan.Environment, cliCmd string) string {
	cmd := strings.TrimSpace(cliCmd)
	if cmd == "" || env.Kind != envscan.KindWSL {
		return ""
	}
	if !strings.ContainsAny(cmd, `/\`) {
		idx := getOrBuildWSLCLIIndex(env)
		if idx == nil {
			return ""
		}
		for _, cand := range idx.byName[cmd] {
			if !cand.needsStat || isRegularFile(cand.path) {
				return cand.path
			}
		}
		return ""
	}
	// 含路径分隔符的罕见命令回退直接探测
	if root := wslUNCRootFromHome(env.HomeDir); root != "" {
		if lookup := buildWSLEnvLookup(env); lookup != nil {
			for _, dir := range strings.Split(lookup("PATH"), ":") {
				if !strings.HasPrefix(dir, "/") {
					continue
				}
				candidate := filepath.Join(root, filepath.FromSlash(dir), cmd)
				if isRegularFile(candidate) {
					return candidate
				}
			}
		}
	}
	candidates := []string{
		env.JoinHome(".gemini", "antigravity-cli", "bin", cmd),
		env.JoinHome(".gemini", "bin", cmd),
		env.JoinHome(".local", "bin", cmd),
		env.JoinHome(".grok", "bin", cmd),
		env.JoinHome(".opencode", "bin", cmd),
		env.JoinHome(".npm-global", "bin", cmd),
		env.JoinHome(".local", "share", "pnpm", cmd),
		env.JoinHome(".volta", "bin", cmd),
		env.JoinHome(".bun", "bin", cmd),
		env.JoinHome(".cargo", "bin", cmd),
		env.JoinHome("go", "bin", cmd),
	}
	if nodeBin := preferredWSLNodeBin(env); nodeBin != "" {
		candidates = append([]string{filepath.Join(nodeBin, cmd)}, candidates...)
	}

	if distro := strings.TrimSpace(env.Distro); distro != "" {
		root := `\\wsl.localhost\` + distro
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(env.HomeDir)), `\\wsl$\`) {
			root = `\\wsl$\` + distro
		}
		candidates = append(candidates,
			filepath.Join(root, "usr", "local", "bin", cmd),
			filepath.Join(root, "usr", "bin", cmd),
		)
	}
	for _, cand := range candidates {
		if isRegularFile(cand) {
			return cand
		}
	}
	return ""
}

func isRegularFile(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	info, err := os.Stat(trimmed)
	return err == nil && !info.IsDir()
}

func hasExistingFileRole(files []DiscoveredFile, role string) bool {
	for _, f := range files {
		if strings.EqualFold(f.Spec.Role, role) && f.Exists {
			return true
		}
	}
	return false
}

func preferredWSLNodeBin(env envscan.Environment) string {
	aliasRoot := env.JoinHome(".nvm", "alias")
	value := "default"
	seen := map[string]bool{}
	for i := 0; i < 8 && !seen[value]; i++ {
		seen[value] = true
		if strings.Contains(value, "..") || filepath.IsAbs(value) || strings.Contains(value, ":") {
			break
		}
		raw, err := os.ReadFile(filepath.Join(aliasRoot, filepath.FromSlash(value)))
		if err != nil {
			break
		}
		value = strings.TrimSpace(string(raw))
	}
	prefix := strings.TrimPrefix(value, "v")
	if prefix != "" && prefix[0] >= '0' && prefix[0] <= '9' {
		matches, _ := filepath.Glob(env.JoinHome(".nvm", "versions", "node", "v*", "bin"))
		sort.Slice(matches, func(i, j int) bool {
			a, b := filepath.Base(filepath.Dir(matches[i])), filepath.Base(filepath.Dir(matches[j]))
			cmp, _ := CompareAgentVersions(a, b)
			return cmp > 0
		})
		for _, bin := range matches {
			version := strings.TrimPrefix(filepath.Base(filepath.Dir(bin)), "v")
			if version == prefix || strings.HasPrefix(version, prefix+".") {
				return bin
			}
		}
	}
	for _, rel := range [][]string{{".local", "share", "fnm", "aliases", "default", "bin"}, {".local", "share", "fnm", "aliases", "default", "installation", "bin"}} {
		bin := env.JoinHome(rel...)
		if stat, err := os.Stat(bin); err == nil && stat.IsDir() {
			return bin
		}
	}
	return ""
}
