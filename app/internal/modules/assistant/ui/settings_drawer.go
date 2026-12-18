package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	settingsPermOrder    = []assistant.PermissionMode{assistant.PermAuto, assistant.PermWriteConfirm, assistant.PermSafe}
	settingsReasonOrder  = []assistant.ReasoningLevel{assistant.ReasoningAuto, assistant.ReasoningOff, assistant.ReasoningLow, assistant.ReasoningMedium, assistant.ReasoningHigh}
	settingsMaxStepsOpts = []int{assistant.MaxStepsUnlimited, 32, 64}
	settingsContextOpts  = []int{assistant.ContextTurnsUnlimited, 24, 40}
)

func cloneCustomToolSpecs(in []assistant.CustomToolSpec) []assistant.CustomToolSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]assistant.CustomToolSpec, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].Params = slices.Clone(in[i].Params)
	}
	return out
}

func cloneSettings(in assistant.Settings) assistant.Settings {
	out := in
	out.DisabledToolGroups = slices.Clone(in.DisabledToolGroups)
	out.DisabledTools = slices.Clone(in.DisabledTools)
	out.CustomTools = cloneCustomToolSpecs(in.CustomTools)
	return out
}

func (m *Module) effectiveSendKey() string {
	if m.settings.SendKey == assistant.SendKeyCtrlEnter {
		return assistant.SendKeyCtrlEnter
	}
	return assistant.SendKeyEnter
}

func (m *Module) isThinkingExpanded(turnID string) bool {
	if open, ok := m.thinkOpen[turnID]; ok {
		return open
	}
	return m.settings.ExpandThinking
}

func (m *Module) openSettingsDrawer() {
	uikit.BatchUI(func() {
		m.schedDrawerOpen = false
		m.setupDrawerOpen = false
		m.settingsDrawerOpen = true
		m.cfgToolErr = ""
		m.drawerRev.Bump()
	})
}

func (m *Module) openSettingsDrawerMemory() {
	if m.memoryScope == "" {
		m.memoryScope = assistant.MemoryGlobal
	}
	uikit.BatchUI(func() {
		m.schedDrawerOpen = false
		m.setupDrawerOpen = false
		m.settingsDrawerOpen = true
		m.memoryEditorOpen = true
		m.cfgToolErr = ""
		m.drawerRev.Bump()
	})
	m.loadMemoryAsync(m.memoryScope)
}

func (m *Module) loadMemoryAsync(scope assistant.MemoryScope) {
	if m.h == nil || m.h.IsDemo() || m.h.DataDir() == "" {
		return
	}
	if scope != assistant.MemoryProject {
		scope = assistant.MemoryGlobal
	}
	dir := m.h.DataDir()
	wd := strings.TrimSpace(firstNonEmpty(m.chatDraft.WorkDir, m.settings.DefaultWorkDir))
	// Immediately clear previous scope's content & loaded metadata before async I/O
	// so old scope's content is NEVER shown or savable under the new scope.
	m.memoryScope = scope
	m.memoryLoadedScope = ""
	m.memoryLoadedWorkDir = ""
	m.memoryLoadedSerial = 0
	m.memoryContent = ""
	m.memoryPath = ""
	m.memoryLoading = true
	m.memorySerial++
	serial := m.memorySerial
	m.drawerRev.Bump()

	started := m.background(func(ctx context.Context) {
		txt, path, err := assistant.ReadMemory(dir, wd, scope)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || serial != m.memorySerial {
				return
			}
			m.memoryLoading = false
			if err == nil {
				m.memoryLoadedScope = scope
				m.memoryLoadedWorkDir = wd
				m.memoryLoadedSerial = serial
				m.memoryContent = txt
				m.memoryPath = path
			} else {
				m.memoryLoadedScope = ""
				m.memoryLoadedWorkDir = ""
				m.memoryLoadedSerial = 0
				m.memoryContent = ""
				m.memoryPath = path
			}
			m.drawerRev.Bump()
		})
	})
	if !started {
		m.memoryLoading = false
		m.drawerRev.Bump()
	}
}

func (m *Module) saveMemoryAsync(content string) {
	if m.h == nil || m.h.IsDemo() || !m.h.Writable() || m.h.DataDir() == "" {
		return
	}
	scope := m.memoryScope
	if scope != assistant.MemoryProject {
		scope = assistant.MemoryGlobal
	}
	currentWD := strings.TrimSpace(firstNonEmpty(m.chatDraft.WorkDir, m.settings.DefaultWorkDir))
	// Refuse save if still loading/saving or if loaded scope/workDir/serial doesn't match active scope.
	if m.memoryLoading || m.memorySaving ||
		m.memoryLoadedScope != scope ||
		m.memoryLoadedWorkDir != currentWD ||
		m.memoryLoadedSerial != m.memorySerial {
		return
	}
	if scope == assistant.MemoryProject && currentWD == "" {
		m.report(assistant.ErrInput)
		return
	}
	dir := m.h.DataDir()
	wd := currentWD
	serial := m.memorySerial
	m.memorySaving = true
	m.drawerRev.Bump()

	started := m.background(func(ctx context.Context) {
		path, err := assistant.WriteMemory(dir, wd, scope, "replace", content)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			m.memorySaving = false
			if err != nil {
				m.report(err)
				m.drawerRev.Bump()
				return
			}
			nowWD := strings.TrimSpace(firstNonEmpty(m.chatDraft.WorkDir, m.settings.DefaultWorkDir))
			if serial == m.memorySerial && scope == m.memoryScope && wd == nowWD {
				m.memoryContent = content
				m.memoryPath = path
			}
			m.drawerRev.Bump()
			m.refreshContextBreakdown()
			if m.h != nil {
				m.h.Toast(host.ToastSpec{Title: tr("dsh_memory_title"), Description: tr("cfg_saved"), Kind: "success"})
			}
		})
	})
	if !started {
		m.memorySaving = false
		m.drawerRev.Bump()
	}
}

func (m *Module) closeSettingsDrawer() {
	m.flushDebouncedSettingsSave()
	m.syncSysPrompt = nil
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.cfgToolErr = ""
		m.drawerRev.Bump()
	})
}

func (m *Module) resetCustomToolForm() {
	m.cfgAddingTool = false
	m.cfgToolKind = "command"
	m.cfgToolMethod = "GET"
	m.cfgToolName = ""
	m.cfgToolDesc = ""
	m.cfgToolCmd = ""
	m.cfgToolURL = ""
	m.cfgToolParams = ""
	m.cfgToolErr = ""
}

