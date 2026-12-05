package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type mockNetworkHost struct {
	mu           sync.Mutex
	activeModule host.ModuleID
	cfg          appcfg.Config
	dataDir      string
	snapDir      string
	hub          *storage.Hub
	demo         bool
	locale       string
	query        string
	services     *host.ServiceStore
	events       *uistore.EventBus
	overlays     *host.OverlayStack
	saveCoord    *host.SaveCoordinator

	toasts    []host.ToastSpec
	confirms  []host.ConfirmSpec
	clipboard []string
	changes   []appcfg.ChangeRecord
	navCalls  []host.ModuleID
}

func newMockNetworkHost(t *testing.T, demo bool) *mockNetworkHost {
	t.Helper()
	dir := t.TempDir()
	return &mockNetworkHost{
		activeModule: host.ModuleNetwork,
		cfg:          appcfg.DefaultConfig(),
		dataDir:      dir,
		snapDir:      dir,
		demo:         demo,
		locale:       "en",
		services:     host.NewServiceStore(),
		events:       uistore.NewEventBus(),
		overlays:     &host.OverlayStack{},
		saveCoord:    host.NewSaveCoordinator(),
	}
}

var _ host.HostContext = (*mockNetworkHost)(nil)

func (h *mockNetworkHost) ActiveModule() host.ModuleID { return h.activeModule }
func (h *mockNetworkHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeModule = id
	h.navCalls = append(h.navCalls, id)
	h.mu.Unlock()
}
func (h *mockNetworkHost) SetSidebarMode(_ string) {}
func (h *mockNetworkHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.confirms = append(h.confirms, spec)
	h.mu.Unlock()
}
func (h *mockNetworkHost) OpenFileLock(_ host.FileLockSpec) {}
func (h *mockNetworkHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *mockNetworkHost) Notify(_ host.NotificationSpec)                              {}
func (h *mockNetworkHost) TrackFeature(_, _, _ string, _ map[string]any)               {}
func (h *mockNetworkHost) UpdateUI(fn func())                                          { if fn != nil { fn() } }
func (h *mockNetworkHost) Config() appcfg.Config                                       { return h.cfg }
func (h *mockNetworkHost) UpdateConfig(fn func(*appcfg.Config))                        { if fn != nil { fn(&h.cfg) } }
func (h *mockNetworkHost) SaveConfigAsync()                                            {}
func (h *mockNetworkHost) Layout() appcfg.DataLayout                                   { return appcfg.DataLayout{} }
func (h *mockNetworkHost) DataDir() string                                             { return h.dataDir }
func (h *mockNetworkHost) SnapDir() string                                             { return h.snapDir }
func (h *mockNetworkHost) ConfigPath() string                                          { return "" }
func (h *mockNetworkHost) Hub() *storage.Hub                                           { return h.hub }
func (h *mockNetworkHost) Writable() bool                                              { return !h.demo }
func (h *mockNetworkHost) IsDemo() bool                                                { return h.demo }
func (h *mockNetworkHost) IsDev() bool                                                 { return false }
func (h *mockNetworkHost) DisableDesktop() bool                                        { return true }
func (h *mockNetworkHost) IsRTL() bool                                                 { return i18n.IsRTL(h.locale) }
func (h *mockNetworkHost) IsCJK() bool                                                 { return i18n.IsCJK(h.locale) }
func (h *mockNetworkHost) EffectiveLocale() string                                     { return h.locale }
func (h *mockNetworkHost) StartedAt() time.Time                                        { return time.Now() }
func (h *mockNetworkHost) Query() string                                               { return h.query }
func (h *mockNetworkHost) SetQuery(q string)                                           { h.query = q }
func (h *mockNetworkHost) Window() *mygo.Window                                        { return nil }
func (h *mockNetworkHost) Overlays() *host.OverlayStack                                { return h.overlays }
func (h *mockNetworkHost) Events() *uistore.EventBus                                   { return h.events }
func (h *mockNetworkHost) Services() *host.ServiceStore                                { return h.services }
func (h *mockNetworkHost) SaveQueues() *host.SaveCoordinator                           { return h.saveCoord }
func (h *mockNetworkHost) Terminal() host.TerminalPort                                 { return nil }
func (h *mockNetworkHost) Editor() host.EditorPort                                     { return nil }
func (h *mockNetworkHost) CopyToClipboard(text string)                                 { h.mu.Lock(); h.clipboard = append(h.clipboard, text); h.mu.Unlock() }
func (h *mockNetworkHost) Environments() []envscan.Environment                         { return nil }
func (h *mockNetworkHost) RefreshAll()                                                 {}
func (h *mockNetworkHost) RecordChange(rec appcfg.ChangeRecord)                        { h.mu.Lock(); h.changes = append(h.changes, rec); h.mu.Unlock() }
func (h *mockNetworkHost) RefreshChangeLogs()                                          {}
func (h *mockNetworkHost) ShowAndFocus()                                               {}
func (h *mockNetworkHost) RequestQuitForRelaunch()                                     {}

