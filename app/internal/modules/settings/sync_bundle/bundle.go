package syncbundle

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

const (
	// BundleMagic 标识 AgentDeck 加密配置迁移包 v1 规范信封魔数
	BundleMagic = "AGDK_BUNDLE_V1"
	// CurrentSchemaVersion 当前明文载荷架构版本
	CurrentSchemaVersion = 1
	// DefaultPBKDF2Iterations 默认 PBKDF2-SHA256 迭代轮数（OWASP 推荐 210,000）
	DefaultPBKDF2Iterations = 210000
	// MinPassphraseLen 强制最低加密口令长度，防止过弱密码
	MinPassphraseLen = 6
	// BundleFileExtension 加密迁移包默认扩展名
	BundleFileExtension = ".agentdeck_bundle"

	bundleSaltBytes          = 16
	bundleNonceBytes         = 12
	bundleKeyBytes           = 32
	minPBKDF2Iterations      = 10000
	maxPBKDF2Iterations      = 2000000
	maxDecompressedBodyBytes = 64 << 20
	configProfilesVaultName  = "config_profiles.vault"
	configProfilesDomain     = "agent_deck.config_profiles.v1"
)

// EncryptedEnvelope 描述落盘及 WebDAV 传输的 AES-256-GCM 密文信封
type EncryptedEnvelope struct {
	Magic      string `json:"magic"`
	Salt       string `json:"salt"`
	Iterations int    `json:"iterations"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// BundleSSHHost 封装可跨机迁移的 SSH 主机档案；仅 IncludeSecrets 为 true 时携带凭据字段
type BundleSSHHost struct {
	Host       sshcore.HostProfile `json:"host"`
	Password   string              `json:"password,omitempty"`
	KeyContent string              `json:"keyContent,omitempty"`
	Passphrase string              `json:"passphrase,omitempty"`
	TOTPSecret string              `json:"totpSecret,omitempty"`
	ProxyPass  string              `json:"proxyPass,omitempty"`
}

// BundleSFTPBookmark 与 <dataDir>/config/sftp_bookmarks.json 字段完全对齐的目录书签条目
type BundleSFTPBookmark struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SourceType string `json:"sourceType"`
	HostID     string `json:"hostId,omitempty"`
	Path       string `json:"path"`
	CreatedAt  int64  `json:"createdAt"`
}

// BundleSessionAnnotation 与 <dataDir>/config/session_annotations.json 对齐的会话收藏与标签
type BundleSessionAnnotation struct {
	Pinned    bool     `json:"pinned,omitempty"`
	Note      string   `json:"note,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	UpdatedAt int64    `json:"updatedAt,omitempty"`
}

// BundleModelPrice 与 <dataDir>/config/model_pricing.json 字段完全对齐的自定义模型单价条目
type BundleModelPrice struct {
	Model          string  `json:"model"`
	DisplayName    string  `json:"displayName,omitempty"`
	Provider       string  `json:"provider,omitempty"`
	InputPerM      float64 `json:"inputPerM"`
	OutputPerM     float64 `json:"outputPerM"`
	CacheReadPerM  float64 `json:"cacheReadPerM"`
	CacheWritePerM float64 `json:"cacheWritePerM"`
	ReasoningPerM  float64 `json:"reasoningPerM"`
	Estimated      bool    `json:"estimated,omitempty"`
	Custom         bool    `json:"custom,omitempty"`
}

