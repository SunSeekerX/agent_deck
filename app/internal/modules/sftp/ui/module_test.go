package ui

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	sftpfs "agent_deck/internal/modules/sftp"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubEditorPort struct {
	mu           sync.Mutex
	openFileReqs []host.EditorOpenRequest
	openErr      error
}

func (e *stubEditorPort) OpenFile(req host.EditorOpenRequest) error {
	e.mu.Lock()
	e.openFileReqs = append(e.openFileReqs, req)
	err := e.openErr
	e.mu.Unlock()
	return err
}

func (e *stubEditorPort) OpenAgentConfig(_ string, _ int) error { return nil }

func (e *stubEditorPort) requests() []host.EditorOpenRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]host.EditorOpenRequest, len(e.openFileReqs))
	copy(out, e.openFileReqs)
	return out
}

type stubSSHWorkspacePort struct {
	mu             sync.Mutex
	pool           *sshcore.Pool
	store          *sshcore.Store
	openedHostTerm []string
	openedSFTP     [][2]string
	openTermErr    error
}

func (s *stubSSHWorkspacePort) Pool() *sshcore.Pool   { return s.pool }
func (s *stubSSHWorkspacePort) Store() *sshcore.Store { return s.store }
func (s *stubSSHWorkspacePort) OpenHostTerminal(hostID string) error {
	s.mu.Lock()
	s.openedHostTerm = append(s.openedHostTerm, hostID)
	err := s.openTermErr
	s.mu.Unlock()
	return err
}
func (s *stubSSHWorkspacePort) OpenRemoteFileInSFTP(hostID, remotePath string) {
	s.mu.Lock()
	s.openedSFTP = append(s.openedSFTP, [2]string{hostID, remotePath})
	s.mu.Unlock()
}
func (s *stubSSHWorkspacePort) HasFocusedTerminal() bool { return false }

func (s *stubSSHWorkspacePort) termHosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.openedHostTerm))
	copy(out, s.openedHostTerm)
	return out
}

type stubCodeWorkspacePort struct {
	mu      sync.Mutex
	mounted []string
}

func (c *stubCodeWorkspacePort) IsWorkspaceMode() bool             { return true }
func (c *stubCodeWorkspacePort) JumpToLocation(_ string, _, _ int) {}
func (c *stubCodeWorkspacePort) HandleDroppedPaths(_ []string)     {}
func (c *stubCodeWorkspacePort) OpenQuickOpen()                    {}
func (c *stubCodeWorkspacePort) RenderSidebar(_ uikit.Palette)     {}
func (c *stubCodeWorkspacePort) SidebarWidth() float32             { return 260 }
func (c *stubCodeWorkspacePort) SetSidebarWidth(_ float32)         {}
func (c *stubCodeWorkspacePort) IsTerminalOnlyLayout() bool        { return false }
func (c *stubCodeWorkspacePort) SetProjectTerminalMode(bool)       {}
func (c *stubCodeWorkspacePort) AddWorkspaceFolder(dir string) {
	c.mu.Lock()
	c.mounted = append(c.mounted, dir)
	c.mu.Unlock()
}
func (c *stubCodeWorkspacePort) FocusTerminalSession(string) bool { return false }

type stubSFTPHost struct {
	mu          sync.Mutex
	uiMu        sync.Mutex
	cfg         appcfg.Config
	dataDir     string
	demo        bool
	activeMod   host.ModuleID
	sidebarMode string
	overlays    *host.OverlayStack
	events      *uistore.EventBus
	services    *host.ServiceStore
	saveCoord   *host.SaveCoordinator
	editor      *stubEditorPort
	toasts      []host.ToastSpec
	confirms    []host.ConfirmSpec
	copiedTexts []string
}

func newStubSFTPHost(dataDir string, demo bool) *stubSFTPHost {
	return &stubSFTPHost{
		cfg:       appcfg.DefaultConfig(),
		dataDir:   dataDir,
		demo:      demo,
		activeMod: host.ModuleSFTP,
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
		editor:    &stubEditorPort{},
	}
}

