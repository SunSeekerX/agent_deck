package registry

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
)

const (
	configProfilesFileName = "config_profiles.vault"
	configProfilesDomain   = "agent_deck.config_profiles.v1"
)

var (
	configProfilesMu   sync.Mutex
	profileWriteFileFn = appcfg.AtomicWriteFile
)

type configProfilesDisk struct {
	Version  int             `json:"version"`
	Profiles []ConfigProfile `json:"profiles"`
}

func configProfilesVaultPath(dataDir string) (string, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		d, err := appcfg.DefaultDir()
		if err != nil {
			return "", err
		}
		dir = d
	}
	return filepath.Join(dir, "profiles", configProfilesFileName), nil
}

// ProfileTargetFiles 返回某个 Agent 纳入「完整配置方案」快照的核心可编辑配置文件与 OAuth 认证凭据集合：
// 始终包含主配置文件及官方 OAuth 登录凭据（如 Gemini oauth_creds.json / google_accounts.json、Claude .credentials.json / oauthAccount 补丁等），
// 跳过独立 Rules 与非主 MCP 文件以避免切换方案时误覆盖规则或 MCP 清单。
func ProfileTargetFiles(agent DiscoveredAgent) []DiscoveredFile {
	out := make([]DiscoveredFile, 0, len(agent.Files)+3)
	seen := make(map[string]bool, len(agent.Files)+3)
	for _, f := range agent.Files {
		if !f.Spec.Editable || strings.TrimSpace(f.AbsPath) == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(f.Spec.Role))
		if !f.Spec.Primary && (role == "rules" || role == "mcp") {
			continue
		}
		key := cleanComparePath(f.AbsPath)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	for _, extra := range profileOAuthExtraFiles(agent) {
		key := cleanComparePath(extra.AbsPath)
		if extra.Spec.Role == "claude_oauth_patch" {
			key = "patch::claude_oauth::" + key
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, extra)
	}
	return out
}

func profileOAuthExtraFiles(agent DiscoveredAgent) []DiscoveredFile {
	home := strings.TrimSpace(agent.Env.HomeDir)
	if home == "" || isRemoteProfilePath(home) {
		return nil
	}
	mk := func(role, label, relPath, absPath string, fmtType formats.Format) DiscoveredFile {
		return DiscoveredFile{
			Spec: ConfigFileSpec{
				Role:            role,
				Label:           label,
				RelPath:         relPath,
				Format:          fmtType,
				Editable:        true,
				ContainsSecrets: true,
			},
			AbsPath: absPath,
			Format:  fmtType,
		}
	}
	drv, ok := contract.DefaultRegistry.LookupOAuthAccount(agent.Spec.ID)
	if !ok {
		return nil
	}
	slots := drv.ProfileOAuthSlots()
	if len(slots) == 0 {
		return nil
	}
	var extras []DiscoveredFile
	for _, slot := range slots {
		pathParts := strings.Split(slot.Path, "/")
		var absPath string
		switch slot.BaseDir {
		case "xdg_data":
			absPath = agent.Env.JoinXDGData(pathParts...)
		case "xdg_config":
			absPath = agent.Env.JoinXDGConfig(pathParts...)
		case "appdata":
			absPath = agent.Env.JoinAppData(pathParts...)
		default:
			absPath = agent.Env.JoinHome(pathParts...)
		}
		if strings.TrimSpace(absPath) == "" {
			continue
		}
		fmtType := formats.Format(slot.Format)
		if fmtType == "" {
			fmtType = formats.FormatJSON
		}
		extras = append(extras, mk(slot.Role, slot.Label, slot.RelPath, absPath, fmtType))
	}
	return extras
}

func readClaudeOAuthPatchJSON(absPath string) (string, bool, error) {
	raw, err := readFileTrimBOM(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "", false, nil
	}
	var top map[string]json.RawMessage
	if uerr := json.Unmarshal(raw, &top); uerr != nil {
		return "", false, uerr
	}
	oaRaw, ok := top["oauthAccount"]
	trimmed := strings.TrimSpace(string(oaRaw))
	if !ok || trimmed == "" || trimmed == "null" {
		return "", false, nil
	}
	return trimmed, true, nil
}

func buildRemovedClaudeOAuthBytes(absPath string) ([]byte, bool, error) {
	raw, err := readFileTrimBOM(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, false, nil
	}
	var top map[string]json.RawMessage
	if uerr := json.Unmarshal(raw, &top); uerr != nil {
		return nil, false, uerr
	}
	if _, ok := top["oauthAccount"]; !ok {
		return nil, false, nil
	}
	delete(top, "oauthAccount")
	out, merr := json.MarshalIndent(top, "", "  ")
	if merr != nil {
		return nil, false, merr
	}
	return append(out, '\n'), true, nil
}

func normalizeLineEndings(s string) string {
	s = strings.TrimPrefix(s, "\uFEFF")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return s
}

func profileFileStableKey(f ConfigProfileFile) string {
	if role := strings.ToLower(strings.TrimSpace(f.Role)); role != "" {
		return role
	}
	return strings.ToLower(filepath.ToSlash(strings.TrimSpace(f.RelPath)))
}