func (m *Module) applyLoadedSettings(cfg assistant.Settings) {
	norm := cloneSettings(cfg.Normalized())
	if m.settingsCorrupt {
		norm.PermissionMode = assistant.PermSafe
		norm.DisableLocalAgentReuse = true
	}
	m.settings = norm
	m.permMode = norm.PermissionMode
	if m.settingsCorrupt {
		m.permMode = assistant.PermSafe
	}
	m.reasoning = norm.Reasoning
	m.allowCLI = norm.CLIDelegateEnabled()
	if strings.TrimSpace(m.chatDraft.WorkDir) == "" && norm.DefaultWorkDir != "" {
		m.chatDraft.WorkDir = norm.DefaultWorkDir
	}
	if norm.DefaultEngine != "" && (m.threadID == "" || len(m.currentChat().Turns) == 0) {
		if src := m.source(norm.DefaultEngine); src.ID != "" && !src.CLI {
			m.chatDraft.Engine = src.ID
		}
	}
	if norm.DefaultReviewer != "" {
		if rev := m.source(norm.DefaultReviewer); rev.ID != "" && !rev.CLI {
			m.chatDraft.Reviewer = rev.ID
		}
	}
	m.settingsDirty = false
	m.settingsSaved = !m.settingsCorrupt
	uikit.BatchUI(func() {
		m.composerRev.Bump()
		m.chatRev.Bump()
		m.liveRev.Bump()
		m.drawerRev.Bump()
	})
}

func (m *Module) stopSettingsDebounceTimer() {
	m.settingsDebounceMu.Lock()
	if m.settingsDebounceTimer != nil {
		m.settingsDebounceTimer.Stop()
		m.settingsDebounceTimer = nil
	}
	m.settingsDebounceMu.Unlock()
}

func (m *Module) saveSettingsDebounced() {
	if m.settingsPending() {
		return
	}
	m.settingsSaved = false
	m.settingsDirty = true
	m.settingsDebounceMu.Lock()
	if m.settingsDebounceTimer != nil {
		m.settingsDebounceTimer.Stop()
	}
	m.settingsDebounceTimer = time.AfterFunc(320*time.Millisecond, func() {
		m.settingsDebounceMu.Lock()
		m.settingsDebounceTimer = nil
		m.settingsDebounceMu.Unlock()
		if m.h == nil {
			return
		}
		m.h.UpdateUI(func() {
			m.saveSettingsAsync()
		})
	})
	m.settingsDebounceMu.Unlock()
}

func (m *Module) flushDebouncedSettingsSave() {
	if m.syncSysPrompt != nil {
		m.syncSysPrompt()
	}
	m.settingsDebounceMu.Lock()
	hadPending := m.settingsDebounceTimer != nil
	if m.settingsDebounceTimer != nil {
		m.settingsDebounceTimer.Stop()
		m.settingsDebounceTimer = nil
	}
	m.settingsDebounceMu.Unlock()
	if hadPending {
		m.saveSettingsAsync()
	}
}

// flushSettingsSaveSync synchronously persists any pending debounced or dirty
// settings edit on shutdown/storage-restore BEFORE context cancellation.
func (m *Module) flushSettingsSaveSync() {
	if m.settingsPending() {
		return
	}
	if m.syncSysPrompt != nil {
		m.syncSysPrompt()
	}
	m.settingsDebounceMu.Lock()
	hadPending := m.settingsDebounceTimer != nil
	if m.settingsDebounceTimer != nil {
		m.settingsDebounceTimer.Stop()
		m.settingsDebounceTimer = nil
	}
	m.settingsDebounceMu.Unlock()

	if m.h == nil || m.h.IsDemo() || !m.h.Writable() {
		return
	}
	dir := m.h.DataDir()
	if dir == "" {
		return
	}

	m.mu.Lock()
	var (
		snap    assistant.Settings
		needWrite bool
	)
	if hadPending || m.settingsDirty {
		snap = cloneSettings(m.settings.Normalized())
		m.pendingSettings = nil
		needWrite = true
	} else if m.pendingSettings != nil {
		snap = *m.pendingSettings
		m.pendingSettings = nil
		needWrite = true
	}
	if needWrite {
		m.settingsSaveGen++
	}
	m.mu.Unlock()

	if !needWrite {
		return
	}
	m.settingsSaveMu.Lock()
	err := assistant.SaveSettings(dir, snap)
	m.settingsSaveMu.Unlock()
	if err == nil {
		m.settingsSaved = true
		m.settingsDirty = false
		m.settingsCorrupt = false
	}
}

func (m *Module) saveSettingsAsync() {
	m.stopSettingsDebounceTimer()
	if m.settingsPending() || m.h == nil || m.h.IsDemo() || !m.h.Writable() {
		return
	}
	dir := m.h.DataDir()
	if dir == "" {
		return
	}
	snap := cloneSettings(m.settings.Normalized())
	m.settingsSaved = false
	m.settingsDirty = true
	m.settingsSaveGen++
	gen := m.settingsSaveGen

	m.mu.Lock()
	m.pendingSettings = &snap
	m.pendingSettingsGen = gen
	m.mu.Unlock()

	m.background(func(ctx context.Context) {
		m.settingsSaveMu.Lock()
		defer m.settingsSaveMu.Unlock()

		m.mu.Lock()
		latest := m.pendingSettings
		latestGen := m.pendingSettingsGen
		m.pendingSettings = nil
		m.mu.Unlock()
		if latest == nil {
			return
		}
		err := assistant.SaveSettings(dir, *latest)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				m.report(err)
				return
			}
			if latestGen == m.settingsSaveGen {
				m.settingsSaved = true
				m.settingsDirty = false
				wasCorrupt := m.settingsCorrupt
				m.settingsCorrupt = false
				if wasCorrupt {
					m.headerRev.Bump()
					m.composerRev.Bump()
				}
				m.drawerRev.Bump()
			}
		})
	})
}

