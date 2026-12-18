package registry

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/pbkdf2"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/secret_vault"
)

const (
	vaultFileName    = "oauth_accounts.vault"
	oauthVaultDomain = "agent_deck.oauth.v1"
)

// AccountVaultBackend 定义核心数据库对 OAuth 加密账号库的持久化接口
type AccountVaultBackend interface {
	ListSavedAccounts() ([]SavedOAuthAccount, error)
	SaveSavedAccount(acc SavedOAuthAccount) error
	UpdateSavedAccountNote(id, note string) error
	TouchSavedAccountUsed(id string, at time.Time) error
	DeleteSavedAccount(id string) error
}

// AccountVaultMetaBackend 允许支持纯元数据列表查询的后端跳过加密 Files 字段与 DPAPI 解密 RPC
type AccountVaultMetaBackend interface {
	ListSavedAccountMetas() ([]SavedOAuthAccount, error)
}

// AccountVaultLookupBackend 允许按 ID 精准读取并解密单条账号记录，避免全量 DPAPI 解密
type AccountVaultLookupBackend interface {
	GetSavedAccount(id string) (SavedOAuthAccount, bool, error)
}

var (
	oauthVaultMu       sync.Mutex
	oauthSwitchMu      sync.RWMutex // 读写锁：并发只读指纹/配置快照持 RLock，多文件 OAuth/方案切换与回滚持 Lock 串行化
	oauthVaultBackends = map[string]AccountVaultBackend{}
)

func normVaultKey(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		if d, err := appcfg.DefaultDir(); err == nil {
			dir = d
		}
	}
	return strings.ToLower(filepath.Clean(dir))
}

// RegisterAccountVaultBackend 为指定数据根目录挂载核心数据库 OAuth 加密账号库后端
func RegisterAccountVaultBackend(dataDir string, backend AccountVaultBackend) {
	key := normVaultKey(dataDir)
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()
	if backend == nil {
		delete(oauthVaultBackends, key)
		return
	}
	oauthVaultBackends[key] = backend
}

func getAccountVaultBackendLocked(dataDir string) AccountVaultBackend {
	return oauthVaultBackends[normVaultKey(dataDir)]
}

func init() {
	appcfg.RegisterRollbackHandler("kiro_cli_sqlite", rollbackKiroCLISQLite, ".kiro_cli_snap.json")
}

type oauthVaultDisk struct {
	Version  int                 `json:"version"`
	Accounts []SavedOAuthAccount `json:"accounts"`
}

// kiroCLISnapshot 保存 kiro-cli data.sqlite3 中与登录身份直接相关的 auth_kv / state 键值
type kiroCLISnapshot struct {
	AuthKV map[string]string `json:"authKv"`
	State  map[string]string `json:"state"`
}

var (
	kiroCLITokenKeys = []string{
		"kirocli:social:token",
		"kirocli:odic:token",
		"kirocli:odic:device-registration",
	}
	kiroCLIStateKeys = []string{
		"auth.idc.start-url",
		"auth.idc.region",
		"api.codewhisperer.profile",
	}
)

func vaultPathForDataDir(dataDir string) (string, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		d, err := appcfg.DefaultDir()
		if err != nil {
			return "", err
		}
		dir = d
	}
	return filepath.Join(dir, "accounts", vaultFileName), nil
}

// ListSavedAccounts 读取本机 OAuth 多账号收藏库（按最近使用 / 保存时间倒序）
func ListSavedAccounts(dataDir string) ([]SavedOAuthAccount, error) {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()
	return listSavedAccountsLocked(dataDir)
}

// ListSavedAccountMetas 仅读取已收藏 OAuth 账号的非敏感元数据（Files 为 nil），
// 挂载 CoreDB 后端时零 DPAPI CryptUnprotectData 调用，适合批量去重与列表元数据查询。
func ListSavedAccountMetas(dataDir string) ([]SavedOAuthAccount, error) {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()
	return listSavedAccountMetasLocked(dataDir)
}

func listSavedAccountMetasLocked(dataDir string) ([]SavedOAuthAccount, error) {
	if backend := getAccountVaultBackendLocked(dataDir); backend != nil {
		if metaBackend, ok := backend.(AccountVaultMetaBackend); ok {
			list, err := metaBackend.ListSavedAccountMetas()
			if err != nil {
				return nil, err
			}
			sortSavedAccounts(list)
			return list, nil
		}
		list, err := backend.ListSavedAccounts()
		if err != nil {
			return nil, err
		}
		for i := range list {
			list[i].Files = nil
		}
		sortSavedAccounts(list)
		return list, nil
	}
	list, err := listSavedAccountsLocked(dataDir)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Files = nil
	}
	return list, nil
}

func listSavedAccountsLocked(dataDir string) ([]SavedOAuthAccount, error) {
	if backend := getAccountVaultBackendLocked(dataDir); backend != nil {
		list, err := backend.ListSavedAccounts()
		if err != nil {
			return nil, err
		}
		sortSavedAccounts(list)
		return list, nil
	}
	vp, err := vaultPathForDataDir(dataDir)
	if err != nil {
		return nil, err
	}
	raw, err := readFileTrimBOM(vp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, i18n.NewError("t_err_account_read_vault", "Failed to read OAuth account vault", nil, err)
	}
	plain, err := secretvault.UnprotectWithDomain(strings.TrimSpace(string(raw)), oauthVaultDomain)
	if err != nil {
		return nil, i18n.NewError("t_err_account_decrypt_vault", "Failed to decrypt OAuth account vault", nil, err)
	}
	var disk oauthVaultDisk
	if err := json.Unmarshal([]byte(plain), &disk); err != nil {
		return nil, i18n.NewError("t_err_account_parse_vault", "Failed to parse OAuth account vault", nil, err)
	}
	sortSavedAccounts(disk.Accounts)
	return disk.Accounts, nil
}

func saveVaultAccountsLocked(dataDir string, accounts []SavedOAuthAccount) error {
	vp, err := vaultPathForDataDir(dataDir)
	if err != nil {
		return err
	}
	sortSavedAccounts(accounts)
	payload, err := json.Marshal(oauthVaultDisk{
		Version:  2,
		Accounts: accounts,
	})
	if err != nil {
		return err
	}
	enc, err := secretvault.ProtectWithDomain(string(payload), oauthVaultDomain)
	if err != nil {
		return i18n.NewError("t_err_account_encrypt_vault", "Failed to encrypt OAuth account vault", nil, err)
	}
	if err := appcfg.AtomicWriteFile(vp, []byte(enc), 0o600); err != nil {
		return err
	}
	InvalidateAgentFileCache(vp)
	return nil
}

func sortSavedAccounts(list []SavedOAuthAccount) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].AgentID != list[j].AgentID {
			return list[i].AgentID < list[j].AgentID
		}
		ti := list[i].LastUsedAt
		if ti.IsZero() {
			ti = list[i].SavedAt
		}
		tj := list[j].LastUsedAt
		if tj.IsZero() {
			tj = list[j].SavedAt
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return list[i].Account < list[j].Account
	})
}

