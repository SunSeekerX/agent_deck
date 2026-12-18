package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
)

const defaultImportPreviewPageSize = 200

type workspaceFolderDrag struct {
	ID string
}

type workspaceImportSource struct {
	Path   string
	Label  string
	Format codews.WorkspaceFormat
	Count  int
}

type workspaceImportModalState struct {
	Open              bool
	Gen               uint64
	Parsing           bool
	ParsingJobs       int
	Committing        bool
	Sources           []workspaceImportSource
	Items             []codews.ParsedWorkspaceItem
	Warnings          []string
	ParseErr          string
	FilterQuery       string
	LastFilter        string
	PreviewLimit      int
	PasteOpen         bool
	PasteText         string
	TargetMode        string // "merge" | "new"
	NewWorkspaceName  string
	NewWorkspacePath  string
	SwitchAfterCreate bool
}

type workspaceCreateModalState struct {
	Gen        uint64
	Open       bool
	Busy       bool
	Name       string
	CustomPath string
	CopyCur    bool
	ErrMsg     string
}

type workspaceRenameModalState struct {
	Open     bool
	FolderID string
	Path     string
	Alias    string
}

type parsedSourceBatchItem struct {
	path string
	res  codews.ParseWorkspaceResult
	err  error
}

func (m *Module) markWorkspaceFoldersChanged() {
	m.codeWS.WorkspaceRevision++
	m.codeWS.WorkspaceFileDirty = true
}

func (m *Module) ensureWSFileQueue() *codeWSSaveQueue {
	if m.codeWS.WSFileQueue == nil {
		m.codeWS.WSFileQueue = newCodeWSSaveQueue()
	}
	return m.codeWS.WSFileQueue
}

func (m *Module) requireWritableWorkspace() error {
	if !m.writable() && !m.isDemo() {
		return i18n.NewError("t_codews_err_readonly", "Application is in read-only mode; workspace files cannot be written", nil, nil)
	}
	return nil
}

func (m *Module) isActiveWorkspaceFileCorrupt(wsFile string) bool {
	if !m.codeWS.ActiveFileCorrupt {
		return false
	}
	clean := strings.TrimSpace(wsFile)
	if clean == "" {
		return false
	}
	return equalPath(clean, m.codeWS.ActiveCorruptPath)
}

func (m *Module) codeWorkspacesDir() string {
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		return filepath.Join(d, "workspaces")
	}
	if p := strings.TrimSpace(m.cfgPath()); p != "" {
		dir := filepath.Dir(p)
		if strings.EqualFold(filepath.Base(dir), "config") {
			dir = filepath.Dir(dir)
		}
		return filepath.Join(dir, "workspaces")
	}
	return ""
}

func (m *Module) activeWorkspaceDisplayName() string {
	if nm := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceName); nm != "" {
		return nm
	}
	if wsFile := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile); wsFile != "" {
		return codews.WorkspaceDisplayNameFromPath(wsFile)
	}
	return i18n.T("t_codews_default_ws_name")
}

func (m *Module) refreshManagedWorkspaces() {
	if m.isDemo() {
		return
	}
	dir := m.codeWorkspacesDir()
	if dir == "" {
		return
	}
	list, err := codews.ListManagedWorkspaces(dir)
	if err == nil {
		m.codeWS.ManagedWorkspaces = list
	}
}

func (m *Module) refreshManagedWorkspacesAsync() {
	if m.isDemo() {
		return
	}
	dir := m.codeWorkspacesDir()
	if dir == "" {
		return
	}
	go func() {
		list, err := codews.ListManagedWorkspaces(dir)
		if err != nil {
			return
		}
		m.updateUI(func() {
			m.codeWS.ManagedWorkspaces = list
		})
	}()
}

func (m *Module) addRecentWorkspace(wsFilePath string) {
	clean := filepath.Clean(strings.TrimSpace(wsFilePath))
	if clean == "" || clean == "." {
		return
	}
	out := make([]string, 0, len(m.codeWS.Data.RecentWorkspaces)+1)
	out = append(out, clean)
	for _, r := range m.codeWS.Data.RecentWorkspaces {
		if equalPath(r, clean) {
			continue
		}
		out = append(out, r)
		if len(out) >= 12 {
			break
		}
	}
	m.codeWS.Data.RecentWorkspaces = out
}

func (m *Module) resolveActiveDeckWorkspaceTarget() (string, string) {
	cur := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	if cur != "" && codews.IsAgentDeckWorkspaceFile(cur) {
		return cur, m.activeWorkspaceDisplayName()
	}
	dir := m.codeWorkspacesDir()
	if dir == "" {
		return "", m.activeWorkspaceDisplayName()
	}
	name := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceName)
	if name == "" {
		name = i18n.T("t_codews_default_ws_name")
	}
	target := filepath.Join(dir, "default"+codews.WorkspaceFileExt)
	if cur != "" {
		stemName := codews.WorkspaceDisplayNameFromPath(cur)
		if stemName != "" {
			name = stemName
			target = codews.UniqueManagedWorkspacePath(dir, stemName)
		}
	}
	return target, name
}

func (m *Module) ensureActiveDeckWorkspaceFile() string {
	oldKey := m.activeWorkspaceScopeKey()
	target, name := m.resolveActiveDeckWorkspaceTarget()
	if target == "" {
		return ""
	}
	m.codeWS.Data.ActiveWorkspaceFile = target
	m.codeWS.Data.ActiveWorkspaceName = name
	m.migrateActiveWorkspaceKey(oldKey, workspaceScopeKeyForPath(target))
	m.addRecentWorkspace(target)
	return target
}

func (m *Module) makeManagedUpdateCallback() func([]codews.WorkspaceSummary) {
	if !m.shouldRunWorkspaceIOAsync() {
		return nil
	}
	return func(list []codews.WorkspaceSummary) {
		m.updateUI(func() {
			m.codeWS.ManagedWorkspaces = list
		})
	}
}

func (m *Module) saveWorkspaceFileThroughQueueSync(wsFile, wsName string, folders []codews.WorkspaceFolder) error {
	q := m.ensureWSFileQueue()
	managedDir := m.codeWorkspacesDir()
	err := q.SaveWSFileSync(wsFile, wsName, folders, managedDir, m.makeManagedUpdateCallback())
	if err == nil && !m.shouldRunWorkspaceIOAsync() {
		m.refreshManagedWorkspaces()
	}
	return err
}

func (m *Module) syncActiveWorkspaceFileAsync() {
	if m.isPathUnderActiveDeletion(m.codeWS.Data.ActiveWorkspaceFile) {
		return
	}
	if !m.writable() || m.isDemo() {
		return
	}
	wsFile := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	if m.isActiveWorkspaceFileCorrupt(wsFile) {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), i18n.T("t_codews_err_ws_corrupt_write"), "error")
		return
	}
	if wsFile == "" {
		wsFile = m.ensureActiveDeckWorkspaceFile()
		m.saveCodeWorkspaceAsync()
	}
	if wsFile == "" || !codews.IsAgentDeckWorkspaceFile(wsFile) {
		return
	}
	wsName := m.activeWorkspaceDisplayName()
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	q := m.ensureWSFileQueue()
	revision := m.codeWS.WorkspaceRevision
	var onComplete func(error)
	if m.shouldRunWorkspaceIOAsync() {
		onComplete = func(err error) {
			m.updateUI(func() {
				if err != nil {
					m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
					return
				}
				if m.codeWS.WorkspaceRevision == revision && equalPath(m.codeWS.Data.ActiveWorkspaceFile, wsFile) {
					m.codeWS.WorkspaceFileDirty = false
				}
			})
		}
	}
	q.EnqueueWSFile(wsFile, wsName, folders, m.codeWorkspacesDir(), m.makeManagedUpdateCallback(), onComplete)
}

func (m *Module) syncActiveWorkspaceFileSync() error {
	if !m.writable() || m.isDemo() {
		return nil
	}
	wsFile := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	if wsFile == "" || !codews.IsAgentDeckWorkspaceFile(wsFile) {
		return m.ensureWSFileQueue().FlushAll("")
	}
	if m.isActiveWorkspaceFileCorrupt(wsFile) {
		return i18n.NewError("t_codews_err_ws_corrupt_write", "Active workspace file is corrupted; fix it or switch to another workspace before saving", nil, nil)
	}
	err := m.saveWorkspaceFileThroughQueueSync(wsFile, m.activeWorkspaceDisplayName(), m.codeWS.Data.Folders)
	if err == nil {
		m.codeWS.WorkspaceFileDirty = false
	}
	return err
}

func (m *Module) flushActiveWorkspaceFileOnQuit() error {
	if !m.writable() || m.isDemo() {
		return nil
	}
	q := m.ensureWSFileQueue()
	wsFile := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	if wsFile == "" || !codews.IsAgentDeckWorkspaceFile(wsFile) || m.isActiveWorkspaceFileCorrupt(wsFile) {
		return q.FlushAll("")
	}
	if m.codeWS.WorkspaceFileDirty || q.HasPendingOrErr(wsFile) {
		return m.syncActiveWorkspaceFileSync()
	}
	return q.FlushAll(wsFile)
}