func (m *Module) resetSettingsToDefault() {
	if m.settingsPending() {
		return
	}
	def := assistant.DefaultSettings()
	uikit.BatchUI(func() {
		m.settings = def
		m.settingsCorrupt = false
		m.permMode = def.PermissionMode
		m.reasoning = def.Reasoning
		m.allowCLI = def.CLIDelegateEnabled()
		m.chatDraft.WorkDir = ""
		m.resetCustomToolForm()
		m.catalog()
		m.headerRev.Bump()
		m.composerRev.Bump()
		m.chatRev.Bump()
		m.liveRev.Bump()
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
}

func (m *Module) pickDefaultWorkDir() {
	if m.h == nil || m.h.IsDemo() || m.h.DisableDesktop() {
		return
	}
	win := m.h.Window()
	go func() {
		paths, e := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, Multiple: false})
		m.h.UpdateUI(func() {
			if e != nil {
				m.report(assistant.ErrFile)
				return
			}
			if len(paths) == 0 {
				return
			}
			m.setWorkDir(filepath.Clean(paths[0]))
		})
	}()
}

func parseCustomToolParams(raw string) []assistant.CustomToolParam {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\uff0c' || r == '\n' || r == '\r'
	})
	var out []assistant.CustomToolParam
	for _, p := range parts {
		name := strings.TrimSpace(p)
		if name == "" {
			continue
		}
		out = append(out, assistant.CustomToolParam{Name: name})
	}
	return out
}

