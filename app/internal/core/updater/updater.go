package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
)

// DeltaAsset 描述针对特定旧版本生成的 bsdiff+zstd 增量差分升级包。
type DeltaAsset struct {
	FromVersion string `json:"fromVersion"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"sizeBytes,omitempty"`
	Signature   string `json:"signature,omitempty"`
}

// ReleaseInfo 描述一份可供应用内下载、校验并自动替换的软件发布清单（与 package.ps1 / release_s3.mjs 产出的 update-windows-amd64.json 对齐）
type ReleaseInfo struct {
	Version            string       `json:"version"`
	Channel            string       `json:"channel"`
	PublishedAt        string       `json:"publishedAt"`
	Notes              string       `json:"notes"`
	HTMLURL            string       `json:"htmlUrl,omitempty"`
	PortableURL        string       `json:"portableUrl,omitempty"`
	PortableSHA256     string       `json:"portableSha256,omitempty"`
	PortableSizeBytes  int64        `json:"portableSizeBytes,omitempty"`
	PortableSignature  string       `json:"portableSignature,omitempty"`
	InstallerURL       string       `json:"installerUrl,omitempty"`
	InstallerSHA256    string       `json:"installerSha256,omitempty"`
	InstallerSizeBytes int64        `json:"installerSizeBytes,omitempty"`
	InstallerSignature string       `json:"installerSignature,omitempty"`
	Deltas             []DeltaAsset `json:"deltas,omitempty"`
}

// UpdateAssetRef 描述单个可下载、可校验的升级包元数据。
type UpdateAssetRef struct {
	URL       string
	SHA256    string
	SizeBytes int64
	Signature string
	Kind      string // delta | portable_zip | installer
}

// UpdatePlan 描述针对当前运行版本与安装目录权限计算出的最优升级计划（支持差分优先 + 全量兜底）。
type UpdatePlan struct {
	TargetVersion     string
	Delta             *UpdateAssetRef
	Full              UpdateAssetRef
	InPlace           bool // true 表示纯 Go 文件级原地热替换（便携版 & 可写安装版统一采用）
	RequiresElevation bool // true 表示目标目录只读（如 Program Files），需 UAC 提权执行安装包
}

// CheckResult 描述一次更新检查的完整结果
type CheckResult struct {
	CurrentVersion string
	LatestVersion  string
	HasUpdate      bool
	Release        *ReleaseInfo
	Source         string
	CheckedAt      time.Time
}

// DownloadProgressCallback 接收下载字节进度回调
type DownloadProgressCallback func(downloaded, total int64)

// CheckUpdate 从自定义 FeedURL 或 GitHub Releases 检查是否存在新版本
func CheckUpdate(ctx context.Context, cfg appcfg.UpdaterConfig) (CheckResult, error) {
	res := CheckResult{
		CurrentVersion: BuildVersion,
		CheckedAt:      time.Now().UTC(),
	}
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: devnet.WrapTransport(devnet.SourceUpdater, http.DefaultTransport),
	}

	feedURL := strings.TrimSpace(cfg.FeedURL)
	repo := strings.TrimSpace(cfg.GitHubRepo)

	var (
		rel *ReleaseInfo
		err error
	)
	switch {
	case feedURL != "":
		res.Source = feedURL
		rel, err = fetchFeedManifest(ctx, client, feedURL)
	case repo != "":
		res.Source = "github:" + repo
		rel, err = fetchGitHubRelease(ctx, client, repo, cfg.Channel)
	default:
		return res, i18n.NewError("t_err_updater_no_source", "Update source is not configured (set a GitHub repository or custom feed URL in Settings)", nil, nil)
	}
	if err != nil {
		return res, err
	}
	if rel == nil || strings.TrimSpace(rel.Version) == "" {
		return res, i18n.NewError("t_err_updater_invalid_version", "Update source returned no valid version", nil, nil)
	}

	res.Release = rel
	res.LatestVersion = rel.Version
	res.HasUpdate = CompareVersions(BuildVersion, rel.Version) < 0
	return res, nil
}

