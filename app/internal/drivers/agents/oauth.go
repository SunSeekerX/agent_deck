package registry

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	_ "github.com/mattn/go-sqlite3"
	"gopkg.in/yaml.v3"
)

var oauthAccountDetectors = map[string]func(envscan.Environment) *OAuthAccount{
	"claude":           detectClaudeOAuth,
	"codex":            detectCodexOAuth,
	"codex_desktop":    detectCodexOAuth,
	"gemini":           detectGeminiOAuth,
	"kiro":             detectKiroIDEOAuth,
	"kiro_cli":         detectKiroCLIOAuth,
	"grokbuild":        detectGrokOAuth,
	"opencode":         detectOpenCodeOAuth,
	"opencode_desktop": detectOpenCodeOAuth,
	"copilot":          detectCopilotOAuth,
	"vscode_copilot":   detectCopilotOAuth,
	"cursor":           detectCursorOAuth,
	"antigravity":      detectAntigravityIDEOAuth,
	"antigravity_cli":  detectAntigravityCLIOAuth,
}

// DetectOAuthAccount 读取目标环境中指定 Agent 的本机 OAuth 登录账号元信息（严格只读、绝不输出明文令牌）
func DetectOAuthAccount(env envscan.Environment, agentID string) *OAuthAccount {
	canonicalID := contract.DefaultRegistry.ResolveID(agentID)
	if detector, ok := oauthAccountDetectors[canonicalID]; ok {
		return detector(env)
	}
	return nil
}

// MaskAccountPrivacy 按隐私打码规则遮罩邮箱或账号名（保留可读识别度，便于截图录屏）
func MaskAccountPrivacy(raw string) string {
	return privacy.MaskAccount(raw)
}

func readFileTrimBOM(path string) ([]byte, error) {
	return readCachedFileTrimBOM(path)
}

func computeFingerprint(parts ...string) string {
	h := sha256.New()
	wrote := false
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			h.Write([]byte(s))
			h.Write([]byte{0})
			wrote = true
		}
	}
	if !wrote {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// decodeJWTPayload 以纯只读方式解码标准 JWT 的 payload JSON（不做签名校验，仅提取邮箱/套餐/过期时间）
func decodeJWTPayload(tok string) map[string]any {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) < 2 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil
		}
	}
	var claims map[string]any
	if json.Unmarshal(raw, &claims) != nil {
		return nil
	}
	return claims
}

func claimString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func claimUnixTime(m map[string]any, key string) time.Time {
	if m == nil {
		return time.Time{}
	}
	switch v := m[key].(type) {
	case float64:
		if v <= 0 {
			return time.Time{}
		}
		if v > 1e12 {
			return time.UnixMilli(int64(v)).UTC()
		}
		return time.Unix(int64(v), 0).UTC()
	case json.Number:
		if iv, err := v.Int64(); err == nil && iv > 0 {
			if iv > 1e12 {
				return time.UnixMilli(iv).UTC()
			}
			return time.Unix(iv, 0).UTC()
		}
	}
	return time.Time{}
}

func parseFlexibleTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func parseAnyTime(v any) time.Time {
	switch val := v.(type) {
	case float64:
		if val <= 0 {
			return time.Time{}
		}
		if val > 1e12 {
			return time.UnixMilli(int64(val)).UTC()
		}
		return time.Unix(int64(val), 0).UTC()
	case int64:
		if val <= 0 {
			return time.Time{}
		}
		if val > 1e12 {
			return time.UnixMilli(val).UTC()
		}
		return time.Unix(val, 0).UTC()
	case json.Number:
		if iv, err := val.Int64(); err == nil && iv > 0 {
			if iv > 1e12 {
				return time.UnixMilli(iv).UTC()
			}
			return time.Unix(iv, 0).UTC()
		}
		if fv, err := val.Float64(); err == nil && fv > 0 {
			if fv > 1e12 {
				return time.UnixMilli(int64(fv)).UTC()
			}
			return time.Unix(int64(fv), 0).UTC()
		}
	case string:
		return parseFlexibleTime(val)
	}
	return time.Time{}
}

func formatClaudePlan(subType, orgType, rateTier string) string {
	tier := strings.ToLower(strings.TrimSpace(rateTier))
	switch {
	case strings.Contains(tier, "max_20x"):
		return "Max 20x"
	case strings.Contains(tier, "max_5x"):
		return "Max 5x"
	case strings.Contains(tier, "enterprise"):
		return "Enterprise"
	case strings.Contains(tier, "team"):
		return "Team"
	}
	for _, raw := range []string{subType, orgType} {
		low := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case strings.Contains(low, "max"):
			return "Max"
		case strings.Contains(low, "pro"):
			return "Pro"
		case strings.Contains(low, "team"):
			return "Team"
		case strings.Contains(low, "enterprise"):
			return "Enterprise"
		case strings.Contains(low, "free"):
			return "Free"
		}
	}
	return strings.TrimSpace(subType)
}

