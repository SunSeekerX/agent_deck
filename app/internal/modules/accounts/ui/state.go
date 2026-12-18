package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
)

// savedAccountsSnapshotSetter matches agents/ui.Module.SetSavedAccounts without importing modules/agents,
// allowing accounts/ui to push a freshly loaded vault snapshot directly and skip a second DPAPI decrypt pass.
type savedAccountsSnapshotSetter interface {
	SetSavedAccounts(list []registry.SavedOAuthAccount)
}

// accountNoteModalState 持有编辑 OAuth 账号收藏备注弹窗状态
type accountNoteModalState struct {
	Open         bool
	AccountID    string
	AgentName    string
	AccountRaw   string
	AccountLabel string
	Note         string
}

// accountSwitchGuardModalState 切号前未收藏防丢安全检查弹窗状态
type accountSwitchGuardModalState struct {
	Open             bool
	Target           registry.SavedOAuthAccount
	UnsavedCurrent   *registry.DiscoveredAgent
	SaveCurrentFirst bool
	Busy             bool
}

// accountEnvSyncModalState 跨环境同步账号弹窗状态（默认仅复制到目标账号库，可选立即切换并带切前防覆盖保护）
type accountEnvSyncModalState struct {
	Open              bool
	ProbeSeq          uint64
	Probing           bool
	Busy              bool
	Source            registry.SavedOAuthAccount
	TargetEnv         envscan.Environment
	Mode              int // 0=仅复制到目标账号库（默认）, 1=复制并立即切换登录
	TargetActive      *registry.OAuthAccount
	TargetAgent       *registry.DiscoveredAgent
	TargetActiveSaved bool
	SaveTargetFirst   bool
	SourceInTarget    bool
}

// vaultCryptoModalState 加密导出/导入 OAuth 账号库弹窗状态
type vaultCryptoModalState struct {
	Open       bool
	Mode       int // 0=导出, 1=导入
	Passphrase string
	ShowPass   bool
	FilePath   string
	Payload    string
	Busy       bool
	StatusMsg  string
	ErrMsg     string
}

// --- 通过 L2 AgentRuntimePort 读取运行时数据 ---

func (m *Module) agentPort() registry.AgentRuntimePort {
	svc, ok := host.UseService[registry.AgentRuntimePort](m.host)
	if !ok {
		return nil
	}
	return svc
}

func (m *Module) agents() []registry.DiscoveredAgent {
	if m.hasAgentOverride {
		return m.agentOverride
	}
	if p := m.agentPort(); p != nil {
		return p.Agents()
	}
	return nil
}

func (m *Module) savedAccounts() []registry.SavedOAuthAccount {
	if m.hasAccountOverride {
		return m.accountOverride
	}
	if p := m.agentPort(); p != nil {
		return p.SavedAccounts()
	}
	return nil
}

func (m *Module) applyFreshSavedAccounts(list []registry.SavedOAuthAccount, listErr error) {
	p := m.agentPort()
	if listErr != nil {
		if p != nil {
			p.RefreshAccounts()
		}
		return
	}
	if p != nil {
		if setter, ok := p.(savedAccountsSnapshotSetter); ok {
			setter.SetSavedAccounts(list)
			m.hasAccountOverride = false
			m.accountOverride = nil
			if m.host != nil && m.host.Events() != nil {
				installed := 0
				for _, ag := range p.Agents() {
					if ag.Installed {
						installed++
					}
				}
				uistore.Publish(m.host.Events(), host.AgentsRefreshedEvent{
					At:    time.Now(),
					Count: installed,
				})
			}
			return
		}
		m.accountOverride = list
		m.hasAccountOverride = true
		p.RefreshAccounts()
		return
	}
	m.accountOverride = list
	m.hasAccountOverride = true
}

