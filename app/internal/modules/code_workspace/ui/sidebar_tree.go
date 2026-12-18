package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sidebarTreeRowKind uint8

const sidebarTreeRowHeight = 24

const (
	sidebarRowRoot sidebarTreeRowKind = iota
	sidebarRowFolderTerms
	sidebarRowDir
	sidebarRowDirTerms
	sidebarRowFile
	sidebarRowStatus
)

// sidebarTreeRow 表示虚拟化左侧目录树扁平列表中的单行可视项。
type sidebarTreeRow struct {
	Key          string
	Kind         sidebarTreeRowKind
	FolderIdx    int
	Folder       codews.WorkspaceFolder
	DirPath      string
	Entry        codews.DirEntry
	Depth        int
	ParentRow    int
	Expanded     bool
	StatusText   string
	StatusDanger bool
	TermKey      string
}

type sidebarStickyItem struct {
	Key      string
	RowIdx   int
	FolderID string
	RootPath string
	DirPath  string
	Name     string
	Depth    int
	IsRoot   bool
}

type sidebarTreeRowsCache struct {
	valid           bool
	foldersFP       uint64
	sortMode        codews.FolderSortMode
	treeFilter      string
	showHidden      bool
	showGitDir      bool
	compactFolders  bool
	dirCacheGen     uint64
	treeRevision    uint64
	workspaceRev    uint64
	termExpandSig   uint64
	watchDirs       map[string]map[string]bool
	rows            []sidebarTreeRow
	indexByFolderID map[string]int
	indexByKey      map[string]int
	hasTermRows     bool
}

func (m *Module) computeExpandedTermsSig(folderTerms map[string][]*embeddedTermSession, dirTerms map[string][]*embeddedTermSession) uint64 {
	h := uint64(fnvOffset64)
	if len(m.codeWS.ExpandedFolderTerms) > 0 {
		h = fnvMixInt(h, len(m.codeWS.ExpandedFolderTerms))
		for fid, open := range m.codeWS.ExpandedFolderTerms {
			if !open {
				continue
			}
			if cnt := len(folderTerms[fid]); cnt > 0 {
				h ^= fnvMixInt(fnvMixStr(fnvOffset64, fid), cnt)
			}
		}
	}
	if len(m.codeWS.ExpandedDirTerms) > 0 {
		h = fnvMixInt(h, len(m.codeWS.ExpandedDirTerms))
		for key, open := range m.codeWS.ExpandedDirTerms {
			if !open {
				continue
			}
			_, dirKey := splitSidebarDirTermKey(key)
			if cnt := len(lookupSidebarDirTerms(dirTerms, dirKey)); cnt > 0 {
				h ^= fnvMixInt(fnvMixStr(fnvOffset64, key), cnt)
			}
		}
	}
	return h
}

func sidebarDirTermKey(folderID, dirPath string) string {
	return folderID + "::" + codews.PathKey(dirPath)
}

func splitSidebarDirTermKey(k string) (folderID, dirPathKey string) {
	if idx := strings.Index(k, "::"); idx > 0 {
		return k[:idx], k[idx+2:]
	}
	return "", k
}

// canonicalSidebarDirKey 将任意目录路径（含 \\wsl.localhost\<distro>\mnt\<drive>\... 或 //wsl$/... 规范键）
// 统一对齐到与 sessionCanonicalDirKey 一致的规范键，保证 WSL UNC 工作区与 Windows/WSL 终端无缝命中。
func canonicalSidebarDirKey(dirPath string) string {
	trimmed := strings.TrimSpace(dirPath)
	if trimmed == "" {
		return ""
	}
	if isWSLUNCFast(trimmed) {
		if _, u, ok := envscan.ToWSLUnixPath(trimmed); ok {
			uClean := cleanUnixPathExact(u)
			if isWindowsMountUnixPath(uClean) {
				return unixMountToWinSlashLower(uClean)
			}
		}
	}
	return codews.PathKey(trimmed)
}

func lookupSidebarDirTerms(dirTerms map[string][]*embeddedTermSession, dirPath string) []*embeddedTermSession {
	if len(dirTerms) == 0 {
		return nil
	}
	if list := dirTerms[dirPath]; len(list) > 0 {
		return list
	}
	if pk := codews.PathKey(dirPath); pk != "" && pk != dirPath {
		if list := dirTerms[pk]; len(list) > 0 {
			return list
		}
	}
	if ck := canonicalSidebarDirKey(dirPath); ck != "" {
		return dirTerms[ck]
	}
	return nil
}

func lookupSidebarDirRun(dirRun map[string]int, dirPath string) int {
	if len(dirRun) == 0 {
		return 0
	}
	if n := dirRun[dirPath]; n > 0 {
		return n
	}
	if pk := codews.PathKey(dirPath); pk != "" && pk != dirPath {
		if n := dirRun[pk]; n > 0 {
			return n
		}
	}
	if ck := canonicalSidebarDirKey(dirPath); ck != "" {
		return dirRun[ck]
	}
	return 0
}

// sessionCanonicalWindowsOrWSLKey 将终端宿主的工作目录规范化为与 codews.PathKey 一致的键，
// 使 Windows 路径（D:\code\ssx\agent_deck）与 WSL 挂载路径（/mnt/d/code/ssx/agent_deck）无缝汇聚到同一目录键。
func (m *Module) sessionCanonicalDirKey(idx *workspaceFolderIndex, hostSess *embeddedTermSession) string {
	if hostSess == nil {
		return ""
	}
	ap := hostSess.activePane()
	if ap == nil {
		return ""
	}
	rawDir := strings.TrimSpace(ap.currentDir())
	if rawDir == "" {
		rawDir = strings.TrimSpace(ap.Spec.DisplayDir)
	}
	if rawDir == "" {
		return ""
	}
	if isWSLUNCFast(rawDir) {
		if _, u, ok := envscan.ToWSLUnixPath(rawDir); ok {
			uClean := cleanUnixPathExact(u)
			if isWindowsMountUnixPath(uClean) {
				return unixMountToWinSlashLower(uClean)
			}
		}
		return codews.PathKey(rawDir)
	}
	if rawDir[0] == '/' {
		uClean := cleanUnixPathExact(rawDir)
		if isWindowsMountUnixPath(uClean) {
			return unixMountToWinSlashLower(uClean)
		}
		syncedFolderID := ""
		if idx != nil && hostSess.ProjectID != "" {
			if fid := idx.byFolderID[hostSess.ProjectID]; fid != "" {
				syncedFolderID = fid
			} else {
				syncedFolderID = idx.bySyncedProjID[hostSess.ProjectID]
			}
		}
		distroLow := sessionWSLDistroLower(idx, hostSess, syncedFolderID)
		if distroLow != "" {
			return "//wsl.localhost/" + distroLow + uClean
		}
		return uClean
	}
	return codews.PathKey(rawDir)
}