// ComputeConfigFilesFingerprint 对一组配置方案文件计算稳定非敏感内容指纹（SHA-256 前 16 位）
func ComputeConfigFilesFingerprint(files []ConfigProfileFile) string {
	if len(files) == 0 {
		return ""
	}
	copied := append([]ConfigProfileFile(nil), files...)
	sort.Slice(copied, func(i, j int) bool {
		ki, kj := profileFileStableKey(copied[i]), profileFileStableKey(copied[j])
		if ki != kj {
			return ki < kj
		}
		return copied[i].RelPath < copied[j].RelPath
	})
	h := sha256.New()
	for _, f := range copied {
		_, _ = h.Write([]byte(profileFileStableKey(f)))
		_, _ = h.Write([]byte{0})
		if f.Exists {
			_, _ = h.Write([]byte{'1'})
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(normalizeLineEndings(f.Content)))
		} else {
			_, _ = h.Write([]byte{'0'})
		}
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// ComputeAgentConfigFingerprint 即时读取目标 Agent 磁盘配置文件集合并计算当前内容指纹
func ComputeAgentConfigFingerprint(agent DiscoveredAgent) string {
	fp, _ := computeAgentConfigFingerprints(agent)
	return fp
}

func RefreshAgentConfigFingerprint(agent *DiscoveredAgent) {
	agent.ConfigFingerprint, agent.ConfigFileFingerprints = computeAgentConfigFingerprints(*agent)
}

func computeAgentConfigFingerprints(agent DiscoveredAgent) (string, map[string]string) {
	oauthSwitchMu.RLock()
	defer oauthSwitchMu.RUnlock()
	targets, resolveErr := resolvedProfileTargets(agent, nil)
	if resolveErr != nil {
		return "", nil
	}
	if len(targets) == 0 {
		return "", nil
	}
	bundle := make([]ConfigProfileFile, 0, len(targets))
	for _, f := range targets {
		if isRemoteProfilePath(f.AbsPath) {
			return "", nil
		}
		pf := ConfigProfileFile{
			Role:    f.Spec.Role,
			Label:   f.Spec.Label,
			RelPath: f.Spec.RelPath,
			Format:  effectiveDiscoveredFormat(f),
		}
		if f.Spec.Role == "claude_oauth_patch" {
			if patchContent, ok, rerr := readClaudeOAuthPatchJSON(f.AbsPath); rerr == nil {
				pf.Exists = ok
				pf.Content = patchContent
			} else {
				return "", nil
			}
			bundle = append(bundle, pf)
			continue
		}
		raw, err := readProfileTarget(f)
		if err == nil {
			pf.Exists = true
			pf.Content = string(raw)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		bundle = append(bundle, pf)
	}
	hashes := make(map[string]string, len(bundle))
	for _, f := range bundle {
		hashes[profileFileStableKey(f)] = ComputeConfigFilesFingerprint([]ConfigProfileFile{f})
	}
	return ComputeConfigFilesFingerprint(bundle), hashes
}

// SuggestProfileName 按 Agent 当前端点、网关与 OAuth 状态生成贴合语义的默认方案名称
func SuggestProfileName(agent DiscoveredAgent) string {
	if agent.Visual.GatewayActive {
		return i18n.Lookup("t_profiles_suggest_gateway", "AgentDeck 本地网关")
	}
	base := strings.TrimSpace(agent.Visual.BaseURL)
	if base == "" {
		if agent.OAuth != nil && agent.OAuth.Active {
			return i18n.Lookup("t_profiles_suggest_official_oauth", "官方账号默认")
		}
		return i18n.Lookup("t_profiles_suggest_official", "官方默认")
	}
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return i18n.Lookup("t_profiles_suggest_custom", "自定义配置")
}

// ListConfigProfiles 读取本机加密保存的全部配置文件方案（按最近使用/更新时间倒序）
func ListConfigProfiles(dataDir string) ([]ConfigProfile, error) {
	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	return listConfigProfilesLocked(dataDir)
}

func listConfigProfilesLocked(dataDir string) ([]ConfigProfile, error) {
	vp, err := configProfilesVaultPath(dataDir)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(vp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, i18n.NewError("t_err_profiles_read_vault", "Failed to read config profiles vault", nil, err)
	}
	plain, err := secretvault.UnprotectWithDomain(strings.TrimSpace(string(raw)), configProfilesDomain)
	if err != nil {
		return nil, i18n.NewError("t_err_profiles_decrypt_vault", "Failed to decrypt config profiles vault", nil, err)
	}
	var disk configProfilesDisk
	if err := json.Unmarshal([]byte(plain), &disk); err != nil {
		return nil, i18n.NewError("t_err_profiles_parse_vault", "Failed to parse config profiles vault", nil, err)
	}
	for i := range disk.Profiles {
		populateConfigProfileFileHashes(&disk.Profiles[i])
	}
	sortConfigProfiles(disk.Profiles)
	return disk.Profiles, nil
}

func saveConfigProfilesLocked(dataDir string, list []ConfigProfile) error {
	vp, err := configProfilesVaultPath(dataDir)
	if err != nil {
		return err
	}
	sortConfigProfiles(list)
	payload, err := json.Marshal(configProfilesDisk{
		Version:  1,
		Profiles: list,
	})
	if err != nil {
		return err
	}
	enc, err := secretvault.ProtectWithDomain(string(payload), configProfilesDomain)
	if err != nil {
		return i18n.NewError("t_err_profiles_encrypt_vault", "Failed to encrypt config profiles vault", nil, err)
	}
	if err := appcfg.AtomicWriteFile(vp, []byte(enc), 0o600); err != nil {
		return err
	}
	InvalidateAgentFileCache(vp)
	return nil
}

func sortConfigProfiles(list []ConfigProfile) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].EnvID != list[j].EnvID {
			return list[i].EnvID < list[j].EnvID
		}
		if list[i].AgentID != list[j].AgentID {
			return list[i].AgentID < list[j].AgentID
		}
		oi, oj := list[i].SortOrder, list[j].SortOrder
		if oi > 0 && oj > 0 && oi != oj {
			return oi < oj
		}
		if oi > 0 && oj <= 0 {
			return true
		}
		if oi <= 0 && oj > 0 {
			return false
		}
		// 无显式排序号时按创建顺序稳定排列，严禁在点击切换方案后重排跳动位置
		if !list[i].SavedAt.Equal(list[j].SavedAt) {
			return list[i].SavedAt.Before(list[j].SavedAt)
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
}

func nextProfileSortOrderLocked(list []ConfigProfile, envID, agentID string) int {
	maxOrder := 0
	count := 0
	for _, p := range list {
		if strings.EqualFold(p.EnvID, envID) && strings.EqualFold(p.AgentID, agentID) {
			count++
			if p.SortOrder > maxOrder {
				maxOrder = p.SortOrder
			}
		}
	}
	if maxOrder >= count {
		return maxOrder + 1
	}
	return count + 1
}

// ReorderConfigProfiles 按用户指定的有序 ID 列表持久化同一 (Env, Agent) 下的配置方案展示顺序
func ReorderConfigProfiles(dataDir, envID, agentID string, orderedIDs []string) ([]ConfigProfile, error) {
	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return nil, err
	}
	rank := make(map[string]int, len(orderedIDs))
	for idx, id := range orderedIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			if _, exists := rank[trimmed]; !exists {
				rank[trimmed] = idx + 1
			}
		}
	}
	nextTail := len(rank) + 1
	for i := range list {
		if !strings.EqualFold(list[i].EnvID, envID) || !strings.EqualFold(list[i].AgentID, agentID) {
			continue
		}
		if r, ok := rank[list[i].ID]; ok {
			list[i].SortOrder = r
		} else {
			list[i].SortOrder = nextTail
			nextTail++
		}
	}
	if err := saveConfigProfilesLocked(dataDir, list); err != nil {
		return nil, err
	}
	return list, nil
}

// UpstreamProfileInput 描述快速新建或原地更新上游/中转/官方配置方案的输入参数
type UpstreamProfileInput struct {
	Name                    string
	Note                    string
	BaseURL                 string
	APIKey                  string
	Model                   string
	FastModel               string
	SonnetModel             string
	OpusModel               string
	HaikuModel              string
	SubagentModel           string
	ReasoningModel          string
	WireAPI                 string
	AuthMode                string
	OfficialDefault         bool
	AuthEdited              bool
	ModelContextWindow      string
	ContextWindowEdited     bool
	CodexCatalogURL         string
	CodexCatalogUnsupported bool
	UseOnlineCatalog        bool
}

// IsDifferentUpstreamEndpoint 判断两个端点地址是否指向不同的上游服务（用于防止更换上游时误覆写原配置方案）
func IsDifferentUpstreamEndpoint(beforeURL, afterURL string) bool {
	b := strings.TrimRight(strings.TrimSpace(beforeURL), "/")
	a := strings.TrimRight(strings.TrimSpace(afterURL), "/")
	if b == "" && a == "" {
		return false
	}
	if b == "" || a == "" {
		return true
	}
	isLocalGW := func(raw string) bool {
		return LooksLikeLocalGatewayEndpoint(raw, "", "", "") || isGatewayEndpoint(raw, "")
	}
	if isLocalGW(b) != isLocalGW(a) {
		return true
	}
	if strings.EqualFold(b, a) {
		return false
	}
	ub, errB := url.Parse(b)
	ua, errA := url.Parse(a)
	if errB == nil && errA == nil && ub.Host != "" && ua.Host != "" {
		return !strings.EqualFold(ub.Scheme, ua.Scheme) || !strings.EqualFold(ub.Host, ua.Host)
	}
	return true
}

// ReadConfigProfileVisual 仅在内存中解析已保存配置方案的可视化连接与模型字段（零磁盘 I/O）
func ReadConfigProfileVisual(agent DiscoveredAgent, profile ConfigProfile) VisualConfig {
	targets := configDraftTargets(agent)
	contents := make(map[string]string, len(profile.Files))
	for _, pf := range profile.Files {
		if !pf.Exists {
			continue
		}
		if df, ok := matchProfileFileTarget(pf, targets); ok && strings.TrimSpace(df.AbsPath) != "" {
			contents[df.AbsPath] = pf.Content
		}
	}
	var v VisualConfig
	if len(contents) > 0 {
		if draft, err := NewMemoryConfigDraft(agent, contents); err == nil {
			if parsed, verr := draft.Visual(); verr == nil {
				v = parsed
			}
		}
	}
	if strings.TrimSpace(v.Model) == "" {
		v.Model = strings.TrimSpace(profile.Model)
	}
	if strings.TrimSpace(v.BaseURL) == "" {
		v.BaseURL = strings.TrimSpace(profile.BaseURL)
	}
	if strings.EqualFold(strings.TrimSpace(profile.Kind), "gateway") {
		v.GatewayActive = true
	}
	return v
}

func sameProfileAuthMode(agentID, a, b string) bool {
	norm := func(raw string) string {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "api-key" || s == "apikey" {
			return "api_key"
		}
		return s
	}
	if strings.EqualFold(strings.TrimSpace(agentID), "codex") || strings.EqualFold(strings.TrimSpace(agentID), "codex_desktop") {
		return normalizeCodexAuthMode(a) == normalizeCodexAuthMode(b)
	}
	return norm(a) == norm(b)
}