func detectClaudeOAuth(env envscan.Environment) *OAuthAccount {
	statePath := env.JoinHome(".claude.json")
	credPath := env.JoinHome(".claude", ".credentials.json")

	var (
		email       string
		displayName string
		orgName     string
		orgType     string
		orgTier     string
		accountUUID string
		subType     string
		credTier    string
		expiresAt   time.Time
		hasCredFile bool
		hasRefresh  bool
		credHashSrc string
		sourcePath  string
	)

	if raw, err := readFileTrimBOM(statePath); err == nil {
		var doc struct {
			OAuthAccount *struct {
				AccountUUID               string `json:"accountUuid"`
				EmailAddress              string `json:"emailAddress"`
				DisplayName               string `json:"displayName"`
				OrganizationName          string `json:"organizationName"`
				OrganizationType          string `json:"organizationType"`
				OrganizationRateLimitTier string `json:"organizationRateLimitTier"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.OAuthAccount != nil {
			oa := doc.OAuthAccount
			email = strings.TrimSpace(oa.EmailAddress)
			displayName = strings.TrimSpace(oa.DisplayName)
			orgName = strings.TrimSpace(oa.OrganizationName)
			orgType = strings.TrimSpace(oa.OrganizationType)
			orgTier = strings.TrimSpace(oa.OrganizationRateLimitTier)
			accountUUID = strings.TrimSpace(oa.AccountUUID)
			if email != "" || accountUUID != "" {
				sourcePath = statePath
			}
		}
	}

	if raw, err := readFileTrimBOM(credPath); err == nil {
		var cred struct {
			ClaudeAiOauth *struct {
				AccessToken      string `json:"accessToken"`
				RefreshToken     string `json:"refreshToken"`
				ExpiresAt        any    `json:"expiresAt"`
				SubscriptionType string `json:"subscriptionType"`
				RateLimitTier    string `json:"rateLimitTier"`
			} `json:"claudeAiOauth"`
		}
		if json.Unmarshal(raw, &cred) == nil && cred.ClaudeAiOauth != nil {
			co := cred.ClaudeAiOauth
			if co.AccessToken != "" || co.RefreshToken != "" {
				hasCredFile = true
				hasRefresh = strings.TrimSpace(co.RefreshToken) != ""
				sourcePath = credPath
				credHashSrc = co.RefreshToken
				if credHashSrc == "" {
					credHashSrc = co.AccessToken
				}
			}
			subType = strings.TrimSpace(co.SubscriptionType)
			credTier = strings.TrimSpace(co.RateLimitTier)
			expiresAt = parseAnyTime(co.ExpiresAt)
		}
	}

	if email == "" && accountUUID == "" && !hasCredFile {
		return nil
	}

	account := email
	if account == "" {
		account = accountUUID
	}
	if account == "" {
		account = i18n.T("t_err_oauth_claude_signed_in")
	}
	if displayName == "" && orgName != "" && !strings.EqualFold(orgName, email) {
		displayName = orgName
	}

	plan := formatClaudePlan(subType, orgType, firstNonEmptyStr(credTier, orgTier))
	expired := !expiresAt.IsZero() && time.Now().UTC().After(expiresAt)
	switchHint := i18n.T("t_err_oauth_claude_switch_hint")
	canSwitch := hasCredFile
	if !hasCredFile {
		switchHint = i18n.T("t_err_oauth_claude_win_vault_hint")
	}

	return &OAuthAccount{
		Provider:        "Anthropic Claude",
		Account:         account,
		DisplayName:     displayName,
		Plan:            plan,
		AuthMethod:      "oauth",
		ExpiresAt:       expiresAt,
		Expired:         expired,
		HasRefreshToken: hasRefresh,
		Active:          true,
		SourcePath:      sourcePath,
		Fingerprint:     computeFingerprint("claude", account, accountUUID, credHashSrc),
		CanSwitch:       canSwitch,
		SwitchHint:      switchHint,
	}
}

func detectCodexOAuth(env envscan.Environment) *OAuthAccount {
	authPath := env.JoinHome(".codex", "auth.json")
	raw, err := readFileTrimBOM(authPath)
	if err != nil {
		return nil
	}
	var doc struct {
		AuthMode string `json:"auth_mode"`
		Tokens   *struct {
			IDToken      string `json:"id_token"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			AccountID    string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Tokens == nil {
		return nil
	}
	toks := doc.Tokens
	if toks.IDToken == "" && toks.AccessToken == "" && toks.RefreshToken == "" {
		return nil
	}

	var email, name, plan string
	var expiresAt time.Time
	if claims := decodeJWTPayload(toks.IDToken); claims != nil {
		email = claimString(claims, "email")
		name = claimString(claims, "name")
		expiresAt = claimUnixTime(claims, "exp")
		if authObj, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
			plan = formatChatGPTPlan(claimString(authObj, "chatgpt_plan_type"))
		}
	}
	if claims := decodeJWTPayload(toks.AccessToken); claims != nil {
		if email == "" {
			email = claimString(claims, "email")
		}
		if accExp := claimUnixTime(claims, "exp"); !accExp.IsZero() {
			expiresAt = accExp
		}
		if plan == "" {
			if authObj, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
				plan = formatChatGPTPlan(claimString(authObj, "chatgpt_plan_type"))
			}
		}
	}

	account := email
	if account == "" && toks.AccountID != "" {
		account = "ChatGPT (" + truncateStr(toks.AccountID, 12) + ")"
	}
	if account == "" {
		account = i18n.T("t_err_oauth_chatgpt_signed_in")
	}
	authMode := strings.TrimSpace(doc.AuthMode)
	if authMode == "" {
		authMode = "chatgpt"
	}
	expired := !expiresAt.IsZero() && time.Now().UTC().After(expiresAt)

	return &OAuthAccount{
		Provider:        "OpenAI ChatGPT",
		Account:         account,
		DisplayName:     name,
		Plan:            plan,
		AuthMethod:      authMode,
		ExpiresAt:       expiresAt,
		Expired:         expired,
		HasRefreshToken: strings.TrimSpace(toks.RefreshToken) != "",
		Active:          true,
		SourcePath:      authPath,
		Fingerprint:     computeFingerprint("codex", email, toks.AccountID, toks.RefreshToken),
		CanSwitch:       true,
		SwitchHint:      i18n.T("t_err_oauth_codex_switch_hint"),
	}
}

func formatChatGPTPlan(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "plus":
		return "ChatGPT Plus"
	case "pro":
		return "ChatGPT Pro"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	case "free":
		return "Free"
	default:
		return strings.TrimSpace(raw)
	}
}