func (m *Module) FlushWorkspaceSaves() error {
	return m.ensureWSFileQueue().FlushAll(m.codeWS.Data.ActiveWorkspaceFile)
}

func (m *Module) applyLoadedWorkspaceToState(clean string, doc codews.WorkspaceDocument, folders []codews.WorkspaceFolder, managed []codews.WorkspaceSummary) {
	oldKey := m.activeWorkspaceScopeKey()
	m.codeWS.WorkspaceRevision++
	if !equalPath(m.codeWS.Data.ActiveWorkspaceFile, clean) {
		m.codeWS.WorkspaceEpoch++
	}
	lastByID := make(map[string]string, len(m.codeWS.Data.Folders))
	for _, old := range m.codeWS.Data.Folders {
		if old.LastOpenedAt != "" {
			lastByID[old.ID] = old.LastOpenedAt
		}
	}
	for i := range folders {
		if ts := lastByID[folders[i].ID]; ts != "" {
			folders[i].LastOpenedAt = ts
		}
	}

	m.codeWS.Data.ActiveWorkspaceFile = clean
	m.codeWS.Data.ActiveWorkspaceName = firstNonEmpty(strings.TrimSpace(doc.Name), codews.WorkspaceDisplayNameFromPath(clean))
	m.codeWS.Data.Folders = folders
	m.codeWS.ActiveFileCorrupt = false
	m.codeWS.ActiveFileLoadErr = ""
	m.codeWS.ActiveCorruptPath = ""
	m.codeWS.WorkspaceFileDirty = false
	m.addRecentWorkspace(clean)

	m.codeWS.DirCacheGen++
	m.codeWS.TreeRevision++
	m.selectSingleTreePath("", "", false)
	m.codeWS.DirCache = map[string][]codews.DirEntry{}
	m.codeWS.DirMetaCache = map[string]codews.DirMeta{}
	m.codeWS.DirMetaFailed = map[string]bool{}
	m.codeWS.DirMetaLoading = map[string]bool{}
	m.codeWS.DirErrors = map[string]string{}
	m.codeWS.DirLoading = map[string]uint64{}
	m.codeWS.QuickCmdCache = map[string][]codews.ProjectQuickCommand{}
	m.codeWS.QuickCmdLoading = map[string]bool{}
	m.codeWS.recentSortAnchorOrder = nil
	m.invalidateGitIgnoreCache()

	if len(folders) > 0 {
		m.codeWS.Data.ActiveFolderID = folders[0].ID
		m.codeWS.Data.ExpandedDirs[folders[0].Path] = true
		m.ensureDirLoaded(folders[0].Path)
		m.ensureQuickCmdsLoaded(folders[0].Path)
	} else {
		m.codeWS.Data.ActiveFolderID = ""
	}
	m.switchDockWorkspaceScope(oldKey, workspaceScopeKeyForPath(clean))
	if managed != nil {
		m.codeWS.ManagedWorkspaces = managed
	}
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.switch", "workspace", nil)
	m.toast(
		i18n.T("t_codews_toast_ws_switched"),
		i18n.Tf("t_codews_toast_ws_switched_desc", i18n.Args{"name": m.codeWS.Data.ActiveWorkspaceName, "count": len(folders)}),
		"success",
	)
}

func (m *Module) SwitchWorkspaceFile(wsFilePath string) error {
	if m.workspaceChangesBlocked() {
		return workspaceOperationBusyError()
	}
	clean := filepath.Clean(strings.TrimSpace(wsFilePath))
	if clean == "" || clean == "." {
		return fmt.Errorf("workspace file path is empty")
	}
	if !codews.IsAgentDeckWorkspaceFile(clean) {
		m.OpenWorkspaceImportModal(clean)
		return nil
	}
	curWS := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	q := m.ensureWSFileQueue()
	if curWS != "" && codews.IsAgentDeckWorkspaceFile(curWS) && !m.isActiveWorkspaceFileCorrupt(curWS) && m.writable() && !m.isDemo() {
		if m.codeWS.WorkspaceFileDirty || q.HasPendingOrErr(curWS) {
			if err := m.syncActiveWorkspaceFileSync(); err != nil {
				m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
				return fmt.Errorf("save current workspace before switching: %w", err)
			}
		}
	}
	if err := q.FlushAll(curWS); err != nil && curWS != "" && !m.isActiveWorkspaceFileCorrupt(curWS) {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
		return err
	}

	doc, folders, err := codews.LoadWorkspaceFile(clean)
	if err != nil {
		return err
	}
	var managed []codews.WorkspaceSummary
	if !m.isDemo() {
		if list, lerr := codews.ListManagedWorkspaces(m.codeWorkspacesDir()); lerr == nil {
			managed = list
		}
	}
	m.applyLoadedWorkspaceToState(clean, doc, folders, managed)
	return nil
}

func (m *Module) SwitchWorkspaceFileAsync(wsFilePath string) {
	m.SwitchWorkspaceFileAsyncWithCallback(wsFilePath, nil)
}

func (m *Module) SwitchWorkspaceFileAsyncWithCallback(wsFilePath string, onDone func(err error)) {
	if !m.shouldRunWorkspaceIOAsync() {
		err := m.SwitchWorkspaceFile(wsFilePath)
		if err != nil {
			m.toast(i18n.T("t_codews_toast_ws_import_failed"), err.Error(), "error")
		}
		if onDone != nil {
			onDone(err)
		}
		return
	}
	clean := filepath.Clean(strings.TrimSpace(wsFilePath))
	if clean == "" || clean == "." {
		return
	}
	if !codews.IsAgentDeckWorkspaceFile(clean) {
		m.OpenWorkspaceImportModal(clean)
		return
	}
	op, err := m.beginWorkspaceOperation()
	if err != nil {
		m.toast(i18n.T("t_codews_toast_ws_import_failed"), i18n.FormatError(err), "error")
		if onDone != nil {
			onDone(err)
		}
		return
	}
	m.codeWS.WorkspaceSwitchGen++
	m.codeWS.WorkspaceSwitching = true
	curWS := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	curName := m.activeWorkspaceDisplayName()
	curFolders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	corrupt := m.isActiveWorkspaceFileCorrupt(curWS)
	managedDir := m.codeWorkspacesDir()
	q := m.ensureWSFileQueue()
	var preSave <-chan error
	if curWS != "" && codews.IsAgentDeckWorkspaceFile(curWS) && !corrupt && m.writable() && !m.isDemo() && (m.codeWS.WorkspaceFileDirty || q.HasPendingOrErr(curWS)) {
		preSave = q.SubmitWSFile(curWS, curName, curFolders, managedDir, m.makeManagedUpdateCallback())
	}
	go func() {
		var doc codews.WorkspaceDocument
		var folders []codews.WorkspaceFolder
		var managed []codews.WorkspaceSummary
		var err error
		if preSave != nil {
			err = <-preSave
		} else {
			err = q.FlushAll(curWS)
			if corrupt || curWS == "" {
				err = nil
			}
		}
		if err == nil {
			doc, folders, err = codews.LoadWorkspaceFile(clean)
		}
		if err == nil && managedDir != "" {
			managed, _ = codews.ListManagedWorkspaces(managedDir)
		}
		m.updateUI(func() {
			m.codeWS.WorkspaceSwitching = false
			if err != nil {
				m.toast(i18n.T("t_codews_toast_ws_import_failed"), err.Error(), "error")
			} else {
				m.applyLoadedWorkspaceToState(clean, doc, folders, managed)
			}
			m.finishWorkspaceOperation(op, err)
			if onDone != nil {
				onDone(err)
			}
		})
	}()
}

