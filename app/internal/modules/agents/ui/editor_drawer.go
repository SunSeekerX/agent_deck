package ui

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const defaultTopBarHeight = 46

func effectiveTopBarHeight(bar ui.TitleBar) float32 {
	h := float32(defaultTopBarHeight)
	if bar.Height > h {
		h = bar.Height
	}
	if bar.Bottom > h {
		h = bar.Bottom
	}
	return h
}

// editorDrawerState 持有居中配置大弹窗状态（左侧双模式大纲 TOC + 可视化分组 + 原始源码 + Diff + 快照）。
type editorDrawerState struct {
	Open                bool
	AgentKey            string
	FileIndex           int
	SubTab              int // 0=可视化表单, 1=原始源码, 2=变更 Diff, 3=历史快照
	VisualSection       int // 0=基础连接, 1=参数可视化, 2=方案与账号, 3=网关与路由
	PresetsExpanded     bool
	ParamsFilter        string
	ParamsDirty         bool
	ParamValidationErrs map[string]string
	ParamDraftValues    map[string]string
	ParamsStructRev     uint64
	ParamsSyncedVer     uint64
	InitialVisual       registry.VisualConfig
	Draft               *registry.ConfigDraft
	DraftFiles          map[string]*editorFileDraft
	DraftSyncing        bool
	DraftBufferVersion  uint64
	Loading             bool
	ActiveTOCID         string
	ActiveTOCLine       int
	ShowAPIKey          bool
	AuthEdited          bool
	Saving              bool
	ValidationErr       string
	ExternalModified    bool
	LoadedPath          string
	LoadedFormat        formats.Format
	LoadedMtime         time.Time
	OriginalText        string

	// TOC 与参数可视化解析缓存（仅在 Buffer 版本或原文本变更时重算，命中 O(1) 零分配）
	tocCacheFormat      formats.Format
	tocCacheVersion     uint64
	tocCacheTextLen     int
	tocCacheHasBuf      bool
	tocCacheSource      string
	tocCacheEntries     []configTOCEntry
	paramsCacheFormat   formats.Format
	paramsCacheVersion  uint64
	paramsCacheTextLen  int
	paramsCacheHasBuf   bool
	paramsCacheSource   string
	paramsCacheSections []visualParamSection

	// 配置文件预览行缓存（保留以兼容性能快路径测试）
	PreviewCacheSource   string
	PreviewCacheMaxLines int
	PreviewCacheText     string
	PreviewCacheLines    int
	PreviewCacheTrunc    bool
	PreviewCacheEmpty    bool
	PreviewCacheValid    bool

	// 可视化表单绑定字段
	BaseURL   string
	APIKey    string
	Model     string
	FastModel string
	WireAPI   string
	AuthMode  string

	// Claude Code 官方 5 槽位模型映射
	SonnetModel    string
	OpusModel      string
	HaikuModel     string
	SubagentModel  string
	ReasoningModel string

	// Codex 上下文窗口上限覆盖（model_context_window，留空跟随模型目录默认）
	ModelContextWindow  string
	SavedContextWindow  string
	ContextWindowEdited bool

	// 自动压缩阈值覆盖（Antigravity CLI / Claude Code / Codex CLI）
	AutoCompactThreshold string
	SavedAutoCompact     string
	AutoCompactEdited    bool

	// 本地网关通用模型映射草稿
	ModelMapFromDraft string
	ModelMapToDraft   string

	// MyGo 原生代码编辑器与 Diff 状态
	OriginalBuf *editor.Buffer
	EditBuf     *editor.Buffer
	CodeEditor  *editor.State
	DiffViewer  *editor.DiffState
	SoftWrap    bool

	// 隐私模式只读脱敏预览缓存与当前弹窗局部解锁标记（底层 OriginalBuf / EditBuf 保持原样不污染）
	RevealRawForEdit    bool
	redactedCacheGen    uint64
	redactedRawPath     string
	redactedRawVer      uint64
	redactedRawOrigVer  uint64
	redactedRawOrigText string
	redactedRawEditor   *editor.State

	redactedDiffPath     string
	redactedDiffVer      uint64
	redactedDiffOrigVer  uint64
	redactedDiffOrigText string
	redactedDiffViewer   *editor.DiffState

	// 快照与重载反馈
	Snapshots  []appcfg.SnapshotMeta
	LastReload *registry.ReloadResult

	// 当前编辑会话关联的已生效配置方案与上游变更防误覆写状态
	ActiveProfileID      string
	ActiveProfileName    string
	ActiveProfileBaseURL string
	SyncActiveProfile    bool
	SyncProfileManual    bool
	UpstreamChanged      bool

	// 远程 SFTP 文件编辑上下文
	RemoteMode     bool
	RemoteHostID   string
	RemoteHostName string
	RemotePath     string
}

// OpenAgentEditor 打开指定 Agent 的配置编辑弹窗。
func (m *Module) OpenAgentEditor(agentKey string, subTab int) {
	m.openAgentEditorAt(agentKey, subTab, 0)
}