// BundleCommandSnippet 与 <dataDir>/config/command_snippets.json 字段完全对齐的个人命令模板条目
type BundleCommandSnippet struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	AgentID    string `json:"agentId,omitempty"`
	Kind       string `json:"kind"`
	Group      string `json:"group,omitempty"`
	Pinned     bool   `json:"pinned,omitempty"`
	UsageCount int    `json:"usageCount,omitempty"`
	Builtin    bool   `json:"builtin,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
}

// BundlePayload 描述加密信封内经 Gzip 压缩的完整可移植配置载荷
type BundlePayload struct {
	SchemaVersion      int                                `json:"schemaVersion"`
	AppVersion         string                             `json:"appVersion,omitempty"`
	CreatedAt          time.Time                          `json:"createdAt"`
	MachineHint        string                             `json:"machineHint,omitempty"`
	IncludeSecrets     bool                               `json:"includeSecrets"`
	Config             *appcfg.Config                     `json:"config,omitempty"`
	ConfigProfiles     []registry.ConfigProfile           `json:"configProfiles,omitempty"`
	SSHHosts           []BundleSSHHost                    `json:"sshHosts,omitempty"`
	ModelPricing       map[string]BundleModelPrice        `json:"modelPricing,omitempty"`
	HostsProfiles      []sysnet.HostsProfile              `json:"hostsProfiles,omitempty"`
	SFTPBookmarks      []BundleSFTPBookmark               `json:"sftpBookmarks,omitempty"`
	CommandSnippets    []BundleCommandSnippet             `json:"commandSnippets,omitempty"`
	SessionAnnotations map[string]BundleSessionAnnotation `json:"sessionAnnotations,omitempty"`
	Extensions         map[string]any                     `json:"extensions,omitempty"`
}

// ExportOptions 控制从数据目录采集迁移包时的脱敏与元信息选项
type ExportOptions struct {
	IncludeSecrets bool
	AppVersion     string
	MachineHint    string
	SSHStore       *sshcore.Store
}

// ImportOptions 控制应用迁移包时允许合入的分类集合
type ImportOptions struct {
	ApplyConfig             bool
	ApplyConfigProfiles     bool
	ApplySSHHosts           bool
	ApplyModelPricing       bool
	ApplyHostsProfiles      bool
	ApplySFTPBookmarks      bool
	ApplyCommandSnippets    bool
	ApplySessionAnnotations bool
	MaxSnapshots            int
	SSHStore                *sshcore.Store
}

// DefaultImportOptions 返回默认勾选全部可迁移分类的导入选项
func DefaultImportOptions() ImportOptions {
	return ImportOptions{
		ApplyConfig:             true,
		ApplyConfigProfiles:     true,
		ApplySSHHosts:           true,
		ApplyModelPricing:       true,
		ApplyHostsProfiles:      true,
		ApplySFTPBookmarks:      true,
		ApplyCommandSnippets:    true,
		ApplySessionAnnotations: true,
		MaxSnapshots:            30,
	}
}

// HasAnyCategory 返回是否至少勾选了一个导入分类
func (o ImportOptions) HasAnyCategory() bool {
	return o.ApplyConfig ||
		o.ApplyConfigProfiles ||
		o.ApplySSHHosts ||
		o.ApplyModelPricing ||
		o.ApplyHostsProfiles ||
		o.ApplySFTPBookmarks ||
		o.ApplyCommandSnippets ||
		o.ApplySessionAnnotations
}

// BundleSummary 提供导入前二次确认用的各维度条目统计摘要
type BundleSummary struct {
	SchemaVersion          int       `json:"schemaVersion"`
	AppVersion             string    `json:"appVersion"`
	CreatedAt              time.Time `json:"createdAt"`
	MachineHint            string    `json:"machineHint"`
	IncludeSecrets         bool      `json:"includeSecrets"`
	HasConfig              bool      `json:"hasConfig"`
	GatewayUpstreamCount   int       `json:"gatewayUpstreamCount"`
	MCPServerCount         int       `json:"mcpServerCount"`
	CustomConfigCount      int       `json:"customConfigCount"`
	ProviderProfileCount   int       `json:"providerProfileCount"`
	ConfigProfileCount     int       `json:"configProfileCount"`
	SSHHostCount           int       `json:"sshHostCount"`
	ModelPricingCount      int       `json:"modelPricingCount"`
	HostsProfileCount      int       `json:"hostsProfileCount"`
	SFTPBookmarkCount      int       `json:"sftpBookmarkCount"`
	CommandSnippetCount    int       `json:"commandSnippetCount"`
	SessionAnnotationCount int       `json:"sessionAnnotationCount"`
}

// ApplyReport 记录一次迁移包原子合入后的快照路径与各分类写入条数
type ApplyReport struct {
	ConfigSnapshotPath string   `json:"configSnapshotPath,omitempty"`
	ConfigApplied      bool     `json:"configApplied"`
	ConfigProfiles     int      `json:"configProfiles"`
	SSHHosts           int      `json:"sshHosts"`
	ModelPricing       int      `json:"modelPricing"`
	HostsProfiles      int      `json:"hostsProfiles"`
	SFTPBookmarks      int      `json:"sftpBookmarks"`
	CommandSnippets    int      `json:"commandSnippets"`
	SessionAnnotations int      `json:"sessionAnnotations"`
	Warnings           []string `json:"warnings,omitempty"`
}

type configProfilesDisk struct {
	Version  int                      `json:"version"`
	Profiles []registry.ConfigProfile `json:"profiles"`
}

// SealBundle 按 JSON -> Gzip -> PBKDF2-SHA256 (210,000) -> AES-256-GCM 封装加密迁移包
func SealBundle(payload BundlePayload, passphrase string) ([]byte, error) {
	if len([]rune(passphrase)) < MinPassphraseLen {
		return nil, i18n.NewError(
			"t_sync_err_passphrase_short",
			"Passphrase must be at least {min} characters",
			i18n.Args{"min": MinPassphraseLen},
			nil,
		)
	}
	if payload.SchemaVersion <= 0 {
		payload.SchemaVersion = CurrentSchemaVersion
	}
	if payload.CreatedAt.IsZero() {
		payload.CreatedAt = time.Now().UTC()
	}

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal bundle payload: %w", err)
	}

	var gzBuf bytes.Buffer
	gzw, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, fmt.Errorf("init gzip writer: %w", err)
	}
	if _, err := gzw.Write(rawJSON); err != nil {
		_ = gzw.Close()
		return nil, fmt.Errorf("gzip bundle payload: %w", err)
	}
	if err := gzw.Close(); err != nil {
		return nil, fmt.Errorf("close gzip writer: %w", err)
	}

	salt := make([]byte, bundleSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	nonce := make([]byte, bundleNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, DefaultPBKDF2Iterations, bundleKeyBytes)
	if err != nil {
		return nil, fmt.Errorf("derive bundle key: %w", err)
	}
	defer zeroBytes(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init aes-gcm: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, gzBuf.Bytes(), []byte(BundleMagic))

	env := EncryptedEnvelope{
		Magic:      BundleMagic,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Iterations: DefaultPBKDF2Iterations,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal encrypted envelope: %w", err)
	}
	return append(out, '\n'), nil
}

// OpenBundle 严格校验信封 Magic 与 AES-256-GCM 认证标签并解密解压载荷
func OpenBundle(blob []byte, passphrase string) (BundlePayload, error) {
	if len(bytes.TrimSpace(blob)) == 0 {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_empty", "Bundle file is empty", nil, nil)
	}
	if passphrase == "" {
		return BundlePayload{}, i18n.NewError(
			"t_sync_err_passphrase_short",
			"Passphrase must be at least {min} characters",
			i18n.Args{"min": MinPassphraseLen},
			nil,
		)
	}

	var env EncryptedEnvelope
	if err := json.Unmarshal(blob, &env); err != nil {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_format", "Invalid migration bundle format", nil, err)
	}
	if env.Magic != BundleMagic {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_magic", "Unrecognized migration bundle header", nil, nil)
	}
	if env.Iterations < minPBKDF2Iterations || env.Iterations > maxPBKDF2Iterations {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_format", "Invalid PBKDF2 iteration count", nil, nil)
	}

	salt, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Salt))
	if err != nil || len(salt) != bundleSaltBytes {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_format", "Invalid bundle salt", nil, err)
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Nonce))
	if err != nil || len(nonce) != bundleNonceBytes {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_format", "Invalid bundle nonce", nil, err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Ciphertext))
	if err != nil || len(ciphertext) < 16 {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_format", "Invalid bundle ciphertext", nil, err)
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, env.Iterations, bundleKeyBytes)
	if err != nil {
		return BundlePayload{}, fmt.Errorf("derive bundle key: %w", err)
	}
	defer zeroBytes(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return BundlePayload{}, fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return BundlePayload{}, fmt.Errorf("init aes-gcm: %w", err)
	}
	gzData, err := gcm.Open(nil, nonce, ciphertext, []byte(BundleMagic))
	if err != nil {
		return BundlePayload{}, i18n.NewError("t_sync_err_decrypt_failed", "Wrong passphrase or tampered bundle ciphertext", nil, err)
	}

	gzr, err := gzip.NewReader(bytes.NewReader(gzData))
	if err != nil {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_corrupt", "Failed to decompress migration bundle", nil, err)
	}
	defer gzr.Close()

	plain, err := io.ReadAll(io.LimitReader(gzr, maxDecompressedBodyBytes+1))
	if err != nil {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_corrupt", "Failed to read decompressed bundle", nil, err)
	}
	if int64(len(plain)) > maxDecompressedBodyBytes {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_too_large", "Decompressed bundle exceeds size limit", nil, nil)
	}

	var payload BundlePayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return BundlePayload{}, i18n.NewError("t_sync_err_bundle_corrupt", "Failed to parse migration bundle payload", nil, err)
	}
	if payload.SchemaVersion <= 0 || payload.SchemaVersion > CurrentSchemaVersion {
		return BundlePayload{}, i18n.NewError(
			"t_sync_err_schema_unsupported",
			"Unsupported bundle schema version: {ver}",
			i18n.Args{"ver": payload.SchemaVersion},
			nil,
		)
	}
	return payload, nil
}

// InspectBundle 解密迁移包并汇总各维度条目数量，供导入前二次确认展示
func InspectBundle(blob []byte, passphrase string) (BundleSummary, error) {
	payload, err := OpenBundle(blob, passphrase)
	if err != nil {
		return BundleSummary{}, err
	}
	return SummarizePayload(payload), nil
}

// SummarizePayload 从已解密载荷提取结构化计数摘要
func SummarizePayload(payload BundlePayload) BundleSummary {
	s := BundleSummary{
		SchemaVersion:          payload.SchemaVersion,
		AppVersion:             payload.AppVersion,
		CreatedAt:              payload.CreatedAt,
		MachineHint:            payload.MachineHint,
		IncludeSecrets:         payload.IncludeSecrets,
		HasConfig:              payload.Config != nil,
		ConfigProfileCount:     len(payload.ConfigProfiles),
		SSHHostCount:           len(payload.SSHHosts),
		ModelPricingCount:      len(payload.ModelPricing),
		HostsProfileCount:      len(payload.HostsProfiles),
		SFTPBookmarkCount:      len(payload.SFTPBookmarks),
		CommandSnippetCount:    len(payload.CommandSnippets),
		SessionAnnotationCount: len(payload.SessionAnnotations),
	}
	if payload.Config != nil {
		s.GatewayUpstreamCount = len(payload.Config.Gateway.Upstreams)
		s.MCPServerCount = len(payload.Config.MCPServers)
		s.CustomConfigCount = len(payload.Config.CustomConfigs)
		s.ProviderProfileCount = len(payload.Config.Profiles)
	}
	return s
}

// CollectBundleFromLayout 从指定数据目录布局与当前配置采集完整可移植迁移载荷
func CollectBundleFromLayout(layout appcfg.DataLayout, cfg appcfg.Config, opts ExportOptions) (BundlePayload, error) {
	hint := strings.TrimSpace(opts.MachineHint)
	if hint == "" {
		if h, err := os.Hostname(); err == nil {
			hint = strings.TrimSpace(h)
		}
	}

	sanitizedCfg := sanitizeConfigForBundle(cfg, opts.IncludeSecrets)
	payload := BundlePayload{
		SchemaVersion:  CurrentSchemaVersion,
		AppVersion:     strings.TrimSpace(opts.AppVersion),
		CreatedAt:      time.Now().UTC(),
		MachineHint:    hint,
		IncludeSecrets: opts.IncludeSecrets,
		Config:         &sanitizedCfg,
	}

	root := strings.TrimSpace(layout.Root)
	if root == "" && strings.TrimSpace(layout.ConfigFile) != "" {
		root = filepath.Dir(filepath.Dir(layout.ConfigFile))
	}

	// 1. 配置文件方案（来自 registry.ListConfigProfiles）
	if root != "" {
		if profiles, err := registry.ListConfigProfiles(root); err == nil && len(profiles) > 0 {
			payload.ConfigProfiles = sanitizeConfigProfilesForBundle(profiles, opts.IncludeSecrets)
		}
	}

	// 2. SSH 主机清单（复用已有 Store 或按需打开 CoreDB）
	if hosts, err := collectSSHHosts(layout.CoreDBPath, opts.SSHStore, opts.IncludeSecrets); err == nil && len(hosts) > 0 {
		payload.SSHHosts = hosts
	}

	// 3. 模型自定义单价（<dataDir>/config/model_pricing.json）
	if root != "" {
		pricingPath := modelPricingPath(root)
		if fileExists(pricingPath) {
			if pricing, err := loadModelPricingFile(pricingPath); err == nil && len(pricing) > 0 {
				payload.ModelPricing = pricing
			}
		}
	}

	// 4. Hosts 方案（<dataDir>/config/hosts_profiles.json）
	if root != "" {
		if fileExists(sysnet.HostsProfilesPath(root)) {
			if st, err := sysnet.LoadHostsProfiles(root); err == nil && len(st.Profiles) > 0 {
				payload.HostsProfiles = st.Profiles
			}
		}
	}

	// 5. SFTP 目录书签（<dataDir>/config/sftp_bookmarks.json）
	if root != "" {
		if bms, err := loadSFTPBookmarksFile(sftpBookmarksPath(root)); err == nil && len(bms) > 0 {
			payload.SFTPBookmarks = bms
		}
	}

	// 6. 个人命令模板（command_snippets.json）
	snipPath := commandSnippetsPath(layout.ConfigFile, root)
	if fileExists(snipPath) {
		if snips, err := loadCommandSnippetsFile(snipPath); err == nil && len(snips) > 0 {
			payload.CommandSnippets = snips
		}
	}

	// 7. 会话收藏与标签（<dataDir>/config/session_annotations.json）
	if root != "" {
		if annots, err := loadSessionAnnotationsFile(sessionAnnotationsPath(root)); err == nil && len(annots) > 0 {
			payload.SessionAnnotations = annots
		}
	}

	// 8. 域模块注册的扩展迁移贡献者
	if root != "" {
		for _, contrib := range model.BundleContributors() {
			if data, err := contrib.Export(root); err == nil && data != nil {
				if payload.Extensions == nil {
					payload.Extensions = make(map[string]any)
				}
				payload.Extensions[contrib.ID()] = data
			}
		}
	}

	return payload, nil
}

// ApplyBundleToLayout 在写入前先为现有配置留存快照备份，再按勾选分类原子合入目标数据目录
func ApplyBundleToLayout(layout appcfg.DataLayout, payload BundlePayload, opts ImportOptions) (ApplyReport, error) {
	if payload.SchemaVersion <= 0 || payload.SchemaVersion > CurrentSchemaVersion {
		return ApplyReport{}, i18n.NewError(
			"t_sync_err_schema_unsupported",
			"Unsupported bundle schema version: {ver}",
			i18n.Args{"ver": payload.SchemaVersion},
			nil,
		)
	}
	if !opts.HasAnyCategory() {
		sshStore := opts.SSHStore
		maxSnaps := opts.MaxSnapshots
		opts = DefaultImportOptions()
		opts.SSHStore = sshStore
		if maxSnaps > 0 {
			opts.MaxSnapshots = maxSnaps
		}
	}
	maxSnaps := opts.MaxSnapshots
	if maxSnaps <= 0 {
		maxSnaps = 30
	}

	if err := layout.EnsureDirs(); err != nil {
		return ApplyReport{}, fmt.Errorf("ensure data layout dirs: %w", err)
	}

	var report ApplyReport
	root := strings.TrimSpace(layout.Root)
	snapDir := layout.SnapshotsDir
	snapFile := func(targetPath string) (string, error) {
		trimmed := strings.TrimSpace(targetPath)
		if trimmed == "" {
			return "", nil
		}
		st, statErr := os.Stat(trimmed)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return "", nil
			}
			return "", fmt.Errorf("stat %s before snapshot: %w", filepath.Base(trimmed), statErr)
		}
		if st.IsDir() {
			return "", fmt.Errorf("target path %s is a directory", filepath.Base(trimmed))
		}
		meta, err := appcfg.CreateSnapshot(snapDir, "syncbundle", trimmed, maxSnaps)
		if err != nil {
			return "", fmt.Errorf("snapshot %s before overwrite: %w", filepath.Base(trimmed), err)
		}
		return meta.SnapPath, nil
	}

	// 1. 主配置（config.toml）
	if opts.ApplyConfig && payload.Config != nil && strings.TrimSpace(layout.ConfigFile) != "" {
		snapPath, err := snapFile(layout.ConfigFile)
		if err != nil {
			return report, fmt.Errorf("apply config.toml: %w", err)
		}
		report.ConfigSnapshotPath = snapPath
		curRes, loadErr := appcfg.Load(layout.ConfigFile)
		if loadErr != nil {
			return report, fmt.Errorf("load existing config.toml before apply: %w", loadErr)
		}
		curCfg := curRes.Config
		mergedCfg := mergePortableConfig(curCfg, *payload.Config, payload.IncludeSecrets)
		if err := appcfg.SaveAtomic(layout.ConfigFile, mergedCfg); err != nil {
			return report, fmt.Errorf("apply config.toml: %w", err)
		}
		report.ConfigApplied = true
	}

	// 2. 配置文件方案（<dataDir>/profiles/config_profiles.vault）
	if opts.ApplyConfigProfiles && len(payload.ConfigProfiles) > 0 && root != "" {
		vaultPath := filepath.Join(root, "profiles", configProfilesVaultName)
		if _, err := snapFile(vaultPath); err != nil {
			return report, fmt.Errorf("apply config profiles: %w", err)
		}
		existing, err := registry.ListConfigProfiles(root)
		if err != nil {
			return report, fmt.Errorf("read existing config profiles before apply: %w", err)
		}
		merged := mergeConfigProfiles(existing, payload.ConfigProfiles)
		if err := saveConfigProfilesVault(vaultPath, merged); err != nil {
			return report, fmt.Errorf("apply config profiles: %w", err)
		}
		report.ConfigProfiles = len(payload.ConfigProfiles)
	}

	// 3. SSH 主机清单（CoreDB）
	if opts.ApplySSHHosts && len(payload.SSHHosts) > 0 {
		applied, err := applySSHHosts(layout.CoreDBPath, opts.SSHStore, payload.SSHHosts, payload.IncludeSecrets)
		if err != nil {
			return report, fmt.Errorf("apply ssh hosts: %w", err)
		}
		report.SSHHosts = applied
	}

	// 4. 模型自定义单价（<dataDir>/config/model_pricing.json）
	if opts.ApplyModelPricing && len(payload.ModelPricing) > 0 && root != "" {
		pricingPath := modelPricingPath(root)
		if _, err := snapFile(pricingPath); err != nil {
			return report, fmt.Errorf("apply model pricing: %w", err)
		}
		merged, err := loadModelPricingFile(pricingPath)
		if err != nil {
			return report, fmt.Errorf("read existing model pricing before apply: %w", err)
		}
		if merged == nil {
			merged = map[string]BundleModelPrice{}
		}
		for k, v := range payload.ModelPricing {
			merged[k] = v
		}
		if err := saveModelPricingFile(pricingPath, merged); err != nil {
			return report, fmt.Errorf("apply model pricing: %w", err)
		}
		report.ModelPricing = len(payload.ModelPricing)
	}

	// 5. Hosts 方案（<dataDir>/config/hosts_profiles.json）
	if opts.ApplyHostsProfiles && len(payload.HostsProfiles) > 0 && root != "" {
		hostsPath := sysnet.HostsProfilesPath(root)
		if _, err := snapFile(hostsPath); err != nil {
			return report, fmt.Errorf("apply hosts profiles: %w", err)
		}
		var existing []sysnet.HostsProfile
		if fileExists(hostsPath) {
			st, err := sysnet.LoadHostsProfiles(root)
			if err != nil {
				return report, fmt.Errorf("read existing hosts profiles before apply: %w", err)
			}
			existing = st.Profiles
		}
		merged := mergeHostsProfiles(existing, payload.HostsProfiles)
		if err := sysnet.SaveHostsProfiles(root, sysnet.HostsProfilesStore{
			Version:   1,
			UpdatedAt: time.Now().UTC(),
			Profiles:  merged,
		}); err != nil {
			return report, fmt.Errorf("apply hosts profiles: %w", err)
		}
		report.HostsProfiles = len(payload.HostsProfiles)
	}

	// 6. SFTP 目录书签（<dataDir>/config/sftp_bookmarks.json）
	if opts.ApplySFTPBookmarks && len(payload.SFTPBookmarks) > 0 && root != "" {
		bmPath := sftpBookmarksPath(root)
		if _, err := snapFile(bmPath); err != nil {
			return report, fmt.Errorf("apply sftp bookmarks: %w", err)
		}
		existing, err := loadSFTPBookmarksFile(bmPath)
		if err != nil {
			return report, fmt.Errorf("read existing sftp bookmarks before apply: %w", err)
		}
		merged := mergeSFTPBookmarks(existing, payload.SFTPBookmarks)
		if err := saveSFTPBookmarksFile(bmPath, merged); err != nil {
			return report, fmt.Errorf("apply sftp bookmarks: %w", err)
		}
		report.SFTPBookmarks = len(payload.SFTPBookmarks)
	}

	// 7. 个人命令模板（command_snippets.json）
	if opts.ApplyCommandSnippets && len(payload.CommandSnippets) > 0 {
		snipPath := commandSnippetsPath(layout.ConfigFile, root)
		if _, err := snapFile(snipPath); err != nil {
			return report, fmt.Errorf("apply command snippets: %w", err)
		}
		existing, err := loadCommandSnippetsFile(snipPath)
		if err != nil {
			return report, fmt.Errorf("read existing command snippets before apply: %w", err)
		}
		merged := mergeCommandSnippets(existing, payload.CommandSnippets)
		if err := saveCommandSnippetsFile(snipPath, merged); err != nil {
			return report, fmt.Errorf("apply command snippets: %w", err)
		}
		report.CommandSnippets = len(payload.CommandSnippets)
	}

	// 8. 会话收藏与标签（<dataDir>/config/session_annotations.json）
	if opts.ApplySessionAnnotations && len(payload.SessionAnnotations) > 0 && root != "" {
		annPath := sessionAnnotationsPath(root)
		if _, err := snapFile(annPath); err != nil {
			return report, fmt.Errorf("apply session annotations: %w", err)
		}
		existing, err := loadSessionAnnotationsFile(annPath)
		if err != nil {
			return report, fmt.Errorf("read existing session annotations before apply: %w", err)
		}
		if existing == nil {
			existing = map[string]BundleSessionAnnotation{}
		}
		for k, inc := range payload.SessionAnnotations {
			cur, ok := existing[k]
			if !ok || inc.UpdatedAt == 0 || inc.UpdatedAt >= cur.UpdatedAt {
				existing[k] = inc
			}
		}
		if err := saveSessionAnnotationsFile(annPath, existing); err != nil {
			return report, fmt.Errorf("apply session annotations: %w", err)
		}
		report.SessionAnnotations = len(payload.SessionAnnotations)
	}

	// 9. 域模块注册的扩展迁移贡献者
	if len(payload.Extensions) > 0 && root != "" {
		for _, contrib := range model.BundleContributors() {
			if ext, ok := payload.Extensions[contrib.ID()]; ok {
				if err := contrib.Import(root, ext); err != nil {
					report.Warnings = append(report.Warnings, fmt.Sprintf("apply extension %s: %v", contrib.ID(), err))
				}
			}
		}
	}

	return report, nil
}

// --- 配置深拷贝、路径剥离、脱敏与合入辅助 ---

func sanitizeConfigForBundle(src appcfg.Config, includeSecrets bool) appcfg.Config {
	cfg := cloneConfig(src)

	// 剥离本机路径与单机窗口位置坐标
	cfg.AgentPathOverrides = nil
	cfg.EnvScanDirs = nil
	cfg.EnvProjectDirs = nil
	cfg.SSH.LogDir = ""
	cfg.SSH.SharedSessionsPath = ""
	cfg.SSH.SFTPExternalEditor = ""
	cfg.LastWindowWidth = 0
	cfg.LastWindowHeight = 0
	cfg.LastWindowX = 0
	cfg.LastWindowY = 0
	cfg.HasLastWindowPos = false
	cfg.LastWindowMaximized = false

	// 处理 MCP Env / Headers：含凭据时解除本机 DPAPI 绑定以便跨机解密，不含凭据时清空敏感值
	for i := range cfg.MCPServers {
		cfg.MCPServers[i].Env = sanitizeMCPMapForExport(cfg.MCPServers[i].Env, includeSecrets)
		cfg.MCPServers[i].Headers = sanitizeMCPMapForExport(cfg.MCPServers[i].Headers, includeSecrets)
	}

	if !includeSecrets {
		cfg.Gateway.AuthToken = ""
		for i := range cfg.Gateway.Upstreams {
			cfg.Gateway.Upstreams[i].APIKey = ""
			cfg.Gateway.Upstreams[i].ExtraHeaders = scrubSensitiveStringMap(cfg.Gateway.Upstreams[i].ExtraHeaders)
		}
		for k, b := range cfg.Gateway.DirectBackups {
			b.APIKey = ""
			cfg.Gateway.DirectBackups[k] = b
		}
		for i := range cfg.Profiles {
			cfg.Profiles[i].APIKey = ""
			cfg.Profiles[i].Env = scrubSensitiveStringMap(cfg.Profiles[i].Env)
		}
		cfg.Telemetry.UploadToken = ""
	}
	return cfg
}

func mergePortableConfig(dst appcfg.Config, imported appcfg.Config, includeSecrets bool) appcfg.Config {
	out := cloneConfig(imported)

	// 保留目标本机的绝对路径覆盖与上次窗口位置，避免跨机覆盖失效路径
	out.AgentPathOverrides = cloneStringMap(dst.AgentPathOverrides)
	out.EnvScanDirs = append([]string(nil), dst.EnvScanDirs...)
	out.EnvProjectDirs = append([]string(nil), dst.EnvProjectDirs...)
	out.LastWindowWidth = dst.LastWindowWidth
	out.LastWindowHeight = dst.LastWindowHeight
	out.LastWindowX = dst.LastWindowX
	out.LastWindowY = dst.LastWindowY
	out.HasLastWindowPos = dst.HasLastWindowPos
	out.LastWindowMaximized = dst.LastWindowMaximized
	out.SSH.LogDir = dst.SSH.LogDir
	out.SSH.SharedSessionsPath = dst.SSH.SharedSessionsPath
	out.SSH.SFTPExternalEditor = dst.SSH.SFTPExternalEditor

	// 若迁移包未包含凭据，仅在同 ID 且同 BaseURL 未变更时保留本机已有凭据，绝不把旧凭据套用到新上游
	if !includeSecrets {
		if strings.TrimSpace(out.Gateway.AuthToken) == "" {
			out.Gateway.AuthToken = dst.Gateway.AuthToken
		}
		if strings.TrimSpace(out.Telemetry.UploadToken) == "" &&
			strings.EqualFold(strings.TrimSpace(out.Telemetry.UploadEndpoint), strings.TrimSpace(dst.Telemetry.UploadEndpoint)) {
			out.Telemetry.UploadToken = dst.Telemetry.UploadToken
		}
		existingUpstreams := make(map[string]appcfg.GatewayUpstream, len(dst.Gateway.Upstreams))
		for _, u := range dst.Gateway.Upstreams {
			existingUpstreams[u.ID] = u
		}
		for i := range out.Gateway.Upstreams {
			if strings.TrimSpace(out.Gateway.Upstreams[i].APIKey) == "" {
				if prev, ok := existingUpstreams[out.Gateway.Upstreams[i].ID]; ok &&
					strings.EqualFold(strings.TrimSpace(prev.BaseURL), strings.TrimSpace(out.Gateway.Upstreams[i].BaseURL)) {
					out.Gateway.Upstreams[i].APIKey = prev.APIKey
				}
			}
		}
	}

	// 将导入的 MCP 敏感变量在本机重新通过 secretvault 加密保护，避免明文落盘
	for i := range out.MCPServers {
		out.MCPServers[i].Env = protectMCPMapOnImport(out.MCPServers[i].Env)
		out.MCPServers[i].Headers = protectMCPMapOnImport(out.MCPServers[i].Headers)
	}

	out.Normalize()
	return out
}

func cloneConfig(src appcfg.Config) appcfg.Config {
	raw, err := json.Marshal(src)
	if err != nil {
		return src
	}
	var dst appcfg.Config
	if err := json.Unmarshal(raw, &dst); err != nil {
		return src
	}
	return dst
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func isSensitiveKeyName(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	canon := canonicalSecretKey(key)
	if isTokenQuotaOrCountKey(canon) {
		return false
	}
	if hasKeySegment(canon, "pwd") {
		return true
	}
	for _, tok := range []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "BEARER", "COOKIE", "PRIVATE"} {
		if strings.Contains(upper, tok) {
			return true
		}
	}
	return false
}

func scrubSensitiveStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if isSensitiveKeyName(k) || secretvault.IsProtected(v) || hasSecretValuePattern(v) {
			out[k] = ""
		} else {
			out[k] = v
		}
	}
	return out
}

func sanitizeMCPMapForExport(m map[string]string, includeSecrets bool) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if !includeSecrets {
			if isSensitiveKeyName(k) || secretvault.IsProtected(v) || hasSecretValuePattern(v) {
				out[k] = ""
			} else {
				out[k] = v
			}
			continue
		}
		if secretvault.IsProtected(v) {
			if plain, err := secretvault.Unprotect(v); err == nil {
				out[k] = plain
				continue
			}
		}
		out[k] = v
	}
	return out
}

func protectMCPMapOnImport(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if isSensitiveKeyName(k) && strings.TrimSpace(v) != "" && !secretvault.IsProtected(v) {
			if enc, err := secretvault.Protect(v); err == nil {
				out[k] = enc
				continue
			}
		}
		out[k] = v
	}
	return out
}

// --- ConfigProfiles 脱敏、合并与加密落盘 ---

const secretRedactedPlaceholder = "<REDACTED>"

var (
	secretPEMBlockRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	secretValuePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/:=-]{4,}`),
		regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]{6,}`),
		regexp.MustCompile(`\bsk-(?:ant-|proj-|svcacct-|admin-|live-|test-)?[A-Za-z0-9_-]{6,}`),
		regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{8,}`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{8,}`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{12,}`),
		regexp.MustCompile(`\bya29\.[0-9A-Za-z._-]{10,}`),
		regexp.MustCompile(`\bxai-[A-Za-z0-9_-]{8,}`),
		regexp.MustCompile(`\bgsk_[A-Za-z0-9_-]{8,}`),
		regexp.MustCompile(`\bcr_[A-Za-z0-9_-]{8,}`),
	}
	secretJSONPairRe      = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"(\s*:\s*)"((?:[^"\\]|\\.)*)"`)
	secretAssignLineRe    = regexp.MustCompile(`^(\s*(?:export\s+)?)((?:"[^"]+"|'[^']+'|[A-Za-z0-9_.-]+))(\s*=\s*)(.*)$`)
	secretYAMLLineRe      = regexp.MustCompile(`^(\s*(?:-\s+)?)((?:"[^"]+"|'[^']+'|[A-Za-z0-9_.-]+))(\s*:\s*)(.*)$`)
	yamlMappingLineRe     = regexp.MustCompile(`^\s*(?:-\s+)?(?:"[^"]+"|'[^']+'|[A-Za-z0-9_.-]+)\s*:(?:\s|$)`)
	tomlEnvLineRe         = regexp.MustCompile(`^\s*(?:export\s+)?(?:"[^"]+"|'[^']+'|[A-Za-z0-9_.-]+)\s*=`)
	tomlMultilineAssignRe = regexp.MustCompile(`(?m)^([ \t]*(?:export[ \t]+)?)((?:"[^"\r\n]+"|'[^'\r\n]+'|[A-Za-z0-9_.-]+))([ \t]*=[ \t]*)("""|''')`)
)

func isPureCredentialRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "oauth_credentials", "oauth_accounts", "claude_oauth_patch", "auth", "kiro_cli_sqlite", "kiro_client_reg":
		return true
	default:
		return false
	}
}

func canonicalSecretKey(key string) string {
	runes := []rune(strings.TrimSpace(key))
	if len(runes) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(runes) + 4)
	lastUnderscore := true
	for i, r := range runes {
		if r == '-' || r == '_' || r == '.' || r == ' ' || r == '/' || r == ':' {
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
			continue
		}
		if unicode.IsUpper(r) {
			if !lastUnderscore && i > 0 {
				prev := runes[i-1]
				nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
			lastUnderscore = false
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		lastUnderscore = false
	}
	return strings.Trim(b.String(), "_")
}

func hasKeySegment(canon, seg string) bool {
	if canon == seg {
		return true
	}
	for _, part := range strings.Split(canon, "_") {
		if part == seg {
			return true
		}
	}
	return false
}

func isTokenQuotaOrCountKey(canon string) bool {
	return canon == "tokens" ||
		strings.HasSuffix(canon, "_tokens") ||
		strings.Contains(canon, "token_limit") ||
		strings.Contains(canon, "token_budget") ||
		strings.Contains(canon, "token_count") ||
		strings.Contains(canon, "tokens_per_") ||
		strings.HasPrefix(canon, "max_token") ||
		strings.HasPrefix(canon, "min_token") ||
		strings.HasPrefix(canon, "num_token") ||
		strings.HasPrefix(canon, "context_token") ||
		strings.HasPrefix(canon, "budget_token") ||
		strings.HasPrefix(canon, "input_token") ||
		strings.HasPrefix(canon, "output_token") ||
		strings.HasPrefix(canon, "prompt_token") ||
		strings.HasPrefix(canon, "completion_token") ||
		strings.HasPrefix(canon, "reasoning_token") ||
		strings.HasPrefix(canon, "thinking_token") ||
		strings.HasPrefix(canon, "total_token")
}

func isBenignAuthModeValue(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "", "oauth", "oauth2", "api_key", "apikey", "api-key", "none", "bearer", "basic",
		"token", "auto", "default", "custom", "true", "false", "disabled", "enabled",
		"cli", "env", "sso", "iam", "login", "anonymous", "no_auth", "chatgpt", "google", "anthropic", "openai", "gemini":
		return true
	default:
		return false
	}
}

func hasSecretValuePattern(val string) bool {
	if strings.TrimSpace(val) == "" {
		return false
	}
	if secretvault.IsProtected(val) || secretPEMBlockRe.MatchString(val) {
		return true
	}
	for _, re := range secretValuePatterns {
		if re.MatchString(val) {
			return true
		}
	}
	return false
}

func scrubSecretPatternsInString(val string) string {
	if strings.TrimSpace(val) == "" {
		return val
	}
	if secretvault.IsProtected(val) {
		return secretRedactedPlaceholder
	}
	out := secretPEMBlockRe.ReplaceAllString(val, secretRedactedPlaceholder)
	for _, re := range secretValuePatterns {
		out = re.ReplaceAllString(out, secretRedactedPlaceholder)
	}
	return out
}

func isSensitiveProfileKey(key, val string) bool {
	canon := canonicalSecretKey(key)
	if canon == "" || isTokenQuotaOrCountKey(canon) {
		return false
	}
	compact := strings.ReplaceAll(canon, "_", "")
	if strings.Contains(canon, "authorization") ||
		strings.Contains(compact, "apikey") ||
		strings.Contains(canon, "secret") ||
		strings.Contains(canon, "password") ||
		strings.Contains(canon, "passwd") ||
		hasKeySegment(canon, "pwd") ||
		strings.Contains(canon, "credential") ||
		strings.Contains(compact, "privatekey") ||
		strings.Contains(canon, "cookie") ||
		strings.Contains(compact, "proxyauth") ||
		strings.Contains(canon, "bearer") {
		return true
	}
	if strings.Contains(canon, "token") {
		switch canon {
		case "token_url", "token_uri", "token_endpoint", "token_type":
			return false
		}
		return true
	}
	if canon == "auth" || strings.HasSuffix(canon, "_auth") {
		if hasSecretValuePattern(val) {
			return true
		}
		return !isBenignAuthModeValue(val)
	}
	return false
}

func scrubStructuredValue(v any, parentKey string) any {
	switch cur := v.(type) {
	case map[string]any:
		for k, val := range cur {
			cur[k] = scrubStructuredValue(val, k)
		}
		return cur
	case []map[string]any:
		for i, elem := range cur {
			if elem != nil {
				for k, val := range elem {
					elem[k] = scrubStructuredValue(val, k)
				}
				cur[i] = elem
			}
		}
		return cur
	case []any:
		for i, elem := range cur {
			cur[i] = scrubStructuredValue(elem, parentKey)
		}
		return cur
	case string:
		if strings.TrimSpace(cur) == "" {
			return cur
		}
		if parentKey != "" && isSensitiveProfileKey(parentKey, cur) {
			return secretRedactedPlaceholder
		}
		return scrubSecretPatternsInString(cur)
	default:
		return v
	}
}

func scrubJSONValue(v any, parentKey string) any {
	return scrubStructuredValue(v, parentKey)
}

func scrubJSONProfileSecrets(content string) (string, bool) {
	parse := func(src string) (any, bool) {
		t := strings.TrimSpace(src)
		if t == "" || (t[0] != '{' && t[0] != '[') {
			return nil, false
		}
		dec := json.NewDecoder(strings.NewReader(src))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, false
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			return nil, false
		}
		switch v.(type) {
		case map[string]any, []any:
			return v, true
		default:
			return nil, false
		}
	}

	root, ok := parse(content)
	if !ok {
		cleaned := formats.StripJSONCComments(content)
		root, ok = parse(cleaned)
		if !ok {
			return "", false
		}
	}

	scrubJSONValue(root, "")

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return "", false
	}
	res := buf.String()
	if !strings.HasSuffix(content, "\n") {
		res = strings.TrimSuffix(res, "\n")
	}
	return res, true
}

