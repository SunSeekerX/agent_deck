package ui

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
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

// editorDrawerState 持有右侧滑出式配置编辑抽屉状态（可视化 + 原始源码 + Diff + 快照）。
type editorDrawerState struct {
	Open             bool
	AgentKey         string
	FileIndex        int
	SubTab           int // 0=可视化表单, 1=原始源码, 2=变更 Diff, 3=历史快照
	ShowAPIKey       bool
	AuthEdited       bool
	Saving           bool
	ValidationErr    string
	ExternalModified bool
	LoadedPath       string
	LoadedFormat     formats.Format
	LoadedMtime      time.Time
	OriginalText     string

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

	// 本地网关通用模型映射草稿
	ModelMapFromDraft string
	ModelMapToDraft   string

	// MyGo 原生代码编辑器与 Diff 状态
	OriginalBuf *editor.Buffer
	EditBuf     *editor.Buffer
	CodeEditor  *editor.State
	DiffViewer  *editor.DiffState
	SoftWrap    bool

	// 快照与重载反馈
	Snapshots  []appcfg.SnapshotMeta
	LastReload *registry.ReloadResult

	// 远程 SFTP 文件编辑上下文
	RemoteMode     bool
	RemoteHostID   string
	RemoteHostName string
	RemotePath     string
}

// OpenAgentEditor 打开指定 Agent 的右侧配置编辑抽屉（加载可视化字段 + 源码编辑器 + 快照）。
func (m *Module) OpenAgentEditor(agentKey string, subTab int) {
	ag, _, ok := m.findAgentByKey(agentKey)
	if !ok {
		return
	}
	if hostID, remotePath, isRemote := parseRemoteURI(ag.PrimaryConfigPath); isRemote {
		if err := m.OpenRemoteFileInEditor(hostID, ag.Env.Label, remotePath, 1); err != nil {
			m.toast(i18n.T("t_ssh_toast_remote_open_failed"), i18n.FormatError(err), "error")
			return
		}
		m.editorDrawer.AgentKey = agentKey
		m.editorDrawer.FileIndex = 0
		return
	}
	m.editorDrawer = editorDrawerState{
		Open:           true,
		AgentKey:       agentKey,
		FileIndex:      0,
		SubTab:         subTab,
		SoftWrap:       true,
		BaseURL:        ag.Visual.BaseURL,
		APIKey:         ag.Visual.APIKey,
		Model:          ag.Visual.Model,
		FastModel:      ag.Visual.FastModel,
		WireAPI:        ag.Visual.WireAPI,
		AuthMode:       ag.Visual.AuthMode,
		SonnetModel:    ag.Visual.SonnetModel,
		OpusModel:      ag.Visual.OpusModel,
		HaikuModel:     ag.Visual.HaikuModel,
		SubagentModel:  ag.Visual.SubagentModel,
		ReasoningModel: ag.Visual.ReasoningModel,
	}
	rel := registry.EvaluateReload(ag)
	m.editorDrawer.LastReload = &rel
	m.loadEditorFileAt(0)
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
				Layout:   editor.DiffUnified,
				Editable: true,
				Wrap:     m.editorDrawer.SoftWrap,
			}
			m.syncEditorWatchSnapshot()
		})
	}
	if m.disableDesktop() {
		load()
	} else {
		go load()
	}
	return nil
}

// CloseEditorDrawer 关闭右侧配置编辑抽屉并同步文件监听快照。
func (m *Module) CloseEditorDrawer() {
	m.editorDrawer.Open = false
	m.syncEditorWatchSnapshot()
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
	if !ok {
		return
	}
	if fileIdx < 0 || fileIdx >= len(ag.Files) {
		fileIdx = 0
	}
	if len(ag.Files) > 0 {
		if hostID, remotePath, ok := parseRemoteURI(ag.Files[fileIdx].AbsPath); ok {
			if err := m.OpenRemoteFileInEditor(hostID, ag.Env.Label, remotePath, 1); err != nil {
				m.editorDrawer.ValidationErr = i18n.FormatError(err)
				return
			}
			m.editorDrawer.AgentKey, m.editorDrawer.FileIndex = ag.Key, fileIdx
			return
		}
	}
	m.agentEditorLoadGen++
	gen := m.agentEditorLoadGen
	m.editorDrawer.FileIndex = fileIdx
	m.editorDrawer.ValidationErr = ""
	m.editorDrawer.ExternalModified = false
	m.editorDrawer.LoadedPath = ""
	m.editorDrawer.OriginalBuf, m.editorDrawer.EditBuf = nil, nil
	m.editorDrawer.CodeEditor, m.editorDrawer.DiffViewer = nil, nil

	var filePath string
	var format formats.Format
	if len(ag.Files) > 0 {
		f := ag.Files[fileIdx]
		filePath = f.AbsPath
		format = f.Format
		if format == "" {
			format = formats.Detect(filePath)
		}
	}

	apply := func(content string, mtime time.Time, snapshots []appcfg.SnapshotMeta) {
		if m.agentEditorLoadGen != gen || m.editorDrawer.AgentKey != ag.Key || m.editorDrawer.FileIndex != fileIdx {
			return
		}
		m.editorDrawer.LoadedPath = filePath
		m.editorDrawer.LoadedFormat = format
		m.editorDrawer.LoadedMtime = mtime
		m.editorDrawer.OriginalText = content
		m.syncEditorWatchSnapshot()

		origBuf := editor.NewBuffer(content)
		editBuf := editor.NewBuffer(content)
		lang := editor.LanguageForText(filepath.Base(filePath), content)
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
			Layout:   editor.DiffUnified,
			Editable: true,
			Wrap:     m.editorDrawer.SoftWrap,
		}
		m.editorDrawer.Snapshots = snapshots
	}

	if m.isDemo() {
		content := m.demoFiles[filePath]
		apply(content, time.Time{}, []appcfg.SnapshotMeta{
			{ID: "baseline", AgentID: ag.Spec.ID, TargetPath: filePath, FileName: "baseline" + filepath.Ext(filePath), Size: int64(len(content)), CreatedAt: time.Now().Add(-72 * time.Hour), IsBaseline: true},
			{ID: "20261203_061500", AgentID: ag.Spec.ID, TargetPath: filePath, FileName: "20261203_061500" + filepath.Ext(filePath), Size: int64(len(content)), CreatedAt: time.Now().Add(-2 * time.Hour)},
		})
		return
	}

	snapDir := m.snapDir()
	load := func() {
		content := ""
		var mtime time.Time
		if raw, err := os.ReadFile(filePath); err == nil {
			content = string(raw)
			if st, err := os.Stat(filePath); err == nil {
				mtime = st.ModTime()
			}
		}
		snapshots, _ := appcfg.ListSnapshots(snapDir, ag.Spec.ID, filePath)
		m.updateUI(func() { apply(content, mtime, snapshots) })
	}
	if m.disableDesktop() {
		load()
	} else {
		go load()
	}
}

