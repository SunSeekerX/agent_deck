package ui

import (
	"context"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	chatarena "agent_deck/internal/modules/chat"
)

const (
	// SubTabArena selects the multi-model streaming comparison tab.
	SubTabArena = 0
	// SubTabHandoff selects the cross-agent session handoff and distillation tab.
	SubTabHandoff = 1

	// DraftKindHandoff selects a portable cross-agent handoff brief.
	DraftKindHandoff = "handoff"
	// DraftKindRule selects an appendable CLAUDE.md / AGENTS.md rule section.
	DraftKindRule = "rule"
	// DraftKindSkill selects a SKILL.md workflow draft.
	DraftKindSkill = "skill"
)

// HandoffRoutePayload describes a typed navigation payload to open a session in Handoff & Distill.
type HandoffRoutePayload struct {
	Detail      *model.SessionDetail
	Meta        *model.SessionMeta
	InitialKind string // handoff | rule | skill
}

var (
	_ host.Feature         = (*Module)(nil)
	_ host.LifecycleHook   = (*Module)(nil)
	_ host.RouteReceiver   = (*Module)(nil)
	_ host.CommandProvider = (*Module)(nil)
)

// Module implements the standalone Multi-Model Arena & Cross-Agent Handoff vertical UI feature.
type Module struct {
	host          host.HostContext
	state         *chatUIState
	annotFallback *host.SessionAnnotationStore
	unsubs        []func()

	tabRev      uikit.Rev
	composerRev uikit.Rev
	msgRev      uikit.Rev
	sidebarRev  uikit.Rev
	handoffRev  uikit.Rev
	runArenaFn  func(context.Context, []chatarena.ArenaColumn, []chatarena.ArenaMessage, func(colID, chunk string), func(resp chatarena.ArenaResponse)) []chatarena.ArenaResponse
}

// New constructs a new Chat Arena & Session Handoff UI module.
func New() *Module {
	return &Module{}
}

// ID returns the canonical module identifier for Chat Arena.
func (m *Module) ID() host.ModuleID {
	return host.ModuleChat
}

// Meta returns navigation rail metadata for Chat Arena.
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleChat,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_chat",
		DescKey:      "t_nav_module_chat_desc",
		Icon:         uikit.IconSparkle,
		ShortcutHint: "Ctrl+Shift+C",
	}
}

// Init binds the module to HostContext, attaches the shared annotation store, and starts loading annotations.
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	m.ensureState()
	m.subscribeEvents()
	_ = m.annotStore()
	m.EnsureSessionAnnotationsLoaded()
	return nil
}

func (m *Module) subscribeEvents() {
	m.unsubscribeEvents()
	if m.host == nil || m.host.Events() == nil {
		return
	}
	bus := m.host.Events()
	m.unsubs = append(m.unsubs,
		uistore.Subscribe(bus, func(ev host.ConfigChangedEvent) {
			if ev.Reason != "privacy_mask" {
				m.invalidateArenaSourcesCache()
			}
			m.tabRev.Bump()
			m.msgRev.Bump()
			m.sidebarRev.Bump()
			m.handoffRev.Bump()
		}),
		uistore.Subscribe(bus, func(_ host.AgentsRefreshedEvent) {
			m.invalidateArenaSourcesCache()
		}),
		uistore.Subscribe(bus, func(_ host.GatewayStateChangedEvent) {
			m.invalidateArenaSourcesCache()
		}),
		uistore.Subscribe(bus, func(_ host.RefreshRequestedEvent) {
			m.invalidateArenaSourcesCache()
		}),
		uistore.Subscribe(bus, func(_ host.SessionsRefreshedEvent) {
			m.invalidateHandoffSessionsCache()
		}),
		uistore.Subscribe(bus, func(_ host.RemoteHostSyncEvent) {
			m.invalidateHandoffSessionsCache()
		}),
	)
}

func (m *Module) unsubscribeEvents() {
	for _, fn := range m.unsubs {
		if fn != nil {
			fn()
		}
	}
	m.unsubs = nil
}

// Render draws the Chat Arena & Cross-Agent Handoff workspace.
func (m *Module) Render(p uikit.Palette) {
	m.renderChatModule(p)
}

