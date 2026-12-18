package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"github.com/egoist/mygo/ui"
)

// Module 是「5 步新手快速引导与中转目录」垂直业务积木的独立 UI 入口。
type Module struct {
	host              host.HostContext
	relayDir          *relaydir.Manager
	state             quickstartUIState
	stepRev           uikit.Rev
	modalRev          uikit.Rev
	unsubLocale       func()
	unsubConfig       func()
	unsubRelock       func()
	proxyMu           sync.Mutex
	proxyRefreshMu    sync.Mutex
	proxyCacheCfg     netproxy.ProxyConfig
	proxyCacheKey     string
	proxyCacheAt      time.Time
	proxyProbing      bool
	detectProxyFn     func() netproxy.ProxyConfig
	applyConfigFn     func(registry.QuickstartApplyRequest, string, int) (registry.QuickstartApplyResult, error)
	saveMu            sync.Mutex
	saveWorkerRunning bool
	saveDone          chan struct{}
	saveCallbacks     int
	failedSaveKind    string
	pendingSave       []queuedQuickstartSave
}

func (m *Module) bumpStep() {
	m.stepRev.Bump()
	uikit.BumpChrome()
}

func (m *Module) bumpModal() {
	m.modalRev.Bump()
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.OverlayProvider = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
	_ host.RouteReceiver   = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
	_ host.DemoLoader      = (*Module)(nil)
)

// New 创建新手快速引导垂直业务积木实例。
func New() *Module {
	return &Module{}
}

// ID 返回模块全局唯一标识。
func (m *Module) ID() host.ModuleID {
	return host.ModuleQuickstart
}

// Meta 返回侧栏导航轨展示与加载态元数据。
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleQuickstart,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_quickstart",
		DescKey:      "t_nav_module_quickstart_desc",
		Icon:         uikit.IconSparkle,
		ShortcutHint: "Ctrl+Shift+Q",
		Loading: func() bool {
			return m.state.DoctorBusy || m.state.FetchingModels || m.state.Saving
		},
	}
}

// Init 绑定宿主上下文、初始化中转站目录管理器与默认引导状态并订阅语言切换事件。
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	m.initQuickstartWorkspace()
	if h != nil {
		m.unsubLocale = uistore.Subscribe(h.Events(), func(_ host.LocaleChangedEvent) {
			if m.isDemo() {
				m.RefreshDemoLocalizedData()
			}
			m.bumpStep()
			m.bumpModal()
		})
		m.unsubRelock = uistore.Subscribe(h.Events(), func(host.PrivacyRelockEvent) { m.relockPrivacy() })
		m.unsubConfig = uistore.Subscribe(h.Events(), func(_ host.ConfigChangedEvent) {
			if m.privacyMask() {
				m.state.ShowAPIKey = false
			}
			m.bumpStep()
			m.bumpModal()
		})
	}
	return nil
}

// Render 渲染 5 步新手快速引导主视图。
func (m *Module) Render(p uikit.Palette) {
	m.renderQuickstartModule(p)
}