func (m *Module) saveVisualConfig(closeAfter bool) {
	ag, idx, ok := m.findAgentByKey(m.editorDrawer.AgentKey)
	if !ok {
		return
	}
	visual := registry.VisualConfig{
		ReplaceProviderAuth: m.editorDrawer.AuthEdited,
		BaseURL:             strings.TrimSpace(m.editorDrawer.BaseURL),
		APIKey:              strings.TrimSpace(m.editorDrawer.APIKey),
		Model:               strings.TrimSpace(m.editorDrawer.Model),
		FastModel:           strings.TrimSpace(m.editorDrawer.FastModel),
		WireAPI:             strings.TrimSpace(m.editorDrawer.WireAPI),
		AuthMode:            strings.TrimSpace(m.editorDrawer.AuthMode),
		SonnetModel:         strings.TrimSpace(m.editorDrawer.SonnetModel),
		OpusModel:           strings.TrimSpace(m.editorDrawer.OpusModel),
		HaikuModel:          strings.TrimSpace(m.editorDrawer.HaikuModel),
		SubagentModel:       strings.TrimSpace(m.editorDrawer.SubagentModel),
		ReasoningModel:      strings.TrimSpace(m.editorDrawer.ReasoningModel),
	}

	if m.isDemo() {
		before := m.demoFiles[ag.PrimaryConfigPath]
		m.agents[idx].Visual = visual
		registry.RefreshAgentAuthInfo(&m.agents[idx])
		rel := registry.EvaluateReload(m.agents[idx])
		m.editorDrawer.LastReload = &rel
		modelLbl := firstNonEmpty(visual.Model, i18n.T("t_common_default"))
		endpointLbl := firstNonEmpty(visual.BaseURL, i18n.T("t_common_official_default"))
		m.recordChange(appcfg.ChangeRecord{
			Category:     "config",
			Action:       i18n.T("t_common_changelog_visual_save"),
			ActionCode:   "visual_save",
			AgentID:      ag.Spec.ID,
			AgentName:    ag.Spec.Name,
			EnvID:        ag.Env.ID,
			EnvLabel:     ag.Env.Label,
			TargetPath:   ag.PrimaryConfigPath,
			Summary:      i18n.Tf("t_common_changelog_visual_summary", i18n.Args{"model": modelLbl, "endpoint": endpointLbl}),
			DiffPreview:  i18n.Tf("t_demo_changelog_visual_diff", i18n.Args{"bytes": len(before), "model": modelLbl, "endpoint": endpointLbl}),
			AddedLines:   2,
			RemovedLines: 1,
			CanRollback:  true,
		})
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_demo_save_success"), ag.Spec.Name+" · "+rel.Message, "success")
		if closeAfter {
			m.CloseEditorDrawer()
		}
		return
	}

	m.editorDrawer.Saving = true
	m.editorDrawer.ValidationErr = ""
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	go func() {
		beforeRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
		err := registry.ApplyVisualConfig(ag, visual, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		var nextVisual registry.VisualConfig
		var nextAuth registry.EndpointAuthInfo
		var nextFP string
		var nextFileFPs map[string]string
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			afterRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
			diffText, add, del := appcfg.BuildCompactDiff(string(beforeRaw), string(afterRaw), 60)
			snapPath := appcfg.LatestSnapshotPath(snapDir, ag.Spec.ID, ag.PrimaryConfigPath)
			modelLbl := firstNonEmpty(visual.Model, i18n.T("t_common_default"))
			endpointLbl := firstNonEmpty(visual.BaseURL, i18n.T("t_common_official_default"))
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "config",
				Action:       i18n.T("t_common_changelog_visual_save"),
				ActionCode:   "visual_save",
				AgentID:      ag.Spec.ID,
				AgentName:    ag.Spec.Name,
				EnvID:        ag.Env.ID,
				EnvLabel:     ag.Env.Label,
				TargetPath:   ag.PrimaryConfigPath,
				SnapshotPath: snapPath,
				Summary:      i18n.Tf("t_common_changelog_visual_summary", i18n.Args{"model": modelLbl, "endpoint": endpointLbl}),
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  snapPath != "",
			})
			savedRec = &rec
			agCopy := ag
			nextVisual = registry.ReadVisualConfig(agCopy)
			agCopy.Visual = nextVisual
			nextAuth = registry.DetectEndpointAuth(agCopy)
			registry.RefreshAgentConfigFingerprint(&agCopy)
			nextFP = agCopy.ConfigFingerprint
			nextFileFPs = agCopy.ConfigFileFingerprints
			removedEnv := strings.EqualFold(ag.Spec.ID, "claude") && registry.DetectClaudeRemovedEnv(string(beforeRaw), string(afterRaw))
			pl := m.evalClientReload(registry.ClientReloadRequest{
				AgentID:          ag.Spec.ID,
				AgentName:        ag.Spec.Name,
				Env:              ag.Env,
				ChangeKind:       registry.ChangeKindConfig,
				ChangedAt:        time.Now(),
				WrittenPaths:     []string{ag.PrimaryConfigPath},
				ConfigRemovedEnv: removedEnv,
			})
			reloadPlan = &pl
		}
		m.updateUI(func() {
			m.editorDrawer.Saving = false
			if err != nil {
				m.editorDrawer.ValidationErr = i18n.FormatError(err)
				m.handlePossibleFileLockError(err, ag.PrimaryConfigPath, i18n.T("t_common_op_save_visual_config"), func() error {
					if rerr := registry.ApplyVisualConfig(ag, visual, snapDir, maxSnaps); rerr != nil {
						return rerr
					}
					afterRetryRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
					rRemovedEnv := strings.EqualFold(ag.Spec.ID, "claude") && registry.DetectClaudeRemovedEnv(string(beforeRaw), string(afterRetryRaw))
					pl := m.evalClientReload(registry.ClientReloadRequest{
						AgentID:          ag.Spec.ID,
						AgentName:        ag.Spec.Name,
						Env:              ag.Env,
						ChangeKind:       registry.ChangeKindConfig,
						ChangedAt:        time.Now(),
						WrittenPaths:     []string{ag.PrimaryConfigPath},
						ConfigRemovedEnv: rRemovedEnv,
					})
					m.updateUI(func() {
						m.RefreshAgentsAsync()
						m.PromptClientReload(pl)
					})
					return nil
				})
				return
			}
			if savedRec != nil {
				m.recordChange(*savedRec)
			}
			if m.editorDrawer.AgentKey == ag.Key {
				m.editorDrawer.AuthEdited = false
				m.editorDrawer.APIKey = nextVisual.APIKey
				m.editorDrawer.AuthMode = nextVisual.AuthMode
			}
			if _, curIdx, found := m.findAgentByKey(ag.Key); found {
				m.agents[curIdx].Visual = nextVisual
				m.agents[curIdx].AuthInfo = nextAuth
				m.agents[curIdx].ConfigFingerprint = nextFP
				m.agents[curIdx].ConfigFileFingerprints = nextFileFPs
				rel := registry.EvaluateReload(m.agents[curIdx])
				if reloadPlan != nil {
					rel.Plan = reloadPlan
				}
				m.editorDrawer.LastReload = &rel
				m.toast(i18n.T("t_common_config_saved_backup"), ag.Spec.Name+" · "+rel.ActionLabel, "success")
			}
			m.editorDrawer.SonnetModel = nextVisual.SonnetModel
			m.editorDrawer.OpusModel = nextVisual.OpusModel
			m.editorDrawer.HaikuModel = nextVisual.HaikuModel
			m.editorDrawer.SubagentModel = nextVisual.SubagentModel
			m.editorDrawer.ReasoningModel = nextVisual.ReasoningModel
			m.syncAgentActiveProfilesLocked()
			m.loadEditorFileAt(m.editorDrawer.FileIndex)
			m.publishAgentsRefreshed()
			if closeAfter {
				m.CloseEditorDrawer()
			}
			if reloadPlan != nil {
				m.PromptClientReload(*reloadPlan)
			}
		})
	}()
}

