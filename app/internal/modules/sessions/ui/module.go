package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/sessions"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const sessionsConfigSection = "sessions"

type sessionsReaderConfig struct {
	ReaderViewMode string `json:"reader_view_mode"`
}

func init() {
	appcfg.RegisterSection(sessionsConfigSection, func() any {
		return sessionsReaderConfig{
			ReaderViewMode: string(sessions.ReaderViewDialogue),
		}
	})
}

// RoutePayload describes structured navigation filters or selection targets for Sessions.
type RoutePayload struct {
	SessionKey  string
	EnvFilter   string
	AgentFilter string
	ProjectDir  string
	PinnedOnly  *bool
}

// SessionAnnotation stores local pin, note, and tag metadata for a session key.
type SessionAnnotation = host.SessionAnnotation

// Module implements the standalone Session History Center vertical UI feature.
type Module struct {
	host host.HostContext

	store    *sessions.Store
	stopCh   chan struct{}
	stopOnce sync.Once

	// Session catalog, filters, and active selection
	allSessions        []sessions.SessionMeta
	sessions           []sessions.SessionMeta
	demoDetails        map[string]sessions.SessionDetail
	sessionEnvFilter   string
	sessionAgentFilter string
	projectFilter      string
	outlineExpanded    bool
	lastQuery          string

	selectedSessionKey  string
	sessionDetail       *sessions.SessionDetail
	sessionLoading      bool
	detailRunner        uistore.LatestRunner
	detailLoadedMeta    sessions.SessionMeta
	detailLoadedValid   bool
	detailLoadingMeta   sessions.SessionMeta
	detailLoadingActive bool
	detailRefreshing    bool
	loadDetailFn        func(meta sessions.SessionMeta, store *sessions.Store, cache bool) (sessions.SessionDetail, error)
	exportDirOverride   string
	scanning            bool
	showInjectedMsgs    bool
	readerViewMode      sessions.ReaderViewMode
	readerFocusMode     bool
	detailMetaExpanded  bool
	detailSearchOpen    bool

	expandedBlocks    map[string]bool
	expandedGroups    map[string]bool
	expandedGroupsRev uint64

	// In-session detail search & local annotations (pin / note / tags / batch cleanup)
	detailSearch    string
	pinnedOnly      bool
	cleanupBusy     bool
	batchExportBusy bool
	selectedKeys    uistore.SelectionSet
	noteEditingKey  string
	noteDraft       string
	tagsDraft       string
	annotFallback   *host.SessionAnnotationStore

	// Host event subscriptions, remote SSH discovery state, and incremental scan hooks
	eventUnsubsMu       sync.Mutex
	eventUnsubs         []func()
	remoteSessionsByEnv map[string][]sessions.SessionMeta
	remoteEnvs          map[string]envscan.Environment
	pendingRefresh      bool
	pendingRefreshEnvs  []envscan.Environment
	scanFn              func(envs []envscan.Environment, cached []sessions.SessionMeta) sessions.ScanReport

	// Background & manual full body indexing controls
	bodyIndexRunning           atomic.Bool
	bodyIndexRescan            atomic.Bool
	bodyIndexInitDelay         time.Duration
	bodyIndexItemDelay         time.Duration
	bodyIndexBatchPause        time.Duration
	bodyIndexCalibrateBatches  int
	bodyIndexCalibrateInterval time.Duration
	bodyIndexStats             sessions.BodyIndexProgress
	bodyIndexScope             string // "" | "recent" | "full"
	bodyIndexPaused            bool
	bodyIndexCancelMu          sync.Mutex
	bodyIndexCancel            context.CancelFunc

	// Scoped reactive revisions (zero global UIRev crosstalk)
	listRev      uikit.Rev
	detailRev    uikit.Rev
	filterRev    uikit.Rev
	indexProgRev uikit.Rev
	layoutRev    uikit.Rev
	modalRev     uikit.Rev

	// Relative time clock snapshot and lock-free latest session timestamp for zero-idle-wakeup ticking
	relTimeNow     time.Time
	relTimeNowMs   atomic.Int64
	relTimeBucket  uint64
	latestActiveMs atomic.Int64

	// O(1) session lookup, monotonic revision counters, async search & per-frame view caches
	sessionsRev      atomic.Uint64
	annotRev         atomic.Uint64
	searchResultsRev uint64
	sessionByKeyMu   sync.RWMutex
	sessionByKey     map[string]model.SessionMeta
	sessionByID      map[string]model.SessionMeta
	searchRunner     uistore.LatestRunner
	searchDebounce   time.Duration
	viewMemo           uistore.Memo[sessionViewMemoKey, sessionViewDerived]
	detailTimelineMemo uistore.Memo[detailTimelineMemoKey, sessions.ReaderTimeline]
	markdownOptsMemo   uistore.Memo[markdownOptsMemoKey, *markdown.Options]
	activeTurnIdx    int
	msgList          *ui.ListElement[sessionMsgRowItem, string]
}