func findProfileFileForTarget(target DiscoveredFile, files []ConfigProfileFile, used []bool) (ConfigProfileFile, bool) {
	role := strings.ToLower(strings.TrimSpace(target.Spec.Role))
	rel := strings.ToLower(filepath.ToSlash(strings.TrimSpace(target.Spec.RelPath)))
	if role != "" {
		for i, pf := range files {
			if used[i] {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(pf.Role), role) {
				used[i] = true
				return pf, true
			}
		}
	}
	if rel != "" {
		for i, pf := range files {
			if used[i] {
				continue
			}
			if strings.EqualFold(filepath.ToSlash(strings.TrimSpace(pf.RelPath)), rel) {
				used[i] = true
				return pf, true
			}
		}
	}
	return ConfigProfileFile{}, false
}

// UpdateUpstreamConfigProfile 在隔离临时目录中基于已有方案自身文件快照原地补丁更新配置内容与元数据，
// 保留原方案 ID、排序位置、注释与无关字段；更换上游且未显式提供新凭据时不自动复用旧密钥。
func UpdateUpstreamConfigProfile(dataDir, profileID string, agent DiscoveredAgent, input UpstreamProfileInput) (ConfigProfile, error) {
	if strings.TrimSpace(profileID) == "" {
		return ConfigProfile{}, i18n.NewError("t_err_profiles_not_found", "Config profile not found", nil, os.ErrNotExist)
	}

	configProfilesMu.Lock()
	existingList, err := listConfigProfilesLocked(dataDir)
	configProfilesMu.Unlock()
	if err != nil {
		return ConfigProfile{}, err
	}
	var existing ConfigProfile
	found := false
	for _, p := range existingList {
		if p.ID == profileID {
			existing = p
			found = true
			break
		}
	}
	if !found {
		return ConfigProfile{}, i18n.NewError("t_err_profiles_not_found", "Config profile not found", nil, os.ErrNotExist)
	}
	if !strings.EqualFold(existing.AgentID, agent.Spec.ID) || !strings.EqualFold(existing.EnvID, agent.Env.ID) {
		return ConfigProfile{}, i18n.NewError("t_err_profiles_target_mismatch", "Config profile belongs to a different agent or environment", nil, nil)
	}

	trimmedName := strings.TrimSpace(input.Name)
	if trimmedName == "" {
		if input.OfficialDefault {
			trimmedName = i18n.Lookup("t_profiles_suggest_official", "官方默认")
		} else if h := extractHostLabel(input.BaseURL); h != "" {
			trimmedName = h
		} else {
			trimmedName = strings.TrimSpace(existing.Name)
		}
	}
	if trimmedName == "" {
		return ConfigProfile{}, i18n.NewError("t_err_profiles_name_required", "Profile name cannot be empty", nil, nil)
	}

	targets := ProfileTargetFiles(agent)
	for _, f := range targets {
		if isRemoteProfilePath(f.AbsPath) {
			return ConfigProfile{}, i18n.NewError(
				"t_err_profiles_remote_unsupported",
				"Remote SFTP config profiles are not supported for local switching",
				nil,
				nil,
			)
		}
	}
	if len(targets) == 0 {
		return RenameConfigProfile(dataDir, profileID, trimmedName, input.Note)
	}

	tmpRoot, err := appcfg.MkdirTemp("agentdeck_prof_edit_*")
	if err != nil {
		return ConfigProfile{}, err
	}
	defer os.RemoveAll(tmpRoot)

	cfgDir := filepath.Join(tmpRoot, "cfg")
	snapDir := filepath.Join(tmpRoot, "snaps")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return ConfigProfile{}, err
	}

	shadowFiles := make([]DiscoveredFile, len(targets))
	usedRel := make(map[string]bool, len(targets))
	usedExisting := make([]bool, len(existing.Files))
	shadowPrimary := ""
	for i, f := range targets {
		relName := filepath.Clean(filepath.FromSlash(strings.TrimSpace(f.Spec.RelPath)))
		if relName == "" || relName == "." || filepath.IsAbs(relName) || strings.HasPrefix(relName, "..") {
			relName = filepath.Base(f.AbsPath)
		}
		if relName == "" || relName == "." || usedRel[strings.ToLower(relName)] {
			relName = fmt.Sprintf("file_%d_%s", i, filepath.Base(f.AbsPath))
		}
		usedRel[strings.ToLower(relName)] = true

		dstPath := filepath.Join(cfgDir, relName)
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			return ConfigProfile{}, err
		}
		sf := f
		sf.AbsPath = dstPath
		sf.Exists = false
		if pf, matched := findProfileFileForTarget(f, existing.Files, usedExisting); matched && pf.Exists {
			if werr := os.WriteFile(dstPath, []byte(pf.Content), 0o600); werr != nil {
				return ConfigProfile{}, werr
			}
			sf.Exists = true
		}
		if f.Spec.Primary && shadowPrimary == "" {
			shadowPrimary = dstPath
		}
		shadowFiles[i] = sf
	}
	if shadowPrimary == "" && len(shadowFiles) > 0 {
		shadowPrimary = shadowFiles[0].AbsPath
	}

	var preservedExtras []ConfigProfileFile
	for i, pf := range existing.Files {
		if !usedExisting[i] {
			preservedExtras = append(preservedExtras, pf)
		}
	}

	shadowAgent := agent
	shadowAgent.Files = shadowFiles
	shadowAgent.PrimaryConfigPath = shadowPrimary

	prevVisual := ReadVisualConfig(shadowAgent)
	prevHasClaudeCloud := strings.EqualFold(agent.Spec.ID, "claude") && HasClaudeCloudTrack(prevVisual.ExtraEnv)
	prevOfficial := strings.TrimSpace(prevVisual.BaseURL) == "" && strings.EqualFold(strings.TrimSpace(existing.Kind), "official") && !prevHasClaudeCloud
	prevURL := strings.TrimSpace(prevVisual.BaseURL)
	nextURL := strings.TrimSpace(input.BaseURL)
	if input.OfficialDefault {
		nextURL = ""
	}
	urlChanged := prevURL != nextURL
	upstreamChanged := IsDifferentUpstreamEndpoint(prevURL, nextURL)
	apiKeyChanged := strings.TrimSpace(input.APIKey) != strings.TrimSpace(prevVisual.APIKey)
	authModeChanged := strings.TrimSpace(input.AuthMode) != "" && !sameProfileAuthMode(agent.Spec.ID, input.AuthMode, prevVisual.AuthMode)
	authChanged := input.AuthEdited || apiKeyChanged || authModeChanged
	officialSwitched := (input.OfficialDefault != prevOfficial && (input.OfficialDefault || nextURL != "")) && !(input.OfficialDefault && prevHasClaudeCloud && !authChanged)
	modelChanged := strings.TrimSpace(input.Model) != strings.TrimSpace(prevVisual.Model)
	fastChanged := strings.TrimSpace(input.FastModel) != strings.TrimSpace(prevVisual.FastModel)
	wireChanged := strings.TrimSpace(input.WireAPI) != "" && !strings.EqualFold(strings.TrimSpace(input.WireAPI), strings.TrimSpace(prevVisual.WireAPI))
	slotChanged := (strings.TrimSpace(input.SonnetModel) != "" && strings.TrimSpace(input.SonnetModel) != strings.TrimSpace(prevVisual.SonnetModel)) ||
		(strings.TrimSpace(input.OpusModel) != "" && strings.TrimSpace(input.OpusModel) != strings.TrimSpace(prevVisual.OpusModel)) ||
		(strings.TrimSpace(input.HaikuModel) != "" && strings.TrimSpace(input.HaikuModel) != strings.TrimSpace(prevVisual.HaikuModel)) ||
		(strings.TrimSpace(input.SubagentModel) != "" && strings.TrimSpace(input.SubagentModel) != strings.TrimSpace(prevVisual.SubagentModel)) ||
		(strings.TrimSpace(input.ReasoningModel) != "" && strings.TrimSpace(input.ReasoningModel) != strings.TrimSpace(prevVisual.ReasoningModel))

	contextWindowChanged := (input.ContextWindowEdited || strings.TrimSpace(input.ModelContextWindow) != "") &&
		strings.TrimSpace(input.ModelContextWindow) != strings.TrimSpace(prevVisual.ModelContextWindow)

	// 仅修改名称/备注时原样保留全部配置文件快照与指纹，避免无谓重排或丢失特殊格式
	if !urlChanged && !officialSwitched && !authChanged && !modelChanged && !fastChanged && !wireChanged && !slotChanged && !contextWindowChanged && !input.UseOnlineCatalog {
		return RenameConfigProfile(dataDir, profileID, trimmedName, input.Note)
	}

	visual := prevVisual
	visual.Model = strings.TrimSpace(input.Model)
	visual.FastModel = strings.TrimSpace(input.FastModel)
	if sm := strings.TrimSpace(input.SonnetModel); sm != "" {
		visual.SonnetModel = sm
	}
	if om := strings.TrimSpace(input.OpusModel); om != "" {
		visual.OpusModel = om
	}
	if hm := strings.TrimSpace(input.HaikuModel); hm != "" {
		visual.HaikuModel = hm
	}
	if sub := strings.TrimSpace(input.SubagentModel); sub != "" {
		visual.SubagentModel = sub
	}
	if rm := strings.TrimSpace(input.ReasoningModel); rm != "" {
		visual.ReasoningModel = rm
	}
	if w := strings.TrimSpace(input.WireAPI); w != "" {
		visual.WireAPI = w
	}
	if input.ContextWindowEdited || contextWindowChanged {
		visual.ModelContextWindow = strings.TrimSpace(input.ModelContextWindow)
		visual.ContextWindowEdited = true
	}
	visual.CodexCatalogURL = strings.TrimSpace(input.CodexCatalogURL)
	visual.CodexCatalogUnsupported = input.CodexCatalogUnsupported
	visual.UseOnlineCatalog = input.UseOnlineCatalog

	isCodex := strings.EqualFold(agent.Spec.ID, "codex") || strings.EqualFold(agent.Spec.ID, "codex_desktop")
	isGemini := strings.EqualFold(agent.Spec.ID, "gemini")
	if input.OfficialDefault {
		if (prevHasClaudeCloud && !authChanged) || (prevOfficial && !urlChanged && !authChanged) {
			// Claude 云托管（Bedrock/Vertex/Foundry）或已是官方默认方案且仅修改模型/元数据时，保留原认证轨道
			visual.ReplaceProviderAuth = false
		} else {
			visual.ReplaceProviderAuth = true
			visual.BaseURL = ""
			visual.GatewayActive = false
			if strings.EqualFold(agent.Spec.ID, "claude") {
				visual.ExtraEnv = clearClaudeCloudTrackInExtraEnv(visual.ExtraEnv)
			}
			if isGemini {
				visual.ExtraEnv = clearGeminiAuthKeysInExtraEnv(visual.ExtraEnv)
			}
			if isCodex {
				visual.AuthMode = strings.TrimSpace(input.AuthMode)
				visual.APIKey = strings.TrimSpace(input.APIKey)
			} else {
				visual.APIKey = ""
				visual.AuthMode = defaultOfficialAuthMode(agent.Spec.ID)
			}
		}
	} else {
		visual.BaseURL = strings.TrimSpace(input.BaseURL)
		if upstreamChanged {
			visual.ReplaceProviderAuth = true
			if strings.EqualFold(agent.Spec.ID, "claude") {
				visual.ExtraEnv = clearClaudeCloudTrackInExtraEnv(visual.ExtraEnv)
			}
			if isGemini {
				visual.ExtraEnv = clearGeminiAuthKeysInExtraEnv(visual.ExtraEnv)
			}
			if !authChanged {
				// 更换上游且未明确提供新密钥或选择 OAuth 时，不自动复用旧凭据
				visual.APIKey = ""
				if isCodex {
					visual.AuthMode = "none"
				} else {
					visual.AuthMode = ""
				}
				if strings.EqualFold(agent.Spec.ID, "grokbuild") {
					visual.ExtraEnv = nil
				}
			} else {
				visual.APIKey = strings.TrimSpace(input.APIKey)
				if am := strings.TrimSpace(input.AuthMode); am != "" {
					visual.AuthMode = am
				} else if visual.APIKey != "" {
					visual.AuthMode = defaultAPIKeyAuthMode(agent.Spec.ID)
				} else if isCodex {
					visual.AuthMode = "none"
				} else {
					visual.AuthMode = ""
				}
			}
		} else if authChanged {
			visual.ReplaceProviderAuth = true
			if isGemini {
				visual.ExtraEnv = clearGeminiAuthKeysInExtraEnv(visual.ExtraEnv)
			}
			visual.APIKey = strings.TrimSpace(input.APIKey)
			if am := strings.TrimSpace(input.AuthMode); am != "" {
				visual.AuthMode = am
			} else if visual.APIKey != "" {
				visual.AuthMode = defaultAPIKeyAuthMode(agent.Spec.ID)
			} else if isCodex {
				visual.AuthMode = "none"
			} else {
				visual.AuthMode = ""
			}
		} else {
			// 同主机路径微调（如 /v1 -> /codex/v1）或仅修改模型/元数据：保留原认证来源与密钥
			visual.ReplaceProviderAuth = false
		}
		visual.GatewayActive = isGatewayEndpoint(visual.BaseURL, visual.APIKey)
	}

	if err := ApplyVisualConfig(shadowAgent, visual, snapDir, 1); err != nil {
		return ConfigProfile{}, err
	}

	bundle := make([]ConfigProfileFile, 0, len(targets)+len(preservedExtras))
	for i, orig := range targets {
		fmtType := effectiveDiscoveredFormat(orig)
		pf := ConfigProfileFile{
			Role:    orig.Spec.Role,
			Label:   orig.Spec.Label,
			RelPath: orig.Spec.RelPath,
			Format:  fmtType,
		}
		if raw, rerr := os.ReadFile(shadowFiles[i].AbsPath); rerr == nil {
			content := string(raw)
			if verr := formats.Validate(fmtType, content); verr != nil {
				return ConfigProfile{}, i18n.NewError(
					"t_err_profiles_invalid_syntax",
					"Profile file {file} failed syntax validation (switch aborted)",
					i18n.Args{"file": filepath.Base(orig.AbsPath)},
					verr,
				)
			}
			pf.Exists = true
			pf.Content = content
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return ConfigProfile{}, fmt.Errorf("read updated %s: %w", orig.Spec.RelPath, rerr)
		}
		bundle = append(bundle, pf)
	}
	bundle = append(bundle, preservedExtras...)

	finalVisual := ReadVisualConfig(shadowAgent)
	kind := inferProfileKind(finalVisual, agent.OAuth)
	if input.OfficialDefault && !(prevHasClaudeCloud && !visual.ReplaceProviderAuth) {
		kind = "official"
	}
	authSummary := buildProfileAuthSummary(finalVisual, agent.OAuth)
	now := time.Now().UTC()

	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return ConfigProfile{}, err
	}
	for i := range list {
		if list[i].ID != profileID {
			continue
		}
		if !strings.EqualFold(list[i].AgentID, agent.Spec.ID) || !strings.EqualFold(list[i].EnvID, agent.Env.ID) {
			return ConfigProfile{}, i18n.NewError("t_err_profiles_target_mismatch", "Config profile belongs to a different agent or environment", nil, nil)
		}
		list[i].Name = trimmedName
		list[i].Note = strings.TrimSpace(input.Note)
		list[i].AgentName = agent.Spec.Name
		list[i].EnvLabel = agent.Env.Label
		list[i].Kind = kind
		list[i].Model = strings.TrimSpace(finalVisual.Model)
		list[i].BaseURL = strings.TrimSpace(finalVisual.BaseURL)
		list[i].AuthSummary = authSummary
		list[i].Fingerprint = ComputeConfigFilesFingerprint(bundle)
		list[i].Files = bundle
		populateConfigProfileFileHashes(&list[i])
		list[i].UpdatedAt = now
		updated := list[i]
		if err := saveConfigProfilesLocked(dataDir, list); err != nil {
			return ConfigProfile{}, err
		}
		return updated, nil
	}
	return ConfigProfile{}, i18n.NewError("t_err_profiles_not_found", "Config profile not found", nil, os.ErrNotExist)
}