func (h *stubSFTPHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubSFTPHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeMod = id
	h.mu.Unlock()
}
func (h *stubSFTPHost) SetSidebarMode(mode string) {
	h.mu.Lock()
	h.sidebarMode = mode
	h.mu.Unlock()
}
func (h *stubSFTPHost) Confirm(spec host.ConfirmSpec) {
	h.mu.Lock()
	h.confirms = append(h.confirms, spec)
	h.mu.Unlock()
}
func (h *stubSFTPHost) OpenFileLock(host.FileLockSpec) {}
func (h *stubSFTPHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubSFTPHost) Notify(host.NotificationSpec)                  {}
func (h *stubSFTPHost) TrackFeature(_, _, _ string, _ map[string]any) {}
func (h *stubSFTPHost) UpdateUI(fn func()) {
	if fn == nil {
		return
	}
	h.uiMu.Lock()
	defer h.uiMu.Unlock()
	fn()
}
func (h *stubSFTPHost) Config() appcfg.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}
func (h *stubSFTPHost) UpdateConfig(fn func(*appcfg.Config)) {
	h.mu.Lock()
	if fn != nil {
		fn(&h.cfg)
	}
	h.mu.Unlock()
}
func (h *stubSFTPHost) SaveConfigAsync()                  {}
func (h *stubSFTPHost) Layout() appcfg.DataLayout         { return appcfg.DataLayout{} }
func (h *stubSFTPHost) DataDir() string                   { return h.dataDir }
func (h *stubSFTPHost) SnapDir() string                   { return "" }
func (h *stubSFTPHost) ConfigPath() string                { return "" }
func (h *stubSFTPHost) Hub() *storage.Hub                 { return nil }
func (h *stubSFTPHost) Writable() bool                    { return true }
func (h *stubSFTPHost) IsDemo() bool                      { return h.demo }
func (h *stubSFTPHost) IsDev() bool                       { return false }
func (h *stubSFTPHost) DisableDesktop() bool              { return true }
func (h *stubSFTPHost) IsRTL() bool                       { return false }
func (h *stubSFTPHost) IsCJK() bool                       { return i18n.IsCJK(i18n.Active()) }
func (h *stubSFTPHost) EffectiveLocale() string           { return i18n.Active() }
func (h *stubSFTPHost) StartedAt() time.Time              { return time.Now() }
func (h *stubSFTPHost) Query() string                     { return "" }
func (h *stubSFTPHost) SetQuery(string)                   {}
func (h *stubSFTPHost) Window() *mygo.Window              { return nil }
func (h *stubSFTPHost) Overlays() *host.OverlayStack      { return h.overlays }
func (h *stubSFTPHost) Events() *uistore.EventBus         { return h.events }
func (h *stubSFTPHost) Services() *host.ServiceStore      { return h.services }
func (h *stubSFTPHost) SaveQueues() *host.SaveCoordinator { return h.saveCoord }
func (h *stubSFTPHost) Terminal() host.TerminalPort       { return nil }
func (h *stubSFTPHost) Editor() host.EditorPort           { return h.editor }
func (h *stubSFTPHost) CopyToClipboard(text string) {
	h.mu.Lock()
	h.copiedTexts = append(h.copiedTexts, text)
	h.mu.Unlock()
}
func (h *stubSFTPHost) Environments() []envscan.Environment { return nil }
func (h *stubSFTPHost) RefreshAll()                         {}
func (h *stubSFTPHost) RecordChange(appcfg.ChangeRecord)    {}
func (h *stubSFTPHost) RefreshChangeLogs()                  {}
func (h *stubSFTPHost) ShowAndFocus()                       {}
func (h *stubSFTPHost) RequestQuitForRelaunch()             {}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting: %s", msg)
}

func newDemoSFTPTester(t *testing.T, dark bool, w, h int) (*Module, *stubSFTPHost, *ui.Tester) {
	t.Helper()
	stHost := newStubSFTPHost(t.TempDir(), true)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	mod.RegisterOverlays(stHost.Overlays())
	t.Cleanup(func() { _ = mod.Shutdown(context.Background()) })

	pal := uikit.PaletteFor(dark)
	theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	alive := ui.NewSignal(true)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(theme)

		ui.Show(alive, func() {
			ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.Canvas)).Children(func() {
				mod.Render(pal)
			})
			stHost.Overlays().RenderAll(pal)
		})
	}, float32(w), float32(h), ui.TesterOptions{Dark: dark})
	t.Cleanup(func() {
		alive.Set(false)
		tt.Frame()
	})
	tt.Frame()
	return mod, stHost, tt
}

