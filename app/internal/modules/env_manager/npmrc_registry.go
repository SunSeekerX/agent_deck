package envmgr

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/netproxy"
)

const defaultNpmRegistryURL = "https://registry.npmjs.org/"

type npmrcRegistryAuth struct {
	authToken      string
	rawAuth        string
	username       string
	password       string
	hasCustomTLS   bool
	hasUnresolved  bool
}

type npmrcConfig struct {
	Registry         string
	ScopedRegistries map[string]string            // "@scope" (lower) -> registry URL
	AuthByPrefix     map[string]*npmrcRegistryAuth // "//host[:port][/path/]" (lower host) -> auth
	Prefix           string
	Cache            string
	Proxy            string
	HTTPSProxy       string
	HasCustomTLS     bool
}

func newNpmrcConfig() npmrcConfig {
	return npmrcConfig{
		Registry:         defaultNpmRegistryURL,
		ScopedRegistries: map[string]string{},
		AuthByPrefix:     map[string]*npmrcRegistryAuth{},
	}
}

func lookupEnvCaseInsensitive(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	low := strings.ToLower(name)
	for _, pair := range os.Environ() {
		k, v, ok := strings.Cut(pair, "=")
		if ok && strings.ToLower(k) == low {
			return v, true
		}
	}
	return "", false
}

// loadNpmrcConfig reads effective npm/pnpm registry, scope, auth, prefix, and cache settings
// directly from .npmrc files and NPM_CONFIG_* environment overrides without spawning npm/pnpm.
func loadNpmrcConfig(env envscan.Environment, managerID string) npmrcConfig {
	cfg := newNpmrcConfig()
	home := env.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	appData := env.AppDataDir
	if appData == "" {
		appData = os.Getenv("APPDATA")
	}
	localApp := env.LocalAppDataDir
	if localApp == "" {
		localApp = os.Getenv("LOCALAPPDATA")
	}

	// 1. Global npmrc
	if globalPath, ok := lookupEnvCaseInsensitive("NPM_CONFIG_GLOBALCONFIG"); ok {
		if strings.TrimSpace(globalPath) != "" {
			if raw, err := os.ReadFile(strings.TrimSpace(globalPath)); err == nil {
				applyNpmrcContent(&cfg, string(raw), os.LookupEnv)
			}
		}
	} else {
		var globalCandidates []string
		if runtime.GOOS == "windows" {
			if appData != "" {
				globalCandidates = append(globalCandidates, filepath.Join(appData, "npm", "etc", "npmrc"))
			}
			globalCandidates = append(globalCandidates, `C:\Program Files\nodejs\node_modules\npm\npmrc`)
		} else {
			globalCandidates = append(globalCandidates, "/etc/npmrc", "/usr/local/etc/npmrc")
		}
		for _, p := range globalCandidates {
			if raw, err := os.ReadFile(p); err == nil {
				applyNpmrcContent(&cfg, string(raw), os.LookupEnv)
			}
		}
	}

	// 2. pnpm rc (only when user config is not explicitly isolated by NPM_CONFIG_USERCONFIG)
	userCfgEnv, hasUserCfgEnv := lookupEnvCaseInsensitive("NPM_CONFIG_USERCONFIG")
	if managerID == "pnpm" && !hasUserCfgEnv {
		var pnpmRCs []string
		if runtime.GOOS == "windows" && localApp != "" {
			pnpmRCs = append(pnpmRCs, filepath.Join(localApp, "pnpm", "config", "rc"))
		}
		if home != "" {
			pnpmRCs = append(pnpmRCs, filepath.Join(home, ".config", "pnpm", "rc"))
		}
		for _, p := range pnpmRCs {
			if raw, err := os.ReadFile(p); err == nil {
				applyNpmrcContent(&cfg, string(raw), os.LookupEnv)
			}
		}
	}

	// 3. User .npmrc
	if hasUserCfgEnv {
		if strings.TrimSpace(userCfgEnv) != "" {
			if raw, err := os.ReadFile(strings.TrimSpace(userCfgEnv)); err == nil {
				applyNpmrcContent(&cfg, string(raw), os.LookupEnv)
			}
		}
	} else if home != "" {
		if raw, err := os.ReadFile(filepath.Join(home, ".npmrc")); err == nil {
			applyNpmrcContent(&cfg, string(raw), os.LookupEnv)
		}
	}

	// 4. Process environment overrides (NPM_CONFIG_* / npm_config_*)
	for _, pair := range os.Environ() {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if !strings.HasPrefix(lk, "npm_config_") {
			continue
		}
		opt := strings.TrimPrefix(lk, "npm_config_")
		val := strings.TrimSpace(v)
		switch opt {
		case "registry":
			if isHTTPURL(val) {
				cfg.Registry = normalizeRegistryURL(val)
			}
		case "prefix":
			if val != "" {
				cfg.Prefix = val
			}
		case "cache":
			if val != "" {
				cfg.Cache = val
			}
		case "proxy":
			cfg.Proxy = val
		case "https_proxy", "https-proxy":
			cfg.HTTPSProxy = val
		case "cafile", "cert", "key":
			if val != "" {
				cfg.HasCustomTLS = true
			}
		case "strict_ssl", "strict-ssl":
			if strings.EqualFold(val, "false") || val == "0" {
				cfg.HasCustomTLS = true
			}
		default:
			if strings.HasPrefix(opt, "@") && strings.HasSuffix(opt, ":registry") && isHTTPURL(val) {
				scope := strings.TrimSuffix(opt, ":registry")
				cfg.ScopedRegistries[scope] = normalizeRegistryURL(val)
			}
		}
	}
	return cfg
}

