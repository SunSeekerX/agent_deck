package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

// DefaultClaudeDesktop3PProfileID 符合 Claude Desktop configLibrary 严格 UUID 校验（/^[a-f0-9-]{36}$/）的默认配置档 ID
const DefaultClaudeDesktop3PProfileID = "9f3a6d10-4c2b-4a8e-9b71-2d8c5f01a3e9"

// ClaudeDesktop3POptions 控制 Claude Desktop 18.19841.1+ 原生 3P Gateway 配置写入参数
type ClaudeDesktop3POptions struct {
	BaseURL               string
	APIKey                string
	ProfileName           string
	ProfileID             string // 可选：为空时按 ProfileName+BaseURL 生成稳定 UUID 或复用默认 UUID
	DisableAutoModeChecks bool
	EnableArtifacts       bool
	CoworkAllowAllHosts   bool
}

// ClaudeDesktop3PResult 记录一次 Claude Desktop 3P 写入或 1P 还原的落盘与回滚明细
type ClaudeDesktop3PResult struct {
	ConfigDir      string                     `json:"configDir"`
	MainConfigPath string                     `json:"mainConfigPath"`
	MetaPath       string                     `json:"metaPath,omitempty"`
	ProfilePath    string                     `json:"profilePath,omitempty"`
	ProfileID      string                     `json:"profileId,omitempty"`
	MigratedLegacy bool                       `json:"migratedLegacy,omitempty"`
	WrittenPaths   []string                   `json:"writtenPaths,omitempty"`
	BackupPaths    []string                   `json:"backupPaths,omitempty"`
	RollbackFiles  []appcfg.RollbackFileEntry `json:"rollbackFiles,omitempty"`
}

// ResolveClaudeDesktop3PDir 返回目标环境中 Claude Desktop 3P Gateway 配置目录及可能存在的 Windows 旧版目录
func ResolveClaudeDesktop3PDir(env envscan.Environment) (targetDir, legacyDir string) {
	if env.Kind == envscan.KindWindows {
		local := strings.TrimSpace(env.LocalAppDataDir)
		roaming := strings.TrimSpace(env.AppDataDir)
		if local != "" {
			targetDir = filepath.Join(local, "Claude-3p")
		} else if roaming != "" {
			targetDir = filepath.Join(roaming, "Claude-3p")
		} else if env.HomeDir != "" {
			targetDir = filepath.Join(env.HomeDir, "AppData", "Local", "Claude-3p")
		}
		if roaming != "" {
			cand := filepath.Join(roaming, "Claude-3p")
			if !strings.EqualFold(filepath.Clean(cand), filepath.Clean(targetDir)) {
				legacyDir = cand
			}
		}
		return targetDir, legacyDir
	}
	if env.Kind == envscan.KindDarwin {
		return env.JoinAppData("Claude-3p"), ""
	}
	return env.JoinXDGConfig("Claude-3p"), ""
}

// NormalizeClaudeDesktopGatewayBaseURL 规范化 Claude Desktop 3P Gateway 地址（去除尾部斜杠及 /v1，因客户端自动拼接 /v1/messages）
func NormalizeClaudeDesktopGatewayBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, "/")
	low := strings.ToLower(s)
	if strings.HasSuffix(low, "/v1") {
		s = s[:len(s)-3]
		s = strings.TrimRight(s, "/")
	}
	return s
}

