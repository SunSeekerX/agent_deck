package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
)

// ReleaseInfo 描述一份可供应用内下载、校验并自动替换的软件发布清单（与 package.ps1 产出的 update-windows-amd64.json 对齐）
type ReleaseInfo struct {
	Version            string `json:"version"`
	Channel            string `json:"channel"`
	PublishedAt        string `json:"publishedAt"`
	Notes              string `json:"notes"`
	HTMLURL            string `json:"htmlUrl,omitempty"`
	PortableURL        string `json:"portableUrl,omitempty"`
	PortableSHA256     string `json:"portableSha256,omitempty"`
	PortableSizeBytes  int64  `json:"portableSizeBytes,omitempty"`
	InstallerURL       string `json:"installerUrl,omitempty"`
	InstallerSHA256    string `json:"installerSha256,omitempty"`
	InstallerSizeBytes int64  `json:"installerSizeBytes,omitempty"`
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

	rel := &ReleaseInfo{
		Version:     strings.TrimPrefix(strings.TrimSpace(chosen.TagName), "v"),
		Channel:     channel,
		PublishedAt: chosen.PublishedAt,
		Notes:       chosen.Body,
		HTMLURL:     chosen.HTMLURL,
	}
	var sumsURL string
	for _, a := range chosen.Assets {
		lower := strings.ToLower(a.Name)
		switch {
		case strings.Contains(lower, "portable") && strings.HasSuffix(lower, ".zip"):
			rel.PortableURL = a.BrowserDownloadURL
		case strings.Contains(lower, "setup") && strings.HasSuffix(lower, ".exe"):
			rel.InstallerURL = a.BrowserDownloadURL
		case lower == "sha256sums.txt":
			sumsURL = a.BrowserDownloadURL
		}
	}
	if sumsURL == "" {
		return nil, i18n.NewError("t_err_updater_sha256_missing", "Release is missing required SHA256SUMS.txt checksum manifest", nil, nil)
	}
	sums, err := fetchSHA256Sums(ctx, client, sumsURL)
	if err != nil {
		return nil, i18n.NewError("t_err_updater_sha256_fetch_failed", "Failed to fetch SHA256SUMS.txt checksum manifest", nil, err)
	}
	for _, a := range chosen.Assets {
		if digest, ok := sums[strings.ToLower(a.Name)]; ok {
			lower := strings.ToLower(a.Name)
			if strings.Contains(lower, "portable") && strings.HasSuffix(lower, ".zip") {
				rel.PortableSHA256 = digest
			}
			if strings.Contains(lower, "setup") && strings.HasSuffix(lower, ".exe") {
				rel.InstallerSHA256 = digest
			}
		}
	}
	return rel, nil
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

// DownloadAndVerify 流式下载升级包并强制校验 SHA256（拒绝空或非法校验值），校验失败立即删除损坏文件
func DownloadAndVerify(ctx context.Context, assetURL, expectedSHA256, destPath string, onProgress DownloadProgressCallback) (string, error) {
	if strings.TrimSpace(assetURL) == "" {
		return "", i18n.NewError("t_err_updater_empty_download_url", "Update package download URL is empty", nil, nil)
	}
	want := normalizeSHA256(expectedSHA256)
	if !isValidSHA256Hex(want) {
		return "", i18n.NewError("t_err_updater_sha256_missing", "Missing or invalid expected SHA256 checksum; refusing unverified update download", nil, nil)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", err
	}
	client := &http.Client{
		Timeout:   10 * time.Minute,
		Transport: devnet.WrapTransport(devnet.SourceUpdater, http.DefaultTransport, devnet.CaptureOptions{MetadataOnly: true}),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AgentDeck/"+BuildVersion)
	resp, err := client.Do(req)
	if err != nil {
		return "", i18n.NewError("t_err_updater_download_failed", "Failed to download update package", nil, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", i18n.NewError("t_err_updater_download_http_status", "Failed to download update package: HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil)
	}

	tmpPath := destPath + ".part"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return "", i18n.NewError("t_err_updater_read_stream_failed", "Failed to read download stream", nil, rerr)
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, want) {
		return "", i18n.NewError("t_err_updater_sha256_mismatch", "Update package SHA256 verification failed (aborted): expected {want}, got {actual}", i18n.Args{"want": want, "actual": actual}, nil)
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", err
	}
	cleanup = false
	return actual, nil
}

// extractZipSecure 安全解压 ZIP 至目标目录并防御路径穿越攻击
func extractZipSecure(zipPath, destDir string) error {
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