// CreateUpstreamConfigProfile 在隔离临时目录中基于当前 Agent 配置文件按官方格式无损合成一套新的多文件配置方案并加密保存，
// 绝不修改当前磁盘上的真实配置文件；调用方可按需再调用 SwitchToConfigProfile 事务切换生效。
func CreateUpstreamConfigProfile(dataDir string, agent DiscoveredAgent, input UpstreamProfileInput) (ConfigProfile, error) {
	targets := ProfileTargetFiles(agent)
	if len(targets) == 0 {
		return ConfigProfile{}, i18n.NewError(
			"t_err_profiles_no_target_files",
			"Target agent has no editable local config files",
			nil,
			nil,
		)
	}
	for _, f := range targets {
		if isRemoteProfilePath(f.AbsPath) {
			return ConfigProfile{}, i18n.NewError(
				"t_err_profiles_remote_unsupported",
				"Remote SFTP config profiles are not supported for local switching",
				nil,
				nil,
			)
		}
	}

	tmpRoot, err := appcfg.MkdirTemp("agentdeck_prof_synth_*")
	if err != nil {
		return ConfigProfile{}, err
	}
	defer os.RemoveAll(tmpRoot)

	cfgDir := filepath.Join(tmpRoot, "cfg")
	snapDir := filepath.Join(tmpRoot, "snaps")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return ConfigProfile{}, err
	}

	// 将目标文件复制到隔离目录（保留同目录关系以兼容 Codex auth.json / Gemini settings.json 同级解析）
	shadowFiles := make([]DiscoveredFile, len(targets))
	usedRel := make(map[string]bool, len(targets))
	shadowPrimary := ""
	for i, f := range targets {
		relName := filepath.Clean(filepath.FromSlash(strings.TrimSpace(f.Spec.RelPath)))
		if relName == "" || relName == "." || filepath.IsAbs(relName) || strings.HasPrefix(relName, "..") {
			relName = filepath.Base(f.AbsPath)
		}
		if relName == "" || relName == "." || usedRel[strings.ToLower(relName)] {
			relName = fmt.Sprintf("file_%d_%s", i, filepath.Base(f.AbsPath))
		}
		usedRel[strings.ToLower(relName)] = true

		dstPath := filepath.Join(cfgDir, relName)
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			return ConfigProfile{}, err
		}
		sf := f
		sf.AbsPath = dstPath
		sf.Exists = false
		if f.Spec.Role == "claude_oauth_patch" {
			if patchContent, ok, rerr := readClaudeOAuthPatchJSON(f.AbsPath); rerr == nil && ok {
				if werr := os.WriteFile(dstPath, []byte(patchContent), 0o600); werr != nil {
					return ConfigProfile{}, werr
				}
				sf.Exists = true
			} else if rerr != nil {
				return ConfigProfile{}, fmt.Errorf("read %s: %w", f.AbsPath, rerr)
			}
			shadowFiles[i] = sf
			continue
		}
		if raw, rerr := os.ReadFile(f.AbsPath); rerr == nil {
			if werr := os.WriteFile(dstPath, raw, 0o600); werr != nil {
				return ConfigProfile{}, werr
			}
			sf.Exists = true
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return ConfigProfile{}, fmt.Errorf("read %s: %w", f.AbsPath, rerr)
		}
		if f.Spec.Primary && shadowPrimary == "" {
			shadowPrimary = dstPath
		}
		shadowFiles[i] = sf
	}
	if shadowPrimary == "" && len(shadowFiles) > 0 {
		shadowPrimary = shadowFiles[0].AbsPath
	}

	shadowAgent := agent
	shadowAgent.Files = shadowFiles
	shadowAgent.PrimaryConfigPath = shadowPrimary

	visual := ReadVisualConfig(shadowAgent)
	visual.ReplaceProviderAuth = true
	if agent.Spec.ID == "codex" || agent.Spec.ID == "codex_desktop" {
		// 新建方案的空值表示跟随目录，不继承被复制文件的窗口。
		visual.ModelContextWindow = strings.TrimSpace(input.ModelContextWindow)
		visual.ContextWindowEdited = true
	}
	// 合成全新的官方/中转/网关配置方案时，清除 Claude 历史云服务认证轨道与 Gemini 历史 GOOGLE_API_KEY，避免沿用旧凭据
	if strings.EqualFold(agent.Spec.ID, "claude") {
		visual.ExtraEnv = clearClaudeCloudTrackInExtraEnv(visual.ExtraEnv)
	}
	if strings.EqualFold(agent.Spec.ID, "gemini") {
		visual.ExtraEnv = clearGeminiAuthKeysInExtraEnv(visual.ExtraEnv)
	}
	if input.OfficialDefault {
		visual.BaseURL = ""
		visual.APIKey = ""
		visual.GatewayActive = false
		visual.AuthMode = defaultOfficialAuthMode(agent.Spec.ID)
		if agent.Spec.ID == "codex" || agent.Spec.ID == "codex_desktop" {
			visual.AuthMode = strings.TrimSpace(input.AuthMode)
			visual.APIKey = strings.TrimSpace(input.APIKey)
		}
		if m := strings.TrimSpace(input.Model); m != "" {
			visual.Model = m
		}
		if fm := strings.TrimSpace(input.FastModel); fm != "" {
			visual.FastModel = fm
		}
		visual.SonnetModel = strings.TrimSpace(input.SonnetModel)
		visual.OpusModel = strings.TrimSpace(input.OpusModel)
		visual.HaikuModel = strings.TrimSpace(input.HaikuModel)
		visual.SubagentModel = strings.TrimSpace(input.SubagentModel)
		visual.ReasoningModel = strings.TrimSpace(input.ReasoningModel)
	} else {
		visual.BaseURL = strings.TrimSpace(input.BaseURL)
		visual.APIKey = strings.TrimSpace(input.APIKey)
		if m := strings.TrimSpace(input.Model); m != "" {
			visual.Model = m
		}
		if fm := strings.TrimSpace(input.FastModel); fm != "" {
			visual.FastModel = fm
		}
		if sm := strings.TrimSpace(input.SonnetModel); sm != "" {
			visual.SonnetModel = sm
		}
		if om := strings.TrimSpace(input.OpusModel); om != "" {
			visual.OpusModel = om
		}
		if hm := strings.TrimSpace(input.HaikuModel); hm != "" {
			visual.HaikuModel = hm
		}
		if sub := strings.TrimSpace(input.SubagentModel); sub != "" {
			visual.SubagentModel = sub
		}
		if rm := strings.TrimSpace(input.ReasoningModel); rm != "" {
			visual.ReasoningModel = rm
		}
		if w := strings.TrimSpace(input.WireAPI); w != "" {
			visual.WireAPI = w
		}
		visual.CodexCatalogURL = strings.TrimSpace(input.CodexCatalogURL)
		visual.CodexCatalogUnsupported = input.CodexCatalogUnsupported
		visual.UseOnlineCatalog = input.UseOnlineCatalog
		if am := strings.TrimSpace(input.AuthMode); am != "" {
			visual.AuthMode = am
		} else if visual.BaseURL != "" || visual.APIKey != "" {
			visual.AuthMode = defaultAPIKeyAuthMode(agent.Spec.ID)
		}
		visual.GatewayActive = isGatewayEndpoint(visual.BaseURL, visual.APIKey)
	}

	if err := ApplyVisualConfig(shadowAgent, visual, snapDir, 1); err != nil {
		return ConfigProfile{}, err
	}

	// 读取合成后的全套配置文件快照
	bundle := make([]ConfigProfileFile, 0, len(targets))
	for i, orig := range targets {
		fmtType := effectiveDiscoveredFormat(orig)
		pf := ConfigProfileFile{
			Role:    orig.Spec.Role,
			Label:   orig.Spec.Label,
			RelPath: orig.Spec.RelPath,
			Format:  fmtType,
		}
		if raw, rerr := os.ReadFile(shadowFiles[i].AbsPath); rerr == nil {
			content := string(raw)
			if verr := formats.Validate(fmtType, content); verr != nil {
				return ConfigProfile{}, i18n.NewError(
					"t_err_profiles_invalid_syntax",
					"Profile file {file} failed syntax validation (switch aborted)",
					i18n.Args{"file": filepath.Base(orig.AbsPath)},
					verr,
				)
			}
			pf.Exists = true
			pf.Content = content
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return ConfigProfile{}, fmt.Errorf("read synthesized %s: %w", orig.Spec.RelPath, rerr)
		}
		bundle = append(bundle, pf)
	}

	finalVisual := ReadVisualConfig(shadowAgent)
	kind := inferProfileKind(finalVisual, agent.OAuth)
	if input.OfficialDefault {
		kind = "official"
	}
	authSummary := buildProfileAuthSummary(finalVisual, agent.OAuth)

	trimmedName := strings.TrimSpace(input.Name)
	if trimmedName == "" {
		if input.OfficialDefault {
			trimmedName = i18n.Lookup("t_profiles_suggest_official", "官方默认")
		} else if h := extractHostLabel(finalVisual.BaseURL); h != "" {
			trimmedName = h
		} else {
			trimmedName = SuggestProfileName(shadowAgent)
		}
	}

	now := time.Now().UTC()
	prof := ConfigProfile{
		ID:          newProfileID(),
		AgentID:     agent.Spec.ID,
		AgentName:   agent.Spec.Name,
		EnvID:       agent.Env.ID,
		EnvLabel:    agent.Env.Label,
		Name:        trimmedName,
		Note:        strings.TrimSpace(input.Note),
		Kind:        kind,
		Model:       strings.TrimSpace(finalVisual.Model),
		BaseURL:     strings.TrimSpace(finalVisual.BaseURL),
		AuthSummary: authSummary,
		Fingerprint: ComputeConfigFilesFingerprint(bundle),
		SavedAt:     now,
		UpdatedAt:   now,
		LastUsedAt:  now,
		Files:       bundle,
	}
	populateConfigProfileFileHashes(&prof)

	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return ConfigProfile{}, err
	}
	prof.SortOrder = nextProfileSortOrderLocked(list, agent.Env.ID, agent.Spec.ID)
	list = append(list, prof)
	if err := saveConfigProfilesLocked(dataDir, list); err != nil {
		return ConfigProfile{}, err
	}
	return prof, nil
}