func (m *Module) RefreshCodeWorkspaceTreeAsync() {
	if m.workspaceChangesBlocked() {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_codews_toast_refreshed"), "info")
		return
	}
	curWS := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	managedDir := m.codeWorkspacesDir()
	m.codeWS.DirCacheGen++
	m.codeWS.TreeRevision++
	gen := m.codeWS.DirCacheGen
	revision := m.codeWS.WorkspaceRevision
	q := m.ensureWSFileQueue()
	m.codeWS.DirCache = map[string][]codews.DirEntry{}
	m.codeWS.DirMetaCache = map[string]codews.DirMeta{}
	m.codeWS.DirMetaFailed = map[string]bool{}
	m.codeWS.DirMetaLoading = map[string]bool{}
	m.codeWS.DirErrors = map[string]string{}
	m.codeWS.DirLoading = map[string]uint64{}
	m.codeWS.QuickCmdCache = map[string][]codews.ProjectQuickCommand{}
	m.codeWS.QuickCmdLoading = map[string]bool{}
	m.codeWS.recentSortAnchorOrder = nil
	m.invalidateGitIgnoreCache()

	run := func() {
		var (
			hasWS   bool
			doc     codews.WorkspaceDocument
			folders []codews.WorkspaceFolder
			loadErr error
		)
		if curWS != "" && codews.IsAgentDeckWorkspaceFile(curWS) {
			if err := q.FlushAll(curWS); err != nil {
				m.updateUI(func() {
					if m.codeWS.DirCacheGen == gen && m.codeWS.WorkspaceRevision == revision {
						m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
					}
				})
				return
			}
			hasWS = true
			doc, folders, loadErr = codews.LoadWorkspaceFile(curWS)
		}
		var managed []codews.WorkspaceSummary
		if managedDir != "" {
			if list, err := codews.ListManagedWorkspaces(managedDir); err == nil {
				managed = list
			}
		}
		m.updateUI(func() {
			if m.codeWS.DirCacheGen != gen || m.codeWS.WorkspaceRevision != revision {
				return
			}
			if managed != nil {
				m.codeWS.ManagedWorkspaces = managed
			}
			if hasWS && equalPath(m.codeWS.Data.ActiveWorkspaceFile, curWS) {
				if loadErr == nil {
					lastByID := make(map[string]string, len(m.codeWS.Data.Folders))
					for _, old := range m.codeWS.Data.Folders {
						if old.LastOpenedAt != "" {
							lastByID[old.ID] = old.LastOpenedAt
						}
					}
					for i := range folders {
						if ts := lastByID[folders[i].ID]; ts != "" {
							folders[i].LastOpenedAt = ts
						}
					}
					m.codeWS.Data.Folders = folders
					m.codeWS.WorkspaceRevision++
					if strings.TrimSpace(doc.Name) != "" {
						m.codeWS.Data.ActiveWorkspaceName = doc.Name
					}
					m.codeWS.ActiveFileCorrupt = false
					m.codeWS.ActiveFileLoadErr = ""
					m.codeWS.ActiveCorruptPath = ""
					m.codeWS.WorkspaceFileDirty = false
				} else if !os.IsNotExist(loadErr) {
					m.codeWS.ActiveFileCorrupt = true
					m.codeWS.ActiveFileLoadErr = loadErr.Error()
					m.codeWS.ActiveCorruptPath = curWS
					m.toast(i18n.T("t_codews_toast_ws_corrupt"), filepath.Base(curWS)+": "+loadErr.Error(), "error")
				}
			}
			for rawKey, expanded := range m.codeWS.Data.ExpandedDirs {
				if expanded {
					_, dir := splitExpandedDirKey(rawKey)
					m.ensureDirLoaded(dir)
				}
			}
			if af := m.activeCodeFolder(); af != nil {
				m.ensureQuickCmdsLoaded(af.Path)
			}
			m.trackFeature(telemetry.CategoryWorkspace, "workspace.tree.refresh", "workspace", nil)
		})
	}
	if m.shouldRunWorkspaceIOAsync() {
		go run()
	} else {
		run()
	}
}

func (m *Module) CreateWorkspaceFile(name, customPath string, folders []codews.WorkspaceFolder, switchNow bool) (string, error) {
	if m.workspaceChangesBlocked() {
		return "", workspaceOperationBusyError()
	}
	if err := m.requireWritableWorkspace(); err != nil {
		return "", err
	}
	wsName := strings.TrimSpace(name)
	if wsName == "" {
		wsName = i18n.T("t_codews_default_ws_name")
	}
	target := strings.TrimSpace(customPath)
	if target == "" {
		dir := m.codeWorkspacesDir()
		if dir == "" {
			return "", fmt.Errorf("workspaces directory is unavailable")
		}
		target = codews.UniqueManagedWorkspacePath(dir, wsName)
	} else {
		target = filepath.Clean(target)
		if !codews.IsAgentDeckWorkspaceFile(target) {
			target = strings.TrimSuffix(target, ".json") + codews.WorkspaceFileExt
		}
	}

	if m.isDemo() {
		m.codeWS.ManagedWorkspaces = append([]codews.WorkspaceSummary{{
			Path:        target,
			Name:        wsName,
			FolderCount: len(folders),
			Managed:     customPath == "",
			Exists:      true,
			ModTime:     time.Now().UTC(),
		}}, m.codeWS.ManagedWorkspaces...)
		if switchNow {
			oldKey := m.activeWorkspaceScopeKey()
			m.codeWS.Data.ActiveWorkspaceFile = target
			m.codeWS.Data.ActiveWorkspaceName = wsName
			m.codeWS.Data.Folders = append([]codews.WorkspaceFolder(nil), folders...)
			if len(folders) > 0 {
				m.codeWS.Data.ActiveFolderID = folders[0].ID
			} else {
				m.codeWS.Data.ActiveFolderID = ""
			}
			m.switchDockWorkspaceScope(oldKey, workspaceScopeKeyForPath(target))
		}
		m.toast(i18n.T("t_codews_toast_ws_created"), wsName, "success")
		return target, nil
	}

	if switchNow {
		curWS := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
		q := m.ensureWSFileQueue()
		if curWS != "" && !equalPath(curWS, target) && codews.IsAgentDeckWorkspaceFile(curWS) && !m.isActiveWorkspaceFileCorrupt(curWS) {
			if m.codeWS.WorkspaceFileDirty || q.HasPendingOrErr(curWS) {
				if err := m.syncActiveWorkspaceFileSync(); err != nil {
					return "", fmt.Errorf("save current workspace before creating new: %w", err)
				}
			}
		}
	}

	if err := m.saveWorkspaceFileThroughQueueSync(target, wsName, folders); err != nil {
		return "", err
	}
	m.addRecentWorkspace(target)
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.create", "workspace", nil)
	if switchNow {
		doc, loaded, err := codews.LoadWorkspaceFile(target)
		if err != nil {
			return target, err
		}
		m.applyLoadedWorkspaceToState(target, doc, loaded, nil)
		return target, nil
	}
	m.saveCodeWorkspaceAsync()
	m.toast(
		i18n.T("t_codews_toast_ws_created"),
		i18n.Tf("t_codews_toast_ws_created_desc", i18n.Args{"name": wsName, "file": filepath.Base(target)}),
		"success",
	)
	return target, nil
}

func (m *Module) OpenWorkspaceFileDialogAsync() {
	if m.workspaceChangesBlocked() {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_codews_demo_ws_hint"), "info")
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_dialog_open_ws")
	defDir := m.codeWorkspacesDir()
	if cur := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile); cur != "" {
		defDir = filepath.Dir(cur)
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Filters: []mygo.FileFilter{
				{Name: "AgentDeck Workspace (*.deck_ws.json)", Extensions: []string{"json", "deckws", "adws"}},
				{Name: "VS Code / Common Workspaces", Extensions: []string{"code-workspace", "sublime-project", "sln", "slnx", "yaml", "yml", "toml", "xml", "work", "txt"}},
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := paths[0]
		m.updateUI(func() {
			m.SwitchWorkspaceFileAsync(chosen)
		})
	}()
}

func (m *Module) SaveWorkspaceAs(dst string) error {
	if m.workspaceChangesBlocked() {
		return workspaceOperationBusyError()
	}
	if err := m.requireWritableWorkspace(); err != nil {
		return err
	}
	clean := strings.TrimSpace(dst)
	if clean == "" {
		return fmt.Errorf("destination workspace path is empty")
	}
	if !codews.IsAgentDeckWorkspaceFile(clean) {
		clean = strings.TrimSuffix(clean, ".json") + codews.WorkspaceFileExt
	}
	clean = filepath.Clean(clean)
	wsName := m.activeWorkspaceDisplayName()
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	if err := m.saveWorkspaceFileThroughQueueSync(clean, wsName, folders); err != nil {
		return err
	}
	oldKey := m.activeWorkspaceScopeKey()
	if !equalPath(m.codeWS.Data.ActiveWorkspaceFile, clean) {
		m.codeWS.WorkspaceEpoch++
	}
	m.codeWS.Data.ActiveWorkspaceFile = clean
	m.migrateActiveWorkspaceKey(oldKey, workspaceScopeKeyForPath(clean))
	m.codeWS.WorkspaceRevision++
	m.codeWS.Data.ActiveWorkspaceName = wsName
	m.codeWS.ActiveFileCorrupt = false
	m.codeWS.ActiveFileLoadErr = ""
	m.codeWS.ActiveCorruptPath = ""
	m.codeWS.WorkspaceFileDirty = false
	m.addRecentWorkspace(clean)
	m.saveCodeWorkspaceAsync()
	m.toast(i18n.T("t_codews_toast_ws_saved"), filepath.Base(clean), "success")
	return nil
}

func (m *Module) ExportVSCodeWorkspace(dst string) error {
	if m.workspaceChangesBlocked() {
		return workspaceOperationBusyError()
	}
	if err := m.requireWritableWorkspace(); err != nil {
		return err
	}
	clean := strings.TrimSpace(dst)
	if clean == "" {
		return fmt.Errorf("export path is empty")
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".code-workspace") {
		clean += ".code-workspace"
	}
	clean = filepath.Clean(clean)
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	if err := codews.ExportVSCodeWorkspaceAtomic(clean, folders); err != nil {
		return err
	}
	m.toast(i18n.T("t_codews_toast_ws_exported"), filepath.Base(clean), "success")
	return nil
}

func (m *Module) SaveWorkspaceAsDialogAsync() {
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_codews_demo_ws_hint"), "info")
		return
	}
	if err := m.requireWritableWorkspace(); err != nil {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), i18n.FormatError(err), "error")
		return
	}
	op, beginErr := m.beginWorkspaceOperation()
	if beginErr != nil {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), i18n.FormatError(beginErr), "error")
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_dialog_save_ws_as")
	wsName := m.activeWorkspaceDisplayName()
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	managedDir := m.codeWorkspacesDir()
	defName := codews.SanitizeWorkspaceFileName(wsName)
	defDir := managedDir
	if cur := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile); cur != "" {
		defDir = filepath.Dir(cur)
	}
	defPath := filepath.Join(defDir, defName)
	q := m.ensureWSFileQueue()

	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defPath,
			Filters: []mygo.FileFilter{
				{Name: "AgentDeck Workspace (*.deck_ws.json)", Extensions: []string{"json"}},
			},
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			m.updateUI(func() { m.finishWorkspaceOperation(op, err) })
			return
		}
		if !codews.IsAgentDeckWorkspaceFile(dst) {
			dst = strings.TrimSuffix(dst, ".json") + codews.WorkspaceFileExt
		}
		if err := q.SaveWSFileSync(dst, wsName, folders, managedDir, m.makeManagedUpdateCallback()); err != nil {
			m.updateUI(func() {
				m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
				m.finishWorkspaceOperation(op, err)
			})
			return
		}
		m.updateUI(func() {
			oldKey := m.activeWorkspaceScopeKey()
			if !equalPath(m.codeWS.Data.ActiveWorkspaceFile, dst) {
				m.codeWS.WorkspaceEpoch++
			}
			m.codeWS.Data.ActiveWorkspaceFile = dst
			m.migrateActiveWorkspaceKey(oldKey, workspaceScopeKeyForPath(dst))
			m.codeWS.WorkspaceRevision++
			m.codeWS.Data.ActiveWorkspaceName = wsName
			m.codeWS.ActiveFileCorrupt = false
			m.codeWS.ActiveFileLoadErr = ""
			m.codeWS.ActiveCorruptPath = ""
			m.codeWS.WorkspaceFileDirty = false
			m.addRecentWorkspace(dst)
			m.saveCodeWorkspaceAsync()
			m.toast(i18n.T("t_codews_toast_ws_saved"), filepath.Base(dst), "success")
			m.finishWorkspaceOperation(op, nil)
		})
	}()
}