func fetchFeedManifest(ctx context.Context, client *http.Client, feedURL string) (*ReleaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "AgentDeck/"+BuildVersion)
	resp, err := client.Do(req)
	if err != nil {
		return nil, i18n.NewError("t_err_updater_fetch_feed_failed", "Failed to request update manifest", nil, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, i18n.NewError("t_err_updater_feed_http_status", "Unexpected update manifest response: HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, i18n.NewError("t_err_updater_parse_feed_failed", "Failed to read update manifest JSON", nil, err)
	}
	raw = stripUTF8BOM(raw)
	var rel ReleaseInfo
	if err := json.Unmarshal(raw, &rel); err != nil {
		return nil, i18n.NewError("t_err_updater_parse_feed_failed", "Failed to parse update manifest JSON", nil, err)
	}
	rel.PortableURL = resolveAssetURL(feedURL, rel.PortableURL)
	rel.InstallerURL = resolveAssetURL(feedURL, rel.InstallerURL)
	rel.PortableSHA256 = normalizeSHA256(rel.PortableSHA256)
	rel.InstallerSHA256 = normalizeSHA256(rel.InstallerSHA256)
	rel.PortableSignature = strings.TrimSpace(rel.PortableSignature)
	rel.InstallerSignature = strings.TrimSpace(rel.InstallerSignature)
	for i := range rel.Deltas {
		rel.Deltas[i].FromVersion = strings.TrimPrefix(strings.TrimSpace(rel.Deltas[i].FromVersion), "v")
		rel.Deltas[i].URL = resolveAssetURL(feedURL, rel.Deltas[i].URL)
		rel.Deltas[i].SHA256 = normalizeSHA256(rel.Deltas[i].SHA256)
		rel.Deltas[i].Signature = strings.TrimSpace(rel.Deltas[i].Signature)
	}
	return &rel, nil
}

func stripUTF8BOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
}

func resolveAssetURL(baseURL, rawAsset string) string {
	trimmed := strings.TrimSpace(rawAsset)
	if trimmed == "" {
		return ""
	}
	ref, err := neturl.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if ref.IsAbs() {
		return trimmed
	}
	base, err := neturl.Parse(strings.TrimSpace(baseURL))
	if err != nil || !base.IsAbs() {
		return trimmed
	}
	return base.ResolveReference(ref).String()
}

