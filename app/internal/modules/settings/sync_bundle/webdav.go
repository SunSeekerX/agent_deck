package syncbundle

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
)

const (
	// DefaultWebDAVTimeout 限制单次 WebDAV 请求总超时（15 秒）
	DefaultWebDAVTimeout = 15 * time.Second
	// DefaultWebDAVRemotePath 远端未填写路径时的默认加密迁移包存放路径
	DefaultWebDAVRemotePath = "/agent_deck/config.agentdeck_bundle"

	webdavSecretFileName   = "webdav_secret.vault"
	webdavUserAgent        = "AgentDeck-WebDAV/1.0"
	maxWebDAVDownloadBytes = 64 << 20
)

// WebDAVProbeResult 描述一次 WebDAV 连通性与认证探测的结果
type WebDAVProbeResult struct {
	Reachable   bool   `json:"reachable"`
	StatusCode  int    `json:"statusCode"`
	DAVHeader   string `json:"davHeader,omitempty"`
	AllowHeader string `json:"allowHeader,omitempty"`
	LatencyMs   int64  `json:"latencyMs"`
	EndpointURL string `json:"endpointUrl"`
}

// WebDAVSecretPath 返回独立加密保存 WebDAV 密码的凭据文件路径（<dataDir>/config/webdav_secret.vault）
func WebDAVSecretPath(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		if d, err := appcfg.DefaultDir(); err == nil {
			dir = d
		}
	}
	return filepath.Join(dir, "config", webdavSecretFileName)
}

// SaveWebDAVPassword 通过 secretvault.Protect 加密后以 0600 权限原子保存 WebDAV 密码
func SaveWebDAVPassword(dataDir, password string) error {
	p := WebDAVSecretPath(dataDir)
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("empty webdav secret path")
	}
	if password == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove webdav secret: %w", err)
		}
		return nil
	}
	enc, err := secretvault.Protect(password)
	if err != nil {
		return fmt.Errorf("protect webdav password: %w", err)
	}
	return appcfg.AtomicWriteFile(p, []byte(enc), 0o600)
}

// LoadWebDAVPassword 从 <dataDir>/config/webdav_secret.vault 读取并解密 WebDAV 密码；不存在返回空串
func LoadWebDAVPassword(dataDir string) (string, error) {
	p := WebDAVSecretPath(dataDir)
	if strings.TrimSpace(p) == "" {
		return "", nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read webdav secret: %w", err)
	}
	stored := strings.TrimSpace(string(raw))
	if stored == "" {
		return "", nil
	}
	plain, err := secretvault.Unprotect(stored)
	if err != nil {
		return "", fmt.Errorf("unprotect webdav password: %w", err)
	}
	return plain, nil
}

// NormalizeWebDAVRemotePath 规范化远端文件路径，缺失时回落到默认路径并禁止目录穿越
func NormalizeWebDAVRemotePath(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if s == "" || s == "/" {
		return DefaultWebDAVRemotePath
	}
	cleaned := path.Clean("/" + s)
	if cleaned == "/" || cleaned == "." {
		return DefaultWebDAVRemotePath
	}
	if strings.HasSuffix(s, "/") {
		return path.Join(cleaned, "config"+BundleFileExtension)
	}
	return cleaned
}

var (
	webdavClientOnce sync.Once
	webdavHTTPClient *http.Client
)

// sharedWebDAVClient returns a single persistent HTTP client with connection pooling and TLS keep-alive reuse.
func sharedWebDAVClient() *http.Client {
	webdavClientOnce.Do(func() {
		webdavHTTPClient = &http.Client{
			Timeout: DefaultWebDAVTimeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          16,
				MaxIdleConnsPerHost:   8,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS12,
				},
			},
		}
	})
	return webdavHTTPClient
}

func newWebDAVClient() *http.Client {
	return sharedWebDAVClient()
}

func withBoundedWebDAVContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, DefaultWebDAVTimeout)
}

func parseWebDAVBaseURL(raw string) (*neturl.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, i18n.NewError("t_sync_err_webdav_url_empty", "WebDAV URL cannot be empty", nil, nil)
	}
	u, err := neturl.Parse(trimmed)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, i18n.NewError("t_sync_err_webdav_url_invalid", "Invalid WebDAV URL (must start with http:// or https://)", nil, err)
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u, nil
}

func resolveWebDAVTargets(rawBase, rawRemotePath string) (fileURL string, parentDirURLs []string, err error) {
	base, err := parseWebDAVBaseURL(rawBase)
	if err != nil {
		return "", nil, err
	}
	rel := NormalizeWebDAVRemotePath(rawRemotePath)
	segs := strings.Split(strings.TrimPrefix(rel, "/"), "/")
	basePath := strings.TrimRight(base.Path, "/")

	curPath := basePath
	for i := 0; i < len(segs)-1; i++ {
		seg := strings.TrimSpace(segs[i])
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		curPath += "/" + seg
		dirU := *base
		dirU.Path = curPath + "/"
		parentDirURLs = append(parentDirURLs, dirU.String())
	}

	fileName := segs[len(segs)-1]
	fileU := *base
	fileU.Path = curPath + "/" + fileName
	return fileU.String(), parentDirURLs, nil
}