var (
	_ host.Feature                = (*Module)(nil)
	_ host.LifecycleHook          = (*Module)(nil)
	_ host.StorageLifecycleHook   = (*Module)(nil)
	_ host.BackgroundTicker       = (*Module)(nil)
	_ host.TickNeedChecker        = (*Module)(nil)
	_ host.CommandProvider        = (*Module)(nil)
	_ host.RouteReceiver          = (*Module)(nil)
	_ host.DemoLoader             = (*Module)(nil)
	_ host.SessionRuntimePort     = (*Module)(nil)
	_ host.SessionVersionProvider = (*Module)(nil)
	_ host.SessionLookupProvider  = (*Module)(nil)
)

// New constructs a standalone Session History Center UI module.
func New() *Module {
	now := time.Now()
	m := &Module{
		stopCh:              make(chan struct{}),
		sessionEnvFilter:    "all",
		sessionAgentFilter:  "all",
		readerViewMode:      sessions.ReaderViewDialogue,
		expandedBlocks:      make(map[string]bool),
		expandedGroups:      make(map[string]bool),
		demoDetails:         make(map[string]sessions.SessionDetail),
		remoteSessionsByEnv: make(map[string][]sessions.SessionMeta),
		remoteEnvs:          make(map[string]envscan.Environment),
		relTimeNow:          now,
	}
	m.relTimeNowMs.Store(now.UnixMilli())
	return m
}

// ID returns the canonical module identifier for Sessions.
func (m *Module) ID() host.ModuleID {
	return host.ModuleSessions
}

// Meta returns navigation rail metadata, shortcut hint, loading spinner, and count badge.
func (m *Module) Meta() host.ModuleMeta {
	return host.ModuleMeta{
		ID:           host.ModuleSessions,
		Group:        host.GroupAgents,
		LabelKey:     "t_nav_module_sessions",
		DescKey:      "t_nav_module_sessions_desc",
		Icon:         uikit.IconSessions,
		ShortcutKey:  ui.Key2,
		ShortcutHint: "Ctrl+2",
		Loading: func() bool {
			return m.scanning || m.bodyIndexRunning.Load()
		},
		Badge: func() string {
			if len(m.allSessions) > 0 {
				return fmt.Sprintf("%d", len(m.allSessions))
			}
			return ""
		},
	}
}

