package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"github.com/klauspost/compress/zstd"
	"gopkg.in/yaml.v3"
)

// defaultOSSSources 维护开源社区高活跃仓库的原始 README 源（仅提取域名并彻底剥离一切 aff/ref 参数）
var defaultOSSSources = []ossSourceSpec{
	{ID: "cc-switch", RawURL: "https://raw.githubusercontent.com/farion1231/cc-switch/main/README.md"},
	{ID: "CLIProxyAPI", RawURL: "https://raw.githubusercontent.com/router-for-me/CLIProxyAPI/main/README.md"},
	{ID: "sub2api", RawURL: "https://raw.githubusercontent.com/Wei-Shaw/sub2api/main/README.md"},
	{ID: "awesome-ai-api", RawURL: "https://raw.githubusercontent.com/Claws-ZH/awesome-ai-api/main/README.md"},
	{ID: "awesome-ai-api-proxy", RawURL: "https://raw.githubusercontent.com/howardpen9/awesome-ai-api-proxy/main/README.md"},
}

type ossSourceSpec struct {
	ID     string
	RawURL string
}

var (
	mdLinkRe = regexp.MustCompile(`\[([^\]]{2,80})\]\((https?://[^)\s]+)\)`)
)

func main() {
	var (
		outDir     string
		version    string
		baseURL    string
		extraFiles string
		fetchOSS   bool
		probeLive  bool
		probeConc  int
		timeoutSec int
	)
	flag.StringVar(&outDir, "out", "./dist/relay_directory", "输出目录（生成 manifest.json、relay_directory_v1.json 与 .json.zst）")
	flag.StringVar(&version, "version", time.Now().UTC().Format("2006.01.02"), "发布版本号（如 2026.12.04）")
	flag.StringVar(&baseURL, "base-url", "", "在线分发文件基础 URL（留空则 manifest 内使用相对文件名）")
	flag.StringVar(&extraFiles, "extra", "", "逗号分隔的额外社区 JSON/YAML 候选文件路径")
	flag.BoolVar(&fetchOSS, "fetch-oss", false, "实时拉取开源社区仓库 README（cc-switch / CLIProxyAPI / sub2api / awesome-ai-api）提取候选站点")
	flag.BoolVar(&probeLive, "probe", false, "对候选社区站点并发执行无 Key 连通性探测（过滤失效域名）")
	flag.IntVar(&probeConc, "concurrency", 8, "并发探测协程数")
	flag.IntVar(&timeoutSec, "timeout", 8, "单次 HTTP 拉取/探测超时秒数")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	bundle, err := buildDirectoryBundle(ctx, buildOptions{
		Version:    version,
		ExtraFiles: splitCommaList(extraFiles),
		FetchOSS:   fetchOSS,
		ProbeLive:  probeLive,
		ProbeConc:  probeConc,
		Timeout:    time.Duration(timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "[relay_sync] 构建失败: %v\n", err)
		os.Exit(1)
	}
	manifest, err := emitBundleArtifacts(outDir, baseURL, bundle)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[relay_sync] 写出产物失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("[relay_sync] 成功生成目录 v%s：共 %d 条去重干净站点 -> %s\n", manifest.Version, manifest.EntryCount, outDir)
	fmt.Printf("  - BundleURL: %s\n", manifest.BundleURL)
	fmt.Printf("  - SHA256:    %s\n", manifest.SHA256)
}

type buildOptions struct {
	Version    string
	ExtraFiles []string
	FetchOSS   bool
	ProbeLive  bool
	ProbeConc  int
	Timeout    time.Duration
	OSSSources []ossSourceSpec
	HTTPClient *http.Client
}

func buildDirectoryBundle(ctx context.Context, opts buildOptions) (relaydir.DirectoryBundle, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 8 * time.Second
	}
	if opts.ProbeConc <= 0 {
		opts.ProbeConc = 8
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: opts.Timeout}
	}

	base := relaydir.BuiltinBundle()
	var layers [][]relaydir.RelayEntry
	layers = append(layers, base.Providers)

	for _, fp := range opts.ExtraFiles {
		entries, err := loadExtraRelayFile(fp)
		if err != nil {
			return relaydir.DirectoryBundle{}, fmt.Errorf("读取额外候选文件 %s: %w", fp, err)
		}
		layers = append(layers, entries)
	}

	if opts.FetchOSS {
		sources := opts.OSSSources
		if len(sources) == 0 {
			sources = defaultOSSSources
		}
		var ossEntries []relaydir.RelayEntry
		for _, src := range sources {
			raw, err := fetchText(ctx, client, src.RawURL)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[relay_sync] 跳过不可达开源源 %s: %v\n", src.ID, err)
				continue
			}
			extracted := extractCandidatesFromMarkdown(raw, src.ID)
			ossEntries = append(ossEntries, extracted...)
		}
		if len(ossEntries) > 0 {
			layers = append(layers, ossEntries)
		}
	}

	merged := relaydir.MergeAndDedupe(layers...)

	if opts.ProbeLive {
		merged = probeAndFilterCandidates(ctx, client, merged, opts.ProbeConc)
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Tier != merged[j].Tier {
			return tierWeight(merged[i].Tier) > tierWeight(merged[j].Tier)
		}
		return strings.ToLower(merged[i].Name) < strings.ToLower(merged[j].Name)
	})

	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = time.Now().UTC().Format("2006.01.02")
	}
	return relaydir.DirectoryBundle{
		SchemaVersion: relaydir.SchemaVersion,
		Version:       ver,
		UpdatedAt:     time.Now().UTC().Format(time.RFC3339),
		Providers:     merged,
	}, nil
}

