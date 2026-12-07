package relaydir

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"github.com/klauspost/compress/zstd"
)

//go:embed relay_directory_builtin.json
var builtinDirectoryRaw []byte

// Manager 统一管理内置精选基线、在线同步包与用户自定义中转站三层目录
type Manager struct {
	mu       sync.RWMutex
	rulesDir string

	builtin    DirectoryBundle
	online     *DirectoryBundle
	onlineMeta OnlineDirectoryMeta
	user       DirectoryBundle
	merged     []RelayEntry
	rev        uint64
}

// BuiltinBundle 返回内嵌于二进制中的精选离线基线中转站目录副本
func BuiltinBundle() DirectoryBundle {
	if b, err := parseDirectoryBundleBytes(builtinDirectoryRaw); err == nil {
		return b
	}
	return DirectoryBundle{SchemaVersion: SchemaVersion}
}

// NewManager 初始化中转站目录管理器并加载内置基线及本地磁盘缓存层
func NewManager(rulesDir string) *Manager {
	m := &Manager{
		rulesDir: strings.TrimSpace(rulesDir),
		user: DirectoryBundle{
			SchemaVersion: SchemaVersion,
			Version:       "user-local",
		},
	}
	if b, err := parseDirectoryBundleBytes(builtinDirectoryRaw); err == nil {
		m.builtin = b
	}
	if m.rulesDir != "" {
		m.loadDiskLayersLocked()
	}
	m.rebuildMergedLocked()
	return m
}

func (m *Manager) loadDiskLayersLocked() {
	if m.rulesDir == "" {
		return
	}
	if raw, err := os.ReadFile(filepath.Join(m.rulesDir, "relay_directory_online.json")); err == nil && len(raw) > 0 {
		if b, perr := parseDirectoryBundleBytes(raw); perr == nil {
			m.online = &b
		}
	}
	if raw, err := os.ReadFile(filepath.Join(m.rulesDir, "relay_directory_meta.json")); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &m.onlineMeta)
	}
	if raw, err := os.ReadFile(filepath.Join(m.rulesDir, "relay_directory_user.json")); err == nil && len(raw) > 0 {
		if b, perr := parseDirectoryBundleBytes(raw); perr == nil {
			for i := range b.Providers {
				b.Providers[i].UserCustom = true
			}
			m.user = b
		}
	}
}

func (m *Manager) rebuildMergedLocked() {
	layers := [][]RelayEntry{m.builtin.Providers}
	if m.online != nil && len(m.online.Providers) > 0 {
		layers = append(layers, m.online.Providers)
	}
	if len(m.user.Providers) > 0 {
		layers = append(layers, m.user.Providers)
	}
	m.merged = MergeAndDedupe(layers...)
	m.rev++
}

// Revision 返回目录合并结果的单调递增修订号，供 UI 层 O(1) 校验筛选缓存有效性
func (m *Manager) Revision() uint64 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.rev
}

// Status 返回三层中转站目录当前统计概览
func (m *Manager) Status(feedURL string) DirectoryStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := DirectoryStatus{
		BuiltinVersion: m.builtin.Version,
		BuiltinCount:   len(m.builtin.Providers),
		UserCount:      len(m.user.Providers),
		TotalCount:     len(m.merged),
		FeedURL:        strings.TrimSpace(feedURL),
	}
	if m.online != nil {
		st.OnlineVersion = m.online.Version
		st.OnlineCount = len(m.online.Providers)
		st.OnlineFetched = m.onlineMeta.FetchedAt
	}
	return st
}

// List 按筛选条件与地域偏好返回去重排序后的中转站列表
func (m *Manager) List(opts FilterOptions) []RelayEntry {
	m.mu.RLock()
	src := make([]RelayEntry, len(m.merged))
	for i, e := range m.merged {
		src[i] = cloneRelayEntry(e)
	}
	m.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(opts.Query))
	out := make([]RelayEntry, 0, len(src))
	for _, e := range src {
		if !opts.IncludeDown && strings.EqualFold(e.ProbeStatus, "down") {
			continue
		}
		if opts.Tier != "" && e.Tier != opts.Tier {
			continue
		}
		if opts.Protocol != "" && !e.SupportsProtocol(opts.Protocol) {
			continue
		}
		if q != "" && !matchesRelayQuery(e, q) {
			continue
		}
		out = append(out, e)
	}
	sortEntriesByPreference(out, opts.PreferCN, opts.TemplatesTop)
	return out
}