// OnEnter refreshes lazy state when the user navigates into Chat Arena.
func (m *Module) OnEnter() {
	m.ensureState()
	m.invalidateArenaSourcesCache()
	m.invalidateHandoffSessionsCache()
	m.EnsureSessionAnnotationsLoaded()
}

// OnLeave preserves in-flight drafts and stream output when switching away from Chat Arena.
func (m *Module) OnLeave() {}

func (m *Module) privacyMask() bool {
	return host.PrivacyMaskEnabled(m.host)
}

func (m *Module) maskPath(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskPath(raw)
}

func (m *Module) maskEnvLabel(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskEnvLabel(raw)
}

func (m *Module) maskFreeText(raw string) string {
	if !m.privacyMask() {
		return raw
	}
	return privacy.MaskFreeText(privacy.MaskPath(raw))
}

// BeforeQuit flushes pending session annotations and reports a QuitBlocker if persistence fails.
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if err := m.FlushAnnotations(); err != nil {
		return &host.QuitBlocker{
			ModuleID:   host.ModuleChat,
			Reason:     i18n.FormatError(err),
			HasUnsaved: true,
			RetrySave: func() error {
				if m.host != nil && m.host.SaveQueues() != nil {
					if part, ok := m.host.SaveQueues().Get("session_annotations"); ok {
						if rp, ok := part.(host.RetryableSaveParticipant); ok {
							return rp.RetryLatest()
						}
						return part.Flush()
					}
				}
				return m.FlushAnnotations()
			},
			Discard: func() {
				if m.host != nil && m.host.SaveQueues() != nil {
					if part, ok := m.host.SaveQueues().Get("session_annotations"); ok {
						part.Discard()
					}
				}
			},
		}
	}
	return nil
}

// Shutdown cancels in-flight arena streams and async handoff tasks, then flushes pending annotations.
func (m *Module) Shutdown(_ context.Context) error {
	m.unsubscribeEvents()
	if m.state != nil {
		m.stopArenaComparison()
		m.state.HandoffLoadRunner.Cancel()
		m.state.HandoffRefineRunner.Cancel()
		m.state.HandoffLoading = false
		m.state.HandoffRefining = false
	}
	return m.FlushAnnotations()
}

// OnNavigate handles cross-module navigation payloads targeting Chat Arena or Session Handoff.
func (m *Module) OnNavigate(payload any) {
	if payload == nil {
		return
	}
	st := m.ensureState()
	switch v := payload.(type) {
	case HandoffRoutePayload:
		m.applyHandoffRoutePayload(v)
	case *HandoffRoutePayload:
		if v != nil {
			m.applyHandoffRoutePayload(*v)
		}
	case model.SessionDetail:
		m.openSessionInHandoffState(v, DraftKindHandoff)
	case *model.SessionDetail:
		if v != nil {
			m.openSessionInHandoffState(*v, DraftKindHandoff)
		}
	case model.SessionMeta:
		st.SubTab = SubTabHandoff
		m.tabRev.Bump()
		m.loadSessionForHandoffWithKind(v, DraftKindHandoff)
	case *model.SessionMeta:
		if v != nil {
			st.SubTab = SubTabHandoff
			m.tabRev.Bump()
			m.loadSessionForHandoffWithKind(*v, DraftKindHandoff)
		}
	case map[string]any:
		m.applyHandoffRouteMap(v)
	case string:
		raw := strings.TrimSpace(v)
		switch strings.ToLower(raw) {
		case "":
			return
		case "arena":
			st.SubTab = SubTabArena
			m.tabRev.Bump()
		case "handoff":
			st.SubTab = SubTabHandoff
			m.tabRev.Bump()
		default:
			if sp, ok := m.sessionPort(); ok {
				for _, meta := range sp.AllSessions() {
					if meta.Key == raw || meta.SessionID == raw {
						st.SubTab = SubTabHandoff
						m.tabRev.Bump()
						m.loadSessionForHandoffWithKind(meta, DraftKindHandoff)
						return
					}
				}
			}
		}
	}
}

func (m *Module) applyHandoffRoutePayload(p HandoffRoutePayload) {
	st := m.ensureState()
	if p.Detail != nil {
		m.openSessionInHandoffState(*p.Detail, p.InitialKind)
		return
	}
	if p.Meta != nil {
		st.SubTab = SubTabHandoff
		m.tabRev.Bump()
		m.loadSessionForHandoffWithKind(*p.Meta, p.InitialKind)
		return
	}
	st.SubTab = SubTabHandoff
	m.tabRev.Bump()
}