// RegisterOverlays 向宿主统一浮层栈注册中转目录同步弹窗与深度链接导入弹窗。
func (m *Module) RegisterOverlays(stack *host.OverlayStack) {
	if stack == nil {
		return
	}
	stack.Register(host.OverlaySpec{
		ID:    "quickstart-model-picker",
		Kind:  uistore.OverlayModal,
		Order: 36,
		IsOpen: func() bool {
			return m.state.ModelPicker.Open
		},
		OnEscape: func() bool {
			m.state.ModelPicker.Open = false
			m.bumpModal()
			return true
		},
		Render: func(p uikit.Palette) {
			m.renderQuickstartModelPickerModal(p)
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "quickstart-sync-modal",
		Kind:  uistore.OverlayModal,
		Order: 37,
		IsOpen: func() bool {
			return m.state.SyncModal.Open
		},
		OnEscape: func() bool {
			if m.state.SyncModal.Busy {
				uikit.TriggerDialogMaskShake("quickstart-sync-modal")
				return true
			}
			m.state.SyncModal.Open = false
			m.bumpModal()
			return true
		},
		Render: func(p uikit.Palette) {
			m.renderQuickstartSyncModal(p)
		},
	})
	stack.Register(host.OverlaySpec{
		ID:    "quickstart-import-modal",
		Kind:  uistore.OverlayModal,
		Order: 38,
		IsOpen: func() bool {
			return m.state.ImportModal.Open
		},
		OnEscape: func() bool {
			m.state.ImportModal.Open = false
			m.bumpModal()
			return true
		},
		Render: func(p uikit.Palette) {
			m.renderQuickstartImportModal(p)
		},
	})
}

// OnEnter 在进入引导视图时确保工作区已初始化并按需启动环境体检。
func (m *Module) OnEnter() {
	m.ensureQuickstartReady()
}

// OnLeave 在离开引导视图时保持状态不丢弃。
func (m *Module) OnLeave() { m.relockPrivacy() }

func (m *Module) relockPrivacy() {
	if m.state.ShowAPIKey {
		m.state.ShowAPIKey = false
		m.bumpStep()
	}
}

// A change of draft clears Saving, but may leave a previous disk write running.
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	m.saveMu.Lock()
	busy := m.saveWorkerRunning || m.pendingSave != nil || m.saveCallbacks > 0
	m.saveMu.Unlock()
	if busy {
		return &host.QuitBlocker{ModuleID: m.ID(), WaitOnly: true, Reason: i18n.T("t_quickstart_saving")}
	}
	if m.state.SaveErr != "" && m.failedSaveKind != "" {
		return &host.QuitBlocker{ModuleID: m.ID(), HasUnsaved: true, Reason: m.state.SaveErr, RetrySave: func() error {
			if m.failedSaveKind == "restore_claude_desktop_1p" {
				m.restoreClaudeDesktop1PAsync()
			} else {
				m.applyQuickstartConfigAsync()
			}
			if !m.state.Saving && m.state.SaveErr != "" {
				return fmt.Errorf("%s", m.state.SaveErr)
			}
			return nil
		}}
	}
	return nil
}