func detectGeminiOAuth(env envscan.Environment) *OAuthAccount {
	accPath := env.JoinHome(".gemini", "google_accounts.json")
	credsPath := env.JoinHome(".gemini", "oauth_creds.json")

	var (
		activeEmail string
		oldEmails   []string
		expiresAt   time.Time
		hasCreds    bool
		hasRefresh  bool
		credEmail   string
		hashSrc     string
		sourcePath  string
	)

	if raw, err := readFileTrimBOM(accPath); err == nil {
		var doc struct {
			Active string   `json:"active"`
			Old    []string `json:"old"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			activeEmail = strings.TrimSpace(doc.Active)
			oldEmails = doc.Old
			if activeEmail != "" || len(oldEmails) > 0 {
				sourcePath = accPath
			}
		}
	}

	if raw, err := readFileTrimBOM(credsPath); err == nil {
		var doc struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			IDToken      string `json:"id_token"`
			ExpiryDate   any    `json:"expiry_date"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			if doc.AccessToken != "" || doc.RefreshToken != "" {
				hasCreds = true
				hasRefresh = strings.TrimSpace(doc.RefreshToken) != ""
				sourcePath = credsPath
				hashSrc = firstNonEmptyStr(doc.RefreshToken, doc.AccessToken)
			}
			expiresAt = parseAnyTime(doc.ExpiryDate)
			if claims := decodeJWTPayload(doc.IDToken); claims != nil {
				credEmail = claimString(claims, "email")
			}
		}
	}

	email := firstNonEmptyStr(activeEmail, credEmail)
	active := activeEmail != "" || hasCreds
	if !active && len(oldEmails) > 0 {
		return &OAuthAccount{
			Provider:    "Google OAuth",
			Account:     strings.TrimSpace(oldEmails[0]),
			AuthMethod:  i18n.T("t_err_oauth_gemini_inactive_method"),
			Active:      false,
			SourcePath:  accPath,
			Fingerprint: computeFingerprint("gemini-old", oldEmails[0]),
			CanSwitch:   false,
			SwitchHint:  i18n.T("t_err_oauth_gemini_inactive_hint"),
		}
	}
	if !active {
		return nil
	}
	if email == "" {
		email = i18n.T("t_err_oauth_google_signed_in")
	}
	expired := !expiresAt.IsZero() && time.Now().UTC().After(expiresAt)

	return &OAuthAccount{
		Provider:        "Google OAuth",
		Account:         email,
		AuthMethod:      "oauth",
		ExpiresAt:       expiresAt,
		Expired:         expired,
		HasRefreshToken: hasRefresh,
		Active:          true,
		SourcePath:      sourcePath,
		Fingerprint:     computeFingerprint("gemini", email, hashSrc),
		CanSwitch:       hasCreds || activeEmail != "",
		SwitchHint:      i18n.T("t_err_oauth_gemini_switch_hint"),
	}
}

func kiroCLIDBPath(env envscan.Environment) string {
	if env.Kind == envscan.KindWindows {
		localBase := env.LocalAppDataDir
		if localBase == "" && env.HomeDir != "" {
			localBase = filepath.Join(env.HomeDir, "AppData", "Local")
		}
		if localBase != "" {
			p := filepath.Join(localBase, "kiro-cli", "data.sqlite3")
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
		if env.AppDataDir != "" {
			p := filepath.Join(env.AppDataDir, "kiro-cli", "data.sqlite3")
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
		return ""
	}
	p := env.JoinXDGData("kiro-cli", "data.sqlite3")
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p
	}
	return ""
}

func detectKiroIDEOAuth(env envscan.Environment) *OAuthAccount {
	tokenPath := env.JoinHome(".aws", "sso", "cache", "kiro-auth-token.json")
	raw, err := readFileTrimBOM(tokenPath)
	if err != nil {
		return nil
	}
	var doc struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		ProfileArn   string `json:"profileArn"`
		ExpiresAt    string `json:"expiresAt"`
		AuthMethod   string `json:"authMethod"`
		Provider     string `json:"provider"`
		Region       string `json:"region"`
	}
	if json.Unmarshal(raw, &doc) != nil || (doc.AccessToken == "" && doc.RefreshToken == "") {
		return nil
	}
	return buildKiroOAuthAccount(
		"kiro",
		"IDE",
		tokenPath,
		strings.TrimSpace(doc.Provider),
		strings.TrimSpace(doc.AuthMethod),
		strings.TrimSpace(doc.ProfileArn),
		strings.TrimSpace(doc.Region),
		parseFlexibleTime(doc.ExpiresAt),
		doc.AccessToken,
		doc.RefreshToken,
		i18n.T("t_err_oauth_kiro_switch_hint"),
	)
}

