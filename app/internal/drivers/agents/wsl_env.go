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

type wslEnvFlight struct {
	done chan struct{}
	res  cachedWSLEnv
}

var (
	wslEnvCacheMu     sync.RWMutex
	wslEnvCache       = map[string]cachedWSLEnv{}
	wslEnvInFlight    = map[string]*wslEnvFlight{}
	probeLiveWSLEnvFn = probeLiveWSLEnv
	shellEnvKeyRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// InvalidateWSLEnvCache 清空 WSL 环境变量与 CLI 目录索引探测缓存（在手动全量刷新或测试隔离时调用）
func InvalidateWSLEnvCache() {
	wslEnvCacheMu.Lock()
	wslEnvCache = map[string]cachedWSLEnv{}
	wslEnvInFlight = map[string]*wslEnvFlight{}
	wslEnvCacheMu.Unlock()
	invalidateWSLCLIIndexCache()
}

// buildWSLEnvLookup 仅采用目标用户实际登录交互 shell 的导出环境；采样失败保持未知。
// 并发 miss 同一 env key 时通过 in-flight singleflight 合并为单次探测，避免并发惊群冷启多个 wsl.exe。
func buildWSLEnvLookup(env envscan.Environment) func(string) string {
	if env.Kind != envscan.KindWSL {
		return nil
	}
	key := env.ID + "|" + filepath.Clean(env.HomeDir)
	wslEnvCacheMu.RLock()
	cached, ok := wslEnvCache[key]
	wslEnvCacheMu.RUnlock()
	if !ok || time.Since(cached.fetchedAt) > wslEnvCacheTTL {
		cached = loadWSLEnvSingleflight(key, env)
	}
	if cached.vars == nil {
		return nil
	}
	return func(name string) string { return cached.vars[name] }
}

func loadWSLEnvSingleflight(key string, env envscan.Environment) cachedWSLEnv {
	wslEnvCacheMu.Lock()
	if cached, ok := wslEnvCache[key]; ok && time.Since(cached.fetchedAt) <= wslEnvCacheTTL {
		wslEnvCacheMu.Unlock()
		return cached
	}
	if fl, running := wslEnvInFlight[key]; running {
		wslEnvCacheMu.Unlock()
		<-fl.done
		return fl.res
	}
	fl := &wslEnvFlight{done: make(chan struct{})}
	wslEnvInFlight[key] = fl
	probeFn := probeLiveWSLEnvFn
	wslEnvCacheMu.Unlock()

	defer func() {
		wslEnvCacheMu.Lock()
		if wslEnvInFlight[key] == fl {
			delete(wslEnvInFlight, key)
		}
		wslEnvCacheMu.Unlock()
		close(fl.done)
	}()

	cached := cachedWSLEnv{vars: probeFn(env), fetchedAt: time.Now()}
	fl.res = cached
	wslEnvCacheMu.Lock()
	if wslEnvInFlight[key] == fl {
		wslEnvCache[key] = cached
	}
	wslEnvCacheMu.Unlock()
	return cached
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
