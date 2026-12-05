package registry

import (
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
)

const wslEnvCacheTTL = 15 * time.Second

type cachedWSLEnv struct {
	vars      map[string]string
	fetchedAt time.Time
}

var (
	wslEnvCacheMu sync.RWMutex
	wslEnvCache   = map[string]cachedWSLEnv{}
	shellEnvKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// InvalidateWSLEnvCache 清空 WSL 环境变量探测缓存（在手动全量刷新或测试隔离时调用）
func InvalidateWSLEnvCache() {
	wslEnvCacheMu.Lock()
	defer wslEnvCacheMu.Unlock()
	wslEnvCache = map[string]cachedWSLEnv{}
}

// buildWSLEnvLookup 仅采用目标用户实际登录交互 shell 的导出环境；采样失败保持未知。
func buildWSLEnvLookup(env envscan.Environment) func(string) string {
	if env.Kind != envscan.KindWSL {
		return nil
	}
	key := env.ID + "|" + filepath.Clean(env.HomeDir)
	wslEnvCacheMu.RLock()
	cached, ok := wslEnvCache[key]
	wslEnvCacheMu.RUnlock()
	if !ok || time.Since(cached.fetchedAt) > wslEnvCacheTTL {
		cached = cachedWSLEnv{vars: probeLiveWSLEnv(env), fetchedAt: time.Now()}
		wslEnvCacheMu.Lock()
		wslEnvCache[key] = cached
		wslEnvCacheMu.Unlock()
	}
	if cached.vars == nil {
		return nil
	}
	return func(name string) string { return cached.vars[name] }
}

func wslUNCRootFromHome(home string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(home), "/", `\`)
	low := strings.ToLower(norm)
	for _, prefix := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
		if strings.HasPrefix(low, prefix) {
			rest := norm[len(prefix):]
			if idx := strings.IndexByte(rest, '\\'); idx > 0 {
				return norm[:len(prefix)+idx]
			}
		}
	}
	return ""
}
