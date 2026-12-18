package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

// RoutePayload 描述跳转至账号管理模块时的结构化筛选参数
type RoutePayload struct {
	AgentID string
	EnvID   string
}

// Module 实现「OAuth 多账号管理与切号库」垂直业务积木。
type Module struct {
	host host.HostContext

	envFilter   string
	agentFilter string
	privacyMask bool

	// 本地覆盖缓冲：在演示模式或异步磁盘落盘完成前提供零闪烁即时反馈，收到 AgentsRefreshedEvent 后自动回落到端口真源
	hasAccountOverride bool
	accountOverride    []registry.SavedOAuthAccount
	hasAgentOverride   bool
	agentOverride      []registry.DiscoveredAgent

	noteModal   accountNoteModalState
	switchGuard accountSwitchGuardModalState
	envSync     accountEnvSyncModalState
	vaultCrypto vaultCryptoModalState

	// 按子域拆分的细粒度响应式版本号
	listRev  uikit.Rev
	modalRev uikit.Rev

	unsubAgents func()
	unsubConfig func()
	unsubRelock func()
}

func (m *Module) bumpList() {
	m.listRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpModal() {
	m.modalRev.Bump()
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.OverlayProvider = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
	_ host.RouteReceiver   = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
)

// New 创建独立的 OAuth 多账号管理垂直积木实例
func New() *Module {
	return &Module{
		envFilter:   "all",
		agentFilter: "all",
	}
}

// ID 返回模块唯一标识
func (m *Module) ID() host.ModuleID { return host.ModuleAccounts }

// Meta 返回导航轨元数据、快捷键及账号数量角标
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleAccounts,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_accounts",
		DescKey:      "t_nav_module_accounts_desc",
		Icon:         uikit.IconUser,
		ShortcutKey:  ui.Key8,
		ShortcutHint: "Ctrl+8",
		Badge: func() string {
			if n := len(m.savedAccounts()); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			if n := m.activeOAuthCount(); n > 0 {
				return fmt.Sprintf("%d", n)
			}
			return ""
		},
	}
}

// Init 绑定宿主上下文，同步隐私打码偏好并订阅全局刷新事件
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if h == nil {
		return nil
	}
	m.privacyMask = h.Config().PrivacyMask
	if bus := h.Events(); bus != nil {
		m.unsubAgents = uistore.Subscribe(bus, func(_ host.AgentsRefreshedEvent) {
			if !m.isDemo() {
				m.hasAccountOverride = false
				m.accountOverride = nil
				m.hasAgentOverride = false
				m.agentOverride = nil
			}
			m.bumpList()
		})
		m.unsubRelock = uistore.Subscribe(bus, func(host.PrivacyRelockEvent) { m.relockPrivacy() })
		m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
			if m.host != nil {
				m.privacyMask = m.host.Config().PrivacyMask
			}
			if m.privacyMask {
				m.vaultCrypto.ShowPass = false
			}
			m.bumpList()
			m.bumpModal()
		})
	}
	return nil
}

// RegisterOverlays 向宿主统一浮层栈注册账号备注、切号防丢保护与加密账号库导出/导入弹窗
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "accounts_note_modal",
		Kind:  uistore.OverlayModal,
		Order: 32,
		IsOpen: func() bool {
			return m.noteModal.Open
		},
		OnEscape: func() bool {
			if !m.noteModal.Open {
				return false
			}
			m.noteModal.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderAccountNoteModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "accounts_switch_guard_modal",
		Kind:  uistore.OverlayModal,
		Order: 33,
		IsOpen: func() bool {
			return m.switchGuard.Open
		},
		OnEscape: func() bool {
			if !m.switchGuard.Open {
				return false
			}
			if m.switchGuard.Busy {
				uikit.TriggerDialogMaskShake("accounts_switch_guard_modal")
				return true
			}
			m.switchGuard.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderAccountSwitchGuardModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "accounts_vault_crypto_modal",
		Kind:  uistore.OverlayModal,
		Order: 34,
		IsOpen: func() bool {
			return m.vaultCrypto.Open
		},
		OnEscape: func() bool {
			if !m.vaultCrypto.Open {
				return false
			}
			if m.vaultCrypto.Busy {
				uikit.TriggerDialogMaskShake("accounts_vault_crypto_modal")
				return true
			}
			m.vaultCrypto.ShowPass = false
			m.vaultCrypto.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderVaultCryptoModal,
	})
	stack.Register(host.OverlaySpec{
		ID:    "accounts_env_sync_modal",
		Kind:  uistore.OverlayModal,
		Order: 35,
		IsOpen: func() bool {
			return m.envSync.Open
		},
		OnEscape: func() bool {
			if !m.envSync.Open {
				return false
			}
			if m.envSync.Busy {
				uikit.TriggerDialogMaskShake("accounts_env_sync_modal")
				return true
			}
			m.envSync.Open = false
			m.bumpModal()
			return true
		},
		Render: m.renderAccountEnvSyncModal,
	})
}

// OnEnter 切入账号页时同步最新隐私打码配置
func (m *Module) OnEnter() {
	if m.host != nil {
		m.privacyMask = m.host.Config().PrivacyMask
	}
}

// OnLeave 离开账号页时回调
func (m *Module) OnLeave() { m.relockPrivacy() }

func (m *Module) relockPrivacy() {
	if m.vaultCrypto.ShowPass {
		m.vaultCrypto.ShowPass = false
		m.bumpModal()
	}
}

// BeforeQuit 账号管理无阻塞性未保存草稿
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker { return nil }

