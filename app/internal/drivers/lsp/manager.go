package lsp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type cachedRootEntry struct {
	root      string
	serverID  string
	expiresAt time.Time
}

type startFlight struct {
	serverID string
	rootDir  string
	done     chan struct{}
	cancel   context.CancelFunc
	canceled atomic.Bool
	client   *Client
	err      error
}

// ActiveServerInstance describes a live or starting pooled LSP server instance scoped to a project root.
type ActiveServerInstance struct {
	PoolKey     string
	ServerID    string
	DisplayName string
	RootDir     string
	PID         int
	Starting    bool
}

type managedEntry struct {
	serverID string
	exeKey   string // non-empty for multi-binary specs (e.g. web_ls -> vscode-html-language-server)
	rootDir  string
	client   *Client
}

// Manager pools per-(server, executable, projectRoot) LSP client instances, handles singleflight startup,
// fans out publishDiagnostics & workspace/applyEdit, and manages on-demand extension installation.
type Manager struct {
	serversRootDir string

	mu           sync.RWMutex
	clients      map[string]*managedEntry
	starting     map[string]*startFlight
	blockedRoots map[string]int
	rootCache    map[string]cachedRootEntry
	customSpecs  []CustomServerSpec
	lastErrors   map[string]string

	generation atomic.Uint64
	disabled   atomic.Bool
	closed     atomic.Bool

	cbMu            sync.RWMutex
	onDiagnostics   func(client *Client, absPath string, version *int, diags []Diagnostic)
	onApplyEdit     func(client *Client, label string, edit WorkspaceEdit) (bool, string)
	onClientClosed  func(client *Client)
	onStatusChanged func()
}

// NewManager creates an LSP lifecycle manager rooted at serversRootDir (typically <DataDir>/lsp_servers).
func NewManager(serversRootDir string) *Manager {
	return &Manager{
		serversRootDir: filepath.Clean(strings.TrimSpace(serversRootDir)),
		clients:        map[string]*managedEntry{},
		starting:       map[string]*startFlight{},
		blockedRoots:   map[string]int{},
		rootCache:      map[string]cachedRootEntry{},
		lastErrors:     map[string]string{},
	}
}

func (m *Manager) ServersRootDir() string { return m.serversRootDir }
func (m *Manager) IsDisabled() bool       { return m.disabled.Load() }

// SetDisabled toggles LSP globally and cancels any in-flight starts when disabling.
func (m *Manager) SetDisabled(v bool) {
	if m.disabled.Swap(v) != v {
		m.generation.Add(1)
	}
	if v {
		m.cancelInFlightStarts("")
	}
}

func (m *Manager) Generation() uint64 { return m.generation.Load() }