func (m *Module) upsertAccountOverride(rec registry.SavedOAuthAccount) {
	if strings.TrimSpace(rec.ID) == "" && strings.TrimSpace(rec.Account) == "" {
		return
	}
	cur := m.savedAccounts()
	next := append([]registry.SavedOAuthAccount(nil), cur...)
	replaced := false
	for i := range next {
		if (rec.ID != "" && next[i].ID == rec.ID) ||
			(next[i].AgentID == rec.AgentID && next[i].EnvID == rec.EnvID &&
				rec.Fingerprint != "" && next[i].Fingerprint == rec.Fingerprint) {
			next[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		next = append([]registry.SavedOAuthAccount{rec}, next...)
	}
	m.accountOverride = next
	m.hasAccountOverride = true
}

func (m *Module) markAccountOverrideUsed(accountID string, usedAt time.Time) {
	if strings.TrimSpace(accountID) == "" {
		return
	}
	cur := m.savedAccounts()
	if len(cur) == 0 {
		return
	}
	next := append([]registry.SavedOAuthAccount(nil), cur...)
	for i := range next {
		if next[i].ID == accountID {
			next[i].LastUsedAt = usedAt
			break
		}
	}
	m.accountOverride = next
	m.hasAccountOverride = true
}

func (m *Module) ensureMutableDemoAccounts() []registry.SavedOAuthAccount {
	if !m.hasAccountOverride {
		src := m.savedAccounts()
		m.accountOverride = append([]registry.SavedOAuthAccount(nil), src...)
		m.hasAccountOverride = true
	}
	return m.accountOverride
}

func (m *Module) ensureMutableDemoAgents() []registry.DiscoveredAgent {
	if !m.hasAgentOverride {
		src := m.agents()
		m.agentOverride = append([]registry.DiscoveredAgent(nil), src...)
		m.hasAgentOverride = true
	}
	return m.agentOverride
}

// --- 隐私打码与筛选查询 ---

// PrivacyMask 返回当前是否开启隐私打码
func (m *Module) PrivacyMask() bool { return m.privacyMask }

// TogglePrivacyMask 切换隐私打码状态并持久化到应用配置、广播全局刷新事件
func (m *Module) TogglePrivacyMask() {
	if m.host != nil {
		m.privacyMask = host.TogglePrivacyMask(m.host)
		if m.privacyMask {
			m.vaultCrypto.ShowPass = false
		}
		m.bumpList()
		m.bumpModal()
		return
	}
	m.privacyMask = !m.privacyMask
	if m.privacyMask {
		m.vaultCrypto.ShowPass = false
	}
	m.bumpList()
	m.bumpModal()
}

// FormatAccountDisplay 按当前隐私打码开关返回用于展示的账号文本
func (m *Module) FormatAccountDisplay(raw string) string {
	if m.privacyMask {
		return registry.MaskAccountPrivacy(raw)
	}
	return raw
}

func (m *Module) maskPath(raw string) string {
	if m.privacyMask {
		return privacy.MaskPath(raw)
	}
	return raw
}

func (m *Module) maskEnvLabel(raw string) string {
	if m.privacyMask {
		return privacy.MaskEnvLabel(raw)
	}
	return raw
}

func (m *Module) maskFreeText(raw string) string {
	if m.privacyMask {
		return privacy.MaskFreeText(raw)
	}
	return raw
}

// SetFilters 设置环境与 Agent 筛选维度
func (m *Module) SetFilters(envFilter, agentFilter string) {
	if strings.TrimSpace(envFilter) != "" {
		m.envFilter = strings.TrimSpace(envFilter)
	}
	if strings.TrimSpace(agentFilter) != "" {
		m.agentFilter = strings.TrimSpace(agentFilter)
	}
	m.bumpList()
}

func (m *Module) activeQuery() string {
	if m.host == nil || m.host.ActiveModule() != host.ModuleAccounts {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.host.Query()))
}

func (m *Module) activeOAuthCount() int {
	n := 0
	for _, ag := range m.agents() {
		if ag.Installed && ag.OAuth != nil && ag.OAuth.Active {
			n++
		}
	}
	return n
}

// oauthAccountCountInEnv 统计指定系统筛选范围内的去重 OAuth 账号数（含本机活跃与切号库快照）
func (m *Module) oauthAccountCountInEnv(envFilter string) int {
	agents := m.agents()
	saved := m.savedAccounts()
	seen := make(map[string]struct{}, len(agents)+len(saved))
	keyOf := func(envID, agentID, fp, account string) string {
		id := strings.ToLower(strings.TrimSpace(fp))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(account))
		}
		return strings.ToLower(strings.TrimSpace(envID)) + "|" + strings.ToLower(strings.TrimSpace(agentID)) + "|" + id
	}
	for _, ag := range agents {
		if !ag.Installed || ag.OAuth == nil || !matchesEnvFilter(ag.Env.ID, envFilter) {
			continue
		}
		seen[keyOf(ag.Env.ID, ag.Spec.ID, ag.OAuth.Fingerprint, ag.OAuth.Account)] = struct{}{}
	}
	for _, acc := range saved {
		if !matchesEnvFilter(acc.EnvID, envFilter) {
			continue
		}
		seen[keyOf(acc.EnvID, acc.AgentID, acc.Fingerprint, acc.Account)] = struct{}{}
	}
	return len(seen)
}

// FilteredOAuthAgents 返回满足当前环境、Agent 与搜索词筛选的本机已登录 OAuth Agent 列表
func (m *Module) FilteredOAuthAgents() []registry.DiscoveredAgent {
	return filterOAuthAgents(m.agents(), m.envFilter, m.agentFilter, m.activeQuery())
}

func matchesAccountAgentFilter(agentID, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == f {
		return true
	}
	switch f {
	case "kiro":
		return id == "kiro_cli"
	case "antigravity":
		return id == "antigravity_cli"
	case "codex":
		return id == "codex_desktop"
	case "opencode":
		return id == "opencode_desktop"
	case "cursor":
		return id == "cursor_cli"
	case "copilot":
		return id == "vscode_copilot"
	default:
		return false
	}
}

func filterOAuthAgents(agents []registry.DiscoveredAgent, envFilter, agentFilter, q string) []registry.DiscoveredAgent {
	out := make([]registry.DiscoveredAgent, 0, len(agents))
	for _, ag := range agents {
		if !ag.Installed || ag.OAuth == nil {
			continue
		}
		if !matchesEnvFilter(ag.Env.ID, envFilter) {
			continue
		}
		if !matchesAccountAgentFilter(ag.Spec.ID, agentFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(ag.Spec.Name + " " + ag.Spec.ID + " " + ag.Spec.Description + " " + agentSpecDesc(ag.Spec) + " " + ag.Env.Label + " " +
				ag.OAuth.Provider + " " + ag.OAuth.Account + " " + ag.OAuth.DisplayName + " " + ag.OAuth.Plan + " " + ag.OAuth.SourcePath)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, ag)
	}
	return out
}

// FilteredSavedAccounts 返回满足当前环境、Agent 与搜索词筛选的账号库收藏列表
func (m *Module) FilteredSavedAccounts() []registry.SavedOAuthAccount {
	return filterSavedAccounts(m.savedAccounts(), m.envFilter, m.agentFilter, m.activeQuery())
}