// Init binds HostContext, registers SessionRuntimePort, attaches Store if Hub is available,
// subscribes to host refresh & remote SSH sync events, and loads cached session metadata and annotations.
func (m *Module) Init(h host.HostContext) error {
	m.host = h
	if m.stopCh == nil {
		m.stopCh = make(chan struct{})
	}
	if m.expandedBlocks == nil {
		m.expandedBlocks = make(map[string]bool)
	}
	if m.expandedGroups == nil {
		m.expandedGroups = make(map[string]bool)
	}
	m.loadReaderPrefsFromConfig()
	if m.demoDetails == nil {
		m.demoDetails = make(map[string]sessions.SessionDetail)
	}
	if m.remoteSessionsByEnv == nil {
		m.remoteSessionsByEnv = make(map[string][]sessions.SessionMeta)
	}
	if m.remoteEnvs == nil {
		m.remoteEnvs = make(map[string]envscan.Environment)
	}
	if h == nil {
		return nil
	}

	host.ProvideService[host.SessionRuntimePort](h, m)
	_ = m.annotStore()
	m.subscribeHostEvents()

	if h.IsDemo() {
		m.LoadDemoData()
		return nil
	}

	if m.store == nil && h.Hub() != nil {
		m.store = sessions.OpenStoreWithHub(h.Hub())
	}
	// 非会话首页启动时（如直接进入代码工作台）将初始 SQLite 全量会话读取挪到后台协程，避免阻塞主窗口首帧显现
	cfg := h.Config()
	deferCacheLoad := !h.DisableDesktop() && (cfg.NormalizedSidebarMode() == "workspace" || (cfg.ActiveModule != "" && cfg.ActiveModule != string(host.ModuleSessions)))
	if deferCacheLoad && m.store != nil {
		st := m.store
		go func() {
			prog, progErr := st.BodyIndexStats()
			cached, loadErr := st.LoadAllSessions()
			m.updateUI(func() {
				if progErr == nil {
					m.bodyIndexStats = prog
					m.indexProgRev.Bump()
				}
				if loadErr == nil && len(cached) > 0 && len(m.allSessions) == 0 {
					initial := cached
					if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](h); ok && prov != nil {
						snap := prov.RemoteSnapshot()
						if len(snap.Sessions) > 0 {
							m.captureRemoteSnapshotLocked(snap)
							initial = mergeAndSortSessions(initial, m.collectRemoteSessionsLocked("", snap.Sessions))
						}
					}
					m.setAllSessionsLocked(initial)
					m.applySessionFilterLocked()
				}
				m.EnsureSessionAnnotationsLoaded()
			})
		}()
		return nil
	}
	var initial []sessions.SessionMeta
	if m.store != nil {
		if prog, err := m.store.BodyIndexStats(); err == nil {
			m.bodyIndexStats = prog
			m.indexProgRev.Bump()
		}
		if cached, err := m.store.LoadAllSessions(); err == nil && len(cached) > 0 {
			initial = cached
		}
	}
	if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](h); ok && prov != nil {
		snap := prov.RemoteSnapshot()
		if len(snap.Sessions) > 0 {
			m.captureRemoteSnapshotLocked(snap)
			initial = mergeAndSortSessions(initial, m.collectRemoteSessionsLocked("", snap.Sessions))
		}
	}
	if len(initial) > 0 {
		m.setAllSessionsLocked(initial)
		m.applySessionFilterLocked()
	}
	m.EnsureSessionAnnotationsLoaded()
	return nil
}

// SetStore injects or replaces the backing sessions.Store (primarily for tests or custom wiring).
func (m *Module) SetStore(st *sessions.Store) {
	m.store = st
	if st != nil {
		if prog, err := st.BodyIndexStats(); err == nil {
			m.bodyIndexStats = prog
			m.indexProgRev.Bump()
		}
	}
}

// Store returns the currently attached sessions.Store.
func (m *Module) Store() *sessions.Store {
	return m.store
}

// Render draws the Sessions list and structured conversation reader.
func (m *Module) Render(p uikit.Palette) {
	if m.host != nil {
		curQ := m.host.Query()
		if curQ != m.lastQuery {
			m.lastQuery = curQ
			m.applySessionFilterLocked()
		}
	}
	m.renderSessionsModule(p)
}

// OnEnter refreshes lazy annotations, relative clock snapshot, and query filtering when entering Sessions.
func (m *Module) OnEnter() {
	m.ensureSessionAnnotationsLoaded()
	m.setRelTimeNow(time.Now())
	m.relTimeBucket++
	if m.host != nil {
		m.lastQuery = m.host.Query()
	}
	m.applySessionFilterLocked()
}

// OnLeave runs when navigating away from Sessions.
func (m *Module) OnLeave() {}

// NeedsUITick returns true only while Sessions is active and relative-time labels need
// periodic updating (5s cadence <65s, 60s cadence <65m, 5m cadence for older sessions),
// keeping background/inactive wakeups at 0 Hz while ensuring hour/day/month labels keep advancing.
func (m *Module) NeedsUITick(now time.Time, tick uint64) bool {
	if m == nil || m.host == nil || m.host.ActiveModule() != host.ModuleSessions {
		return false
	}
	latest := m.latestActiveMs.Load()
	if latest <= 0 {
		return false
	}
	age := now.Sub(time.UnixMilli(latest))
	if age < 0 {
		age = -age
	}
	var (
		interval time.Duration
		mod      uint64
	)
	switch {
	case age < 65*time.Second:
		interval = 5 * time.Second
		mod = 5
	case age < 65*time.Minute:
		interval = 60 * time.Second
		mod = 60
	default:
		interval = 5 * time.Minute
		mod = 300
	}
	if mod > 0 && tick%mod == 0 {
		return true
	}
	if lastMs := m.relTimeNowMs.Load(); lastMs > 0 {
		elapsed := now.Sub(time.UnixMilli(lastMs))
		if elapsed < 0 || elapsed >= interval {
			return true
		}
	}
	return false
}