func looksLikeTOMLDocument(content string) bool {
	var eqLines, sectionLines int
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sectionLines++
			continue
		}
		if tomlEnvLineRe.MatchString(rawLine) {
			if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
				return false
			}
			eqLines++
		}
	}
	return eqLines > 0 || sectionLines > 0
}

func scrubTOMLProfileSecrets(content string) (string, bool) {
	if !looksLikeTOMLDocument(content) {
		return "", false
	}
	var doc map[string]any
	if _, err := toml.Decode(content, &doc); err != nil || len(doc) == 0 {
		return "", false
	}
	scrubStructuredValue(doc, "")

	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(doc); err != nil {
		return "", false
	}
	res := buf.String()
	if !strings.HasSuffix(content, "\n") {
		res = strings.TrimSuffix(res, "\n")
	}
	return res, true
}

func looksLikeYAMLDocument(content string) bool {
	var colonLines, eqLines int
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || line == "---" || line == "..." {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			return false
		}
		if yamlMappingLineRe.MatchString(rawLine) {
			colonLines++
			continue
		}
		if tomlEnvLineRe.MatchString(rawLine) {
			eqLines++
		}
	}
	return colonLines > 0 && eqLines == 0
}

func scrubYAMLNode(n *yaml.Node, parentKey string) {
	if n == nil {
		return
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, child := range n.Content {
			scrubYAMLNode(child, "")
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			kNode := n.Content[i]
			vNode := n.Content[i+1]
			scrubYAMLNode(vNode, kNode.Value)
		}
	case yaml.SequenceNode:
		for _, child := range n.Content {
			scrubYAMLNode(child, parentKey)
		}
	case yaml.ScalarNode:
		if n.Tag == "!!null" || n.Tag == "!!bool" {
			return
		}
		if strings.TrimSpace(n.Value) == "" {
			return
		}
		if parentKey != "" && isSensitiveProfileKey(parentKey, n.Value) {
			n.Value = secretRedactedPlaceholder
			n.Tag = "!!str"
			n.Style = 0
			return
		}
		if n.Tag == "" || n.Tag == "!!str" {
			n.Value = scrubSecretPatternsInString(n.Value)
		}
	}
}