func normalizeSHA256(s string) string {
	cleaned := strings.TrimPrefix(s, "\uFEFF")
	return strings.ToLower(strings.TrimSpace(cleaned))
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

var githubAPIBaseURL = "https://api.github.com"

func fetchGitHubRelease(ctx context.Context, client *http.Client, repo, channel string) (*ReleaseInfo, error) {
	base := strings.TrimRight(githubAPIBaseURL, "/")
	apiURL := fmt.Sprintf("%s/repos/%s/releases/latest", base, strings.Trim(repo, "/"))
	if strings.EqualFold(channel, "beta") {
		apiURL = fmt.Sprintf("%s/repos/%s/releases?per_page=10", base, strings.Trim(repo, "/"))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AgentDeck/"+BuildVersion)
	resp, err := client.Do(req)
	if err != nil {
		return nil, i18n.NewError("t_err_updater_fetch_github_failed", "Failed to request GitHub Releases", nil, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, i18n.NewError("t_err_updater_github_http_status", "Unexpected GitHub Releases response: HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil)
	}

	type ghAsset struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	}
	type ghRelease struct {
		TagName     string    `json:"tag_name"`
		Body        string    `json:"body"`
		PublishedAt string    `json:"published_at"`
		HTMLURL     string    `json:"html_url"`
		Prerelease  bool      `json:"prerelease"`
		Draft       bool      `json:"draft"`
		Assets      []ghAsset `json:"assets"`
	}

	var chosen *ghRelease
	if strings.EqualFold(channel, "beta") {
		var list []ghRelease
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
			return nil, i18n.NewError("t_err_updater_parse_github_list", "Failed to parse GitHub Releases list", nil, err)
		}
		for i := range list {
			if !list[i].Draft {
				chosen = &list[i]
				break
			}
		}
	} else {
		var single ghRelease
		if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&single); err != nil {
			return nil, i18n.NewError("t_err_updater_parse_github_release", "Failed to parse GitHub Release", nil, err)
		}
		chosen = &single
	}
	if chosen == nil {
		return nil, i18n.NewError("t_err_updater_no_release_found", "No available release found", nil, nil)
	}

	assetsByLower := make(map[string]ghAsset, len(chosen.Assets))
	var manifestURL, sumsURL string
	for _, a := range chosen.Assets {
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		assetsByLower[lower] = a
		if lower == "update-windows-amd64.json" {
			manifestURL = a.BrowserDownloadURL
		} else if lower == "sha256sums.txt" {
			sumsURL = a.BrowserDownloadURL
		}
	}

	// 优先拉取 GitHub Release 附带的完整 update-windows-amd64.json 清单（包含 Ed25519 签名、差分列表与精确体积）
	if manifestURL != "" {
		if manifestRel, merr := fetchFeedManifest(ctx, client, manifestURL); merr == nil && manifestRel != nil && strings.TrimSpace(manifestRel.Version) != "" {
			if strings.TrimSpace(manifestRel.Channel) == "" {
				manifestRel.Channel = channel
			}
			if strings.TrimSpace(manifestRel.PublishedAt) == "" {
				manifestRel.PublishedAt = chosen.PublishedAt
			}
			if strings.TrimSpace(manifestRel.Notes) == "" {
				manifestRel.Notes = chosen.Body
			}
			if strings.TrimSpace(manifestRel.HTMLURL) == "" {
				manifestRel.HTMLURL = chosen.HTMLURL
			}
			return manifestRel, nil
		}
	}

	rel := &ReleaseInfo{
		Version:     strings.TrimPrefix(strings.TrimSpace(chosen.TagName), "v"),
		Channel:     channel,
		PublishedAt: chosen.PublishedAt,
		Notes:       chosen.Body,
		HTMLURL:     chosen.HTMLURL,
	}
	var portableName, installerName string
	for _, a := range chosen.Assets {
		lower := strings.ToLower(a.Name)
		switch {
		case strings.Contains(lower, "portable") && strings.HasSuffix(lower, ".zip"):
			rel.PortableURL = a.BrowserDownloadURL
			rel.PortableSizeBytes = a.Size
			portableName = lower
		case strings.Contains(lower, "setup") && strings.HasSuffix(lower, ".exe"):
			rel.InstallerURL = a.BrowserDownloadURL
			rel.InstallerSizeBytes = a.Size
			installerName = lower
		}
	}
	if sumsURL == "" {
		return nil, i18n.NewError("t_err_updater_sha256_missing", "Release is missing required SHA256SUMS.txt checksum manifest", nil, nil)
	}
	sums, err := fetchSHA256Sums(ctx, client, sumsURL)
	if err != nil {
		return nil, i18n.NewError("t_err_updater_sha256_fetch_failed", "Failed to fetch SHA256SUMS.txt checksum manifest", nil, err)
	}
	if digest, ok := sums[portableName]; ok {
		rel.PortableSHA256 = digest
	}
	if digest, ok := sums[installerName]; ok {
		rel.InstallerSHA256 = digest
	}
	// 支持可选的伴随签名文件（<asset>.sig）以便未上传 JSON 清单时仍兼容强制 Ed25519 验签
	if sigAsset, ok := assetsByLower[portableName+".sig"]; ok && portableName != "" {
		if sig, serr := fetchSmallTextAsset(ctx, client, sigAsset.BrowserDownloadURL); serr == nil {
			rel.PortableSignature = sig
		}
	}
	if sigAsset, ok := assetsByLower[installerName+".sig"]; ok && installerName != "" {
		if sig, serr := fetchSmallTextAsset(ctx, client, sigAsset.BrowserDownloadURL); serr == nil {
			rel.InstallerSignature = sig
		}
	}
	return rel, nil
}

func fetchSmallTextAsset(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AgentDeck/"+BuildVersion)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(stripUTF8BOM(b))), nil
}

func fetchSHA256Sums(ctx context.Context, client *http.Client, url string) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}
	raw = stripUTF8BOM(raw)
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "\uFEFF")))
		if len(fields) >= 2 {
			digest := normalizeSHA256(fields[0])
			if !isValidSHA256Hex(digest) {
				continue
			}
			name := strings.TrimPrefix(fields[1], "*")
			out[strings.ToLower(filepath.Base(name))] = digest
		}
	}
	return out, nil
}