// OnTick advances the relative-time reference clock on the UI thread when NeedsUITick requested an update.
func (m *Module) OnTick(now time.Time, _ int) {
	m.setRelTimeNow(now)
	m.relTimeBucket++
	m.listRev.Bump()
	m.detailRev.Bump()
}

// BeforeQuit flushes pending session annotation writes and returns a QuitBlocker if persistence fails.
func (m *Module) BeforeQuit(_ bool) *host.QuitBlocker {
	if err := m.FlushAnnotations(); err != nil {
		return &host.QuitBlocker{
			ModuleID:   host.ModuleSessions,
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

// Shutdown unsubscribes host events, cancels background body-indexing workers, flushes annotations, and closes the Store.
func (m *Module) Shutdown(_ context.Context) error {
	m.stopOnce.Do(func() {
		if m.stopCh != nil {
			close(m.stopCh)
		}
	})
	m.unsubscribeHostEvents()
	m.searchRunner.Cancel()
	m.detailRunner.Cancel()
	m.cancelBodyIndexCtx()
	var firstErr error
	if err := m.FlushAnnotations(); err != nil {
		firstErr = err
	}
	if m.store != nil {
		if err := m.store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		m.store = nil
	}
	return firstErr
}

// BeforeStorageRestore cancels background body indexing and releases the sessions Store before backup restore.
func (m *Module) BeforeStorageRestore(ctx context.Context) error {
	m.searchRunner.Cancel()
	m.detailRunner.Cancel()
	m.cancelBodyIndexCtx()
	if ctx == nil {
		ctx = context.Background()
	}
	if m.bodyIndexRunning.Load() {
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		for m.bodyIndexRunning.Load() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-deadline.C:
				return fmt.Errorf("timed out waiting for session body indexing to pause before storage restore")
			case <-ticker.C:
			}
		}
	}
	if m.store != nil {
		_ = m.store.Close()
		m.store = nil
	}
	return nil
}

// AfterStorageRestore reattaches sessions.Store to the reopened storage hub and reloads cached session metadata.
func (m *Module) AfterStorageRestore(hub *storage.Hub) {
	if m.isDemo() {
		return
	}
	var (
		st      *sessions.Store
		prog    sessions.BodyIndexProgress
		initial []sessions.SessionMeta
	)
	if hub != nil {
		st = sessions.OpenStoreWithHub(hub)
		if st != nil {
			if p, err := st.BodyIndexStats(); err == nil {
				prog = p
			}
			if cached, err := st.LoadAllSessions(); err == nil && len(cached) > 0 {
				initial = cached
			}
		}
	}
	m.store = st
	m.updateUI(func() {
		m.bodyIndexStats = prog
		m.bodyIndexPaused = false
		m.indexProgRev.Bump()
		if prov, ok := host.UseService[registry.RemoteDiscoveryProvider](m.host); ok && prov != nil {
			snap := prov.RemoteSnapshot()
			if len(snap.Sessions) > 0 {
				m.captureRemoteSnapshotLocked(snap)
				initial = mergeAndSortSessions(initial, m.collectRemoteSessionsLocked("", snap.Sessions))
			}
		}
		m.setAllSessionsLocked(initial)
		m.selectedSessionKey = ""
		m.sessionDetail = nil
		m.detailLoadedValid = false
		m.detailLoadingActive = false
		m.detailRefreshing = false
		m.applySessionFilterLocked()
		m.publishSessionsRefreshed(len(m.allSessions))
	})
}

// OnNavigate applies structured or string route payloads targeting Sessions.
func (m *Module) OnNavigate(payload any) {
	if payload == nil {
		return
	}
	switch v := payload.(type) {
	case RoutePayload:
		m.applyRoutePayload(v)
	case *RoutePayload:
		if v != nil {
			m.applyRoutePayload(*v)
		}
	case model.SessionMeta:
		m.SelectSession(v)
	case *model.SessionMeta:
		if v != nil {
			m.SelectSession(*v)
		}
	case string:
		raw := strings.TrimSpace(v)
		if raw != "" {
			m.OpenSession(raw)
		}
	}
}

func (m *Module) applyRoutePayload(p RoutePayload) {
	changed := false
	if s := strings.TrimSpace(p.EnvFilter); s != "" {
		m.sessionEnvFilter = s
		changed = true
	}
	if s := strings.TrimSpace(p.AgentFilter); s != "" {
		m.sessionAgentFilter = s
		changed = true
	}
	if s := strings.TrimSpace(p.ProjectDir); s != "" {
		m.projectFilter = s
		changed = true
	}
	if p.PinnedOnly != nil {
		m.pinnedOnly = *p.PinnedOnly
		changed = true
	}
	if changed {
		m.applySessionFilterLocked()
	}
	if key := strings.TrimSpace(p.SessionKey); key != "" {
		m.OpenSession(key)
	}
}

// Commands exposes quick actions for the global command palette.
func (m *Module) Commands() []host.CommandAction {
	cat := i18n.T("t_nav_module_sessions")
	return []host.CommandAction{
		{
			ID:       "sessions.open",
			Category: cat,
			Title:    i18n.T("t_nav_module_sessions"),
			Subtitle: i18n.T("t_nav_module_sessions_desc"),
			Keywords: "sessions history chat log resume claude codex gemini",
			Icon:     uikit.IconSessions,
			Priority: 78,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSessions, nil)
				}
			},
		},
		{
			ID:       "sessions.reload",
			Category: cat,
			Title:    i18n.T("t_sessions_list_title"),
			Subtitle: i18n.T("t_sessions_scanning_desc"),
			Keywords: "sessions rescan refresh reload sync",
			Icon:     uikit.IconRefresh,
			Priority: 64,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSessions, nil)
				}
				m.ReloadSessions()
			},
		},
		{
			ID:       "sessions.body_index_full",
			Category: cat,
			Title:    i18n.T("t_sessions_body_index_build_full"),
			Subtitle: i18n.T("t_sessions_body_index_started_desc"),
			Keywords: "sessions fts5 index full body search",
			Icon:     uikit.IconSearch,
			Priority: 56,
			Execute: func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleSessions, nil)
				}
				m.StartFullBodyIndexingAsync()
			},
		},
		{
			ID:       "sessions.toggle_pinned",
			Category: cat,
			Title:    i18n.T("t_sessions_action_pinned"),
			Subtitle: i18n.T("t_nav_module_sessions_desc"),
			Keywords: "sessions pin star favorite filter",
			Icon:     uikit.IconPin,
			Priority: 52,
			Execute: func() {
				m.pinnedOnly = !m.pinnedOnly
				m.applySessionFilterLocked()
				if m.host != nil {
					m.host.Navigate(host.ModuleSessions, nil)
				}
			},
		},
	}
}