// CaptureCurrentConfigProfile 将指定 Agent 当前磁盘完整配置文件集合保存为命名方案
func CaptureCurrentConfigProfile(dataDir string, agent DiscoveredAgent, name, note string) (ConfigProfile, error) {
	bundle, visual, kind, authSummary, err := captureLiveAgentBundle(agent)
	if err != nil {
		return ConfigProfile{}, err
	}
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		trimmedName = SuggestProfileName(agent)
	}
	now := time.Now().UTC()
	prof := ConfigProfile{
		ID:          newProfileID(),
		AgentID:     agent.Spec.ID,
		AgentName:   agent.Spec.Name,
		EnvID:       agent.Env.ID,
		EnvLabel:    agent.Env.Label,
		Name:        trimmedName,
		Note:        strings.TrimSpace(note),
		Kind:        kind,
		Model:       strings.TrimSpace(visual.Model),
		BaseURL:     strings.TrimSpace(visual.BaseURL),
		AuthSummary: authSummary,
		Fingerprint: ComputeConfigFilesFingerprint(bundle),
		SavedAt:     now,
		UpdatedAt:   now,
		LastUsedAt:  now,
		Files:       bundle,
	}
	populateConfigProfileFileHashes(&prof)

	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return ConfigProfile{}, err
	}
	prof.SortOrder = nextProfileSortOrderLocked(list, agent.Env.ID, agent.Spec.ID)
	list = append(list, prof)
	if err := saveConfigProfilesLocked(dataDir, list); err != nil {
		return ConfigProfile{}, err
	}
	return prof, nil
}