func applyWebDAVHeaders(req *http.Request, username, password string) {
	req.Header.Set("User-Agent", webdavUserAgent)
	if strings.TrimSpace(username) != "" || password != "" {
		req.SetBasicAuth(strings.TrimSpace(username), password)
	}
}

// TestWebDAV 通过 OPTIONS 与必要时的 PROPFIND (Depth: 0) 探测 WebDAV 服务连通性与凭据有效性
func TestWebDAV(ctx context.Context, cfg appcfg.WebDAVSyncConfig, password string) (WebDAVProbeResult, error) {
	base, err := parseWebDAVBaseURL(cfg.URL)
	if err != nil {
		return WebDAVProbeResult{}, err
	}
	endpoint := base.String()
	reqCtx, cancel := withBoundedWebDAVContext(ctx)
	defer cancel()

	client := newWebDAVClient()
	start := time.Now()

	// 1. 先发送 OPTIONS 探测 DAV 能力与认证状态
	optReq, err := http.NewRequestWithContext(reqCtx, http.MethodOptions, endpoint, nil)
	if err != nil {
		return WebDAVProbeResult{EndpointURL: endpoint}, err
	}
	applyWebDAVHeaders(optReq, cfg.Username, password)

	resp, err := client.Do(optReq)
	if err != nil {
		return WebDAVProbeResult{EndpointURL: endpoint, LatencyMs: time.Since(start).Milliseconds()},
			i18n.NewError("t_sync_err_webdav_connect", "Failed to connect to WebDAV server", nil, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	res := WebDAVProbeResult{
		StatusCode:  resp.StatusCode,
		DAVHeader:   strings.TrimSpace(resp.Header.Get("DAV")),
		AllowHeader: strings.TrimSpace(resp.Header.Get("Allow")),
		LatencyMs:   time.Since(start).Milliseconds(),
		EndpointURL: endpoint,
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return res, i18n.NewError("t_sync_err_webdav_auth", "WebDAV authentication failed (HTTP {code})", i18n.Args{"code": resp.StatusCode}, nil)
	}
	if (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent) && res.DAVHeader != "" {
		res.Reachable = true
		return res, nil
	}

	// 2. 若 OPTIONS 未返回 DAV 响应头或返回 405/501，补充发送 PROPFIND Depth: 0 校验实际 WebDAV 认证与目录可读性
	pfReq, err := http.NewRequestWithContext(reqCtx, "PROPFIND", endpoint, nil)
	if err != nil {
		return res, err
	}
	applyWebDAVHeaders(pfReq, cfg.Username, password)
	pfReq.Header.Set("Depth", "0")

	pfResp, pfErr := client.Do(pfReq)
	if pfErr != nil {
		// 若此前 OPTIONS 已成功 200/204 则兼容返回成功，否则报错
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			res.Reachable = true
			return res, nil
		}
		return res, i18n.NewError("t_sync_err_webdav_connect", "Failed to connect to WebDAV server", nil, pfErr)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(pfResp.Body, 8192))
	_ = pfResp.Body.Close()

	res.LatencyMs = time.Since(start).Milliseconds()
	res.StatusCode = pfResp.StatusCode
	if dav := strings.TrimSpace(pfResp.Header.Get("DAV")); dav != "" {
		res.DAVHeader = dav
	}
	if pfResp.StatusCode == http.StatusUnauthorized || pfResp.StatusCode == http.StatusForbidden {
		return res, i18n.NewError("t_sync_err_webdav_auth", "WebDAV authentication failed (HTTP {code})", i18n.Args{"code": pfResp.StatusCode}, nil)
	}
	if pfResp.StatusCode == http.StatusOK || pfResp.StatusCode == http.StatusMultiStatus || pfResp.StatusCode == http.StatusNoContent {
		res.Reachable = true
		return res, nil
	}
	return res, i18n.NewError("t_sync_err_webdav_http", "Unexpected WebDAV HTTP status: {code}", i18n.Args{"code": pfResp.StatusCode}, nil)
}

// PushWebDAVBundle 自动逐级 MKCOL 确保远端父目录存在，再 PUT 上传加密密文并返回最新 ETag
func PushWebDAVBundle(ctx context.Context, cfg appcfg.WebDAVSyncConfig, password string, blob []byte, expectedETag string) (string, error) {
	if len(blob) == 0 {
		return "", i18n.NewError("t_sync_err_bundle_empty", "Bundle data is empty", nil, nil)
	}
	targetURL, parentDirs, err := resolveWebDAVTargets(cfg.URL, cfg.RemotePath)
	if err != nil {
		return "", err
	}
	reqCtx, cancel := withBoundedWebDAVContext(ctx)
	defer cancel()

	client := newWebDAVClient()

	// 1. 逐级创建远端父目录（已存在返回 405/301/200 等均安全忽略）
	for _, dirURL := range parentDirs {
		mkReq, merr := http.NewRequestWithContext(reqCtx, "MKCOL", dirURL, nil)
		if merr != nil {
			return "", merr
		}
		applyWebDAVHeaders(mkReq, cfg.Username, password)
		mkResp, derr := client.Do(mkReq)
		if derr != nil {
			return "", i18n.NewError("t_sync_err_webdav_connect", "Failed to create remote WebDAV directory", nil, derr)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(mkResp.Body, 4096))
		_ = mkResp.Body.Close()

		switch mkResp.StatusCode {
		case http.StatusOK, http.StatusCreated, http.StatusNoContent,
			http.StatusMovedPermanently, http.StatusFound, http.StatusMethodNotAllowed:
			// 目录创建成功或已存在
		case http.StatusUnauthorized, http.StatusForbidden:
			return "", i18n.NewError("t_sync_err_webdav_auth", "WebDAV authentication failed (HTTP {code})", i18n.Args{"code": mkResp.StatusCode}, nil)
		default:
			return "", i18n.NewError("t_sync_err_webdav_http", "Failed to create remote directory: HTTP {code}", i18n.Args{"code": mkResp.StatusCode}, nil)
		}
	}

	// 2. PUT 上传密文（可选携带 If-Match 防止覆盖他人新上传版本）
	putReq, err := http.NewRequestWithContext(reqCtx, http.MethodPut, targetURL, bytes.NewReader(blob))
	if err != nil {
		return "", err
	}
	applyWebDAVHeaders(putReq, cfg.Username, password)
	putReq.Header.Set("Content-Type", "application/octet-stream")
	if tag := strings.TrimSpace(expectedETag); tag != "" {
		putReq.Header.Set("If-Match", tag)
	}

	putResp, err := client.Do(putReq)
	if err != nil {
		return "", i18n.NewError("t_sync_err_webdav_connect", "Failed to upload bundle to WebDAV", nil, err)
	}
	defer putResp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(putResp.Body, 4096))

	switch putResp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return strings.TrimSpace(putResp.Header.Get("ETag")), nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", i18n.NewError("t_sync_err_webdav_auth", "WebDAV authentication failed (HTTP {code})", i18n.Args{"code": putResp.StatusCode}, nil)
	case http.StatusPreconditionFailed:
		return "", i18n.NewError("t_sync_err_webdav_conflict", "Remote bundle changed since last sync (ETag conflict)", nil, nil)
	default:
		return "", i18n.NewError("t_sync_err_webdav_http", "Unexpected WebDAV upload status: HTTP {code}", i18n.Args{"code": putResp.StatusCode}, nil)
	}
}