func tierWeight(t relaydir.Tier) int {
	switch t {
	case relaydir.TierFeaturedEcosystem:
		return 50
	case relaydir.TierRelayVerified:
		return 40
	case relaydir.TierCNCloud:
		return 30
	case relaydir.TierOfficial:
		return 20
	default:
		return 10
	}
}

// extractCandidatesFromMarkdown 仅从开源项目 README 中解析显式标注的 AI API 接口地址，绝不把文档/博客/普通网页伪造为推理端点
func extractCandidatesFromMarkdown(markdown, sourceID string) []relaydir.RelayEntry {
	var out []relaydir.RelayEntry
	seenEndpoint := map[string]bool{}
	nonAPISubdomains := []string{"docs.", "doc.", "blog.", "wiki.", "status.", "help.", "support.", "forum.", "community.", "download.", "releases.", "cdn.", "assets.", "images."}
	nonAPIPathPrefixes := []string{"/docs", "/doc/", "/guide", "/blog", "/wiki", "/issues", "/releases", "/download", "/pricing", "/terms", "/privacy", "/about", "/changelog", "/legal"}

	addCandidate := func(label, rawURL string) {
		clean := relaydir.SanitizeURL(rawURL)
		if clean == "" {
			return
		}
		u, err := url.Parse(clean)
		if err != nil || u.Hostname() == "" {
			return
		}
		host := strings.ToLower(u.Hostname())
		if relaydir.IsExcludedNonLLMHost(host) {
			return
		}
		for _, sub := range nonAPISubdomains {
			if strings.HasPrefix(host, sub) {
				return
			}
		}
		lowPath := strings.ToLower(u.Path)
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".svg", ".gif", ".webp", ".md", ".pdf", ".zip", ".exe", ".dmg"} {
			if strings.HasSuffix(lowPath, ext) {
				return
			}
		}
		for _, pfx := range nonAPIPathPrefixes {
			if strings.HasPrefix(lowPath, pfx) {
				return
			}
		}
		// 仅收录显式具备 API 子域/路径特征的候选接口地址，拒绝普通首页与文档链接凭空拼造端点
		explicitAPIPath := strings.HasSuffix(lowPath, "/v1") || strings.Contains(lowPath, "/v1/") ||
			strings.HasPrefix(lowPath, "/api") || strings.Contains(lowPath, "/openai") || strings.Contains(lowPath, "/anthropic")
		explicitAPIHost := strings.HasPrefix(host, "api.") || strings.HasPrefix(host, "openai.") || strings.HasPrefix(host, "relay.") || strings.HasPrefix(host, "gateway.")
		if !explicitAPIPath && !explicitAPIHost {
			return
		}

		name := cleanCandidateName(label, host)
		root := relaydir.NormalizeRootDomain(host)
		origin := u.Scheme + "://" + u.Host
		endpointURL := clean
		endpoints := map[appcfg.Protocol]string{}
		var protos []appcfg.Protocol
		if strings.Contains(lowPath, "/anthropic") || strings.HasSuffix(lowPath, "/v1/messages") {
			p := strings.TrimRight(u.Path, "/")
			if strings.HasSuffix(strings.ToLower(p), "/v1/messages") {
				p = p[:len(p)-len("/v1/messages")]
			}
			u.Path, u.RawPath = p, ""
			endpointURL = u.String()
			endpoints[appcfg.ProtocolAnthropicMessages] = endpointURL
			protos = append(protos, appcfg.ProtocolAnthropicMessages)
		} else {
			// README 可给出完整操作地址；去掉操作段后保留版本根与查询参数。
			p := strings.TrimRight(u.Path, "/")
			for _, suffix := range []string{"/chat/completions", "/responses", "/models"} {
				if strings.HasSuffix(strings.ToLower(p), suffix) {
					p = strings.TrimRight(p[:len(p)-len(suffix)], "/")
					break
				}
			}
			lp := strings.ToLower(p)
			if !strings.HasSuffix(lp, "/v1") && !strings.HasSuffix(lp, "/v2") && !strings.HasSuffix(lp, "/v3") && !strings.HasSuffix(lp, "/v4") && !strings.HasSuffix(lp, "/v1beta/openai") {
				p += "/v1"
			}
			u.Path, u.RawPath = p, ""
			endpointURL = u.String()
			proto := appcfg.ProtocolOpenAIChat
			if strings.HasSuffix(lowPath, "/responses") {
				proto = appcfg.ProtocolOpenAIResponses
			}
			endpoints[proto] = endpointURL
			protos = append(protos, proto)
		}
		identity := string(protos[0]) + ":" + endpointURL
		if seenEndpoint[identity] {
			return
		}
		seenEndpoint[identity] = true
		out = append(out, relaydir.RelayEntry{
			ID:        "oss_" + strings.ReplaceAll(root, ".", "_"),
			Name:      name,
			Tier:      relaydir.TierCommunity,
			Homepage:  origin,
			APIKeyURL: origin,
			Endpoints: endpoints,
			Protocols: protos,
			Adapter:   relaydir.AdapterGeneric,
			Sources:   []string{sourceID},
			Region:    "global",
		})
	}

	for _, m := range mdLinkRe.FindAllStringSubmatch(markdown, -1) {
		addCandidate(m[1], m[2])
	}
	return out
}

