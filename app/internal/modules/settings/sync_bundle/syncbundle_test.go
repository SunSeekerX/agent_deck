package syncbundle

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/secret_vault"
	"github.com/BurntSushi/toml"
)

func TestSealOpenAndInspectRoundTrip(t *testing.T) {
	cfg := appcfg.DefaultConfig()
	cfg.ThemePreset = "nord"
	cfg.Language = "en"
	cfg.BudgetDailyUSD = 25.5
	cfg.Gateway.Upstreams = []appcfg.GatewayUpstream{
		{ID: "u1", Name: "Primary", Protocol: appcfg.ProtocolAnthropicMessages, BaseURL: "https://api.example.com", APIKey: "sk-secret-123"},
	}
	cfg.MCPServers = []appcfg.MCPServerConfig{
		{ID: "fs", Name: "filesystem", Transport: "stdio", Command: "npx", Args: []string{"-y", "mcp-fs"}},
	}

	payload := BundlePayload{
		SchemaVersion:  CurrentSchemaVersion,
		AppVersion:     "v12",
		CreatedAt:      time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC),
		MachineHint:    "DEV-BOX-01",
		IncludeSecrets: true,
		Config:         &cfg,
		SSHHosts: []BundleSSHHost{
			{
				Host:     sshcore.HostProfile{ID: "h1", Name: "prod-01", Host: "10.0.0.8", Port: 22, User: "ops"},
				Password: "ssh-password-xyz",
			},
		},
		ModelPricing: map[string]BundleModelPrice{
			"claude-sonnet-4-5": {Model: "claude-sonnet-4-5", InputPerM: 3.0, OutputPerM: 15.0, Custom: true},
		},
		SFTPBookmarks: []BundleSFTPBookmark{
			{ID: "bm1", Name: "Logs", SourceType: "ssh", HostID: "h1", Path: "/var/log", CreatedAt: 1700000000},
		},
		SessionAnnotations: map[string]BundleSessionAnnotation{
			"win:claude:s1": {Pinned: true, Note: "release checklist", Tags: []string{"prod"}, UpdatedAt: 1700000100},
		},
	}

	// 弱口令拦截（< 6 字符）
	if _, err := SealBundle(payload, "12345"); err == nil {
		t.Fatalf("expected error for short passphrase")
	}
	if _, err := SealBundle(payload, ""); err == nil {
		t.Fatalf("expected error for empty passphrase")
	}

	blob, err := SealBundle(payload, "strong-passphrase-2026")
	if err != nil {
		t.Fatalf("SealBundle failed: %v", err)
	}
	if bytes.Contains(blob, []byte("sk-secret-123")) || bytes.Contains(blob, []byte("ssh-password-xyz")) {
		t.Fatalf("sealed bundle must not leak plaintext secrets")
	}

	var env EncryptedEnvelope
	if err := json.Unmarshal(blob, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Magic != BundleMagic {
		t.Fatalf("magic = %q, want %q", env.Magic, BundleMagic)
	}
	if env.Iterations != DefaultPBKDF2Iterations {
		t.Fatalf("iterations = %d, want %d", env.Iterations, DefaultPBKDF2Iterations)
	}
	if rawSalt, err := base64.StdEncoding.DecodeString(env.Salt); err != nil || len(rawSalt) != 16 {
		t.Fatalf("salt invalid: len=%d err=%v", len(rawSalt), err)
	}
	if rawNonce, err := base64.StdEncoding.DecodeString(env.Nonce); err != nil || len(rawNonce) != 12 {
		t.Fatalf("nonce invalid: len=%d err=%v", len(rawNonce), err)
	}

	opened, err := OpenBundle(blob, "strong-passphrase-2026")
	if err != nil {
		t.Fatalf("OpenBundle failed: %v", err)
	}
	if opened.AppVersion != "v12" || opened.MachineHint != "DEV-BOX-01" || !opened.IncludeSecrets {
		t.Fatalf("unexpected header metadata: %+v", opened)
	}
	if opened.Config == nil || opened.Config.ThemePreset != "nord" || len(opened.Config.Gateway.Upstreams) != 1 {
		t.Fatalf("unexpected config round-trip: %+v", opened.Config)
	}
	if opened.Config.Gateway.Upstreams[0].APIKey != "sk-secret-123" {
		t.Fatalf("upstream APIKey mismatch: %q", opened.Config.Gateway.Upstreams[0].APIKey)
	}
	if len(opened.SSHHosts) != 1 || opened.SSHHosts[0].Password != "ssh-password-xyz" {
		t.Fatalf("SSH host secret round-trip mismatch: %+v", opened.SSHHosts)
	}

	summary, err := InspectBundle(blob, "strong-passphrase-2026")
	if err != nil {
		t.Fatalf("InspectBundle failed: %v", err)
	}
	if !summary.HasConfig || !summary.IncludeSecrets || summary.GatewayUpstreamCount != 1 ||
		summary.MCPServerCount != 1 || summary.SSHHostCount != 1 || summary.ModelPricingCount != 1 ||
		summary.SFTPBookmarkCount != 1 || summary.SessionAnnotationCount != 1 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
}

func TestOpenBundleWrongPassphraseAndTamper(t *testing.T) {
	cfg := appcfg.DefaultConfig()
	blob, err := SealBundle(BundlePayload{
		SchemaVersion: CurrentSchemaVersion,
		Config:        &cfg,
	}, "correct-horse-battery")
	if err != nil {
		t.Fatalf("SealBundle failed: %v", err)
	}

	// 错误口令拦截
	if _, err := OpenBundle(blob, "wrong-passphrase"); err == nil {
		t.Fatalf("expected error on wrong passphrase")
	}

	// 篡改密文字节拦截（GCM tag 校验）
	var env EncryptedEnvelope
	if err := json.Unmarshal(blob, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	ctBytes, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		t.Fatalf("decode ciphertext: %v", err)
	}
	ctBytes[len(ctBytes)-1] ^= 0xFF
	tamperedEnv := env
	tamperedEnv.Ciphertext = base64.StdEncoding.EncodeToString(ctBytes)
	tamperedBlob, _ := json.Marshal(tamperedEnv)
	if _, err := OpenBundle(tamperedBlob, "correct-horse-battery"); err == nil {
		t.Fatalf("expected error on tampered ciphertext")
	}

	// 篡改 Magic 拦截
	badMagicEnv := env
	badMagicEnv.Magic = "BAD_MAGIC_V9"
	badMagicBlob, _ := json.Marshal(badMagicEnv)
	if _, err := OpenBundle(badMagicBlob, "correct-horse-battery"); err == nil {
		t.Fatalf("expected error on bad magic header")
	}

	// 篡改 Nonce 拦截
	nonceBytes, _ := base64.StdEncoding.DecodeString(env.Nonce)
	nonceBytes[0] ^= 0x01
	badNonceEnv := env
	badNonceEnv.Nonce = base64.StdEncoding.EncodeToString(nonceBytes)
	badNonceBlob, _ := json.Marshal(badNonceEnv)
	if _, err := OpenBundle(badNonceBlob, "correct-horse-battery"); err == nil {
		t.Fatalf("expected error on tampered nonce")
	}
}