// OwnsClient distinguishes a running process from a replacement with the same id and root.
func (m *Manager) OwnsClient(c *Client) bool {
	if c == nil || m.disabled.Load() || m.closed.Load() || c.IsClosed() {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, entry := range m.clients {
		if entry != nil && entry.client == c {
			return true
		}
	}
	return false
}

func (m *Manager) cancelInFlightStarts(serverID string) {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, f := range m.starting {
		if f == nil {
			continue
		}
		if serverID != "" && !strings.EqualFold(f.serverID, serverID) {
			continue
		}
		f.canceled.Store(true)
		if f.cancel != nil {
			cancels = append(cancels, f.cancel)
		}
	}
	m.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (m *Manager) SetCustomSpecs(specs []CustomServerSpec) {
	m.mu.Lock()
	m.customSpecs = append([]CustomServerSpec(nil), specs...)
	m.mu.Unlock()
	m.notifyStatusChanged()
}

func (m *Manager) SetDiagnosticsHandler(fn func(client *Client, absPath string, version *int, diags []Diagnostic)) {
	m.cbMu.Lock()
	m.onDiagnostics = fn
	m.cbMu.Unlock()
}

func (m *Manager) SetApplyEditHandler(fn func(client *Client, label string, edit WorkspaceEdit) (bool, string)) {
	m.cbMu.Lock()
	m.onApplyEdit = fn
	m.cbMu.Unlock()
}

func (m *Manager) SetClientClosedHandler(fn func(client *Client)) {
	m.cbMu.Lock()
	m.onClientClosed = fn
	m.cbMu.Unlock()
}

func (m *Manager) notifyClientClosed(client *Client) {
	m.cbMu.RLock()
	fn := m.onClientClosed
	m.cbMu.RUnlock()
	if fn != nil {
		fn(client)
	}
}

func (m *Manager) SetStatusChangedHandler(fn func()) {
	m.cbMu.Lock()
	m.onStatusChanged = fn
	m.cbMu.Unlock()
}

func (m *Manager) notifyStatusChanged() {
	m.cbMu.RLock()
	fn := m.onStatusChanged
	m.cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// ActiveClients returns a concurrent-safe snapshot of all live pooled LSP clients.
func (m *Manager) ActiveClients() []*Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Client, 0, len(m.clients))
	for _, entry := range m.clients {
		if entry != nil && entry.client != nil && !entry.client.IsClosed() {
			out = append(out, entry.client)
		}
	}
	return out
}

// InjectClientForTest registers an initialized in-memory LSP client (e.g. io.Pipe mock server) into the pool.
func (m *Manager) InjectClientForTest(serverID, rootDir string, client *Client) {
	m.InjectClientForFileTest(serverID, "", rootDir, client)
}

// InjectClientForFileTest registers an in-memory LSP client scoped to an optional executable key (for web_ls tests).
func (m *Manager) InjectClientForFileTest(serverID, exeKey, rootDir string, client *Client) {
	if client == nil {
		return
	}
	normRoot := normalizeRootKey(rootDir)
	normExe := normalizeExeKey(exeKey)
	key := serverID + "\x00" + normRoot
	if normExe != "" {
		key = serverID + ":" + normExe + "\x00" + normRoot
	}
	m.bindClientHandlers(client)
	m.mu.Lock()
	m.clients[key] = &managedEntry{serverID: serverID, exeKey: normExe, rootDir: rootDir, client: client}
	delete(m.lastErrors, serverID)
	m.mu.Unlock()
	m.notifyStatusChanged()
}

func (m *Manager) bindClientHandlers(client *Client) {
	client.SetDiagnosticsHandler(func(uri string, version *int, diags []Diagnostic) {
		absPath := URIToPath(uri)
		m.cbMu.RLock()
		fn := m.onDiagnostics
		m.cbMu.RUnlock()
		if fn != nil {
			fn(client, absPath, version, diags)
		}
	})
	client.SetApplyEditHandler(func(label string, edit WorkspaceEdit) (bool, string) {
		m.cbMu.RLock()
		fn := m.onApplyEdit
		m.cbMu.RUnlock()
		if fn == nil {
			return false, "applyEdit handler not configured"
		}
		return fn(client, label, edit)
	})
}

func (m *Manager) copyCustomSpecs() []CustomServerSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]CustomServerSpec(nil), m.customSpecs...)
}

func expectedExeKeyForFile(spec ServerSpec, absPath string) string {
	if len(spec.ExecutableByExt) == 0 {
		return ""
	}
	names := ExecutableNamesForFile(spec, absPath)
	if len(names) == 0 {
		return ""
	}
	return normalizeExeKey(names[0])
}

func normalizeExeKey(exe string) string {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(exe)))
	if base == "" || base == "." {
		return ""
	}
	for _, suf := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, suf)
	}
	return base
}

func (m *Manager) rootCacheKey(serverID, fileDir, workspaceRoot string) string {
	return serverID + "\x00" + normalizeRootKey(fileDir) + "\x00" + normalizeRootKey(workspaceRoot)
}

func (m *Manager) lookupCachedProjectRoot(serverID, absPath, workspaceRoot string) (string, bool) {
	ck := m.rootCacheKey(serverID, filepath.Dir(filepath.Clean(absPath)), workspaceRoot)
	m.mu.RLock()
	ent, ok := m.rootCache[ck]
	m.mu.RUnlock()
	// The last resolved directory is authoritative until a background lookup
	// resolves it again. An idle editor must never fall back to a parent project.
	return ent.root, ok
}