func detectKiroCLIOAuth(env envscan.Environment) *OAuthAccount {
	cliDB := kiroCLIDBPath(env)
	if cliDB == "" {
		return nil
	}
	snap, err := readKiroCLISnapshot(cliDB)
	if err != nil || len(snap.AuthKV) == 0 {
		return nil
	}
	var (
		provider     string
		authMethod   string
		profileArn   string
		region       string
		expiresAt    time.Time
		accessToken  string
		refreshToken string
	)
	if rawTok := snap.AuthKV["kirocli:social:token"]; rawTok != "" {
		var st struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresAt    string `json:"expires_at"`
			ProfileArn   string `json:"profile_arn"`
			Provider     string `json:"provider"`
			AuthMethod   string `json:"auth_method"`
		}
		if json.Unmarshal([]byte(rawTok), &st) == nil {
			provider = strings.TrimSpace(st.Provider)
			authMethod = firstNonEmptyStr(st.AuthMethod, "social")
			profileArn = strings.TrimSpace(st.ProfileArn)
			expiresAt = parseFlexibleTime(st.ExpiresAt)
			accessToken = st.AccessToken
			refreshToken = st.RefreshToken
		}
	} else if rawTok := snap.AuthKV["kirocli:odic:token"]; rawTok != "" {
		var ot struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresAt    string `json:"expires_at"`
			Region       string `json:"region"`
		}
		if json.Unmarshal([]byte(rawTok), &ot) == nil {
			provider = "BuilderId"
			authMethod = "IdC"
			region = strings.TrimSpace(ot.Region)
			expiresAt = parseFlexibleTime(ot.ExpiresAt)
			accessToken = ot.AccessToken
			refreshToken = ot.RefreshToken
		}
	}
	if accessToken == "" && refreshToken == "" {
		return nil
	}
	return buildKiroOAuthAccount(
		"kiro_cli",
		"CLI",
		cliDB,
		provider,
		authMethod,
		profileArn,
		region,
		expiresAt,
		accessToken,
		refreshToken,
		i18n.T("t_err_oauth_kiro_switch_hint_cli"),
	)
}

func buildKiroOAuthAccount(
	fpPrefix, scopeTag, sourcePath, provider, authMethod, profileArn, region string,
	expiresAt time.Time,
	accessToken, refreshToken, switchHint string,
) *OAuthAccount {
	email := ""
	if claims := decodeJWTPayload(accessToken); claims != nil {
		email = claimString(claims, "email")
	}

	provLabel := normalizeKiroProvider(provider)
	account := email
	if account == "" {
		if idx := strings.LastIndex(profileArn, "/"); idx >= 0 && idx+1 < len(profileArn) {
			account = provLabel + " · " + profileArn[idx+1:]
		} else if region != "" {
			account = provLabel + " · " + region
		} else {
			account = provLabel + " OAuth"
		}
	}

	plan := scopeTag
	if authMethod != "" {
		if plan != "" {
			plan = authMethod + " · " + plan
		} else {
			plan = authMethod
		}
	}

	expired := !expiresAt.IsZero() && time.Now().UTC().After(expiresAt)
	return &OAuthAccount{
		Provider:        "Kiro (" + provLabel + ")",
		Account:         account,
		Plan:            plan,
		AuthMethod:      firstNonEmptyStr(authMethod, "oauth"),
		ExpiresAt:       expiresAt,
		Expired:         expired,
		HasRefreshToken: strings.TrimSpace(refreshToken) != "",
		Active:          true,
		SourcePath:      sourcePath,
		Fingerprint:     computeFingerprint(fpPrefix, provLabel, profileArn, firstNonEmptyStr(refreshToken, accessToken)),
		CanSwitch:       true,
		SwitchHint:      switchHint,
	}
}

func normalizeKiroProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "google":
		return "Google"
	case "github":
		return "GitHub"
	case "builderid", "aws":
		return "BuilderId"
	case "enterprise", "idc":
		return "Enterprise SSO"
	default:
		if strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
		return "Kiro"
	}
}

const (
	grokDefaultOAuth2Issuer   = "https://auth.x.ai"
	grokDefaultOAuth2ClientID = "b1a00492-073a-47ea-816f-4c329264a828"
	grokDefaultOAuth2Scope    = grokDefaultOAuth2Issuer + "::" + grokDefaultOAuth2ClientID
	grokAPIKeyScope           = "xai::api_key"
	grokLegacyScope           = "https://accounts.x.ai/sign-in"
)

// GrokAuthEntry 表示从 ~/.grok/auth.json 按官方作用域规范选出的单条可用认证记录。
type GrokAuthEntry struct {
	Scope        string
	Key          string
	AuthMode     string // 规范化后的模式：oidc / api_key / external / ""（旧版无模式字段）
	UserID       string
	Email        string
	FirstName    string
	LastName     string
	RefreshToken string
	ExpiresAt    time.Time
}

// GrokAuthMeta 记录收藏 Grok 账号快照时解析出的目标作用域与认证方式约束，确保账号池与首页选型完全一致。
type GrokAuthMeta struct {
	Teams             []string `json:"teams,omitempty"`
	Scope             string   `json:"scope,omitempty"`
	PreferredMethod   string   `json:"preferred_method,omitempty"`
	ConfiguredScope   string   `json:"configured_scope,omitempty"`
	DisableAPIKeyAuth bool     `json:"disable_api_key_auth,omitempty"`
}

func grokAuthPolicy(raw []byte, getenv func(string) string) (GrokAuthMeta, bool) {
	var p GrokAuthMeta
	doc, err := formats.ParseTOML(string(raw))
	if err != nil {
		return p, false
	}
	section := mapField(doc, "grok_com_config")
	if section == nil {
		section = mapField(doc, "auth")
	}
	p.PreferredMethod = strings.ToLower(stringField(section, "preferred_method"))
	if p.PreferredMethod != "" && p.PreferredMethod != "api_key" && p.PreferredMethod != "oidc" {
		return p, false
	}
	p.DisableAPIKeyAuth, _ = section["disable_api_key_auth"].(bool)
	pin := section["force_login_team_uuid"]
	if getenv != nil {
		switch strings.ToLower(strings.TrimSpace(getenv("GROK_DISABLE_API_KEY_AUTH"))) {
		case "", "0", "false", "off", "no":
		default:
			p.DisableAPIKeyAuth = true
		}
		if team := strings.TrimSpace(getenv("GROK_FORCE_LOGIN_TEAM_ID")); team != "" {
			if strings.HasPrefix(team, "[") {
				var teams []string
				if json.Unmarshal([]byte(team), &teams) != nil {
					return p, false
				}
				pin = teams
			} else {
				pin = team
			}
		}
	}
	if pin != nil {
		p.DisableAPIKeyAuth = true
		switch v := pin.(type) {
		case string:
			p.Teams = []string{strings.TrimSpace(v)}
		case []string:
			p.Teams = v
		case []any:
			for _, r := range v {
				id, _ := r.(string)
				p.Teams = append(p.Teams, strings.TrimSpace(id))
			}
		default:
			return p, false
		}
		if len(p.Teams) == 0 || containsString(p.Teams, "") {
			return p, false
		}
	}
	for _, kind := range []string{"oidc", "oauth2"} {
		c := mapField(section, kind)
		if c == nil {
			continue
		}
		issuer := strings.TrimRight(stringField(c, "issuer"), "/")
		client := stringField(c, "client_id")
		if kind == "oauth2" {
			issuer = firstNonEmptyStr(issuer, grokDefaultOAuth2Issuer)
			client = firstNonEmptyStr(client, grokDefaultOAuth2ClientID)
		}
		if issuer == "" || client == "" {
			return p, false
		}
		p.ConfiguredScope = issuer + "::" + client
		break
	}
	return p, true
}