func (m *Module) ExportVSCodeWorkspaceDialogAsync() {
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_demo_mode_title"), i18n.T("t_codews_demo_ws_hint"), "info")
		return
	}
	if err := m.requireWritableWorkspace(); err != nil {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), i18n.FormatError(err), "error")
		return
	}
	op, beginErr := m.beginWorkspaceOperation()
	if beginErr != nil {
		m.toast(i18n.T("t_codews_toast_ws_save_failed"), i18n.FormatError(beginErr), "error")
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_dialog_export_vscode")
	folders := append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	stem := strings.TrimSuffix(codews.SanitizeWorkspaceFileName(m.activeWorkspaceDisplayName()), codews.WorkspaceFileExt)
	defDir := ""
	if af := m.activeCodeFolder(); af != nil {
		defDir = filepath.Dir(af.Path)
	}
	defPath := filepath.Join(defDir, stem+".code-workspace")
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defPath,
			Filters: []mygo.FileFilter{
				{Name: "VS Code Workspace (*.code-workspace)", Extensions: []string{"code-workspace"}},
			},
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			m.updateUI(func() { m.finishWorkspaceOperation(op, err) })
			return
		}
		if !strings.HasSuffix(strings.ToLower(dst), ".code-workspace") {
			dst += ".code-workspace"
		}
		if err := codews.ExportVSCodeWorkspaceAtomic(dst, folders); err != nil {
			m.updateUI(func() {
				m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
				m.finishWorkspaceOperation(op, err)
			})
			return
		}
		m.updateUI(func() {
			m.toast(i18n.T("t_codews_toast_ws_exported"), filepath.Base(dst), "success")
			m.finishWorkspaceOperation(op, nil)
		})
	}()
}

func (m *Module) AddWorkspaceFoldersBatch(dirPaths []string) int {
	if !m.allowWorkspaceChange() {
		return 0
	}
	added := 0
	var firstAdded *codews.WorkspaceFolder
	now := time.Now().UTC().Format(time.RFC3339)

	for _, raw := range dirPaths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" || clean == "." {
			continue
		}
		id := codews.FolderIDForPath(clean)
		existsIdx := -1
		for i := range m.codeWS.Data.Folders {
			if m.codeWS.Data.Folders[i].ID == id || equalPath(m.codeWS.Data.Folders[i].Path, clean) {
				existsIdx = i
				break
			}
		}
		if existsIdx >= 0 {
			m.codeWS.Data.Folders[existsIdx].LastOpenedAt = now
			if len(dirPaths) == 1 {
				m.codeWS.Data.ActiveFolderID = m.codeWS.Data.Folders[existsIdx].ID
				m.codeWS.Data.ActiveSubDir = ""
				m.codeWS.Data.ExpandedDirs[m.codeWS.Data.Folders[existsIdx].Path] = true
				m.ensureDirLoaded(m.codeWS.Data.Folders[existsIdx].Path)
			}
			continue
		}
		folder := codews.WorkspaceFolder{
			ID:           id,
			Name:         codews.DefaultFolderDisplayName(clean),
			Path:         clean,
			Source:       "manual",
			LastOpenedAt: now,
		}
		m.codeWS.Data.Folders = append(m.codeWS.Data.Folders, folder)
		if firstAdded == nil {
			fCopy := folder
			firstAdded = &fCopy
		}
		added++
	}

	if added > 0 && firstAdded != nil {
		m.codeWS.Data.ActiveFolderID = firstAdded.ID
		m.codeWS.Data.ActiveSubDir = ""
		m.codeWS.Data.ExpandedDirs[firstAdded.Path] = true
		m.markWorkspaceFoldersChanged()
		m.ensureDirLoaded(firstAdded.Path)
		m.ensureQuickCmdsLoaded(firstAdded.Path)
		m.saveCodeWorkspaceAsync()
		m.syncActiveWorkspaceFileAsync()
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.add", "workspace", nil)
		if added == 1 {
			m.toast(i18n.T("t_codews_toast_folder_added"), firstAdded.Name, "success")
		} else {
			m.toast(
				i18n.T("t_codews_toast_folders_added"),
				i18n.Tf("t_codews_toast_folders_added_desc", i18n.Args{"count": added}),
				"success",
			)
		}
	} else if len(dirPaths) > 0 {
		m.saveCodeWorkspaceAsync()
	}
	return added
}

func classifyDroppedWorkspacePaths(paths []string) (dirs, wsFiles, regularFiles []string) {
	for _, raw := range paths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" || clean == "." {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil {
			continue
		}
		if info.IsDir() {
			if strings.EqualFold(filepath.Base(clean), ".idea") {
				if st, serr := os.Stat(filepath.Join(clean, "modules.xml")); serr == nil && !st.IsDir() {
					wsFiles = append(wsFiles, filepath.Join(clean, "modules.xml"))
					continue
				}
			}
			dirs = append(dirs, clean)
			continue
		}
		if codews.IsLikelyWorkspaceFile(clean) {
			wsFiles = append(wsFiles, clean)
		} else {
			regularFiles = append(regularFiles, clean)
		}
	}
	return dirs, wsFiles, regularFiles
}

func (m *Module) HandleWorkspaceSidebarDroppedPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	copied := append([]string(nil), paths...)
	epoch := m.codeWS.WorkspaceEpoch
	apply := func(dirs, wsFiles, regularFiles []string) {
		if m.acceptWorkspaceFolderResult(epoch) && m.allowWorkspaceChange() {
			if len(dirs) > 0 {
				m.AddWorkspaceFoldersBatch(dirs)
			}
			if len(wsFiles) > 0 {
				m.OpenWorkspaceImportModal(wsFiles...)
			}
		}
		if len(regularFiles) > 0 {
			specs := make([]droppedFileSpec, 0, len(regularFiles))
			for _, fp := range regularFiles {
				specs = append(specs, droppedFileSpec{Path: fp})
			}
			m.openDroppedRegularFiles(specs, false)
		}
	}
	if m.shouldRunWorkspaceIOAsync() {
		go func() {
			dirs, wsFiles, regularFiles := classifyDroppedWorkspacePaths(copied)
			m.updateUI(func() {
				apply(dirs, wsFiles, regularFiles)
			})
		}()
		return
	}
	dirs, wsFiles, regularFiles := classifyDroppedWorkspacePaths(copied)
	apply(dirs, wsFiles, regularFiles)
}