// SelectAssetForMode 根据当前运行模式（安装版优先 Setup 安装包，便携版优先 Portable ZIP）挑选升级包
func SelectAssetForMode(rel ReleaseInfo, mode appcfg.DataMode) (assetURL, sha256Hex, kind string, err error) {
	if mode == appcfg.DataModeInstalled && strings.TrimSpace(rel.InstallerURL) != "" {
		return rel.InstallerURL, rel.InstallerSHA256, "installer", nil
	}
	if strings.TrimSpace(rel.PortableURL) != "" {
		return rel.PortableURL, rel.PortableSHA256, "portable_zip", nil
	}
	if strings.TrimSpace(rel.InstallerURL) != "" {
		return rel.InstallerURL, rel.InstallerSHA256, "installer", nil
	}
	return "", "", "", i18n.NewError("t_err_updater_no_windows_asset", "This release does not include Windows update assets", nil, nil)
}

// SelectUpdatePlan 按当前目录写权限与运行版本制定最优升级计划：
//   - 目录可写（所有便携版与默认用户安装目录 %LOCALAPPDATA%\Programs\agent_deck）统一采用纯 Go 文件级原地热替换，
//     若发布清单包含针对当前版本的 bsdiff+zstd 增量补丁则优先下载增量包，同时保留全量便携 ZIP 作为无感自动回退；
//   - 仅当安装目录只读（例如 Program Files）时回退至需要 UAC 提权的 NSIS 安装包。
func SelectUpdatePlan(rel ReleaseInfo, mode appcfg.DataMode, currentVersion, appDir string) (UpdatePlan, error) {
	curNorm := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	targetNorm := strings.TrimPrefix(strings.TrimSpace(rel.Version), "v")
	writable := CanWriteAppDir(appDir)

	// 无论目录是否可写，只要发布源提供便携包，均首选纯 Go 文件级原地热替换（支持差分补丁；
	// 只读目录自动置 RequiresElevation=true 经原生 UAC 提权原位替换，避免只读便携版错装到其他目录）。
	if strings.TrimSpace(rel.PortableURL) != "" {
		plan := UpdatePlan{
			TargetVersion: targetNorm,
			Full: UpdateAssetRef{
				URL:       strings.TrimSpace(rel.PortableURL),
				SHA256:    normalizeSHA256(rel.PortableSHA256),
				SizeBytes: rel.PortableSizeBytes,
				Signature: strings.TrimSpace(rel.PortableSignature),
				Kind:      "portable",
			},
			InPlace:           true,
			RequiresElevation: !writable,
		}
		for _, d := range rel.Deltas {
			if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(d.FromVersion), "v"), curNorm) &&
				strings.TrimSpace(d.URL) != "" && isValidSHA256Hex(normalizeSHA256(d.SHA256)) {
				// 仅在差分包确实小于全量包时采用
				if rel.PortableSizeBytes <= 0 || d.SizeBytes <= 0 || d.SizeBytes < rel.PortableSizeBytes {
					deltaRef := UpdateAssetRef{
						URL:       strings.TrimSpace(d.URL),
						SHA256:    normalizeSHA256(d.SHA256),
						SizeBytes: d.SizeBytes,
						Signature: strings.TrimSpace(d.Signature),
						Kind:      "delta",
					}
					plan.Delta = &deltaRef
					break
				}
			}
		}
		return plan, nil
	}

	if strings.TrimSpace(rel.InstallerURL) != "" {
		return UpdatePlan{
			TargetVersion: targetNorm,
			Full: UpdateAssetRef{
				URL:       strings.TrimSpace(rel.InstallerURL),
				SHA256:    normalizeSHA256(rel.InstallerSHA256),
				SizeBytes: rel.InstallerSizeBytes,
				Signature: strings.TrimSpace(rel.InstallerSignature),
				Kind:      "installer",
			},
			InPlace:           false,
			RequiresElevation: !writable,
		}, nil
	}
	return UpdatePlan{}, i18n.NewError("t_err_updater_no_windows_asset", "This release does not include Windows update assets", nil, nil)
}

