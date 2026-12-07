package envmgr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
)

var (
	reShimNodeModules = regexp.MustCompile(`(?i)(?:%[a-z0-9_~]+%|\$[a-z0-9_]+)[\\/]+([^"'` + "`" + `\r\n]*?node_modules[\\/][^"'` + "`" + `\r\n]+)`)
)

func isStandardVersionArgs(args []string) bool {
	if len(args) != 1 {
		return false
	}
	switch args[0] {
	case "--version", "-v", "-V", "version", "-version":
		return true
	default:
		return false
	}
}

// extractVersionFromShimPackageJSON inspects a Windows .cmd/.bat/.ps1 npm/pnpm shim,
// resolves its target script under node_modules, and reads the owning package's package.json version directly.
func extractVersionFromShimPackageJSON(shimPath string) (version string, rawVersion string, ok bool) {
	ext := strings.ToLower(filepath.Ext(shimPath))
	if ext != ".cmd" && ext != ".bat" && ext != ".ps1" {
		return "", "", false
	}
	f, err := os.Open(shimPath)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	if n <= 0 {
		return "", "", false
	}

	shimDir := filepath.Dir(shimPath)
	matches := reShimNodeModules.FindAllStringSubmatch(string(buf[:n]), 8)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		rel := strings.TrimSpace(m[1])
		// Trim trailing batch/shell args if regex captured beyond filename.
		if sp := strings.IndexAny(rel, " \t"); sp > 0 && !strings.Contains(rel[:sp], "node_modules") {
			continue
		}
		pkgJSON := resolvePackageJSONFromShimRel(shimDir, rel)
		if pkgJSON == "" {
			continue
		}
		raw, rerr := os.ReadFile(pkgJSON)
		if rerr != nil {
			continue
		}
		var meta struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		ver := ExtractVersion(meta.Version)
		if ver == "" {
			continue
		}
		rawLine := ver
		if strings.TrimSpace(meta.Name) != "" {
			rawLine = strings.TrimSpace(meta.Name) + " " + ver
		}
		return ver, rawLine, true
	}
	return "", "", false
}