func (m *Module) SetWorkspaceFolderSortMode(mode codews.FolderSortMode) {
	if !m.allowWorkspaceChange() {
		return
	}
	m.codeWS.Data.FolderSortMode = mode
	m.codeWS.Data.Normalize()
	m.codeWS.recentSortAnchorOrder = nil
	m.codeWS.recentSortAnchorFP = 0
	m.codeWS.TreeRevision++
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.sort_mode", "workspace", map[string]string{"mode": string(mode)})
}

func (m *Module) ApplyPermanentWorkspaceFolderSort(mode codews.FolderSortMode) {
	if !m.allowWorkspaceChange() {
		return
	}
	m.codeWS.Data.Folders = codews.SortWorkspaceFolders(m.codeWS.Data.Folders, mode)
	m.codeWS.Data.FolderSortMode = codews.FolderSortManual
	m.markWorkspaceFoldersChanged()
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.sort_apply", "workspace", map[string]string{"mode": string(mode)})
	m.toast(i18n.T("t_codews_toast_sort_applied"), m.folderSortModeLabel(mode), "success")
}

func (m *Module) materializeFolderOrderIfAuto() {
	if m.codeWS.Data.FolderSortMode != codews.FolderSortManual {
		m.codeWS.Data.Folders = codews.SortWorkspaceFolders(m.codeWS.Data.Folders, m.codeWS.Data.FolderSortMode)
		m.codeWS.Data.FolderSortMode = codews.FolderSortManual
	}
}

func (m *Module) ReorderWorkspaceFolder(srcID, dstID string, insertAfter bool) bool {
	if !m.allowWorkspaceChange() {
		return false
	}
	m.materializeFolderOrderIfAuto()
	next, ok := codews.MoveFolderRelative(m.codeWS.Data.Folders, srcID, dstID, insertAfter)
	if !ok {
		return false
	}
	m.codeWS.Data.Folders = next
	m.markWorkspaceFoldersChanged()
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.reorder", "workspace", nil)
	return true
}

func (m *Module) StepWorkspaceFolder(folderID string, delta int) bool {
	if !m.allowWorkspaceChange() {
		return false
	}
	m.materializeFolderOrderIfAuto()
	next, ok := codews.StepMoveFolder(m.codeWS.Data.Folders, folderID, delta)
	if !ok {
		return false
	}
	m.codeWS.Data.Folders = next
	m.markWorkspaceFoldersChanged()
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	return true
}

func (m *Module) MoveWorkspaceFolderEdge(folderID string, toTop bool) bool {
	if !m.allowWorkspaceChange() {
		return false
	}
	m.materializeFolderOrderIfAuto()
	next, ok := codews.MoveFolderToEdge(m.codeWS.Data.Folders, folderID, toTop)
	if !ok {
		return false
	}
	m.codeWS.Data.Folders = next
	m.markWorkspaceFoldersChanged()
	m.saveCodeWorkspaceAsync()
	m.syncActiveWorkspaceFileAsync()
	return true
}

func (m *Module) RenameWorkspaceFolder(folderID, alias string) {
	if !m.allowWorkspaceChange() {
		return
	}
	for i := range m.codeWS.Data.Folders {
		if m.codeWS.Data.Folders[i].ID == folderID {
			trimmed := strings.TrimSpace(alias)
			if trimmed == "" {
				trimmed = codews.DefaultFolderDisplayName(m.codeWS.Data.Folders[i].Path)
			}
			m.codeWS.Data.Folders[i].Name = trimmed
			m.markWorkspaceFoldersChanged()
			m.sidebarRev.Bump()
			m.saveCodeWorkspaceAsync()
			m.syncActiveWorkspaceFileAsync()
			m.toast(i18n.T("t_codews_toast_folder_renamed"), trimmed, "success")
			return
		}
	}
}

func (m *Module) OpenRenameWorkspaceFolderModal(folderID string) {
	if !m.allowWorkspaceChange() {
		return
	}
	for _, f := range m.codeWS.Data.Folders {
		if f.ID == folderID {
			m.codeWS.RenameModal = workspaceRenameModalState{
				Open:     true,
				FolderID: f.ID,
				Path:     f.Path,
				Alias:    f.Name,
			}
			m.bumpOverlayVisibility()
			return
		}
	}
}

func (m *Module) CommitRenameWorkspaceFolderModal() {
	if !m.allowWorkspaceChange() {
		return
	}
	if !m.codeWS.RenameModal.Open {
		return
	}
	m.RenameWorkspaceFolder(m.codeWS.RenameModal.FolderID, m.codeWS.RenameModal.Alias)
	m.codeWS.RenameModal.Open = false
	m.bumpOverlayVisibility(&m.sidebarRev, &m.dockRev, &m.canvasRev)
}

func (m *Module) OpenCreateWorkspaceModal() {
	if m.workspaceChangesBlocked() {
		return
	}
	m.codeWS.CreateModal = workspaceCreateModalState{
		Gen:     m.codeWS.CreateModal.Gen + 1,
		Open:    true,
		Name:    "",
		CopyCur: false,
	}
	m.bumpOverlayVisibility()
}