func TestSFTPModuleFeatureOverlaysDemoAndHeadlessLightDark(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	for _, dark := range []bool{false, true} {
		modeName := "light"
		if dark {
			modeName = "dark"
		}
		t.Run(modeName, func(t *testing.T) {
			mod, stHost, tt := newDemoSFTPTester(t, dark, 1320, 840)

			if mod.ID() != host.ModuleSFTP {
				t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleSFTP)
			}
			meta := mod.Meta()
			if meta.ID != host.ModuleSFTP || meta.Group != host.GroupConnect || meta.Icon == nil {
				t.Fatalf("unexpected Meta(): %+v", meta)
			}
			if stHost.Overlays().Len() != 3 {
				t.Fatalf("expected 3 overlays registered, got %d", stHost.Overlays().Len())
			}
			if len(mod.Commands()) < 5 {
				t.Fatalf("expected >= 5 commands, got %d", len(mod.Commands()))
			}
			if !tt.HasText(i18n.T("t_nav_module_sftp")) || !tt.HasText("prod-gpu-01") {
				t.Fatal("expected SFTP topbar and demo remote host rendered")
			}
			if !tt.HasText("docker-compose.yml") || !tt.HasText("deploy.sh") {
				t.Fatal("expected demo local and remote entries rendered")
			}

			// Toggle bookmarks bar and remote search panel
			mod.dual.BookmarksOpen = "left"
			mod.modalRev.Bump()
			mod.dual.Right.SearchOpen = true
			mod.dual.Right.SearchQuery = "vllm"
			mod.dual.Right.SearchContent = true
			mod.runDualRemoteSearchAsync(&mod.dual.Right)
			tt.Frame()
			if !tt.HasText(i18n.T("t_sftp_bookmarks_title")) {
				t.Fatal("expected bookmarks bar rendered")
			}
			if len(mod.dual.Right.SearchHits) == 0 {
				t.Fatal("expected demo remote grep search hits for vllm")
			}

			// Open external edit watcher + render sessions bar + conflict modal
			mod.OpenRemoteFileExternalEditor("ssh-gpu-01", "/home/deploy/deploy.sh", "code --wait")
			tt.Frame()
			if len(mod.dual.ExtEditSessions) != 1 {
				t.Fatalf("expected 1 demo external edit session, got %d", len(mod.dual.ExtEditSessions))
			}

			// Overlay 1: dual action modal (chmod) + Escape handling
			mod.openDualModal(&mod.dual.Right, "chmod", []string{"/home/deploy/deploy.sh"}, "755")
			tt.Frame()
			if !stHost.Overlays().HasBlockingModal() || !tt.HasText(i18n.T("t_sftp_btn_chmod")) {
				t.Fatal("expected chmod modal rendered via OverlayStack")
			}
			if !stHost.Overlays().HandleEscape() || mod.dual.Modal.Open {
				t.Fatal("expected OverlayStack.HandleEscape to close dual action modal")
			}

			// Overlay 2: remote mtime conflict modal
			forceCalled := false
			mod.OpenRemoteSaveConflictModal("ssh-gpu-01", "prod-gpu-01", "/home/deploy/deploy.sh",
				time.Now().Add(-time.Minute), time.Now(), false, func(_ bool) { forceCalled = true })
			tt.Frame()
			if !stHost.Overlays().HasBlockingModal() || !tt.HasText(i18n.T("t_sftp_conflict_modal_title")) {
				t.Fatal("expected remote save conflict modal rendered via OverlayStack")
			}
			stHost.Overlays().HandleEscape()
			if mod.dual.RemoteConflictModal.Open || forceCalled {
				t.Fatal("expected remote save conflict modal closed on Escape without invoking force")
			}

			// Overlay 3: external edit conflict modal
			mod.dual.ExtEditConflictModal = extEditConflictModalState{
				Open: true,
				Conflict: sftpfs.ExternalEditConflict{
					SessionID:     mod.dual.ExtEditSessions[0].ID,
					RemotePath:    "/home/deploy/deploy.sh",
					ExpectedMtime: time.Now().Add(-2 * time.Minute),
					ActualMtime:   time.Now(),
				},
			}
			uikit.BumpUI()
			tt.Frame()
			if !stHost.Overlays().HasBlockingModal() || !tt.HasText(i18n.T("t_ssh_extedit_conflict_title")) {
				t.Fatal("expected external edit conflict modal rendered via OverlayStack")
			}
			stHost.Overlays().HandleEscape()
			if mod.dual.ExtEditConflictModal.Open {
				t.Fatal("expected external edit conflict modal closed on Escape")
			}

			// Demo transfer and swap panes
			mod.transferDualPaneSelection(&mod.dual.Left, &mod.dual.Right, []sftpfs.Entry{mod.dual.Left.Entries[0]})
			mod.swapDualPanes()
			tt.Frame()
			if mod.dual.Left.SourceType != "ssh" || mod.dual.Right.SourceType != "local" {
				t.Fatalf("swapDualPanes did not swap sources: left=%s right=%s", mod.dual.Left.SourceType, mod.dual.Right.SourceType)
			}

			// Locale refresh hook
			i18n.SetActive("zh-Hans")
			mod.RefreshDemoLocalizedData()
			tt.Frame()
			i18n.SetActive("en")

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("untracked signal reads (%s): %v", modeName, u)
			}
			if ow := tt.OwnedWrites(); len(ow) > 0 {
				t.Fatalf("owned writes (%s): %v", modeName, ow)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Fatalf("static effects (%s): %v", modeName, se)
			}
		})
	}
}