func (m *Module) saveRawEditorConfig(closeAfter bool) {
	if m.editorDrawer.RemoteMode {
		m.saveRemoteRawEditorConfig(closeAfter)
		return
	}
	ag, idx, ok := m.findAgentByKey(m.editorDrawer.AgentKey)
	if !ok || m.editorDrawer.EditBuf == nil {
		return
	}
	content := m.editorDrawer.EditBuf.String()
	beforeText := m.editorDrawer.OriginalText
	filePath := m.editorDrawer.LoadedPath
	format := m.editorDrawer.LoadedFormat
	if err := formats.Validate(format, content); err != nil {
		m.editorDrawer.ValidationErr = i18n.FormatError(err)
		return
	}
	m.editorDrawer.ValidationErr = ""

	if m.isDemo() {
		diffText, add, del := appcfg.BuildCompactDiff(beforeText, content, 60)
		m.demoFiles[filePath] = content
		m.loadEditorFileAt(m.editorDrawer.FileIndex)
		baseFile := filepath.Base(filePath)
		m.recordChange(appcfg.ChangeRecord{
			Category:     "raw",
			Action:       i18n.T("t_common_changelog_raw_edit"),
			ActionCode:   "raw_edit",
			AgentID:      ag.Spec.ID,
			AgentName:    ag.Spec.Name,
			EnvID:        ag.Env.ID,
			EnvLabel:     ag.Env.Label,
			TargetPath:   filePath,
			Summary:      i18n.Tf("t_common_changelog_raw_summary", i18n.Args{"file": baseFile, "added": add, "removed": del}),
			AddedLines:   add,
			RemovedLines: del,
			DiffPreview:  diffText,
			CanRollback:  true,
		})
		m.syncAgentActiveProfilesLocked()
		m.publishAgentsRefreshed()
		m.toast(i18n.T("t_demo_raw_saved_title"), i18n.Tf("t_demo_raw_saved_desc", i18n.Args{"file": baseFile}), "success")
		if closeAfter {
			m.CloseEditorDrawer()
		}
		return
	}

	m.editorDrawer.Saving = true
	snapDir := m.snapDir()
	dataDir := m.dataDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	go func() {
		err := registry.SaveRawConfig(ag.Spec.ID, filePath, format, content, snapDir, maxSnaps)
		var savedRec *appcfg.ChangeRecord
		var nextVisual registry.VisualConfig
		var nextAuth registry.EndpointAuthInfo
		var nextFP string
		var nextFileFPs map[string]string
		var reloadPlan *registry.ClientReloadPlan
		if err == nil {
			diffText, add, del := appcfg.BuildCompactDiff(beforeText, content, 60)
			snapPath := appcfg.LatestSnapshotPath(snapDir, ag.Spec.ID, filePath)
			rec, _ := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "raw",
				Action:       i18n.T("t_common_changelog_raw_edit"),
				ActionCode:   "raw_edit",
				AgentID:      ag.Spec.ID,
				AgentName:    ag.Spec.Name,
				EnvID:        ag.Env.ID,
				EnvLabel:     ag.Env.Label,
				TargetPath:   filePath,
				SnapshotPath: snapPath,
				Summary:      i18n.Tf("t_common_changelog_raw_summary", i18n.Args{"file": filepath.Base(filePath), "added": add, "removed": del}),
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  snapPath != "",
			})
			savedRec = &rec
			agCopy := ag
			nextVisual = registry.ReadVisualConfig(agCopy)
			agCopy.Visual = nextVisual
			nextAuth = registry.DetectEndpointAuth(agCopy)
			registry.RefreshAgentConfigFingerprint(&agCopy)
			nextFP = agCopy.ConfigFingerprint
			nextFileFPs = agCopy.ConfigFileFingerprints
			removedEnv := strings.EqualFold(ag.Spec.ID, "claude") && registry.DetectClaudeRemovedEnv(beforeText, content)
			chKind := registry.ChangeKindConfig
			if strings.Contains(strings.ToLower(filepath.Base(filePath)), "mcp") || strings.EqualFold(filepath.Base(filePath), ".claude.json") {
				chKind = registry.ChangeKindMCP
			}
			pl := m.evalClientReload(registry.ClientReloadRequest{
				AgentID:          ag.Spec.ID,
				AgentName:        ag.Spec.Name,
				Env:              ag.Env,
				ChangeKind:       chKind,
				ChangedAt:        time.Now(),
				WrittenPaths:     []string{filePath},
				ConfigRemovedEnv: removedEnv,
			})
			reloadPlan = &pl
		}
		m.updateUI(func() {
			m.editorDrawer.Saving = false
			if err != nil {
				m.editorDrawer.ValidationErr = i18n.FormatError(err)
				m.handlePossibleFileLockError(err, filePath, i18n.T("t_common_op_save_raw_config"), func() error {
					if rerr := registry.SaveRawConfig(ag.Spec.ID, filePath, format, content, snapDir, maxSnaps); rerr != nil {
						return rerr
					}
					rRemovedEnv := strings.EqualFold(ag.Spec.ID, "claude") && registry.DetectClaudeRemovedEnv(beforeText, content)
					rKind := registry.ChangeKindConfig
					if strings.Contains(strings.ToLower(filepath.Base(filePath)), "mcp") || strings.EqualFold(filepath.Base(filePath), ".claude.json") {
						rKind = registry.ChangeKindMCP
					}
					pl := m.evalClientReload(registry.ClientReloadRequest{
						AgentID:          ag.Spec.ID,
						AgentName:        ag.Spec.Name,
						Env:              ag.Env,
						ChangeKind:       rKind,
						ChangedAt:        time.Now(),
						WrittenPaths:     []string{filePath},
						ConfigRemovedEnv: rRemovedEnv,
					})
					m.updateUI(func() {
						m.RefreshAgentsAsync()
						m.PromptClientReload(pl)
					})
					return nil
				})
				return
			}
			if savedRec != nil {
				m.recordChange(*savedRec)
			}
			if idx >= 0 && idx < len(m.agents) && m.agents[idx].Key == ag.Key {
				m.agents[idx].Visual = nextVisual
				m.agents[idx].AuthInfo = nextAuth
				m.agents[idx].ConfigFingerprint = nextFP
				m.agents[idx].ConfigFileFingerprints = nextFileFPs
				rel := registry.EvaluateReload(m.agents[idx])
				if reloadPlan != nil {
					rel.Plan = reloadPlan
				}
				m.editorDrawer.LastReload = &rel
				m.toast(i18n.T("t_common_raw_saved_title"), filepath.Base(filePath)+" · "+rel.ActionLabel, "success")
			}
			m.editorDrawer.SonnetModel = nextVisual.SonnetModel
			m.editorDrawer.OpusModel = nextVisual.OpusModel
			m.editorDrawer.HaikuModel = nextVisual.HaikuModel
			m.editorDrawer.SubagentModel = nextVisual.SubagentModel
			m.editorDrawer.ReasoningModel = nextVisual.ReasoningModel
			m.syncAgentActiveProfilesLocked()
			m.loadEditorFileAt(m.editorDrawer.FileIndex)
			m.publishAgentsRefreshed()
			if closeAfter {
				m.CloseEditorDrawer()
			}
			if reloadPlan != nil {
				m.PromptClientReload(*reloadPlan)
			}
		})
	}()
}