func scrubYAMLProfileSecrets(content string) (string, bool) {
	if !looksLikeYAMLDocument(content) {
		return "", false
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return "", false
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return "", false
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode && root.Kind != yaml.SequenceNode {
		return "", false
	}

	scrubYAMLNode(root, "")

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		_ = enc.Close()
		return "", false
	}
	_ = enc.Close()
	return buf.String(), true
}

func splitValueAndInlineComment(raw string) (valPart, commentPart string) {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if inDouble {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		switch ch {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			if i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t' {
				return strings.TrimRight(raw[:i], " \t"), raw[i:]
			}
		}
	}
	return strings.TrimRight(raw, " \t"), ""
}

func unwrapQuotedScalar(s string) (unquoted string, quote byte) {
	t := strings.TrimSpace(s)
	if len(t) >= 2 && t[0] == '"' && t[len(t)-1] == '"' {
		return t[1 : len(t)-1], '"'
	}
	if len(t) >= 2 && t[0] == '\'' && t[len(t)-1] == '\'' {
		return t[1 : len(t)-1], '\''
	}
	return t, 0
}

func formatRedactedScalar(quote byte) string {
	switch quote {
	case '"':
		return `"` + secretRedactedPlaceholder + `"`
	case '\'':
		return `'` + secretRedactedPlaceholder + `'`
	default:
		return secretRedactedPlaceholder
	}
}