// ParseNpmrcContent parses .npmrc key-value text into structured registry, scope, auth, and path settings.
func ParseNpmrcContent(raw string, envLookup func(string) (string, bool)) npmrcConfig {
	cfg := newNpmrcConfig()
	applyNpmrcContent(&cfg, raw, envLookup)
	return cfg
}

func applyNpmrcContent(cfg *npmrcConfig, raw string, envLookup func(string) (string, bool)) {
	if envLookup == nil {
		envLookup = os.LookupEnv
	}
	text := strings.TrimPrefix(raw, "\ufeff")
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val, unresolved := expandNpmrcValue(strings.TrimSpace(v), envLookup)
		lkey := strings.ToLower(key)

		switch {
		case lkey == "registry":
			if isHTTPURL(val) {
				cfg.Registry = normalizeRegistryURL(val)
			}
		case strings.HasPrefix(lkey, "@") && strings.HasSuffix(lkey, ":registry"):
			if isHTTPURL(val) {
				scope := strings.TrimSuffix(lkey, ":registry")
				cfg.ScopedRegistries[scope] = normalizeRegistryURL(val)
			}
		case strings.HasPrefix(key, "//"):
			// Registry-scoped credential or TLS entry: //host[:port][/path/]:<field>
			colonIdx := strings.LastIndexByte(key, ':')
			if colonIdx <= 2 || colonIdx >= len(key)-1 {
				continue
			}
			prefix := normalizeNpmrcAuthPrefix(key[:colonIdx])
			field := strings.ToLower(strings.TrimSpace(key[colonIdx+1:]))
			entry := cfg.AuthByPrefix[prefix]
			if entry == nil {
				entry = &npmrcRegistryAuth{}
				cfg.AuthByPrefix[prefix] = entry
			}
			if unresolved {
				entry.hasUnresolved = true
			}
			switch field {
			case "_authtoken":
				entry.authToken = val
			case "_auth":
				entry.rawAuth = val
			case "username":
				entry.username = val
			case "_password":
				entry.password = val
			case "certfile", "keyfile", "cafile":
				if val != "" {
					entry.hasCustomTLS = true
				}
			}
		case lkey == "prefix":
			if val != "" {
				cfg.Prefix = val
			}
		case lkey == "cache":
			if val != "" {
				cfg.Cache = val
			}
		case lkey == "proxy":
			cfg.Proxy = val
		case lkey == "https-proxy":
			cfg.HTTPSProxy = val
		case lkey == "cafile" || lkey == "cert" || lkey == "key":
			if val != "" {
				cfg.HasCustomTLS = true
			}
		case lkey == "strict-ssl":
			if strings.EqualFold(val, "false") || val == "0" {
				cfg.HasCustomTLS = true
			}
		}
	}
}