func TestNetworkFeatureContractAndProbePort(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, false)
	mod := New()

	if mod.ID() != host.ModuleNetwork {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleNetwork)
	}
	meta := mod.Meta()
	if meta.ID != host.ModuleNetwork || meta.Group != host.GroupTools || meta.Icon == nil || meta.LabelKey == "" {
		t.Fatalf("unexpected Meta(): %+v", meta)
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	port, ok := host.UseService[host.NetworkProbePort](h)
	if !ok || port == nil {
		t.Fatalf("expected NetworkProbePort to be registered in ServiceStore")
	}

	var (
		evMu sync.Mutex
		evs  []host.NetworkProbeUpdatedEvent
		done = make(chan struct{}, 2)
	)
	unsub := uistore.Subscribe(h.Events(), func(e host.NetworkProbeUpdatedEvent) {
		evMu.Lock()
		evs = append(evs, e)
		evMu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})
	defer unsub()

	mod.netCheckRunner = func(_ context.Context, targets []netcheck.ProbeTarget, _ netcheck.Options, onProgress func(netcheck.ProgressEvent)) netcheck.CheckReport {
		now := time.Now()
		res := make([]netcheck.ProbeResult, 0, len(targets))
		for idx, tg := range targets {
			item := netcheck.ProbeResult{
				Target:     tg,
				Status:     netcheck.StatusOK,
				Reachable:  true,
				StatusCode: 200,
				TotalMs:    42,
				CheckedAt:  now,
			}
			if tg.AgentID == "grokbuild" {
				item.Status = netcheck.StatusFail
				item.Reachable = false
				item.ErrorCode = "timeout"
			}
			res = append(res, item)
			if onProgress != nil {
				onProgress(netcheck.ProgressEvent{Done: idx + 1, Total: len(targets), Latest: item})
			}
		}
		return netcheck.CheckReport{
			Mode:       netcheck.ProxyAuto,
			StartedAt:  now.Add(-50 * time.Millisecond),
			FinishedAt: now,
			Results:    res,
			Summary:    netcheck.BuildSummary(res, "", "direct"),
		}
	}

	port.EnsureChecked()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for NetworkProbeUpdatedEvent")
	}

	total, pending, failed := port.Summary()
	if total == 0 || pending != 0 || failed != 1 {
		t.Fatalf("Summary() = (%d, %d, %d), want total>0, pending=0, failed=1", total, pending, failed)
	}
	agents := port.AgentProbeResults()
	if len(agents) == 0 {
		t.Fatal("expected non-empty AgentProbeResults")
	}
	if claude, exists := agents["claude"]; !exists || !claude.OK || claude.LatencyMs != 42 {
		t.Fatalf("unexpected claude probe info: %+v (exists=%v)", claude, exists)
	}
	if grok, exists := agents["grokbuild"]; !exists || grok.OK || grok.ErrorCode != "timeout" {
		t.Fatalf("unexpected grokbuild probe info: %+v (exists=%v)", grok, exists)
	}

	evMu.Lock()
	gotEvents := len(evs)
	lastEv := evs[len(evs)-1]
	evMu.Unlock()
	if gotEvents == 0 || lastEv.Total != total || lastEv.Failed != 1 {
		t.Fatalf("unexpected NetworkProbeUpdatedEvent: count=%d last=%+v", gotEvents, lastEv)
	}

	if cmds := mod.Commands(); len(cmds) < 5 {
		t.Fatalf("expected >=5 network commands, got %d", len(cmds))
	}

	// 验证 Shutdown 可安全取消在途任务
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown err: %v", err)
	}
}