func grokEnvironmentPolicy(env envscan.Environment) (GrokAuthMeta, bool) {
	cfg, err := readFileTrimBOM(env.JoinHome(".grok", "config.toml"))
	if err != nil && !os.IsNotExist(err) {
		return GrokAuthMeta{}, false
	}
	getenv := os.Getenv
	if env.Kind == envscan.KindWSL {
		getenv = buildWSLEnvLookup(env)
	}
	return grokAuthPolicy(cfg, getenv)
}

func readGrokAuth(env envscan.Environment) ([]byte, GrokAuthMeta, GrokAuthEntry, bool) {
	raw, err := readFileTrimBOM(env.JoinHome(".grok", "auth.json"))
	if err != nil {
		return nil, GrokAuthMeta{}, GrokAuthEntry{}, false
	}
	p, ok := grokEnvironmentPolicy(env)
	if !ok {
		return nil, p, GrokAuthEntry{}, false
	}
	ent, ok := selectGrokEntry(raw, p, nil)
	p.Scope = ent.Scope
	return raw, p, ent, ok
}

// SavedGrokAuthEntry checks the saved identity before exposing a credential to the pool.
func SavedGrokAuthEntry(acc SavedOAuthAccount) (GrokAuthEntry, bool) {
	return savedGrokEntry(acc, false)
}

func savedGrokEntry(acc SavedOAuthAccount, allowExternal bool) (GrokAuthEntry, bool) {
	var raw []byte
	var p GrokAuthMeta
	for _, f := range acc.Files {
		switch f.RelKey {
		case "grok_auth":
			raw = []byte(f.Content)
		case "grok_auth_meta":
			if json.Unmarshal([]byte(f.Content), &p) != nil || strings.TrimSpace(p.Scope) == "" {
				return GrokAuthEntry{}, false
			}
		}
	}
	ent, ok := selectGrokEntry(raw, p, &acc)
	if !ok || (!allowExternal && ent.AuthMode == "external") {
		return GrokAuthEntry{}, false
	}
	return ent, true
}

func selectGrokEntry(authRaw []byte, policy GrokAuthMeta, saved *SavedOAuthAccount) (GrokAuthEntry, bool) {
	var entries map[string]struct {
		Key      string `json:"key"`
		AuthMode string `json:"auth_mode"`

		UserID       string `json:"user_id"`
		Email        string `json:"email"`
		FirstName    string `json:"first_name"`
		LastName     string `json:"last_name"`
		RefreshToken string `json:"refresh_token"`
		ExpiresAt    string `json:"expires_at"`
		OIDCIssuer   string `json:"oidc_issuer"`
	}
	if json.Unmarshal(authRaw, &entries) != nil {
		return GrokAuthEntry{}, false
	}
	var selected GrokAuthEntry
	best := 100
	for scope, ent := range entries {
		if scope == "" || policy.Scope != "" && policy.Scope != scope || strings.TrimSpace(ent.Key) == "" {
			continue
		}
		mode := strings.ToLower(strings.TrimSpace(ent.AuthMode))
		if mode == "" {
			if scope == grokAPIKeyScope {
				mode = "api_key"
			} else if ent.OIDCIssuer != "" || ent.RefreshToken != "" || strings.HasPrefix(scope, grokDefaultOAuth2Issuer+"::") {
				mode = "oidc"
			}
		}
		if mode != "oidc" && mode != "api_key" && mode != "external" {
			continue
		}
		if policy.PreferredMethod != "" && policy.PreferredMethod != mode {
			continue
		}
		if (mode == "api_key") != (scope == grokAPIKeyScope) || mode == "api_key" && policy.DisableAPIKeyAuth {
			continue
		}
		if policy.PreferredMethod != "api_key" && policy.ConfiguredScope != "" && (scope != policy.ConfiguredScope || mode == "api_key") {
			continue
		}
		exp := parseFlexibleTime(ent.ExpiresAt)
		email := strings.TrimSpace(ent.Email)
		claims := decodeJWTPayload(ent.Key)
		if claims != nil {
			if email == "" {
				email = claimString(claims, "email")
			}
			if exp.IsZero() {
				exp = claimUnixTime(claims, "exp")
			}
		}

		if len(policy.Teams) > 0 {
			id := firstNonEmptyStr(claimString(claims, "principal_id"), claimString(claims, "principalId"))
			if id == "" || !containsString(policy.Teams, id) {
				continue
			}
		}
		candidate := GrokAuthEntry{Scope: scope, Key: strings.TrimSpace(ent.Key), AuthMode: mode, Email: email, UserID: strings.TrimSpace(ent.UserID), FirstName: strings.TrimSpace(ent.FirstName), LastName: strings.TrimSpace(ent.LastName), RefreshToken: strings.TrimSpace(ent.RefreshToken), ExpiresAt: exp}
		if saved != nil {
			if saved.AuthMethod != "" && !strings.EqualFold(saved.AuthMethod, mode) {
				continue
			}
			if saved.Fingerprint != "" || (policy.Scope == "" && (len(entries) > 1 || saved.Account != "")) {
				if saved.Fingerprint != "" {
					legacy := computeFingerprint("grok", saved.Account, candidate.UserID, firstNonEmptyStr(candidate.RefreshToken, candidate.Key))
					if saved.Fingerprint != legacy && saved.Fingerprint != candidate.fingerprint(saved.Account) {
						continue
					}
				} else if saved.Account == "" || (!strings.EqualFold(saved.Account, email) && saved.Account != candidate.UserID) {
					continue
				}
			}
			if selected.Scope != "" {
				return GrokAuthEntry{}, false
			}
			selected = candidate
			continue
		}
		rank := 0
		if policy.ConfiguredScope == "" && scope != grokDefaultOAuth2Scope {
			switch {
			case scope == grokLegacyScope:
				rank = 1
			case scope == grokAPIKeyScope:
				rank = 2
			case len(entries) == 1 && policy.PreferredMethod == "":
				rank = 3
			default:
				continue
			}
		}
		if rank < best {
			selected = candidate
			best = rank
		}
	}
	return selected, selected.Scope != ""
}