// Shutdown 推进全部异步任务代际号使在途回调静默失效，并退订事件总线。
func (m *Module) Shutdown(ctx context.Context) error {
	m.saveMu.Lock()
	done := m.saveDone
	m.saveMu.Unlock()
	if done != nil {
		// Normal user exits are gated by BeforeQuit. For forced shutdown use
		// the host's deadline, without discarding an accepted submission.
		if ctx == nil || ctx.Done() == nil {
			return fmt.Errorf("%s", i18n.T("t_quickstart_saving"))
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.state.DoctorSeq++
	m.state.LineSeq++
	m.state.FetchSeq++
	m.state.ProbeSeq++
	m.bumpSaveGen()
	m.state.lookPathProbeSeq++
	m.state.DoctorBusy = false
	m.state.LineProbing = false
	m.state.FetchingModels = false
	m.state.Probing = false
	m.state.Saving = false
	m.state.SavingGen = 0
	m.state.lookPathProbeInFlight = false
	if m.unsubLocale != nil {
		m.unsubLocale()
		m.unsubLocale = nil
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

func (m *Module) togglePrivacyMask() {
	host.TogglePrivacyMask(m.host)
}

func (m *Module) maskEndpoint(raw string) string {
	if m.privacyMask() {
		return privacy.MaskEndpoint(raw)
	}
	return raw
}

func (m *Module) maskPath(raw string) string {
	if m.privacyMask() {
		return privacy.MaskPath(raw)
	}
	return raw
}

func (m *Module) maskEnvLabel(raw string) string {
	if m.privacyMask() {
		return privacy.MaskEnvLabel(raw)
	}
	return raw
}

func (m *Module) maskFreeText(raw string) string {
	if m.privacyMask() {
		return privacy.MaskFreeText(raw)
	}
	return raw
}

func (m *Module) maskConfigText(raw string) string {
	if m.privacyMask() {
		return privacy.RedactConfigText(raw)
	}
	return raw
}

// OnNavigate 接收跨模块路由参数：支持 agentdeck:// / ccswitch:// 深度导入链接、ImportPayload 或目标客户端 ID。
func (m *Module) OnNavigate(payload any) {
	m.initQuickstartWorkspace()
	switch v := payload.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return
		}
		low := strings.ToLower(trimmed)
		if strings.HasPrefix(low, "agentdeck://") || strings.HasPrefix(low, "ccswitch://") {
			m.applyImportURIInUI(trimmed, false)
			return
		}
		if m.hasQuickstartTarget(trimmed) {
			m.setQuickstartTarget(trimmed)
		}
	case relaydir.ImportPayload:
		m.applyImportPayloadInUI(v, false)
	case *relaydir.ImportPayload:
		if v != nil {
			m.applyImportPayloadInUI(*v, false)
		}
	case map[string]string:
		if uri := strings.TrimSpace(firstNonEmpty(v["uri"], v["import_uri"], v["deeplink"])); uri != "" {
			m.applyImportURIInUI(uri, false)
			return
		}
		if target := strings.TrimSpace(v["target"]); target != "" && m.hasQuickstartTarget(target) {
			m.setQuickstartTarget(target)
		}
	}
	m.bumpStep()
	m.bumpModal()
}

// Commands 向全局命令面板贡献快速引导、深度链接导入、中转目录同步与环境体检命令。
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_palette_cat_action")
	badge := i18n.T("t_nav_module_quickstart")
	cmds := []host.CommandAction{
		{
			ID:       "quickstart.import_uri",
			Category: cat,
			Title:    i18n.T("t_quickstart_btn_import_uri"),
			Subtitle: i18n.T("t_quickstart_import_desc"),
			Badge:    badge,
			Keywords: "quickstart import uri deeplink agentdeck ccswitch api key",
			Icon:     uikit.IconLink,
			Priority: 72,
			Execute: func() {
				m.initQuickstartWorkspace()
				m.navigateSelf()
				m.state.ImportModal.Open = true
				m.state.ImportModal.ErrMsg = ""
				m.bumpModal()
			},
		},
		{
			ID:       "quickstart.sync_dir",
			Category: cat,
			Title:    i18n.T("t_quickstart_btn_sync_dir"),
			Subtitle: i18n.T("t_relaydir_sync_title"),
			Badge:    badge,
			Keywords: "quickstart relay directory sync custom provider",
			Icon:     uikit.IconGlobe,
			Priority: 68,
			Execute: func() {
				m.initQuickstartWorkspace()
				m.navigateSelf()
				m.state.SyncModal.Open = true
				m.state.SyncModal.ErrMsg = ""
				if m.state.SyncModal.FeedURLDraft == "" {
					m.state.SyncModal.FeedURLDraft = strings.TrimSpace(m.cfg().RelayDir.FeedURL)
				}
				m.bumpModal()
			},
		},
		{
			ID:       "quickstart.run_doctor",
			Category: cat,
			Title:    i18n.T("t_quickstart_step2_title"),
			Subtitle: i18n.T("t_quickstart_step2_desc"),
			Badge:    badge,
			Keywords: "quickstart doctor environment preflight powershell path git node",
			Icon:     uikit.IconShield,
			Priority: 66,
			Execute: func() {
				m.initQuickstartWorkspace()
				m.state.ShowAPIKey = false
				m.state.Step = 2
				m.navigateSelf()
				m.runQuickstartDoctorAsync(true)
				m.bumpStep()
			},
		},
	}
	if envDoc, ok := m.envDoctor(); ok {
		cmds = append(cmds, host.CommandAction{
			ID:       "quickstart.open_env_doctor",
			Category: cat,
			Title:    i18n.T("t_env_tab_preflight"),
			Subtitle: i18n.T("t_quickstart_step2_desc"),
			Badge:    badge,
			Keywords: "env doctor preflight runtime toolchain",
			Icon:     uikit.IconEnv,
			Priority: 60,
			Execute: func() {
				envDoc.OpenAgentDoctor(m.state.TargetID)
			},
		})
	}
	return cmds
}

// LoadDemoData 在演示模式下预置默认推荐中转与体检结果。
func (m *Module) LoadDemoData() {
	m.initQuickstartWorkspace()
	m.seedDemoQuickstart()
}

// RefreshDemoLocalizedData 在语言热切换时重新本地化演示模式体检项文案。
func (m *Module) RefreshDemoLocalizedData() {
	m.seedDemoDoctor()
}

// --- 跨模块窄服务端口查询 ---

func (m *Module) agentRuntime() (registry.AgentRuntimePort, bool) {
	return host.UseService[registry.AgentRuntimePort](m.host)
}

func (m *Module) gatewayRuntime() (host.GatewayRuntimePort, bool) {
	return host.UseService[host.GatewayRuntimePort](m.host)
}

func (m *Module) envDoctor() (host.EnvDoctorPort, bool) {
	return host.UseService[host.EnvDoctorPort](m.host)
}

// --- 宿主上下文安全便捷包装 ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) disableDesktop() bool {
	return m.host != nil && m.host.DisableDesktop()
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
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		if loc := m.host.EffectiveLocale(); loc != "" {
			return loc
		}
	}
	return i18n.Active()
}

