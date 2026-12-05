package host

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui"
)

type minimalFeature struct {
	id      ModuleID
	meta    ModuleMeta
	initErr error
	inited  int
}

func (f *minimalFeature) ID() ModuleID                          { return f.id }
func (f *minimalFeature) Meta() ModuleMeta                      { return f.meta }
func (f *minimalFeature) Init(_ HostContext) error              { f.inited++; return f.initErr }
func (f *minimalFeature) Render(_ *ui.Context, _ uikit.Palette) {}

type fullFeature struct {
	minimalFeature
	events          *[]string
	overlayID       string
	overlayOpen     bool
	tickCount       int
	lastTick        time.Time
	cmds            []CommandAction
	consumeShortcut bool
	lastPayload     any
	quitBlocker     *QuitBlocker
	shutdownErr     error
	unsavedDrafts   bool
	beforeRestoreErr error
	restoredHub     *storage.Hub
}

func (f *fullFeature) RegisterOverlays(stack *uistore.OverlayStack[*ui.Context, uikit.Palette]) {
	stack.Register(OverlaySpec{
		ID:     f.overlayID,
		Kind:   uistore.OverlayModal,
		IsOpen: func() bool { return f.overlayOpen },
		OnEscape: func() bool {
			f.overlayOpen = false
			return true
		},
		Render: func(_ *ui.Context, _ uikit.Palette) {},
	})
}

func (f *fullFeature) OnEnter() { *f.events = append(*f.events, string(f.id)+":enter") }
func (f *fullFeature) OnLeave() { *f.events = append(*f.events, string(f.id)+":leave") }
func (f *fullFeature) BeforeQuit(sessionEnding bool) *QuitBlocker {
	*f.events = append(*f.events, string(f.id)+":before_quit:"+strconv.FormatBool(sessionEnding))
	return f.quitBlocker
}
func (f *fullFeature) Shutdown(_ context.Context) error {
	*f.events = append(*f.events, string(f.id)+":shutdown")
	return f.shutdownErr
}
func (f *fullFeature) OnTick(now time.Time, tickCount int) {
	f.lastTick = now
	f.tickCount = tickCount
}
func (f *fullFeature) Commands() []CommandAction         { return f.cmds }
func (f *fullFeature) HandleShortcut(_ *ui.Context) bool { return f.consumeShortcut }
func (f *fullFeature) OnNavigate(payload any) {
	f.lastPayload = payload
	*f.events = append(*f.events, string(f.id)+":nav")
}
func (f *fullFeature) LoadDemoData() { *f.events = append(*f.events, string(f.id)+":demo_load") }
func (f *fullFeature) RefreshDemoLocalizedData() {
	*f.events = append(*f.events, string(f.id)+":demo_refresh")
}
func (f *fullFeature) HasUnsavedDrafts() bool { return f.unsavedDrafts }
func (f *fullFeature) BeforeStorageRestore(_ context.Context) error {
	*f.events = append(*f.events, string(f.id)+":before_restore")
	return f.beforeRestoreErr
}
func (f *fullFeature) AfterStorageRestore(hub *storage.Hub) {
	f.restoredHub = hub
	*f.events = append(*f.events, string(f.id)+":after_restore")
}

func TestModuleMetaDisplayAndAllStandardIDs(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	m := ModuleMeta{
		ID:          ModuleSettings,
		Group:       GroupTools,
		Label:       "Fallback Label",
		LabelKey:    "t_nonexistent_test_key_xyz",
		Description: "Fallback Desc",
		DescKey:     "t_nonexistent_test_desc_xyz",
	}
	if got := m.DisplayLabel(); got != "Fallback Label" {
		t.Fatalf("DisplayLabel fallback = %q, want Fallback Label", got)
	}
	if got := m.DisplayDescription(); got != "Fallback Desc" {
		t.Fatalf("DisplayDescription fallback = %q, want Fallback Desc", got)
	}

	direct := ModuleMeta{Label: "Direct", Description: "Direct Desc"}
	if direct.DisplayLabel() != "Direct" || direct.DisplayDescription() != "Direct Desc" {
		t.Fatalf("direct meta mismatch: %+v", direct)
	}

	allIDs := []ModuleID{
		ModuleQuickstart, ModuleAgents, ModuleAccounts, ModuleSessions,
		ModuleMCP, ModuleRules, ModuleGateway, ModuleHistory,
		ModuleSupported, ModuleCommands, ModuleEnv, ModuleNetwork,
		ModuleWinTweak, ModuleDisk, ModuleHeatmap, ModuleSettings,
		ModuleTerminal, ModuleSSH, ModuleChat, ModuleSFTP,
		ModuleCostLedger, ModuleCodeWorkspace,
	}
	seen := map[ModuleID]bool{}
	for _, id := range allIDs {
		if id == "" || seen[id] {
			t.Fatalf("duplicate or empty ModuleID: %q", id)
		}
		seen[id] = true
	}
}

