package ui

import (
	"context"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	costledger "agent_deck/internal/modules/cost_ledger"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Module 是 AI 效能账本与配额雷达的独立垂直业务 UI 积木，可单独渲染或嵌入热力/网关页面复用。
type Module struct {
	host       host.HostContext
	state      *costLedgerUIState
	unsubs     []func()
	summaryRev uikit.Rev
	pricingRev uikit.Rev
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
	_ host.DemoLoader      = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
)

// New 创建 AI 效能账本垂直业务积木实例。
func New() *Module {
	return &Module{
		state: &costLedgerUIState{
			HoverDayIndex: -1,
			CustomPrices:  map[string]costledger.ModelPrice{},
		},
	}
}

// ID 返回模块唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleCostLedger
}

// Meta 返回模块元数据（默认隐藏于独立侧栏导航，由热力/分析中心嵌入挂载或命令面板直达）。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       host.ModuleCostLedger,
		Group:    host.GroupTools,
		LabelKey: "t_cost_tab_ledger",
		DescKey:  "t_cost_header_desc",
		Icon:     uikit.IconMonitor,
		Hidden:   true,
		Loading: func() bool {
			return m.state != nil && m.state.Loading
		},
	}
}

// Init 绑定宿主上下文并订阅会话刷新与配置变更事件。
func (m *Module) Init(h host.HostContext) error {
	m.clearSubscriptions()
	m.host = h
	m.ensureState()
	if h != nil && h.Events() != nil {
		m.unsubs = append(m.unsubs,
			uistore.Subscribe(h.Events(), func(_ host.SessionsRefreshedEvent) {
				if m.state != nil {
					m.state.LastFingerprint = ""
					m.state.LastFailedFingerprint = ""
					m.state.hasFailedFastKey = false
				}
			}),
			uistore.Subscribe(h.Events(), func(ev host.ConfigChangedEvent) {
				if ev.Reason == "privacy_mask" {
					m.summaryRev.Bump()
					m.pricingRev.Bump()
					return
				}
				if m.state != nil {
					m.state.BudgetDraftSynced = false
					m.state.LastFingerprint = ""
					m.state.LastFailedFingerprint = ""
					m.state.hasFailedFastKey = false
				}
				m.summaryRev.Bump()
				m.pricingRev.Bump()
			}),
		)
	}
	if h != nil && h.IsDemo() {
		m.LoadDemoData()
	}
	return nil
}

// Render 渲染独立完整的 AI 效能账本滚动页面（含顶栏操作按钮与全部账本卡片）。
func (m *Module) Render(p uikit.Palette) {
	st := m.ensureState()
	m.EnsureFresh(false)

	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Padding(12, 18, 22, 18), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				m.RenderStatusBadges(p)
				ui.Spacer()
				m.RenderToolbarActions(p)
			})
			_ = st
			m.renderCostLedgerTab(p, st)
		})
	})
}

// RenderEmbedded 以无外层滚动容器的方式渲染完整账本卡片，便于嵌入热力中心或网关分析页签。
func (m *Module) RenderEmbedded(p uikit.Palette) {
	st := m.ensureState()
	m.EnsureFresh(false)
	m.renderCostLedgerTab(p, st)
}

type costToolbarKey struct {
	loading     bool
	expanded    bool
	privacyMask bool
	locale      string
}

type costStatusBadgeKey struct {
	hasSummary bool
	alert      bool
	warn       bool
	savedCents int64
	locale     string
}

// RenderToolbarActions 渲染账本刷新与单价表开关按钮，供宿主容器顶栏组合复用。
func (m *Module) RenderToolbarActions(p uikit.Palette) {
	ui.DynamicOn(func() costToolbarKey {
		m.summaryRev.Track()
		m.pricingRev.Track()
		st := m.ensureState()
		return costToolbarKey{
			loading:     st.Loading,
			expanded:    st.PricingExpanded,
			privacyMask: m.privacyMask(),
			locale:      i18n.Active(),
		}
	}, func(tk costToolbarKey) {
		st := m.ensureState()
		uikit.RenderPrivacyToggleButton(p, "cost-privacy", tk.privacyMask, true, m.togglePrivacyMask)
		refLbl := i18n.T("t_cost_btn_refresh")
		if tk.loading {
			refLbl = i18n.T("t_cost_btn_refreshing")
		}
		uikit.RenderPrimaryAction(p, "cost-refresh-top", uikit.IconRefresh, refLbl, func() {
			if !st.Loading {
				m.EnsureFresh(true)
			}
		})

		priceLbl := i18n.T("t_cost_btn_pricing_open")
		if tk.expanded {
			priceLbl = i18n.T("t_cost_btn_pricing_close")
		}
		uikit.RenderPillButton(p, "cost-pricing-top", uikit.IconSliders, priceLbl, tk.expanded, func() {
			st.PricingExpanded = !st.PricingExpanded
			m.pricingRev.Bump()
		})
	})
}

