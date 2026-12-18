package ui

import (
	"context"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ModuleID is the canonical identifier for the embedded local MCP Server UI feature.
const ModuleID host.ModuleID = "mcp_server"

var (
	_ host.Feature              = (*Module)(nil)
	_ host.LifecycleHook        = (*Module)(nil)
	_ host.StorageLifecycleHook = (*Module)(nil)
)

// Module manages the built-in loopback local MCP Server lifecycle, memory indexing, and embeddable UI card.
type Module struct {
	host        host.HostContext
	state       *mcpServerUIState
	statusRev   uikit.Rev
	indexRev    uikit.Rev
	snippetRev  uikit.Rev
	unsubConfig func()
}

// New constructs a new built-in MCP Server UI module.
func New() *Module {
	return &Module{}
}

// ID returns "mcp_server".
func (m *Module) ID() host.ModuleID {
	return ModuleID
}

// Meta marks this feature as hidden from the primary rail because its panel embeds into Settings / MCP.
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:       ModuleID,
		Group:    host.GroupTools,
		LabelKey: "t_mcpsrv_card_title",
		DescKey:  "t_mcpsrv_card_desc",
		Icon:     uikit.IconMCP,
		Hidden:   true,
	}
}

// Init binds the module to HostContext, registers itself as a typed service, and auto-starts if enabled.
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	m.ensureState()
	if h != nil {
		host.ProvideService(h, m)
		if bus := h.Events(); bus != nil {
			m.unsubConfig = uistore.Subscribe(bus, func(_ host.ConfigChangedEvent) {
				m.statusRev.Bump()
				m.snippetRev.Bump()
			})
		}
	}
	m.StartIfEnabled()
	return nil
}

// Render renders the local MCP Server control panel inside a standalone scrollable container.
func (m *Module) Render(p uikit.Palette) {
	ui.ScrollView().Key("mcpsrv-page-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20), s.Gap(12)).Children(func() {
			m.RenderPanel(p)
		})
	})
}

// RenderPanel renders the embeddable built-in local MCP Server control card for Settings / MCP views.
func (m *Module) RenderPanel(p uikit.Palette) {
	m.renderPanelCard(p)
}

// OnEnter refreshes the address draft from host config if not yet initialized.
func (m *Module) OnEnter() {
	m.ensureState()
}

// OnLeave keeps the local MCP HTTP server running in the background while navigating elsewhere.
func (m *Module) OnLeave() {}

// BeforeQuit declares no unsaved blocker; the HTTP server is cleanly stopped during Shutdown.
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	return nil
}

// Shutdown gracefully stops the local MCP HTTP server on application exit.
func (m *Module) Shutdown(ctx context.Context) error {
	if m.unsubConfig != nil {
		m.unsubConfig()
		m.unsubConfig = nil
	}
	return m.stopWithContext(ctx)
}

// BeforeStorageRestore remembers running state and stops the local MCP HTTP server before backup restore.
func (m *Module) BeforeStorageRestore(ctx context.Context) error {
	st := m.ensureState()
	st.restoreWasRunning = !m.isDemo() && m.Running()
	return m.stopWithContext(ctx)
}

// AfterStorageRestore restarts the local MCP HTTP server against the reopened storage hub if previously running.
func (m *Module) AfterStorageRestore(hub *storage.Hub) {
	st := m.ensureState()
	wasRunning := st.restoreWasRunning
	st.restoreWasRunning = false
	if m.isDemo() {
		return
	}
	if wasRunning {
		_ = m.startWithHub(hub)
	}
}