func (m *Module) isCJK() bool {
	if m.host != nil {
		return m.host.IsCJK()
	}
	return i18n.IsCJK(m.effectiveLocale())
}

func (m *Module) privacyMask() bool {
	return m.cfg().PrivacyMask
}

func (m *Module) updateUI(fn func()) {
	if fn == nil {
		return
	}
	wrapped := func() {
		fn()
		m.bumpStep()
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

func (m *Module) navigateSelf() {
	if m.host == nil {
		return
	}
	if m.host.ActiveModule() != host.ModuleQuickstart {
		m.host.Navigate(host.ModuleQuickstart, nil)
	}
}

func (m *Module) copyTextToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil && !m.host.DisableDesktop() {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.privacyMask() {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

func (m *Module) openExternalURL(title, rawURL string) {
	if m.isDemo() {
		m.toast(i18n.T("t_supported_toast_demo_mode"), title+": "+rawURL, "info")
		return
	}
	if err := registry.OpenURL(rawURL); err != nil {
		m.toast(i18n.T("t_supported_toast_open_url_failed"), i18n.FormatError(err), "error")
	}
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

func (m *Module) resolveEnvOSFamily(envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	switch id {
	case "wsl", "ssh":
		return "linux"
	}
	var envs []envscan.Environment
	if m.host != nil {
		envs = m.host.Environments()
	}
	for _, e := range envs {
		if strings.EqualFold(e.ID, id) {
			if e.OSFamily != "" {
				return e.OSFamily
			}
			fam, _ := envscan.ResolveOSInfo(e.Kind, e.Distro, e.ID, e.Label, envscan.OSReleaseInfo{})
			return fam
		}
	}
	if id == "windows" {
		for _, e := range envs {
			if e.Kind == envscan.KindWindows && e.OSFamily != "" {
				return e.OSFamily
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

func (m *Module) detectProxyFunc() func() netproxy.ProxyConfig {
	if m.detectProxyFn != nil {
		return m.detectProxyFn
	}
	return netproxy.DetectProxyConfig
}

// ensureProxyConfigBackground 仅在后台 goroutine 中调用，带 30s TTL 与串行刷新锁，绝不在 UI 渲染线程触碰注册表或系统代理。
func (m *Module) ensureProxyConfigBackground() netproxy.ProxyConfig {
	m.proxyMu.Lock()
	if !m.proxyCacheAt.IsZero() && time.Since(m.proxyCacheAt) <= 30*time.Second {
		cfg := m.proxyCacheCfg
		m.proxyMu.Unlock()
		return cfg
	}
	m.proxyMu.Unlock()

	m.proxyRefreshMu.Lock()
	defer m.proxyRefreshMu.Unlock()

	m.proxyMu.Lock()
	if !m.proxyCacheAt.IsZero() && time.Since(m.proxyCacheAt) <= 30*time.Second {
		cfg := m.proxyCacheCfg
		m.proxyMu.Unlock()
		return cfg
	}
	m.proxyMu.Unlock()

	cfg := m.detectProxyFunc()()
	key := fmt.Sprintf("auto|%x", sha256.Sum256([]byte(cfg.EffectiveProxy)))

	m.proxyMu.Lock()
	changed := m.proxyCacheKey != "" && m.proxyCacheKey != key
	m.proxyCacheCfg = cfg
	m.proxyCacheKey = key
	m.proxyCacheAt = time.Now()
	m.proxyMu.Unlock()

	if changed {
		m.updateUI(func() { m.stepRev.Bump() })
	}
	return cfg
}

// cachedProxyKeyNonBlocking 仅读取内存缓存键；缓存未就绪或过期时仅异步触发一次后台探测，渲染线程零系统调用。
func (m *Module) cachedProxyKeyNonBlocking() string {
	m.proxyMu.Lock()
	key := m.proxyCacheKey
	needRefresh := !m.proxyProbing && (m.proxyCacheAt.IsZero() || time.Since(m.proxyCacheAt) > 30*time.Second)
	if needRefresh {
		m.proxyProbing = true
	}
	m.proxyMu.Unlock()

	if needRefresh {
		go func() {
			defer func() {
				m.proxyMu.Lock()
				m.proxyProbing = false
				m.proxyMu.Unlock()
			}()
			_ = m.ensureProxyConfigBackground()
		}()
	}
	return key
}

func (m *Module) lookupOrQueueRuntimeRelayIcon(hostName string) (ui.ImageSource, bool) {
	req := uikit.SiteFaviconRequest{Origin: uikit.FaviconOrigin("https://" + hostName)}
	if req.Origin == "" {
		return nil, false
	}
	// Fast path: check in-memory favicon cache before touching proxy cache or queuing fetch.
	if img, ok := uikit.LookupOrQueueSiteFavicon(req, uikit.SiteFaviconLookupOptions{Disabled: true}); ok {
		return img, true
	}
	if m.isDemo() || m.disableDesktop() {
		return nil, false
	}
	proxyKey := m.cachedProxyKeyNonBlocking()
	return uikit.LookupOrQueueSiteFavicon(req, uikit.SiteFaviconLookupOptions{
		Disabled:      false,
		DataDir:       m.dataDir(),
		ProxyCacheKey: proxyKey,
		BuildClient: func() (*http.Client, error) {
			proxyCfg := m.ensureProxyConfigBackground()
			tr := &http.Transport{}
			if proxyCfg.EffectiveProxy != "" {
				if u, err := url.Parse(proxyCfg.EffectiveProxy); err == nil {
					tr.Proxy = http.ProxyURL(u)
				}
			} else {
				tr.Proxy = http.ProxyFromEnvironment
			}
			return &http.Client{Timeout: 4500 * time.Millisecond, Transport: tr}, nil
		},
		OnLoaded: func() { m.updateUI(func() { m.stepRev.Bump() }) },
	})
}

func (m *Module) renderRelayIcon(p uikit.Palette, entry relaydir.RelayEntry, boxSize float32) {
	endpoints := make([]string, 0, len(entry.Endpoints))
	for _, ep := range entry.Endpoints {
		endpoints = append(endpoints, ep)
	}
	spec := uikit.RelayIconSpec{
		ID:        entry.ID,
		Name:      entry.Name,
		Homepage:  entry.Homepage,
		APIKeyURL: entry.APIKeyURL,
		Endpoints: endpoints,
	}
	uikit.RenderRelayIcon(p, spec, boxSize, m.lookupOrQueueRuntimeRelayIcon)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