func (m *Module) saveRemoteRawEditorConfig(closeAfter bool) {
	if m.editorDrawer.Saving || m.editorDrawer.EditBuf == nil {
		return
	}
	content := m.editorDrawer.EditBuf.String()
	format := m.editorDrawer.LoadedFormat
	if err := formats.Validate(format, content); err != nil {
		m.editorDrawer.ValidationErr = i18n.FormatError(err)
		return
	}
	rfPort, ok := host.UseService[sshcore.RemoteFilePort](m.host)
	if !ok || rfPort == nil {
		errMsg := i18n.T("t_ssh_toast_remote_save_failed")
		m.editorDrawer.ValidationErr = errMsg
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
				}
				m.toast(i18n.T("t_ssh_toast_remote_save_failed"), errText, "error")
				return
			}
			unchanged := sameEditor && buffer.Version() == version
			if sameEditor {
				m.editorDrawer.ValidationErr = ""
				m.editorDrawer.LoadedMtime = mtime
				m.editorDrawer.OriginalText = content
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
				if reloadPlan != nil {
					rel := registry.EvaluateReload(m.agents[idx])
					rel.Plan = reloadPlan
					m.editorDrawer.LastReload = &rel
				}
			}
			m.loadEditorFileAt(m.editorDrawer.FileIndex)
			m.publishAgentsRefreshed()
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

func (m *Module) renderEditorDrawer(c *ui.Context, p uikit.Palette) {
	topOffset := effectiveTopBarHeight(c.TitleBar()) + 8
	ui.Overlay(c, func() {
		ui.Box(c.Key("agent-editor-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(20).Children(func() {
			if !m.editorDrawer.Open {
				return
			}
			ag, _, hasAgent := m.findAgentByKey(m.editorDrawer.AgentKey)
			if !hasAgent && !m.editorDrawer.RemoteMode {
				m.CloseEditorDrawer()
				return
			}

			back := ui.Box(c.Key("agent-editor-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.CloseEditorDrawer()
			}

			winW, _ := c.Size()
			drawerW := min(float32(760), max(float32(500), winW*0.64))

			drawerTitle := i18n.Tf("t_agents_drawer_title", i18n.Args{"name": ag.Spec.Name})
			drawerSub := ag.Env.Label + " · " + m.editorDrawer.LoadedPath
			if m.editorDrawer.RemoteMode {
				drawerTitle = i18n.Tf("t_agents_drawer_remote_title", i18n.Args{"file": path.Base(m.editorDrawer.RemotePath)})
				drawerSub = "SSH · " + m.editorDrawer.RemoteHostName + ":" + m.editorDrawer.RemotePath
			}

			motion := uikit.DrawerMotion
			if m.isRTL() {
				motion = uikit.DrawerMotionRTL
			}

			panel := ui.Column(c.Key("agent-editor-panel")).Absolute().Top(topOffset).End(10).Bottom(10).Width(drawerW).
				Clip().ZIndex(2).
				Modal().Role(ui.RoleDialog).Label(i18n.Tf("t_agents_drawer_aria_label", i18n.Args{"title": drawerTitle})).
				Transition(motion)
			uikit.StyleFloatingPanel(panel, p, 14, true)

			panel.Children(func() {
				// 抽屉顶栏
				ui.Row(c).Selectable().Height(48).Shrink(0).Padding(0, 16).AlignItems(ui.Center).Gap(8).Children(func() {
					if m.editorDrawer.RemoteMode && !hasAgent {
						ui.Box(c).Size(28, 28).Radius(7).Background(p.AccentSoft).Center().Shrink(0).Children(func() {
							ui.Icon(c, uikit.IconSFTP).Size(15, 15).TextColor(p.Accent)
						})
					} else {
						uikit.RenderAgentIcon(c, p, ag.Spec.ID, 28)
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(0).Children(func() {
						ui.Text(c, drawerTitle).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						ui.Text(c, drawerSub).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					})
					if m.editorDrawer.RemoteMode {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_agents_drawer_sftp_badge"))
					}
					uikit.RenderCopyIconButton(c, p, "ed-copy-path", i18n.T("t_agents_copy_file_path"), m.editorDrawer.LoadedPath, m.copyTextToClipboard)
					if uikit.RenderPillButton(c, p, "ed-open-dir", uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false) {
						if m.editorDrawer.RemoteMode {
							if wsPort, ok := host.UseService[sshcore.WorkspacePort](m.host); ok && wsPort != nil {
								wsPort.OpenRemoteFileInSFTP(m.editorDrawer.RemoteHostID, m.editorDrawer.RemotePath)
							} else {
								m.openRemoteParentInSFTP(m.editorDrawer.LoadedPath)
							}
						} else if !m.openRemoteParentInSFTP(m.editorDrawer.LoadedPath) {
							_ = registry.OpenInExplorer(m.editorDrawer.LoadedPath)
						}
					}
					if uikit.RenderIconButton(c, p, "ed-close", uikit.IconClose, i18n.T("t_agents_drawer_close_tip"), false) {
						m.CloseEditorDrawer()
					}
				})
				ui.Box(c).Height(1).FillWidth().Background(p.Divider)

				// 多配置文件切换条 + 功能子页签
				ui.Row(c).Padding(8, 16).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if m.editorDrawer.RemoteMode {
						if m.editorDrawer.SubTab != 1 && m.editorDrawer.SubTab != 2 {
							m.editorDrawer.SubTab = 1
						}
						remTab := m.editorDrawer.SubTab - 1
						ui.Segmented(c.Key("ed-subtab-remote"), &remTab,
							i18n.T("t_agents_tab_raw"),
							i18n.T("t_agents_tab_diff"),
						)
						m.editorDrawer.SubTab = remTab + 1
					} else {
						ui.Segmented(c.Key("ed-subtab"), &m.editorDrawer.SubTab,
							i18n.T("t_agents_tab_visual"),
							i18n.T("t_agents_tab_raw"),
							i18n.T("t_agents_tab_diff"),
							i18n.Tf("t_agents_tab_snapshots", i18n.Args{"count": len(m.editorDrawer.Snapshots)}),
						)
					}
					ui.Spacer(c)
					if len(ag.Files) > 0 {
						for i, f := range ag.Files {
							label := filepath.Base(f.AbsPath)
							if label == "" || label == "." {
								label = agentsSpecFileLabel(ag.Spec.ID, f.Spec)
							}
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("ed-file-%d", i), label, m.editorDrawer.FileIndex == i) {
								if m.editorDrawer.RemoteMode {
									if rh, rp, isRem := parseRemoteURI(f.AbsPath); isRem {
										if err := m.OpenRemoteFileInEditor(rh, ag.Env.Label, rp, m.editorDrawer.SubTab); err == nil {
											m.editorDrawer.AgentKey = ag.Key
											m.editorDrawer.FileIndex = i
										}
									}
								} else {
									m.loadEditorFileAt(i)
								}
							}
						}
					}
				})
				ui.Box(c).Height(1).FillWidth().Background(p.Divider)

				if m.editorDrawer.ExternalModified {
					ui.Row(c).Selectable().Padding(7, 16).Gap(8).Background(p.WarningSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
						ui.Text(c, i18n.T("t_agents_drawer_external_modified")).FontSize(p.FS(12)).TextColor(p.Warning).Grow(1)
						if uikit.RenderPillButton(c, p, "ed-reload-disk", uikit.IconRefresh, i18n.T("t_agents_action_reload_disk"), false) {
							m.loadEditorFileAt(m.editorDrawer.FileIndex)
						}
					})
				}

				if m.editorDrawer.ValidationErr != "" {
					ui.Row(c).Selectable().Padding(7, 16).Gap(8).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
						ui.Text(c, m.editorDrawer.ValidationErr).FontSize(p.FS(12)).TextColor(p.Danger).Grow(1)
					})
				}

				switch m.editorDrawer.SubTab {
				case 0:
					m.renderEditorVisualTab(c, p, ag)
				case 1:
					m.renderEditorRawTab(c, p)
				case 2:
					m.renderEditorDiffTab(c, p)
				case 3:
					m.renderEditorSnapshotsTab(c, p, ag)
				}

				ui.Box(c).Height(1).FillWidth().Background(p.Divider)
				m.renderEditorFooter(c, p, ag)
			})
		})
	})
}

