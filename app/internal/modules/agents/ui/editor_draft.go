package ui

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type editorFileDraft struct {
	file        registry.ConfigDraftFile
	original    *editor.Buffer
	buffer      *editor.Buffer
	code        *editor.State
	diff        *editor.DiffState
	snapshots   []appcfg.SnapshotMeta
	paramErrs   map[string]string
	paramValues map[string]string
}

func prepareEditorDraftFiles(draft *registry.ConfigDraft, snapDir, agentID string) map[string]*editorFileDraft {
	files := map[string]*editorFileDraft{}
	for _, f := range draft.Files() {
		orig, edit := editor.NewBuffer(f.Original), editor.NewBuffer(f.Content)
		lang := editor.LanguageForText(filepath.Base(f.File.AbsPath), f.Content)
		orig.SetLanguage(lang)
		edit.SetLanguage(lang)
		snaps, _ := appcfg.ListSnapshots(snapDir, agentID, f.File.AbsPath)
		files[f.File.AbsPath] = &editorFileDraft{
			file: f, original: orig, buffer: edit, snapshots: snaps,
			code: &editor.State{Buffer: edit, DiffBase: orig, SoftWrap: true},
			diff: &editor.DiffState{Old: orig, New: edit, Layout: editor.DiffUnified, Editable: true, Wrap: true},
		}
	}
	return files
}

func (d *editorDrawerState) setDraftVisual(v registry.VisualConfig) {
	d.BaseURL, d.APIKey, d.Model, d.FastModel = v.BaseURL, v.APIKey, v.Model, v.FastModel
	d.WireAPI, d.AuthMode = v.WireAPI, v.AuthMode
	d.SonnetModel, d.OpusModel, d.HaikuModel = v.SonnetModel, v.OpusModel, v.HaikuModel
	d.SubagentModel, d.ReasoningModel = v.SubagentModel, v.ReasoningModel
	d.AuthEdited = false
	d.InitialVisual = d.currentVisualConfig()
}

func (m *Module) showEditorDraftFile(path string, fileIdx int) bool {
	d := &m.editorDrawer
	f := d.DraftFiles[path]
	if f == nil {
		return false
	}
	d.LoadedPath, d.FileIndex = path, fileIdx
	d.LoadedFormat, d.LoadedMtime = f.file.File.Format, f.file.ModTime
	d.OriginalText = f.file.Original
	d.OriginalBuf, d.EditBuf = f.original, f.buffer
	d.CodeEditor, d.DiffViewer = f.code, f.diff
	d.Snapshots, d.ParamValidationErrs = f.snapshots, f.paramErrs
	d.ParamDraftValues = f.paramValues
	d.ParamsDirty = f.buffer.String() != f.file.Original
	d.ParamsSyncedVer = f.buffer.Version()
	d.DraftBufferVersion = f.buffer.Version()
	d.paramsCacheHasBuf, d.tocCacheHasBuf = false, false
	d.ParamsStructRev++
	d.ActiveTOCID, d.ActiveTOCLine = "", 0
	d.ValidationErr = d.firstParamValidationError()
	m.syncEditorWatchSnapshot()
	return true
}

func (m *Module) switchEditorFileAt(fileIdx int) {
	d := &m.editorDrawer
	if d.Draft == nil || d.RemoteMode {
		m.loadEditorFileAt(fileIdx)
		return
	}
	if d.Saving || d.Loading {
		return
	}
	m.syncEditorBasicDraft()
	m.syncEditorRawDraft()
	if f := d.DraftFiles[d.LoadedPath]; f != nil {
		f.paramErrs = d.ParamValidationErrs
		f.paramValues = d.ParamDraftValues
	}
	ag, _, ok := m.findAgentByKey(d.AgentKey)
	if ok && fileIdx >= 0 && fileIdx < len(ag.Files) {
		m.showEditorDraftFile(ag.Files[fileIdx].AbsPath, fileIdx)
	}
	m.bumpEditor()
}

// Text controls only publish user changes. Programmatic signal synchronization
// must not mark authentication edited or replay an older visual value.
func (m *Module) bindEditorBasicField(ptr *string, onChange func(string)) *ui.Signal[string] {
	sig := ui.NewSignal(*ptr)
	ui.Watch(sig.Get, func(v, _ string) {
		if *ptr == v {
			return
		}
		*ptr = v
		if onChange != nil {
			onChange(v)
		}
		m.bumpEditor()
	})
	return sig
}