// UpdateConfigProfileFromCurrent 用指定 Agent 当前磁盘配置文件覆写更新已有方案
func UpdateConfigProfileFromCurrent(dataDir, profileID string, agent DiscoveredAgent, name, note string) (ConfigProfile, error) {
	bundle, visual, kind, authSummary, err := captureLiveAgentBundle(agent)
	if err != nil {
		return ConfigProfile{}, err
	}
	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return ConfigProfile{}, err
	}
	now := time.Now().UTC()
	for i := range list {
		if list[i].ID != profileID {
			continue
		}
		if !strings.EqualFold(list[i].AgentID, agent.Spec.ID) || !strings.EqualFold(list[i].EnvID, agent.Env.ID) {
			return ConfigProfile{}, i18n.NewError("t_err_profiles_target_mismatch", "Config profile belongs to a different agent or environment", nil, nil)
		}
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			list[i].Name = trimmed
		}
		list[i].Note = strings.TrimSpace(note)
		list[i].AgentName = agent.Spec.Name
		list[i].EnvLabel = agent.Env.Label
		list[i].Kind = kind
		list[i].Model = strings.TrimSpace(visual.Model)
		list[i].BaseURL = strings.TrimSpace(visual.BaseURL)
		list[i].AuthSummary = authSummary
		list[i].Fingerprint = ComputeConfigFilesFingerprint(bundle)
		list[i].Files = bundle
		populateConfigProfileFileHashes(&list[i])
		list[i].UpdatedAt = now
		list[i].LastUsedAt = now
		updated := list[i]
		if err := saveConfigProfilesLocked(dataDir, list); err != nil {
			return ConfigProfile{}, err
		}
		return updated, nil
	}
	return ConfigProfile{}, i18n.NewError("t_err_profiles_not_found", "Config profile not found", nil, os.ErrNotExist)
}

// RenameConfigProfile 更新已有配置方案的名称与备注
func RenameConfigProfile(dataDir, profileID, name, note string) (ConfigProfile, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ConfigProfile{}, i18n.NewError("t_err_profiles_name_required", "Profile name cannot be empty", nil, nil)
	}
	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return ConfigProfile{}, err
	}
	for i := range list {
		if list[i].ID != profileID {
			continue
		}
		list[i].Name = trimmed
		list[i].Note = strings.TrimSpace(note)
		list[i].UpdatedAt = time.Now().UTC()
		updated := list[i]
		if err := saveConfigProfilesLocked(dataDir, list); err != nil {
			return ConfigProfile{}, err
		}
		return updated, nil
	}
	return ConfigProfile{}, i18n.NewError("t_err_profiles_not_found", "Config profile not found", nil, os.ErrNotExist)
}

// DeleteConfigProfile 删除指定 ID 的配置方案
func DeleteConfigProfile(dataDir, profileID string) error {
	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return err
	}
	out := make([]ConfigProfile, 0, len(list))
	found := false
	for _, p := range list {
		if p.ID == profileID {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return nil
	}
	return saveConfigProfilesLocked(dataDir, out)
}

// MatchActiveConfigProfile 按 (EnvID, AgentID, Fingerprint) 匹配当前磁盘生效的配置方案
func MatchActiveConfigProfile(agent DiscoveredAgent, profiles []ConfigProfile) *ConfigProfile {
	fp := strings.TrimSpace(agent.ConfigFingerprint)
	if fp == "" {
		return nil
	}
	for i := range profiles {
		p := profiles[i]
		if strings.EqualFold(p.EnvID, agent.Env.ID) &&
			strings.EqualFold(p.AgentID, agent.Spec.ID) &&
			(p.Fingerprint == fp || profileMatchesPrecomputedFileHashes(p, agent.ConfigFileFingerprints)) {
			matched := p
			return &matched
		}
	}
	return nil
}

