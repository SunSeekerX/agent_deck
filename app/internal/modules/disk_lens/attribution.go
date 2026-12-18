package disklens

import (
	"os"
	"strings"
	"sync"

	"agent_deck/internal/drivers/agents"
)

type compiledRule struct {
	rule   FolderRule
	app    AppMeta
	source string // user | online | builtin | agent
	prio   int
}

type trieWildEdge struct {
	pattern string
	node    *pathTrieNode
}

type pathTrieNode struct {
	exact map[string]*pathTrieNode
	wild  []trieWildEdge
	match *compiledRule
}

func newPathTrieNode() *pathTrieNode {
	return &pathTrieNode{}
}

func (n *pathTrieNode) insert(segs []string, cr *compiledRule) {
	cur := n
	for _, seg := range segs {
		if cr.source != "user" && !cr.rule.Literal && strings.ContainsRune(seg, '*') {
			var next *pathTrieNode
			for i := range cur.wild {
				if cur.wild[i].pattern == seg {
					next = cur.wild[i].node
					break
				}
			}
			if next == nil {
				next = newPathTrieNode()
				cur.wild = append(cur.wild, trieWildEdge{pattern: seg, node: next})
			}
			cur = next
		} else {
			if cur.exact == nil {
				cur.exact = make(map[string]*pathTrieNode, 4)
			}
			next := cur.exact[seg]
			if next == nil {
				next = newPathTrieNode()
				cur.exact[seg] = next
			}
			cur = next
		}
	}
	if cur.match == nil || cr.prio >= cur.match.prio {
		cur.match = cr
	}
}

func (n *pathTrieNode) stepBytes(seg []byte, dst []*pathTrieNode) []*pathTrieNode {
	if n == nil {
		return dst
	}
	if n.exact != nil {
		if ch := n.exact[string(seg)]; ch != nil {
			dst = append(dst, ch)
		}
	}
	if len(n.wild) > 0 {
		s := string(seg)
		for i := range n.wild {
			if matchSegmentWildcard(n.wild[i].pattern, s) {
				dst = append(dst, n.wild[i].node)
			}
		}
	}
	return dst
}

// AttributionEngine 将三层规则（用户/在线/内置）+ AgentDeck 31 款 AI Agent + 本机注册表编译为真前缀树（Segment Trie）
// 对 50 万+ 目录仅在有效路径分支 O(1) 步进，整体归属耗时 <35ms
type AttributionEngine struct {
	osKind       string // windows | wsl
	exactTrie    *pathTrieNode
	anyDriveTrie *pathTrieNode // Windows "*\..." 任意盘符根前缀树
	tildeTrie    *pathTrieNode // WSL "~/..." 匹配 /home/<user>/... 与 /root/...
	installTrie  *pathTrieNode // 本机已装软件 InstallLocation 精确前缀树（零 FullPath 拼接）
	dirNames     map[string]*compiledRule
	fileExts     map[string]*compiledRule
	localApps    *LocalAppIndex
	winEnv       map[string]string
}

var (
	nilRuleEngineMu    sync.Mutex
	nilRuleEngineCache = make(map[string]cachedAttrEngine, 2)
)

// CachedAttributionEngine 复用与 (RuleManager 版本, LocalAppIndex, osKind) 匹配的只读归属引擎实例，
// 避免每次扫描、标签切换或单路径匹配重复编译前缀树；规则发生热更新/用户标注/清除时自动失效重建。
func CachedAttributionEngine(rm *RuleManager, localApps *LocalAppIndex, osKind string) *AttributionEngine {
	if osKind != "wsl" {
		osKind = "windows"
	}
	if rm == nil {
		nilRuleEngineMu.Lock()
		defer nilRuleEngineMu.Unlock()
		if entry, ok := nilRuleEngineCache[osKind]; ok && entry.localApps == localApps && entry.engine != nil {
			return entry.engine
		}
		ae := NewAttributionEngine(nil, localApps, osKind)
		nilRuleEngineCache[osKind] = cachedAttrEngine{
			localApps: localApps,
			engine:    ae,
		}
		return ae
	}
	return rm.AttributionEngine(localApps, osKind)
}

// AttributionEngine 返回当前规则版本对应的缓存归属引擎实例（只读可并发复用）。
func (rm *RuleManager) AttributionEngine(localApps *LocalAppIndex, osKind string) *AttributionEngine {
	if osKind != "wsl" {
		osKind = "windows"
	}
	if rm == nil {
		return CachedAttributionEngine(nil, localApps, osKind)
	}
	rm.engineMu.Lock()
	defer rm.engineMu.Unlock()

	ver := rm.version.Load()
	if rm.engineCache != nil {
		if entry, ok := rm.engineCache[osKind]; ok && entry.version == ver && entry.localApps == localApps && entry.engine != nil {
			return entry.engine
		}
	}
	ae := NewAttributionEngine(rm, localApps, osKind)
	if rm.version.Load() == ver {
		if rm.engineCache == nil {
			rm.engineCache = make(map[string]cachedAttrEngine, 2)
		}
		rm.engineCache[osKind] = cachedAttrEngine{
			version:   ver,
			localApps: localApps,
			engine:    ae,
		}
	}
	return ae
}