func (m *Module) saveCustomTool() {
	kind := m.cfgToolKind
	if kind != "http" {
		kind = "command"
	}
	method := m.cfgToolMethod
	if method != "POST" {
		method = "GET"
	}
	spec := assistant.CustomToolSpec{
		Name:        strings.TrimSpace(m.cfgToolName),
		Description: strings.TrimSpace(m.cfgToolDesc),
		Kind:        kind,
		Command:     strings.TrimSpace(m.cfgToolCmd),
		Method:      method,
		URL:         strings.TrimSpace(m.cfgToolURL),
		Params:      parseCustomToolParams(m.cfgToolParams),
		Enabled:     true,
	}.Normalized()

	if len(m.settings.CustomTools) >= assistant.MaxCustomTools {
		m.cfgToolErr = tr("error_limit")
		m.drawerRev.Bump()
		return
	}
	for _, existing := range m.settings.CustomTools {
		if existing.Name == spec.Name {
			m.cfgToolErr = tr("error_input") + " (" + spec.Name + ")"
			m.drawerRev.Bump()
			return
		}
	}
	if err := assistant.ValidateCustomTool(spec); err != nil {
		msg := strings.TrimPrefix(err.Error(), "input: ")
		m.cfgToolErr = tr("error_input") + " · " + msg
		m.drawerRev.Bump()
		return
	}

	uikit.BatchUI(func() {
		m.settings.CustomTools = append(m.settings.CustomTools, spec)
		m.resetCustomToolForm()
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
}

func (m *Module) toggleCustomTool(idx int) {
	if idx < 0 || idx >= len(m.settings.CustomTools) {
		return
	}
	uikit.BatchUI(func() {
		m.settings.CustomTools[idx].Enabled = !m.settings.CustomTools[idx].Enabled
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
}

func (m *Module) removeCustomTool(idx int) {
	if idx < 0 || idx >= len(m.settings.CustomTools) {
		return
	}
	uikit.BatchUI(func() {
		m.settings.CustomTools = slices.Delete(m.settings.CustomTools, idx, idx+1)
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
}

func builtinToolGroupLabel(group string) string {
	switch group {
	case "files":
		return tr("cfg_tool_files")
	case "web":
		return tr("cfg_tool_web")
	case "shell":
		return tr("cfg_tool_shell")
	case "subagent":
		return tr("cfg_tool_subagent")
	case "schedule":
		return tr("cfg_tool_schedule")
	case "notify":
		return tr("cfg_tool_notify")
	default:
		return group
	}
}

func shortReasonLabel(lv assistant.ReasoningLevel) string {
	full := reasonLabel(lv)
	if _, after, ok := strings.Cut(full, ":"); ok {
		if trimmed := strings.TrimSpace(after); trimmed != "" {
			return trimmed
		}
	}
	return full
}

func styleSettingsSegmented(p uikit.Palette, seg *ui.ChoiceElement, count int) {
	seg.Style(s.Width(s.Fill), s.NoShrink(true))
	for i := 0; i < count; i++ {
		seg.Choice(i).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Justify(s.Center),
			s.MinHeight(26),
			s.Padding(4, 6),
			s.FontSize(p.FS(11.5)),
		)
	}
}

func (m *Module) bindSettingsSegmented(readIdx func() int, onSelect func(idx int)) *ui.Signal[int] {
	sig := ui.NewSignal(readIdx())
	first := true
	ui.Watch(sig.Get, func(v, _ int) {
		if first {
			first = false
			return
		}
		onSelect(v)
		// Immediately resync the control if the backing mutation was rejected (e.g. fail-safe corrupt settings).
		if actual := readIdx(); sig.Peek() != actual {
			sig.Set(actual)
		}
	})
	ui.Watch(func() int {
		m.drawerRev.Track()
		return readIdx()
	}, func(v, _ int) {
		if sig.Peek() != v {
			sig.Set(v)
		}
	})
	return sig
}

func (m *Module) customToolsSignature() string {
	if len(m.settings.CustomTools) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(m.settings.CustomTools) * 32)
	for _, ct := range m.settings.CustomTools {
		b.WriteString(ct.Name)
		b.WriteByte(':')
		b.WriteString(ct.Kind)
		b.WriteByte(':')
		b.WriteString(ct.Method)
		b.WriteByte(':')
		b.WriteString(strconv.FormatBool(ct.Enabled))
		b.WriteByte(';')
	}
	return b.String()
}

// renderSettingsDrawer renders the Order 33 right slide-out Chat Settings & Built-in/Custom Tools Drawer.
func (m *Module) renderSettingsDrawer(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.drawerRev.Track()
		return m.settingsDrawerOpen && !m.settingsPending()
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("as-cfg", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.drawerRev.Track()
					return m.memorySaving
				},
				OnClose: uikit.Action(m.closeSettingsDrawer),
			})
			back := ui.Box().Key("as-cfg-back").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop),
				s.ZIndex(33),
				uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 33)

			panelBg := p.Drawer
			if panelBg.A == 0 {
				panelBg = p.Card
			}

			panel := ui.Column().Key("as-cfg-panel").Role(ui.RoleDialog).Label(tr("cfg_title")).Selectable().Style(
				s.Position(s.Absolute),
				s.Top(uikit.OverlaySafeTop(c)),
				s.Bottom(uikit.DialogMaskHintReserve),
				s.InsetEnd(0),
				drawerWidthAttr(c, 540),
				s.ZIndex(34),
				s.Background(panelBg),
				s.BorderColor(p.Border),
				s.BorderWidth(s.Pad(1, 0, 1, 1).Logical()),
				s.Radius(12, 0, 0, 12),
				s.Shadow(s.BoxShadow{X: -6, Y: 0, Blur: 22, Spread: 0, Color: p.ShadowDrawer}),
				m.drawerMotion(),
			)
			mask.BindPanel(panel)
			panel.Children(func() {
				// 1. Header.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(12, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(p.Divider),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconSettings).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(tr("cfg_title")).Style(
						s.FontSize(p.FS(14)),
						s.FontWeight(s.Weight(p.FW(700))),
						s.TextColor(p.Text),
						s.Grow(1),
						s.SingleLine(true),
					)
					uikit.RenderIconButton(p, "as_cfg_close", uikit.IconClose, tr("drawer_close"), false, m.closeSettingsDrawer)
				})

				// 2. Scrollable Body.
				if m.settingsScroll == nil {
					m.settingsScroll = ui.NewScrollState()
				}
				sv := ui.ScrollView().Key("as-cfg-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				uikit.AttachResponsiveWheelScroll(sv, m.settingsScroll)
				sv.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 16, 18, 16), s.Gap(10)).Children(func() {
						// Corrupted settings fail-safe warning banner (when settings.json could not be parsed).
						ui.Show(func() bool {
							m.drawerRev.Track()
							return m.settingsCorrupt
						}, func() {
							ui.Row().Key("as_cfg_corrupt_banner").Style(
								s.Width(s.Fill),
								s.Padding(8, 10),
								s.Gap(8),
								s.Align(s.Center),
								s.Radius(8),
								s.Background(p.WarningSoft),
								s.BorderWidth(1),
								s.BorderColor(p.Warning.Alpha(0.40)),
							).Children(func() {
								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))
								ui.Text(tr("cfg_corrupt_notice")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1), s.MinWidth(0))
								uikit.RenderPillButton(p, "as_cfg_corrupt_reset", uikit.IconRefresh, tr("cfg_reset"), false, m.resetSettingsToDefault)
							})
						})

						// Default Permission Mode.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4.5)).Children(func() {
							uikit.RenderFieldLabel(p, tr("cfg_default_perm"), "")
							permSig := m.bindSettingsSegmented(func() int {
								cur := m.settings.PermissionMode
								if cur == "" {
									cur = assistant.PermAuto
								}
								for i, md := range settingsPermOrder {
									if md == cur {
										return i
									}
								}
								return 0
							}, func(idx int) {
								if idx < 0 || idx >= len(settingsPermOrder) {
									return
								}
								next := settingsPermOrder[idx]
								if m.settings.PermissionMode == next && m.permMode == next {
									return
								}
								uikit.BatchUI(func() {
									m.settings.PermissionMode = next
									m.permMode = next
									m.composerRev.Bump()
									m.drawerRev.Bump()
								})
								m.saveSettingsAsync()
							})
							seg := uikit.RenderSegmented(p, permSig, permissionLabel(assistant.PermAuto), permissionLabel(assistant.PermWriteConfirm), permissionLabel(assistant.PermSafe))
							seg.Key("as_cfg_perm_seg")
							styleSettingsSegmented(p, seg, 3)
						})

						// Default Reasoning Depth.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4.5)).Children(func() {
							uikit.RenderFieldLabel(p, tr("cfg_default_reason"), "")
							reasonSig := m.bindSettingsSegmented(func() int {
								cur := m.settings.Reasoning
								if cur == "" {
									cur = assistant.ReasoningAuto
								}
								for i, lv := range settingsReasonOrder {
									if lv == cur {
										return i
									}
								}
								return 0
							}, func(idx int) {
								if idx < 0 || idx >= len(settingsReasonOrder) {
									return
								}
								next := settingsReasonOrder[idx]
								if m.settings.Reasoning == next && m.reasoning == next {
									return
								}
								uikit.BatchUI(func() {
									m.settings.Reasoning = next
									m.reasoning = next
									m.composerRev.Bump()
									m.drawerRev.Bump()
								})
								m.saveSettingsAsync()
							})
							rLabels := make([]string, len(settingsReasonOrder))
							for i, lv := range settingsReasonOrder {
								rLabels[i] = shortReasonLabel(lv)
							}
							seg := uikit.RenderSegmented(p, reasonSig, rLabels...)
							seg.Key("as_cfg_reason_seg")
							styleSettingsSegmented(p, seg, len(rLabels))
						})

						// Send Shortcut + Auto-Compact side-by-side compact row.
						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4.5)).Children(func() {
								uikit.RenderFieldLabel(p, tr("cfg_send_key"), "")
								sendSig := m.bindSettingsSegmented(func() int {
									if m.effectiveSendKey() == assistant.SendKeyCtrlEnter {
										return 1
									}
									return 0
								}, func(idx int) {
									next := assistant.SendKeyEnter
									if idx == 1 {
										next = assistant.SendKeyCtrlEnter
									}
									if m.settings.SendKey == next {
										return
									}
									uikit.BatchUI(func() {
										m.settings.SendKey = next
										m.composerRev.Bump()
										m.drawerRev.Bump()
									})
									m.saveSettingsAsync()
								})
								seg := uikit.RenderSegmented(p, sendSig, tr("cfg_send_enter"), tr("cfg_send_ctrl_enter"))
								seg.Key("as_cfg_send_seg")
								styleSettingsSegmented(p, seg, 2)
							})

							ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4.5)).Children(func() {
								uikit.RenderFieldLabel(p, tr("dsh_auto_compact"), "")
								autoCompSig := m.bindSettingsSegmented(func() int {
									if m.settings.AutoCompactEnabled() {
										return 0
									}
									return 1
								}, func(idx int) {
									nextDisable := idx == 1
									if m.settings.DisableAutoCompact == nextDisable {
										return
									}
									m.settings.DisableAutoCompact = nextDisable
									m.drawerRev.Bump()
									m.saveSettingsAsync()
								})
								seg := uikit.RenderSegmented(p, autoCompSig, tr("dsh_auto_compact_on"), tr("dsh_auto_compact_off"))
								seg.Key("as_cfg_autocompact_seg")
								styleSettingsSegmented(p, seg, 2)
							})
						})

						// Max Tool Steps + Context Window side-by-side compact row.
						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4.5)).Children(func() {
								uikit.RenderFieldLabel(p, tr("cfg_max_steps"), "")
								stepsSig := m.bindSettingsSegmented(func() int {
									cur := m.settings.MaxSteps
									if cur <= 0 {
										cur = assistant.MaxStepsUnlimited
									}
									for i, n := range settingsMaxStepsOpts {
										if n == cur {
											return i
										}
									}
									return 0
								}, func(idx int) {
									if idx < 0 || idx >= len(settingsMaxStepsOpts) {
										return
									}
									next := settingsMaxStepsOpts[idx]
									if m.settings.MaxSteps == next {
										return
									}
									m.settings.MaxSteps = next
									m.drawerRev.Bump()
									m.saveSettingsAsync()
								})
								seg := uikit.RenderSegmented(p, stepsSig, tr("dsh_steps_unlimited"), "32", "64")
								seg.Key("as_cfg_steps_seg")
								styleSettingsSegmented(p, seg, 3)
							})

							ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4.5)).Children(func() {
								uikit.RenderFieldLabel(p, tr("cfg_context_turns"), "")
								ctxSig := m.bindSettingsSegmented(func() int {
									cur := m.settings.ContextTurns
									if cur <= 0 {
										cur = assistant.ContextTurnsUnlimited
									}
									for i, n := range settingsContextOpts {
										if n == cur {
											return i
										}
									}
									return 0
								}, func(idx int) {
									if idx < 0 || idx >= len(settingsContextOpts) {
										return
									}
									next := settingsContextOpts[idx]
									if m.settings.ContextTurns == next {
										return
									}
									m.settings.ContextTurns = next
									m.headerRev.Bump()
									m.drawerRev.Bump()
									m.saveSettingsAsync()
								})
								seg := uikit.RenderSegmented(p, ctxSig, tr("dsh_ctx_full"), "24", "40")
								seg.Key("as_cfg_ctx_seg")
								styleSettingsSegmented(p, seg, 3)
								seg.Choice(0).Style(s.Grow(2.4), s.Padding(4, 8))
							})
						})

						// Thinking Process Display + Local CLI Delegate side-by-side compact row.
						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4.5)).Children(func() {
								uikit.RenderFieldLabel(p, tr("cfg_thinking_default"), "")
								thinkSig := m.bindSettingsSegmented(func() int {
									if m.settings.ExpandThinking {
										return 1
									}
									return 0
								}, func(idx int) {
									next := idx == 1
									if m.settings.ExpandThinking == next {
										return
									}
									uikit.BatchUI(func() {
										m.settings.ExpandThinking = next
										m.chatRev.Bump()
										m.liveRev.Bump()
										m.drawerRev.Bump()
									})
									m.saveSettingsAsync()
								})
								seg := uikit.RenderSegmented(p, thinkSig, tr("cfg_thinking_collapsed"), tr("cfg_thinking_expanded"))
								seg.Key("as_cfg_think_seg")
								styleSettingsSegmented(p, seg, 2)
							})

							ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4.5)).Children(func() {
								uikit.RenderFieldLabel(p, tr("cfg_cli_delegate"), "")
								cliSig := m.bindSettingsSegmented(func() int {
									if m.settings.CLIDelegateEnabled() {
										return 1
									}
									return 0
								}, func(idx int) {
									next := idx == 1
									if m.settings.CLIDelegateEnabled() == next && m.allowCLI == next {
										return
									}
									uikit.BatchUI(func() {
										m.settings.AllowCLIDelegate = next
										m.settings.DisableCLIDelegate = !next
										m.allowCLI = next
										m.composerRev.Bump()
										m.drawerRev.Bump()
									})
									m.saveSettingsAsync()
								})
								seg := uikit.RenderSegmented(p, cliSig, tr("cfg_cli_off"), tr("cfg_cli_on"))
								seg.Key("as_cfg_cli_seg")
								styleSettingsSegmented(p, seg, 2)
							})
						})

						// Local Agent auto-reuse toggle (synced with Model & Service Sources drawer).
						ui.Column().Style(s.Width(s.Fill), s.Gap(4.5)).Children(func() {
							uikit.RenderFieldLabel(p, tr("service_reuse_local"), "")
							reuseSig := m.bindSettingsSegmented(func() int {
								if m.localAgentReuseAllowed() {
									return 1
								}
								return 0
							}, func(idx int) {
								m.setLocalAgentReuse(idx == 1)
							})
							seg := uikit.RenderSegmented(p, reuseSig, tr("cfg_cli_off"), tr("cfg_cli_on"))
							seg.Key("as_cfg_local_reuse_seg")
							styleSettingsSegmented(p, seg, 2)
						})

						// DSH Context & Extension Engine Toggle Chips (all ON by default).
						m.renderDSHEnginesSection(p)

						// Default Working Folder.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4.5)).Children(func() {
							uikit.RenderFieldLabel(p, tr("cfg_default_workdir"), "")
							ui.Row().Style(
								s.Width(s.Fill),
								s.MinHeight(34),
								s.Padding(5, 10),
								s.Gap(8),
								s.Align(s.Center),
								s.Radius(8),
								s.Background(p.SurfaceSub),
								s.BorderWidth(1),
								s.BorderColor(p.Border),
							).Children(func() {
								ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
								pathTxt := ui.Text(func() string {
									m.drawerRev.Track()
									wd := strings.TrimSpace(m.settings.DefaultWorkDir)
									if wd == "" {
										return tr("cfg_workdir_none")
									}
									return m.maskPath(wd)
								}).Style(
									s.FontSize(p.FS(11.5)),
									s.TextColor(func() s.Color {
										m.drawerRev.Track()
										if strings.TrimSpace(m.settings.DefaultWorkDir) == "" {
											return p.TextMuted
										}
										return p.Text
									}),
									s.Grow(1),
									s.MinWidth(0),
									s.SingleLine(true),
								)
								pathTxt.Tooltip(func() string {
									m.drawerRev.Track()
									return m.maskPath(strings.TrimSpace(m.settings.DefaultWorkDir))
								})
								uikit.RenderPillButton(p, "as_cfg_wd_pick", uikit.IconFolderOpen, tr("workdir_pick"), false, m.pickDefaultWorkDir)
								ui.Show(func() bool {
									m.drawerRev.Track()
									return strings.TrimSpace(m.settings.DefaultWorkDir) != ""
								}, func() {
									uikit.RenderPillButton(p, "as_cfg_wd_clear", uikit.IconClose, tr("workdir_clear"), false, func() {
										m.setWorkDir("")
									})
								})
							})
						})

						// Built-in Tools Toggle Chips.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4.5)).Children(func() {
							uikit.RenderFieldLabel(p, tr("cfg_tools_section"), "")
							ui.DynamicOn(func() string {
								m.drawerRev.Track()
								return strings.Join(m.settings.DisabledToolGroups, ",")
							}, func(_ string) {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									for _, g := range assistant.BuiltinToolGroups() {
										grp := g
										enabled := m.settings.IsToolGroupEnabled(grp)
										uikit.RenderToggleChip(p, "as_cfg_grp_"+grp, builtinToolGroupLabel(grp), enabled, func() {
											uikit.BatchUI(func() {
												m.settings = m.settings.SetToolGroupEnabled(grp, !enabled)
												m.drawerRev.Bump()
											})
											m.saveSettingsAsync()
										})
									}
								})
							})
						})

						// Custom Tools Section.
						m.renderCustomToolsSection(p)

						// Custom System Prompt (Optional).
						m.renderSystemPromptSection(p)

						// Compact Inline Persistent Memory Viewer/Editor (MEMORY.md).
						m.renderMemoryEditorSection(p)
					})
				})

				// 3. Footer: Reset Defaults + subtle auto-saved status.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(10, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(p.Divider),
					s.NoShrink(true),
				).Children(func() {
					uikit.RenderPillButton(p, "as_cfg_reset", uikit.IconRefresh, tr("cfg_reset"), false, m.resetSettingsToDefault)
					ui.Spacer()
					ui.Show(func() bool {
						m.drawerRev.Track()
						return m.settingsSaved
					}, func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
							ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Success), s.NoShrink(true))
							ui.Text(tr("cfg_saved")).Style(
								s.FontSize(p.FS(11)),
								s.TextColor(p.TextMuted),
								s.SingleLine(true),
							)
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderCustomToolsSection(p uikit.Palette) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
		// Section header + "+ Add Tool" button.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(tr("cfg_custom_tools")).Style(
				s.FontSize(p.FS(12)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.Text),
				s.Grow(1),
				s.SingleLine(true),
			)
			uikit.RenderPillButton(p, "as_cfg_ct_add", uikit.IconPlus, tr("cfg_custom_add"), false, func() {
				uikit.BatchUI(func() {
					if m.cfgAddingTool {
						m.resetCustomToolForm()
					} else {
						m.resetCustomToolForm()
						m.cfgAddingTool = true
						if m.settingsScroll != nil {
							m.settingsScroll.ScrollTo(0, 10000)
						}
					}
					m.drawerRev.Bump()
				})
			})
		})

		// Existing custom tools list (or empty hint when not adding).
		ui.DynamicOn(func() string {
			m.drawerRev.Track()
			return strconv.FormatBool(m.cfgAddingTool) + "|" + strconv.FormatBool(m.privacyMask()) + "|" + m.customToolsSignature()
		}, func(_ string) {
			if len(m.settings.CustomTools) == 0 {
				if !m.cfgAddingTool {
					ui.Box().Style(
						s.Width(s.Fill),
						s.Padding(10, 12),
						s.Radius(8),
						s.Background(p.SurfaceSub.Alpha(0.65)),
						s.BorderWidth(1),
						s.BorderColor(p.Divider),
					).Children(func() {
						ui.Text(tr("cfg_custom_empty")).Style(
							s.Width(s.Fill),
							s.FontSize(p.FS(11.5)),
							s.TextColor(p.TextMuted),
						)
					})
				}
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for i, item := range m.settings.CustomTools {
					idx := i
					ct := item
					kindLbl := tr("cfg_custom_kind_cmd")
					target := m.maskFreeText(ct.Command)
					if ct.Kind == "http" {
						kindLbl = tr("cfg_custom_kind_http")
						if ct.Method != "" {
							kindLbl = ct.Method + " · " + kindLbl
						}
						target = m.maskEndpoint(ct.URL)
					}
					toggleLbl := i18n.T("t_common_off")
					if ct.Enabled {
						toggleLbl = i18n.T("t_common_on")
					}

					ui.Column().Key("as_cfg_ct_row_"+ct.Name).Style(
						s.Width(s.Fill),
						s.Padding(8, 10),
						s.Gap(4),
						s.Radius(8),
						s.Background(p.SurfaceSub.Alpha(0.82)),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Text(ct.Name).Style(
								s.FontSize(p.FS(12)),
								s.Font(p.Mono()),
								s.FontWeight(s.Weight(p.MonoFW(600))),
								s.TextColor(p.Text),
								s.SingleLine(true),
							).Direction(ui.LeftToRight)
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, kindLbl)
							ui.Spacer()
							uikit.RenderToggleChip(p, "as_cfg_ct_en_"+ct.Name, toggleLbl, ct.Enabled, func() {
								m.toggleCustomTool(idx)
							})
							renderRailMiniAction(p, "as_cfg_ct_rm_"+ct.Name, uikit.IconTrash, tr("remove"), true, func() {
								m.removeCustomTool(idx)
							})
						})
						if ct.Description != "" {
							ui.Text(ct.Description).Style(
								s.Width(s.Fill),
								s.FontSize(p.FS(11)),
								s.TextColor(p.TextSecondary),
							)
						}
						if target != "" {
							ui.Text(uikit.TruncateText(target, 72)).Style(
								s.Width(s.Fill),
								s.FontSize(p.FS(10.5)),
								s.Font(p.Mono()),
								s.TextColor(p.TextMuted),
								s.SingleLine(true),
							).Direction(ui.LeftToRight)
						}
					})
				}
			})
		})

		// Collapsible inline Add Custom Tool form (mounted stably while open so inputs never lose focus).
		ui.Show(func() bool {
			m.drawerRev.Track()
			return m.cfgAddingTool
		}, func() {
			m.renderAddCustomToolForm(p)
		})
	})
}