func (m *Manager) storeCachedProjectRoot(serverID, absPath, workspaceRoot, projectRoot string) {
	ck := m.rootCacheKey(serverID, filepath.Dir(filepath.Clean(absPath)), workspaceRoot)
	m.mu.Lock()
	if m.rootCache == nil {
		m.rootCache = map[string]cachedRootEntry{}
	}
	if len(m.rootCache) > 512 {
		now := time.Now()
		live := make(map[string]bool)
		for _, e := range m.clients {
			if e != nil && !e.client.IsClosed() {
				live[e.serverID+"\x00"+normalizeRootKey(e.rootDir)] = true
			}
		}
		for k, v := range m.rootCache {
			if now.After(v.expiresAt) && !live[v.serverID+"\x00"+normalizeRootKey(v.root)] {
				delete(m.rootCache, k)
			}
		}
	}
	m.rootCache[ck] = cachedRootEntry{root: projectRoot, serverID: serverID, expiresAt: time.Now().Add(15 * time.Second)}
	m.mu.Unlock()
}

func (m *Manager) matchRunningEntryLocked(spec ServerSpec, wantExe, normRoot string) *Client {
	if wantExe != "" {
		if entry := m.clients[spec.ID+":"+wantExe+"\x00"+normRoot]; entry != nil && entry.client != nil && !entry.client.IsClosed() {
			return entry.client
		}
		if entry := m.clients[spec.ID+"\x00"+normRoot]; entry != nil && entry.exeKey == "" && entry.client != nil && !entry.client.IsClosed() {
			return entry.client
		}
		return nil
	}
	if entry := m.clients[spec.ID+"\x00"+normRoot]; entry != nil && entry.client != nil && !entry.client.IsClosed() {
		return entry.client
	}
	return nil
}

// RunningClientForFileCached resolves a running pooled client WITHOUT performing any filesystem os.Stat calls.
// Safe to call directly on the UI main thread (status bar, completion/hover dispatch, diagnostics lookup).
func (m *Manager) RunningClientForFileCached(absPath, workspaceRoot string) (*Client, ServerSpec) {
	if m.disabled.Load() || m.closed.Load() || !isLocalFilesystemPath(absPath) {
		return nil, ServerSpec{}
	}
	spec, ok := MatchServerForFile(absPath, m.copyCustomSpecs())
	if !ok {
		return nil, ServerSpec{}
	}
	wantExe := expectedExeKeyForFile(spec, absPath)

	// 1. If FindProjectRoot was already resolved for this directory recently, perform exact O(1) lookup.
	if cachedRoot, hit := m.lookupCachedProjectRoot(spec.ID, absPath, workspaceRoot); hit {
		m.mu.RLock()
		c := m.matchRunningEntryLocked(spec, wantExe, normalizeRootKey(cachedRoot))
		m.mu.RUnlock()
		return c, spec
	}

	// A cold cache cannot establish that an ancestor owns this file.
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.matchRunningEntryLocked(spec, wantExe, normalizeRootKey(filepath.Dir(filepath.Clean(absPath)))), spec
}

// RunningClientForFile returns an already-running pooled client strictly matching (serverID, expectedExe, projectRoot).
// Nested subprojects with their own root markers (go.mod/tsconfig.json/Cargo.toml) NEVER reuse a parent root's client,
// and multi-binary packs (web_ls HTML/CSS/JSON) strictly isolate each language's server process.
func (m *Manager) RunningClientForFile(absPath, workspaceRoot string) (*Client, ServerSpec) {
	if m.disabled.Load() || m.closed.Load() || !isLocalFilesystemPath(absPath) {
		return nil, ServerSpec{}
	}
	spec, ok := MatchServerForFile(absPath, m.copyCustomSpecs())
	if !ok {
		return nil, ServerSpec{}
	}
	projectRoot := FindProjectRoot(absPath, workspaceRoot, spec.RootMarkers)
	m.storeCachedProjectRoot(spec.ID, absPath, workspaceRoot, projectRoot)
	normRoot := normalizeRootKey(projectRoot)
	wantExe := expectedExeKeyForFile(spec, absPath)

	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.matchRunningEntryLocked(spec, wantExe, normRoot), spec
}