func (m *Module) openAgentEditorAt(agentKey string, subTab, fileIdx int) {
	ag, _, ok := m.findAgentByKey(agentKey)
	if !ok {
		return
	}
	if fileIdx < 0 || fileIdx >= len(ag.Files) {
		fileIdx = 0
	}
	selectedPath := ag.PrimaryConfigPath
	if fileIdx > 0 {
		selectedPath = ag.Files[fileIdx].AbsPath
	}
	if hostID, remotePath, isRemote := parseRemoteURI(selectedPath); isRemote {
		if err := m.OpenRemoteFileInEditor(hostID, ag.Env.Label, remotePath, subTab); err != nil {
			m.toast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.FormatError(err), "error")
			return
		}
		m.editorDrawer.AgentKey = agentKey
		m.editorDrawer.FileIndex = fileIdx
		return
	}
	if ag.ActiveProfileID != "" {
		m.rememberLastActiveProfileLocked(ag.Key, ag.ActiveProfileID)
	}
	m.editorDrawer = editorDrawerState{
		Open:                 true,
		AgentKey:             agentKey,
		FileIndex:            fileIdx,
		SubTab:               subTab,
		SoftWrap:             true,
		BaseURL:              ag.Visual.BaseURL,
		APIKey:               ag.Visual.APIKey,
		Model:                ag.Visual.Model,
		FastModel:            ag.Visual.FastModel,
		WireAPI:              ag.Visual.WireAPI,
		AuthMode:             ag.Visual.AuthMode,
		SonnetModel:          ag.Visual.SonnetModel,
		OpusModel:            ag.Visual.OpusModel,
		HaikuModel:           ag.Visual.HaikuModel,
		SubagentModel:        ag.Visual.SubagentModel,
		ReasoningModel:       ag.Visual.ReasoningModel,
		ModelContextWindow:   ag.Visual.ModelContextWindow,
		SavedContextWindow:   ag.Visual.ModelContextWindow,
		AutoCompactThreshold: ag.Visual.AutoCompactThreshold,
		SavedAutoCompact:     ag.Visual.AutoCompactThreshold,
		ActiveProfileID:      ag.ActiveProfileID,
		ActiveProfileName:    ag.ActiveProfile,
		ActiveProfileBaseURL: ag.Visual.BaseURL,
		SyncActiveProfile:    ag.ActiveProfileID != "",
	}
	m.editorDrawer.InitialVisual = m.editorDrawer.currentVisualConfig()
	rel := registry.EvaluateReload(ag)
	m.editorDrawer.LastReload = &rel
	m.loadEditorFileAt(fileIdx)
	m.resetEditorEndpoint(ag)
	m.bumpEditor()
}

func (m *Module) resetEditorEndpoint(ag registry.DiscoveredAgent) {
	credURL := ""
	if strings.TrimSpace(m.editorDrawer.APIKey) != "" {
		credURL = m.editorDrawer.BaseURL
	}
	m.resetEndpointTools(&m.editorTools, ag.Key, m.editorDrawer.BaseURL, credURL, false)
	m.editorTools.DefaultCredential = credURL == "" && m.editorDrawer.APIKey != ""
	if isAutoFetchableEndpoint(m.editorDrawer.BaseURL, m.editorDrawer.APIKey) {
		m.scheduleAutoFetchModels(&m.editorTools, m.editorEndpointTarget(ag), 0)
	}
}

func (m *Module) editorEndpointTarget(ag registry.DiscoveredAgent) endpointToolTarget {
	return endpointToolTarget{
		OnURLChanged: func() { m.editorDrawer.ShowAPIKey = false },
		OnCrossUpstreamCleared: func() {
			m.editorDrawer.AuthEdited = false
		},
		Scope:           "editor",
		ContextKey:      ag.Key,
		ClientVersion:   strings.TrimPrefix(m.agentVersions[ag.Key].InstalledVersion, "v"),
		ProtocolForWire: func(wire string) appcfg.Protocol { return effectiveEndpointToolProtocol(ag, wire) },
		Protocol:        effectiveEndpointToolProtocol(ag, m.editorDrawer.WireAPI),
		BaseURL:         &m.editorDrawer.BaseURL,
		APIKey:          &m.editorDrawer.APIKey,
		Model:           &m.editorDrawer.Model,
		FastModel:       &m.editorDrawer.FastModel,
		WireAPI:         &m.editorDrawer.WireAPI,
	}
}

// OpenRemoteFileInEditor 通过 L2 sshcore.RemoteFilePort 在内联配置抽屉中直接加载并编辑远端 SFTP 文件。
func (m *Module) OpenRemoteFileInEditor(hostID, title, remotePath string, subTab int) error {
	hid := strings.TrimSpace(hostID)
	rp := strings.TrimSpace(remotePath)
	if hid == "" || rp == "" {
		return fmt.Errorf("remote host and path are required")
	}
	rfPort, ok := host.UseService[sshcore.RemoteFilePort](m.host)
	if !ok || rfPort == nil {
		return fmt.Errorf("remote file port unavailable for %s:%s", hid, rp)
	}
	if subTab != 1 && subTab != 2 {
		subTab = 1
	}

	m.agentEditorLoadGen++
	gen := m.agentEditorLoadGen
	loadedPath := "sftp://" + hid + "/" + strings.TrimPrefix(rp, "/")
	format := formats.Detect(rp)
	displayHost := firstNonEmpty(strings.TrimSpace(title), hid)

	m.editorDrawer = editorDrawerState{
		Open:           true,
		SubTab:         subTab,
		SoftWrap:       true,
		Saving:         false,
		LoadedPath:     loadedPath,
		LoadedFormat:   format,
		RemoteMode:     true,
		RemoteHostID:   hid,
		RemoteHostName: displayHost,
		RemotePath:     rp,
	}
	m.syncEditorWatchSnapshot()

	load := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		raw, hostName, mtime, err := rfPort.ReadRemoteFile(ctx, hid, rp)
		m.updateUI(func() {
			if m.agentEditorLoadGen != gen || !m.editorDrawer.Open || !m.editorDrawer.RemoteMode ||
				m.editorDrawer.RemoteHostID != hid || m.editorDrawer.RemotePath != rp {
				return
			}
			if err != nil {
				errText := i18n.FormatError(err)
				m.editorDrawer.ValidationErr = errText
				m.toast(i18n.T("t_ssh_toast_remote_read_failed"), errText, "error")
				return
			}
			content := string(raw)
			if strings.TrimSpace(hostName) != "" {
				m.editorDrawer.RemoteHostName = strings.TrimSpace(hostName)
			}
			m.editorDrawer.ValidationErr = ""
			m.editorDrawer.LoadedMtime = mtime
			m.editorDrawer.OriginalText = content
			origBuf := editor.NewBuffer(content)
			editBuf := editor.NewBuffer(content)
			lang := editor.LanguageForText(path.Base(rp), content)
			origBuf.SetLanguage(lang)
			editBuf.SetLanguage(lang)
			m.editorDrawer.OriginalBuf = origBuf
			m.editorDrawer.EditBuf = editBuf
			m.editorDrawer.CodeEditor = &editor.State{
				Buffer:   editBuf,
				DiffBase: origBuf,
				SoftWrap: m.editorDrawer.SoftWrap,
			}
			m.editorDrawer.DiffViewer = &editor.DiffState{
				Old:      origBuf,
				New:      editBuf,
				Layout:   editor.DiffSplit,
				Editable: true,
				Wrap:     m.editorDrawer.SoftWrap,
			}
			m.editorDrawer.ActiveTOCID = ""
			m.editorDrawer.ActiveTOCLine = 0
			m.editorDrawer.ParamsDirty = false
			m.editorDrawer.ParamsStructRev++
			m.syncEditorWatchSnapshot()
			m.bumpEditor()
		})
	}
	if m.disableDesktop() {
		load()
	} else {
		go load()
	}
	m.bumpEditor()
	return nil
}