func (m *Module) syncEditorBasicDraft() bool {
	d := &m.editorDrawer
	if d.Draft == nil || d.DraftSyncing || d.Loading || d.Saving || !d.hasVisualBasicChanges() {
		return true
	}
	d.DraftSyncing = true
	defer func() { d.DraftSyncing = false }()
	visual := d.currentVisualConfig()
	if err := d.Draft.ApplyVisual(visual); err != nil {
		d.ValidationErr = i18n.FormatError(err)
		return false
	}
	v, err := d.Draft.Visual()
	if err != nil {
		d.ValidationErr = i18n.FormatError(err)
		return false
	}
	d.setDraftVisual(v)
	for _, f := range d.Draft.Files() {
		if cached := d.DraftFiles[f.File.AbsPath]; cached != nil && cached.buffer.String() != f.Content {
			cached.buffer.Set(f.Content)
		}
	}
	if d.EditBuf != nil {
		d.DraftBufferVersion = d.EditBuf.Version()
		d.ParamsSyncedVer = d.EditBuf.Version()
		d.ParamsDirty = d.EditBuf.String() != d.OriginalText
		d.ParamsStructRev++
	}
	d.ValidationErr = d.firstParamValidationError()
	return true
}

func (m *Module) syncEditorRawDraft() bool {
	d := &m.editorDrawer
	if d.Draft == nil || d.EditBuf == nil || d.DraftSyncing || d.Loading || d.Saving {
		return true
	}
	if d.DraftBufferVersion == d.EditBuf.Version() {
		return true
	}
	d.DraftSyncing = true
	defer func() { d.DraftSyncing = false }()
	content := d.EditBuf.String()
	if err := d.Draft.SetText(d.LoadedPath, content); err != nil {
		d.ValidationErr = i18n.FormatError(err)
		return false
	}
	d.DraftBufferVersion = d.EditBuf.Version()
	d.ParamsDirty = content != d.OriginalText
	if err := formats.Validate(d.LoadedFormat, content); err != nil {
		d.ValidationErr = i18n.FormatError(err)
		return false
	}
	if v, err := d.Draft.Visual(); err == nil {
		d.setDraftVisual(v)
	} else {
		d.ValidationErr = i18n.FormatError(err)
		return false
	}
	d.ValidationErr = d.firstParamValidationError()
	return true
}