func filterSavedAccounts(saved []registry.SavedOAuthAccount, envFilter, agentFilter, q string) []registry.SavedOAuthAccount {
	out := make([]registry.SavedOAuthAccount, 0, len(saved))
	for _, acc := range saved {
		if !matchesEnvFilter(acc.EnvID, envFilter) {
			continue
		}
		if !matchesAccountAgentFilter(acc.AgentID, agentFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(acc.AgentName + " " + acc.AgentID + " " + acc.EnvLabel + " " +
				acc.Provider + " " + acc.Account + " " + acc.DisplayName + " " + acc.Plan + " " + acc.Note)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, acc)
	}
	return out
}

func (m *Module) isSavedAccountCurrentlyActive(acc registry.SavedOAuthAccount) bool {
	for _, ag := range m.agents() {
		if ag.Spec.ID == acc.AgentID && ag.Env.ID == acc.EnvID && ag.OAuth != nil && ag.OAuth.Active {
			if acc.Fingerprint != "" && ag.OAuth.Fingerprint == acc.Fingerprint {
				return true
			}
		}
	}
	return false
}

func (m *Module) isAgentOAuthSaved(ag registry.DiscoveredAgent) bool {
	if ag.OAuth == nil {
		return false
	}
	for _, acc := range m.savedAccounts() {
		if acc.AgentID == ag.Spec.ID && acc.EnvID == ag.Env.ID &&
			((acc.Fingerprint != "" && acc.Fingerprint == ag.OAuth.Fingerprint) ||
				strings.EqualFold(acc.Account, ag.OAuth.Account)) {
			return true
		}
	}
	return false
}

func (m *Module) syncTargetEnvsForAccount(acc registry.SavedOAuthAccount) []envscan.Environment {
	envs := m.environments()
	out := make([]envscan.Environment, 0, len(envs))
	for _, env := range envs {
		if env.Kind == envscan.KindSSH || strings.TrimSpace(env.HomeDir) == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(env.ID), strings.TrimSpace(acc.EnvID)) {
			continue
		}
		out = append(out, env)
	}
	return out
}

func (m *Module) findEnvByID(envID string) (envscan.Environment, bool) {
	for _, env := range m.environments() {
		if env.ID == envID {
			return env, true
		}
	}
	return envscan.Environment{}, false
}

// --- 弹窗控制与账号操作 ---

// OpenAccountNoteModal 打开编辑 OAuth 账号收藏备注的模态弹窗
func (m *Module) OpenAccountNoteModal(acc registry.SavedOAuthAccount) {
	m.noteModal = accountNoteModalState{
		Open:         true,
		AccountID:    acc.ID,
		AgentName:    acc.AgentName,
		AccountRaw:   acc.Account,
		AccountLabel: acc.AgentName + " · " + m.FormatAccountDisplay(acc.Account),
		Note:         acc.Note,
	}
	m.bumpModal()
}

func (m *Module) isOAuthSavedInEnv(agentID, envID string, oa *registry.OAuthAccount) bool {
	if oa == nil {
		return false
	}
	for _, acc := range m.savedAccounts() {
		if !strings.EqualFold(acc.AgentID, agentID) || !strings.EqualFold(acc.EnvID, envID) {
			continue
		}
		if acc.Fingerprint != "" && oa.Fingerprint != "" && acc.Fingerprint == oa.Fingerprint {
			return true
		}
		if oa.Account != "" && strings.EqualFold(acc.Account, oa.Account) {
			return true
		}
	}
	return false
}

func (m *Module) isAccountSavedInEnv(src registry.SavedOAuthAccount, envID string) bool {
	for _, acc := range m.savedAccounts() {
		if !strings.EqualFold(acc.AgentID, src.AgentID) || !strings.EqualFold(acc.EnvID, envID) {
			continue
		}
		if src.Fingerprint != "" && acc.Fingerprint != "" && acc.Fingerprint == src.Fingerprint {
			return true
		}
		if src.Account != "" && strings.EqualFold(acc.Account, src.Account) {
			return true
		}
	}
	return false
}

func (m *Module) findTargetDiscoveredAgent(agentID string, targetEnv envscan.Environment, detected *registry.OAuthAccount) *registry.DiscoveredAgent {
	for _, ag := range m.agents() {
		if strings.EqualFold(ag.Spec.ID, agentID) && strings.EqualFold(ag.Env.ID, targetEnv.ID) {
			cp := ag
			if detected != nil {
				cp.OAuth = detected
			}
			return &cp
		}
	}
	if detected == nil {
		return nil
	}
	spec, ok := registry.FindSpec(agentID)
	if !ok {
		spec = registry.AgentSpec{ID: agentID, Name: agentID}
	}
	return &registry.DiscoveredAgent{
		Key:       targetEnv.ID + ":" + spec.ID,
		Spec:      spec,
		Env:       targetEnv,
		Installed: true,
		OAuth:     detected,
	}
}

func (m *Module) envSyncHasUnsavedTarget() bool {
	st := &m.envSync
	return st.TargetActive != nil && st.TargetActive.Active && !st.TargetActiveSaved
}