// CloseEditorDrawer 关闭配置编辑弹窗并同步文件监听快照。
func (m *Module) CloseEditorDrawer() {
	m.cancelEndpointAutoFetch(&m.editorTools)
	m.editorDrawer.Open = false
	m.editorDrawer.ShowAPIKey = false
	m.editorDrawer.RevealRawForEdit = false
	m.syncEditorWatchSnapshot()
	m.bumpEditor()
}

func (m *Module) syncEditorWatchSnapshot() {
	m.editorWatchMu.Lock()
	m.editorWatchOpen = m.editorDrawer.Open
	m.editorWatchRem = m.editorDrawer.RemoteMode
	m.editorWatchPath = m.editorDrawer.LoadedPath
	m.editorWatchMtime = m.editorDrawer.LoadedMtime
	m.editorWatchMu.Unlock()
}

func (m *Module) checkEditorExternalChangeAsync() {
	m.editorWatchMu.Lock()
	closed := m.editorWatchClosed
	isOpen := m.editorWatchOpen
	isRemote := m.editorWatchRem
	loadedPath := m.editorWatchPath
	loadedMtime := m.editorWatchMtime
	m.editorWatchMu.Unlock()

	if closed || !isOpen || isRemote || loadedPath == "" || loadedMtime.IsZero() {
		return
	}
	check := func() {
		info, err := os.Stat(loadedPath)
		if err != nil {
			return
		}
		if info.ModTime().After(loadedMtime.Add(time.Second)) {
			m.updateUI(func() {
				m.editorWatchMu.Lock()
				stillClosed := m.editorWatchClosed
				m.editorWatchMu.Unlock()
				if stillClosed {
					return
				}
				if m.editorDrawer.Open && !m.editorDrawer.RemoteMode && m.editorDrawer.LoadedPath == loadedPath {
					m.editorDrawer.ExternalModified = true
					m.bumpEditor()
				}
			})
		}
	}
	if m.disableDesktop() {
		check()
	} else {
		go check()
	}
}

func (m *Module) loadEditorFileAt(fileIdx int) {
	ag, _, ok := m.findAgentByKey(m.editorDrawer.AgentKey)
	if !ok || len(ag.Files) == 0 {
		return
	}
	if fileIdx < 0 || fileIdx >= len(ag.Files) {
		fileIdx = 0
	}
	filePath := ag.Files[fileIdx].AbsPath
	if hostID, remotePath, remote := parseRemoteURI(filePath); remote {
		if err := m.OpenRemoteFileInEditor(hostID, ag.Env.Label, remotePath, 1); err != nil {
			m.editorDrawer.ValidationErr = i18n.FormatError(err)
		} else {
			m.editorDrawer.AgentKey, m.editorDrawer.FileIndex = ag.Key, fileIdx
		}
		return
	}
	m.agentEditorLoadGen++
	gen := m.agentEditorLoadGen
	m.editorDrawer.ShowAPIKey = false
	m.editorDrawer.RevealRawForEdit = false
	m.editorDrawer.Loading = true
	m.editorDrawer.ValidationErr = ""
	snapDir, demo := m.snapDir(), m.isDemo()
	subTab := m.editorDrawer.SubTab
	load := func() {
		var draft *registry.ConfigDraft
		var err error
		if demo {
			draft, err = registry.NewMemoryConfigDraft(ag, m.demoFiles)
		} else {
			draft, err = registry.LoadConfigDraft(ag)
		}
		var files map[string]*editorFileDraft
		var visual registry.VisualConfig
		var sections []visualParamSection
		var outline []configTOCEntry
		if err == nil {
			files = prepareEditorDraftFiles(draft, snapDir, ag.Spec.ID)
			visual, _ = draft.Visual()
			// Parse only the chosen file and view in the existing load worker.
			if selected := files[filePath]; selected != nil {
				switch subTab {
				case 0:
					sections = parseVisualParams(selected.file.File.Format, selected.buffer.String())
				case 1:
					outline = parseConfigOutline(selected.file.File.Format, selected.buffer.String())
				}
			}
		}
		m.updateUI(func() {
			if m.agentEditorLoadGen != gen || m.editorDrawer.AgentKey != ag.Key || !m.editorDrawer.Open {
				return
			}
			d := &m.editorDrawer
			d.Loading = false
			if err != nil {
				d.ValidationErr = i18n.FormatError(err)
				m.editorRev.Bump()
				return
			}
			firstLoad := d.LoadedPath == ""
			d.Draft, d.DraftFiles = draft, files
			d.ExternalModified = false
			// Demo inventory may contain connection metadata absent from its sample file.
			if !demo {
				changed := d.BaseURL != visual.BaseURL || d.APIKey != visual.APIKey || d.WireAPI != visual.WireAPI
				d.setDraftVisual(visual)
				if changed {
					m.resetEditorEndpoint(ag)
				}
				d.SavedContextWindow = visual.ModelContextWindow
				d.SavedAutoCompact = visual.AutoCompactThreshold
				if firstLoad && !d.SyncProfileManual {
					d.ActiveProfileBaseURL = visual.BaseURL
				}
			}
			if m.showEditorDraftFile(filePath, fileIdx) {
				switch subTab {
				case 0:
					d.cacheVisualParams(sections)
				case 1:
					d.cacheOutline(outline)
				}
			}
			if m.editorTools.CatalogPending {
				m.syncEditorBasicDraft()
			}
			m.reconcileEditorProfileSync()
			m.editorRev.Bump()
		})
	}
	if demo || m.disableDesktop() {
		load()
	} else {
		go load()
	}
}

