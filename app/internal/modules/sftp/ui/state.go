package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	sftpfs "agent_deck/internal/modules/sftp"
)

// sftpDualBookmark persists frequently used local or remote directories in <dataDir>/config/sftp_bookmarks.json.
type sftpDualBookmark struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SourceType string `json:"sourceType"` // "local" | "ssh"
	HostID     string `json:"hostId,omitempty"`
	Path       string `json:"path"`
	CreatedAt  int64  `json:"createdAt"`
}

// sftpDualCachedRow stores precomputed display and sort keys for a single dual-pane SFTP entry.
type sftpDualCachedRow struct {
	Entry     sftpfs.Entry
	DispName  string
	LowerName string
	SizeTxt   string
	PermTxt   string
	MtimeTxt  string
}

// sftpDualListCache caches filtered/sorted/formatted dual-pane rows by monotonic EntriesRev and view params.
type sftpDualListCache struct {
	valid      bool
	entriesRev uint64
	rawLen     int
	filter     string
	showHidden bool
	sortBy     string
	sortDesc   bool
	rows       []sftpDualCachedRow
	entries    []sftpfs.Entry
}

// sftpDualPaneState holds state for either the left or right pane (supporting Local Disk or any SSH host).
type sftpDualPaneState struct {
	Side          string // "left" | "right"
	SourceType    string // "local" | "ssh"
	HostID        string
	Path          string
	PathInput     string
	EditingPath   bool
	Entries       []sftpfs.Entry
	EntriesRev    uint64
	listCache     sftpDualListCache
	Selected      map[string]bool
	Filter        string
	ShowHidden    bool
	SortBy        string // "name" | "size" | "mtime"
	SortDesc      bool
	Loading       bool
	Connecting    bool
	ErrMsg        string
	LoadSeq       uint64
	Initialized   bool
	SearchOpen    bool
	SearchQuery   string
	SearchContent bool
	SearchLoading bool
	SearchHits    []sftpfs.RemoteSearchHit
	SearchErr     string
	SearchSeq     uint64
}

type sftpDualModalState struct {
	Open        bool
	Kind        string // "chmod" | "compress" | "mkdir" | "newfile" | "rename" | "bookmark"
	Side        string // "left" | "right"
	TargetPaths []string
	Value       string
	Format      string // "tar.gz" | "zip" | "tar"
	ErrMsg      string
	Busy        bool
}

type remoteSaveConflictModalState struct {
	Open        bool
	HostID      string
	HostName    string
	RemotePath  string
	LoadedMtime time.Time
	RemoteMtime time.Time
	CloseAfter  bool
	OnForceSave func(closeAfter bool)
}

type extEditConflictModalState struct {
	Open     bool
	Conflict sftpfs.ExternalEditConflict
	Busy     bool
	ErrMsg   string
}

// sftpDualUIState owns all UI state for the standalone dual-pane SFTP workspace.
type sftpDualUIState struct {
	Left       sftpDualPaneState
	Right      sftpDualPaneState
	SplitRatio float32

	QueueOpen      bool
	QueueFilter    string // "all" | "active" | "failed"
	ConflictPolicy sftpfs.ConflictPolicy
	ResumeEnabled  bool
	PackSmallFiles bool
	VerifySHA256   bool
	DemoTransfers  []sftpfs.TransferItem

	Bookmarks       []sftpDualBookmark
	BookmarksRev    uint64
	BookmarksLoaded bool
	BookmarksOpen   string // "" | "left" | "right"

	Modal                sftpDualModalState
	RemoteConflictModal  remoteSaveConflictModalState
	ExtEditConflictModal extEditConflictModalState
	ExtEditSessions      []sftpfs.ExternalEditSession
	ExtEditRev           uint64

	demoHosts     []sshcore.HostProfile
	demoSFTPDirs  map[string][]sftpfs.Entry
	demoSFTPFiles map[string]string
}

type dualBreadcrumb struct {
	Label string
	Path  string
}

type workspaceFolderMounter interface {
	AddWorkspaceFolder(dir string)
}

func (m *Module) ensureState() *sftpDualUIState {
	if m.dual != nil {
		return m.dual
	}
	leftDir := m.defaultLocalSFTPDir()
	rightType := "local"
	rightHostID := ""
	rightPath := leftDir

	hosts := m.sshHosts()
	if len(hosts) > 0 {
		rightType = "ssh"
		rightHostID = hosts[0].ID
		if m.isDemo() {
			rightPath = "/home/deploy"
		} else {
			rightPath = "~"
		}
	}

	opts := sftpfs.DefaultTransferOptions()
	if m.xferQueue != nil {
		opts = m.xferQueue.DefaultOptions()
	}

	st := &sftpDualUIState{
		Left: sftpDualPaneState{
			Side:       "left",
			SourceType: "local",
			Path:       leftDir,
			PathInput:  leftDir,
			Selected:   map[string]bool{},
			SortBy:     "name",
		},
		Right: sftpDualPaneState{
			Side:       "right",
			SourceType: rightType,
			HostID:     rightHostID,
			Path:       rightPath,
			PathInput:  rightPath,
			Selected:   map[string]bool{},
			SortBy:     "name",
		},
		SplitRatio:     50,
		QueueOpen:      true,
		QueueFilter:    "all",
		ConflictPolicy: opts.Conflict,
		ResumeEnabled:  opts.Resume,
		PackSmallFiles: opts.PackSmallFiles,
		VerifySHA256:   opts.VerifySHA256,
		demoSFTPDirs:   map[string][]sftpfs.Entry{},
		demoSFTPFiles:  map[string]string{},
	}
	m.dual = st
	return st
}

func (m *Module) seedDemoData() {
	now := time.Now()
	d := m.ensureState()

	d.demoHosts = []sshcore.HostProfile{
		{
			ID:       "ssh-gpu-01",
			Name:     "prod-gpu-01",
			Protocol: sshcore.ProtocolSSH,
			Host:     "10.24.0.11",
			Port:     22,
			User:     "deploy",
			EnvTier:  "prod",
			OSFamily: "ubuntu",
		},
		{
			ID:       "ssh-gpu-02",
			Name:     "prod-gpu-02",
			Protocol: sshcore.ProtocolSSH,
			Host:     "10.24.0.12",
			Port:     22,
			User:     "deploy",
			EnvTier:  "prod",
			OSFamily: "ubuntu",
		},
		{
			ID:       "ssh-api-01",
			Name:     "staging-api-01",
			Protocol: sshcore.ProtocolSSH,
			Host:     "10.24.1.20",
			Port:     22,
			User:     "ops",
			EnvTier:  "staging",
			OSFamily: "debian",
		},
	}

	d.demoSFTPDirs = map[string][]sftpfs.Entry{
		"/home/deploy": {
			{Name: ".claude", Path: "/home/deploy/.claude", IsDir: true, Mode: 0o755, ModTime: now.Add(-2 * time.Hour)},
			{Name: ".codex", Path: "/home/deploy/.codex", IsDir: true, Mode: 0o755, ModTime: now.Add(-4 * time.Hour)},
			{Name: "projects", Path: "/home/deploy/projects", IsDir: true, Mode: 0o755, ModTime: now.Add(-25 * time.Minute)},
			{Name: "deploy.sh", Path: "/home/deploy/deploy.sh", Size: 1842, Mode: 0o755, ModTime: now.Add(-1 * time.Hour)},
			{Name: "docker-compose.yml", Path: "/home/deploy/docker-compose.yml", Size: 2490, Mode: 0o644, ModTime: now.Add(-3 * time.Hour)},
		},
		"/home/deploy/.claude": {
			{Name: "settings.json", Path: "/home/deploy/.claude/settings.json", Size: 428, Mode: 0o600, ModTime: now.Add(-15 * time.Minute)},
			{Name: "CLAUDE.md", Path: "/home/deploy/.claude/CLAUDE.md", Size: 912, Mode: 0o644, ModTime: now.Add(-2 * time.Hour)},
		},
		"/home/deploy/projects": {
			{Name: "inference-api", Path: "/home/deploy/projects/inference-api", IsDir: true, Mode: 0o755, ModTime: now.Add(-10 * time.Minute)},
			{Name: "Makefile", Path: "/home/deploy/projects/Makefile", Size: 760, Mode: 0o644, ModTime: now.Add(-40 * time.Minute)},
		},
	}
	d.demoSFTPFiles = map[string]string{
		"/home/deploy/.claude/settings.json": "{\n  \"model\": \"claude-sonnet-4-5-20250929\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"http://127.0.0.1:18787/proxy/claude\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"agentdeck-gateway\"\n  }\n}\n",
		"/home/deploy/docker-compose.yml":    "services:\n  vllm:\n    image: vllm/vllm-openai:latest\n    ports:\n      - \"127.0.0.1:8000:8000\"\n    deploy:\n      resources:\n        reservations:\n          devices:\n            - capabilities: [gpu]\n",
		"/home/deploy/deploy.sh":             "#!/usr/bin/env bash\nset -euo pipefail\ndocker compose pull && docker compose up -d\n",
	}

	d.DemoTransfers = []sftpfs.TransferItem{
		{
			ID:         "demo-xfer-1",
			HostID:     "ssh-gpu-01",
			HostName:   "prod-gpu-01",
			Direction:  sftpfs.DirectionUpload,
			LocalPath:  `C:\Users\demo\workspace\agent_deck\docker-compose.yml`,
			RemotePath: "/home/deploy/docker-compose.yml",
			FileName:   "docker-compose.yml",
			TotalBytes: 2490,
			DoneBytes:  2490,
			State:      sftpfs.StateCompleted,
			StartedAt:  now.Add(-3 * time.Minute),
			FinishedAt: now.Add(-3*time.Minute + 420*time.Millisecond),
		},
		{
			ID:          "demo-xfer-2",
			HostID:      "ssh-gpu-01",
			HostName:    "prod-gpu-01",
			DstHostID:   "ssh-gpu-02",
			DstHostName: "prod-gpu-02",
			Direction:   sftpfs.DirectionRemoteCopy,
			LocalPath:   "/home/deploy/deploy.sh",
			RemotePath:  "/home/deploy/deploy.sh",
			FileName:    "deploy.sh",
			TotalBytes:  1842,
			DoneBytes:   1842,
			State:       sftpfs.StateCompleted,
			StartedAt:   now.Add(-90 * time.Second),
			FinishedAt:  now.Add(-89 * time.Second),
		},
	}

	d.Bookmarks = []sftpDualBookmark{
		{ID: "demo-bm-local", Name: "workspace", SourceType: "local", Path: `C:\Users\demo\workspace`, CreatedAt: now.UnixMilli()},
		{ID: "demo-bm-claude", Name: ".claude", SourceType: "ssh", HostID: "ssh-gpu-01", Path: "/home/deploy/.claude", CreatedAt: now.UnixMilli()},
		{ID: "demo-bm-proj", Name: "projects", SourceType: "ssh", HostID: "ssh-gpu-01", Path: "/home/deploy/projects", CreatedAt: now.UnixMilli()},
	}
	d.BookmarksRev++
	d.BookmarksLoaded = true

	localDir := `C:\Users\demo\workspace`
	d.Left = sftpDualPaneState{
		Side:        "left",
		SourceType:  "local",
		Path:        localDir,
		PathInput:   localDir,
		Entries:     demoLocalSFTPEntries(localDir),
		EntriesRev:  1,
		Selected:    map[string]bool{},
		SortBy:      "name",
		Initialized: true,
	}

	rightEntries := make([]sftpfs.Entry, len(d.demoSFTPDirs["/home/deploy"]))
	copy(rightEntries, d.demoSFTPDirs["/home/deploy"])
	d.Right = sftpDualPaneState{
		Side:        "right",
		SourceType:  "ssh",
		HostID:      "ssh-gpu-01",
		Path:        "/home/deploy",
		PathInput:   "/home/deploy",
		Entries:     rightEntries,
		EntriesRev:  1,
		Selected:    map[string]bool{},
		SortBy:      "name",
		Initialized: true,
	}
}