// ClientForFile returns a running LSP client for absPath, lazily starting it if the server is installed or on PATH.
// If the server is NOT installed, returns (nil, spec, nil) so callers cleanly fall back to built-in static intelligence.
func (m *Manager) ClientForFile(ctx context.Context, absPath, workspaceRoot string) (*Client, ServerSpec, error) {
	if m.disabled.Load() || m.closed.Load() || !isLocalFilesystemPath(absPath) {
		return nil, ServerSpec{}, nil
	}
	custom := m.copyCustomSpecs()
	spec, ok := MatchServerForFile(absPath, custom)
	if !ok {
		return nil, ServerSpec{}, nil
	}
	if existing, _ := m.RunningClientForFile(absPath, workspaceRoot); existing != nil {
		return existing, spec, nil
	}

	resolvedBin, _ := ResolveExecutable(spec, m.serversRootDir, absPath)
	if resolvedBin == "" {
		return nil, spec, nil
	}

	projectRoot := FindProjectRoot(absPath, workspaceRoot, spec.RootMarkers)
	m.storeCachedProjectRoot(spec.ID, absPath, workspaceRoot, projectRoot)
	exeKey := ""
	if len(spec.ExecutableByExt) > 0 {
		exeKey = normalizeExeKey(resolvedBin)
	}
	poolKey := buildPoolKey(spec, exeKey, projectRoot)

	m.mu.Lock()
	if m.disabled.Load() || m.closed.Load() || m.isDirBlockedLocked(projectRoot) || m.isDirBlockedLocked(absPath) {
		m.mu.Unlock()
		return nil, spec, nil
	}
	if entry := m.clients[poolKey]; entry != nil && entry.client != nil && !entry.client.IsClosed() {
		c := entry.client
		m.mu.Unlock()
		return c, spec, nil
	}
	if flight := m.starting[poolKey]; flight != nil {
		m.mu.Unlock()
		select {
		case <-flight.done:
			return flight.client, spec, flight.err
		case <-ctx.Done():
			return nil, spec, ctx.Err()
		}
	}
	startCtx, cancel := context.WithCancel(ctx)
	flight := &startFlight{
		serverID: spec.ID,
		rootDir:  projectRoot,
		done:     make(chan struct{}),
		cancel:   cancel,
	}
	m.starting[poolKey] = flight
	m.mu.Unlock()

	client, err := StartClient(startCtx, spec.ID, resolvedBin, spec.Args, projectRoot, nil)
	cancel()

	m.mu.Lock()
	delete(m.starting, poolKey)
	if err != nil {
		if !flight.canceled.Load() && !m.disabled.Load() && !m.closed.Load() {
			m.lastErrors[spec.ID] = err.Error()
		}
		flight.err = err
		close(flight.done)
		m.mu.Unlock()
		m.notifyStatusChanged()
		return nil, spec, err
	}
	// Re-check disabled / closed / canceled / blocked under lock before admitting into pool!
	if m.disabled.Load() || m.closed.Load() || flight.canceled.Load() || m.isDirBlockedLocked(projectRoot) || m.isDirBlockedLocked(absPath) {
		flight.err = context.Canceled
		close(flight.done)
		m.mu.Unlock()
		go client.ShutdownAndClose()
		return nil, spec, nil
	}
	delete(m.lastErrors, spec.ID)
	m.bindClientHandlers(client)
	m.clients[poolKey] = &managedEntry{serverID: spec.ID, exeKey: exeKey, rootDir: projectRoot, client: client}
	flight.client = client
	close(flight.done)
	m.mu.Unlock()

	// Automatically prune closed/crashed client entry and reap process + Job Object when pipe terminates.
	go func(pk string, c *Client) {
		<-c.Done()
		m.mu.Lock()
		cur := m.clients[pk]
		owned := cur != nil && cur.client == c
		if owned {
			delete(m.clients, pk)
		}
		m.mu.Unlock()
		c.ShutdownAndClose()
		if owned {
			m.notifyClientClosed(c)
			m.notifyStatusChanged()
		}
	}(poolKey, client)

	m.notifyStatusChanged()
	return client, spec, nil
}