func (e GrokAuthEntry) fingerprint(account string) string {
	return computeFingerprint("grok", e.Scope, account, e.UserID, firstNonEmptyStr(e.RefreshToken, e.Key))
}

func detectGrokOAuth(env envscan.Environment) *OAuthAccount {
	authPath := env.JoinHome(".grok", "auth.json")
	_, _, ent, ok := readGrokAuth(env)
	if !ok {
		return nil
	}

	name := strings.TrimSpace(ent.FirstName + " " + ent.LastName)
	account := firstNonEmptyStr(ent.Email, ent.UserID, i18n.T("t_err_oauth_xai_signed_in"))
	mode := firstNonEmptyStr(ent.AuthMode, "oidc")
	provider := "xAI OIDC"
	switch mode {
	case "api_key":
		provider = "xAI API"
	case "external":
		provider = "xAI External"
	}
	return &OAuthAccount{
		Provider:        provider,
		Account:         account,
		DisplayName:     name,
		Plan:            strings.ToUpper(mode),
		AuthMethod:      mode,
		ExpiresAt:       ent.ExpiresAt,
		Expired:         !ent.ExpiresAt.IsZero() && time.Now().UTC().After(ent.ExpiresAt),
		HasRefreshToken: ent.RefreshToken != "",
		Active:          true,
		SourcePath:      authPath,
		Fingerprint:     ent.fingerprint(account),
		CanSwitch:       true,
		SwitchHint:      i18n.T("t_err_oauth_grok_switch_hint"),
	}
}

func detectOpenCodeOAuth(env envscan.Environment) *OAuthAccount {
	authPath := env.JoinXDGData("opencode", "auth.json")
	raw, err := readFileTrimBOM(authPath)
	if err != nil {
		return nil
	}
	var providers map[string]struct {
		Type      string `json:"type"`
		Access    string `json:"access"`
		Refresh   string `json:"refresh"`
		Expires   any    `json:"expires"`
		AccountID string `json:"accountId"`
	}
	if json.Unmarshal(raw, &providers) != nil || len(providers) == 0 {
		return nil
	}

	var activeProvs []string
	var hashParts []string
	var earliestExp time.Time
	hasRefresh := false
	for name, p := range providers {
		if !strings.EqualFold(p.Type, "oauth") && p.Refresh == "" {
			continue
		}
		if strings.TrimSpace(p.Refresh) != "" {
			hasRefresh = true
		}
		activeProvs = append(activeProvs, name)
		hashParts = append(hashParts, name+":"+firstNonEmptyStr(p.Refresh, p.Access))
		if t := parseAnyTime(p.Expires); !t.IsZero() {
			if earliestExp.IsZero() || t.Before(earliestExp) {
				earliestExp = t
			}
		}
	}
	if len(activeProvs) == 0 {
		return nil
	}
	sort.Strings(activeProvs)
	sort.Strings(hashParts)

	return &OAuthAccount{
		Provider:        "OpenCode OAuth",
		Account:         strings.Join(activeProvs, ", "),
		Plan:            i18n.T("t_err_oauth_opencode_multi_plan"),
		AuthMethod:      "oauth",
		ExpiresAt:       earliestExp,
		Expired:         !earliestExp.IsZero() && time.Now().UTC().After(earliestExp),
		HasRefreshToken: hasRefresh,
		Active:          true,
		SourcePath:      authPath,
		Fingerprint:     computeFingerprint(append([]string{"opencode"}, hashParts...)...),
		CanSwitch:       true,
		SwitchHint:      i18n.T("t_err_oauth_opencode_switch_hint"),
	}
}

