package disklens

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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"
)

//go:embed rules_builtin.json
var builtinRulesRaw []byte

// RulesSchemaVersion 当前规则 JSON 协议主版本
const RulesSchemaVersion = 2

// RuleBundle 为内置基线、在线下发及用户自定义导出的统一 JSON 规则包格式
type RuleBundle struct {
	SchemaVersion int                `json:"schema_version"`
	Version       string             `json:"version"`
	UpdatedAt     string             `json:"updated_at,omitempty"`
	Apps          map[string]AppMeta `json:"apps"`
	Rules         []FolderRule       `json:"rules"`
}

// AppMeta 描述单个软件或生态的元信息与本机存在性检测特征
type AppMeta struct {
	Name                map[string]string `json:"name"`
	Vendor              string            `json:"vendor,omitempty"`
	Category            string            `json:"category,omitempty"` // system | ai | dev | browser | social | media | game | office | gpu | storage | tool
	Icon                string            `json:"icon,omitempty"`     // 对应内置 SVG 或品牌图标 ID
	DetectUninstallKeys []string          `json:"detect_uninstall_keys,omitempty"`
	DetectExes          []string          `json:"detect_exes,omitempty"`
}

// FolderRule 描述一条文件夹或大文件的路径/目录名归属规则
type FolderRule struct {
	ID       string            `json:"id"`
	AppID    string            `json:"app_id"`
	OS       string            `json:"os"`              // windows | wsl | any
	Paths    []string          `json:"paths,omitempty"` // 精确/通配路径模板（支持 %LOCALAPPDATA% / ~ / *）
	Literal  bool              `json:"literal,omitempty"`
	DirNames []string          `json:"dir_names,omitempty"` // 任意目录下的通用特征目录名（如 node_modules / .venv）
	FileExts []string          `json:"file_exts,omitempty"` // 大文件特征扩展名（如 .gguf / .vhdx）
	Role     FolderRole        `json:"role"`
	Safety   SafetyLevel       `json:"safety"`
	Note     map[string]string `json:"note,omitempty"`
	Leftover bool              `json:"check_leftover,omitempty"` // 若为 true 且本机未检出该软件，则标记疑似残留
}