func TestSFTPModuleSSHWorkspacePortRouteAndEditorIntegration(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore(:memory:) failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	savedHost, err := store.SaveHost(sshcore.HostProfile{
		ID:       "ssh-prod-1",
		Name:     "prod-cluster-1",
		Protocol: sshcore.ProtocolSSH,
		Host:     "192.0.2.10",
		Port:     22,
		User:     "ops",
	})
	if err != nil {
		t.Fatalf("SaveHost failed: %v", err)
	}

	pool := sshcore.NewPool(store)
	defer pool.CloseAll()

	sshWS := &stubSSHWorkspacePort{pool: pool, store: store}
	cwPort := &stubCodeWorkspacePort{}

	stHost := newStubSFTPHost(t.TempDir(), false)
	host.ProvideService[sshcore.WorkspacePort](stHost, sshWS)
	host.ProvideService[host.CodeWorkspacePort](stHost, cwPort)

	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Verify WorkspacePort.Store() hosts discovered without direct workbench coupling
	hosts := mod.sshHosts()
	if len(hosts) != 1 || hosts[0].ID != savedHost.ID || hosts[0].Name != "prod-cluster-1" {
		t.Fatalf("expected 1 host from WorkspacePort.Store(), got %+v", hosts)
	}
	if mod.dual.Right.SourceType != "ssh" || mod.dual.Right.HostID != savedHost.ID {
		t.Fatalf("expected right pane defaulted to first SSH host %q, got type=%s id=%s",
			savedHost.ID, mod.dual.Right.SourceType, mod.dual.Right.HostID)
	}
	if mod.isDualSSHHostConnected(savedHost.ID) {
		t.Fatal("expected disconnected host when Pool has no active lease")
	}

	// Verify WorkspacePort.OpenHostTerminal integration
	mod.openHostTerminal(savedHost.ID)
	termHosts := sshWS.termHosts()
	if len(termHosts) != 1 || termHosts[0] != savedHost.ID {
		t.Fatalf("expected OpenHostTerminal(%q), got %v", savedHost.ID, termHosts)
	}

	// Verify EditorPort.OpenFile for both remote and local entries
	mod.openDualEntryInEditor(&sftpDualPaneState{SourceType: "ssh", HostID: savedHost.ID}, sftpfs.Entry{
		Name: "app.yaml",
		Path: "/etc/app/app.yaml",
	})
	localSample := filepath.Join(t.TempDir(), "notes.md")
	mod.openDualEntryInEditor(&sftpDualPaneState{SourceType: "local"}, sftpfs.Entry{
		Name: "notes.md",
		Path: localSample,
	})
	reqs := stHost.editor.requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 Editor().OpenFile calls, got %d", len(reqs))
	}
	if reqs[0].RemoteHost != savedHost.ID || reqs[0].RemotePath != "/etc/app/app.yaml" {
		t.Fatalf("unexpected remote EditorOpenRequest: %+v", reqs[0])
	}
	if reqs[1].Path != localSample || stHost.sidebarMode != "workspace" {
		t.Fatalf("unexpected local EditorOpenRequest=%+v sidebarMode=%q", reqs[1], stHost.sidebarMode)
	}

	// Verify RouteReceiver for ssh:// URI, structured RoutePayload, map payload, and local path
	mod.OnNavigate("ssh://ssh-prod-1/var/log")
	if mod.dual.Right.SourceType != "ssh" || mod.dual.Right.HostID != "ssh-prod-1" || mod.dual.Right.Path != "/var/log" {
		t.Fatalf("ssh:// OnNavigate mismatch: %+v", mod.dual.Right)
	}

	localNavDir := t.TempDir()
	mod.OnNavigate(RoutePayload{Side: "left", SourceType: "local", Path: localNavDir})
	waitUntil(t, 2*time.Second, func() bool {
		return !mod.dual.Left.Loading && equalPath(mod.dual.Left.Path, localNavDir)
	}, "left pane navigated to localNavDir")

	mod.OnNavigate(map[string]any{"side": "right", "hostId": "ssh-prod-1", "remotePath": "/opt/app"})
	if mod.dual.Right.HostID != "ssh-prod-1" || mod.dual.Right.Path != "/opt/app" {
		t.Fatalf("map OnNavigate mismatch: %+v", mod.dual.Right)
	}

	// Verify mount local pane calls CodeWorkspacePort optional folder mounter
	mod.mountDualPaneToWorkbench(&sftpDualPaneState{SourceType: "local", Path: localNavDir})
	cwPort.mu.Lock()
	mounted := append([]string(nil), cwPort.mounted...)
	cwPort.mu.Unlock()
	if len(mounted) != 1 || mounted[0] != localNavDir {
		t.Fatalf("expected local pane mounted to CodeWorkspace, got %v", mounted)
	}
}