// SyncOpen opens a document on the matching LSP server (starting the server lazily if installed).
func (m *Manager) SyncOpen(ctx context.Context, absPath, workspaceRoot, languageID, text string) error {
	c, _, err := m.ClientForFile(ctx, absPath, workspaceRoot)
	if err != nil || c == nil {
		return err
	}
	return c.EnsureOpen(PathToURI(absPath), languageID, text)
}

// SyncChange updates an already-running (or lazily started) LSP server with document text.
func (m *Manager) SyncChange(ctx context.Context, absPath, workspaceRoot, languageID, text string) error {
	c, _, err := m.ClientForFile(ctx, absPath, workspaceRoot)
	if err != nil || c == nil {
		return err
	}
	return c.DidChange(PathToURI(absPath), languageID, text)
}

// SyncSave notifies an already-running LSP server that the document was saved.
func (m *Manager) SyncSave(absPath, workspaceRoot, text string) error {
	c, _ := m.RunningClientForFile(absPath, workspaceRoot)
	if c == nil {
		return nil
	}
	return c.DidSave(PathToURI(absPath), text)
}

// SyncClose notifies an already-running LSP server that the document was closed.
func (m *Manager) SyncClose(absPath, workspaceRoot string) error {
	c, _ := m.RunningClientForFile(absPath, workspaceRoot)
	if c == nil {
		return nil
	}
	return c.DidClose(PathToURI(absPath))
}

func (m *Manager) isDirBlockedLocked(path string) bool {
	if len(m.blockedRoots) == 0 {
		return false
	}
	candNorm := normalizeRootKey(path)
	if candNorm == "" || candNorm == "." {
		return false
	}
	for blocked, cnt := range m.blockedRoots {
		if cnt > 0 && isRootKeyWithinTarget(candNorm, blocked) {
			return true
		}
	}
	return false
}

// BlockDirStarts prevents any new LSP server from launching within dirPath during directory deletion
// and cancels/stops any in-flight or running servers under dirPath.
func (m *Manager) BlockDirStarts(dirPath string) {
	m.PauseDirStarts(dirPath)
	m.StopServersWithinDir(dirPath)
}

// PauseDirStarts blocks admission without shutting down a client on the caller's UI thread.
func (m *Manager) PauseDirStarts(dirPath string) {
	if m == nil {
		return
	}
	targetNorm := normalizeRootKey(dirPath)
	if targetNorm == "" || targetNorm == "." {
		return
	}
	m.mu.Lock()
	if m.blockedRoots == nil {
		m.blockedRoots = map[string]int{}
	}
	m.blockedRoots[targetNorm]++
	m.mu.Unlock()
}

// UnblockDirStarts releases a directory start block previously placed by BlockDirStarts.
func (m *Manager) UnblockDirStarts(dirPath string) {
	if m == nil {
		return
	}
	targetNorm := normalizeRootKey(dirPath)
	if targetNorm == "" || targetNorm == "." {
		return
	}
	m.mu.Lock()
	if m.blockedRoots != nil {
		if m.blockedRoots[targetNorm] <= 1 {
			delete(m.blockedRoots, targetNorm)
		} else {
			m.blockedRoots[targetNorm]--
		}
	}
	m.mu.Unlock()
}