// OpenAccountEnvSyncModal 打开跨环境同步选择弹窗：默认仅复制到目标环境账号库，并实时探测目标环境当前登录状态。
func (m *Module) OpenAccountEnvSyncModal(acc registry.SavedOAuthAccount, targetEnv envscan.Environment) {
	seq := m.envSync.ProbeSeq + 1
	var (
		initActive      *registry.OAuthAccount
		initAgent       *registry.DiscoveredAgent
		initActiveSaved bool
	)
	for _, ag := range m.agents() {
		if strings.EqualFold(ag.Spec.ID, acc.AgentID) && strings.EqualFold(ag.Env.ID, targetEnv.ID) && ag.OAuth != nil && ag.OAuth.Active {
			cpAg := ag
			cpOA := *ag.OAuth
			cpAg.OAuth = &cpOA
			initActive = &cpOA
			initAgent = &cpAg
			initActiveSaved = m.isOAuthSavedInEnv(acc.AgentID, targetEnv.ID, initActive)
			break
		}
	}
	shouldProbe := !m.isDemo() && strings.TrimSpace(targetEnv.HomeDir) != ""
	m.envSync = accountEnvSyncModalState{
		Open:              true,
		ProbeSeq:          seq,
		Probing:           shouldProbe,
		Busy:              false,
		Source:            acc,
		TargetEnv:         targetEnv,
		Mode:              0, // 默认仅复制到目标环境账号库
		TargetActive:      initActive,
		TargetAgent:       initAgent,
		TargetActiveSaved: initActiveSaved,
		SaveTargetFirst:   initActive != nil && initActive.Active && !initActiveSaved && initActive.CanSwitch,
		SourceInTarget:    m.isAccountSavedInEnv(acc, targetEnv.ID),
	}
	m.bumpModal()

	if !shouldProbe {
		return
	}
	agentID := acc.AgentID
	envCopy := targetEnv
	accCopy := acc
	go func() {
		detected := registry.DetectOAuthAccount(envCopy, agentID)
		m.updateUI(func() {
			if !m.envSync.Open || m.envSync.ProbeSeq != seq {
				return
			}
			m.envSync.Probing = false
			m.envSync.SourceInTarget = m.isAccountSavedInEnv(accCopy, envCopy.ID)
			if detected != nil && detected.Active {
				saved := m.isOAuthSavedInEnv(agentID, envCopy.ID, detected)
				m.envSync.TargetActive = detected
				m.envSync.TargetAgent = m.findTargetDiscoveredAgent(agentID, envCopy, detected)
				m.envSync.TargetActiveSaved = saved
				m.envSync.SaveTargetFirst = !saved && detected.CanSwitch
			} else {
				m.envSync.TargetActive = nil
				m.envSync.TargetAgent = nil
				m.envSync.TargetActiveSaved = false
				m.envSync.SaveTargetFirst = false
			}
		})
	}()
}

// commitAccountEnvSyncModal 按弹窗内用户明确选择的模式执行跨环境同步。
func (m *Module) commitAccountEnvSyncModal() {
	st := &m.envSync
	if !st.Open || st.Busy {
		return
	}
	if st.Mode == 1 && st.Probing {
		return
	}
	mode := st.Mode
	source := st.Source
	targetEnv := st.TargetEnv
	targetAgent := st.TargetAgent
	saveFirst := mode == 1 && m.envSyncHasUnsavedTarget() && st.SaveTargetFirst &&
		st.TargetActive != nil && st.TargetActive.CanSwitch && targetAgent != nil

	st.Open = false
	st.Busy = false
	m.bumpModal()

	if mode == 0 {
		m.copyAccountToEnvAsync(source, targetEnv)
		return
	}
	if saveFirst {
		m.captureTargetThenSyncAccountToEnvAsync(*targetAgent, source, targetEnv)
		return
	}
	m.syncAccountToEnvAsync(source, targetEnv)
}

// OpenAccountSwitchGuardModal 在切号前检测当前活跃账号是否已收藏，未收藏时提供“先收藏再切换”防丢保护
func (m *Module) OpenAccountSwitchGuardModal(acc registry.SavedOAuthAccount) {
	var unsaved *registry.DiscoveredAgent
	for _, ag := range m.agents() {
		if ag.Spec.ID == acc.AgentID && ag.Env.ID == acc.EnvID && ag.OAuth != nil && ag.OAuth.Active && ag.OAuth.CanSwitch {
			if !m.isAgentOAuthSaved(ag) {
				cp := ag
				unsaved = &cp
			}
			break
		}
	}
	m.switchGuard = accountSwitchGuardModalState{
		Open:             true,
		Target:           acc,
		UnsavedCurrent:   unsaved,
		SaveCurrentFirst: unsaved != nil,
		Busy:             false,
	}
	m.bumpModal()
}

// OpenVaultCryptoModal 打开 PBKDF2-SHA256 + AES-256-GCM 账号库加密导出/导入弹窗
func (m *Module) OpenVaultCryptoModal(mode int) {
	defaultPath := m.vaultCrypto.FilePath
	if strings.TrimSpace(defaultPath) == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			defaultPath = filepath.Join(home, "agent_deck_oauth_vault.enc.json")
		} else {
			defaultPath = "agent_deck_oauth_vault.enc.json"
		}
	}
	m.vaultCrypto = vaultCryptoModalState{
		Open:     true,
		Mode:     mode,
		FilePath: defaultPath,
	}
	m.bumpModal()
}

func (m *Module) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if err == nil {
		return
	}
	if lockErr, ok := filelock.AsFileLockError(err); ok && m.host != nil {
		targetPath := lockErr.Path
		if targetPath == "" {
			targetPath = fallbackPath
		}
		m.host.OpenFileLock(host.FileLockSpec{
			Path:        targetPath,
			Operation:   firstNonEmpty(lockErr.Operation, op),
			RetryLabel:  i18n.T("t_common_filelock_kill_and_retry"),
			RetryAction: retryFn,
		})
		return
	}
	m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
}