func (m *Module) BrowseCreateWorkspacePathAsync() {
	if m.workspaceChangesBlocked() {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		return
	}
	gen := m.codeWS.CreateModal.Gen
	parent := m.window()
	title := i18n.T("t_codews_dialog_save_ws_as")
	defName := codews.SanitizeWorkspaceFileName(firstNonEmpty(m.codeWS.CreateModal.Name, "workspace"))
	defPath := filepath.Join(m.codeWorkspacesDir(), defName)
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defPath,
			Filters: []mygo.FileFilter{
				{Name: "AgentDeck Workspace (*.deck_ws.json)", Extensions: []string{"json"}},
			},
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		m.updateUI(func() {
			if !m.codeWS.CreateModal.Open || m.codeWS.CreateModal.Gen != gen || m.codeWS.CreateModal.Busy {
				return
			}
			if !codews.IsAgentDeckWorkspaceFile(dst) {
				dst = strings.TrimSuffix(dst, ".json") + codews.WorkspaceFileExt
			}
			m.codeWS.CreateModal.CustomPath = dst
			if strings.TrimSpace(m.codeWS.CreateModal.Name) == "" {
				m.codeWS.CreateModal.Name = codews.WorkspaceDisplayNameFromPath(dst)
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) CommitCreateWorkspaceModal() {
	if m.workspaceChangesBlocked() {
		m.codeWS.CreateModal.ErrMsg = i18n.FormatError(workspaceOperationBusyError())
		return
	}
	if err := m.requireWritableWorkspace(); err != nil {
		m.codeWS.CreateModal.ErrMsg = i18n.FormatError(err)
		return
	}
	name := strings.TrimSpace(m.codeWS.CreateModal.Name)
	if name == "" {
		m.codeWS.CreateModal.ErrMsg = i18n.T("t_codews_err_ws_name_empty")
		return
	}
	var folders []codews.WorkspaceFolder
	if m.codeWS.CreateModal.CopyCur {
		folders = append([]codews.WorkspaceFolder(nil), m.codeWS.Data.Folders...)
	}
	if !m.shouldRunWorkspaceIOAsync() || m.isDemo() {
		if _, err := m.CreateWorkspaceFile(name, m.codeWS.CreateModal.CustomPath, folders, true); err != nil {
			m.codeWS.CreateModal.ErrMsg = err.Error()
			m.modalRev.Bump()
			return
		}
		m.codeWS.CreateModal.Open = false
		m.bumpOverlayVisibility(&m.sidebarRev, &m.editorRev, &m.dockRev, &m.canvasRev, &m.termRev)
		return
	}
	op, err := m.beginWorkspaceOperation()
	if err != nil {
		m.codeWS.CreateModal.ErrMsg = i18n.FormatError(err)
		return
	}
	m.codeWS.CreateModal.Busy = true
	m.codeWS.CreateModal.ErrMsg = ""
	customPath := m.codeWS.CreateModal.CustomPath
	managedDir := m.codeWorkspacesDir()
	q := m.ensureWSFileQueue()
	preSave := m.currentWorkspaceSaveRequest()
	go func() {
		target := strings.TrimSpace(customPath)
		var err error
		if target == "" {
			if managedDir == "" {
				err = fmt.Errorf("workspaces directory is unavailable")
			} else {
				target = codews.UniqueManagedWorkspacePath(managedDir, name)
			}
		} else {
			target = filepath.Clean(target)
			if !codews.IsAgentDeckWorkspaceFile(target) {
				target = strings.TrimSuffix(target, ".json") + codews.WorkspaceFileExt
			}
		}
		if preSave != nil {
			if saveErr := <-preSave; saveErr != nil {
				err = saveErr
			}
		}
		if err == nil {
			err = q.SaveWSFileSync(target, name, folders, managedDir, m.makeManagedUpdateCallback())
		}
		var doc codews.WorkspaceDocument
		var loaded []codews.WorkspaceFolder
		var managed []codews.WorkspaceSummary
		if err == nil {
			doc, loaded, err = codews.LoadWorkspaceFile(target)
		}
		if err == nil && managedDir != "" {
			managed, _ = codews.ListManagedWorkspaces(managedDir)
		}
		m.updateUI(func() {
			m.codeWS.CreateModal.Busy = false
			if err != nil {
				m.codeWS.CreateModal.ErrMsg = err.Error()
				m.modalRev.Bump()
			} else {
				m.codeWS.CreateModal.Open = false
				m.trackFeature(telemetry.CategoryWorkspace, "workspace.file.create", "workspace", nil)
				m.applyLoadedWorkspaceToState(target, doc, loaded, managed)
				m.bumpOverlayVisibility(&m.sidebarRev, &m.editorRev, &m.dockRev, &m.canvasRev, &m.termRev)
			}
			m.finishWorkspaceOperation(op, err)
		})
	}()
}

// --- Universal Workspace Import Modal ---

func (m *Module) OpenWorkspaceImportModal(initialPaths ...string) {
	if m.workspaceChangesBlocked() {
		m.toast(i18n.T("t_codews_toast_ws_import_failed"), i18n.FormatError(workspaceOperationBusyError()), "error")
		return
	}
	nextGen := m.codeWS.ImportModal.Gen + 1
	m.codeWS.ImportModal = workspaceImportModalState{
		Open:              true,
		Gen:               nextGen,
		PreviewLimit:      defaultImportPreviewPageSize,
		TargetMode:        "merge",
		SwitchAfterCreate: true,
	}
	if len(initialPaths) > 0 {
		if m.shouldRunWorkspaceIOAsync() {
			m.AddFilesToWorkspaceImportAsync(initialPaths)
		} else {
			m.AddFilesToWorkspaceImport(initialPaths)
		}
	}
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.import_modal.open", "workspace", nil)
	m.bumpOverlayVisibility()
}

func (m *Module) applyParsedBatchToImportModal(batch []parsedSourceBatchItem) {
	im := &m.codeWS.ImportModal
	im.ParseErr = ""
	if im.PreviewLimit <= 0 {
		im.PreviewLimit = defaultImportPreviewPageSize
	}

	existingCur := m.currentWorkspacePathSet()
	seenInPreview := make(map[string]bool, len(im.Items))
	anyValidDir := false
	for _, it := range im.Items {
		seenInPreview[it.ID] = true
		if it.IsValidDir() {
			anyValidDir = true
		}
	}

	var errs []string
	addedItems := make([]codews.ParsedWorkspaceItem, 0, 16)
	for _, entry := range batch {
		if entry.err != nil {
			errs = append(errs, filepath.Base(entry.path)+": "+entry.err.Error())
			continue
		}
		label := filepath.Base(entry.path)
		if entry.path == "paste" {
			label = i18n.T("t_codews_import_source_paste")
		}
		im.Sources = appendUniqueImportSource(im.Sources, workspaceImportSource{
			Path:   entry.path,
			Label:  label,
			Format: entry.res.Format,
			Count:  len(entry.res.Items),
		})
		if len(entry.res.Warnings) > 0 {
			im.Warnings = append(im.Warnings, entry.res.Warnings...)
		}
		if strings.TrimSpace(im.NewWorkspaceName) == "" && strings.TrimSpace(entry.res.SuggestedName) != "" {
			im.NewWorkspaceName = entry.res.SuggestedName
		}
		for _, item := range entry.res.Items {
			if seenInPreview[item.ID] {
				continue
			}
			seenInPreview[item.ID] = true
			item.Duplicate = existingCur[item.ID]
			if item.IsValidDir() {
				anyValidDir = true
			}
			addedItems = append(addedItems, item)
		}
	}

	for i := range addedItems {
		it := &addedItems[i]
		if it.Exists && !it.IsDir {
			it.Selected = false
			continue
		}
		if im.TargetMode == "new" {
			it.Selected = it.IsValidDir() || (!it.Exists && !anyValidDir)
		} else {
			it.Selected = !it.Duplicate && (it.IsValidDir() || (!it.Exists && !anyValidDir))
		}
	}
	im.Items = append(im.Items, addedItems...)

	if len(errs) > 0 {
		im.ParseErr = strings.Join(errs, "; ")
	}
}

func parsePathsBatch(paths []string) []parsedSourceBatchItem {
	out := make([]parsedSourceBatchItem, 0, len(paths))
	for _, raw := range paths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" || clean == "." {
			continue
		}
		res, err := codews.ParseAnyWorkspaceFile(clean)
		out = append(out, parsedSourceBatchItem{path: clean, res: res, err: err})
	}
	return out
}

func (m *Module) AddFilesToWorkspaceImport(paths []string) {
	if len(paths) == 0 || m.codeWS.ImportModal.Committing {
		return
	}
	batch := parsePathsBatch(paths)
	m.applyParsedBatchToImportModal(batch)
}

func (m *Module) beginWorkspaceImportParse() (uint64, bool) {
	im := &m.codeWS.ImportModal
	if !im.Open || im.Committing {
		return 0, false
	}
	im.ParsingJobs++
	im.Parsing = true
	im.ParseErr = ""
	return im.Gen, true
}

func (m *Module) finishWorkspaceImportParse(gen uint64) bool {
	im := &m.codeWS.ImportModal
	if !im.Open || im.Gen != gen {
		return false
	}
	if im.ParsingJobs > 0 {
		im.ParsingJobs--
	}
	im.Parsing = im.ParsingJobs > 0
	return true
}

func (m *Module) AddFilesToWorkspaceImportAsync(paths []string) {
	if len(paths) == 0 {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		m.AddFilesToWorkspaceImport(paths)
		return
	}
	copied := append([]string(nil), paths...)
	gen, ok := m.beginWorkspaceImportParse()
	if !ok {
		return
	}
	go func() {
		batch := parsePathsBatch(copied)
		m.updateUI(func() {
			if !m.finishWorkspaceImportParse(gen) {
				return
			}
			m.applyParsedBatchToImportModal(batch)
		})
	}()
}

func (m *Module) ParsePastedWorkspaceImport() {
	im := &m.codeWS.ImportModal
	if im.Committing {
		return
	}
	raw := strings.TrimSpace(im.PasteText)
	if raw == "" {
		im.ParseErr = i18n.T("t_codews_import_paste_empty")
		return
	}
	baseDir := ""
	if af := m.activeCodeFolder(); af != nil {
		baseDir = filepath.Dir(af.Path)
	}
	if m.shouldRunWorkspaceIOAsync() {
		gen, ok := m.beginWorkspaceImportParse()
		if !ok {
			return
		}
		go func() {
			res, err := codews.ParseAnyWorkspaceContent("paste", baseDir, raw)
			m.updateUI(func() {
				if !m.finishWorkspaceImportParse(gen) {
					return
				}
				if err != nil {
					m.codeWS.ImportModal.ParseErr = err.Error()
					return
				}
				before := len(m.codeWS.ImportModal.Items)
				m.applyParsedBatchToImportModal([]parsedSourceBatchItem{{path: "paste", res: res}})
				if len(m.codeWS.ImportModal.Items) > before && strings.TrimSpace(m.codeWS.ImportModal.PasteText) == raw {
					m.codeWS.ImportModal.PasteText = ""
					m.codeWS.ImportModal.PasteOpen = false
				}
			})
		}()
		return
	}

	res, err := codews.ParseAnyWorkspaceContent("paste", baseDir, raw)
	if err != nil {
		im.ParseErr = err.Error()
		return
	}
	before := len(im.Items)
	m.applyParsedBatchToImportModal([]parsedSourceBatchItem{{path: "paste", res: res}})
	if len(im.Items) > before {
		im.PasteText = ""
		im.PasteOpen = false
	}
}

func (m *Module) SetWorkspaceImportTargetMode(mode string) {
	if m.codeWS.ImportModal.Committing {
		return
	}
	if mode != "new" {
		mode = "merge"
	}
	im := &m.codeWS.ImportModal
	if im.TargetMode == mode {
		return
	}
	im.TargetMode = mode
	anyValidDir := false
	for _, it := range im.Items {
		if it.IsValidDir() {
			anyValidDir = true
			break
		}
	}
	if mode == "new" {
		for i := range im.Items {
			if im.Items[i].Exists && !im.Items[i].IsDir {
				im.Items[i].Selected = false
				continue
			}
			if im.Items[i].Duplicate && (im.Items[i].IsValidDir() || (!im.Items[i].Exists && !anyValidDir)) {
				im.Items[i].Selected = true
			}
		}
	} else {
		for i := range im.Items {
			if im.Items[i].Duplicate || (im.Items[i].Exists && !im.Items[i].IsDir) {
				im.Items[i].Selected = false
			}
		}
	}
	m.modalRev.Bump()
}

func (m *Module) SelectWorkspaceImportPreset(preset string) {
	im := &m.codeWS.ImportModal
	if im.Committing {
		return
	}
	for i := range im.Items {
		isRegularFile := im.Items[i].Exists && !im.Items[i].IsDir
		switch preset {
		case "all":
			im.Items[i].Selected = !isRegularFile
		case "none":
			im.Items[i].Selected = false
		case "valid":
			if im.TargetMode == "new" {
				im.Items[i].Selected = im.Items[i].IsValidDir()
			} else {
				im.Items[i].Selected = im.Items[i].IsValidDir() && !im.Items[i].Duplicate
			}
		case "new_only":
			im.Items[i].Selected = !im.Items[i].Duplicate && !isRegularFile
		}
	}
	m.modalRev.Bump()
}

func (m *Module) ClearWorkspaceImportSources() {
	if m.codeWS.ImportModal.Committing {
		return
	}
	m.codeWS.ImportModal.Gen++
	m.codeWS.ImportModal.Parsing = false
	m.codeWS.ImportModal.ParsingJobs = 0
	m.codeWS.ImportModal.Sources = nil
	m.codeWS.ImportModal.Items = nil
	m.codeWS.ImportModal.Warnings = nil
	m.codeWS.ImportModal.ParseErr = ""
	m.codeWS.ImportModal.FilterQuery = ""
	m.codeWS.ImportModal.LastFilter = ""
	m.codeWS.ImportModal.PreviewLimit = defaultImportPreviewPageSize
	m.modalRev.Bump()
}

func (m *Module) BrowseImportWorkspaceFilesAsync() {
	if m.isDemo() || m.disableDesktop() {
		sample := `{"folders":[{"name":"agent_deck","path":"D:/code/ssx/agent_deck"},{"name":"codex","path":"D:/code/github_codex/codex"},{"name":"grok_build","path":"D:/code/github/grok-build"}]}`
		m.codeWS.ImportModal.PasteText = sample
		m.ParsePastedWorkspaceImport()
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_import_pick_files_title")
	defDir := ""
	if cur := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile); cur != "" {
		defDir = filepath.Dir(cur)
	} else if af := m.activeCodeFolder(); af != nil {
		defDir = filepath.Dir(af.Path)
	}
	gen, ok := m.beginWorkspaceImportParse()
	if !ok {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Multiple:    true,
			Filters: []mygo.FileFilter{
				{Name: "All Supported Workspaces", Extensions: []string{"json", "code-workspace", "deckws", "adws", "sublime-project", "sublime-workspace", "sln", "slnx", "yaml", "yml", "toml", "xml", "work", "txt", "list"}},
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			m.updateUI(func() { m.finishWorkspaceImportParse(gen) })
			return
		}
		batch := parsePathsBatch(paths)
		m.updateUI(func() {
			if !m.finishWorkspaceImportParse(gen) {
				return
			}
			m.applyParsedBatchToImportModal(batch)
		})
	}()
}

func (m *Module) BrowseImportWorkspaceDirsAsync() {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_dialog_pick_folder")
	defDir := ""
	if af := m.activeCodeFolder(); af != nil {
		defDir = filepath.Dir(af.Path)
	}
	gen, ok := m.beginWorkspaceImportParse()
	if !ok {
		return
	}
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Directory:   true,
			Multiple:    true,
		})
		if err != nil || len(dirs) == 0 {
			m.updateUI(func() { m.finishWorkspaceImportParse(gen) })
			return
		}
		batch := parsePathsBatch(dirs)
		m.updateUI(func() {
			if !m.finishWorkspaceImportParse(gen) {
				return
			}
			m.applyParsedBatchToImportModal(batch)
		})
	}()
}