// SwitchToConfigProfile 事务性将指定 Agent 的配置文件集合切换至目标方案：
// 1. 强校验 Agent/环境归属与全部待写入文件语法；
// 2. 全量写入前必须成功备份所有既有目标文件（备份失败立即中止）；
// 3. 逐文件原子写入或清理缺省文件，任意一步失败立即按逆序完整回滚已改文件。
func SwitchToConfigProfile(
	dataDir, snapDir string,
	maxKeep int,
	profile ConfigProfile,
	agent DiscoveredAgent,
) (SwitchConfigProfileResult, error) {
	if agent.configDraft != nil {
		return agent.configDraft.applyProfile(profile)
	}
	oauthSwitchMu.Lock()
	defer oauthSwitchMu.Unlock()

	if !strings.EqualFold(strings.TrimSpace(profile.AgentID), strings.TrimSpace(agent.Spec.ID)) ||
		!strings.EqualFold(strings.TrimSpace(profile.EnvID), strings.TrimSpace(agent.Env.ID)) {
		return SwitchConfigProfileResult{}, i18n.NewError(
			"t_err_profiles_target_mismatch",
			"Config profile belongs to a different agent or environment",
			nil,
			nil,
		)
	}
	if len(profile.Files) == 0 {
		return SwitchConfigProfileResult{}, i18n.NewError(
			"t_err_profiles_empty_files",
			"Config profile contains no files to apply",
			nil,
			nil,
		)
	}

	targets, targetErr := resolvedProfileTargets(agent, profile.Files)
	if targetErr != nil {
		return SwitchConfigProfileResult{}, targetErr
	}
	if len(targets) == 0 {
		return SwitchConfigProfileResult{}, i18n.NewError(
			"t_err_profiles_no_target_files",
			"Target agent has no editable local config files",
			nil,
			nil,
		)
	}

	return applyConfigProfileFiles(dataDir, snapDir, maxKeep, profile, agent, targets)
}

func applyConfigProfileFiles(dataDir, snapDir string, maxKeep int, profile ConfigProfile, agent DiscoveredAgent, targets []DiscoveredFile) (SwitchConfigProfileResult, error) {
	type plannedFileOp struct {
		pf         ConfigProfileFile
		targetPath string
		format     formats.Format
		existed    bool
		snapPath   string
	}

	plans := make([]plannedFileOp, 0, len(profile.Files))
	usedPaths := make(map[string]bool, len(profile.Files))

	// 阶段 1：目标映射与全量语法预校验（未写盘前即可阻断损坏方案或路径越界）
	for _, pf := range profile.Files {
		df, ok := matchProfileFileTarget(pf, targets)
		if !ok || strings.TrimSpace(df.AbsPath) == "" {
			return SwitchConfigProfileResult{}, i18n.NewError(
				"t_err_profiles_unmapped_file",
				"Cannot map profile file {file} to target agent",
				i18n.Args{"file": firstNonEmptyStr(pf.RelPath, pf.Role)},
				nil,
			)
		}
		if isRemoteProfilePath(df.AbsPath) {
			return SwitchConfigProfileResult{}, i18n.NewError(
				"t_err_profiles_remote_unsupported",
				"Remote SFTP config profiles are not supported for local switching",
				nil,
				nil,
			)
		}
		cleanKey := cleanComparePath(df.AbsPath)
		if strings.EqualFold(strings.TrimSpace(pf.Role), "claude_oauth_patch") {
			cleanKey = "patch::claude_oauth::" + cleanKey
		}
		if usedPaths[cleanKey] {
			continue
		}
		usedPaths[cleanKey] = true

		fmtType := pf.Format
		if fmtType == "" {
			fmtType = effectiveDiscoveredFormat(df)
		}
		if pf.Exists {
			if pf.Role == "kiro_cli_sqlite" {
				var snap kiroCLISnapshot
				if err := json.Unmarshal([]byte(pf.Content), &snap); err != nil {
					return SwitchConfigProfileResult{}, err
				}
				if snap.AuthKV == nil || snap.State == nil {
					return SwitchConfigProfileResult{}, fmt.Errorf("invalid Kiro CLI auth snapshot")
				}
			}
			if err := formats.Validate(fmtType, pf.Content); err != nil {
				return SwitchConfigProfileResult{}, i18n.NewError(
					"t_err_profiles_invalid_syntax",
					"Profile file {file} failed syntax validation (switch aborted)",
					i18n.Args{"file": filepath.Base(df.AbsPath)},
					err,
				)
			}
		}
		plans = append(plans, plannedFileOp{
			pf:         pf,
			targetPath: df.AbsPath,
			format:     fmtType,
		})
	}

	// 阶段 2：全量写前备份（任一既有文件快照失败即硬中止，确保 100% 可回退）
	rollbackEntries := make([]appcfg.RollbackFileEntry, 0, len(plans))
	backupPaths := make([]string, 0, len(plans))
	for i := range plans {
		p := &plans[i]
		info, statErr := os.Stat(p.targetPath)
		if statErr == nil && !info.IsDir() {
			p.existed = true
			var snap appcfg.SnapshotMeta
			var serr error
			if p.pf.Role == "kiro_cli_sqlite" {
				raw, rerr := readProfileTarget(DiscoveredFile{Spec: ConfigFileSpec{Role: "kiro_cli_sqlite"}, AbsPath: p.targetPath})
				if rerr != nil {
					return SwitchConfigProfileResult{}, rerr
				}
				snap, serr = appcfg.CreateRawSnapshotBytes(snapDir, agent.Spec.ID, p.targetPath, ".kiro_cli_snap.json", raw, maxKeep)
			} else {
				snap, serr = appcfg.CreateSnapshot(snapDir, agent.Spec.ID, p.targetPath, maxKeep)
			}
			if serr != nil {
				return SwitchConfigProfileResult{}, i18n.NewError(
					"t_err_profiles_backup_failed",
					"Failed to snapshot existing file {file} before switching",
					i18n.Args{"file": filepath.Base(p.targetPath)},
					serr,
				)
			}
			p.snapPath = snap.SnapPath
			backupPaths = append(backupPaths, snap.SnapPath)
		} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return SwitchConfigProfileResult{}, fmt.Errorf("stat %s: %w", p.targetPath, statErr)
		}
		// 若文件既不存在又要求不存在，跳过无操作条目
		if !p.existed && !p.pf.Exists {
			continue
		}
		rollbackKind := "file"
		if p.pf.Role == "kiro_cli_sqlite" {
			rollbackKind = "kiro_cli_sqlite"
		}
		rollbackEntries = append(rollbackEntries, appcfg.RollbackFileEntry{
			TargetPath:    p.targetPath,
			SnapshotPath:  p.snapPath,
			ExistedBefore: p.existed,
			Kind:          rollbackKind,
		})
	}

	// 阶段 3：原子写入/移除，中途任一错误立即按逆序回滚全部已变更文件；若回滚本身也失败必须显式向上报错（绝不吞错）
	applied := make([]plannedFileOp, 0, len(plans))
	writtenPaths := make([]string, 0, len(plans))
	removedPaths := make([]string, 0, len(plans))
	rollbackApplied := func() error {
		var rbErrs []error
		for j := len(applied) - 1; j >= 0; j-- {
			op := applied[j]
			if op.existed {
				raw, rerr := os.ReadFile(op.snapPath)
				if rerr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("read backup for %s: %w", filepath.Base(op.targetPath), rerr))
					continue
				}
				var werr error
				if op.pf.Role == "kiro_cli_sqlite" {
					werr = writeProfileKiroSnapshot(op.targetPath, string(raw))
				} else {
					werr = profileWriteFileFn(op.targetPath, raw, 0o600)
				}
				if werr != nil {
					rbErrs = append(rbErrs, fmt.Errorf("restore %s: %w", filepath.Base(op.targetPath), werr))
				}
			} else {
				if rerr := os.Remove(op.targetPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
					rbErrs = append(rbErrs, fmt.Errorf("remove %s: %w", filepath.Base(op.targetPath), rerr))
				}
			}
		}
		return errors.Join(rbErrs...)
	}
	failWithRollback := func(cause error) (SwitchConfigProfileResult, error) {
		if rbErr := rollbackApplied(); rbErr != nil {
			joined := errors.Join(cause, rbErr)
			return SwitchConfigProfileResult{}, i18n.NewError(
				"t_err_profiles_switch_rollback_failed",
				"Switch failed and rollback also encountered errors (manual check required): {err}",
				i18n.Args{"err": joined.Error()},
				joined,
			)
		}
		return SwitchConfigProfileResult{}, cause
	}

	for _, op := range plans {
		if op.pf.Role == "kiro_cli_sqlite" {
			if !op.existed {
				return failWithRollback(fmt.Errorf("Kiro CLI database is unavailable"))
			}
			content := op.pf.Content
			if !op.pf.Exists {
				content = `{"authKv":{},"state":{}}`
			}
			if err := writeProfileKiroSnapshot(op.targetPath, content); err != nil {
				return failWithRollback(err)
			}
			applied = append(applied, op)
			writtenPaths = append(writtenPaths, op.targetPath)
			continue
		}
		if strings.EqualFold(strings.TrimSpace(op.pf.Role), "claude_oauth_patch") {
			if op.pf.Exists {
				patched, perr := buildPatchedClaudeOAuthBytes(op.targetPath, json.RawMessage(op.pf.Content))
				if perr != nil {
					return failWithRollback(perr)
				}
				if err := profileWriteFileFn(op.targetPath, patched, 0o600); err != nil {
					return failWithRollback(err)
				}
				applied = append(applied, op)
				writtenPaths = append(writtenPaths, op.targetPath)
			} else if op.existed {
				patched, changed, perr := buildRemovedClaudeOAuthBytes(op.targetPath)
				if perr != nil {
					return failWithRollback(perr)
				}
				if changed {
					if err := profileWriteFileFn(op.targetPath, patched, 0o600); err != nil {
						return failWithRollback(err)
					}
					applied = append(applied, op)
					writtenPaths = append(writtenPaths, op.targetPath)
				}
			}
			continue
		}
		if !op.existed && !op.pf.Exists {
			continue
		}
		if op.pf.Exists {
			if err := profileWriteFileFn(op.targetPath, []byte(op.pf.Content), 0o600); err != nil {
				return failWithRollback(err)
			}
			applied = append(applied, op)
			writtenPaths = append(writtenPaths, op.targetPath)
		} else if op.existed {
			if err := os.Remove(op.targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return failWithRollback(err)
			}
			applied = append(applied, op)
			removedPaths = append(removedPaths, op.targetPath)
		}
	}

	if len(writtenPaths) > 0 {
		InvalidateAgentFileCache(writtenPaths...)
	}
	if len(removedPaths) > 0 {
		InvalidateAgentFileCache(removedPaths...)
	}

	// 更新最近使用时间（非关键元数据，忽略临时不存在）
	touchProfileLastUsed(dataDir, profile.ID, time.Now().UTC())

	rel := EvaluateReload(agent)
	return SwitchConfigProfileResult{
		Profile:       profile,
		WrittenPaths:  writtenPaths,
		RemovedPaths:  removedPaths,
		BackupPaths:   backupPaths,
		RollbackFiles: rollbackEntries,
		ReloadHint:    rel.Message,
	}, nil
}