func (m *Module) defaultLocalSFTPDir() string {
	if m.isDemo() {
		return `C:\Users\demo\workspace`
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return home
	}
	return "."
}

func (m *Module) dualPaneBySide(side string) (*sftpDualPaneState, *sftpDualPaneState) {
	d := m.ensureState()
	if side == "right" {
		return &d.Right, &d.Left
	}
	return &d.Left, &d.Right
}

func (m *Module) dualPaneSourceLabel(pane *sftpDualPaneState) string {
	if pane == nil || pane.SourceType == "local" {
		return i18n.T("t_sftp_source_local")
	}
	if h, ok := m.findSSHHost(pane.HostID); ok {
		return h.Name
	}
	return firstNonEmpty(pane.HostID, i18n.T("t_sftp_source_ssh"))
}

func (m *Module) isDualSSHHostConnected(hostID string) bool {
	if hostID == "" {
		return false
	}
	if m.isDemo() {
		return true
	}
	pool := m.sshPool()
	if pool == nil {
		return false
	}
	_, ok := pool.GetActiveLease(hostID)
	return ok
}

func (m *Module) applyRoutePayload(rp RoutePayload) {
	side := strings.ToLower(strings.TrimSpace(rp.Side))
	srcType := strings.ToLower(strings.TrimSpace(rp.SourceType))
	hostID := strings.TrimSpace(rp.HostID)
	targetPath := firstNonEmpty(rp.RemotePath, rp.Path)

	if srcType == "" {
		if hostID != "" {
			srcType = "ssh"
		} else {
			srcType = "local"
		}
	}
	if side != "left" && side != "right" {
		if srcType == "ssh" {
			side = "right"
		} else {
			side = "left"
		}
	}

	pane, _ := m.dualPaneBySide(side)
	pane.SourceType = srcType
	pane.HostID = hostID
	pane.Selected = map[string]bool{}
	pane.EditingPath = false
	pane.SearchOpen = false
	pane.SearchHits = nil
	pane.SearchErr = ""
	pane.ErrMsg = ""
	pane.Initialized = true

	if srcType == "local" {
		dir := firstNonEmpty(targetPath, m.defaultLocalSFTPDir())
		pane.Path = dir
		pane.PathInput = dir
		m.loadDualSFTPPaneAsync(pane, dir)
		return
	}

	remoteDir := targetPath
	if remoteDir == "" {
		if m.isDemo() {
			remoteDir = "/home/deploy"
		} else {
			remoteDir = "~"
		}
	}
	pane.Path = remoteDir
	pane.PathInput = remoteDir
	if m.isDualSSHHostConnected(hostID) {
		m.loadDualSFTPPaneAsync(pane, remoteDir)
	} else {
		m.connectDualSFTPHostAsync(pane, hostID)
	}
	m.paneRev(pane).Bump()
}

func (m *Module) refreshSFTPDualPanesForHost(hostID string) {
	if m.dual == nil || hostID == "" {
		return
	}
	if m.dual.Left.SourceType == "ssh" && m.dual.Left.HostID == hostID {
		m.loadDualSFTPPaneAsync(&m.dual.Left, m.dual.Left.Path)
	}
	if m.dual.Right.SourceType == "ssh" && m.dual.Right.HostID == hostID {
		m.loadDualSFTPPaneAsync(&m.dual.Right, m.dual.Right.Path)
	}
}

func (m *Module) ensureDualPaneInitialized(pane *sftpDualPaneState) {
	if pane == nil || pane.Initialized || pane.Loading {
		return
	}
	pane.Initialized = true
	m.loadDualSFTPPaneAsync(pane, pane.Path)
}

func (m *Module) initDualPaneSilent(pane *sftpDualPaneState) {
	if pane == nil || pane.Initialized || pane.Loading {
		return
	}
	pane.Initialized = true
	m.loadDualSFTPPane(pane, pane.Path, false)
}

func (m *Module) switchDualPaneSource(pane *sftpDualPaneState, srcType, hostID string) {
	if pane == nil {
		return
	}
	pane.SourceType = srcType
	pane.HostID = hostID
	pane.Selected = map[string]bool{}
	pane.EditingPath = false
	pane.SearchOpen = false
	pane.SearchHits = nil
	pane.SearchErr = ""
	pane.ErrMsg = ""
	pane.Initialized = true

	if srcType == "local" {
		dir := m.defaultLocalSFTPDir()
		pane.Path = dir
		pane.PathInput = dir
		m.loadDualSFTPPaneAsync(pane, dir)
		return
	}

	targetDir := "~"
	if m.isDemo() {
		targetDir = "/home/deploy"
	}
	pane.Path = targetDir
	pane.PathInput = targetDir
	if m.isDualSSHHostConnected(hostID) {
		m.loadDualSFTPPaneAsync(pane, targetDir)
	} else {
		m.connectDualSFTPHostAsync(pane, hostID)
	}
	m.paneRev(pane).Bump()
}

func (m *Module) swapDualPanes() {
	d := m.ensureState()
	d.Left, d.Right = d.Right, d.Left
	d.Left.Side = "left"
	d.Right.Side = "right"
	m.localRev.Bump()
	m.remoteRev.Bump()
}

func (m *Module) connectDualSFTPHostAsync(pane *sftpDualPaneState, hostID string) {
	if pane == nil || hostID == "" {
		return
	}
	if m.isDemo() {
		m.loadDualSFTPPaneAsync(pane, firstNonEmpty(pane.Path, "/home/deploy"))
		return
	}
	pool := m.sshPool()
	if pool == nil {
		pane.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		m.paneRev(pane).Bump()
		return
	}
	prof, ok := m.findSSHHost(hostID)
	if !ok {
		pane.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		m.paneRev(pane).Bump()
		return
	}
	pane.LoadSeq++
	seq := pane.LoadSeq
	pane.Connecting = true
	pane.ErrMsg = ""
	m.paneRev(pane).Bump()
	uikit.BumpChrome()
	baseCtx := m.baseContext()
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		_, err := pool.Acquire(ctx, prof)
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if pane.LoadSeq != seq || pane.SourceType != "ssh" || pane.HostID != hostID {
				uikit.MarkScopedUpdate()
				return
			}
			pane.Connecting = false
			uikit.BumpChrome()
			if err != nil {
				pane.ErrMsg = i18n.FormatError(err)
				m.paneRev(pane).Bump()
				m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.FormatError(err), "error")
				return
			}
			m.loadDualSFTPPaneAsync(pane, firstNonEmpty(pane.Path, "~"))
		})
	}()
}

func (m *Module) loadDualSFTPPaneAsync(pane *sftpDualPaneState, targetPath string) {
	m.loadDualSFTPPane(pane, targetPath, true)
}

func (m *Module) loadDualSFTPPane(pane *sftpDualPaneState, targetPath string, bumpSync bool) {
	if pane == nil {
		return
	}
	notifySync := func(chrome bool) {
		if !bumpSync {
			return
		}
		m.paneRev(pane).Bump()
		if chrome {
			uikit.BumpChrome()
		}
	}
	pane.LoadSeq++
	seq := pane.LoadSeq
	pane.ErrMsg = ""
	pane.Selected = map[string]bool{}

	if pane.SourceType == "local" {
		dir := strings.TrimSpace(targetPath)
		if dir == "" {
			dir = m.defaultLocalSFTPDir()
		}
		if m.isDemo() {
			pane.Loading = false
			pane.Path = dir
			pane.PathInput = dir
			pane.Entries = demoLocalSFTPEntries(dir)
			pane.EntriesRev++
			notifySync(false)
			return
		}
		pane.Loading = true
		notifySync(true)
		baseCtx := m.baseContext()
		go func() {
			if baseCtx.Err() != nil {
				return
			}
			clean := filepath.Clean(dir)
			des, err := os.ReadDir(clean)
			var entries []sftpfs.Entry
			if err == nil {
				entries = make([]sftpfs.Entry, 0, len(des))
				for _, de := range des {
					info, ierr := de.Info()
					if ierr != nil {
						continue
					}
					entries = append(entries, sftpfs.Entry{
						Name:    de.Name(),
						Path:    filepath.Join(clean, de.Name()),
						Size:    info.Size(),
						Mode:    info.Mode(),
						ModTime: info.ModTime(),
						IsDir:   de.IsDir(),
					})
				}
			}
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				if pane.LoadSeq != seq || pane.SourceType != "local" {
					uikit.MarkScopedUpdate()
					return
				}
				pane.Loading = false
				uikit.BumpChrome()
				if err != nil {
					pane.ErrMsg = i18n.FormatError(err)
					m.paneRev(pane).Bump()
					return
				}
				pane.Path = clean
				pane.PathInput = clean
				pane.Entries = entries
				pane.EntriesRev++
				pane.ErrMsg = ""
				m.paneRev(pane).Bump()
			})
		}()
		return
	}

	// Remote SSH directory listing
	hostID := pane.HostID
	if hostID == "" {
		pane.Entries = nil
		pane.EntriesRev++
		pane.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		notifySync(false)
		return
	}
	if m.isDemo() {
		d := m.ensureState()
		pane.Loading = false
		resolved := sftpfs.ResolvePath(firstNonEmpty(targetPath, "/home/deploy"), "/home/deploy")
		pane.Path = resolved
		pane.PathInput = resolved
		if entries, ok := d.demoSFTPDirs[resolved]; ok {
			copied := make([]sftpfs.Entry, len(entries))
			copy(copied, entries)
			pane.Entries = copied
		} else {
			base := d.demoSFTPDirs["/home/deploy"]
			copied := make([]sftpfs.Entry, len(base))
			copy(copied, base)
			pane.Entries = copied
		}
		pane.EntriesRev++
		notifySync(false)
		return
	}

	pool := m.sshPool()
	if pool == nil || m.sftpMgr == nil {
		pane.Loading = false
		pane.Entries = nil
		pane.EntriesRev++
		pane.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		notifySync(false)
		return
	}
	lease, ok := pool.GetActiveLease(hostID)
	if !ok {
		pane.Loading = false
		pane.Entries = nil
		pane.EntriesRev++
		pane.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		notifySync(false)
		return
	}
	pane.Loading = true
	notifySync(true)
	sftpMgr := m.sftpMgr
	baseCtx := m.baseContext()
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 12*time.Second)
		defer cancel()
		resolved, entries, err := sftpMgr.ListDir(ctx, lease, firstNonEmpty(targetPath, "~"))
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if pane.LoadSeq != seq || pane.SourceType != "ssh" || pane.HostID != hostID {
				uikit.MarkScopedUpdate()
				return
			}
			pane.Loading = false
			uikit.BumpChrome()
			if err != nil {
				pane.ErrMsg = i18n.FormatError(err)
				m.paneRev(pane).Bump()
				return
			}
			pane.Path = resolved
			pane.PathInput = resolved
			pane.Entries = entries
			pane.EntriesRev++
			pane.ErrMsg = ""
			m.paneRev(pane).Bump()
		})
	}()
}