func (m *Module) captureAgentAccountAsync(ag registry.DiscoveredAgent, note string) {
	if ag.OAuth == nil {
		return
	}
	if m.isDemo() {
		list := m.ensureMutableDemoAccounts()
		now := time.Now().UTC()
		rec := registry.SavedOAuthAccount{
			ID: fmt.Sprintf("demo-cap-%s-%d", ag.Spec.ID, now.UnixMilli()), AgentID: ag.Spec.ID, AgentName: ag.Spec.Name,
			EnvID: ag.Env.ID, EnvLabel: ag.Env.Label, Provider: ag.OAuth.Provider, Account: ag.OAuth.Account,
			DisplayName: ag.OAuth.DisplayName, Plan: ag.OAuth.Plan, AuthMethod: ag.OAuth.AuthMethod, Note: note,
			ExpiresAt: ag.OAuth.ExpiresAt, Fingerprint: ag.OAuth.Fingerprint, SavedAt: now, LastUsedAt: now,
		}
		replaced := false
		for i := range list {
			if list[i].AgentID == rec.AgentID && list[i].EnvID == rec.EnvID && list[i].Fingerprint == rec.Fingerprint {
				rec.ID = list[i].ID
				if rec.Note == "" {
					rec.Note = list[i].Note
				}
				list[i] = rec
				replaced = true
				break
			}
		}
		if !replaced {
			list = append([]registry.SavedOAuthAccount{rec}, list...)
		}
		m.accountOverride = list
		m.toast(i18n.T("t_accounts_toast_demo_saved"), ag.Spec.Name+" · "+m.FormatAccountDisplay(ag.OAuth.Account), "success")
		return
	}

	dataDir := m.dataDir()
	go func() {
		rec, err := registry.CaptureCurrentAccount(dataDir, ag, note)
		var (
			list    []registry.SavedOAuthAccount
			listErr error
		)
		if err == nil {
			list, listErr = registry.ListSavedAccounts(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_accounts_toast_save_failed"), i18n.FormatError(err), "error")
				return
			}
			m.applyFreshSavedAccounts(list, listErr)
			m.toast(i18n.T("t_accounts_toast_saved"), rec.AgentName+" · "+m.FormatAccountDisplay(rec.Account), "success")
		})
	}()
}

func (m *Module) captureAllActiveAccountsAsync() {
	var targets []registry.DiscoveredAgent
	for _, ag := range m.agents() {
		if ag.Installed && ag.OAuth != nil && ag.OAuth.Active && ag.OAuth.CanSwitch {
			targets = append(targets, ag)
		}
	}
	if len(targets) == 0 {
		m.toast(i18n.T("t_accounts_toast_none_to_save_title"), i18n.T("t_accounts_toast_none_to_save_desc"), "info")
		return
	}
	if m.isDemo() {
		for _, ag := range targets {
			m.captureAgentAccountAsync(ag, "")
		}
		return
	}
	dataDir := m.dataDir()
	go func() {
		okCnt := 0
		for _, ag := range targets {
			if _, err := registry.CaptureCurrentAccount(dataDir, ag, ""); err == nil {
				okCnt++
			}
		}
		list, listErr := registry.ListSavedAccounts(dataDir)
		m.updateUI(func() {
			m.applyFreshSavedAccounts(list, listErr)
			m.toast(i18n.T("t_accounts_toast_batch_saved_title"), i18n.Tn("t_accounts_toast_batch_saved_desc", okCnt, nil), "success")
		})
	}()
}

func (m *Module) captureThenSwitchAccountAsync(currentAg registry.DiscoveredAgent, target registry.SavedOAuthAccount) {
	if m.isDemo() {
		m.captureAgentAccountAsync(currentAg, "")
		m.switchSavedAccountAsync(target)
		return
	}
	dataDir := m.dataDir()
	go func() {
		rec, capErr := registry.CaptureCurrentAccount(dataDir, currentAg, "")
		m.updateUI(func() {
			if capErr != nil {
				m.toast(i18n.T("t_accounts_guard_save_failed_abort"), i18n.FormatError(capErr), "error")
				return
			}
			m.upsertAccountOverride(rec)
			if _, ok := m.findEnvByID(target.EnvID); !ok {
				if p := m.agentPort(); p != nil {
					p.RefreshAccounts()
				}
			}
			m.switchSavedAccountAsync(target)
		})
	}()
}