// LoadDemoData populates realistic cross-environment demo sessions and full conversation details.
func (m *Module) LoadDemoData() {
	metas, details := buildDemoSessions()
	m.setAllSessionsLocked(metas)
	m.demoDetails = details
	m.sessions = append([]sessions.SessionMeta(nil), metas...)
	m.searchResultsRev++
	m.bodyIndexStats = sessions.BodyIndexProgress{
		Total:   len(metas),
		Indexed: len(metas),
	}
	m.EnsureSessionAnnotationsLoaded()
	if len(m.sessions) > 0 {
		m.selectedSessionKey = m.sessions[0].Key
		m.activeTurnIdx = 0
		if d, ok := m.demoDetails[m.selectedSessionKey]; ok {
			copied := d
			m.sessionDetail = &copied
			m.detailLoadedMeta = copied.Meta
			m.detailLoadedValid = true
		}
	}
	m.publishSessionsRefreshed(len(m.allSessions))
	m.listRev.Bump()
	m.detailRev.Bump()
	m.indexProgRev.Bump()
	uikit.BumpChrome()
}

// RefreshDemoLocalizedData rebuilds localized demo sessions after a runtime locale switch.
func (m *Module) RefreshDemoLocalizedData() {
	metas, details := buildDemoSessions()
	m.setAllSessionsLocked(metas)
	m.demoDetails = details
	m.applySessionFilterLocked()
	if m.selectedSessionKey != "" {
		if d, ok := m.demoDetails[m.selectedSessionKey]; ok {
			copied := d
			m.sessionDetail = &copied
			m.detailLoadedMeta = copied.Meta
			m.detailLoadedValid = true
		}
	}
}