func (m *Module) renderAddCustomToolForm(p uikit.Palette) {
	kindSig := ui.NewSignal(0)
	if m.cfgToolKind == "http" {
		kindSig.Set(1)
	}
	firstKind := true
	ui.Watch(kindSig.Get, func(idx, _ int) {
		if firstKind {
			firstKind = false
			return
		}
		if idx == 1 {
			m.cfgToolKind = "http"
		} else {
			m.cfgToolKind = "command"
		}
		m.cfgToolErr = ""
		m.drawerRev.Bump()
	})

	methodSig := ui.NewSignal(0)
	if m.cfgToolMethod == "POST" {
		methodSig.Set(1)
	}
	firstMethod := true
	ui.Watch(methodSig.Get, func(idx, _ int) {
		if firstMethod {
			firstMethod = false
			return
		}
		if idx == 1 {
			m.cfgToolMethod = "POST"
		} else {
			m.cfgToolMethod = "GET"
		}
	})

	ui.Column().Key("as_cfg_ct_form").Style(
		s.Width(s.Fill),
		s.Padding(10, 12),
		s.Gap(8),
		s.Radius(10),
		s.Background(p.SurfaceSub),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
	).Children(func() {
		kindSeg := uikit.RenderSegmented(p, kindSig, tr("cfg_custom_kind_cmd"), tr("cfg_custom_kind_http"))
		kindSeg.Key("as_cfg_ct_kind_seg")
		styleSettingsSegmented(p, kindSeg, 2)

		ui.Show(func() bool {
			return kindSig.Get() == 1
		}, func() {
			methodSeg := uikit.RenderSegmented(p, methodSig, "GET", "POST")
			methodSeg.Key("as_cfg_ct_method_seg")
			styleSettingsSegmented(p, methodSeg, 2)
		})

		uikit.RenderStyledInput(p, "as_cfg_ct_name", &m.cfgToolName, tr("cfg_custom_name"), tr("cfg_custom_name"), false)
		uikit.RenderStyledInput(p, "as_cfg_ct_desc", &m.cfgToolDesc, tr("cfg_custom_desc"), tr("cfg_custom_desc"), false)

		ui.Show(func() bool {
			return kindSig.Get() == 0
		}, func() {
			uikit.RenderStyledInput(p, "as_cfg_ct_cmd", &m.cfgToolCmd, tr("cfg_custom_cmd"), tr("cfg_custom_cmd"), false)
		}, func() {
			uikit.RenderStyledInput(p, "as_cfg_ct_url", &m.cfgToolURL, tr("cfg_custom_url"), tr("cfg_custom_url"), false)
		})

		uikit.RenderStyledInput(p, "as_cfg_ct_params", &m.cfgToolParams, tr("cfg_custom_params"), tr("cfg_custom_params"), false)

		ui.Show(func() bool {
			m.drawerRev.Track()
			return m.cfgToolErr != ""
		}, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(6, 9),
				s.Gap(6),
				s.Radius(7),
				s.Align(s.Center),
				s.Background(p.DangerSoft),
				s.BorderWidth(1),
				s.BorderColor(p.Danger.Alpha(0.35)),
			).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Danger), s.NoShrink(true))
				ui.Text(func() string {
					m.drawerRev.Track()
					return m.cfgToolErr
				}).Style(
					s.FontSize(p.FS(11)),
					s.TextColor(p.Danger),
					s.Grow(1),
					s.MinWidth(0),
				)
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(2, 0, 0, 0)).Children(func() {
			uikit.RenderPillButton(p, "as_cfg_ct_cancel", uikit.IconClose, tr("back"), false, func() {
				uikit.BatchUI(func() {
					m.resetCustomToolForm()
					m.drawerRev.Bump()
				})
			})
			ui.Spacer()
			uikit.RenderPrimaryAction(p, "as_cfg_ct_save", uikit.IconCheck, tr("save"), m.saveCustomTool)
		})
	})
}