// aggregateSidebarDirSessions 一次 O(S) 遍历同时聚合：
// 1. 根文件夹级终端列表与运行数（与 aggregateSidebarFolderSessions 完全一致）；
// 2. 子目录级规范路径终端列表与运行数（含所有祖先子目录，支持在父容器下每个子项目行精准显示徽章与子列表）。
func (m *Module) aggregateSidebarDirSessions(folders []codews.WorkspaceFolder) (
	folderTerms map[string][]*embeddedTermSession,
	folderRun map[string]int,
	dirTerms map[string][]*embeddedTermSession,
	dirRun map[string]int,
) {
	folderTerms, folderRun = m.aggregateSidebarFolderSessions(folders)
	if len(m.term.Sessions) == 0 || len(folders) == 0 {
		return folderTerms, folderRun, nil, nil
	}
	dirTerms = make(map[string][]*embeddedTermSession, len(m.term.Sessions)*2)
	dirRun = make(map[string]int, len(m.term.Sessions)*2)
	idx := m.ensureFolderIndex()

	type wslFolderAlias struct {
		rootKey   string
		uncPrefix string
		winKey    string
		linuxAlt  string
	}
	var wslAliases []wslFolderAlias
	for _, f := range folders {
		if !isWSLUNCFast(f.Path) {
			continue
		}
		fKey := strings.TrimRight(codews.PathKey(f.Path), "/")
		distro, u, ok := envscan.ToWSLUnixPath(f.Path)
		if !ok || fKey == "" {
			continue
		}
		distroLow := strings.ToLower(distro)
		uncPrefix := "//wsl.localhost/" + distroLow
		linuxAlt := "//wsl$/" + distroLow
		if strings.HasPrefix(fKey, "//wsl$/") {
			uncPrefix = "//wsl$/" + distroLow
			linuxAlt = "//wsl.localhost/" + distroLow
		}
		uClean := cleanUnixPathExact(u)
		winKey := ""
		if isWindowsMountUnixPath(uClean) {
			winKey = unixMountToWinSlashLower(uClean)
		}
		wslAliases = append(wslAliases, wslFolderAlias{
			rootKey:   fKey,
			uncPrefix: uncPrefix,
			winKey:    winKey,
			linuxAlt:  linuxAlt,
		})
	}

	recordChain := func(startKey string, seen map[string]struct{}, s *embeddedTermSession, running bool) {
		cur := strings.TrimRight(startKey, "/")
		for depth := 0; depth < 14 && cur != ""; depth++ {
			if seen != nil {
				if _, dup := seen[cur]; dup {
					break
				}
				seen[cur] = struct{}{}
			}
			dirTerms[cur] = append(dirTerms[cur], s)
			if running {
				dirRun[cur]++
			}
			slash := strings.LastIndexByte(cur, '/')
			if slash <= 0 {
				break
			}
			parent := cur[:slash]
			// 停止于 Windows 盘符根（如 "d:"）或 WSL 根（"//wsl.localhost/ubuntu" / "//wsl$/ubuntu"）
			if len(parent) <= 2 || parent == "//wsl.localhost" || parent == "//wsl$" {
				break
			}
			cur = parent
		}
	}

	for _, s := range m.term.Sessions {
		if s == nil || !m.sessionBelongsToActiveWorkspace(s) {
			continue
		}
		hostSess := m.workspaceCardHostSession(s)
		dirKey := m.sessionCanonicalDirKey(idx, hostSess)
		if dirKey == "" {
			continue
		}
		running := s.hasRunningPane()
		var rawDir string
		if hostSess != nil {
			if ap := hostSess.activePane(); ap != nil {
				rawDir = strings.TrimSpace(ap.currentDir())
				if rawDir == "" {
					rawDir = strings.TrimSpace(ap.Spec.DisplayDir)
				}
			}
		}

		var extraKeys []string
		if rawDir != "" && isWSLUNCFast(rawDir) {
			if rk := strings.TrimRight(codews.PathKey(rawDir), "/"); rk != "" && rk != dirKey {
				extraKeys = append(extraKeys, rk)
			}
		}
		if len(wslAliases) > 0 {
			var rawUnix string
			if rawDir != "" {
				if isWSLUNCFast(rawDir) {
					if _, u, ok := envscan.ToWSLUnixPath(rawDir); ok {
						rawUnix = cleanUnixPathExact(u)
					}
				} else if rawDir[0] == '/' {
					rawUnix = cleanUnixPathExact(rawDir)
				}
			}
			rawWinSlash := ""
			if rawDir != "" && rawUnix == "" {
				rawWinSlash = strings.TrimRight(strings.ReplaceAll(rawDir, `\`, "/"), "/")
			}
			for _, al := range wslAliases {
				if al.winKey != "" {
					if dirKey == al.winKey || strings.HasPrefix(dirKey, al.winKey+"/") {
						suffix := dirKey[len(al.winKey):]
						if rawUnix != "" && isWindowsMountUnixPath(rawUnix) {
							winOff := 6 + (len(al.winKey) - 2)
							if winOff >= 0 && winOff <= len(rawUnix) {
								cand := rawUnix[winOff:]
								if len(cand) == len(suffix) && strings.EqualFold(cand, suffix) {
									suffix = cand
								}
							}
						} else if rawWinSlash != "" && len(rawWinSlash) >= len(al.winKey) {
							cand := rawWinSlash[len(al.winKey):]
							if len(cand) == len(suffix) && strings.EqualFold(cand, suffix) {
								suffix = cand
							}
						}
						if mapped := al.rootKey + suffix; mapped != dirKey {
							extraKeys = append(extraKeys, mapped)
						}
					}
				} else if strings.HasPrefix(dirKey, al.linuxAlt+"/") {
					if mapped := al.uncPrefix + dirKey[len(al.linuxAlt):]; mapped != dirKey {
						extraKeys = append(extraKeys, mapped)
					}
				}
			}
		}

		var seen map[string]struct{}
		if len(extraKeys) > 0 {
			seen = make(map[string]struct{}, 16)
		}
		recordChain(dirKey, seen, s, running)
		for _, ek := range extraKeys {
			recordChain(ek, seen, s, running)
		}
	}
	return folderTerms, folderRun, dirTerms, dirRun
}

// ensureSidebarTreeRows 维护左侧虚拟化目录树的扁平可见行列表（命中版本缓存时 O(1) 零堆分配）。
func (m *Module) ensureSidebarTreeRows(
	folders []codews.WorkspaceFolder,
	folderTerms map[string][]*embeddedTermSession,
	dirTerms map[string][]*embeddedTermSession,
) ([]sidebarTreeRow, map[string]int) {
	foldersFP := m.computeOrderedFoldersListFP(folders)
	termSig := m.computeExpandedTermsSig(folderTerms, dirTerms)
	cache := &m.codeWS.treeRowsCache
	if cache.valid &&
		cache.foldersFP == foldersFP &&
		cache.sortMode == m.codeWS.Data.FolderSortMode &&
		cache.treeFilter == m.codeWS.TreeFilter &&
		cache.showHidden == m.codeWS.Data.ShowHiddenFiles &&
		cache.showGitDir == m.codeWS.Data.ShowGitDir &&
		cache.compactFolders == !m.codeWS.Data.DisableCompactFolders &&
		cache.dirCacheGen == m.codeWS.DirCacheGen &&
		cache.treeRevision == m.codeWS.TreeRevision &&
		cache.workspaceRev == m.codeWS.WorkspaceRevision &&
		cache.termExpandSig == termSig {
		return cache.rows, cache.indexByFolderID
	}

	indexByID := make(map[string]int, len(folders))
	rows := make([]sidebarTreeRow, 0, len(folders)*2)
	watchDirs := make(map[string]map[string]bool)
	expFolderTerms := m.ensureExpandedFolderTermsMap()
	expDirTerms := m.ensureExpandedDirTermsMap()

	var appendDirChildren func(folder codews.WorkspaceFolder, folderIdx int, dirPath string, depth, parentRow int)
	appendDirChildren = func(folder codews.WorkspaceFolder, folderIdx int, dirPath string, depth, parentRow int) {
		if depth > 40 {
			return
		}
		if !codews.IsRemoteSSHURI(folder.Path) && !codews.IsRemoteSSHURI(dirPath) {
			if mDir := watchDirs[folder.Path]; mDir != nil {
				mDir[dirPath] = true
			}
		}
		if errMsg := m.codeWS.DirErrors[dirPath]; errMsg != "" {
			rows = append(rows, sidebarTreeRow{
				Key:          "s:" + folder.ID + ":" + dirPath,
				Kind:         sidebarRowStatus,
				FolderIdx:    folderIdx,
				Folder:       folder,
				DirPath:      dirPath,
				Depth:        depth,
				ParentRow:    parentRow,
				StatusText:   errMsg,
				StatusDanger: true,
			})
			return
		}
		entries, loaded := m.codeWS.DirCache[dirPath]
		if !loaded {
			m.ensureDirLoaded(dirPath)
			if _, loading := m.codeWS.DirLoading[dirPath]; loading {
				rows = append(rows, sidebarTreeRow{
					Key:        "s:" + folder.ID + ":" + dirPath,
					Kind:       sidebarRowStatus,
					FolderIdx:  folderIdx,
					Folder:     folder,
					DirPath:    dirPath,
					Depth:      depth,
					ParentRow:  parentRow,
					StatusText: i18n.T("t_common_loading"),
				})
			}
			return
		}
		if len(entries) == 0 {
			return
		}
		// 单层目录已经在后台排序完毕。整层进入虚拟列表，滚动时只构建视口内的行。
		rows = slices.Grow(rows, len(entries))
		for _, ent := range entries {
			if !m.treeEntryVisible(ent) {
				continue
			}
			if ent.IsDir {
				dispName, leafEnt, exp := m.resolveCompactDirChain(folder.ID, folder.Path, ent)
				// A compact row also depends on the intermediate directories (local folders only; SSH roots are never watched, #2).
				if !codews.IsRemoteSSHURI(folder.Path) && watchDirs[folder.Path] != nil {
					for d := leafEnt.Path; d != ent.Path; {
						parent := filepath.Dir(d)
						if parent == d {
							break
						}
						watchDirs[folder.Path][parent] = true
						d = parent
					}
				}
				leafEnt.Name = dispName
				dtKey := sidebarDirTermKey(folder.ID, leafEnt.Path)
				rowIdx := len(rows)
				rows = append(rows, sidebarTreeRow{
					Key:       "d:" + folder.ID + ":" + leafEnt.Path,
					Kind:      sidebarRowDir,
					FolderIdx: folderIdx,
					Folder:    folder,
					DirPath:   leafEnt.Path,
					Entry:     leafEnt,
					Depth:     depth,
					ParentRow: parentRow,
					Expanded:  exp,
					TermKey:   dtKey,
				})
				if expDirTerms[dtKey] && len(lookupSidebarDirTerms(dirTerms, leafEnt.Path)) > 0 {
					rows = append(rows, sidebarTreeRow{
						Key:       "dt:" + folder.ID + ":" + leafEnt.Path,
						Kind:      sidebarRowDirTerms,
						FolderIdx: folderIdx,
						Folder:    folder,
						DirPath:   leafEnt.Path,
						Entry:     leafEnt,
						Depth:     depth + 1,
						ParentRow: rowIdx,
						TermKey:   dtKey,
					})
				}
				if exp {
					appendDirChildren(folder, folderIdx, leafEnt.Path, depth+1, rowIdx)
				}
				continue
			}
			rows = append(rows, sidebarTreeRow{
				Key:       "f:" + folder.ID + ":" + ent.Path,
				Kind:      sidebarRowFile,
				FolderIdx: folderIdx,
				Folder:    folder,
				DirPath:   dirPath,
				Entry:     ent,
				Depth:     depth,
				ParentRow: parentRow,
			})
		}
	}

	for idx, f := range folders {
		indexByID[f.ID] = idx
		exp := m.isWorkspaceDirExpanded(f.ID, f.Path, f.Path)
		rootRowIdx := len(rows)
		rows = append(rows, sidebarTreeRow{
			Key:       "r:" + f.ID,
			Kind:      sidebarRowRoot,
			FolderIdx: idx,
			Folder:    f,
			DirPath:   f.Path,
			Depth:     0,
			ParentRow: -1,
			Expanded:  exp,
		})
		if expFolderTerms[f.ID] && len(folderTerms[f.ID]) > 0 {
			rows = append(rows, sidebarTreeRow{
				Key:       "rt:" + f.ID,
				Kind:      sidebarRowFolderTerms,
				FolderIdx: idx,
				Folder:    f,
				DirPath:   f.Path,
				Depth:     1,
				ParentRow: rootRowIdx,
			})
		}
		if exp {
			if !codews.IsRemoteSSHURI(f.Path) {
				watchDirs[f.Path] = make(map[string]bool)
			}
			appendDirChildren(f, idx, f.Path, 1, rootRowIdx)
		}
	}

	cache.valid = true
	cache.foldersFP = foldersFP
	cache.sortMode = m.codeWS.Data.FolderSortMode
	cache.treeFilter = m.codeWS.TreeFilter
	cache.showHidden = m.codeWS.Data.ShowHiddenFiles
	cache.showGitDir = m.codeWS.Data.ShowGitDir
	cache.compactFolders = !m.codeWS.Data.DisableCompactFolders
	cache.dirCacheGen = m.codeWS.DirCacheGen
	cache.treeRevision = m.codeWS.TreeRevision
	cache.workspaceRev = m.codeWS.WorkspaceRevision
	cache.termExpandSig = termSig
	cache.watchDirs = watchDirs
	cache.rows = rows
	cache.indexByFolderID = indexByID
	cache.indexByKey = make(map[string]int, len(rows))
	cache.hasTermRows = false
	for i := range rows {
		cache.indexByKey[rows[i].Key] = i
		if rows[i].Kind == sidebarRowFolderTerms || rows[i].Kind == sidebarRowDirTerms {
			cache.hasTermRows = true
		}
	}
	m.reconcileTreeSelection()
	return rows, indexByID
}

func (m *Module) computeOrderedFoldersListFP(folders []codews.WorkspaceFolder) uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(folders))
	for i := range folders {
		f := &folders[i]
		h = fnvMixStr(h, f.ID)
		h = fnvMixStr(h, f.Name)
		h = fnvMixStr(h, f.Path)
		if f.Pinned {
			h = fnvMixInt(h, 1)
		} else {
			h = fnvMixInt(h, 2)
		}
	}
	return h
}

// computeSidebarStickyChain 计算当前滚动视口顶部应吸顶展示的祖先目录链（最多 4 层，对齐 VS Code Tree Sticky Scroll）。
func computeSidebarStickyChain(rows []sidebarTreeRow, firstVisible int, maxLevels int) []sidebarStickyItem {
	if len(rows) == 0 || firstVisible <= 0 || firstVisible >= len(rows) || maxLevels <= 0 {
		return nil
	}
	topRow := rows[firstVisible]
	pIdx := topRow.ParentRow
	if pIdx < 0 {
		return nil
	}
	var rev []sidebarStickyItem
	for pIdx >= 0 && pIdx < len(rows) {
		pr := rows[pIdx]
		if pr.Kind == sidebarRowRoot || pr.Kind == sidebarRowDir {
			name := pr.Folder.Name
			if pr.Kind == sidebarRowDir {
				name = pr.Entry.Name
			}
			rev = append(rev, sidebarStickyItem{
				Key:      pr.Key,
				RowIdx:   pIdx,
				FolderID: pr.Folder.ID,
				RootPath: pr.Folder.Path,
				DirPath:  pr.DirPath,
				Name:     uikit.DisplayFileName(name),
				Depth:    pr.Depth,
				IsRoot:   pr.Kind == sidebarRowRoot,
			})
		}
		pIdx = pr.ParentRow
	}
	if len(rev) == 0 {
		return nil
	}
	// 反转得到根到子的顺序
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	if len(rev) > maxLevels {
		rev = rev[len(rev)-maxLevels:]
	}
	return rev
}

// renderVirtualizedWorkspaceTree 以虚拟化 ui.List + 稳定行 Key 锚定 + VS Code 缩进参考线与 Sticky Scroll 渲染左侧工作区目录树。
func (m *Module) renderVirtualizedWorkspaceTree(
	p uikit.Palette,
	folders []codews.WorkspaceFolder,
	folderTerms map[string][]*embeddedTermSession,
	folderRun map[string]int,
	dirTerms map[string][]*embeddedTermSession,
	dirRun map[string]int,
) {
	ui.DynamicOn(func() bool {
		m.sidebarRev.Track()
		return len(m.codeWS.Data.Folders) == 0
	}, func(empty bool) {
		if empty {
			ui.Column().Style(style.Grow(1), style.Padding(18, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(24, 24), style.TextColor(p.NavTextMuted))
				ui.Text(i18n.T("t_codews_empty_folders_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.NavText))
				ui.Text(i18n.T("t_codews_empty_folders_desc")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.NavTextMuted))
			})
			return
		}

		if m.codeWS.TreeScroll == nil {
			m.codeWS.TreeScroll = ui.NewScrollState()
		}
		treeScroll := m.codeWS.TreeScroll

		curRows, curIndexByID := m.ensureSidebarTreeRows(folders, folderTerms, dirTerms)
		curFT, curFR, curDT, curDR := folderTerms, folderRun, dirTerms, dirRun

		var treeList *ui.ListElement[sidebarTreeRow, string]

		// 外层裁剪容器：底层全高虚拟化 ui.List，顶层按需悬浮叠加 VS Code 风格 Tree Sticky Scroll（不挤压列表高度、零振荡）
		stage := ui.Box().Key("cws-tree-stage").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Overflow(style.Clip))
		cancelReveal := func() {
			m.codeWS.treeRevealGeneration++
			m.codeWS.PendingRevealPath = ""
			m.codeWS.PendingRevealIfOffscreen = false
		}
		stage.OnScroll(func(ev ui.ScrollEvent) bool {
			if ev.DY != 0 {
				cancelReveal()
			}
			return false // 保留列表原生滚轮惯性和触控板精细滚动。
		})
		stage.Children(func() {
			type sidebarRowRenderSig struct {
				activeFolder  bool
				hasActiveSub  bool
				activeDir     bool
				activeScope   bool
				activeFile    bool
				selectedRow   bool
				extended      bool
				selectionEnd  bool
				expanded      bool
				termsExpanded bool
				termCount     int
				runCount      int
				pinned        bool
				container     bool
				explicitScope bool
				gitChanged    int
				gitBranch     string
				gitCode       string
				treeRev       uint64
				dirGen        uint64
				termHash      uint64
			}
			hashRowTerms := func(list []*embeddedTermSession) uint64 {
				h := uint64(fnvOffset64)
				h = fnvMixInt(h, len(list))
				h = fnvMixStr(h, m.codeWS.ActiveTermID)
				h = fnvMixStr(h, m.codeWS.RenamingTermID)
				for _, s := range list {
					if s == nil {
						continue
					}
					h = fnvMixStr(h, s.ID)
					h = fnvMixStr(h, s.displayTitle())
					if s.hasRunningPane() {
						h = fnvMixInt(h, 1)
					}
					if m.hasVisibleTerminalAlert(s) {
						h = fnvMixInt(h, 2)
					}
				}
				return h
			}

			rowsMemo := ui.NewMemoFunc(func() []sidebarTreeRow {
				m.sidebarRev.Track()
				_ = m.termRev.Get()
				curFolders := m.sortedCodeFolders()
				curFT, curFR, curDT, curDR = m.aggregateSidebarDirSessions(curFolders)
				curRows, curIndexByID = m.ensureSidebarTreeRows(curFolders, curFT, curDT)
				return curRows
			}, func(a, b []sidebarTreeRow) bool {
				if len(a) != len(b) {
					return false
				}
				if len(a) == 0 {
					return true
				}
				return &a[0] == &b[0]
			})
			if !m.isDemo() && (!m.disableDesktop() || m.shouldRunWorkspaceIOAsync()) {
				c := ui.Current()
				hidden, active := c.WindowHidden(), c.WindowActive()
				wasActive := active.Peek()
				ui.Effect(func() {
					if hidden.Get() {
						m.stopSidebarWatches()
						return
					}
					_ = rowsMemo.Get()
					focused := active.Get()
					// The shell can mount this view before AttachWindow.
					if !m.shouldRunWorkspaceIOAsync() {
						return
					}
					m.syncSidebarWatches(m.codeWS.treeRowsCache.watchDirs)
					if focused && !wasActive {
						for _, w := range m.treeWatches {
							// UNC providers can miss changes made outside Windows.
							if w.unavailable || strings.HasPrefix(w.root, "\\\\") {
								m.sidebarDirectoriesChanged(w, nil)
							}
						}
					}
					wasActive = focused
				})
				ui.OnCleanup(m.stopSidebarWatches)
			}
			treeList = ui.List(rowsMemo, func(r sidebarTreeRow) string {
				return r.Key
			}, func(row sidebarTreeRow, _ ui.ListRow) {
				rowCopy := row
				ui.DynamicOn(func() sidebarRowRenderSig {
					m.sidebarRev.Track()
					_ = m.termRev.Get()
					_ = m.gitRev.Get()
					_ = m.editorRev.Get()
					sig := sidebarRowRenderSig{
						expanded:     rowCopy.Expanded,
						pinned:       rowCopy.Folder.Pinned,
						treeRev:      m.codeWS.TreeRevision,
						dirGen:       m.codeWS.DirCacheGen,
						selectedRow:  m.treeRowSelected(rowCopy),
						extended:     m.codeWS.treeSelection.keys != nil,
						selectionEnd: m.codeWS.treeSelection.focus == rowCopy.Key,
					}
					activeFolderID := m.codeWS.Data.ActiveFolderID
					sig.activeFolder = rowCopy.Folder.ID == activeFolderID
					switch rowCopy.Kind {
					case sidebarRowRoot:
						sig.hasActiveSub = sig.activeFolder && m.activeWorkingDirRel() != ""
						sig.termsExpanded = m.ensureExpandedFolderTermsMap()[rowCopy.Folder.ID]
						sig.termCount = len(curFT[rowCopy.Folder.ID])
						sig.runCount = curFR[rowCopy.Folder.ID]
						sig.container = m.isDirProjectContainer(rowCopy.Folder.Path)
						if ge := m.cachedGitStatus(rowCopy.Folder.Path); ge != nil {
							sig.gitChanged = ge.ChangedCount
							sig.gitBranch = ge.Status.Branch
						}
					case sidebarRowFolderTerms:
						sig.termHash = hashRowTerms(curFT[rowCopy.Folder.ID])
					case sidebarRowDir:
						activeWorkDir := m.activeWorkingDir()
						activeScope := m.activeDockScope()
						sig.activeDir = sig.activeFolder && equalPath(activeWorkDir, rowCopy.Entry.Path) && !equalPath(rowCopy.Folder.Path, rowCopy.Entry.Path)
						sig.activeScope = activeScope.Active && activeScope.IsSubDir && sig.activeFolder && equalPath(activeScope.Dir, rowCopy.Entry.Path)
						sig.termsExpanded = m.ensureExpandedDirTermsMap()[rowCopy.TermKey]
						sig.explicitScope = m.isDirExplicitTerminalScope(rowCopy.Entry.Path)
						sig.container = m.isDirProjectContainer(rowCopy.Entry.Path)
						sig.termCount = len(lookupSidebarDirTerms(curDT, rowCopy.DirPath))
						sig.runCount = lookupSidebarDirRun(curDR, rowCopy.DirPath)
						if ge := m.cachedGitStatus(m.effectiveGitRootForPath(rowCopy.Folder.Path, rowCopy.Entry.Path)); ge != nil {
							sig.gitChanged = ge.ChangedCount
							sig.gitCode, _ = m.workspaceDirGitBadgeWithEntry(ge, rowCopy.Entry.Path)
						}
					case sidebarRowDirTerms:
						sig.termHash = hashRowTerms(lookupSidebarDirTerms(curDT, rowCopy.DirPath))
					case sidebarRowFile:
						sig.activeFile = equalPath(m.codeWS.ActiveTabPath, rowCopy.Entry.Path)
						if ge := m.cachedGitStatus(m.effectiveGitRootForPath(rowCopy.Folder.Path, rowCopy.Entry.Path)); ge != nil {
							sig.gitCode, _ = m.workspaceFileGitBadgeWithEntry(ge, rowCopy.Entry.Path)
						}
					}
					return sig
				}, func(_ sidebarRowRenderSig) {
					activeFolderID := m.codeWS.Data.ActiveFolderID
					activeWorkDir := m.activeWorkingDir()
					activeScope := m.activeDockScope()
					switch rowCopy.Kind {
					case sidebarRowRoot:
						m.renderVirtualizedRootRow(p, rowCopy, curIndexByID, curFT[rowCopy.Folder.ID], curFR[rowCopy.Folder.ID])
					case sidebarRowFolderTerms:
						m.renderSidebarDirTerminalSublist(p, rowCopy.Folder, rowCopy.Folder.Path, "f-"+rowCopy.Folder.ID, 14, true, curFT[rowCopy.Folder.ID])
					case sidebarRowDir:
						m.renderVirtualizedDirRow(p, rowCopy, activeFolderID, activeWorkDir, activeScope, lookupSidebarDirTerms(curDT, rowCopy.DirPath), lookupSidebarDirRun(curDR, rowCopy.DirPath))
					case sidebarRowDirTerms:
						leftMargin := float32(min(rowCopy.Depth, 12)*12 + 8)
						m.renderSidebarDirTerminalSublist(p, rowCopy.Folder, rowCopy.DirPath, "d-"+rowCopy.TermKey, leftMargin, false, lookupSidebarDirTerms(curDT, rowCopy.DirPath))
					case sidebarRowFile:
						m.renderVirtualizedFileRow(p, rowCopy, activeFolderID, activeWorkDir)
					case sidebarRowStatus:
						m.renderVirtualizedStatusRow(p, rowCopy)
					}
				})
			})
			treeList.EstimatedRowHeight(sidebarTreeRowHeight).TrackScroll(treeScroll)
			// 文件、目录和占位行等高，避免高速滚动时已测行均值不断修正整个列表的滚距。
			// 只有展开行内终端面板时才需要实测高度。
			ui.Effect(func() {
				_ = rowsMemo.Get()
				if m.codeWS.treeRowsCache.hasTermRows {
					treeList.RowHeight(0)
				} else {
					treeList.RowHeight(sidebarTreeRowHeight)
				}
			})
			treeList.Key("cws-tree-list").
				Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(2, 6, 12, 6))

			// 定位等待祖先加载。用户主动滚动或定位到其他行时，旧请求立即失效。
			ui.Effect(func() {
				m.sidebarRev.Track()
				curRows = rowsMemo.Get()
				target := strings.TrimSpace(m.codeWS.PendingRevealPath)
				if target == "" || treeList == nil || !treeList.Valid() {
					return
				}
				rowIdx, ok := m.codeWS.treeRowsCache.indexByKey[m.codeWS.treeSelection.focus]
				if !ok {
					// 外部定位的路径可能大小写不同，或由异步粘贴产生，尚未绑定行键。
					rowIdx = -1
					for i := range curRows {
						if path, _ := sidebarTreeRowTarget(curRows[i]); equalPath(path, target) {
							rowIdx = i
							break
						}
					}
					if rowIdx < 0 {
						return
					}
					m.codeWS.treeSelection.focus = curRows[rowIdx].Key
					m.codeWS.treeSelection.anchor = curRows[rowIdx].Key
				}
				key := curRows[rowIdx].Key
				onlyIfOffscreen := m.codeWS.PendingRevealIfOffscreen
				cancelReveal()
				gen := m.codeWS.treeRevealGeneration
				ui.Current().After(0, func() {
					if gen != m.codeWS.treeRevealGeneration || !treeList.Valid() {
						return
					}
					idx, ok := m.codeWS.treeRowsCache.indexByKey[key]
					if !ok {
						return
					}
					if onlyIfOffscreen {
						first, last := treeList.Visible()
						sticky := len(m.codeWS.TreeStickyCache)
						if idx >= first+sticky && idx < last {
							return
						}
						if sticky == 0 || idx >= first+sticky {
							treeList.ScrollTo(idx, 0)
							return
						}
					}
					treeList.ScrollTo(idx, style.Center)
				})
			})

			// 读取可见首行计算 Sticky Scroll 祖先路径（悬浮叠放，避让右侧 8px 滚动条）
			stickyParent := ui.NewMemo(func() int {
				_ = treeScroll.Y()
				rows := rowsMemo.Get()
				first, _ := treeList.Visible()
				if first <= 0 || first >= len(rows) {
					return -1
				}
				return rows[first].ParentRow
			})
			ui.DynamicOn(func() string {
				m.sidebarRev.Track()
				_ = m.termRev.Get()
				if stickyParent.Get() < 0 {
					m.codeWS.TreeStickyCache = nil
					return ""
				}
				firstVis, _ := treeList.Visible()
				stickyChain := computeSidebarStickyChain(curRows, firstVis, 4)
				m.codeWS.TreeStickyCache = stickyChain
				if len(stickyChain) == 0 {
					return ""
				}
				var sb strings.Builder
				for _, it := range stickyChain {
					tc := len(curFT[it.FolderID])
					rc := curFR[it.FolderID]
					if !it.IsRoot {
						tc = len(lookupSidebarDirTerms(curDT, it.DirPath))
						rc = lookupSidebarDirRun(curDR, it.DirPath)
					}
					fmt.Fprintf(&sb, "%d:%s:%s:%d:%d|", it.RowIdx, it.FolderID, it.DirPath, tc, rc)
				}
				return sb.String()
			}, func(key string) {
				if key == "" || len(m.codeWS.TreeStickyCache) == 0 {
					return
				}
				m.renderSidebarStickyOverlay(p, m.codeWS.TreeStickyCache, curFT, curFR, curDT, curDR, treeList, func(ev ui.ScrollEvent) bool {
					if ev.DY == 0 || ev.Mods != 0 {
						return false
					}
					cancelReveal()
					return treeList.ScrollBy(ev.DY)
				})
			})
		})
	})
}

func (m *Module) renderSidebarStickyOverlay(
	p uikit.Palette,
	chain []sidebarStickyItem,
	folderTerms map[string][]*embeddedTermSession,
	folderRun map[string]int,
	dirTerms map[string][]*embeddedTermSession,
	dirRun map[string]int,
	treeList *ui.ListElement[sidebarTreeRow, string],
	forwardWheel func(ui.ScrollEvent) bool,
) {
	ui.Column().Key("cws-tree-sticky").OnScroll(forwardWheel).Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(8), style.ZIndex(12), style.Background(p.Rail), style.BorderColor(p.NavDivider), style.Shadow(style.BoxShadow{X: 0, Y: 3, Blur: 10, Spread: 0, Color: p.ShadowCard}), style.Padding(1, 6, 2, 6), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		for idx, item := range chain {
			itCopy := item
			indent := float32(min(itCopy.Depth, 8)*10 + 6)

			row := ui.ButtonBase().Key(fmt.Sprintf("cws-stk-%d-%s-%s", idx, itCopy.FolderID, itCopy.DirPath)).
				Style(
					style.Width(style.Fill), style.Height(22), style.Padding(0, 6, 0, indent),
					style.Radius(4), style.Justify(style.Start), style.Align(style.Center),
					style.Gap(5), style.Cursor(style.CursorPointer),
					style.Hover(style.Background(p.NavHoverBg)),
				).Label(itCopy.Name)
			row.Children(func() {
				chevBtn := ui.ButtonBase().Key(fmt.Sprintf("cws-stk-ch-%d-%s-%s", idx, itCopy.FolderID, itCopy.DirPath)).
					Style(
						uikit.SizeAttr(14, 16), style.Radius(3), style.Align(style.Center),
						style.Justify(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
						style.Hover(style.Background(p.NavActiveBg)),
					).Label(i18n.T("t_codews_tree_collapse_dir"))
				chevBtn.Children(func() {
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.NavTextMuted))
				})
				chevBtn.OnClick(uikit.Action(func() {
					m.setWorkspaceDirExpanded(itCopy.FolderID, itCopy.RootPath, itCopy.DirPath, false)
					treeList.ScrollTo(itCopy.RowIdx, style.Start)
				}))
				m.renderFolderIcon(p, itCopy.Name, itCopy.IsRoot, true, 13)
				fw := 600
				fg := p.NavTextSecondary
				if idx == len(chain)-1 {
					fw = 700
					fg = p.NavText
				}

				ui.Text(itCopy.Name).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))

				var termCnt, runCnt int
				if itCopy.IsRoot {
					termCnt = len(folderTerms[itCopy.FolderID])
					runCnt = folderRun[itCopy.FolderID]
				} else {
					termCnt = len(lookupSidebarDirTerms(dirTerms, itCopy.DirPath))
					runCnt = lookupSidebarDirRun(dirRun, itCopy.DirPath)
				}
				if termCnt > 0 {
					dotCol := p.Accent
					if runCnt > 0 {
						dotCol = p.Success
					}
					ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Box().Style(uikit.SizeAttr(5, 5), style.Radius(99), style.Background(dotCol))
						ui.Textf("%d", termCnt).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(dotCol))
					})
				}
			})
			row.OnClick(uikit.Action(func() {
				if m.handleModifiedTreeClick(itCopy.Key) {
					return
				}
				m.selectSingleTreePath(itCopy.Key, itCopy.DirPath, true)
				m.focusSidebarTree()
				if itCopy.IsRoot {
					m.codeWS.Data.ActiveFolderID = itCopy.FolderID
					m.codeWS.Data.ActiveSubDir = ""
					m.syncDockActiveTargetForCurrentFolder()
					m.bumpFolderSelection()
					treeList.ScrollTo(itCopy.RowIdx, style.Start)
				} else {
					m.setActiveSubDir(itCopy.FolderID, itCopy.DirPath)
					treeList.ScrollTo(itCopy.RowIdx, style.Center)
				}
			}))
			row.ContextMenu(func(menu *ui.Menu) {
				if m.appendTreeSelectionMenu(menu, itCopy.Key) {
					return
				}
				menu.Item(i18n.T("t_codews_menu_new_file")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
					m.OpenTreeNewFileModal(itCopy.DirPath)
				}))
				menu.Item(i18n.T("t_codews_menu_new_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(uikit.Action(func() {
					m.OpenTreeNewFolderModal(itCopy.DirPath)
				}))
				m.appendTreePasteMenuItems(menu, itCopy.DirPath)
				menu.Separator()
				menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
					m.RevealTreeEntryInExplorer(itCopy.DirPath)
				}))
				menu.Item(i18n.T("t_codews_tree_menu_copy")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Cmd, ui.KeyC).OnClick(uikit.Action(func() {
					m.CopyTreeEntryToInternalClipboard(itCopy.DirPath)
				}))
				menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
					m.CopyTreeEntryPath(itCopy.RootPath, itCopy.DirPath, false)
				}))
			})
		}
	})
}

func (m *Module) drawTreeIndentGuides(el ui.Element, p uikit.Palette, depth int, activeDepth int) {
	if depth <= 0 {
		return
	}
	baseCol := p.NavDivider.Alpha(0.72)
	activeCol := p.Accent.Alpha(0.45)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		maxDepth := min(depth, 16)
		for lvl := 0; lvl < maxDepth; lvl++ {
			x := r.X + 12 + float32(lvl)*12
			col := baseCol
			if activeDepth >= 0 && lvl == activeDepth {
				col = activeCol
			}
			pt.Line(x, r.Y, x, r.Y+r.H, 1, col)
		}
	})
}

func (m *Module) renderSidebarTermCountBadge(p uikit.Palette, key string, totalCount, runCount int, expanded bool, onClick func()) ui.Element {
	if totalCount <= 0 {
		return ui.Element{}
	}
	badgeBg := p.SuccessSoft
	badgeFg := p.Success
	if runCount == 0 {
		badgeBg = p.AccentSoft
		badgeFg = p.Accent
	}
	borderCol := style.Transparent
	if expanded {
		borderCol = badgeFg.Alpha(0.55)
	}

	tBadge := ui.ButtonBase().Key(key).Style(
		style.Height(18), style.Padding(0, 5), style.Radius(99),
		style.Background(badgeBg), style.BorderWidth(1), style.BorderColor(borderCol),
		style.Gap(3), style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
	).Label(i18n.Tf("t_codews_mt_dir_terms_header", i18n.Args{"count": totalCount}))
	tBadge.Children(func() {
		ui.Box().Style(uikit.SizeAttr(5, 5), style.Radius(99), style.Background(badgeFg))
		ui.Textf("%d", totalCount).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(badgeFg))
		tChev := uikit.IconChevronRight
		if expanded {
			tChev = uikit.IconChevronDown
		}
		ui.Icon(tChev).Style(uikit.SizeAttr(8.5, 8.5), style.TextColor(badgeFg))
	})
	if onClick != nil {
		tBadge.OnClick(uikit.Action(onClick))
	}
	return tBadge
}

func (m *Module) renderVirtualizedRootRow(
	p uikit.Palette,
	row sidebarTreeRow,
	indexByID map[string]int,
	folderTerms []*embeddedTermSession,
	runTerms int,
) {
	f := row.Folder
	curIdx := row.FolderIdx
	isActive := f.ID == m.codeWS.Data.ActiveFolderID
	hasActiveSub := isActive && m.activeWorkingDirRel() != ""
	isSelectedRow := m.treeRowSelected(row)
	selectedBG, selectedBorder := m.treeSelectionColors(p, row.Key)
	showActive := isActive && m.codeWS.treeSelection.keys == nil
	expanded := row.Expanded
	folderTermsExpanded := m.ensureExpandedFolderTermsMap()[f.ID]
	isContainer := m.isDirProjectContainer(f.Path)

	dragging := ui.NewSignal(false)
	hovered := ui.NewSignal(false)
	extFileDragOver := ui.NewSignal(false)
	dragInsert := ui.NewSignal(0) // 0=none, -1=top, 1=bottom

	// 统一固定 1px Border 占位，彻底消除选中切换时的像素高度抖动；拖拽插入线通过 Draw 叠加，零流式占位高度
	displayName := uikit.DisplayFileName(f.Name)
	btn := ui.ButtonBase().Key("cws-root-"+f.ID).Style(
		style.Width(style.Fill), style.Height(sidebarTreeRowHeight), style.Padding(0, 7), style.Radius(5),
		style.Justify(style.Start), style.Align(style.Center), style.Gap(5),
		style.Cursor(style.CursorPointer),
		style.BorderWidth(1),
		style.Background(func() style.Color {
			if extFileDragOver.Get() {
				return p.AccentSoft
			}
			if dragging.Get() {
				return p.NavHoverBg.Alpha(0.45)
			}
			if isSelectedRow || (showActive && !hasActiveSub) {
				return selectedBG
			}
			if showActive && hasActiveSub {
				return p.NavActiveBg.Alpha(0.42)
			}
			if hovered.Get() {
				return p.NavHoverBg
			}
			return style.Transparent
		}),
		style.BorderColor(func() style.Color {
			if extFileDragOver.Get() {
				return p.Accent
			}
			if dragging.Get() {
				return p.AccentBorder
			}
			if isSelectedRow || (showActive && !hasActiveSub) {
				return selectedBorder
			}
			if showActive && hasActiveSub {
				return p.NavActiveBorder.Alpha(0.55)
			}
			return style.Transparent
		}),
	).Label(displayName)
	btn.OnHover(hovered.Set)
	btn.OnFileDragOver(extFileDragOver.Set)
	btn.OnFileDrop(func(dropped []string) {
		extFileDragOver.Set(false)
		if len(dropped) > 0 {
			uikit.Action(func() {
				m.handleTreeFolderRowFileDrop(f.Path, true, dropped)
			})()
		}
	})

	if !m.workspaceChangesBlocked() {
		btn.Drag(workspaceFolderDrag{ID: f.ID}).OnDragging(dragging.Set)
	}
	btn.OnDragOver(func(src workspaceFolderDrag, over bool) {
		if !over || src.ID == "" || src.ID == f.ID {
			if dragInsert.Peek() != 0 {
				dragInsert.Set(0)
				btn.Repaint()
			}
			return
		}
		dir := -1
		if srcIdx, ok := indexByID[src.ID]; ok && srcIdx < curIdx {
			dir = 1
		}
		if dragInsert.Peek() != dir {
			dragInsert.Set(dir)
			btn.Repaint()
		}
	})
	btn.OnDrop(func(src workspaceFolderDrag, _ ui.Point) {
		dragInsert.Set(0)
		if src.ID == "" || src.ID == f.ID {
			return
		}
		insertAfter := false
		if srcIdx, ok := indexByID[src.ID]; ok && srcIdx < curIdx {
			insertAfter = true
		}
		uikit.Action(func() {
			m.ReorderWorkspaceFolder(src.ID, f.ID, insertAfter)
		})()
	})
	btn.OnDrop(func(src treeEntryDrag, _ ui.Point) {
		if src.Path == "" {
			return
		}
		uikit.Action(func() {
			m.moveDraggedTreeEntries(src, f.Path)
		})()
	})

	btn.Draw(func(pt *ui.Painter, r ui.Rect) {
		dir := dragInsert.Peek()
		if dir == 0 {
			return
		}
		y := r.Y + r.H - 1
		if dir < 0 {
			y = r.Y + 1
		}
		pt.Line(r.X+4, y, r.X+r.W-4, y, 2, p.Accent)
	})

	fg := p.NavTextSecondary
	fw := 600
	if isActive {
		fg = p.NavActiveText
		fw = 700
	}
	btn.Children(func() {
		chev := uikit.IconChevronRight
		if expanded {
			chev = uikit.IconChevronDown
		}

		ui.Icon(chev).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.NavTextMuted), style.NoShrink(true))
		m.renderFolderIcon(p, f.Name, true, expanded, 15)
		if f.Pinned {
			ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(10, 10), style.TextColor(p.NavActiveAccent), style.NoShrink(true))
		}

		ui.Text(displayName).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))
		if f.Source == "ssh" || codews.IsRemoteSSHURI(f.Path) {
			uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "SSH")
		}
		if isContainer && (expanded || m.codeWS.Data.ContainerFolders[codews.PathKey(f.Path)]) {
			uikit.RenderTinyTag(p, p.SurfaceSub, p.NavTextMuted, i18n.T("t_codews_container_badge_short"))
		}
		m.renderWorkspaceFolderGitBadge(p, f.Path)
		m.renderSidebarTermCountBadge(p, "cws-ftb-"+f.ID, len(folderTerms), runTerms, folderTermsExpanded, func() {
			m.ensureExpandedFolderTermsMap()[f.ID] = !folderTermsExpanded
			m.codeWS.TreeRevision++
			m.sidebarRev.Bump()
		})
	})

	btn.OnClick(uikit.Action(func() {
		if m.handleModifiedTreeClick(row.Key) {
			return
		}
		m.codeWS.Data.ActiveFolderID = f.ID
		m.codeWS.Data.ActiveSubDir = ""
		m.selectSingleTreePath(row.Key, f.Path, true)
		m.focusSidebarTree()
		m.ensureDirMetaLoaded(f.Path)
		m.syncDockActiveTargetForCurrentFolder()
		// 更新最近打开时间用于持久化，但不破坏当前已锚定排序顺序（防止 Recent 模式下点击即飞顶）
		nowTS := time.Now().UTC().Format(time.RFC3339)
		for i := range m.codeWS.Data.Folders {
			if m.codeWS.Data.Folders[i].ID == f.ID {
				m.codeWS.Data.Folders[i].LastOpenedAt = nowTS
				break
			}
		}
		m.ensureQuickCmdsLoaded(f.Path)
		m.toggleWorkspaceDirExpandedInFolder(f.ID, f.Path, f.Path)
		m.bumpFolderSelection()
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.folder.select", "workspace", nil)
	}))

	btn.ContextMenu(func(menu *ui.Menu) {
		if m.appendTreeSelectionMenu(menu, row.Key) {
			return
		}
		blocked := m.workspaceChangesBlocked()
		// 分区 1：新建文件 / 文件夹与剪贴板粘贴
		menu.Item(i18n.T("t_codews_menu_new_file")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
			m.OpenTreeNewFileModal(f.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_new_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(uikit.Action(func() {
			m.OpenTreeNewFolderModal(f.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_find_in_folder")).Icon(uikit.MenuIconForSVG(uikit.IconSearch)).OnClick(uikit.Action(func() {
			m.OpenWorkspaceSearchInDir(f.Path)
		}))
		m.appendTreePasteMenuItems(menu, f.Path)

		// 分区 2：项目集合目录与目录树折叠
		menu.Separator()
		containerLbl := i18n.T("t_codews_menu_mark_container")
		if isContainer {
			containerLbl = i18n.T("t_codews_menu_unmark_container")
		}
		menu.Item(containerLbl).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Checked(isContainer).OnClick(uikit.Action(func() {
			m.ToggleContainerFolder(f.Path)
		}))
		menu.Item(i18n.T("t_codews_tree_collapse_all")).Icon(uikit.MenuIconForSVG(uikit.IconArrowUp)).OnClick(uikit.Action(func() {
			m.CollapseAllWorkspaceDirs()
		}))
		if m.host != nil {
			if cmp, ok := host.LookupService[host.ComparePort](m.host.Services()); ok {
				menu.Item(i18n.T("t_compare_ctx_select_left")).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).OnClick(uikit.Action(func() {
					cmp.SetPendingLeft(f.Path, "")
				}))
				if leftP, leftH := cmp.PendingLeft(); leftP != "" && !equalPath(leftP, f.Path) {
					lp, lh := leftP, leftH
					menu.Item(i18n.Tf("t_compare_ctx_compare_with_item", i18n.Args{"item": filepath.Base(lp)})).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).IconColor(p.Accent).OnClick(uikit.Action(func() {
						cmp.OpenCompare(host.CompareRoutePayload{
							SessionKind: "folder",
							Left:        lp,
							LeftHostID:  lh,
							Right:       f.Path,
						})
					}))
				}
			}
		}

		// 分区 3：终端坞打开（顶部 / 底部 + 自选终端与 Agent）与外部打开
		menu.Separator()
		m.appendWorkspaceDirDockMenus(menu, p, f.ID, f.Path)
		menu.Submenu(i18n.T("t_codews_mt_tpl_menu"), func(sub *ui.Menu) {
			sub.Item(i18n.T("t_codews_mt_tpl_save")).Icon(uikit.MenuIconForSVG(uikit.IconArchive)).Disabled(len(folderTerms) == 0).OnClick(uikit.Action(func() {
				m.SaveFolderTermTemplate(f, "")
			}))
			tpls := m.FolderTemplatesForPath(f.Path)
			if len(tpls) > 0 {
				sub.Separator()
				for _, tpl := range tpls {
					tplCopy := tpl
					lbl := fmt.Sprintf("%s (%d)", tplCopy.Name, len(tplCopy.Items))
					sub.Item(lbl).Icon(uikit.MenuIconForSVG(uikit.IconPlay)).OnClick(uikit.Action(func() {
						m.LaunchFolderTermTemplate(f, tplCopy.ID)
					}))
				}
				sub.Separator()
				sub.Submenu(i18n.T("t_codews_mt_tpl_delete_menu"), func(dsub *ui.Menu) {
					for _, tpl := range tpls {
						tplCopy := tpl
						dsub.Item(tplCopy.Name).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
							m.DeleteFolderTermTemplate(tplCopy.ID)
						}))
					}
				}).Icon(uikit.MenuIconForSVG(uikit.IconTrash))
			}
			if len(folderTerms) > 0 {
				sub.Separator()
				sub.Item(i18n.T("t_codews_mt_batch_close_exited")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(uikit.Action(func() {
					m.CloseExitedWorkspaceTerminals(f.ID)
				}))
				sub.Item(i18n.T("t_codews_mt_batch_close_dir")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
					m.RequestCloseWorkspaceTerminalsForFolder(f.ID)
				}))
			}
		}).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).IconColor(p.Accent)
		if f.Source == "ssh" || codews.IsRemoteSSHURI(f.Path) {
			hid := f.HostID
			if hid == "" {
				hid, _, _ = codews.ParseRemoteSSHURI(f.Path)
			}
			if hid != "" {
				menu.Item(i18n.T("t_codews_ssh_open_terminal")).Icon(uikit.MenuIconForSVG(uikit.IconTerminal)).IconColor(p.Cyan).OnClick(uikit.Action(func() {
					m.OpenRemoteSSHTerminal(hid)
				}))
			}
		}
		menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
			_ = registry.OpenInVSCode(registry.VSCodeOpenOptions{Path: f.Path})
		}))
		menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
			_ = registry.OpenInExplorer(f.Path)
		}))

		// 分区 4：Git 版本控制
		menu.Separator()
		menu.Item(i18n.T("t_codews_btn_git_review")).Icon(uikit.MenuIconForTool("git")).OnClick(uikit.Action(func() {
			m.OpenGitReviewModal(f.Path)
		}))
		menu.Item(i18n.T("t_codews_btn_worktrees")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).OnClick(uikit.Action(func() {
			m.OpenWorktreeManagerModal(f.Path)
		}))

		// 分区 5：复制、重命名与置顶排序
		menu.Separator()
		menu.Item(i18n.T("t_codews_tree_menu_copy")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Cmd, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryToInternalClipboard(f.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryPath(f.Path, f.Path, false)
		}))
		menu.Item(i18n.T("t_codews_menu_rename_alias")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).Disabled(blocked).OnClick(uikit.Action(func() {
			m.OpenRenameWorkspaceFolderModal(f.ID)
		}))
		menu.Submenu(i18n.T("t_codews_btn_sort"), func(sub *ui.Menu) {
			pinLbl := i18n.T("t_codews_menu_pin")
			if f.Pinned {
				pinLbl = i18n.T("t_codews_menu_unpin")
			}
			pinItem := sub.Item(pinLbl).Icon(uikit.MenuIconForSVG(uikit.IconPin)).Checked(f.Pinned).Disabled(blocked)
			if f.Pinned {
				pinItem.IconColor(p.Accent)
			}
			pinItem.OnClick(uikit.Action(func() {
				m.TogglePinWorkspaceFolder(f.ID)
			}))
			sub.Separator()
			sub.Item(i18n.T("t_codews_menu_move_up")).Icon(uikit.MenuIconForSVG(uikit.IconMoveUp)).Disabled(blocked).OnClick(uikit.Action(func() {
				m.StepWorkspaceFolder(f.ID, -1)
			}))
			sub.Item(i18n.T("t_codews_menu_move_down")).Icon(uikit.MenuIconForSVG(uikit.IconMoveDown)).Disabled(blocked).OnClick(uikit.Action(func() {
				m.StepWorkspaceFolder(f.ID, 1)
			}))
			sub.Separator()
			sub.Item(i18n.T("t_codews_menu_move_top")).Icon(uikit.MenuIconForSVG(uikit.IconMoveTop)).Disabled(blocked).OnClick(uikit.Action(func() {
				m.MoveWorkspaceFolderEdge(f.ID, true)
			}))
			sub.Item(i18n.T("t_codews_menu_move_bottom")).Icon(uikit.MenuIconForSVG(uikit.IconMoveBottom)).Disabled(blocked).OnClick(uikit.Action(func() {
				m.MoveWorkspaceFolderEdge(f.ID, false)
			}))
		}).Icon(uikit.MenuIconForSVG(uikit.IconSliders)).Disabled(blocked)

		// 分区 7：危险操作（从列表移除 vs 彻底删除项目磁盘文件夹）
		isSSHRoot := f.Source == "ssh" || codews.IsRemoteSSHURI(f.Path)
		menu.Separator()
		menu.Item(i18n.T("t_codews_menu_remove_folder")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Disabled(blocked).OnClick(uikit.Action(func() {
			m.RemoveWorkspaceFolder(f.ID)
		}))
		menu.Item(i18n.T("t_codews_menu_delete_project_folder")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().Disabled(blocked || isSSHRoot).OnClick(uikit.Action(func() {
			m.OpenDeleteWorkspaceProjectModal(f.ID)
		}))
	})
}

func (m *Module) renderVirtualizedDirRow(
	p uikit.Palette,
	row sidebarTreeRow,
	activeFolderID, activeWorkDir string,
	activeScope dockScopeTarget,
	subTerms []*embeddedTermSession,
	subRun int,
) {
	ent := row.Entry
	folderID := row.Folder.ID
	rootPath := row.Folder.Path
	indent := float32(min(row.Depth, 16)*12 + 8)
	isSelectedSub := m.treeRowSelected(row) || (m.codeWS.treeSelection.keys == nil && folderID == activeFolderID && equalPath(activeWorkDir, ent.Path) && !equalPath(rootPath, ent.Path))
	isActiveTermScope := activeScope.Active && activeScope.IsSubDir && folderID == activeFolderID && equalPath(activeScope.Dir, ent.Path)
	dirTermsExpanded := m.ensureExpandedDirTermsMap()[row.TermKey]
	isExplicitScope := m.isDirExplicitTerminalScope(ent.Path)
	isContainer := m.isDirProjectContainer(ent.Path)

	gitRoot := m.effectiveGitRootForPath(rootPath, ent.Path)
	gitEntry := m.cachedGitStatus(gitRoot)
	var gitCode string
	var gitCol style.Color
	isOwnRepoRoot := equalPath(gitRoot, ent.Path)
	if gitEntry != nil && gitEntry.ChangedCount > 0 {
		if isOwnRepoRoot {
			gitCode = "M"
			gitCol = gitCodeColor(p, "M")
		} else {
			relPath := ent.Name
			if gitRoot != "" {
				if r, err := filepath.Rel(gitRoot, ent.Path); err == nil && !strings.HasPrefix(r, "..") {
					relPath = filepath.ToSlash(r)
				}
			}
			gitCode, gitCol = m.workspaceDirGitBadgeWithEntry(gitEntry, relPath)
		}
	}
	isIgnored := gitCode == "" && !isOwnRepoRoot && m.isPathGitIgnoredCached(gitRoot, ent.Path, true)

	bgCol := style.Transparent
	borderCol := style.Transparent
	hoverAttr := style.Hover(style.Background(p.NavHoverBg))
	if isSelectedSub {
		bgCol, borderCol = m.treeSelectionColors(p, row.Key)
		hoverAttr = style.Hover(style.Background(bgCol))
	} else if isActiveTermScope && m.codeWS.treeSelection.keys == nil {
		bgCol = p.NavActiveBg.Alpha(0.5)
		borderCol = p.NavActiveBorder.Alpha(0.55)
		hoverAttr = style.Hover(style.Background(p.NavActiveBg.Alpha(0.5)))
	}
	extFileDragOver := ui.NewSignal(false)

	displayName := uikit.DisplayFileName(ent.Name)
	btn := ui.ButtonBase().Key("cws-d-"+folderID+"-"+ent.Path).Style(
		style.Width(style.Fill), style.Height(sidebarTreeRowHeight), style.Padding(0, 6, 0, indent),
		style.Radius(5), style.Justify(style.Start), style.Align(style.Center),
		style.Gap(5), style.Cursor(style.CursorPointer),
		style.Background(func() style.Color {
			if extFileDragOver.Get() {
				return p.AccentSoft
			}
			return bgCol
		}),
		style.BorderWidth(1),
		style.BorderColor(func() style.Color {
			if extFileDragOver.Get() {
				return p.Accent
			}
			return borderCol
		}),
		hoverAttr,
	).Label(displayName)
	if displayName != ent.Name {
		btn.Tooltip(displayName)
	}
	btn.OnFileDragOver(extFileDragOver.Set)
	btn.OnFileDrop(func(dropped []string) {
		extFileDragOver.Set(false)
		if len(dropped) > 0 {
			uikit.Action(func() {
				m.handleTreeFolderRowFileDrop(ent.Path, false, dropped)
			})()
		}
	})

	activeGuideDepth := -1
	if folderID == activeFolderID && activeWorkDir != "" && pathWithinDir(activeWorkDir, ent.Path) {
		activeGuideDepth = row.Depth - 1
	}
	m.drawTreeIndentGuides(btn, p, row.Depth, activeGuideDepth)

	dirFg := p.NavTextSecondary
	dirFw := 400
	if isSelectedSub || isActiveTermScope {
		dirFg = p.NavActiveText
		if isIgnored {
			dirFg = p.NavActiveText.Alpha(0.75)
		}
		dirFw = 700
	} else if gitCode != "" && gitCol != (style.Color{}) {
		dirFg = gitCol
	} else if isIgnored {
		dirFg = p.NavTextMuted.Alpha(0.55)
	}

	btn.Children(func() {
		chev := uikit.IconChevronRight
		if row.Expanded {
			chev = uikit.IconChevronDown
		}

		ui.Icon(chev).Style(uikit.SizeAttr(10, 10), style.TextColor(p.NavTextMuted), style.NoShrink(true))

		if isIgnored && !isSelectedSub && !isActiveTermScope {
			ui.Box().Style(style.Opacity(0.45), style.NoShrink(true)).Children(func() {
				m.renderFolderIcon(p, ent.Name, false, row.Expanded, 14)
			})
		} else {
			m.renderFolderIcon(p, ent.Name, false, row.Expanded, 14)
		}

		ui.Text(displayName).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(dirFw))), style.TextColor(dirFg), style.Grow(1), style.SingleLine(true))

		if isSelectedSub && len(subTerms) == 0 {
			ui.Box().Style(uikit.SizeAttr(5, 5), style.Radius(99), style.Background(p.NavActiveAccent), style.NoShrink(true))
		}
		if gitCode != "" {
			badgeCol := gitCol
			if badgeCol == (style.Color{}) {
				badgeCol = p.Accent
			}
			ui.Text(gitCode).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(badgeCol), style.NoShrink(true), style.SingleLine(true))
		}
		m.renderSidebarTermCountBadge(p, "cws-dtb-"+row.TermKey, len(subTerms), subRun, dirTermsExpanded, func() {
			m.ensureExpandedDirTermsMap()[row.TermKey] = !dirTermsExpanded
			m.codeWS.TreeRevision++
			m.sidebarRev.Bump()
		})
	})

	btn.ContextMenu(func(menu *ui.Menu) {
		if m.appendTreeSelectionMenu(menu, row.Key) {
			return
		}
		// 分区 1：新建文件 / 文件夹与剪贴板粘贴
		menu.Item(i18n.T("t_codews_menu_new_file")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
			m.OpenTreeNewFileModal(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_new_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(uikit.Action(func() {
			m.OpenTreeNewFolderModal(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_find_in_folder")).Icon(uikit.MenuIconForSVG(uikit.IconSearch)).OnClick(uikit.Action(func() {
			m.OpenWorkspaceSearchInDir(ent.Path)
		}))
		m.appendTreePasteMenuItems(menu, ent.Path)

		// 分区 2：目录终端作用域与集合目录
		menu.Separator()
		if isExplicitScope {
			menu.Item(i18n.T("t_codews_menu_unfocus_subdir")).Icon(uikit.MenuIconForSVG(uikit.IconFocus)).Checked(true).OnClick(uikit.Action(func() {
				m.ClearSubDirTerminalScope(ent.Path)
			}))
		} else {
			menu.Item(i18n.T("t_codews_menu_focus_subdir")).Icon(uikit.MenuIconForSVG(uikit.IconFocus)).IconColor(p.Accent).OnClick(uikit.Action(func() {
				m.FocusSubDirTerminalScope(folderID, ent.Path)
				m.setWorkspaceDirExpanded(folderID, rootPath, ent.Path, true)
			}))
		}
		containerLbl := i18n.T("t_codews_menu_mark_container")
		if isContainer {
			containerLbl = i18n.T("t_codews_menu_unmark_container")
		}
		menu.Item(containerLbl).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Checked(isContainer).OnClick(uikit.Action(func() {
			m.ToggleContainerFolder(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_add_subdir_root")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).Disabled(m.workspaceChangesBlocked()).OnClick(uikit.Action(func() {
			m.AddWorkspaceFoldersBatch([]string{ent.Path})
		}))

		// 分区 3：终端坞（顶部 / 底部）与外部打开
		menu.Separator()
		m.appendWorkspaceDirDockMenus(menu, p, folderID, ent.Path)
		if len(subTerms) > 0 {
			menu.Item(i18n.T("t_codews_mt_batch_close_exited")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(uikit.Action(func() {
				m.CloseExitedWorkspaceTerminalsForDir(folderID, ent.Path)
			}))
			menu.Item(i18n.T("t_codews_mt_batch_close_dir")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
				m.RequestCloseWorkspaceTerminalsForDir(folderID, ent.Path)
			}))
		}
		if hid, _, ok := codews.ParseRemoteSSHURI(ent.Path); ok && hid != "" {
			menu.Item(i18n.T("t_codews_ssh_open_terminal")).Icon(uikit.MenuIconForSVG(uikit.IconTerminal)).IconColor(p.Cyan).OnClick(uikit.Action(func() {
				m.OpenRemoteSSHTerminal(hid)
			}))
		}
		menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
			_ = registry.OpenInVSCode(registry.VSCodeOpenOptions{Path: ent.Path})
		}))
		menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
			m.RevealTreeEntryInExplorer(ent.Path)
		}))

		// 分区 4：路径复制
		menu.Separator()
		menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryPath(rootPath, ent.Path, false)
		}))
		menu.Item(i18n.T("t_codews_menu_copy_rel_path")).Icon(uikit.MenuIconForSVG(uikit.IconLink)).Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryPath(rootPath, ent.Path, true)
		}))

		// 分区 5：复制/剪切/副本/重命名与删除
		menu.Separator()
		menu.Item(i18n.T("t_codews_tree_menu_copy")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Cmd, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryToInternalClipboard(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_tree_menu_cut")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).Shortcut(ui.Cmd, ui.KeyX).OnClick(uikit.Action(func() {
			m.CutTreeEntryToInternalClipboard(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_tree_menu_duplicate")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
			m.DuplicateTreeEntry(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_rename_entry")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
			m.OpenTreeRenameModal(ent.Path, true)
		}))
		menu.Item(i18n.T("t_codews_menu_delete_entry")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
			m.ConfirmDeleteTreeEntry(ent.Path, true)
		}))
	})

	btn.Drag(treeEntryDrag{Path: ent.Path, IsDir: true, FolderID: folderID})
	btn.OnDrop(func(src treeEntryDrag, _ ui.Point) {
		if src.Path == "" {
			return
		}
		uikit.Action(func() {
			m.moveDraggedTreeEntries(src, ent.Path)
		})()
	})
	btn.OnClick(uikit.Action(func() {
		if m.handleModifiedTreeClick(row.Key) {
			return
		}
		m.selectAndToggleWorkspaceSubDir(folderID, rootPath, ent.Path)
	}))
}

func (m *Module) renderVirtualizedFileRow(
	p uikit.Palette,
	row sidebarTreeRow,
	activeFolderID, activeWorkDir string,
) {
	ent := row.Entry
	folderID := row.Folder.ID
	rootPath := row.Folder.Path
	indent := float32(min(row.Depth, 16)*12 + 8)
	activeFile := equalPath(m.codeWS.ActiveTabPath, ent.Path)
	isSelectedFile := m.treeRowSelected(row)

	gitRoot := m.effectiveGitRootForPath(rootPath, ent.Path)
	gitEntry := m.cachedGitStatus(gitRoot)
	var gitCode string
	var gitCol style.Color
	if gitEntry != nil && gitEntry.ChangedCount > 0 {
		relPath := ent.Name
		if gitRoot != "" {
			if r, err := filepath.Rel(gitRoot, ent.Path); err == nil && !strings.HasPrefix(r, "..") {
				relPath = filepath.ToSlash(r)
			}
		}
		gitCode, gitCol = m.workspaceFileGitBadgeWithEntry(gitEntry, relPath)
	}
	isIgnored := gitCode == "" && m.isPathGitIgnoredCached(gitRoot, ent.Path, false)

	bgCol := style.Transparent
	borderCol := style.Transparent
	hoverAttr := style.Hover(style.Background(p.NavHoverBg))
	if isSelectedFile {
		bgCol, borderCol = m.treeSelectionColors(p, row.Key)
		hoverAttr = style.Hover(style.Background(bgCol))
	} else if activeFile && m.codeWS.treeSelection.keys == nil {
		bgCol = p.NavActiveBg.Alpha(0.75)
		borderCol = p.NavActiveBorder.Alpha(0.55)
		hoverAttr = style.Hover(style.Background(p.NavActiveBg))
	}

	displayName := uikit.DisplayFileName(ent.Name)
	btn := ui.ButtonBase().Key("cws-f-"+folderID+"-"+ent.Path).Style(
		style.Width(style.Fill), style.Height(sidebarTreeRowHeight), style.Padding(0, 6, 0, indent+12),
		style.Radius(5), style.Justify(style.Start), style.Align(style.Center),
		style.Gap(5), style.Cursor(style.CursorPointer),
		style.Background(bgCol), style.BorderWidth(1), style.BorderColor(borderCol),
		hoverAttr,
	).Label(displayName)
	if displayName != ent.Name {
		btn.Tooltip(displayName)
	}

	activeGuideDepth := -1
	if folderID == activeFolderID && activeWorkDir != "" && pathWithinDir(ent.Path, activeWorkDir) {
		activeGuideDepth = row.Depth - 1
	}
	m.drawTreeIndentGuides(btn, p, row.Depth, activeGuideDepth)

	fg := p.NavTextSecondary
	fw := 400
	if activeFile {
		fg = p.NavActiveText
		if isIgnored {
			fg = p.NavActiveText.Alpha(0.75)
		}
		fw = 600
	} else if gitCode != "" && gitCol != (style.Color{}) {
		fg = gitCol
	} else if isIgnored {
		fg = p.NavTextMuted.Alpha(0.55)
	}

	btn.Children(func() {
		if isIgnored && !activeFile {
			ui.Box().Style(style.Opacity(0.45), style.NoShrink(true)).Children(func() {
				m.renderFileIcon(p, ent.Name, 14)
			})
		} else {
			m.renderFileIcon(p, ent.Name, 14)
		}

		ui.Text(displayName).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))
		if gitCode != "" {
			badgeCol := gitCol
			if badgeCol == (style.Color{}) {
				badgeCol = p.Accent
			}
			ui.Text(gitCode).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(badgeCol), style.NoShrink(true), style.SingleLine(true))
		}
	})

	btn.ContextMenu(func(menu *ui.Menu) {
		if m.appendTreeSelectionMenu(menu, row.Key) {
			return
		}
		parentDir := filepath.Dir(ent.Path)
		menu.Item(i18n.T("t_codews_menu_new_file")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
			m.OpenTreeNewFileModal(parentDir)
		}))
		menu.Item(i18n.T("t_codews_menu_new_folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(uikit.Action(func() {
			m.OpenTreeNewFolderModal(parentDir)
		}))
		m.appendTreePasteMenuItems(menu, parentDir)
		menu.Separator()
		m.appendWorkspaceDirDockMenus(menu, p, folderID, parentDir)
		if hid, _, ok := codews.ParseRemoteSSHURI(ent.Path); ok && hid != "" {
			menu.Item(i18n.T("t_codews_ssh_open_terminal")).Icon(uikit.MenuIconForSVG(uikit.IconTerminal)).IconColor(p.Cyan).OnClick(uikit.Action(func() {
				m.OpenRemoteSSHTerminal(hid)
			}))
		}
		if !ent.IsDir {
			menu.Item(i18n.T("t_codews_lh_title")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).OnClick(uikit.Action(func() {
				m.OpenLocalHistoryModal(ent.Path)
			}))
		}
		menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
			_ = registry.OpenInVSCode(registry.VSCodeOpenOptions{Path: ent.Path})
		}))
		menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
			m.RevealTreeEntryInExplorer(ent.Path)
		}))
		menu.Separator()
		menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryPath(rootPath, ent.Path, false)
		}))
		menu.Item(i18n.T("t_codews_menu_copy_rel_path")).Icon(uikit.MenuIconForSVG(uikit.IconLink)).Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryPath(rootPath, ent.Path, true)
		}))
		menu.Separator()
		menu.Item(i18n.T("t_codews_split_open_right")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
			m.OpenFileInSecondarySplit(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_compare_select")).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).OnClick(uikit.Action(func() {
			m.SelectFileForCompare(ent.Path)
		}))
		if cmpSrc := m.codeWS.CompareSourcePath; cmpSrc != "" && !equalPath(cmpSrc, ent.Path) {
			srcCopy := cmpSrc
			menu.Item(i18n.Tf("t_codews_compare_with_selected", i18n.Args{"file": filepath.Base(srcCopy)})).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).IconColor(p.Accent).OnClick(uikit.Action(func() {
				m.CompareFiles(srcCopy, ent.Path)
			}))
		}
		menu.Item(i18n.T("t_codews_compare_clipboard")).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).OnClick(uikit.Action(func() {
			m.CompareFileWithClipboard(ent.Path)
		}))
		if m.host != nil {
			if cmp, ok := host.LookupService[host.ComparePort](m.host.Services()); ok {
				menu.Item(i18n.T("t_compare_ctx_select_left")).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).OnClick(uikit.Action(func() {
					cmp.SetPendingLeft(ent.Path, "")
				}))
				if leftP, leftH := cmp.PendingLeft(); leftP != "" && !equalPath(leftP, ent.Path) {
					lp, lh := leftP, leftH
					menu.Item(i18n.Tf("t_compare_ctx_compare_with_item", i18n.Args{"item": filepath.Base(lp)})).Icon(uikit.MenuIconForSVG(uikit.IconCompare)).IconColor(p.Accent).OnClick(uikit.Action(func() {
						cmp.OpenCompare(host.CompareRoutePayload{
							SessionKind: "auto",
							Left:        lp,
							LeftHostID:  lh,
							Right:       ent.Path,
						})
					}))
				}
			}
		}
		menu.Item(i18n.T("t_git_timeline_open")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).OnClick(uikit.Action(func() {
			m.OpenFileGitHistoryModal(ent.Path, false)
		}))
		menu.Item(i18n.T("t_git_blame_open")).Icon(uikit.MenuIconForSVG(uikit.IconUser)).OnClick(uikit.Action(func() {
			m.OpenFileGitHistoryModal(ent.Path, true)
		}))
		menu.Separator()
		menu.Item(i18n.T("t_codews_tree_menu_copy")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Cmd, ui.KeyC).OnClick(uikit.Action(func() {
			m.CopyTreeEntryToInternalClipboard(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_tree_menu_cut")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).Shortcut(ui.Cmd, ui.KeyX).OnClick(uikit.Action(func() {
			m.CutTreeEntryToInternalClipboard(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_tree_menu_duplicate")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
			m.DuplicateTreeEntry(ent.Path)
		}))
		menu.Item(i18n.T("t_codews_menu_rename_entry")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
			m.OpenTreeRenameModal(ent.Path, false)
		}))
		menu.Item(i18n.T("t_codews_menu_delete_entry")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
			m.ConfirmDeleteTreeEntry(ent.Path, false)
		}))
	})

	btn.Drag(treeEntryDrag{Path: ent.Path, IsDir: false, FolderID: folderID})
	dblClick := false
	btn.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			dblClick = ev.Clicks >= 2 && ev.Mods&(ui.Shift|ui.Cmd|ui.Ctrl) == 0
			if dblClick {
				uikit.Action(func() {
					m.withSuppressAutoReveal(func() {
						m.openWorkspaceFile(ent.Path)
						m.PromotePreviewCodeTab(ent.Path)
					})
					if tab := m.activeCodeTab(); tab != nil && tab.EditorHandle.Valid() {
						tab.EditorHandle.Focus()
					}
				})()
			}
		}
	})
	btn.OnClick(uikit.Action(func() {
		if m.handleModifiedTreeClick(row.Key) {
			return
		}
		m.codeWS.Data.ActiveFolderID = folderID
		m.selectSingleTreePath(row.Key, ent.Path, false)
		wasDbl := dblClick
		dblClick = false
		if !wasDbl {
			m.focusSidebarTree()
			m.withSuppressAutoReveal(func() {
				m.openWorkspaceFilePreview(ent.Path)
			})
			m.bumpEditorTabChange()
		}
	}))
}

func (m *Module) renderVirtualizedStatusRow(p uikit.Palette, row sidebarTreeRow) {
	col := p.NavTextMuted
	if row.StatusDanger {
		col = p.Danger
	}

	box := ui.Row().Key("cws-st-"+row.Folder.ID+"-"+row.DirPath).Style(style.Width(style.Fill), style.Height(sidebarTreeRowHeight), style.Padding(0, 6, 0, float32(min(row.Depth, 16)*12+12)), style.Align(style.Center))
	m.drawTreeIndentGuides(box, p, row.Depth, -1)
	box.Children(func() {

		ui.Text(row.StatusText).Style(style.FontSize(p.FS(10.5)), style.TextColor(col), style.SingleLine(true))
	})
}

// handleTreeFolderRowFileDrop 处理从系统资源管理器拖放文件到具体目录行：
// 子目录行直接复制拖入的文件/目录；根目录行在拖入普通文件（如图片）时直接复制到该根目录，拖入目录或工作区配置时沿用添加/导入逻辑。
func (m *Module) handleTreeFolderRowFileDrop(targetDir string, isRoot bool, dropped []string) {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." || len(dropped) == 0 {
		return
	}
	copied := append([]string(nil), dropped...)
	if !isRoot {
		m.PasteClipboardFilesToDir(cleanDir, copied)
		return
	}
	epoch := m.codeWS.WorkspaceEpoch
	apply := func(dirs, wsFiles, regularFiles []string) {
		if !m.acceptWorkspaceFolderResult(epoch) {
			return
		}
		if len(dirs) > 0 || len(wsFiles) > 0 {
			m.HandleWorkspaceSidebarDroppedPaths(copied)
			return
		}
		if len(regularFiles) > 0 {
			m.PasteClipboardFilesToDir(cleanDir, regularFiles)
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

func isNavigableTreeRow(row sidebarTreeRow) bool {
	return row.Kind == sidebarRowRoot || row.Kind == sidebarRowDir || row.Kind == sidebarRowFile
}

func sidebarTreeRowTarget(row sidebarTreeRow) (path string, isDir bool) {
	switch row.Kind {
	case sidebarRowRoot:
		return row.Folder.Path, true
	case sidebarRowDir:
		return row.Entry.Path, true
	case sidebarRowFile:
		return row.Entry.Path, false
	default:
		return "", false
	}
}

func (m *Module) currentSidebarTreeRows() []sidebarTreeRow {
	cache := &m.codeWS.treeRowsCache
	if cache.valid && cache.treeRevision == m.codeWS.TreeRevision && cache.dirCacheGen == m.codeWS.DirCacheGen &&
		cache.workspaceRev == m.codeWS.WorkspaceRevision &&
		cache.treeFilter == m.codeWS.TreeFilter && cache.sortMode == m.codeWS.Data.FolderSortMode {
		return cache.rows
	}
	folders := m.sortedCodeFolders()
	ft, _, dt, _ := m.aggregateSidebarDirSessions(folders)
	rows, _ := m.ensureSidebarTreeRows(folders, ft, dt)
	return rows
}

func (m *Module) findSelectedSidebarTreeRowIndex(rows []sidebarTreeRow) int {
	if key := m.codeWS.treeSelection.focus; key != "" {
		if idx, ok := m.codeWS.treeRowsCache.indexByKey[key]; ok && idx < len(rows) && rows[idx].Key == key {
			return idx
		}
	}
	sel := strings.TrimSpace(m.codeWS.TreeSelectedPath)
	if sel != "" {
		for i, r := range rows {
			if !isNavigableTreeRow(r) {
				continue
			}
			p, _ := sidebarTreeRowTarget(r)
			if equalPath(p, sel) {
				return i
			}
		}
	}
	if wd := strings.TrimSpace(m.activeWorkingDir()); wd != "" {
		for i, r := range rows {
			if r.Kind == sidebarRowDir && equalPath(r.Entry.Path, wd) {
				return i
			}
			if r.Kind == sidebarRowRoot && equalPath(r.Folder.Path, wd) {
				return i
			}
		}
	}
	return -1
}

func (m *Module) selectSidebarTreeRow(row sidebarTreeRow) {
	p, isDir := sidebarTreeRowTarget(row)
	if p == "" {
		return
	}
	m.codeWS.Data.ActiveFolderID = row.Folder.ID
	m.selectSingleTreePath(row.Key, p, isDir)
	m.codeWS.PendingRevealPath = p
	m.codeWS.PendingRevealIfOffscreen = true
	if isDir {
		if row.Kind == sidebarRowRoot {
			m.codeWS.Data.ActiveSubDir = ""
			m.syncDockActiveTargetForCurrentFolder()
		} else {
			m.setActiveSubDir(row.Folder.ID, p)
		}
	}
	m.focusSidebarTree()
	m.sidebarRev.Bump()
}

func (m *Module) stepSidebarTreeSelection(delta int, mods ui.Modifiers) bool {
	rows := m.currentSidebarTreeRows()
	if len(rows) == 0 || delta == 0 {
		return false
	}
	cur := m.findSelectedSidebarTreeRowIndex(rows)
	if cur < 0 && delta < 0 {
		cur = len(rows)
	}
	for i := cur + delta; i >= 0 && i < len(rows); i += delta {
		if !isNavigableTreeRow(rows[i]) {
			continue
		}
		if mods&ui.Shift != 0 {
			m.extendTreeSelection(i, mods, true)
		} else {
			m.selectSidebarTreeRow(rows[i])
		}
		return true
	}
	return cur >= 0 && cur < len(rows)
}

func (m *Module) handleSidebarTreeHorizontalKey(expand bool) bool {
	rows := m.currentSidebarTreeRows()
	idx := m.findSelectedSidebarTreeRowIndex(rows)
	if idx < 0 || idx >= len(rows) {
		return false
	}
	row := rows[idx]
	switch row.Kind {
	case sidebarRowRoot, sidebarRowDir:
		dirPath := row.Folder.Path
		if row.Kind == sidebarRowDir {
			dirPath = row.Entry.Path
		}
		if expand {
			if !row.Expanded {
				m.setWorkspaceDirExpanded(row.Folder.ID, row.Folder.Path, dirPath, true)
				m.ensureDirLoaded(dirPath)
				m.focusSidebarTree()
				m.codeWS.TreeRevision++
				m.sidebarRev.Bump()
				return true
			}
			// 已展开时按右键步入首个子节点
			for j := idx + 1; j < len(rows); j++ {
				if isNavigableTreeRow(rows[j]) && rows[j].ParentRow == idx {
					m.selectSidebarTreeRow(rows[j])
					return true
				}
			}
			return true
		}
		if row.Expanded {
			m.setWorkspaceDirExpanded(row.Folder.ID, row.Folder.Path, dirPath, false)
			m.focusSidebarTree()
			m.codeWS.TreeRevision++
			m.sidebarRev.Bump()
			return true
		}
		if row.ParentRow >= 0 && row.ParentRow < len(rows) && isNavigableTreeRow(rows[row.ParentRow]) {
			m.selectSidebarTreeRow(rows[row.ParentRow])
			return true
		}
		return false
	case sidebarRowFile:
		if !expand && row.ParentRow >= 0 && row.ParentRow < len(rows) && isNavigableTreeRow(rows[row.ParentRow]) {
			m.selectSidebarTreeRow(rows[row.ParentRow])
			return true
		}
	}
	return false
}

func (m *Module) activateSelectedTreeRow() bool {
	rows := m.currentSidebarTreeRows()
	idx := m.findSelectedSidebarTreeRowIndex(rows)
	if idx >= 0 && idx < len(rows) {
		row := rows[idx]
		switch row.Kind {
		case sidebarRowRoot:
			m.focusSidebarTree()
			m.toggleWorkspaceDirExpandedInFolder(row.Folder.ID, row.Folder.Path, row.Folder.Path)
			return true
		case sidebarRowDir:
			m.focusSidebarTree()
			m.toggleWorkspaceDirExpandedInFolder(row.Folder.ID, row.Folder.Path, row.Entry.Path)
			return true
		case sidebarRowFile:
			m.openWorkspaceFile(row.Entry.Path)
			m.PromotePreviewCodeTab(row.Entry.Path)
			if tab := m.activeCodeTab(); tab != nil && tab.EditorHandle.Valid() {
				tab.EditorHandle.Focus()
			}
			return true
		}
	}
	if sel := strings.TrimSpace(m.codeWS.TreeSelectedPath); sel != "" && !m.codeWS.TreeSelectedIsDir {
		m.openWorkspaceFile(sel)
		m.PromotePreviewCodeTab(sel)
		if tab := m.activeCodeTab(); tab != nil && tab.EditorHandle.Valid() {
			tab.EditorHandle.Focus()
		}
		return true
	}
	return false
}