func cleanCandidateName(label, host string) string {
	s := strings.TrimSpace(label)
	if s == "" || strings.HasPrefix(s, "!") || strings.HasPrefix(strings.ToLower(s), "http") || len([]rune(s)) > 40 {
		return relaydir.NormalizeRootDomain(host)
	}
	return s
}

func loadExtraRelayFile(path string) ([]relaydir.RelayEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	var bundle relaydir.DirectoryBundle
	if ext == ".yaml" || ext == ".yml" {
		if err := yaml.Unmarshal(raw, &bundle); err == nil && len(bundle.Providers) > 0 {
			return bundle.Providers, nil
		}
		var list []relaydir.RelayEntry
		if err := yaml.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	if err := json.Unmarshal(raw, &bundle); err == nil && len(bundle.Providers) > 0 {
		return bundle.Providers, nil
	}
	var list []relaydir.RelayEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func fetchText(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AgentDeck-RelaySync/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func probeAndFilterCandidates(ctx context.Context, client *http.Client, entries []relaydir.RelayEntry, concurrency int) []relaydir.RelayEntry {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	keep := make([]bool, len(entries))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for i, e := range entries {
		if e.Tier != relaydir.TierCommunity {
			keep[i] = true
			continue
		}
		wg.Add(1)
		go func(idx int, ent relaydir.RelayEntry) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			probeBase := ""
			for _, p := range []appcfg.Protocol{appcfg.ProtocolOpenAIChat, appcfg.ProtocolOpenAIResponses, appcfg.ProtocolAnthropicMessages} {
				if u := strings.TrimSpace(ent.Endpoints[p]); u != "" {
					probeBase = strings.TrimRight(u, "/")
					break
				}
			}
			if probeBase == "" {
				return
			}
			probeURL := probeBase + "/models"
			if !strings.HasSuffix(strings.ToLower(probeBase), "/v1") && !strings.HasSuffix(strings.ToLower(probeBase), "/models") {
				probeURL = probeBase + "/v1/models"
			}
			start := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
			if err != nil {
				return
			}
			req.Header.Set("Accept", "application/json")
			req.Header.Set("User-Agent", "AgentDeck-RelaySync/1.0")
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
			_ = resp.Body.Close()
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if strings.Contains(ct, "text/html") {
				return
			}
			// 仅当接口返回合法 JSON 模型目录或明确 JSON API 鉴权拒绝（401/403）时才判定为真实 AI API 站点
			var jsonObj map[string]any
			if jerr := json.Unmarshal(body, &jsonObj); jerr != nil {
				return
			}
			isValidAPI := false
			if resp.StatusCode == http.StatusOK {
				_, hasData := jsonObj["data"].([]any)
				_, hasModels := jsonObj["models"].([]any)
				isValidAPI = hasData || hasModels
			} else if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				_, hasErr := jsonObj["error"]
				_, hasMsg := jsonObj["message"]
				isValidAPI = hasErr || hasMsg
			}
			if isValidAPI {
				keep[idx] = true
				entries[idx].ProbeStatus = "ok"
				entries[idx].ProbeLatencyMs = int(time.Since(start).Milliseconds())
				entries[idx].LastProbeAt = nowStr
			}
		}(i, e)
	}
	wg.Wait()

	out := make([]relaydir.RelayEntry, 0, len(entries))
	for i, ok := range keep {
		if ok {
			out = append(out, entries[i])
		}
	}
	return out
}

func emitBundleArtifacts(outDir, baseURL string, bundle relaydir.DirectoryBundle) (relaydir.DirectoryManifest, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return relaydir.DirectoryManifest{}, err
	}
	jsonBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return relaydir.DirectoryManifest{}, err
	}
	jsonBytes = append(jsonBytes, '\n')

	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		return relaydir.DirectoryManifest{}, err
	}
	zstBytes := enc.EncodeAll(jsonBytes, nil)
	_ = enc.Close()

	zstSum := sha256.Sum256(zstBytes)

	jsonName := "relay_directory_v1.json"
	zstName := "relay_directory_v1.json.zst"

	if err := os.WriteFile(filepath.Join(outDir, jsonName), jsonBytes, 0o644); err != nil {
		return relaydir.DirectoryManifest{}, err
	}
	if err := os.WriteFile(filepath.Join(outDir, zstName), zstBytes, 0o644); err != nil {
		return relaydir.DirectoryManifest{}, err
	}

	prefix := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	bundleRef := zstName
	if prefix != "" {
		bundleRef = prefix + "/" + zstName
	}

	manifest := relaydir.DirectoryManifest{
		SchemaVersion: relaydir.SchemaVersion,
		Version:       bundle.Version,
		BundleURL:     bundleRef,
		SHA256:        hex.EncodeToString(zstSum[:]),
		EntryCount:    len(bundle.Providers),
		UpdatedAt:     bundle.UpdatedAt,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return relaydir.DirectoryManifest{}, err
	}
	manifestBytes = append(manifestBytes, '\n')
	if err := os.WriteFile(filepath.Join(outDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		return relaydir.DirectoryManifest{}, err
	}
	return manifest, nil
}

func splitCommaList(raw string) []string {
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}