// RenderStatusBadges 渲染预算超额/接近告警与缓存节省金额状态徽章，供宿主切换条组合复用。
func (m *Module) RenderStatusBadges(p uikit.Palette) {
	ui.DynamicOn(func() costStatusBadgeKey {
		m.summaryRev.Track()
		st := m.ensureState()
		if !st.HasSummary || st.Summary.GatewayTotals == nil {
			return costStatusBadgeKey{locale: i18n.Active()}
		}
		b := st.Summary.GatewayTotals
		return costStatusBadgeKey{
			hasSummary: true,
			alert:      b.DailyBudgetAlert || b.MonthlyBudgetAlert,
			warn:       b.DailyBudgetWarn || b.MonthlyBudgetWarn,
			savedCents: int64(b.CacheSavedUSD * 10000),
			locale:     i18n.Active(),
		}
	}, func(bk costStatusBadgeKey) {
		if !bk.hasSummary {
			return
		}
		st := m.ensureState()
		budget := st.Summary.GatewayTotals
		if budget == nil {
			return
		}
		if bk.alert {
			uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_cost_budget_badge_alert"))
		} else if bk.warn {
			uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_cost_budget_badge_warn"))
		}
		if budget.CacheSavedUSD > 0 {
			uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_cost_rank_cache_saved", i18n.Args{
				"saved": formatUSD(budget.CacheSavedUSD),
			}))
		}
	})
}

// EnsureFresh 按需刷新账本计算缓存；force=true 时忽略节流立即重算。
func (m *Module) EnsureFresh(force bool) {
	m.ensureCostLedgerFresh(force)
}

// InvalidatePricing 使内存中的自定义模型单价缓存失效（如导入同步包后调用）。
func (m *Module) InvalidatePricing() {
	st := m.ensureState()
	st.CustomPricesLoaded = false
	st.PricingVersion++
	st.LastFingerprint = ""
	st.LastFailedFingerprint = ""
	st.hasFailedFastKey = false
}

// Summary 返回当前已计算的账本汇总及是否就绪标志。
func (m *Module) Summary() (costledger.LedgerSummary, bool) {
	st := m.ensureState()
	return st.Summary, st.HasSummary
}

// PricingExpanded 返回模型单价折叠面板是否展开。
func (m *Module) PricingExpanded() bool {
	return m.ensureState().PricingExpanded
}

// SetPricingExpanded 控制模型单价折叠面板展开状态。
func (m *Module) SetPricingExpanded(expanded bool) {
	m.ensureState().PricingExpanded = expanded
	m.pricingRev.Bump()
}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Module) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

// OnEnter 在进入模块时确保预算草稿同步并按需刷新账本。
func (m *Module) OnEnter() {
	st := m.ensureState()
	st.BudgetDraftSynced = false
	m.syncBudgetDraftsFromConfig()
	m.EnsureFresh(false)
}

// OnLeave 切出模块时保留计算缓存以便下次秒开。
func (m *Module) OnLeave() {}

// BeforeQuit 费用账本无阻塞退出的未保存草稿。
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown 取消后台在途计算/保存任务并释放事件订阅。
func (m *Module) Shutdown(_ context.Context) error {
	m.clearSubscriptions()
	if m.state != nil {
		m.state.ComputeRunner.Cancel()
		m.state.PricingRunner.Cancel()
		m.state.Loading = false
		m.state.PricingSaving = false
	}
	return nil
}

// LoadDemoData 加载演示模式下的账本快照。
func (m *Module) LoadDemoData() {
	st := m.ensureState()
	st.LastFingerprint = ""
	st.LastFailedFingerprint = ""
	st.hasFailedFastKey = false
	st.LoadError = ""
	m.syncBudgetDraftsFromConfig()
	m.EnsureFresh(true)
}

// RefreshDemoLocalizedData 在语言切换后刷新账本展示数据。
func (m *Module) RefreshDemoLocalizedData() {
	m.EnsureFresh(true)
}

// Commands 向全局命令面板贡献费用账本快捷命令。
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "cost_ledger.open",
			Category: "module",
			Title:    i18n.T("t_cost_tab_ledger"),
			Subtitle: i18n.T("t_cost_header_desc"),
			Badge:    i18n.T("t_palette_cat_module"),
			Keywords: "cost ledger budget token pricing quota cache spend usd",
			Icon:     uikit.IconMonitor,
			Priority: 74,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleHeatmap, nil)
				}
			},
		},
		{
			ID:       "cost_ledger.refresh",
			Category: "action",
			Title:    i18n.T("t_cost_btn_refresh"),
			Subtitle: i18n.T("t_cost_tab_ledger"),
			Badge:    i18n.T("t_palette_cat_action"),
			Keywords: "cost ledger refresh recompute token spend",
			Icon:     uikit.IconRefresh,
			Priority: 64,
			Execute: func() {
				m.EnsureFresh(true)
				m.summaryRev.Bump()
			},
		},
	}
}

func (m *Module) clearSubscriptions() {
	for _, unsub := range m.unsubs {
		if unsub != nil {
			unsub()
		}
	}
	m.unsubs = nil
}

func (m *Module) config() appcfg.Config {
	if m.host != nil {
		return m.host.Config()
	}
	return appcfg.DefaultConfig()
}

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) dataDir() string {
	if m.host != nil {
		return m.host.DataDir()
	}
	return ""
}

func (m *Module) query() string {
	if m.host != nil {
		return m.host.Query()
	}
	return ""
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		fn()
		m.summaryRev.Bump()
		m.pricingRev.Bump()
		uikit.BumpChrome()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	wrapped()
}

func (m *Module) toast(title, desc, kind string) {
	if m.host != nil {
		m.host.Toast(host.ToastSpec{
			Title:       title,
			Description: desc,
			Kind:        kind,
		})
	}
}