func (m *Module) switchSavedAccountAsync(acc registry.SavedOAuthAccount) {
	if m.isDemo() {
		ags := m.ensureMutableDemoAgents()
		for i := range ags {
			if ags[i].Spec.ID == acc.AgentID && ags[i].Env.ID == acc.EnvID {
				ags[i].OAuth = &registry.OAuthAccount{
					Provider: acc.Provider, Account: acc.Account, DisplayName: acc.DisplayName,
					Plan: acc.Plan, AuthMethod: acc.AuthMethod, ExpiresAt: acc.ExpiresAt,
					Active: true, Fingerprint: acc.Fingerprint, CanSwitch: true,
				}
				registry.RefreshAgentAuthInfo(&ags[i])
			}
		}
		m.agentOverride = ags
		saved := m.ensureMutableDemoAccounts()
		for i := range saved {
			if saved[i].ID == acc.ID {
				saved[i].LastUsedAt = time.Now().UTC()
			}
		}
		m.accountOverride = saved
		if m.host != nil {
			m.host.RecordChange(appcfg.ChangeRecord{
				Category:    "account",
				Action:      i18n.T("t_accounts_changelog_switch_action"),
				ActionCode:  "oauth_switch",
				AgentID:     acc.AgentID,
				AgentName:   acc.AgentName,
				EnvID:       acc.EnvID,
				EnvLabel:    acc.EnvLabel,
				Summary:     i18n.Tf("t_accounts_changelog_switch_summary", i18n.Args{"account": acc.Account, "plan": firstNonEmpty(acc.Plan, acc.Provider)}),
				CanRollback: true,
			})
		}
		m.toast(i18n.T("t_accounts_toast_demo_switched_title"), i18n.Tf("t_accounts_toast_demo_switched_desc", i18n.Args{
			"agent":   acc.AgentName,
			"account": m.FormatAccountDisplay(acc.Account),
		}), "success")
		return
	}

	targetEnv, ok := m.findEnvByID(acc.EnvID)
	if !ok {
		m.toast(i18n.T("t_accounts_toast_env_unavailable_title"), i18n.Tf("t_accounts_toast_env_unavailable_desc", i18n.Args{
			"env": firstNonEmpty(acc.EnvLabel, acc.EnvID),
		}), "error")
		return
	}
	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	hasPort := m.agentPort() != nil

	go func() {
		res, err := registry.SwitchToSavedAccount(dataDir, snapDir, maxSnaps, acc, targetEnv)
		var list []registry.SavedOAuthAccount
		// RefreshAgents() already reloads ListSavedAccounts; only read directly when no AgentRuntimePort is wired.
		if err == nil && !hasPort {
			list, _ = registry.ListSavedAccounts(dataDir)
		}
		var reloadPlan *registry.ClientReloadPlan
		if err == nil && (m.host == nil || !m.host.DisableDesktop()) {
			pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
				AgentID:      acc.AgentID,
				AgentName:    acc.AgentName,
				Env:          targetEnv,
				ChangeKind:   registry.ChangeKindAccount,
				ChangedAt:    time.Now(),
				WrittenPaths: res.WrittenPaths,
			})
			reloadPlan = &pl
		}
		m.updateUI(func() {
			if err != nil {
				targetPath := ""
				if len(res.WrittenPaths) > 0 {
					targetPath = res.WrittenPaths[0]
				}
				m.handlePossibleFileLockError(err, targetPath, i18n.T("t_accounts_op_switch_account"), func() error {
					rres, rerr := registry.SwitchToSavedAccount(dataDir, snapDir, maxSnaps, acc, targetEnv)
					if rerr != nil {
						return rerr
					}
					if m.host == nil || !m.host.DisableDesktop() {
						pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
							AgentID:      acc.AgentID,
							AgentName:    acc.AgentName,
							Env:          targetEnv,
							ChangeKind:   registry.ChangeKindAccount,
							ChangedAt:    time.Now(),
							WrittenPaths: rres.WrittenPaths,
						})
						m.updateUI(func() {
							if p := m.agentPort(); p != nil {
								p.RefreshAgents()
							}
							if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
								reloadPort.PromptClientReload(pl)
							}
						})
					}
					return nil
				})
				return
			}
			if p := m.agentPort(); p != nil {
				m.markAccountOverrideUsed(acc.ID, time.Now().UTC())
				p.RefreshAgents()
			} else {
				m.accountOverride = list
				m.hasAccountOverride = true
			}
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			m.toast(i18n.T("t_accounts_toast_switched_title"), firstNonEmpty(res.ReloadHint, acc.AgentName+" -> "+m.FormatAccountDisplay(acc.Account)), "success")
			if reloadPlan != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*reloadPlan)
				}
			}
		})
	}()
}

func (m *Module) deleteSavedAccountAsync(acc registry.SavedOAuthAccount) {
	if m.isDemo() {
		cur := m.ensureMutableDemoAccounts()
		next := make([]registry.SavedOAuthAccount, 0, len(cur))
		for _, item := range cur {
			if item.ID != acc.ID {
				next = append(next, item)
			}
		}
		m.accountOverride = next
		m.toast(i18n.T("t_accounts_toast_removed"), m.FormatAccountDisplay(acc.Account), "info")
		return
	}
	dataDir := m.dataDir()
	go func() {
		err := registry.DeleteSavedAccount(dataDir, acc.ID)
		var (
			list    []registry.SavedOAuthAccount
			listErr error
		)
		if err == nil {
			list, listErr = registry.ListSavedAccounts(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_accounts_toast_remove_failed"), i18n.FormatError(err), "error")
				return
			}
			m.applyFreshSavedAccounts(list, listErr)
			m.toast(i18n.T("t_accounts_toast_removed"), m.FormatAccountDisplay(acc.Account), "info")
		})
	}()
}

func (m *Module) commitAccountNoteModal() {
	id := m.noteModal.AccountID
	note := strings.TrimSpace(m.noteModal.Note)
	m.noteModal.Open = false
	m.bumpModal()
	if m.isDemo() {
		saved := m.ensureMutableDemoAccounts()
		for i := range saved {
			if saved[i].ID == id {
				saved[i].Note = note
			}
		}
		m.accountOverride = saved
		m.bumpList()
		m.toast(i18n.T("t_accounts_toast_note_updated"), note, "success")
		return
	}
	dataDir := m.dataDir()
	go func() {
		err := registry.UpdateSavedAccountNote(dataDir, id, note)
		var (
			list    []registry.SavedOAuthAccount
			listErr error
		)
		if err == nil {
			list, listErr = registry.ListSavedAccounts(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_accounts_toast_note_update_failed"), i18n.FormatError(err), "error")
				return
			}
			m.applyFreshSavedAccounts(list, listErr)
			m.toast(i18n.T("t_accounts_toast_note_updated"), note, "success")
		})
	}()
}