func TestSFTPModuleLocalDualListingCrudAndBookmarkPersistence(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	dataDir := t.TempDir()
	leftDir := t.TempDir()
	rightDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(leftDir, "alpha.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftDir, "beta.log"), []byte("longer content here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftDir, ".secret"), []byte("dotfile"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(leftDir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	stHost := newStubSFTPHost(dataDir, false)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// Load both local panes
	mod.dual.Left.SourceType = "local"
	mod.dual.Right.SourceType = "local"
	mod.loadDualSFTPPaneAsync(&mod.dual.Left, leftDir)
	mod.loadDualSFTPPaneAsync(&mod.dual.Right, rightDir)
	waitUntil(t, 2*time.Second, func() bool {
		return !mod.dual.Left.Loading && len(mod.dual.Left.Entries) == 4 && !mod.dual.Right.Loading
	}, "dual local panes loaded")

	// Hidden filter off by default -> 3 visible entries (subdir first, then alpha.txt, beta.log)
	vis := filteredDualPaneEntries(&mod.dual.Left)
	if len(vis) != 3 || vis[0].Name != "subdir" || vis[1].Name != "alpha.txt" || vis[2].Name != "beta.log" {
		t.Fatalf("unexpected visible entries: %+v", vis)
	}
	mod.dual.Left.ShowHidden = true
	if len(filteredDualPaneEntries(&mod.dual.Left)) != 4 {
		t.Fatalf("expected 4 entries with ShowHidden=true")
	}
	mod.dual.Left.SortBy = "size"
	mod.dual.Left.SortDesc = true
	visDesc := filteredDualPaneEntries(&mod.dual.Left)
	if !visDesc[0].IsDir || visDesc[1].Name != "beta.log" {
		t.Fatalf("expected dirs first and beta.log largest file, got %+v", visDesc)
	}

	// Breadcrumbs & parent path
	if crumbs := dualPaneBreadcrumbs(&mod.dual.Left); len(crumbs) == 0 {
		t.Fatal("expected non-empty local breadcrumbs")
	}

	// Local mkdir & newfile via modal commit
	mod.openDualModal(&mod.dual.Left, "mkdir", nil, "created_dir")
	mod.commitDualModal()
	waitUntil(t, 2*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(leftDir, "created_dir"))
		return err == nil && !mod.dual.Modal.Open
	}, "mkdir created_dir on disk")

	mod.openDualModal(&mod.dual.Left, "newfile", nil, "fresh.txt")
	mod.commitDualModal()
	waitUntil(t, 2*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(leftDir, "fresh.txt"))
		return err == nil && !mod.dual.Modal.Open
	}, "newfile fresh.txt on disk")

	// Local-to-local copy from left pane to right pane
	mod.transferDualPaneSelection(&mod.dual.Left, &mod.dual.Right, []sftpfs.Entry{
		{Name: "alpha.txt", Path: filepath.Join(leftDir, "alpha.txt"), Size: 5},
	})
	waitUntil(t, 2*time.Second, func() bool {
		raw, err := os.ReadFile(filepath.Join(rightDir, "alpha.txt"))
		return err == nil && string(raw) == "hello"
	}, "local-to-local copy alpha.txt to rightDir")

	// Confirm delete via host.Confirm and invoke callback
	mod.confirmDeleteDualEntries(&mod.dual.Left, []sftpfs.Entry{
		{Name: "fresh.txt", Path: filepath.Join(leftDir, "fresh.txt")},
	})
	if len(stHost.confirms) != 1 || !stHost.confirms[0].Danger || stHost.confirms[0].OnConfirm == nil {
		t.Fatalf("expected Danger ConfirmSpec registered, got %+v", stHost.confirms)
	}
	stHost.confirms[0].OnConfirm()
	waitUntil(t, 2*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(leftDir, "fresh.txt"))
		return os.IsNotExist(err)
	}, "fresh.txt deleted after Confirm")

	// Bookmark persistence to <DataDir>/config/sftp_bookmarks.json
	mod.addDualBookmarkFromPane(&mod.dual.Left, "My Left Dir")
	mod.addDualBookmarkFromPane(&mod.dual.Left, "My Left Dir Updated") // dedupe same path
	if len(mod.dual.Bookmarks) != 1 || mod.dual.Bookmarks[0].Name != "My Left Dir Updated" {
		t.Fatalf("expected 1 deduped bookmark, got %+v", mod.dual.Bookmarks)
	}
	if blocker := mod.BeforeQuit(false); blocker != nil {
		t.Fatalf("BeforeQuit returned unexpected blocker: %+v", blocker)
	}

	bmPath := filepath.Join(dataDir, "config", "sftp_bookmarks.json")
	raw, err := os.ReadFile(bmPath)
	if err != nil {
		t.Fatalf("expected bookmarks file at %s: %v", bmPath, err)
	}
	var diskBMs []sftpDualBookmark
	if err := json.Unmarshal(raw, &diskBMs); err != nil {
		t.Fatalf("unmarshal bookmarks json: %v", err)
	}
	if len(diskBMs) != 1 || diskBMs[0].Name != "My Left Dir Updated" || !equalPath(diskBMs[0].Path, leftDir) {
		t.Fatalf("unexpected persisted bookmarks: %+v", diskBMs)
	}

	// Reload bookmarks in a brand new Module instance
	stHost2 := newStubSFTPHost(dataDir, false)
	mod2 := New()
	if err := mod2.Init(stHost2); err != nil {
		t.Fatalf("mod2.Init failed: %v", err)
	}
	defer func() { _ = mod2.Shutdown(context.Background()) }()
	waitUntil(t, 2*time.Second, func() bool {
		return len(mod2.dual.Bookmarks) == 1 && mod2.dual.Bookmarks[0].Name == "My Left Dir Updated"
	}, "mod2 reloaded persisted bookmarks from DataDir")

	// Delete bookmark and verify persisted deletion
	mod2.deleteDualBookmark(mod2.dual.Bookmarks[0].ID)
	if err := mod2.FlushBookmarks(); err != nil {
		t.Fatalf("FlushBookmarks failed: %v", err)
	}
	raw2, err := os.ReadFile(bmPath)
	if err != nil {
		t.Fatalf("read bookmarks after delete: %v", err)
	}
	var diskBMs2 []sftpDualBookmark
	if err := json.Unmarshal(raw2, &diskBMs2); err != nil {
		t.Fatalf("unmarshal bookmarks after delete: %v", err)
	}
	if len(diskBMs2) != 0 {
		t.Fatalf("expected 0 bookmarks after delete, got %+v", diskBMs2)
	}
}