func (m *Module) renderDSHEnginesSection(p uikit.Palette) {
	ui.DynamicOn(func() string {
		m.drawerRev.Track()
		statuses := m.rt.MCPStatus()
		return strconv.FormatBool(m.settings.DisableProjectRules) + "|" +
			strconv.FormatBool(m.settings.DisableMemory) + "|" +
			strconv.FormatBool(m.settings.DisableMCPBridge) + "|" +
			strconv.FormatBool(m.settings.DisableHooks) + "|" +
			strconv.Itoa(len(statuses))
	}, func(_ string) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				rulesOn := m.settings.ProjectRulesEnabled()
				uikit.RenderToggleChip(p, "as_cfg_dsh_rules", tr("dsh_project_rules"), rulesOn, func() {
					m.settings.DisableProjectRules = rulesOn
					m.drawerRev.Bump()
					m.saveSettingsAsync()
					m.refreshContextBreakdown()
				})
				memOn := m.settings.MemoryEnabled()
				uikit.RenderToggleChip(p, "as_cfg_dsh_memory", tr("dsh_memory_enable"), memOn, func() {
					m.settings.DisableMemory = memOn
					m.drawerRev.Bump()
					m.saveSettingsAsync()
					m.refreshContextBreakdown()
				})
				mcpOn := m.settings.MCPBridgeEnabled()
				uikit.RenderToggleChip(p, "as_cfg_dsh_mcp", tr("dsh_mcp_bridge"), mcpOn, func() {
					m.settings.DisableMCPBridge = mcpOn
					m.drawerRev.Bump()
					m.saveSettingsAsync()
					m.refreshContextBreakdown()
				})
				hooksOn := m.settings.HooksEnabled()
				uikit.RenderToggleChip(p, "as_cfg_dsh_hooks", tr("dsh_hooks_enable"), hooksOn, func() {
					m.settings.DisableHooks = hooksOn
					m.drawerRev.Bump()
					m.saveSettingsAsync()
				})
			})

			// Live MCP servers summary bar (zero I/O lock-safe snapshot).
			statuses := m.rt.MCPStatus()
			if len(statuses) > 0 && m.settings.MCPBridgeEnabled() {
				connCount := 0
				toolCount := 0
				for _, st := range statuses {
					if st.Connected {
						connCount++
					}
					toolCount += st.ToolCount
				}
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(6, 9),
					s.Gap(6),
					s.Align(s.Center),
					s.Wrap(true),
					s.Radius(8),
					s.Background(p.SurfaceSub.Alpha(0.80)),
					s.BorderWidth(1),
					s.BorderColor(p.Divider),
				).Children(func() {
					ui.Icon(uikit.IconMCP).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(fmt.Sprintf("MCP: %d/%d · %d", connCount, len(statuses), toolCount)).Style(
						s.FontSize(p.FS(11)),
						s.FontWeight(s.Weight(p.FW(600))),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextSecondary),
						s.SingleLine(true),
					)
					for _, st := range statuses {
						bg, fg := p.Card, p.TextMuted
						if st.Connected {
							bg, fg = p.SuccessSoft, p.Success
						}
						lbl := firstNonEmpty(st.ServerName, st.ServerID)
						if st.ToolCount > 0 {
							lbl += fmt.Sprintf(" (%d)", st.ToolCount)
						}
						uikit.RenderTinyTag(p, bg, fg, lbl)
					}
				})
			}
		})
	})
}