func (m *Module) copyAccountToEnvAsync(acc registry.SavedOAuthAccount, targetEnv envscan.Environment) {
	if m.isDemo() {
		now := time.Now().UTC()
		cloned := acc
		cloned.ID = fmt.Sprintf("demo-copy-%s-%d", acc.AgentID, now.UnixMilli())
		cloned.EnvID = targetEnv.ID
		cloned.EnvLabel = firstNonEmpty(targetEnv.Label, targetEnv.ID)
		cloned.SavedAt = now
		cloned.LastUsedAt = time.Time{}
		m.ensureMutableDemoAccounts()
		m.upsertAccountOverride(cloned)
		m.bumpList()
		m.toast(i18n.T("t_accounts_copy_env_success_title"), i18n.Tf("t_accounts_copy_env_success_desc", i18n.Args{
			"account": m.FormatAccountDisplay(acc.Account),
			"env":     firstNonEmpty(targetEnv.Label, targetEnv.ID),
		}), "success")
		return
	}
	dataDir := m.dataDir()
	go func() {
		_, err := registry.CopyAccountToEnv(dataDir, acc.ID, targetEnv)
		var (
			list    []registry.SavedOAuthAccount
			listErr error
		)
		if err == nil {
			list, listErr = registry.ListSavedAccounts(dataDir)
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_accounts_copy_env_failed_title"), i18n.FormatError(err), "error")
				return
			}
			m.applyFreshSavedAccounts(list, listErr)
			m.toast(i18n.T("t_accounts_copy_env_success_title"), i18n.Tf("t_accounts_copy_env_success_desc", i18n.Args{
				"account": m.FormatAccountDisplay(acc.Account),
				"env":     firstNonEmpty(targetEnv.Label, targetEnv.ID),
			}), "success")
		})
	}()
}

func (m *Module) captureTargetThenSyncAccountToEnvAsync(targetAg registry.DiscoveredAgent, source registry.SavedOAuthAccount, targetEnv envscan.Environment) {
	if m.isDemo() {
		m.captureAgentAccountAsync(targetAg, "")
		m.syncAccountToEnvAsync(source, targetEnv)
		return
	}
	dataDir := m.dataDir()
	go func() {
		rec, capErr := registry.CaptureCurrentAccount(dataDir, targetAg, "")
		m.updateUI(func() {
			if capErr != nil {
				m.toast(i18n.T("t_accounts_guard_save_failed_abort"), i18n.FormatError(capErr), "error")
				return
			}
			m.upsertAccountOverride(rec)
			m.syncAccountToEnvAsync(source, targetEnv)
		})
	}()
}

func (m *Module) syncAccountToEnvAsync(acc registry.SavedOAuthAccount, targetEnv envscan.Environment) {
	if m.isDemo() {
		now := time.Now().UTC()
		cloned := acc
		cloned.ID = fmt.Sprintf("demo-sync-%s-%d", acc.AgentID, now.UnixMilli())
		cloned.EnvID = targetEnv.ID
		cloned.EnvLabel = firstNonEmpty(targetEnv.Label, targetEnv.ID)
		cloned.SavedAt = now
		cloned.LastUsedAt = now
		m.ensureMutableDemoAccounts()
		m.upsertAccountOverride(cloned)
		ags := m.ensureMutableDemoAgents()
		for i := range ags {
			if strings.EqualFold(ags[i].Spec.ID, acc.AgentID) && strings.EqualFold(ags[i].Env.ID, targetEnv.ID) {
				ags[i].OAuth = &registry.OAuthAccount{
					Provider: acc.Provider, Account: acc.Account, DisplayName: acc.DisplayName,
					Plan: acc.Plan, AuthMethod: acc.AuthMethod, ExpiresAt: acc.ExpiresAt,
					Active: true, Fingerprint: acc.Fingerprint, CanSwitch: true,
				}
				registry.RefreshAgentAuthInfo(&ags[i])
			}
		}
		m.agentOverride = ags
		m.bumpList()
		m.toast(i18n.T("t_accounts_sync_success_title"), i18n.Tf("t_accounts_sync_success_desc", i18n.Args{
			"account": m.FormatAccountDisplay(acc.Account),
			"env":     firstNonEmpty(targetEnv.Label, targetEnv.ID),
		}), "success")
		return
	}
	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	hasPort := m.agentPort() != nil

	go func() {
		syncRes, err := registry.SyncAccountToEnv(dataDir, acc.ID, targetEnv, snapDir, maxSnaps)
		var list []registry.SavedOAuthAccount
		if err == nil && !hasPort {
			list, _ = registry.ListSavedAccounts(dataDir)
		}
		var reloadPlan *registry.ClientReloadPlan
		if err == nil && (m.host == nil || !m.host.DisableDesktop()) {
			pl := registry.EvaluateClientReload(registry.ClientReloadRequest{
				AgentID:      acc.AgentID,
				AgentName:    acc.AgentName,
				Env:          targetEnv,
				ChangeKind:   registry.ChangeKindAccount,
				ChangedAt:    time.Now(),
				WrittenPaths: syncRes.WrittenPaths,
			})
			reloadPlan = &pl
		}
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_accounts_sync_failed_title"), i18n.FormatError(err), "error")
				return
			}
			if p := m.agentPort(); p != nil {
				p.RefreshAgents()
			} else {
				m.accountOverride = list
				m.hasAccountOverride = true
			}
			if m.host != nil {
				m.host.RefreshChangeLogs()
			}
			m.toast(i18n.T("t_accounts_sync_success_title"), i18n.Tf("t_accounts_sync_success_desc", i18n.Args{
				"account": m.FormatAccountDisplay(acc.Account),
				"env":     firstNonEmpty(targetEnv.Label, targetEnv.ID),
			}), "success")
			if reloadPlan != nil {
				if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
					reloadPort.PromptClientReload(*reloadPlan)
				}
			}
		})
	}()
}