func expandNpmrcValue(raw string, envLookup func(string) (string, bool)) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		s = s[1 : len(s)-1]
	}
	if !strings.Contains(s, "${") {
		return s, false
	}
	var b strings.Builder
	unresolved := false
	for i := 0; i < len(s); {
		if i+2 < len(s) && s[i] == '$' && s[i+1] == '{' {
			end := strings.IndexByte(s[i+2:], '}')
			if end > 0 {
				varName := s[i+2 : i+2+end]
				if val, ok := envLookup(varName); ok && val != "" {
					b.WriteString(val)
				} else {
					unresolved = true
				}
				i = i + 2 + end + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String(), unresolved
}

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

func normalizeRegistryURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultNpmRegistryURL
	}
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s
}

func normalizeNpmrcAuthPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "//") {
		s = "//" + strings.TrimPrefix(s, "/")
	}
	// Lowercase only the host:port segment, preserve path case.
	rest := s[2:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		s = "//" + strings.ToLower(rest[:slash]) + rest[slash:]
	} else {
		s = "//" + strings.ToLower(rest)
	}
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s
}

func (c npmrcConfig) registryForPackage(pkgName string) string {
	name := strings.TrimSpace(pkgName)
	if strings.HasPrefix(name, "@") {
		if slash := strings.IndexByte(name, '/'); slash > 1 {
			scope := strings.ToLower(name[:slash])
			if reg := c.ScopedRegistries[scope]; reg != "" {
				return reg
			}
		}
	}
	if c.Registry != "" {
		return c.Registry
	}
	return defaultNpmRegistryURL
}

func (c npmrcConfig) authHeaderForRegistry(regURL string) (header string, needFallback bool) {
	u, err := url.Parse(regURL)
	if err != nil || u.Host == "" {
		return "", true
	}
	path := u.Path
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}
	targetPrefix := "//" + strings.ToLower(u.Host) + path

	var best *npmrcRegistryAuth
	bestLen := -1
	for prefix, entry := range c.AuthByPrefix {
		if strings.HasPrefix(targetPrefix, prefix) && len(prefix) > bestLen {
			best = entry
			bestLen = len(prefix)
		}
	}
	if best == nil {
		return "", false
	}
	if best.hasCustomTLS || best.hasUnresolved {
		return "", true
	}
	if best.authToken != "" {
		return "Bearer " + best.authToken, false
	}
	if best.rawAuth != "" {
		return "Basic " + best.rawAuth, false
	}
	if best.username != "" && best.password != "" {
		pass := best.password
		if dec, derr := base64.StdEncoding.DecodeString(pass); derr == nil && len(dec) > 0 {
			pass = string(dec)
		}
		tok := base64.StdEncoding.EncodeToString([]byte(best.username + ":" + pass))
		return "Basic " + tok, false
	}
	return "", false
}

func shouldBypassLoopbackOrNoProxy(reqURL *url.URL) bool {
	if reqURL == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(reqURL.Hostname()))
	if host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".local") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	noProxy := firstNonEmptyStr(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"))
	for _, item := range strings.Split(noProxy, ",") {
		pat := strings.ToLower(strings.TrimSpace(item))
		if pat == "" {
			continue
		}
		if pat == "*" || pat == host {
			return true
		}
		if strings.HasPrefix(pat, ".") && strings.HasSuffix(host, pat) {
			return true
		}
		if !strings.HasPrefix(pat, ".") && strings.HasSuffix(host, "."+pat) {
			return true
		}
	}
	return false
}