func matchesRelayQuery(e RelayEntry, q string) bool {
	if strings.Contains(strings.ToLower(e.ID), q) ||
		strings.Contains(strings.ToLower(e.Name), q) ||
		strings.Contains(strings.ToLower(e.Vendor), q) ||
		strings.Contains(strings.ToLower(e.Homepage), q) ||
		strings.Contains(strings.ToLower(e.Description), q) {
		return true
	}
	for _, v := range e.DescMap {
		if strings.Contains(strings.ToLower(v), q) {
			return true
		}
	}
	for _, t := range e.Tags {
		if strings.Contains(strings.ToLower(t), q) {
			return true
		}
	}
	for _, u := range e.Endpoints {
		if strings.Contains(strings.ToLower(u), q) {
			return true
		}
	}
	return false
}

// FindByID 按规范 ID 精确查找中转站条目
func (m *Manager) FindByID(id string) (RelayEntry, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	if want == "" {
		return RelayEntry{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.merged {
		if strings.EqualFold(e.ID, want) {
			return cloneRelayEntry(e), true
		}
	}
	return RelayEntry{}, false
}

// MatchByBaseURL 根据用户输入的 BaseURL 自动匹配目录中的已知站点与生态适配器
func (m *Manager) MatchByBaseURL(baseURL string) (RelayEntry, bool) {
	identity := endpointIdentity(baseURL)
	if identity == "" {
		return RelayEntry{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	// 精确接口身份优先，禁止端口或路由相近的自建站互相命中。
	for _, e := range m.merged {
		if e.IsTemplate {
			continue
		}
		for _, ep := range relayEndpointURLs(e) {
			if endpointIdentity(ep) == identity {
				return cloneRelayEntry(e), true
			}
		}
	}
	u, _ := url.Parse(baseURL)
	if isLocalOrIPHost(u.Hostname()) || nonDefaultPort(u) != "" {
		return RelayEntry{}, false
	}
	root := NormalizeRootDomain(baseURL)
	alias := brandDomainAliases[root]
	for _, e := range m.merged {
		if e.IsTemplate || e.UserCustom {
			continue
		}
		key := CanonicalBrandKey(e)
		if key == root || (alias != "" && key == alias) {
			return cloneRelayEntry(e), true
		}
		for _, ep := range relayEndpointURLs(e) {
			eu, err := url.Parse(ep)
			if err == nil && nonDefaultPort(eu) == "" && NormalizeRootDomain(ep) == root {
				return cloneRelayEntry(e), true
			}
		}
	}
	return RelayEntry{}, false
}

// AddUserEntry 新增或覆盖一条用户自定义中转站并原子落盘
func (m *Manager) AddUserEntry(entry RelayEntry) error {
	entry.UserCustom = true
	generatedID := strings.TrimSpace(entry.ID) == ""
	if generatedID {
		slug := ""
		for _, ep := range relayEndpointURLs(entry) {
			if slug = sanitizeUserEntryKey(ep); slug != "" {
				break
			}
		}
		if slug == "" {
			slug = sanitizeUserEntryKey(entry.Homepage)
		}

		if slug == "" {
			slug = "custom_" + fmt.Sprintf("%d", time.Now().Unix())
		}
		entry.ID = "user_" + slug
	}
	if entry.Tier == "" {
		entry.Tier = TierCommunity
	}

	m.mu.Lock()
	replaced := false
	for i := range m.user.Providers {
		if strings.EqualFold(m.user.Providers[i].ID, entry.ID) || (generatedID && CanonicalBrandKey(m.user.Providers[i]) == CanonicalBrandKey(entry)) {
			entry.ID = m.user.Providers[i].ID
			m.user.Providers[i] = cloneRelayEntry(entry)
			replaced = true
			break
		}
	}
	if !replaced {
		m.user.Providers = append(m.user.Providers, cloneRelayEntry(entry))
	}
	m.user.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.rebuildMergedLocked()
	saveErr := m.saveUserBundleLocked()
	m.mu.Unlock()
	return saveErr
}

// UpdateUserEntry 按 ID 更新已有的用户自定义中转站条目并原子落盘
func (m *Manager) UpdateUserEntry(entry RelayEntry) error {
	wantID := strings.TrimSpace(entry.ID)
	if wantID == "" {
		return errors.New("relay entry ID is required for update")
	}
	entry.UserCustom = true
	if entry.Tier == "" {
		entry.Tier = TierCommunity
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i := range m.user.Providers {
		if strings.EqualFold(strings.TrimSpace(m.user.Providers[i].ID), wantID) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("user relay entry %q not found", wantID)
	}
	entry.ID = m.user.Providers[idx].ID
	m.user.Providers[idx] = cloneRelayEntry(entry)
	m.user.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.rebuildMergedLocked()
	return m.saveUserBundleLocked()
}

// DeleteUserEntry 按 ID 删除指定的用户自定义中转站条目并原子落盘
func (m *Manager) DeleteUserEntry(id string) error {
	wantID := strings.TrimSpace(id)
	if wantID == "" {
		return errors.New("relay entry ID is required for delete")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i := range m.user.Providers {
		if strings.EqualFold(strings.TrimSpace(m.user.Providers[i].ID), wantID) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("user relay entry %q not found", wantID)
	}
	m.user.Providers = append(m.user.Providers[:idx], m.user.Providers[idx+1:]...)
	m.user.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.rebuildMergedLocked()
	return m.saveUserBundleLocked()
}

// ExportUserEntries 返回用户自定义中转站目录的深拷贝副本，供导出分享或备份
func (m *Manager) ExportUserEntries() DirectoryBundle {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := DirectoryBundle{
		SchemaVersion: m.user.SchemaVersion,
		Version:       m.user.Version,
		UpdatedAt:     m.user.UpdatedAt,
		Providers:     make([]RelayEntry, 0, len(m.user.Providers)),
	}
	if out.SchemaVersion <= 0 {
		out.SchemaVersion = SchemaVersion
	}
	if strings.TrimSpace(out.Version) == "" {
		out.Version = "user-local"
	}
	for _, p := range m.user.Providers {
		out.Providers = append(out.Providers, cloneRelayEntry(p))
	}
	return out
}

func (m *Manager) saveUserBundleLocked() error {
	if m.rulesDir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(m.user, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(filepath.Join(m.rulesDir, "relay_directory_user.json"), append(raw, '\n'), 0o644)
}

// ClearOnline 清除本地缓存的在线同步目录并立即回退至内置精选基线
func (m *Manager) ClearOnline() error {
	m.mu.Lock()
	m.online = nil
	m.onlineMeta = OnlineDirectoryMeta{}
	m.rebuildMergedLocked()
	dir := m.rulesDir
	m.mu.Unlock()
	if dir == "" {
		return nil
	}
	_ = os.Remove(filepath.Join(dir, "relay_directory_online.json"))
	_ = os.Remove(filepath.Join(dir, "relay_directory_meta.json"))
	return nil
}

// ImportOnlineFile 从本地导入 JSON 或 Zstd 压缩的中转站目录包并校验去重后生效
func (m *Manager) ImportOnlineFile(path string) (version string, count int, err error) {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return "", 0, err
	}
	bundle, err := parseDirectoryBundleBytes(raw)
	if err != nil {
		return "", 0, err
	}
	if err := m.saveOnlineBundle(bundle, OnlineDirectoryMeta{
		Version:    bundle.Version,
		FeedURL:    "local:" + filepath.Base(path),
		FetchedAt:  time.Now().UTC(),
		EntryCount: len(bundle.Providers),
	}); err != nil {
		return "", 0, err
	}
	return bundle.Version, len(bundle.Providers), nil
}

// CheckAndFetchOnline 从指定在线服务地址拉取最新中转站目录（兼容 manifest.json 清单与直连 .json / .json.zst），
// 自动携带 ETag 304 避免无变更流量消耗，并在强制校验 SHA256 与结构后原子落盘生效。
func (m *Manager) CheckAndFetchOnline(ctx context.Context, feedURL string) (updated bool, version string, err error) {
	return m.CheckAndFetchOnlineWithClient(ctx, feedURL, nil)
}

// CheckAndFetchOnlineWithClient 支持注入自定义 HTTP Client（便于单元测试或代理链路）
func (m *Manager) CheckAndFetchOnlineWithClient(ctx context.Context, feedURL string, client *http.Client) (updated bool, version string, err error) {
	feedURL = strings.TrimSpace(feedURL)
	if feedURL == "" {
		return false, "", errors.New("relay directory feed URL is empty")
	}
	if !strings.HasPrefix(feedURL, "https://") && !strings.HasPrefix(feedURL, "http://") {
		return false, "", errors.New("relay directory feed URL must use http:// or https://")
	}

	m.mu.RLock()
	prevETag := m.onlineMeta.ETag
	prevURL := m.onlineMeta.FeedURL
	prevVer := m.onlineMeta.Version
	m.mu.RUnlock()

	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return false, "", err
	}
	req.Header.Set("User-Agent", "AgentDeck-RelayDir/1.0")
	if prevETag != "" && prevURL == feedURL {
		req.Header.Set("If-None-Match", prevETag)
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return false, prevVer, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, "", fmt.Errorf("relay directory server returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return false, "", err
	}
	newETag := strings.TrimSpace(resp.Header.Get("ETag"))

	var man DirectoryManifest
	if jerr := json.Unmarshal(body, &man); jerr == nil && strings.TrimSpace(man.BundleURL) != "" {
		if man.SchemaVersion > SchemaVersion {
			return false, "", fmt.Errorf("relay directory schema v%d requires newer AgentDeck", man.SchemaVersion)
		}
		if prevVer != "" && man.Version != "" && man.Version == prevVer && prevURL == feedURL {
			return false, prevVer, nil
		}
		bundleURL := strings.TrimSpace(man.BundleURL)
		if baseU, berr := url.Parse(feedURL); berr == nil {
			if refU, rerr := url.Parse(bundleURL); rerr == nil {
				bundleURL = baseU.ResolveReference(refU).String()
			}
		}
		bReq, err := http.NewRequestWithContext(ctx, http.MethodGet, bundleURL, nil)
		if err != nil {
			return false, "", err
		}
		bReq.Header.Set("User-Agent", "AgentDeck-RelayDir/1.0")
		bResp, err := client.Do(bReq)
		if err != nil {
			return false, "", err
		}
		defer bResp.Body.Close()
		if bResp.StatusCode < 200 || bResp.StatusCode >= 300 {
			return false, "", fmt.Errorf("relay directory bundle returned HTTP %d", bResp.StatusCode)
		}
		bundleRaw, err := io.ReadAll(io.LimitReader(bResp.Body, 16*1024*1024))
		if err != nil {
			return false, "", err
		}
		sum := sha256.Sum256(bundleRaw)
		gotSHA := hex.EncodeToString(sum[:])
		if wantSHA := strings.ToLower(strings.TrimSpace(man.SHA256)); wantSHA != "" && gotSHA != wantSHA {
			return false, "", fmt.Errorf("relay directory SHA256 mismatch: got %s want %s", shortHexPrefix(gotSHA, 12), shortHexPrefix(wantSHA, 12))
		}
		bundle, err := parseDirectoryBundleBytes(bundleRaw)
		if err != nil {
			return false, "", err
		}
		if bundle.Version == "" {
			bundle.Version = man.Version
		}
		meta := OnlineDirectoryMeta{
			Version:    bundle.Version,
			FeedURL:    feedURL,
			ETag:       newETag,
			SHA256:     gotSHA,
			FetchedAt:  time.Now().UTC(),
			EntryCount: len(bundle.Providers),
		}
		if err := m.saveOnlineBundle(bundle, meta); err != nil {
			return false, "", err
		}
		return true, bundle.Version, nil
	}

	// 直连 .json 或 .json.zst 目录包
	bundle, err := parseDirectoryBundleBytes(body)
	if err != nil {
		return false, "", err
	}
	sum := sha256.Sum256(body)
	gotSHA := hex.EncodeToString(sum[:])
	if prevVer != "" && bundle.Version != "" && bundle.Version == prevVer && prevURL == feedURL {
		return false, prevVer, nil
	}
	meta := OnlineDirectoryMeta{
		Version:    bundle.Version,
		FeedURL:    feedURL,
		ETag:       newETag,
		SHA256:     gotSHA,
		FetchedAt:  time.Now().UTC(),
		EntryCount: len(bundle.Providers),
	}
	if err := m.saveOnlineBundle(bundle, meta); err != nil {
		return false, "", err
	}
	return true, bundle.Version, nil
}

func (m *Manager) saveOnlineBundle(bundle DirectoryBundle, meta OnlineDirectoryMeta) error {
	bundle.Providers = MergeAndDedupe(bundle.Providers)
	m.mu.Lock()
	m.online = &bundle
	m.onlineMeta = meta
	m.rebuildMergedLocked()
	dir := m.rulesDir
	m.mu.Unlock()

	if dir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	if err := appcfg.AtomicWriteFile(filepath.Join(dir, "relay_directory_online.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	metaRaw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(filepath.Join(dir, "relay_directory_meta.json"), append(metaRaw, '\n'), 0o644)
}

func parseDirectoryBundleBytes(raw []byte) (DirectoryBundle, error) {
	if len(raw) == 0 {
		return DirectoryBundle{}, errors.New("relay directory bundle is empty")
	}
	// 自动识别 Zstd 魔数（28 B5 2F FD）
	if len(raw) >= 4 && raw[0] == 0x28 && raw[1] == 0xB5 && raw[2] == 0x2F && raw[3] == 0xFD {
		dec, err := zstd.NewReader(bytes.NewReader(raw))
		if err != nil {
			return DirectoryBundle{}, err
		}
		defer dec.Close()
		unpacked, err := io.ReadAll(io.LimitReader(dec, 32*1024*1024))
		if err != nil {
			return DirectoryBundle{}, err
		}
		raw = unpacked
	}
	var b DirectoryBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return DirectoryBundle{}, fmt.Errorf("invalid relay directory JSON: %w", err)
	}
	if b.SchemaVersion > SchemaVersion {
		return DirectoryBundle{}, fmt.Errorf("unsupported relay directory schema v%d", b.SchemaVersion)
	}
	if len(b.Providers) == 0 {
		return DirectoryBundle{}, errors.New("relay directory bundle contains no providers")
	}
	return b, nil
}

// ProbeEntryLines 并发探测中转站全部候选线路的可达性与响应延迟，并按最快优先排序返回
func ProbeEntryLines(ctx context.Context, urls []string, client *http.Client) []LineProbeResult {
	clean := dedupeStrings(urls)
	if len(clean) == 0 {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	results := make([]LineProbeResult, len(clean))
	var wg sync.WaitGroup
	for i, u := range clean {
		wg.Add(1)
		go func(idx int, target string) {
			defer wg.Done()
			results[idx] = probeSingleLine(ctx, client, target)
		}(i, u)
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Reachable != results[j].Reachable {
			return results[i].Reachable
		}
		if results[i].Reachable {
			return results[i].LatencyMs < results[j].LatencyMs
		}
		return i < j
	})
	return results
}

func probeSingleLine(ctx context.Context, client *http.Client, target string) LineProbeResult {
	res := LineProbeResult{URL: target}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodHead, target, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	req.Header.Set("User-Agent", "AgentDeck-LineProbe/1.0")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		// 部分网关拒绝 HEAD 时回退一次轻量 GET
		req2, err2 := http.NewRequestWithContext(pctx, http.MethodGet, target, nil)
		if err2 != nil {
			res.Error = err.Error()
			return res
		}
		req2.Header.Set("User-Agent", "AgentDeck-LineProbe/1.0")
		start = time.Now()
		resp, err = client.Do(req2)
		if err != nil {
			res.Error = err.Error()
			return res
		}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	res.LatencyMs = int(time.Since(start).Milliseconds())
	res.StatusCode = resp.StatusCode
	// 2xx / 3xx / 401 / 403 / 404 / 405 均表示网关进程在线响应（无 Key 探测预期可能返 401/403/404）
	res.Reachable = resp.StatusCode > 0 && resp.StatusCode < 500
	if !res.Reachable {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return res
}

func shortHexPrefix(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func sanitizeUserEntryKey(rawURL string) string {
	identity := endpointIdentity(rawURL)
	if identity == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:16])
}