func (m *Module) renderEditorVisualTab(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	presets := registry.PresetsForProtocol(ag.Spec.Protocol)
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Padding(14, 16).Gap(13).Children(func() {
			m.renderEditorAuthDiagnosticCard(c, p, ag)

			if ag.OAuth != nil {
				oa := ag.OAuth
				savedList := m.savedAccountsForAgent(ag.Spec.ID, ag.Env.ID)
				ui.Column(c).Gap(7).Padding(10, 12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
						ui.Icon(c, uikit.IconUser).Size(14, 14).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_agents_oauth_panel_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
						if oa.Plan != "" {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, oa.Plan)
						}
						if !oa.Active {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_agents_oauth_inactive"))
						} else if oa.Expired && oa.HasRefreshToken {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_agents_oauth_token_auto_refresh"))
						} else if oa.Expired {
							uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_agents_oauth_token_expired"))
						} else {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_agents_oauth_signed_in"))
						}
						ui.Spacer(c)
						if oa.Active && oa.CanSwitch {
							if uikit.RenderPillButton(c, p, "ed-oa-cap", uikit.IconPlus, i18n.T("t_agents_oauth_save_account"), false) {
								m.captureAgentAccountAsync(ag, "")
							}
						}
						if uikit.RenderPillButton(c, p, "ed-oa-mgr", uikit.IconSwitch, i18n.Tf("t_agents_oauth_manage_accounts", i18n.Args{"count": len(savedList)}), false) {
							m.CloseEditorDrawer()
							if m.host != nil {
								m.host.Navigate(host.ModuleAccounts, ag.Spec.ID)
							}
						}
					})
					ui.Column(c).Gap(3).Padding(7, 9).Radius(7).Background(p.SurfaceSub).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, i18n.T("t_agents_oauth_current_account")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, m.formatAccountDisplay(oa.Account)).FontSize(p.FS(12)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
							uikit.RenderCopyIconButton(c, p, "ed-oa-acc", i18n.T("t_agents_copy_oauth_account"), oa.Account, m.copyTextToClipboard)
						})
						metaLine := oa.Provider
						if oa.DisplayName != "" {
							metaLine += " · " + m.formatAccountDisplay(oa.DisplayName)
						}
						if !oa.ExpiresAt.IsZero() {
							metaLine += " · " + i18n.Tf("t_agents_oauth_expires_at", i18n.Args{"time": m.formatDateTimeWithTZ(oa.ExpiresAt)})
						}
						ui.Text(c, metaLine).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
						if oa.SourcePath != "" {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, i18n.T("t_agents_oauth_cred_file")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
								ui.Text(c, oa.SourcePath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).Grow(1).SingleLine()
								uikit.RenderCopyIconButton(c, p, "ed-oa-path", i18n.T("t_agents_copy_cred_path"), oa.SourcePath, m.copyTextToClipboard)
							})
						}
					})
					if len(savedList) > 0 {
						ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.T("t_agents_oauth_quick_switch")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
							for _, acc := range savedList {
								accCopy := acc
								active := m.isSavedAccountCurrentlyActive(accCopy)
								lbl := m.formatAccountDisplay(accCopy.Account)
								if accCopy.Note != "" {
									lbl = accCopy.Note + " (" + uikit.TruncateText(lbl, 16) + ")"
								}
								if uikit.RenderToggleChip(c, p, "ed-sw-"+accCopy.ID, lbl, active) && !active {
									m.confirmSwitchAccount(accCopy)
								}
							}
						})
					}
				})
			}

			m.renderEditorProfilesPanel(c, p, ag)
			m.renderEditorConfigFilesPreviewCard(c, p, ag)

			if len(presets) > 0 {
				ui.Column(c).Gap(6).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_presets_title"), i18n.T("t_agents_presets_hint"))
					ui.Row(c).Gap(6).Wrap().Children(func() {
						limit := min(len(presets), 10)
						for _, pre := range presets[:limit] {
							active := pre.BaseURLs[ag.Spec.Protocol] != "" && strings.EqualFold(strings.TrimRight(m.editorDrawer.BaseURL, "/"), strings.TrimRight(pre.BaseURLs[ag.Spec.Protocol], "/"))
							if uikit.RenderToggleChip(c, p, "pre-"+pre.ID, agentsPresetLabel(pre), active) {
								if u := pre.BaseURLs[ag.Spec.Protocol]; u != "" {
									m.editorDrawer.BaseURL = u
								}
								if dm := pre.DefaultModels[ag.Spec.Protocol]; dm != "" {
									m.editorDrawer.Model = dm
								}
								if fm := pre.FastModels[ag.Spec.Protocol]; fm != "" {
									m.editorDrawer.FastModel = fm
								}
								if pre.WireAPI != "" {
									m.editorDrawer.WireAPI = pre.WireAPI
								}
								if pre.ID == "agentdeck_gateway" {
									m.editorDrawer.BaseURL = m.gatewayProxyURLForAgent(ag)
									m.editorDrawer.APIKey = m.gatewayClientKey()
								}
							}
						}
					})
				})
			}

			ui.Column(c).Gap(6).Padding(10, 12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_agents_gateway_title"), i18n.T("t_agents_gateway_hint"))
				curMode := string(m.gatewayModeForAgent(ag))
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					for _, gm := range []struct {
						id    appcfg.RouteMode
						label string
					}{
						{appcfg.RouteDirect, i18n.T("t_agents_gateway_direct")},
						{appcfg.RouteRouting, i18n.T("t_agents_gateway_routing")},
						{appcfg.RouteAggregation, i18n.T("t_agents_gateway_aggregation")},
					} {
						if uikit.RenderToggleChip(c, p, "gwmode-"+string(gm.id), gm.label, curMode == string(gm.id)) {
							m.applyAgentGatewayMode(ag, gm.id)
						}
					}
				})
			})

			ui.Column(c).Gap(5).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_agents_form_base_url"), i18n.T("t_agents_form_base_url_hint"))
				ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(c, p, "ed-baseurl", &m.editorDrawer.BaseURL, i18n.T("t_agents_form_base_url_placeholder"), i18n.T("t_agents_form_base_url_aria"), false)
				})
			})

			ui.Column(c).Gap(5).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_agents_form_api_key")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
					eyeLabel := i18n.T("t_agents_form_show_key")
					if m.editorDrawer.ShowAPIKey {
						eyeLabel = i18n.T("t_agents_form_hide_key")
					}
					if uikit.RenderToggleChip(c, p, "toggle-key", eyeLabel, m.editorDrawer.ShowAPIKey) {
						m.editorDrawer.ShowAPIKey = !m.editorDrawer.ShowAPIKey
					}
				})
				ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
					beforeAuthValue := m.editorDrawer.APIKey
					uikit.RenderStyledInput(c, p, "ed-apikey", &m.editorDrawer.APIKey, i18n.T("t_agents_form_api_key_placeholder"), i18n.T("t_agents_form_api_key_aria"), !m.editorDrawer.ShowAPIKey)
					if m.editorDrawer.APIKey != beforeAuthValue {
						m.editorDrawer.AuthEdited = true
						if ag.Spec.ID == "codex" && m.editorDrawer.APIKey != "" {
							m.editorDrawer.AuthMode = "api_key"
						}
					}
				})
			})

			m.renderEndpointToolbar(c, p, &m.editorTools, endpointToolTarget{
				Scope:      "editor",
				ContextKey: ag.Key,
				Protocol:   ag.Spec.Protocol,
				BaseURL:    &m.editorDrawer.BaseURL,
				APIKey:     &m.editorDrawer.APIKey,
				Model:      &m.editorDrawer.Model,
				FastModel:  &m.editorDrawer.FastModel,
				WireAPI:    &m.editorDrawer.WireAPI,
			})

			ui.Row(c).Gap(10).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_form_model"), "")
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-model", &m.editorDrawer.Model, "claude-sonnet-4-5 / gpt-5.4", i18n.T("t_agents_form_model_aria"), false)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_form_fast_model"), i18n.T("t_agents_form_optional"))
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-fastmodel", &m.editorDrawer.FastModel, "claude-haiku-4-5 / o4-mini", i18n.T("t_agents_form_fast_model_aria"), false)
					})
				})
			})

			m.renderEditorModelMappingCard(c, p, ag)

			ui.Row(c).Gap(10).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_form_wire_api"), i18n.T("t_agents_form_wire_api_hint"))
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-wire", &m.editorDrawer.WireAPI, "responses", i18n.T("t_agents_form_wire_api_aria"), false)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_form_auth_mode"), i18n.T("t_agents_form_auth_mode_hint"))
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						beforeAuthValue := m.editorDrawer.AuthMode
						uikit.RenderStyledInput(c, p, "ed-auth", &m.editorDrawer.AuthMode, "api-key", i18n.T("t_agents_form_auth_mode_aria"), false)
						if m.editorDrawer.AuthMode != beforeAuthValue {
							m.editorDrawer.AuthEdited = true
							if ag.Spec.ID == "codex" {
								switch strings.ToLower(strings.TrimSpace(m.editorDrawer.AuthMode)) {
								case "chatgpt", "oauth", "none", "no_auth":
									m.editorDrawer.APIKey = ""
								}
							}
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderEditorConfigFilesPreviewCard(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	if len(ag.Files) == 0 {
		return
	}
	const maxPreviewLines = 12

	ui.Column(c).Gap(8).Padding(10, 12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconFile).Size(14, 14).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_agents_files_preview_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
			if m.editorDrawer.LoadedFormat != "" {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, m.editorDrawer.LoadedFormat.DisplayName())
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "ed-fp-raw", uikit.IconCode, i18n.T("t_agents_files_preview_edit_raw"), true) {
				m.editorDrawer.SubTab = 1
			}
		})

		ui.Text(c, i18n.T("t_agents_files_preview_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for i, f := range ag.Files {
				idx := i
				name := filepath.Base(f.AbsPath)
				if name == "" || name == "." {
					name = agentsSpecFileLabel(ag.Spec.ID, f.Spec)
				}
				exists := f.Exists
				if m.isDemo() {
					_, exists = m.demoFiles[f.AbsPath]
				}
				active := m.editorDrawer.FileIndex == idx
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("ed-fp-tab-%d", idx))).Height(24).Padding(0, 9).Radius(99).
					AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(name).Shrink(0)
				if active {
					btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
				} else if btn.Hovered() {
					btn.Background(p.CardHover).Border(1, p.BorderStrong)
				} else {
					btn.Background(p.SurfaceSub).Border(1, p.Border)
				}
				dotCol := p.TextMuted
				if exists {
					dotCol = p.Success
				}
				fg := p.TextSecondary
				fw := 500
				if active {
					fg = p.Accent
					fw = 600
				}
				btn.Children(func() {
					ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
					ui.Text(c, name).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.FW(fw)).Direction(ui.LeftToRight).TextColor(fg).SingleLine()
				})
				if btn.Clicked() {
					m.loadEditorFileAt(idx)
				}
			}
		})

		if m.editorDrawer.LoadedPath != "" {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, m.editorDrawer.LoadedPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
				uikit.RenderCopyIconButton(c, p, "ed-fp-cp", i18n.T("t_agents_copy_file_path"), m.editorDrawer.LoadedPath, m.copyTextToClipboard)
			})
		}

		raw := strings.ReplaceAll(m.editorDrawer.OriginalText, "\r\n", "\n")
		if strings.TrimSpace(raw) == "" {
			ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SurfaceSub).Children(func() {
				ui.Text(c, i18n.T("t_agents_files_preview_missing")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			})
		} else {
			totalLines := strings.Count(raw, "\n") + 1
			parts := strings.SplitN(raw, "\n", maxPreviewLines+1)
			shownLines := parts
			truncated := false
			if len(parts) > maxPreviewLines {
				shownLines = parts[:maxPreviewLines]
				truncated = true
			}
			previewText := strings.Join(shownLines, "\n")
			ui.Column(c).FillWidth().Gap(4).Padding(8, 10).Radius(7).Background(p.CodeBg).Border(1, p.Border).Children(func() {
				ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
					ui.Text(c, previewText).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary)
				})
				if truncated {
					ui.Text(c, i18n.Tf("t_agents_files_preview_truncated", i18n.Args{
						"total": totalLines,
						"shown": maxPreviewLines,
					})).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
				}
			})
		}
	})
}