var (
	downloadHeaderTimeout = 30 * time.Second
	downloadStallTimeout  = 45 * time.Second
	downloadRetryBackoffs = []time.Duration{time.Second, 3 * time.Second}
)

// DownloadSignedOptions 描述一次带版本绑定 Ed25519 验签的升级包下载参数。
type DownloadSignedOptions struct {
	URL            string
	ExpectedSHA256 string
	SignatureB64   string
	PublicKeyB64   string
	TargetVersion  string
	AssetKind      string // portable | installer | delta
	FromVersion    string // 仅 delta 必填
	DestPath       string
}

// DownloadAndVerify 流式下载升级包并强制校验 SHA256（拒绝空或非法校验值），校验失败立即删除损坏文件。
// 若本地 destPath 已存在且 SHA256 与预期一致，则直接复用缓存，零网络重复下载；支持 HTTP Range 断点续传与断流重试。
func DownloadAndVerify(ctx context.Context, assetURL, expectedSHA256, destPath string, onProgress DownloadProgressCallback) (string, error) {
	return DownloadAndVerifySigned(ctx, DownloadSignedOptions{
		URL:            assetURL,
		ExpectedSHA256: expectedSHA256,
		DestPath:       destPath,
	}, onProgress)
}

// DownloadAndVerifySigned 在强制 SHA256 校验、本地缓存复用、HTTP Range 断点续传与断流重试的基础上，
// 支持带版本/类别/源版本域绑定的 Ed25519 公钥非对称签名验证（当 PublicKeyB64 非空时必须通过验签）。
func DownloadAndVerifySigned(ctx context.Context, opts DownloadSignedOptions, onProgress DownloadProgressCallback) (string, error) {
	rawURL := strings.TrimSpace(opts.URL)
	if rawURL == "" {
		return "", i18n.NewError("t_err_updater_empty_download_url", "Update package download URL is empty", nil, nil)
	}
	if err := validateDownloadURL(rawURL); err != nil {
		return "", i18n.NewError("t_err_updater_download_failed", "Failed to download update package", nil, err)
	}
	want := normalizeSHA256(opts.ExpectedSHA256)
	if !isValidSHA256Hex(want) {
		return "", i18n.NewError("t_err_updater_sha256_missing", "Missing or invalid expected SHA256 checksum; refusing unverified update download", nil, nil)
	}
	// 在发起任何网络传输前先做版本绑定公钥签名预检（防历史旧签名包跨版本重放降级）
	if err := VerifyReleaseAssetSignature(opts.TargetVersion, opts.AssetKind, opts.FromVersion, want, opts.SignatureB64, opts.PublicKeyB64); err != nil {
		return "", err
	}
	destPath := opts.DestPath
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", err
	}

	// 1. 若目标文件已存在且 SHA256 完全匹配，零流量直接复用缓存
	if existingSHA, existingSize, err := fileSHA256AndSize(destPath); err == nil && strings.EqualFold(existingSHA, want) {
		if onProgress != nil {
			onProgress(existingSize, existingSize)
		}
		return existingSHA, nil
	}

	client := &http.Client{
		Timeout:   0, // 由响应头超时 + 断流看门狗精确控制，绝不误杀低速大包下载
		Transport: devnet.WrapTransport(devnet.SourceUpdater, http.DefaultTransport, devnet.CaptureOptions{MetadataOnly: true}),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return validateDownloadURL(req.URL.String())
		},
	}

	tmpPath := destPath + ".part"
	var lastErr error
	for attempt := 0; attempt <= len(downloadRetryBackoffs); attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		actual, retryable, waitHint, err := downloadAttemptWithResume(ctx, client, rawURL, want, tmpPath, destPath, onProgress)
		if err == nil {
			return actual, nil
		}
		lastErr = err
		if !retryable || attempt >= len(downloadRetryBackoffs) || ctx.Err() != nil {
			break
		}
		wait := max(waitHint, downloadRetryBackoffs[attempt])
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	return "", lastErr
}