func TestSFTPModuleLifecycleShutdownCancelsTransfersAndExtEditWatchers(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	stHost := newStubSFTPHost(t.TempDir(), true)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	mod.OnEnter()
	mod.OnLeave()

	// Seed active transfers and an active external edit session
	mod.dual.DemoTransfers = append([]sftpfs.TransferItem{
		{ID: "run-1", FileName: "big.tar.gz", State: sftpfs.StateRunning, TotalBytes: 1000, DoneBytes: 250},
		{ID: "que-2", FileName: "next.tar.gz", State: sftpfs.StateQueued, TotalBytes: 500},
	}, mod.dual.DemoTransfers...)
	mod.OpenRemoteFileExternalEditor("ssh-gpu-01", "/home/deploy/deploy.sh", "code --wait")

	meta := mod.Meta()
	if mod.activeTransferCount() != 2 || meta.Badge() != "2" || !meta.AccentDot() || !meta.Loading() {
		t.Fatalf("expected 2 active transfers reflected in Meta(), count=%d badge=%q", mod.activeTransferCount(), meta.Badge())
	}
	if len(mod.dual.ExtEditSessions) != 1 {
		t.Fatalf("expected 1 active external edit session, got %d", len(mod.dual.ExtEditSessions))
	}

	if err := mod.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if mod.activeTransferCount() != 0 {
		t.Fatalf("expected all active transfers canceled on Shutdown, still active=%d", mod.activeTransferCount())
	}
	if len(mod.dual.ExtEditSessions) != 0 || len(mod.extEditMgr.ListSessions()) != 0 {
		t.Fatalf("expected all external edit watchers stopped on Shutdown")
	}
	if mod.Meta().Badge() != "" || mod.Meta().AccentDot() {
		t.Fatal("expected Meta badge/accent cleared after Shutdown")
	}
}

func TestSFTPUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	nonTestFiles := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		nonTestFiles++
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/sftp" {
				t.Errorf("%s imports sibling module package %q", name, pathVal)
			}
			// Verify strict allowlist: stdlib, github.com/egoist/mygo*, kit/*, core/*, drivers/*, or own modules/sftp
			if strings.Contains(pathVal, ".") {
				allowed := strings.HasPrefix(pathVal, "github.com/egoist/mygo")
				if !allowed {
					t.Errorf("%s imports disallowed third-party package %q", name, pathVal)
				}
			} else if strings.HasPrefix(pathVal, "agent_deck/") {
				allowed := strings.HasPrefix(pathVal, "agent_deck/internal/kit/") ||
					strings.HasPrefix(pathVal, "agent_deck/internal/core/") ||
					strings.HasPrefix(pathVal, "agent_deck/internal/drivers/") ||
					pathVal == "agent_deck/internal/modules/sftp"
				if !allowed {
					t.Errorf("%s imports disallowed internal package %q", name, pathVal)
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
	if nonTestFiles == 0 {
		t.Fatal("expected at least one non-test .go file")
	}
}

func TestLocalCopyBlocksSelfRecursionAndHonorsCancel(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "A")
	subDir := filepath.Join(dirA, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "root.txt"), []byte("root-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "nested.txt"), []byte("nested-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Path containment checks (including similar-prefix non-subpath A_copy)
	dirACopy := filepath.Join(root, "A_copy")
	if !isSameOrSubPath(dirA, dirA) {
		t.Fatalf("expected isSameOrSubPath(A, A) == true")
	}
	if !isSameOrSubPath(dirA, subDir) {
		t.Fatalf("expected isSameOrSubPath(A, A/sub) == true")
	}
	if !isSameOrSubPath(dirA, filepath.Join(subDir, "A")) {
		t.Fatalf("expected isSameOrSubPath(A, A/sub/A) == true")
	}
	if isSameOrSubPath(dirA, dirACopy) {
		t.Fatalf("expected isSameOrSubPath(A, A_copy) == false")
	}
	if isSameOrSubPath(dirA, filepath.Join(dirACopy, "deep")) {
		t.Fatalf("expected isSameOrSubPath(A, A_copy/deep) == false")
	}

	// Optional symlink containment check when OS permits creating directory symlinks
	linkA := filepath.Join(root, "link_to_A")
	if err := os.Symlink(dirA, linkA); err == nil {
		if !isSameOrSubPath(dirA, filepath.Join(linkA, "sub", "A")) {
			t.Fatalf("expected symlink target inside A to be detected by isSameOrSubPath")
		}
	}

	// 2. Direct recursive copy A -> A/sub/A and A -> A/sub must be rejected immediately with zero recursion
	nestedTarget := filepath.Join(subDir, "A")
	if err := copyLocalPathRecursive(context.Background(), dirA, nestedTarget); err == nil {
		t.Fatal("expected error copying A into A/sub/A")
	}
	if _, err := os.Stat(nestedTarget); !os.IsNotExist(err) {
		t.Fatalf("expected no A/sub/A directory created on rejected copy, stat err=%v", err)
	}
	if err := copyLocalPathRecursive(context.Background(), dirA, subDir); err == nil {
		t.Fatal("expected error copying A into A/sub")
	}
	if err := copyLocalPathRecursive(context.Background(), dirA, dirA); err == nil {
		t.Fatal("expected error copying A into A itself")
	}

	// 3. Similar-prefix sibling A -> A_copy must succeed cleanly
	if err := copyLocalPathRecursive(context.Background(), dirA, dirACopy); err != nil {
		t.Fatalf("expected A -> A_copy copy to succeed, got: %v", err)
	}
	gotRoot, err := os.ReadFile(filepath.Join(dirACopy, "root.txt"))
	if err != nil || string(gotRoot) != "root-data" {
		t.Fatalf("copied root.txt mismatch: got=%q err=%v", string(gotRoot), err)
	}
	gotNested, err := os.ReadFile(filepath.Join(dirACopy, "sub", "nested.txt"))
	if err != nil || string(gotNested) != "nested-data" {
		t.Fatalf("copied sub/nested.txt mismatch: got=%q err=%v", string(gotNested), err)
	}

	// 4. Dual-pane UI guard rejects copying A into A/sub and shows warning toast
	stHost := newStubSFTPHost(t.TempDir(), false)
	mod := New()
	if err := mod.Init(stHost); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()
	mod.dual.Left.SourceType = "local"
	mod.dual.Left.Path = root
	mod.dual.Right.SourceType = "local"
	mod.dual.Right.Path = subDir
	mod.transferDualPaneSelection(&mod.dual.Left, &mod.dual.Right, []sftpfs.Entry{
		{Name: "A", Path: dirA, IsDir: true},
	})
	if _, err := os.Stat(nestedTarget); !os.IsNotExist(err) {
		t.Fatalf("UI local copy created recursive target A/sub/A")
	}
	stHost.mu.Lock()
	toastCount := len(stHost.toasts)
	var lastKind string
	if toastCount > 0 {
		lastKind = stHost.toasts[toastCount-1].Kind
	}
	stHost.mu.Unlock()
	if toastCount == 0 || (lastKind != "warning" && lastKind != "error") {
		t.Fatalf("expected warning/error toast on self-recursive UI copy, got count=%d kind=%q", toastCount, lastKind)
	}

	// 5. Context cancellation stops copyLocalPathRecursive immediately and leaves no .agentdeck.tmp
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledDst := filepath.Join(root, "A_canceled")
	err = copyLocalPathRecursive(cancelCtx, dirA, canceledDst)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on canceled copy, got: %v", err)
	}
	if _, statErr := os.Stat(canceledDst); !os.IsNotExist(statErr) {
		t.Fatalf("expected no destination created for pre-canceled copy, err=%v", statErr)
	}

	// Also verify copyLocalFileAtomic respects cancellation and cleans up temp file
	srcFile := filepath.Join(dirA, "root.txt")
	dstFile := filepath.Join(root, "single_canceled.txt")
	err = copyLocalFileAtomic(cancelCtx, srcFile, dstFile, 0o644)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on copyLocalFileAtomic, got: %v", err)
	}
	if _, statErr := os.Stat(dstFile + ".agentdeck.tmp"); !os.IsNotExist(statErr) {
		t.Fatalf("expected no leftover .agentdeck.tmp file on cancel")
	}
}

