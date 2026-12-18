package ui

import (
	"context"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
)

// One recursive Windows notification covers an expanded root, including
// compact directory chains. A handle in every child would prevent renames
// of its ancestors. Only the displayed directory listings are read.
type sidebarWatch struct {
	cancel      context.CancelFunc
	done        chan struct{}
	root        string
	epoch       uint64
	includeGit  bool
	ready       bool
	unavailable bool
	dirs        map[string]bool
	busy        bool
	pending     map[string]bool
}

func (m *Module) stopSidebarWatches() {
	for root, w := range m.treeWatches {
		delete(m.treeWatches, root)
		w.cancel()
	}
}

func (m *Module) isDirDeletingPaused(dirPath string) bool {
	if len(m.codeWS.DeletingDirPaths) == 0 || strings.TrimSpace(dirPath) == "" {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	for paused := range m.codeWS.DeletingDirPaths {
		if equalPath(clean, paused) || isPathWithinRoot(clean, paused) || isPathWithinRoot(paused, clean) {
			return true
		}
	}
	return false
}

// isPathUnderActiveDeletion 线程安全地检查给定文件或目录路径是否正处于磁盘删除事务中（供主线程与后台编辑器落盘协程共用）。
func (m *Module) isPathUnderActiveDeletion(targetPath string) bool {
	if strings.TrimSpace(targetPath) == "" || codews.IsRemoteSSHURI(targetPath) {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	m.codeWS.deletingPathsMu.RLock()
	snap := m.codeWS.deletingPathsSnap
	m.codeWS.deletingPathsMu.RUnlock()
	for _, d := range snap {
		if isWorkspaceOccKeyWithinTarget(normalizeWorkspaceOccupancyDirKey(clean, ""), normalizeWorkspaceOccupancyDirKey(d, "")) {
			return true
		}
	}
	return false
}

func (m *Module) refreshDeletingPathsSnapshot() {
	m.codeWS.deletingPathsMu.Lock()
	if len(m.codeWS.DeletingDirPaths) == 0 {
		m.codeWS.deletingPathsSnap = nil
	} else {
		next := make([]string, 0, len(m.codeWS.DeletingDirPaths))
		for p := range m.codeWS.DeletingDirPaths {
			next = append(next, p)
		}
		m.codeWS.deletingPathsSnap = next
	}
	m.codeWS.deletingPathsMu.Unlock()
}

func (m *Module) pauseSidebarWatchesForDelete(targetDir string) []<-chan struct{} {
	return m.pauseSidebarWatchesForDeleteBatch([]string{targetDir})
}

func (m *Module) pauseSidebarWatchesForDeleteBatch(targetDirs []string) []<-chan struct{} {
	if m.codeWS.DeletingDirPaths == nil {
		m.codeWS.DeletingDirPaths = make(map[string]bool)
	}
	var cleaned []string
	for _, td := range targetDirs {
		if codews.IsRemoteSSHURI(td) {
			continue
		}
		c := filepath.Clean(strings.TrimSpace(td))
		if c == "" || c == "." {
			continue
		}
		m.codeWS.DeletingDirPaths[c] = true
		cleaned = append(cleaned, c)
	}
	m.refreshDeletingPathsSnapshot()
	if len(cleaned) == 0 {
		return nil
	}
	var doneChans []<-chan struct{}
	for root, w := range m.treeWatches {
		shouldStop := false
		for _, clean := range cleaned {
			if equalPath(root, clean) || isPathWithinRoot(root, clean) || isPathWithinRoot(clean, root) {
				shouldStop = true
				break
			}
		}
		if shouldStop {
			delete(m.treeWatches, root)
			w.cancel()
			if w.done != nil {
				doneChans = append(doneChans, w.done)
			}
		}
	}
	return doneChans
}

func (m *Module) resumeSidebarWatchesAfterDelete(targetDir string) {
	m.resumeSidebarWatchesAfterDeleteBatch([]string{targetDir})
}

func (m *Module) resumeSidebarWatchesAfterDeleteBatch(targetDirs []string) {
	if len(m.codeWS.DeletingDirPaths) > 0 {
		for _, td := range targetDirs {
			if codews.IsRemoteSSHURI(td) {
				continue
			}
			clean := filepath.Clean(strings.TrimSpace(td))
			delete(m.codeWS.DeletingDirPaths, clean)
		}
	}
	m.refreshDeletingPathsSnapshot()
	// 立即按当前已展开目录树缓存重新注册 ReadDirectoryChangesW 监听，确保删除失败未变更行列表时监听不会长期失活（#28）
	if !m.quitting && !m.isDemo() && m.shouldRunWorkspaceIOAsync() && len(m.codeWS.treeRowsCache.watchDirs) > 0 {
		m.syncSidebarWatches(m.codeWS.treeRowsCache.watchDirs)
	}
	m.sidebarRev.Bump()
}

func (m *Module) syncSidebarWatches(roots map[string]map[string]bool) {
	if m.quitting || m.isDemo() {
		return
	}
	if m.treeWatches == nil {
		m.treeWatches = make(map[string]*sidebarWatch)
	}
	includeGit := m.codeWS.Data.ShowHiddenFiles && m.codeWS.Data.ShowGitDir
	for root, w := range m.treeWatches {
		if len(roots[root]) == 0 || w.epoch != m.codeWS.WorkspaceEpoch || w.includeGit != includeGit || m.isDirDeletingPaused(root) {
			delete(m.treeWatches, root)
			w.cancel()
		}
	}
	for root, dirs := range roots {
		if m.isDirDeletingPaused(root) {
			continue
		}
		w := m.treeWatches[root]
		if w == nil {
			ctx, cancel := context.WithCancel(context.Background())
			w = &sidebarWatch{root: root, dirs: dirs, cancel: cancel, done: make(chan struct{}), epoch: m.codeWS.WorkspaceEpoch, includeGit: includeGit}
			m.treeWatches[root] = w
			go m.watchSidebarRoot(ctx, w)
			continue
		}
		prev := w.dirs
		w.dirs = dirs
		for dir := range dirs {
			if !prev[dir] {
				// A collapsed directory may have a snapshot from a previous visit.
				if _, cached := m.codeWS.DirCache[dir]; cached {
					w.request(dir)
					m.refreshWatchedGitStatus(m.effectiveGitRootForPath(root, dir))
				}
			}
		}
		m.startSidebarRead(w)
	}
}

// Windows also reports writes made by WSL through /mnt/<drive>. Keep the
// original path for lookups, metadata and case-sensitive WSL tree keys.
func sidebarNotificationRoot(root string) string {
	if _, unix, ok := envscan.ToWSLUnixPath(root); ok {
		if win, ok := termkit.WSLToWindowsPath(unix); ok {
			return win
		}
	}
	return root
}

func (m *Module) watchSidebarRoot(ctx context.Context, w *sidebarWatch) {
	defer close(w.done)
	opts := mygo.FileWatchOptions{
		Recursive: true, HintsOnly: true,
		Debounce: 120 * time.Millisecond, MaxDelay: 600 * time.Millisecond,
		Ignore: func(p string, _ bool) bool { return !w.includeGit && strings.EqualFold(path.Base(p), ".git") },
	}
	notify := func(events []mygo.FileEvent, unavailable bool) {
		if ctx.Err() != nil {
			return
		}
		m.updateUI(func() {
			uikit.MarkScopedUpdate()
			if !m.currentSidebarWatch(w) {
				return
			}
			w.unavailable = unavailable
			m.sidebarDirectoriesChanged(w, events)
		})
	}
	root := sidebarNotificationRoot(w.root)
	for delay := time.Second; ctx.Err() == nil; delay = min(30*time.Second, delay*2) {
		watcher, err := mygo.WatchFiles(ctx, root, opts)
		if err == nil {
			// Reconcile after enrollment to close the gap between initial load
			// and the first notification, including when returning from the tray.
			notify(nil, false)
			for {
				events, err := watcher.Next(ctx)
				if err != nil {
					break
				}
				notify(events, false)
				delay = time.Second
			}
			_ = watcher.Close()
			<-watcher.Done()
		}
		if ctx.Err() != nil {
			return
		}
		// A directory can disappear during a checkout and return at the same path.
		notify(nil, true)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (m *Module) currentSidebarWatch(w *sidebarWatch) bool {
	return !m.quitting && m.treeWatches[w.root] == w && w.epoch == m.codeWS.WorkspaceEpoch
}

func (w *sidebarWatch) request(dir string) {
	if w.pending == nil {
		w.pending = make(map[string]bool)
	}
	w.pending[dir] = true
}

func (m *Module) sidebarDirectoriesChanged(w *sidebarWatch, events []mygo.FileEvent) {
	// Invalidate badge summaries even for writes that leave the size and
	// name unchanged. A burst within one repository needs only one probe.
	repos := make(map[string]bool)
	hints := make(map[string]bool, len(events))
	all := len(events) == 0
	for _, event := range events {
		dir := filepath.Join(w.root, filepath.FromSlash(event.Path))
		if event.Path == "." {
			all = true
		} else {
			hints[codews.PathKey(dir)] = true
		}
		if !strings.Contains("/"+strings.ToLower(event.Path)+"/", "/.git/") {
			repos[m.effectiveGitRootForPath(w.root, dir)] = true
		}
	}
	// A hint for a parent covers its children, including on native overflow.
	// Walk directory ancestors instead of comparing every path with every hint.
	for dir := range w.dirs {
		if all || sidebarHintCovers(hints, dir) {
			w.request(dir)
			if m.codeWS.DirMetaCache[codews.PathKey(dir)].HasGit && (len(events) > 0 || !w.ready) {
				repos[dir] = true
			}
		}
	}
	w.ready = true
	for repo := range repos {
		m.refreshWatchedGitStatus(repo)
	}
	m.startSidebarRead(w)
}

func sidebarHintCovers(hints map[string]bool, dir string) bool {
	for key := codews.PathKey(dir); key != ""; {
		if hints[key] {
			return true
		}
		i := strings.LastIndexByte(key, '/')
		if i < 0 {
			break
		}
		key = key[:i]
	}
	return false
}

func (m *Module) refreshWatchedGitStatus(repo string) {
	if m.isDirDeletingPaused(repo) {
		return
	}
	g := m.ensureGitUI()
	key := normalizeGitFolderKey(repo)
	g.statusMu.Lock()
	entry := g.StatusCache[key]
	if entry == nil || !entry.Loading && !entry.Status.IsRepo && !m.codeWS.DirMetaCache[codews.PathKey(repo)].HasGit {
		g.statusMu.Unlock()
		return
	}
	next := *entry
	next.LoadedAt = time.Time{}
	next.refreshAgain = next.Loading
	g.StatusCache[key] = &next
	g.statusMu.Unlock()
	if !next.Loading {
		m.refreshGitStatusAsyncOpts(repo, false, true)
	}
}

type sidebarListing struct {
	dir           string
	entries       []codews.DirEntry
	meta          codews.DirMeta
	err           string
	loaded        bool
	ignoreChanged bool
}

func sidebarIgnoreFile(entries []codews.DirEntry) codews.DirEntry {
	for _, entry := range entries {
		if entry.Name == ".gitignore" {
			return entry
		}
	}
	return codews.DirEntry{}
}

func readSidebarListing(dir string, includeGit bool) sidebarListing {
	entries, meta, err := codews.ListDirEntriesWithMeta(dir, includeGit)
	item := sidebarListing{dir: dir, entries: entries, meta: meta}
	if err != nil {
		item.err = err.Error()
	}
	return item
}

func (m *Module) startSidebarRead(w *sidebarWatch) {
	if w.busy || len(w.pending) == 0 {
		return
	}
	batch := make([]sidebarListing, 0, len(w.pending))
	for dir := range w.pending {
		if !w.dirs[dir] {
			continue
		}
		entries, loaded := m.codeWS.DirCache[dir]
		batch = append(batch, sidebarListing{dir: dir, entries: entries, loaded: loaded, meta: m.codeWS.DirMetaCache[codews.PathKey(dir)], err: m.codeWS.DirErrors[dir]})
	}
	w.pending = nil
	if len(batch) == 0 {
		return
	}
	w.busy = true
	gen := m.codeWS.DirCacheGen
	go func() {
		changed := batch[:0]
		for _, old := range batch {
			select {
			case <-w.done:
				return
			default:
			}
			next := readSidebarListing(old.dir, w.includeGit)
			if !old.loaded || old.err != next.err || old.meta != next.meta || !slices.Equal(old.entries, next.entries) {
				next.ignoreChanged = old.loaded && sidebarIgnoreFile(old.entries) != sidebarIgnoreFile(next.entries)
				changed = append(changed, next)
			}
		}
		m.updateUI(func() {
			uikit.MarkScopedUpdate()
			if !m.currentSidebarWatch(w) {
				return
			}
			w.busy = false
			updated := false
			ignoreChanged := false
			for _, entry := range changed {
				if !w.dirs[entry.dir] {
					continue
				}
				if gen != m.codeWS.DirCacheGen {
					w.request(entry.dir)
					continue
				}
				m.applySidebarListing(entry)
				ignoreChanged = ignoreChanged || entry.ignoreChanged
				updated = true
			}
			if updated {
				if ignoreChanged {
					m.invalidateGitIgnoreCache()
				}
				m.codeWS.TreeRevision++
				m.codeWS.scopeCacheValid = false
				m.bumpFromAsync(&m.sidebarRev, &m.dockRev)
			}
			m.startSidebarRead(w)
		})
	}()
}

func (m *Module) applySidebarListing(item sidebarListing) {
	dir := item.dir
	delete(m.codeWS.DirLoading, dir)
	m.codeWS.DirCache[dir] = item.entries
	key := codews.PathKey(dir)
	delete(m.codeWS.DirMetaLoading, key)
	if item.err != "" {
		m.codeWS.DirErrors[dir] = item.err
		delete(m.codeWS.DirMetaCache, key)
		if m.codeWS.DirMetaFailed == nil {
			m.codeWS.DirMetaFailed = map[string]bool{}
		}
		m.codeWS.DirMetaFailed[key] = true
		return
	}
	delete(m.codeWS.DirErrors, dir)
	delete(m.codeWS.DirMetaFailed, key)
	if m.codeWS.DirMetaCache == nil {
		m.codeWS.DirMetaCache = map[string]codews.DirMeta{}
	}
	m.codeWS.DirMetaCache[key] = item.meta
}