func demoLocalSFTPEntries(dir string) []sftpfs.Entry {
	now := time.Now()
	clean := strings.TrimRight(dir, `/\`)
	if clean == "" {
		clean = `C:\Users\demo\workspace`
	}
	return []sftpfs.Entry{
		{Name: ".env.local", Path: clean + `\.env.local`, Size: 312, Mode: 0o600, ModTime: now.Add(-12 * time.Minute)},
		{Name: "agent_deck", Path: clean + `\agent_deck`, IsDir: true, Mode: 0o755, ModTime: now.Add(-5 * time.Minute)},
		{Name: "scripts", Path: clean + `\scripts`, IsDir: true, Mode: 0o755, ModTime: now.Add(-1 * time.Hour)},
		{Name: "docker-compose.yml", Path: clean + `\docker-compose.yml`, Size: 2490, Mode: 0o644, ModTime: now.Add(-20 * time.Minute)},
		{Name: "README.md", Path: clean + `\README.md`, Size: 4280, Mode: 0o644, ModTime: now.Add(-3 * time.Hour)},
		{Name: "release_bundle.tar.gz", Path: clean + `\release_bundle.tar.gz`, Size: 1482040, Mode: 0o644, ModTime: now.Add(-6 * time.Hour)},
	}
}

func (m *Module) dualPaneParentPath(pane *sftpDualPaneState) string {
	if pane == nil {
		return ""
	}
	if pane.SourceType == "local" {
		clean := filepath.Clean(strings.TrimSpace(pane.Path))
		if clean == "" || clean == "." {
			return pane.Path
		}
		// 保留 Windows 盘符根目录（如 C:\）尾部反斜杠，避免 TrimRight 后 filepath.Dir("C:") 退化成 "C:."
		if len(clean) == 2 && clean[1] == ':' {
			return clean + `\`
		}
		parent := filepath.Dir(clean)
		if parent == "" || parent == "." {
			return pane.Path
		}
		return parent
	}
	clean := path.Clean(firstNonEmpty(pane.Path, "/"))
	if clean == "/" || clean == "." {
		return "/"
	}
	parent := path.Dir(clean)
	if parent == "." {
		return "/"
	}
	return parent
}

func dualPaneBreadcrumbs(pane *sftpDualPaneState) []dualBreadcrumb {
	if pane == nil || strings.TrimSpace(pane.Path) == "" {
		return nil
	}
	if pane.SourceType == "ssh" {
		clean := path.Clean("/" + strings.TrimPrefix(pane.Path, "/"))
		crumbs := []dualBreadcrumb{{Label: "/", Path: "/"}}
		if clean == "/" {
			return crumbs
		}
		parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
		cur := ""
		for _, seg := range parts {
			if seg == "" {
				continue
			}
			cur += "/" + seg
			crumbs = append(crumbs, dualBreadcrumb{Label: seg, Path: cur})
		}
		return crumbs
	}

	slash := filepath.ToSlash(filepath.Clean(pane.Path))
	if strings.HasPrefix(slash, "/") {
		crumbs := []dualBreadcrumb{{Label: "/", Path: "/"}}
		parts := strings.Split(strings.TrimPrefix(slash, "/"), "/")
		cur := ""
		for _, seg := range parts {
			if seg == "" {
				continue
			}
			cur += "/" + seg
			crumbs = append(crumbs, dualBreadcrumb{Label: uikit.DisplayFileName(seg), Path: cur})
		}
		return crumbs
	}
	parts := strings.Split(slash, "/")
	crumbs := make([]dualBreadcrumb, 0, len(parts))
	cur := ""
	for i, seg := range parts {
		if seg == "" {
			continue
		}
		if i == 0 {
			cur = seg + `\`
			crumbs = append(crumbs, dualBreadcrumb{Label: uikit.DisplayFileName(seg), Path: cur})
		} else {
			cur = filepath.Join(cur, seg)
			crumbs = append(crumbs, dualBreadcrumb{Label: uikit.DisplayFileName(seg), Path: cur})
		}
	}
	return crumbs
}

func cachedDualPaneRows(pane *sftpDualPaneState) []sftpDualCachedRow {
	if pane == nil || len(pane.Entries) == 0 {
		if pane != nil {
			pane.listCache = sftpDualListCache{
				valid:      true,
				entriesRev: pane.EntriesRev,
				rawLen:     0,
				filter:     pane.Filter,
				showHidden: pane.ShowHidden,
				sortBy:     pane.SortBy,
				sortDesc:   pane.SortDesc,
			}
		}
		return nil
	}
	c := &pane.listCache
	if c.valid &&
		c.entriesRev == pane.EntriesRev &&
		c.rawLen == len(pane.Entries) &&
		c.filter == pane.Filter &&
		c.showHidden == pane.ShowHidden &&
		c.sortBy == pane.SortBy &&
		c.sortDesc == pane.SortDesc {
		return c.rows
	}

	q := strings.ToLower(strings.TrimSpace(pane.Filter))
	rows := make([]sftpDualCachedRow, 0, len(pane.Entries))
	for _, ent := range pane.Entries {
		if !pane.ShowHidden && strings.HasPrefix(ent.Name, ".") {
			continue
		}
		disp := uikit.DisplayFileName(ent.Name)
		lowerName := strings.ToLower(ent.Name)
		if q != "" {
			if !strings.Contains(lowerName, q) && (disp == ent.Name || !strings.Contains(strings.ToLower(disp), q)) {
				continue
			}
		}
		sizeTxt := "-"
		if !ent.IsDir {
			sizeTxt = formatCompactBytes(ent.Size)
		}
		permTxt := "-"
		if ent.Mode != 0 {
			permTxt = sftpfs.FormatPOSIXOctalMode(ent.Mode)
		}
		mtimeTxt := "-"
		if !ent.ModTime.IsZero() {
			mtimeTxt = ent.ModTime.Format("01-02 15:04")
		}
		rows = append(rows, sftpDualCachedRow{
			Entry:     ent,
			DispName:  disp,
			LowerName: lowerName,
			SizeTxt:   sizeTxt,
			PermTxt:   permTxt,
			MtimeTxt:  mtimeTxt,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Entry.IsDir != rows[j].Entry.IsDir {
			return rows[i].Entry.IsDir
		}
		var cmp int
		switch pane.SortBy {
		case "size":
			switch {
			case rows[i].Entry.Size < rows[j].Entry.Size:
				cmp = -1
			case rows[i].Entry.Size > rows[j].Entry.Size:
				cmp = 1
			default:
				cmp = strings.Compare(rows[i].LowerName, rows[j].LowerName)
			}
		case "mtime":
			switch {
			case rows[i].Entry.ModTime.Before(rows[j].Entry.ModTime):
				cmp = -1
			case rows[i].Entry.ModTime.After(rows[j].Entry.ModTime):
				cmp = 1
			default:
				cmp = strings.Compare(rows[i].LowerName, rows[j].LowerName)
			}
		default:
			cmp = strings.Compare(rows[i].LowerName, rows[j].LowerName)
		}
		if pane.SortDesc {
			return cmp > 0
		}
		return cmp < 0
	})

	entries := make([]sftpfs.Entry, len(rows))
	for i := range rows {
		entries[i] = rows[i].Entry
	}
	*c = sftpDualListCache{
		valid:      true,
		entriesRev: pane.EntriesRev,
		rawLen:     len(pane.Entries),
		filter:     pane.Filter,
		showHidden: pane.ShowHidden,
		sortBy:     pane.SortBy,
		sortDesc:   pane.SortDesc,
		rows:       rows,
		entries:    entries,
	}
	return rows
}

func filteredDualPaneEntries(pane *sftpDualPaneState) []sftpfs.Entry {
	if pane == nil || len(pane.Entries) == 0 {
		return nil
	}
	_ = cachedDualPaneRows(pane)
	return pane.listCache.entries
}

func selectedDualEntries(pane *sftpDualPaneState) []sftpfs.Entry {
	if pane == nil || len(pane.Selected) == 0 {
		return nil
	}
	out := make([]sftpfs.Entry, 0, len(pane.Selected))
	for _, ent := range pane.Entries {
		if pane.Selected[ent.Path] {
			out = append(out, ent)
		}
	}
	return out
}

func isSupportedArchiveName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, ext := range []string{".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz", ".tar", ".zip"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

// --- Bookmark persistence (<dataDir>/config/sftp_bookmarks.json) ---

func (m *Module) sftpDualBookmarksPath() string {
	dir := strings.TrimSpace(m.dataDir())
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config", "sftp_bookmarks.json")
}

func (m *Module) registerBookmarkSaveParticipant() {
	if m.host == nil || m.isDemo() || strings.TrimSpace(m.dataDir()) == "" {
		return
	}
	factory := func() *uistore.SerialSaveQueue[[]sftpDualBookmark] {
		var q *uistore.SerialSaveQueue[[]sftpDualBookmark]
		q = uistore.NewSerialSaveQueue(
			func(snapshot []sftpDualBookmark) error {
				return writeBookmarksAtomic(m.sftpDualBookmarksPath(), snapshot)
			},
			func(seq uint64, latest bool, err error) {
				if !latest || err == nil {
					return
				}
				m.updateUI(func() {
					uikit.MarkScopedUpdate()
					if !q.IsLatestError(seq) {
						return
					}
					m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(err), "error")
				})
			},
		)
		return q
	}
	m.bmSavePart = host.NewSerialSaveParticipant[[]sftpDualBookmark](nil, factory)
	if sq := m.host.SaveQueues(); sq != nil {
		sq.Register(bookmarkSaveParticipantName, m.bmSavePart)
	}
}

func writeBookmarksAtomic(bmPath string, snapshot []sftpDualBookmark) error {
	if strings.TrimSpace(bmPath) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(bmPath), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	tmp := bmPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, bmPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *Module) ensureDualBookmarksLoaded() {
	d := m.ensureState()
	bmPath := m.sftpDualBookmarksPath()
	if d.BookmarksLoaded || m.isDemo() || bmPath == "" {
		return
	}
	d.BookmarksLoaded = true
	baseCtx := m.baseContext()
	go func() {
		raw, err := os.ReadFile(bmPath)
		if err != nil || len(raw) == 0 || baseCtx.Err() != nil {
			return
		}
		var list []sftpDualBookmark
		if json.Unmarshal(raw, &list) != nil {
			return
		}
		m.updateUI(func() {
			if m.dual != nil {
				m.dual.Bookmarks = list
				m.dual.BookmarksRev++
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) saveDualBookmarksAsync() {
	d := m.ensureState()
	bmPath := m.sftpDualBookmarksPath()
	if m.isDemo() || bmPath == "" {
		return
	}
	snapshot := make([]sftpDualBookmark, len(d.Bookmarks))
	copy(snapshot, d.Bookmarks)

	if m.bmSavePart != nil {
		if q := m.bmSavePart.Queue(); q != nil {
			q.Enqueue(snapshot, 20*time.Millisecond)
			return
		}
	}
	go func() {
		_ = writeBookmarksAtomic(bmPath, snapshot)
	}()
}

// FlushBookmarks flushes any pending asynchronous bookmark writes to disk.
func (m *Module) FlushBookmarks() error {
	if m.bmSavePart == nil {
		return nil
	}
	return m.bmSavePart.Flush()
}

func (m *Module) addDualBookmarkFromPane(pane *sftpDualPaneState, customName string) {
	if pane == nil || strings.TrimSpace(pane.Path) == "" {
		return
	}
	d := m.ensureState()
	name := strings.TrimSpace(customName)
	if name == "" {
		if pane.SourceType == "ssh" {
			name = path.Base(strings.TrimRight(pane.Path, "/"))
		} else {
			name = filepath.Base(strings.TrimRight(pane.Path, `/\`))
		}
		if name == "" || name == "." || name == "/" {
			name = pane.Path
		}
	}
	for i := range d.Bookmarks {
		bm := &d.Bookmarks[i]
		if bm.SourceType == pane.SourceType && bm.HostID == pane.HostID && bm.Path == pane.Path {
			bm.Name = name
			d.BookmarksRev++
			m.modalRev.Bump()
			m.saveDualBookmarksAsync()
			m.toast(i18n.T("t_sftp_toast_bookmark_saved"), name, "success")
			return
		}
	}
	d.Bookmarks = append(d.Bookmarks, sftpDualBookmark{
		ID:         "bm-" + randomShortID(4),
		Name:       name,
		SourceType: pane.SourceType,
		HostID:     pane.HostID,
		Path:       pane.Path,
		CreatedAt:  time.Now().UnixMilli(),
	})
	d.BookmarksRev++
	m.modalRev.Bump()
	m.saveDualBookmarksAsync()
	m.toast(i18n.T("t_sftp_toast_bookmark_saved"), name, "success")
}

func (m *Module) deleteDualBookmark(id string) {
	d := m.ensureState()
	kept := make([]sftpDualBookmark, 0, len(d.Bookmarks))
	for _, bm := range d.Bookmarks {
		if bm.ID != id {
			kept = append(kept, bm)
		}
	}
	d.Bookmarks = kept
	d.BookmarksRev++
	m.modalRev.Bump()
	m.saveDualBookmarksAsync()
	m.toast(i18n.T("t_sftp_toast_bookmark_deleted"), "", "info")
}

func (m *Module) openDualBookmark(pane *sftpDualPaneState, bm sftpDualBookmark) {
	if pane == nil {
		return
	}
	d := m.ensureState()
	d.BookmarksOpen = ""
	m.modalRev.Bump()
	if pane.SourceType != bm.SourceType || pane.HostID != bm.HostID {
		pane.SourceType = bm.SourceType
		pane.HostID = bm.HostID
		pane.Selected = map[string]bool{}
		pane.Path = bm.Path
		pane.PathInput = bm.Path
		if bm.SourceType == "ssh" && !m.isDualSSHHostConnected(bm.HostID) {
			m.connectDualSFTPHostAsync(pane, bm.HostID)
			return
		}
	}
	m.loadDualSFTPPaneAsync(pane, bm.Path)
}

// --- Transfer policy, queue management, and dual-pane transfers ---

func (m *Module) countTransferLocked(state sftpfs.TransferState, delta int) {
	switch state {
	case sftpfs.StateQueued, sftpfs.StateRunning:
		m.xferActiveCnt += delta
	case sftpfs.StateFailed, sftpfs.StateCanceled:
		m.xferFailedCnt += delta
	}
}

func (m *Module) onTransferQueueChanged() {
	if m.xferQueue == nil {
		return
	}
	changes, reset := m.xferQueue.TakeChanges()
	var (
		refreshedHosts     map[string]bool
		refreshedLocalDirs map[string]bool
	)
	m.xferSnapMu.Lock()
	previous := m.xferSnapByID
	if reset || previous == nil {
		m.xferOrder = changes
		m.xferSnapByID = make(map[string]sftpfs.TransferItem, len(changes))
		m.xferActiveCnt, m.xferFailedCnt = 0, 0
	}
	for _, it := range changes {
		before, exists := previous[it.ID]
		if !reset && exists {
			m.countTransferLocked(before.State, -1)
		}
		m.countTransferLocked(it.State, 1)
		m.xferSnapByID[it.ID] = it
		if it.State == sftpfs.StateCompleted && before.State != sftpfs.StateCompleted {
			switch it.Direction {
			case sftpfs.DirectionUpload:
				if it.HostID != "" {
					if refreshedHosts == nil {
						refreshedHosts = map[string]bool{}
					}
					refreshedHosts[it.HostID] = true
				}
			case sftpfs.DirectionRemoteCopy:
				if it.DstHostID != "" {
					if refreshedHosts == nil {
						refreshedHosts = map[string]bool{}
					}
					refreshedHosts[it.DstHostID] = true
				}
			case sftpfs.DirectionDownload:
				dstDir := filepath.Dir(it.LocalPath)
				if dstDir != "" {
					if refreshedLocalDirs == nil {
						refreshedLocalDirs = map[string]bool{}
					}
					refreshedLocalDirs[dstDir] = true
				}
			}
		}
	}
	activeCnt := m.xferActiveCnt
	chromeChanged := !m.hasChromeActiveCnt || m.lastChromeActiveCnt != activeCnt || len(refreshedHosts) > 0 || len(refreshedLocalDirs) > 0
	m.lastChromeActiveCnt = activeCnt
	m.hasChromeActiveCnt = true
	m.xferSnapMu.Unlock()

	m.updateUI(func() {
		if reset {
			m.xferOrderRev.Bump()
		}
		if m.dual != nil {
			for hostID := range refreshedHosts {
				m.refreshSFTPDualPanesForHost(hostID)
			}
			for dstDir := range refreshedLocalDirs {
				if m.dual.Left.SourceType == "local" && equalPath(m.dual.Left.Path, dstDir) {
					m.loadDualSFTPPaneAsync(&m.dual.Left, m.dual.Left.Path)
				}
				if m.dual.Right.SourceType == "local" && equalPath(m.dual.Right.Path, dstDir) {
					m.loadDualSFTPPaneAsync(&m.dual.Right, m.dual.Right.Path)
				}
			}
		}
		m.transferRev.Bump()
		if chromeChanged {
			uikit.BumpChrome()
		}
	})
}

func (m *Module) currentDualTransferOptions() sftpfs.TransferOptions {
	d := m.ensureState()
	opts := sftpfs.TransferOptions{
		Conflict:         d.ConflictPolicy,
		Resume:           d.ResumeEnabled,
		PackSmallFiles:   d.PackSmallFiles,
		PackThreshold:    sftpfs.DefaultPackThreshold,
		VerifySHA256:     d.VerifySHA256,
		AllowSCPFallback: true,
	}
	if m.xferQueue != nil {
		m.xferQueue.SetDefaultOptions(opts)
	}
	return opts
}

func (m *Module) dualTransferOrder() []sftpfs.TransferItem {
	d := m.ensureState()
	if m.isDemo() {
		return d.DemoTransfers
	}
	m.xferSnapMu.RLock()
	defer m.xferSnapMu.RUnlock()
	return m.xferOrder
}

func (m *Module) activeTransferCount() int {
	if m.isDemo() {
		cnt := 0
		for _, it := range m.ensureState().DemoTransfers {
			if it.State == sftpfs.StateQueued || it.State == sftpfs.StateRunning {
				cnt++
			}
		}
		return cnt
	}
	if m.xferQueue == nil {
		return 0
	}
	m.xferSnapMu.RLock()
	defer m.xferSnapMu.RUnlock()
	return m.xferActiveCnt
}

func (m *Module) cancelDualTransfer(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	if m.isDemo() {
		d := m.ensureState()
		for i := range d.DemoTransfers {
			if d.DemoTransfers[i].ID == id &&
				(d.DemoTransfers[i].State == sftpfs.StateQueued || d.DemoTransfers[i].State == sftpfs.StateRunning) {
				d.DemoTransfers[i].State = sftpfs.StateCanceled
				d.DemoTransfers[i].FinishedAt = time.Now()
				m.transferRev.Bump()
				uikit.BumpChrome()
				return
			}
		}
		return
	}
	if m.xferQueue != nil {
		m.xferQueue.Cancel(id)
	}
}

func (m *Module) cancelAllActiveTransfers() {
	if m.dual != nil {
		for i := range m.dual.DemoTransfers {
			st := m.dual.DemoTransfers[i].State
			if st == sftpfs.StateQueued || st == sftpfs.StateRunning {
				m.dual.DemoTransfers[i].State = sftpfs.StateCanceled
				m.dual.DemoTransfers[i].FinishedAt = time.Now()
			}
		}
		m.transferRev.Bump()
		uikit.BumpChrome()
	}
	if m.xferQueue == nil {
		return
	}
	m.xferQueue.CancelAll()
}

func (m *Module) retryDualTransfer(id string) {
	d := m.ensureState()
	if m.isDemo() {
		for i := range d.DemoTransfers {
			if d.DemoTransfers[i].ID == id {
				d.DemoTransfers[i].State = sftpfs.StateCompleted
				d.DemoTransfers[i].DoneBytes = d.DemoTransfers[i].TotalBytes
				d.DemoTransfers[i].Error = ""
				m.transferRev.Bump()
				uikit.BumpChrome()
				m.toast(i18n.T("t_sftp_toast_retry_queued"), d.DemoTransfers[i].FileName, "success")
				return
			}
		}
		return
	}
	if m.xferQueue == nil {
		return
	}
	item, err := m.xferQueue.Retry(id)
	if err != nil {
		m.toast(i18n.T("t_sftp_toast_retry_failed"), i18n.FormatError(err), "error")
		return
	}
	m.toast(i18n.T("t_sftp_toast_retry_queued"), item.FileName, "info")
}

func (m *Module) retryAllFailedDualTransfers() {
	d := m.ensureState()
	if m.isDemo() {
		retried := 0
		for i := range d.DemoTransfers {
			if d.DemoTransfers[i].State == sftpfs.StateFailed || d.DemoTransfers[i].State == sftpfs.StateCanceled {
				d.DemoTransfers[i].State = sftpfs.StateCompleted
				d.DemoTransfers[i].DoneBytes = d.DemoTransfers[i].TotalBytes
				d.DemoTransfers[i].Error = ""
				retried++
			}
		}
		m.transferRev.Bump()
		uikit.BumpChrome()
		m.toast(i18n.T("t_sftp_toast_retry_all_done"), i18n.Tf("t_sftp_toast_retry_all_count", i18n.Args{"count": retried}), "info")
		return
	}
	if m.xferQueue == nil {
		return
	}
	n := m.xferQueue.RetryAllFailed()
	m.toast(i18n.T("t_sftp_toast_retry_all_done"), i18n.Tf("t_sftp_toast_retry_all_count", i18n.Args{"count": n}), "info")
}

func (m *Module) clearFinishedDualTransfers() {
	d := m.ensureState()
	if m.isDemo() {
		kept := make([]sftpfs.TransferItem, 0, len(d.DemoTransfers))
		for _, it := range d.DemoTransfers {
			if it.State == sftpfs.StateQueued || it.State == sftpfs.StateRunning {
				kept = append(kept, it)
			}
		}
		d.DemoTransfers = kept
		m.xferOrderRev.Bump()
		m.transferRev.Bump()
		uikit.BumpChrome()
		return
	}
	if m.xferQueue != nil {
		m.xferQueue.ClearFinished()
	}
}

type transferPreflightFailure struct {
	Path   string
	Name   string
	Reason string
}

func formatTransferFailureSummary(failures []transferPreflightFailure, limit int) string {
	if len(failures) == 0 {
		return ""
	}
	if limit <= 0 {
		limit = 3
	}
	shown := min(len(failures), limit)
	parts := make([]string, 0, shown)
	for i := 0; i < shown; i++ {
		f := failures[i]
		label := strings.TrimSpace(f.Name)
		if label == "" {
			label = f.Path
		}
		if f.Reason != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", label, f.Reason))
		} else {
			parts = append(parts, label)
		}
	}
	out := strings.Join(parts, "; ")
	if len(failures) > shown {
		out += fmt.Sprintf(" (+%d)", len(failures)-shown)
	}
	return out
}

func preflightLocalUploadPath(localPath string) (int64, error) {
	if strings.TrimSpace(localPath) == "" {
		return 0, i18n.NewError("t_err_sftp_read_local_failed", "Failed to read local file", nil, os.ErrInvalid)
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return 0, err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return 0, err
	}
	_ = f.Close()
	if info.IsDir() {
		return 0, nil
	}
	return info.Size(), nil
}

func (m *Module) reportBatchTransferResult(queued int, failures []transferPreflightFailure, successTitle, successDesc string) {
	reasonSummary := formatTransferFailureSummary(failures, 3)
	switch {
	case queued > 0 && len(failures) == 0:
		m.toast(successTitle, successDesc, "success")
	case queued > 0 && len(failures) > 0:
		desc := i18n.Tf("t_sftp_toast_transfer_partial_desc", i18n.Args{
			"queued": queued,
			"failed": len(failures),
		})
		if reasonSummary != "" {
			desc += " · " + reasonSummary
		}
		m.toast(i18n.T("t_sftp_toast_transfer_partial_title"), desc, "warning")
	case len(failures) > 0:
		desc := i18n.Tf("t_sftp_toast_transfer_preflight_failed_desc", i18n.Args{
			"failed": len(failures),
		})
		if reasonSummary != "" {
			desc += " · " + reasonSummary
		}
		m.toast(i18n.T("t_sftp_toast_transfer_preflight_failed_title"), desc, "error")
	}
}

func (m *Module) uploadDroppedFilesToSSH(hostID, remoteDir string, localPaths []string) {
	if hostID == "" || len(localPaths) == 0 {
		return
	}
	dir := strings.TrimSpace(remoteDir)
	displayDir := firstNonEmpty(dir, "~")
	if m.isDemo() {
		m.toast(i18n.T("t_ssh_toast_demo_mode"), i18n.Tn("t_ssh_toast_upload_enqueued_desc", len(localPaths), i18n.Args{"dir": displayDir}), "success")
		return
	}
	pool := m.sshPool()
	if pool == nil || m.xferQueue == nil {
		m.toast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	lease, ok := pool.GetActiveLease(hostID)
	if !ok {
		m.toast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	paths := append([]string(nil), localPaths...)
	opts := m.currentDualTransferOptions()
	xferQueue := m.xferQueue
	baseCtx := m.baseContext()
	go func() {
		if baseCtx.Err() != nil {
			return
		}
		specs := make([]sftpfs.TransferSpec, 0, len(paths))
		var failures []transferPreflightFailure
		for _, lp := range paths {
			if baseCtx.Err() != nil {
				return
			}
			total, err := preflightLocalUploadPath(lp)
			if err != nil {
				failures = append(failures, transferPreflightFailure{
					Path:   lp,
					Name:   filepath.Base(lp),
					Reason: i18n.FormatError(err),
				})
				continue
			}
			fileName, remoteTarget := sftpfs.ResolveUploadRemoteTarget(lp, dir)
			optCopy := opts
			specs = append(specs, sftpfs.TransferSpec{
				Lease:      lease,
				Direction:  sftpfs.DirectionUpload,
				LocalPath:  lp,
				RemotePath: remoteTarget,
				FileName:   fileName,
				TotalBytes: total,
				Options:    &optCopy,
			})
		}
		queued := 0
		if len(specs) > 0 {
			if lease.IsClosed() {
				reason := i18n.T("t_ssh_sftp_err_not_connected")
				for _, sp := range specs {
					failures = append(failures, transferPreflightFailure{
						Path:   sp.LocalPath,
						Name:   sp.FileName,
						Reason: reason,
					})
				}
			} else {
				queued = len(xferQueue.EnqueueBatch(specs))
			}
		}
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			m.transferRev.Bump()
			uikit.BumpChrome()
			if queued > 0 && len(failures) == 0 {
				m.toast(i18n.T("t_ssh_toast_upload_enqueued"), i18n.Tn("t_ssh_toast_upload_enqueued_desc", queued, i18n.Args{"dir": displayDir}), "info")
				return
			}
			m.reportBatchTransferResult(
				queued,
				failures,
				i18n.T("t_ssh_toast_upload_enqueued"),
				i18n.Tn("t_ssh_toast_upload_enqueued_desc", queued, i18n.Args{"dir": displayDir}),
			)
		})
	}()
}

func (m *Module) transferDualPaneSelection(src, dst *sftpDualPaneState, entries []sftpfs.Entry) {
	if src == nil || dst == nil || len(entries) == 0 {
		return
	}
	d := m.ensureState()
	d.QueueOpen = true
	opts := m.currentDualTransferOptions()

	if m.isDemo() {
		now := time.Now()
		for _, ent := range entries {
			dir := sftpfs.DirectionUpload
			if src.SourceType == "ssh" && dst.SourceType == "local" {
				dir = sftpfs.DirectionDownload
			} else if src.SourceType == "ssh" && dst.SourceType == "ssh" {
				dir = sftpfs.DirectionRemoteCopy
			}
			d.DemoTransfers = append([]sftpfs.TransferItem{{
				ID:          "demo-xfer-" + randomShortID(3),
				HostID:      firstNonEmpty(src.HostID, dst.HostID, "local"),
				HostName:    m.dualPaneSourceLabel(src),
				DstHostID:   dst.HostID,
				DstHostName: m.dualPaneSourceLabel(dst),
				Direction:   dir,
				LocalPath:   ent.Path,
				RemotePath:  path.Join(dst.Path, ent.Name),
				FileName:    ent.Name,
				TotalBytes:  max(int64(1024), ent.Size),
				DoneBytes:   max(int64(1024), ent.Size),
				State:       sftpfs.StateCompleted,
				StartedAt:   now,
				FinishedAt:  now,
			}}, d.DemoTransfers...)
		}
		m.xferOrderRev.Bump()
		src.Selected = map[string]bool{}
		m.paneRev(src).Bump()
		m.transferRev.Bump()
		uikit.BumpChrome()
		m.toast(i18n.T("t_sftp_toast_transfer_queued"), i18n.Tf("t_sftp_toast_transfer_count", i18n.Args{"count": len(entries)}), "success")
		return
	}

	if src.SourceType == "local" && dst.SourceType == "local" {
		dstDir := dst.Path
		copiedList := make([]sftpfs.Entry, len(entries))
		copy(copiedList, entries)
		for _, ent := range copiedList {
			target := filepath.Join(dstDir, ent.Name)
			if ent.IsDir && isSameOrSubPath(ent.Path, target) {
				m.toast(
					i18n.T("t_sftp_toast_op_failed"),
					fmt.Sprintf("Cannot copy directory into itself or a subdirectory: %s -> %s", ent.Path, target),
					"warning",
				)
				return
			}
		}
		copyCtx, cancelCopy := context.WithCancel(m.baseContext())
		go func() {
			defer cancelCopy()
			var firstErr error
			okCnt := 0
			for _, ent := range copiedList {
				if copyCtx.Err() != nil {
					return
				}
				target := filepath.Join(dstDir, ent.Name)
				if !ent.IsDir && equalPath(ent.Path, target) {
					continue
				}
				if err := copyLocalPathRecursive(copyCtx, ent.Path, target); err != nil {
					if firstErr == nil {
						firstErr = err
					}
				} else {
					okCnt++
				}
			}
			if copyCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				if firstErr != nil {
					m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(firstErr), "error")
				} else if okCnt > 0 {
					m.toast(i18n.T("t_sftp_toast_local_copy_done"), i18n.Tf("t_sftp_toast_transfer_count", i18n.Args{"count": okCnt}), "success")
				}
				m.loadDualSFTPPaneAsync(dst, dst.Path)
			})
		}()
		src.Selected = map[string]bool{}
		m.paneRev(src).Bump()
		m.transferRev.Bump()
		return
	}

	pool := m.sshPool()
	if pool == nil || m.xferQueue == nil {
		m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}

	copied := make([]sftpfs.Entry, len(entries))
	copy(copied, entries)
	srcPane := src
	srcLoadSeq := src.LoadSeq
	srcType := src.SourceType
	srcPath := src.Path
	dstDir := dst.Path
	xferQueue := m.xferQueue
	baseCtx := m.baseContext()

	applySelectionAndNotify := func(enqueuedPaths map[string]bool, failures []transferPreflightFailure) {
		if srcPane.LoadSeq == srcLoadSeq && srcPane.SourceType == srcType && equalPath(srcPane.Path, srcPath) {
			if srcPane.Selected == nil {
				srcPane.Selected = map[string]bool{}
			}
			for p := range enqueuedPaths {
				delete(srcPane.Selected, p)
			}
			for _, f := range failures {
				if f.Path != "" {
					srcPane.Selected[f.Path] = true
				}
			}
			m.paneRev(srcPane).Bump()
		}
		m.transferRev.Bump()
		uikit.BumpChrome()
		queued := len(enqueuedPaths)
		m.reportBatchTransferResult(
			queued,
			failures,
			i18n.T("t_sftp_toast_transfer_queued"),
			i18n.Tf("t_sftp_toast_transfer_count", i18n.Args{"count": queued}),
		)
	}

	switch {
	case src.SourceType == "local" && dst.SourceType == "ssh":
		lease, ok := pool.GetActiveLease(dst.HostID)
		if !ok {
			m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
			return
		}
		// 全部 os.Stat 与目录/文件可读性预检在后台协程执行，UI 线程零磁盘系统调用
		go func() {
			if baseCtx.Err() != nil {
				return
			}
			specs := make([]sftpfs.TransferSpec, 0, len(copied))
			specSrcPaths := make([]string, 0, len(copied))
			var failures []transferPreflightFailure
			for _, ent := range copied {
				if baseCtx.Err() != nil {
					return
				}
				total, err := preflightLocalUploadPath(ent.Path)
				if err != nil {
					failures = append(failures, transferPreflightFailure{
						Path:   ent.Path,
						Name:   firstNonEmpty(ent.Name, filepath.Base(ent.Path)),
						Reason: i18n.FormatError(err),
					})
					continue
				}
				fileName, remoteTarget := sftpfs.ResolveUploadRemoteTarget(ent.Path, dstDir)
				optCopy := opts
				specs = append(specs, sftpfs.TransferSpec{
					Lease:      lease,
					Direction:  sftpfs.DirectionUpload,
					LocalPath:  ent.Path,
					RemotePath: remoteTarget,
					FileName:   fileName,
					TotalBytes: total,
					Options:    &optCopy,
				})
				specSrcPaths = append(specSrcPaths, ent.Path)
			}

			enqueuedPaths := make(map[string]bool, len(specs))
			if len(specs) > 0 {
				if lease.IsClosed() {
					reason := i18n.T("t_ssh_sftp_err_not_connected")
					for i, sp := range specs {
						failures = append(failures, transferPreflightFailure{
							Path:   specSrcPaths[i],
							Name:   sp.FileName,
							Reason: reason,
						})
					}
				} else {
					queuedItems := xferQueue.EnqueueBatch(specs)
					for _, it := range queuedItems {
						if it != nil {
							enqueuedPaths[it.LocalPath] = true
						}
					}
					for i, p := range specSrcPaths {
						if !enqueuedPaths[p] {
							failures = append(failures, transferPreflightFailure{
								Path:   p,
								Name:   specs[i].FileName,
								Reason: i18n.T("t_ssh_sftp_err_not_connected"),
							})
						}
					}
				}
			}

			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				applySelectionAndNotify(enqueuedPaths, failures)
			})
		}()
		return

	case src.SourceType == "ssh" && dst.SourceType == "local":
		lease, ok := pool.GetActiveLease(src.HostID)
		if !ok {
			m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
			return
		}
		go func() {
			if baseCtx.Err() != nil {
				return
			}
			var dirErr error
			if st, err := os.Stat(dstDir); err != nil {
				dirErr = err
			} else if !st.IsDir() {
				dirErr = i18n.NewError("t_err_sftp_not_directory", "{path} is not a directory", i18n.Args{"path": dstDir}, nil)
			}
			if dirErr != nil {
				reason := i18n.FormatError(dirErr)
				failures := make([]transferPreflightFailure, 0, len(copied))
				for _, ent := range copied {
					failures = append(failures, transferPreflightFailure{
						Path:   ent.Path,
						Name:   firstNonEmpty(ent.Name, path.Base(ent.Path)),
						Reason: reason,
					})
				}
				if baseCtx.Err() != nil {
					return
				}
				m.updateUI(func() {
					applySelectionAndNotify(nil, failures)
				})
				return
			}

			specs := make([]sftpfs.TransferSpec, 0, len(copied))
			var failures []transferPreflightFailure
			for _, ent := range copied {
				if strings.TrimSpace(ent.Path) == "" {
					failures = append(failures, transferPreflightFailure{
						Path:   ent.Path,
						Name:   ent.Name,
						Reason: i18n.T("t_err_sftp_open_failed"),
					})
					continue
				}
				fileName, localTarget := sftpfs.ResolveDownloadLocalTarget(ent.Path, dstDir)
				optCopy := opts
				specs = append(specs, sftpfs.TransferSpec{
					Lease:      lease,
					Direction:  sftpfs.DirectionDownload,
					LocalPath:  localTarget,
					RemotePath: ent.Path,
					FileName:   fileName,
					TotalBytes: ent.Size,
					Options:    &optCopy,
				})
			}

			enqueuedPaths := make(map[string]bool, len(specs))
			if len(specs) > 0 {
				queuedItems := xferQueue.EnqueueBatch(specs)
				for _, it := range queuedItems {
					if it != nil {
						enqueuedPaths[it.RemotePath] = true
					}
				}
				for _, sp := range specs {
					if !enqueuedPaths[sp.RemotePath] {
						failures = append(failures, transferPreflightFailure{
							Path:   sp.RemotePath,
							Name:   sp.FileName,
							Reason: i18n.T("t_ssh_sftp_err_not_connected"),
						})
					}
				}
			}

			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				applySelectionAndNotify(enqueuedPaths, failures)
			})
		}()
		return

	case src.SourceType == "ssh" && dst.SourceType == "ssh":
		srcLease, okS := pool.GetActiveLease(src.HostID)
		dstLease, okD := pool.GetActiveLease(dst.HostID)
		if !okS || !okD {
			m.toast(i18n.T("t_sftp_toast_connect_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
			return
		}
		specs := make([]sftpfs.TransferSpec, 0, len(copied))
		var failures []transferPreflightFailure
		for _, ent := range copied {
			if strings.TrimSpace(ent.Path) == "" {
				failures = append(failures, transferPreflightFailure{
					Path:   ent.Path,
					Name:   ent.Name,
					Reason: i18n.T("t_err_sftp_open_failed"),
				})
				continue
			}
			fileName, dstTarget := sftpfs.ResolveRemoteCopyTarget(ent.Path, dstDir)
			optCopy := opts
			specs = append(specs, sftpfs.TransferSpec{
				Lease:      srcLease,
				DstLease:   dstLease,
				Direction:  sftpfs.DirectionRemoteCopy,
				LocalPath:  ent.Path,
				RemotePath: dstTarget,
				FileName:   fileName,
				TotalBytes: ent.Size,
				Options:    &optCopy,
			})
		}
		enqueuedPaths := make(map[string]bool, len(specs))
		if len(specs) > 0 {
			queuedItems := xferQueue.EnqueueBatch(specs)
			for _, it := range queuedItems {
				if it != nil {
					enqueuedPaths[it.LocalPath] = true
				}
			}
			for _, sp := range specs {
				if !enqueuedPaths[sp.LocalPath] {
					failures = append(failures, transferPreflightFailure{
						Path:   sp.LocalPath,
						Name:   sp.FileName,
						Reason: i18n.T("t_ssh_sftp_err_not_connected"),
					})
				}
			}
		}
		applySelectionAndNotify(enqueuedPaths, failures)
	}
}

func resolveExistingSymlinks(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			if resolved, err := filepath.EvalSymlinks(cur); err == nil {
				cur = filepath.Clean(resolved)
			}
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			cur = filepath.Clean(resolved)
			break
		}
	}
	for i := len(tail) - 1; i >= 0; i-- {
		cur = filepath.Join(cur, tail[i])
	}
	return filepath.Clean(cur)
}

func canonicalComparePath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		abs = filepath.Clean(s)
	}
	resolved := resolveExistingSymlinks(abs)
	if runtime.GOOS == "windows" {
		resolved = strings.ToLower(resolved)
	}
	return resolved
}

// isSameOrSubPath returns true if dst equals src or is located anywhere inside src,
// resolving existing ancestor symlinks/junctions and avoiding prefix collisions such as A vs A_copy.
func isSameOrSubPath(src, dst string) bool {
	normSrc := canonicalComparePath(src)
	normDst := canonicalComparePath(dst)
	if normSrc == "" || normDst == "" {
		return false
	}
	if normSrc == normDst {
		return true
	}
	if rel, err := filepath.Rel(normSrc, normDst); err == nil {
		if rel == "." {
			return true
		}
		if rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	prefix := normSrc
	if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
		prefix += string(os.PathSeparator)
	}
	return strings.HasPrefix(normDst, prefix)
}

func copyLocalPathRecursive(ctx context.Context, src, dst string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return copyLocalFileAtomic(ctx, src, dst, info.Mode())
	}
	if isSameOrSubPath(src, dst) {
		return fmt.Errorf("cannot copy directory into itself or a subdirectory: %s -> %s", src, dst)
	}
	canonDst := canonicalComparePath(dst)

	return filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if werr != nil {
			return werr
		}
		if p != src && canonicalComparePath(p) == canonDst {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := dst
		if rel != "." {
			target = filepath.Join(dst, rel)
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		return copyLocalFileAtomic(ctx, p, target, fi.Mode())
	})
}

func copyLocalFileAtomic(ctx context.Context, src, dst string, mode os.FileMode) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	tmp := dst + ".agentdeck.tmp"
	perm := mode.Perm()
	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	cleanupTmp := func() {
		_ = out.Close()
		_ = os.Remove(tmp)
	}

	buf := make([]byte, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			cleanupTmp()
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			written := 0
			for written < n {
				if err := ctx.Err(); err != nil {
					cleanupTmp()
					return err
				}
				wn, werr := out.Write(buf[written:n])
				if wn > 0 {
					written += wn
				}
				if werr != nil {
					cleanupTmp()
					return werr
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanupTmp()
			return rerr
		}
	}
	if err := ctx.Err(); err != nil {
		cleanupTmp()
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// --- Delete, chmod, compress, extract, mkdir, newfile, rename, remote search ---

func (m *Module) confirmDeleteDualEntries(pane *sftpDualPaneState, entries []sftpfs.Entry) {
	if pane == nil || len(entries) == 0 {
		return
	}
	names := make([]string, 0, min(len(entries), 6))
	for i, ent := range entries {
		if i >= 6 {
			names = append(names, "...")
			break
		}
		names = append(names, ent.Name)
	}
	copied := make([]sftpfs.Entry, len(entries))
	copy(copied, entries)
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sftp_confirm_delete_title"),
		Message:      i18n.Tf("t_sftp_confirm_delete_desc", i18n.Args{"count": len(copied), "source": m.dualPaneSourceLabel(pane)}),
		Details:      strings.Join(names, "\n"),
		ConfirmLabel: i18n.T("t_common_delete"),
		Danger:       true,
		OnConfirm: func() {
			m.execDeleteDualEntriesAsync(pane, copied)
		},
	})
}

func (m *Module) execDeleteDualEntriesAsync(pane *sftpDualPaneState, entries []sftpfs.Entry) {
	if m.isDemo() {
		delSet := make(map[string]bool, len(entries))
		for _, e := range entries {
			delSet[e.Path] = true
		}
		kept := make([]sftpfs.Entry, 0, len(pane.Entries))
		for _, e := range pane.Entries {
			if !delSet[e.Path] {
				kept = append(kept, e)
			}
		}
		pane.Entries = kept
		pane.EntriesRev++
		pane.Selected = map[string]bool{}
		m.paneRev(pane).Bump()
		m.toast(i18n.T("t_sftp_toast_delete_done"), i18n.Tf("t_sftp_toast_transfer_count", i18n.Args{"count": len(entries)}), "info")
		return
	}

	baseCtx := m.baseContext()
	if pane.SourceType == "local" {
		go func() {
			var firstErr error
			for _, ent := range entries {
				if err := os.RemoveAll(ent.Path); err != nil && firstErr == nil {
					firstErr = err
				}
			}
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				if firstErr != nil {
					m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(firstErr), "error")
				} else {
					m.toast(i18n.T("t_sftp_toast_delete_done"), i18n.Tf("t_sftp_toast_transfer_count", i18n.Args{"count": len(entries)}), "success")
				}
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			})
		}()
		return
	}

	pool := m.sshPool()
	if pool == nil || m.sftpMgr == nil {
		m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	lease, ok := pool.GetActiveLease(pane.HostID)
	if !ok {
		m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	sftpMgr := m.sftpMgr
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
		defer cancel()
		var firstErr error
		for _, ent := range entries {
			if err := sftpMgr.Remove(ctx, lease, ent.Path); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if firstErr != nil {
				m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(firstErr), "error")
			} else {
				m.toast(i18n.T("t_sftp_toast_delete_done"), i18n.Tf("t_sftp_toast_transfer_count", i18n.Args{"count": len(entries)}), "success")
			}
			m.loadDualSFTPPaneAsync(pane, pane.Path)
		})
	}()
}

func (m *Module) openDualModal(pane *sftpDualPaneState, kind string, targets []string, defaultVal string) {
	if pane == nil {
		return
	}
	d := m.ensureState()
	d.Modal = sftpDualModalState{
		Open:        true,
		Kind:        kind,
		Side:        pane.Side,
		TargetPaths: targets,
		Value:       defaultVal,
		Format:      "tar.gz",
	}
	m.modalRev.Bump()
}

func (m *Module) commitDualModal() {
	d := m.ensureState()
	modal := &d.Modal
	if !modal.Open || modal.Busy {
		return
	}
	pane, _ := m.dualPaneBySide(modal.Side)
	val := strings.TrimSpace(modal.Value)
	modal.ErrMsg = ""
	baseCtx := m.baseContext()

	switch modal.Kind {
	case "bookmark":
		m.addDualBookmarkFromPane(pane, val)
		modal.Open = false
		m.modalRev.Bump()

	case "chmod":
		if pane.SourceType != "ssh" {
			modal.Open = false
			m.modalRev.Bump()
			return
		}
		mode, err := sftpfs.ParsePOSIXOctalMode(val)
		if err != nil {
			modal.ErrMsg = i18n.FormatError(err)
			m.modalRev.Bump()
			return
		}
		if m.isDemo() {
			modal.Open = false
			m.modalRev.Bump()
			m.toast(i18n.T("t_sftp_toast_chmod_done"), val, "success")
			return
		}
		pool := m.sshPool()
		if pool == nil || m.sftpMgr == nil {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		lease, ok := pool.GetActiveLease(pane.HostID)
		if !ok {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		targets := append([]string(nil), modal.TargetPaths...)
		modal.Busy = true
		m.modalRev.Bump()
		sftpMgr := m.sftpMgr
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
			defer cancel()
			var firstErr error
			for _, tp := range targets {
				if cerr := sftpMgr.Chmod(ctx, lease, tp, mode); cerr != nil && firstErr == nil {
					firstErr = cerr
				}
			}
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				modal.Busy = false
				if firstErr != nil {
					modal.ErrMsg = i18n.FormatError(firstErr)
					m.modalRev.Bump()
					return
				}
				modal.Open = false
				m.modalRev.Bump()
				m.toast(i18n.T("t_sftp_toast_chmod_done"), val, "success")
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			})
		}()

	case "compress":
		if pane.SourceType != "ssh" {
			modal.Open = false
			m.modalRev.Bump()
			return
		}
		if val == "" {
			modal.ErrMsg = i18n.T("t_sftp_err_name_required")
			m.modalRev.Bump()
			return
		}
		archivePath := val
		if !strings.HasPrefix(archivePath, "/") && !strings.HasPrefix(archivePath, "~/") {
			archivePath = path.Join(pane.Path, archivePath)
		}
		if m.isDemo() {
			modal.Open = false
			m.modalRev.Bump()
			m.toast(i18n.T("t_sftp_toast_compress_done"), path.Base(archivePath), "success")
			return
		}
		pool := m.sshPool()
		if pool == nil {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		lease, ok := pool.GetActiveLease(pane.HostID)
		if !ok {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		targets := append([]string(nil), modal.TargetPaths...)
		format := modal.Format
		modal.Busy = true
		m.modalRev.Bump()
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 2*time.Minute)
			defer cancel()
			err := sftpfs.RemoteCompress(ctx, lease, targets, archivePath, format)
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				modal.Busy = false
				if err != nil {
					modal.ErrMsg = i18n.FormatError(err)
					m.modalRev.Bump()
					return
				}
				modal.Open = false
				m.modalRev.Bump()
				m.toast(i18n.T("t_sftp_toast_compress_done"), path.Base(archivePath), "success")
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			})
		}()

	case "mkdir", "newfile":
		if val == "" || strings.ContainsAny(val, `/\`) {
			modal.ErrMsg = i18n.T("t_sftp_err_name_required")
			m.modalRev.Bump()
			return
		}
		if m.isDemo() {
			target := path.Join(pane.Path, val)
			if pane.SourceType == "local" {
				target = filepath.Join(pane.Path, val)
			}
			pane.Entries = append(pane.Entries, sftpfs.Entry{
				Name:    val,
				Path:    target,
				IsDir:   modal.Kind == "mkdir",
				Mode:    0o755,
				ModTime: time.Now(),
			})
			pane.EntriesRev++
			modal.Open = false
			m.paneRev(pane).Bump()
			m.modalRev.Bump()
			m.toast(i18n.T("t_sftp_toast_created"), val, "success")
			return
		}
		kind := modal.Kind
		if pane.SourceType == "local" {
			target := filepath.Join(pane.Path, val)
			modal.Busy = true
			m.modalRev.Bump()
			go func() {
				var err error
				if kind == "mkdir" {
					err = os.MkdirAll(target, 0o755)
				} else {
					var f *os.File
					f, err = os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
					if err == nil {
						_ = f.Close()
					}
				}
				if baseCtx.Err() != nil {
					return
				}
				m.updateUI(func() {
					modal.Busy = false
					if err != nil {
						modal.ErrMsg = i18n.FormatError(err)
						m.modalRev.Bump()
						return
					}
					modal.Open = false
					m.modalRev.Bump()
					m.toast(i18n.T("t_sftp_toast_created"), val, "success")
					m.loadDualSFTPPaneAsync(pane, pane.Path)
				})
			}()
			return
		}
		pool := m.sshPool()
		if pool == nil || m.sftpMgr == nil {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		lease, ok := pool.GetActiveLease(pane.HostID)
		if !ok {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		target := path.Join(pane.Path, val)
		modal.Busy = true
		m.modalRev.Bump()
		sftpMgr := m.sftpMgr
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 12*time.Second)
			defer cancel()
			var err error
			if kind == "mkdir" {
				err = sftpMgr.Mkdir(ctx, lease, target)
			} else {
				err = sftpMgr.CreateEmptyFile(ctx, lease, target)
			}
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				modal.Busy = false
				if err != nil {
					modal.ErrMsg = i18n.FormatError(err)
					m.modalRev.Bump()
					return
				}
				modal.Open = false
				m.modalRev.Bump()
				m.toast(i18n.T("t_sftp_toast_created"), val, "success")
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			})
		}()

	case "rename":
		if val == "" || len(modal.TargetPaths) == 0 || strings.ContainsAny(val, `/\`) {
			modal.ErrMsg = i18n.T("t_sftp_err_name_required")
			m.modalRev.Bump()
			return
		}
		oldPath := modal.TargetPaths[0]
		if m.isDemo() {
			for i := range pane.Entries {
				if pane.Entries[i].Path == oldPath {
					pane.Entries[i].Name = val
					if pane.SourceType == "ssh" {
						pane.Entries[i].Path = path.Join(path.Dir(oldPath), val)
					} else {
						pane.Entries[i].Path = filepath.Join(filepath.Dir(oldPath), val)
					}
					break
				}
			}
			pane.EntriesRev++
			modal.Open = false
			m.paneRev(pane).Bump()
			m.modalRev.Bump()
			m.toast(i18n.T("t_sftp_toast_renamed"), val, "success")
			return
		}
		if pane.SourceType == "local" {
			newPath := filepath.Join(filepath.Dir(oldPath), val)
			modal.Busy = true
			m.modalRev.Bump()
			go func() {
				err := os.Rename(oldPath, newPath)
				if baseCtx.Err() != nil {
					return
				}
				m.updateUI(func() {
					modal.Busy = false
					if err != nil {
						modal.ErrMsg = i18n.FormatError(err)
						m.modalRev.Bump()
						return
					}
					modal.Open = false
					m.modalRev.Bump()
					m.toast(i18n.T("t_sftp_toast_renamed"), val, "success")
					m.loadDualSFTPPaneAsync(pane, pane.Path)
				})
			}()
			return
		}
		pool := m.sshPool()
		if pool == nil || m.sftpMgr == nil {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		lease, ok := pool.GetActiveLease(pane.HostID)
		if !ok {
			modal.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			m.modalRev.Bump()
			return
		}
		newPath := path.Join(path.Dir(oldPath), val)
		modal.Busy = true
		m.modalRev.Bump()
		sftpMgr := m.sftpMgr
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 12*time.Second)
			defer cancel()
			err := sftpMgr.Rename(ctx, lease, oldPath, newPath)
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				modal.Busy = false
				if err != nil {
					modal.ErrMsg = i18n.FormatError(err)
					m.modalRev.Bump()
					return
				}
				modal.Open = false
				m.modalRev.Bump()
				m.toast(i18n.T("t_sftp_toast_renamed"), val, "success")
				m.loadDualSFTPPaneAsync(pane, pane.Path)
			})
		}()
	}
}

func (m *Module) extractDualRemoteArchiveAsync(pane *sftpDualPaneState, ent sftpfs.Entry) {
	if pane == nil || pane.SourceType != "ssh" || ent.IsDir {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_sftp_toast_extract_done"), ent.Name, "success")
		return
	}
	pool := m.sshPool()
	if pool == nil {
		m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	lease, ok := pool.GetActiveLease(pane.HostID)
	if !ok {
		m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	destDir := pane.Path
	archivePath := ent.Path
	archiveName := ent.Name
	baseCtx := m.baseContext()
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 2*time.Minute)
		defer cancel()
		err := sftpfs.RemoteExtract(ctx, lease, archivePath, destDir)
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if err != nil {
				uikit.MarkScopedUpdate()
				m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_sftp_toast_extract_done"), archiveName, "success")
			m.loadDualSFTPPaneAsync(pane, pane.Path)
		})
	}()
}

func (m *Module) runDualRemoteSearchAsync(pane *sftpDualPaneState) {
	if pane == nil || pane.SourceType != "ssh" {
		return
	}
	q := strings.TrimSpace(pane.SearchQuery)
	if q == "" {
		pane.SearchHits = nil
		pane.SearchErr = ""
		m.paneRev(pane).Bump()
		return
	}
	pane.SearchSeq++
	seq := pane.SearchSeq
	pane.SearchErr = ""

	if m.isDemo() {
		d := m.ensureState()
		pane.SearchLoading = false
		ql := strings.ToLower(q)
		var hits []sftpfs.RemoteSearchHit
		if pane.SearchContent {
			for p, txt := range d.demoSFTPFiles {
				for idx, line := range strings.Split(txt, "\n") {
					if strings.Contains(strings.ToLower(line), ql) {
						hits = append(hits, sftpfs.RemoteSearchHit{Path: p, Line: idx + 1, Snippet: strings.TrimSpace(line)})
					}
				}
			}
		} else {
			for _, list := range d.demoSFTPDirs {
				for _, ent := range list {
					if strings.Contains(strings.ToLower(ent.Name), ql) {
						hits = append(hits, sftpfs.RemoteSearchHit{Path: ent.Path, IsDir: ent.IsDir})
					}
				}
			}
		}
		sort.Slice(hits, func(i, j int) bool {
			if hits[i].Path != hits[j].Path {
				return hits[i].Path < hits[j].Path
			}
			return hits[i].Line < hits[j].Line
		})
		pane.SearchHits = hits
		m.paneRev(pane).Bump()
		return
	}

	pool := m.sshPool()
	if pool == nil {
		pane.SearchErr = i18n.T("t_ssh_sftp_err_not_connected")
		m.paneRev(pane).Bump()
		return
	}
	lease, ok := pool.GetActiveLease(pane.HostID)
	if !ok {
		pane.SearchErr = i18n.T("t_ssh_sftp_err_not_connected")
		m.paneRev(pane).Bump()
		return
	}
	pane.SearchLoading = true
	m.paneRev(pane).Bump()
	rootDir := pane.Path
	byContent := pane.SearchContent
	baseCtx := m.baseContext()
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		hits, err := sftpfs.RemoteSearch(ctx, lease, rootDir, q, byContent, 120)
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if pane.SearchSeq != seq {
				uikit.MarkScopedUpdate()
				return
			}
			pane.SearchLoading = false
			if err != nil {
				pane.SearchErr = i18n.FormatError(err)
				m.paneRev(pane).Bump()
				return
			}
			pane.SearchHits = hits
			m.paneRev(pane).Bump()
		})
	}()
}

// --- Editor integration, workbench mounting & remote mtime conflict modal ---

func (m *Module) openDualEntryInEditor(pane *sftpDualPaneState, ent sftpfs.Entry) {
	if pane == nil || ent.IsDir {
		return
	}
	if pane.SourceType == "ssh" {
		m.openRemoteFileInEditor(pane.HostID, ent.Path)
		return
	}
	m.openLocalFileInEditor(ent.Path)
}

func (m *Module) mountWorkspaceDir(dir string) {
	if strings.TrimSpace(dir) == "" || m.host == nil {
		return
	}
	if cw, ok := host.UseService[host.CodeWorkspacePort](m.host); ok && cw != nil {
		if mounter, ok := cw.(workspaceFolderMounter); ok {
			mounter.AddWorkspaceFolder(dir)
		}
	}
}

func (m *Module) mountDualPaneToWorkbench(pane *sftpDualPaneState) {
	if pane == nil || strings.TrimSpace(pane.Path) == "" {
		return
	}
	if pane.SourceType == "local" {
		m.mountWorkspaceDir(pane.Path)
		m.toast(i18n.T("t_sftp_toast_mounted_workbench"), pane.Path, "success")
		return
	}

	hostName := m.dualPaneSourceLabel(pane)
	uri := sftpfs.FormatRemoteURI(pane.HostID, pane.Path)
	if m.isDemo() {
		m.addDualBookmarkFromPane(pane, hostName+":"+firstNonEmpty(path.Base(pane.Path), "/"))
		m.toast(i18n.T("t_sftp_toast_mounted_workbench"), uri, "success")
		return
	}

	dataDir := strings.TrimSpace(m.dataDir())
	if dataDir == "" {
		m.addDualBookmarkFromPane(pane, hostName+":"+firstNonEmpty(path.Base(pane.Path), "/"))
		m.toast(i18n.T("t_sftp_toast_mounted_workbench"), uri, "success")
		return
	}

	safeSlug := strings.NewReplacer("/", "_", `\`, "_", ":", "_", " ", "_").Replace(strings.Trim(pane.Path, "/"))
	if safeSlug == "" {
		safeSlug = "root"
	}
	mountDir := filepath.Join(dataDir, "remote_mounts", pane.HostID+"_"+safeSlug)
	meta := map[string]string{
		"hostId":     pane.HostID,
		"hostName":   hostName,
		"remotePath": pane.Path,
		"uri":        uri,
		"mountedAt":  time.Now().Format(time.RFC3339),
	}
	baseCtx := m.baseContext()
	go func() {
		if err := os.MkdirAll(mountDir, 0o755); err != nil {
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				uikit.MarkScopedUpdate()
				m.toast(i18n.T("t_sftp_toast_op_failed"), i18n.FormatError(err), "error")
			})
			return
		}
		if raw, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(mountDir, ".agentdeck_remote.json"), raw, 0o600)
		}
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			m.mountWorkspaceDir(mountDir)
			m.addDualBookmarkFromPane(pane, hostName+":"+firstNonEmpty(path.Base(pane.Path), "/"))
			m.toast(i18n.T("t_sftp_toast_mounted_workbench"), uri, "success")
		})
	}()
}

// OpenRemoteSaveConflictModal opens the remote file mtime conflict resolution modal.
func (m *Module) OpenRemoteSaveConflictModal(
	hostID, hostName, remotePath string,
	loadedMtime, remoteMtime time.Time,
	closeAfter bool,
	onForceSave func(closeAfter bool),
) {
	d := m.ensureState()
	d.RemoteConflictModal = remoteSaveConflictModalState{
		Open:        true,
		HostID:      hostID,
		HostName:    hostName,
		RemotePath:  remotePath,
		LoadedMtime: loadedMtime,
		RemoteMtime: remoteMtime,
		CloseAfter:  closeAfter,
		OnForceSave: onForceSave,
	}
	m.modalRev.Bump()
}

// --- External editor hot-sync watchers ---

// OpenRemoteFileExternalEditor downloads a remote file to a temp dir, opens it in an external editor, and watches for saves.
func (m *Module) OpenRemoteFileExternalEditor(hostID, remotePath, editorCmd string) {
	if strings.TrimSpace(hostID) == "" || strings.TrimSpace(remotePath) == "" {
		return
	}
	cmd := strings.TrimSpace(editorCmd)
	if cmd == "" {
		cmd = strings.TrimSpace(m.config().SSH.SFTPExternalEditor)
	}
	fileName := path.Base(remotePath)
	d := m.ensureState()

	if m.isDemo() {
		now := time.Now()
		for i := range d.ExtEditSessions {
			if d.ExtEditSessions[i].HostID == hostID && d.ExtEditSessions[i].RemotePath == remotePath {
				d.ExtEditSessions[i].SyncCount++
				d.ExtEditSessions[i].LastSyncAt = now
				d.ExtEditRev++
				m.transferRev.Bump()
				m.toast(i18n.T("t_ssh_extedit_opened_title"), fileName, "success")
				return
			}
		}
		d.ExtEditSessions = append([]sftpfs.ExternalEditSession{{
			ID:          "demo-ext-" + randomShortID(3),
			HostID:      hostID,
			RemotePath:  remotePath,
			LocalPath:   filepath.Join(os.TempDir(), "agentdeck_extedit", fileName),
			EditorCmd:   firstNonEmpty(cmd, "system"),
			RemoteMtime: now,
			LastSyncAt:  now,
			SyncCount:   1,
			Active:      true,
		}}, d.ExtEditSessions...)
		d.ExtEditRev++
		m.transferRev.Bump()
		m.toast(i18n.T("t_ssh_extedit_opened_title"), i18n.Tf("t_ssh_extedit_opened_desc", i18n.Args{"file": fileName}), "success")
		return
	}

	pool := m.sshPool()
	if pool == nil || m.sftpMgr == nil {
		m.toast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	lease, ok := pool.GetActiveLease(hostID)
	if !ok {
		m.toast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.T("t_ssh_toast_not_connected"), "warning")
		return
	}
	m.ensureRuntime()
	mgr := m.extEditMgr
	sftpMgr := m.sftpMgr
	baseCtx := m.baseContext()

	onSync := func(sess sftpfs.ExternalEditSession, err error) {
		snap := mgr.ListSessions()
		m.updateUI(func() {
			if m.dual != nil {
				m.dual.ExtEditSessions = snap
				m.dual.ExtEditRev++
			}
			m.transferRev.Bump()
			if err != nil {
				m.toast(i18n.T("t_ssh_extedit_sync_failed"), path.Base(sess.RemotePath)+" · "+i18n.FormatError(err), "error")
				return
			}
			m.toast(
				i18n.T("t_ssh_extedit_synced_title"),
				i18n.Tf("t_ssh_extedit_synced_desc", i18n.Args{"file": path.Base(sess.RemotePath), "count": sess.SyncCount}),
				"success",
			)
			m.refreshSFTPDualPanesForHost(sess.HostID)
		})
	}
	onConflict := func(conflict sftpfs.ExternalEditConflict) {
		snap := mgr.ListSessions()
		m.updateUI(func() {
			if m.dual != nil {
				m.dual.ExtEditSessions = snap
				m.dual.ExtEditRev++
				m.dual.ExtEditConflictModal = extEditConflictModalState{
					Open:     true,
					Conflict: conflict,
				}
			}
			m.transferRev.Bump()
			m.modalRev.Bump()
		})
	}

	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
		defer cancel()
		sess, err := mgr.OpenForExternalEdit(ctx, sftpMgr, lease, hostID, remotePath, cmd, onSync, onConflict)
		snap := mgr.ListSessions()
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if m.dual != nil {
				m.dual.ExtEditSessions = snap
				m.dual.ExtEditRev++
			}
			m.transferRev.Bump()
			if err != nil {
				m.toast(i18n.T("t_ssh_extedit_open_failed"), i18n.FormatError(err), "error")
				return
			}
			name := fileName
			if sess != nil {
				name = path.Base(sess.RemotePath)
			}
			m.toast(i18n.T("t_ssh_extedit_opened_title"), i18n.Tf("t_ssh_extedit_opened_desc", i18n.Args{"file": name}), "success")
		})
	}()
}

func (m *Module) resolveExtEditConflict(action string) {
	d := m.ensureState()
	modal := &d.ExtEditConflictModal
	if !modal.Open || modal.Busy {
		return
	}
	sessID := modal.Conflict.SessionID
	fileName := path.Base(modal.Conflict.RemotePath)
	baseCtx := m.baseContext()

	switch action {
	case "stop":
		modal.Open = false
		modal.Busy = false
		modal.ErrMsg = ""
		m.modalRev.Bump()
		m.stopExtEditSessionAsync(sessID)
		m.toast(i18n.T("t_ssh_extedit_stopped_title"), fileName, "info")

	case "force_push":
		if m.isDemo() {
			modal.Open = false
			modal.ErrMsg = ""
			m.modalRev.Bump()
			m.toast(i18n.T("t_ssh_extedit_force_pushed"), fileName, "success")
			return
		}
		if m.extEditMgr == nil || sessID == "" {
			modal.Open = false
			m.modalRev.Bump()
			return
		}
		mgr := m.extEditMgr
		modal.Busy = true
		modal.ErrMsg = ""
		m.modalRev.Bump()
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
			defer cancel()
			err := mgr.ForcePushSession(ctx, sessID)
			snap := mgr.ListSessions()
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				d.ExtEditSessions = snap
				d.ExtEditRev++
				modal.Busy = false
				m.transferRev.Bump()
				if err != nil {
					modal.ErrMsg = i18n.FormatError(err)
					m.modalRev.Bump()
					return
				}
				modal.Open = false
				modal.ErrMsg = ""
				m.modalRev.Bump()
				m.toast(i18n.T("t_ssh_extedit_force_pushed"), fileName, "success")
			})
		}()

	case "pull_remote":
		if m.isDemo() {
			modal.Open = false
			modal.ErrMsg = ""
			m.modalRev.Bump()
			m.toast(i18n.T("t_ssh_extedit_pulled_remote"), fileName, "info")
			return
		}
		if m.extEditMgr == nil || sessID == "" {
			modal.Open = false
			m.modalRev.Bump()
			return
		}
		mgr := m.extEditMgr
		modal.Busy = true
		modal.ErrMsg = ""
		m.modalRev.Bump()
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
			defer cancel()
			err := mgr.PullRemoteSession(ctx, sessID)
			snap := mgr.ListSessions()
			if baseCtx.Err() != nil {
				return
			}
			m.updateUI(func() {
				d.ExtEditSessions = snap
				d.ExtEditRev++
				modal.Busy = false
				m.transferRev.Bump()
				if err != nil {
					modal.ErrMsg = i18n.FormatError(err)
					m.modalRev.Bump()
					return
				}
				modal.Open = false
				modal.ErrMsg = ""
				m.modalRev.Bump()
				m.toast(i18n.T("t_ssh_extedit_pulled_remote"), fileName, "success")
			})
		}()
	}
}

func (m *Module) stopExtEditSessionAsync(sessionID string) {
	if sessionID == "" {
		return
	}
	d := m.ensureState()
	if m.isDemo() {
		kept := make([]sftpfs.ExternalEditSession, 0, len(d.ExtEditSessions))
		for _, s := range d.ExtEditSessions {
			if s.ID != sessionID {
				kept = append(kept, s)
			}
		}
		d.ExtEditSessions = kept
		d.ExtEditRev++
		m.transferRev.Bump()
		return
	}
	if m.extEditMgr == nil {
		return
	}
	mgr := m.extEditMgr
	baseCtx := m.baseContext()
	go func() {
		preservedPath, preserved := mgr.StopSessionPreserved(sessionID)
		snap := mgr.ListSessions()
		if baseCtx.Err() != nil {
			return
		}
		m.updateUI(func() {
			if m.dual != nil {
				m.dual.ExtEditSessions = snap
				m.dual.ExtEditRev++
			}
			m.transferRev.Bump()
			if preserved {
				m.toast(i18n.T("t_ssh_extedit_stopped_preserved_title"), i18n.Tf("t_ssh_extedit_stopped_preserved_desc", i18n.Args{"path": preservedPath}), "warning")
			}
		})
	}()
}

func (m *Module) stopAllExternalEdits() {
	if m.extEditMgr != nil {
		m.extEditMgr.StopAll()
	}
	if m.dual != nil {
		m.dual.ExtEditSessions = nil
		m.dual.ExtEditRev++
		m.dual.ExtEditConflictModal.Open = false
		m.dual.ExtEditConflictModal.Busy = false
	}
	m.transferRev.Bump()
	m.modalRev.Bump()
}

// --- Pure utility helpers ---

func equalPath(a, b string) bool {
	sa := strings.TrimSpace(a)
	sb := strings.TrimSpace(b)
	if sa == "" || sb == "" {
		return sa == sb
	}
	if dA, uA, okA := envscan.ToWSLUnixPath(sa); okA {
		dB, uB, okB := envscan.ToWSLUnixPath(sb)
		if !okB {
			return false
		}
		return strings.EqualFold(dA, dB) && path.Clean(uA) == path.Clean(uB)
	}
	if _, _, okB := envscan.ToWSLUnixPath(sb); okB {
		return false
	}
	if strings.HasPrefix(sa, "/") || strings.HasPrefix(sb, "/") {
		if !strings.HasPrefix(sa, "/") || !strings.HasPrefix(sb, "/") {
			return false
		}
		return path.Clean(sa) == path.Clean(sb)
	}
	return strings.EqualFold(filepath.Clean(sa), filepath.Clean(sb))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func randomShortID(byteLen int) string {
	if byteLen <= 0 {
		byteLen = 4
	}
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func formatCompactBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	switch {
	case b >= 1024*1024*1024:
		return fmt.Sprintf("%.1fG", float64(b)/(1024*1024*1024))
	case b >= 1024*1024:
		return fmt.Sprintf("%.1fM", float64(b)/(1024*1024))
	case b >= 1024:
		return fmt.Sprintf("%.0fK", float64(b)/1024)
	default:
		return fmt.Sprintf("%dB", b)
	}
}