func downloadAttemptWithResume(ctx context.Context, client *http.Client, rawURL, wantSHA, tmpPath, destPath string, onProgress DownloadProgressCallback) (actualSHA string, retryable bool, retryAfter time.Duration, err error) {
	var resumeOffset int64
	if info, serr := os.Stat(tmpPath); serr == nil && info.Mode().IsRegular() && info.Size() > 0 {
		resumeOffset = info.Size()
	}

	reqCtx, reqCancel := context.WithCancel(ctx)
	defer reqCancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", false, 0, err
	}
	req.Header.Set("User-Agent", "AgentDeck/"+BuildVersion)
	if resumeOffset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", resumeOffset))
	}

	headerTimedOut := atomic.Bool{}
	hdrTimer := time.AfterFunc(downloadHeaderTimeout, func() {
		headerTimedOut.Store(true)
		reqCancel()
	})
	resp, err := client.Do(req)
	hdrTimer.Stop()
	if err != nil {
		if headerTimedOut.Load() && ctx.Err() == nil {
			return "", true, 0, i18n.NewError("t_err_updater_download_failed", "Failed to download update package", nil, errors.New("response header timeout"))
		}
		return "", ctx.Err() == nil, 0, i18n.NewError("t_err_updater_download_failed", "Failed to download update package", nil, err)
	}
	defer resp.Body.Close()

	// 416 Range Not Satisfiable：本地 .part 长度超出远端（或服务端不支持），清 .part 后立刻重试全量
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && resumeOffset > 0 {
		_ = os.Remove(tmpPath)
		return "", true, 0, i18n.NewError("t_err_updater_download_http_status", "Failed to download update package: HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		transient := resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && resp.StatusCode <= 599)
		return "", transient, parseRetryAfterHeader(resp.Header.Get("Retry-After")),
			i18n.NewError("t_err_updater_download_http_status", "Failed to download update package: HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil)
	}

	appending := resp.StatusCode == http.StatusPartialContent && resumeOffset > 0
	var total int64 = -1
	if appending {
		if resp.ContentLength > 0 {
			total = resumeOffset + resp.ContentLength
		}
	} else {
		resumeOffset = 0
		total = resp.ContentLength
	}

	flags := os.O_CREATE | os.O_WRONLY
	if appending {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(tmpPath, flags, 0o600)
	if err != nil {
		return "", false, 0, err
	}

	body := newStallWatchReader(resp.Body, reqCancel, downloadStallTimeout)
	defer body.Close()

	downloaded := resumeOffset
	lastReport := time.Time{}
	if onProgress != nil && downloaded > 0 {
		onProgress(downloaded, total)
		lastReport = time.Now()
	}

	buf := make([]byte, 64*1024)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", false, 0, werr
			}
			downloaded += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 120*time.Millisecond || (total > 0 && downloaded >= total)) {
				lastReport = time.Now()
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			// 断流或临时网络错误保留 .part 以供下次尝试 Range 续传
			return "", ctx.Err() == nil, 0, i18n.NewError("t_err_updater_read_stream_failed", "Failed to read download stream", nil, rerr)
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", false, 0, err
	}
	if err := f.Close(); err != nil {
		return "", false, 0, err
	}

	actual, finalSize, err := fileSHA256AndSize(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", false, 0, err
	}
	if !strings.EqualFold(actual, wantSHA) {
		_ = os.Remove(tmpPath)
		// 若是断点续传拼接导致校验不匹配，自动清 .part 重试一次全量下载；全量仍不匹配则直接报错拒绝
		return "", appending, 0, i18n.NewError("t_err_updater_sha256_mismatch", "Update package SHA256 verification failed (aborted): expected {want}, got {actual}", i18n.Args{"want": wantSHA, "actual": actual}, nil)
	}

	_ = os.Remove(destPath)
	if err := renameWithRetry(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, 0, err
	}
	if onProgress != nil {
		onProgress(finalSize, finalSize)
	}
	return actual, false, 0, nil
}