func (m *Module) applyHandoffRouteMap(mp map[string]any) {
	st := m.ensureState()
	kind := DraftKindHandoff
	if rawKind, ok := mp["initialKind"].(string); ok && strings.TrimSpace(rawKind) != "" {
		kind = rawKind
	} else if rawKind, ok := mp["kind"].(string); ok && strings.TrimSpace(rawKind) != "" {
		kind = rawKind
	}
	if rawTab, ok := mp["tab"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(rawTab)) {
		case "arena":
			st.SubTab = SubTabArena
			m.tabRev.Bump()
			return
		case "handoff":
			st.SubTab = SubTabHandoff
			m.tabRev.Bump()
		}
	}
	switch d := mp["detail"].(type) {
	case model.SessionDetail:
		m.openSessionInHandoffState(d, kind)
		return
	case *model.SessionDetail:
		if d != nil {
			m.openSessionInHandoffState(*d, kind)
			return
		}
	}
	switch meta := mp["meta"].(type) {
	case model.SessionMeta:
		st.SubTab = SubTabHandoff
		m.tabRev.Bump()
		m.loadSessionForHandoffWithKind(meta, kind)
		return
	case *model.SessionMeta:
		if meta != nil {
			st.SubTab = SubTabHandoff
			m.tabRev.Bump()
			m.loadSessionForHandoffWithKind(*meta, kind)
			return
		}
	}
}

// Commands exposes quick actions from Chat Arena to the global command palette.
func (m *Module) Commands() []host.CommandAction {
	return []host.CommandAction{
		{
			ID:       "chat.open_arena",
			Category: "action",
			Title:    i18n.T("t_chat_tab_arena"),
			Subtitle: i18n.T("t_nav_module_chat_desc"),
			Badge:    i18n.T("t_nav_module_chat"),
			Keywords: "chat arena multi model compare stream",
			Icon:     uikit.IconSparkle,
			Priority: 74,
			Execute: func() {
				st := m.ensureState()
				st.SubTab = SubTabArena
				m.tabRev.Bump()
				if m.host != nil {
					m.host.Navigate(host.ModuleChat, nil)
				}
			},
		},
		{
			ID:       "chat.open_handoff",
			Category: "action",
			Title:    i18n.T("t_chat_tab_handoff"),
			Subtitle: i18n.T("t_chat_handoff_empty_desc"),
			Badge:    i18n.T("t_nav_module_chat"),
			Keywords: "chat handoff distill rule skill session",
			Icon:     uikit.IconSwitch,
			Priority: 72,
			Execute: func() {
				st := m.ensureState()
				st.SubTab = SubTabHandoff
				m.tabRev.Bump()
				if m.host != nil {
					m.host.Navigate(host.ModuleChat, nil)
				}
			},
		},
		{
			ID:       "chat.clear_arena",
			Category: "action",
			Title:    i18n.T("t_chat_arena_btn_clear"),
			Subtitle: i18n.T("t_chat_tab_arena"),
			Badge:    i18n.T("t_nav_module_chat"),
			Keywords: "chat arena clear reset conversation",
			Icon:     uikit.IconTrash,
			Priority: 52,
			Execute: func() {
				m.clearArenaConversation()
			},
		},
	}
}

// OpenSessionInHandoff loads a session detail into Chat's Handoff & Knowledge Extraction tab
// and navigates the host to ModuleChat. initialKind may be "handoff", "rule", or "skill".
func (m *Module) OpenSessionInHandoff(detail model.SessionDetail, initialKind string) {
	m.openSessionInHandoffState(detail, initialKind)
	if m.host != nil && m.host.ActiveModule() != host.ModuleChat {
		m.host.Navigate(host.ModuleChat, nil)
	}
}

// LoadSessionForHandoff loads a session's detail asynchronously via SessionRuntimePort
// and builds a deterministic cross-agent handoff brief.
func (m *Module) LoadSessionForHandoff(meta model.SessionMeta) {
	m.loadSessionForHandoffWithKind(meta, DraftKindHandoff)
}