func detectCopilotOAuth(env envscan.Environment) *OAuthAccount {
	// 1. ~/.copilot/hosts.json
	hostsPath := env.JoinHome(".copilot", "hosts.json")
	if raw, err := readFileTrimBOM(hostsPath); err == nil {
		var hosts map[string]struct {
			User       string `json:"user"`
			OAuthToken string `json:"oauth_token"`
		}
		if json.Unmarshal(raw, &hosts) == nil {
			for host, entry := range hosts {
				if entry.User != "" || entry.OAuthToken != "" {
					acc := firstNonEmptyStr(entry.User, host)
					return &OAuthAccount{
						Provider:    "GitHub OAuth",
						Account:     acc,
						AuthMethod:  "oauth",
						Active:      true,
						SourcePath:  hostsPath,
						Fingerprint: computeFingerprint("copilot", acc, entry.OAuthToken),
						CanSwitch:   true,
						SwitchHint:  i18n.T("t_err_oauth_copilot_hosts_hint"),
					}
				}
			}
		}
	}

	// 2. ~/.copilot/config.json（支持 UTF-8 BOM、JSONC 注释与 logged_in_users / last_logged_in_user / user）
	cfgPath := env.JoinHome(".copilot", "config.json")
	if raw, err := readFileTrimBOM(cfgPath); err == nil {
		cleaned := formats.StripJSONCComments(string(raw))
		var doc struct {
			User             string `json:"user"`
			LastLoggedInUser *struct {
				Login string `json:"login"`
				Host  string `json:"host"`
			} `json:"last_logged_in_user"`
			LoggedInUsers []struct {
				Login string `json:"login"`
				Host  string `json:"host"`
			} `json:"logged_in_users"`
		}
		if json.Unmarshal([]byte(cleaned), &doc) == nil {
			user := strings.TrimSpace(doc.User)
			if user == "" && doc.LastLoggedInUser != nil {
				user = strings.TrimSpace(doc.LastLoggedInUser.Login)
			}
			if user == "" && len(doc.LoggedInUsers) > 0 {
				user = strings.TrimSpace(doc.LoggedInUsers[0].Login)
			}
			if user != "" {
				return &OAuthAccount{
					Provider:    "GitHub OAuth",
					Account:     user,
					AuthMethod:  "oauth",
					Active:      true,
					SourcePath:  cfgPath,
					Fingerprint: computeFingerprint("copilot-cfg", user),
					CanSwitch:   true,
					SwitchHint:  i18n.T("t_err_oauth_copilot_cfg_hint"),
				}
			}
		}
	}

	// 3. ~/.config/gh/hosts.yml 回退
	ghPath := env.JoinXDGConfig("gh", "hosts.yml")
	if raw, err := readFileTrimBOM(ghPath); err == nil {
		var hosts map[string]struct {
			User       string `yaml:"user"`
			OAuthToken string `yaml:"oauth_token"`
		}
		if yaml.Unmarshal(raw, &hosts) == nil {
			if gh, ok := hosts["github.com"]; ok && gh.User != "" {
				return &OAuthAccount{
					Provider:    "GitHub CLI",
					Account:     gh.User,
					AuthMethod:  "gh-oauth",
					Active:      true,
					SourcePath:  ghPath,
					Fingerprint: computeFingerprint("gh", gh.User, gh.OAuthToken),
					CanSwitch:   false,
					SwitchHint:  i18n.T("t_err_oauth_gh_cli_hint"),
				}
			}
		}
	}
	return nil
}

func detectCursorOAuth(env envscan.Environment) *OAuthAccount {
	dbPath := env.JoinAppData("Cursor", "User", "globalStorage", "state.vscdb")
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() {
		return nil
	}
	kv, err := readVSCodeStateKeys(dbPath, []string{"cursorAuth/cachedEmail", "cursorAuth/stripeMembershipType"})
	if err != nil {
		return nil
	}
	email := strings.TrimSpace(kv["cursorAuth/cachedEmail"])
	plan := strings.TrimSpace(kv["cursorAuth/stripeMembershipType"])
	if email == "" && plan == "" {
		return nil
	}
	return &OAuthAccount{
		Provider:    "Cursor Account",
		Account:     firstNonEmptyStr(email, i18n.T("t_err_oauth_cursor_signed_in")),
		Plan:        strings.ToUpper(plan),
		AuthMethod:  "ide-session",
		Active:      true,
		SourcePath:  dbPath,
		Fingerprint: computeFingerprint("cursor", email, plan),
		CanSwitch:   false,
		SwitchHint:  i18n.T("t_err_oauth_cursor_readonly_hint"),
	}
}