func (m *Module) renderEditorModelMappingCard(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	isClaude := strings.EqualFold(ag.Spec.ID, "claude")
	gwRules := m.agentGatewayModelMap(ag)
	ruleKeys := make([]string, 0, len(gwRules))
	for k := range gwRules {
		ruleKeys = append(ruleKeys, k)
	}
	sort.Strings(ruleKeys)

	ui.Column(c).Gap(9).Padding(10, 12).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconSwitch).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_agents_model_map_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
			if len(ruleKeys) > 0 {
				uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, fmt.Sprintf("%d", len(ruleKeys)))
			}
			ui.Spacer(c)
			if isClaude {
				if uikit.RenderPillButton(c, p, "ed-mm-fill", uikit.IconSparkle, i18n.T("t_agents_model_map_fill_all"), false) {
					base := strings.TrimSpace(m.editorDrawer.Model)
					if base != "" {
						m.editorDrawer.SonnetModel = base
						m.editorDrawer.OpusModel = base
						m.editorDrawer.HaikuModel = base
						m.editorDrawer.SubagentModel = base
						m.editorDrawer.ReasoningModel = base
					}
				}
				if uikit.RenderPillButton(c, p, "ed-mm-clear", uikit.IconTrash, i18n.T("t_agents_model_map_clear"), false) {
					m.editorDrawer.SonnetModel = ""
					m.editorDrawer.OpusModel = ""
					m.editorDrawer.HaikuModel = ""
					m.editorDrawer.SubagentModel = ""
					m.editorDrawer.ReasoningModel = ""
				}
			}
		})

		if isClaude {
			ui.Text(c, i18n.T("t_agents_model_map_claude_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_model_map_sonnet"), "ANTHROPIC_DEFAULT_SONNET_MODEL")
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-mm-sonnet", &m.editorDrawer.SonnetModel, "claude-sonnet-4-5", i18n.T("t_agents_model_map_sonnet"), false)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_model_map_opus"), "ANTHROPIC_DEFAULT_OPUS_MODEL")
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-mm-opus", &m.editorDrawer.OpusModel, "claude-opus-4-6", i18n.T("t_agents_model_map_opus"), false)
					})
				})
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_model_map_haiku"), "ANTHROPIC_DEFAULT_HAIKU_MODEL")
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-mm-haiku", &m.editorDrawer.HaikuModel, "claude-haiku-4-5", i18n.T("t_agents_model_map_haiku"), false)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_agents_model_map_subagent"), "CLAUDE_CODE_SUBAGENT_MODEL")
					ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderStyledInput(c, p, "ed-mm-subagent", &m.editorDrawer.SubagentModel, "claude-sonnet-4-5", i18n.T("t_agents_model_map_subagent"), false)
					})
				})
			})
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_agents_model_map_reasoning"), "ANTHROPIC_REASONING_MODEL")
				ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(c, p, "ed-mm-reason", &m.editorDrawer.ReasoningModel, "claude-opus-4-6", i18n.T("t_agents_model_map_reasoning"), false)
				})
			})
			ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		}

		ui.Text(c, i18n.T("t_agents_model_map_gateway_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		if len(ruleKeys) == 0 {
			ui.Box(c).FillWidth().Padding(7, 9).Radius(7).Background(p.SurfaceSub).Children(func() {
				ui.Text(c, i18n.T("t_agents_model_map_empty")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			})
		} else {
			ui.Column(c).Gap(5).Children(func() {
				for _, from := range ruleKeys {
					fromKey := from
					toVal := gwRules[fromKey]
					ui.Row(c.Key("ed-gwmm-"+fromKey)).FillWidth().Padding(6, 9).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Text(c, fromKey).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
						ui.Text(c, "->").FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.Accent).Shrink(0)
						ui.Text(c, toVal).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).Direction(ui.LeftToRight).TextColor(p.Cyan).Grow(1).SingleLine()
						if uikit.RenderPillButton(c, p, "ed-gwmm-del-"+fromKey, uikit.IconTrash, i18n.T("t_profiles_action_delete"), false) {
							m.deleteAgentGatewayModelMapRule(ag, fromKey)
						}
					})
				}
			})
		}

		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "ed-gwmm-from", &m.editorDrawer.ModelMapFromDraft, i18n.T("t_agents_model_map_from_ph"), i18n.T("t_agents_model_map_from_ph"), false)
			})
			ui.Text(c, "->").FontSize(p.FS(11.5)).Font(p.Mono()).TextColor(p.TextMuted).Shrink(0)
			ui.Box(c).Grow(1).MinWidth(0).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "ed-gwmm-to", &m.editorDrawer.ModelMapToDraft, i18n.T("t_agents_model_map_to_ph"), i18n.T("t_agents_model_map_to_ph"), false)
			})
			if uikit.RenderPillButton(c, p, "ed-gwmm-add", uikit.IconPlus, i18n.T("t_agents_model_map_add"), true) {
				m.addAgentGatewayModelMapRule(ag, m.editorDrawer.ModelMapFromDraft, m.editorDrawer.ModelMapToDraft)
			}
		})
	})
}