func (m *Module) BrowseImportNewWorkspaceSavePathAsync() {
	if m.workspaceChangesBlocked() {
		return
	}
	if m.isDemo() || m.disableDesktop() {
		return
	}
	gen := m.codeWS.ImportModal.Gen
	parent := m.window()
	title := i18n.T("t_codews_dialog_save_ws_as")
	defName := codews.SanitizeWorkspaceFileName(firstNonEmpty(m.codeWS.ImportModal.NewWorkspaceName, "workspace"))
	defPath := filepath.Join(m.codeWorkspacesDir(), defName)
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defPath,
			Filters: []mygo.FileFilter{
				{Name: "AgentDeck Workspace (*.deck_ws.json)", Extensions: []string{"json"}},
			},
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		m.updateUI(func() {
			if !m.codeWS.ImportModal.Open || m.codeWS.ImportModal.Gen != gen || m.codeWS.ImportModal.Committing {
				return
			}
			if !codews.IsAgentDeckWorkspaceFile(dst) {
				dst = strings.TrimSuffix(dst, ".json") + codews.WorkspaceFileExt
			}
			m.codeWS.ImportModal.NewWorkspacePath = dst
			if strings.TrimSpace(m.codeWS.ImportModal.NewWorkspaceName) == "" {
				m.codeWS.ImportModal.NewWorkspaceName = codews.WorkspaceDisplayNameFromPath(dst)
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) collectSelectedImportFolders() ([]codews.WorkspaceFolder, error) {
	im := &m.codeWS.ImportModal
	selected := make([]codews.WorkspaceFolder, 0, len(im.Items))
	now := time.Now().UTC().Format(time.RFC3339)
	skippedNonDir := 0
	for _, it := range im.Items {
		if !it.Selected {
			continue
		}
		if it.Exists && !it.IsDir {
			skippedNonDir++
			continue
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = codews.DefaultFolderDisplayName(it.Path)
		}
		selected = append(selected, codews.WorkspaceFolder{
			ID:           codews.FolderIDForPath(it.Path),
			Name:         name,
			Path:         it.Path,
			Source:       "deck_workspace",
			Pinned:       it.Pinned,
			LastOpenedAt: now,
		})
	}
	if len(selected) == 0 {
		if skippedNonDir > 0 {
			return nil, i18n.NewError("t_codews_import_err_not_dir", "Selected items are files rather than folders and cannot be added as workspace roots", nil, nil)
		}
		return nil, i18n.NewError("t_codews_import_err_none_selected", "Select at least one folder to import", nil, nil)
	}
	return selected, nil
}

func (m *Module) CommitWorkspaceImport() error {
	im := &m.codeWS.ImportModal
	if m.workspaceChangesBlocked() || im.Parsing || im.Committing {
		err := workspaceOperationBusyError()
		im.ParseErr = i18n.FormatError(err)
		return err
	}
	if err := m.requireWritableWorkspace(); err != nil {
		im.ParseErr = i18n.FormatError(err)
		return err
	}
	selected, err := m.collectSelectedImportFolders()
	if err != nil {
		im.ParseErr = i18n.FormatError(err)
		return err
	}

	if im.TargetMode == "new" {
		wsName := strings.TrimSpace(im.NewWorkspaceName)
		if wsName == "" {
			wsName = "imported_workspace"
		}
		targetPath := strings.TrimSpace(im.NewWorkspacePath)
		for _, src := range im.Sources {
			if targetPath != "" && src.Path != "" && src.Path != "paste" && equalPath(targetPath, src.Path) {
				targetPath = ""
				break
			}
		}
		if _, err := m.CreateWorkspaceFile(wsName, targetPath, selected, im.SwitchAfterCreate); err != nil {
			im.ParseErr = err.Error()
			return err
		}
		im.Open = false
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.import.create_new", "workspace", nil)
		return nil
	}

	merged, added := codews.MergeImportedFolders(m.codeWS.Data.Folders, selected)
	wsFile, wsName := m.resolveActiveDeckWorkspaceTarget()
	if m.isActiveWorkspaceFileCorrupt(wsFile) {
		err := i18n.NewError("t_codews_err_ws_corrupt_write", "Active workspace file is corrupted; fix it or switch to another workspace before saving", nil, nil)
		im.ParseErr = i18n.FormatError(err)
		return err
	}
	for i := range merged {
		merged[i].Source = "deck_workspace"
		merged[i].WorkspaceFile = wsFile
	}
	if wsFile != "" && !m.isDemo() {
		if err := m.saveWorkspaceFileThroughQueueSync(wsFile, wsName, merged); err != nil {
			im.ParseErr = err.Error()
			m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
			return err
		}
	}

	m.codeWS.Data.Folders = merged
	m.codeWS.WorkspaceRevision++
	if wsFile != "" {
		oldKey := m.activeWorkspaceScopeKey()
		m.codeWS.Data.ActiveWorkspaceFile = wsFile
		m.codeWS.Data.ActiveWorkspaceName = wsName
		m.migrateActiveWorkspaceKey(oldKey, workspaceScopeKeyForPath(wsFile))
		m.addRecentWorkspace(wsFile)
	}
	m.codeWS.WorkspaceFileDirty = false
	if m.codeWS.Data.ActiveFolderID == "" && len(merged) > 0 {
		m.codeWS.Data.ActiveFolderID = merged[0].ID
	}
	if len(selected) > 0 {
		m.codeWS.Data.ExpandedDirs[selected[0].Path] = true
		m.ensureDirLoaded(selected[0].Path)
	}
	m.saveCodeWorkspaceAsync()
	im.Open = false
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.import.merge", "workspace", nil)
	m.toast(
		i18n.T("t_codews_toast_import_merged"),
		i18n.Tf("t_codews_toast_import_merged_desc", i18n.Args{"added": added, "total": len(merged)}),
		"success",
	)
	return nil
}

func (m *Module) CommitWorkspaceImportAsync() {
	if !m.shouldRunWorkspaceIOAsync() || m.isDemo() {
		_ = m.CommitWorkspaceImport()
		return
	}
	im := &m.codeWS.ImportModal
	if im.Committing || im.Parsing {
		return
	}
	if err := m.requireWritableWorkspace(); err != nil {
		im.ParseErr = i18n.FormatError(err)
		return
	}
	selected, err := m.collectSelectedImportFolders()
	if err != nil {
		im.ParseErr = i18n.FormatError(err)
		return
	}
	mode := im.TargetMode
	curWS := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
	if mode != "new" && m.isActiveWorkspaceFileCorrupt(curWS) {
		im.ParseErr = i18n.T("t_codews_err_ws_corrupt_write")
		return
	}
	op, err := m.beginWorkspaceOperation()
	if err != nil {
		im.ParseErr = i18n.FormatError(err)
		return
	}
	im.Committing = true
	im.ParseErr = ""
	managedDir := m.codeWorkspacesDir()
	q := m.ensureWSFileQueue()
	if mode == "new" {
		wsName := firstNonEmpty(strings.TrimSpace(im.NewWorkspaceName), "imported_workspace")
		target := strings.TrimSpace(im.NewWorkspacePath)
		for _, src := range im.Sources {
			if target != "" && src.Path != "" && src.Path != "paste" && equalPath(target, src.Path) {
				target = ""
				break
			}
		}
		switchNow := im.SwitchAfterCreate
		var preSave <-chan error
		if switchNow {
			preSave = m.currentWorkspaceSaveRequest()
		}
		go func() {
			var err error
			if target == "" {
				if managedDir == "" {
					err = fmt.Errorf("workspaces directory is unavailable")
				} else {
					target = codews.UniqueManagedWorkspacePath(managedDir, wsName)
				}
			} else {
				target = filepath.Clean(target)
				if !codews.IsAgentDeckWorkspaceFile(target) {
					target = strings.TrimSuffix(target, ".json") + codews.WorkspaceFileExt
				}
			}
			if preSave != nil {
				if saveErr := <-preSave; saveErr != nil {
					err = saveErr
				}
			}
			if err == nil {
				err = q.SaveWSFileSync(target, wsName, selected, managedDir, m.makeManagedUpdateCallback())
			}
			var doc codews.WorkspaceDocument
			var loaded []codews.WorkspaceFolder
			var managed []codews.WorkspaceSummary
			if err == nil && switchNow {
				doc, loaded, err = codews.LoadWorkspaceFile(target)
			}
			if err == nil && managedDir != "" {
				managed, _ = codews.ListManagedWorkspaces(managedDir)
			}
			m.updateUI(func() {
				m.codeWS.ImportModal.Committing = false
				if err != nil {
					m.codeWS.ImportModal.ParseErr = err.Error()
					m.modalRev.Bump()
				} else {
					m.codeWS.ImportModal.Open = false
					m.trackFeature(telemetry.CategoryWorkspace, "workspace.import.create_new", "workspace", nil)
					if switchNow {
						m.applyLoadedWorkspaceToState(target, doc, loaded, managed)
					} else {
						m.addRecentWorkspace(target)
						if managed != nil {
							m.codeWS.ManagedWorkspaces = managed
						}
						m.saveCodeWorkspaceAsync()
						m.toast(i18n.T("t_codews_toast_ws_created"), i18n.Tf("t_codews_toast_ws_created_desc", i18n.Args{"name": wsName, "file": filepath.Base(target)}), "success")
					}
					m.bumpOverlayVisibility(&m.sidebarRev, &m.editorRev, &m.dockRev, &m.canvasRev, &m.termRev)
				}
				m.finishWorkspaceOperation(op, err)
			})
		}()
		return
	}
	merged, added := codews.MergeImportedFolders(m.codeWS.Data.Folders, selected)
	wsName := m.activeWorkspaceDisplayName()
	go func() {
		wsFile := curWS
		if !codews.IsAgentDeckWorkspaceFile(wsFile) {
			if curWS != "" {
				wsName = codews.WorkspaceDisplayNameFromPath(curWS)
				wsFile = codews.UniqueManagedWorkspacePath(managedDir, wsName)
			} else {
				wsFile = filepath.Join(managedDir, "default"+codews.WorkspaceFileExt)
			}
		}
		for i := range merged {
			merged[i].Source = "deck_workspace"
			merged[i].WorkspaceFile = wsFile
		}
		var err error
		if managedDir == "" && !codews.IsAgentDeckWorkspaceFile(curWS) {
			err = fmt.Errorf("workspaces directory is unavailable")
		} else {
			err = q.SaveWSFileSync(wsFile, wsName, merged, managedDir, m.makeManagedUpdateCallback())
		}
		m.updateUI(func() {
			m.codeWS.ImportModal.Committing = false
			if err != nil {
				m.codeWS.ImportModal.ParseErr = err.Error()
				m.modalRev.Bump()
				m.toast(i18n.T("t_codews_toast_ws_save_failed"), err.Error(), "error")
			} else {
				oldKey := m.activeWorkspaceScopeKey()
				m.codeWS.Data.Folders = merged
				m.codeWS.WorkspaceRevision++
				m.codeWS.Data.ActiveWorkspaceFile = wsFile
				m.codeWS.Data.ActiveWorkspaceName = wsName
				m.migrateActiveWorkspaceKey(oldKey, workspaceScopeKeyForPath(wsFile))
				m.addRecentWorkspace(wsFile)
				m.codeWS.WorkspaceFileDirty = false
				if m.codeWS.Data.ActiveFolderID == "" && len(merged) > 0 {
					m.codeWS.Data.ActiveFolderID = merged[0].ID
				}
				m.codeWS.Data.ExpandedDirs[selected[0].Path] = true
				m.ensureDirLoaded(selected[0].Path)
				m.saveCodeWorkspaceAsync()
				m.codeWS.ImportModal.Open = false
				m.trackFeature(telemetry.CategoryWorkspace, "workspace.import.merge", "workspace", nil)
				m.toast(i18n.T("t_codews_toast_import_merged"), i18n.Tf("t_codews_toast_import_merged_desc", i18n.Args{"added": added, "total": len(merged)}), "success")
				m.bumpOverlayVisibility(&m.sidebarRev, &m.dockRev, &m.canvasRev)
			}
			m.finishWorkspaceOperation(op, err)
		})
	}()
}

func (m *Module) currentWorkspacePathSet() map[string]bool {
	set := make(map[string]bool, len(m.codeWS.Data.Folders))
	for _, f := range m.codeWS.Data.Folders {
		set[codews.FolderIDForPath(f.Path)] = true
	}
	return set
}

func appendUniqueImportSource(list []workspaceImportSource, item workspaceImportSource) []workspaceImportSource {
	for i := range list {
		if equalPath(list[i].Path, item.Path) {
			list[i] = item
			return list
		}
	}
	return append(list, item)
}

func (m *Module) workspaceFormatLabel(f codews.WorkspaceFormat) string {
	switch f {
	case codews.FormatAgentDeck:
		return i18n.T("t_codews_fmt_agent_deck")
	case codews.FormatVSCode:
		return i18n.T("t_codews_fmt_vscode")
	case codews.FormatSublime:
		return i18n.T("t_codews_fmt_sublime")
	case codews.FormatVisualStudio:
		return i18n.T("t_codews_fmt_vs_sln")
	case codews.FormatJetBrains:
		return i18n.T("t_codews_fmt_jetbrains")
	case codews.FormatPnpm:
		return i18n.T("t_codews_fmt_pnpm")
	case codews.FormatNodeWorkspaces:
		return i18n.T("t_codews_fmt_node_ws")
	case codews.FormatGoWork:
		return i18n.T("t_codews_fmt_go_work")
	case codews.FormatCargo:
		return i18n.T("t_codews_fmt_cargo")
	case codews.FormatPyProject:
		return i18n.T("t_codews_fmt_pyproject")
	case codews.FormatTextList:
		return i18n.T("t_codews_fmt_text_list")
	case codews.FormatDirectory:
		return i18n.T("t_codews_fmt_directory")
	default:
		return i18n.T("t_codews_fmt_generic")
	}
}

func (m *Module) folderSortModeLabel(mode codews.FolderSortMode) string {
	switch mode {
	case codews.FolderSortNameAsc:
		return i18n.T("t_codews_sort_name_asc")
	case codews.FolderSortNameDesc:
		return i18n.T("t_codews_sort_name_desc")
	case codews.FolderSortRecent:
		return i18n.T("t_codews_sort_recent")
	case codews.FolderSortPath:
		return i18n.T("t_codews_sort_path")
	default:
		return i18n.T("t_codews_sort_manual")
	}
}

func (m *Module) hasCodeWorkspaceModalOpen() bool {
	return m.codeWS.ImportModal.Open || m.codeWS.CreateModal.Open || m.codeWS.RenameModal.Open || m.codeWS.DeleteFolderModal.Open
}