// NewAttributionEngine 构建针对指定环境（windows / wsl）的极速归属匹配引擎
func NewAttributionEngine(rm *RuleManager, localApps *LocalAppIndex, osKind string) *AttributionEngine {
	return NewAttributionEngineWithEnv(rm, localApps, osKind, nil)
}

// NewAttributionEngineWithEnv 允许注入自定义 Windows 环境变量表（用于隔离测试与演示树匹配）
func NewAttributionEngineWithEnv(rm *RuleManager, localApps *LocalAppIndex, osKind string, envOverride map[string]string) *AttributionEngine {
	if osKind != "wsl" {
		osKind = "windows"
	}
	winEnv := collectWinEnvVars()
	for k, v := range envOverride {
		winEnv[strings.ToUpper(strings.TrimSpace(k))] = v
	}
	ae := &AttributionEngine{
		osKind:       osKind,
		exactTrie:    newPathTrieNode(),
		anyDriveTrie: newPathTrieNode(),
		tildeTrie:    newPathTrieNode(),
		installTrie:  newPathTrieNode(),
		dirNames:     make(map[string]*compiledRule, 64),
		fileExts:     make(map[string]*compiledRule, 32),
		localApps:    localApps,
		winEnv:       winEnv,
	}

	if rm != nil {
		rm.mu.RLock()
		ae.ingestBundle(rm.builtin, "builtin", 10)
		if rm.online != nil {
			ae.ingestBundle(*rm.online, "online", 30)
		}
		ae.ingestBundle(rm.user, "user", 40)
		rm.mu.RUnlock()
	}

	ae.ingestAgentCatalog(20)
	if osKind == "windows" && localApps != nil && len(localApps.Apps) > 0 {
		ae.ingestLocalInstallDirs(localApps)
	}
	return ae
}

func (ae *AttributionEngine) ingestLocalInstallDirs(idx *LocalAppIndex) {
	for _, app := range idx.Apps {
		if app.InstallLocation == "" {
			continue
		}
		segs := splitCleanSegments(app.InstallLocation, '\\')
		if len(segs) < 2 {
			continue
		}
		cr := &compiledRule{
			rule: FolderRule{
				ID:     "local_install_" + slugifyID(app.DisplayName),
				AppID:  "local_" + slugifyID(app.DisplayName),
				OS:     "windows",
				Role:   RoleProgram,
				Safety: SafetyCaution,
			},
			app: AppMeta{
				Name:     map[string]string{"en": app.DisplayName, "zh-Hans": app.DisplayName},
				Vendor:   app.Publisher,
				Category: "tool",
				Icon:     "app",
			},
			source: "local_app",
			prio:   5,
		}
		// 把真实 DisplayIcon/ExePath 暂存在 DetectExes[0] 供命中时零分配取出
		if ico := firstNonEmptyStr(app.DisplayIcon, app.ExePath); ico != "" {
			cr.app.DetectExes = []string{ico}
		}
		ae.installTrie.insert(segs, cr)
	}
}

func (ae *AttributionEngine) ingestBundle(b RuleBundle, source string, prio int) {
	for _, r := range b.Rules {
		if r.OS != "" && r.OS != "any" && r.OS != ae.osKind {
			continue
		}
		app := b.Apps[r.AppID]
		if len(app.Name) == 0 {
			app.Name = map[string]string{"en": r.AppID, "zh-Hans": r.AppID}
		}
		cr := &compiledRule{
			rule:   r,
			app:    app,
			source: source,
			prio:   prio,
		}
		for _, p := range r.Paths {
			ae.addPathPattern(p, cr)
		}
		for _, dn := range r.DirNames {
			key := strings.ToLower(strings.TrimSpace(dn))
			if key == "" {
				continue
			}
			if prev, ok := ae.dirNames[key]; !ok || prio >= prev.prio {
				ae.dirNames[key] = cr
			}
		}
		for _, ext := range r.FileExts {
			key := strings.ToLower(strings.TrimSpace(ext))
			if key == "" {
				continue
			}
			if !strings.HasPrefix(key, ".") {
				key = "." + key
			}
			if prev, ok := ae.fileExts[key]; !ok || prio >= prev.prio {
				ae.fileExts[key] = cr
			}
		}
	}
}