// StableClaudeDesktopProfileUUID 根据配置名生成合法且幂等的 UUID（/^[a-f0-9-]{36}$/）
func StableClaudeDesktopProfileUUID(profileName string) string {
	name := strings.TrimSpace(profileName)
	if name == "" || strings.EqualFold(name, "AgentDeck Relay") || strings.EqualFold(name, "Nexus Relay") {
		return DefaultClaudeDesktop3PProfileID
	}
	sum := sha256.Sum256([]byte("agentdeck:claude_desktop_3p:" + strings.ToLower(name)))
	// 设为标准 UUIDv5 位掩码
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	h := hex.EncodeToString(sum[:16])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

// ApplyClaudeDesktop3P 以官方 18.19841.1+ 规范原子写入 Claude Desktop 3P Gateway 配置（含旧目录温柔迁移与写前快照）
func ApplyClaudeDesktop3P(env envscan.Environment, opts ClaudeDesktop3POptions, snapDir string, maxSnaps int) (ClaudeDesktop3PResult, error) {
	res, err := applyClaudeDesktop3P(env, opts, snapDir, maxSnaps)
	if err != nil {
		partial, failure := rollbackQuickstartResult(QuickstartApplyResult{TargetID: "claude_desktop", WrittenPaths: res.WrittenPaths, BackupPaths: res.BackupPaths, RollbackFiles: res.RollbackFiles}, err)
		res.WrittenPaths, res.BackupPaths, res.RollbackFiles = partial.WrittenPaths, partial.BackupPaths, partial.RollbackFiles
		return res, failure
	}
	return res, nil
}

func applyClaudeDesktop3P(env envscan.Environment, opts ClaudeDesktop3POptions, snapDir string, maxSnaps int) (ClaudeDesktop3PResult, error) {
	baseURL := NormalizeClaudeDesktopGatewayBaseURL(opts.BaseURL)
	if baseURL == "" || (!strings.HasPrefix(strings.ToLower(baseURL), "http://") && !strings.HasPrefix(strings.ToLower(baseURL), "https://")) {
		return ClaudeDesktop3PResult{}, i18n.NewError("t_err_quickstart_invalid_base_url", "Base URL must start with http:// or https://", nil, nil)
	}
	apiKey := strings.TrimSpace(opts.APIKey)
	if apiKey == "" {
		return ClaudeDesktop3PResult{}, i18n.NewError("t_err_quickstart_api_key_empty", "API key cannot be empty", nil, nil)
	}

	targetDir, legacyDir := ResolveClaudeDesktop3PDir(env)
	if targetDir == "" {
		return ClaudeDesktop3PResult{}, i18n.NewError("t_err_mapper_config_path_empty", "Configuration file path cannot be empty", nil, nil)
	}

	res := ClaudeDesktop3PResult{
		ConfigDir:      targetDir,
		MainConfigPath: filepath.Join(targetDir, "claude_desktop_config.json"),
		MetaPath:       filepath.Join(targetDir, "configLibrary", "_meta.json"),
	}

	// 若 Windows 存在旧版 %APPDATA%\Claude-3p 且新版 %LOCALAPPDATA%\Claude-3p 尚不存在，先温柔复制关键配置避免阻断用户已有数据
	if legacyDir != "" {
		if _, err := os.Stat(targetDir); os.IsNotExist(err) {
			if info, lerr := os.Stat(legacyDir); lerr == nil && info.IsDir() {
				if copyClaudeDesktopLegacyConfig(legacyDir, targetDir) == nil {
					res.MigratedLegacy = true
				}
			}
		}
	}

	profileName := strings.TrimSpace(opts.ProfileName)
	if profileName == "" {
		profileName = "AgentDeck Relay"
	}
	profileID := strings.TrimSpace(opts.ProfileID)
	if !isValidUUID36(profileID) {
		profileID = StableClaudeDesktopProfileUUID(profileName)
	}
	res.ProfileID = profileID
	res.ProfilePath = filepath.Join(targetDir, "configLibrary", profileID+".json")

	// 1. 解析并保留现有主配置、_meta.json 与已存在同名 profile（损坏 JSON 严格报错不静默覆盖）
	mainObj, err := parseExistingJSONObjectOrEmpty(res.MainConfigPath)
	if err != nil {
		return res, i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse claude_desktop_config.json", nil, err)
	}
	metaObj, err := parseExistingJSONObjectOrEmpty(res.MetaPath)
	if err != nil {
		return res, i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse configLibrary/_meta.json", nil, err)
	}
	profileObj, err := parseExistingJSONObjectOrEmpty(res.ProfilePath)
	if err != nil {
		return res, i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse Claude Desktop 3P profile", nil, err)
	}

	// 2. 合并官方 18.19841.1+ 3P Gateway Profile 字段（保留用户原有其他字段）
	profileObj["inferenceProvider"] = "gateway"
	profileObj["inferenceCredentialKind"] = "static"
	profileObj["inferenceGatewayBaseUrl"] = baseURL
	profileObj["inferenceGatewayApiKey"] = apiKey
	profileObj["inferenceGatewayAuthScheme"] = "bearer"
	profileObj["inferenceGatewayAutoModeServerChecks"] = !opts.DisableAutoModeChecks
	profileObj["artifactsEnabled"] = opts.EnableArtifacts
	profileObj["artifactsDesignEnabled"] = opts.EnableArtifacts
	profileObj["artifactsSlidesEnabled"] = opts.EnableArtifacts
	if opts.CoworkAllowAllHosts {
		profileObj["coworkEgressAllowedHosts"] = []string{"*"}
	}

	// 3. 更新 _meta.json（保留其他配置档，更新/追加当前配置档，清除 hybridPointer）
	var entries []any
	if rawEntries, ok := metaObj["entries"].([]any); ok {
		for _, item := range rawEntries {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if id, _ := m["id"].(string); strings.EqualFold(strings.TrimSpace(id), profileID) {
				continue
			}
			entries = append(entries, m)
		}
	}
	entries = append(entries, map[string]any{
		"id":   profileID,
		"name": profileName,
	})
	metaObj["appliedId"] = profileID
	delete(metaObj, "hybridPointer")
	metaObj["entries"] = entries

	// 4. 更新主配置 deploymentMode = "3p"（原样保留 mcpServers 等其他字段）
	mainObj["deploymentMode"] = "3p"

	// 5. 严格按顺序原子落盘：profile -> _meta -> claude_desktop_config.json
	writeSteps := []struct {
		path string
		obj  map[string]any
	}{
		{res.ProfilePath, profileObj},
		{res.MetaPath, metaObj},
		{res.MainConfigPath, mainObj},
	}
	for _, ws := range writeSteps {
		out, merr := marshalPrettyJSON(ws.obj)
		if merr != nil {
			return res, merr
		}
		rb, werr := saveRawConfigWithRollback("claude_desktop", ws.path, formats.FormatJSON, out, snapDir, maxSnaps)
		if werr != nil {
			return res, werr
		}
		res.WrittenPaths = append(res.WrittenPaths, ws.path)
		if rb.SnapshotPath != "" {
			res.BackupPaths = append(res.BackupPaths, rb.SnapshotPath)
		}
		res.RollbackFiles = append(res.RollbackFiles, rb)
	}
	return res, nil
}

// RestoreClaudeDesktop1P 一键将 Claude Desktop 切回官方 1P 模式（仅修改 deploymentMode，无损保留 MCP 与已存配置档）
func RestoreClaudeDesktop1P(env envscan.Environment, snapDir string, maxSnaps int) (ClaudeDesktop3PResult, error) {
	targetDir, _ := ResolveClaudeDesktop3PDir(env)
	if targetDir == "" {
		return ClaudeDesktop3PResult{}, i18n.NewError("t_err_mapper_config_path_empty", "Configuration file path cannot be empty", nil, nil)
	}
	mainPath := filepath.Join(targetDir, "claude_desktop_config.json")
	res := ClaudeDesktop3PResult{
		ConfigDir:      targetDir,
		MainConfigPath: mainPath,
	}
	mainObj, err := parseExistingJSONObjectOrEmpty(mainPath)
	if err != nil {
		return res, i18n.NewError("t_err_mapper_claude_parse_failed", "Failed to parse claude_desktop_config.json", nil, err)
	}
	mainObj["deploymentMode"] = "1p"
	out, err := marshalPrettyJSON(mainObj)
	if err != nil {
		return res, err
	}
	rb, err := saveRawConfigWithRollback("claude_desktop", mainPath, formats.FormatJSON, out, snapDir, maxSnaps)
	if err != nil {
		return res, err
	}
	res.WrittenPaths = append(res.WrittenPaths, mainPath)
	if rb.SnapshotPath != "" {
		res.BackupPaths = append(res.BackupPaths, rb.SnapshotPath)
	}
	res.RollbackFiles = append(res.RollbackFiles, rb)
	return res, nil
}

func parseExistingJSONObjectOrEmpty(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	// 兼容 UTF-8 BOM
	text := strings.TrimSpace(strings.TrimPrefix(string(raw), "\xef\xbb\xbf"))
	if text == "" {
		return map[string]any{}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(text), &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return obj, nil
}

func isValidUUID36(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, ch := range s {
		switch i {
		case 8, 13, 18, 23:
			if ch != '-' {
				return false
			}
		default:
			if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
				return false
			}
		}
	}
	return true
}

func copyClaudeDesktopLegacyConfig(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	// 仅迁移核心配置文件与 configLibrary，绝不删除原目录
	copyFile := func(src, dst string) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	}
	mainSrc := filepath.Join(srcDir, "claude_desktop_config.json")
	if info, err := os.Stat(mainSrc); err == nil && !info.IsDir() {
		_ = copyFile(mainSrc, filepath.Join(dstDir, "claude_desktop_config.json"))
	}
	libSrc := filepath.Join(srcDir, "configLibrary")
	if entries, err := os.ReadDir(libSrc); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			_ = copyFile(filepath.Join(libSrc, e.Name()), filepath.Join(dstDir, "configLibrary", e.Name()))
		}
	}
	return nil
}