// CaptureCurrentAccount 将指定 Agent 当前已登录的本机 OAuth 凭证快照收藏至本地多账号库（支持同账号更新去重）
func CaptureCurrentAccount(dataDir string, ag DiscoveredAgent, note string) (SavedOAuthAccount, error) {
	agentID := strings.ToLower(strings.TrimSpace(ag.Spec.ID))
	if agentID == "claude_desktop" {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_claude_desktop_unsupported", "Claude Desktop credentials are stored separately and cannot be saved or switched via Claude Code credential files", nil, nil)
	}

	// 始终即时从磁盘重新探测身份与凭证包，避免把外部 CLI 切号后的新凭证错误绑定到旧缓存名称上
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()

	oa := DetectOAuthAccount(ag.Env, ag.Spec.ID)
	if oa == nil || !oa.Active {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_no_active_oauth", "No active local OAuth credentials detected for {agent} ({env})", i18n.Args{"agent": ag.Spec.Name, "env": ag.Env.Label}, nil)
	}
	if !oa.CanSwitch {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_capture_unsupported", "{agent} does not support file-level multi-account saving: {reason}", i18n.Args{"agent": ag.Spec.Name, "reason": firstNonEmptyStr(oa.SwitchHint, i18n.T("t_err_account_managed_by_os_vault"))}, nil)
	}

	files, err := collectOAuthBundle(ag.Env, ag.Spec.ID)
	if err != nil {
		return SavedOAuthAccount{}, err
	}
	if agentID == "grokbuild" && len(files) > 0 {
		ent, ok := savedGrokEntry(SavedOAuthAccount{Files: files}, true)
		if !ok || ent.fingerprint(oa.Account) != oa.Fingerprint {
			files = nil
		}
	}
	if len(files) == 0 {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_no_credential_files", "No saveable OAuth credential files found for {agent}", i18n.Args{"agent": ag.Spec.Name}, nil)
	}

	backend := getAccountVaultBackendLocked(dataDir)
	var existing []SavedOAuthAccount
	if backend != nil {
		// 挂载数据库后端时仅做身份元数据去重，零 DPAPI 解密既有账号凭据包
		existing, err = listSavedAccountMetasLocked(dataDir)
	} else {
		existing, err = listSavedAccountsLocked(dataDir)
	}
	if err != nil {
		return SavedOAuthAccount{}, err
	}

	now := time.Now().UTC()
	rec := SavedOAuthAccount{
		ID:          fmt.Sprintf("acc_%s_%s_%d", ag.Spec.ID, oa.Fingerprint, now.UnixMilli()),
		AgentID:     ag.Spec.ID,
		AgentName:   firstNonEmptyStr(ag.Spec.Name, ag.Spec.ID),
		EnvID:       ag.Env.ID,
		EnvLabel:    ag.Env.Label,
		Provider:    oa.Provider,
		Account:     oa.Account,
		DisplayName: oa.DisplayName,
		Plan:        oa.Plan,
		AuthMethod:  oa.AuthMethod,
		Note:        strings.TrimSpace(note),
		ExpiresAt:   oa.ExpiresAt,
		Fingerprint: oa.Fingerprint,
		SavedAt:     now,
		LastUsedAt:  now,
		Files:       files,
	}

	// 优先按唯一凭据指纹去重；仅对明确邮箱格式账号允许同邮箱更新（绝不因 OpenCode 等通用供应商名如 "openai" 误覆盖其他身份）
	replaced := false
	for i := range existing {
		cur := existing[i]
		sameAgentEnv := cur.AgentID == rec.AgentID && cur.EnvID == rec.EnvID
		if !sameAgentEnv {
			continue
		}
		sameIdentity := cur.Fingerprint != "" && rec.Fingerprint != "" && cur.Fingerprint == rec.Fingerprint
		recIDLow := strings.ToLower(strings.TrimSpace(rec.AgentID))
		if !sameIdentity && recIDLow != "grokbuild" && recIDLow != "opencode" && recIDLow != "opencode_desktop" &&
			isEmailIdentity(cur.Account) && isEmailIdentity(rec.Account) &&
			strings.EqualFold(cur.Account, rec.Account) {
			sameIdentity = true
		}
		if sameIdentity {
			rec.ID = cur.ID
			if rec.Note == "" {
				rec.Note = cur.Note
			}
			existing[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append(existing, rec)
	}

	if backend != nil {
		if err := backend.SaveSavedAccount(rec); err != nil {
			return SavedOAuthAccount{}, err
		}
		return rec, nil
	}
	if err := saveVaultAccountsLocked(dataDir, existing); err != nil {
		return SavedOAuthAccount{}, err
	}
	return rec, nil
}

func isEmailIdentity(s string) bool {
	trimmed := strings.TrimSpace(s)
	at := strings.IndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 {
		return false
	}
	return !strings.ContainsAny(trimmed, " ,;")
}

// UpdateSavedAccountNote 更新已收藏账号的备注标签
func UpdateSavedAccountNote(dataDir, id, note string) error {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()

	if backend := getAccountVaultBackendLocked(dataDir); backend != nil {
		return backend.UpdateSavedAccountNote(id, strings.TrimSpace(note))
	}

	list, err := listSavedAccountsLocked(dataDir)
	if err != nil {
		return err
	}
	found := false
	for i := range list {
		if list[i].ID == id {
			list[i].Note = strings.TrimSpace(note)
			found = true
			break
		}
	}
	if !found {
		return i18n.NewError("t_err_account_not_found", "Account record not found: {id}", i18n.Args{"id": id}, nil)
	}
	return saveVaultAccountsLocked(dataDir, list)
}

// DeleteSavedAccount 仅从 AgentDeck 收藏库移除账号副本，绝不触碰外部 Agent 的真实登录凭证
func DeleteSavedAccount(dataDir, id string) error {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()

	if backend := getAccountVaultBackendLocked(dataDir); backend != nil {
		return backend.DeleteSavedAccount(id)
	}

	list, err := listSavedAccountsLocked(dataDir)
	if err != nil {
		return err
	}
	next := make([]SavedOAuthAccount, 0, len(list))
	for _, item := range list {
		if item.ID != id {
			next = append(next, item)
		}
	}
	return saveVaultAccountsLocked(dataDir, next)
}

type switchStepKind string

const (
	stepWriteRaw          switchStepKind = "file"
	stepPatchClaudeOAuth  switchStepKind = "claude_oauth_patch"
	stepPatchCopilotOAuth switchStepKind = "copilot_oauth_patch"
	stepWriteKiroSQLite   switchStepKind = "kiro_cli_sqlite"
	stepRemoveKiroReg     switchStepKind = "remove_kiro_reg"
)

var copilotOAuthConfigKeys = []string{
	"user",
	"last_logged_in_user",
	"logged_in_users",
	"oauth_token",
	"github_token",
	"auth",
}

type plannedSwitchStep struct {
	kind         switchStepKind
	format       formats.Format
	dstPath      string
	rawData      []byte
	validateJSON bool
	kiroSnap     kiroCLISnapshot
	existed      bool
	snapPath     string
	rollbackK    string // ""|"file"|"kiro_cli_sqlite"
}

type oauthSwitchPlanner func(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error)

var oauthSwitchPlanners = map[string]oauthSwitchPlanner{
	"claude_desktop": func(_ SavedOAuthAccount, _ envscan.Environment) ([]plannedSwitchStep, string, error) {
		return nil, "", i18n.NewError("t_err_account_claude_desktop_switch_unsupported", "Claude Desktop credentials are separate from Claude Code and cannot be switched here", nil, nil)
	},
	"claude": func(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
		var steps []plannedSwitchStep
		for _, f := range target.Files {
			switch f.RelKey {
			case "claude_credentials":
				steps = append(steps, plannedSwitchStep{
					kind:    stepWriteRaw,
					dstPath: targetEnv.JoinHome(".claude", ".credentials.json"),
					rawData: []byte(f.Content),
				})
			case "claude_oauth_patch":
				dst := targetEnv.JoinHome(".claude.json")
				patched, err := buildPatchedClaudeOAuthBytes(dst, json.RawMessage(f.Content))
				if err != nil {
					return nil, "", err
				}
				steps = append(steps, plannedSwitchStep{
					kind:    stepPatchClaudeOAuth,
					dstPath: dst,
					rawData: patched,
				})
			}
		}
		return steps, i18n.T("t_err_account_reload_claude"), nil
	},
	"codex":         planCodexOAuthSwitch,
	"codex_desktop": planCodexOAuthSwitch,
	"gemini": func(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
		var steps []plannedSwitchStep
		for _, f := range target.Files {
			switch f.RelKey {
			case "gemini_accounts":
				steps = append(steps, plannedSwitchStep{
					kind:    stepWriteRaw,
					dstPath: targetEnv.JoinHome(".gemini", "google_accounts.json"),
					rawData: []byte(f.Content),
				})
			case "gemini_oauth_creds":
				steps = append(steps, plannedSwitchStep{
					kind:    stepWriteRaw,
					dstPath: targetEnv.JoinHome(".gemini", "oauth_creds.json"),
					rawData: []byte(f.Content),
				})
			}
		}
		return steps, i18n.T("t_err_account_reload_gemini"), nil
	},
	"kiro": func(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
		var steps []plannedSwitchStep
		ssoDir := targetEnv.JoinHome(".aws", "sso", "cache")
		// 仅读取旧 kiro-auth-token.json 记录的上一个 clientIdHash，绝不扫描删除目录中其他无关的 AWS CLI SSO 缓存
		oldKiroRegName := detectCurrentKiroClientRegName(ssoDir)
		var keepRegName string
		for _, f := range target.Files {
			switch f.RelKey {
			case "kiro_token":
				steps = append(steps, plannedSwitchStep{
					kind:    stepWriteRaw,
					dstPath: filepath.Join(ssoDir, "kiro-auth-token.json"),
					rawData: []byte(f.Content),
				})
			case "kiro_client_reg":
				if f.Name != "" && strings.HasSuffix(strings.ToLower(f.Name), ".json") && !strings.ContainsAny(f.Name, `/\`) {
					keepRegName = f.Name
					steps = append(steps, plannedSwitchStep{
						kind:    stepWriteRaw,
						dstPath: filepath.Join(ssoDir, f.Name),
						rawData: []byte(f.Content),
					})
				}
			case "kiro_cli_sqlite":
				if dbPath := kiroCLIDBPath(targetEnv); dbPath != "" {
					var snap kiroCLISnapshot
					if err := json.Unmarshal([]byte(f.Content), &snap); err != nil {
						return nil, "", i18n.NewError("t_err_account_parse_kiro_snap", "Failed to parse saved Kiro CLI snapshot", nil, err)
					}
					if snap.AuthKV == nil || snap.State == nil {
						return nil, "", i18n.NewError("t_err_account_parse_kiro_snap", "Failed to parse saved Kiro CLI snapshot", nil, errors.New("snapshot must contain authKv and state objects"))
					}
					steps = append(steps, plannedSwitchStep{
						kind:      stepWriteKiroSQLite,
						dstPath:   dbPath,
						kiroSnap:  snap,
						rollbackK: "kiro_cli_sqlite",
					})
				}
			}
		}
		if oldKiroRegName != "" && !strings.EqualFold(oldKiroRegName, keepRegName) && !strings.EqualFold(oldKiroRegName, "kiro-auth-token.json") {
			oldRegPath := filepath.Join(ssoDir, oldKiroRegName)
			if isKiroOIDCClientRegFile(oldRegPath) {
				steps = append(steps, plannedSwitchStep{
					kind:    stepRemoveKiroReg,
					dstPath: oldRegPath,
				})
			}
		}
		return steps, i18n.T("t_err_account_reload_kiro"), nil
	},
	"kiro_cli": func(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
		var steps []plannedSwitchStep
		for _, f := range target.Files {
			if f.RelKey != "kiro_cli_sqlite" {
				continue
			}
			dbPath := kiroCLIDBPath(targetEnv)
			if dbPath == "" {
				continue
			}
			var snap kiroCLISnapshot
			if err := json.Unmarshal([]byte(f.Content), &snap); err != nil {
				return nil, "", i18n.NewError("t_err_account_parse_kiro_snap", "Failed to parse saved Kiro CLI snapshot", nil, err)
			}
			if snap.AuthKV == nil || snap.State == nil {
				return nil, "", i18n.NewError("t_err_account_parse_kiro_snap", "Failed to parse saved Kiro CLI snapshot", nil, errors.New("snapshot must contain authKv and state objects"))
			}
			steps = append(steps, plannedSwitchStep{
				kind:      stepWriteKiroSQLite,
				dstPath:   dbPath,
				kiroSnap:  snap,
				rollbackK: "kiro_cli_sqlite",
			})
		}
		return steps, i18n.T("t_err_account_reload_kiro"), nil
	},
	"grokbuild": func(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
		expected, matched := savedGrokEntry(target, true)
		policy, valid := grokEnvironmentPolicy(targetEnv)
		var steps []plannedSwitchStep
		for _, f := range target.Files {
			if f.RelKey == "grok_auth" {
				active, ok := selectGrokEntry([]byte(f.Content), policy, nil)
				if !matched || !valid || !ok || expected.Scope != active.Scope || expected.Key != active.Key {
					return nil, "", i18n.NewError("t_err_account_grok_scope_conflict", "Grok account does not match the target authentication settings. Switch cancelled.", nil, nil)
				}
				steps = append(steps, plannedSwitchStep{
					kind:    stepWriteRaw,
					dstPath: targetEnv.JoinHome(".grok", "auth.json"),
					rawData: []byte(f.Content),
				})
			}
		}
		return steps, i18n.T("t_err_account_reload_grok"), nil
	},
	"opencode":         planOpenCodeOAuthSwitch,
	"opencode_desktop": planOpenCodeOAuthSwitch,
	"copilot":          planCopilotOAuthSwitch,
	"vscode_copilot":   planCopilotOAuthSwitch,
	"antigravity":      planAntigravityCLIOAuthSwitch,
	"antigravity_cli":  planAntigravityCLIOAuthSwitch,
}

func planCodexOAuthSwitch(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
	var steps []plannedSwitchStep
	for _, f := range target.Files {
		if f.RelKey == "codex_auth" {
			steps = append(steps, plannedSwitchStep{
				kind:    stepWriteRaw,
				dstPath: targetEnv.JoinHome(".codex", "auth.json"),
				rawData: []byte(f.Content),
			})
		}
	}
	return steps, i18n.T("t_err_account_reload_codex"), nil
}

func planOpenCodeOAuthSwitch(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
	var steps []plannedSwitchStep
	for _, f := range target.Files {
		if f.RelKey == "opencode_auth" {
			steps = append(steps, plannedSwitchStep{
				kind:    stepWriteRaw,
				dstPath: targetEnv.JoinXDGData("opencode", "auth.json"),
				rawData: []byte(f.Content),
			})
		}
	}
	return steps, i18n.T("t_err_account_reload_opencode"), nil
}

func planAntigravityCLIOAuthSwitch(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
	var steps []plannedSwitchStep
	for _, f := range target.Files {
		switch f.RelKey {
		case "antigravity_oauth_token":
			steps = append(steps, plannedSwitchStep{
				kind:         stepWriteRaw,
				dstPath:      targetEnv.JoinHome(".gemini", "antigravity-cli", "antigravity-oauth-token"),
				rawData:      []byte(f.Content),
				validateJSON: true,
			})
		case "antigravity_accounts":
			steps = append(steps, plannedSwitchStep{
				kind:    stepWriteRaw,
				dstPath: targetEnv.JoinHome(".gemini", "antigravity-cli", "google_accounts.json"),
				rawData: []byte(f.Content),
			})
		}
	}
	return steps, i18n.T("t_err_account_reload_antigravity"), nil
}

func planCopilotOAuthSwitch(target SavedOAuthAccount, targetEnv envscan.Environment) ([]plannedSwitchStep, string, error) {
	var steps []plannedSwitchStep
	for _, f := range target.Files {
		switch f.RelKey {
		case "copilot_hosts":
			steps = append(steps, plannedSwitchStep{
				kind:    stepWriteRaw,
				dstPath: targetEnv.JoinHome(".copilot", "hosts.json"),
				rawData: []byte(f.Content),
			})
		case "copilot_config_patch", "copilot_config":
			dst := targetEnv.JoinHome(".copilot", "config.json")
			patched, err := buildPatchedCopilotConfigBytes(dst, []byte(f.Content))
			if err != nil {
				return nil, "", err
			}
			steps = append(steps, plannedSwitchStep{
				kind:    stepPatchCopilotOAuth,
				format:  formats.FormatJSONC,
				dstPath: dst,
				rawData: patched,
			})
		}
	}
	return steps, i18n.T("t_err_account_reload_copilot"), nil
}

// SwitchToSavedAccount 事务化切换本机 OAuth 账号：
// 0) 全局切号互斥锁串行保护，防止并发切号交错写盘留下混合身份；
// 1) 先完整校验所有目标与待写 JSON/SQLite 载荷；2) 强制备份全部现有目标（含 Kiro CLI 永久基线与时间戳快照），任一备份失败立即中止；
// 3) 依次写入，中途任一步失败立即逆序回滚前面所有已写项，避免残留混合身份；
// 4) 将全部目标与各自快照精确记录至 ChangeRecord.Files 支持完整一键回退。
func SwitchToSavedAccount(dataDir, snapDir string, maxKeep int, target SavedOAuthAccount, targetEnv envscan.Environment) (SwitchAccountResult, error) {
	oauthSwitchMu.Lock()
	defer oauthSwitchMu.Unlock()

	if len(target.Files) == 0 {
		return SwitchAccountResult{}, i18n.NewError("t_err_account_missing_snapshot_files", "Account record {account} is missing credential snapshot files", i18n.Args{"account": target.Account}, nil)
	}
	if strings.TrimSpace(targetEnv.HomeDir) == "" {
		return SwitchAccountResult{}, i18n.NewError("t_err_account_invalid_target_env", "Invalid target environment (missing home directory); account switch aborted", nil, nil)
	}

	var res SwitchAccountResult
	agentID := contract.DefaultRegistry.ResolveID(target.AgentID)
	planner, ok := oauthSwitchPlanners[agentID]
	if !ok {
		return res, i18n.NewError("t_err_account_switch_unsupported", "Automatic local OAuth account switching is not supported for {agent}", i18n.Args{"agent": target.AgentName}, nil)
	}
	steps, reloadHint, err := planner(target, targetEnv)
	if err != nil {
		return res, err
	}
	res.ReloadHint = reloadHint

	if len(steps) == 0 {
		return res, i18n.NewError("t_err_account_no_writable_entries", "Account record {account} has no writable credential entries for {agent}", i18n.Args{"account": target.Account, "agent": target.AgentName}, nil)
	}

	// 阶段 1.5：全量预校验所有待写 JSON 凭证载荷，拒绝损坏或非对象 JSON，防止覆盖健康配置
	for _, st := range steps {
		if st.kind == stepWriteRaw && (st.validateJSON || strings.HasSuffix(strings.ToLower(st.dstPath), ".json")) {
			if err := validateCredentialObject(st.dstPath, st.rawData, st.format); err != nil {
				return res, err
			}
		}
	}

	// 阶段 2：写入前强制备份所有已存在目标，任一备份失败即中止（零写入）
	for i := range steps {
		st := &steps[i]
		if st.kind == stepWriteKiroSQLite {
			curSnap, err := readKiroCLISnapshot(st.dstPath)
			if err != nil {
				return res, i18n.NewError("t_err_account_kiro_backup_read", "Failed to read Kiro CLI database backup before switching (aborted)", nil, err)
			}
			encoded, merr := json.Marshal(curSnap)
			if merr != nil {
				return res, i18n.NewError("t_err_account_kiro_backup_marshal", "Failed to serialize Kiro CLI backup", nil, merr)
			}
			meta, serr := appcfg.CreateRawSnapshotBytes(snapDir, target.AgentID, st.dstPath, ".kiro_cli_snap.json", encoded, maxKeep)
			if serr != nil || strings.TrimSpace(meta.SnapPath) == "" {
				if serr == nil {
					serr = i18n.NewError("t_err_account_snapshot_empty", "No valid snapshot generated", nil, nil)
				}
				return res, i18n.NewError("t_err_account_kiro_backup_failed", "Failed to back up Kiro CLI login state (aborted)", nil, serr)
			}
			st.existed = true
			st.snapPath = meta.SnapPath
			res.BackupPaths = append(res.BackupPaths, meta.SnapPath)
			continue
		}

		if _, err := os.Stat(st.dstPath); err == nil {
			st.existed = true
			meta, serr := appcfg.CreateSnapshot(snapDir, target.AgentID, st.dstPath, maxKeep)
			if serr != nil || strings.TrimSpace(meta.SnapPath) == "" {
				if serr == nil {
					serr = i18n.NewError("t_err_account_snapshot_empty", "No valid snapshot generated", nil, nil)
				}
				return res, i18n.NewError("t_err_account_backup_before_switch", "Failed to back up {file} before switching (write aborted)", i18n.Args{"file": filepath.Base(st.dstPath)}, serr)
			}
			st.snapPath = meta.SnapPath
			res.BackupPaths = append(res.BackupPaths, meta.SnapPath)
		} else if !errors.Is(err, os.ErrNotExist) {
			return res, i18n.NewError("t_err_account_stat_target", "Failed to inspect target credential file {file}", i18n.Args{"file": filepath.Base(st.dstPath)}, err)
		}
	}

	// 阶段 3：顺序执行并追踪已应用步骤；若中途失败则立即逆序回滚，绝不留下半成品混合账号状态
	applied := make([]appcfg.RollbackFileEntry, 0, len(steps))
	rollbackApplied := func() {
		for i := len(applied) - 1; i >= 0; i-- {
			a := applied[i]
			if a.Kind == "kiro_cli_sqlite" {
				if raw, err := os.ReadFile(a.SnapshotPath); err == nil {
					var prev kiroCLISnapshot
					if json.Unmarshal(raw, &prev) == nil {
						_ = writeKiroCLISnapshot(a.TargetPath, prev)
					}
				}
				continue
			}
			if a.ExistedBefore && a.SnapshotPath != "" {
				if b, err := os.ReadFile(a.SnapshotPath); err == nil {
					_ = appcfg.AtomicWriteFile(a.TargetPath, b, 0o600)
				}
			} else if !a.ExistedBefore {
				_ = os.Remove(a.TargetPath)
			}
		}
	}

	for _, st := range steps {
		switch st.kind {
		case stepWriteRaw, stepPatchClaudeOAuth, stepPatchCopilotOAuth:
			if err := appcfg.AtomicWriteFile(st.dstPath, st.rawData, 0o600); err != nil {
				rollbackApplied()
				return res, err
			}
			res.WrittenPaths = append(res.WrittenPaths, st.dstPath)
			applied = append(applied, appcfg.RollbackFileEntry{
				TargetPath:    st.dstPath,
				SnapshotPath:  st.snapPath,
				ExistedBefore: st.existed,
				Kind:          "file",
			})
		case stepWriteKiroSQLite:
			if err := writeKiroCLISnapshot(st.dstPath, st.kiroSnap); err != nil {
				rollbackApplied()
				return res, i18n.NewError("t_err_account_kiro_write_failed", "Failed to write Kiro CLI database (previous changes rolled back)", nil, err)
			}
			res.CLISynced = true
			res.WrittenPaths = append(res.WrittenPaths, st.dstPath)
			applied = append(applied, appcfg.RollbackFileEntry{
				TargetPath:    st.dstPath,
				SnapshotPath:  st.snapPath,
				ExistedBefore: true,
				Kind:          "kiro_cli_sqlite",
			})
		case stepRemoveKiroReg:
			if err := os.Remove(st.dstPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				rollbackApplied()
				return res, i18n.NewError("t_err_account_kiro_prune_failed", "Failed to clean up legacy Kiro registration file (previous changes rolled back)", nil, err)
			}
			res.PrunedRegFiles++
			applied = append(applied, appcfg.RollbackFileEntry{
				TargetPath:    st.dstPath,
				SnapshotPath:  st.snapPath,
				ExistedBefore: st.existed,
				Kind:          "file",
			})
		}
	}

	// 互斥更新收藏库中的 LastUsedAt，防止并发丢记录
	oauthVaultMu.Lock()
	if backend := getAccountVaultBackendLocked(dataDir); backend != nil {
		_ = backend.TouchSavedAccountUsed(target.ID, time.Now().UTC())
	} else if list, err := listSavedAccountsLocked(dataDir); err == nil {
		now := time.Now().UTC()
		for i := range list {
			if list[i].ID == target.ID {
				list[i].LastUsedAt = now
				break
			}
		}
		_ = saveVaultAccountsLocked(dataDir, list)
	}
	oauthVaultMu.Unlock()

	// 选取成对匹配的代表文件 + 完整多文件事务清单写入变更日志
	primaryTarget, primarySnap := "", ""
	for _, e := range applied {
		if e.Kind == "file" && e.ExistedBefore && e.SnapshotPath != "" {
			primaryTarget = e.TargetPath
			primarySnap = e.SnapshotPath
			break
		}
	}
	if primaryTarget == "" && len(applied) > 0 {
		primaryTarget = applied[0].TargetPath
	}

	_, _ = appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
		Category:     "account",
		Action:       i18n.T("t_err_account_changelog_action"),
		ActionCode:   "oauth_switch",
		AgentID:      target.AgentID,
		AgentName:    firstNonEmptyStr(target.AgentName, target.AgentID),
		EnvID:        targetEnv.ID,
		EnvLabel:     targetEnv.Label,
		TargetPath:   primaryTarget,
		SnapshotPath: primarySnap,
		Files:        applied,
		Summary:      i18n.Tf("t_err_account_changelog_summary", i18n.Args{"account": target.Account, "plan": firstNonEmptyStr(target.Plan, target.Provider), "count": len(applied)}),
		CanRollback:  len(applied) > 0,
	})

	if len(res.WrittenPaths) > 0 {
		InvalidateAgentFileCache(res.WrittenPaths...)
	}
	res.UpdatedOAuth = DetectOAuthAccount(targetEnv, target.AgentID)
	return res, nil
}

func rollbackKiroCLISQLite(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
	oauthSwitchMu.Lock()
	defer oauthSwitchMu.Unlock()

	raw, err := os.ReadFile(entry.SnapshotPath)
	if err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_account_kiro_rollback_read", "Failed to read Kiro CLI snapshot", nil, err)
	}
	var want kiroCLISnapshot
	if err := json.Unmarshal(raw, &want); err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_account_kiro_rollback_parse", "Failed to parse Kiro CLI snapshot", nil, err)
	}
	if want.AuthKV == nil || want.State == nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_account_kiro_rollback_parse", "Failed to parse Kiro CLI snapshot", nil, errors.New("snapshot must contain authKv and state objects"))
	}
	curSnap, err := readKiroCLISnapshot(entry.TargetPath)
	if err != nil {
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_account_kiro_rollback_read_cur", "Failed to read current Kiro CLI state before rollback", nil, err)
	}
	curBytes, err := json.Marshal(curSnap)
	if err != nil {
		return appcfg.RollbackFileEntry{}, err
	}
	preMeta, err := appcfg.CreateRawSnapshotBytes(snapDir, agentID, entry.TargetPath, ".kiro_cli_snap.json", curBytes, maxKeep)
	if err != nil || strings.TrimSpace(preMeta.SnapPath) == "" {
		if err == nil {
			err = i18n.NewError("t_err_account_snapshot_empty", "No valid snapshot generated", nil, nil)
		}
		return appcfg.RollbackFileEntry{}, i18n.NewError("t_err_account_kiro_rollback_backup", "Failed to back up Kiro CLI state before rollback", nil, err)
	}
	if err := writeKiroCLISnapshot(entry.TargetPath, want); err != nil {
		return appcfg.RollbackFileEntry{}, err
	}
	return appcfg.RollbackFileEntry{
		TargetPath:    entry.TargetPath,
		SnapshotPath:  preMeta.SnapPath,
		ExistedBefore: true,
		Kind:          "kiro_cli_sqlite",
	}, nil
}

type oauthBundleCollector func(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile

var oauthBundleCollectors = map[string]oauthBundleCollector{
	"claude": func(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
		addRaw("claude_credentials", env.JoinHome(".claude", ".credentials.json"))
		if raw, err := readFileTrimBOM(env.JoinHome(".claude.json")); err == nil {
			var top map[string]json.RawMessage
			if json.Unmarshal(raw, &top) == nil {
				if oaRaw, ok := top["oauthAccount"]; ok && len(oaRaw) > 0 && string(oaRaw) != "null" {
					return []SavedOAuthFile{{
						RelKey:  "claude_oauth_patch",
						Name:    "oauthAccount.json",
						Content: string(oaRaw),
					}}
				}
			}
		}
		return nil
	},
	"codex":         collectCodexOAuthBundle,
	"codex_desktop": collectCodexOAuthBundle,
	"gemini": func(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
		addRaw("gemini_accounts", env.JoinHome(".gemini", "google_accounts.json"))
		addRaw("gemini_oauth_creds", env.JoinHome(".gemini", "oauth_creds.json"))
		return nil
	},
	"kiro": func(env envscan.Environment, _ func(relKey, absPath string)) []SavedOAuthFile {
		var extra []SavedOAuthFile
		ssoDir := env.JoinHome(".aws", "sso", "cache")
		tokPath := filepath.Join(ssoDir, "kiro-auth-token.json")
		if raw, err := readFileTrimBOM(tokPath); err == nil && len(raw) > 0 {
			extra = append(extra, SavedOAuthFile{
				RelKey:  "kiro_token",
				Name:    "kiro-auth-token.json",
				Content: string(raw),
			})
			var tokDoc struct {
				ClientIDHash string `json:"clientIdHash"`
			}
			if json.Unmarshal(raw, &tokDoc) == nil && strings.TrimSpace(tokDoc.ClientIDHash) != "" {
				regName := strings.TrimSpace(tokDoc.ClientIDHash) + ".json"
				if regRaw, rerr := readFileTrimBOM(filepath.Join(ssoDir, regName)); rerr == nil && len(regRaw) > 0 {
					extra = append(extra, SavedOAuthFile{
						RelKey:  "kiro_client_reg",
						Name:    regName,
						Content: string(regRaw),
					})
				}
			}
		}
		return extra
	},
	"kiro_cli": func(env envscan.Environment, _ func(relKey, absPath string)) []SavedOAuthFile {
		var extra []SavedOAuthFile
		if dbPath := kiroCLIDBPath(env); dbPath != "" {
			if snap, err := readKiroCLISnapshot(dbPath); err == nil && len(snap.AuthKV) > 0 {
				if encoded, merr := json.Marshal(snap); merr == nil {
					extra = append(extra, SavedOAuthFile{
						RelKey:  "kiro_cli_sqlite",
						Name:    "kiro-cli-auth.json",
						Content: string(encoded),
					})
				}
			}
		}
		return extra
	},
	"grokbuild": func(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
		authRaw, meta, _, ok := readGrokAuth(env)
		if !ok {
			return nil
		}
		encoded, err := json.Marshal(meta)
		if err != nil {
			return nil
		}
		return []SavedOAuthFile{{RelKey: "grok_auth", Name: "auth.json", Content: string(authRaw)}, {
			RelKey:  "grok_auth_meta",
			Name:    "grok-auth-meta.json",
			Content: string(encoded),
		}}
	},
	"opencode":         collectOpenCodeOAuthBundle,
	"opencode_desktop": collectOpenCodeOAuthBundle,
	"copilot":          collectCopilotOAuthBundle,
	"vscode_copilot":   collectCopilotOAuthBundle,
	"antigravity_cli":  collectAntigravityCLIOAuthBundle,
}

func collectCodexOAuthBundle(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
	addRaw("codex_auth", env.JoinHome(".codex", "auth.json"))
	return nil
}

func collectOpenCodeOAuthBundle(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
	addRaw("opencode_auth", env.JoinXDGData("opencode", "auth.json"))
	return nil
}

func collectAntigravityCLIOAuthBundle(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
	tokPath := env.JoinHome(".gemini", "antigravity-cli", "antigravity-oauth-token")
	if _, err := os.Stat(tokPath); err != nil {
		altPath := env.JoinHome(".gemini", "antigravity", "antigravity-oauth-token")
		if _, aerr := os.Stat(altPath); aerr == nil {
			tokPath = altPath
		}
	}
	addRaw("antigravity_oauth_token", tokPath)
	addRaw("antigravity_accounts", env.JoinHome(".gemini", "antigravity-cli", "google_accounts.json"))
	return nil
}

func collectCopilotOAuthBundle(env envscan.Environment, addRaw func(relKey, absPath string)) []SavedOAuthFile {
	addRaw("copilot_hosts", env.JoinHome(".copilot", "hosts.json"))
	addRaw("copilot_config", env.JoinHome(".copilot", "config.json"))
	return nil
}

func collectOAuthBundle(env envscan.Environment, agentID string) ([]SavedOAuthFile, error) {
	var files []SavedOAuthFile
	addRaw := func(relKey, absPath string) {
		if raw, err := readFileTrimBOM(absPath); err == nil && len(raw) > 0 {
			files = append(files, SavedOAuthFile{
				RelKey:  relKey,
				Name:    filepath.Base(absPath),
				Content: string(raw),
			})
		}
	}

	canonicalID := contract.DefaultRegistry.ResolveID(agentID)
	if collector, ok := oauthBundleCollectors[canonicalID]; ok {
		files = append(files, collector(env, addRaw)...)
	}

	for _, f := range files {
		format := formats.FormatJSON
		if f.RelKey == "copilot_config" {
			format = formats.FormatJSONC
		}
		if err := validateCredentialObject(f.Name, []byte(f.Content), format); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func validateCredentialObject(dstPath string, raw []byte, format formats.Format) error {
	if format != formats.FormatJSONC {
		return validateJSONObjectBytes(dstPath, raw)
	}
	if err := formats.ValidateJSONCObject(string(raw)); err != nil {
		return i18n.NewError("t_err_account_snap_corrupt_json", "Credential snapshot {file} contains invalid JSON (write aborted to protect existing config)", i18n.Args{"file": filepath.Base(dstPath)}, err)
	}
	return nil
}

// validateJSONObjectBytes 校验待写入的 JSON 凭证载荷必须是非空合法 JSON 对象，拒绝损坏内容或 null
func validateJSONObjectBytes(dstPath string, raw []byte) error {
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
	if trimmed == "" {
		return i18n.NewError("t_err_account_snap_empty_content", "Credential snapshot {file} is empty; write aborted", i18n.Args{"file": filepath.Base(dstPath)}, nil)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return i18n.NewError("t_err_account_snap_corrupt_json", "Credential snapshot {file} contains invalid JSON (write aborted to protect existing config)", i18n.Args{"file": filepath.Base(dstPath)}, err)
	}
	if obj == nil {
		return i18n.NewError("t_err_account_snap_null_json", "Credential snapshot {file} must be a JSON object rather than null; write aborted", i18n.Args{"file": filepath.Base(dstPath)}, nil)
	}
	return nil
}

// buildPatchedClaudeOAuthBytes 外科手术式只更新 .claude.json 顶层 oauthAccount，完整保留 mcpServers / projects 等全部其余字段
func buildPatchedClaudeOAuthBytes(path string, oauthRaw json.RawMessage) ([]byte, error) {
	if err := validateJSONObjectBytes("oauthAccount", oauthRaw); err != nil {
		return nil, i18n.NewError("t_err_account_claude_oauth_invalid", "Saved Claude oauthAccount is invalid", nil, err)
	}
	top := make(map[string]json.RawMessage)
	if raw, err := readFileTrimBOM(path); err == nil && len(raw) > 0 {
		if uerr := json.Unmarshal(raw, &top); uerr != nil {
			return nil, i18n.NewError("t_err_account_claude_json_parse", "Failed to parse .claude.json (write aborted to prevent corruption)", nil, uerr)
		}
		if top == nil {
			top = make(map[string]json.RawMessage)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, i18n.NewError("t_err_account_claude_json_read", "Failed to read .claude.json", nil, err)
	}
	top["oauthAccount"] = oauthRaw
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	return out, nil
}

// extractCopilotOAuthPatch 仅从 ~/.copilot/config.json 提取与 OAuth 登录身份直接相关的字段，避免收藏与切号时覆写用户其他设置
func extractCopilotOAuthPatch(raw []byte) ([]byte, error) {
	obj, err := formats.ParseJSONObject(string(raw))
	if err != nil {
		return nil, err
	}
	patch := make(map[string]any)
	for _, k := range copilotOAuthConfigKeys {
		if v, ok := obj[k]; ok && v != nil {
			patch[k] = v
		}
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return json.MarshalIndent(patch, "", "  ")
}

// buildPatchedCopilotConfigBytes 外科手术式只更新 ~/.copilot/config.json 中的 OAuth 认证字段，保留其余配置与 JSONC 注释
func buildPatchedCopilotConfigBytes(path string, patchOrLegacyRaw []byte) ([]byte, error) {
	if verr := formats.ValidateJSONCObject(string(patchOrLegacyRaw)); verr != nil {
		return nil, i18n.NewError("t_err_account_snap_corrupt_json", "Credential snapshot {file} contains invalid JSON (write aborted to protect existing config)", i18n.Args{"file": filepath.Base(path)}, verr)
	}
	srcObj, err := formats.ParseJSONObject(string(patchOrLegacyRaw))
	if err != nil {
		return nil, i18n.NewError("t_err_account_snap_corrupt_json", "Credential snapshot {file} contains invalid JSON (write aborted to protect existing config)", i18n.Args{"file": filepath.Base(path)}, err)
	}
	authPatch := make(map[string]any)
	authKeySet := make(map[string]bool, len(copilotOAuthConfigKeys))
	for _, k := range copilotOAuthConfigKeys {
		authKeySet[k] = true
		if v, ok := srcObj[k]; ok && v != nil {
			authPatch[k] = v
		}
	}
	if len(authPatch) == 0 {
		return nil, i18n.NewError("t_err_account_snap_empty_content", "Credential snapshot {file} is empty; write aborted", i18n.Args{"file": filepath.Base(path)}, nil)
	}

	curText := "{}\n"
	hasUnrelatedExistingKeys := false
	if raw, rerr := readFileTrimBOM(path); rerr == nil && len(raw) > 0 {
		if verr := formats.ValidateJSONCObject(string(raw)); verr != nil {
			return nil, i18n.NewError("t_err_account_copilot_json_parse", "Failed to parse Copilot config.json (write aborted to prevent corruption)", nil, verr)
		}
		curText = string(raw)
		if curObj, perr := formats.ParseJSONObject(curText); perr == nil {
			for k := range curObj {
				if !authKeySet[k] {
					hasUnrelatedExistingKeys = true
					break
				}
			}
		}
	} else if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return nil, i18n.NewError("t_err_account_copilot_json_read", "Failed to read Copilot config.json", nil, rerr)
	}

	// 若目标文件不存在或仅含纯认证字段（无用户自定义偏好），完整保留捕获时的 JSONC 原文与注释
	if !hasUnrelatedExistingKeys {
		return append([]byte(nil), patchOrLegacyRaw...), nil
	}

	var patchErr error
	for _, k := range copilotOAuthConfigKeys {
		if val, ok := authPatch[k]; ok {
			curText, patchErr = formats.PatchJSONPath(curText, []string{k}, val)
			if patchErr != nil {
				return nil, i18n.NewError("t_err_account_copilot_json_patch", "Failed to patch OAuth fields in Copilot config.json", nil, patchErr)
			}
		} else {
			curText, patchErr = formats.DeleteJSONPath(curText, []string{k})
			if patchErr != nil {
				return nil, i18n.NewError("t_err_account_copilot_json_patch", "Failed to patch OAuth fields in Copilot config.json", nil, patchErr)
			}
		}
	}
	if verr := formats.ValidateJSONCObject(curText); verr != nil {
		return nil, i18n.NewError("t_err_account_copilot_json_parse", "Failed to parse Copilot config.json (write aborted to prevent corruption)", nil, verr)
	}
	if !strings.HasSuffix(curText, "\n") {
		curText += "\n"
	}
	return []byte(curText), nil
}

func lookupSavedAccountByID(dataDir, id string) (SavedOAuthAccount, bool, error) {
	oauthVaultMu.Lock()
	if lookupBackend, ok := getAccountVaultBackendLocked(dataDir).(AccountVaultLookupBackend); ok {
		acc, exists, gerr := lookupBackend.GetSavedAccount(id)
		oauthVaultMu.Unlock()
		return acc, exists, gerr
	}
	saved, err := listSavedAccountsLocked(dataDir)
	oauthVaultMu.Unlock()
	if err != nil {
		return SavedOAuthAccount{}, false, err
	}
	for _, acc := range saved {
		if acc.ID == id {
			return acc, true, nil
		}
	}
	return SavedOAuthAccount{}, false, nil
}

// CopyAccountToEnv 仅将源账号凭证记录克隆并去重写入目标环境在 AgentDeck 加密保险库中的记录，
// 绝对不读取、修改或覆盖目标环境的任何真实登录配置文件。
func CopyAccountToEnv(dataDir, id string, targetEnv envscan.Environment) (SavedOAuthAccount, error) {
	accID := strings.TrimSpace(id)
	if accID == "" {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_not_found", "Account record not found: {id}", i18n.Args{"id": accID}, nil)
	}
	targetEnvID := strings.TrimSpace(targetEnv.ID)
	if targetEnvID == "" || strings.TrimSpace(targetEnv.HomeDir) == "" {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_invalid_target_env", "Invalid target environment (missing home directory); account switch aborted", nil, nil)
	}

	src, found, err := lookupSavedAccountByID(dataDir, accID)
	if err != nil {
		return SavedOAuthAccount{}, err
	}
	if !found {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_not_found", "Account record not found: {id}", i18n.Args{"id": accID}, nil)
	}
	if len(src.Files) == 0 {
		return SavedOAuthAccount{}, i18n.NewError("t_err_account_missing_snapshot_files", "Account record {account} is missing credential snapshot files", i18n.Args{"account": src.Account}, nil)
	}
	if strings.EqualFold(strings.TrimSpace(src.EnvID), targetEnvID) {
		return src, nil
	}

	now := time.Now().UTC()
	cloned := src
	cloned.ID = fmt.Sprintf("acc_%s_%s_%d", src.AgentID, firstNonEmptyStr(src.Fingerprint, "copy"), now.UnixMilli())
	cloned.EnvID = targetEnvID
	cloned.EnvLabel = firstNonEmptyStr(strings.TrimSpace(targetEnv.Label), targetEnvID)
	cloned.SavedAt = now
	cloned.LastUsedAt = time.Time{}
	cloned.Files = append([]SavedOAuthFile(nil), src.Files...)

	saved, err := upsertSavedAccountsWithResult(dataDir, []SavedOAuthAccount{cloned})
	if err != nil {
		return SavedOAuthAccount{}, err
	}
	if len(saved) > 0 {
		return saved[0], nil
	}
	return cloned, nil
}

// SyncAccountToEnv 将账号库中已收藏的 OAuth 账号一键同步并激活到另一个环境（如 Windows <-> WSL），
// 写入目标登录文件前严格经过校验、快照备份与原子替换。
func SyncAccountToEnv(dataDir, accountID string, targetEnv envscan.Environment, snapDir string, maxSnaps int) (SwitchAccountResult, error) {
	id := strings.TrimSpace(accountID)
	if id == "" {
		return SwitchAccountResult{}, i18n.NewError("t_err_account_not_found", "Account record not found: {id}", i18n.Args{"id": id}, nil)
	}
	if strings.TrimSpace(targetEnv.HomeDir) == "" {
		return SwitchAccountResult{}, i18n.NewError("t_err_account_invalid_target_env", "Invalid target environment (missing home directory); account switch aborted", nil, nil)
	}

	src, found, err := lookupSavedAccountByID(dataDir, id)
	if err != nil {
		return SwitchAccountResult{}, err
	}
	if !found {
		return SwitchAccountResult{}, i18n.NewError("t_err_account_not_found", "Account record not found: {id}", i18n.Args{"id": id}, nil)
	}

	res, err := SwitchToSavedAccount(dataDir, snapDir, maxSnaps, src, targetEnv)
	if err != nil {
		return res, err
	}

	// 若同步到了不同环境，顺带在目标环境下保存/更新一份去重记录，使目标环境即刻显示已收藏状态
	if targetEnv.ID != "" && !strings.EqualFold(strings.TrimSpace(src.EnvID), strings.TrimSpace(targetEnv.ID)) {
		now := time.Now().UTC()
		cloned := src
		cloned.ID = fmt.Sprintf("acc_%s_%s_%d", src.AgentID, firstNonEmptyStr(src.Fingerprint, "sync"), now.UnixMilli())
		cloned.EnvID = targetEnv.ID
		cloned.EnvLabel = firstNonEmptyStr(strings.TrimSpace(targetEnv.Label), targetEnv.ID)
		cloned.SavedAt = now
		cloned.LastUsedAt = now
		cloned.Files = append([]SavedOAuthFile(nil), src.Files...)
		if res.UpdatedOAuth != nil && res.UpdatedOAuth.Fingerprint != "" {
			cloned.Fingerprint = res.UpdatedOAuth.Fingerprint
		}
		_ = upsertSavedAccounts(dataDir, []SavedOAuthAccount{cloned})
	}
	return res, nil
}

const (
	encryptedVaultExportFormat = "agent_deck.oauth_vault_export.v1"
	encryptedVaultPBKDF2Iter   = 210000
	encryptedVaultSaltLen      = 16
)

type encryptedVaultEnvelope struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Cipher     string `json:"cipher"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	ExportedAt string `json:"exportedAt"`
}

// ExportEncryptedAccountVault 使用 PBKDF2-SHA256 + AES-256-GCM 导出可跨设备迁移的加密 OAuth 账号库包
func ExportEncryptedAccountVault(dataDir, passphrase string) ([]byte, error) {
	if strings.TrimSpace(passphrase) == "" {
		return nil, i18n.NewError("t_err_account_vault_passphrase_empty", "Export passphrase cannot be empty", nil, nil)
	}
	accounts, err := ListSavedAccounts(dataDir)
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(oauthVaultDisk{
		Version:  2,
		Accounts: accounts,
	})
	if err != nil {
		return nil, err
	}

	salt := make([]byte, encryptedVaultSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key := pbkdf2.Key([]byte(passphrase), salt, encryptedVaultPBKDF2Iter, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, []byte(encryptedVaultExportFormat))

	env := encryptedVaultEnvelope{
		Format:     encryptedVaultExportFormat,
		Version:    1,
		KDF:        "pbkdf2-sha256",
		Iterations: encryptedVaultPBKDF2Iter,
		Cipher:     "aes-256-gcm",
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
	}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	return out, nil
}

// ImportEncryptedAccountVault 解密并合并由 ExportEncryptedAccountVault 导出的加密账号迁移包，返回导入条数
func ImportEncryptedAccountVault(dataDir, passphrase string, blob []byte) (int, error) {
	if strings.TrimSpace(passphrase) == "" {
		return 0, i18n.NewError("t_err_account_vault_passphrase_empty", "Passphrase cannot be empty", nil, nil)
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(blob), "\uFEFF"))
	if trimmed == "" {
		return 0, i18n.NewError("t_err_account_vault_import_invalid", "Encrypted account vault payload is empty or invalid", nil, nil)
	}
	var env encryptedVaultEnvelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return 0, i18n.NewError("t_err_account_vault_import_invalid", "Encrypted account vault payload is empty or invalid", nil, err)
	}
	if env.Format != encryptedVaultExportFormat || env.KDF != "pbkdf2-sha256" || env.Cipher != "aes-256-gcm" || env.Iterations < 10000 || env.Iterations > 2000000 {
		return 0, i18n.NewError("t_err_account_vault_import_unsupported", "Unsupported encrypted account vault format or parameters", nil, nil)
	}
	salt, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Salt))
	if err != nil || len(salt) < 8 {
		return 0, i18n.NewError("t_err_account_vault_import_invalid", "Encrypted account vault payload is empty or invalid", nil, err)
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Nonce))
	if err != nil {
		return 0, i18n.NewError("t_err_account_vault_import_invalid", "Encrypted account vault payload is empty or invalid", nil, err)
	}
	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Ciphertext))
	if err != nil || len(ct) == 0 {
		return 0, i18n.NewError("t_err_account_vault_import_invalid", "Encrypted account vault payload is empty or invalid", nil, err)
	}

	key := pbkdf2.Key([]byte(passphrase), salt, env.Iterations, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return 0, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return 0, err
	}
	if len(nonce) != gcm.NonceSize() {
		return 0, i18n.NewError("t_err_account_vault_import_invalid", "Encrypted account vault payload is empty or invalid", nil, nil)
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(env.Format))
	if err != nil {
		return 0, i18n.NewError("t_err_account_vault_decrypt_failed", "Failed to decrypt account vault: wrong passphrase or corrupted package", nil, err)
	}

	var disk oauthVaultDisk
	if err := json.Unmarshal(plain, &disk); err != nil {
		return 0, i18n.NewError("t_err_account_parse_vault", "Failed to parse OAuth account vault", nil, err)
	}

	valid := make([]SavedOAuthAccount, 0, len(disk.Accounts))
	now := time.Now().UTC()
	for i, acc := range disk.Accounts {
		if strings.TrimSpace(acc.AgentID) == "" || len(acc.Files) == 0 {
			continue
		}
		if strings.TrimSpace(acc.ID) == "" {
			acc.ID = fmt.Sprintf("acc_%s_imp_%d_%d", acc.AgentID, now.UnixMilli(), i)
		}
		if acc.SavedAt.IsZero() {
			acc.SavedAt = now
		}
		valid = append(valid, acc)
	}
	if len(valid) == 0 {
		return 0, nil
	}
	if err := upsertSavedAccounts(dataDir, valid); err != nil {
		return 0, err
	}
	return len(valid), nil
}