func TestFeatureRegistryOrderReplaceAndCapabilities(t *testing.T) {
	reg := NewFeatureRegistry()
	var events []string

	fAgents := &fullFeature{
		minimalFeature: minimalFeature{
			id:   ModuleAgents,
			meta: ModuleMeta{ID: ModuleAgents, Group: GroupAgents, Label: "Agents"},
		},
		events:      &events,
		overlayID:   "agents-modal",
		overlayOpen: true,
		cmds: []CommandAction{
			{ID: "agents.reload", Title: "Reload Agents", Priority: 10},
		},
		quitBlocker: &QuitBlocker{Reason: "unsaved config", HasUnsaved: true},
	}
	fHidden := &minimalFeature{
		id:   ModuleHeatmap,
		meta: ModuleMeta{ID: ModuleHeatmap, Group: GroupTools, Label: "Heatmap", Hidden: true},
	}
	fDisk := &fullFeature{
		minimalFeature: minimalFeature{
			id:   ModuleDisk,
			meta: ModuleMeta{ID: ModuleDisk, Group: GroupTools, Label: "Disk"},
		},
		events:          &events,
		overlayID:       "disk-modal",
		consumeShortcut: true,
		cmds: []CommandAction{
			{ID: "disk.scan", Title: "Scan Disk", Priority: 20},
		},
		unsavedDrafts: true,
	}

	reg.Register(fAgents)
	reg.Register(fHidden)
	reg.Register(fDisk)
	if reg.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", reg.Len())
	}

	// 验证 Replace 保持原有顺序
	fHiddenV2 := &minimalFeature{
		id:   ModuleHeatmap,
		meta: ModuleMeta{ID: ModuleHeatmap, Group: GroupTools, Label: "Heatmap V2", Hidden: true},
	}
	if !reg.Replace(fHiddenV2) {
		t.Fatalf("expected Replace on existing module to return true")
	}
	all := reg.All()
	if all[0].ID() != ModuleAgents || all[1].ID() != ModuleHeatmap || all[2].ID() != ModuleDisk {
		t.Fatalf("order broken after Replace: %v, %v, %v", all[0].ID(), all[1].ID(), all[2].ID())
	}
	if got, ok := reg.Get(ModuleHeatmap); !ok || got.Meta().Label != "Heatmap V2" {
		t.Fatalf("expected replaced feature Heatmap V2, got %+v", got)
	}

	// 验证分组与可见分组筛选
	if tools := reg.ByGroup(GroupTools); len(tools) != 2 {
		t.Fatalf("ByGroup(GroupTools) len = %d, want 2", len(tools))
	}
	if visTools := reg.VisibleByGroup(GroupTools); len(visTools) != 1 || visTools[0].ID() != ModuleDisk {
		t.Fatalf("VisibleByGroup(GroupTools) mismatch: %+v", visTools)
	}

	// 验证 InitAll
	if err := reg.InitAll(nil); err != nil {
		t.Fatalf("InitAll unexpected err: %v", err)
	}
	if fAgents.inited != 1 || fHiddenV2.inited != 1 || fDisk.inited != 1 {
		t.Fatalf("expected every feature initialized once")
	}

	// 验证 RegisterAllOverlays
	stack := &OverlayStack{}
	reg.RegisterAllOverlays(stack)
	if stack.Len() != 2 || !stack.HasBlockingModal() || stack.TopOpenID() != "agents-modal" {
		t.Fatalf("overlay registration failed: len=%d modal=%v top=%q", stack.Len(), stack.HasBlockingModal(), stack.TopOpenID())
	}
	if !stack.HandleEscape() || fAgents.overlayOpen {
		t.Fatalf("expected HandleEscape to close agents-modal")
	}

	// 验证 DispatchTick
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	reg.DispatchTick(now, 7)
	if fAgents.tickCount != 7 || fDisk.tickCount != 7 || !fDisk.lastTick.Equal(now) {
		t.Fatalf("DispatchTick did not reach all BackgroundTickers")
	}

	// 验证 CollectCommands / DispatchShortcut / DemoLoader / ExternalNavProvider
	cmds := reg.CollectCommands()
	if len(cmds) != 2 || cmds[0].ID != "agents.reload" || cmds[1].ID != "disk.scan" {
		t.Fatalf("CollectCommands mismatch: %+v", cmds)
	}
	if !reg.DispatchShortcut(nil) {
		t.Fatalf("expected DispatchShortcut to return true")
	}
	if !reg.HasUnsavedDrafts() {
		t.Fatalf("expected HasUnsavedDrafts=true")
	}
	reg.LoadAllDemoData()
	reg.RefreshAllDemoLocalizedData()

	// 验证 DispatchNavigate (leave -> enter -> payload)
	reg.DispatchNavigate(ModuleAgents, ModuleDisk, "C:\\")
	if fDisk.lastPayload != "C:\\" {
		t.Fatalf("expected RouteReceiver payload C:\\, got %v", fDisk.lastPayload)
	}

	// 验证 CollectQuitBlockers 自动填充缺失的 ModuleID
	blockers := reg.CollectQuitBlockers(true)
	if len(blockers) != 1 || blockers[0].ModuleID != ModuleAgents || !blockers[0].HasUnsaved {
		t.Fatalf("CollectQuitBlockers mismatch: %+v", blockers)
	}

	// 验证 ShutdownAll 按逆序（LIFO）关停
	events = nil
	if err := reg.ShutdownAll(context.Background()); err != nil {
		t.Fatalf("ShutdownAll unexpected err: %v", err)
	}
	if len(events) != 2 || events[0] != "disk:shutdown" || events[1] != "agents:shutdown" {
		t.Fatalf("expected LIFO shutdown order [disk:shutdown, agents:shutdown], got %v", events)
	}

	// 验证 BeforeStorageRestoreAll (LIFO) 与 AfterStorageRestoreAll (FIFO)
	events = nil
	fakeHub := &storage.Hub{}
	if err := reg.BeforeStorageRestoreAll(context.Background()); err != nil {
		t.Fatalf("BeforeStorageRestoreAll unexpected err: %v", err)
	}
	reg.AfterStorageRestoreAll(fakeHub)
	wantRestore := []string{"disk:before_restore", "agents:before_restore", "agents:after_restore", "disk:after_restore"}
	if len(events) != len(wantRestore) {
		t.Fatalf("storage restore lifecycle events = %v, want %v", events, wantRestore)
	}
	for i := range wantRestore {
		if events[i] != wantRestore[i] {
			t.Fatalf("storage restore event[%d] = %q, want %q (all=%v)", i, events[i], wantRestore[i], events)
		}
	}
	if fAgents.restoredHub != fakeHub || fDisk.restoredHub != fakeHub {
		t.Fatalf("expected AfterStorageRestore to receive fakeHub on all hook features")
	}

	// 验证 Unregister
	if !reg.Unregister(ModuleHeatmap) || reg.Len() != 2 {
		t.Fatalf("Unregister failed: len=%d", reg.Len())
	}
}