func detectAntigravityCLIOAuth(env envscan.Environment) *OAuthAccount {
	// 1. 优先读取官方 Antigravity CLI OAuth 令牌文件（~/.gemini/antigravity-cli/antigravity-oauth-token）
	for _, tokPath := range []string{
		env.JoinHome(".gemini", "antigravity-cli", "antigravity-oauth-token"),
		env.JoinHome(".gemini", "antigravity", "antigravity-oauth-token"),
	} {
		raw, err := readFileTrimBOM(tokPath)
		if err != nil {
			continue
		}
		var doc struct {
			AuthMethod   string `json:"auth_method"`
			IDTokenEmail string `json:"id_token_email"`
			Email        string `json:"email"`
			Token        *struct {
				AccessToken  string `json:"access_token"`
				RefreshToken string `json:"refresh_token"`
				IDToken      string `json:"id_token"`
				TokenType    string `json:"token_type"`
				Expiry       string `json:"expiry"`
				ExpiresAt    any    `json:"expires_at"`
			} `json:"token"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Expiry       string `json:"expiry"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		var accessTok, refreshTok, idTok string
		var exp time.Time
		if doc.Token != nil {
			accessTok = strings.TrimSpace(doc.Token.AccessToken)
			refreshTok = strings.TrimSpace(doc.Token.RefreshToken)
			idTok = strings.TrimSpace(doc.Token.IDToken)
			exp = parseFlexibleTime(doc.Token.Expiry)
			if exp.IsZero() {
				exp = parseAnyTime(doc.Token.ExpiresAt)
			}
		}
		if accessTok == "" {
			accessTok = strings.TrimSpace(doc.AccessToken)
		}
		if refreshTok == "" {
			refreshTok = strings.TrimSpace(doc.RefreshToken)
		}
		if exp.IsZero() {
			exp = parseFlexibleTime(doc.Expiry)
		}
		email := firstNonEmptyStr(doc.IDTokenEmail, doc.Email)
		if email == "" {
			if claims := decodeJWTPayload(firstNonEmptyStr(idTok, accessTok)); claims != nil {
				email = claimString(claims, "email")
			}
		}
		if email == "" && accessTok == "" && refreshTok == "" {
			continue
		}
		plan := "CLI"
		switch strings.ToLower(strings.TrimSpace(doc.AuthMethod)) {
		case "consumer":
			plan = "Consumer"
		case "enterprise", "workspace":
			plan = "Enterprise"
		default:
			if m := strings.TrimSpace(doc.AuthMethod); m != "" {
				plan = m
			}
		}
		acc := firstNonEmptyStr(email, i18n.T("t_err_oauth_google_signed_in"))
		return &OAuthAccount{
			Provider:        "Google (Antigravity)",
			Account:         acc,
			Plan:            plan,
			AuthMethod:      firstNonEmptyStr(doc.AuthMethod, "oauth"),
			ExpiresAt:       exp,
			Expired:         !exp.IsZero() && time.Now().UTC().After(exp),
			HasRefreshToken: refreshTok != "",
			Active:          true,
			SourcePath:      tokPath,
			Fingerprint:     computeFingerprint("agy-cli", acc, firstNonEmptyStr(refreshTok, accessTok)),
			CanSwitch:       true,
			SwitchHint:      i18n.T("t_err_oauth_antigravity_cli_switch_hint"),
		}
	}

	// 2. 兼容旧版/备选 CLI Google 账号元数据文件
	accPath := env.JoinHome(".gemini", "antigravity-cli", "google_accounts.json")
	if raw, err := readFileTrimBOM(accPath); err == nil {
		var doc struct {
			Active string `json:"active"`
		}
		if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.Active) != "" {
			return &OAuthAccount{
				Provider:    "Google OAuth",
				Account:     strings.TrimSpace(doc.Active),
				AuthMethod:  "oauth",
				Active:      true,
				SourcePath:  accPath,
				Fingerprint: computeFingerprint("agy-cli", doc.Active),
				CanSwitch:   false,
				SwitchHint:  i18n.T("t_err_oauth_antigravity_cli_hint"),
			}
		}
	}
	return nil
}

func detectAntigravityIDEOAuth(env envscan.Environment) *OAuthAccount {
	// 仅读取 Antigravity IDE state.vscdb（严格与 agy CLI OAuth 令牌分离）
	dbPath := env.JoinAppData("Antigravity", "User", "globalStorage", "state.vscdb")
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() {
		return nil
	}
	kv, err := readVSCodeStateKeys(dbPath, []string{"antigravityAuthStatus"})
	if err != nil {
		return nil
	}
	rawStatus := strings.TrimSpace(kv["antigravityAuthStatus"])
	if rawStatus == "" {
		return nil
	}
	var statusDoc struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if json.Unmarshal([]byte(rawStatus), &statusDoc) == nil && (statusDoc.Email != "" || statusDoc.Name != "") {
		return &OAuthAccount{
			Provider:    "Google (Antigravity)",
			Account:     firstNonEmptyStr(statusDoc.Email, statusDoc.Name),
			DisplayName: statusDoc.Name,
			AuthMethod:  "ide-oauth",
			Active:      true,
			SourcePath:  dbPath,
			Fingerprint: computeFingerprint("agy-ide", statusDoc.Email, statusDoc.Name),
			CanSwitch:   false,
			SwitchHint:  i18n.T("t_err_oauth_antigravity_ide_hint"),
		}
	}
	return nil
}

// openThirdPartySQLiteReadOnly 以严格只读模式打开第三方 IDE/CLI 的 SQLite 数据库，避免触发 WAL 恢复写入或锁盘
func openThirdPartySQLiteReadOnly(dbPath string) (*sql.DB, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	buildURI := func(immutable bool) string {
		slash := filepath.ToSlash(dbPath)
		if len(slash) >= 2 && slash[1] == ':' && !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		escaped := (&url.URL{Path: slash}).EscapedPath()
		params := []string{"mode=ro", "_busy_timeout=400", "_query_only=1"}
		if immutable {
			params = append(params, "immutable=1")
		}
		return "file:" + escaped + "?" + strings.Join(params, "&")
	}

	db, err := sql.Open("sqlite3", buildURI(false))
	if err == nil {
		db.SetMaxOpenConns(1)
		var probe int
		if pingErr := db.QueryRow("SELECT 1 FROM sqlite_master LIMIT 1").Scan(&probe); pingErr == nil || errors.Is(pingErr, sql.ErrNoRows) {
			return db, nil
		}
		_ = db.Close()
	}
	// 有活跃 WAL 时不走 immutable，避免读到旧快照
	if walInfo, werr := os.Stat(dbPath + "-wal"); werr == nil && walInfo.Size() > 0 {
		if err != nil {
			return nil, err
		}
		return nil, os.ErrPermission
	}
	db, err = sql.Open("sqlite3", buildURI(true))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var probe int
	if pingErr := db.QueryRow("SELECT 1 FROM sqlite_master LIMIT 1").Scan(&probe); pingErr != nil && !errors.Is(pingErr, sql.ErrNoRows) {
		_ = db.Close()
		return nil, pingErr
	}
	return db, nil
}

func readVSCodeStateKeys(dbPath string, keys []string) (map[string]string, error) {
	db, err := openThirdPartySQLiteReadOnly(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	out := make(map[string]string, len(keys))
	for _, k := range keys {
		var val string
		if err := db.QueryRow("SELECT value FROM ItemTable WHERE key = ?", k).Scan(&val); err == nil {
			out[k] = val
		}
	}
	return out, nil
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateStr(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}