func validateDownloadURL(rawURL string) error {
	u, err := neturl.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return err
	}
	if strings.EqualFold(u.Scheme, "https") {
		return nil
	}
	if strings.EqualFold(u.Scheme, "http") && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("refusing non-HTTPS update URL: %s", u.Redacted())
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func parseRetryAfterHeader(raw string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || secs <= 0 {
		return 0
	}
	return min(time.Duration(secs)*time.Second, 30*time.Second)
}

type stallWatchReader struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	timeout time.Duration
	last    atomic.Int64
	stalled atomic.Bool
	done    atomic.Bool
	timer   *time.Timer
}

func newStallWatchReader(body io.ReadCloser, cancel context.CancelFunc, timeout time.Duration) *stallWatchReader {
	r := &stallWatchReader{body: body, cancel: cancel, timeout: timeout}
	r.last.Store(time.Now().UnixNano())
	r.timer = time.AfterFunc(max(timeout/4, time.Second), r.check)
	return r
}

func (r *stallWatchReader) check() {
	if r.done.Load() {
		return
	}
	if time.Since(time.Unix(0, r.last.Load())) >= r.timeout {
		r.stalled.Store(true)
		r.cancel()
		return
	}
	r.timer.Reset(max(r.timeout/4, time.Second))
}

func (r *stallWatchReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.last.Store(time.Now().UnixNano())
	}
	if err != nil && r.stalled.Load() {
		return n, errors.New("download stalled: no data received")
	}
	return n, err
}

func (r *stallWatchReader) Close() error {
	r.done.Store(true)
	r.timer.Stop()
	return r.body.Close()
}

// extractZipSecure 安全解压 ZIP 至目标目录并防御路径穿越攻击
func extractZipSecure(zipPath, destDir string) error {
	return extractZipSecureContext(context.Background(), zipPath, destDir)
}

func extractZipSecureContext(ctx context.Context, zipPath, destDir string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return i18n.NewError("t_err_updater_open_zip_failed", "Failed to open update ZIP archive", nil, err)
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		return err
	}
	for _, f := range zr.File {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(f.Name))
		if !strings.HasPrefix(filepath.Clean(target), cleanDest+string(os.PathSeparator)) && filepath.Clean(target) != cleanDest {
			return i18n.NewError("t_err_updater_zip_path_traversal", "Illegal ZIP path traversal detected: {path}", i18n.Args{"path": f.Name}, nil)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cerr := io.Copy(out, rc)
		_ = rc.Close()
		_ = out.Close()
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

// findExtractedAppRoot 在解压后的便携包中定位包含 agent_deck.exe 的目录
func findExtractedAppRoot(stageDir string) (string, error) {
	var found string
	_ = filepath.WalkDir(stageDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(d.Name(), "agent_deck.exe") {
			found = filepath.Dir(p)
			return filepath.SkipAll
		}
		return nil
	})
	if found == "" {
		return "", i18n.NewError("t_err_updater_exe_not_found", "agent_deck.exe not found in update package", nil, nil)
	}
	return found, nil
}