func (d *editorDrawerState) currentVisualConfig() registry.VisualConfig {
	return registry.VisualConfig{
		ReplaceProviderAuth:  d.AuthEdited,
		AutoCompactEdited:    d.AutoCompactEdited || d.hasAutoCompactChanges(),
		ContextWindowEdited:  d.ContextWindowEdited || d.hasContextWindowChanges(),
		BaseURL:              strings.TrimSpace(d.BaseURL),
		APIKey:               strings.TrimSpace(d.APIKey),
		Model:                strings.TrimSpace(d.Model),
		FastModel:            strings.TrimSpace(d.FastModel),
		WireAPI:              strings.TrimSpace(d.WireAPI),
		AuthMode:             strings.TrimSpace(d.AuthMode),
		SonnetModel:          strings.TrimSpace(d.SonnetModel),
		OpusModel:            strings.TrimSpace(d.OpusModel),
		HaikuModel:           strings.TrimSpace(d.HaikuModel),
		SubagentModel:        strings.TrimSpace(d.SubagentModel),
		ReasoningModel:       strings.TrimSpace(d.ReasoningModel),
		ModelContextWindow:   strings.TrimSpace(d.ModelContextWindow),
		AutoCompactThreshold: strings.TrimSpace(d.AutoCompactThreshold),
	}
}

func (d *editorDrawerState) hasContextWindowChanges() bool {
	return strings.TrimSpace(d.ModelContextWindow) != strings.TrimSpace(d.SavedContextWindow)
}

func (d *editorDrawerState) hasAutoCompactChanges() bool {
	return strings.TrimSpace(d.AutoCompactThreshold) != strings.TrimSpace(d.SavedAutoCompact)
}

func (d *editorDrawerState) hasVisualBasicChanges() bool {
	if d.AuthEdited || d.AutoCompactEdited || d.ContextWindowEdited {
		return true
	}
	cur := d.currentVisualConfig()
	init := d.InitialVisual
	return cur.BaseURL != init.BaseURL ||
		cur.APIKey != init.APIKey ||
		cur.Model != init.Model ||
		cur.FastModel != init.FastModel ||
		cur.WireAPI != init.WireAPI ||
		cur.AuthMode != init.AuthMode ||
		cur.SonnetModel != init.SonnetModel ||
		cur.OpusModel != init.OpusModel ||
		cur.HaikuModel != init.HaikuModel ||
		cur.SubagentModel != init.SubagentModel ||
		cur.ReasoningModel != init.ReasoningModel ||
		cur.ModelContextWindow != init.ModelContextWindow ||
		cur.AutoCompactThreshold != init.AutoCompactThreshold
}

func (d *editorDrawerState) hasParamBufferChanges() bool {
	if d.ParamsDirty {
		return true
	}
	if d.EditBuf != nil && d.EditBuf.String() != d.OriginalText {
		return true
	}
	return false
}

func (d *editorDrawerState) firstParamValidationError() string {
	if len(d.ParamValidationErrs) == 0 {
		return ""
	}
	var firstKey, firstMsg string
	for k, msg := range d.ParamValidationErrs {
		if msg == "" {
			continue
		}
		if firstKey == "" || k < firstKey {
			firstKey = k
			firstMsg = msg
		}
	}
	return firstMsg
}