func isASCIIAlphaNum(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
}

func isTOMLBareKeyByte(ch byte) bool {
	return isASCIIAlphaNum(ch) || ch == '_' || ch == '-'
}

// readTOMLStringToken 从 src[pos] 读取 TOML 字符串字面量（""" / ''' / " / '）；
// 未闭合的多行串会消费至文本末尾以确保语法残缺 TOML 中的敏感正文仍被完整脱敏。
func readTOMLStringToken(src string, pos int) (end int, body string, quote byte, closed bool, ok bool) {
	if pos >= len(src) {
		return pos, "", 0, false, false
	}
	if strings.HasPrefix(src[pos:], `"""`) {
		i := pos + 3
		for i < len(src) {
			if src[i] == '\\' && i+1 < len(src) {
				i += 2
				continue
			}
			if strings.HasPrefix(src[i:], `"""`) {
				for i+3 < len(src) && src[i+3] == '"' {
					i++
				}
				return i + 3, src[pos+3 : i], '"', true, true
			}
			i++
		}
		return len(src), src[pos+3:], '"', false, true
	}
	if strings.HasPrefix(src[pos:], `'''`) {
		i := pos + 3
		for i < len(src) {
			if strings.HasPrefix(src[i:], `'''`) {
				for i+3 < len(src) && src[i+3] == '\'' {
					i++
				}
				return i + 3, src[pos+3 : i], '\'', true, true
			}
			i++
		}
		return len(src), src[pos+3:], '\'', false, true
	}
	if src[pos] == '"' {
		i := pos + 1
		for i < len(src) {
			if src[i] == '\\' && i+1 < len(src) {
				i += 2
				continue
			}
			if src[i] == '"' {
				return i + 1, src[pos+1 : i], '"', true, true
			}
			if src[i] == '\n' {
				return i, src[pos+1 : i], '"', false, true
			}
			i++
		}
		return len(src), src[pos+1:], '"', false, true
	}
	if src[pos] == '\'' {
		i := pos + 1
		for i < len(src) {
			if src[i] == '\'' {
				return i + 1, src[pos+1 : i], '\'', true, true
			}
			if src[i] == '\n' {
				return i, src[pos+1 : i], '\'', false, true
			}
			i++
		}
		return len(src), src[pos+1:], '\'', false, true
	}
	return pos, "", 0, false, false
}

