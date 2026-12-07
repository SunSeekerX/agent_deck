package ui

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/cmd_guide"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type syncSafeStubHost struct {
	*stubHostContext
	mu       sync.Mutex
	onUpdate func()
}

func (s *syncSafeStubHost) UpdateUI(fn func()) {
	s.mu.Lock()
	if fn != nil {
		fn()
	}
	cb := s.onUpdate
	s.mu.Unlock()
	if cb != nil {
		cb()
	}
}

type countingAgentRuntimePort struct {
	*stubAgentRuntimePort
	calls atomic.Int32
}

func (c *countingAgentRuntimePort) Agents() []registry.DiscoveredAgent {
	c.calls.Add(1)
	return c.stubAgentRuntimePort.Agents()
}

func TestProjectSnippetsAsyncNonBlockingAndPerCWDCache(t *testing.T) {
	base := newStubHost(true)
	base.disableDesk = false
	doneCh := make(chan struct{}, 4)
	h := &syncSafeStubHost{
		stubHostContext: base,
		onUpdate: func() {
			select {
			case doneCh <- struct{}{}:
			default:
			}
		},
	}

	dp := &stubDispatchPort{cwd: "/repo/alpha", pasteOK: true}
	host.ProvideService[host.TerminalCommandDispatchPort](h, dp)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	gate := make(chan struct{})
	var calls atomic.Int32
	m.discoverProjectSnippetsFn = func(cwd string) []termkit.ProjectSnippet {
		calls.Add(1)
		if cwd == "/repo/alpha" {
			<-gate
		}
		return []termkit.ProjectSnippet{
			{Name: "Run " + cwd, Input: "make test"},
		}
	}

	// First render call on desktop mode must NOT block on slow discovery
	cwd, items := m.discoverActiveProjectSnippets()
	if cwd != "/repo/alpha" || len(items) != 0 {
		t.Fatalf("expected non-blocking empty initial result, got cwd=%q items=%+v", cwd, items)
	}

	// Repeated render calls while in-flight must dedupe (no duplicate background workers)
	_, _ = m.discoverActiveProjectSnippets()
	_, _ = m.discoverActiveProjectSnippets()

	close(gate)
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async project snippets discovery")
	}

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected singleflight dedupe (1 discovery call), got %d", got)
	}

	// Subsequent call hits cache with zero extra disk probes
	h.mu.Lock()
	cwd, items = m.discoverActiveProjectSnippets()
	h.mu.Unlock()
	if cwd != "/repo/alpha" || len(items) != 1 || items[0].Name != "Run /repo/alpha" {
		t.Fatalf("unexpected cached alpha snippets: cwd=%q items=%+v", cwd, items)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cache hit without re-probing, calls=%d", calls.Load())
	}

	// Switch to workspace B, let it populate, then switch back to A (must remain cached per workspace root)
	dp.cwd = "/repo/beta"
	h.mu.Lock()
	_, _ = m.discoverActiveProjectSnippets()
	h.mu.Unlock()
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for beta project snippets discovery")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 total calls after beta discovery, got %d", calls.Load())
	}

	dp.cwd = "/repo/alpha"
	h.mu.Lock()
	cwd, items = m.discoverActiveProjectSnippets()
	h.mu.Unlock()
	if cwd != "/repo/alpha" || len(items) != 1 || calls.Load() != 2 {
		t.Fatalf("expected per-workspace cache hit returning to alpha, cwd=%q items=%+v calls=%d", cwd, items, calls.Load())
	}
}

func TestInstalledAgentsAndFuzzySearchMemoization(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newStubHost(true)
	agPort := &countingAgentRuntimePort{
		stubAgentRuntimePort: &stubAgentRuntimePort{
			agents: []registry.DiscoveredAgent{
				{
					Spec:      registry.AgentSpec{ID: "claude"},
					Installed: true,
					Env:       envscan.Environment{ID: "win", Kind: envscan.KindWindows},
				},
			},
		},
	}
	host.ProvideService[registry.AgentRuntimePort](h, agPort)

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = m.Shutdown(context.Background()) }()

	// Init() computed installed agents once; subsequent repeated calls must hit memo
	initialCalls := agPort.calls.Load()
	if initialCalls != 1 {
		t.Fatalf("expected 1 Agents() call during Init, got %d", initialCalls)
	}

	pal := uikit.ObsidianDarkPalette()
	for frame := 0; frame < 5; frame++ {
		_ = m.orderedCmdGuideAgents()
		_ = m.installedCmdGuideAgentSet()
		alive := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ui.Show(alive, func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
					m.Render(pal)
				})
			})
		}, 1280, 800)
		tt.Frame()
		alive.Set(false)
		tt.Frame()
	}
	if got := agPort.calls.Load(); got != initialCalls {
		t.Fatalf("expected 0 extra Agents() calls across 5 rendered frames, got %d -> %d", initialCalls, got)
	}

	// Publishing AgentsRefreshedEvent invalidates the installed agents memo
	agPort.agents = append(agPort.agents, registry.DiscoveredAgent{
		Spec:      registry.AgentSpec{ID: "codex"},
		Installed: true,
		Env:       envscan.Environment{ID: "win", Kind: envscan.KindWindows},
	})
	uistore.Publish(h.Events(), host.AgentsRefreshedEvent{})
	inst := m.installedCmdGuideAgentSet()
	if !inst["codex"] || agPort.calls.Load() != initialCalls+1 {
		t.Fatalf("expected memo refresh after AgentsRefreshedEvent: codex=%v calls=%d", inst["codex"], agPort.calls.Load())
	}

	// Fuzzy filter memos return cached slice pointers for identical keys and invalidate on query change
	mx1 := m.cachedFilterMatrix(false, false, "all", "compact")
	mx2 := m.cachedFilterMatrix(false, false, "all", "compact")
	if len(mx1) == 0 || len(mx2) != len(mx1) || (&mx1[0] != &mx2[0]) {
		t.Fatalf("expected cachedFilterMatrix memo hit returning same backing slice")
	}

	guide, ok := cmdguide.FindGuide("claude")
	if !ok {
		t.Fatal("missing claude guide")
	}
	cmd1 := m.cachedFilterCommands(false, guide, false, "all", "all", "compact")
	cmd2 := m.cachedFilterCommands(false, guide, false, "all", "all", "compact")
	if len(cmd1) == 0 || len(cmd2) != len(cmd1) || (&cmd1[0] != &cmd2[0]) {
		t.Fatalf("expected cachedFilterCommands memo hit returning same backing slice")
	}
	cmd3 := m.cachedFilterCommands(false, guide, false, "all", "all", "model")
	if len(cmd3) == len(cmd1) && len(cmd3) > 0 && (&cmd3[0] == &cmd1[0]) {
		t.Fatalf("expected query change to invalidate cachedFilterCommands memo")
	}

	pb1 := m.cachedFilterPlaybooks("")
	pb2 := m.cachedFilterPlaybooks("")
	if len(pb1) == 0 || len(pb2) != len(pb1) || (&pb1[0] != &pb2[0]) {
		t.Fatalf("expected cachedFilterPlaybooks memo hit returning same backing slice")
	}

	sn1 := m.cachedFilterSnippets(false, "all", "")
	sn2 := m.cachedFilterSnippets(false, "all", "")
	if len(sn1) == 0 || len(sn2) != len(sn1) || (&sn1[0] != &sn2[0]) {
		t.Fatalf("expected cachedFilterSnippets memo hit returning same backing slice")
	}
}
