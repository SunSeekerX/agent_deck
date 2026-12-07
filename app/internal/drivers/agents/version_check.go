package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
)

const (
	versionCacheTTL             = 15 * time.Minute
	localCLIVersionCacheMaxSize = 256
)

type localCLIVersionCacheKey struct {
	path        string
	modTimeNano int64
	size        int64
}

type localCLIVersionCacheEntry struct {
	key        localCLIVersionCacheKey
	version    string
	rawVersion string
}

type latestReleaseRecord struct {
	Version    string
	Source     string
	ReleaseURL string
	FetchedAt  time.Time
}

var (
	latestVersionCacheMu   sync.RWMutex
	latestVersionCache     = map[string]latestReleaseRecord{}
	localCLIVersionCacheMu sync.RWMutex
	localCLIVersionCache   = map[string]localCLIVersionCacheEntry{}
	agentSemverRe          = regexp.MustCompile(`(?i)(?:^|[^0-9.])v?(\d+)\.(\d+)(?:\.(\d+))?`)
)

// VersionCheckOptions 控制本地版本探测与官方最新版本联网查询行为
type VersionCheckOptions struct {
	ForceRemote           bool
	LocalOnly             bool
	HTTPClient            *http.Client
	SecurityAdvisoriesURL string
	SecurityCachePath     string
	// TestEndpoints 允许单元测试重定向各官方源地址到 httptest 服务
	TestEndpoints map[string]string
}

// ExtractAgentSemVer 从 CLI --version 或官方清单文本中提取标准化的 major.minor.patch 版本号
func ExtractAgentSemVer(raw string) string {
	cleaned := strings.ReplaceAll(raw, "\x00", "")
	cleaned = strings.TrimLeft(cleaned, "\xff\xfe\xef\xbb\xbf")
	text := strings.TrimSpace(cleaned)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	head := strings.TrimSpace(lines[0])
	if len(lines) > 1 && !agentSemverRe.MatchString(head) {
		head = head + " " + strings.TrimSpace(lines[1])
	}
	m := agentSemverRe.FindStringSubmatch(head)
	if len(m) < 3 {
		return ""
	}
	if m[3] == "" {
		return m[1] + "." + m[2] + ".0"
	}
	return m[1] + "." + m[2] + "." + m[3]
}

// CompareAgentVersions 比较两个版本号（a < b 返回 -1，a == b 返回 0，a > b 返回 1）
func CompareAgentVersions(a, b string) (int, bool) {
	pa, okA := parseThreePartVersion(a)
	pb, okB := parseThreePartVersion(b)
	if !okA || !okB {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1, true
		}
		if pa[i] > pb[i] {
			return 1, true
		}
	}
	return 0, true
}