func TestDecodeWSLPUADisplayAndLocalBreadcrumbs(t *testing.T) {
	rawSeg := "d\uF03A\uF05Cdata\uF05Cnode_package\uF05Cnpm_cache"
	wantDisp := `d:\data\node_package\npm_cache`
	if got := uikit.DisplayFileName(rawSeg); got != wantDisp {
		t.Fatalf("DisplayFileName got %q, want %q", got, wantDisp)
	}
	if got := uikit.DisplayFileName("normal_folder"); got != "normal_folder" {
		t.Fatalf("plain name mutated: %q", got)
	}

	pane := &sftpDualPaneState{
		SourceType: "local",
		Path:       `C:\Users\ssx\` + rawSeg,
	}
	crumbs := dualPaneBreadcrumbs(pane)
	if len(crumbs) != 4 {
		t.Fatalf("expected 4 breadcrumbs, got %+v", crumbs)
	}
	last := crumbs[len(crumbs)-1]
	if last.Label != wantDisp {
		t.Fatalf("last breadcrumb Label=%q, want %q", last.Label, wantDisp)
	}
	// 底层真实 NTFS 路径必须保留原始 PUA 码位，确保点击面包屑可正常打开
	if !strings.Contains(last.Path, "\uF03A\uF05C") {
		t.Fatalf("breadcrumb Path must preserve raw NTFS PUA runes, got %q", last.Path)
	}

	// 验证 Windows 盘符根目录点击返回上级不会退化为 "C:."
	m := New()
	rootPane := &sftpDualPaneState{SourceType: "local", Path: `C:\`}
	if parent := m.dualPaneParentPath(rootPane); parent != `C:\` {
		t.Fatalf("dualPaneParentPath(C:\\) = %q, want C:\\", parent)
	}
}

func TestSFTPInteractiveReactivityFilterSelectionAndChmodModal(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	mod, _, tt := newDemoSFTPTester(t, false, 1320, 840)

	// 1. Live filtering in left pane keeps input focus and filters visible rows
	filterLbl := i18n.T("t_sftp_filter_placeholder")
	if err := tt.Focus(filterLbl); err != nil {
		t.Fatalf("focus filter input: %v", err)
	}
	tt.Type("README")
	if mod.dual.Left.Filter != "README" {
		t.Fatalf("Left.Filter = %q, want README", mod.dual.Left.Filter)
	}
	if !tt.Focused(filterLbl) {
		t.Fatal("expected filter input to keep focus while typing")
	}
	if !tt.HasText("README.md") {
		t.Fatal("expected README.md visible after filtering")
	}
	// Clear filter via state + BumpUI to verify two-way sync back to signal
	mod.dual.Left.Filter = ""
	uikit.BumpUI()
	tt.Frame()
	if !tt.HasText("docker-compose.yml") {
		t.Fatal("expected docker-compose.yml restored after clearing filter")
	}

	// 2. Clicking a file row selects it and reveals batch actions in toolbar
	if err := tt.Click("README.md"); err != nil {
		t.Fatalf("click README.md row: %v", err)
	}
	if len(mod.dual.Left.Selected) != 1 {
		t.Fatalf("expected 1 selected entry after click, got %v", mod.dual.Left.Selected)
	}
	if !tt.HasText(i18n.T("t_sftp_btn_open_editor")) {
		t.Fatal("expected batch action button rendered when file is selected")
	}

	// 3. Chmod modal preset chip updates modal.Value reactively
	mod.openDualModal(&mod.dual.Right, "chmod", []string{"/home/deploy/deploy.sh"}, "755")
	tt.Frame()
	if err := tt.Click("600"); err != nil {
		t.Fatalf("click chmod preset 600: %v", err)
	}
	if mod.dual.Modal.Value != "600" {
		t.Fatalf("Modal.Value = %q, want 600", mod.dual.Modal.Value)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}

func TestSFTPReactivityFineGrainedBudget(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")

	mod, _, tt := newDemoSFTPTester(t, false, 1320, 840)

	// Seed an active running transfer and an external edit session to exercise live streaming paths.
	mod.dual.DemoTransfers = append([]sftpfs.TransferItem{
		{
			ID:         "live-xfer-1",
			HostID:     "ssh-gpu-01",
			HostName:   "prod-gpu-01",
			Direction:  sftpfs.DirectionUpload,
			RemotePath: "/home/deploy/model.bin",
			FileName:   "model.bin",
			TotalBytes: 10000,
			DoneBytes:  2500,
			SpeedBPS:   1024 * 512,
			State:      sftpfs.StateRunning,
		},
	}, mod.dual.DemoTransfers...)
	mod.OpenRemoteFileExternalEditor("ssh-gpu-01", "/home/deploy/deploy.sh", "code --wait")
	mod.dual.QueueOpen = true
	mod.transferRev.Bump()
	tt.Frame()

	// 1. Unrelated global BumpUI must NOT rebuild any nodes in dual-pane + transfer queue.
	beforeGlobal := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	if delta := tt.Stats().Made - beforeGlobal.Made; delta != 0 {
		t.Fatalf("SFTP unrelated BumpUI rebuilt %d nodes, want 0", delta)
	}

	// 2. Live transfer progress & speed updates via transferRev must NOT rebuild any nodes (or ScrollView).
	beforeProg := tt.Stats()
	mod.dual.DemoTransfers[0].DoneBytes = 6800
	mod.dual.DemoTransfers[0].SpeedBPS = 1024 * 1280
	mod.transferRev.Bump()
	tt.Frame()
	if delta := tt.Stats().Made - beforeProg.Made; delta != 0 {
		t.Fatalf("SFTP live transfer progress rebuilt %d nodes, want 0", delta)
	}

	// 3. External edit sync counter bump via transferRev must NOT rebuild any nodes.
	beforeExt := tt.Stats()
	mod.dual.ExtEditSessions[0].SyncCount++
	mod.transferRev.Bump()
	tt.Frame()
	if delta := tt.Stats().Made - beforeExt.Made; delta != 0 {
		t.Fatalf("SFTP ext-edit sync count bump rebuilt %d nodes, want 0", delta)
	}

	// 4. Open modal, then verify unrelated global BumpUI does NOT rebuild modal or main view.
	mod.openDualModal(&mod.dual.Right, "chmod", []string{"/home/deploy/deploy.sh"}, "755")
	tt.Frame()
	beforeModalGlobal := tt.Stats()
	uikit.BumpUI()
	tt.Frame()
	if delta := tt.Stats().Made - beforeModalGlobal.Made; delta != 0 {
		t.Fatalf("SFTP modal unrelated BumpUI rebuilt %d nodes, want 0", delta)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}