// PullWebDAVBundle 从远端 WebDAV 拉取加密迁移包密文与 ETag（404 返回 notFound=true 且 err=nil）
func PullWebDAVBundle(ctx context.Context, cfg appcfg.WebDAVSyncConfig, password string) (blob []byte, etag string, notFound bool, err error) {
	targetURL, _, err := resolveWebDAVTargets(cfg.URL, cfg.RemotePath)
	if err != nil {
		return nil, "", false, err
	}
	reqCtx, cancel := withBoundedWebDAVContext(ctx)
	defer cancel()

	client := newWebDAVClient()
	getReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", false, err
	}
	applyWebDAVHeaders(getReq, cfg.Username, password)

	resp, err := client.Do(getReq)
	if err != nil {
		return nil, "", false, i18n.NewError("t_sync_err_webdav_connect", "Failed to download bundle from WebDAV", nil, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxWebDAVDownloadBytes+1))
		if rerr != nil {
			return nil, "", false, i18n.NewError("t_sync_err_webdav_connect", "Failed to read WebDAV response body", nil, rerr)
		}
		if int64(len(data)) > maxWebDAVDownloadBytes {
			return nil, "", false, i18n.NewError("t_sync_err_bundle_too_large", "Remote bundle exceeds size limit", nil, nil)
		}
		return data, strings.TrimSpace(resp.Header.Get("ETag")), false, nil
	case http.StatusNotFound:
		return nil, "", true, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "", false, i18n.NewError("t_sync_err_webdav_auth", "WebDAV authentication failed (HTTP {code})", i18n.Args{"code": resp.StatusCode}, nil)
	default:
		return nil, "", false, i18n.NewError("t_sync_err_webdav_http", "Unexpected WebDAV download status: HTTP {code}", i18n.Args{"code": resp.StatusCode}, nil)
	}
}
