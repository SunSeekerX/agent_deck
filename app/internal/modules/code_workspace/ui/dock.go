package ui

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	dockStackStripH              = float32(34)
	dockBottomMaxSplitLen        = 8
	defaultWorkspaceKey          = "__default__"
	legacyUnassignedWorkspaceKey = "__legacy_unassigned__"
)

func workspaceScopeKeyForPath(wsFile string) string {
	clean := strings.TrimSpace(wsFile)
	if clean == "" {
		return defaultWorkspaceKey
	}
	return codews.PathKey(clean)
}

func (m *Module) activeWorkspaceScopeKey() string {
	return workspaceScopeKeyForPath(m.codeWS.Data.ActiveWorkspaceFile)
}

func (m *Module) sessionBelongsToActiveWorkspace(s *embeddedTermSession) bool {
	if s == nil {
		return false
	}
	if s.WorkspaceKey == legacyUnassignedWorkspaceKey {
		return false
	}
	curKey := m.activeWorkspaceScopeKey()
	if s.WorkspaceKey == "" {
		return true
	}
	return s.WorkspaceKey == curKey
}

func (m *Module) activeWorkspaceSessions() []*embeddedTermSession {
	curKey := m.activeWorkspaceScopeKey()
	out := make([]*embeddedTermSession, 0, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		if s == nil || s.WorkspaceKey == legacyUnassignedWorkspaceKey {
			continue
		}
		if s.WorkspaceKey == "" || s.WorkspaceKey == curKey {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) findBackgroundDockWorkspaceKeyForSession(sessionID string) string {
	if sessionID == "" || len(m.codeWS.DockWorkspaceStates) == 0 {
		return ""
	}
	for wsKey, rt := range m.codeWS.DockWorkspaceStates {
		if rt == nil || wsKey == "" {
			continue
		}
		if rt.ActiveTermID == sessionID || rt.FocusedBottomID == sessionID || rt.BottomVisible[sessionID] {
			return wsKey
		}
		for _, st := range rt.TopStacks {
			if st == nil {
				continue
			}
			for _, id := range st.Order {
				if id == sessionID {
					return wsKey
				}
			}
		}
		for _, z := range rt.BottomZones {
			if z == nil {
				continue
			}
			for _, id := range z.PaneIDs {
				if id == sessionID {
					return wsKey
				}
			}
		}
	}
	return ""
}

func (m *Module) runningTermCountForWorkspacePath(wsFile string) int {
	key := workspaceScopeKeyForPath(wsFile)
	curKey := m.activeWorkspaceScopeKey()
	n := 0
	for _, s := range m.term.Sessions {
		if s == nil || !s.hasRunningPane() {
			continue
		}
		sk := s.WorkspaceKey
		if sk == "" {
			sk = curKey
		}
		if sk == key {
			n++
		}
	}
	return n
}

const (
	fnvOffset64 = 14695981039346656037
	fnvPrime64  = 1099511628211
)

func fnvMixStr(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime64
	}
	h ^= 0xff
	h *= fnvPrime64
	return h
}

func fnvMixInt(h uint64, n int) uint64 {
	h ^= uint64(n)
	h *= fnvPrime64
	return h
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWSLUNCFast(s string) bool {
	if len(s) < 8 || !((s[0] == '\\' && s[1] == '\\') || (s[0] == '/' && s[1] == '/')) {
		return false
	}
	end := 2
	for end < len(s) && s[end] != '\\' && s[end] != '/' {
		end++
	}
	return end+1 < len(s) && s[end+1] != '\\' && s[end+1] != '/' &&
		(strings.EqualFold(s[2:end], "wsl$") || strings.EqualFold(s[2:end], "wsl.localhost"))
}

// cleanUnixPathExact 规范化 Unix 路径并严格保留原生 Linux 路径的大小写（绝不做 strings.ToLower）。
// 对已经干净的路径零堆分配直返切片。
func cleanUnixPathExact(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	needsClean := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			needsClean = true
			break
		}
		if c == '/' && i+1 < len(s) && (s[i+1] == '/' || s[i+1] == '.') {
			needsClean = true
			break
		}
	}
	if !needsClean && len(s) > 1 && s[len(s)-1] == '/' {
		s = strings.TrimRight(s, "/")
		if s == "" {
			return "/"
		}
		return s
	}
	if !needsClean {
		return s
	}
	return path.Clean(strings.ReplaceAll(s, `\`, "/"))
}

// isWindowsMountUnixPath 判断 Unix 路径是否为 WSL 挂载的 Windows 盘符路径（/mnt/<drive> 或 /mnt/<drive>/...）。
func isWindowsMountUnixPath(u string) bool {
	return len(u) >= 6 &&
		u[0] == '/' &&
		(u[1] == 'm' || u[1] == 'M') &&
		(u[2] == 'n' || u[2] == 'N') &&
		(u[3] == 't' || u[3] == 'T') &&
		u[4] == '/' &&
		isASCIIAlpha(u[5]) &&
		(len(u) == 6 || u[6] == '/')
}

// cleanWinSlashLower 将 Windows 路径规范化为小写正斜杠格式且去除末尾多余斜杠（保留盘符如 "d:"）。
func cleanWinSlashLower(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// 快速路径：无 "." / ".." / 双斜杠时一次分配完成转换，避免 filepath.Clean + ToSlash + ToLower 多次分配。
	hasDotOrDup := false
	needsTransform := false
	hasUnicode := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			hasUnicode = true
		}
		if c == '\\' || (c >= 'A' && c <= 'Z') {
			needsTransform = true
		}
		if c == '.' && (i == 0 || s[i-1] == '\\' || s[i-1] == '/') {
			hasDotOrDup = true
			break
		}
		if (c == '\\' || c == '/') && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '/') {
			hasDotOrDup = true
			break
		}
	}
	if hasDotOrDup {
		c := strings.TrimRight(filepath.ToSlash(filepath.Clean(s)), "/")
		return strings.ToLower(c)
	}
	end := len(s)
	for end > 0 && (s[end-1] == '\\' || s[end-1] == '/') {
		end--
	}
	if end == 0 {
		return ""
	}
	if hasUnicode {
		return strings.ToLower(strings.ReplaceAll(s[:end], `\`, "/"))
	}
	if !needsTransform {
		return s[:end]
	}
	buf := make([]byte, end)
	for i := 0; i < end; i++ {
		c := s[i]
		if c == '\\' {
			c = '/'
		} else if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	return string(buf)
}

func unixPathWithinExact(targetClean, baseClean string, caseInsensitive bool) bool {
	if baseClean == "" || targetClean == "" {
		return false
	}
	if baseClean == "/" {
		return targetClean[0] == '/'
	}
	if len(targetClean) < len(baseClean) {
		return false
	}
	if len(targetClean) == len(baseClean) {
		if caseInsensitive {
			return strings.EqualFold(targetClean, baseClean)
		}
		return targetClean == baseClean
	}
	if targetClean[len(baseClean)] != '/' {
		return false
	}
	if caseInsensitive {
		return strings.EqualFold(targetClean[:len(baseClean)], baseClean)
	}
	return targetClean[:len(baseClean)] == baseClean
}

func winPathWithinLower(targetLow, baseLow string) bool {
	if baseLow == "" || len(targetLow) < len(baseLow) {
		return false
	}
	if len(targetLow) == len(baseLow) {
		return targetLow == baseLow
	}
	return targetLow[len(baseLow)] == '/' && targetLow[:len(baseLow)] == baseLow
}

type wslExactKey struct {
	distroLower string
	unixClean   string
}

type folderIndexEntry struct {
	folderID          string
	isWSLUNC          bool
	wslDistroLower    string
	wslUnixClean      string
	wslUnixIsWinMount bool
	isUnix            bool
	unixClean         string
	unixIsWinMount    bool
	winSlashLower     string
	winMountLower     string
	specLen           int
}

type workspaceFolderIndex struct {
	fingerprint         uint64
	uiRev               uint64
	wsRev               uint64
	treeRev             uint64
	folderCount         int
	workspaceCount      int
	entries             []folderIndexEntry // 按 specLen 降序排列，保证首个匹配即为最深层文件夹
	byFolderID          map[string]string
	bySyncedProjID      map[string]string
	folderDistroByID    map[string]string
	wsDistroByID        map[string]string
	exactWinFolder      map[string]string
	exactWinMountFolder map[string]string
	exactWSLFolder      map[wslExactKey]string
	exactUnixFolder     map[string]string
}

func (m *Module) computeFolderIndexFingerprint() uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(m.codeWS.Data.Folders))
	for i := range m.codeWS.Data.Folders {
		f := &m.codeWS.Data.Folders[i]
		h = fnvMixStr(h, f.ID)
		h = fnvMixStr(h, f.Path)
	}
	h = fnvMixInt(h, len(m.term.Workspaces))
	for i := range m.term.Workspaces {
		w := &m.term.Workspaces[i]
		h = fnvMixStr(h, w.ID)
		h = fnvMixStr(h, w.WindowsDir)
		h = fnvMixStr(h, w.WSLDir)
		h = fnvMixStr(h, w.WSLDistro)
	}
	if h == 0 {
		h = 1
	}
	return h
}

func (m *Module) ensureFolderIndex() *workspaceFolderIndex {
	uiRev := m.workspaceCacheRev()
	if cur := m.codeWS.folderIdx; cur != nil && m.window() != nil &&
		cur.uiRev == uiRev &&
		cur.wsRev == m.codeWS.WorkspaceRevision &&
		cur.treeRev == m.codeWS.TreeRevision &&
		cur.folderCount == len(m.codeWS.Data.Folders) &&
		cur.workspaceCount == len(m.term.Workspaces) {
		return cur
	}
	fp := m.computeFolderIndexFingerprint()
	if cur := m.codeWS.folderIdx; cur != nil &&
		cur.fingerprint == fp &&
		cur.folderCount == len(m.codeWS.Data.Folders) &&
		cur.workspaceCount == len(m.term.Workspaces) {
		cur.uiRev = uiRev
		cur.wsRev = m.codeWS.WorkspaceRevision
		cur.treeRev = m.codeWS.TreeRevision
		return cur
	}

	folders := m.codeWS.Data.Folders
	workspaces := m.term.Workspaces
	idx := &workspaceFolderIndex{
		fingerprint:         fp,
		uiRev:               uiRev,
		wsRev:               m.codeWS.WorkspaceRevision,
		treeRev:             m.codeWS.TreeRevision,
		folderCount:         len(folders),
		workspaceCount:      len(workspaces),
		entries:             make([]folderIndexEntry, 0, len(folders)),
		byFolderID:          make(map[string]string, len(folders)),
		bySyncedProjID:      make(map[string]string, len(folders)),
		folderDistroByID:    make(map[string]string, len(folders)),
		wsDistroByID:        make(map[string]string, len(workspaces)),
		exactWinFolder:      make(map[string]string, len(folders)),
		exactWinMountFolder: make(map[string]string, len(folders)),
		exactWSLFolder:      make(map[wslExactKey]string, len(folders)),
		exactUnixFolder:     make(map[string]string, len(folders)),
	}

	// O(W) 预建 ProjectWorkspace 查找表，彻底消除同步项目匹配中的 O(F*W) 嵌套扫描
	wsByWinLower := make(map[string]string, len(workspaces))
	wsByWSLExact := make(map[wslExactKey]string, len(workspaces))
	wsByWSLNoDistro := make(map[string]string, len(workspaces))
	wsByMountLower := make(map[string]string, len(workspaces))
	for i := range workspaces {
		w := &workspaces[i]
		wDistroLow := strings.ToLower(strings.TrimSpace(w.WSLDistro))
		if wd := strings.TrimSpace(w.WindowsDir); wd != "" {
			if isWSLUNCFast(wd) {
				if d, u, ok := envscan.ToWSLUnixPath(wd); ok {
					dLow := strings.ToLower(d)
					if wDistroLow == "" {
						wDistroLow = dLow
					}
					uClean := cleanUnixPathExact(u)
					k := wslExactKey{distroLower: dLow, unixClean: uClean}
					if _, exists := wsByWSLExact[k]; !exists {
						wsByWSLExact[k] = w.ID
					}
					if isWindowsMountUnixPath(uClean) {
						mLow := strings.ToLower(uClean)
						if _, exists := wsByMountLower[mLow]; !exists {
							wsByMountLower[mLow] = w.ID
						}
					}
				}
			} else if strings.HasPrefix(wd, "/") {
				uClean := cleanUnixPathExact(wd)
				if isWindowsMountUnixPath(uClean) {
					mLow := strings.ToLower(uClean)
					if _, exists := wsByMountLower[mLow]; !exists {
						wsByMountLower[mLow] = w.ID
					}
				} else if _, exists := wsByWSLNoDistro[uClean]; !exists {
					wsByWSLNoDistro[uClean] = w.ID
				}
			} else {
				wLow := cleanWinSlashLower(wd)
				if wLow != "" {
					if _, exists := wsByWinLower[wLow]; !exists {
						wsByWinLower[wLow] = w.ID
					}
				}
			}
		}
		if wDistroLow != "" {
			idx.wsDistroByID[w.ID] = wDistroLow
		}
		if ld := strings.TrimSpace(w.WSLDir); ld != "" {
			lClean := cleanUnixPathExact(ld)
			if isWindowsMountUnixPath(lClean) {
				mLow := strings.ToLower(lClean)
				if _, exists := wsByMountLower[mLow]; !exists {
					wsByMountLower[mLow] = w.ID
				}
			} else if wDistroLow != "" {
				k := wslExactKey{distroLower: wDistroLow, unixClean: lClean}
				if _, exists := wsByWSLExact[k]; !exists {
					wsByWSLExact[k] = w.ID
				}
			} else {
				if _, exists := wsByWSLNoDistro[lClean]; !exists {
					wsByWSLNoDistro[lClean] = w.ID
				}
			}
		}
	}

	// O(F) 预建所有工作区文件夹的规范化索引与同步 ProjectWorkspace ID 反查表
	for i := range folders {
		f := &folders[i]
		if f.ID == "" {
			continue
		}
		idx.byFolderID[f.ID] = f.ID
		fpStr := strings.TrimSpace(f.Path)
		if fpStr == "" {
			continue
		}

		e := folderIndexEntry{folderID: f.ID}
		var syncedProjID string
		if isWSLUNCFast(fpStr) {
			if d, u, ok := envscan.ToWSLUnixPath(fpStr); ok {
				e.isWSLUNC = true
				e.wslDistroLower = strings.ToLower(d)
				e.wslUnixClean = cleanUnixPathExact(u)
				e.wslUnixIsWinMount = isWindowsMountUnixPath(e.wslUnixClean)
				e.specLen = len(e.wslUnixClean)
				idx.folderDistroByID[f.ID] = e.wslDistroLower
				k := wslExactKey{distroLower: e.wslDistroLower, unixClean: e.wslUnixClean}
				if _, exists := idx.exactWSLFolder[k]; !exists {
					idx.exactWSLFolder[k] = f.ID
				}
				if id := wsByWSLExact[k]; id != "" {
					syncedProjID = id
				} else if e.wslUnixIsWinMount {
					syncedProjID = wsByMountLower[strings.ToLower(e.wslUnixClean)]
				} else if id := wsByWSLNoDistro[e.wslUnixClean]; id != "" {
					syncedProjID = id
				}
			}
		}
		if !e.isWSLUNC {
			if strings.HasPrefix(fpStr, "/") {
				e.isUnix = true
				e.unixClean = cleanUnixPathExact(fpStr)
				e.unixIsWinMount = isWindowsMountUnixPath(e.unixClean)
				e.specLen = len(e.unixClean)
				if _, exists := idx.exactUnixFolder[e.unixClean]; !exists {
					idx.exactUnixFolder[e.unixClean] = f.ID
				}
				if e.unixIsWinMount {
					syncedProjID = wsByMountLower[strings.ToLower(e.unixClean)]
				} else if id := wsByWSLNoDistro[e.unixClean]; id != "" {
					syncedProjID = id
				}
			} else {
				e.winSlashLower = cleanWinSlashLower(fpStr)
				e.specLen = len(e.winSlashLower)
				if e.winSlashLower != "" {
					if _, exists := idx.exactWinFolder[e.winSlashLower]; !exists {
						idx.exactWinFolder[e.winSlashLower] = f.ID
					}
					syncedProjID = wsByWinLower[e.winSlashLower]
				}
				if wslPath, ok := termkit.WindowsToWSLPath(fpStr); ok {
					e.winMountLower = strings.ToLower(cleanUnixPathExact(wslPath))
					if e.winMountLower != "" {
						e.specLen = len(e.winMountLower)
						if _, exists := idx.exactWinMountFolder[e.winMountLower]; !exists {
							idx.exactWinMountFolder[e.winMountLower] = f.ID
						}
						if syncedProjID == "" {
							syncedProjID = wsByMountLower[e.winMountLower]
						}
					}
				}
			}
		}
		if syncedProjID != "" {
			if _, exists := idx.bySyncedProjID[syncedProjID]; !exists {
				idx.bySyncedProjID[syncedProjID] = f.ID
			}
		}
		idx.entries = append(idx.entries, e)
	}

	sort.SliceStable(idx.entries, func(i, j int) bool {
		return idx.entries[i].specLen > idx.entries[j].specLen
	})
	m.codeWS.folderIdx = idx
	return idx
}

func sessionWSLDistroLower(idx *workspaceFolderIndex, s *embeddedTermSession, syncedFolderID string) string {
	if s == nil {
		return ""
	}
	if ap := s.activePane(); ap != nil {
		if d := strings.TrimSpace(ap.Spec.Distro); d != "" {
			return strings.ToLower(d)
		}
		if d := strings.TrimSpace(ap.Profile.Distro); d != "" {
			return strings.ToLower(d)
		}
		if d := strings.TrimSpace(ap.Env.Distro); d != "" {
			return strings.ToLower(d)
		}
	}
	if d := strings.TrimSpace(s.Profile.Distro); d != "" {
		return strings.ToLower(d)
	}
	if d := strings.TrimSpace(s.Env.Distro); d != "" {
		return strings.ToLower(d)
	}
	if idx != nil {
		if s.ProjectID != "" {
			if d := idx.wsDistroByID[s.ProjectID]; d != "" {
				return d
			}
		}
		if syncedFolderID != "" {
			if d := idx.folderDistroByID[syncedFolderID]; d != "" {
				return d
			}
		}
	}
	return ""
}

func (idx *workspaceFolderIndex) folderForWindowsMount(unixDir, distroLower string) string {
	dirLower := strings.ToLower(unixDir)
	if fid := idx.exactWinMountFolder[dirLower]; fid != "" {
		return fid
	}
	for i := range idx.entries {
		e := &idx.entries[i]
		if e.winMountLower != "" && winPathWithinLower(dirLower, e.winMountLower) {
			return e.folderID
		}
		if e.isUnix && unixPathWithinExact(unixDir, e.unixClean, true) {
			return e.folderID
		}
		if e.isWSLUNC && (distroLower == "" || e.wslDistroLower == distroLower) &&
			unixPathWithinExact(unixDir, e.wslUnixClean, true) {
			return e.folderID
		}
	}
	return ""
}

func sessionRawDistroKey(s *embeddedTermSession) string {
	if s == nil {
		return ""
	}
	if ap := s.activePane(); ap != nil {
		if d := strings.TrimSpace(ap.Spec.Distro); d != "" {
			return d
		}
		if d := strings.TrimSpace(ap.Profile.Distro); d != "" {
			return d
		}
		if d := strings.TrimSpace(ap.Env.Distro); d != "" {
			return d
		}
	}
	if d := strings.TrimSpace(s.Profile.Distro); d != "" {
		return d
	}
	return strings.TrimSpace(s.Env.Distro)
}

// ownerFolderIDForSessionWithIndex 基于预计算索引以 O(1)/近零分配将终端会话唯一归属到最深层项目文件夹，
// 严格区分 WSL 发行版身份与原生 Linux 路径大小写，避免父子目录串组与每帧 O(S*F^2) 热路径开销。
func (m *Module) ownerFolderIDForSessionWithIndex(idx *workspaceFolderIndex, s *embeddedTermSession) string {
	if s == nil || idx == nil || len(idx.entries) == 0 {
		return ""
	}
	var curDir string
	if ap := s.activePane(); ap != nil {
		curDir = ap.currentDir()
	}
	curDistro := sessionRawDistroKey(s)
	if idx.fingerprint != 0 &&
		s.cachedFoldersFP == idx.fingerprint &&
		s.cachedOwnerProj == s.ProjectID &&
		s.cachedOwnerDir == curDir &&
		s.cachedOwnerDistro == curDistro {
		return s.cachedOwnerFolderID
	}

	ownerID := computeOwnerFolderIDForSessionWithIndex(idx, s, curDir)
	s.cachedOwnerFolderID = ownerID
	s.cachedOwnerDir = curDir
	s.cachedOwnerProj = s.ProjectID
	s.cachedOwnerDistro = curDistro
	s.cachedFoldersFP = idx.fingerprint
	return ownerID
}

func computeOwnerFolderIDForSessionWithIndex(idx *workspaceFolderIndex, s *embeddedTermSession, curDir string) string {
	// 1. 优先匹配直接记录的 Folder ID（O(1)）
	if s.ProjectID != "" {
		if fid := idx.byFolderID[s.ProjectID]; fid != "" {
			return fid
		}
	}
	syncedFolderID := ""
	if s.ProjectID != "" {
		syncedFolderID = idx.bySyncedProjID[s.ProjectID]
	}

	// 2. 按当前目录匹配工作区中最深层（已按 specLen 降序排列，首个命中即最深）的项目根目录
	if rawDir := strings.TrimSpace(curDir); rawDir != "" {
		if isWSLUNCFast(rawDir) {
			if dDistro, dUnix, ok := envscan.ToWSLUnixPath(rawDir); ok {
				dDistroLow := strings.ToLower(dDistro)
				dUnixClean := cleanUnixPathExact(dUnix)
				dIsWinMount := isWindowsMountUnixPath(dUnixClean)
				if dIsWinMount {
					if fid := idx.folderForWindowsMount(dUnixClean, dDistroLow); fid != "" {
						return fid
					}
				}
				if !dIsWinMount {
					if fid := idx.exactWSLFolder[wslExactKey{distroLower: dDistroLow, unixClean: dUnixClean}]; fid != "" {
						return fid
					}
				}
				for i := range idx.entries {
					e := &idx.entries[i]
					if e.isWSLUNC && e.wslDistroLower == dDistroLow &&
						unixPathWithinExact(dUnixClean, e.wslUnixClean, dIsWinMount || e.wslUnixIsWinMount) {
						return e.folderID
					}
				}
			}
		} else if rawDir[0] == '/' {
			dUnixClean := cleanUnixPathExact(rawDir)
			sessDistroLow := sessionWSLDistroLower(idx, s, syncedFolderID)
			if isWindowsMountUnixPath(dUnixClean) {
				if fid := idx.folderForWindowsMount(dUnixClean, sessDistroLow); fid != "" {
					return fid
				}
			} else {
				if sessDistroLow != "" {
					if fid := idx.exactWSLFolder[wslExactKey{distroLower: sessDistroLow, unixClean: dUnixClean}]; fid != "" {
						return fid
					}
				}
				if fid := idx.exactUnixFolder[dUnixClean]; fid != "" {
					return fid
				}
				ambiguousWSL := ""
				ambiguousCount := 0
				for i := range idx.entries {
					e := &idx.entries[i]
					if e.isWSLUNC {
						if sessDistroLow != "" {
							if e.wslDistroLower == sessDistroLow && unixPathWithinExact(dUnixClean, e.wslUnixClean, false) {
								return e.folderID
							}
						} else if syncedFolderID == "" && unixPathWithinExact(dUnixClean, e.wslUnixClean, false) {
							if ambiguousCount == 0 {
								ambiguousWSL = e.folderID
							}
							ambiguousCount++
						}
					} else if e.isUnix && unixPathWithinExact(dUnixClean, e.unixClean, false) {
						return e.folderID
					}
				}
				if ambiguousCount == 1 {
					return ambiguousWSL
				}
			}
		} else {
			dWinLow := cleanWinSlashLower(rawDir)
			if dWinLow != "" {
				if fid := idx.exactWinFolder[dWinLow]; fid != "" {
					return fid
				}
				for i := range idx.entries {
					e := &idx.entries[i]
					if !e.isWSLUNC && !e.isUnix && e.winSlashLower != "" && winPathWithinLower(dWinLow, e.winSlashLower) {
						return e.folderID
					}
				}
			}
		}
	}

	// 3. 回退精确同步的 ProjectWorkspace ID 映射（O(1)）
	return syncedFolderID
}

// ownerFolderIDForSession 将每个终端会话唯一归属到当前工作区中“最精确（最深层）”匹配的项目文件夹。
func (m *Module) ownerFolderIDForSession(s *embeddedTermSession) string {
	return m.ownerFolderIDForSessionWithIndex(m.ensureFolderIndex(), s)
}

func (m *Module) sessionMatchesStandaloneFolder(s *embeddedTermSession, f *codews.WorkspaceFolder) bool {
	if s == nil || f == nil {
		return false
	}
	syncedProjID := m.matchWorkspaceFolderProjectID(f.Path)
	if s.ProjectID == f.ID || (syncedProjID != "" && s.ProjectID == syncedProjID) {
		return true
	}
	ap := s.activePane()
	if ap == nil {
		return false
	}
	rawDir := strings.TrimSpace(ap.currentDir())
	fp := strings.TrimSpace(f.Path)
	if rawDir == "" || fp == "" {
		return false
	}
	if pathWithinDir(rawDir, fp) {
		return true
	}
	if isWSLUNCFast(fp) {
		if fDistro, fUnix, ok := envscan.ToWSLUnixPath(fp); ok {
			fUnixClean := cleanUnixPathExact(fUnix)
			if strings.HasPrefix(rawDir, "/") {
				sessDistroLow := sessionWSLDistroLower(m.ensureFolderIndex(), s, "")
				if sessDistroLow != "" && !strings.EqualFold(sessDistroLow, fDistro) {
					return false
				}
				dUnixClean := cleanUnixPathExact(rawDir)
				return unixPathWithinExact(dUnixClean, fUnixClean, isWindowsMountUnixPath(dUnixClean) || isWindowsMountUnixPath(fUnixClean))
			}
		}
		return false
	}
	if wslPath, ok := termkit.WindowsToWSLPath(fp); ok && strings.HasPrefix(rawDir, "/") {
		return unixPathWithinExact(cleanUnixPathExact(rawDir), cleanUnixPathExact(wslPath), true)
	}
	return false
}

func (m *Module) sessionMatchesFolderDirectWithIndex(idx *workspaceFolderIndex, s *embeddedTermSession, f *codews.WorkspaceFolder) bool {
	if s == nil || f == nil {
		return false
	}
	if idx != nil && idx.byFolderID[f.ID] != "" {
		return m.ownerFolderIDForSessionWithIndex(idx, s) == f.ID
	}
	return m.sessionMatchesStandaloneFolder(s, f)
}

func (m *Module) sessionMatchesFolderDirect(s *embeddedTermSession, f *codews.WorkspaceFolder) bool {
	if s == nil || f == nil {
		return false
	}
	return m.sessionMatchesFolderDirectWithIndex(m.ensureFolderIndex(), s, f)
}

func (m *Module) sessionMatchesFolderWithIndex(idx *workspaceFolderIndex, s *embeddedTermSession, f *codews.WorkspaceFolder) bool {
	if s == nil || f == nil {
		return false
	}
	return m.sessionMatchesFolderDirectWithIndex(idx, m.workspaceCardHostSession(s), f)
}

// sessionMatchesFolder 严格按卡片宿主会话（Host）唯一归属项目目录，
// 防止父项目卡片新增子标签进入子项目目录后整张卡片跨组双归属，以及子项目批量关闭时误删父项目会话。
func (m *Module) sessionMatchesFolder(s *embeddedTermSession, f *codews.WorkspaceFolder) bool {
	if s == nil || f == nil {
		return false
	}
	return m.sessionMatchesFolderDirect(m.workspaceCardHostSession(s), f)
}

// dockScopeTarget 描述宽屏终端坞当前生效的目录隔离作用域（支持项目根目录与智能感知/显式聚焦的子项目目录）。
type dockScopeTarget struct {
	Active      bool
	Folder      *codews.WorkspaceFolder
	Dir         string
	IsSubDir    bool
	DisplayName string
	MemoryKey   string
}

func unixPathExactOrWithin(targetClean, baseClean string, caseInsensitive, exactOnly bool) bool {
	if !exactOnly {
		return unixPathWithinExact(targetClean, baseClean, caseInsensitive)
	}
	if baseClean == "" || targetClean == "" {
		return false
	}
	if caseInsensitive {
		return strings.EqualFold(targetClean, baseClean)
	}
	return targetClean == baseClean
}

func winExactOrWithinLower(targetLow, baseLow string, exactOnly bool) bool {
	if !exactOnly {
		return winPathWithinLower(targetLow, baseLow)
	}
	return baseLow != "" && targetLow == baseLow
}

func unixMountToWinSlashLower(uClean string) string {
	if !isWindowsMountUnixPath(uClean) {
		return ""
	}
	drive := strings.ToLower(uClean[5:6])
	if len(uClean) == 6 {
		return drive + ":"
	}
	return strings.ToLower(drive + ":" + uClean[6:])
}

// sessionDirMatchesTarget 判断单个终端会话（直接按其当前工作目录）是否位于 targetDir 目录（或子树）内，
// 兼容 Windows 盘符、WSL /mnt/<drive>、WSL UNC 跨发行版隔离与原生 Linux 大小写敏感语义。
func (m *Module) sessionDirMatchesTarget(idx *workspaceFolderIndex, s *embeddedTermSession, targetDir string, exactOnly bool) bool {
	if s == nil {
		return false
	}
	ap := s.activePane()
	if ap == nil {
		return false
	}
	rawDir := strings.TrimSpace(ap.currentDir())
	if rawDir == "" {
		rawDir = strings.TrimSpace(ap.Spec.DisplayDir)
	}
	target := strings.TrimSpace(targetDir)
	if rawDir == "" || target == "" {
		return false
	}
	syncedFolderID := ""
	if idx != nil && s.ProjectID != "" {
		if fid := idx.byFolderID[s.ProjectID]; fid != "" {
			syncedFolderID = fid
		} else {
			syncedFolderID = idx.bySyncedProjID[s.ProjectID]
		}
	}

	if isWSLUNCFast(target) {
		tDistro, tUnix, ok := envscan.ToWSLUnixPath(target)
		if !ok {
			return false
		}
		tUnixClean := cleanUnixPathExact(tUnix)
		tIsWinMount := isWindowsMountUnixPath(tUnixClean)
		if isWSLUNCFast(rawDir) {
			dDistro, dUnix, okD := envscan.ToWSLUnixPath(rawDir)
			if !okD {
				return false
			}
			dUnixClean := cleanUnixPathExact(dUnix)
			if tIsWinMount && isWindowsMountUnixPath(dUnixClean) {
				return winExactOrWithinLower(unixMountToWinSlashLower(dUnixClean), unixMountToWinSlashLower(tUnixClean), exactOnly)
			}
			if !strings.EqualFold(dDistro, tDistro) {
				return false
			}
			return unixPathExactOrWithin(dUnixClean, tUnixClean, false, exactOnly)
		}
		if rawDir[0] == '/' {
			dUnixClean := cleanUnixPathExact(rawDir)
			if tIsWinMount && isWindowsMountUnixPath(dUnixClean) {
				return winExactOrWithinLower(unixMountToWinSlashLower(dUnixClean), unixMountToWinSlashLower(tUnixClean), exactOnly)
			}
			sessDistroLow := sessionWSLDistroLower(idx, s, syncedFolderID)
			if sessDistroLow != "" && !strings.EqualFold(sessDistroLow, tDistro) {
				return false
			}
			return unixPathExactOrWithin(dUnixClean, tUnixClean, false, exactOnly)
		}
		if tIsWinMount {
			return winExactOrWithinLower(cleanWinSlashLower(rawDir), unixMountToWinSlashLower(tUnixClean), exactOnly)
		}
		return false
	}

	if target[0] == '/' {
		tUnixClean := cleanUnixPathExact(target)
		tIsWinMount := isWindowsMountUnixPath(tUnixClean)
		if isWSLUNCFast(rawDir) {
			if _, dUnix, okD := envscan.ToWSLUnixPath(rawDir); okD {
				dUnixClean := cleanUnixPathExact(dUnix)
				return unixPathExactOrWithin(dUnixClean, tUnixClean, tIsWinMount || isWindowsMountUnixPath(dUnixClean), exactOnly)
			}
			return false
		}
		if rawDir[0] == '/' {
			dUnixClean := cleanUnixPathExact(rawDir)
			return unixPathExactOrWithin(dUnixClean, tUnixClean, tIsWinMount || isWindowsMountUnixPath(dUnixClean), exactOnly)
		}
		if tIsWinMount {
			return winExactOrWithinLower(cleanWinSlashLower(rawDir), unixMountToWinSlashLower(tUnixClean), exactOnly)
		}
		return false
	}

	// 普通 Windows 路径或非 WSL UNC 路径
	tWinLow := cleanWinSlashLower(target)
	if tWinLow == "" {
		return false
	}
	if isWSLUNCFast(rawDir) {
		if _, dUnix, okD := envscan.ToWSLUnixPath(rawDir); okD {
			dUnixClean := cleanUnixPathExact(dUnix)
			if isWindowsMountUnixPath(dUnixClean) {
				return winExactOrWithinLower(unixMountToWinSlashLower(dUnixClean), tWinLow, exactOnly)
			}
		}
		return false
	}
	if rawDir[0] == '/' {
		if wslTarget, ok := termkit.WindowsToWSLPath(target); ok {
			return unixPathExactOrWithin(cleanUnixPathExact(rawDir), cleanUnixPathExact(wslTarget), true, exactOnly)
		}
		return false
	}
	return winExactOrWithinLower(cleanWinSlashLower(rawDir), tWinLow, exactOnly)
}

// dirHasDirectTerminal 判断给定目录本身（不含仅开在祖先目录的终端）是否直接拥有活跃工作区内的终端宿主。
func (m *Module) dirHasDirectTerminal(dirPath string) bool {
	if strings.TrimSpace(dirPath) == "" || len(m.term.Sessions) == 0 {
		return false
	}
	idx := m.ensureFolderIndex()
	for _, s := range m.term.Sessions {
		if s == nil || !m.sessionBelongsToActiveWorkspace(s) || m.isCardSecondaryTab(s.ID) {
			continue
		}
		if m.sessionDirMatchesTarget(idx, s, dirPath, true) {
			return true
		}
	}
	return false
}

// activeDockScope 计算宽屏终端坞当前生效的目录隔离作用域（智能感知项目集合目录、显式聚焦与独立子项目）。
func (m *Module) activeDockScope() dockScopeTarget {
	useCache := m.window() != nil
	var cacheKey activeDockScopeCacheKey
	if useCache {
		cacheKey = activeDockScopeCacheKey{
			uiRev:          m.workspaceCacheRev(),
			treeRev:        m.codeWS.TreeRevision,
			dirGen:         m.codeWS.DirCacheGen,
			folderID:       m.codeWS.Data.ActiveFolderID,
			subDir:         m.codeWS.Data.ActiveSubDir,
			scoped:         m.codeWS.Data.Dock.BottomScopeProject || m.IsTerminalOnlyLayout(),
			sessCount:      len(m.term.Sessions),
			activeTermID:   m.codeWS.ActiveTermID,
			containerLen:   len(m.codeWS.Data.ContainerFolders),
			dirMetaLen:     len(m.codeWS.DirMetaCache),
			dirMetaFailLen: len(m.codeWS.DirMetaFailed),
			scopedDirsLen:  len(m.codeWS.Data.ScopedSubDirs),
			folderCount:    len(m.codeWS.Data.Folders),
		}
		if m.codeWS.scopeCacheValid && m.codeWS.scopeCacheKey == cacheKey {
			return m.codeWS.scopeCacheVal
		}
	}
	res := m.computeActiveDockScope()
	if useCache {
		m.codeWS.scopeCacheKey = cacheKey
		m.codeWS.scopeCacheVal = res
		m.codeWS.scopeCacheValid = true
	}
	return res
}

func (m *Module) computeActiveDockScope() dockScopeTarget {
	af := m.activeCodeFolder()
	if (!m.codeWS.Data.Dock.BottomScopeProject && !m.IsTerminalOnlyLayout()) || af == nil {
		return dockScopeTarget{Folder: af}
	}
	curDir := m.activeWorkingDir()
	scopeDir, isSub := codews.ResolveSmartTerminalScopeDir(af.Path, curDir, codews.SmartScopeCallbacks{
		IsContainer:        m.isDirProjectContainer,
		IsOwnProjectSubdir: m.isDirOwnProjectSubdir,
		HasDedicatedTerm:   m.dirHasDirectTerminal,
		IsExplicitScope:    m.isDirExplicitTerminalScope,
	})
	if isSub && scopeDir != "" && !equalPath(scopeDir, af.Path) {
		disp := filepath.Base(strings.TrimRight(scopeDir, `/\`))
		if disp == "" {
			disp = af.Name
		}
		return dockScopeTarget{
			Active:      true,
			Folder:      af,
			Dir:         scopeDir,
			IsSubDir:    true,
			DisplayName: disp,
			MemoryKey:   af.ID + "::dir::" + codews.PathKey(scopeDir),
		}
	}
	return dockScopeTarget{
		Active:      true,
		Folder:      af,
		Dir:         af.Path,
		IsSubDir:    false,
		DisplayName: af.Name,
		MemoryKey:   af.ID,
	}
}

func (m *Module) activeDockScopeKey() string {
	scope := m.activeDockScope()
	if scope.MemoryKey != "" {
		return scope.MemoryKey
	}
	return m.codeWS.Data.ActiveFolderID
}

// sessionMatchesDockScope 判断终端会话（严格按其宿主卡片）是否属于目标终端坞作用域。
func (m *Module) sessionMatchesDockScope(idx *workspaceFolderIndex, s *embeddedTermSession, scope dockScopeTarget) bool {
	if s == nil {
		return false
	}
	if !scope.Active || scope.Folder == nil {
		return true
	}
	hostSess := m.workspaceCardHostSession(s)
	if !scope.IsSubDir {
		return m.sessionMatchesFolderDirectWithIndex(idx, hostSess, scope.Folder)
	}
	return m.sessionDirMatchesTarget(idx, hostSess, scope.Dir, false)
}

// sessionMatchesSubDir 严格按卡片宿主判断终端是否归属指定子目录（含其内部源码子目录）。
func (m *Module) sessionMatchesSubDir(idx *workspaceFolderIndex, s *embeddedTermSession, dirPath string) bool {
	if s == nil || strings.TrimSpace(dirPath) == "" {
		return false
	}
	return m.sessionDirMatchesTarget(idx, m.workspaceCardHostSession(s), dirPath, false)
}

func (m *Module) switchDockWorkspaceScope(oldKey, newKey string) {
	m.invalidateDockSync()
	if m.codeWS.DockWorkspaceStates == nil {
		m.codeWS.DockWorkspaceStates = map[string]*dockWorkspaceRuntime{}
	}
	saveKey := strings.TrimSpace(m.codeWS.DockActiveWSKey)
	if saveKey == "" {
		saveKey = oldKey
	}
	if saveKey == "" {
		saveKey = defaultWorkspaceKey
	}
	if newKey == "" {
		newKey = defaultWorkspaceKey
	}
	if saveKey == newKey {
		m.codeWS.DockActiveWSKey = newKey
		m.ensureDockSynced()
		return
	}

	// 将切走前尚未标记归属的会话固化到原工作区，确保不会串入新工作区
	for _, s := range m.term.Sessions {
		if s != nil && s.WorkspaceKey == "" {
			if bgKey := m.findBackgroundDockWorkspaceKeyForSession(s.ID); bgKey != "" {
				s.WorkspaceKey = bgKey
			} else {
				s.WorkspaceKey = saveKey
			}
		}
	}

	visCopy := make(map[string]bool, len(m.codeWS.DockBottomVisible))
	for k, v := range m.codeWS.DockBottomVisible {
		visCopy[k] = v
	}
	topActCopy := make(map[string]string, len(m.codeWS.DockTopActiveByFolder))
	for k, v := range m.codeWS.DockTopActiveByFolder {
		topActCopy[k] = v
	}
	btmActCopy := make(map[string]string, len(m.codeWS.DockBottomActiveZoneByFolder))
	for k, v := range m.codeWS.DockBottomActiveZoneByFolder {
		btmActCopy[k] = v
	}
	sideActCopy := make(map[string]string, len(m.codeWS.DockActiveSideByFolder))
	for k, v := range m.codeWS.DockActiveSideByFolder {
		sideActCopy[k] = v
	}
	m.codeWS.DockWorkspaceStates[saveKey] = &dockWorkspaceRuntime{
		TopStacks:             m.codeWS.DockTopStacks,
		FocusedStackID:        m.codeWS.DockFocusedStackID,
		TopActiveByFolder:     topActCopy,
		BottomZones:           m.codeWS.DockBottomZones,
		ActiveBottomZoneID:    m.codeWS.DockActiveBottomZoneID,
		BottomActiveZoneByDir: btmActCopy,
		ActiveSideByFolder:    sideActCopy,
		FocusedBottomID:       m.codeWS.DockFocusedBottomID,
		BottomVisible:         visCopy,
		ActiveTermID:          m.codeWS.ActiveTermID,
		ActiveWSLTermID:       m.codeWS.ActiveWSLTermID,
		ActiveWinTermID:       m.codeWS.ActiveWinTermID,
	}

	m.codeWS.DockActiveWSKey = newKey
	if restored := m.codeWS.DockWorkspaceStates[newKey]; restored != nil {
		m.codeWS.DockTopStacks = restored.TopStacks
		m.codeWS.DockFocusedStackID = restored.FocusedStackID
		m.codeWS.DockTopActiveByFolder = make(map[string]string, len(restored.TopActiveByFolder))
		for k, v := range restored.TopActiveByFolder {
			m.codeWS.DockTopActiveByFolder[k] = v
		}
		m.codeWS.DockBottomZones = restored.BottomZones
		m.codeWS.DockActiveBottomZoneID = restored.ActiveBottomZoneID
		m.codeWS.DockBottomActiveZoneByFolder = make(map[string]string, len(restored.BottomActiveZoneByDir))
		for k, v := range restored.BottomActiveZoneByDir {
			m.codeWS.DockBottomActiveZoneByFolder[k] = v
		}
		m.codeWS.DockActiveSideByFolder = make(map[string]string, len(restored.ActiveSideByFolder))
		for k, v := range restored.ActiveSideByFolder {
			m.codeWS.DockActiveSideByFolder[k] = v
		}
		m.codeWS.DockFocusedBottomID = restored.FocusedBottomID
		m.codeWS.DockBottomVisible = make(map[string]bool, len(restored.BottomVisible))
		for k, v := range restored.BottomVisible {
			m.codeWS.DockBottomVisible[k] = v
		}
		m.codeWS.ActiveTermID = restored.ActiveTermID
		m.codeWS.ActiveWSLTermID = restored.ActiveWSLTermID
		m.codeWS.ActiveWinTermID = restored.ActiveWinTermID
		m.term.ActiveSessionID = restored.ActiveTermID
	} else {
		m.codeWS.DockTopStacks = nil
		m.codeWS.DockFocusedStackID = ""
		m.codeWS.DockTopActiveByFolder = map[string]string{}
		m.codeWS.DockBottomZones = nil
		m.codeWS.DockActiveBottomZoneID = ""
		m.codeWS.DockBottomActiveZoneByFolder = map[string]string{}
		m.codeWS.DockActiveSideByFolder = map[string]string{}
		m.codeWS.DockFocusedBottomID = ""
		m.codeWS.DockBottomVisible = map[string]bool{}
		m.codeWS.ActiveTermID = ""
		m.codeWS.ActiveWSLTermID = ""
		m.codeWS.ActiveWinTermID = ""
		m.term.ActiveSessionID = ""
	}
	if m.codeWS.Data.Dock.BottomTileAll {
		m.codeWS.Data.Dock.BottomTileAll = false
	}
	m.ensureDockSynced()
}

func (m *Module) migrateActiveWorkspaceKey(oldKey, newKey string) {
	if oldKey == "" {
		oldKey = defaultWorkspaceKey
	}
	if newKey == "" {
		newKey = defaultWorkspaceKey
	}
	if oldKey == newKey {
		m.codeWS.DockActiveWSKey = newKey
		return
	}
	for _, s := range m.term.Sessions {
		if s != nil && (s.WorkspaceKey == "" || s.WorkspaceKey == oldKey) {
			s.WorkspaceKey = newKey
		}
	}
	if m.codeWS.DockWorkspaceStates != nil {
		if st, ok := m.codeWS.DockWorkspaceStates[oldKey]; ok {
			if _, exists := m.codeWS.DockWorkspaceStates[newKey]; !exists {
				m.codeWS.DockWorkspaceStates[newKey] = st
			}
			delete(m.codeWS.DockWorkspaceStates, oldKey)
		}
	}
	if m.codeWS.DockActiveWSKey == "" || m.codeWS.DockActiveWSKey == oldKey {
		m.codeWS.DockActiveWSKey = newKey
	}
}

func (m *Module) nextDockBottomZoneID() string {
	m.codeWS.DockBottomZoneSeq++
	return fmt.Sprintf("dzone-%d", m.codeWS.DockBottomZoneSeq)
}

func (m *Module) findDockBottomZone(zoneID string) *dockBottomZone {
	for _, z := range m.codeWS.DockBottomZones {
		if z != nil && z.ID == zoneID {
			return z
		}
	}
	return nil
}

func (m *Module) findDockBottomZoneByPane(paneID string) *dockBottomZone {
	if paneID == "" {
		return nil
	}
	for _, z := range m.codeWS.DockBottomZones {
		if z == nil {
			continue
		}
		for _, id := range z.PaneIDs {
			if id == paneID {
				return z
			}
		}
	}
	return nil
}

func (m *Module) activeDockBottomZone() *dockBottomZone {
	if z := m.findDockBottomZone(m.codeWS.DockActiveBottomZoneID); z != nil && len(z.PaneIDs) > 0 {
		return z
	}
	if z := m.findDockBottomZoneByPane(m.codeWS.DockFocusedBottomID); z != nil && len(z.PaneIDs) > 0 {
		m.codeWS.DockActiveBottomZoneID = z.ID
		return z
	}
	for _, z := range m.codeWS.DockBottomZones {
		if z != nil && len(z.PaneIDs) > 0 {
			m.codeWS.DockActiveBottomZoneID = z.ID
			return z
		}
	}
	m.codeWS.DockActiveBottomZoneID = ""
	return nil
}

func (m *Module) removePaneFromDockBottomZones(paneID string) {
	if paneID == "" {
		return
	}
	kept := make([]*dockBottomZone, 0, len(m.codeWS.DockBottomZones))
	for _, z := range m.codeWS.DockBottomZones {
		if z == nil {
			continue
		}
		next := make([]string, 0, len(z.PaneIDs))
		for _, id := range z.PaneIDs {
			if id != paneID {
				next = append(next, id)
			}
		}
		if len(next) == 0 {
			continue
		}
		z.PaneIDs = next
		if z.ActivePaneID == paneID {
			z.ActivePaneID = next[0]
		}
		kept = append(kept, z)
	}
	m.codeWS.DockBottomZones = kept
	if m.findDockBottomZone(m.codeWS.DockActiveBottomZoneID) == nil {
		if len(kept) > 0 {
			m.codeWS.DockActiveBottomZoneID = kept[0].ID
		} else {
			m.codeWS.DockActiveBottomZoneID = ""
		}
	}
}

func (m *Module) syncDockBottomZonesLocked(wsSessions []*embeddedTermSession, wsAlive map[string]*embeddedTermSession, secondaryTabs map[string]bool) {
	seen := map[string]bool{}
	kept := make([]*dockBottomZone, 0, len(m.codeWS.DockBottomZones))
	for _, z := range m.codeWS.DockBottomZones {
		if z == nil {
			continue
		}
		next := make([]string, 0, len(z.PaneIDs))
		for _, id := range z.PaneIDs {
			if _, ok := wsAlive[id]; ok && !secondaryTabs[id] && m.codeWS.DockPlacement[id] == "bottom" && !seen[id] {
				seen[id] = true
				next = append(next, id)
			}
		}
		if len(next) == 0 {
			continue
		}
		z.PaneIDs = next
		validActive := false
		for _, id := range next {
			if id == z.ActivePaneID {
				validActive = true
				break
			}
		}
		if !validActive {
			z.ActivePaneID = next[0]
		}
		kept = append(kept, z)
	}
	m.codeWS.DockBottomZones = kept

	for _, s := range wsSessions {
		if s == nil || secondaryTabs[s.ID] || m.codeWS.DockPlacement[s.ID] != "bottom" || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		z := &dockBottomZone{
			ID:           m.nextDockBottomZoneID(),
			ActivePaneID: s.ID,
			PaneIDs:      []string{s.ID},
		}
		m.codeWS.DockBottomZones = append(m.codeWS.DockBottomZones, z)
	}

	az := m.activeDockBottomZone()
	if az != nil {
		if m.codeWS.DockFocusedBottomID == "" {
			m.codeWS.DockFocusedBottomID = az.ActivePaneID
		}
	} else {
		m.codeWS.DockFocusedBottomID = ""
		m.codeWS.DockActiveBottomZoneID = ""
	}
}

func (m *Module) nextDockStackID() string {
	m.codeWS.DockStackSeq++
	return fmt.Sprintf("dstack-%d", m.codeWS.DockStackSeq)
}

func (m *Module) findDockTopStack(stackID string) *dockTopStack {
	for _, st := range m.codeWS.DockTopStacks {
		if st != nil && st.ID == stackID {
			return st
		}
	}
	return nil
}

func (m *Module) ensureDefaultDockTopStack() *dockTopStack {
	if len(m.codeWS.DockTopStacks) == 0 {
		st := &dockTopStack{ID: m.nextDockStackID()}
		m.codeWS.DockTopStacks = []*dockTopStack{st}
		m.codeWS.DockFocusedStackID = st.ID
		return st
	}
	if st := m.findDockTopStack(m.codeWS.DockFocusedStackID); st != nil {
		return st
	}
	m.codeWS.DockFocusedStackID = m.codeWS.DockTopStacks[0].ID
	return m.codeWS.DockTopStacks[0]
}

func (m *Module) addDockTopStack() *dockTopStack {
	m.ensureDockSynced()
	if len(m.codeWS.DockTopStacks) >= 4 {
		return m.codeWS.DockTopStacks[len(m.codeWS.DockTopStacks)-1]
	}
	st := &dockTopStack{ID: m.nextDockStackID()}
	m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, st)
	m.codeWS.DockFocusedStackID = st.ID
	m.codeWS.Data.Dock.TopMode = "stack"
	m.saveCodeWorkspaceAsync()
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.dock.add_stack", "workspace", nil)
	return st
}

func (m *Module) removeEmptyDockTopStack(stackID string) {
	if len(m.codeWS.DockTopStacks) <= 1 {
		return
	}
	out := make([]*dockTopStack, 0, len(m.codeWS.DockTopStacks))
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		if st.ID == stackID && len(st.Order) == 0 {
			continue
		}
		out = append(out, st)
	}
	if len(out) == 0 {
		return
	}
	m.codeWS.DockTopStacks = out
	if m.findDockTopStack(m.codeWS.DockFocusedStackID) == nil {
		m.codeWS.DockFocusedStackID = out[0].ID
	}
}

func (m *Module) ensureDockSynced() {
	if m.codeWS.inRenderFrame && m.codeWS.dockSyncedFrame == m.codeWS.frameRenderSeq {
		return
	}
	dk := &m.codeWS.Data.Dock
	if dk.TopMode != "stack" {
		dk.TopMode = "code"
	}
	if !(dk.TopSplitPercent > 0) {
		dk.TopSplitPercent = 52
	} else if dk.TopSplitPercent < 1 {
		dk.TopSplitPercent = 1
	} else if dk.TopSplitPercent > 99 {
		dk.TopSplitPercent = 99
	}
	if dk.MenuWidth <= 0 {
		dk.MenuWidth = codews.DockMenuWidthDefault
	} else if dk.MenuWidth < codews.DockMenuWidthMin {
		dk.MenuWidth = codews.DockMenuWidthMin
	} else if dk.MenuWidth > codews.DockMenuWidthMax {
		dk.MenuWidth = codews.DockMenuWidthMax
	}
	if dk.TopDefault.Target == "" {
		dk.TopDefault.Target = "wsl"
	}
	if dk.TopDefault.AgentID == "" {
		dk.TopDefault.AgentID = "claude"
	}
	if dk.BottomDefault.Target == "" {
		dk.BottomDefault.Target = "win"
	}
	if dk.BottomDefault.AgentID == "" {
		dk.BottomDefault.AgentID = "shell"
	}
	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	if m.codeWS.DockBottomVisible == nil {
		m.codeWS.DockBottomVisible = map[string]bool{}
	}
	if m.codeWS.DockWorkspaceStates == nil {
		m.codeWS.DockWorkspaceStates = map[string]*dockWorkspaceRuntime{}
	}
	curWSKey := m.activeWorkspaceScopeKey()
	if m.codeWS.DockActiveWSKey == "" {
		m.codeWS.DockActiveWSKey = curWSKey
	} else if m.codeWS.DockActiveWSKey != curWSKey {
		m.switchDockWorkspaceScope(m.codeWS.DockActiveWSKey, curWSKey)
		return
	}
	m.ensureDefaultDockTopStack()
	m.syncCardTabGroups()

	if m.isDemo() && !m.codeWS.DockDemoSeeded {
		m.codeWS.DockDemoSeeded = true
		firstStack := m.ensureDefaultDockTopStack()
		for _, s := range m.term.Sessions {
			if s != nil && s.WorkspaceKey == "" {
				s.WorkspaceKey = curWSKey
			}
			if isSessionWSL(s) {
				m.assignDockSessionPlacement(s.ID, "top:"+firstStack.ID)
			} else {
				m.assignDockSessionPlacement(s.ID, "bottom")
			}
		}

		if os.Getenv("AGENT_DECK_DEMO_DOCK_STACKS") == "2" {
			secondStack := &dockTopStack{ID: m.nextDockStackID()}
			m.codeWS.DockTopStacks = append(m.codeWS.DockTopStacks, secondStack)
			m.launchWorkspaceTerminalWithSlot("codex", "codex --model gpt-5.3-codex", "[WSL] Codex · api-sync", "wsl", false, "top:"+secondStack.ID)
			m.launchWorkspaceTerminalWithSlot("gemini", "gemini -p 'verify diff & tests'", "[WSL] Gemini · verify-review", "wsl", false, "top:"+secondStack.ID)
			m.codeWS.DockFocusedStackID = firstStack.ID
		} else if len(firstStack.Order) < 3 {
			m.launchWorkspaceTerminalWithSlot("codex", "codex --model gpt-5.3-codex", "[WSL] Codex · api-sync", "wsl", false, "top:"+firstStack.ID)
		}

		if len(m.term.Sessions) < 6 {
			m.launchWorkspaceTerminalWithSlot("shell", "go test -v ./internal/modules/code_workspace/ui", "[Win] go test · agent_deck", "win", false, "bottom")
			m.launchWorkspaceTerminalWithSlot("shell", "pnpm dev", "[Win] pnpm dev · admin_ui", "win", false, "bottom")
		}
		if len(firstStack.Order) > 0 {
			activeIdx := len(firstStack.Order) - 1
			if rawIdx := strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO_DOCK_ACTIVE_IDX")); rawIdx != "" {
				if parsed, err := strconv.Atoi(rawIdx); err == nil && parsed >= 0 && parsed < len(firstStack.Order) {
					activeIdx = parsed
				}
			}
			firstStack.ActiveID = firstStack.Order[activeIdx]
			if os.Getenv("AGENT_DECK_DEMO_CARD_TABS") == "1" {
				if hostSess := m.workspaceFindSessionByID(firstStack.ActiveID); hostSess != nil {
					m.launchCardSubTab(hostSess, "wsl", "gemini", "gemini -p 'verify diff & tests'", "[WSL] Gemini · verify")
					m.launchCardSubTab(hostSess, "win", "shell", "go test -v ./internal/modules/code_workspace/ui", "[Win] PS7 · go test")
				}
			}
		}
	}

	allAlive := make(map[string]*embeddedTermSession, len(m.term.Sessions))
	wsAlive := make(map[string]*embeddedTermSession, len(m.term.Sessions))
	wsSessions := make([]*embeddedTermSession, 0, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		if s == nil {
			continue
		}
		if s.WorkspaceKey == "" {
			if bgKey := m.findBackgroundDockWorkspaceKeyForSession(s.ID); bgKey != "" {
				s.WorkspaceKey = bgKey
			} else {
				s.WorkspaceKey = curWSKey
			}
		}
		allAlive[s.ID] = s
		if s.WorkspaceKey == curWSKey {
			wsAlive[s.ID] = s
			wsSessions = append(wsSessions, s)
		}
	}

	// 仅清理全局已退出会话，保留其他后台保活工作区的 DockPlacement 映射
	for id := range m.codeWS.DockPlacement {
		if _, ok := allAlive[id]; !ok {
			delete(m.codeWS.DockPlacement, id)
		}
	}
	for id := range m.codeWS.DockBottomVisible {
		if _, ok := wsAlive[id]; !ok {
			delete(m.codeWS.DockBottomVisible, id)
		}
	}

	seenTop := map[string]bool{}
	secondaryTabs := map[string]bool{}
	for hostID, g := range m.codeWS.CardTabGroups {
		if g == nil {
			continue
		}
		hostSlot := m.codeWS.DockPlacement[hostID]
		if hostSlot != "top" && hostSlot != "bottom" {
			if hs := allAlive[hostID]; hs != nil && !isSessionWSL(hs) {
				hostSlot = "bottom"
			} else {
				hostSlot = "top"
			}
			m.codeWS.DockPlacement[hostID] = hostSlot
		}
		for _, id := range g.Tabs {
			if id != hostID && allAlive[id] != nil {
				secondaryTabs[id] = true
				seenTop[id] = true
				m.codeWS.DockPlacement[id] = hostSlot
				delete(m.codeWS.DockBottomVisible, id)
			}
		}
	}
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		nextOrder := make([]string, 0, len(st.Order))
		for _, id := range st.Order {
			if _, ok := wsAlive[id]; ok && m.codeWS.DockPlacement[id] == "top" && !seenTop[id] {
				seenTop[id] = true
				nextOrder = append(nextOrder, id)
			}
		}
		st.Order = nextOrder
	}

	defStack := m.ensureDefaultDockTopStack()
	for _, s := range wsSessions {
		if secondaryTabs[s.ID] {
			continue
		}
		slot, ok := m.codeWS.DockPlacement[s.ID]
		if !ok || (slot != "top" && slot != "bottom") {
			if isSessionWSL(s) {
				slot = "top"
			} else {
				slot = "bottom"
			}
			m.codeWS.DockPlacement[s.ID] = slot
		}
		if slot == "top" && !seenTop[s.ID] {
			seenTop[s.ID] = true
			defStack.Order = append(defStack.Order, s.ID)
			if defStack.ActiveID == "" {
				defStack.ActiveID = s.ID
			}
		}
		if slot == "bottom" {
			if _, exists := m.codeWS.DockBottomVisible[s.ID]; !exists {
				m.codeWS.DockBottomVisible[s.ID] = true
			}
			if m.codeWS.DockFocusedBottomID == "" {
				m.codeWS.DockFocusedBottomID = s.ID
			}
		}
	}

	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		valid := false
		for _, id := range st.Order {
			if id == st.ActiveID {
				valid = true
				break
			}
		}
		if !valid {
			if len(st.Order) > 0 {
				st.ActiveID = st.Order[len(st.Order)-1]
			} else {
				st.ActiveID = ""
			}
		}
	}

	if m.codeWS.DockFocusedBottomID != "" {
		if _, ok := wsAlive[m.codeWS.DockFocusedBottomID]; !ok || m.codeWS.DockPlacement[m.codeWS.DockFocusedBottomID] != "bottom" {
			m.codeWS.DockFocusedBottomID = ""
		}
	}
	m.syncDockBottomZonesLocked(wsSessions, wsAlive, secondaryTabs)
	if m.codeWS.inRenderFrame {
		m.codeWS.dockSyncedFrame = m.codeWS.frameRenderSeq
	}
}

func (m *Module) assignDockSessionPlacement(sessionID, slot string) {
	m.invalidateDockSync()
	if sessionID == "" {
		return
	}
	if m.codeWS.DockPlacement == nil {
		m.codeWS.DockPlacement = map[string]string{}
	}
	if m.codeWS.DockBottomVisible == nil {
		m.codeWS.DockBottomVisible = map[string]bool{}
	}

	isTop := slot == "top" || strings.HasPrefix(slot, "top:")
	if isTop {
		targetStackID := ""
		if strings.HasPrefix(slot, "top:") {
			targetStackID = strings.TrimSpace(slot[4:])
		}
		st := m.findDockTopStack(targetStackID)
		if st == nil {
			st = m.ensureDefaultDockTopStack()
		}
		for _, other := range m.codeWS.DockTopStacks {
			if other == nil || other.ID == st.ID {
				continue
			}
			filtered := make([]string, 0, len(other.Order))
			for _, id := range other.Order {
				if id != sessionID {
					filtered = append(filtered, id)
				}
			}
			other.Order = filtered
			if other.ActiveID == sessionID {
				other.ActiveID = ""
			}
		}
		m.codeWS.DockPlacement[sessionID] = "top"
		delete(m.codeWS.DockBottomVisible, sessionID)
		m.removePaneFromDockBottomZones(sessionID)
		exists := false
		for _, id := range st.Order {
			if id == sessionID {
				exists = true
				break
			}
		}
		if !exists {
			st.Order = append(st.Order, sessionID)
		}
		st.ActiveID = sessionID
		m.codeWS.DockFocusedStackID = st.ID
		scopeKey := m.activeDockScopeKey()
		m.recordDockTopActive(st.ID, scopeKey, sessionID)
		m.recordDockActiveSide(scopeKey, "top")
		m.codeWS.ActiveTermID = sessionID
		m.term.ActiveSessionID = sessionID
		if m.codeWS.DockFocusedBottomID == sessionID {
			m.codeWS.DockFocusedBottomID = ""
		}
		return
	}

	m.codeWS.DockPlacement[sessionID] = "bottom"
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		filtered := make([]string, 0, len(st.Order))
		for _, id := range st.Order {
			if id != sessionID {
				filtered = append(filtered, id)
			}
		}
		st.Order = filtered
		if st.ActiveID == sessionID {
			st.ActiveID = ""
		}
	}
	m.removePaneFromDockBottomZones(sessionID)
	targetZoneID := ""
	if strings.HasPrefix(slot, "bottom:") {
		cand := strings.TrimSpace(slot[len("bottom:"):])
		if cand != "" && cand != "new" {
			targetZoneID = cand
		}
	}
	var zone *dockBottomZone
	if targetZoneID != "" {
		if existing := m.findDockBottomZone(targetZoneID); existing != nil && len(existing.PaneIDs) < dockBottomMaxSplitLen {
			existing.PaneIDs = append(existing.PaneIDs, sessionID)
			existing.ActivePaneID = sessionID
			zone = existing
		}
	}
	if zone == nil {
		zone = &dockBottomZone{
			ID:           m.nextDockBottomZoneID(),
			ActivePaneID: sessionID,
			PaneIDs:      []string{sessionID},
		}
		m.codeWS.DockBottomZones = append(m.codeWS.DockBottomZones, zone)
	}
	m.codeWS.DockActiveBottomZoneID = zone.ID
	if scopeKey := m.activeDockScopeKey(); scopeKey != "" {
		m.recordDockBottomActiveZone(scopeKey, zone.ID)
		m.recordDockActiveSide(scopeKey, "bottom")
	}
	m.codeWS.DockBottomVisible[sessionID] = true
	m.codeWS.DockFocusedBottomID = sessionID
	m.codeWS.ActiveTermID = sessionID
	m.term.ActiveSessionID = sessionID
	m.codeWS.Data.Dock.BottomCollapsed = false
	if m.codeWS.Data.Dock.BottomTileAll {
		m.codeWS.Data.Dock.BottomTileAll = false
		m.saveCodeWorkspaceAsync()
	}
}

func (m *Module) selectDockBottomPane(zoneID, paneID string) {
	m.ensureDockSynced()
	z := m.findDockBottomZone(zoneID)
	if z == nil && paneID != "" {
		z = m.findDockBottomZoneByPane(paneID)
	}
	if z == nil {
		return
	}
	targetID := paneID
	if targetID == "" {
		targetID = z.ActivePaneID
	}
	if targetID == "" && len(z.PaneIDs) > 0 {
		targetID = z.PaneIDs[0]
	}
	if targetID == "" {
		return
	}
	z.ActivePaneID = targetID
	m.codeWS.DockActiveBottomZoneID = z.ID
	if scopeKey := m.activeDockScopeKey(); scopeKey != "" {
		m.recordDockBottomActiveZone(scopeKey, z.ID)
		m.recordDockActiveSide(scopeKey, "bottom")
	}
	m.codeWS.DockFocusedBottomID = targetID
	m.codeWS.DockBottomVisible[targetID] = true
	m.codeWS.Data.Dock.BottomCollapsed = false
	if m.codeWS.Data.Dock.BottomTileAll {
		m.codeWS.Data.Dock.BottomTileAll = false
		m.saveCodeWorkspaceAsync()
	}

	dispSess := m.workspaceFindSessionByID(targetID)
	if dispSess != nil {
		if _, _, sub := m.cardTabSessions(dispSess); sub != nil {
			dispSess = sub
		}
		if dispSess.isLazyStandby() {
			m.materializeLazySession(dispSess)
		}
		m.codeWS.ActiveTermID = dispSess.ID
		m.term.ActiveSessionID = dispSess.ID
		m.markSessionSeen(dispSess)
		if ap := dispSess.activePane(); ap != nil {
			ap.requestFocus()
		}
	}
	m.dockRev.Bump()
	m.termRev.Bump()
}

func (m *Module) splitDockBottomZone(zoneID string) *embeddedTermSession {
	return m.splitDockBottomZoneWith(zoneID, "", "")
}

// splitDockBottomZoneWith 在指定底部终端区内并排分屏新建终端；target/agentID 为空时使用底部默认预设，
// 非空时可按任意 Windows Shell（PowerShell/CMD/Git Bash）、WSL 发行版或 AI Agent 预设临时分屏启动。
func (m *Module) splitDockBottomZoneWith(zoneID, target, agentID string) *embeddedTermSession {
	m.ensureDockSynced()
	z := m.findDockBottomZone(zoneID)
	if z == nil {
		z = m.activeDockBottomZone()
	}
	slot := "bottom"
	if z != nil && len(z.PaneIDs) < dockBottomMaxSplitLen {
		slot = "bottom:" + z.ID
	}
	var sess *embeddedTermSession
	if strings.TrimSpace(target) == "" && strings.TrimSpace(agentID) == "" {
		sess = m.launchDockPresetTerminal(slot)
	} else {
		sess = m.launchDockTempTerminal(slot, target, agentID)
	}
	if sess != nil {
		m.scheduleCodeWorkspaceSaveDebounced(350 * time.Millisecond)
	}
	return sess
}

func (m *Module) unsplitDockBottomPane(paneID string) {
	m.ensureDockSynced()
	z := m.findDockBottomZoneByPane(paneID)
	if z == nil || len(z.PaneIDs) < 2 {
		return
	}
	m.removePaneFromDockBottomZones(paneID)
	newZone := &dockBottomZone{
		ID:           m.nextDockBottomZoneID(),
		ActivePaneID: paneID,
		PaneIDs:      []string{paneID},
	}
	m.codeWS.DockBottomZones = append(m.codeWS.DockBottomZones, newZone)
	m.selectDockBottomPane(newZone.ID, paneID)
	m.scheduleCodeWorkspaceSaveDebounced(350 * time.Millisecond)
}

func (m *Module) unsplitAllDockBottomZone(zoneID string) {
	m.ensureDockSynced()
	z := m.findDockBottomZone(zoneID)
	if z == nil || len(z.PaneIDs) < 2 {
		return
	}
	focusedID := m.codeWS.DockFocusedBottomID
	rest := append([]string(nil), z.PaneIDs[1:]...)
	z.PaneIDs = z.PaneIDs[:1]
	z.ActivePaneID = z.PaneIDs[0]
	targetZoneID := z.ID
	targetPaneID := z.PaneIDs[0]
	for _, pid := range rest {
		nz := &dockBottomZone{
			ID:           m.nextDockBottomZoneID(),
			ActivePaneID: pid,
			PaneIDs:      []string{pid},
		}
		m.codeWS.DockBottomZones = append(m.codeWS.DockBottomZones, nz)
		if pid == focusedID {
			targetZoneID = nz.ID
			targetPaneID = pid
		}
	}
	m.selectDockBottomPane(targetZoneID, targetPaneID)
	m.scheduleCodeWorkspaceSaveDebounced(350 * time.Millisecond)
}

func (m *Module) mergeDockBottomPaneIntoZone(paneID, targetZoneID string) bool {
	m.ensureDockSynced()
	paneID = strings.TrimSpace(paneID)
	targetZoneID = strings.TrimSpace(targetZoneID)
	if paneID == "" || targetZoneID == "" {
		return false
	}
	dst := m.findDockBottomZone(targetZoneID)
	if dst == nil || len(dst.PaneIDs) >= dockBottomMaxSplitLen {
		return false
	}
	if src := m.findDockBottomZoneByPane(paneID); src != nil && src.ID == dst.ID {
		return false
	}
	if m.workspaceFindSessionByID(paneID) == nil {
		return false
	}
	m.removePaneFromDockBottomZones(paneID)
	// 重新定位目标区（防止切片变动）
	dst = m.findDockBottomZone(targetZoneID)
	if dst == nil || len(dst.PaneIDs) >= dockBottomMaxSplitLen {
		return false
	}
	dst.PaneIDs = append(dst.PaneIDs, paneID)
	dst.ActivePaneID = paneID
	m.selectDockBottomPane(dst.ID, paneID)
	m.scheduleCodeWorkspaceSaveDebounced(350 * time.Millisecond)
	return true
}

func (m *Module) dockBottomMergeTargets(curZoneID string) []*dockBottomZone {
	_, _, zones, _, _ := m.dockBottomScopedView()
	out := make([]*dockBottomZone, 0, len(zones))
	for _, z := range zones {
		if z == nil || z.ID == curZoneID || len(z.PaneIDs) == 0 || len(z.PaneIDs) >= dockBottomMaxSplitLen {
			continue
		}
		out = append(out, z)
	}
	return out
}

func (m *Module) dockBottomZoneSummaryLabel(z *dockBottomZone) string {
	if z == nil || len(z.PaneIDs) == 0 {
		return ""
	}
	title := z.PaneIDs[0]
	if s := m.workspaceFindSessionByID(z.PaneIDs[0]); s != nil {
		_, _, disp := m.cardTabSessions(s)
		if disp == nil {
			disp = s
		}
		meta := resolveBottomSessionDisplay(disp)
		if lbl := meta.primaryZoneLine(disp); lbl != "" {
			title = lbl
		} else {
			title = disp.displayTitle()
		}
	}
	if len(z.PaneIDs) > 1 {
		return fmt.Sprintf("%s (%d)", title, len(z.PaneIDs))
	}
	return title
}

func (m *Module) appendDockBottomMergeMenu(menu *ui.Menu, paneID, curZoneID string) {
	targets := m.dockBottomMergeTargets(curZoneID)
	if len(targets) == 0 {
		return
	}
	menu.Submenu(i18n.T("t_codews_dock_merge_into_menu"), func(sub *ui.Menu) {
		for _, tz := range targets {
			tzID := tz.ID
			sub.Item(m.dockBottomZoneSummaryLabel(tz)).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
				m.mergeDockBottomPaneIntoZone(paneID, tzID)
			}))
		}
	}).Icon(uikit.MenuIconForSVG(uikit.IconLayers))
}

func (m *Module) appendDockBottomSplitMenu(menu *ui.Menu, zoneID string) {
	dk := &m.codeWS.Data.Dock
	defSummary := m.dockPresetSummary(dk.BottomDefault)
	menu.Item(i18n.T("t_codews_dock_split_menu") + " · " + defSummary).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
		m.splitDockBottomZone(zoneID)
	}))
	menu.Submenu(i18n.T("t_codews_dock_split_env_menu"), func(sub *ui.Menu) {
		m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
			m.splitDockBottomZoneWith(zoneID, target, agentID)
		})
		sub.Separator()
		sub.Submenu(i18n.T("t_codews_dock_set_default_menu"), func(defSub *ui.Menu) {
			m.appendDockDefaultPresetMenu(defSub, &dk.BottomDefault)
		}).Icon(uikit.MenuIconForSVG(uikit.IconSliders))
	}).Icon(uikit.MenuIconForSVG(uikit.IconTerminal))
}

// renderMiniSplitEnvBtn 渲染「一键默认分屏 | ▾ 选其他环境/Shell」组合按钮：
// 点左侧立刻按默认预设并排分屏，点右侧 ▾ 可选任意 Windows Shell / WSL 发行版 / AI Agent 预设或修改默认预设。
// 当位于 hover/条件 ui.Show 内部时必须传入外层声明的 openSig，通过 PopoverMenuButtonOptions{Open: openSig} 保活锚点防止移开鼠标时菜单被卸载关闭。
func (m *Module) renderMiniSplitEnvBtn(p uikit.Palette, key string, resolveZoneID func() string, withLabel bool, openSig *ui.Signal[bool]) {
	dk := &m.codeWS.Data.Dock
	h := float32(20)
	innerH := float32(18)
	if !withLabel {
		h = 18
		innerH = 16
	}
	ui.Row().Key("mpb-spgrp-"+key).Style(
		mygostyle.Height(h), mygostyle.Radius(5),
		mygostyle.Background(p.SurfaceSub.Alpha(0.75)), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border.Alpha(0.85)),
		mygostyle.Align(mygostyle.Center), mygostyle.Overflow(mygostyle.Clip), mygostyle.NoShrink(true),
	).Children(func() {
		padMain := mygostyle.Padding(0, 4)
		if withLabel {
			padMain = mygostyle.Padding(0, 5)
		}
		mainBtn := ui.ButtonBase().Key("mpb-"+key).Style(
			mygostyle.Height(innerH), padMain,
			mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(3),
			mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			mygostyle.Hover(mygostyle.Background(p.AccentSoft)),
		).Label(i18n.T("t_codews_dock_split_pane"))
		mainBtn.Children(func() {
			ui.Icon(uikit.IconSplitH).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.TextSecondary), mygostyle.NoShrink(true))
			if withLabel {
				ui.Text(i18n.T("t_codews_dock_split_pane")).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.SingleLine(true))
			}
		})
		mainBtn.OnClick(uikit.Action(func() {
			if zid := resolveZoneID(); zid != "" {
				m.splitDockBottomZone(zid)
			}
		}))

		ui.Box().Style(mygostyle.Width(1), mygostyle.Height(10), mygostyle.Background(p.Divider), mygostyle.NoShrink(true))

		dropBtn := ui.ButtonBase().Key("mpb-"+key+"-env").Style(
			mygostyle.Height(innerH), mygostyle.Padding(0, 3.5),
			mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
			mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			mygostyle.Hover(mygostyle.Background(p.AccentSoft)),
		).Label(i18n.T("t_codews_dock_split_env_aria"))
		dropBtn.Children(func() {
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(8.5, 8.5), mygostyle.TextColor(p.TextMuted))
		})
		buildSplitMenu := func(menu *ui.Menu) {
			zid := resolveZoneID()
			if zid == "" {
				return
			}
			defLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(dk.BottomDefault)})
			menu.Item(defLbl).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
				m.splitDockBottomZone(zid)
			}))
			menu.Separator()
			m.buildTerminalEnvAgentMenu(menu, func(target, agentID string) {
				m.splitDockBottomZoneWith(zid, target, agentID)
			})
			menu.Separator()
			menu.Submenu(i18n.T("t_codews_dock_set_default_menu"), func(sub *ui.Menu) {
				m.appendDockDefaultPresetMenu(sub, &dk.BottomDefault)
			}).Icon(uikit.MenuIconForSVG(uikit.IconSliders))
		}
		if openSig != nil {
			dropBtn.PopoverMenuButton(buildSplitMenu, ui.PopoverMenuButtonOptions{Open: openSig})
		} else {
			dropBtn.Menu(buildSplitMenu)
		}
	})
}

func (m *Module) requestCloseDockBottomZone(zoneID string) {
	m.ensureDockSynced()
	z := m.findDockBottomZone(zoneID)
	if z == nil || len(z.PaneIDs) == 0 {
		return
	}
	if len(z.PaneIDs) == 1 {
		m.requestCloseCardGroupSessions(z.PaneIDs[0])
		return
	}
	hostIDs := append([]string(nil), z.PaneIDs...)
	totalTerms := 0
	runningTerms := 0
	for _, id := range hostIDs {
		_, tabCnt, runCnt := m.cardGroupCloseStats(id)
		totalTerms += tabCnt
		runningTerms += runCnt
	}
	closeZone := func() {
		for _, id := range hostIDs {
			m.closeCardGroupSessions(id)
		}
		m.syncCardTabGroups()
		m.ensureDockSynced()
	}
	if runningTerms == 0 {
		closeZone()
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_codews_dock_close_zone"),
		Message: i18n.Tf("t_codews_dock_close_bottom_confirm_msg", i18n.Args{
			"total":   totalTerms,
			"running": runningTerms,
		}),
		ConfirmLabel: i18n.T("t_codews_dock_close_zone"),
		Danger:       true,
		OnConfirm:    closeZone,
	})
}

func (m *Module) selectDockTopSession(sessionID string) {
	if sessionID == "" {
		return
	}
	hostID := m.findCardHostForSession(sessionID)
	for _, st := range m.codeWS.DockTopStacks {
		if st == nil {
			continue
		}
		for _, id := range st.Order {
			if id == hostID {
				st.ActiveID = hostID
				m.codeWS.DockFocusedStackID = st.ID
				scopeKey := m.activeDockScopeKey()
				m.recordDockTopActive(st.ID, scopeKey, hostID)
				m.recordDockActiveSide(scopeKey, "top")
				m.codeWS.DockFocusedBottomID = ""
				actID := hostID
				var activeSess *embeddedTermSession
				if hs := m.workspaceFindSessionByID(hostID); hs != nil {
					activeSess = hs
					if _, _, activeSub := m.cardTabSessions(hs); activeSub != nil {
						actID = activeSub.ID
						activeSess = activeSub
					}
				}
				m.codeWS.ActiveTermID = actID
				m.term.ActiveSessionID = actID
				if activeSess != nil {
					if activeSess.isLazyStandby() {
						m.materializeLazySession(activeSess)
					}
					m.markSessionSeen(activeSess)
					if ap := activeSess.activePane(); ap != nil {
						ap.requestFocus()
					}
				}
				m.trackFeature(telemetry.CategorySwitch, "workspace.stack.select_layer", "workspace", map[string]string{"layout": "dock"})
				m.dockRev.Bump()
				m.termRev.Bump()
				return
			}
		}
	}
}

func (m *Module) promoteDockTopSession(sessionID string) {
	m.selectDockTopSession(sessionID)
}

func (m *Module) cycleWorkspaceStackLayer(delta int) {
	if delta == 0 {
		return
	}
	switch m.codeWS.Data.LayoutMode {
	case codews.LayoutDock:
		if m.codeWS.Data.Dock.TopMode != "stack" {
			return
		}
		st := m.ensureDefaultDockTopStack()
		_, list := m.dockStackScopedSessions(st)
		n := len(list)
		if n < 2 {
			return
		}
		scopeKey := m.activeDockScopeKey()
		curActiveID := m.dockTopStackActiveID(st, list, scopeKey)
		cur := n - 1
		for i, s := range list {
			if s.ID == curActiveID {
				cur = i
				break
			}
		}
		next := (cur + delta%n + n) % n
		m.selectDockTopSession(list[next].ID)
	case codews.LayoutCanvas:
		cv := &m.codeWS.Data.Canvas
		buckets := map[string][]int{}
		bucketMaxZ := map[string]int{}
		var bucketKeys []string
		for i, w := range cv.Windows {
			if w.Kind != "term" || w.StackGroup == "" {
				continue
			}
			k := w.FolderID + "::" + w.StackGroup
			if _, ok := buckets[k]; !ok {
				bucketKeys = append(bucketKeys, k)
			}
			buckets[k] = append(buckets[k], i)
			if w.Z > bucketMaxZ[k] {
				bucketMaxZ[k] = w.Z
			}
		}
		targetKey := ""
		if m.codeWS.CanvasFocusedStack != "" && len(buckets[m.codeWS.CanvasFocusedStack]) >= 2 {
			targetKey = m.codeWS.CanvasFocusedStack
		}
		if targetKey == "" && m.codeWS.CanvasFocusedWinID != "" {
			for _, w := range cv.Windows {
				if w.ID == m.codeWS.CanvasFocusedWinID && w.Kind == "term" && w.StackGroup != "" {
					k := w.FolderID + "::" + w.StackGroup
					if len(buckets[k]) >= 2 {
						targetKey = k
					}
					break
				}
			}
		}
		if targetKey == "" {
			bestZ := -1
			for _, k := range bucketKeys {
				if len(buckets[k]) >= 2 && bucketMaxZ[k] >= bestZ {
					bestZ = bucketMaxZ[k]
					targetKey = k
				}
			}
		}
		group := buckets[targetKey]
		if len(group) < 2 {
			return
		}
		cur := 0
		bestZ := -1
		for pos, idx := range group {
			if cv.Windows[idx].Z >= bestZ {
				bestZ = cv.Windows[idx].Z
				cur = pos
			}
		}
		next := (cur + delta%len(group) + len(group)) % len(group)
		m.promoteCanvasStackCard(cv.Windows[group[next]].ID)
	}
}

func (m *Module) launchDockPresetTerminal(slot string) *embeddedTermSession {
	m.ensureDockSynced()
	dk := &m.codeWS.Data.Dock
	isTop := slot == "top" || strings.HasPrefix(slot, "top:")
	preset := dk.BottomDefault
	if isTop {
		preset = dk.TopDefault
		dk.TopMode = "stack"
		dk.BottomMaximized = false
	}
	agentID := strings.TrimSpace(preset.AgentID)
	if agentID == "" {
		agentID = "shell"
	}
	target := strings.TrimSpace(preset.Target)
	if target == "" {
		target = "win"
	}
	m.trackFeature(telemetry.CategoryLaunch, "workspace.dock.launch_preset", "workspace", map[string]string{
		"slot":  slot,
		"agent": agentID,
	})
	return m.launchWorkspaceTerminalWithSlot(agentID, "", "", target, false, slot)
}

func (m *Module) launchDockTempTerminal(slot, target, agentID string) *embeddedTermSession {
	m.ensureDockSynced()
	if slot == "top" || strings.HasPrefix(slot, "top:") {
		m.codeWS.Data.Dock.TopMode = "stack"
		m.codeWS.Data.Dock.BottomMaximized = false
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = "shell"
	}
	m.trackFeature(telemetry.CategoryLaunch, "workspace.dock.launch_preset", "workspace", map[string]string{
		"slot":  slot,
		"agent": agentID,
		"temp":  "1",
	})
	return m.launchWorkspaceTerminalWithSlot(agentID, "", "", target, false, slot)
}

func (m *Module) dockPresetSummary(preset codews.TerminalLaunchPreset) string {
	envLabel := "Win"
	lowTarget := strings.ToLower(strings.TrimSpace(preset.Target))
	if lowTarget == "wsl" || strings.HasPrefix(lowTarget, "wsl:") {
		distro := ""
		if strings.HasPrefix(lowTarget, "wsl:") {
			distro = strings.TrimSpace(preset.Target[4:])
		}
		if distro == "" {
			if wslProfs := m.workspaceAvailableWSLProfiles(); len(wslProfs) > 0 {
				distro = wslProfs[0].Distro
			}
		}
		if distro != "" {
			envLabel = "WSL " + distro
		} else {
			envLabel = "WSL"
		}
	}

	toolLabel := i18n.T("t_codews_dock_tool_shell")
	if preset.AgentID != "" && preset.AgentID != "shell" {
		if ap := termkit.FindAgentPreset(preset.AgentID); ap.ShortLabel != "" {
			toolLabel = ap.ShortLabel
		} else {
			toolLabel = preset.AgentID
		}
	}
	return envLabel + " · " + toolLabel
}

func (m *Module) dockPresetOSFamily(preset codews.TerminalLaunchPreset) string {
	lowTarget := strings.ToLower(strings.TrimSpace(preset.Target))
	if lowTarget == "wsl" || strings.HasPrefix(lowTarget, "wsl:") {
		distro := ""
		if strings.HasPrefix(lowTarget, "wsl:") {
			distro = strings.TrimSpace(preset.Target[4:])
		}
		wslProfs := m.workspaceAvailableWSLProfiles()
		for _, wp := range wslProfs {
			if distro == "" || strings.EqualFold(wp.Distro, distro) {
				return firstNonEmpty(wp.OSFamily, uikit.ResolveOSFamilyFromName(wp.Distro))
			}
		}
		if distro != "" {
			return uikit.ResolveOSFamilyFromName(distro)
		}
		return "linux"
	}
	return "windows11"
}

func (m *Module) appendDockDefaultPresetMenu(menu *ui.Menu, preset *codews.TerminalLaunchPreset) {
	wslProfs := m.workspaceAvailableWSLProfiles()
	curTarget := strings.ToLower(strings.TrimSpace(preset.Target))
	curAgent := strings.ToLower(strings.TrimSpace(preset.AgentID))
	isWinSel := curTarget == "" || curTarget == "win"
	menu.Item(i18n.T("t_codews_dock_env_win")).Icon(uikit.MenuIconForOS("windows11")).Checked(isWinSel).OnClick(uikit.Action(func() {
		preset.Target = "win"
		m.saveCodeWorkspaceAsync()
	}))
	for _, wp := range wslProfs {
		wpCopy := wp
		tVal := "wsl:" + wpCopy.Distro
		isSel := curTarget == strings.ToLower(tVal) || (curTarget == "wsl" && wpCopy.Distro == wslProfs[0].Distro)
		wFam := firstNonEmpty(wpCopy.OSFamily, uikit.ResolveOSFamilyFromName(wpCopy.Distro))
		menu.Item("WSL · " + wpCopy.Distro).Icon(uikit.MenuIconForOS(wFam)).Checked(isSel).OnClick(uikit.Action(func() {
			preset.Target = tVal
			m.saveCodeWorkspaceAsync()
		}))
	}
	menu.Separator()
	menu.Item(i18n.T("t_codews_dock_tool_shell")).Icon(uikit.MenuIconForTool("shell")).Checked(curAgent == "" || curAgent == "shell").OnClick(uikit.Action(func() {
		preset.AgentID = "shell"
		m.saveCodeWorkspaceAsync()
	}))
	for _, ap := range termkit.BuiltinAgentPresets() {
		if strings.EqualFold(ap.ID, "shell") {
			continue
		}
		apCopy := ap
		ico := uikit.MenuIconForAgent(firstNonEmpty(apCopy.BrandIconID, apCopy.ID))
		menu.Item(apCopy.ShortLabel).Icon(ico).Checked(curAgent == strings.ToLower(apCopy.ID)).OnClick(uikit.Action(func() {
			preset.AgentID = apCopy.ID
			m.saveCodeWorkspaceAsync()
		}))
	}
}

// renderDockSplitLaunchButton 将「默认预设 + 一键启动 + 临时选环境/Agent」收口为单个「+ 启动 | ▾」组合按钮，大幅节省横向与纵向空间。
func (m *Module) renderDockSplitLaunchButton(p uikit.Palette, key, slot string, preset *codews.TerminalLaunchPreset, extraMenu func(menu *ui.Menu)) {
	m.renderDockSplitLaunchButtonSized(p, key, slot, preset, false, extraMenu)
}

func (m *Module) renderDockSplitLaunchButtonSized(p uikit.Palette, key, slot string, preset *codews.TerminalLaunchPreset, compact bool, extraMenu func(menu *ui.Menu)) {
	launchLbl := i18n.T("t_codews_dock_launch_short")
	osFam := m.dockPresetOSFamily(*preset)

	ui.Row().Key(key+"-grp").Style(mygostyle.Height(24), mygostyle.Radius(6), mygostyle.Background(p.Accent), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Accent), mygostyle.Align(mygostyle.Center), mygostyle.Overflow(mygostyle.Clip), mygostyle.NoShrink(true)).Children(func() {
		mainPad := mygostyle.Padding(0, 7, 0, 8)
		if compact {
			mainPad = mygostyle.Padding(0, 5, 0, 6)
		}
		mainBtn := ui.ButtonBase().Key(key+"-go").Style(
			mygostyle.Height(22), mygostyle.Align(mygostyle.Center), mygostyle.Gap(4),
			mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			mainPad,
			mygostyle.Hover(mygostyle.Background(p.AccentText.Alpha(0.14))),
		).Label(launchLbl)
		mainBtn.Children(func() {
			ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.AccentText), mygostyle.NoShrink(true))

			txtAttrs := []mygostyle.Attr{
				mygostyle.FontSize(p.FS(11)),
				mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
				mygostyle.TextColor(p.AccentText),
				mygostyle.SingleLine(true),
			}
			if compact {
				txtAttrs = append(txtAttrs, mygostyle.MaxWidth(44))
			}
			ui.Text(launchLbl).Style(txtAttrs...)
		})
		mainBtn.OnClick(uikit.Action(func() {
			m.launchDockPresetTerminal(slot)
		}))

		ui.Box().Style(mygostyle.Width(1), mygostyle.Height(13), mygostyle.Background(p.AccentText.Alpha(0.28)), mygostyle.NoShrink(true))

		dropBtn := ui.ButtonBase().Key(key+"-menu").Style(
			mygostyle.Height(22), mygostyle.Padding(0, 5), mygostyle.Align(mygostyle.Center),
			mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			mygostyle.Hover(mygostyle.Background(p.AccentText.Alpha(0.16))),
		).Label(i18n.T("t_codews_dock_launch_menu_aria"))
		dropBtn.Children(func() {
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.AccentText))
		})
		dropBtn.Menu(func(menu *ui.Menu) {
			defLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(*preset)})
			menu.Item(defLbl).Icon(uikit.MenuIconForOS(osFam)).OnClick(uikit.Action(func() {
				m.launchDockPresetTerminal(slot)
			}))
			if extraMenu != nil {
				extraMenu(menu)
			}
			menu.Separator()
			m.buildTerminalEnvAgentMenu(menu, func(target, agentID string) {
				m.launchDockTempTerminal(slot, target, agentID)
			})
			menu.Separator()
			menu.Submenu(i18n.T("t_codews_dock_set_default_menu"), func(sub *ui.Menu) {
				m.appendDockDefaultPresetMenu(sub, preset)
			}).Icon(uikit.MenuIconForSVG(uikit.IconSliders))
		})
	})
}

func (m *Module) dockScopeByProject() bool {
	return m.codeWS.Data.Dock.BottomScopeProject && m.activeCodeFolder() != nil
}

func (m *Module) recordDockTopActive(stackID, folderID, hostID string) {
	if stackID == "" || folderID == "" || hostID == "" {
		return
	}
	if m.codeWS.DockTopActiveByFolder == nil {
		m.codeWS.DockTopActiveByFolder = map[string]string{}
	}
	m.codeWS.DockTopActiveByFolder[stackID+"::"+folderID] = hostID
}

func (m *Module) recordDockBottomActiveZone(folderID, zoneID string) {
	if folderID == "" || zoneID == "" {
		return
	}
	if m.codeWS.DockBottomActiveZoneByFolder == nil {
		m.codeWS.DockBottomActiveZoneByFolder = map[string]string{}
	}
	m.codeWS.DockBottomActiveZoneByFolder[folderID] = zoneID
}

func (m *Module) recordDockActiveSide(folderID, side string) {
	if folderID == "" || (side != "top" && side != "bottom") {
		return
	}
	if m.codeWS.DockActiveSideByFolder == nil {
		m.codeWS.DockActiveSideByFolder = map[string]string{}
	}
	m.codeWS.DockActiveSideByFolder[folderID] = side
}

// dockVisibleActiveSession 严格依据宽屏终端坞当前屏幕上实际可见的前台卡片/可见底部窗格及其激活子标签，
// 解析真实活跃输入/粘贴目标：
// 1. 绝不将隐藏后台叠层或未选中子标签纳入可见集合（修复关闭前台卡片后误粘贴给隐藏叠层）；
// 2. 当顶部处于源码模式且底部折叠时，屏幕上无任何可见终端，严格返回 nil（绝不向隐藏终端粘贴）。
func (m *Module) dockVisibleActiveSession() *embeddedTermSession {
	m.ensureDockSynced()
	dk := m.codeWS.Data.Dock
	topVisible := dk.TopMode == "stack" && !dk.BottomMaximized
	btmVisible := !dk.BottomCollapsed
	if !topVisible && !btmVisible {
		return nil
	}

	scope := m.activeDockScope()
	_, visTop, _ := m.dockTopScopedView()
	_, visBtm, visZones, activeZone, _ := m.dockBottomScopedView()
	folderID := scope.MemoryKey

	activeSubOf := func(hs *embeddedTermSession) *embeddedTermSession {
		if hs == nil {
			return nil
		}
		if _, _, sub := m.cardTabSessions(hs); sub != nil {
			return sub
		}
		return hs
	}

	// 仅收集当前视口真正处于前台的宿主卡片/窗格的激活子标签（不含隐藏后台叠层与非激活子标签）
	visibleByID := make(map[string]*embeddedTermSession, len(m.codeWS.DockTopStacks)+len(visBtm))
	if topVisible && len(visTop) > 0 {
		for _, st := range m.codeWS.DockTopStacks {
			if st == nil {
				continue
			}
			_, stList := m.dockStackScopedSessions(st)
			if len(stList) == 0 {
				continue
			}
			frontHostID := m.dockTopStackActiveID(st, stList, folderID)
			if sub := activeSubOf(m.workspaceFindSessionByID(frontHostID)); sub != nil {
				visibleByID[sub.ID] = sub
			}
		}
	}
	var displayBtmPanes []*embeddedTermSession
	if btmVisible && len(visBtm) > 0 {
		displayBtmPanes = m.dockBottomDisplayPanes(visBtm, visZones, activeZone)
		for _, hs := range displayBtmPanes {
			if sub := activeSubOf(hs); sub != nil {
				visibleByID[sub.ID] = sub
			}
		}
	}

	// 1. 当前活跃 ID 已在屏幕真实可见前台集合内 -> 直接命中
	if s := visibleByID[m.codeWS.ActiveTermID]; s != nil {
		m.term.ActiveSessionID = s.ID
		return s
	}
	if s := visibleByID[m.term.ActiveSessionID]; s != nil {
		m.codeWS.ActiveTermID = s.ID
		return s
	}

	// 2. 前台切换（如关闭旧前台卡片或切换项目返回）：按当前记忆侧解析屏幕实际渲染的前台激活子标签
	resolveTopCandidate := func() *embeddedTermSession {
		if !topVisible || len(visTop) == 0 {
			return nil
		}
		if st := m.ensureDefaultDockTopStack(); st != nil {
			if _, stList := m.dockStackScopedSessions(st); len(stList) > 0 {
				hostID := m.dockTopStackActiveID(st, stList, folderID)
				if sub := activeSubOf(m.workspaceFindSessionByID(hostID)); sub != nil {
					return sub
				}
			}
		}
		for _, st := range m.codeWS.DockTopStacks {
			if st == nil {
				continue
			}
			if _, stList := m.dockStackScopedSessions(st); len(stList) > 0 {
				hostID := m.dockTopStackActiveID(st, stList, folderID)
				if sub := activeSubOf(m.workspaceFindSessionByID(hostID)); sub != nil {
					return sub
				}
			}
		}
		return activeSubOf(visTop[len(visTop)-1])
	}
	resolveBtmCandidate := func() *embeddedTermSession {
		if !btmVisible || len(displayBtmPanes) == 0 {
			return nil
		}
		if activeZone != nil && activeZone.ActivePaneID != "" {
			for _, hs := range displayBtmPanes {
				if hs != nil && hs.ID == activeZone.ActivePaneID {
					if sub := activeSubOf(hs); sub != nil {
						return sub
					}
				}
			}
		}
		return activeSubOf(displayBtmPanes[0])
	}

	preferSide := ""
	if folderID != "" && m.codeWS.DockActiveSideByFolder != nil {
		preferSide = m.codeWS.DockActiveSideByFolder[folderID]
	}
	if preferSide == "" {
		if m.codeWS.DockFocusedBottomID != "" || !topVisible {
			preferSide = "bottom"
		} else {
			preferSide = "top"
		}
	}

	var chosen *embeddedTermSession
	if preferSide == "bottom" {
		chosen = resolveBtmCandidate()
		if chosen == nil {
			chosen = resolveTopCandidate()
		}
	} else {
		chosen = resolveTopCandidate()
		if chosen == nil {
			chosen = resolveBtmCandidate()
		}
	}
	if chosen != nil {
		m.codeWS.ActiveTermID = chosen.ID
		m.term.ActiveSessionID = chosen.ID
		return chosen
	}
	return nil
}

// syncDockActiveTargetForCurrentFolder 在切换项目文件夹时立即同步 Dock 活跃输入目标。
func (m *Module) syncDockActiveTargetForCurrentFolder() {
	if m.IsTerminalOnlyLayout() {
		id := ""
		if sess := m.workspaceActiveTerminalSession(); sess != nil {
			id = sess.ID
		}
		m.codeWS.ActiveTermID, m.term.ActiveSessionID = id, id
		return
	}
	if m.codeWS.Data.LayoutMode != codews.LayoutDock {
		return
	}
	if chosen := m.dockVisibleActiveSession(); chosen != nil {
		m.codeWS.ActiveTermID = chosen.ID
		m.term.ActiveSessionID = chosen.ID
	} else if m.dockScopeByProject() {
		m.codeWS.ActiveTermID = ""
		m.term.ActiveSessionID = ""
		m.codeWS.DockFocusedBottomID = ""
	}
}

func (m *Module) dockTopStackActiveID(st *dockTopStack, list []*embeddedTermSession, folderID string) string {
	if len(list) == 0 {
		return ""
	}
	if m.dockScopeByProject() && folderID != "" && st != nil && m.codeWS.DockTopActiveByFolder != nil {
		if savedID := m.codeWS.DockTopActiveByFolder[st.ID+"::"+folderID]; savedID != "" {
			for _, s := range list {
				if s.ID == savedID {
					return savedID
				}
			}
		}
	}
	if st != nil && st.ActiveID != "" {
		for _, s := range list {
			if s.ID == st.ActiveID {
				return st.ActiveID
			}
		}
	}
	return list[len(list)-1].ID
}

func (m *Module) dockStackScopedSessions(st *dockTopStack) (allInStack []*embeddedTermSession, visible []*embeddedTermSession) {
	allInStack = m.dockStackSessions(st)
	scope := m.activeDockScope()
	if !scope.Active {
		return allInStack, allInStack
	}
	idx := m.ensureFolderIndex()
	visible = make([]*embeddedTermSession, 0, len(allInStack))
	for _, s := range allInStack {
		if m.sessionMatchesDockScope(idx, s, scope) {
			visible = append(visible, s)
		}
	}
	return allInStack, visible
}

func (m *Module) dockTopScopedView() (allWSTop []*embeddedTermSession, visibleTop []*embeddedTermSession, activeFolder *codews.WorkspaceFolder) {
	allWSTop = m.dockTopSessions()
	scope := m.activeDockScope()
	activeFolder = scope.Folder
	if !scope.Active {
		return allWSTop, allWSTop, activeFolder
	}
	idx := m.ensureFolderIndex()
	visibleTop = make([]*embeddedTermSession, 0, len(allWSTop))
	for _, s := range allWSTop {
		if m.sessionMatchesDockScope(idx, s, scope) {
			visibleTop = append(visibleTop, s)
		}
	}
	return allWSTop, visibleTop, activeFolder
}

func (m *Module) dockStackSessions(st *dockTopStack) []*embeddedTermSession {
	if st == nil {
		return nil
	}
	out := make([]*embeddedTermSession, 0, len(st.Order))
	for _, id := range st.Order {
		if s := m.workspaceFindSessionByID(id); s != nil && m.sessionBelongsToActiveWorkspace(s) && m.codeWS.DockPlacement[id] == "top" {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) dockTopSessions() []*embeddedTermSession {
	var out []*embeddedTermSession
	for _, st := range m.codeWS.DockTopStacks {
		out = append(out, m.dockStackSessions(st)...)
	}
	return out
}

func (m *Module) dockBottomSessions() []*embeddedTermSession {
	out := make([]*embeddedTermSession, 0, len(m.term.Sessions))
	for _, s := range m.term.Sessions {
		if s != nil && m.sessionBelongsToActiveWorkspace(s) && m.codeWS.DockPlacement[s.ID] == "bottom" && !m.isCardSecondaryTab(s.ID) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) dockBottomScopedView() (allWSBottom []*embeddedTermSession, visibleBottom []*embeddedTermSession, visibleZones []*dockBottomZone, activeZone *dockBottomZone, activeFolder *codews.WorkspaceFolder) {
	allWSBottom = m.dockBottomSessions()
	scope := m.activeDockScope()
	activeFolder = scope.Folder
	if !scope.Active {
		visibleBottom = allWSBottom
		visibleZones = m.codeWS.DockBottomZones
		activeZone = m.activeDockBottomZone()
		return
	}

	idx := m.ensureFolderIndex()
	matchedSet := make(map[string]bool, len(allWSBottom))
	visibleBottom = make([]*embeddedTermSession, 0, len(allWSBottom))
	for _, s := range allWSBottom {
		if m.sessionMatchesDockScope(idx, s, scope) {
			matchedSet[s.ID] = true
			visibleBottom = append(visibleBottom, s)
		}
	}

	visibleZones = make([]*dockBottomZone, 0, len(m.codeWS.DockBottomZones))
	curActiveID := m.codeWS.DockActiveBottomZoneID
	if m.codeWS.DockBottomActiveZoneByFolder != nil {
		if savedZoneID := m.codeWS.DockBottomActiveZoneByFolder[scope.MemoryKey]; savedZoneID != "" {
			curActiveID = savedZoneID
		}
	}
	for _, z := range m.codeWS.DockBottomZones {
		if z == nil || len(z.PaneIDs) == 0 {
			continue
		}
		panes := make([]string, 0, len(z.PaneIDs))
		activePane := ""
		for _, pid := range z.PaneIDs {
			if matchedSet[pid] {
				panes = append(panes, pid)
				if pid == z.ActivePaneID {
					activePane = pid
				}
			}
		}
		if len(panes) == 0 {
			continue
		}
		if activePane == "" {
			activePane = panes[0]
		}
		fz := &dockBottomZone{
			ID:           z.ID,
			ActivePaneID: activePane,
			PaneIDs:      panes,
		}
		visibleZones = append(visibleZones, fz)
		if z.ID == curActiveID {
			activeZone = fz
		}
	}
	if activeZone == nil && len(visibleZones) > 0 {
		activeZone = visibleZones[0]
		m.codeWS.DockActiveBottomZoneID = activeZone.ID
		m.codeWS.DockFocusedBottomID = activeZone.ActivePaneID
	}
	return
}

func (m *Module) requestCloseDockBottom() {
	_, bottomList, _, _, _ := m.dockBottomScopedView()
	if len(bottomList) == 0 {
		m.codeWS.Data.Dock.BottomCollapsed = true
		m.codeWS.Data.Dock.BottomMaximized = false
		m.saveCodeWorkspaceAsync()
		return
	}
	totalTerms := 0
	runningTerms := 0
	hostIDs := make([]string, 0, len(bottomList))
	for _, s := range bottomList {
		if s == nil {
			continue
		}
		hostIDs = append(hostIDs, s.ID)
		_, tabCnt, runCnt := m.cardGroupCloseStats(s.ID)
		totalTerms += tabCnt
		runningTerms += runCnt
	}
	closeAll := func() {
		for _, id := range hostIDs {
			m.closeCardGroupSessions(id)
		}
		m.syncCardTabGroups()
		m.codeWS.Data.Dock.BottomCollapsed = true
		m.codeWS.Data.Dock.BottomMaximized = false
		m.saveCodeWorkspaceAsync()
	}
	if runningTerms == 0 {
		closeAll()
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_codews_dock_close_bottom_confirm_title"),
		Message: i18n.Tf("t_codews_dock_close_bottom_confirm_msg", i18n.Args{
			"total":   totalTerms,
			"running": runningTerms,
		}),
		ConfirmLabel: i18n.T("t_codews_dock_close_bottom_confirm_btn"),
		Danger:       true,
		OnConfirm:    closeAll,
	})
}

// dockTopExitedCount 统计当前工作区（或当前隔离作用域）顶部终端坞中已退出且非懒启动待机的终端数量。
func (m *Module) dockTopExitedCount(allInWorkspace bool) int {
	allWSTop, visTop, _ := m.dockTopScopedView()
	hosts := allWSTop
	if !allInWorkspace && m.dockScopeByProject() {
		hosts = visTop
	}
	cnt := 0
	seen := make(map[string]bool, len(hosts)*2)
	for _, h := range hosts {
		if h == nil {
			continue
		}
		tabs, _, _ := m.cardTabSessions(h)
		for _, s := range tabs {
			if s == nil || seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			if !s.hasRunningPane() && !s.isLazyStandby() {
				cnt++
			}
		}
	}
	return cnt
}

// CloseExitedDockTopTerminals 批量关闭当前工作区（或当前目录）顶部终端坞中已退出的终端会话（绝不误关运行中子标签与其他工作区）。
func (m *Module) CloseExitedDockTopTerminals(allInWorkspace bool) int {
	allWSTop, visTop, _ := m.dockTopScopedView()
	hosts := allWSTop
	if !allInWorkspace && m.dockScopeByProject() {
		hosts = visTop
	}
	var ids []string
	seen := make(map[string]bool, len(hosts)*2)
	for _, h := range hosts {
		if h == nil {
			continue
		}
		tabs, _, _ := m.cardTabSessions(h)
		for _, s := range tabs {
			if s == nil || seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			if !s.hasRunningPane() && !s.isLazyStandby() {
				ids = append(ids, s.ID)
			}
		}
	}
	for _, id := range ids {
		m.closeTerminalSession(id)
	}
	if len(ids) > 0 {
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.syncDockActiveTargetForCurrentFolder()
		m.saveCodeWorkspaceAsync()
		m.toast(i18n.T("t_codews_dock_close_top_exited"), i18n.Tf("t_codews_mt_closed_count_toast", i18n.Args{"count": len(ids)}), "info")
	}
	return len(ids)
}

// RequestCloseDockTop 一键关闭当前目录或当前工作区内的全部顶部终端坞终端（存在运行中进程时弹出安全确认，绝不触碰后台其他工作区）。
func (m *Module) RequestCloseDockTop(allInWorkspace bool) {
	m.ensureDockSynced()
	allWSTop, visTop, _ := m.dockTopScopedView()
	scope := m.activeDockScope()
	hosts := allWSTop
	scopeName := m.activeWorkspaceDisplayName()
	titleKey := "t_codews_dock_close_top_ws"
	if !allInWorkspace && scope.Active {
		hosts = visTop
		scopeName = scope.DisplayName
		titleKey = "t_codews_dock_close_top_scope"
	}
	if len(hosts) == 0 {
		return
	}
	totalTerms := 0
	runningTerms := 0
	hostIDs := make([]string, 0, len(hosts))
	for _, s := range hosts {
		if s == nil {
			continue
		}
		hostIDs = append(hostIDs, s.ID)
		_, tabCnt, runCnt := m.cardGroupCloseStats(s.ID)
		totalTerms += tabCnt
		runningTerms += runCnt
	}
	if totalTerms == 0 {
		return
	}
	closeAll := func() {
		for _, id := range hostIDs {
			m.closeCardGroupSessions(id)
		}
		m.syncCardTabGroups()
		m.ensureDockSynced()
		m.syncDockActiveTargetForCurrentFolder()
		m.saveCodeWorkspaceAsync()
		m.toast(i18n.T(titleKey), i18n.Tf("t_codews_mt_closed_count_toast", i18n.Args{"count": totalTerms}), "info")
		m.trackFeature(telemetry.CategoryClick, "workspace.dock.close_top_all", "workspace", map[string]string{
			"all_workspace": fmt.Sprintf("%t", allInWorkspace),
			"count":         fmt.Sprintf("%d", totalTerms),
		})
	}
	if runningTerms == 0 {
		closeAll()
		return
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T(titleKey),
		Message: i18n.Tf("t_codews_dock_close_top_confirm_msg", i18n.Args{
			"name":    scopeName,
			"total":   totalTerms,
			"running": runningTerms,
		}),
		ConfirmLabel: i18n.T(titleKey),
		Danger:       true,
		OnConfirm:    closeAll,
	})
}

func (m *Module) appendDockTopCloseMenuItems(menu *ui.Menu) {
	allWSTop, visTop, _ := m.dockTopScopedView()
	if len(allWSTop) == 0 {
		return
	}
	scope := m.activeDockScope()
	exitedWS := m.dockTopExitedCount(true)
	if scope.Active && len(visTop) > 0 {
		lbl := i18n.Tf("t_codews_dock_close_top_scope_count", i18n.Args{
			"name":  scope.DisplayName,
			"count": len(visTop),
		})
		menu.Item(lbl).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
			m.RequestCloseDockTop(false)
		}))
	}
	if exitedWS > 0 {
		menu.Item(i18n.Tf("t_codews_dock_close_top_exited_count", i18n.Args{"count": exitedWS})).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(uikit.Action(func() {
			m.CloseExitedDockTopTerminals(true)
		}))
	}
	wsLbl := i18n.Tf("t_codews_dock_close_top_ws_count", i18n.Args{"count": len(allWSTop)})
	menu.Item(wsLbl).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
		m.RequestCloseDockTop(true)
	}))
}

type dockSplitModeKey struct {
	collapsed bool
	maximized bool
}

func (m *Module) renderWorkspaceDockLayout(p uikit.Palette) {
	m.ensureDockSynced()
	dk := &m.codeWS.Data.Dock

	ui.DynamicOn(func() dockSplitModeKey {
		m.dockRev.Track()
		m.ensureDockSynced()
		if dk.BottomCollapsed {
			dk.BottomMaximized = false
		}
		return dockSplitModeKey{
			collapsed: dk.BottomCollapsed,
			maximized: dk.BottomMaximized,
		}
	}, func(mode dockSplitModeKey) {
		if mode.collapsed {
			m.renderDockTopArea(p)
			return
		}
		if mode.maximized {
			m.renderDockBottomArea(p)
			return
		}

		ui.SplitVerticalPercent(
			uikit.BindFloat32(&dk.TopSplitPercent, func(float32) {
				m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
			}),
			func() { m.renderDockTopArea(p) },
			func() { m.renderDockBottomArea(p) },
		).Limits(ui.SplitLimits{FirstMin: 160, SecondMin: 96}).Reset(54).
			Key("cws-dock-vsplit").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
	})
}

// renderDockMergedTopBarLeft 在主工作台统一顶栏左侧渲染简洁的「代码 | 终端 (N)」切换，
// 仅在终端视图激活时展示「当前项目 / 全部项目」作用域开关，写代码/看文件时保持顶栏极简零干扰。
func (m *Module) renderDockMergedTopBarLeft(p uikit.Palette, compact bool) {
	m.ensureDockSynced()
	dk := &m.codeWS.Data.Dock
	_, visibleTop, activeFolder := m.dockTopScopedView()

	topAlertCount := 0
	for _, s := range visibleTop {
		if m.cardHasExplicitAlert(s) {
			topAlertCount++
		}
	}

	isCode := dk.TopMode == "code" && !dk.BottomMaximized
	isStack := dk.TopMode != "code" && !dk.BottomMaximized
	codeLbl := i18n.T("t_codews_dock_top_code_short")
	stackLbl := i18n.Tf("t_codews_dock_top_count_fmt", i18n.Args{"count": len(visibleTop)})

	segPad := mygostyle.Padding(0, 8)
	segGap := mygostyle.Gap(4)
	if compact {
		segPad = mygostyle.Padding(0, 5)
		segGap = mygostyle.Gap(3)
	}
	ui.Row().Key("dock-top-mode-seg").Style(
		mygostyle.Height(26), mygostyle.Padding(2), mygostyle.Gap(2), mygostyle.Radius(7),
		mygostyle.Background(p.SurfaceSub), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border),
		mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true),
	).Children(func() {
		codeBg, codeFg := mygostyle.Transparent, p.TextSecondary
		if isCode {
			codeBg, codeFg = p.Card, p.Accent
		}
		codeBtn := ui.ButtonBase().Key("dock-top-mode-code").Style(
			mygostyle.Height(20), segPad, mygostyle.Radius(5),
			mygostyle.Align(mygostyle.Center), segGap, mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			mygostyle.Background(codeBg), mygostyle.Hover(mygostyle.Background(p.CardHover)), uikit.ControlMotion,
		).Label(codeLbl)
		codeBtn.Children(func() {
			if !compact {
				ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(codeFg), mygostyle.NoShrink(true))
			}
			codeTxtAttrs := []mygostyle.Attr{
				mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
				mygostyle.TextColor(codeFg), mygostyle.SingleLine(true),
			}
			if compact {
				codeTxtAttrs = append(codeTxtAttrs, mygostyle.MaxWidth(44))
			}
			ui.Text(codeLbl).Style(codeTxtAttrs...)
		})
		codeBtn.OnClick(m.dockRev.Action(func() {
			dk.TopMode = "code"
			dk.BottomMaximized = false
			m.saveCodeWorkspaceAsync()
		}))

		stBg, stFg := mygostyle.Transparent, p.TextSecondary
		if isStack {
			stBg, stFg = p.Card, p.Accent
		} else if topAlertCount > 0 {
			stFg = p.Warning
		}
		stackBtn := ui.ButtonBase().Key("dock-top-mode-stack").Style(
			mygostyle.Height(20), segPad, mygostyle.Radius(5),
			mygostyle.Align(mygostyle.Center), segGap, mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
			mygostyle.Background(stBg), mygostyle.Hover(mygostyle.Background(p.CardHover)), uikit.ControlMotion,
		).Label(stackLbl)
		stackBtn.Children(func() {
			if topAlertCount > 0 && isCode {
				ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
			} else if !compact {
				ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(stFg), mygostyle.NoShrink(true))
			}
			stTxtAttrs := []mygostyle.Attr{
				mygostyle.FontSize(p.FS(11)),
				mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
				mygostyle.FontFeatures("tnum"),
				mygostyle.TextColor(stFg),
				mygostyle.SingleLine(true),
			}
			if compact {
				stTxtAttrs = append(stTxtAttrs, mygostyle.MaxWidth(58))
			}
			ui.Text(stackLbl).Style(stTxtAttrs...)
			if topAlertCount > 0 && isCode {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, fmt.Sprintf("%d", topAlertCount))
			}
		})
		stackBtn.OnClick(m.dockRev.Action(func() {
			dk.TopMode = "stack"
			dk.BottomMaximized = false
			m.saveCodeWorkspaceAsync()
		}))
		stackBtn.ContextMenu(func(menu *ui.Menu) {
			if len(m.dockTopSessions()) > 0 {
				m.appendDockTopCloseMenuItems(menu)
			}
		})
	})

	if !isCode && activeFolder != nil && !compact {
		scopeLbl := i18n.T("t_codews_dock_scope_all_short")
		scopeIcon := uikit.IconLayers
		if dk.BottomScopeProject {
			scopeLbl = i18n.T("t_codews_dock_scope_proj_short")
			scopeIcon = uikit.IconFolder
		}
		uikit.RenderPillButton(p, "dock-scope-tgl", scopeIcon, scopeLbl, dk.BottomScopeProject, func() {
			dk.BottomScopeProject = !dk.BottomScopeProject
			dk.BottomTileAll = false
			m.saveCodeWorkspaceAsync()
			m.dockRev.Bump()
		})
	}
}

// renderDockMergedTopBarRight 在主工作台统一顶栏右侧按需渲染终端「+ 启动 ▾」（仅终端视图激活时）与（底部折叠时）「显示底部坞」。
func (m *Module) renderDockMergedTopBarRight(p uikit.Palette, compact bool) {
	dk := &m.codeWS.Data.Dock
	if dk.TopMode == "stack" {
		m.renderDockSplitLaunchButtonSized(p, "dock-top-launch", "top", &dk.TopDefault, compact, func(menu *ui.Menu) {
			menu.Separator()
			menu.Submenu(i18n.T("t_codews_dock_stack_style_menu"), func(sub *ui.Menu) {
				cur := m.effectiveStackStyle()
				for _, opt := range []struct {
					style    codews.StackStyle
					labelKey string
				}{
					{codews.StackStyleCascade, "t_codews_stack_style_cascade"},
					{codews.StackStyleVertical, "t_codews_stack_style_vertical"},
					{codews.StackStyleSpine, "t_codews_stack_style_spine"},
				} {
					stCopy := opt.style
					sub.Item(i18n.T(opt.labelKey)).Radio(cur == stCopy).OnClick(uikit.Action(func() {
						m.setStackStyle(stCopy)
					}))
				}
			}).Icon(uikit.MenuIconForSVG(uikit.IconLayers))
			if len(m.codeWS.DockTopStacks) < 4 {
				menu.Item(i18n.T("t_codews_dock_add_stack")).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
					m.addDockTopStack()
				}))
			}
			if len(m.dockTopSessions()) > 0 {
				menu.Separator()
				m.appendDockTopCloseMenuItems(menu)
			}
		})
	}
	if dk.BottomCollapsed {
		_, visBtm, _, _, _ := m.dockBottomScopedView()
		btmLbl := i18n.T("t_codews_dock_show_bottom")
		if len(visBtm) > 0 {
			btmLbl = i18n.Tf("t_codews_dock_show_bottom_count", i18n.Args{"count": len(visBtm)})
		}
		if compact {
			renderCompactTopBarPill(p, "dock-top-show-btm", uikit.IconBottomPanel, btmLbl, false, 54, func() {
				dk.BottomCollapsed = false
				m.saveCodeWorkspaceAsync()
				m.dockRev.Bump()
			})
		} else {
			uikit.RenderPillButton(p, "dock-top-show-btm", uikit.IconBottomPanel, btmLbl, false, func() {
				dk.BottomCollapsed = false
				m.saveCodeWorkspaceAsync()
				m.dockRev.Bump()
			})
		}
	}
}

func (m *Module) findDockTopStackByID(stackID string) *dockTopStack {
	for _, st := range m.codeWS.DockTopStacks {
		if st != nil && st.ID == stackID {
			return st
		}
	}
	return nil
}

func (m *Module) renderDockTopArea(p uikit.Palette) {
	dk := &m.codeWS.Data.Dock

	ui.Column().Key("cws-dock-top").Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Background(p.Canvas)).Children(func() {
		ui.DynamicOn(func() bool {
			m.dockRev.Track()
			return dk.TopMode == "code"
		}, func(isCode bool) {
			if isCode {
				ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
					m.renderCodeWorkspaceEditorPaneCore(p, true)
				})
				return
			}

			ui.Row().Key("dock-top-stacks-row").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Align(mygostyle.Stretch)).Children(func() {
				ui.For(func() []string {
					m.dockRev.Track()
					_ = m.termRev.Get()
					m.ensureDockSynced()
					ids := make([]string, 0, len(m.codeWS.DockTopStacks))
					for _, st := range m.codeWS.DockTopStacks {
						if st != nil {
							ids = append(ids, st.ID)
						}
					}
					return ids
				}, func(id string) string { return id }, func(stID string) {
					ui.Show(func() bool {
						m.dockRev.Track()
						return len(m.codeWS.DockTopStacks) > 1 && m.codeWS.DockTopStacks[0] != nil && m.codeWS.DockTopStacks[0].ID != stID
					}, func() {
						ui.Box().Style(mygostyle.Width(1), mygostyle.Height(mygostyle.Fill), mygostyle.Background(p.Divider), mygostyle.NoShrink(true))
					})
					m.renderDockSingleTopStack(p, stID)
				})
			})
		})
	})
}

type dockStackBodyModeKey struct {
	empty bool
	style codews.StackStyle
}

func (m *Module) dockStackResolvedState(stID string) (st *dockTopStack, allInStack, list []*embeddedTermSession, activeIdx int, front *embeddedTermSession, scope dockScopeTarget) {
	st = m.findDockTopStackByID(stID)
	if st == nil {
		return nil, nil, nil, 0, nil, dockScopeTarget{}
	}
	allInStack, list = m.dockStackScopedSessions(st)
	scope = m.activeDockScope()
	if len(list) == 0 {
		return st, allInStack, list, 0, nil, scope
	}
	curActiveID := m.dockTopStackActiveID(st, list, scope.MemoryKey)
	activeIdx = len(list) - 1
	for idx, s := range list {
		if s.ID == curActiveID {
			activeIdx = idx
			break
		}
	}
	front = list[activeIdx]
	return st, allInStack, list, activeIdx, front, scope
}

func (m *Module) renderDockSingleTopStack(p uikit.Palette, stID string) {
	dk := &m.codeWS.Data.Dock
	slotKey := "top:" + stID

	stackCol := ui.Column().Key("dock-stcol-"+stID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Height(mygostyle.Fill), mygostyle.Background(p.Canvas))
	stackCol.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && m.codeWS.DockFocusedStackID != stID {
			m.dockRev.Action(func() {
				m.codeWS.DockFocusedStackID = stID
			})()
		}
	})

	stackCol.Children(func() {
		ui.Show(func() bool {
			m.dockRev.Track()
			return len(m.codeWS.DockTopStacks) > 1
		}, func() {
			ui.Box().Style(
				mygostyle.Width(mygostyle.Fill), mygostyle.Height(2), mygostyle.NoShrink(true),
				mygostyle.Background(func() mygostyle.Color {
					m.dockRev.Track()
					if m.codeWS.DockFocusedStackID == stID {
						return p.Accent
					}
					return mygostyle.Transparent
				}),
			)
		})

		// 单终端且无多叠组/过滤/懒启动占位时自动隐藏顶部图层条，最大化终端可视高度
		ui.Show(func() bool {
			m.dockRev.Track()
			_ = m.termRev.Get()
			_ = m.sidebarRev.Get()
			st, _, list, _, _, scope := m.dockStackResolvedState(stID)
			if st == nil {
				return false
			}
			multiStack := len(m.codeWS.DockTopStacks) > 1
			lazyCnt := m.lazyStandbySessionCountForScope(scope)
			return len(list) > 1 || multiStack || m.codeWS.TermFilter != "" || lazyCnt > 0
		}, func() {
			ui.Row().Key("dock-stbar-"+stID).Unselectable().Style(mygostyle.Height(30), mygostyle.NoShrink(true), mygostyle.Padding(0, 8), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.ScrollView().Style(mygostyle.Direction(mygostyle.Horizontal), mygostyle.Overflow(mygostyle.ScrollX), mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(func() {
					ui.Row().Style(mygostyle.Height(24), mygostyle.Gap(4), mygostyle.Align(mygostyle.Center)).Children(func() {
						ui.Show(func() bool {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.sidebarRev.Get()
							st, _, list, _, _, _ := m.dockStackResolvedState(stID)
							return st != nil && len(list) == 0
						}, func() {
							ui.Text(i18n.T("t_codews_dock_stack_bar_empty")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
						})
						ui.Show(func() bool {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.sidebarRev.Get()
							st, _, list, _, _, _ := m.dockStackResolvedState(stID)
							if st == nil || len(list) == 0 || m.codeWS.TermFilter == "" {
								return false
							}
							return len(m.filterSessionsByQuery(list, m.codeWS.TermFilter)) == 0
						}, func() {
							ui.Text(i18n.T("t_codews_mt_filter_empty")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
						})

						// 使用按图层宿主 ID 键控的 ui.For + 响应式样式闭包：切换图层时 0 节点重建、横向滚动位置不抖动。
						ui.For(func() []string {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.sidebarRev.Get()
							st, _, list, _, _, _ := m.dockStackResolvedState(stID)
							if st == nil || len(list) == 0 {
								return nil
							}
							visible := list
							if m.codeWS.TermFilter != "" {
								visible = m.filterSessionsByQuery(list, m.codeWS.TermFilter)
							}
							ids := make([]string, 0, len(visible))
							for _, s := range visible {
								if s != nil {
									ids = append(ids, s.ID)
								}
							}
							return ids
						}, func(id string) string { return id }, func(layerHostID string) {
							hid := layerHostID
							resolveLayerMeta := func() (pos int, host *embeddedTermSession, disp *embeddedTermSession, tabCount int, isCur, isPrimary, hasAlert bool) {
								st, _, list, _, _, scope := m.dockStackResolvedState(stID)
								if st == nil {
									return -1, nil, nil, 0, false, false, false
								}
								curActiveID := m.dockTopStackActiveID(st, list, scope.MemoryKey)
								multiStack := len(m.codeWS.DockTopStacks) > 1
								isFocusedStack := m.codeWS.DockFocusedStackID == stID
								pos = -1
								for i, s := range list {
									if s != nil && s.ID == hid {
										pos = i
										host = s
										break
									}
								}
								if host == nil {
									return -1, nil, nil, 0, false, false, false
								}
								tabs, _, dispSess := m.cardTabSessions(host)
								if dispSess == nil {
									dispSess = host
								}
								isCur = host.ID == curActiveID
								isPrimary = isCur && (!multiStack || isFocusedStack)
								hasAlert = m.cardHasExplicitAlert(host)
								return pos, host, dispSess, len(tabs), isCur, isPrimary, hasAlert
							}

							ui.DynamicOn(func() bool {
								m.dockRev.Track()
								_ = m.termRev.Get()
								_, _, disp, _, _, _, _ := resolveLayerMeta()
								return disp != nil && m.renamingWorkspaceTermAt(disp.ID, termRenameLayer)
							}, func(renaming bool) {
								if renaming {
									_, _, disp, _, _, _, _ := resolveLayerMeta()
									if disp != nil {
										ui.Row().Key("dock-lpill-rn-"+stID+"-"+hid).Style(mygostyle.Height(22), mygostyle.Width(150), mygostyle.Padding(0, 6), mygostyle.Radius(6), mygostyle.Background(p.Input), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder), mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true)).Children(func() {
											m.renderInlineRenameTermInput(p, "dock-lp-in-"+disp.ID, disp, p.FS(10.5))
										})
									}
									return
								}

								pillHovered := ui.NewSignal(false)
								pill := ui.ButtonBase().Key("dock-lpill-" + stID + "-" + hid).Style(
									mygostyle.Height(22), mygostyle.Padding(0, 8), mygostyle.Radius(6),
									mygostyle.Align(mygostyle.Center), mygostyle.Gap(5),
									mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
									mygostyle.BorderWidth(func() float32 {
										m.dockRev.Track()
										_, _, _, _, isCur, isPrimary, _ := resolveLayerMeta()
										if isCur && !isPrimary {
											return 1.2
										}
										return 1
									}),
									mygostyle.Background(func() mygostyle.Color {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, _, _, isCur, isPrimary, hasAlert := resolveLayerMeta()
										if isPrimary {
											return p.Accent
										}
										if isCur {
											return p.AccentSoft
										}
										if pillHovered.Get() {
											return p.CardHover
										}
										if hasAlert {
											return p.Card
										}
										return p.Canvas.Alpha(0.65)
									}),
									mygostyle.BorderColor(func() mygostyle.Color {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, _, _, isCur, isPrimary, hasAlert := resolveLayerMeta()
										if isPrimary || isCur {
											return p.Accent
										}
										if pillHovered.Get() {
											return p.BorderStrong
										}
										if hasAlert {
											return p.Warning.Alpha(0.52)
										}
										return p.Border.Alpha(0.65)
									}),
								).Label(func() string {
									m.dockRev.Track()
									_ = m.termRev.Get()
									_, _, disp, _, _, _, _ := resolveLayerMeta()
									if disp != nil {
										return disp.displayTitle()
									}
									return hid
								})
								pill.OnHover(pillHovered.Set)
								pill.Children(func() {
									ui.Show(func() bool {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, _, _, isCur, _, hasAlert := resolveLayerMeta()
										return hasAlert && !isCur
									}, func() {
										ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
									})
									ui.Show(func() bool {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, _, _, isCur, _, hasAlert := resolveLayerMeta()
										return !hasAlert || isCur
									}, func() {
										ui.Box().Style(uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.NoShrink(true), mygostyle.Background(func() mygostyle.Color {
											m.dockRev.Track()
											_ = m.termRev.Get()
											_, _, disp, _, _, isPrimary, _ := resolveLayerMeta()
											if isPrimary {
												if disp != nil && !disp.hasRunningPane() {
													return p.AccentText.Alpha(0.55)
												}
												return p.AccentText
											}
											if disp != nil && disp.isLazyStandby() {
												return p.Accent.Alpha(0.65)
											}
											return m.workspaceTerminalStatusDot(p, disp)
										}))
									})
									ui.Text(func() string {
										m.dockRev.Track()
										_ = m.termRev.Get()
										pos, _, _, _, _, _, _ := resolveLayerMeta()
										if pos < 0 {
											return ""
										}
										return fmt.Sprintf("#%d", pos+1)
									}).Style(
										mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))),
										mygostyle.FontFeatures("tnum"), mygostyle.SingleLine(true),
										mygostyle.TextColor(func() mygostyle.Color {
											m.dockRev.Track()
											_ = m.termRev.Get()
											_, _, _, _, isCur, isPrimary, hasAlert := resolveLayerMeta()
											if isPrimary {
												return p.AccentText.Alpha(0.85)
											}
											if isCur {
												return p.Accent
											}
											if hasAlert {
												return p.Warning
											}
											return p.TextMuted
										}),
									)
									ui.Text(func() string {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, disp, _, _, _, _ := resolveLayerMeta()
										if disp != nil {
											return disp.displayTitle()
										}
										return ""
									}).Style(
										mygostyle.FontSize(p.FS(10.5)), mygostyle.MaxWidth(155), mygostyle.SingleLine(true),
										mygostyle.FontWeight(func() mygostyle.Weight {
											m.dockRev.Track()
											_ = m.termRev.Get()
											_, _, _, _, isCur, isPrimary, hasAlert := resolveLayerMeta()
											if isPrimary || isCur {
												return mygostyle.Weight(p.FW(700))
											}
											if hasAlert {
												return mygostyle.Weight(p.FW(600))
											}
											return mygostyle.Weight(p.FW(500))
										}),
										mygostyle.TextColor(func() mygostyle.Color {
											m.dockRev.Track()
											_ = m.termRev.Get()
											_, _, _, _, isCur, isPrimary, hasAlert := resolveLayerMeta()
											if isPrimary {
												return p.AccentText
											}
											if isCur {
												return p.Accent
											}
											if hasAlert {
												return p.Text
											}
											return p.TextSecondary
										}),
									)
									ui.Show(func() bool {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, disp, _, _, _, _ := resolveLayerMeta()
										return disp != nil && disp.isLazyStandby()
									}, func() {
										uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_term_lazy_badge"))
									})
									ui.Show(func() bool {
										m.dockRev.Track()
										_ = m.termRev.Get()
										_, _, _, tabCount, _, _, _ := resolveLayerMeta()
										return tabCount > 1
									}, func() {
										ui.Box().Style(
											mygostyle.Padding(0, 5), mygostyle.Height(16), mygostyle.Radius(99),
											mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.NoShrink(true),
											mygostyle.Background(func() mygostyle.Color {
												m.dockRev.Track()
												_, _, _, _, _, isPrimary, _ := resolveLayerMeta()
												if isPrimary {
													return p.AccentText.Alpha(0.22)
												}
												return p.AccentSoft
											}),
										).Children(func() {
											ui.Text(func() string {
												m.dockRev.Track()
												_ = m.termRev.Get()
												_, _, _, tabCount, _, _, _ := resolveLayerMeta()
												return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": tabCount})
											}).Style(
												mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.SingleLine(true),
												mygostyle.TextColor(func() mygostyle.Color {
													m.dockRev.Track()
													_, _, _, _, _, isPrimary, _ := resolveLayerMeta()
													if isPrimary {
														return p.AccentText
													}
													return p.Accent
												}),
											)
										})
									})
								})
								pill.OnPointer(func(ev ui.PointerEvent) {
									if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 {
										uikit.Action(func() {
											_, _, disp, _, _, _, _ := resolveLayerMeta()
											if disp != nil {
												m.beginRenameWorkspaceTermAt(disp, termRenameLayer)
											}
										})()
									}
								})
								pill.OnClick(uikit.Action(func() {
									m.selectDockTopSession(hid)
								}))
							})
						})
					})
				})

				ui.Show(func() bool {
					m.dockRev.Track()
					_ = m.termRev.Get()
					_ = m.sidebarRev.Get()
					_, _, list, _, _, _ := m.dockStackResolvedState(stID)
					return len(list) >= 4 || m.codeWS.TermFilter != ""
				}, func() {
					m.renderDockTermFilterStrip(p, "dock-st-"+stID, 4)
				})

				type dockStackBarActionsKey struct {
					lazyCnt        int
					hasWSTop       bool
					canRemoveEmpty bool
					locale         string
				}
				ui.DynamicOn(func() dockStackBarActionsKey {
					m.dockRev.Track()
					_ = m.termRev.Get()
					_ = m.sidebarRev.Get()
					_, allInStack, _, _, _, scope := m.dockStackResolvedState(stID)
					allWSTop, _, _ := m.dockTopScopedView()
					multiStack := len(m.codeWS.DockTopStacks) > 1
					return dockStackBarActionsKey{
						lazyCnt:        m.lazyStandbySessionCountForScope(scope),
						hasWSTop:       len(allWSTop) > 0,
						canRemoveEmpty: multiStack && len(allInStack) == 0,
						locale:         i18n.Active(),
					}
				}, func(ak dockStackBarActionsKey) {
					_, _, _, _, _, scope := m.dockStackResolvedState(stID)

					if ak.lazyCnt > 0 {
						uikit.RenderPillButton(p, "dock-st-wake-"+stID, uikit.IconPlay, i18n.Tf("t_codews_mt_wake_all", i18n.Args{"count": ak.lazyCnt}), false, func() {
							m.MaterializeAllLazyWorkspaceTerminalsForScope(scope)
						})
					}
					if ak.hasWSTop {
						clsHovered := ui.NewSignal(false)
						clsTopBtn := ui.ButtonBase().Key("dock-st-clstop-"+stID).Style(
							mygostyle.Height(22), mygostyle.Padding(0, 7), mygostyle.Radius(6),
							mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.BorderWidth(1),
							mygostyle.Background(func() mygostyle.Color {
								if clsHovered.Get() {
									return p.DangerSoft
								}
								return p.Canvas
							}),
							mygostyle.BorderColor(func() mygostyle.Color {
								if clsHovered.Get() {
									return p.Danger.Alpha(0.5)
								}
								return p.Border
							}),
						).Label(i18n.T("t_codews_dock_close_top_btn"))
						clsTopBtn.OnHover(clsHovered.Set)
						clsTopBtn.Children(func() {
							fgFn := func() mygostyle.Color {
								if clsHovered.Get() {
									return p.Danger
								}
								return p.TextSecondary
							}
							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(fgFn), mygostyle.NoShrink(true))
							ui.Text(i18n.T("t_codews_dock_close_top_btn")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(fgFn), mygostyle.SingleLine(true))
							ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9, 9), mygostyle.TextColor(fgFn), mygostyle.NoShrink(true))
						})
						clsTopBtn.Menu(func(menu *ui.Menu) {
							m.appendDockTopCloseMenuItems(menu)
						})
					}
					if ak.canRemoveEmpty {
						uikit.RenderPillButton(p, "dock-st-rm-"+stID, uikit.IconClose, i18n.T("t_codews_dock_remove_empty_stack"), false, func() {
							m.removeEmptyDockTopStack(stID)
						})
					}
				})
			})
		})

		renderFrontCardContent := func(frontHostID string, radius float32, extraStyle ...mygostyle.Attr) {
			boxAttrs := []mygostyle.Attr{
				mygostyle.Radius(radius),
				mygostyle.Background(m.activeTerminalBackground(p.Dark)),
				mygostyle.BorderWidth(1),
				mygostyle.BorderColor(func() mygostyle.Color {
					m.dockRev.Track()
					if len(m.codeWS.DockTopStacks) > 1 && m.codeWS.DockFocusedStackID != stID {
						return p.Border
					}
					return p.AccentBorder.Alpha(0.55)
				}),
				mygostyle.Overflow(mygostyle.Clip),
			}
			boxAttrs = append(boxAttrs, extraStyle...)
			ui.Column().Key("dock-top-front-"+frontHostID).Style(boxAttrs...).Children(func() {
				ui.Box().Style(
					mygostyle.Width(mygostyle.Fill), mygostyle.Height(2), mygostyle.NoShrink(true),
					mygostyle.Background(func() mygostyle.Color {
						m.dockRev.Track()
						if len(m.codeWS.DockTopStacks) > 1 && m.codeWS.DockFocusedStackID != stID {
							return p.Accent.Alpha(0.35)
						}
						return p.Accent
					}),
				)

				resolveFront := func() (*embeddedTermSession, []*embeddedTermSession, *embeddedTermSession) {
					front := m.workspaceFindSessionByID(frontHostID)
					if front == nil {
						return nil, nil, nil
					}
					frontTabs, _, activeSub := m.cardTabSessions(front)
					if activeSub == nil {
						activeSub = front
					}
					return front, frontTabs, activeSub
				}

				hdr := ui.Row().Key("dock-front-hdr-"+stID+"-"+frontHostID).Unselectable().Style(mygostyle.Height(28), mygostyle.NoShrink(true), mygostyle.Padding(0, 8), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card))
				hdr.ContextMenu(func(menu *ui.Menu) {
					front, frontTabs, activeSub := resolveFront()
					if front == nil {
						return
					}
					menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
						if activeSub != nil {
							_ = m.TearOutWorkspaceSession(activeSub.ID, true, false)
						}
					}))
					menu.Separator()
					menu.Submenu(i18n.T("t_codews_dock_card_add_subtab"), func(sub *ui.Menu) {
						defLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(dk.TopDefault)})
						sub.Item(defLbl).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
							m.launchCardSubTab(front, dk.TopDefault.Target, dk.TopDefault.AgentID, "", "")
						}))
						sub.Separator()
						m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
							m.launchCardSubTab(front, target, agentID, "", "")
						})
					}).Icon(uikit.MenuIconForSVG(uikit.IconPlus))
					menu.Item(i18n.T("t_codews_mt_rename_term")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
						m.beginRenameWorkspaceTermAt(activeSub, termRenameCard)
					}))
					menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
						m.copyEmbeddedSessionAllText(activeSub)
					}))
					menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
						if activeSub != nil {
							m.pasteEmbeddedTerminalClipboardImageChoosePath(activeSub.activePane())
						}
					}))
					menu.Separator()
					menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
						m.closeTerminalSession(activeSub.ID)
						m.syncCardTabGroups()
					}))
					if len(frontTabs) > 1 {
						menu.Item(i18n.T("t_codews_stack_close_layer_confirm_btn")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
							m.requestCloseCardGroupSessions(front.ID)
						}))
					}
				})
				{
					topCtx := ui.Current()
					draggingOut := false
					hdr.OnPointer(func(ev ui.PointerEvent) {
						switch ev.Kind {
						case ui.PointerPress:
							if ev.Button == 0 && ev.Clicks == 1 {
								draggingOut = true
							}
						case ui.PointerMove:
							if draggingOut && isPointerOutsideWindow(ev, topCtx) {
								draggingOut = false
								_, _, activeSub := resolveFront()
								if activeSub != nil {
									uikit.Action(func() {
										_ = m.TearOutWorkspaceSession(activeSub.ID, true, true)
									})()
								}
							}
						case ui.PointerRelease:
							draggingOut = false
						}
					})
				}
				hdr.Children(func() {
					ui.Box().Style(
						uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.NoShrink(true),
						mygostyle.Background(func() mygostyle.Color {
							m.termRev.Track()
							_ = m.dockRev.Get()
							_, _, activeSub := resolveFront()
							return m.workspaceTerminalStatusDot(p, activeSub)
						}),
					)
					ui.Show(func() bool {
						m.dockRev.Track()
						_ = m.termRev.Get()
						_ = m.sidebarRev.Get()
						_, _, list, _, _, _ := m.dockStackResolvedState(stID)
						return len(list) > 1
					}, func() {
						ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(5), mygostyle.Background(p.AccentSoft), mygostyle.NoShrink(true)).Children(func() {
							ui.Text(func() string {
								m.dockRev.Track()
								_ = m.termRev.Get()
								_ = m.sidebarRev.Get()
								_, _, _, activeIdx, _, _ := m.dockStackResolvedState(stID)
								return fmt.Sprintf("#%d", activeIdx+1)
							}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(500))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
						})
					})
					if front0 := m.workspaceFindSessionByID(frontHostID); front0 != nil {
						m.renderCardHeaderTabArea(p, "dock-front-"+stID, front0, func(tid string) {
							m.closeTerminalSession(tid)
							m.syncCardTabGroups()
						})
					}
					type dockFrontBadgesKey struct {
						badgesHash uint64
						locale     string
					}
					ui.DynamicOn(func() dockFrontBadgesKey {
						m.termRev.Track()
						_ = m.dockRev.Get()
						_, _, activeSub := resolveFront()
						return dockFrontBadgesKey{badgesHash: m.hashSessionBadges(activeSub), locale: i18n.Active()}
					}, func(_ dockFrontBadgesKey) {
						if _, _, activeSub := resolveFront(); activeSub != nil {
							m.renderSessionStatusBadges(p, activeSub)
						}
					})
					ui.Show(func() bool {
						m.termRev.Track()
						_ = m.dockRev.Get()
						_, frontTabs, _ := resolveFront()
						return len(frontTabs) > 1
					}, func() {
						clsLayer := ui.ButtonBase().Key("dock-front-clslayer-"+stID+"-"+frontHostID).Style(
							uikit.SizeAttr(18, 18), mygostyle.Radius(4), mygostyle.Align(mygostyle.Center),
							mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
						).Label(i18n.T("t_codews_stack_close_layer_confirm_btn"))
						clsLayer.Children(func() {
							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
						})
						clsLayer.OnClick(uikit.Action(func() {
							m.requestCloseCardGroupSessionsAt(frontHostID, clsLayer.Bounds())
						}))
					})
				})

				ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() string {
						m.dockRev.Track()
						_ = m.termRev.Get()
						front := m.workspaceFindSessionByID(frontHostID)
						if front == nil {
							return ""
						}
						_, _, activeSub := m.cardTabSessions(front)
						if activeSub == nil {
							activeSub = front
						}
						return activeSub.ID
					}, func(subID string) {
						sub := m.workspaceFindSessionByID(subID)
						if sub == nil {
							return
						}
						m.renderTerminalSplitNode(p, sub, sub.Root)
					})
				})
			})
		}

		type dockStackSnapItem struct {
			pos           int
			host          *embeddedTermSession
			titleAtBottom bool
		}
		type dockStackSnap struct {
			listLen   int
			activeIdx int
			frontID   string
			style     codews.StackStyle
			byHostID  map[string]dockStackSnapItem
			sessByID  map[string]*embeddedTermSession
			casStart  int
			casEnd    int
			casOccIDs []string
			spLeftIDs []string
			spRightIDs []string
			spHidden  int
			vtTopIDs  []string
			vtBotIDs  []string
			vtHidden  int
		}
		// 叠层结构快照仅在 dockRev/sidebarRev 变化时计算一次，不订阅 termRev，
		// 避免运行中 Agent 标题微调引发 O(N²) 的重复列表解析与切片分配。
		dockSnapMemo := ui.NewMemoFunc(func() *dockStackSnap {
			m.dockRev.Track()
			_ = m.sidebarRev.Get()
			_, _, list, activeIdx, front, _ := m.dockStackResolvedState(stID)
			sessByID := make(map[string]*embeddedTermSession, len(m.term.Sessions))
			for _, s := range m.term.Sessions {
				if s != nil && s.ID != "" {
					sessByID[s.ID] = s
				}
			}
			snap := &dockStackSnap{
				listLen:   len(list),
				activeIdx: activeIdx,
				style:     m.effectiveStackStyle(),
				byHostID:  make(map[string]dockStackSnapItem, len(list)),
				sessByID:  sessByID,
			}
			if front != nil {
				snap.frontID = front.ID
			}
			for pos, sCopy := range list {
				if sCopy == nil {
					continue
				}
				snap.byHostID[sCopy.ID] = dockStackSnapItem{
					pos:           pos,
					host:          sCopy,
					titleAtBottom: pos > activeIdx,
				}
			}
			if len(list) == 0 {
				return snap
			}
			casStart, casEnd := stackCascadeVisibleWindow(len(list), activeIdx, stackCascadeMaxDock)
			snap.casStart, snap.casEnd = casStart, casEnd
			snap.casOccIDs = make([]string, 0, max(0, casEnd-casStart))
			for pos := casStart; pos < casEnd; pos++ {
				if pos != activeIdx && list[pos] != nil {
					snap.casOccIDs = append(snap.casOccIDs, list[pos].ID)
				}
			}
			spStart, spEnd := stackCascadeVisibleWindow(len(list), activeIdx, maxVisibleDockSpines)
			snap.spHidden = len(list) - (spEnd - spStart)
			spLeftEnd := min(spEnd, activeIdx)
			snap.spLeftIDs = make([]string, 0, max(0, spLeftEnd-spStart))
			for pos := spStart; pos < spLeftEnd; pos++ {
				if list[pos] != nil {
					snap.spLeftIDs = append(snap.spLeftIDs, list[pos].ID)
				}
			}
			spRightStart := min(activeIdx+1, spEnd)
			snap.spRightIDs = make([]string, 0, max(0, spEnd-spRightStart))
			for pos := spRightStart; pos < spEnd; pos++ {
				if list[pos] != nil {
					snap.spRightIDs = append(snap.spRightIDs, list[pos].ID)
				}
			}
			vtStart, vtEnd := stackCascadeVisibleWindow(len(list), activeIdx, maxVisibleDockVerticalStrips+1)
			snap.vtHidden = len(list) - (vtEnd - vtStart)
			vtTopEnd := min(vtEnd, activeIdx)
			snap.vtTopIDs = make([]string, 0, max(0, vtTopEnd-vtStart))
			for pos := vtStart; pos < vtTopEnd; pos++ {
				if list[pos] != nil {
					snap.vtTopIDs = append(snap.vtTopIDs, list[pos].ID)
				}
			}
			vtBotStart := min(activeIdx+1, vtEnd)
			snap.vtBotIDs = make([]string, 0, max(0, vtEnd-vtBotStart))
			for pos := vtBotStart; pos < vtEnd; pos++ {
				if list[pos] != nil {
					snap.vtBotIDs = append(snap.vtBotIDs, list[pos].ID)
				}
			}
			return snap
		}, func(_, _ *dockStackSnap) bool { return false })

		trackDockOcc := func() {
			_ = dockSnapMemo.Get()
			m.termRev.Track()
		}

		resolveDockStackState := func(hid string, withTail bool) stackOccludedViewState {
			snap := dockSnapMemo.Get()
			item, ok := snap.byHostID[hid]
			if !ok || item.host == nil {
				return stackOccludedViewState{dotColor: p.TextMuted}
			}
			return m.buildStackOccludedViewState(p, item.host, snap.sessByID, item.pos+1, item.titleAtBottom, withTail)
		}

		renderVerticalOccludedStripReactive := func(hid string) {
			stateMemo := ui.NewMemo(func() stackOccludedViewState {
				trackDockOcc()
				return resolveDockStackState(hid, true)
			})
			hovered := ui.NewSignal(false)
			strip := ui.ButtonBase().Key("dock-strip-"+hid).Style(
				mygostyle.Width(mygostyle.Fill), mygostyle.Height(dockStackStripH), mygostyle.NoShrink(true),
				mygostyle.Padding(0, 10), mygostyle.Radius(8),
				mygostyle.Background(func() mygostyle.Color {
					if hovered.Get() {
						return p.CardHover
					}
					return p.SurfaceSub
				}),
				mygostyle.BorderWidth(1),
				mygostyle.BorderColor(func() mygostyle.Color {
					if hovered.Get() {
						return p.AccentBorder
					}
					if stateMemo.Get().hasAlert {
						return p.Warning.Alpha(0.52)
					}
					return p.BorderStrong
				}),
				mygostyle.Align(mygostyle.Center), mygostyle.Gap(7), mygostyle.Cursor(mygostyle.CursorPointer),
			).Label(func() string {
				if t := stateMemo.Get().title; t != "" {
					return t
				}
				return hid
			})
			strip.OnHover(hovered.Set)
			strip.Children(func() {
				ui.Box().Style(
					uikit.SizeAttr(6.5, 6.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
					mygostyle.Background(func() mygostyle.Color { return stateMemo.Get().dotColor }),
				)
				ui.Text(func() string {
					num := stateMemo.Get().layerNum
					if num <= 0 {
						return ""
					}
					return fmt.Sprintf("#%d", num)
				}).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
				ui.Box().Style(
					mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.NoShrink(true),
					mygostyle.Background(func() mygostyle.Color {
						if stateMemo.Get().isWSL {
							return p.CyanSoft
						}
						return p.AccentSoft
					}),
				).Children(func() {
					ui.Text(func() string {
						if stateMemo.Get().isWSL {
							return "WSL"
						}
						return "Win"
					}).Style(
						mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.SingleLine(true),
						mygostyle.TextColor(func() mygostyle.Color {
							if stateMemo.Get().isWSL {
								return p.Cyan
							}
							return p.Accent
						}),
					)
				})
				ui.Show(func() bool {
					return stateMemo.Get().tabCount > 1
				}, func() {
					ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.Background(p.AccentSoft), mygostyle.NoShrink(true)).Children(func() {
						ui.Text(func() string {
							return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": stateMemo.Get().tabCount})
						}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
					})
				})
				ui.Text(func() string {
					return stateMemo.Get().title
				}).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.MaxWidth(240), mygostyle.SingleLine(true))
				ui.Show(func() bool {
					return stateMemo.Get().tail != ""
				}, func() {
					ui.Text("·").Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
				})
				ui.Text(func() string {
					return stateMemo.Get().tail
				}).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()), mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())), mygostyle.TextColor(p.TextMuted), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
				ui.Show(func() bool {
					return stateMemo.Get().hasAlert
				}, func() {
					m.renderGentleAlertTag(p)
				})
				cls := ui.ButtonBase().Key("dock-strip-cls-"+hid).Style(
					uikit.SizeAttr(18, 18), mygostyle.Radius(4), mygostyle.Align(mygostyle.Center),
					mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer),
					mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
				).Label(i18n.T("t_common_close"))
				cls.Children(func() {
					ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
				})
				cls.OnClick(uikit.Action(func() {
					m.requestCloseCardGroupSessionsAt(hid, cls.Bounds())
				}))
			})
			strip.OnClick(uikit.Action(func() {
				m.selectDockTopSession(hid)
			}))
		}

		ui.DynamicOn(func() dockStackBodyModeKey {
			snap := dockSnapMemo.Get()
			return dockStackBodyModeKey{
				empty: snap.listLen == 0,
				style: snap.style,
			}
		}, func(bk dockStackBodyModeKey) {
			if bk.empty {
				type dockTopEmptyKey struct {
					projFiltered  bool
					scopeName     string
					allWSTopCnt   int
					presetSummary string
					locale        string
				}
				ui.DynamicOn(func() dockTopEmptyKey {
					m.dockRev.Track()
					_ = m.termRev.Get()
					_ = m.sidebarRev.Get()
					allWSTop, _, _ := m.dockTopScopedView()
					scope := m.activeDockScope()
					return dockTopEmptyKey{
						projFiltered:  scope.Active,
						scopeName:     scope.DisplayName,
						allWSTopCnt:   len(allWSTop),
						presetSummary: m.dockPresetSummary(dk.TopDefault),
						locale:        i18n.Active(),
					}
				}, func(ek dockTopEmptyKey) {
					ui.Column().Style(mygostyle.Grow(1), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(10), mygostyle.Padding(16)).Children(func() {
						ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(24, 24), mygostyle.TextColor(p.Accent))
						if ek.projFiltered && ek.allWSTopCnt > 0 {
							ui.Text(i18n.Tf("t_codews_dock_top_proj_empty_title", i18n.Args{"name": ek.scopeName})).
								Style(mygostyle.FontSize(p.FS(13)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
							ui.Text(i18n.Tf("t_codews_dock_top_proj_empty_desc", i18n.Args{"count": ek.allWSTopCnt})).
								Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.TextSecondary), mygostyle.TextAlign(mygostyle.Center))
							ui.Row().Style(mygostyle.Gap(8), mygostyle.Wrap(true), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center)).Children(func() {
								m.renderDockSplitLaunchButton(p, "dock-st-empty-go-"+stID, slotKey, &dk.TopDefault, nil)
								uikit.RenderPillButton(p, "dock-st-empty-show-ws-"+stID, uikit.IconLayers,
									i18n.Tf("t_codews_dock_scope_switch_ws_btn", i18n.Args{"count": ek.allWSTopCnt}), false, func() {
										dk.BottomScopeProject = false
										m.saveCodeWorkspaceAsync()
										m.dockRev.Bump()
									})
							})
						} else {
							ui.Text(i18n.T("t_codews_dock_top_empty_title")).Style(mygostyle.FontSize(p.FS(13)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
							ui.Text(i18n.Tf("t_codews_dock_top_empty_desc", i18n.Args{"preset": ek.presetSummary})).
								Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.TextSecondary), mygostyle.TextAlign(mygostyle.Center))
							m.renderDockSplitLaunchButton(p, "dock-st-empty-go-"+stID, slotKey, &dk.TopDefault, nil)
						}
					})
				})
				return
			}

			switch bk.style {
			case codews.StackStyleCascade:
				casBox := ui.Box().Key("dock-cas-box-"+stID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Margin(8, 10, 8, 10))
				casSize := casBox.Size()
				type dockCasStepSnap struct {
					visStart, visEnd, visCnt, activeIdx int
					stepX, stepY                        float32
				}
				casGeomMemo := ui.NewMemo(func() dockCasStepSnap {
					snap := dockSnapMemo.Get()
					size := casSize.Get()
					if snap.listLen == 0 {
						return dockCasStepSnap{}
					}
					visStart, visEnd := snap.casStart, snap.casEnd
					visCnt := visEnd - visStart
					stepX := stackCascadeStepX
					stepY := stackCascadeStepY
					if visCnt > 1 {
						occ := float32(visCnt - 1)
						const minActiveH = float32(160)
						const minActiveW = float32(260)
						maxAvailY := max(float32(0), size.Height-minActiveH)
						maxAvailX := max(float32(0), size.Width-minActiveW)
						if occ*stepY > maxAvailY {
							stepY = maxAvailY / occ
						}
						if occ*stepX > maxAvailX {
							stepX = maxAvailX / occ
						}
					}
					return dockCasStepSnap{
						visStart: visStart, visEnd: visEnd, visCnt: visCnt,
						activeIdx: snap.activeIdx, stepX: stepX, stepY: stepY,
					}
				})
				casBox.Children(func() {
					// 按宿主 ID 稳定键控的 ui.For + 预索引快照：标题微调 0 重建、几何计算 0 次触发。
					ui.For(func() []string {
						return dockSnapMemo.Get().casOccIDs
					}, func(id string) string { return id }, func(hid string) {
						cardID := hid
						type casCardRect struct {
							left, top, right, bottom float32
							z                        int
						}
						rectMemo := ui.NewMemo(func() casCardRect {
							snap := dockSnapMemo.Get()
							cg := casGeomMemo.Get()
							item, ok := snap.byHostID[cardID]
							if !ok || cg.visCnt <= 0 {
								return casCardRect{z: 10}
							}
							relPos := item.pos - cg.visStart
							z := 10 + relPos
							if item.pos > cg.activeIdx {
								z = 90 - (item.pos - cg.activeIdx)
							}
							return casCardRect{
								left:   float32(relPos) * cg.stepX,
								top:    float32(relPos) * cg.stepY,
								right:  float32(cg.visCnt-1-relPos) * cg.stepX,
								bottom: float32(cg.visCnt-1-relPos) * cg.stepY,
								z:      z,
							}
						})
						shell := ui.ButtonBase().Key("dock-cas-"+cardID).Style(
							mygostyle.Position(mygostyle.Absolute),
							mygostyle.Left(func() float32 { return rectMemo.Get().left }),
							mygostyle.Top(func() float32 { return rectMemo.Get().top }),
							mygostyle.Right(func() float32 { return rectMemo.Get().right }),
							mygostyle.Bottom(func() float32 { return rectMemo.Get().bottom }),
							mygostyle.ZIndex(func() int { return rectMemo.Get().z }),
						)
						m.renderStackCascadeOccludedReactive(p, "dock-cas-"+cardID, shell, trackDockOcc,
							func() stackOccludedViewState { return resolveDockStackState(cardID, true) },
							func() { m.selectDockTopSession(cardID) },
							func(r ui.Rect) { m.requestCloseCardGroupSessionsAt(cardID, r) },
						)
					})

					ui.DynamicOn(func() string {
						return dockSnapMemo.Get().frontID
					}, func(frontID string) {
						if frontID == "" {
							return
						}
						inset := func(side int) float32 {
							cg := casGeomMemo.Get()
							if cg.visCnt <= 0 {
								return 0
							}
							relPos := cg.activeIdx - cg.visStart
							switch side {
							case 0:
								return float32(relPos) * cg.stepX
							case 1:
								return float32(relPos) * cg.stepY
							case 2:
								return float32(cg.visCnt-1-relPos) * cg.stepX
							default:
								return float32(cg.visCnt-1-relPos) * cg.stepY
							}
						}
						renderFrontCardContent(frontID, 10,
							mygostyle.Position(mygostyle.Absolute),
							mygostyle.Left(func() float32 { return inset(0) }),
							mygostyle.Top(func() float32 { return inset(1) }),
							mygostyle.Right(func() float32 { return inset(2) }),
							mygostyle.Bottom(func() float32 { return inset(3) }),
							mygostyle.Shadow(mygostyle.BoxShadow{X: 0, Y: 10, Blur: 28, Spread: 0, Color: p.ShadowCard}),
							mygostyle.ZIndex(100),
						)
					})
				})

			case codews.StackStyleSpine:
				ui.Row().Key("dock-sp-row-"+stID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Padding(6, 10, 6, 10), mygostyle.Gap(stackSpineGap), mygostyle.Align(mygostyle.Stretch)).Children(func() {
					ui.For(func() []string {
						return dockSnapMemo.Get().spLeftIDs
					}, func(id string) string { return id }, func(hid string) {
						cardID := hid
						m.renderStackSpineStripReactive(p, "dock-sp-"+cardID, true, trackDockOcc,
							func() stackOccludedViewState { return resolveDockStackState(cardID, false) },
							func() { m.selectDockTopSession(cardID) },
							func(r ui.Rect) { m.requestCloseCardGroupSessionsAt(cardID, r) },
						)
					})

					ui.DynamicOn(func() string {
						return dockSnapMemo.Get().frontID
					}, func(frontID string) {
						if frontID == "" {
							return
						}
						renderFrontCardContent(frontID, 8, mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Height(mygostyle.Fill))
					})

					ui.For(func() []string {
						return dockSnapMemo.Get().spRightIDs
					}, func(id string) string { return id }, func(hid string) {
						cardID := hid
						m.renderStackSpineStripReactive(p, "dock-sp-"+cardID, true, trackDockOcc,
							func() stackOccludedViewState { return resolveDockStackState(cardID, false) },
							func() { m.selectDockTopSession(cardID) },
							func(r ui.Rect) { m.requestCloseCardGroupSessionsAt(cardID, r) },
						)
					})

					ui.Show(func() bool {
						return dockSnapMemo.Get().spHidden > 0
					}, func() {
						ui.Column().Key("dock-sp-more-"+stID).Style(mygostyle.Width(36), mygostyle.NoShrink(true), mygostyle.Height(mygostyle.Fill), mygostyle.Radius(8), mygostyle.Background(p.SurfaceSub), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Padding(4)).Children(func() {
							ui.Text(func() string {
								return fmt.Sprintf("+%d", dockSnapMemo.Get().spHidden)
							}).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
						})
					})
				})

			default:
				ui.Column().Key("dock-vt-col-"+stID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Padding(6, 10, 6, 10), mygostyle.Gap(2)).Children(func() {
					ui.Show(func() bool {
						return dockSnapMemo.Get().vtHidden > 0
					}, func() {
						ui.Row().Key("dock-vt-more-"+stID).Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(24), mygostyle.NoShrink(true), mygostyle.Padding(0, 10), mygostyle.Gap(6), mygostyle.Radius(6), mygostyle.Background(p.AccentSoft.Alpha(0.65)), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder.Alpha(0.5)), mygostyle.Align(mygostyle.Center)).Children(func() {
							ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
							ui.Text(func() string {
								snap := dockSnapMemo.Get()
								return i18n.Tf("t_codews_mt_stack_overflow_hint", i18n.Args{"hidden": snap.vtHidden, "total": snap.listLen})
							}).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Accent), mygostyle.Grow(1), mygostyle.SingleLine(true))
						})
					})

					ui.For(func() []string {
						return dockSnapMemo.Get().vtTopIDs
					}, func(id string) string { return id }, func(hid string) {
						renderVerticalOccludedStripReactive(hid)
					})

					ui.DynamicOn(func() string {
						return dockSnapMemo.Get().frontID
					}, func(frontID string) {
						if frontID == "" {
							return
						}
						renderFrontCardContent(frontID, 8, mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0))
					})

					ui.For(func() []string {
						return dockSnapMemo.Get().vtBotIDs
					}, func(id string) string { return id }, func(hid string) {
						renderVerticalOccludedStripReactive(hid)
					})
				})
			}
		})
	})
}

func (m *Module) dockBottomDisplayPanes(bottomList []*embeddedTermSession, zones []*dockBottomZone, activeZone *dockBottomZone) []*embeddedTermSession {
	displayPanes := make([]*embeddedTermSession, 0, len(bottomList))
	seenPane := map[string]bool{}
	if m.codeWS.Data.Dock.BottomTileAll && len(zones) > 1 {
		for _, s := range bottomList {
			if s != nil && !seenPane[s.ID] {
				seenPane[s.ID] = true
				displayPanes = append(displayPanes, s)
			}
		}
		return displayPanes
	}
	if activeZone != nil {
		for _, id := range activeZone.PaneIDs {
			if s := m.workspaceFindSessionByID(id); s != nil && !seenPane[s.ID] {
				seenPane[s.ID] = true
				displayPanes = append(displayPanes, s)
			}
		}
	}
	return displayPanes
}

func (m *Module) renderDockBottomArea(p uikit.Palette) {
	dk := &m.codeWS.Data.Dock

	ui.Column().Key("cws-dock-bottom").Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Background(p.Canvas)).Children(func() {
		// 极简单行 30px 底部终端顶栏：左侧标题 + 「+ 启动 ▾」组合键，右侧「列表 / 最大化 / 更多 ▾ / ×」
		type dockBottomTopBarKey struct {
			sidebarCollapsed bool
			maximized        bool
			tileAll          bool
			scopeProj        bool
			hasFolder        bool
			zonesLen         int
			bottomLen        int
			activeZoneID     string
			activeZoneLen    int
			tearOutLen       int
			presetSummary    string
			locale           string
		}
		ui.DynamicOn(func() dockBottomTopBarKey {
			m.dockRev.Track()
			_ = m.termRev.Get()
			_ = m.sidebarRev.Get()
			_, bottomList, zones, activeZone, activeFolder := m.dockBottomScopedView()
			azID, azLen := "", 0
			if activeZone != nil {
				azID = activeZone.ID
				azLen = len(activeZone.PaneIDs)
			}
			return dockBottomTopBarKey{
				sidebarCollapsed: dk.BottomSidebarCollapsed,
				maximized:        dk.BottomMaximized,
				tileAll:          dk.BottomTileAll,
				scopeProj:        dk.BottomScopeProject,
				hasFolder:        activeFolder != nil,
				zonesLen:         len(zones),
				bottomLen:        len(bottomList),
				activeZoneID:     azID,
				activeZoneLen:    azLen,
				tearOutLen:       len(m.term.TearOutWindows),
				presetSummary:    m.dockPresetSummary(dk.BottomDefault),
				locale:           i18n.Active(),
			}
		}, func(bk dockBottomTopBarKey) {
			_, bottomList, zones, activeZone, activeFolder := m.dockBottomScopedView()
			scope := m.activeDockScope()

			ui.Row().Key("cws-dock-btm-topbar").Unselectable().Style(mygostyle.Height(30), mygostyle.NoShrink(true), mygostyle.Padding(0, 10), mygostyle.Gap(6), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
				ui.Text(i18n.T("t_codews_dock_bottom_title")).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true))

				m.renderDockSplitLaunchButton(p, "dock-btm-launch", "bottom", &dk.BottomDefault, func(menu *ui.Menu) {
					if activeZone != nil && len(activeZone.PaneIDs) < dockBottomMaxSplitLen {
						azID := activeZone.ID
						m.appendDockBottomSplitMenu(menu, azID)
					}
				})

				ui.Show(func() bool {
					m.dockRev.Track()
					_ = m.termRev.Get()
					_ = m.sidebarRev.Get()
					dir, _, _, _ := m.resolveDockBottomTopBarTarget()
					return dir != ""
				}, func() {
					pathHovered := ui.NewSignal(false)
					pathBtn := ui.ButtonBase().Key("dock-btm-topbar-path").Style(
						mygostyle.Height(22), mygostyle.Padding(0, 7), mygostyle.Radius(5),
						mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MaxWidth(620),
						mygostyle.Align(mygostyle.Center), mygostyle.Gap(5),
						mygostyle.Cursor(mygostyle.CursorPointer),
						mygostyle.Background(func() mygostyle.Color {
							if pathHovered.Get() {
								return p.SurfaceSub
							}
							return p.SurfaceSub.Alpha(0.55)
						}),
						mygostyle.BorderWidth(1),
						mygostyle.BorderColor(func() mygostyle.Color {
							if pathHovered.Get() {
								return p.BorderStrong
							}
							return p.Border.Alpha(0.55)
						}),
					).Label(func() string {
						m.dockRev.Track()
						_ = m.termRev.Get()
						_ = m.sidebarRev.Get()
						dir, _, _, _ := m.resolveDockBottomTopBarTarget()
						return dir
					})
					pathBtn.OnHover(pathHovered.Set)
					pathBtn.Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
						ui.Text(func() string {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.sidebarRev.Get()
							dir, _, _, _ := m.resolveDockBottomTopBarTarget()
							return truncatePathMiddle(dir, 76)
						}).Style(
							mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()),
							mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())),
							mygostyle.TextColor(p.Text), mygostyle.SingleLine(true),
							mygostyle.MinWidth(0),
						).Direction(ui.LeftToRight)
					})
					pathBtn.OnClick(uikit.Action(func() {
						dir, _, _, _ := m.resolveDockBottomTopBarTarget()
						m.copyBottomDirPath(dir)
					}))
					pathBtn.ContextMenu(func(menu *ui.Menu) {
						dir, _, _, pane := m.resolveDockBottomTopBarTarget()
						if dir == "" {
							return
						}
						menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
							m.copyBottomDirPath(dir)
						}))
						menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
							m.openBottomDirInExplorer(dir, pane)
						}))
						menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
							m.openBottomDirInVSCode(dir, pane)
						}))
					})
				})

				ui.Spacer()

				if bk.tearOutLen > 0 {
					fltBtn := ui.ButtonBase().Key("dock-btm-floating-list").Style(
						mygostyle.Height(24), mygostyle.Padding(0, 7), mygostyle.Radius(6),
						mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
						mygostyle.Background(p.AccentSoft), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.AccentBorder),
						mygostyle.Hover(mygostyle.Background(p.CardHover)),
					).Label(i18n.Tf("t_term_floating_count_badge", i18n.Args{"count": bk.tearOutLen}))
					fltBtn.Children(func() {
						ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
						ui.Text(i18n.Tf("t_term_floating_count_badge", i18n.Args{"count": bk.tearOutLen})).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
					})
					fltBtn.Menu(func(menu *ui.Menu) {
						for _, tid := range m.sortedWorkspaceTearOutIDs() {
							idCopy := tid
							title := idCopy
							if entry := m.term.TearOutWindows[idCopy]; entry != nil && entry.Session != nil {
								title = entry.Session.displayTitle()
							}
							menu.Item(title).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(uikit.Action(func() {
								m.FocusWorkspaceTearOutWindow(idCopy)
							}))
						}
						menu.Separator()
						menu.Item(i18n.T("t_term_reattach_all")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
							m.ReattachAllWorkspaceTearOutSessions()
						}))
					})
				}

				uikit.RenderPillButton(p, "dock-btm-toggle-list", uikit.IconSidebar, i18n.T("t_codews_dock_toggle_list"), !bk.sidebarCollapsed, func() {
					dk.BottomSidebarCollapsed = !dk.BottomSidebarCollapsed
					m.saveCodeWorkspaceAsync()
					m.dockRev.Bump()
				})

				maxLbl := i18n.T("t_codews_dock_maximize_bottom")
				maxIcon := uikit.IconMaximize
				if bk.maximized {
					maxLbl = i18n.T("t_codews_dock_restore_bottom")
					maxIcon = uikit.IconBottomPanel
				}
				uikit.RenderPillButton(p, "dock-btm-max", maxIcon, maxLbl, bk.maximized, func() {
					dk.BottomMaximized = !dk.BottomMaximized
					m.saveCodeWorkspaceAsync()
					m.dockRev.Bump()
				})

				moreBtn := ui.ButtonBase().Key("dock-btm-more").Style(
					mygostyle.Height(24), mygostyle.Padding(0, 7), mygostyle.Radius(6),
					mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					mygostyle.Background(p.SurfaceSub.Alpha(0.72)),
					mygostyle.Hover(mygostyle.Background(p.SurfaceSub)),
				).Label(i18n.T("t_codews_toolbar_more"))
				moreBtn.Children(func() {
					ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.TextSecondary), mygostyle.NoShrink(true))
					ui.Text(i18n.T("t_codews_toolbar_more")).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.SingleLine(true))
				})
				moreBtn.Menu(func(menu *ui.Menu) {
					if len(zones) > 1 {
						menu.Item(i18n.T("t_codews_dock_show_all")).Icon(uikit.MenuIconForSVG(uikit.IconGrid)).Checked(dk.BottomTileAll).OnClick(m.dockRev.Action(func() {
							dk.BottomTileAll = !dk.BottomTileAll
							m.saveCodeWorkspaceAsync()
						}))
					}
					if activeFolder != nil {
						menu.Item(i18n.T("t_codews_dock_scope_proj_short")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).Checked(dk.BottomScopeProject).OnClick(m.dockRev.Action(func() {
							dk.BottomScopeProject = !dk.BottomScopeProject
							dk.BottomTileAll = false
							m.saveCodeWorkspaceAsync()
						}))
					}
					if len(bottomList) > 0 {
						menu.Separator()
						menu.Item(i18n.T("t_codews_mt_batch_close_exited")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(uikit.Action(func() {
							m.CloseExitedWorkspaceTerminalsForScope(scope)
						}))
						menu.Item(i18n.T("t_codews_dock_close_bottom")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
							m.requestCloseDockBottom()
						}))
					}
				})

				hideBtn := ui.ButtonBase().Key("dock-btm-collapse").Style(
					uikit.SizeAttr(22, 22), mygostyle.Radius(5), mygostyle.Align(mygostyle.Center),
					mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					mygostyle.Hover(mygostyle.Background(p.SurfaceSub)),
				).Label(i18n.T("t_codews_dock_hide_bottom"))
				hideBtn.Children(func() {
					ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.TextMuted))
				})
				hideBtn.OnClick(m.dockRev.Action(func() {
					dk.BottomCollapsed = true
					dk.BottomMaximized = false
					m.saveCodeWorkspaceAsync()
				}))
			})
		})

		// 主体行：左侧全宽终端内容区（当前区单终端或分屏并排）+ 右侧可左右拖宽与收起的 VS Code 树状终端区列表
		ui.Row().Key("cws-dock-btm-body").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Align(mygostyle.Stretch)).Children(func() {
			renderBottomMain := func() {
				ui.DynamicOn(func() bool {
					m.dockRev.Track()
					_ = m.termRev.Get()
					_ = m.sidebarRev.Get()
					_, bottomList, zones, activeZone, _ := m.dockBottomScopedView()
					return len(m.dockBottomDisplayPanes(bottomList, zones, activeZone)) == 0
				}, func(empty bool) {
				if empty {
					type dockBottomEmptyKey struct {
						projFiltered   bool
						scopeName      string
						allWSBottomCnt int
						presetSummary  string
						locale         string
					}
					ui.DynamicOn(func() dockBottomEmptyKey {
						m.dockRev.Track()
						_ = m.termRev.Get()
						_ = m.sidebarRev.Get()
						allWSBottom, _, _, _, _ := m.dockBottomScopedView()
						scope := m.activeDockScope()
						return dockBottomEmptyKey{
							projFiltered:   scope.Active,
							scopeName:      scope.DisplayName,
							allWSBottomCnt: len(allWSBottom),
							presetSummary:  m.dockPresetSummary(dk.BottomDefault),
							locale:         i18n.Active(),
						}
					}, func(ek dockBottomEmptyKey) {
						ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(10), mygostyle.Padding(20)).Children(func() {
							ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(26, 26), mygostyle.TextColor(p.TextMuted))
							if ek.projFiltered && ek.allWSBottomCnt > 0 {
								ui.Text(i18n.Tf("t_codews_dock_proj_empty_title", i18n.Args{"name": ek.scopeName})).
									Style(mygostyle.FontSize(p.FS(13.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
								ui.Text(i18n.Tf("t_codews_dock_proj_empty_desc", i18n.Args{"count": ek.allWSBottomCnt})).
									Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.TextSecondary))
								ui.Row().Style(mygostyle.Gap(8), mygostyle.Wrap(true), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center)).Children(func() {
									uikit.RenderPrimaryAction(p, "dock-btm-empty-launch", uikit.IconPlus, i18n.T("t_codews_dock_launch_bottom"), func() {
										m.launchDockPresetTerminal("bottom")
									})
									uikit.RenderPillButton(p, "dock-btm-empty-show-ws", uikit.IconLayers,
										i18n.Tf("t_codews_dock_scope_switch_ws_btn", i18n.Args{"count": ek.allWSBottomCnt}), false, func() {
											dk.BottomScopeProject = false
											m.saveCodeWorkspaceAsync()
											m.dockRev.Bump()
										})
								})
							} else {
								ui.Text(i18n.T("t_codews_dock_bottom_empty_title")).Style(mygostyle.FontSize(p.FS(13.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Text))
								ui.Text(i18n.Tf("t_codews_dock_bottom_empty_desc", i18n.Args{"preset": ek.presetSummary})).
									Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.TextColor(p.TextSecondary))
								uikit.RenderPrimaryAction(p, "dock-btm-empty-launch", uikit.IconPlus, i18n.T("t_codews_dock_launch_bottom"), func() {
									m.launchDockPresetTerminal("bottom")
								})
							}
						})
					})
					return
				}

				ui.Row().Key("cws-dock-btm-horiz").Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Height(mygostyle.Fill), mygostyle.Align(mygostyle.Stretch)).Children(func() {
					ui.For(func() []string {
						m.dockRev.Track()
						_ = m.termRev.Get()
						_ = m.sidebarRev.Get()
						_, bottomList, zones, activeZone, _ := m.dockBottomScopedView()
						panes := m.dockBottomDisplayPanes(bottomList, zones, activeZone)
						ids := make([]string, 0, len(panes))
						for _, s := range panes {
							if s != nil {
								ids = append(ids, s.ID)
							}
						}
						return ids
					}, func(id string) string { return id }, func(paneHostID string) {
						ui.Show(func() bool {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.sidebarRev.Get()
							_, bottomList, zones, activeZone, _ := m.dockBottomScopedView()
							panes := m.dockBottomDisplayPanes(bottomList, zones, activeZone)
							return len(panes) > 1 && panes[0] != nil && panes[0].ID != paneHostID
						}, func() {
							ui.Box().Style(mygostyle.Width(1), mygostyle.Height(mygostyle.Fill), mygostyle.Background(p.Divider), mygostyle.NoShrink(true))
						})

						paneCol := ui.Column().Key("dock-btm-pane-"+paneHostID).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Height(mygostyle.Fill), mygostyle.Background(m.activeTerminalBackground(p.Dark)), mygostyle.Overflow(mygostyle.Clip))
						paneCol.OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind != ui.PointerPress {
								return
							}
							uikit.Action(func() {
								sCopy := m.workspaceFindSessionByID(paneHostID)
								if sCopy == nil {
									return
								}
								_, _, activeSub := m.cardTabSessions(sCopy)
								if activeSub == nil {
									activeSub = sCopy
								}
								changed := activeSub.NeedsAttention || activeSub.Activity == "attention"
								ownerZone := m.findDockBottomZoneByPane(sCopy.ID)
								if ownerZone != nil {
									if m.codeWS.DockActiveBottomZoneID != ownerZone.ID || ownerZone.ActivePaneID != sCopy.ID {
										changed = true
									}
									m.codeWS.DockActiveBottomZoneID = ownerZone.ID
									ownerZone.ActivePaneID = sCopy.ID
									if af := m.activeCodeFolder(); af != nil {
										m.recordDockBottomActiveZone(af.ID, ownerZone.ID)
									}
								}
								if af := m.activeCodeFolder(); af != nil {
									m.recordDockActiveSide(af.ID, "bottom")
								}
								if m.codeWS.DockFocusedBottomID != sCopy.ID || m.codeWS.ActiveTermID != activeSub.ID || m.term.ActiveSessionID != activeSub.ID {
									changed = true
									m.codeWS.DockFocusedBottomID = sCopy.ID
									m.codeWS.ActiveTermID = activeSub.ID
									m.term.ActiveSessionID = activeSub.ID
								}
								if ap := activeSub.activePane(); ap != nil && ap.Term != nil {
									ap.ViewHandle.Focus()
								}
								m.markSessionSeen(activeSub)
								if changed {
									m.bumpTerminalFocusChange()
								} else {
									uikit.MarkScopedUpdate()
								}
							})()
						})
						paneCol.Children(func() {
							ui.Box().Style(
								mygostyle.Width(mygostyle.Fill), mygostyle.Height(2), mygostyle.NoShrink(true),
								mygostyle.Background(func() mygostyle.Color {
									m.dockRev.Track()
									_ = m.termRev.Get()
									if m.codeWS.DockFocusedBottomID == paneHostID {
										return p.Accent
									}
									if s := m.workspaceFindSessionByID(paneHostID); s != nil && m.cardHasExplicitAlert(s) {
										return p.Warning.Alpha(0.75)
									}
									return mygostyle.Transparent
								}),
							)

							resolveBtmPane := func() (*embeddedTermSession, []*embeddedTermSession, *embeddedTermSession) {
								sCopy := m.workspaceFindSessionByID(paneHostID)
								if sCopy == nil {
									return nil, nil, nil
								}
								tabs, _, activeSub := m.cardTabSessions(sCopy)
								if activeSub == nil {
									activeSub = sCopy
								}
								return sCopy, tabs, activeSub
							}

							btmHdr := ui.Row().Key("dock-btm-hdr-"+paneHostID).Unselectable().Style(
								mygostyle.Height(func() float32 {
									m.termRev.Track()
									_ = m.dockRev.Get()
									_, tabs, activeSub := resolveBtmPane()
									if len(tabs) > 1 {
										return 30
									}
									if activeSub != nil && !m.renamingWorkspaceTermAt(activeSub.ID, termRenameCard) {
										if resolveBottomSessionDisplay(activeSub).Command != "" {
											return 38
										}
									}
									return 26
								}),
								mygostyle.NoShrink(true), mygostyle.Padding(0, 7), mygostyle.Gap(5),
								mygostyle.Align(mygostyle.Center), mygostyle.Background(p.Card),
							)
							btmHdr.ContextMenu(func(menu *ui.Menu) {
								sCopy, tabs, activeSub := resolveBtmPane()
								if sCopy == nil {
									return
								}
								dispMeta := resolveBottomSessionDisplay(activeSub)
								if dispMeta.FullDir != "" {
									menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
										m.copyBottomDirPath(dispMeta.FullDir)
									}))
									menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
										m.openBottomDirInExplorer(dispMeta.FullDir, dispMeta.Pane)
									}))
									menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
										m.openBottomDirInVSCode(dispMeta.FullDir, dispMeta.Pane)
									}))
									menu.Separator()
								}
								ownerZone := m.findDockBottomZoneByPane(sCopy.ID)
								ownerZoneID := ""
								canUnsplit := false
								canSplitHere := false
								if ownerZone != nil {
									ownerZoneID = ownerZone.ID
									canUnsplit = len(ownerZone.PaneIDs) > 1
									canSplitHere = len(ownerZone.PaneIDs) < dockBottomMaxSplitLen
								}
								if canSplitHere {
									m.appendDockBottomSplitMenu(menu, ownerZoneID)
								}
								if canUnsplit {
									menu.Item(i18n.T("t_codews_dock_unsplit_menu")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
										m.unsplitDockBottomPane(sCopy.ID)
									}))
									menu.Item(i18n.T("t_codews_dock_unsplit_all_menu")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
										m.unsplitAllDockBottomZone(ownerZoneID)
									}))
								}
								m.appendDockBottomMergeMenu(menu, sCopy.ID, ownerZoneID)
								menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(uikit.Action(func() {
									if activeSub != nil {
										_ = m.TearOutWorkspaceSession(activeSub.ID, true, false)
									}
								}))
								menu.Submenu(i18n.T("t_codews_dock_card_add_subtab"), func(sub *ui.Menu) {
									defLbl := i18n.Tf("t_codews_menu_open_default_fmt", i18n.Args{"preset": m.dockPresetSummary(dk.BottomDefault)})
									sub.Item(defLbl).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
										m.launchCardSubTab(sCopy, dk.BottomDefault.Target, dk.BottomDefault.AgentID, "", "")
									}))
									sub.Separator()
									m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
										m.launchCardSubTab(sCopy, target, agentID, "", "")
									})
								}).Icon(uikit.MenuIconForSVG(uikit.IconPlus))
								menu.Item(i18n.T("t_codews_mt_rename_term")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
									m.beginRenameWorkspaceTermAt(activeSub, termRenameCard)
								}))
								menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
									m.copyEmbeddedSessionAllText(activeSub)
								}))
								menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
									if activeSub != nil {
										m.pasteEmbeddedTerminalClipboardImageChoosePath(activeSub.activePane())
									}
								}))
								menu.Separator()
								menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
									if len(tabs) > 1 {
										m.requestCloseCardGroupSessions(sCopy.ID)
									} else {
										m.closeTerminalSession(activeSub.ID)
										m.syncCardTabGroups()
										m.ensureDockSynced()
									}
								}))
							})
							{
								btmCtx := ui.Current()
								draggingOut := false
								btmHdr.OnPointer(func(ev ui.PointerEvent) {
									switch ev.Kind {
									case ui.PointerPress:
										if ev.Button == 0 && ev.Clicks == 1 {
											draggingOut = true
										}
									case ui.PointerMove:
										if draggingOut && isPointerOutsideWindow(ev, btmCtx) {
											draggingOut = false
											_, _, activeSub := resolveBtmPane()
											if activeSub != nil {
												uikit.Action(func() {
													_ = m.TearOutWorkspaceSession(activeSub.ID, true, true)
												})()
											}
										}
									case ui.PointerRelease:
										draggingOut = false
									}
								})
							}
							btmHdr.Children(func() {
								ui.Box().Style(
									uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.NoShrink(true),
									mygostyle.Background(func() mygostyle.Color {
										m.termRev.Track()
										_ = m.dockRev.Get()
										_, _, activeSub := resolveBtmPane()
										return m.workspaceTerminalStatusDot(p, activeSub)
									}),
								)
								ui.DynamicOn(func() bool {
									m.termRev.Track()
									_ = m.dockRev.Get()
									_, tabs, _ := resolveBtmPane()
									return len(tabs) > 1
								}, func(multi bool) {
									if multi {
										if sCopy := m.workspaceFindSessionByID(paneHostID); sCopy != nil {
											m.renderCardHeaderTabArea(p, "dock-btm-"+paneHostID, sCopy, func(tid string) {
												m.closeTerminalSession(tid)
												m.syncCardTabGroups()
												m.ensureDockSynced()
											})
										}
										return
									}
									type btmSingleHdrKey struct {
										activeSubID string
										renaming    bool
										locale      string
									}
									ui.DynamicOn(func() btmSingleHdrKey {
										m.termRev.Track()
										_ = m.dockRev.Get()
										sCopy, _, activeSub := resolveBtmPane()
										if sCopy == nil || activeSub == nil {
											return btmSingleHdrKey{}
										}
										return btmSingleHdrKey{
											activeSubID: activeSub.ID,
											renaming:    m.renamingWorkspaceTermAt(activeSub.ID, termRenameCard),
											locale:      i18n.Active(),
										}
									}, func(sk btmSingleHdrKey) {
										if sk.activeSubID == "" {
											return
										}
										sid := sk.activeSubID
										activeSub := m.workspaceFindSessionByID(sid)
										if activeSub == nil {
											return
										}
										if sk.renaming {
											m.renderInlineRenameTermInput(p, "dock-btm-rn-"+sid, activeSub, p.FS(11))
										} else {
											titleBtn := ui.Column().Key("dock-btm-title-"+sid).Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(1), mygostyle.Cursor(mygostyle.CursorPointer))
											titleBtn.Children(func() {
												ui.Text(func() string {
													m.termRev.Track()
													_ = m.dockRev.Get()
													cur := m.workspaceFindSessionByID(sid)
													return resolveBottomSessionDisplay(cur).primaryHeaderLine(cur, 64)
												}).Style(
													mygostyle.FontSize(p.FS(11)), mygostyle.Font(p.Mono()),
													mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
													mygostyle.TextColor(p.Text), mygostyle.SingleLine(true),
												).Direction(ui.LeftToRight)
												ui.Show(func() bool {
													m.termRev.Track()
													_ = m.dockRev.Get()
													return resolveBottomSessionDisplay(m.workspaceFindSessionByID(sid)).Command != ""
												}, func() {
													ui.Text(func() string {
														m.termRev.Track()
														_ = m.dockRev.Get()
														return resolveBottomSessionDisplay(m.workspaceFindSessionByID(sid)).secondaryCommandLine(72)
													}).Style(
														mygostyle.FontSize(p.FS(9.5)), mygostyle.Font(p.Mono()),
														mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())),
														mygostyle.TextColor(func() mygostyle.Color {
															m.termRev.Track()
															_ = m.dockRev.Get()
															if resolveBottomSessionDisplay(m.workspaceFindSessionByID(sid)).CmdRunning {
																return p.Accent
															}
															return p.TextMuted
														}),
														mygostyle.SingleLine(true),
													).Direction(ui.LeftToRight)
												})
											})
											titleCtx := ui.Current()
											titleDraggingOut := false
											titleBtn.OnPointer(func(ev ui.PointerEvent) {
												switch ev.Kind {
												case ui.PointerPress:
													if ev.Button == 0 && ev.Clicks >= 2 {
														titleDraggingOut = false
														uikit.Action(func() {
															if cur := m.workspaceFindSessionByID(sid); cur != nil {
																m.beginRenameWorkspaceTermAt(cur, termRenameCard)
															}
														})()
													} else if ev.Button == 0 && ev.Clicks == 1 {
														titleDraggingOut = true
													}
												case ui.PointerMove:
													if titleDraggingOut && isPointerOutsideWindow(ev, titleCtx) {
														titleDraggingOut = false
														uikit.Action(func() {
															_ = m.TearOutWorkspaceSession(sid, true, true)
														})()
													}
												case ui.PointerRelease, ui.PointerCancel:
													titleDraggingOut = false
												}
											})
										}
										ui.Show(func() bool {
											m.termRev.Track()
											_ = m.dockRev.Get()
											sCopy, _, _ := resolveBtmPane()
											return sCopy != nil && m.cardHasExplicitAlert(sCopy) && m.codeWS.DockFocusedBottomID != sCopy.ID
										}, func() {
											m.renderGentleAlertTag(p)
										})
									})
								})

								type dockBtmBadgesKey struct {
									badgesHash uint64
									locale     string
								}
								ui.DynamicOn(func() dockBtmBadgesKey {
									m.termRev.Track()
									_ = m.dockRev.Get()
									_, _, activeSub := resolveBtmPane()
									return dockBtmBadgesKey{badgesHash: m.hashSessionBadges(activeSub), locale: i18n.Active()}
								}, func(_ dockBtmBadgesKey) {
									if _, _, activeSub := resolveBtmPane(); activeSub != nil {
										m.renderSessionStatusBadges(p, activeSub)
									}
								})
								ui.Show(func() bool {
									m.termRev.Track()
									_ = m.dockRev.Get()
									_, tabs, _ := resolveBtmPane()
									return len(tabs) == 1
								}, func() {
									if sCopy := m.workspaceFindSessionByID(paneHostID); sCopy != nil {
										m.renderCardAddSubTabButton(p, "dock-btm-s-"+paneHostID, sCopy)
									}
								})
								paneSplitMenuOpen := ui.NewSignal(false)
								ui.Show(func() bool {
									m.termRev.Track()
									_ = m.dockRev.Get()
									ownerZone := m.findDockBottomZoneByPane(paneHostID)
									return (ownerZone != nil && len(ownerZone.PaneIDs) < dockBottomMaxSplitLen) || paneSplitMenuOpen.Get()
								}, func() {
									m.renderMiniSplitEnvBtn(p, "dock-p-sp-"+paneHostID, func() string {
										if oz := m.findDockBottomZoneByPane(paneHostID); oz != nil {
											return oz.ID
										}
										return ""
									}, true, paneSplitMenuOpen)
								})
								ui.Show(func() bool {
									m.termRev.Track()
									_ = m.dockRev.Get()
									ownerZone := m.findDockBottomZoneByPane(paneHostID)
									return ownerZone != nil && len(ownerZone.PaneIDs) > 1
								}, func() {
									renderMiniPaneBtn(p, "dock-p-un-"+paneHostID, uikit.IconExternalLink, i18n.T("t_codews_dock_unsplit_pane"), func() {
										m.unsplitDockBottomPane(paneHostID)
									})
								})
								renderMiniPaneBtn(p, "dock-p-fl-"+paneHostID, uikit.IconMonitor, i18n.T("t_term_act_tear_out"), func() {
									_, _, activeSub := resolveBtmPane()
									if activeSub != nil {
										_ = m.TearOutWorkspaceSession(activeSub.ID, true, false)
									}
								})
								cls := ui.ButtonBase().Key("dock-p-cls-"+paneHostID).Style(
									uikit.SizeAttr(18, 18), mygostyle.Radius(4), mygostyle.Align(mygostyle.Center),
									mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer),
									mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
								).Label(i18n.T("t_common_close"))
								cls.Children(func() {
									ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
								})
								cls.OnClick(uikit.Action(func() {
									sCopy, tabs, activeSub := resolveBtmPane()
									if sCopy == nil {
										return
									}
									if len(tabs) > 1 {
										m.requestCloseCardGroupSessionsAt(sCopy.ID, cls.Bounds())
									} else if activeSub != nil {
										m.closeTerminalSession(activeSub.ID)
										m.syncCardTabGroups()
										m.ensureDockSynced()
									}
								}))
							})

							ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0)).Children(func() {
								ui.DynamicOn(func() string {
									m.dockRev.Track()
									_ = m.termRev.Get()
									sCopy := m.workspaceFindSessionByID(paneHostID)
									if sCopy == nil {
										return ""
									}
									_, _, activeSub := m.cardTabSessions(sCopy)
									if activeSub == nil {
										activeSub = sCopy
									}
									return activeSub.ID
								}, func(subID string) {
									sub := m.workspaceFindSessionByID(subID)
									if sub == nil {
										return
									}
									m.renderTerminalSplitNode(p, sub, sub.Root)
								})
							})
						})
					})
				})
			})
			}

			// 右侧可左右拖宽与收起的 VS Code 终端区树状列表（匹配 VS Code 默认右侧位置）
			renderRightZones := func() {
				ui.Column().Key("cws-dock-right-zones").Style(mygostyle.Width(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.Height(mygostyle.Fill), mygostyle.Background(p.Rail)).Children(func() {
					ui.Row().Unselectable().Style(mygostyle.Height(28), mygostyle.NoShrink(true), mygostyle.Padding(0, 8), mygostyle.Gap(5), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Text(i18n.T("t_codews_dock_zones_list_title")).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.TextSecondary), mygostyle.Grow(1), mygostyle.SingleLine(true))
						ui.Text(func() string {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.sidebarRev.Get()
							_, _, zones, _, _ := m.dockBottomScopedView()
							return fmt.Sprintf("%d", len(zones))
						}).Style(mygostyle.FontSize(p.FS(10)), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true))
						renderMiniPaneBtn(p, "dock-zlist-clx", uikit.IconTrash, i18n.T("t_codews_mt_batch_close_exited"), func() {
							m.CloseExitedWorkspaceTerminals("")
						})
						renderMiniPaneBtn(p, "dock-zlist-add", uikit.IconPlus, i18n.T("t_codews_dock_new_zone"), func() {
							m.launchDockPresetTerminal("bottom")
						})
					})

					ui.Show(func() bool {
						m.dockRev.Track()
						_ = m.termRev.Get()
						_ = m.sidebarRev.Get()
						_, _, zones, _, _ := m.dockBottomScopedView()
						return len(zones) >= 4 || m.codeWS.TermFilter != ""
					}, func() {
						zFilterSig := uikit.BindString(&m.codeWS.TermFilter, func(string) {
							m.dockRev.Bump()
						})
						ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Padding(4, 6), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Row().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(23), mygostyle.Padding(0, 6), mygostyle.Gap(4), mygostyle.Radius(5), mygostyle.Background(p.Input), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border), mygostyle.Align(mygostyle.Center)).Children(func() {
								ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(10.5, 10.5), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
								ui.TextInputBase(zFilterSig).
									Placeholder(i18n.T("t_codews_mt_filter_placeholder")).Key("dock-zlist-flt").
									Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.FontSize(p.FS(10.5)), mygostyle.TextColor(p.Text)).
									Label(i18n.T("t_codews_mt_filter_placeholder"))
								ui.Show(func() bool { return zFilterSig.Get() != "" }, func() {
									clr := ui.ButtonBase().Key("dock-zlist-fclr").Style(uikit.SizeAttr(14, 14), mygostyle.Radius(99), mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer)).Label(i18n.T("t_common_clear"))
									clr.Children(func() {
										ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9, 9), mygostyle.TextColor(p.TextMuted))
									})
									clr.OnClick(m.dockRev.Action(func() {
										m.codeWS.TermFilter = ""
										zFilterSig.Set("")
									}))
								})
							})
						})
					})

					ui.ScrollView().Style(mygostyle.Grow(1), mygostyle.MinHeight(0)).Children(func() {
						type dockZoneSnapItem struct {
							zone        *dockBottomZone
							isActive    bool
							paneIDs     []string
							panePosByID map[string]int
							firstPaneID string
							firstSess   *embeddedTermSession
							hasMerge    bool
						}
						type dockRightZonesSnap struct {
							zoneCount int
							zoneIDs   []string
							focusedID string
							byZoneID  map[string]dockZoneSnapItem
							sessByID  map[string]*embeddedTermSession
						}
						type dockZoneRowViewState struct {
							isActive   bool
							isFocused  bool
							isFirst    bool
							isLast     bool
							paneCount  int
							hasMerge   bool
							hasAlert   bool
							tabCount   int
							primary    string
							secondary  string
							cmdRunning bool
							dotColor   mygostyle.Color
						}
						// 右侧区列表结构快照仅随 dockRev/sidebarRev（有过滤词时含 termRev）计算一次，
						// 彻底避免每个行/子行属性闭包重复扫描全部区与会话列表。
						zonesMemo := ui.NewMemoFunc(func() *dockRightZonesSnap {
							m.dockRev.Track()
							_ = m.sidebarRev.Get()
							if m.codeWS.TermFilter != "" {
								_ = m.termRev.Get()
							}
							_, _, zones, activeZone, _ := m.dockBottomScopedView()
							sessMap := make(map[string]*embeddedTermSession, len(m.term.Sessions))
							for _, s := range m.term.Sessions {
								if s != nil && s.ID != "" {
									sessMap[s.ID] = s
								}
							}
							snap := &dockRightZonesSnap{
								zoneCount: len(zones),
								zoneIDs:   make([]string, 0, len(zones)),
								focusedID: m.codeWS.DockFocusedBottomID,
								byZoneID:  make(map[string]dockZoneSnapItem, len(zones)),
								sessByID:  sessMap,
							}
							for _, z := range zones {
								if z == nil || len(z.PaneIDs) == 0 {
									continue
								}
								if m.codeWS.TermFilter != "" {
									var zSess []*embeddedTermSession
									for _, pid := range z.PaneIDs {
										if s := sessMap[pid]; s != nil {
											zSess = append(zSess, s)
										}
									}
									if len(m.filterSessionsByQuery(zSess, m.codeWS.TermFilter)) == 0 {
										continue
									}
								}
								pids := make([]string, 0, len(z.PaneIDs))
								posMap := make(map[string]int, len(z.PaneIDs))
								for _, pid := range z.PaneIDs {
									if sessMap[pid] != nil {
										posMap[pid] = len(pids)
										pids = append(pids, pid)
									}
								}
								if len(pids) == 0 {
									continue
								}
								hasMerge := false
								for _, oz := range zones {
									if oz != nil && oz.ID != z.ID && len(oz.PaneIDs) < dockBottomMaxSplitLen {
										hasMerge = true
										break
									}
								}
								snap.zoneIDs = append(snap.zoneIDs, z.ID)
								snap.byZoneID[z.ID] = dockZoneSnapItem{
									zone:        z,
									isActive:    activeZone != nil && activeZone.ID == z.ID,
									paneIDs:     pids,
									panePosByID: posMap,
									firstPaneID: pids[0],
									firstSess:   sessMap[pids[0]],
									hasMerge:    hasMerge,
								}
							}
							return snap
						}, func(_, _ *dockRightZonesSnap) bool { return false })

						resolvePaneDispUntracked := func(paneID string) (*embeddedTermSession, *embeddedTermSession, bottomSessionDisplay) {
							s := m.workspaceFindSessionByID(paneID)
							if s == nil {
								return nil, nil, bottomSessionDisplay{}
							}
							_, _, dispSess := m.cardTabSessions(s)
							if dispSess == nil {
								dispSess = s
							}
							return s, dispSess, resolveBottomSessionDisplay(dispSess)
						}

						ui.Column().Style(mygostyle.Padding(6), mygostyle.Gap(4)).Children(func() {
							ui.Show(func() bool {
								return zonesMemo.Get().zoneCount == 0
							}, func() {
								ui.Column().Style(mygostyle.Padding(12, 6), mygostyle.Gap(4)).Children(func() {
									ui.Text(i18n.T("t_codews_dock_bottom_empty_menu")).Style(mygostyle.FontSize(p.FS(11)), mygostyle.TextColor(p.TextMuted))
								})
							})

							// 按区 ID 持久键控的 ui.For + 响应式两行（路径为主、命令为辅），每行独立 Memo 值相等短路。
							ui.For(func() []string {
								return zonesMemo.Get().zoneIDs
							}, func(id string) string { return id }, func(zoneID string) {
								zID := zoneID
								ui.DynamicOn(func() bool {
									item, ok := zonesMemo.Get().byZoneID[zID]
									return ok && len(item.paneIDs) > 1
								}, func(isSplit bool) {
									if !isSplit {
										firstPaneIDUntracked := func() string {
											snap := ui.Untrack(func() *dockRightZonesSnap { return zonesMemo.Get() })
											if item, ok := snap.byZoneID[zID]; ok {
												return item.firstPaneID
											}
											return ""
										}
										rowMemo := ui.NewMemo(func() dockZoneRowViewState {
											snap := zonesMemo.Get()
											m.termRev.Track()
											item, ok := snap.byZoneID[zID]
											if !ok || item.firstSess == nil {
												return dockZoneRowViewState{dotColor: p.TextMuted}
											}
											tabCount, dispSess, hasAlert := m.cardTabSummary(item.firstSess, snap.sessByID)
											if dispSess == nil {
												dispSess = item.firstSess
											}
											meta := resolveBottomSessionDisplay(dispSess)
											return dockZoneRowViewState{
												isActive:   item.isActive,
												paneCount:  len(item.paneIDs),
												hasMerge:   item.hasMerge,
												hasAlert:   hasAlert,
												tabCount:   tabCount,
												primary:    meta.primaryZoneLine(dispSess),
												secondary:  meta.secondaryZoneLine(),
												cmdRunning: meta.CmdRunning,
												dotColor:   m.workspaceTerminalStatusDot(p, dispSess),
											}
										})
										rowHovered := ui.NewSignal(false)
										splitMenuOpen := ui.NewSignal(false)
										mergeMenuOpen := ui.NewSignal(false)
										row := ui.Row().Key("dock-zrow-"+zID).Style(
											mygostyle.Width(mygostyle.Fill), mygostyle.Height(40), mygostyle.Padding(0, 6),
											mygostyle.Gap(5), mygostyle.Radius(6), mygostyle.Align(mygostyle.Center),
											mygostyle.Cursor(mygostyle.CursorPointer),
											mygostyle.Background(func() mygostyle.Color {
												rs := rowMemo.Get()
												if rs.isActive {
													return p.AccentSoft
												}
												if rowHovered.Get() || splitMenuOpen.Get() || mergeMenuOpen.Get() {
													return p.CardHover
												}
												if rs.hasAlert {
													return p.WarningSoft.Alpha(0.65)
												}
												return mygostyle.Transparent
											}),
										)
										row.OnHover(rowHovered.Set)

										row.Children(func() {
											ui.Box().Style(
												uikit.SizeAttr(2.5, 22), mygostyle.Radius(99), mygostyle.NoShrink(true),
												mygostyle.Background(func() mygostyle.Color {
													if rowMemo.Get().isActive {
														return p.Accent
													}
													return mygostyle.Transparent
												}),
											)
											ui.Box().Style(
												uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.NoShrink(true),
												mygostyle.Background(func() mygostyle.Color { return rowMemo.Get().dotColor }),
											)
											ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(1)).Children(func() {
												ui.Text(func() string {
													return rowMemo.Get().primary
												}).Style(
													mygostyle.FontSize(p.FS(11)), mygostyle.Font(p.Mono()),
													mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
													mygostyle.TextColor(p.Text), mygostyle.SingleLine(true),
												).Direction(ui.LeftToRight)
												ui.Show(func() bool {
													return rowMemo.Get().secondary != ""
												}, func() {
													ui.Text(func() string {
														return rowMemo.Get().secondary
													}).Style(
														mygostyle.FontSize(p.FS(9.5)), mygostyle.Font(p.Mono()),
														mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())),
														mygostyle.TextColor(func() mygostyle.Color {
															if rowMemo.Get().cmdRunning {
																return p.Accent
															}
															return p.TextMuted
														}),
														mygostyle.SingleLine(true),
													).Direction(ui.LeftToRight)
												})
											})
											ui.Show(func() bool {
												return rowMemo.Get().tabCount > 1
											}, func() {
												ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.Background(p.AccentSoft), mygostyle.NoShrink(true)).Children(func() {
													ui.Text(func() string {
														return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": rowMemo.Get().tabCount})
													}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
												})
											})
											ui.Show(func() bool {
												rs := rowMemo.Get()
												return rs.hasAlert && !rs.isActive
											}, func() {
												ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
											})
											ui.Show(func() bool {
												return rowMemo.Get().isActive || rowHovered.Get() || splitMenuOpen.Get() || mergeMenuOpen.Get()
											}, func() {
												ui.Row().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(2), mygostyle.NoShrink(true)).Children(func() {
													m.renderMiniSplitEnvBtn(p, "dock-zrow-sp-"+zID, func() string { return zID }, false, splitMenuOpen)
													ui.Show(func() bool {
														return rowMemo.Get().hasMerge || mergeMenuOpen.Get()
													}, func() {
														mgBtn := ui.ButtonBase().Key("dock-zrow-mg-"+zID).Style(
															uikit.SizeAttr(18, 18), mygostyle.Radius(4),
															mygostyle.Align(mygostyle.Center), mygostyle.Justify(mygostyle.Center),
															mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
															mygostyle.Hover(mygostyle.Background(p.SurfaceSub)),
														).Label(i18n.T("t_codews_dock_merge_into_menu"))
														mgBtn.Children(func() {
															ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.TextSecondary))
														})
														mgBtn.PopoverMenuButton(func(menu *ui.Menu) {
															pid := firstPaneIDUntracked()
															for _, tz := range m.dockBottomMergeTargets(zID) {
																tzID := tz.ID
																menu.Item(m.dockBottomZoneSummaryLabel(tz)).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
																	if pid != "" {
																		m.mergeDockBottomPaneIntoZone(pid, tzID)
																	}
																}))
															}
														}, ui.PopoverMenuButtonOptions{Open: mergeMenuOpen})
													})
													var clBtn ui.Element
													clBtn = renderMiniPaneBtn(p, "dock-zrow-cl-"+zID, uikit.IconClose, i18n.T("t_common_close"), func() {
														if pid := firstPaneIDUntracked(); pid != "" {
															m.requestCloseCardGroupSessionsAt(pid, clBtn.Bounds())
														}
													})
												})
											})
										})
										row.OnClick(uikit.Action(func() {
											if pid := firstPaneIDUntracked(); pid != "" {
												m.selectDockBottomPane(zID, pid)
											}
										}))
										row.ContextMenu(func(menu *ui.Menu) {
											pid := firstPaneIDUntracked()
											_, dispSess, meta := resolvePaneDispUntracked(pid)
											if meta.FullDir != "" {
												menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
													m.copyBottomDirPath(meta.FullDir)
												}))
												menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
													m.openBottomDirInExplorer(meta.FullDir, meta.Pane)
												}))
												menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
													m.openBottomDirInVSCode(meta.FullDir, meta.Pane)
												}))
												menu.Separator()
											}
											m.appendDockBottomSplitMenu(menu, zID)
											if pid != "" {
												m.appendDockBottomMergeMenu(menu, pid, zID)
											}
											if dispSess != nil {
												menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(uikit.Action(func() {
													_ = m.TearOutWorkspaceSession(dispSess.ID, true, false)
												}))
												menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
													m.copyEmbeddedSessionAllText(dispSess)
												}))
												menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
													m.pasteEmbeddedTerminalClipboardImageChoosePath(dispSess.activePane())
												}))
											}
											menu.Separator()
											menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
												if pid != "" {
													m.requestCloseCardGroupSessions(pid)
												}
											}))
										})
										return
									}

									// 多分屏终端组：分组边框 + 左侧树状连接线 + 响应式两行路径/命令
									groupBox := ui.Column().Key("dock-zgrp-"+zID).Style(
										mygostyle.Width(mygostyle.Fill), mygostyle.Radius(7), mygostyle.Padding(3), mygostyle.Gap(1),
										mygostyle.Background(func() mygostyle.Color {
											if item, ok := zonesMemo.Get().byZoneID[zID]; ok && item.isActive {
												return p.CardSelected.Alpha(0.7)
											}
											return p.Card
										}),
										mygostyle.BorderWidth(func() float32 {
											if item, ok := zonesMemo.Get().byZoneID[zID]; ok && item.isActive {
												return 1.2
											}
											return 1
										}),
										mygostyle.BorderColor(func() mygostyle.Color {
											if item, ok := zonesMemo.Get().byZoneID[zID]; ok && item.isActive {
												return p.AccentBorder
											}
											return p.Border
										}),
									)
									groupBox.Children(func() {
										ui.For(func() []string {
											if item, ok := zonesMemo.Get().byZoneID[zID]; ok {
												return item.paneIDs
											}
											return nil
										}, func(id string) string { return id }, func(pidCopy string) {
											childMemo := ui.NewMemo(func() dockZoneRowViewState {
												snap := zonesMemo.Get()
												m.termRev.Track()
												item, ok := snap.byZoneID[zID]
												if !ok {
													return dockZoneRowViewState{dotColor: p.TextMuted}
												}
												s := snap.sessByID[pidCopy]
												if s == nil {
													return dockZoneRowViewState{dotColor: p.TextMuted}
												}
												tabCount, dispSess, hasAlert := m.cardTabSummary(s, snap.sessByID)
												if dispSess == nil {
													dispSess = s
												}
												pos := item.panePosByID[pidCopy]
												meta := resolveBottomSessionDisplay(dispSess)
												return dockZoneRowViewState{
													isActive:   item.isActive,
													isFocused:  item.isActive && snap.focusedID == pidCopy,
													isFirst:    pos == 0,
													isLast:     pos == len(item.paneIDs)-1,
													paneCount:  len(item.paneIDs),
													hasAlert:   hasAlert,
													tabCount:   tabCount,
													primary:    meta.primaryZoneLine(dispSess),
													secondary:  meta.secondaryZoneLine(),
													cmdRunning: meta.CmdRunning,
													dotColor:   m.workspaceTerminalStatusDot(p, dispSess),
												}
											})
											childHovered := ui.NewSignal(false)
											childSplitMenuOpen := ui.NewSignal(false)
											childRow := ui.Row().Key("dock-zchild-"+zID+"-"+pidCopy).Style(
												mygostyle.Width(mygostyle.Fill), mygostyle.Height(38), mygostyle.Padding(0, 4),
												mygostyle.Gap(5), mygostyle.Radius(5), mygostyle.Align(mygostyle.Center),
												mygostyle.Cursor(mygostyle.CursorPointer),
												mygostyle.Background(func() mygostyle.Color {
													if childMemo.Get().isFocused {
														return p.AccentSoft
													}
													if childHovered.Get() || childSplitMenuOpen.Get() {
														return p.CardHover
													}
													return mygostyle.Transparent
												}),
											)
											childRow.OnHover(childHovered.Set)

											childRow.Children(func() {
												// VS Code 风格树状连接线（首行下连、中行贯通、尾行上连）
												lineColFn := func() mygostyle.Color {
													if childMemo.Get().isFocused {
														return p.Accent
													}
													return p.BorderStrong
												}
												ui.Box().Style(mygostyle.Width(12), mygostyle.Height(mygostyle.Fill), mygostyle.NoShrink(true)).Children(func() {
													ui.Box().Style(
														mygostyle.Position(mygostyle.Absolute), mygostyle.Left(4),
														mygostyle.Top(func() float32 {
															if childMemo.Get().isFirst {
																return 19
															}
															return 0
														}),
														mygostyle.Bottom(func() float32 {
															if childMemo.Get().isLast {
																return 19
															}
															return 0
														}),
														mygostyle.Width(1.5), mygostyle.Background(lineColFn),
													)
													ui.Box().Style(mygostyle.Position(mygostyle.Absolute), mygostyle.Left(5), mygostyle.Top(19), mygostyle.Width(6), mygostyle.Height(1.5), mygostyle.Background(lineColFn))
												})

												ui.Box().Style(
													uikit.SizeAttr(5.5, 5.5), mygostyle.Radius(99), mygostyle.NoShrink(true),
													mygostyle.Background(func() mygostyle.Color { return childMemo.Get().dotColor }),
												)
												ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Justify(mygostyle.Center), mygostyle.Gap(1)).Children(func() {
													ui.Text(func() string {
														return childMemo.Get().primary
													}).Style(
														mygostyle.FontSize(p.FS(10.5)), mygostyle.Font(p.Mono()),
														mygostyle.FontWeight(mygostyle.Weight(p.FW(600))),
														mygostyle.TextColor(p.Text), mygostyle.SingleLine(true),
													).Direction(ui.LeftToRight)
													ui.Show(func() bool {
														return childMemo.Get().secondary != ""
													}, func() {
														ui.Text(func() string {
															return childMemo.Get().secondary
														}).Style(
															mygostyle.FontSize(p.FS(9.5)), mygostyle.Font(p.Mono()),
															mygostyle.FontWeight(mygostyle.Weight(p.MonoWeight())),
															mygostyle.TextColor(func() mygostyle.Color {
																if childMemo.Get().cmdRunning {
																	return p.Accent
																}
																return p.TextMuted
															}),
															mygostyle.SingleLine(true),
														).Direction(ui.LeftToRight)
													})
												})
												ui.Show(func() bool {
													return childMemo.Get().tabCount > 1
												}, func() {
													ui.Box().Style(mygostyle.Padding(1, 5), mygostyle.Radius(99), mygostyle.Background(p.AccentSoft), mygostyle.NoShrink(true)).Children(func() {
														ui.Text(func() string {
															return i18n.Tf("t_codews_card_tab_count", i18n.Args{"count": childMemo.Get().tabCount})
														}).Style(mygostyle.FontSize(p.FS(9.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))), mygostyle.TextColor(p.Accent), mygostyle.SingleLine(true))
													})
												})
												ui.Show(func() bool {
													cs := childMemo.Get()
													return cs.hasAlert && !cs.isFocused
												}, func() {
													ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.Warning), mygostyle.NoShrink(true))
												})
												ui.Show(func() bool {
													return childMemo.Get().isFocused || childHovered.Get() || childSplitMenuOpen.Get()
												}, func() {
													ui.Row().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(2), mygostyle.NoShrink(true)).Children(func() {
														ui.Show(func() bool {
															return childMemo.Get().paneCount < dockBottomMaxSplitLen || childSplitMenuOpen.Get()
														}, func() {
															m.renderMiniSplitEnvBtn(p, "dock-zc-sp-"+pidCopy, func() string { return zID }, false, childSplitMenuOpen)
														})
														renderMiniPaneBtn(p, "dock-zc-un-"+pidCopy, uikit.IconExternalLink, i18n.T("t_codews_dock_unsplit_pane"), func() {
															m.unsplitDockBottomPane(pidCopy)
														})
														var clBtn ui.Element
														clBtn = renderMiniPaneBtn(p, "dock-zc-cl-"+pidCopy, uikit.IconClose, i18n.T("t_common_close"), func() {
															m.requestCloseCardGroupSessionsAt(pidCopy, clBtn.Bounds())
														})
													})
												})
											})
											childRow.OnClick(uikit.Action(func() {
												m.selectDockBottomPane(zID, pidCopy)
											}))
											childRow.ContextMenu(func(menu *ui.Menu) {
												_, dispSess, meta := resolvePaneDispUntracked(pidCopy)
												if meta.FullDir != "" {
													menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
														m.copyBottomDirPath(meta.FullDir)
													}))
													menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
														m.openBottomDirInExplorer(meta.FullDir, meta.Pane)
													}))
													menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
														m.openBottomDirInVSCode(meta.FullDir, meta.Pane)
													}))
													menu.Separator()
												}
												menu.Item(i18n.T("t_codews_dock_unsplit_menu")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
													m.unsplitDockBottomPane(pidCopy)
												}))
												menu.Item(i18n.T("t_codews_dock_unsplit_all_menu")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
													m.unsplitAllDockBottomZone(zID)
												}))
												if snap := ui.Untrack(func() *dockRightZonesSnap { return zonesMemo.Get() }); len(snap.byZoneID[zID].paneIDs) < dockBottomMaxSplitLen {
													m.appendDockBottomSplitMenu(menu, zID)
												}
												m.appendDockBottomMergeMenu(menu, pidCopy, zID)
												if dispSess != nil {
													menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(uikit.Action(func() {
														_ = m.TearOutWorkspaceSession(dispSess.ID, true, false)
													}))
													menu.Separator()
													menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
														m.copyEmbeddedSessionAllText(dispSess)
													}))
													menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
														m.pasteEmbeddedTerminalClipboardImageChoosePath(dispSess.activePane())
													}))
												}
												menu.Separator()
												menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
													m.requestCloseCardGroupSessions(pidCopy)
												}))
												menu.Item(i18n.T("t_codews_dock_close_zone")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
													m.requestCloseDockBottomZone(zID)
												}))
											})
										})
									})
								})
							})
						})
					})
				})
			}

			ui.DynamicOn(func() bool {
				m.dockRev.Track()
				return dk.BottomSidebarCollapsed
			}, func(sidebarCollapsed bool) {
				if sidebarCollapsed {
					renderBottomMain()
					return
				}
				ui.Split(
					uikit.BindFloat32(&dk.MenuWidth, func(float32) {
						m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
					}),
					func() {
						ui.Row().Key("cws-dock-btm-main").Style(mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Align(mygostyle.Stretch)).Children(renderBottomMain)
					},
					renderRightZones,
				).Second().
					Limits(ui.SplitLimits{
						FirstMin:  240,
						SecondMin: codews.DockMenuWidthMin,
						SecondMax: codews.DockMenuWidthMax,
					}).
					Reset(codews.DockMenuWidthDefault).
					Key("cws-dock-btm-hsplit").
					Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.MinHeight(0), mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill))
			})
		})
	})
}