func scrubTOMLMultilineAssignments(src string) string {
	if !strings.Contains(src, `"""`) && !strings.Contains(src, `'''`) {
		return src
	}
	var b strings.Builder
	b.Grow(len(src))
	pos := 0
	for pos < len(src) {
		loc := tomlMultilineAssignRe.FindStringSubmatchIndex(src[pos:])
		if loc == nil {
			b.WriteString(src[pos:])
			break
		}
		matchStart := pos + loc[0]
		prefix := src[pos+loc[2] : pos+loc[3]]
		rawKey := src[pos+loc[4] : pos+loc[5]]
		sep := src[pos+loc[6] : pos+loc[7]]
		delimStart := pos + loc[8]

		b.WriteString(src[pos:matchStart])

		end, body, quote, _, ok := readTOMLStringToken(src, delimStart)
		if !ok || end <= delimStart {
			b.WriteString(src[matchStart : pos+loc[1]])
			pos += loc[1]
			continue
		}
		key, _ := unwrapQuotedScalar(rawKey)
		if strings.TrimSpace(body) != "" && isSensitiveProfileKey(key, body) {
			b.WriteString(prefix)
			b.WriteString(rawKey)
			b.WriteString(sep)
			b.WriteString(formatRedactedScalar(quote))
		} else {
			b.WriteString(prefix)
			b.WriteString(rawKey)
			b.WriteString(sep)
			b.WriteString(scrubSecretPatternsInString(src[delimStart:end]))
		}
		pos = end
	}
	return b.String()
}

func parseTOMLInlineKey(src string, pos int) (int, string, bool) {
	i := pos
	var parts []string
	for {
		if i >= len(src) {
			break
		}
		if src[i] == '"' || src[i] == '\'' {
			end, body, _, closed, ok := readTOMLStringToken(src, i)
			if !ok || !closed || strings.ContainsAny(body, "\r\n") {
				return pos, "", false
			}
			parts = append(parts, body)
			i = end
		} else if isTOMLBareKeyByte(src[i]) {
			start := i
			for i < len(src) && isTOMLBareKeyByte(src[i]) {
				i++
			}
			parts = append(parts, src[start:i])
		} else {
			return pos, "", false
		}
		j := i
		for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
			j++
		}
		if j < len(src) && src[j] == '.' {
			j++
			for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
				j++
			}
			i = j
			continue
		}
		break
	}
	if len(parts) == 0 {
		return pos, "", false
	}
	return i, strings.Join(parts, "."), true
}