func resolvePackageJSONFromShimRel(shimDir, rel string) string {
	normRel := strings.ReplaceAll(rel, `\`, "/")
	low := strings.ToLower(normRel)
	idx := strings.LastIndex(low, "node_modules/")
	if idx < 0 {
		return ""
	}
	prefix := strings.Trim(normRel[:idx], "/")
	afterNM := strings.TrimPrefix(normRel[idx+len("node_modules/"):], "/")
	parts := strings.Split(afterNM, "/")
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	var pkgParts []string
	if strings.HasPrefix(parts[0], "@") {
		if len(parts) < 2 || parts[1] == "" {
			return ""
		}
		pkgParts = []string{parts[0], parts[1]}
	} else {
		pkgParts = []string{parts[0]}
	}

	baseParts := []string{shimDir}
	if prefix != "" {
		baseParts = append(baseParts, strings.Split(prefix, "/")...)
	}
	baseParts = append(baseParts, "node_modules")
	baseParts = append(baseParts, pkgParts...)
	baseParts = append(baseParts, "package.json")
	cand := filepath.Join(baseParts...)
	if info, err := os.Stat(cand); err == nil && !info.IsDir() {
		return cand
	}
	return ""
}

const defaultToolVersionCacheTTL = 15 * time.Second

type toolVersionCacheKey struct {
	path string
	args string
}

type toolVersionCacheEntry struct {
	mtimeNano int64
	size      int64
	cachedAt  time.Time
	rawOut    string
	version   string
}

type toolVersionInflight struct {
	done    chan struct{}
	rawOut  string
	version string
	err     error
}

type toolVersionCache struct {
	mu       sync.Mutex
	entries  map[toolVersionCacheKey]toolVersionCacheEntry
	inflight map[toolVersionCacheKey]*toolVersionInflight
	ttl      time.Duration
}

func newToolVersionCache(ttl time.Duration) *toolVersionCache {
	return &toolVersionCache{
		entries:  map[toolVersionCacheKey]toolVersionCacheEntry{},
		inflight: map[toolVersionCacheKey]*toolVersionInflight{},
		ttl:      ttl,
	}
}

func (c *toolVersionCache) clear() {
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

type toolVersionCacheCtxKey struct{}

// withToolVersionCache 为单次环境/运行时扫描挂载独立版本探测缓存与 singleflight 上下文，
// 同一轮并发 DAG 内复用探测结果避免重复拉起进程，跨轮手动刷新或工具链切换后立即重测绝不返回陈旧版本。
func withToolVersionCache(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(toolVersionCacheCtxKey{}).(*toolVersionCache); ok {
		return ctx
	}
	return context.WithValue(ctx, toolVersionCacheCtxKey{}, newToolVersionCache(0))
}

func toolVersionCacheForContext(ctx context.Context) *toolVersionCache {
	if ctx != nil {
		if sc, ok := ctx.Value(toolVersionCacheCtxKey{}).(*toolVersionCache); ok && sc != nil {
			return sc
		}
	}
	return defaultToolVerCache
}

var (
	defaultToolVerCache = newToolVersionCache(defaultToolVersionCacheTTL)
	toolVerProbeExec    = runCmdHiddenCross // swappable in tests
)

// InvalidateToolVersionCache 主动失效进程级工具版本探测缓存（在手动刷新、切换或卸载工具链以及刷新环境变量时调用）。
func InvalidateToolVersionCache() {
	defaultToolVerCache.clear()
}

func clearToolVersionCache() {
	InvalidateToolVersionCache()
}

// probeBinaryVersionCached returns cached (rawOut, version) within the active scan scope
// (or short-TTL default cache for direct callers), extracts version directly from .cmd/.ps1
// shim package.json when possible, and coalesces concurrent probes via singleflight.
func probeBinaryVersionCached(ctx context.Context, timeout time.Duration, exePath string, args ...string) (rawOut string, version string, err error) {
	if strings.TrimSpace(exePath) == "" {
		return "", "", os.ErrNotExist
	}
	if isStandardVersionArgs(args) {
		if ver, raw, ok := extractVersionFromShimPackageJSON(exePath); ok {
			return raw, ver, nil
		}
	}

	realPath := resolveRealPathCross(exePath)
	info, statErr := os.Stat(realPath)
	canCache := statErr == nil && !info.IsDir()
	key := toolVersionCacheKey{
		path: NormalizePathKey(realPath),
		args: strings.Join(args, "\x00"),
	}

	if canCache {
		cache := toolVersionCacheForContext(ctx)
		mtime := info.ModTime().UnixNano()
		size := info.Size()
		now := time.Now()

		cache.mu.Lock()
		if ent, ok := cache.entries[key]; ok && ent.mtimeNano == mtime && ent.size == size {
			if cache.ttl <= 0 || now.Sub(ent.cachedAt) < cache.ttl {
				cache.mu.Unlock()
				return ent.rawOut, ent.version, nil
			}
			delete(cache.entries, key)
		}
		if call, running := cache.inflight[key]; running {
			cache.mu.Unlock()
			select {
			case <-call.done:
				return call.rawOut, call.version, call.err
			case <-ctx.Done():
				return "", "", ctx.Err()
			}
		}
		call := &toolVersionInflight{done: make(chan struct{})}
		cache.inflight[key] = call
		cache.mu.Unlock()

		out, runErr := toolVerProbeExec(ctx, timeout, exePath, args...)
		ver := ExtractVersion(out)
		call.rawOut = out
		call.version = ver
		call.err = runErr

		cache.mu.Lock()
		delete(cache.inflight, key)
		if (runErr == nil || strings.TrimSpace(out) != "") && ver != "" {
			cache.entries[key] = toolVersionCacheEntry{
				mtimeNano: mtime,
				size:      size,
				cachedAt:  time.Now(),
				rawOut:    out,
				version:   ver,
			}
		}
		close(call.done)
		cache.mu.Unlock()
		return out, ver, runErr
	}

	out, runErr := toolVerProbeExec(ctx, timeout, exePath, args...)
	return out, ExtractVersion(out), runErr
}

// --- Direct Deterministic Config Readers (Go / pip / npm) ---

func goEnvFilePath(env envscan.Environment) string {
	if custom := strings.TrimSpace(os.Getenv("GOENV")); custom != "" {
		return custom
	}
	switch runtime.GOOS {
	case "windows":
		appData := firstNonEmptyStr(env.AppDataDir, os.Getenv("APPDATA"))
		if appData != "" {
			return filepath.Join(appData, "go", "env")
		}
	case "darwin":
		home := env.HomeDir
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			return filepath.Join(home, "Library", "Application Support", "go", "env")
		}
	default:
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(xdg, "go", "env")
		}
		home := env.HomeDir
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			return filepath.Join(home, ".config", "go", "env")
		}
	}
	return ""
}

// ParseGoEnvFile parses Go's user `go/env` file (`KEY=VALUE` lines) into an uppercased key map.
func ParseGoEnvFile(raw string) map[string]string {
	out := map[string]string{}
	text := strings.TrimPrefix(raw, "\ufeff")
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(k))
		if key == "" {
			continue
		}
		val := strings.TrimSpace(v)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		out[key] = val
	}
	return out
}

func readGoEnvFileMap(env envscan.Environment) map[string]string {
	p := goEnvFilePath(env)
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return ParseGoEnvFile(string(raw))
}

func readGoProxyFast(env envscan.Environment, winEnv WinEnvState) string {
	if v := strings.TrimSpace(os.Getenv("GOPROXY")); v != "" {
		return v
	}
	if v := strings.TrimSpace(lookupVarFromWinEnv(winEnv, "GOPROXY")); v != "" {
		return v
	}
	if m := readGoEnvFileMap(env); m != nil {
		if v := strings.TrimSpace(m["GOPROXY"]); v != "" {
			return v
		}
	}
	return "https://proxy.golang.org,direct"
}

func readGoCacheDirsFast(env envscan.Environment) (goCache string, goModCache string) {
	home := env.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	localApp := firstNonEmptyStr(env.LocalAppDataDir, os.Getenv("LOCALAPPDATA"))
	goEnvMap := readGoEnvFileMap(env)

	// 1. GOCACHE
	goCache = strings.TrimSpace(os.Getenv("GOCACHE"))
	if goCache == "" && goEnvMap != nil {
		goCache = strings.TrimSpace(goEnvMap["GOCACHE"])
	}
	if goCache == "" {
		switch runtime.GOOS {
		case "windows":
			if localApp != "" {
				goCache = filepath.Join(localApp, "go-build")
			}
		case "darwin":
			if home != "" {
				goCache = filepath.Join(home, "Library", "Caches", "go-build")
			}
		default:
			if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
				goCache = filepath.Join(xdg, "go-build")
			} else if home != "" {
				goCache = filepath.Join(home, ".cache", "go-build")
			}
		}
	}

	// 2. GOMODCACHE
	goModCache = strings.TrimSpace(os.Getenv("GOMODCACHE"))
	if goModCache == "" && goEnvMap != nil {
		goModCache = strings.TrimSpace(goEnvMap["GOMODCACHE"])
	}
	if goModCache == "" {
		goPath := strings.TrimSpace(os.Getenv("GOPATH"))
		if goPath == "" && goEnvMap != nil {
			goPath = strings.TrimSpace(goEnvMap["GOPATH"])
		}
		if goPath != "" {
			// GOPATH may be a path-list; Go places pkg/mod under the first entry.
			if parts := filepath.SplitList(goPath); len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
				goPath = strings.TrimSpace(parts[0])
			}
		}
		if goPath == "" && home != "" {
			goPath = filepath.Join(home, "go")
		}
		if goPath != "" {
			goModCache = filepath.Join(goPath, "pkg", "mod")
		}
	}
	return goCache, goModCache
}

// ParsePipIniIndexURL extracts `[global] index-url` (or top-level `index-url`) from a pip.ini/pip.conf file.
func ParsePipIniIndexURL(raw string) string {
	text := strings.TrimPrefix(raw, "\ufeff")
	section := ""
	fallback := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "index-url") {
			val := strings.TrimSpace(v)
			if section == "global" || section == "" {
				return val
			}
			if fallback == "" {
				fallback = val
			}
		}
	}
	return fallback
}

func readPipIndexURLFast(env envscan.Environment, winEnv WinEnvState) string {
	if v := strings.TrimSpace(os.Getenv("PIP_INDEX_URL")); isHTTPURL(v) {
		return v
	}
	if v := strings.TrimSpace(lookupVarFromWinEnv(winEnv, "PIP_INDEX_URL")); isHTTPURL(v) {
		return v
	}
	if custom := strings.TrimSpace(os.Getenv("PIP_CONFIG_FILE")); custom != "" {
		if raw, err := os.ReadFile(custom); err == nil {
			if u := ParsePipIniIndexURL(string(raw)); isHTTPURL(u) {
				return u
			}
		}
	}

	var candidates []string
	if venv := strings.TrimSpace(os.Getenv("VIRTUAL_ENV")); venv != "" {
		candidates = append(candidates, filepath.Join(venv, "pip.ini"), filepath.Join(venv, "pip.conf"))
	}
	candidates = append(candidates, pipConfigPath(env))
	if runtime.GOOS == "windows" {
		home := env.HomeDir
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			candidates = append(candidates, filepath.Join(home, "pip", "pip.ini"))
		}
		if progData := strings.TrimSpace(os.Getenv("PROGRAMDATA")); progData != "" {
			candidates = append(candidates, filepath.Join(progData, "pip", "pip.ini"))
		}
	} else {
		candidates = append(candidates, "/etc/pip.conf")
	}

	for _, p := range candidates {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if raw, err := os.ReadFile(p); err == nil {
			if u := ParsePipIniIndexURL(string(raw)); isHTTPURL(u) {
				return u
			}
		}
	}
	return ""
}

func readNpmRegistryFast(env envscan.Environment) string {
	return loadNpmrcConfig(env, "npm").Registry
}

func readNpmCacheDirFast(env envscan.Environment) string {
	if c := strings.TrimSpace(loadNpmrcConfig(env, "npm").Cache); c != "" {
		return c
	}
	if runtime.GOOS == "windows" {
		localApp := firstNonEmptyStr(env.LocalAppDataDir, os.Getenv("LOCALAPPDATA"))
		if localApp != "" {
			cand := filepath.Join(localApp, "npm-cache")
			if dirExistsCross(cand) {
				return cand
			}
		}
	} else {
		home := env.HomeDir
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			cand := filepath.Join(home, ".npm")
			if dirExistsCross(cand) {
				return cand
			}
		}
	}
	return ""
}