func (m *Module) saveRemoteRawEditorConfig(closeAfter bool) {
	if m.editorDrawer.Saving || m.editorDrawer.EditBuf == nil {
		return
	}
	content := m.editorDrawer.EditBuf.String()
	format := m.editorDrawer.LoadedFormat
	if err := formats.Validate(format, content); err != nil {
		m.editorDrawer.ValidationErr = i18n.FormatError(err)
		m.bumpEditor()
		return
	}
	rfPort, ok := host.UseService[sshcore.RemoteFilePort](m.host)
	if !ok || rfPort == nil {
		errMsg := i18n.T("t_ssh_toast_remote_save_failed")
		m.editorDrawer.ValidationErr = errMsg
		m.bumpEditor()
		m.toast(errMsg, m.editorDrawer.LoadedPath, "error")
		return
	}

	hostID := m.editorDrawer.RemoteHostID
	hostName := firstNonEmpty(m.editorDrawer.RemoteHostName, hostID)
	remotePath := m.editorDrawer.RemotePath
	loadedPath := m.editorDrawer.LoadedPath
	beforeText := m.editorDrawer.OriginalText
	gen := m.agentEditorLoadGen
	ag, _, hasAgent := m.findAgentByKey(m.editorDrawer.AgentKey)
	buffer := m.editorDrawer.EditBuf
	version := buffer.Version()
	snapDir, maxSnaps, demo := m.snapDir(), m.cfg().EffectiveMaxSnapshots(), m.isDemo()
	agentID := "ssh"
	if hasAgent {
		agentID = ag.Spec.ID
	}

	m.editorDrawer.Saving = true
	m.editorDrawer.ValidationErr = ""
	m.bumpEditor()

	save := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var snapshot appcfg.SnapshotMeta
		var mtime time.Time
		var err error
		if !demo {
			var current []byte
			current, _, _, err = rfPort.ReadRemoteFile(ctx, hostID, remotePath)
			if err == nil && string(current) != beforeText {
				err = fmt.Errorf("%s", i18n.T("t_agents_drawer_external_modified"))
			}
			if err == nil && strings.TrimSpace(snapDir) == "" {
				err = fmt.Errorf("remote snapshot directory is unavailable")
			}
			if err == nil {
				snapshot, err = appcfg.CreateRawSnapshotBytes(snapDir, agentID, loadedPath, remoteFileSnapshotSuffix, current, maxSnaps)
			}
		}
		if err == nil {
			mtime, err = rfPort.WriteRemoteFile(ctx, hostID, remotePath, []byte(content))
		}
		m.updateUI(func() {
			sameEditor := m.agentEditorLoadGen == gen && m.editorDrawer.RemoteMode &&
				m.editorDrawer.RemoteHostID == hostID && m.editorDrawer.RemotePath == remotePath &&
				m.editorDrawer.EditBuf == buffer
			if sameEditor {
				m.editorDrawer.Saving = false
			}
			if err != nil {
				errText := i18n.FormatError(err)
				if sameEditor {
					m.editorDrawer.ValidationErr = errText
					m.bumpEditor()
				}
				m.toast(i18n.T("t_ssh_toast_remote_save_failed"), errText, "error")
				return
			}
			unchanged := sameEditor && buffer.Version() == version
			if sameEditor {
				m.editorDrawer.ValidationErr = ""
				m.editorDrawer.LoadedMtime = mtime
				m.editorDrawer.OriginalText = content
				m.editorDrawer.invalidateRedactedCache()
				origBuf := editor.NewBuffer(content)
				lang := editor.LanguageForText(path.Base(remotePath), content)
				origBuf.SetLanguage(lang)
				m.editorDrawer.OriginalBuf = origBuf
				if unchanged {
					buffer.MarkSaved()
				}
				if m.editorDrawer.CodeEditor != nil {
					m.editorDrawer.CodeEditor.DiffBase = origBuf
				}
				if m.editorDrawer.DiffViewer != nil {
					m.editorDrawer.DiffViewer.Old = origBuf
				}
				m.syncEditorWatchSnapshot()
				m.bumpEditor()
			}
			diffText, add, del := appcfg.BuildCompactDiff(beforeText, content, 60)
			rec := appcfg.ChangeRecord{
				Category:     "raw",
				Action:       i18n.T("t_common_changelog_raw_edit"),
				ActionCode:   "raw_edit",
				EnvID:        "ssh:" + hostID,
				EnvLabel:     "SSH · " + hostName,
				TargetPath:   loadedPath,
				SnapshotPath: snapshot.SnapPath,
				Summary:      i18n.Tf("t_common_changelog_raw_summary", i18n.Args{"file": path.Base(remotePath), "added": add, "removed": del}),
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
			}
			if snapshot.SnapPath != "" {
				rec.Files = []appcfg.RollbackFileEntry{{TargetPath: loadedPath, SnapshotPath: snapshot.SnapPath, ExistedBefore: true, Kind: remoteFileSnapshotKind}}
			}
			if hasAgent {
				rec.AgentID = ag.Spec.ID
				rec.AgentName = ag.Spec.Name
				rec.EnvID = ag.Env.ID
				rec.EnvLabel = ag.Env.Label
			}
			m.recordChange(rec)
			if m.isDemo() {
				m.toast(i18n.T("t_ssh_toast_remote_saved_demo"), hostName+":"+remotePath, "success")
			} else {
				m.toast(i18n.T("t_ssh_toast_remote_saved"), hostName+":"+remotePath, "success")
			}
			if closeAfter && unchanged {
				m.CloseEditorDrawer()
			}
		})
	}
	if m.disableDesktop() {
		save()
	} else {
		go save()
	}
}

func (m *Module) restoreEditorSnapshot(ag registry.DiscoveredAgent, snap appcfg.SnapshotMeta) {
	if m.isDemo() {
		m.recordChange(appcfg.ChangeRecord{
			Category:     "rollback",
			Action:       i18n.T("t_agents_changelog_snapshot_rollback"),
			ActionCode:   "snapshot_rollback",
			AgentID:      ag.Spec.ID,
			AgentName:    ag.Spec.Name,
			EnvID:        ag.Env.ID,
			EnvLabel:     ag.Env.Label,
			TargetPath:   m.editorDrawer.LoadedPath,
			SnapshotPath: snap.SnapPath,
			Summary:      i18n.Tf("t_agents_changelog_restore_snapshot_summary", i18n.Args{"file": snap.FileName}),
			CanRollback:  true,
		})
		m.toast(i18n.T("t_agents_toast_demo_rollback_done"), i18n.Tf("t_agents_toast_demo_restored_snap", i18n.Args{"file": snap.FileName}), "success")
		return
	}
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	targetPath := m.editorDrawer.LoadedPath
	go func() {
		rbRec, err := appcfg.RollbackChange(snapDir, dataDir, appcfg.ChangeRecord{
			Action:       i18n.T("t_agents_changelog_history_snapshot"),
			ActionCode:   "snapshot_history",
			AgentID:      ag.Spec.ID,
			AgentName:    ag.Spec.Name,
			EnvID:        ag.Env.ID,
			EnvLabel:     ag.Env.Label,
			TargetPath:   targetPath,
			SnapshotPath: snap.SnapPath,
		}, maxSnaps)
		var nextVisual registry.VisualConfig
		var nextAuth registry.EndpointAuthInfo
		var nextFP string
		var nextFileFPs map[string]string
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			agCopy := ag
			nextVisual = registry.ReadVisualConfig(agCopy)
			agCopy.Visual = nextVisual
			nextAuth = registry.DetectEndpointAuth(agCopy)
			registry.RefreshAgentConfigFingerprint(&agCopy)
			nextFP = agCopy.ConfigFingerprint
			nextFileFPs = agCopy.ConfigFileFingerprints
			pl := m.evalClientReload(registry.ClientReloadRequest{
				AgentID:          ag.Spec.ID,
				AgentName:        ag.Spec.Name,
				Env:              ag.Env,
				ChangeKind:       registry.ChangeKindConfig,
				ChangedAt:        time.Now(),
				WrittenPaths:     []string{targetPath},
				ConfigRemovedEnv: strings.EqualFold(ag.Spec.ID, "claude"),
			})
			reloadPlan = &pl
		}
		m.updateUI(func() {
			if err != nil {
				m.handlePossibleFileLockError(err, targetPath, i18n.T("t_agents_op_rollback_snapshot"), func() error {
					if rerr := appcfg.RestoreSnapshot(snapDir, ag.Spec.ID, snap.SnapPath, targetPath, maxSnaps); rerr != nil {
						return rerr
					}
					pl := m.evalClientReload(registry.ClientReloadRequest{
						AgentID:          ag.Spec.ID,
						AgentName:        ag.Spec.Name,
						Env:              ag.Env,
						ChangeKind:       registry.ChangeKindConfig,
						ChangedAt:        time.Now(),
						WrittenPaths:     []string{targetPath},
						ConfigRemovedEnv: strings.EqualFold(ag.Spec.ID, "claude"),
					})
					m.updateUI(func() {
						m.RefreshAgentsAsync()
						m.PromptClientReload(pl)
					})
					return nil
				})
				return
			}
			m.recordChange(rbRec)
			if _, idx, ok := m.findAgentByKey(ag.Key); ok {
				m.agents[idx].Visual = nextVisual
				m.agents[idx].AuthInfo = nextAuth
				m.agents[idx].ConfigFingerprint = nextFP
				m.agents[idx].ConfigFileFingerprints = nextFileFPs
				m.syncAgentActiveProfilesLocked()
				m.syncEditorActiveProfileLinkLocked(ag.Key)
				if reloadPlan != nil {
					rel := registry.EvaluateReload(m.agents[idx])
					rel.Plan = reloadPlan
					m.editorDrawer.LastReload = &rel
				}
			}
			m.loadEditorFileAt(m.editorDrawer.FileIndex)
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
			m.toast(i18n.T("t_agents_toast_snapshot_restored"), filepath.Base(targetPath), "success")
			if reloadPlan != nil {
				m.PromptClientReload(*reloadPlan)
			}
		})
	}()
}