func (m *Module) renderMemoryEditorSection(p uikit.Palette) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Icon(uikit.IconBook).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(tr("dsh_memory_title")).Style(
				s.FontSize(p.FS(12)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.Text),
				s.Grow(1),
				s.SingleLine(true),
			)
			uikit.RenderPillButton(p, "as_cfg_mem_toggle", uikit.IconEye, tr("view"), false, func() {
				next := !m.memoryEditorOpen
				m.memoryEditorOpen = next
				m.drawerRev.Bump()
				if next {
					if m.memoryScope == "" {
						m.memoryScope = assistant.MemoryGlobal
					}
					m.loadMemoryAsync(m.memoryScope)
				}
			})
		})

		ui.Show(func() bool {
			m.drawerRev.Track()
			return m.memoryEditorOpen
		}, func() {
			memSig := ui.NewSignal(m.memoryContent)
			firstMemSync := true
			ui.Watch(memSig.Get, func(v, _ string) {
				if firstMemSync {
					firstMemSync = false
					return
				}
				if !m.memoryLoading {
					m.memoryContent = v
				}
			})
			ui.Watch(func() string {
				m.drawerRev.Track()
				return m.memoryContent
			}, func(v, _ string) {
				if memSig.Peek() != v {
					memSig.Set(v)
				}
			})

			scopeSig := m.bindSettingsSegmented(func() int {
				if m.memoryScope == assistant.MemoryProject {
					return 1
				}
				return 0
			}, func(idx int) {
				next := assistant.MemoryGlobal
				if idx == 1 {
					next = assistant.MemoryProject
				}
				if m.memoryScope != next {
					m.loadMemoryAsync(next)
				}
			})

			ui.Column().Key("as_cfg_mem_editor").Style(
				s.Width(s.Fill),
				s.Padding(10, 12),
				s.Gap(8),
				s.Radius(10),
				s.Background(p.SurfaceSub),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
			).Children(func() {
				seg := uikit.RenderSegmented(p, scopeSig, "Global · MEMORY.md", tr("workdir")+" · MEMORY.md")
				seg.Key("as_cfg_mem_scope_seg")
				styleSettingsSegmented(p, seg, 2)

				ui.Box().Style(
					s.Width(s.Fill),
					s.Height(p.FS(96)),
					s.Padding(8, 10),
					s.Radius(8),
					s.Background(p.Input),
					s.BorderWidth(1),
					s.BorderColor(p.Border),
					s.Overflow(s.Clip),
				).Children(func() {
					ta := ui.TextAreaBase(memSig).Placeholder("MEMORY.md")
					ta.Key("as_cfg_mem_text").Label(tr("dsh_memory_title")).Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.FontSize(p.FS(11.5)),
						s.Font(p.Mono()),
						s.TextColor(p.Text),
					)
				})

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(func() string {
						m.drawerRev.Track()
						if m.memoryLoading {
							return tr("loading")
						}
						return uikit.TruncateText(m.maskPath(m.memoryPath), 44)
					}).Style(
						s.FontSize(p.FS(10)),
						s.Font(p.Mono()),
						s.TextColor(p.TextMuted),
						s.Grow(1),
						s.MinWidth(0),
						s.SingleLine(true),
					).Direction(ui.LeftToRight)
					ui.DynamicOn(func() bool {
						m.drawerRev.Track()
						return m.memoryLoading || m.memorySaving
					}, func(disabled bool) {
						saveBtn := ui.ButtonBase().Key("pa-as_cfg_mem_save").Style(
							s.MinHeight(30),
							s.Padding(5, 12),
							s.Align(s.Center),
							s.Gap(6),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
							uikit.ControlMotion,
						).Label(tr("save")).Disabled(disabled)
						uikit.StylePrimaryButton(saveBtn, p, false, false)
						if disabled {
							saveBtn.Style(s.Opacity(0.55), s.Cursor(s.CursorDefault))
						}
						saveBtn.Children(func() {
							ui.Icon(uikit.IconSave).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.AccentText), s.NoShrink(true))
							ui.Text(tr("save")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.AccentText), s.SingleLine(true))
						})
						if !disabled {
							saveBtn.OnClick(uikit.Action(func() {
								m.saveMemoryAsync(memSig.Peek())
							}))
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderSystemPromptSection(p uikit.Palette) {
	sysSig := ui.NewSignal(m.settings.SystemPrompt)
	firstSync := true
	ui.Watch(sysSig.Get, func(v, _ string) {
		if firstSync {
			firstSync = false
			return
		}
		if m.settings.SystemPrompt == v {
			return
		}
		m.settings.SystemPrompt = v
		m.saveSettingsDebounced()
	})
	ui.Watch(func() string {
		m.drawerRev.Track()
		return m.settings.SystemPrompt
	}, func(v, _ string) {
		if sysSig.Peek() != v {
			sysSig.Set(v)
		}
	})
	m.syncSysPrompt = func() {
		v := sysSig.Peek()
		if m.settings.SystemPrompt != v {
			m.settings.SystemPrompt = v
			m.saveSettingsDebounced()
		}
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(4.5)).Children(func() {
		uikit.RenderFieldLabel(p, tr("cfg_system_prompt"), "")
		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(p.FS(72)),
			s.Padding(8, 10),
			s.Radius(9),
			s.Background(p.Input),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
			s.Overflow(s.Clip),
		).Children(func() {
			ta := ui.TextAreaBase(sysSig).Placeholder(tr("cfg_system_placeholder"))
			ta.Key("as_cfg_sysprompt").Label(tr("cfg_system_placeholder")).Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.FontSize(p.FS(12)),
				s.TextColor(p.Text),
			)
		})
	})
}
