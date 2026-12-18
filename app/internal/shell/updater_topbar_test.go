package shell

import (
	"os"
	"strings"
	"testing"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type stubAppUpdater struct {
	rev           uint64
	snap          host.AppUpdateSnapshot
	openModalHits int
	checkHits     int
	restartHits   int
	downloadHits  int
}

func (s *stubAppUpdater) Snapshot() host.AppUpdateSnapshot { return s.snap }
func (s *stubAppUpdater) Revision() uint64                 { return s.rev }
func (s *stubAppUpdater) CheckNow(bool)                    { s.checkHits++ }
func (s *stubAppUpdater) StartDownload()                   { s.downloadHits++ }
func (s *stubAppUpdater) CancelDownload()                  {}
func (s *stubAppUpdater) ApplyAndRestart()                 { s.restartHits++ }
func (s *stubAppUpdater) IgnoreVersion(string)             {}
func (s *stubAppUpdater) OpenUpdateModal()                 { s.openModalHits++ }
func (s *stubAppUpdater) CloseUpdateModal()                {}

func TestTopBarUpdatePillAndVersionBadgesAcrossModes(t *testing.T) {
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	fWorkspace := &fakeFeature{id: host.ModuleCodeWorkspace, meta: host.ModuleMeta{Group: host.GroupTools, Label: "Workspace"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents, fWorkspace)
	defer func() { _ = a.Shutdown() }()

	upd := &stubAppUpdater{
		rev: 1,
		snap: host.AppUpdateSnapshot{
			Phase:          host.AppUpdateIdle,
			CurrentVersion: "v5",
		},
	}
	host.RegisterService[host.AppUpdaterPort](a.Services(), upd)

	tt := ui.NewTester(a.View, 1280, 800)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. Idle 状态下顶栏不显示冗余更新胶囊（极简低噪）
	readyLabel := i18n.Tf("t_settings_updater_topbar_ready", i18n.Args{"version": "6"})
	if _, ok := tt.Find(readyLabel); ok {
		t.Fatal("did not expect top-bar update pill in Idle state")
	}

	// 2. 点击侧边栏版本号标签，直达更新弹窗
	verTip := i18n.T("t_settings_updater_check_now")
	verRect, ok := tt.Find(verTip)
	if !ok {
		t.Fatalf("expected clickable sidebar version button with label %q", verTip)
	}
	tt.ClickAt(verRect.Center())
	tt.Frame()
	if upd.openModalHits != 1 {
		t.Fatalf("expected clicking sidebar version tag to open update modal, hits=%d", upd.openModalHits)
	}

	// 3. 状态切换至 Downloading：通过事件总线通知外壳刷新顶栏胶囊
	upd.rev++
	upd.snap = host.AppUpdateSnapshot{
		Phase:          host.AppUpdateDownloading,
		CurrentVersion: "v5",
		LatestVersion:  "6",
		Percent:        42,
	}
	uistore.Publish(a.Events(), host.AppUpdateStateChangedEvent{
		Phase:         host.AppUpdateDownloading,
		LatestVersion: "6",
		Percent:       42,
	})
	tt.Frame()

	dlLabel := i18n.Tf("t_settings_updater_topbar_downloading", i18n.Args{"version": "6", "pct": 42})
	if _, ok := tt.Find(dlLabel); !ok {
		t.Fatalf("expected downloading top-bar pill %q to be visible", dlLabel)
	}

	// 4. 状态切换至 Ready：顶栏胶囊高亮显示并可点击打开更新弹窗
	upd.rev++
	upd.snap = host.AppUpdateSnapshot{
		Phase:          host.AppUpdateReady,
		CurrentVersion: "v5",
		LatestVersion:  "6",
		Percent:        100,
	}
	uistore.Publish(a.Events(), host.AppUpdateStateChangedEvent{
		Phase:         host.AppUpdateReady,
		LatestVersion: "6",
		Percent:       100,
	})
	tt.Frame()

	pillRect, ok := tt.Find(readyLabel)
	if !ok {
		t.Fatalf("expected ready top-bar pill %q to be visible", readyLabel)
	}
	tt.ClickAt(pillRect.Center())
	tt.Frame()
	if upd.openModalHits != 2 {
		t.Fatalf("expected clicking ready top-bar pill to open update modal, hits=%d", upd.openModalHits)
	}

	// 5. 切换至代码工作台模式 + 折叠侧边栏：顶栏胶囊与顶栏版本标签依然可见可点
	a.SetSidebarMode("workspace")
	a.ToggleSidebar()
	tt.Frame()

	if _, ok := tt.Find(readyLabel); !ok {
		t.Fatalf("expected ready top-bar pill %q visible in workspace mode", readyLabel)
	}
	topVerRect, ok := tt.Find(verTip)
	if !ok {
		t.Fatalf("expected collapsed top-bar version button %q visible", verTip)
	}
	tt.ClickAt(topVerRect.Center())
	tt.Frame()
	if upd.openModalHits != 3 {
		t.Fatalf("expected clicking collapsed top-bar version button to open update modal, hits=%d", upd.openModalHits)
	}

	// 6. 零未追踪信号读回归守卫
	for _, msg := range tt.Untracked() {
		if strings.Contains(msg, "shell/layout.go") {
			t.Fatalf("unexpected untracked signal read in shell/layout.go: %s", msg)
		}
	}
}

func TestRestartForUpdateSurvivesPreventDefaultAndCancelsOnUserKeepOpen(t *testing.T) {
	t.Cleanup(updater.ClearScheduledRelaunch)
	fAgents := &fakeFeature{id: host.ModuleAgents, meta: host.ModuleMeta{Group: host.GroupAgents, Label: "Agents"}}
	a := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	defer func() { _ = a.Shutdown() }()

	quitCalls := 0
	a.quitRequestFn = func() { quitCalls++ }

	// 1. 模拟「立即重启更新」完整真实 MyGo 序列：
	//    ScheduleRelaunch -> RequestQuitForRelaunch -> HandleBeforeQuit(PreventDefault) -> OnQuitCanceled(MarkQuitting(false))
	updater.ScheduleRelaunchWithWatchdog(`C:\app\agent_deck.exe`, `C:\app`, `C:\data`, "5", "6", nil)
	a.RequestQuitForRelaunch()
	if quitCalls != 1 || !a.forceQuitForRelaunch {
		t.Fatalf("expected initial quit request with forceQuitForRelaunch=true, calls=%d", quitCalls)
	}

	ev := &mygo.QuitEvent{}
	a.HandleBeforeQuit(ev)
	// MyGo 在 HandleBeforeQuit 调用 PreventDefault() 后会立刻回调 OnQuitCanceled -> MarkQuitting(false)
	a.MarkQuitting(false)

	if !updater.HasScheduledRelaunch() {
		t.Fatal("regression #1: normal PreventDefault + OnQuitCanceled during async save cleared scheduled update relaunch!")
	}
	if !a.forceQuitForRelaunch {
		t.Fatal("expected forceQuitForRelaunch preserved during async save flush")
	}

	// 2. 若退出被阻塞弹窗拦下且用户主动点击「保持打开 / 取消」：此时才应清除待重启任务与提权交接
	hf1, err := updater.PrepareElevatedHandoff(t.TempDir())
	if err != nil || hf1 == "" {
		t.Fatalf("PrepareElevatedHandoff failed: %v", err)
	}
	a.quitModal = quitModalState{Open: true, Blockers: []host.QuitBlocker{{ModuleID: host.ModuleAgents, Reason: "unsaved"}}}
	a.cancelPendingQuit()
	if updater.HasScheduledRelaunch() || updater.HasPendingElevatedHandoff() {
		t.Fatal("expected scheduled relaunch and elevated handoff cleared when user clicks keep open")
	}
	if a.forceQuitForRelaunch {
		t.Fatal("expected forceQuitForRelaunch cleared on user cancel")
	}

	// 3. 回归 #14：按 Escape 取消退出弹窗同样必须清除重启任务、提权交接与 forceQuitForRelaunch
	updater.ScheduleRelaunchWithWatchdog(`C:\app\agent_deck.exe`, `C:\app`, `C:\data`, "5", "6", nil)
	_, _ = updater.PrepareElevatedHandoff(t.TempDir())
	a.forceQuitForRelaunch = true
	a.quitModal = quitModalState{Open: true, Busy: false, Blockers: []host.QuitBlocker{{ModuleID: host.ModuleAgents, Reason: "unsaved"}}}
	if !a.Overlays().HandleEscape() {
		t.Fatal("expected Escape to dismiss quit modal")
	}
	if updater.HasScheduledRelaunch() || updater.HasPendingElevatedHandoff() || a.forceQuitForRelaunch {
		t.Fatal("regression #14: pressing Escape on quit modal left scheduled update relaunch or forceQuitForRelaunch active!")
	}

	// 4. 回归 #9：若更新助手已过期退出（.helper 写 expired），确认退出前 approveQuitIfHandoffAlive 必须拦截盲目关闭并清空失效交接
	hfExp, err := updater.PrepareElevatedHandoff(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hfExp+".helper", []byte(`{"helperPid":99999999,"state":"expired","at":"2026-12-11T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a.forceQuitForRelaunch = true
	if a.approveQuitIfHandoffAlive() {
		t.Fatal("regression #9: expected approveQuitIfHandoffAlive to block blind quit when update helper expired")
	}
	if updater.HasPendingElevatedHandoff() || a.forceQuitForRelaunch {
		t.Fatal("regression #9: expired handoff must be cleared when blocking quit")
	}
	if !a.quitModal.Open || a.quitModal.Error == "" {
		t.Fatalf("regression #9: expected quit modal open with error notice after helper expiration, got %+v", a.quitModal)
	}

	// 5. 回归 #6：助手失效拦截「放弃保存并退出 (discardAndQuit)」后，保存队列必须保持开启，后续配置保存 Enqueue 返回 seq > 0！
	a2 := New(Options{Demo: true, DisableDesktop: true, DisableTrayAndHotKey: true, LanguageOverride: "en"}, fAgents)
	defer func() { _ = a2.Shutdown() }()
	a2.quitRequestFn = func() {}
	hfExp2, err := updater.PrepareElevatedHandoff(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hfExp2+".helper", []byte(`{"helperPid":99999999,"state":"expired","at":"2026-12-11T00:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a2.forceQuitForRelaunch = true
	a2.quitModal = quitModalState{Open: true, Blockers: []host.QuitBlocker{{ModuleID: host.ModuleAgents, Reason: "unsaved"}}}
	a2.discardAndQuit()
	if a2.quitApproved || a2.forceQuitForRelaunch || updater.HasPendingElevatedHandoff() {
		t.Fatalf("regression #6: discardAndQuit must abort when update helper expired, quitApproved=%v force=%v", a2.quitApproved, a2.forceQuitForRelaunch)
	}
	if seq := a2.cfgSavePart.Queue().Enqueue(a2.cfg.Clone(), 0); seq == 0 {
		t.Fatal("regression #6: cfgSavePart queue was permanently closed after discardAndQuit blocked on expired update helper!")
	}
	// 同时验证即使 DiscardAll 已执行后被拦截，ReopenAll 也能完整恢复保存队列
	a2.saveCoord.DiscardAll()
	a2.saveCoord.ReopenAll()
	if seq := a2.cfgSavePart.Queue().Enqueue(a2.cfg.Clone(), 0); seq == 0 {
		t.Fatal("regression #6: ReopenAll failed to reopen cfgSavePart queue for subsequent saves")
	}
}