func TestCollectAndApplyBundleRoundTrip(t *testing.T) {
	srcRoot := t.TempDir()
	srcLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: srcRoot})
	if err != nil {
		t.Fatalf("resolve src layout: %v", err)
	}
	if err := srcLayout.EnsureDirs(); err != nil {
		t.Fatalf("ensure src dirs: %v", err)
	}

	// 准备源目录全部 8 类配置数据
	protectedToken, err := secretvault.Protect("ghp_super_secret_token")
	if err != nil {
		t.Fatalf("protect mcp token: %v", err)
	}
	srcCfg := appcfg.DefaultConfig()
	srcCfg.ThemePreset = "dracula"
	srcCfg.FontSize = 16
	srcCfg.BudgetDailyUSD = 42
	srcCfg.AwakeMode = appcfg.AwakeModeAlways
	srcCfg.AgentPathOverrides = map[string]string{"claude": `C:\local\only\claude.exe`}
	srcCfg.SSH.LogDir = `D:\local\ssh\logs`
	srcCfg.LastWindowX = 320
	srcCfg.HasLastWindowPos = true
	srcCfg.Gateway.RequireAuth = true
	srcCfg.Gateway.AuthToken = "adk_gateway_secret"
	srcCfg.Gateway.Upstreams = []appcfg.GatewayUpstream{
		{
			ID:           "up-claude",
			Name:         "Anthropic Direct",
			Protocol:     appcfg.ProtocolAnthropicMessages,
			BaseURL:      "https://api.anthropic.com",
			APIKey:       "sk-ant-real-key",
			ExtraHeaders: map[string]string{"Authorization": "Bearer secret-hdr", "X-Env": "prod"},
		},
	}
	srcCfg.MCPServers = []appcfg.MCPServerConfig{
		{
			ID:        "github",
			Name:      "GitHub MCP",
			Transport: "stdio",
			Command:   "npx",
			Env:       map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": protectedToken, "NODE_ENV": "production"},
		},
	}
	if err := appcfg.SaveAtomic(srcLayout.ConfigFile, srcCfg); err != nil {
		t.Fatalf("save src config: %v", err)
	}

	// ConfigProfiles
	srcProfiles := []registry.ConfigProfile{
		{
			ID:        "prof-1",
			AgentID:   "claude",
			AgentName: "Claude Code",
			EnvID:     "windows",
			EnvLabel:  "Windows",
			Name:      "Work Claude",
			Model:     "claude-sonnet-4-5",
			SavedAt:   time.Now().UTC(),
			Files: []registry.ConfigProfileFile{
				{
					Role:    "settings",
					RelPath: ".claude/settings.json",
					Format:  formats.FormatJSON,
					Exists:  true,
					Content: `{"model":"claude-sonnet-4-5","ANTHROPIC_AUTH_TOKEN":"sk-profile-secret"}`,
				},
				{
					Role:    "oauth_credentials",
					RelPath: ".claude/.credentials.json",
					Format:  formats.FormatJSON,
					Exists:  true,
					Content: `{"accessToken":"oauth-secret-tok"}`,
				},
			},
		},
	}
	if err := saveConfigProfilesVault(filepath.Join(srcLayout.Root, "profiles", configProfilesVaultName), srcProfiles); err != nil {
		t.Fatalf("save src config profiles: %v", err)
	}

	// SSHHosts
	srcSSH, err := sshcore.OpenStore(srcLayout.CoreDBPath)
	if err != nil {
		t.Fatalf("open src ssh store: %v", err)
	}
	_, err = srcSSH.SaveHost(sshcore.HostProfile{
		ID:       "ssh-1",
		Name:     "gpu-box",
		Host:     "10.0.1.9",
		Port:     22,
		User:     "deploy",
		AuthType: sshcore.AuthPassword,
		Password: "my-ssh-password",
	})
	if err != nil {
		t.Fatalf("save src ssh host: %v", err)
	}
	_ = srcSSH.Close()

	// ModelPricing
	if err := saveModelPricingFile(modelPricingPath(srcLayout.Root), map[string]BundleModelPrice{
		"my-custom-model": {Model: "my-custom-model", InputPerM: 1.2, OutputPerM: 4.8, Custom: true},
	}); err != nil {
		t.Fatalf("save src pricing: %v", err)
	}

	// HostsProfiles
	if err := sysnet.SaveHostsProfiles(srcLayout.Root, sysnet.HostsProfilesStore{
		Version: 1,
		Profiles: []sysnet.HostsProfile{
			{ID: "dev-hosts", Name: "Dev Env", Enabled: true, Content: "127.0.0.1 api.dev.local\n"},
		},
	}); err != nil {
		t.Fatalf("save src hosts profiles: %v", err)
	}

	// SFTPBookmarks
	if err := saveSFTPBookmarksFile(sftpBookmarksPath(srcLayout.Root), []BundleSFTPBookmark{
		{ID: "bm-1", Name: "Deploy Dir", SourceType: "ssh", HostID: "ssh-1", Path: "/srv/app", CreatedAt: 1700001000},
	}); err != nil {
		t.Fatalf("save src sftp bookmarks: %v", err)
	}

	// CommandSnippets
	snipPath := commandSnippetsPath(srcLayout.ConfigFile, srcLayout.Root)
	if err := saveCommandSnippetsFile(snipPath, []BundleCommandSnippet{
		{ID: "snip-custom-1", Title: "Deploy Prod", Content: "make deploy ENV={{env}}", Group: "ops"},
	}); err != nil {
		t.Fatalf("save src snippets: %v", err)
	}

	// SessionAnnotations
	if err := saveSessionAnnotationsFile(sessionAnnotationsPath(srcLayout.Root), map[string]BundleSessionAnnotation{
		"win:codex:sess-42": {Pinned: true, Note: "important migration", Tags: []string{"db", "release"}, UpdatedAt: 1700002000},
	}); err != nil {
		t.Fatalf("save src session annotations: %v", err)
	}

	// --- Case A: IncludeSecrets = false 必须脱敏全部凭据且剥离本机路径 ---
	scrubbedPayload, err := CollectBundleFromLayout(srcLayout, srcCfg, ExportOptions{
		IncludeSecrets: false,
		AppVersion:     "v15",
		MachineHint:    "SRC-HOST",
	})
	if err != nil {
		t.Fatalf("CollectBundleFromLayout (scrubbed) failed: %v", err)
	}
	if scrubbedPayload.Config.Gateway.AuthToken != "" {
		t.Fatalf("expected scrubbed Gateway.AuthToken, got %q", scrubbedPayload.Config.Gateway.AuthToken)
	}
	if scrubbedPayload.Config.Gateway.Upstreams[0].APIKey != "" {
		t.Fatalf("expected scrubbed upstream APIKey")
	}
	if scrubbedPayload.Config.Gateway.Upstreams[0].ExtraHeaders["Authorization"] != "" {
		t.Fatalf("expected scrubbed sensitive ExtraHeader")
	}
	if scrubbedPayload.Config.Gateway.Upstreams[0].ExtraHeaders["X-Env"] != "prod" {
		t.Fatalf("non-sensitive ExtraHeader should be preserved")
	}
	if scrubbedPayload.Config.MCPServers[0].Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "" {
		t.Fatalf("expected scrubbed MCP secret env")
	}
	if scrubbedPayload.Config.MCPServers[0].Env["NODE_ENV"] != "production" {
		t.Fatalf("non-sensitive MCP env should be preserved")
	}
	if len(scrubbedPayload.Config.AgentPathOverrides) != 0 || scrubbedPayload.Config.SSH.LogDir != "" || scrubbedPayload.Config.HasLastWindowPos {
		t.Fatalf("machine-local config fields must be stripped")
	}
	if len(scrubbedPayload.SSHHosts) != 1 || scrubbedPayload.SSHHosts[0].Password != "" {
		t.Fatalf("expected scrubbed SSH host password, got %+v", scrubbedPayload.SSHHosts)
	}
	if len(scrubbedPayload.ConfigProfiles) != 1 || len(scrubbedPayload.ConfigProfiles[0].Files) != 1 {
		t.Fatalf("expected pure oauth_credentials file omitted when IncludeSecrets=false, got %+v", scrubbedPayload.ConfigProfiles)
	}
	if strings.Contains(scrubbedPayload.ConfigProfiles[0].Files[0].Content, "sk-profile-secret") {
		t.Fatalf("expected profile secret redacted, got %s", scrubbedPayload.ConfigProfiles[0].Files[0].Content)
	}

	// --- Case B: IncludeSecrets = true 完整加解密并合入目标目录 ---
	fullPayload, err := CollectBundleFromLayout(srcLayout, srcCfg, ExportOptions{
		IncludeSecrets: true,
		AppVersion:     "v15",
		MachineHint:    "SRC-HOST",
	})
	if err != nil {
		t.Fatalf("CollectBundleFromLayout (full) failed: %v", err)
	}
	if fullPayload.Config.MCPServers[0].Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_super_secret_token" {
		t.Fatalf("expected portable plaintext inside encrypted bundle for MCP secret, got %q", fullPayload.Config.MCPServers[0].Env["GITHUB_PERSONAL_ACCESS_TOKEN"])
	}

	blob, err := SealBundle(fullPayload, "migration-pass-99")
	if err != nil {
		t.Fatalf("SealBundle full failed: %v", err)
	}
	decoded, err := OpenBundle(blob, "migration-pass-99")
	if err != nil {
		t.Fatalf("OpenBundle full failed: %v", err)
	}

	// 目标目录预置一份旧 config.toml（含本机专属路径）验证导入前快照与本机路径保留
	dstRoot := t.TempDir()
	dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
	if err != nil {
		t.Fatalf("resolve dst layout: %v", err)
	}
	if err := dstLayout.EnsureDirs(); err != nil {
		t.Fatalf("ensure dst dirs: %v", err)
	}
	dstInitial := appcfg.DefaultConfig()
	dstInitial.ThemePreset = "default"
	dstInitial.AgentPathOverrides = map[string]string{"codex": `E:\dst\codex.exe`}
	dstInitial.SSH.LogDir = `E:\dst\logs`
	if err := appcfg.SaveAtomic(dstLayout.ConfigFile, dstInitial); err != nil {
		t.Fatalf("save dst initial config: %v", err)
	}

	report, err := ApplyBundleToLayout(dstLayout, decoded, DefaultImportOptions())
	if err != nil {
		t.Fatalf("ApplyBundleToLayout failed: %v", err)
	}
	if !report.ConfigApplied || report.ConfigSnapshotPath == "" {
		t.Fatalf("expected config applied with pre-apply snapshot, got %+v", report)
	}
	if !fileExists(report.ConfigSnapshotPath) {
		t.Fatalf("snapshot file does not exist: %s", report.ConfigSnapshotPath)
	}
	if report.ConfigProfiles != 1 || report.SSHHosts != 1 || report.ModelPricing != 1 ||
		report.HostsProfiles != 1 || report.SFTPBookmarks != 1 || report.CommandSnippets != 1 || report.SessionAnnotations != 1 {
		t.Fatalf("unexpected apply report counts: %+v", report)
	}

	// 验证目标 config.toml 合并结果（含 MCP 敏感值重新 secretvault 加密 + 本机路径保留）
	dstLoaded, err := appcfg.Load(dstLayout.ConfigFile)
	if err != nil {
		t.Fatalf("load dst config: %v", err)
	}
	if dstLoaded.Config.ThemePreset != "dracula" || dstLoaded.Config.FontSize != 16 || dstLoaded.Config.BudgetDailyUSD != 42 {
		t.Fatalf("portable config fields not applied: %+v", dstLoaded.Config)
	}
	if dstLoaded.Config.AgentPathOverrides["codex"] != `E:\dst\codex.exe` || dstLoaded.Config.SSH.LogDir != `E:\dst\logs` {
		t.Fatalf("destination machine-local paths were overwritten: %+v", dstLoaded.Config.AgentPathOverrides)
	}
	mcpVal := dstLoaded.Config.MCPServers[0].Env["GITHUB_PERSONAL_ACCESS_TOKEN"]
	if !secretvault.IsProtected(mcpVal) {
		t.Fatalf("expected MCP secret re-protected with secretvault on import, got %q", mcpVal)
	}
	if plain, err := secretvault.Unprotect(mcpVal); err != nil || plain != "ghp_super_secret_token" {
		t.Fatalf("re-protected MCP secret mismatch: plain=%q err=%v", plain, err)
	}

	// 验证其余 7 项数据落盘一致
	dstProfiles, err := registry.ListConfigProfiles(dstLayout.Root)
	if err != nil || len(dstProfiles) != 1 || len(dstProfiles[0].Files) != 2 {
		t.Fatalf("dst config profiles mismatch: len=%d err=%v", len(dstProfiles), err)
	}
	dstSSH, err := sshcore.OpenStore(dstLayout.CoreDBPath)
	if err != nil {
		t.Fatalf("open dst ssh store: %v", err)
	}
	defer dstSSH.Close()
	dstHosts, err := dstSSH.ListHosts()
	if err != nil || len(dstHosts) != 1 || dstHosts[0].Password != "my-ssh-password" {
		t.Fatalf("dst ssh hosts mismatch: %+v err=%v", dstHosts, err)
	}
	dstPricing, err := loadModelPricingFile(modelPricingPath(dstLayout.Root))
	if err != nil || dstPricing["my-custom-model"].OutputPerM != 4.8 {
		t.Fatalf("dst pricing mismatch: %+v err=%v", dstPricing, err)
	}
	dstHostsProf, err := sysnet.LoadHostsProfiles(dstLayout.Root)
	if err != nil || len(dstHostsProf.Profiles) != 1 || dstHostsProf.Profiles[0].ID != "dev-hosts" {
		t.Fatalf("dst hosts profiles mismatch: %+v err=%v", dstHostsProf, err)
	}
	dstBMs, err := loadSFTPBookmarksFile(sftpBookmarksPath(dstLayout.Root))
	if err != nil || len(dstBMs) != 1 || dstBMs[0].Path != "/srv/app" {
		t.Fatalf("dst sftp bookmarks mismatch: %+v err=%v", dstBMs, err)
	}
	dstSnips, err := loadCommandSnippetsFile(commandSnippetsPath(dstLayout.ConfigFile, dstLayout.Root))
	if err != nil || len(dstSnips) != 1 || dstSnips[0].ID != "snip-custom-1" {
		t.Fatalf("dst command snippets mismatch: %+v err=%v", dstSnips, err)
	}
	dstAnnots, err := loadSessionAnnotationsFile(sessionAnnotationsPath(dstLayout.Root))
	if err != nil || !dstAnnots["win:codex:sess-42"].Pinned {
		t.Fatalf("dst session annotations mismatch: %+v err=%v", dstAnnots, err)
	}
}