func TestFeatureRegistryInitAndShutdownErrors(t *testing.T) {
	reg := NewFeatureRegistry()
	errInit := errors.New("boom init")
	errShut := errors.New("boom shutdown")
	errRestore := errors.New("boom restore")
	var ev []string

	reg.Register(&fullFeature{
		minimalFeature:   minimalFeature{id: ModuleGateway, initErr: errInit},
		events:           &ev,
		shutdownErr:      errShut,
		beforeRestoreErr: errRestore,
	})
	if err := reg.InitAll(nil); !errors.Is(err, errInit) {
		t.Fatalf("expected InitAll to wrap errInit, got %v", err)
	}
	if err := reg.ShutdownAll(context.Background()); !errors.Is(err, errShut) {
		t.Fatalf("expected ShutdownAll to wrap errShut, got %v", err)
	}
	if err := reg.BeforeStorageRestoreAll(context.Background()); !errors.Is(err, errRestore) {
		t.Fatalf("expected BeforeStorageRestoreAll to wrap errRestore, got %v", err)
	}
}

func TestSaveCoordinatorWithSerialSaveQueue(t *testing.T) {
	coord := NewSaveCoordinator()

	var failMode atomic.Bool
	var saved []string
	makeQueue := func() *uistore.SerialSaveQueue[string] {
		return uistore.NewSerialSaveQueue(func(snap string) error {
			if failMode.Load() {
				return errors.New("disk full")
			}
			saved = append(saved, snap)
			return nil
		}, nil)
	}

	cfgPart := NewSerialSaveParticipant(nil, makeQueue)
	var customReopened bool
	customPart := FuncSaveParticipant{
		FlushFn:  func() error { return nil },
		ReopenFn: func() { customReopened = true },
	}

	coord.Register("config", cfgPart)
	coord.Register("workspace", customPart)

	if coord.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", coord.Len())
	}
	if names := coord.Names(); len(names) != 2 || names[0] != "config" || names[1] != "workspace" {
		t.Fatalf("Names() = %v", names)
	}

	// 1. 防抖提交后 FlushAll 立即冲刷成功
	cfgPart.Queue().Enqueue("v1", 10*time.Second)
	if err := coord.FlushAll(); err != nil {
		t.Fatalf("FlushAll failed: %v", err)
	}
	if len(saved) != 1 || saved[0] != "v1" {
		t.Fatalf("expected saved=[v1], got %v", saved)
	}

	// 2. 落盘失败后 RetryAll 始终重提最新快照直至成功
	failMode.Store(true)
	cfgPart.Queue().Enqueue("v2", 0)
	if err := coord.FlushAll(); err == nil {
		t.Fatalf("expected FlushAll error while failMode=true")
	}
	failMode.Store(false)
	if err := coord.RetryAll(); err != nil {
		t.Fatalf("RetryAll should succeed after disk recovered, got %v", err)
	}
	if len(saved) != 2 || saved[1] != "v2" {
		t.Fatalf("expected saved=[v1, v2], got %v", saved)
	}

	// 3. DiscardAll 关闭队列，随后 ReopenAll 重建可用队列支持后续保存
	coord.DiscardAll()
	if seq := cfgPart.Queue().Enqueue("dropped", 0); seq != 0 {
		t.Fatalf("expected discarded queue to reject Enqueue, got seq=%d", seq)
	}
	coord.ReopenAll()
	if !customReopened {
		t.Fatalf("expected custom participant Reopen called")
	}
	cfgPart.Queue().Enqueue("v3", 0)
	if err := coord.Flush("config"); err != nil {
		t.Fatalf("Flush after ReopenAll failed: %v", err)
	}
	if len(saved) != 3 || saved[2] != "v3" {
		t.Fatalf("expected saved=[v1, v2, v3], got %v", saved)
	}

	if !coord.Unregister("workspace") || coord.Len() != 1 {
		t.Fatalf("Unregister failed: len=%d", coord.Len())
	}
}

func TestServiceStoreTypedRegistration(t *testing.T) {
	type samplePort interface{ Ping() string }
	type impl struct{ v string }
	type implWrapper struct{ impl }
	_ = implWrapper{}

	store := NewServiceStore()
	if _, ok := LookupService[string](store); ok {
		t.Fatal("expected empty store lookup miss")
	}
	RegisterService[string](store, "hello")
	got, ok := LookupService[string](store)
	if !ok || got != "hello" {
		t.Fatalf("LookupService[string] = (%q, %v), want (hello, true)", got, ok)
	}
	var _ samplePort
}

func TestHostLayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read host dir: %v", err)
	}
	fset := token.NewFileSet()
	forbiddenPrefixes := []string{
		"agent_deck/internal/drivers/",
		"agent_deck/internal/modules/",
		"agent_deck/internal/workbench",
		"agent_deck/internal/shell",
	}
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
			for _, bad := range forbiddenPrefixes {
				if strings.HasPrefix(pathVal, bad) {
					t.Errorf("%s imports forbidden package %q", name, pathVal)
				}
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