func (ae *AttributionEngine) ingestAgentCatalog(prio int) {
	for _, spec := range registry.Catalog() {
		appID := "agent_" + spec.ID
		app := AppMeta{
			Name:     map[string]string{"en": spec.Name, "zh-Hans": spec.Name},
			Vendor:   spec.Vendor,
			Category: "ai",
			Icon:     spec.ID,
		}
		seenDirs := map[string]bool{}
		var paths []string
		addDir := func(raw string) {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				return
			}
			if ae.osKind == "wsl" {
				if strings.HasPrefix(raw, "%") || (len(raw) >= 2 && raw[1] == ':') {
					return
				}
				p := strings.ReplaceAll(raw, `\`, "/")
				if !seenDirs[p] {
					seenDirs[p] = true
					paths = append(paths, p)
				}
			} else {
				p := strings.ReplaceAll(raw, "/", `\`)
				if strings.HasPrefix(p, `~\`) {
					p = `%USERPROFILE%\` + p[2:]
				}
				if !seenDirs[strings.ToLower(p)] {
					seenDirs[strings.ToLower(p)] = true
					paths = append(paths, p)
				}
			}
		}

		for _, cfg := range spec.ConfigFiles {
			if cfg.RelPath == "" {
				continue
			}
			var base string
			switch strings.ToLower(strings.TrimSpace(cfg.BaseDir)) {
			case "appdata":
				if ae.osKind == "windows" {
					if top := topDirSegment(cfg.RelPath); top != "" {
						base = `%APPDATA%\` + top
					}
				}
			case "local_appdata", "localappdata":
				if ae.osKind == "windows" {
					if top := topDirSegment(cfg.RelPath); top != "" {
						base = `%LOCALAPPDATA%\` + top
					}
				}
			case "xdg_config":
				if top := topDirSegment(cfg.RelPath); top != "" {
					if ae.osKind == "wsl" {
						base = "~/.config/" + top
					} else {
						base = `%USERPROFILE%\.config\` + top
					}
				}
			case "xdg_data":
				if top := topDirSegment(cfg.RelPath); top != "" {
					if ae.osKind == "wsl" {
						base = "~/.local/share/" + top
					} else {
						base = `%USERPROFILE%\.local\share\` + top
					}
				}
			default:
				top := topDirSegment(cfg.RelPath)
				if top != "" && strings.HasPrefix(top, ".") {
					if ae.osKind == "wsl" {
						base = "~/" + top
					} else {
						base = `%USERPROFILE%\` + top
					}
				}
			}
			addDir(base)
		}
		if len(paths) == 0 {
			continue
		}
		cr := &compiledRule{
			rule: FolderRule{
				ID:     "agent_dir_" + spec.ID,
				AppID:  appID,
				OS:     ae.osKind,
				Paths:  paths,
				Role:   RoleUserData,
				Safety: SafetyCaution,
				Note: map[string]string{
					"zh-Hans": spec.Name + " AI 编程智能体配置、会话历史与缓存目录（建议在 AgentDeck 中管理）。",
					"en":      spec.Name + " AI coding agent configuration, session history and cache directory.",
				},
			},
			app:    app,
			source: "agent",
			prio:   prio,
		}
		for _, p := range paths {
			ae.addPathPattern(p, cr)
		}
	}
}

func topDirSegment(rel string) string {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/"), "/")
	if clean == "" {
		return ""
	}
	parts := strings.Split(clean, "/")
	if len(parts) <= 1 {
		return ""
	}
	return parts[0]
}

func (ae *AttributionEngine) addPathPattern(raw string, cr *compiledRule) {
	if ae.osKind != "wsl" {
		raw = strings.TrimSpace(raw)
	}
	if raw == "" {
		return
	}
	if ae.osKind == "wsl" {
		p := raw
		if strings.HasPrefix(p, "~/") {
			segs := splitCleanSegments(p[2:], '/')
			if len(segs) > 0 {
				ae.tildeTrie.insert(segs, cr)
			}
			return
		}
		segs := splitCleanSegments(p, '/')
		if len(segs) > 0 {
			ae.exactTrie.insert(segs, cr)
		}
		return
	}

	expanded := raw
	if cr.source != "user" && !cr.rule.Literal {
		expanded = ae.expandWinVars(raw)
	}
	expanded = strings.ReplaceAll(expanded, "/", `\`)
	if strings.HasPrefix(expanded, `*\`) {
		segs := splitCleanSegments(strings.ToLower(expanded[2:]), '\\')
		if len(segs) > 0 {
			ae.anyDriveTrie.insert(segs, cr)
		}
		return
	}
	segs := splitCleanSegments(strings.ToLower(expanded), '\\')
	if len(segs) > 0 {
		ae.exactTrie.insert(segs, cr)
	}
}

func (ae *AttributionEngine) expandWinVars(p string) string {
	out := p
	for k, v := range ae.winEnv {
		if v == "" {
			continue
		}
		token := "%" + k + "%"
		if strings.Contains(strings.ToUpper(out), token) {
			out = replaceCaseInsensitive(out, token, v)
		}
	}
	return out
}

func isNTFSVolumeFS(fileSystem string) bool {
	fs := strings.TrimSpace(fileSystem)
	return fs == "" || strings.EqualFold(fs, "NTFS")
}

// ApplyToTree 使用前缀树状态机单次 DFS 完成 50 万+ 目录的毫秒级软件归属打标（零 FullPath 拼接、零 O(N*M) 线性扫描）
func (ae *AttributionEngine) ApplyToTree(tree *ScanTree) {
	if ae == nil || tree == nil {
		return
	}
	tree.Lock()
	defer tree.Unlock()
	if len(tree.Nodes) == 0 {
		return
	}
	tree.Revision++
	tree.Attributions = tree.Attributions[:0]
	tree.AttributedNodes = tree.AttributedNodes[:0]
	nodes := tree.Nodes
	for i := range nodes {
		nodes[i].AttrIdx = -1
	}

	const minFileHeuristicBytes = 8 * 1024 * 1024
	allowNTFSMeta := ae.osKind == "windows" && isNTFSVolumeFS(tree.Target.FileSystem)

	type installCheck struct {
		installed bool
		iconPath  string
	}
	installCache := make(map[string]installCheck, 64)
	checkInstalled := func(appID string, app AppMeta) (bool, string) {
		if c, ok := installCache[appID]; ok {
			return c.installed, c.iconPath
		}
		inst, ico := ae.localApps.IsAppInstalled(app.DetectUninstallKeys, app.DetectExes)
		installCache[appID] = installCheck{installed: inst, iconPath: ico}
		return inst, ico
	}

	// 计算根节点对应的初始前缀树活跃状态
	rootSegs := ae.extractRootSegments(tree)
	initStates := make([]*pathTrieNode, 0, 4)
	if ae.exactTrie != nil {
		initStates = append(initStates, ae.exactTrie)
	}
	if ae.osKind == "windows" && ae.installTrie != nil && (ae.installTrie.exact != nil || len(ae.installTrie.wild) > 0) {
		initStates = append(initStates, ae.installTrie)
	}

	var initStepBuf []*pathTrieNode
	curStates := initStates
	depth := 0
	// Windows 容器层级状态机（追踪是否正位于 ProgramData / Program Files / AppData/{Local,Roaming,LocalLow} 内部）
	// containerKind: 0=none, 1=users, 2=users/<name>, 3=users/<name>/appdata, 4=app_container(children are apps!), 5=appdata/local/programs
	winContState := uint8(0)
	wslHomeState := uint8(0) // 0=none, 1=/home (next seg is user)
	recycleDepth := uint8(0) // 0=外部, 1=位于 $Recycle.Bin 下(SID 层), 2=位于 $Recycle.Bin\S-1-5-* 下($R/$I 层), 3=更深内部

	stepAllBytes := func(states []*pathTrieNode, seg []byte, curDepth int, wslHome uint8) ([]*pathTrieNode, uint8) {
		var next []*pathTrieNode
		for _, st := range states {
			next = st.stepBytes(seg, next)
		}
		if ae.osKind == "windows" && curDepth == 0 && len(seg) == 2 && seg[1] == ':' {
			// 穿过盘符 C: 后，挂入 anyDriveTrie 根
			if ae.anyDriveTrie != nil && (ae.anyDriveTrie.exact != nil || len(ae.anyDriveTrie.wild) > 0) {
				next = append(next, ae.anyDriveTrie)
			}
		}
		nextWSL := uint8(0)
		if ae.osKind == "wsl" {
			if curDepth == 0 && len(seg) == 4 && string(seg) == "home" {
				nextWSL = 1
			} else if (curDepth == 0 && len(seg) == 4 && string(seg) == "root") || wslHome == 1 {
				if ae.tildeTrie != nil && (ae.tildeTrie.exact != nil || len(ae.tildeTrie.wild) > 0) {
					next = append(next, ae.tildeTrie)
				}
			}
		}
		return next, nextWSL
	}

	nextWinContainerBytes := func(prev uint8, segLower []byte, curDepth int) uint8 {
		if ae.osKind != "windows" {
			return 0
		}
		if curDepth == 1 {
			switch string(segLower) {
			case "users":
				return 1
			case "programdata", "program files", "program files (x86)":
				return 4
			}
			return 0
		}
		switch prev {
		case 1: // users -> users/<user>
			return 2
		case 2: // users/<user> -> appdata
			if string(segLower) == "appdata" {
				return 3
			}
		case 3: // appdata -> local/roaming/locallow
			switch string(segLower) {
			case "local":
				return 5 // children are apps AND "programs" subdir is also a container
			case "roaming", "locallow":
				return 4
			}
		case 5: // appdata/local -> programs
			if string(segLower) == "programs" {
				return 4
			}
		}
		return 0
	}

	// 推进根节点自身路径段
	for _, rs := range rootSegs {
		rsb := []byte(rs)
		curStates, wslHomeState = stepAllBytes(curStates, rsb, depth, wslHomeState)
		winContState = nextWinContainerBytes(winContState, rsb, depth)
		recycleDepth = nextRecycleDepthBytes(ae.osKind, recycleDepth, rsb, depth)
		depth++
	}
	_ = initStepBuf

	var lowerScratch [260]byte
	toLowerASCIIBytes := func(b []byte) []byte {
		if len(b) <= len(lowerScratch) {
			ascii := true
			hasUpper := false
			for i, c := range b {
				if c >= 0x80 {
					ascii = false
					break
				}
				if c >= 'A' && c <= 'Z' {
					hasUpper = true
					lowerScratch[i] = c + 32
				} else {
					lowerScratch[i] = c
				}
			}
			if ascii {
				if !hasUpper {
					return b
				}
				return lowerScratch[:len(b)]
			}
		}
		return []byte(strings.ToLower(string(b)))
	}

	var walk func(idx uint32, states []*pathTrieNode, curDepth int, winCont, wslHome, recDepth uint8)
	walk = func(idx uint32, states []*pathTrieNode, curDepth int, winCont, wslHome, recDepth uint8) {
		nd := &nodes[idx]
		if nd.Flags&FlagDeleted != 0 {
			return
		}
		isDir := nd.Flags&FlagDir != 0

		nextStates := states
		nextWinCont := winCont
		nextWSLHome := wslHome
		nextRecDepth := recDepth
		if idx > 0 {
			nb := tree.NodeNameBytes(idx)
			var seg []byte
			if ae.osKind == "windows" {
				seg = toLowerASCIIBytes(nb)
			} else {
				seg = nb
			}

			if len(states) > 0 || (ae.osKind == "wsl" && (curDepth == 0 || wslHome == 1)) {
				nextStates, nextWSLHome = stepAllBytes(states, seg, curDepth, wslHome)
			} else {
				nextStates = nil
				nextWSLHome = 0
			}

			// 1. 前缀树命中（含三层规则 + Agent 注册表 + 本机软件安装目录精确路径）
			var best *compiledRule
			for _, st := range nextStates {
				if st.match == nil {
					continue
				}
				if !allowNTFSMeta && st.match.rule.AppID == "ntfs_meta" {
					continue
				}
				if best == nil || st.match.prio > best.prio {
					best = st.match
				}
			}

			var matchedAttr Attribution
			matched := false
			if best != nil {
				matchedAttr = buildAttrFromCompiled(best)
				if best.source == "local_app" {
					if len(best.app.DetectExes) > 0 {
						matchedAttr.ExeIconPath = best.app.DetectExes[0]
					}
					matchedAttr.Evidence = "windows_uninstall_registry"
				} else if ae.osKind == "windows" && ae.localApps != nil {
					installed, ico := checkInstalled(best.rule.AppID, best.app)
					if ico != "" {
						matchedAttr.ExeIconPath = ico
					}
					if best.rule.Leftover && !installed && best.rule.Safety != SafetySystem {
						matchedAttr.IsLeftover = true
						matchedAttr.Evidence = "not_in_uninstall_registry"
					}
				}
				matched = true
			} else if allowNTFSMeta && nd.Flags&FlagMetadata != 0 {
				// 1.5 未被精确规则命中的 NTFS 内核元文件兜底归属，确保系统锁与说明全覆盖
				matchedAttr = ntfsFallbackMetadataAttribution()
				matched = true
			} else if recDepth == 1 || recDepth == 2 {
				if recAttr, ok := matchRecycleBinChildAttr(string(seg), isDir, recDepth); ok {
					matchedAttr = recAttr
					matched = true
				}
			}
			if !matched && isDir {
				// 2. 通用工程目录名启发式（零堆分配 O(1) 查表）
				segLow := seg
				if ae.osKind != "windows" {
					segLow = toLowerASCIIBytes(nb)
				}
				if cr, ok := ae.dirNames[string(segLow)]; ok {
					matchedAttr = buildAttrFromCompiled(cr)
					matched = true
				} else if (winCont == 4 || winCont == 5) && ae.localApps != nil {
					// 3. 仅在 AppData/ProgramData/Program Files 直接子目录层 O(1) 关联已安装软件（零 FullPath 拼接！）
					if app, ok := ae.localApps.MatchContainerChildFast(string(segLow)); ok {
						role := RoleProgram
						if winCont == 5 || curDepth >= 4 {
							role = RoleUserData
						}
						matchedAttr = Attribution{
							AppID:       "local_" + slugifyID(app.DisplayName),
							AppName:     app.DisplayName,
							Vendor:      app.Publisher,
							Category:    "tool",
							IconID:      "app",
							ExeIconPath: firstNonEmptyStr(app.DisplayIcon, app.ExePath),
							Role:        role,
							Safety:      SafetyCaution,
							Source:      "local_app",
							Evidence:    "windows_uninstall_registry",
						}
						matched = true
					}
				}
			} else if !matched {
				// 4. 大文件扩展名特征匹配（仅针对 >= 8 MB 文件或卷根目录直接子文件，与浏览模式 MatchSinglePath 严格一致）
				fileSize := maxInt64(nd.AllocSize, nd.LogicalSize)
				isVolumeRootChild := (ae.osKind == "windows" && curDepth <= 1) || (ae.osKind != "windows" && curDepth == 0)
				if fileSize >= minFileHeuristicBytes || isVolumeRootChild {
					if dot := lastByteIndex(nb, '.'); dot >= 0 && dot < len(nb)-1 {
						extLow := toLowerASCIIBytes(nb[dot:])
						if cr, ok := ae.fileExts[string(extLow)]; ok {
							matchedAttr = buildAttrFromCompiled(cr)
							matched = true
						}
					}
				}
			}

			if matched {
				ai := int32(len(tree.Attributions))
				tree.Attributions = append(tree.Attributions, matchedAttr)
				tree.AttributedNodes = append(tree.AttributedNodes, idx)
				nd.AttrIdx = ai
			}

			if winCont != 0 || curDepth == 1 {
				nextWinCont = nextWinContainerBytes(winCont, seg, curDepth)
			} else {
				nextWinCont = 0
			}
			nextRecDepth = nextRecycleDepthBytes(ae.osKind, recDepth, seg, curDepth)
			curDepth++
		}

		if isDir {
			for ch := nd.FirstChild; ch != 0; ch = nodes[ch].NextSibling {
				cnd := &nodes[ch]
				if cnd.Flags&FlagDeleted != 0 {
					continue
				}
				if cnd.Flags&FlagDir != 0 {
					walk(ch, nextStates, curDepth, nextWinCont, nextWSLHome, nextRecDepth)
				} else {
					sz := maxInt64(cnd.AllocSize, cnd.LogicalSize)
					if idx == 0 || sz >= minFileHeuristicBytes || len(nextStates) > 0 || (allowNTFSMeta && cnd.Flags&FlagMetadata != 0) || nextRecDepth == 1 || nextRecDepth == 2 {
						walk(ch, nextStates, curDepth, nextWinCont, nextWSLHome, nextRecDepth)
					}
				}
			}
		}
	}
	walk(0, curStates, depth, winContState, wslHomeState, recycleDepth)
	tree.RefreshAttributionDerived()
}

func nextRecycleDepthBytes(osKind string, prev uint8, segLower []byte, curDepth int) uint8 {
	if osKind != "windows" {
		return 0
	}
	if curDepth == 1 && string(segLower) == "$recycle.bin" {
		return 1
	}
	switch prev {
	case 1:
		if isWindowsSIDFolderName(string(segLower)) {
			return 2
		}
		return 0
	case 2:
		return 3
	case 3:
		return 3
	default:
		return 0
	}
}

func ntfsFallbackMetadataAttribution() Attribution {
	return Attribution{
		RuleID:   "ntfs_metadata_generic",
		AppID:    "ntfs_meta",
		AppName:  "NTFS File System",
		AppNames: map[string]string{"zh-Hans": "NTFS 文件系统", "en": "NTFS File System"},
		Vendor:   "Microsoft",
		Category: "system",
		IconID:   "windows",
		Role:     RoleSystem,
		Safety:   SafetySystem,
		Note:     "NTFS internal filesystem metadata protected by the Windows kernel. Cannot be deleted.",
		Notes: map[string]string{
			"zh-Hans": "NTFS 内部文件系统元数据，由 Windows 内核保护管理，不可手动删除。",
			"en":      "NTFS internal filesystem metadata protected by the Windows kernel. Cannot be deleted.",
		},
		Source: "builtin",
	}
}

func matchRecycleBinChildAttr(segLow string, isDir bool, recDepth uint8) (Attribution, bool) {
	if recDepth == 1 && isDir && isWindowsSIDFolderName(segLow) {
		return Attribution{
			RuleID:   "win_recycle_bin_sid",
			AppID:    "windows_os",
			AppName:  "Windows OS",
			AppNames: map[string]string{"zh-Hans": "Windows 回收站", "en": "Windows Recycle Bin"},
			Vendor:   "Microsoft",
			Category: "system",
			IconID:   "windows",
			Role:     RoleTemp,
			Safety:   SafetySafe,
			Note:     "Per-user Windows Recycle Bin partition (SID folder). Safe to empty if deleted files are no longer needed.",
			Notes: map[string]string{
				"zh-Hans": "Windows 回收站按用户 SID 划分的存储分区，确认无需还原已删文件后可安全清理。",
				"en":      "Per-user Windows Recycle Bin partition (SID folder). Safe to empty if deleted files are no longer needed.",
			},
			Source: "builtin",
		}, true
	}
	if recDepth == 2 {
		if !isDir && isRecycleBinItemName(segLow, 'i') {
			return Attribution{
				RuleID:   "win_recycle_bin_info",
				AppID:    "windows_os",
				AppName:  "Windows OS",
				AppNames: map[string]string{"zh-Hans": "回收站索引元数据", "en": "Recycle Bin Metadata"},
				Vendor:   "Microsoft",
				Category: "system",
				IconID:   "windows",
				Role:     RoleSystem,
				Safety:   SafetyCaution,
				Note:     "Windows Recycle Bin metadata ($I) storing original path and deletion time of its paired $R item. Deleting $I alone prevents normal restoration; delete it together with the paired $R item.",
				Notes: map[string]string{
					"zh-Hans": "Windows 回收站索引元数据（$I），记录配对 $R 项的原路径与删除时间。单独删除 $I 会导致对应文件无法正常还原，建议与配对 $R 一并删除。",
					"en":      "Windows Recycle Bin metadata ($I) storing original path and deletion time of its paired $R item. Deleting $I alone prevents normal restoration; delete it together with the paired $R item.",
				},
				Source: "builtin",
			}, true
		}
		if isRecycleBinItemName(segLow, 'r') {
			return Attribution{
				RuleID:   "win_recycle_bin_payload",
				AppID:    "windows_os",
				AppName:  "Windows OS",
				AppNames: map[string]string{"zh-Hans": "回收站已删项目", "en": "Recycled Item"},
				Vendor:   "Microsoft",
				Category: "system",
				IconID:   "windows",
				Role:     RoleTemp,
				Safety:   SafetySafe,
				Note:     "Deleted file or folder stored in the Windows Recycle Bin ($R). Permanently delete (together with its paired $I metadata) or empty Recycle Bin to reclaim space.",
				Notes: map[string]string{
					"zh-Hans": "已移入 Windows 回收站的原始文件或目录实体（$R），确认无需还原后可连同配对 $I 索引一并永久删除或清空回收站释放空间。",
					"en":      "Deleted file or folder stored in the Windows Recycle Bin ($R). Permanently delete (together with its paired $I metadata) or empty Recycle Bin to reclaim space.",
				},
				Source: "builtin",
			}, true
		}
		if !isDir && segLow == "desktop.ini" {
			return Attribution{
				RuleID:   "win_recycle_bin_desktop_ini",
				AppID:    "windows_os",
				AppName:  "Windows OS",
				AppNames: map[string]string{"zh-Hans": "Windows 回收站", "en": "Windows Recycle Bin"},
				Vendor:   "Microsoft",
				Category: "system",
				IconID:   "windows",
				Role:     RoleSystem,
				Safety:   SafetyCaution,
				Note:     "Windows Recycle Bin folder display metadata.",
				Notes: map[string]string{
					"zh-Hans": "Windows 回收站文件夹视图配置元数据，建议保留。",
					"en":      "Windows Recycle Bin folder display metadata.",
				},
				Source: "builtin",
			}, true
		}
	}
	return Attribution{}, false
}

func lastByteIndex(b []byte, target byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == target {
			return i
		}
	}
	return -1
}

func (ae *AttributionEngine) extractRootSegments(tree *ScanTree) []string {
	if ae.osKind == "wsl" {
		if tree.RootPrefix == "/" || tree.RootPrefix == "" {
			return nil
		}
		return splitCleanSegments(tree.RootPrefix, '/')
	}
	return splitCleanSegments(strings.ToLower(tree.RootPrefix), '\\')
}

func buildAttrFromCompiled(cr *compiledRule) Attribution {
	return Attribution{
		RuleID:   cr.rule.ID,
		AppID:    cr.rule.AppID,
		AppName:  pickLocaleString(cr.app.Name, "en"),
		AppNames: cr.app.Name,
		Vendor:   cr.app.Vendor,
		Category: cr.app.Category,
		IconID:   cr.app.Icon,
		Role:     cr.rule.Role,
		Safety:   cr.rule.Safety,
		Note:     pickLocaleString(cr.rule.Note, "en"),
		Notes:    cr.rule.Note,
		Source:   cr.source,
	}
}

func matchSegmentWildcard(pattern, value string) bool {
	if pattern == "*" || pattern == value {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(value, pattern[:len(pattern)-1])
	}
	if strings.HasPrefix(pattern, "*") {
		return strings.HasSuffix(value, pattern[1:])
	}
	return false
}

func splitCleanSegments(p string, sep byte) []string {
	parts := strings.Split(p, string(sep))
	out := make([]string, 0, len(parts))
	for _, s := range parts {
		if sep != '/' {
			s = strings.TrimSpace(s)
		}
		if s == "" || s == "." {
			continue
		}
		out = append(out, s)
	}
	return out
}

func collectWinEnvVars() map[string]string {
	home, _ := os.UserHomeDir()
	env := map[string]string{
		"USERPROFILE":       firstNonEmptyEnv("USERPROFILE", home),
		"LOCALAPPDATA":      firstNonEmptyEnv("LOCALAPPDATA", joinIfBase(home, `AppData\Local`)),
		"APPDATA":           firstNonEmptyEnv("APPDATA", joinIfBase(home, `AppData\Roaming`)),
		"PROGRAMDATA":       firstNonEmptyEnv("PROGRAMDATA", `C:\ProgramData`),
		"PROGRAMFILES":      firstNonEmptyEnv("PROGRAMFILES", `C:\Program Files`),
		"PROGRAMFILES(X86)": firstNonEmptyEnv("PROGRAMFILES(X86)", `C:\Program Files (x86)`),
		"WINDIR":            firstNonEmptyEnv("WINDIR", `C:\Windows`),
		"TEMP":              firstNonEmptyEnv("TEMP", joinIfBase(home, `AppData\Local\Temp`)),
	}
	return env
}

func firstNonEmptyEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func joinIfBase(base, suffix string) string {
	if strings.TrimSpace(base) == "" {
		return ""
	}
	return strings.TrimRight(base, `\/`) + `\` + suffix
}

func replaceCaseInsensitive(s, oldSub, newSub string) string {
	lowerS := strings.ToLower(s)
	lowerOld := strings.ToLower(oldSub)
	idx := strings.Index(lowerS, lowerOld)
	if idx < 0 {
		return s
	}
	return s[:idx] + newSub + s[idx+len(oldSub):]
}

// MatchSinglePath 对单条绝对路径执行与全盘树完全一致的四层前缀树软件归属匹配（用于实时文件管理模式，微秒级）
func (ae *AttributionEngine) MatchSinglePath(fullPath string, isDir bool, sizeBytes int64) *Attribution {
	return ae.MatchSinglePathForFS(fullPath, isDir, sizeBytes, "")
}

// MatchSinglePathForFS 结合卷文件系统类型执行四层前缀树软件归属匹配（exFAT/FAT32 等非 NTFS 卷不将同名 $MFT 误锁为 NTFS 元数据）。
func (ae *AttributionEngine) MatchSinglePathForFS(fullPath string, isDir bool, sizeBytes int64, fileSystem string) *Attribution {
	if ae == nil || strings.TrimSpace(fullPath) == "" {
		return nil
	}
	allowNTFSMeta := ae.osKind == "windows" && isNTFSVolumeFS(fileSystem)
	var segs []string
	if ae.osKind == "wsl" {
		segs = splitCleanSegments(fullPath, '/')
	} else {
		segs = splitCleanSegments(strings.ToLower(strings.ReplaceAll(fullPath, "/", `\`)), '\\')
	}
	if len(segs) == 0 {
		return nil
	}

	states := make([]*pathTrieNode, 0, 4)
	if ae.exactTrie != nil {
		states = append(states, ae.exactTrie)
	}
	if ae.osKind == "windows" && ae.installTrie != nil && (ae.installTrie.exact != nil || len(ae.installTrie.wild) > 0) {
		states = append(states, ae.installTrie)
	}

	winCont := uint8(0)
	wslHome := uint8(0)
	var parentWinCont uint8

	for i, seg := range segs {
		parentWinCont = winCont
		segBytes := []byte(seg)
		var next []*pathTrieNode
		for _, st := range states {
			next = st.stepBytes(segBytes, next)
		}
		if ae.osKind == "windows" && i == 0 && len(seg) == 2 && seg[1] == ':' {
			if ae.anyDriveTrie != nil && (ae.anyDriveTrie.exact != nil || len(ae.anyDriveTrie.wild) > 0) {
				next = append(next, ae.anyDriveTrie)
			}
		}
		nextWSL := uint8(0)
		if ae.osKind == "wsl" {
			if i == 0 && seg == "home" {
				nextWSL = 1
			} else if (i == 0 && seg == "root") || wslHome == 1 {
				if ae.tildeTrie != nil && (ae.tildeTrie.exact != nil || len(ae.tildeTrie.wild) > 0) {
					next = append(next, ae.tildeTrie)
				}
			}
		}
		states = next
		wslHome = nextWSL

		if ae.osKind == "windows" {
			if i == 1 {
				switch seg {
				case "users":
					winCont = 1
				case "programdata", "program files", "program files (x86)":
					winCont = 4
				default:
					winCont = 0
				}
			} else {
				switch winCont {
				case 1:
					winCont = 2
				case 2:
					if seg == "appdata" {
						winCont = 3
					} else {
						winCont = 0
					}
				case 3:
					switch seg {
					case "local":
						winCont = 5
					case "roaming", "locallow":
						winCont = 4
					default:
						winCont = 0
					}
				case 5:
					if seg == "programs" {
						winCont = 4
					} else {
						winCont = 0
					}
				default:
					winCont = 0
				}
			}
		}
	}

	var best *compiledRule
	for _, st := range states {
		if st.match == nil {
			continue
		}
		if !allowNTFSMeta && st.match.rule.AppID == "ntfs_meta" {
			continue
		}
		if best == nil || st.match.prio > best.prio {
			best = st.match
		}
	}
	if best != nil {
		attr := buildAttrFromCompiled(best)
		if best.source == "local_app" {
			if len(best.app.DetectExes) > 0 {
				attr.ExeIconPath = best.app.DetectExes[0]
			}
			attr.Evidence = "windows_uninstall_registry"
		} else if ae.osKind == "windows" && ae.localApps != nil {
			installed, ico := ae.localApps.IsAppInstalled(best.app.DetectUninstallKeys, best.app.DetectExes)
			if ico != "" {
				attr.ExeIconPath = ico
			}
			if best.rule.Leftover && !installed && best.rule.Safety != SafetySystem {
				attr.IsLeftover = true
				attr.Evidence = "not_in_uninstall_registry"
			}
		}
		return &attr
	}

	lastSeg := segs[len(segs)-1]
	lastLow := strings.ToLower(lastSeg)
	if ae.osKind == "windows" && len(segs) >= 3 && segs[1] == "$recycle.bin" {
		recDepth := uint8(0)
		if len(segs) == 3 {
			recDepth = 1
		} else if len(segs) == 4 && isWindowsSIDFolderName(segs[2]) {
			recDepth = 2
		}
		if recDepth > 0 {
			if recAttr, ok := matchRecycleBinChildAttr(lastLow, isDir, recDepth); ok {
				return &recAttr
			}
		}
	}
	if isDir {
		if cr, ok := ae.dirNames[lastLow]; ok {
			attr := buildAttrFromCompiled(cr)
			return &attr
		}
		if (parentWinCont == 4 || parentWinCont == 5) && ae.localApps != nil {
			if app, ok := ae.localApps.MatchContainerChildFast(lastLow); ok {
				role := RoleProgram
				if parentWinCont == 5 || len(segs) >= 5 {
					role = RoleUserData
				}
				return &Attribution{
					AppID:       "local_" + slugifyID(app.DisplayName),
					AppName:     app.DisplayName,
					Vendor:      app.Publisher,
					Category:    "tool",
					IconID:      "app",
					ExeIconPath: firstNonEmptyStr(app.DisplayIcon, app.ExePath),
					Role:        role,
					Safety:      SafetyCaution,
					Source:      "local_app",
					Evidence:    "windows_uninstall_registry",
				}
			}
		}
		return nil
	}

	const minFileHeuristicBytes = 8 * 1024 * 1024
	isVolumeRootChild := (ae.osKind == "windows" && len(segs) <= 2) || (ae.osKind != "windows" && len(segs) <= 1)
	if sizeBytes >= minFileHeuristicBytes || isVolumeRootChild {
		if dot := strings.LastIndexByte(lastLow, '.'); dot >= 0 && dot < len(lastLow)-1 {
			if cr, ok := ae.fileExts[lastLow[dot:]]; ok {
				attr := buildAttrFromCompiled(cr)
				return &attr
			}
		}
	}
	return nil
}