// upsertSavedAccounts 将一批 SavedOAuthAccount 去重合并写入账号库（兼容 SQLite 后端与加密文件存储）
func upsertSavedAccounts(dataDir string, incoming []SavedOAuthAccount) error {
	_, err := upsertSavedAccountsWithResult(dataDir, incoming)
	return err
}

func upsertSavedAccountsWithResult(dataDir string, incoming []SavedOAuthAccount) ([]SavedOAuthAccount, error) {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()

	backend := getAccountVaultBackendLocked(dataDir)
	var (
		existing []SavedOAuthAccount
		err      error
	)
	if backend != nil {
		// 挂载数据库后端时仅拉取元数据列去重，避免为既有账号逐条触发 DPAPI 解密 RPC
		existing, err = listSavedAccountMetasLocked(dataDir)
	} else {
		existing, err = listSavedAccountsLocked(dataDir)
	}
	if err != nil {
		return nil, err
	}

	results := make([]SavedOAuthAccount, 0, len(incoming))
	for _, rec := range incoming {
		matchedIdx := -1
		recIDLow := strings.ToLower(strings.TrimSpace(rec.AgentID))
		for i := range existing {
			cur := existing[i]
			if cur.ID == rec.ID {
				matchedIdx = i
				break
			}
			sameAgentEnv := strings.EqualFold(cur.AgentID, rec.AgentID) && strings.EqualFold(cur.EnvID, rec.EnvID)
			if !sameAgentEnv {
				continue
			}
			if cur.Fingerprint != "" && rec.Fingerprint != "" && cur.Fingerprint == rec.Fingerprint {
				matchedIdx = i
				break
			}
			if recIDLow != "grokbuild" && recIDLow != "opencode" && recIDLow != "opencode_desktop" &&
				isEmailIdentity(cur.Account) && isEmailIdentity(rec.Account) &&
				strings.EqualFold(cur.Account, rec.Account) {
				matchedIdx = i
				break
			}
		}
		if matchedIdx >= 0 {
			rec.ID = existing[matchedIdx].ID
			if strings.TrimSpace(rec.Note) == "" {
				rec.Note = existing[matchedIdx].Note
			}
			if rec.LastUsedAt.IsZero() && !existing[matchedIdx].LastUsedAt.IsZero() {
				rec.LastUsedAt = existing[matchedIdx].LastUsedAt
			}
			existing[matchedIdx] = rec
		} else {
			existing = append(existing, rec)
		}
		if backend != nil {
			if err := backend.SaveSavedAccount(rec); err != nil {
				return nil, err
			}
		}
		results = append(results, rec)
	}
	if backend != nil {
		return results, nil
	}
	if err := saveVaultAccountsLocked(dataDir, existing); err != nil {
		return nil, err
	}
	return results, nil
}