// --- host.SessionRuntimePort / SessionVersionProvider / SessionLookupProvider implementation ---

// SessionsVersion returns a monotonic revision counter incremented whenever the session catalog changes.
func (m *Module) SessionsVersion() uint64 {
	if m == nil {
		return 0
	}
	return m.sessionsRev.Load()
}

// FindSession returns the session metadata matching key in O(1) time.
func (m *Module) FindSession(key string) (model.SessionMeta, bool) {
	if m == nil {
		return model.SessionMeta{}, false
	}
	target := strings.TrimSpace(key)
	if target == "" {
		return model.SessionMeta{}, false
	}
	m.sessionByKeyMu.RLock()
	meta, ok := m.sessionByKey[target]
	idxLen := len(m.sessionByKey)
	m.sessionByKeyMu.RUnlock()
	if ok {
		return meta, true
	}
	if idxLen != len(m.allSessions) {
		for _, s := range m.allSessions {
			if s.Key == target {
				return s, true
			}
		}
	}
	return model.SessionMeta{}, false
}

// AllSessions returns a shallow copy of all currently discovered sessions.
func (m *Module) AllSessions() []model.SessionMeta {
	return append([]model.SessionMeta(nil), m.allSessions...)
}

// CurrentDetail returns a copy of the currently loaded session detail, or nil if none.
func (m *Module) CurrentDetail() *model.SessionDetail {
	if m.sessionDetail == nil {
		return nil
	}
	cp := *m.sessionDetail
	return &cp
}

// Reader returns a read-only model.SessionReader backed by the module's Store or demo dataset.
func (m *Module) Reader() model.SessionReader {
	return &sessionReaderAdapter{m: m}
}

// ReloadSessions triggers an asynchronous incremental scan across all environments.
func (m *Module) ReloadSessions() {
	m.RefreshSessionsAsync(m.environments())
}

// OpenSession selects the matching session by Key or SessionID and navigates to Sessions if needed.
func (m *Module) OpenSession(key string) {
	target := strings.TrimSpace(key)
	if target == "" {
		return
	}
	if meta, ok := m.FindSession(target); ok {
		m.SelectSession(meta)
		if m.host != nil && m.host.ActiveModule() != host.ModuleSessions {
			m.host.Navigate(host.ModuleSessions, nil)
		}
		return
	}
	m.sessionByKeyMu.RLock()
	byIDMeta, byIDOK := m.sessionByID[target]
	idxLen := len(m.sessionByKey)
	m.sessionByKeyMu.RUnlock()
	if byIDOK {
		m.SelectSession(byIDMeta)
		if m.host != nil && m.host.ActiveModule() != host.ModuleSessions {
			m.host.Navigate(host.ModuleSessions, nil)
		}
		return
	}
	if idxLen != len(m.allSessions) {
		for _, s := range m.allSessions {
			if s.Key == target || s.SessionID == target {
				m.SelectSession(s)
				if m.host != nil && m.host.ActiveModule() != host.ModuleSessions {
					m.host.Navigate(host.ModuleSessions, nil)
				}
				return
			}
		}
	}
}

// --- Narrow host helpers ---

func (m *Module) isDemo() bool {
	return m.host != nil && m.host.IsDemo()
}

func (m *Module) isDev() bool {
	return m.host != nil && m.host.IsDev()
}

func (m *Module) dataDir() string {
	if m.host == nil {
		return ""
	}
	return m.host.DataDir()
}

func (m *Module) cfg() appcfg.Config {
	if m.host == nil {
		return appcfg.DefaultConfig()
	}
	return m.host.Config()
}

func (m *Module) environments() []envscan.Environment {
	if m.host == nil {
		return nil
	}
	return m.host.Environments()
}

// runOnUI dispatches fn on the UI thread without bumping unrelated list/detail/chrome revisions.
func (m *Module) runOnUI(fn func()) {
	if fn == nil || m.isStopped() {
		return
	}
	wrapped := func() {
		if m.isStopped() {
			return
		}
		fn()
	}
	if m.host != nil {
		m.host.UpdateUI(wrapped)
		return
	}
	wrapped()
}

