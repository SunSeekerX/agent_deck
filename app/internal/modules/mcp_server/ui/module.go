package ui

import (
	"context"
	"errors"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/uistore"
	mcpserver "agent_deck/internal/modules/mcp_server"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	_ mcpserver.ReviewLoopBridge = (*reviewLoopMCPBridge)(nil)
	errReviewLoopUnavailable     = errors.New("AgentDeck orchestration workflow service is unavailable")
)

// reviewLoopMCPBridge dynamically resolves host.ReviewLoopMCPPort from HostContext.Services()
// on each MCP tool call so module Init() ordering never prevents workflow tools from working.
type reviewLoopMCPBridge struct {
	host host.HostContext
}

func (b *reviewLoopMCPBridge) port() (host.ReviewLoopMCPPort, error) {
	if b == nil || b.host == nil {
		return nil, errReviewLoopUnavailable
	}
	p, ok := host.LookupService[host.ReviewLoopMCPPort](b.host.Services())
	if !ok || p == nil {
		return nil, errReviewLoopUnavailable
	}
	return p, nil
}

func (b *reviewLoopMCPBridge) MCPListTasks(ctx context.Context) (any, error) {
	p, err := b.port()
	if err != nil {
		return nil, err
	}
	return p.MCPListTasks(ctx)
}

func (b *reviewLoopMCPBridge) MCPGetTask(ctx context.Context, taskID string) (any, error) {
	p, err := b.port()
	if err != nil {
		return nil, err
	}
	return p.MCPGetTask(ctx, taskID)
}

func (b *reviewLoopMCPBridge) MCPSubmitForReview(ctx context.Context, taskID string) (any, error) {
	p, err := b.port()
	if err != nil {
		return nil, err
	}
	return p.MCPSubmitForReview(ctx, taskID)
}

func (b *reviewLoopMCPBridge) MCPListFindings(ctx context.Context, taskID string, round int) (any, error) {
	p, err := b.port()
	if err != nil {
		return nil, err
	}
	return p.MCPListFindings(ctx, taskID, round)
}

func (b *reviewLoopMCPBridge) MCPRecordDecision(ctx context.Context, taskID, decision string) (any, error) {
	p, err := b.port()
	if err != nil {
		return nil, err
	}
	return p.MCPRecordDecision(ctx, taskID, decision)
}

func (m *Module) publishAgentHookEvent(hp mcpserver.AgentHookPayload) {
	if m == nil || m.host == nil {
		return
	}
	ev := host.AgentProgramHookEvent{
		AgentID:    hp.AgentID,
		SessionID:  hp.SessionID,
		EventName:  hp.EventName,
		State:      hp.State,
		ToolName:   hp.ToolName,
		NativeID:   hp.NativeID,
		WorkDir:    hp.WorkDir,
		Message:    hp.Message,
		FullyIdle:  hp.FullyIdle,
		ReceivedAt: hp.ReceivedAt,
	}
	m.updateUI(func() {
		if m.host == nil {
			return
		}
		if bus := m.host.Events(); bus != nil {
			uistore.Publish(bus, ev)
		}
	})
}

// ModuleID is the canonical identifier for the embedded local MCP Server UI feature.
const ModuleID host.ModuleID = "mcp_server"

var (
	_ host.Feature              = (*Module)(nil)
	_ host.LifecycleHook        = (*Module)(nil)
	_ host.StorageLifecycleHook = (*Module)(nil)
	_ host.HookReceiverPort     = (*Module)(nil)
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
		host.ProvideService[host.HookReceiverPort](h, m)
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