// RulesManifest 描述未来在线规则服务的清单 JSON（支持 ETag 增量检测与 SHA256 校验）
type RulesManifest struct {
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	MinAppVersion string `json:"min_app_version,omitempty"`
	RulesURL      string `json:"rules_url"`
	SHA256        string `json:"sha256,omitempty"`
	EntryCount    int    `json:"entry_count,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
	Changelog     string `json:"changelog,omitempty"`
}

// OnlineRulesMeta 持久化本地缓存的在线规则元信息
type OnlineRulesMeta struct {
	Version    string    `json:"version"`
	FeedURL    string    `json:"feed_url"`
	ETag       string    `json:"etag,omitempty"`
	SHA256     string    `json:"sha256,omitempty"`
	FetchedAt  time.Time `json:"fetched_at"`
	EntryCount int       `json:"entry_count"`
}

// RulesStatus 汇总当前三层规则库的实时统计（供「规则库管理」弹窗展示）
type RulesStatus struct {
	BuiltinVersion string
	BuiltinApps    int
	BuiltinRules   int
	OnlineVersion  string
	OnlineRules    int
	OnlineFetched  time.Time
	UserRules      int
	TotalRules     int
	FeedURL        string
}

// UserRuleInput 用户通过右键/操作栏手动标注目录归属的表单输入
type UserRuleInput struct {
	Path     string
	OS       string // windows | wsl
	AppName  string
	Vendor   string
	Category string
	Role     FolderRole
	Safety   SafetyLevel
	Note     string
}

type cachedAttrEngine struct {
	version   uint64
	localApps *LocalAppIndex
	engine    *AttributionEngine
}

// RuleManager 统一管理内置基线、在线缓存与用户自定义三层规则，线程安全且支持热更新
type RuleManager struct {
	mu       sync.RWMutex
	rulesDir string

	builtin    RuleBundle
	online     *RuleBundle
	onlineMeta OnlineRulesMeta
	user       RuleBundle

	version     atomic.Uint64
	engineMu    sync.Mutex
	engineCache map[string]cachedAttrEngine
}

// NewRuleManager 初始化规则管理器并加载内置基线以及（若存在）本地在线缓存与用户自定义标注
func NewRuleManager(rulesDir string) *RuleManager {
	rm := &RuleManager{
		rulesDir: strings.TrimSpace(rulesDir),
		user: RuleBundle{
			SchemaVersion: RulesSchemaVersion,
			Version:       "user-local",
			Apps:          map[string]AppMeta{},
		},
		engineCache: make(map[string]cachedAttrEngine, 2),
	}
	rm.version.Store(1)
	var base RuleBundle
	if err := json.Unmarshal(builtinRulesRaw, &base); err == nil {
		if base.Apps == nil {
			base.Apps = map[string]AppMeta{}
		}
		rm.builtin = base
	}
	if rm.rulesDir != "" {
		rm.loadDiskLayersLocked()
	}
	return rm
}

func (rm *RuleManager) loadDiskLayersLocked() {
	if rm.rulesDir == "" {
		return
	}
	if raw, err := os.ReadFile(filepath.Join(rm.rulesDir, "disk_rules_online.json")); err == nil && len(raw) > 0 {
		if b, perr := parseRuleBundleBytes(raw); perr == nil {
			rm.online = &b
		}
	}
	if raw, err := os.ReadFile(filepath.Join(rm.rulesDir, "disk_rules_meta.json")); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &rm.onlineMeta)
	}
	if raw, err := os.ReadFile(filepath.Join(rm.rulesDir, "disk_rules_user.json")); err == nil && len(raw) > 0 {
		if b, perr := parseRuleBundleBytes(raw); perr == nil {
			rm.user = b
		}
	}
}

// Status 返回当前已加载三层规则的状态概览
func (rm *RuleManager) Status(feedURL string) RulesStatus {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	st := RulesStatus{
		BuiltinVersion: rm.builtin.Version,
		BuiltinApps:    len(rm.builtin.Apps),
		BuiltinRules:   len(rm.builtin.Rules),
		UserRules:      len(rm.user.Rules),
		FeedURL:        strings.TrimSpace(feedURL),
	}
	if rm.online != nil {
		st.OnlineVersion = rm.online.Version
		st.OnlineRules = len(rm.online.Rules)
		st.OnlineFetched = rm.onlineMeta.FetchedAt
	}
	st.TotalRules = st.BuiltinRules + st.OnlineRules + st.UserRules
	return st
}

// CheckAndFetchOnline 从指定在线服务地址拉取最新规则包（兼容 manifest.json 清单与直连 .json / .json.zst），
// 自动携带 ETag 避免无变更下载，并在校验 SHA256 与结构合法后原子落盘生效。
func (rm *RuleManager) CheckAndFetchOnline(ctx context.Context, feedURL string) (updated bool, version string, err error) {
	feedURL = strings.TrimSpace(feedURL)
	if feedURL == "" {
		return false, "", errors.New("rules feed URL is empty")
	}
	if !strings.HasPrefix(feedURL, "https://") && !strings.HasPrefix(feedURL, "http://") {
		return false, "", errors.New("rules feed URL must use http:// or https://")
	}

	rm.mu.RLock()
	prevETag := rm.onlineMeta.ETag
	prevURL := rm.onlineMeta.FeedURL
	prevVer := rm.onlineMeta.Version
	rm.mu.RUnlock()

	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return false, "", err
	}
	req.Header.Set("User-Agent", "AgentDeck-DiskLens/1.0")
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
		return false, "", fmt.Errorf("rules server returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 24*1024*1024))
	if err != nil {
		return false, "", err
	}
	newETag := strings.TrimSpace(resp.Header.Get("ETag"))

	// 先判断是否为 manifest.json（包含 rules_url 字段）
	var man RulesManifest
	if jerr := json.Unmarshal(body, &man); jerr == nil && strings.TrimSpace(man.RulesURL) != "" {
		if man.SchemaVersion > RulesSchemaVersion {
			return false, "", fmt.Errorf("rules schema v%d requires newer AgentDeck", man.SchemaVersion)
		}
		if prevVer != "" && man.Version != "" && man.Version == prevVer && prevURL == feedURL {
			return false, prevVer, nil
		}
		rReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(man.RulesURL), nil)
		if err != nil {
			return false, "", err
		}
		rReq.Header.Set("User-Agent", "AgentDeck-DiskLens/1.0")
		rResp, err := client.Do(rReq)
		if err != nil {
			return false, "", err
		}
		defer rResp.Body.Close()
		if rResp.StatusCode < 200 || rResp.StatusCode >= 300 {
			return false, "", fmt.Errorf("rules bundle returned HTTP %d", rResp.StatusCode)
		}
		bundleRaw, err := io.ReadAll(io.LimitReader(rResp.Body, 24*1024*1024))
		if err != nil {
			return false, "", err
		}
		sum := sha256.Sum256(bundleRaw)
		gotSHA := hex.EncodeToString(sum[:])
		if wantSHA := strings.ToLower(strings.TrimSpace(man.SHA256)); wantSHA != "" && gotSHA != wantSHA {
			return false, "", fmt.Errorf("rules SHA256 mismatch: got %s want %s", truncateHexPrefix(gotSHA, 12), truncateHexPrefix(wantSHA, 12))
		}
		bundle, err := parseRuleBundleBytes(bundleRaw)
		if err != nil {
			return false, "", err
		}
		if bundle.Version == "" {
			bundle.Version = man.Version
		}
		if err := rm.saveOnlineBundle(bundle, OnlineRulesMeta{
			Version:    bundle.Version,
			FeedURL:    feedURL,
			ETag:       newETag,
			SHA256:     gotSHA,
			FetchedAt:  time.Now(),
			EntryCount: len(bundle.Rules),
		}); err != nil {
			return false, "", err
		}
		return true, bundle.Version, nil
	}

	// 否则按直连规则包（.json 或 .json.zst）解析
	bundle, err := parseRuleBundleBytes(body)
	if err != nil {
		return false, "", err
	}
	sum := sha256.Sum256(body)
	if err := rm.saveOnlineBundle(bundle, OnlineRulesMeta{
		Version:    bundle.Version,
		FeedURL:    feedURL,
		ETag:       newETag,
		SHA256:     hex.EncodeToString(sum[:]),
		FetchedAt:  time.Now(),
		EntryCount: len(bundle.Rules),
	}); err != nil {
		return false, "", err
	}
	return true, bundle.Version, nil
}

// ImportRulesJSON 允许用户直接导入本地 JSON 或 Zstd 压缩规则包
func (rm *RuleManager) ImportRulesJSON(raw []byte) (string, int, error) {
	bundle, err := parseRuleBundleBytes(raw)
	if err != nil {
		return "", 0, err
	}
	if bundle.Version == "" {
		bundle.Version = "imported-" + time.Now().Format("20060102-1504")
	}
	sum := sha256.Sum256(raw)
	if err := rm.saveOnlineBundle(bundle, OnlineRulesMeta{
		Version:    bundle.Version,
		FeedURL:    "local-import",
		SHA256:     hex.EncodeToString(sum[:]),
		FetchedAt:  time.Now(),
		EntryCount: len(bundle.Rules),
	}); err != nil {
		return "", 0, err
	}
	return bundle.Version, len(bundle.Rules), nil
}

// Version 返回规则库单调递增版本号，用于归属引擎缓存失效判定
func (rm *RuleManager) Version() uint64 {
	if rm == nil {
		return 0
	}
	return rm.version.Load()
}

// ClearOnlineRules 清除本地缓存的在线规则，回退至内置基线 + 用户自定义标注
func (rm *RuleManager) ClearOnlineRules() error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.online = nil
	rm.onlineMeta = OnlineRulesMeta{}
	rm.version.Add(1)
	if rm.rulesDir != "" {
		_ = os.Remove(filepath.Join(rm.rulesDir, "disk_rules_online.json"))
		_ = os.Remove(filepath.Join(rm.rulesDir, "disk_rules_meta.json"))
	}
	return nil
}

// AddOrUpdateUserRule 保存用户对某个目录的手动软件归属标注并原子落盘
func (rm *RuleManager) AddOrUpdateUserRule(in UserRuleInput) error {
	osKind := strings.ToLower(strings.TrimSpace(in.OS))
	if osKind != "wsl" {
		osKind = "windows"
	}
	cleanPath := in.Path
	if osKind == "windows" {
		cleanPath = strings.TrimSpace(cleanPath)
	}
	appName := strings.TrimSpace(in.AppName)
	if cleanPath == "" || appName == "" {
		return errors.New("path and software name are required")
	}
	role := in.Role
	if role == "" {
		role = RoleOther
	}
	safety := in.Safety
	if safety == "" {
		safety = SafetyCaution
	}
	cat := strings.TrimSpace(in.Category)
	if cat == "" {
		cat = "tool"
	}

	appID := "user_" + slugifyID(appName)
	// Windows 路径大小写不敏感，WSL/Linux 路径严格区分大小写（避免 /home/u/Data 覆盖 /home/u/data）
	hashKeyPath := cleanPath
	if osKind == "windows" {
		hashKeyPath = strings.ToLower(cleanPath)
	}
	ruleID := "user_rule_" + shortPathHash(osKind+"|"+hashKeyPath)

	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.user.Apps == nil {
		rm.user.Apps = map[string]AppMeta{}
	}
	rm.user.SchemaVersion = RulesSchemaVersion
	rm.user.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	rm.user.Apps[appID] = AppMeta{
		Name:     map[string]string{"en": appName, "zh-Hans": appName},
		Vendor:   strings.TrimSpace(in.Vendor),
		Category: cat,
		Icon:     cat,
	}

	newRule := FolderRule{
		Literal: true,
		ID:      ruleID,
		AppID:   appID,
		OS:      osKind,
		Paths:   []string{cleanPath},
		Role:    role,
		Safety:  safety,
		Note:    map[string]string{"en": strings.TrimSpace(in.Note), "zh-Hans": strings.TrimSpace(in.Note)},
	}
	replaced := false
	for i := range rm.user.Rules {
		if rm.user.Rules[i].ID == ruleID {
			rm.user.Rules[i] = newRule
			replaced = true
			break
		}
	}
	if !replaced {
		rm.user.Rules = append(rm.user.Rules, newRule)
	}
	rm.version.Add(1)
	return rm.persistUserLocked()
}

// ExportUserRulesJSON 导出符合在线规则服务标准的 JSON（便于用户备份或投稿至在线服务）
func (rm *RuleManager) ExportUserRulesJSON() ([]byte, error) {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	bundle := rm.user
	bundle.SchemaVersion = RulesSchemaVersion
	bundle.Rules = append([]FolderRule(nil), rm.user.Rules...)
	for i := range bundle.Rules {
		bundle.Rules[i].Literal = true
	}
	return json.MarshalIndent(bundle, "", "  ")
}

func (rm *RuleManager) saveOnlineBundle(b RuleBundle, meta OnlineRulesMeta) error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.online = &b
	rm.onlineMeta = meta
	rm.version.Add(1)
	if rm.rulesDir == "" {
		return nil
	}
	if err := os.MkdirAll(rm.rulesDir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err := atomicWriteFile(filepath.Join(rm.rulesDir, "disk_rules_online.json"), data); err != nil {
		return err
	}
	mdata, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(rm.rulesDir, "disk_rules_meta.json"), mdata)
}

func (rm *RuleManager) persistUserLocked() error {
	if rm.rulesDir == "" {
		return nil
	}
	if err := os.MkdirAll(rm.rulesDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rm.user, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(rm.rulesDir, "disk_rules_user.json"), data)
}

func parseRuleBundleBytes(raw []byte) (RuleBundle, error) {
	data := raw
	// 自动识别 Zstd 魔数 (28 B5 2F FD)
	if len(data) >= 4 && data[0] == 0x28 && data[1] == 0xB5 && data[2] == 0x2F && data[3] == 0xFD {
		dec, err := zstd.NewReader(nil)
		if err != nil {
			return RuleBundle{}, err
		}
		defer dec.Close()
		out, derr := dec.DecodeAll(data, nil)
		if derr != nil {
			return RuleBundle{}, fmt.Errorf("decompress zstd rules: %w", derr)
		}
		data = out
	}
	var b RuleBundle
	if err := json.Unmarshal(bytes.TrimSpace(data), &b); err != nil {
		return RuleBundle{}, fmt.Errorf("parse rules JSON: %w", err)
	}
	if b.SchemaVersion == 0 {
		b.SchemaVersion = RulesSchemaVersion
	}
	if b.SchemaVersion > RulesSchemaVersion {
		return RuleBundle{}, fmt.Errorf("unsupported rules schema_version %d", b.SchemaVersion)
	}
	if len(b.Rules) == 0 && len(b.Apps) == 0 {
		return RuleBundle{}, errors.New("rules JSON contains no apps or rules")
	}
	if b.Apps == nil {
		b.Apps = map[string]AppMeta{}
	}
	return b, nil
}

func atomicWriteFile(dst string, data []byte) error {
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

func slugifyID(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = shortPathHash(s)
	}
	return out
}

func shortPathHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func truncateHexPrefix(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