func (m *Module) exportVaultCryptoAsync(writeToFile bool) {
	st := &m.vaultCrypto
	pass := st.Passphrase
	filePath := strings.TrimSpace(st.FilePath)
	if strings.TrimSpace(pass) == "" {
		st.ErrMsg = i18n.T("t_accounts_crypto_err_empty_pass")
		return
	}
	if writeToFile && filePath == "" {
		st.ErrMsg = i18n.T("t_accounts_crypto_err_empty_path")
		return
	}
	if m.isDemo() {
		st.StatusMsg = i18n.T("t_accounts_crypto_demo_hint")
		return
	}
	st.Busy = true
	st.ErrMsg = ""
	st.StatusMsg = ""
	dataDir := m.dataDir()

	go func() {
		blob, err := registry.ExportEncryptedAccountVault(dataDir, pass)
		if err == nil && writeToFile {
			err = appcfg.AtomicWriteFile(filePath, blob, 0o600)
		}
		m.updateUI(func() {
			st.Busy = false
			if err != nil {
				st.ErrMsg = i18n.FormatError(err)
				return
			}
			if writeToFile {
				shownPath := m.maskPath(filePath)
				st.StatusMsg = i18n.Tf("t_accounts_crypto_export_file_ok", i18n.Args{"path": shownPath})
				m.toast(i18n.T("t_accounts_crypto_export_ok_title"), shownPath, "success")
			} else {
				m.copyToClipboard(i18n.T("t_accounts_crypto_modal_title"), string(blob))
				st.StatusMsg = i18n.T("t_accounts_crypto_export_copy_ok")
			}
		})
	}()
}

func (m *Module) importVaultCryptoAsync(fromFile bool) {
	st := &m.vaultCrypto
	pass := st.Passphrase
	filePath := strings.TrimSpace(st.FilePath)
	rawPayload := strings.TrimSpace(st.Payload)
	if strings.TrimSpace(pass) == "" {
		st.ErrMsg = i18n.T("t_accounts_crypto_err_empty_pass")
		return
	}
	if fromFile && filePath == "" {
		st.ErrMsg = i18n.T("t_accounts_crypto_err_empty_path")
		return
	}
	if !fromFile && rawPayload == "" {
		st.ErrMsg = i18n.T("t_accounts_crypto_err_empty_blob")
		return
	}
	if m.isDemo() {
		st.StatusMsg = i18n.T("t_accounts_crypto_demo_hint")
		return
	}
	st.Busy = true
	st.ErrMsg = ""
	st.StatusMsg = ""
	dataDir := m.dataDir()

	go func() {
		var blob []byte
		var err error
		if fromFile {
			blob, err = os.ReadFile(filePath)
		} else {
			blob = []byte(rawPayload)
		}
		var (
			count   int
			list    []registry.SavedOAuthAccount
			listErr error
		)
		if err == nil {
			count, err = registry.ImportEncryptedAccountVault(dataDir, pass, blob)
		}
		if err == nil {
			list, listErr = registry.ListSavedAccounts(dataDir)
		}
		m.updateUI(func() {
			st.Busy = false
			if err != nil {
				st.ErrMsg = i18n.FormatError(err)
				return
			}
			m.applyFreshSavedAccounts(list, listErr)
			st.StatusMsg = i18n.Tf("t_accounts_crypto_import_ok", i18n.Args{"count": count})
			m.toast(i18n.T("t_accounts_crypto_import_ok_title"), st.StatusMsg, "success")
		})
	}()
}

// --- 环境与 Agent 文案辅助函数 ---

func matchesEnvFilter(envID, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	id := strings.ToLower(strings.TrimSpace(envID))
	switch f {
	case "windows":
		return id == "windows" || (!strings.HasPrefix(id, "wsl:") && !strings.HasPrefix(id, "ssh:"))
	case "wsl":
		return strings.HasPrefix(id, "wsl:")
	case "ssh":
		return strings.HasPrefix(id, "ssh:")
	default:
		return id == f
	}
}

func shortEnvChipLabel(env envscan.Environment) string {
	switch env.Kind {
	case envscan.KindWindows:
		if env.OSVersion != "" {
			return "Windows " + strings.Fields(env.OSVersion)[0]
		}
		return "Windows"
	case envscan.KindWSL:
		name := strings.TrimSpace(env.Distro)
		if name != "" {
			if env.OSVersion != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(env.OSVersion)) {
				name += " " + env.OSVersion
			}
			return "WSL · " + name
		}
		return firstNonEmpty(env.Label, "WSL")
	case envscan.KindSSH:
		if strings.TrimSpace(env.SSHHost) != "" {
			return "SSH · " + env.SSHHost
		}
		return firstNonEmpty(env.Label, "SSH")
	default:
		return firstNonEmpty(env.Label, env.ID)
	}
}

func agentSpecDesc(spec registry.AgentSpec) string {
	desc := strings.TrimSpace(i18n.Lookup("t_registry_agent_"+spec.ID+"_desc", spec.Description))
	if desc == "" {
		desc = i18n.Lookup("t_registry_agent_"+spec.ID+"_reload_hint", spec.ReloadHint)
	}
	return desc
}