func scrubTOMLInlineArrayAt(src string, openBracket int, parentKey string) (string, int) {
	var b strings.Builder
	b.WriteByte('[')
	i := openBracket + 1
	for i < len(src) {
		ch := src[i]
		if ch == ']' {
			b.WriteByte(']')
			return b.String(), i + 1
		}
		if ch == '#' {
			start := i
			for i < len(src) && src[i] != '\n' {
				i++
			}
			b.WriteString(scrubSecretPatternsInString(src[start:i]))
			continue
		}
		if ch == '{' {
			nested, nextIdx := scrubTOMLInlineTableAt(src, i)
			b.WriteString(nested)
			i = nextIdx
			continue
		}
		if ch == '[' {
			nested, nextIdx := scrubTOMLInlineArrayAt(src, i, parentKey)
			b.WriteString(nested)
			i = nextIdx
			continue
		}
		if ch == '"' || ch == '\'' {
			end, body, quote, _, ok := readTOMLStringToken(src, i)
			if ok && end > i {
				if parentKey != "" && strings.TrimSpace(body) != "" && isSensitiveProfileKey(parentKey, body) {
					b.WriteString(formatRedactedScalar(quote))
				} else {
					b.WriteString(scrubSecretPatternsInString(src[i:end]))
				}
				i = end
				continue
			}
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), i
}

func scrubTOMLInlineTableAt(src string, openBrace int) (string, int) {
	var b strings.Builder
	b.WriteByte('{')
	i := openBrace + 1
	for i < len(src) {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == ',' {
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '}' {
			b.WriteByte('}')
			return b.String(), i + 1
		}
		if ch == '#' {
			start := i
			for i < len(src) && src[i] != '\n' {
				i++
			}
			b.WriteString(scrubSecretPatternsInString(src[start:i]))
			continue
		}
		keyStart := i
		keyEnd, keyName, hasKey := parseTOMLInlineKey(src, i)
		if hasKey {
			eqPos := keyEnd
			for eqPos < len(src) && (src[eqPos] == ' ' || src[eqPos] == '\t') {
				eqPos++
			}
			if eqPos < len(src) && src[eqPos] == '=' {
				valStart := eqPos + 1
				for valStart < len(src) && (src[valStart] == ' ' || src[valStart] == '\t' || src[valStart] == '\r' || src[valStart] == '\n') {
					valStart++
				}
				b.WriteString(src[keyStart:valStart])
				if valStart >= len(src) {
					return b.String(), len(src)
				}
				switch src[valStart] {
				case '{':
					nested, nextIdx := scrubTOMLInlineTableAt(src, valStart)
					b.WriteString(nested)
					i = nextIdx
				case '[':
					arr, nextIdx := scrubTOMLInlineArrayAt(src, valStart, keyName)
					b.WriteString(arr)
					i = nextIdx
				case '"', '\'':
					end, body, quote, _, _ := readTOMLStringToken(src, valStart)
					if strings.TrimSpace(body) != "" && isSensitiveProfileKey(keyName, body) {
						b.WriteString(formatRedactedScalar(quote))
					} else {
						b.WriteString(scrubSecretPatternsInString(src[valStart:end]))
					}
					i = end
				default:
					end := valStart
					for end < len(src) && src[end] != ',' && src[end] != '}' && src[end] != '#' && src[end] != '\r' && src[end] != '\n' {
						end++
					}
					rawVal := src[valStart:end]
					trimmed := strings.TrimSpace(rawVal)
					trail := rawVal[len(strings.TrimRight(rawVal, " \t")):]
					if trimmed != "" && isSensitiveProfileKey(keyName, trimmed) {
						b.WriteString(secretRedactedPlaceholder)
						b.WriteString(trail)
					} else {
						b.WriteString(scrubSecretPatternsInString(rawVal))
					}
					i = end
				}
				continue
			}
		}
		if ch == '{' {
			nested, nextIdx := scrubTOMLInlineTableAt(src, i)
			b.WriteString(nested)
			i = nextIdx
			continue
		}
		if ch == '"' || (ch == '\'' && (i == 0 || !isASCIIAlphaNum(src[i-1]))) {
			if end, _, _, closed, ok := readTOMLStringToken(src, i); ok && closed && end > i {
				b.WriteString(src[i:end])
				i = end
				continue
			}
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), i
}

func scrubTOMLInlineTables(src string) string {
	if !strings.ContainsRune(src, '{') {
		return src
	}
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); {
		ch := src[i]
		if ch == '#' {
			start := i
			for i < len(src) && src[i] != '\n' {
				i++
			}
			b.WriteString(src[start:i])
			continue
		}
		if ch == '"' || (ch == '\'' && (i == 0 || !isASCIIAlphaNum(src[i-1]))) {
			if end, _, _, closed, ok := readTOMLStringToken(src, i); ok && closed && end > i {
				b.WriteString(src[i:end])
				i = end
				continue
			}
		}
		if ch == '{' {
			scrubbed, nextIdx := scrubTOMLInlineTableAt(src, i)
			b.WriteString(scrubbed)
			if nextIdx > i {
				i = nextIdx
				continue
			}
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func scrubPlainProfileSecrets(content string) string {
	out := secretPEMBlockRe.ReplaceAllString(content, secretRedactedPlaceholder)
	out = scrubTOMLMultilineAssignments(out)
	out = scrubTOMLInlineTables(out)

	out = secretJSONPairRe.ReplaceAllStringFunc(out, func(match string) string {
		m := secretJSONPairRe.FindStringSubmatch(match)
		if len(m) != 4 {
			return match
		}
		key, sep, val := m[1], m[2], m[3]
		if strings.TrimSpace(val) == "" {
			return match
		}
		if isSensitiveProfileKey(key, val) {
			return `"` + key + `"` + sep + `"` + secretRedactedPlaceholder + `"`
		}
		redacted := scrubSecretPatternsInString(val)
		if redacted != val {
			return `"` + key + `"` + sep + `"` + redacted + `"`
		}
		return match
	})

	eol := "\n"
	if strings.Contains(out, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			lines[i] = scrubSecretPatternsInString(line)
			continue
		}
		if m := secretAssignLineRe.FindStringSubmatch(line); len(m) == 5 {
			prefix, rawKey, sep, rhs := m[1], m[2], m[3], m[4]
			key, _ := unwrapQuotedScalar(rawKey)
			valPart, commentPart := splitValueAndInlineComment(rhs)
			unquoted, quote := unwrapQuotedScalar(valPart)
			if strings.TrimSpace(unquoted) != "" && isSensitiveProfileKey(key, unquoted) {
				rebuilt := prefix + rawKey + sep + formatRedactedScalar(quote)
				if commentPart != "" {
					rebuilt += " " + scrubSecretPatternsInString(commentPart)
				}
				lines[i] = rebuilt
				continue
			}
			lines[i] = scrubSecretPatternsInString(line)
			continue
		}
		if m := secretYAMLLineRe.FindStringSubmatch(line); len(m) == 5 {
			prefix, rawKey, sep, rhs := m[1], m[2], m[3], m[4]
			key, _ := unwrapQuotedScalar(rawKey)
			valPart, commentPart := splitValueAndInlineComment(rhs)
			trimmedVal := strings.TrimSpace(valPart)
			if trimmedVal != "" && trimmedVal != "|" && trimmedVal != ">" && trimmedVal != "|-" && trimmedVal != ">-" &&
				!strings.HasPrefix(trimmedVal, "{") && !strings.HasPrefix(trimmedVal, "[") {
				unquoted, quote := unwrapQuotedScalar(valPart)
				if strings.TrimSpace(unquoted) != "" && isSensitiveProfileKey(key, unquoted) {
					rebuilt := prefix + rawKey + sep + formatRedactedScalar(quote)
					if commentPart != "" {
						rebuilt += " " + scrubSecretPatternsInString(commentPart)
					}
					lines[i] = rebuilt
					continue
				}
			}
		}
		lines[i] = scrubSecretPatternsInString(line)
	}
	return strings.Join(lines, eol)
}

func scrubProfileContentSecrets(content string) string {
	if strings.TrimSpace(content) == "" {
		return content
	}
	if scrubbed, ok := scrubJSONProfileSecrets(content); ok {
		return scrubbed
	}
	if scrubbed, ok := scrubTOMLProfileSecrets(content); ok {
		return scrubbed
	}
	if scrubbed, ok := scrubYAMLProfileSecrets(content); ok {
		return scrubbed
	}
	return scrubPlainProfileSecrets(content)
}

func sanitizeConfigProfilesForBundle(src []registry.ConfigProfile, includeSecrets bool) []registry.ConfigProfile {
	out := make([]registry.ConfigProfile, 0, len(src))
	for _, p := range src {
		cp := p
		if includeSecrets {
			cp.Files = append([]registry.ConfigProfileFile(nil), p.Files...)
		} else {
			filtered := make([]registry.ConfigProfileFile, 0, len(p.Files))
			for _, f := range p.Files {
				if isPureCredentialRole(f.Role) {
					continue
				}
				fc := f
				fc.Content = scrubProfileContentSecrets(fc.Content)
				filtered = append(filtered, fc)
			}
			cp.Files = filtered
		}
		out = append(out, cp)
	}
	return out
}

func mergeConfigProfiles(existing, incoming []registry.ConfigProfile) []registry.ConfigProfile {
	byID := make(map[string]registry.ConfigProfile, len(existing)+len(incoming))
	order := make([]string, 0, len(existing)+len(incoming))
	for _, p := range existing {
		if p.ID == "" {
			continue
		}
		if _, seen := byID[p.ID]; !seen {
			order = append(order, p.ID)
		}
		byID[p.ID] = p
	}
	for _, p := range incoming {
		if p.ID == "" {
			continue
		}
		if _, seen := byID[p.ID]; !seen {
			order = append(order, p.ID)
		}
		byID[p.ID] = p
	}
	out := make([]registry.ConfigProfile, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].EnvID != out[j].EnvID {
			return out[i].EnvID < out[j].EnvID
		}
		if out[i].AgentID != out[j].AgentID {
			return out[i].AgentID < out[j].AgentID
		}
		if out[i].SortOrder != out[j].SortOrder && out[i].SortOrder > 0 && out[j].SortOrder > 0 {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].SavedAt.Before(out[j].SavedAt)
	})
	return out
}

func saveConfigProfilesVault(vaultPath string, list []registry.ConfigProfile) error {
	raw, err := json.Marshal(configProfilesDisk{
		Version:  1,
		Profiles: list,
	})
	if err != nil {
		return err
	}
	enc, err := secretvault.ProtectWithDomain(string(raw), configProfilesDomain)
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(vaultPath, []byte(enc), 0o600)
}

// --- SSH 主机采集与回写 ---

func collectSSHHosts(coreDBPath string, existing *sshcore.Store, includeSecrets bool) ([]BundleSSHHost, error) {
	store := existing
	var owned bool
	if store == nil {
		if strings.TrimSpace(coreDBPath) == "" || !fileExists(coreDBPath) {
			return nil, nil
		}
		var err error
		store, err = sshcore.OpenStore(coreDBPath)
		if err != nil {
			return nil, err
		}
		owned = true
		defer func() {
			if owned {
				_ = store.Close()
			}
		}()
	}
	var hosts []sshcore.HostProfile
	var err error
	if includeSecrets {
		hosts, err = store.ListHosts()
	} else {
		hosts, err = store.ListHostsMeta()
	}
	if err != nil {
		return nil, err
	}
	out := make([]BundleSSHHost, 0, len(hosts))
	for _, h := range hosts {
		meta := h
		meta.Password = ""
		meta.KeyContent = ""
		meta.Passphrase = ""
		meta.TOTPSecret = ""
		meta.ProxyPass = ""
		item := BundleSSHHost{Host: meta}
		if includeSecrets {
			item.Password = h.Password
			item.KeyContent = h.KeyContent
			item.Passphrase = h.Passphrase
			item.TOTPSecret = h.TOTPSecret
			item.ProxyPass = h.ProxyPass
		}
		out = append(out, item)
	}
	return out, nil
}

func sameSSHHostTarget(a, b sshcore.HostProfile) bool {
	proto := a.EffectiveProtocol()
	if proto != b.EffectiveProtocol() {
		return false
	}
	switch proto {
	case sshcore.ProtocolSerial:
		portA := strings.TrimSpace(a.Host)
		if a.ProtocolCfg.Serial != nil && strings.TrimSpace(a.ProtocolCfg.Serial.PortName) != "" {
			portA = strings.TrimSpace(a.ProtocolCfg.Serial.PortName)
		}
		portB := strings.TrimSpace(b.Host)
		if b.ProtocolCfg.Serial != nil && strings.TrimSpace(b.ProtocolCfg.Serial.PortName) != "" {
			portB = strings.TrimSpace(b.ProtocolCfg.Serial.PortName)
		}
		return portA != "" && strings.EqualFold(portA, portB)
	case sshcore.ProtocolDocker, sshcore.ProtocolK8s:
		var exA, exB sshcore.ExecTargetConfig
		if a.ProtocolCfg.Exec != nil {
			exA = *a.ProtocolCfg.Exec
		}
		if b.ProtocolCfg.Exec != nil {
			exB = *b.ProtocolCfg.Exec
		}
		containerA := strings.TrimSpace(exA.Container)
		if proto == sshcore.ProtocolDocker && containerA == "" {
			containerA = strings.TrimSpace(a.Host)
		}
		containerB := strings.TrimSpace(exB.Container)
		if proto == sshcore.ProtocolDocker && containerB == "" {
			containerB = strings.TrimSpace(b.Host)
		}
		podA := strings.TrimSpace(exA.Pod)
		if proto == sshcore.ProtocolK8s && podA == "" {
			podA = strings.TrimSpace(a.Host)
		}
		podB := strings.TrimSpace(exB.Pod)
		if proto == sshcore.ProtocolK8s && podB == "" {
			podB = strings.TrimSpace(b.Host)
		}
		if proto == sshcore.ProtocolDocker && containerA == "" {
			return false
		}
		if proto == sshcore.ProtocolK8s && podA == "" {
			return false
		}
		return strings.TrimSpace(exA.SSHHostID) == strings.TrimSpace(exB.SSHHostID) &&
			containerA == containerB &&
			strings.TrimSpace(exA.Namespace) == strings.TrimSpace(exB.Namespace) &&
			podA == podB &&
			strings.TrimSpace(exA.KubeContext) == strings.TrimSpace(exB.KubeContext)
	default:
		hostA := strings.TrimSpace(a.Host)
		hostB := strings.TrimSpace(b.Host)
		if hostA == "" || !strings.EqualFold(hostA, hostB) {
			return false
		}
		if a.EffectivePort() != b.EffectivePort() {
			return false
		}
		if strings.TrimSpace(a.User) != strings.TrimSpace(b.User) {
			return false
		}
		if strings.TrimSpace(a.JumpHostID) != strings.TrimSpace(b.JumpHostID) {
			return false
		}
		if proto == sshcore.ProtocolRDP {
			var domA, domB string
			if a.ProtocolCfg.RDP != nil {
				domA = strings.TrimSpace(a.ProtocolCfg.RDP.Domain)
			}
			if b.ProtocolCfg.RDP != nil {
				domB = strings.TrimSpace(b.ProtocolCfg.RDP.Domain)
			}
			if !strings.EqualFold(domA, domB) {
				return false
			}
		}
		return true
	}
}

func normSSHProxyType(pt sshcore.ProxyType) sshcore.ProxyType {
	switch sshcore.ProxyType(strings.ToLower(strings.TrimSpace(string(pt)))) {
	case sshcore.ProxySOCKS5:
		return sshcore.ProxySOCKS5
	case sshcore.ProxyHTTP:
		return sshcore.ProxyHTTP
	case sshcore.ProxyCommand:
		return sshcore.ProxyCommand
	default:
		return sshcore.ProxyNone
	}
}

func sameSSHProxyTarget(a, b sshcore.HostProfile) bool {
	ptA := normSSHProxyType(a.ProxyType)
	ptB := normSSHProxyType(b.ProxyType)
	if ptA == sshcore.ProxyNone || ptA != ptB {
		return false
	}
	switch ptA {
	case sshcore.ProxySOCKS5, sshcore.ProxyHTTP:
		hostA := strings.TrimSpace(a.ProxyHost)
		hostB := strings.TrimSpace(b.ProxyHost)
		if hostA == "" || !strings.EqualFold(hostA, hostB) {
			return false
		}
		if a.ProxyPort != b.ProxyPort {
			return false
		}
		return strings.TrimSpace(a.ProxyUser) == strings.TrimSpace(b.ProxyUser)
	case sshcore.ProxyCommand:
		cmdA := strings.TrimSpace(a.ProxyCommand)
		cmdB := strings.TrimSpace(b.ProxyCommand)
		return cmdA != "" && cmdA == cmdB
	default:
		return false
	}
}

type sshHostBatchSaver interface {
	SaveHosts([]sshcore.HostProfile) error
}

func applySSHHosts(coreDBPath string, existing *sshcore.Store, items []BundleSSHHost, includeSecrets bool) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	store := existing
	if store == nil {
		if strings.TrimSpace(coreDBPath) == "" {
			return 0, nil
		}
		var err error
		store, err = sshcore.OpenStore(coreDBPath)
		if err != nil {
			return 0, err
		}
		defer store.Close()
	}

	// Load metadata-only host inventory first to avoid upfront DPAPI decryption of all existing hosts.
	curHosts, err := store.ListHostsMeta()
	if err != nil {
		return 0, fmt.Errorf("read existing ssh hosts: %w", err)
	}
	existingByID := make(map[string]sshcore.HostProfile, len(curHosts))
	for _, eh := range curHosts {
		if strings.TrimSpace(eh.ID) != "" {
			existingByID[eh.ID] = eh
		}
	}

	prepared := make([]sshcore.HostProfile, 0, len(items))
	for _, item := range items {
		h := item.Host
		prev, hasPrev := existingByID[h.ID]
		allowHostSecrets := hasPrev && sameSSHHostTarget(prev, h)
		allowProxySecret := hasPrev && sameSSHProxyTarget(prev, h)

		needPrevHostSecrets := allowHostSecrets && (
			(prev.HasPassword && (!includeSecrets || item.Password == "")) ||
				(prev.HasKeyContent && (!includeSecrets || item.KeyContent == "")) ||
				(prev.HasPassphrase && (!includeSecrets || item.Passphrase == "")) ||
				(prev.HasTOTPSecret && (!includeSecrets || item.TOTPSecret == "")))
		needPrevProxySecret := allowProxySecret && prev.HasProxyPass && (!includeSecrets || item.ProxyPass == "")

		if needPrevHostSecrets || needPrevProxySecret {
			full, ok, serr := store.GetHostWithSecrets(h.ID)
			if serr != nil {
				return 0, fmt.Errorf("read existing ssh host secrets: %w", serr)
			}
			if ok {
				prev = full
			}
		}

		if includeSecrets {
			h.Password = item.Password
			h.KeyContent = item.KeyContent
			h.Passphrase = item.Passphrase
			h.TOTPSecret = item.TOTPSecret
			h.ProxyPass = item.ProxyPass
			if allowHostSecrets {
				if h.Password == "" {
					h.Password = prev.Password
				}
				if h.KeyContent == "" {
					h.KeyContent = prev.KeyContent
				}
				if h.Passphrase == "" {
					h.Passphrase = prev.Passphrase
				}
				if h.TOTPSecret == "" {
					h.TOTPSecret = prev.TOTPSecret
				}
			}
			if allowProxySecret && h.ProxyPass == "" {
				h.ProxyPass = prev.ProxyPass
			}
		} else {
			if allowHostSecrets {
				h.Password = prev.Password
				h.KeyContent = prev.KeyContent
				h.Passphrase = prev.Passphrase
				h.TOTPSecret = prev.TOTPSecret
			} else {
				h.Password = ""
				h.KeyContent = ""
				h.Passphrase = ""
				h.TOTPSecret = ""
			}
			if allowProxySecret {
				h.ProxyPass = prev.ProxyPass
			} else {
				h.ProxyPass = ""
			}
		}
		prepared = append(prepared, h)
	}

	if batcher, ok := any(store).(sshHostBatchSaver); ok {
		if err := batcher.SaveHosts(prepared); err != nil {
			return 0, err
		}
		return len(prepared), nil
	}

	applied := 0
	for _, h := range prepared {
		if _, err := store.SaveHost(h); err != nil {
			return applied, err
		}
		applied++
	}
	return applied, nil
}

// --- Hosts / SFTP 书签 / 命令模板 / 会话标注辅助 ---

func mergeHostsProfiles(existing, incoming []sysnet.HostsProfile) []sysnet.HostsProfile {
	byID := make(map[string]sysnet.HostsProfile, len(existing)+len(incoming))
	order := make([]string, 0, len(existing)+len(incoming))
	for _, p := range existing {
		if p.ID == "" {
			continue
		}
		if _, ok := byID[p.ID]; !ok {
			order = append(order, p.ID)
		}
		byID[p.ID] = p
	}
	for _, p := range incoming {
		if p.ID == "" {
			continue
		}
		if _, ok := byID[p.ID]; !ok {
			order = append(order, p.ID)
		}
		byID[p.ID] = p
	}
	out := make([]sysnet.HostsProfile, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func sftpBookmarksPath(dataDir string) string {
	return filepath.Join(dataDir, "config", "sftp_bookmarks.json")
}

func loadSFTPBookmarksFile(path string) ([]BundleSFTPBookmark, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var list []BundleSFTPBookmark
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func saveSFTPBookmarksFile(path string, list []BundleSFTPBookmark) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(path, append(raw, '\n'), 0o600)
}

func mergeSFTPBookmarks(existing, incoming []BundleSFTPBookmark) []BundleSFTPBookmark {
	keyOf := func(b BundleSFTPBookmark) string {
		if strings.TrimSpace(b.ID) != "" {
			return "id:" + b.ID
		}
		return b.SourceType + "|" + b.HostID + "|" + b.Path
	}
	byKey := make(map[string]BundleSFTPBookmark, len(existing)+len(incoming))
	order := make([]string, 0, len(existing)+len(incoming))
	for _, b := range existing {
		k := keyOf(b)
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = b
	}
	for _, b := range incoming {
		k := keyOf(b)
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = b
	}
	out := make([]BundleSFTPBookmark, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

type modelPricingFileDisk struct {
	Version   int                         `json:"version"`
	UpdatedAt time.Time                   `json:"updatedAt,omitempty"`
	Models    map[string]BundleModelPrice `json:"models"`
}

func modelPricingPath(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		return ""
	}
	return filepath.Join(base, "config", "model_pricing.json")
}

func loadModelPricingFile(path string) (map[string]BundleModelPrice, error) {
	if strings.TrimSpace(path) == "" {
		return map[string]BundleModelPrice{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]BundleModelPrice{}, nil
		}
		return map[string]BundleModelPrice{}, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return map[string]BundleModelPrice{}, nil
	}
	var doc modelPricingFileDisk
	if uerr := json.Unmarshal([]byte(trimmed), &doc); uerr == nil && doc.Models != nil {
		return normalizeBundlePricingMap(doc.Models), nil
	}
	var flat map[string]BundleModelPrice
	if uerr := json.Unmarshal([]byte(trimmed), &flat); uerr != nil {
		return map[string]BundleModelPrice{}, uerr
	}
	return normalizeBundlePricingMap(flat), nil
}

func saveModelPricingFile(path string, overrides map[string]BundleModelPrice) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("model pricing path cannot be empty")
	}
	doc := modelPricingFileDisk{
		Version:   1,
		UpdatedAt: time.Now().UTC(),
		Models:    normalizeBundlePricingMap(overrides),
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(path, append(raw, '\n'), 0o600)
}

func normalizeBundlePricingMap(in map[string]BundleModelPrice) map[string]BundleModelPrice {
	clamp := func(v float64) float64 {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0
		}
		return v
	}
	out := make(map[string]BundleModelPrice, len(in))
	for k, v := range in {
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(v.Model))
		}
		if key == "" {
			continue
		}
		cp := v
		cp.Model = key
		cp.InputPerM = clamp(cp.InputPerM)
		cp.OutputPerM = clamp(cp.OutputPerM)
		cp.CacheReadPerM = clamp(cp.CacheReadPerM)
		cp.CacheWritePerM = clamp(cp.CacheWritePerM)
		cp.ReasoningPerM = clamp(cp.ReasoningPerM)
		cp.Custom = true
		cp.Estimated = false
		out[key] = cp
	}
	return out
}