func TestWebDAVPasswordVaultRoundTrip(t *testing.T) {
	dir := t.TempDir()
	const secretPass = "dav-app-password-!@#$"

	if got, err := LoadWebDAVPassword(dir); err != nil || got != "" {
		t.Fatalf("expected empty password before save, got %q err=%v", got, err)
	}
	if err := SaveWebDAVPassword(dir, secretPass); err != nil {
		t.Fatalf("SaveWebDAVPassword failed: %v", err)
	}

	raw, err := os.ReadFile(WebDAVSecretPath(dir))
	if err != nil {
		t.Fatalf("read vault file failed: %v", err)
	}
	if strings.Contains(string(raw), secretPass) {
		t.Fatalf("webdav password must not be stored in plaintext")
	}
	if !secretvault.IsProtected(strings.TrimSpace(string(raw))) {
		t.Fatalf("expected secretvault protected envelope on disk")
	}

	loaded, err := LoadWebDAVPassword(dir)
	if err != nil || loaded != secretPass {
		t.Fatalf("LoadWebDAVPassword = %q (err=%v), want %q", loaded, err, secretPass)
	}

	// 清空密码后应移除凭据文件
	if err := SaveWebDAVPassword(dir, ""); err != nil {
		t.Fatalf("clear webdav password failed: %v", err)
	}
	if fileExists(WebDAVSecretPath(dir)) {
		t.Fatalf("expected vault file removed when clearing password")
	}
}