func touchProfileLastUsed(dataDir, profileID string, at time.Time) {
	if strings.TrimSpace(profileID) == "" {
		return
	}
	configProfilesMu.Lock()
	defer configProfilesMu.Unlock()
	list, err := listConfigProfilesLocked(dataDir)
	if err != nil {
		return
	}
	changed := false
	for i := range list {
		if list[i].ID == profileID {
			list[i].LastUsedAt = at
			changed = true
			break
		}
	}
	if changed {
		_ = saveConfigProfilesLocked(dataDir, list)
	}
}

func captureLiveAgentBundle(agent DiscoveredAgent) ([]ConfigProfileFile, VisualConfig, string, string, error) {
	oauthSwitchMu.RLock()
	defer oauthSwitchMu.RUnlock()
	targets, targetErr := resolvedProfileTargets(agent, nil)
	if targetErr != nil {
		return nil, VisualConfig{}, "", "", targetErr
	}
	if len(targets) == 0 {
		return nil, VisualConfig{}, "", "", i18n.NewError(
			"t_err_profiles_no_target_files",
			"Target agent has no editable local config files",
			nil,
			nil,
		)
	}
	bundle := make([]ConfigProfileFile, 0, len(targets))
	for _, f := range targets {
		if isRemoteProfilePath(f.AbsPath) {
			return nil, VisualConfig{}, "", "", i18n.NewError(
				"t_err_profiles_remote_unsupported",
				"Remote SFTP config profiles are not supported for local switching",
				nil,
				nil,
			)
		}
		fmtType := effectiveDiscoveredFormat(f)
		pf := ConfigProfileFile{
			Role:    f.Spec.Role,
			Label:   f.Spec.Label,
			RelPath: f.Spec.RelPath,
			Format:  fmtType,
		}
		if f.Spec.Role == "claude_oauth_patch" {
			patchContent, ok, rerr := readClaudeOAuthPatchJSON(f.AbsPath)
			if rerr != nil {
				return nil, VisualConfig{}, "", "", fmt.Errorf("read %s: %w", f.AbsPath, rerr)
			}
			if ok {
				if verr := formats.Validate(formats.FormatJSON, patchContent); verr != nil {
					return nil, VisualConfig{}, "", "", i18n.NewError(
						"t_err_profiles_capture_invalid_syntax",
						"Current config file {file} has syntax errors; fix it before saving as a profile",
						i18n.Args{"file": filepath.Base(f.AbsPath)},
						verr,
					)
				}
				pf.Exists = true
				pf.Content = patchContent
			}
			bundle = append(bundle, pf)
			continue
		}
		raw, err := readProfileTarget(f)
		if err == nil {
			content := string(raw)
			if verr := formats.Validate(fmtType, content); verr != nil {
				return nil, VisualConfig{}, "", "", i18n.NewError(
					"t_err_profiles_capture_invalid_syntax",
					"Current config file {file} has syntax errors; fix it before saving as a profile",
					i18n.Args{"file": filepath.Base(f.AbsPath)},
					verr,
				)
			}
			pf.Exists = true
			pf.Content = content
		} else if !errors.Is(err, os.ErrNotExist) || f.Spec.Role == "kiro_client_reg" {
			return nil, VisualConfig{}, "", "", fmt.Errorf("read %s: %w", f.AbsPath, err)
		}
		bundle = append(bundle, pf)
	}

	visual := ReadVisualConfig(agent)
	kind := inferProfileKind(visual, agent.OAuth)
	authSummary := buildProfileAuthSummary(visual, agent.OAuth)
	return bundle, visual, kind, authSummary, nil
}

func inferProfileKind(visual VisualConfig, oauth *OAuthAccount) string {
	if visual.GatewayActive {
		return "gateway"
	}
	if strings.TrimSpace(visual.BaseURL) == "" {
		if oauth != nil && oauth.Active {
			return "official"
		}
		if strings.TrimSpace(visual.APIKey) == "" {
			return "official"
		}
	}
	return "custom"
}

func buildProfileAuthSummary(visual VisualConfig, oauth *OAuthAccount) string {
	if visual.GatewayActive {
		return "Gateway"
	}
	if strings.TrimSpace(visual.BaseURL) == "" && oauth != nil && oauth.Active && strings.TrimSpace(oauth.Account) != "" {
		return oauth.Account
	}
	if strings.TrimSpace(visual.AuthMode) != "" {
		return strings.TrimSpace(visual.AuthMode)
	}
	if key := strings.TrimSpace(visual.APIKey); key != "" {
		if len(key) <= 10 {
			return "API Key"
		}
		return key[:6] + "..." + key[len(key)-4:]
	}
	return ""
}

func matchProfileFileTarget(pf ConfigProfileFile, targets []DiscoveredFile) (DiscoveredFile, bool) {
	role := strings.ToLower(strings.TrimSpace(pf.Role))
	rel := strings.ToLower(filepath.ToSlash(strings.TrimSpace(pf.RelPath)))
	if role != "" {
		for _, t := range targets {
			if strings.EqualFold(strings.TrimSpace(t.Spec.Role), role) {
				return t, true
			}
		}
	}
	if rel != "" {
		for _, t := range targets {
			if strings.EqualFold(filepath.ToSlash(strings.TrimSpace(t.Spec.RelPath)), rel) {
				return t, true
			}
		}
	}
	return DiscoveredFile{}, false
}

func effectiveDiscoveredFormat(df DiscoveredFile) formats.Format {
	if df.Format != "" {
		return df.Format
	}
	if df.Spec.Format != "" {
		return df.Spec.Format
	}
	return formats.Detect(df.AbsPath)
}

func isRemoteProfilePath(p string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), "sftp://")
}

func newProfileID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "prof_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("prof_%d", time.Now().UnixNano())
}