func TestNetworkSpeedTestAndSysNetState(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Speedtest demo single & dual
	origCount := len(mod.speedWS.History)
	if origCount == 0 || mod.speedWS.LastResult == nil {
		t.Fatalf("expected demo speedtest history seeded")
	}
	mod.StartSpeedTestAsync()
	if len(mod.speedWS.History) != origCount+1 {
		t.Fatalf("expected history len %d after demo single test, got %d", origCount+1, len(mod.speedWS.History))
	}
	mod.StartDualSpeedTestAsync()
	if mod.speedWS.DualResult == nil || len(mod.speedWS.History) != origCount+3 {
		t.Fatalf("expected dual comparison result and +2 history records, got len=%d", len(mod.speedWS.History))
	}

	// Storage record conversion redacts proxy credentials
	rec := netcheck.SpeedResult{
		ID:             7,
		TimestampMs:    time.Now().UnixMilli(),
		NodeID:         "cloudflare",
		NodeName:       "Cloudflare",
		ProxyMode:      netcheck.ProxyCustom,
		EffectiveProxy: "http://user:secret@127.0.0.1:7897",
		Preset:         netcheck.PresetStandard,
		DownloadMbps:   250.5,
		UploadMbps:     90.2,
	}
	stRec := speedResultToStorageRecord(rec)
	if strings.Contains(stRec.EffectiveProxy, "secret") {
		t.Fatalf("expected EffectiveProxy credentials redacted, got %q", stRec.EffectiveProxy)
	}
	roundTrip := storageRecordToSpeedResult(stRec)
	if roundTrip.NodeID != rec.NodeID || roundTrip.DownloadMbps != rec.DownloadMbps || !roundTrip.SupportsUpload {
		t.Fatalf("unexpected storage round-trip: %+v", roundTrip)
	}

	// Clear history triggers Confirm dialog and clears when confirmed
	mod.RequestClearSpeedHistory()
	if len(h.confirms) == 0 || h.confirms[0].OnConfirm == nil {
		t.Fatalf("expected confirm spec for RequestClearSpeedHistory")
	}
	h.confirms[0].OnConfirm()
	if len(mod.speedWS.History) != 0 || mod.speedWS.DualResult != nil {
		t.Fatalf("expected history and dual result cleared after confirm")
	}

	// SysNet hosts profile creation, toggle, and conflict detection
	st := mod.ensureSysNetUI()
	if !st.PortsLoaded || len(st.Ports) == 0 {
		t.Fatalf("expected demo sysnet ports loaded")
	}
	if !st.HostsLoaded || len(st.HostsProfiles) == 0 || len(st.HostsConflicts) == 0 {
		t.Fatalf("expected demo hosts profiles and sample conflict loaded")
	}
	prevProfCnt := len(st.HostsProfiles)
	st.HostsNewNameDraft = "QA Sandbox"
	mod.createNewHostsProfile()
	if len(st.HostsProfiles) != prevProfCnt+1 {
		t.Fatalf("expected new hosts profile added, got %d", len(st.HostsProfiles))
	}
	newID := st.HostsProfiles[len(st.HostsProfiles)-1].ID
	mod.toggleHostsProfileEnabled(newID)
	if st.HostsProfiles[len(st.HostsProfiles)-1].Enabled {
		t.Fatalf("expected newly created hosts profile toggled off")
	}

	// SysNet DNS / TCPing / TLS demo actions
	mod.runDNSCompareAsync()
	mod.startTCPingAsync()
	mod.inspectTLSCertAsync()
	if len(st.DNSResults) == 0 || st.TCPingSummary.Sent == 0 || st.TLSResult == nil {
		t.Fatalf("expected demo DNS, TCPing, and TLS results populated")
	}

	// RouteReceiver tab switching
	mod.OnNavigate("hosts")
	if mod.netTab != 3 {
		t.Fatalf("expected OnNavigate(\"hosts\") to set netTab=3, got %d", mod.netTab)
	}
	mod.OnTick(time.Now(), 1)
	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestNetworkHeadlessRenderAllTabs(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	h := newMockNetworkHost(t, true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		for tab := 0; tab <= 4; tab++ {
			mod.netTab = tab
			tt := ui.NewTesterWith(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					mod.Render(c, pal)
				})
			}, 1280, 800, ui.TesterOptions{
				Dark: dark,
				Now:  time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			})
			tt.Frame()
			if len(tt.Texts()) == 0 {
				t.Fatalf("expected non-empty rendered text for tab %d (dark=%v)", tab, dark)
			}
		}
	}
}

func TestNetworkUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") || strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/network" &&
				!strings.HasPrefix(pathVal, "agent_deck/internal/modules/network/") {
				t.Errorf("%s imports sibling module %q", name, pathVal)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
}