type commandSnippetsFileDisk struct {
	Version  int                    `json:"version"`
	Snippets []BundleCommandSnippet `json:"snippets"`
}

func commandSnippetsPath(cfgPath, dataDir string) string {
	if strings.TrimSpace(cfgPath) != "" {
		return filepath.Join(filepath.Dir(cfgPath), "command_snippets.json")
	}
	if strings.TrimSpace(dataDir) != "" {
		return filepath.Join(dataDir, "config", "command_snippets.json")
	}
	return "command_snippets.json"
}

func loadCommandSnippetsFile(path string) ([]BundleCommandSnippet, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var doc commandSnippetsFileDisk
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Snippets, nil
}

func saveCommandSnippetsFile(path string, items []BundleCommandSnippet) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("command snippets path cannot be empty")
	}
	doc := commandSnippetsFileDisk{
		Version:  1,
		Snippets: items,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(path, append(raw, '\n'), 0o600)
}

func mergeCommandSnippets(existing, incoming []BundleCommandSnippet) []BundleCommandSnippet {
	byID := make(map[string]BundleCommandSnippet, len(existing)+len(incoming))
	order := make([]string, 0, len(existing)+len(incoming))
	for _, s := range existing {
		if s.ID == "" {
			continue
		}
		if _, ok := byID[s.ID]; !ok {
			order = append(order, s.ID)
		}
		byID[s.ID] = s
	}
	for _, s := range incoming {
		if s.ID == "" {
			continue
		}
		if _, ok := byID[s.ID]; !ok {
			order = append(order, s.ID)
		}
		byID[s.ID] = s
	}
	out := make([]BundleCommandSnippet, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func sessionAnnotationsPath(dataDir string) string {
	return filepath.Join(dataDir, "config", "session_annotations.json")
}

func loadSessionAnnotationsFile(path string) (map[string]BundleSessionAnnotation, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out map[string]BundleSessionAnnotation
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func saveSessionAnnotationsFile(path string, annots map[string]BundleSessionAnnotation) error {
	raw, err := json.MarshalIndent(annots, "", "  ")
	if err != nil {
		return err
	}
	return appcfg.AtomicWriteFile(path, append(raw, '\n'), 0o600)
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