// Shutdown 清理事件总线订阅
func (m *Module) Shutdown(_ context.Context) error {
	if m.unsubAgents != nil {
		m.unsubAgents()
		m.unsubAgents = nil
	}
	if m.unsubRelock != nil {
		m.unsubRelock()
		m.unsubRelock = nil
	}
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	return nil
}

// OnNavigate 接收来自其他模块（如 Agent 卡片快捷入口）的筛选跳转参数
func (m *Module) OnNavigate(payload any) {
	switch v := payload.(type) {
	case RoutePayload:
		if strings.TrimSpace(v.AgentID) != "" {
			m.agentFilter = strings.TrimSpace(v.AgentID)
		}
		if strings.TrimSpace(v.EnvID) != "" {
			m.envFilter = strings.TrimSpace(v.EnvID)
		}
	case *RoutePayload:
		if v != nil {
			m.OnNavigate(*v)
		}
	case string:
		if id := strings.TrimSpace(v); id != "" {
			m.agentFilter = id
		}
	}
	m.bumpList()
}

// Commands 向全局命令面板贡献多账号管理快捷命令
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_accounts")
	return []host.CommandAction{
		{
			ID:       "accounts.open",
			Category: cat,
			Title:    i18n.T("t_nav_module_accounts"),
			Subtitle: i18n.T("t_nav_module_accounts_desc"),
			Keywords: "oauth account switch vault login claude codex gemini kiro",
			Icon:     uikit.IconUser,
			Priority: 62,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, nil)
				}
			},
		},
		{
			ID:       "accounts.toggle_privacy",
			Category: cat,
			Title:    i18n.T("t_accounts_action_privacy_mask"),
			Subtitle: i18n.T("t_accounts_banner_title"),
			Keywords: "privacy mask hide email account",
			Icon:     uikit.IconShield,
			Priority: 58,
			Execute: func() {
				m.TogglePrivacyMask()
			},
		},
		{
			ID:       "accounts.save_all",
			Category: cat,
			Title:    i18n.T("t_accounts_action_save_all"),
			Subtitle: i18n.T("t_accounts_vault_title"),
			Keywords: "oauth save snapshot capture vault backup",
			Icon:     uikit.IconPlus,
			Priority: 56,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, nil)
				}
				m.captureAllActiveAccountsAsync()
			},
		},
		{
			ID:       "accounts.export_vault",
			Category: cat,
			Title:    i18n.T("t_accounts_action_export_vault"),
			Subtitle: i18n.T("t_accounts_crypto_modal_title"),
			Keywords: "vault export encrypted aes backup",
			Icon:     uikit.IconDownload,
			Priority: 54,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, nil)
				}
				m.OpenVaultCryptoModal(0)
			},
		},
		{
			ID:       "accounts.import_vault",
			Category: cat,
			Title:    i18n.T("t_accounts_action_import_vault"),
			Subtitle: i18n.T("t_accounts_crypto_modal_title"),
			Keywords: "vault import encrypted aes restore",
			Icon:     uikit.IconUpload,
			Priority: 52,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, nil)
				}
				m.OpenVaultCryptoModal(1)
			},
		},
	}
}

// --- 宿主窄端口辅助封装 ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) dataDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.DataDir()
}

func (m *Module) snapDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.SnapDir()
}

func (m *Module) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.Config{}
	}
	return m.host.Config()
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		fn()
		m.bumpList()
		m.bumpModal()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	wrapped()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host == nil {
		return
	}
	m.host.Toast(host.ToastSpec{
		Title:       title,
		Description: desc,
		Kind:        kind,
	})
}

func (m *Module) confirm(spec host.ConfirmSpec) {
	if m.host == nil {
		return
	}
	m.host.Confirm(spec)
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(i18n.Active())
}

func (m *Module) coreModalWidth(cjkW, nonCJKDelta float32) float32 {
	c := ui.Current()
	w := cjkW
	if !m.isCJK() {
		w += nonCJKDelta
	}
	winW := c.Size().Peek().Width
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (m *Module) formatShortTime(ms int64) string {
	loc := time.Local
	if m.host != nil {
		loc = m.host.Config().EffectiveLocation()
	}
	return uikit.FormatShortTime(ms, loc)
}

func (m *Module) formatDateTimeWithTZ(t time.Time) string {
	loc := time.Local
	normTZ := ""
	if m.host != nil {
		cfg := m.host.Config()
		loc = cfg.EffectiveLocation()
		normTZ = cfg.NormalizedTimeZone()
	}
	return uikit.FormatDateTimeWithTZ(t, loc, normTZ)
}

func (m *Module) copyToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.privacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

func (m *Module) environments() []envscan.Environment {
	if m.host == nil {
		return nil
	}
	return m.host.Environments()
}

func (m *Module) resolveEnvOSFamily(envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	switch id {
	case "wsl", "ssh":
		return "linux"
	}
	for _, env := range m.environments() {
		if strings.EqualFold(env.ID, id) {
			if env.OSFamily != "" {
				return env.OSFamily
			}
			fam, _ := envscan.ResolveOSInfo(env.Kind, env.Distro, env.ID, env.Label, envscan.OSReleaseInfo{})
			return fam
		}
	}
	if id == "windows" {
		for _, env := range m.environments() {
			if env.Kind == envscan.KindWindows && env.OSFamily != "" {
				return env.OSFamily
			}
		}
		return "windows10"
	}
	kind := envscan.KindLinux
	if strings.HasPrefix(id, "wsl:") {
		kind = envscan.KindWSL
	}
	fam, _ := envscan.ResolveOSInfo(kind, "", envID, envLabel, envscan.OSReleaseInfo{})
	return fam
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