func TestWebDAVClientOperations(t *testing.T) {
	var (
		mu       sync.Mutex
		dirs     = map[string]bool{"/dav/": true}
		files    = map[string][]byte{}
		etags    = map[string]string{}
		mkcols   []string
		etagSeq  int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "alice" || pass != "dav-secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="WebDAV"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		mu.Lock()
		defer mu.Unlock()

		switch r.Method {
		case http.MethodOptions:
			w.Header().Set("DAV", "1, 2")
			w.Header().Set("Allow", "OPTIONS, PROPFIND, MKCOL, GET, PUT, DELETE")
			w.WriteHeader(http.StatusOK)
		case "PROPFIND":
			w.Header().Set("DAV", "1, 2")
			w.WriteHeader(http.StatusMultiStatus)
		case "MKCOL":
			p := r.URL.Path
			if !strings.HasSuffix(p, "/") {
				p += "/"
			}
			mkcols = append(mkcols, p)
			if dirs[p] {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			dirs[p] = true
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			if match := r.Header.Get("If-Match"); match != "" {
				if cur := etags[r.URL.Path]; cur != "" && cur != match {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			body, _ := io.ReadAll(r.Body)
			files[r.URL.Path] = body
			etagSeq++
			tag := fmt.Sprintf(`"etag-v%d"`, etagSeq)
			etags[r.URL.Path] = tag
			w.Header().Set("ETag", tag)
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			data, exists := files[r.URL.Path]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", etags[r.URL.Path])
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	cfg := appcfg.WebDAVSyncConfig{
		Enabled:    true,
		URL:        srv.URL + "/dav",
		Username:   "alice",
		RemotePath: "/agent_deck/team/sync.agentdeck_bundle",
	}

	// 1. 401 鉴权失败拦截
	if _, err := TestWebDAV(context.Background(), cfg, "wrong-pass"); err == nil {
		t.Fatalf("expected 401 auth failure on TestWebDAV")
	}
	if _, _, _, err := PullWebDAVBundle(context.Background(), cfg, "wrong-pass"); err == nil {
		t.Fatalf("expected 401 auth failure on PullWebDAVBundle")
	}

	// 2. OPTIONS 探测成功
	probe, err := TestWebDAV(context.Background(), cfg, "dav-secret")
	if err != nil {
		t.Fatalf("TestWebDAV failed: %v", err)
	}
	if !probe.Reachable || probe.DAVHeader != "1, 2" || probe.StatusCode != http.StatusOK {
		t.Fatalf("unexpected probe result: %+v", probe)
	}

	// 3. 尚未上传时 Pull 返回 notFound=true 且 err=nil
	_, _, notFound, err := PullWebDAVBundle(context.Background(), cfg, "dav-secret")
	if err != nil || !notFound {
		t.Fatalf("expected notFound=true err=nil before push, got notFound=%v err=%v", notFound, err)
	}

	// 4. Push 自动逐级 MKCOL + PUT 上传加密包
	baseCfg := appcfg.DefaultConfig()
	baseCfg.ThemePreset = "tokyo_night"
	sealed, err := SealBundle(BundlePayload{
		SchemaVersion: CurrentSchemaVersion,
		AppVersion:    "v16",
		Config:        &baseCfg,
	}, "webdav-bundle-pass")
	if err != nil {
		t.Fatalf("SealBundle failed: %v", err)
	}

	etag1, err := PushWebDAVBundle(context.Background(), cfg, "dav-secret", sealed, "")
	if err != nil {
		t.Fatalf("PushWebDAVBundle failed: %v", err)
	}
	if etag1 != `"etag-v1"` {
		t.Fatalf("etag1 = %q, want %q", etag1, `"etag-v1"`)
	}
	mu.Lock()
	gotMkcols := append([]string(nil), mkcols...)
	mu.Unlock()
	if len(gotMkcols) != 2 || gotMkcols[0] != "/dav/agent_deck/" || gotMkcols[1] != "/dav/agent_deck/team/" {
		t.Fatalf("expected progressive MKCOL [/dav/agent_deck/ /dav/agent_deck/team/], got %v", gotMkcols)
	}

	// 5. ETag 冲突拦截与匹配更新
	if _, err := PushWebDAVBundle(context.Background(), cfg, "dav-secret", sealed, `"stale-etag"`); err == nil {
		t.Fatalf("expected 412 conflict error when If-Match ETag is stale")
	}
	etag2, err := PushWebDAVBundle(context.Background(), cfg, "dav-secret", sealed, etag1)
	if err != nil || etag2 != `"etag-v2"` {
		t.Fatalf("PushWebDAVBundle with matching ETag failed: etag=%q err=%v", etag2, err)
	}

	// 6. Pull 拉取密文并成功解密还原
	pulled, gotETag, notFound, err := PullWebDAVBundle(context.Background(), cfg, "dav-secret")
	if err != nil || notFound || gotETag != etag2 {
		t.Fatalf("PullWebDAVBundle mismatch: notFound=%v etag=%q err=%v", notFound, gotETag, err)
	}
	opened, err := OpenBundle(pulled, "webdav-bundle-pass")
	if err != nil {
		t.Fatalf("OpenBundle after Pull failed: %v", err)
	}
	if opened.Config == nil || opened.Config.ThemePreset != "tokyo_night" || opened.AppVersion != "v16" {
		t.Fatalf("unexpected opened payload after WebDAV round-trip: %+v", opened)
	}
}

func TestScrubProfileContentSecretsMultiFormat(t *testing.T) {
	// 1. JSON（含嵌套 headers、驼峰/短横线敏感键、通用密钥前缀、PEM 私钥，同时保留 token 配额数值与合法 auth 模式枚举）
	jsonInput := `{
  "model": "claude-sonnet-4-5",
  "max_tokens": 4096,
  "input_tokens": 1000,
  "output_tokens": 2048,
  "context_tokens": 200000,
  "token_limit": 8192,
  "tokens": 512,
  "auth": "oauth",
  "custom_auth": "raw-custom-auth-secret-99",
  "headers": {
    "Authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.json-bearer-secret",
    "x-api-key": "sk-ant-api03-json-anthropic-secret",
    "x-goog-api-key": "AIzaSyJsonGoogleSecretKey12345678",
    "Cookie": "sid=cookie-secret-val",
    "Set-Cookie": "csrftoken=set-cookie-secret",
    "X-Custom": "safe-header-value"
  },
  "token": "plain-token-secret-1",
  "accessToken": "ya29.google-oauth-access-token-secret",
  "refresh_token": "refresh-secret-2",
  "id_token": "id-token-secret-3",
  "client_secret": "client-secret-4",
  "password": "user-password-5",
  "passwd": "user-passwd-6",
  "pwd": "user-pwd-7",
  "proxy_auth": "proxyuser:proxypass-8",
  "credential": "cred-secret-9",
  "private_key": "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSj\n-----END PRIVATE KEY-----",
  "notes": [
    "openai sk-proj-inlineOpenAISecret123",
    "gh ghp_inlineGitHubSecret1234",
    "gho gho_inlineGitHubOAuth1234",
    "pat github_pat_inlinePatSecret1234",
    "xai xai-inlineXaiSecret1234",
    "groq gsk_inlineGroqSecret1234",
    "cursor cr_inlineCursorSecret1234",
    "basic Basic dXNlcjpwYXNzMTIzNA=="
  ]
}`
	scrubbedJSON := scrubProfileContentSecrets(jsonInput)
	for _, leaked := range []string{
		"raw-custom-auth-secret-99",
		"json-bearer-secret",
		"sk-ant-api03-json-anthropic-secret",
		"AIzaSyJsonGoogleSecretKey12345678",
		"cookie-secret-val",
		"set-cookie-secret",
		"plain-token-secret-1",
		"ya29.google-oauth-access-token-secret",
		"refresh-secret-2",
		"id-token-secret-3",
		"client-secret-4",
		"user-password-5",
		"user-passwd-6",
		"user-pwd-7",
		"proxyuser:proxypass-8",
		"cred-secret-9",
		"MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSj",
		"sk-proj-inlineOpenAISecret123",
		"ghp_inlineGitHubSecret1234",
		"gho_inlineGitHubOAuth1234",
		"github_pat_inlinePatSecret1234",
		"xai-inlineXaiSecret1234",
		"gsk_inlineGroqSecret1234",
		"cr_inlineCursorSecret1234",
		"dXNlcjpwYXNzMTIzNA==",
	} {
		if strings.Contains(scrubbedJSON, leaked) {
			t.Fatalf("JSON scrubber leaked secret %q in:\n%s", leaked, scrubbedJSON)
		}
	}
	if strings.Contains(scrubbedJSON, `\u003cREDACTED\u003e`) {
		t.Fatalf("JSON scrubber must not HTML-escape <REDACTED> placeholder:\n%s", scrubbedJSON)
	}
	var parsedJSON map[string]any
	if err := json.Unmarshal([]byte(scrubbedJSON), &parsedJSON); err != nil {
		t.Fatalf("scrubbed JSON is invalid: %v\n%s", err, scrubbedJSON)
	}
	if parsedJSON["model"] != "claude-sonnet-4-5" || parsedJSON["auth"] != "oauth" {
		t.Fatalf("expected non-secret JSON fields preserved: %+v", parsedJSON)
	}
	if parsedJSON["max_tokens"] != float64(4096) || parsedJSON["input_tokens"] != float64(1000) || parsedJSON["token_limit"] != float64(8192) {
		t.Fatalf("expected token count/limit integers preserved: %+v", parsedJSON)
	}
	hdrs := parsedJSON["headers"].(map[string]any)
	if hdrs["Authorization"] != secretRedactedPlaceholder || hdrs["x-api-key"] != secretRedactedPlaceholder || hdrs["X-Custom"] != "safe-header-value" {
		t.Fatalf("unexpected scrubbed headers: %+v", hdrs)
	}

	// 2. JSONC（含注释与尾逗号）
	jsoncInput := "{\n  // comment\n  \"x-api-key\": \"sk-jsonc-secret-98765\",\n  \"max_tokens\": 2048,\n}\n"
	scrubbedJSONC := scrubProfileContentSecrets(jsoncInput)
	if strings.Contains(scrubbedJSONC, "sk-jsonc-secret-98765") || !strings.Contains(scrubbedJSONC, secretRedactedPlaceholder) || !strings.Contains(scrubbedJSONC, "2048") {
		t.Fatalf("unexpected scrubbed JSONC:\n%s", scrubbedJSONC)
	}

	// 3. YAML（保留结构与非敏感配额，脱敏 api_key / authorization / token）
	yamlInput := strings.Join([]string{
		"model: gpt-5.4",
		"max_tokens: 4096",
		"api_key: sk-proj-yaml-secret-key",
		"headers:",
		"  authorization: Bearer yaml-bearer-secret-token",
		"  x-api-key: yaml-header-secret",
		"auth:",
		"  mode: oauth",
		"  token: yaml-nested-token-secret",
		"",
	}, "\n")
	scrubbedYAML := scrubProfileContentSecrets(yamlInput)
	for _, leaked := range []string{"sk-proj-yaml-secret-key", "yaml-bearer-secret-token", "yaml-header-secret", "yaml-nested-token-secret"} {
		if strings.Contains(scrubbedYAML, leaked) {
			t.Fatalf("YAML scrubber leaked %q in:\n%s", leaked, scrubbedYAML)
		}
	}
	for _, keep := range []string{"model: gpt-5.4", "max_tokens: 4096", "mode: oauth", secretRedactedPlaceholder} {
		if !strings.Contains(scrubbedYAML, keep) {
			t.Fatalf("YAML scrubber missing %q in:\n%s", keep, scrubbedYAML)
		}
	}

	// 4. TOML（含引号键与行内密钥）
	tomlInput := strings.Join([]string{
		`model = "gpt-5.4"`,
		`max_tokens = 4096`,
		`api_key = "sk-proj-toml-secret-key"`,
		`authorization = "Bearer toml-bearer-secret"`,
		`x_api_key = 'toml-single-quoted-key'`,
		`proxy_auth = "admin:toml-proxy-pass"`,
		`[headers]`,
		`"x-api-key" = "toml-quoted-header-key"`,
		`"Authorization" = "Basic dG9tbDpzZWNyZXQ="`,
		`note = "inline ghp_tomlInlineToken9999"`,
		"",
	}, "\n")
	scrubbedTOML := scrubProfileContentSecrets(tomlInput)
	for _, leaked := range []string{
		"sk-proj-toml-secret-key",
		"toml-bearer-secret",
		"toml-single-quoted-key",
		"admin:toml-proxy-pass",
		"toml-quoted-header-key",
		"dG9tbDpzZWNyZXQ=",
		"ghp_tomlInlineToken9999",
	} {
		if strings.Contains(scrubbedTOML, leaked) {
			t.Fatalf("TOML scrubber leaked %q in:\n%s", leaked, scrubbedTOML)
		}
	}
	for _, keep := range []string{`model = "gpt-5.4"`, `max_tokens = 4096`, `[headers]`, secretRedactedPlaceholder} {
		if !strings.Contains(scrubbedTOML, keep) {
			t.Fatalf("TOML scrubber missing %q in:\n%s", keep, scrubbedTOML)
		}
	}

	// 5. .env（含 export、未加引号值含 # 号密码与 MAX_TOKENS 保留）
	envInput := strings.Join([]string{
		"MODEL=claude-sonnet-4-5",
		"MAX_TOKENS=4096",
		"OPENAI_API_KEY=sk-proj-env-secret-999",
		"export GITHUB_TOKEN=ghp_envSecretToken1234",
		`AUTHORIZATION="Bearer env-bearer-secret"`,
		"X_GOOG_API_KEY=AIzaSyEnvGoogleKey12345678",
		"DB_PWD=pa#ss-secret-123",
		"",
	}, "\n")
	scrubbedEnv := scrubProfileContentSecrets(envInput)
	for _, leaked := range []string{
		"sk-proj-env-secret-999",
		"ghp_envSecretToken1234",
		"env-bearer-secret",
		"AIzaSyEnvGoogleKey12345678",
		"pa#ss-secret-123",
	} {
		if strings.Contains(scrubbedEnv, leaked) {
			t.Fatalf(".env scrubber leaked %q in:\n%s", leaked, scrubbedEnv)
		}
	}
	for _, keep := range []string{"MODEL=claude-sonnet-4-5", "MAX_TOKENS=4096", "DB_PWD=" + secretRedactedPlaceholder} {
		if !strings.Contains(scrubbedEnv, keep) {
			t.Fatalf(".env scrubber missing %q in:\n%s", keep, scrubbedEnv)
		}
	}

	// 6. 端到端验证 CollectBundleFromLayout(IncludeSecrets=false) 零密钥泄露
	srcRoot := t.TempDir()
	srcLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: srcRoot})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	if err := srcLayout.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	profiles := []registry.ConfigProfile{
		{
			ID:      "prof-multi",
			AgentID: "claude",
			EnvID:   "windows",
			Name:    "MultiFormat",
			Files: []registry.ConfigProfileFile{
				{Role: "settings", RelPath: "a.json", Format: formats.FormatJSON, Exists: true, Content: jsonInput},
				{Role: "yaml_cfg", RelPath: "b.yaml", Format: formats.FormatYAML, Exists: true, Content: yamlInput},
				{Role: "toml_cfg", RelPath: "c.toml", Format: formats.FormatTOML, Exists: true, Content: tomlInput},
				{Role: "env_cfg", RelPath: ".env", Format: formats.FormatEnv, Exists: true, Content: envInput},
			},
		},
	}
	if err := saveConfigProfilesVault(filepath.Join(srcLayout.Root, "profiles", configProfilesVaultName), profiles); err != nil {
		t.Fatalf("saveConfigProfilesVault: %v", err)
	}
	payload, err := CollectBundleFromLayout(srcLayout, appcfg.DefaultConfig(), ExportOptions{IncludeSecrets: false})
	if err != nil {
		t.Fatalf("CollectBundleFromLayout: %v", err)
	}
	rawBundle, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	for _, secret := range []string{
		"json-bearer-secret",
		"sk-ant-api03-json-anthropic-secret",
		"sk-proj-yaml-secret-key",
		"yaml-bearer-secret-token",
		"sk-proj-toml-secret-key",
		"toml-quoted-header-key",
		"sk-proj-env-secret-999",
		"pa#ss-secret-123",
	} {
		if bytes.Contains(rawBundle, []byte(secret)) {
			t.Fatalf("exported IncludeSecrets=false bundle leaked %q", secret)
		}
	}
}

func TestApplySSHHostsPreservesExistingCredentialsWithoutSecrets(t *testing.T) {
	dstRoot := t.TempDir()
	dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
	if err != nil {
		t.Fatalf("ResolveLayout: %v", err)
	}
	if err := dstLayout.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}

	store, err := sshcore.OpenStore(dstLayout.CoreDBPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	// 目标端预置完整含 5 类凭据的已有主机
	origKey := "-----BEGIN OPENSSH PRIVATE KEY-----\ntest-key-body\n-----END OPENSSH PRIVATE KEY-----"
	_, err = store.SaveHost(sshcore.HostProfile{
		ID:         "ssh-prod-1",
		Name:       "prod-old",
		Host:       "10.0.1.10",
		Port:       22,
		User:       "ops",
		AuthType:   sshcore.AuthKeyAndPassword,
		Password:   "orig-ssh-pass",
		KeyContent: origKey,
		Passphrase: "orig-key-passphrase",
		TOTPSecret: "JBSWY3DPEHPK3PXP",
		ProxyType:  sshcore.ProxySOCKS5,
		ProxyHost:  "127.0.0.1",
		ProxyPort:  1080,
		ProxyUser:  "puser",
		ProxyPass:  "orig-proxy-pass",
		Notes:      "old note",
	})
	if err != nil {
		t.Fatalf("SaveHost existing: %v", err)
	}

	// 导入不含凭据的迁移包（同目标主机与代理仅更新主机名与备注，同时新增一台全新主机）
	payloadNoSecrets := BundlePayload{
		SchemaVersion:  CurrentSchemaVersion,
		IncludeSecrets: false,
		SSHHosts: []BundleSSHHost{
			{
				Host: sshcore.HostProfile{
					ID:        "ssh-prod-1",
					Name:      "prod-renamed",
					Host:      "10.0.1.10",
					Port:      22,
					User:      "ops",
					AuthType:  sshcore.AuthKeyAndPassword,
					ProxyType: sshcore.ProxySOCKS5,
					ProxyHost: "127.0.0.1",
					ProxyPort: 1080,
					ProxyUser: "puser",
					Notes:     "updated metadata note",
				},
			},
			{
				Host: sshcore.HostProfile{
					ID:       "ssh-new-2",
					Name:     "brand-new",
					Host:     "10.0.2.20",
					Port:     22,
					User:     "ubuntu",
					AuthType: sshcore.AuthPassword,
				},
			},
		},
	}

	opts := ImportOptions{
		ApplySSHHosts: true,
		SSHStore:      store,
	}
	rep, err := ApplyBundleToLayout(dstLayout, payloadNoSecrets, opts)
	if err != nil {
		t.Fatalf("ApplyBundleToLayout (no secrets) failed: %v", err)
	}
	if rep.SSHHosts != 2 {
		t.Fatalf("expected 2 SSH hosts applied, got %d", rep.SSHHosts)
	}

	hosts, err := store.ListHosts()
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	byID := map[string]sshcore.HostProfile{}
	for _, h := range hosts {
		byID[h.ID] = h
	}

	existing := byID["ssh-prod-1"]
	if existing.Name != "prod-renamed" || existing.Host != "10.0.1.10" || existing.Port != 22 || existing.Notes != "updated metadata note" {
		t.Fatalf("expected metadata updated on existing SSH host, got %+v", existing)
	}
	if existing.Password != "orig-ssh-pass" ||
		existing.KeyContent != origKey ||
		existing.Passphrase != "orig-key-passphrase" ||
		existing.TOTPSecret != "JBSWY3DPEHPK3PXP" ||
		existing.ProxyPass != "orig-proxy-pass" {
		t.Fatalf("existing SSH credentials were wiped or altered: pass=%q key=%q phrase=%q totp=%q proxyPass=%q",
			existing.Password, existing.KeyContent, existing.Passphrase, existing.TOTPSecret, existing.ProxyPass)
	}

	added := byID["ssh-new-2"]
	if added.ID != "ssh-new-2" || added.Password != "" || added.KeyContent != "" || added.Passphrase != "" || added.TOTPSecret != "" || added.ProxyPass != "" {
		t.Fatalf("expected new SSH host without secrets to have empty credentials, got %+v", added)
	}

	// 即便 IncludeSecrets=true 但条目中部分凭据字段为空，在目标未变时应保留目标端已有字段，仅覆盖显式提供的非空新凭据
	payloadPartialSecrets := BundlePayload{
		SchemaVersion:  CurrentSchemaVersion,
		IncludeSecrets: true,
		SSHHosts: []BundleSSHHost{
			{
				Host: sshcore.HostProfile{
					ID:        "ssh-prod-1",
					Name:      "prod-rotated",
					Host:      "10.0.1.10",
					Port:      22,
					User:      "ops",
					AuthType:  sshcore.AuthKeyAndPassword,
					ProxyType: sshcore.ProxySOCKS5,
					ProxyHost: "127.0.0.1",
					ProxyPort: 1080,
					ProxyUser: "puser",
				},
				Password: "rotated-new-pass",
				// 其余凭据字段留空
			},
		},
	}
	if _, err := ApplyBundleToLayout(dstLayout, payloadPartialSecrets, opts); err != nil {
		t.Fatalf("ApplyBundleToLayout (partial secrets) failed: %v", err)
	}
	hostsAfter, err := store.ListHosts()
	if err != nil {
		t.Fatalf("ListHosts after partial: %v", err)
	}
	var updated sshcore.HostProfile
	for _, h := range hostsAfter {
		if h.ID == "ssh-prod-1" {
			updated = h
		}
	}
	if updated.Password != "rotated-new-pass" || updated.KeyContent != origKey || updated.Passphrase != "orig-key-passphrase" ||
		updated.TOTPSecret != "JBSWY3DPEHPK3PXP" || updated.ProxyPass != "orig-proxy-pass" {
		t.Fatalf("expected rotated password + preserved remaining secrets, got pass=%q key=%q phrase=%q totp=%q proxyPass=%q",
			updated.Password, updated.KeyContent, updated.Passphrase, updated.TOTPSecret, updated.ProxyPass)
	}
}

func TestApplyBundleFailClosedOnSnapshotOrReadErrors(t *testing.T) {
	incomingCfg := appcfg.DefaultConfig()
	incomingCfg.ThemePreset = "dracula"

	// Case 1: 快照子目录不可写（普通文件占据 snapshots/syncbundle，绕过 EnsureDirs 直接命中 snapFile）
	t.Run("snapshot_bucket_blocked", func(t *testing.T) {
		dstRoot := t.TempDir()
		dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
		if err != nil {
			t.Fatalf("ResolveLayout: %v", err)
		}
		if err := dstLayout.EnsureDirs(); err != nil {
			t.Fatalf("EnsureDirs: %v", err)
		}
		origCfg := appcfg.DefaultConfig()
		origCfg.ThemePreset = "nord"
		if err := appcfg.SaveAtomic(dstLayout.ConfigFile, origCfg); err != nil {
			t.Fatalf("SaveAtomic orig config: %v", err)
		}
		origBytes, err := os.ReadFile(dstLayout.ConfigFile)
		if err != nil {
			t.Fatalf("read orig config: %v", err)
		}

		// 用普通文件占住 snapshots/syncbundle 触发 CreateSnapshot 失败
		if err := os.WriteFile(filepath.Join(dstLayout.SnapshotsDir, "syncbundle"), []byte("blocker"), 0o600); err != nil {
			t.Fatalf("write snapshot blocker: %v", err)
		}

		payload := BundlePayload{
			SchemaVersion: CurrentSchemaVersion,
			Config:        &incomingCfg,
		}
		if _, err := ApplyBundleToLayout(dstLayout, payload, ImportOptions{ApplyConfig: true}); err == nil {
			t.Fatal("expected ApplyBundleToLayout to fail when snapshot creation fails")
		}
		afterBytes, err := os.ReadFile(dstLayout.ConfigFile)
		if err != nil {
			t.Fatalf("read config after failed apply: %v", err)
		}
		if !bytes.Equal(origBytes, afterBytes) {
			t.Fatalf("original config.toml was overwritten despite snapshot failure")
		}
	})

	// Case 2: SnapshotsDir 本身被普通文件占用
	t.Run("snapshots_dir_blocked", func(t *testing.T) {
		dstRoot := t.TempDir()
		dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
		if err != nil {
			t.Fatalf("ResolveLayout: %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(dstLayout.ConfigFile), 0o755); err != nil {
			t.Fatalf("mkdir config dir: %v", err)
		}
		origCfg := appcfg.DefaultConfig()
		origCfg.ThemePreset = "nord"
		if err := appcfg.SaveAtomic(dstLayout.ConfigFile, origCfg); err != nil {
			t.Fatalf("SaveAtomic orig config: %v", err)
		}
		origBytes, _ := os.ReadFile(dstLayout.ConfigFile)

		if err := os.WriteFile(dstLayout.SnapshotsDir, []byte("blocker"), 0o600); err != nil {
			t.Fatalf("write SnapshotsDir blocker: %v", err)
		}
		payload := BundlePayload{
			SchemaVersion: CurrentSchemaVersion,
			Config:        &incomingCfg,
		}
		if _, err := ApplyBundleToLayout(dstLayout, payload, ImportOptions{ApplyConfig: true}); err == nil {
			t.Fatal("expected ApplyBundleToLayout to fail when SnapshotsDir is blocked by file")
		}
		afterBytes, _ := os.ReadFile(dstLayout.ConfigFile)
		if !bytes.Equal(origBytes, afterBytes) {
			t.Fatalf("original config.toml was overwritten despite SnapshotsDir failure")
		}
	})

	// Case 3: 原 config.toml 语法损坏，绝不能用 DefaultConfig 覆盖
	t.Run("corrupt_config_toml_aborts", func(t *testing.T) {
		dstRoot := t.TempDir()
		dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
		if err != nil {
			t.Fatalf("ResolveLayout: %v", err)
		}
		if err := dstLayout.EnsureDirs(); err != nil {
			t.Fatalf("EnsureDirs: %v", err)
		}
		corruptTOML := []byte("theme_preset = [unterminated_toml\n")
		if err := os.WriteFile(dstLayout.ConfigFile, corruptTOML, 0o600); err != nil {
			t.Fatalf("write corrupt config.toml: %v", err)
		}
		payload := BundlePayload{
			SchemaVersion: CurrentSchemaVersion,
			Config:        &incomingCfg,
		}
		if _, err := ApplyBundleToLayout(dstLayout, payload, ImportOptions{ApplyConfig: true}); err == nil {
			t.Fatal("expected ApplyBundleToLayout to abort on corrupt config.toml")
		}
		afterBytes, err := os.ReadFile(dstLayout.ConfigFile)
		if err != nil {
			t.Fatalf("read corrupt config.toml: %v", err)
		}
		if !bytes.Equal(corruptTOML, afterBytes) {
			t.Fatalf("corrupt config.toml was overwritten: got %q", string(afterBytes))
		}
	})

	// Case 4: 原 config_profiles.vault 与各类 JSON 文件损坏时均必须中止且不覆盖原文件
	t.Run("corrupt_auxiliary_files_abort", func(t *testing.T) {
		dstRoot := t.TempDir()
		dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
		if err != nil {
			t.Fatalf("ResolveLayout: %v", err)
		}
		if err := dstLayout.EnsureDirs(); err != nil {
			t.Fatalf("EnsureDirs: %v", err)
		}
		corruptData := []byte("{not-valid-json-or-vault")

		checkCorrupt := func(name, targetPath string, payload BundlePayload, opts ImportOptions) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				t.Fatalf("%s mkdir: %v", name, err)
			}
			if err := os.WriteFile(targetPath, corruptData, 0o600); err != nil {
				t.Fatalf("%s write corrupt: %v", name, err)
			}
			if _, err := ApplyBundleToLayout(dstLayout, payload, opts); err == nil {
				t.Fatalf("%s: expected ApplyBundleToLayout error on corrupt existing file", name)
			}
			got, err := os.ReadFile(targetPath)
			if err != nil {
				t.Fatalf("%s read back: %v", name, err)
			}
			if !bytes.Equal(got, corruptData) {
				t.Fatalf("%s: corrupt file was overwritten: got %q", name, string(got))
			}
		}

		checkCorrupt("config_profiles", filepath.Join(dstLayout.Root, "profiles", configProfilesVaultName),
			BundlePayload{SchemaVersion: CurrentSchemaVersion, ConfigProfiles: []registry.ConfigProfile{{ID: "p1", Name: "P1"}}},
			ImportOptions{ApplyConfigProfiles: true})
		checkCorrupt("model_pricing", modelPricingPath(dstLayout.Root),
			BundlePayload{SchemaVersion: CurrentSchemaVersion, ModelPricing: map[string]BundleModelPrice{"m1": {Model: "m1", InputPerM: 1}}},
			ImportOptions{ApplyModelPricing: true})
		checkCorrupt("hosts_profiles", sysnet.HostsProfilesPath(dstLayout.Root),
			BundlePayload{SchemaVersion: CurrentSchemaVersion, HostsProfiles: []sysnet.HostsProfile{{ID: "h1", Name: "H1"}}},
			ImportOptions{ApplyHostsProfiles: true})
		checkCorrupt("sftp_bookmarks", sftpBookmarksPath(dstLayout.Root),
			BundlePayload{SchemaVersion: CurrentSchemaVersion, SFTPBookmarks: []BundleSFTPBookmark{{ID: "b1", Path: "/tmp"}}},
			ImportOptions{ApplySFTPBookmarks: true})
		checkCorrupt("command_snippets", commandSnippetsPath(dstLayout.ConfigFile, dstLayout.Root),
			BundlePayload{SchemaVersion: CurrentSchemaVersion, CommandSnippets: []BundleCommandSnippet{{ID: "s1", Title: "S1", Content: "ls"}}},
			ImportOptions{ApplyCommandSnippets: true})
		checkCorrupt("session_annotations", sessionAnnotationsPath(dstLayout.Root),
			BundlePayload{SchemaVersion: CurrentSchemaVersion, SessionAnnotations: map[string]BundleSessionAnnotation{"k1": {Pinned: true}}},
			ImportOptions{ApplySessionAnnotations: true})
	})
}

func TestApplySSHHostsTargetAndProxyChangeClearsCredentials(t *testing.T) {
	const origKey = "-----BEGIN OPENSSH PRIVATE KEY-----\ntarget-guard-key\n-----END OPENSSH PRIVATE KEY-----"
	baseHost := func() sshcore.HostProfile {
		return sshcore.HostProfile{
			ID:         "ssh-target-1",
			Name:       "prod-alpha",
			Protocol:   sshcore.ProtocolSSH,
			Host:       "10.0.1.10",
			Port:       22,
			User:       "ops",
			JumpHostID: "bastion-1",
			AuthType:   sshcore.AuthKeyAndPassword,
			Password:   "orig-host-pass",
			KeyContent: origKey,
			Passphrase: "orig-passphrase",
			TOTPSecret: "JBSWY3DPEHPK3PXP",
			ProxyType:  sshcore.ProxySOCKS5,
			ProxyHost:  "127.0.0.1",
			ProxyPort:  1080,
			ProxyUser:  "puser",
			ProxyPass:  "orig-proxy-pass",
			Notes:      "initial note",
		}
	}

	runCase := func(t *testing.T, includeSecrets bool, mutate func(*sshcore.HostProfile), bundleItem func(*BundleSSHHost)) sshcore.HostProfile {
		t.Helper()
		dstRoot := t.TempDir()
		dstLayout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{DataDir: dstRoot})
		if err != nil {
			t.Fatalf("ResolveLayout: %v", err)
		}
		if err := dstLayout.EnsureDirs(); err != nil {
			t.Fatalf("EnsureDirs: %v", err)
		}
		store, err := sshcore.OpenStore(dstLayout.CoreDBPath)
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		defer store.Close()

		if _, err := store.SaveHost(baseHost()); err != nil {
			t.Fatalf("SaveHost base: %v", err)
		}

		incoming := baseHost()
		incoming.Password = ""
		incoming.KeyContent = ""
		incoming.Passphrase = ""
		incoming.TOTPSecret = ""
		incoming.ProxyPass = ""
		if mutate != nil {
			mutate(&incoming)
		}
		item := BundleSSHHost{Host: incoming}
		if bundleItem != nil {
			bundleItem(&item)
		}
		payload := BundlePayload{
			SchemaVersion:  CurrentSchemaVersion,
			IncludeSecrets: includeSecrets,
			SSHHosts:       []BundleSSHHost{item},
		}
		if _, err := ApplyBundleToLayout(dstLayout, payload, ImportOptions{ApplySSHHosts: true, SSHStore: store}); err != nil {
			t.Fatalf("ApplyBundleToLayout: %v", err)
		}
		hosts, err := store.ListHosts()
		if err != nil || len(hosts) != 1 {
			t.Fatalf("ListHosts: len=%d err=%v", len(hosts), err)
		}
		return hosts[0]
	}

	// 1. 同 ID 同目标仅改 Notes -> 主机凭据与 ProxyPass 均保留
	t.Run("same_target_notes_only_preserves_all_secrets", func(t *testing.T) {
		got := runCase(t, false, func(h *sshcore.HostProfile) {
			h.Notes = "only notes updated"
		}, nil)
		if got.Notes != "only notes updated" ||
			got.Password != "orig-host-pass" ||
			got.KeyContent != origKey ||
			got.Passphrase != "orig-passphrase" ||
			got.TOTPSecret != "JBSWY3DPEHPK3PXP" ||
			got.ProxyPass != "orig-proxy-pass" {
			t.Fatalf("expected all secrets preserved for same target, got %+v", got)
		}
	})

	// 2. 同 ID 但改 Host / Port / User / JumpHostID / Protocol -> 全部主机凭据清空
	hostChangeCases := []struct {
		name   string
		mutate func(*sshcore.HostProfile)
	}{
		{"host_changed", func(h *sshcore.HostProfile) { h.Host = "evil.example.com" }},
		{"port_changed", func(h *sshcore.HostProfile) { h.Port = 2222 }},
		{"user_changed", func(h *sshcore.HostProfile) { h.User = "attacker" }},
		{"jump_host_changed", func(h *sshcore.HostProfile) { h.JumpHostID = "bastion-2" }},
		{"protocol_changed", func(h *sshcore.HostProfile) { h.Protocol = sshcore.ProtocolRDP }},
	}
	for _, tc := range hostChangeCases {
		t.Run(tc.name, func(t *testing.T) {
			got := runCase(t, false, tc.mutate, nil)
			if got.Password != "" || got.KeyContent != "" || got.Passphrase != "" || got.TOTPSecret != "" {
				t.Fatalf("%s must clear all host secrets, got pass=%q key=%q phrase=%q totp=%q",
					tc.name, got.Password, got.KeyContent, got.Passphrase, got.TOTPSecret)
			}
			// 代理目标未变时，ProxyPass 不受主机变更影响
			if got.ProxyPass != "orig-proxy-pass" {
				t.Fatalf("%s unexpectedly cleared unchanged proxy password: %q", tc.name, got.ProxyPass)
			}
		})
	}

	// 3. 同 ID 同主机但改 ProxyHost / ProxyPort / ProxyUser / ProxyType -> 主机凭据保留，ProxyPass 必须清空
	proxyChangeCases := []struct {
		name   string
		mutate func(*sshcore.HostProfile)
	}{
		{"proxy_host_changed", func(h *sshcore.HostProfile) { h.ProxyHost = "proxy.evil.example" }},
		{"proxy_port_changed", func(h *sshcore.HostProfile) { h.ProxyPort = 1081 }},
		{"proxy_user_changed", func(h *sshcore.HostProfile) { h.ProxyUser = "other-user" }},
		{"proxy_type_changed", func(h *sshcore.HostProfile) { h.ProxyType = sshcore.ProxyHTTP }},
		{"proxy_disabled", func(h *sshcore.HostProfile) { h.ProxyType = sshcore.ProxyNone }},
	}
	for _, tc := range proxyChangeCases {
		t.Run(tc.name, func(t *testing.T) {
			got := runCase(t, false, tc.mutate, nil)
			if got.ProxyPass != "" {
				t.Fatalf("%s must clear ProxyPass, got %q", tc.name, got.ProxyPass)
			}
			if got.Password != "orig-host-pass" || got.KeyContent != origKey || got.Passphrase != "orig-passphrase" || got.TOTPSecret != "JBSWY3DPEHPK3PXP" {
				t.Fatalf("%s unexpectedly cleared unchanged host secrets: pass=%q key=%q phrase=%q totp=%q",
					tc.name, got.Password, got.KeyContent, got.Passphrase, got.TOTPSecret)
			}
		})
	}

	// 4. IncludeSecrets=true 且目标主机与代理改变、包内故意留空旧凭据 -> 绝不继承旧密码或旧代理密码
	t.Run("include_secrets_target_changed_empty_fields_not_inherited", func(t *testing.T) {
		got := runCase(t, true, func(h *sshcore.HostProfile) {
			h.Host = "10.99.99.99"
			h.ProxyHost = "10.99.99.1"
		}, func(item *BundleSSHHost) {
			item.Password = ""
			item.KeyContent = ""
			item.Passphrase = ""
			item.TOTPSecret = ""
			item.ProxyPass = ""
		})
		if got.Password != "" || got.KeyContent != "" || got.Passphrase != "" || got.TOTPSecret != "" || got.ProxyPass != "" {
			t.Fatalf("changed target with IncludeSecrets=true must not inherit old secrets, got pass=%q key=%q phrase=%q totp=%q proxyPass=%q",
				got.Password, got.KeyContent, got.Passphrase, got.TOTPSecret, got.ProxyPass)
		}
	})

	// 5. IncludeSecrets=true 且目标主机改变但包内显式提供新密码 -> 仅应用显式新密码，其余留空字段绝不继承旧密钥
	t.Run("include_secrets_target_changed_uses_explicit_new_only", func(t *testing.T) {
		got := runCase(t, true, func(h *sshcore.HostProfile) {
			h.Host = "10.88.88.88"
		}, func(item *BundleSSHHost) {
			item.Password = "brand-new-target-pass"
		})
		if got.Password != "brand-new-target-pass" || got.KeyContent != "" || got.Passphrase != "" || got.TOTPSecret != "" {
			t.Fatalf("expected only explicit new password on changed target, got pass=%q key=%q phrase=%q totp=%q",
				got.Password, got.KeyContent, got.Passphrase, got.TOTPSecret)
		}
	})
}

func TestScrubTOMLInlineTablesAndMultilineSecrets(t *testing.T) {
	// 1. 合法 TOML：内联表 http_headers + 数组表 [[mcp_servers]] + 三引号多行基础串与字面量串
	validTOML := strings.Join([]string{
		`model = "gpt-5.4"`,
		`http_headers = { Authorization = "opaque-secret-header", "x-api-key" = "opaque-x-key", Accept = "application/json" }`,
		`api_key = """`,
		`opaque-multiline-basic-line-1`,
		`opaque-multiline-basic-line-2`,
		`"""`,
		`private_key = '''`,
		`opaque-multiline-literal-line-1`,
		`opaque-multiline-literal-line-2`,
		`'''`,
		``,
		`[[mcp_servers]]`,
		`name = "remote-mcp"`,
		`http_headers = { Authorization = "opaque-mcp-auth-token", "x-api-key" = "opaque-mcp-xkey", Accept = "text/event-stream" }`,
		`refresh_token = """`,
		`opaque-mcp-refresh-line-1`,
		`opaque-mcp-refresh-line-2`,
		`"""`,
		`client_secret = '''`,
		`opaque-mcp-client-secret-1`,
		`opaque-mcp-client-secret-2`,
		`'''`,
		``,
	}, "\n")

	scrubbedValid := scrubProfileContentSecrets(validTOML)
	for _, leaked := range []string{
		"opaque-secret-header",
		"opaque-x-key",
		"opaque-multiline-basic-line-1",
		"opaque-multiline-basic-line-2",
		"opaque-multiline-literal-line-1",
		"opaque-multiline-literal-line-2",
		"opaque-mcp-auth-token",
		"opaque-mcp-xkey",
		"opaque-mcp-refresh-line-1",
		"opaque-mcp-refresh-line-2",
		"opaque-mcp-client-secret-1",
		"opaque-mcp-client-secret-2",
	} {
		if strings.Contains(scrubbedValid, leaked) {
			t.Fatalf("valid TOML scrubber leaked %q in:\n%s", leaked, scrubbedValid)
		}
	}

	// 验证脱敏后的输出仍是合法可解析 TOML，且非敏感字段精确保留、敏感键均为 <REDACTED>
	var parsed map[string]any
	if _, err := toml.Decode(scrubbedValid, &parsed); err != nil {
		t.Fatalf("scrubbed TOML is not valid TOML: %v\n%s", err, scrubbedValid)
	}
	if parsed["model"] != "gpt-5.4" {
		t.Fatalf("expected model preserved, got %v", parsed["model"])
	}
	if parsed["api_key"] != secretRedactedPlaceholder || parsed["private_key"] != secretRedactedPlaceholder {
		t.Fatalf("expected top-level multiline secrets redacted, got api_key=%v private_key=%v", parsed["api_key"], parsed["private_key"])
	}
	topHdrs, ok := parsed["http_headers"].(map[string]any)
	if !ok {
		t.Fatalf("expected http_headers table, got %T", parsed["http_headers"])
	}
	if topHdrs["Authorization"] != secretRedactedPlaceholder || topHdrs["x-api-key"] != secretRedactedPlaceholder || topHdrs["Accept"] != "application/json" {
		t.Fatalf("unexpected scrubbed http_headers: %+v", topHdrs)
	}
	servers, ok := parsed["mcp_servers"].([]map[string]any)
	if !ok || len(servers) != 1 {
		t.Fatalf("expected 1 mcp_servers entry, got %T %+v", parsed["mcp_servers"], parsed["mcp_servers"])
	}
	if servers[0]["name"] != "remote-mcp" || servers[0]["refresh_token"] != secretRedactedPlaceholder || servers[0]["client_secret"] != secretRedactedPlaceholder {
		t.Fatalf("unexpected scrubbed mcp_servers[0]: %+v", servers[0])
	}
	mcpHdrs, ok := servers[0]["http_headers"].(map[string]any)
	if !ok || mcpHdrs["Authorization"] != secretRedactedPlaceholder || mcpHdrs["x-api-key"] != secretRedactedPlaceholder || mcpHdrs["Accept"] != "text/event-stream" {
		t.Fatalf("unexpected scrubbed mcp_servers[0].http_headers: %+v", servers[0]["http_headers"])
	}

	// 2. 语法故意损坏的残缺 TOML 片段：确保兜底路径同样完整脱敏内联表、嵌套内联表与三引号多行串
	brokenTOML := strings.Join([]string{
		`[unclosed_section_header`,
		`http_headers = { Authorization = "opaque-broken-auth", "x-api-key" = 'opaque-broken-xkey', Accept = "application/json", nested = { client_secret = "opaque-broken-nested" } }`,
		`api_key = """`,
		`broken-multiline-basic-1`,
		`broken-multiline-basic-2`,
		`"""`,
		`refresh_token = '''`,
		`broken-multiline-literal-1`,
		`broken-multiline-literal-2`,
		`'''`,
		`password = """`,
		`broken-unclosed-multiline-secret`,
		``,
	}, "\n")

	scrubbedBroken := scrubProfileContentSecrets(brokenTOML)
	for _, leaked := range []string{
		"opaque-broken-auth",
		"opaque-broken-xkey",
		"opaque-broken-nested",
		"broken-multiline-basic-1",
		"broken-multiline-basic-2",
		"broken-multiline-literal-1",
		"broken-multiline-literal-2",
		"broken-unclosed-multiline-secret",
	} {
		if strings.Contains(scrubbedBroken, leaked) {
			t.Fatalf("broken TOML fallback scrubber leaked %q in:\n%s", leaked, scrubbedBroken)
		}
	}
	if !strings.Contains(scrubbedBroken, `Accept = "application/json"`) {
		t.Fatalf("expected non-sensitive Accept header preserved in broken TOML fallback:\n%s", scrubbedBroken)
	}
}