func (m *Module) renderEditorRawTab(c *ui.Context, p uikit.Palette) {
	st := m.editorDrawer.CodeEditor
	if st == nil {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, i18n.T("t_agents_raw_no_file")).TextColor(p.TextMuted)
		})
		return
	}
	st.SoftWrap = m.editorDrawer.SoftWrap
	st.Font = ui.Font{Family: p.Mono(), Size: p.FS(13), Weight: p.MonoWeight()}
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).Padding(6, 14).Gap(8).AlignItems(ui.Center).Background(p.SurfaceSub).Children(func() {
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, m.editorDrawer.LoadedFormat.DisplayName())
			if st.Buffer.Modified() {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_agents_raw_modified"))
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "ed-pretty", uikit.IconSparkle, i18n.T("t_agents_raw_format"), false) {
				if formatted, err := formats.PrettyFormat(m.editorDrawer.LoadedFormat, st.Buffer.String()); err != nil {
					m.editorDrawer.ValidationErr = i18n.FormatError(err)
				} else {
					st.Buffer.Set(formatted)
					m.editorDrawer.ValidationErr = ""
				}
			}
			if uikit.RenderToggleChip(c, p, "ed-wrap", i18n.T("t_agents_raw_soft_wrap"), m.editorDrawer.SoftWrap) {
				m.editorDrawer.SoftWrap = !m.editorDrawer.SoftWrap
			}
		})
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Direction(ui.LeftToRight).Children(func() {
			editor.View(c, st).Grow(1).FillWidth()
		})
		pos := st.CursorPos()
		ui.Row(c).Padding(4, 14).Gap(12).Background(p.StatusBar).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.Tf("t_agents_raw_cursor_pos", i18n.Args{"line": pos.Line + 1, "col": pos.Col + 1})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
			if m.editorDrawer.DiffViewer != nil {
				add, del := m.editorDrawer.DiffViewer.Stats()
				ui.Textf(c, "+%d -%d", add, del).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight)
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tn("t_agents_raw_line_count", st.Buffer.LineCount(), nil)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
		})
	})
}

func (m *Module) renderEditorDiffTab(c *ui.Context, p uikit.Palette) {
	d := m.editorDrawer.DiffViewer
	if d == nil {
		return
	}
	d.Wrap = m.editorDrawer.SoftWrap
	if len(d.Hunks()) == 0 && !d.Comparing() {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, uikit.IconDiff).Size(24, 24).TextColor(p.TextMuted)
			ui.Text(c, i18n.T("t_agents_diff_no_changes")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
		})
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Direction(ui.LeftToRight).Children(func() {
		editor.DiffView(c, d).Grow(1).FillWidth()
	})
}