func parseThreePartVersion(raw string) ([3]int, bool) {
	v := ExtractAgentSemVer(raw)
	if v == "" {
		return [3]int{}, false
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// DetectInstallChannel 根据可执行路径与安装形态识别真实安装通道（对齐官方自更新与 WinGet 规则）
func DetectInstallChannel(ag DiscoveredAgent) string {
	p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ag.CLIPath), `\`, "/"))
	if p != "" {
		switch {
		case strings.Contains(p, "/winget/packages/"):
			return "winget"
		case strings.Contains(p, "/scoop/"):
			return "scoop"
		case strings.Contains(p, "/pnpm/") || strings.Contains(p, "/.local/share/pnpm/"):
			return "pnpm"
		case strings.Contains(p, "/.bun/"):
			return "bun"
		case strings.Contains(p, "/.cargo/"):
			return "cargo"
		case strings.Contains(p, "/appdata/roaming/npm/") || strings.Contains(p, "/.npm-global/") || strings.Contains(p, "/node_modules/") || strings.HasSuffix(p, ".cmd"):
			// npm 全局安装通常产出 .cmd 包装或位于 npm 目录
			if strings.Contains(p, "/npm/") || strings.Contains(p, "/.npm") || strings.Contains(p, "/node_modules/") || strings.Contains(p, "/nvm/") || strings.Contains(p, "/fnm") {
				return "npm"
			}
		case strings.Contains(p, "/uv/tools/") || strings.Contains(p, "/.local/bin/aider"):
			if strings.EqualFold(ag.Spec.ID, "aider") {
				return "uv"
			}
		case strings.Contains(p, "/pipx/"):
			return "pipx"
		case strings.Contains(p, "/.local/bin/") || strings.Contains(p, "/.local/share/claude/") || strings.Contains(p, "/.grok/") ||
			strings.Contains(p, "/kiro-cli/") || strings.Contains(p, "/cursor-agent/") || strings.Contains(p, "/.gemini/antigravity-cli/"):
			return "native"
		}
	}
	if ag.HasDesktopApp && !ag.HasCLI {
		return "desktop"
	}
	if ag.HasCLI {
		if drv, ok := contract.DefaultRegistry.LookupVersionSource(ag.Spec.ID); ok {
			if defCh := drv.ReleaseChannel().DefaultCLIChannel; defCh != "" {
				return defCh
			}
		}
		return "native"
	}
	return "desktop"
}

// CheckAgentVersions 并发探测已安装 Agent 的本机版本（Windows CLI / 桌面端 / WSL 批处理）与官方最新版本，生成通道感知更新计划。
func CheckAgentVersions(ctx context.Context, agents []DiscoveredAgent, opts VersionCheckOptions) map[string]AgentVersionInfo {
	installed := make([]DiscoveredAgent, 0, len(agents))
	for _, ag := range agents {
		if ag.Installed && !strings.HasPrefix(ag.Spec.ID, "custom:") && ag.Env.Kind != envscan.KindSSH {
			installed = append(installed, ag)
		}
	}
	if len(installed) == 0 {
		return map[string]AgentVersionInfo{}
	}

	// 1. 本地已装版本探测（Windows 并发有界子进程 + 桌面端零子进程 + WSL 按发行版单脚本批处理）
	localRes := probeLocalAgentVersions(ctx, installed)

	// 2. 构建结果并去重需要查询官方最新版本的目标槽位
	results := make(map[string]AgentVersionInfo, len(installed))
	type remoteSlot struct {
		key           string
		agentID       string
		isDesktopOnly bool
		isWSL         bool
	}
	slots := make(map[string]remoteSlot)
	agentSlotKey := make(map[string]string, len(installed))

	for _, ag := range installed {
		loc := localRes[ag.Key]
		channel := loc.InstallChannel
		if channel == "" {
			channel = DetectInstallChannel(ag)
		}
		isDesktopTrack := isDesktopOrIDECategory(ag.Spec.Category) || (!ag.HasCLI && ag.HasDesktopApp) || loc.FromDesktop
		instVer := ExtractAgentSemVer(loc.Version)
		// 仅在纯桌面端 / 启动器轨道才使用 AppVersion，严禁在 CLI 探测失败时拿桌面版本号与 CLI 发布源混比
		if instVer == "" && isDesktopTrack && strings.TrimSpace(ag.AppVersion) != "" {
			instVer = ExtractAgentSemVer(ag.AppVersion)
			channel = "desktop"
		}
		isWSL := ag.Env.Kind == envscan.KindWSL

		info := AgentVersionInfo{
			AgentKey:         ag.Key,
			InstalledVersion: instVer,
			RawInstalled:     strings.TrimSpace(loc.RawVersion),
			InstallChannel:   channel,
			Error:            strings.TrimSpace(loc.Error),
			CheckedAt:        time.Now().UTC(),
			Options:          BuildAgentUpdateOptions(ag, channel),
		}
		results[ag.Key] = info

		if hasOfficialVersionSource(ag.Spec.ID, isDesktopTrack) {
			sKey := remoteVersionSlotKey(ag.Spec.ID, isDesktopTrack, isWSL)
			agentSlotKey[ag.Key] = sKey
			if _, ok := slots[sKey]; !ok {
				slots[sKey] = remoteSlot{
					key:           sKey,
					agentID:       strings.ToLower(strings.TrimSpace(ag.Spec.ID)),
					isDesktopOnly: isDesktopTrack,
					isWSL:         isWSL,
				}
			}
		}
	}

	// 加载内置 + 可选远程 CVE 安全基线并即时核对本地已安装版本
	advisories := BuiltinSecurityAdvisories()
	if !opts.LocalOnly && strings.TrimSpace(opts.SecurityAdvisoriesURL) != "" {
		advisories = LoadEffectiveSecurityAdvisories(ctx, opts.SecurityAdvisoriesURL, opts.SecurityCachePath, opts.HTTPClient)
	}
	for _, ag := range installed {
		info := results[ag.Key]
		if match := EvaluateSecurityAdvisory(ag.Spec.ID, info.InstalledVersion, advisories); match.Matched {
			cp := match
			info.SecurityAdvisory = &cp
			info.HasUpdate = true
			results[ag.Key] = info
		}
	}

	if opts.LocalOnly || len(slots) == 0 {
		return results
	}

	// 3. 并发查询官方最新版本（带 15 分钟内存缓存与并发限流）
	client := opts.HTTPClient
	if client == nil {
		client = buildVersionHTTPClient(7 * time.Second)
	}
	remoteResults := make(map[string]latestReleaseRecord, len(slots))
	remoteErrors := make(map[string]string)
	var mu sync.Mutex
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup

	for _, sl := range slots {
		slot := sl
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !opts.ForceRemote {
				if cached, ok := readCachedLatestVersion(slot.key); ok {
					mu.Lock()
					remoteResults[slot.key] = cached
					mu.Unlock()
					return
				}
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			rec, err := fetchOfficialLatestVersion(ctx, client, slot.agentID, slot.isDesktopOnly, slot.isWSL, opts.TestEndpoints)
			mu.Lock()
			if err == nil && rec.Version != "" {
				rec.FetchedAt = time.Now().UTC()
				remoteResults[slot.key] = rec
				writeCachedLatestVersion(slot.key, rec)
			} else if err != nil {
				remoteErrors[slot.key] = err.Error()
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	// 4. 合并比对版本，计算 HasUpdate
	for _, ag := range installed {
		info := results[ag.Key]
		sKey := agentSlotKey[ag.Key]
		if sKey == "" {
			continue
		}
		if rec, ok := remoteResults[sKey]; ok {
			info.LatestVersion = ExtractAgentSemVer(rec.Version)
			if info.LatestVersion == "" {
				info.LatestVersion = strings.TrimSpace(rec.Version)
			}
			info.LatestSource = rec.Source
			info.ReleaseURL = rec.ReleaseURL
			info.CheckedAt = rec.FetchedAt
			if info.InstalledVersion != "" && info.LatestVersion != "" {
				if cmp, ok := CompareAgentVersions(info.InstalledVersion, info.LatestVersion); ok && cmp < 0 {
					info.HasUpdate = true
				}
			}
		} else if errMsg := remoteErrors[sKey]; errMsg != "" {
			info.Error = errMsg
		}
		results[ag.Key] = info
	}

	return results
}

// ClearLatestVersionCache 清空内存版本缓存与本地 CLI --version 探测缓存（用于单元测试或用户强制刷新）
func ClearLatestVersionCache() {
	latestVersionCacheMu.Lock()
	latestVersionCache = map[string]latestReleaseRecord{}
	latestVersionCacheMu.Unlock()
	ClearLocalVersionProbeCache()
}

// ClearLocalVersionProbeCache 清空按 (CLIPath, ModTime, Size) 缓存的本地 CLI --version 探测结果。
func ClearLocalVersionProbeCache() {
	localCLIVersionCacheMu.Lock()
	localCLIVersionCache = map[string]localCLIVersionCacheEntry{}
	localCLIVersionCacheMu.Unlock()
}

func resolveLocalCLIVersionCacheKey(exe string) (localCLIVersionCacheKey, bool) {
	resolved := strings.TrimSpace(exe)
	if resolved == "" {
		return localCLIVersionCacheKey{}, false
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if !strings.ContainsAny(resolved, `/\`) {
			if lp, lerr := exec.LookPath(resolved); lerr == nil && strings.TrimSpace(lp) != "" {
				resolved = lp
				info, err = os.Stat(resolved)
			}
		}
	}
	if err != nil || info == nil || info.IsDir() {
		return localCLIVersionCacheKey{}, false
	}
	return localCLIVersionCacheKey{
		path:        cleanComparePath(resolved),
		modTimeNano: info.ModTime().UnixNano(),
		size:        info.Size(),
	}, true
}

func lookupLocalCLIVersionCache(exe string) (version, rawVersion string, key localCLIVersionCacheKey, cacheable, hit bool) {
	key, cacheable = resolveLocalCLIVersionCacheKey(exe)
	if !cacheable {
		return "", "", localCLIVersionCacheKey{}, false, false
	}
	localCLIVersionCacheMu.RLock()
	entry, ok := localCLIVersionCache[key.path]
	localCLIVersionCacheMu.RUnlock()
	if ok && entry.key == key && entry.version != "" {
		return entry.version, entry.rawVersion, key, true, true
	}
	return "", "", key, true, false
}

func storeLocalCLIVersionCache(key localCLIVersionCacheKey, version, rawVersion string) {
	if key.path == "" || strings.TrimSpace(version) == "" {
		return
	}
	localCLIVersionCacheMu.Lock()
	if len(localCLIVersionCache) >= localCLIVersionCacheMaxSize {
		clear(localCLIVersionCache)
	}
	localCLIVersionCache[key.path] = localCLIVersionCacheEntry{
		key:        key,
		version:    version,
		rawVersion: rawVersion,
	}
	localCLIVersionCacheMu.Unlock()
}

func readCachedLatestVersion(key string) (latestReleaseRecord, bool) {
	latestVersionCacheMu.RLock()
	defer latestVersionCacheMu.RUnlock()
	rec, ok := latestVersionCache[key]
	if !ok || rec.Version == "" || time.Since(rec.FetchedAt) > versionCacheTTL {
		return latestReleaseRecord{}, false
	}
	return rec, true
}

func writeCachedLatestVersion(key string, rec latestReleaseRecord) {
	latestVersionCacheMu.Lock()
	defer latestVersionCacheMu.Unlock()
	latestVersionCache[key] = rec
}

func remoteVersionSlotKey(agentID string, isDesktopOnly, isWSL bool) string {
	id := strings.ToLower(strings.TrimSpace(agentID))
	track := "cli"
	if isDesktopOnly {
		track = "desktop"
	}
	platform := "win"
	if isWSL {
		platform = "linux"
	}
	return id + ":" + track + ":" + platform
}

func hasOfficialVersionSource(agentID string, isDesktopOnly bool) bool {
	drv, ok := contract.DefaultRegistry.LookupVersionSource(agentID)
	if !ok {
		return false
	}
	return drv.ReleaseChannel().HasRemoteSources(isDesktopOnly)
}

func newBaseVersionTransport() *http.Transport {
	// Dev 模式下 devnet.InstallDefaultTransport() 会把 http.DefaultTransport 包装为 *devnet.captureTransport，
	// 此处严禁裸断言 *http.Transport，回退构造标准传输层并由上层统一经 devnet.WrapTransport 采集。
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		return base.Clone()
	}
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func buildVersionHTTPClient(timeout time.Duration) *http.Client {
	tr := buildProxyAwareTransport()
	return &http.Client{
		Transport: devnet.WrapTransport(devnet.SourceUpdater, tr),
		Timeout:   timeout,
	}
}

func fetchOfficialLatestVersion(
	ctx context.Context,
	client *http.Client,
	agentID string,
	isDesktopOnly bool,
	isWSL bool,
	overrides map[string]string,
) (latestReleaseRecord, error) {
	resolveURL := func(key, def string) string {
		if overrides != nil {
			if u := strings.TrimSpace(overrides[key]); u != "" {
				return u
			}
		}
		return def
	}

	drv, ok := contract.DefaultRegistry.LookupVersionSource(agentID)
	if !ok {
		return latestReleaseRecord{}, fmt.Errorf("no version source for %s", agentID)
	}
	rc := drv.ReleaseChannel()
	if isDesktopOnly && rc.SkipDesktopRemote {
		return latestReleaseRecord{}, fmt.Errorf("no version source for %s", agentID)
	}
	sources := rc.Sources
	if isDesktopOnly && len(rc.DesktopSources) > 0 {
		sources = rc.DesktopSources
	}
	if len(sources) == 0 {
		return latestReleaseRecord{}, fmt.Errorf("no version source for %s", agentID)
	}

	var lastErr error
	for _, src := range sources {
		targetURL := src.URL
		ovKey := src.OverrideKey
		if isWSL && src.LinuxURL != "" {
			targetURL = src.LinuxURL
			if src.LinuxOverKey != "" {
				ovKey = src.LinuxOverKey
			}
		}
		switch src.Kind {
		case contract.ReleaseProbePlainText:
			v, err := fetchPlainTextVersion(ctx, client, resolveURL(ovKey, targetURL))
			if err == nil {
				return latestReleaseRecord{Version: v, Source: src.SourceLabel, ReleaseURL: src.ReleaseURL}, nil
			}
			lastErr = err
		case contract.ReleaseProbeJSONField:
			v, err := fetchJSONFieldVersion(ctx, client, resolveURL(ovKey, targetURL), src.JSONField)
			if err == nil {
				return latestReleaseRecord{Version: v, Source: src.SourceLabel, ReleaseURL: src.ReleaseURL}, nil
			}
			lastErr = err
		case contract.ReleaseProbeGitHub:
			v, htmlURL, err := fetchGitHubLatestRelease(ctx, client, resolveURL(ovKey, targetURL), src.TagPrefix)
			if err == nil {
				return latestReleaseRecord{Version: v, Source: src.SourceLabel, ReleaseURL: firstNonEmptyStr(htmlURL, src.ReleaseURL)}, nil
			}
			lastErr = err
		case contract.ReleaseProbeNPM:
			v, err := fetchNpmLatestVersion(ctx, client, src.Package, overrides)
			if err == nil {
				return latestReleaseRecord{Version: v, Source: src.SourceLabel, ReleaseURL: src.ReleaseURL}, nil
			}
			lastErr = err
		case contract.ReleaseProbePyPI:
			v, err := fetchPyPILatestVersion(ctx, client, resolveURL(ovKey, targetURL))
			if err == nil {
				return latestReleaseRecord{Version: v, Source: src.SourceLabel, ReleaseURL: src.ReleaseURL}, nil
			}
			lastErr = err
		}
	}
	if rc.UnavailableMessage != "" {
		return latestReleaseRecord{}, fmt.Errorf("%s", rc.UnavailableMessage)
	}
	if lastErr != nil {
		return latestReleaseRecord{}, lastErr
	}
	return latestReleaseRecord{}, fmt.Errorf("no version source for %s", agentID)
}

func doBoundedGET(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "AgentDeck-VersionChecker/1.0")
	req.Header.Set("Accept", "application/json, text/plain;q=0.9, */*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func fetchPlainTextVersion(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	body, err := doBoundedGET(ctx, client, rawURL, 4096)
	if err != nil {
		return "", err
	}
	v := ExtractAgentSemVer(string(body))
	if v == "" {
		return "", fmt.Errorf("invalid version text")
	}
	return v, nil
}

func fetchJSONFieldVersion(ctx context.Context, client *http.Client, rawURL, field string) (string, error) {
	body, err := doBoundedGET(ctx, client, rawURL, 512<<10)
	if err != nil {
		return "", err
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return "", err
	}
	raw, _ := obj[field].(string)
	v := ExtractAgentSemVer(raw)
	if v == "" {
		return "", fmt.Errorf("missing %s version", field)
	}
	return v, nil
}

func fetchGitHubLatestRelease(ctx context.Context, client *http.Client, rawURL, tagPrefix string) (string, string, error) {
	body, err := doBoundedGET(ctx, client, rawURL, 512<<10)
	if err != nil {
		return "", "", err
	}
	var doc struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", "", err
	}
	tag := strings.TrimSpace(doc.TagName)
	if tagPrefix != "" {
		tag = strings.TrimPrefix(tag, tagPrefix)
	}
	v := ExtractAgentSemVer(tag)
	if v == "" {
		return "", "", fmt.Errorf("invalid github tag %q", doc.TagName)
	}
	return v, strings.TrimSpace(doc.HTMLURL), nil
}

func fetchPyPILatestVersion(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	body, err := doBoundedGET(ctx, client, rawURL, 1<<20)
	if err != nil {
		return "", err
	}
	var doc struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	v := ExtractAgentSemVer(doc.Info.Version)
	if v == "" {
		return "", fmt.Errorf("missing pypi version")
	}
	return v, nil
}

func fetchNpmLatestVersion(ctx context.Context, client *http.Client, pkgName string, overrides map[string]string) (string, error) {
	bases := []string{"https://registry.npmjs.org", "https://registry.npmmirror.com"}
	if i18n.PreferChineseRegion(i18n.Active()) {
		bases[0], bases[1] = bases[1], bases[0]
	}
	if overrides != nil {
		if customBase := strings.TrimSpace(overrides["npm_base"]); customBase != "" {
			bases = []string{strings.TrimRight(customBase, "/")}
		}
	}
	var lastErr error
	for _, base := range bases {
		u := strings.TrimRight(base, "/") + "/" + url.PathEscape(pkgName) + "/latest"
		v, err := fetchJSONFieldVersion(ctx, client, u, "version")
		if err == nil && v != "" {
			return v, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("npm latest unavailable for %s", pkgName)
	}
	return "", lastErr
}

// BuildAgentUpdateOptions 按 Agent 规格、运行环境（Windows / WSL）与实测安装通道生成官方更新方案列表（首项为推荐项）
func BuildAgentUpdateOptions(ag DiscoveredAgent, detectedChannel string) []UpdateOption {
	id := strings.ToLower(strings.TrimSpace(ag.Spec.ID))
	isWSL := ag.Env.Kind == envscan.KindWSL
	isDesktopOnly := isDesktopOrIDECategory(ag.Spec.Category) || (ag.HasDesktopApp && !ag.HasCLI)
	ch := strings.ToLower(strings.TrimSpace(detectedChannel))

	var opts []UpdateOption
	add := func(channel, label, cmd, dl string) {
		for _, ex := range opts {
			if ex.Channel == channel && ex.Command == cmd && ex.DownloadURL == dl {
				return
			}
		}
		opts = append(opts, UpdateOption{
			Channel:     channel,
			Label:       label,
			Command:     strings.TrimSpace(cmd),
			DownloadURL: strings.TrimSpace(dl),
		})
	}

	usedDriverOptions := false
	if drv, ok := contract.DefaultRegistry.LookupVersionSource(id); ok {
		rc := drv.ReleaseChannel()
		if len(rc.UpdateOptions) > 0 {
			usedDriverOptions = true
			for _, u := range rc.UpdateOptions {
				if u.Platform == "windows" && isWSL {
					continue
				}
				if u.Platform == "wsl" && !isWSL {
					continue
				}
				if u.CLIOnly && isDesktopOnly {
					continue
				}
				if u.DesktopOnly && !isDesktopOnly {
					continue
				}
				if u.RequireDesktop && !ag.HasDesktopApp {
					continue
				}
				add(u.Channel, u.Label, u.Command, u.DownloadURL)
			}
		}
	}
	if !usedDriverOptions {
		// 从 InstallSpec 中自动提取官方 UpgradeCmd / DownloadURL
		if ag.Spec.Install != nil {
			for _, m := range ag.Spec.Install.Methods {
				if isWSL && m.Platform == "windows" {
					continue
				}
				if !isWSL && m.Platform == "unix" {
					continue
				}
				if strings.TrimSpace(m.UpgradeCmd) != "" || strings.TrimSpace(m.DownloadURL) != "" {
					add(m.ID, m.Label, m.UpgradeCmd, m.DownloadURL)
				}
			}
		}
		if len(opts) == 0 && strings.TrimSpace(ag.Spec.Homepage) != "" {
			add("download", ag.Spec.Name, "", ag.Spec.Homepage)
		}
	}

	// 将命中的真实安装通道置顶为推荐项
	if len(opts) > 0 {
		bestIdx := 0
		if ch != "" {
			for i, o := range opts {
				if strings.EqualFold(o.Channel, ch) {
					bestIdx = i
					break
				}
			}
		}
		if bestIdx > 0 {
			picked := opts[bestIdx]
			copy(opts[1:bestIdx+1], opts[0:bestIdx])
			opts[0] = picked
		}
		opts[0].Recommended = true
	}
	return opts
}