func (m *Module) saveEditorConfig(closeAfter bool) {
	d := &m.editorDrawer
	if d.Saving || d.Loading {
		return
	}
	if d.RemoteMode {
		m.saveRemoteRawEditorConfig(closeAfter)
		return
	}
	if msg := d.firstParamValidationError(); msg != "" {
		d.ValidationErr = msg
		m.editorRev.Bump()
		return
	}
	for _, f := range d.DraftFiles {
		for _, msg := range f.paramErrs {
			if msg != "" {
				d.ValidationErr = msg
				m.editorRev.Bump()
				return
			}
		}
	}
	if d.Draft == nil || !m.syncEditorRawDraft() || !m.syncEditorBasicDraft() {
		m.editorRev.Bump()
		return
	}
	ag, _, ok := m.findAgentByKey(d.AgentKey)
	if !ok {
		return
	}
	owner, snapshot := d.Draft, d.Draft.Clone()
	for _, f := range snapshot.Files() {
		if f.Content != f.Original {
			if err := formats.Validate(f.File.Format, f.Content); err != nil {
				d.ValidationErr = i18n.FormatError(err)
				m.editorRev.Bump()
				return
			}
		}
	}
	d.Saving, d.ValidationErr = true, ""
	m.editorRev.Bump()
	snapDir, maxKeep := m.snapDir(), m.cfg().EffectiveMaxSnapshots()
	demo := m.isDemo()
	var save func() error
	save = func() error {
		var result registry.SwitchConfigProfileResult
		nextVisual, err := snapshot.Visual()
		if err == nil && !demo {
			result, err = snapshot.Save(snapDir, maxKeep)
		}
		var nextAuth registry.EndpointAuthInfo
		if err == nil {
			if !demo && err == nil {
				ag.Visual = nextVisual
				nextAuth = registry.DetectEndpointAuth(ag)
				registry.RefreshAgentConfigFingerprint(&ag)
			}
		}
		var reloadPlan *registry.ClientReloadPlan
		mtimes := map[string]time.Time{}
		snapshots := map[string][]appcfg.SnapshotMeta{}
		if err == nil && !demo && len(result.WrittenPaths) > 0 {
			removedEnv := false
			kind := registry.ChangeKindConfig
			for _, f := range snapshot.Files() {
				if f.Original != f.Content {
					removedEnv = removedEnv || (strings.EqualFold(ag.Spec.ID, "claude") && registry.DetectClaudeRemovedEnv(f.Original, f.Content))
					base := strings.ToLower(filepath.Base(f.File.AbsPath))
					if strings.Contains(base, "mcp") || base == ".claude.json" {
						kind = registry.ChangeKindMCP
					}
				}
				if st, statErr := os.Stat(f.File.AbsPath); statErr == nil {
					mtimes[f.File.AbsPath] = st.ModTime()
				}
				snapshots[f.File.AbsPath], _ = appcfg.ListSnapshots(snapDir, ag.Spec.ID, f.File.AbsPath)
			}
			p := m.evalClientReload(registry.ClientReloadRequest{AgentID: ag.Spec.ID, AgentName: ag.Spec.Name, Env: ag.Env, ChangeKind: kind, ChangedAt: time.Now(), WrittenPaths: result.WrittenPaths, ConfigRemovedEnv: removedEnv})
			reloadPlan = &p
		}
		m.updateUI(func() {
			if m.editorDrawer.Draft != owner {
				return
			}
			d.Saving = false
			if err != nil {
				d.ValidationErr = i18n.FormatError(err)
				m.editorRev.Bump()
				m.handlePossibleFileLockError(err, d.LoadedPath, i18n.T("t_common_op_save_visual_config"), func() error {
					m.updateUI(func() {
						if m.editorDrawer.Draft == owner {
							d.Saving = true
							m.editorRev.Bump()
						}
					})
					return save()
				})
				return
			}
			for _, f := range snapshot.Files() {
				if demo {
					m.demoFiles[f.File.AbsPath] = f.Content
				}
				if cached := d.DraftFiles[f.File.AbsPath]; cached != nil {
					cached.file.Original, cached.file.Content = f.Content, f.Content
					if mtime, ok := mtimes[f.File.AbsPath]; ok {
						cached.file.ModTime = mtime
					}
					cached.original.Set(f.Content)
					cached.buffer.MarkSaved()
					cached.code.Refresh()
					cached.diff.Refresh()
					cached.paramErrs = nil
					cached.paramValues = nil
					if snaps, ok := snapshots[f.File.AbsPath]; ok {
						cached.snapshots = snaps
					}
				}
			}
			snapshot.MarkSaved()
			d.Draft = snapshot
			d.setDraftVisual(nextVisual)
			d.ParamValidationErrs = nil
			d.ParamDraftValues = nil
			d.ParamsDirty = false
			if d.EditBuf != nil {
				d.OriginalText = d.EditBuf.String()
			}
			if !demo {
				if cached := d.DraftFiles[d.LoadedPath]; cached != nil {
					d.LoadedMtime, d.Snapshots = cached.file.ModTime, cached.snapshots
				}
				d.ExternalModified = false
				m.syncEditorWatchSnapshot()
			}
			if _, idx, found := m.findAgentByKey(ag.Key); found {
				m.agents[idx].Visual = nextVisual
				if !demo {
					m.agents[idx].AuthInfo = nextAuth
					m.agents[idx].ConfigFingerprint = ag.ConfigFingerprint
					m.agents[idx].ConfigFileFingerprints = ag.ConfigFileFingerprints
				}
			}
			reload := registry.EvaluateReload(ag)
			reload.Plan = reloadPlan
			d.LastReload = &reload
			m.recordChange(appcfg.ChangeRecord{Category: "config", Action: i18n.T("t_common_changelog_visual_save"), ActionCode: "visual_save", AgentID: ag.Spec.ID, AgentName: ag.Spec.Name, EnvID: ag.Env.ID, EnvLabel: ag.Env.Label, TargetPath: ag.PrimaryConfigPath, Files: result.RollbackFiles, CanRollback: len(result.RollbackFiles) > 0, Summary: i18n.Tf("t_common_changelog_visual_summary", i18n.Args{"model": nextVisual.Model, "endpoint": nextVisual.BaseURL})})
			m.syncAgentActiveProfilesLocked()
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
			m.toast(i18n.T("t_common_config_saved_backup"), ag.Spec.Name, "success")
			if closeAfter {
				m.CloseEditorDrawer()
			}
			if reloadPlan != nil {
				m.PromptClientReload(*reloadPlan)
			}
		})
		return err
	}
	if demo || m.disableDesktop() {
		_ = save()
	} else {
		go func() { _ = save() }()
	}
}