// ActiveServersWithinDir returns all live and in-flight starting pooled LSP server instances whose project root lies at or inside dirPath.
func (m *Manager) ActiveServersWithinDir(dirPath string) []ActiveServerInstance {
	if m == nil || m.closed.Load() {
		return nil
	}
	targetNorm := normalizeRootKey(dirPath)
	if targetNorm == "" || targetNorm == "." {
		return nil
	}
	custom := m.copyCustomSpecs()

	m.mu.RLock()
	var out []ActiveServerInstance
	seenPool := make(map[string]bool)
	for pk, entry := range m.clients {
		if entry == nil || entry.client == nil || entry.client.IsClosed() {
			continue
		}
		if isRootKeyWithinTarget(normalizeRootKey(entry.rootDir), targetNorm) {
			seenPool[pk] = true
			disp := entry.serverID
			if spec, ok := FindSpecByID(entry.serverID, custom); ok && strings.TrimSpace(spec.DisplayName) != "" {
				disp = spec.DisplayName
			}
			out = append(out, ActiveServerInstance{
				PoolKey:     pk,
				ServerID:    entry.serverID,
				DisplayName: disp,
				RootDir:     entry.rootDir,
				PID:         entry.client.PID(),
			})
		}
	}
	for pk, flight := range m.starting {
		if flight == nil || flight.canceled.Load() || seenPool[pk] {
			continue
		}
		if isRootKeyWithinTarget(normalizeRootKey(flight.rootDir), targetNorm) {
			disp := flight.serverID
			if spec, ok := FindSpecByID(flight.serverID, custom); ok && strings.TrimSpace(spec.DisplayName) != "" {
				disp = spec.DisplayName
			}
			out = append(out, ActiveServerInstance{
				PoolKey:     pk,
				ServerID:    flight.serverID,
				DisplayName: disp,
				RootDir:     flight.rootDir,
				Starting:    true,
			})
		}
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerID != out[j].ServerID {
			return out[i].ServerID < out[j].ServerID
		}
		if out[i].RootDir != out[j].RootDir {
			return out[i].RootDir < out[j].RootDir
		}
		return out[i].PoolKey < out[j].PoolKey
	})
	return out
}

// StopServerInstance stops a single pooled LSP server instance (and/or cancels its in-flight start)
// without disturbing sibling language servers in the same or nested project roots.
func (m *Manager) StopServerInstance(poolKey, serverID, rootDir string) bool {
	if m == nil {
		return false
	}
	wantRoot := normalizeRootKey(rootDir)
	var cancels []context.CancelFunc
	var waitFlights []*startFlight
	var toClose []*managedEntry

	matchesEntry := func(pk, sid, rdir string) bool {
		if poolKey != "" {
			return pk == poolKey
		}
		return strings.EqualFold(sid, serverID) && normalizeRootKey(rdir) == wantRoot
	}

	m.mu.Lock()
	for pk, f := range m.starting {
		if f != nil && matchesEntry(pk, f.serverID, f.rootDir) {
			f.canceled.Store(true)
			if f.cancel != nil {
				cancels = append(cancels, f.cancel)
			}
			waitFlights = append(waitFlights, f)
		}
	}
	for pk, entry := range m.clients {
		if entry != nil && matchesEntry(pk, entry.serverID, entry.rootDir) {
			toClose = append(toClose, entry)
			delete(m.clients, pk)
		}
	}
	m.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	waitStartFlightsBounded(waitFlights, 2*time.Second)
	for _, entry := range toClose {
		if entry.client != nil {
			entry.client.ShutdownAndClose()
			m.notifyClientClosed(entry.client)
		}
	}
	stopped := len(toClose) > 0 || len(cancels) > 0
	if stopped {
		m.notifyStatusChanged()
	}
	return stopped
}