func (m *Module) restoreBaselineAsync(agentID, agentName, envID, envLabel, targetPath string) {
	baseFile := filepath.Base(targetPath)
	if m.isDemo() {
		m.recordChange(appcfg.ChangeRecord{
			Category:    "rollback",
			Action:      i18n.T("t_common_changelog_restore_baseline_action"),
			ActionCode:  "restore_baseline",
			AgentID:     agentID,
			AgentName:   agentName,
			EnvID:       envID,
			EnvLabel:    envLabel,
			TargetPath:  targetPath,
			Summary:     i18n.Tf("t_demo_baseline_summary", i18n.Args{"file": baseFile}),
			CanRollback: true,
		})
		m.toast(i18n.T("t_demo_baseline_title"), i18n.Tf("t_demo_baseline_desc", i18n.Args{"file": baseFile}), "success")
		return
	}

	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	var targetEnv envscan.Environment
	for _, e := range m.environments() {
		if e.ID == envID {
			targetEnv = e
			break
		}
	}
	go func() {
		rbRec, err := appcfg.RestoreBaseline(snapDir, dataDir, agentID, agentName, envID, envLabel, targetPath, maxSnaps)
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			pl := m.evalClientReload(registry.ClientReloadRequest{
				AgentID:          agentID,
				AgentName:        agentName,
				Env:              targetEnv,
				ChangeKind:       registry.ChangeKindConfig,
				ChangedAt:        time.Now(),
				WrittenPaths:     []string{targetPath},
				ConfigRemovedEnv: strings.EqualFold(agentID, "claude"),
			})
			reloadPlan = &pl
		}
		m.updateUI(func() {
			if err != nil {
				m.handlePossibleFileLockError(err, targetPath, i18n.T("t_common_op_restore_baseline"), func() error {
					if _, rerr := appcfg.RestoreBaseline(snapDir, dataDir, agentID, agentName, envID, envLabel, targetPath, maxSnaps); rerr != nil {
						return rerr
					}
					pl := m.evalClientReload(registry.ClientReloadRequest{
						AgentID:          agentID,
						AgentName:        agentName,
						Env:              targetEnv,
						ChangeKind:       registry.ChangeKindConfig,
						ChangedAt:        time.Now(),
						WrittenPaths:     []string{targetPath},
						ConfigRemovedEnv: strings.EqualFold(agentID, "claude"),
					})
					m.updateUI(func() {
						m.RefreshAgentsAsync()
						m.PromptClientReload(pl)
					})
					return nil
				})
				return
			}
			m.recordChange(rbRec)
			if m.editorDrawer.Open && m.editorDrawer.LoadedPath == targetPath {
				m.loadEditorFileAt(m.editorDrawer.FileIndex)
			}
			m.toast(i18n.T("t_common_baseline_title"), i18n.Tf("t_common_baseline_desc", i18n.Args{"file": baseFile}), "success")
			m.RefreshAgentsAsync()
			if reloadPlan != nil {
				m.PromptClientReload(*reloadPlan)
			}
		})
	}()
}

// --- 右侧宽幅滑出式配置编辑抽屉渲染 ---

func renderStyledInputSig(p uikit.Palette, key string, sig *ui.Signal[string], placeholder, a11yLabel string, password bool) *ui.TextInputElement {
	var inp *ui.TextInputElement
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp = ui.TextInputBase(sig).Placeholder(placeholder).Password(password)
		inp.Key(key).Label(a11yLabel).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
	})
	return inp
}

func renderStyledInputSigPassword(p uikit.Palette, key string, sig *ui.Signal[string], placeholder, a11yLabel string, passwordFn func() bool) *ui.TextInputElement {
	var inp *ui.TextInputElement
	box := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp = ui.TextInputBase(sig).Placeholder(placeholder).Password(passwordFn)
		inp.Key(key).Label(a11yLabel).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
	})
	return inp
}

func (d *editorDrawerState) invalidateRedactedCache() {
	if d == nil {
		return
	}
	d.redactedCacheGen++
	d.redactedRawEditor = nil
	d.redactedRawOrigText = ""
	d.redactedDiffViewer = nil
	d.redactedDiffOrigText = ""
}