func (m *Module) renderEditorSnapshotsTab(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	snaps := m.editorDrawer.Snapshots
	if len(snaps) == 0 {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, uikit.IconHistory).Size(24, 24).TextColor(p.TextMuted)
			ui.Text(c, i18n.T("t_agents_snapshots_empty_title")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_agents_snapshots_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		})
		return
	}
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Padding(12, 16).Gap(8).Children(func() {
			for i, snap := range snaps {
				snapCopy := snap
				if snapCopy.IsBaseline {
					ui.Row(c.Key("snap-baseline")).FillWidth().Padding(11, 13).Gap(10).Radius(10).
						AlignItems(ui.Center).Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.38)).Children(func() {
						ui.Icon(c, uikit.IconSparkle).Size(16, 16).TextColor(p.Success).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_agents_snapshots_baseline_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
								uikit.RenderTinyTag(c, p, p.Card, p.Success, i18n.T("t_agents_snapshots_baseline_tag"))
							})
							ui.Text(c, i18n.Tf("t_agents_snapshots_saved_at", i18n.Args{
								"time": m.formatDateTimeWithTZ(snapCopy.CreatedAt),
								"size": uikit.FormatBytes(snapCopy.Size),
							})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()
						})
						if uikit.RenderPrimaryAction(c, p, "restore-baseline", uikit.IconHistory, i18n.T("t_agents_snapshots_restore_baseline")) {
							m.confirm(host.ConfirmSpec{
								Title:        i18n.T("t_agents_snapshots_confirm_baseline_title"),
								Message:      i18n.Tf("t_agents_snapshots_confirm_baseline_msg", i18n.Args{"file": filepath.Base(m.editorDrawer.LoadedPath)}),
								ConfirmLabel: i18n.T("t_agents_snapshots_confirm_baseline_ok"),
								OnConfirm: func() {
									m.restoreBaselineAsync(ag.Spec.ID, ag.Spec.Name, ag.Env.ID, ag.Env.Label, m.editorDrawer.LoadedPath)
								},
							})
						}
					})
					continue
				}

				ui.Row(c.Key(fmt.Sprintf("snap-%d", i))).FillWidth().Padding(10, 12).Gap(10).Radius(9).
					AlignItems(ui.Center).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Icon(c, uikit.IconHistory).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, m.formatDateTimeWithTZ(snapCopy.CreatedAt)).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Text).SingleLine()
						ui.Text(c, snapCopy.FileName+" · "+uikit.FormatBytes(snapCopy.Size)).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					})
					if uikit.RenderPillButton(c, p, fmt.Sprintf("restore-%d", i), uikit.IconRefresh, i18n.T("t_agents_snapshots_rollback"), false) {
						m.confirm(host.ConfirmSpec{
							Title: i18n.T("t_agents_snapshots_confirm_rollback_title"),
							Message: i18n.Tf("t_agents_snapshots_confirm_rollback_msg", i18n.Args{
								"file": filepath.Base(m.editorDrawer.LoadedPath),
								"time": m.formatDateTimeWithTZ(snapCopy.CreatedAt),
							}),
							ConfirmLabel: i18n.T("t_agents_snapshots_confirm_rollback_ok"),
							OnConfirm: func() {
								m.restoreEditorSnapshot(ag, snapCopy)
							},
						})
					}
				})
			}
		})
	})
}

func (m *Module) renderEditorFooter(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	ui.Column(c).Selectable().Padding(10, 16).Gap(8).Shrink(0).Background(p.Card).Children(func() {
		if rel := m.editorDrawer.LastReload; rel != nil {
			actionLbl, relMsg := agentsReloadFeedback(rel, ag)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, actionLbl)
				ui.Text(c, relMsg).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1).SingleLine()
				if rel.Plan != nil && rel.Plan.RequiredBlockingCount() > 0 {
					planCopy := cloneClientReloadPlan(*rel.Plan)
					if uikit.RenderDangerAction(c, p, "rel-manage-clients", uikit.IconAlert, i18n.Tf("t_client_reload_drawer_btn_manage", i18n.Args{"count": planCopy.RequiredBlockingCount()})) {
						m.OpenClientReloadModal(planCopy)
					}
				}
				if rel.Kind == registry.ReloadCLIRestart && rel.Command != "" {
					if uikit.RenderPillButton(c, p, "rel-term", uikit.IconTerminal, i18n.T("t_agents_reload_run_embedded"), false) {
						if m.host != nil && m.host.Terminal() != nil {
							if err := m.host.Terminal().Open(host.TerminalLaunchRequest{Title: ag.Spec.Name, Command: rel.Command, Env: ag.Env, AgentID: ag.Spec.ID}); err != nil {
								m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
							}
						}
					}
					if uikit.RenderPillButton(c, p, "rel-term-wt", uikit.IconExternalLink, i18n.T("t_agents_action_external_wt_short"), false) {
						if m.host != nil && m.host.Terminal() != nil {
							if err := m.host.Terminal().Open(host.TerminalLaunchRequest{Title: ag.Spec.Name, Command: rel.Command, Env: ag.Env, AgentID: ag.Spec.ID, ForceExternal: true}); err != nil {
								m.toast(i18n.T("t_agents_toast_wt_launch_failed"), i18n.FormatError(err), "error")
							}
						}
					}
				} else if rel.Kind == registry.ReloadAppRestart && rel.NeedsConfirm {
					if uikit.RenderDangerAction(c, p, "rel-restart", uikit.IconRefresh, i18n.T("t_agents_reload_graceful_restart")) {
						m.confirm(host.ConfirmSpec{
							Title:        i18n.Tf("t_agents_reload_confirm_restart_title", i18n.Args{"name": ag.Spec.Name}),
							Message:      i18n.T("t_agents_reload_confirm_restart_msg"),
							ConfirmLabel: i18n.T("t_agents_reload_confirm_restart_ok"),
							Danger:       true,
							OnConfirm: func() {
								if m.isDemo() {
									m.toast(i18n.T("t_agents_toast_demo_mode"), i18n.Tf("t_agents_toast_demo_restarted", i18n.Args{"name": ag.Spec.Name}), "success")
									return
								}
								if err := registry.GracefulRestartAgent(ag.Spec); err != nil {
									m.toast(i18n.T("t_agents_toast_restart_failed"), i18n.FormatError(err), "error")
								} else {
									m.toast(i18n.T("t_agents_toast_restart_sent"), ag.Spec.Name, "success")
								}
							},
						})
					}
				}
			})
		}

		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			hasBaseline := false
			for _, s := range m.editorDrawer.Snapshots {
				if s.IsBaseline {
					hasBaseline = true
					break
				}
			}
			if hasBaseline {
				if uikit.RenderPillButton(c, p, "ed-restore-base", uikit.IconHistory, i18n.T("t_agents_snapshots_restore_baseline"), false) {
					m.confirm(host.ConfirmSpec{
						Title:        i18n.T("t_agents_snapshots_confirm_baseline_title"),
						Message:      i18n.Tf("t_agents_snapshots_confirm_baseline_msg_short", i18n.Args{"file": filepath.Base(m.editorDrawer.LoadedPath)}),
						ConfirmLabel: i18n.T("t_agents_snapshots_confirm_baseline_ok"),
						OnConfirm: func() {
							m.restoreBaselineAsync(ag.Spec.ID, ag.Spec.Name, ag.Env.ID, ag.Env.Label, m.editorDrawer.LoadedPath)
						},
					})
				}
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "ed-cancel", nil, i18n.T("t_agents_action_close"), false) {
				m.CloseEditorDrawer()
			}
			if m.editorDrawer.SubTab == 0 || m.editorDrawer.SubTab == 1 {
				saveLabel := i18n.T("t_agents_action_save")
				if m.editorDrawer.RemoteMode {
					if m.editorDrawer.Saving {
						saveLabel = i18n.T("t_agents_action_sftp_uploading")
					} else {
						saveLabel = i18n.T("t_agents_action_sftp_upload")
					}
				}
				if uikit.RenderPillButton(c, p, "ed-save", uikit.IconCheck, saveLabel, false) && !m.editorDrawer.Saving {
					if m.editorDrawer.SubTab == 0 && !m.editorDrawer.RemoteMode {
						m.saveVisualConfig(false)
					} else {
						m.saveRawEditorConfig(false)
					}
				}
				if uikit.RenderPrimaryAction(c, p, "ed-save-close", uikit.IconCheck, i18n.T("t_agents_action_save_close")) && !m.editorDrawer.Saving {
					if m.editorDrawer.SubTab == 0 && !m.editorDrawer.RemoteMode {
						m.saveVisualConfig(true)
					} else {
						m.saveRawEditorConfig(true)
					}
				}
			}
		})
	})
}