// StopServersWithinDir cancels in-flight starts and shuts down all running LSP server instances whose project root lies at or inside dirPath.
func (m *Manager) StopServersWithinDir(dirPath string) int {
	if m == nil {
		return 0
	}
	targetNorm := normalizeRootKey(dirPath)
	if targetNorm == "" || targetNorm == "." {
		return 0
	}

	var cancels []context.CancelFunc
	var waitFlights []*startFlight
	var toClose []*managedEntry

	m.mu.Lock()
	for _, f := range m.starting {
		if f != nil && isRootKeyWithinTarget(normalizeRootKey(f.rootDir), targetNorm) {
			f.canceled.Store(true)
			if f.cancel != nil {
				cancels = append(cancels, f.cancel)
			}
			waitFlights = append(waitFlights, f)
		}
	}
	for k, entry := range m.clients {
		if entry != nil && isRootKeyWithinTarget(normalizeRootKey(entry.rootDir), targetNorm) {
			toClose = append(toClose, entry)
			delete(m.clients, k)
		}
	}
	for ck, cached := range m.rootCache {
		if isRootKeyWithinTarget(normalizeRootKey(cached.root), targetNorm) {
			delete(m.rootCache, ck)
		}
	}
	m.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	waitStartFlightsBounded(waitFlights, 2*time.Second)
	var wg sync.WaitGroup
	for _, entry := range toClose {
		if entry.client == nil {
			continue
		}
		wg.Add(1)
		go func(e *managedEntry) {
			defer wg.Done()
			e.client.ShutdownAndClose()
			m.notifyClientClosed(e.client)
		}(entry)
	}
	wg.Wait()
	if len(toClose) > 0 || len(cancels) > 0 {
		m.notifyStatusChanged()
	}
	return len(toClose) + len(cancels)
}

func waitStartFlightsBounded(flights []*startFlight, timeout time.Duration) {
	if len(flights) == 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, f := range flights {
		if f == nil || f.done == nil {
			continue
		}
		select {
		case <-f.done:
		case <-timer.C:
			return
		}
	}
}

func isRootKeyWithinTarget(candNorm, targetNorm string) bool {
	cand := strings.TrimRight(filepath.ToSlash(candNorm), "/")
	targ := strings.TrimRight(filepath.ToSlash(targetNorm), "/")
	if cand == "" || targ == "" {
		return false
	}
	if cand == targ {
		return true
	}
	return strings.HasPrefix(cand, targ+"/")
}

// StopServer cancels any in-flight starts and shuts down all running instances for serverID.
func (m *Manager) StopServer(serverID string) {
	m.cancelInFlightStarts(serverID)
	var toClose []*managedEntry
	m.mu.Lock()
	for k, entry := range m.clients {
		if entry != nil && strings.EqualFold(entry.serverID, serverID) {
			toClose = append(toClose, entry)
			delete(m.clients, k)
		}
	}
	delete(m.lastErrors, serverID)
	m.mu.Unlock()
	for _, entry := range toClose {
		if entry.client != nil {
			entry.client.ShutdownAndClose()
		}
		m.notifyClientClosed(entry.client)
	}
	m.notifyStatusChanged()
}

// InstallServer downloads/installs an official server by ID and refreshes manager status.
func (m *Manager) InstallServer(ctx context.Context, serverID string, onProgress func(InstallProgress)) (string, error) {
	spec, ok := FindSpecByID(serverID, m.copyCustomSpecs())
	if !ok {
		return "", os.ErrNotExist
	}
	m.StopServer(serverID)
	resolved, err := InstallServer(ctx, spec, m.serversRootDir, onProgress)
	m.mu.Lock()
	if err != nil {
		m.lastErrors[serverID] = err.Error()
	} else {
		delete(m.lastErrors, serverID)
	}
	m.mu.Unlock()
	m.notifyStatusChanged()
	return resolved, err
}

// UninstallServer stops any running instance and deletes the isolated installation directory.
func (m *Manager) UninstallServer(serverID string) error {
	m.StopServer(serverID)
	err := UninstallServer(m.serversRootDir, serverID)
	m.notifyStatusChanged()
	return err
}