func (d *editorDrawerState) ensureRedactedCodeEditor() *editor.State {
	if d == nil || d.CodeEditor == nil || d.EditBuf == nil {
		return nil
	}
	ver := d.EditBuf.Version()
	origVer := uint64(0)
	if d.OriginalBuf != nil {
		origVer = d.OriginalBuf.Version()
	}
	if d.redactedRawEditor != nil &&
		d.redactedRawPath == d.LoadedPath &&
		d.redactedRawVer == ver &&
		d.redactedRawOrigVer == origVer &&
		d.redactedRawOrigText == d.OriginalText {
		d.redactedRawEditor.SoftWrap = d.SoftWrap
		return d.redactedRawEditor
	}
	redactedOrig, redactedEdit, _ := privacy.RedactDiffPair(d.OriginalText, d.EditBuf.String())
	origBuf := editor.NewBuffer(redactedOrig)
	editBuf := editor.NewBuffer(redactedEdit)
	lang := editor.LanguageForText(filepath.Base(d.LoadedPath), redactedEdit)
	origBuf.SetLanguage(lang)
	editBuf.SetLanguage(lang)
	st := &editor.State{
		Buffer:   editBuf,
		DiffBase: origBuf,
		ReadOnly: true,
		SoftWrap: d.SoftWrap,
	}
	d.redactedRawPath = d.LoadedPath
	d.redactedRawVer = ver
	d.redactedRawOrigVer = origVer
	d.redactedRawOrigText = d.OriginalText
	d.redactedRawEditor = st
	return st
}

func (d *editorDrawerState) ensureRedactedDiffViewer() *editor.DiffState {
	if d == nil || d.DiffViewer == nil || d.EditBuf == nil {
		return nil
	}
	ver := d.EditBuf.Version()
	origVer := uint64(0)
	if d.OriginalBuf != nil {
		origVer = d.OriginalBuf.Version()
	}
	if d.redactedDiffViewer != nil &&
		d.redactedDiffPath == d.LoadedPath &&
		d.redactedDiffVer == ver &&
		d.redactedDiffOrigVer == origVer &&
		d.redactedDiffOrigText == d.OriginalText {
		d.redactedDiffViewer.Wrap = d.SoftWrap
		d.redactedDiffViewer.Layout = d.DiffViewer.Layout
		return d.redactedDiffViewer
	}
	redactedOrig, redactedEdit, _ := privacy.RedactDiffPair(d.OriginalText, d.EditBuf.String())
	origBuf := editor.NewBuffer(redactedOrig)
	editBuf := editor.NewBuffer(redactedEdit)
	lang := editor.LanguageForText(filepath.Base(d.LoadedPath), redactedEdit)
	origBuf.SetLanguage(lang)
	editBuf.SetLanguage(lang)
	dv := &editor.DiffState{
		Old:      origBuf,
		New:      editBuf,
		Layout:   d.DiffViewer.Layout,
		Editable: false,
		Wrap:     d.SoftWrap,
	}
	d.redactedDiffPath = d.LoadedPath
	d.redactedDiffVer = ver
	d.redactedDiffOrigVer = origVer
	d.redactedDiffOrigText = d.OriginalText
	d.redactedDiffViewer = dv
	return dv
}

func (d *editorDrawerState) cachedPreviewLines(maxLines int) (previewText string, totalLines int, truncated bool, empty bool) {
	if d.PreviewCacheValid && d.PreviewCacheSource == d.OriginalText && d.PreviewCacheMaxLines == maxLines {
		return d.PreviewCacheText, d.PreviewCacheLines, d.PreviewCacheTrunc, d.PreviewCacheEmpty
	}
	raw := strings.ReplaceAll(d.OriginalText, "\r\n", "\n")
	d.PreviewCacheSource = d.OriginalText
	d.PreviewCacheMaxLines = maxLines
	d.PreviewCacheValid = true
	if strings.TrimSpace(raw) == "" {
		d.PreviewCacheText = ""
		d.PreviewCacheLines = 0
		d.PreviewCacheTrunc = false
		d.PreviewCacheEmpty = true
		return "", 0, false, true
	}
	totalLines = strings.Count(raw, "\n") + 1
	parts := strings.SplitN(raw, "\n", maxLines+1)
	shownLines := parts
	if len(parts) > maxLines {
		shownLines = parts[:maxLines]
		truncated = true
	}
	previewText = strings.Join(shownLines, "\n")
	d.PreviewCacheText = previewText
	d.PreviewCacheLines = totalLines
	d.PreviewCacheTrunc = truncated
	d.PreviewCacheEmpty = false
	return previewText, totalLines, truncated, false
}

func (d *editorDrawerState) currentRawContent() string {
	if d.EditBuf != nil {
		return d.EditBuf.String()
	}
	return d.OriginalText
}

func (d *editorDrawerState) cacheOutline(entries []configTOCEntry) {
	d.tocCacheHasBuf = true
	d.tocCacheFormat = d.LoadedFormat
	d.tocCacheVersion = d.EditBuf.Version()
	d.tocCacheTextLen = d.EditBuf.Len()
	d.tocCacheSource = ""
	d.tocCacheEntries = entries
}

func (d *editorDrawerState) cachedOutlineEntries() []configTOCEntry {
	hasBuf := d.EditBuf != nil
	if hasBuf {
		ver := d.EditBuf.Version()
		if d.tocCacheHasBuf && d.tocCacheFormat == d.LoadedFormat && d.tocCacheVersion == ver {
			return d.tocCacheEntries
		}
		text := d.EditBuf.String()
		entries := parseConfigOutline(d.LoadedFormat, text)
		d.cacheOutline(entries)
		return entries
	}
	if !d.tocCacheHasBuf && d.tocCacheFormat == d.LoadedFormat && d.tocCacheTextLen == len(d.OriginalText) && d.tocCacheSource == d.OriginalText {
		return d.tocCacheEntries
	}
	entries := parseConfigOutline(d.LoadedFormat, d.OriginalText)
	d.tocCacheHasBuf = false
	d.tocCacheFormat = d.LoadedFormat
	d.tocCacheVersion = 0
	d.tocCacheTextLen = len(d.OriginalText)
	d.tocCacheSource = d.OriginalText
	d.tocCacheEntries = entries
	return entries
}

func (d *editorDrawerState) cacheVisualParams(sections []visualParamSection) {
	d.paramsCacheHasBuf = true
	d.paramsCacheFormat = d.LoadedFormat
	d.paramsCacheVersion = d.EditBuf.Version()
	d.paramsCacheTextLen = d.EditBuf.Len()
	d.paramsCacheSource = ""
	d.paramsCacheSections = sections
}