func buildNpmRegistryHTTPClient(cfg npmrcConfig, timeout time.Duration) *http.Client {
	sysProxy := netproxy.DetectProxyConfig()
	var sysProxyURL *url.URL
	if sysProxy.EffectiveProxy != "" {
		if u, err := url.Parse(sysProxy.EffectiveProxy); err == nil {
			sysProxyURL = u
		}
	}
	var npmHTTPProxy, npmHTTPSProxy *url.URL
	if cfg.Proxy != "" && !strings.EqualFold(cfg.Proxy, "null") && !strings.EqualFold(cfg.Proxy, "false") {
		if u, err := url.Parse(netproxy.NormalizeProxyURL(cfg.Proxy, "http")); err == nil && u.Host != "" {
			npmHTTPProxy = u
		}
	}
	if cfg.HTTPSProxy != "" && !strings.EqualFold(cfg.HTTPSProxy, "null") && !strings.EqualFold(cfg.HTTPSProxy, "false") {
		if u, err := url.Parse(netproxy.NormalizeProxyURL(cfg.HTTPSProxy, "http")); err == nil && u.Host != "" {
			npmHTTPSProxy = u
		}
	}

	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     30 * time.Second,
		Proxy: func(req *http.Request) (*url.URL, error) {
			if shouldBypassLoopbackOrNoProxy(req.URL) {
				return nil, nil
			}
			if req.URL.Scheme == "https" && npmHTTPSProxy != nil {
				return npmHTTPSProxy, nil
			}
			if npmHTTPProxy != nil {
				return npmHTTPProxy, nil
			}
			if envU, err := http.ProxyFromEnvironment(req); err == nil && envU != nil {
				return envU, nil
			}
			if sysProxyURL != nil {
				return sysProxyURL, nil
			}
			return nil, nil
		},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func encodeNpmRegistryPackagePath(pkgName string) (encoded string, isScoped bool) {
	if strings.HasPrefix(pkgName, "@") {
		if slash := strings.IndexByte(pkgName, '/'); slash > 1 {
			scope := pkgName[:slash]
			rest := pkgName[slash+1:]
			return scope + "%2f" + url.PathEscape(rest), true
		}
	}
	return url.PathEscape(pkgName), false
}

func parseNpmRegistryLatestJSON(body []byte) string {
	var doc struct {
		Version  string            `json:"version"`
		DistTags map[string]string `json:"dist-tags"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return ""
	}
	if lat := strings.TrimSpace(doc.DistTags["latest"]); lat != "" && isValidPackageSemVer(lat) {
		return lat
	}
	if ver := strings.TrimSpace(doc.Version); ver != "" && isValidPackageSemVer(ver) {
		return ver
	}
	return ""
}

// fetchNpmPackageLatestHTTP queries the resolved npm registry over HTTP/2.
// Returns (version, needCLIFallback): if needCLIFallback is true, caller falls back to `npm/pnpm view`.
func fetchNpmPackageLatestHTTP(ctx context.Context, client *http.Client, cfg npmrcConfig, pkgName string) (string, bool) {
	name := strings.TrimSpace(pkgName)
	if name == "" || name != safePkgToken(name) || strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
		return "", false
	}
	if cfg.HasCustomTLS {
		return "", true
	}

	regURL := cfg.registryForPackage(name)
	authHeader, needFallback := cfg.authHeaderForRegistry(regURL)
	if needFallback {
		return "", true
	}

	regBase := strings.TrimRight(regURL, "/")
	encodedPkg, isScoped := encodeNpmRegistryPackagePath(name)

	var urls []string
	if isScoped {
		// Scoped packages reliably use the abbreviated packument endpoint across all npm registries.
		urls = []string{regBase + "/" + encodedPkg}
	} else {
		// Unscoped packages support the tiny /<pkg>/latest endpoint, with abbreviated packument fallback.
		urls = []string{regBase + "/" + encodedPkg + "/latest", regBase + "/" + encodedPkg}
	}

	for i, targetURL := range urls {
		if ctx.Err() != nil {
			return "", false
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return "", true
		}
		req.Header.Set("Accept", "application/vnd.npm.install-v1+json; q=1.0, application/json; q=0.8")
		req.Header.Set("User-Agent", "AgentDeck-EnvManager/1.0")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return "", false
			}
			return "", true
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			if ver := parseNpmRegistryLatestJSON(body); ver != "" {
				return ver, false
			}
			// Try second endpoint if available, else fall back to CLI.
			if i+1 < len(urls) {
				continue
			}
			return "", true
		}
		if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && i+1 < len(urls) {
			continue
		}
		if resp.StatusCode == http.StatusNotFound && !isScoped && authHeader == "" {
			return "", false
		}
		// Private/auth error (401/403, or scoped 404 hiding private package) or registry anomaly -> allow graceful CLI fallback.
		return "", true
	}
	return "", true
}