// SnapshotStatuses returns the live status of every built-in and enabled custom LSP server.
func (m *Manager) SnapshotStatuses() []ServerStatus {
	custom := m.copyCustomSpecs()
	specs := AllSpecs(custom)

	m.mu.RLock()
	runningByID := map[string][]string{}
	for _, entry := range m.clients {
		if entry != nil && entry.client != nil && !entry.client.IsClosed() {
			runningByID[entry.serverID] = append(runningByID[entry.serverID], entry.rootDir)
		}
	}
	errSnap := make(map[string]string, len(m.lastErrors))
	for k, v := range m.lastErrors {
		errSnap[k] = v
	}
	m.mu.RUnlock()

	out := make([]ServerStatus, 0, len(specs))
	for _, spec := range specs {
		st := DetectServerStatus(spec, m.serversRootDir)
		if roots := runningByID[spec.ID]; len(roots) > 0 {
			sort.Strings(roots)
			st.Running = true
			st.RunningRoots = roots
		}
		st.LastError = errSnap[spec.ID]
		out = append(out, st)
	}
	return out
}

// ShutdownAll cancels in-flight starts, cleanly stops every active language server, and reclaims all child processes.
// When permanentClose is true (Close), prevents any future server admission.
func (m *Manager) ShutdownAll() {
	m.shutdownAllInternal(false)
}

// Close permanently shuts down the manager on app exit so late goroutines can never admit new servers.
func (m *Manager) Close() {
	m.shutdownAllInternal(true)
}

func (m *Manager) shutdownAllInternal(permanent bool) {
	if permanent {
		m.closed.Store(true)
	}
	m.cancelInFlightStarts("")
	m.mu.Lock()
	entries := make([]*managedEntry, 0, len(m.clients))
	for k, entry := range m.clients {
		if entry != nil && entry.client != nil {
			entries = append(entries, entry)
		}
		delete(m.clients, k)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, ent := range entries {
		wg.Add(1)
		go func(e *managedEntry) {
			defer wg.Done()
			e.client.ShutdownAndClose()
			m.notifyClientClosed(e.client)
		}(ent)
	}
	wg.Wait()
	m.notifyStatusChanged()
}

// FindProjectRoot walks up from absPath's directory up to workspaceRoot looking for any root marker.
func FindProjectRoot(absPath, workspaceRoot string, markers []string) string {
	fileDir := filepath.Dir(filepath.Clean(absPath))
	wsClean := filepath.Clean(strings.TrimSpace(workspaceRoot))
	if wsClean == "." {
		wsClean = ""
	}
	wsKey := ""
	if wsClean != "" {
		wsKey = normalizeRootKey(wsClean)
	}
	if len(markers) > 0 {
		dir := fileDir
		for {
			for _, marker := range markers {
				if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
					return dir
				}
			}
			if wsKey != "" && normalizeRootKey(dir) == wsKey {
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if wsClean != "" {
		return wsClean
	}
	return fileDir
}

func buildPoolKey(spec ServerSpec, exeKey, rootDir string) string {
	normRoot := normalizeRootKey(rootDir)
	if exeKey != "" {
		return spec.ID + ":" + exeKey + "\x00" + normRoot
	}
	return spec.ID + "\x00" + normRoot
}

// normalizeRootKey produces a canonical project root key.
// On Windows, standard local drive/SMB paths are case-insensitive, whereas WSL Linux paths
// (`\\wsl.localhost\<distro>\...` / `\\wsl$\<distro>\...`) and POSIX paths MUST preserve exact case (#38).
func normalizeRootKey(dir string) string {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if runtime.GOOS != "windows" {
		return clean
	}
	slashed := strings.ReplaceAll(clean, `\`, "/")
	low := strings.ToLower(slashed)
	for _, prefix := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(low, prefix) {
			rest := slashed[len(prefix):]
			if distro, sub, hasSub := strings.Cut(rest, "/"); hasSub {
				return filepath.FromSlash(prefix + strings.ToLower(distro) + "/" + sub)
			}
			return filepath.FromSlash(prefix + strings.ToLower(rest))
		}
	}
	if strings.HasPrefix(clean, "/") && !strings.HasPrefix(clean, "//") {
		return clean
	}
	return strings.ToLower(clean)
}

func isLocalFilesystemPath(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "ssh://") || strings.HasPrefix(low, "untitled:") {
		return false
	}
	return true
}