func (m *Module) updateUI(fn func()) {
	if fn == nil || m.isStopped() {
		return
	}
	wrapped := func() {
		if m.isStopped() {
			return
		}
		fn()
		m.listRev.Bump()
		m.detailRev.Bump()
		uikit.BumpChrome()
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

func (m *Module) confirm(spec host.ConfirmSpec) {
	if m.host == nil {
		return
	}
	m.host.Confirm(spec)
}

func (m *Module) handlePossibleFileLockError(err error, fallbackPath, op string, retryFn func() error) {
	if err == nil {
		return
	}
	if lockErr, ok := filelock.AsFileLockError(err); ok && m.host != nil {
		m.host.OpenFileLock(host.FileLockSpec{
			Path:        firstNonEmpty(lockErr.Path, fallbackPath),
			Operation:   firstNonEmpty(lockErr.Operation, op),
			RetryLabel:  i18n.T("t_common_filelock_kill_and_retry"),
			RetryAction: retryFn,
		})
		return
	}
	m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": op}), i18n.FormatError(err), "error")
}

func (m *Module) publishSessionsRefreshed(count int) {
	if m.host == nil || m.host.Events() == nil {
		return
	}
	uistore.Publish(m.host.Events(), host.SessionsRefreshedEvent{
		At:    time.Now(),
		Count: count,
	})
}

func (m *Module) copyToClipboard(label, value string) {
	val := strings.TrimSpace(value)
	if val == "" {
		return
	}
	if m.host != nil {
		m.host.CopyToClipboard(val)
	}
	title := i18n.T("t_common_copied")
	if strings.TrimSpace(label) != "" {
		title = i18n.Tf("t_common_copied_item", i18n.Args{"item": label})
	}
	preview := uikit.TruncateText(val, 68)
	if m.cfg().PrivacyMask {
		preview = i18n.T("t_common_privacy_clipboard_notice")
	}
	m.toast(title, preview, "success")
}

func (m *Module) effectiveLocale() string {
	if m.host != nil {
		return m.host.EffectiveLocale()
	}
	return i18n.Active()
}

func (m *Module) kvLabelWidth(cjkW, nonCJKW float32) float32 {
	return uikit.KVLabelWidth(m.effectiveLocale(), cjkW, nonCJKW)
}

func (m *Module) setRelTimeNow(now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	m.relTimeNow = now
	m.relTimeNowMs.Store(now.UnixMilli())
}

func (m *Module) currentRelNow() time.Time {
	if !m.relTimeNow.IsZero() {
		return m.relTimeNow
	}
	return time.Now()
}

func (m *Module) activeTimeZoneBadge() string {
	cfg := m.cfg()
	return uikit.TimeZoneBadge(m.currentRelNow(), cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
}

func (m *Module) formatShortTime(ms int64) string {
	return uikit.FormatShortTime(ms, m.cfg().EffectiveLocation())
}

func (m *Module) formatDateTimeMillis(ms int64) string {
	return uikit.FormatDateTimeMillis(ms, m.cfg().EffectiveLocation())
}

func (m *Module) formatDateTimeMillisWithTZ(ms int64) string {
	cfg := m.cfg()
	return uikit.FormatDateTimeMillisWithTZ(ms, cfg.EffectiveLocation(), cfg.NormalizedTimeZone())
}

func (m *Module) formatRelativeTime(ms int64) string {
	return uikit.FormatCompactRelativeTime(ms, m.currentRelNow())
}

func (m *Module) formatDateTimeWithRelative(ms int64, includeTZBadge bool) string {
	cfg := m.cfg()
	return uikit.FormatDateTimeWithRelative(ms, m.currentRelNow(), cfg.EffectiveLocation(), cfg.NormalizedTimeZone(), includeTZBadge)
}

func (m *Module) resolveEnvOSFamily(envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	switch id {
	case "wsl", "ssh":
		return "linux"
	}
	for _, env := range m.environments() {
		if strings.EqualFold(env.ID, id) {
			if env.OSFamily != "" {
				return env.OSFamily
			}
			fam, _ := envscan.ResolveOSInfo(env.Kind, env.Distro, env.ID, env.Label, envscan.OSReleaseInfo{})
			return fam
		}
	}
	if id == "windows" {
		for _, env := range m.environments() {
			if env.Kind == envscan.KindWindows && env.OSFamily != "" {
				return env.OSFamily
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