func detectCurrentKiroClientRegName(ssoDir string) string {
	raw, err := readFileTrimBOM(filepath.Join(ssoDir, "kiro-auth-token.json"))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var doc struct {
		ClientIDHash string `json:"clientIdHash"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	h := strings.TrimSpace(doc.ClientIDHash)
	if h == "" || strings.ContainsAny(h, `/\`) {
		return ""
	}
	return h + ".json"
}

// isKiroOIDCClientRegFile 确认文件确为 Kiro OIDC 客户端注册缓存（含 clientId+clientSecret 且无 AWS CLI accessToken）
func isKiroOIDCClientRegFile(absPath string) bool {
	raw, err := readFileTrimBOM(absPath)
	if err != nil || len(raw) == 0 {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	if _, hasAccessToken := doc["accessToken"]; hasAccessToken {
		return false
	}
	cid, _ := doc["clientId"].(string)
	csec, _ := doc["clientSecret"].(string)
	return strings.TrimSpace(cid) != "" && strings.TrimSpace(csec) != ""
}

func readKiroCLISnapshot(dbPath string) (kiroCLISnapshot, error) {
	db, err := openThirdPartySQLiteReadOnly(dbPath)
	if err != nil {
		return kiroCLISnapshot{}, err
	}
	defer db.Close()

	snap := kiroCLISnapshot{
		AuthKV: make(map[string]string),
		State:  make(map[string]string),
	}
	for _, k := range kiroCLITokenKeys {
		var val string
		if err := db.QueryRow("SELECT value FROM auth_kv WHERE key = ?", k).Scan(&val); err == nil {
			snap.AuthKV[k] = val
		} else if !errors.Is(err, sql.ErrNoRows) {
			return kiroCLISnapshot{}, err
		}
	}
	for _, k := range kiroCLIStateKeys {
		var val string
		if err := db.QueryRow("SELECT value FROM state WHERE key = ?", k).Scan(&val); err == nil {
			snap.State[k] = val
		} else if !errors.Is(err, sql.ErrNoRows) {
			return kiroCLISnapshot{}, err
		}
	}
	return snap, nil
}

func writeKiroCLISnapshot(dbPath string, snap kiroCLISnapshot) error {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	_, _ = db.Exec("PRAGMA busy_timeout=5000;")

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, k := range kiroCLITokenKeys {
		if v, ok := snap.AuthKV[k]; ok && strings.TrimSpace(v) != "" {
			if _, err := tx.Exec(
				"INSERT INTO auth_kv(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
				k, v,
			); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec("DELETE FROM auth_kv WHERE key = ?", k); err != nil {
				return err
			}
		}
	}
	for _, k := range kiroCLIStateKeys {
		if v, ok := snap.State[k]; ok && strings.TrimSpace(v) != "" {
			if _, err := tx.Exec(
				"INSERT INTO state(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
				k, v,
			); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec("DELETE FROM state WHERE key = ?", k); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