func (d *editorDrawerState) cachedVisualParamSections() []visualParamSection {
	hasBuf := d.EditBuf != nil
	if hasBuf {
		ver := d.EditBuf.Version()
		if d.paramsCacheHasBuf && d.paramsCacheFormat == d.LoadedFormat && d.paramsCacheVersion == ver {
			return d.paramsCacheSections
		}
		text := d.EditBuf.String()
		secs := parseVisualParams(d.LoadedFormat, text)
		d.cacheVisualParams(secs)
		return secs
	}
	if !d.paramsCacheHasBuf && d.paramsCacheFormat == d.LoadedFormat && d.paramsCacheTextLen == len(d.OriginalText) && d.paramsCacheSource == d.OriginalText {
		return d.paramsCacheSections
	}
	secs := parseVisualParams(d.LoadedFormat, d.OriginalText)
	d.paramsCacheHasBuf = false
	d.paramsCacheFormat = d.LoadedFormat
	d.paramsCacheVersion = 0
	d.paramsCacheTextLen = len(d.OriginalText)
	d.paramsCacheSource = d.OriginalText
	d.paramsCacheSections = secs
	return secs
}

func (d *editorDrawerState) visualParamCount() int {
	total := 0
	for _, sec := range d.cachedVisualParamSections() {
		total += len(sec.Items)
	}
	return total
}

// applyVisualParamEdit 将参数可视化表单的编辑实时保真回写到配置缓冲区，保留注释与原结构。
func (m *Module) applyVisualParamEdit(item visualParamItem, newVal any, bumpStruct bool) {
	if m.editorDrawer.Saving || m.editorDrawer.Loading || !m.syncEditorBasicDraft() {
		return
	}
	src := m.editorDrawer.currentRawContent()
	updated, err := patchVisualParamValue(m.editorDrawer.LoadedFormat, src, item, newVal)
	if err != nil {
		msg := i18n.FormatError(err)
		if m.editorDrawer.ParamValidationErrs == nil {
			m.editorDrawer.ParamValidationErrs = map[string]string{}
		}
		m.editorDrawer.ParamValidationErrs[item.ID] = msg
		if m.editorDrawer.ParamDraftValues == nil {
			m.editorDrawer.ParamDraftValues = map[string]string{}
		}
		m.editorDrawer.ParamDraftValues[item.ID] = fmt.Sprint(newVal)
		if f := m.editorDrawer.DraftFiles[m.editorDrawer.LoadedPath]; f != nil {
			f.paramErrs, f.paramValues = m.editorDrawer.ParamValidationErrs, m.editorDrawer.ParamDraftValues
		}
		m.editorDrawer.ValidationErr = msg
		m.bumpEditor()
		return
	}
	if m.editorDrawer.ParamValidationErrs != nil {
		delete(m.editorDrawer.ParamValidationErrs, item.ID)
	}
	delete(m.editorDrawer.ParamDraftValues, item.ID)
	m.editorDrawer.ValidationErr = m.editorDrawer.firstParamValidationError()
	if updated == src {
		m.bumpEditor()
		return
	}
	if m.editorDrawer.EditBuf != nil {
		m.editorDrawer.EditBuf.Set(updated)
		m.editorDrawer.ParamsSyncedVer = m.editorDrawer.EditBuf.Version()
		// 在非源码页签编辑缓冲区时同步新建干净的 CodeEditor 状态，避免切回源码页签后出现旧 changedKey 漂移
		if m.editorDrawer.SubTab != 1 && m.editorDrawer.CodeEditor != nil {
			m.editorDrawer.CodeEditor = &editor.State{
				Buffer:   m.editorDrawer.EditBuf,
				DiffBase: m.editorDrawer.OriginalBuf,
				SoftWrap: m.editorDrawer.SoftWrap,
			}
			if f := m.editorDrawer.DraftFiles[m.editorDrawer.LoadedPath]; f != nil {
				f.code = m.editorDrawer.CodeEditor
			}
		}
	} else {
		m.editorDrawer.OriginalText = updated
	}
	m.editorDrawer.ParamsDirty = true
	if bumpStruct {
		m.editorDrawer.ParamsStructRev++
	}
	m.syncEditorRawDraft()
	m.bumpEditor()
}

// jumpEditorToLine 将源码编辑器跳转到目标 1-based 行，滚动到可视区并高亮该行。
func (m *Module) jumpEditorToLine(line1Based int, tocID string, highlightColor style.Color) {
	if line1Based < 1 {
		line1Based = 1
	}
	if m.editorDrawer.SubTab != 1 {
		m.editorDrawer.SubTab = 1
	}
	m.editorDrawer.ActiveTOCID = tocID
	m.editorDrawer.ActiveTOCLine = line1Based
	jumpTarget := func(st *editor.State) {
		if st == nil || st.Buffer == nil {
			return
		}
		lineIdx := line1Based - 1
		if maxLine := st.Buffer.LineCount() - 1; maxLine >= 0 && lineIdx > maxLine {
			lineIdx = maxLine
		}
		if lineIdx < 0 {
			lineIdx = 0
		}
		st.Unfold(lineIdx)
		st.GoTo(editor.Pos{Line: lineIdx, Col: 0})
		if highlightColor.A > 0 {
			st.LineBackgrounds = []editor.LineBackground{{First: lineIdx, Last: lineIdx, Color: highlightColor}}
		}
		st.Refresh()
	}
	jumpTarget(m.editorDrawer.CodeEditor)
	if m.privacyMask() {
		jumpTarget(m.editorDrawer.ensureRedactedCodeEditor())
	}
	m.bumpEditor()
}

func (m *Module) gracefulRestartAgentAsync(spec registry.AgentSpec) {
	if m.isDemo() {
		m.toast(i18n.T("t_agents_toast_demo_mode"), i18n.Tf("t_agents_toast_demo_restarted", i18n.Args{"name": spec.Name}), "success")
		return
	}
	restartFn := m.gracefulRestartFn
	if restartFn == nil {
		restartFn = registry.GracefulRestartAgent
	}
	m.restartingAgentCount.Add(1)
	go func() {
		defer m.restartingAgentCount.Add(-1)
		err := restartFn(spec)
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_agents_toast_restart_failed"), i18n.FormatError(err), "error")
			} else {
				m.toast(i18n.T("t_agents_toast_restart_sent"), spec.Name, "success")
			}
		})
	}()
}
