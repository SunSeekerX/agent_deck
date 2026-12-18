package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type localTemplatesModalState struct {
	Open            bool
	Tab             int // 0=客户端接入模板, 1=服务端参考配置
	EngineID        string
	TargetAgentID   string
	AgentKey        string
	BaseURL         string
	Model           string
	APIKey          string
	ContextText     string
	MaxOutText      string
	ReasoningEffort string
	SingleSlotSafe  bool
	ProfileName     string
	Note            string
	BackupCurrent   bool
	ApplyNow        bool
	ErrMsg          string
}

var (
	localTemplateContextPresets = []int{32768, 65536, 131072, 262144}
	localTemplateEffortOptions  = []string{"off", "low", "medium", "high"}
)

// OpenLocalTemplatesModal 打开本地模型配置模板库弹窗（支持指定预选 Agent 与本地推理引擎）。
func (m *Module) OpenLocalTemplatesModal(agentKey, engineID string) {
	if strings.TrimSpace(engineID) == "" {
		engineID = "strata"
	}
	targetID := "claude"
	resolvedAgentKey := ""

	if k := strings.TrimSpace(agentKey); k != "" {
		if ag, _, ok := m.findAgentByKey(k); ok {
			targetID = canonicalLocalTemplateTarget(ag.Spec.ID)
			if registry.LocalClientTargetCanClone(targetID) {
				resolvedAgentKey = ag.Key
			}
		}
	} else if ag, ok := m.pickLocalCloneAgentForTarget(targetID); ok {
		resolvedAgentKey = ag.Key
	} else if ag, ok := m.pickLocalCloneAgentForTarget("codex"); ok {
		targetID = "codex"
		resolvedAgentKey = ag.Key
	}

	def := registry.DefaultLocalTemplateParams(engineID, targetID)
	eng, _ := registry.FindLocalEngineSpec(def.EngineID)

	m.localTplModal = localTemplatesModalState{
		Open:            true,
		Tab:             0,
		EngineID:        def.EngineID,
		TargetAgentID:   targetID,
		AgentKey:        resolvedAgentKey,
		BaseURL:         def.BaseURL,
		Model:           def.Model,
		APIKey:          def.APIKey,
		ContextText:     strconv.Itoa(def.ContextWindow),
		MaxOutText:      strconv.Itoa(def.MaxOutputTokens),
		ReasoningEffort: def.ReasoningEffort,
		SingleSlotSafe:  def.SingleSlotSafe,
		ProfileName:     fmt.Sprintf("%s - %s", eng.Vendor, def.Model),
		Note:            i18n.Tf("t_local_tpl_default_note", i18n.Args{"engine": eng.Vendor}),
		BackupCurrent:   true,
		ApplyNow:        true,
	}
	m.trackFeature(telemetry.CategoryClick, "agents.local_templates.open", string(host.ModuleAgents), map[string]string{
		"engine": def.EngineID,
		"target": targetID,
	})
	m.bumpModal()
}

func canonicalLocalTemplateTarget(specID string) string {
	switch strings.ToLower(strings.TrimSpace(specID)) {
	case "claude":
		return "claude"
	case "codex", "codex_desktop":
		return "codex"
	case "opencode":
		return "opencode"
	case "cline", "roo", "roocode", "roo_code":
		return "cline"
	default:
		return "openai_generic"
	}
}

func (m *Module) cloneableAgentsForLocalTarget(targetID string) []registry.DiscoveredAgent {
	want := canonicalLocalTemplateTarget(targetID)
	if !registry.LocalClientTargetCanClone(want) {
		return nil
	}
	out := make([]registry.DiscoveredAgent, 0, 4)
	for _, ag := range m.agents {
		if !ag.Installed || isAgentRemoteSFTP(ag) {
			continue
		}
		if len(registry.ProfileTargetFiles(ag)) == 0 {
			continue
		}
		if canonicalLocalTemplateTarget(ag.Spec.ID) == want {
			out = append(out, ag)
		}
	}
	return out
}

func (m *Module) pickLocalCloneAgentForTarget(targetID string) (registry.DiscoveredAgent, bool) {
	list := m.cloneableAgentsForLocalTarget(targetID)
	if len(list) == 0 {
		return registry.DiscoveredAgent{}, false
	}
	return list[0], true
}

func (m *Module) selectLocalTemplateEngine(engineID string) {
	lm := &m.localTplModal
	def := registry.DefaultLocalTemplateParams(engineID, lm.TargetAgentID)
	eng, _ := registry.FindLocalEngineSpec(def.EngineID)
	lm.EngineID = def.EngineID
	lm.BaseURL = def.BaseURL
	lm.Model = def.Model
	lm.APIKey = def.APIKey
	lm.ContextText = strconv.Itoa(def.ContextWindow)
	lm.MaxOutText = strconv.Itoa(def.MaxOutputTokens)
	lm.SingleSlotSafe = def.SingleSlotSafe
	lm.ProfileName = fmt.Sprintf("%s - %s", eng.Vendor, def.Model)
	lm.Note = i18n.Tf("t_local_tpl_default_note", i18n.Args{"engine": eng.Vendor})
	lm.ErrMsg = ""
	m.bumpModal()
}

func (m *Module) selectLocalTemplateTarget(targetID string) {
	lm := &m.localTplModal
	norm := canonicalLocalTemplateTarget(targetID)
	lm.TargetAgentID = norm
	def := registry.DefaultLocalTemplateParams(lm.EngineID, norm)
	// 自动对齐 Anthropic 不带 /v1 与 OpenAI/Responses 带 /v1 的地址差异
	if strings.TrimSpace(lm.BaseURL) == "" {
		lm.BaseURL = def.BaseURL
	} else if norm == "claude" {
		u := strings.TrimRight(strings.TrimSpace(lm.BaseURL), "/")
		if strings.HasSuffix(strings.ToLower(u), "/v1") {
			lm.BaseURL = strings.TrimRight(u[:len(u)-3], "/")
		}
	} else {
		u := strings.TrimRight(strings.TrimSpace(lm.BaseURL), "/")
		if u != "" && !strings.HasSuffix(strings.ToLower(u), "/v1") && !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(u, "http://"), "https://"), "/") {
			lm.BaseURL = u + "/v1"
		}
	}
	if ag, ok := m.pickLocalCloneAgentForTarget(norm); ok {
		lm.AgentKey = ag.Key
	} else {
		lm.AgentKey = ""
	}
	lm.ErrMsg = ""
	m.bumpModal()
}

func (m *Module) currentLocalTemplateParams() registry.LocalTemplateParams {
	lm := &m.localTplModal
	ctxVal, _ := strconv.Atoi(strings.TrimSpace(lm.ContextText))
	maxOutVal, _ := strconv.Atoi(strings.TrimSpace(lm.MaxOutText))
	return registry.NormalizeLocalTemplateParams(registry.LocalTemplateParams{
		EngineID:        lm.EngineID,
		AgentID:         lm.TargetAgentID,
		BaseURL:         lm.BaseURL,
		Model:           lm.Model,
		APIKey:          lm.APIKey,
		ContextWindow:   ctxVal,
		MaxOutputTokens: maxOutVal,
		ReasoningEffort: lm.ReasoningEffort,
		SingleSlotSafe:  lm.SingleSlotSafe,
	})
}

func localTemplateTargetLabel(targetID string) string {
	switch canonicalLocalTemplateTarget(targetID) {
	case "claude":
		return i18n.T("t_local_tpl_target_claude")
	case "codex":
		return i18n.T("t_local_tpl_target_codex")
	case "opencode":
		return i18n.T("t_local_tpl_target_opencode")
	case "cline":
		return i18n.T("t_local_tpl_target_cline")
	default:
		return i18n.T("t_local_tpl_target_generic")
	}
}

func (m *Module) commitLocalTemplateClone() {
	lm := &m.localTplModal
	if !registry.LocalClientTargetCanClone(lm.TargetAgentID) {
		lm.ErrMsg = i18n.T("t_local_tpl_clone_copy_only")
		m.bumpModal()
		return
	}
	params := m.currentLocalTemplateParams()
	if strings.TrimSpace(params.BaseURL) == "" {
		lm.ErrMsg = i18n.T("t_local_tpl_err_base_url")
		m.bumpModal()
		return
	}
	if strings.TrimSpace(params.Model) == "" {
		lm.ErrMsg = i18n.T("t_local_tpl_err_model")
		m.bumpModal()
		return
	}
	ag, _, ok := m.findAgentByKey(lm.AgentKey)
	if !ok {
		if picked, found := m.pickLocalCloneAgentForTarget(lm.TargetAgentID); found {
			ag = picked
			ok = true
		}
	}
	if !ok {
		lm.ErrMsg = i18n.T("t_local_tpl_err_no_agent")
		m.bumpModal()
		return
	}
	if isAgentRemoteSFTP(ag) || len(registry.ProfileTargetFiles(ag)) == 0 {
		lm.ErrMsg = i18n.T("t_local_tpl_err_unsupported_agent")
		m.bumpModal()
		return
	}

	eng, _ := registry.FindLocalEngineSpec(params.EngineID)
	name := strings.TrimSpace(lm.ProfileName)
	if name == "" {
		name = fmt.Sprintf("%s - %s", eng.Vendor, params.Model)
	}
	note := strings.TrimSpace(lm.Note)
	backupCurrent := lm.BackupCurrent
	applyNow := lm.ApplyNow

	// 演示模式直接内存合成
	if m.isDemo() {
		now := time.Now().UTC()
		tpl := registry.RenderLocalClientTemplate(params)
		targets := registry.ProfileTargetFiles(ag)
		files := make([]registry.ConfigProfileFile, 0, len(targets))
		for i, f := range targets {
			content := m.demoFiles[f.AbsPath]
			if i == 0 {
				content = tpl.Snippet
			}
			files = append(files, registry.ConfigProfileFile{
				Role: f.Spec.Role, Label: f.Spec.Label, RelPath: f.Spec.RelPath, Format: f.Format, Exists: true, Content: content,
			})
		}
		prof := registry.ConfigProfile{
			ID:          fmt.Sprintf("demo-local-tpl-%d", now.UnixNano()),
			AgentID:     ag.Spec.ID,
			AgentName:   ag.Spec.Name,
			EnvID:       ag.Env.ID,
			EnvLabel:    ag.Env.Label,
			Name:        name,
			Note:        note,
			Kind:        "custom",
			Model:       params.Model,
			BaseURL:     params.BaseURL,
			AuthSummary: uikit.MaskSecret(params.APIKey),
			Fingerprint: registry.ComputeConfigFilesFingerprint(files),
			SavedAt:     now,
			UpdatedAt:   now,
			LastUsedAt:  now,
			Files:       files,
		}
		m.configProfiles = append([]registry.ConfigProfile{prof}, m.configProfiles...)
		lm.Open = false
		if applyNow {
			m.switchConfigProfileAsync(ag, prof)
		} else {
			m.syncAgentActiveProfilesLocked()
			m.syncEditorActiveProfileLinkLocked(ag.Key)
			m.publishAgentsRefreshed()
			m.toast(i18n.T("t_local_tpl_toast_cloned"), ag.Spec.Name+" - "+name, "success")
		}
		m.bumpModal()
		return
	}

	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxKeep := m.cfg().EffectiveMaxSnapshots()
	lm.Open = false
	m.bumpModal()

	runBg := func(fn func()) {
		if m.disableDesktop() {
			fn()
		} else {
			go fn()
		}
	}

	runBg(func() {
		if backupCurrent {
			existingList, _ := registry.ListConfigProfiles(dataDir)
			if registry.MatchActiveConfigProfile(ag, existingList) == nil {
				bakName := firstNonEmpty(registry.SuggestProfileName(ag), i18n.T("t_profiles_backup_auto_name"))
				_, _ = registry.CaptureCurrentConfigProfile(dataDir, ag, bakName, "")
			}
		}
		prof, err := registry.CreateLocalTemplateProfile(dataDir, ag, params, name, note)
		var applied profileDiskApplyOutcome
		if err == nil && applyNow {
			applied, err = m.applyProfileToDiskBg(dataDir, snapDir, maxKeep, prof, ag)
		}
		list, _ := registry.ListConfigProfiles(dataDir)
		m.updateUI(func() {
			if list != nil {
				m.configProfiles = list
			}
			if err != nil {
				m.toast(i18n.T("t_local_tpl_toast_clone_failed"), i18n.FormatError(err), "error")
				m.syncAgentActiveProfilesLocked()
				m.bumpList()
				m.bumpEditor()
				return
			}
			if applied.switchRes != nil {
				m.commitAppliedProfileOutcomeLocked(ag, applied)
			}
			m.syncAgentActiveProfilesLocked()
			m.syncEditorActiveProfileLinkLocked(ag.Key)
			m.publishAgentsRefreshed()
			m.bumpList()
			m.bumpEditor()
			if applied.switchRes != nil {
				m.toast(i18n.T("t_local_tpl_toast_cloned_applied"), ag.Spec.Name+" - "+prof.Name, "success")
				if applied.reloadPlan != nil {
					m.PromptClientReload(*applied.reloadPlan)
				}
			} else {
				m.toast(i18n.T("t_local_tpl_toast_cloned"), ag.Spec.Name+" - "+prof.Name, "success")
			}
		})
	})
}

type localTplFormKey struct {
	modalRev        uint64
	tab             int
	engineID        string
	targetAgentID   string
	agentKey        string
	reasoningEffort string
	singleSlotSafe  bool
	backupCurrent   bool
	applyNow        bool
	errMsg          string
	privacyMask     bool
}

type localTplPreviewKey struct {
	previewRev      uint64
	modalRev        uint64
	tab             int
	engineID        string
	targetAgentID   string
	baseURL         string
	model           string
	apiKey          string
	contextText     string
	maxOutText      string
	reasoningEffort string
	singleSlotSafe  bool
	privacyMask     bool
}

func (m *Module) renderLocalTemplatesModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.localTplModal.Open
	}, func() {
		ui.Overlay(func() {
			lm := &m.localTplModal
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("agents_local_templates_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					lm.Open = false
				}),
			})

			back := ui.Box().Key("ltpl-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(37), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 37)

			ui.Column().Key("ltpl-center-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(38), uikit.EditorModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("ltpl-panel").Selectable().Style(
					s.Width(m.coreModalWidthFunc(820, 48)), s.MaxWidth(s.Percent(100)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 720, 24)), s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_local_tpl_modal_title"))
				styleAgentDialog(panel, p, 13)
				mask.BindPanel(panel)

				panel.Children(func() {
					// 顶部标题栏静态挂载
					ui.Row().Style(
						s.Padding(12, 16), s.Gap(8), s.Align(s.Center),
						s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(i18n.T("t_local_tpl_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							ui.Text(i18n.T("t_local_tpl_modal_subtitle")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
						})
						ui.DynamicOn(func() bool {
							m.modalRev.Track()
							return m.privacyMask()
						}, func(pm bool) {
							uikit.RenderPrivacyToggleButton(p, "ltpl-privacy", pm, true, func() {
								m.togglePrivacyMask()
							})
						})
						uikit.RenderIconButton(p, "ltpl-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							lm.Open = false
							m.bumpModal()
						})
					})

					// ScrollView 挂载在 DynamicOn 外，编辑和切换时永不跳回顶部
					ui.ScrollView().Key("ltpl-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						// 表单区仅响应结构变更（切引擎/目标/Tab/选项），键入文本仅刷新下方预览区，输入框绝不重建失焦
						ui.DynamicOn(func() localTplFormKey {
							m.modalRev.Track()
							return localTplFormKey{
								modalRev:        m.modalRev.Peek(),
								tab:             lm.Tab,
								engineID:        lm.EngineID,
								targetAgentID:   lm.TargetAgentID,
								agentKey:        lm.AgentKey,
								reasoningEffort: lm.ReasoningEffort,
								singleSlotSafe:  lm.SingleSlotSafe,
								backupCurrent:   lm.BackupCurrent,
								applyNow:        lm.ApplyNow,
								errMsg:          lm.ErrMsg,
								privacyMask:     m.privacyMask(),
							}
						}, func(_ localTplFormKey) {
							engines := registry.LocalEngineSpecs()
							curEng, _ := registry.FindLocalEngineSpec(lm.EngineID)
							canCloneTarget := registry.LocalClientTargetCanClone(lm.TargetAgentID)

							bumpPreview := func(_ string) { m.localTplPreviewRev.Bump() }
							baseURLSig := uikit.BindString(&lm.BaseURL, bumpPreview)
							modelSig := uikit.BindString(&lm.Model, bumpPreview)
							apiKeySig := uikit.BindString(&lm.APIKey, bumpPreview)
							ctxSig := uikit.BindString(&lm.ContextText, bumpPreview)
							maxOutSig := uikit.BindString(&lm.MaxOutText, bumpPreview)

							ui.Column().Style(s.Padding(14, 16), s.Gap(12)).Children(func() {
								// 1. 本地推理引擎选择条
								ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_local_tpl_engine_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf(":%d", curEng.DefaultPort))
										ui.Text(i18n.T(curEng.DescKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
									})
									ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
										for _, eng := range engines {
											engCopy := eng
											uikit.RenderToggleChip(p, "ltpl-eng-"+engCopy.ID, i18n.T(engCopy.NameKey), lm.EngineID == engCopy.ID, func() {
												m.selectLocalTemplateEngine(engCopy.ID)
											})
										}
									})
								})

								// 2. 双视图切换：客户端接入模板 vs 服务端参考配置
								tabSig := uikit.BindInt(&lm.Tab, func(_ int) { m.bumpModal() })
								uikit.RenderSegmented(p, tabSig,
									i18n.T("t_local_tpl_tab_client"),
									i18n.T("t_local_tpl_tab_server"),
								).Key("ltpl-tab")

								if lm.ErrMsg != "" {
									ui.Text(lm.ErrMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
								}

								// 3. 共享参数编辑卡片（键入时仅实时更新预览块，绝不重建输入框）
								ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
									if lm.Tab == 0 {
										ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
											ui.Text(i18n.T("t_local_tpl_target_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
											for _, tid := range registry.LocalClientTargetIDs() {
												tCopy := tid
												uikit.RenderToggleChip(p, "ltpl-tgt-"+tCopy, localTemplateTargetLabel(tCopy), lm.TargetAgentID == tCopy, func() {
													m.selectLocalTemplateTarget(tCopy)
												})
											}
										})
									}

									ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_base_url"), "")
											renderStyledInputSigPassword(p, "ltpl-baseurl", baseURLSig, "http://127.0.0.1:8080/v1", i18n.T("t_local_tpl_field_base_url"), func() bool {
												m.modalRev.Track()
												return m.privacyMask() && privacy.IsPrivateEndpoint(baseURLSig.Get())
											})
										})
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_model"), "")
											renderStyledInputSig(p, "ltpl-model", modelSig, curEng.DefaultModel, i18n.T("t_local_tpl_field_model"), false)
										})
									})

									ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_token"), "")
											renderStyledInputSigPassword(p, "ltpl-token", apiKeySig, curEng.DefaultToken, i18n.T("t_local_tpl_field_token"), func() bool {
												m.modalRev.Track()
												return m.privacyMask() && strings.TrimSpace(apiKeySig.Get()) != ""
											})
										})
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_context"), "")
											ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
												ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
													renderStyledInputSig(p, "ltpl-ctx", ctxSig, "262144", i18n.T("t_local_tpl_field_context"), false)
												})
												ui.DynamicOn(func() string {
													m.localTplPreviewRev.Track()
													return lm.ContextText
												}, func(_ string) {
													curCtx := m.currentLocalTemplateParams().ContextWindow
													ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
														for _, presetCtx := range localTemplateContextPresets {
															cCopy := presetCtx
															lbl := fmt.Sprintf("%dK", cCopy/1024)
															uikit.RenderToggleChip(p, "ltpl-ctx-"+lbl, lbl, curCtx == cCopy, func() {
																lm.ContextText = strconv.Itoa(cCopy)
																maxOut := max(4096, cCopy/8)
																if maxOut > 32768 {
																	maxOut = 32768
																}
																lm.MaxOutText = strconv.Itoa(maxOut)
																ctxSig.Set(lm.ContextText)
																maxOutSig.Set(lm.MaxOutText)
																m.localTplPreviewRev.Bump()
															})
														}
													})
												})
											})
										})
									})

									ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Column().Style(s.Width(130), s.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_max_out"), "")
											renderStyledInputSig(p, "ltpl-maxout", maxOutSig, "32768", i18n.T("t_local_tpl_field_max_out"), false)
										})
										ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_effort"), "")
											curEffort := m.currentLocalTemplateParams().ReasoningEffort
											ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
												for _, eff := range localTemplateEffortOptions {
													eCopy := eff
													uikit.RenderToggleChip(p, "ltpl-eff-"+eCopy, eCopy, curEffort == eCopy, func() {
														lm.ReasoningEffort = eCopy
														m.bumpModal()
													})
												}
											})
										})
									})

									if lm.Tab == 0 {
										renderModalCheckboxRow(p, "ltpl-single-slot", i18n.T("t_local_tpl_opt_single_slot"), lm.SingleSlotSafe, func() {
											lm.SingleSlotSafe = !lm.SingleSlotSafe
											m.bumpModal()
										})
									}
								})

								// 4. 实时预览区（独立细粒度 DynamicOn：响应任意输入变化且不影响上方输入框焦点）
								ui.DynamicOn(func() localTplPreviewKey {
									m.localTplPreviewRev.Track()
									m.modalRev.Track()
									return localTplPreviewKey{
										previewRev:      m.localTplPreviewRev.Peek(),
										modalRev:        m.modalRev.Peek(),
										tab:             lm.Tab,
										engineID:        lm.EngineID,
										targetAgentID:   lm.TargetAgentID,
										baseURL:         lm.BaseURL,
										model:           lm.Model,
										apiKey:          lm.APIKey,
										contextText:     lm.ContextText,
										maxOutText:      lm.MaxOutText,
										reasoningEffort: lm.ReasoningEffort,
										singleSlotSafe:  lm.SingleSlotSafe,
										privacyMask:     m.privacyMask(),
									}
								}, func(_ localTplPreviewKey) {
									params := m.currentLocalTemplateParams()
									if lm.Tab == 0 {
										clientTpl := registry.RenderLocalClientTemplate(params)
										ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
											if len(clientTpl.TipKeys) > 0 {
												ui.Column().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(4), s.Radius(8), s.Background(p.AccentSoft.Alpha(0.45)), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
													ui.Text(i18n.T("t_local_tpl_tips_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent))
													for _, tk := range clientTpl.TipKeys {
														ui.Text("- "+i18n.T(tk)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
													}
												})
											}
											m.renderLocalTemplateCodeBlock(p, "ltpl-client-code", clientTpl.FilePathHint, strings.ToUpper(string(clientTpl.Format)), clientTpl.Snippet, i18n.T("t_local_tpl_btn_copy_snippet"))
										})
									} else {
										serverTpl := registry.RenderLocalServerTemplate(params)
										ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
											if len(serverTpl.HighlightTipKeys) > 0 {
												ui.Column().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(4), s.Radius(8), s.Background(p.AccentSoft.Alpha(0.45)), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
													ui.Text(i18n.T("t_local_tpl_srv_tips_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent))
													for _, tk := range serverTpl.HighlightTipKeys {
														ui.Text("- "+i18n.T(tk)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
													}
												})
											}
											m.renderLocalTemplateCodeBlock(p, "ltpl-srv-cfg", serverTpl.ConfigFileHint, strings.ToUpper(string(serverTpl.ConfigFormat)), serverTpl.ConfigSnippet, i18n.T("t_local_tpl_btn_copy_srv_cfg"))
											m.renderLocalTemplateCodeBlock(p, "ltpl-srv-cmd", i18n.T(serverTpl.LaunchTitleKey), serverTpl.LaunchFormat, serverTpl.LaunchCommand, i18n.T("t_local_tpl_btn_copy_srv_cmd"))
										})
									}
								})

								// 5. 克隆为独立配置方案区（仅对支持与预览一致文件级克隆的目标开放）
								if lm.Tab == 0 {
									cloneAgents := m.cloneableAgentsForLocalTarget(lm.TargetAgentID)
									ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
											ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
											ui.Text(i18n.T("t_local_tpl_clone_section_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										})
										if !canCloneTarget {
											ui.Text(i18n.T("t_local_tpl_clone_copy_only")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
										} else if len(cloneAgents) == 0 {
											ui.Text(i18n.T("t_local_tpl_clone_no_installed")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
										} else {
											if len(cloneAgents) > 1 {
												ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
													ui.Text(i18n.T("t_local_tpl_clone_env_label")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
													for _, cand := range cloneAgents {
														cCopy := cand
														lbl := cCopy.Spec.Name + " (" + m.maskEnvLabel(cCopy.Env.Label) + ")"
														uikit.RenderToggleChip(p, "ltpl-ag-"+cCopy.Key, lbl, lm.AgentKey == cCopy.Key, func() {
															lm.AgentKey = cCopy.Key
															m.bumpModal()
														})
													}
												})
											}
											ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
												ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
													uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_profile_name"), "")
													uikit.RenderStyledInput(p, "ltpl-prof-name", &lm.ProfileName, i18n.T("t_local_tpl_profile_name_ph"), i18n.T("t_local_tpl_field_profile_name"), false)
												})
												ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
													uikit.RenderFieldLabel(p, i18n.T("t_local_tpl_field_note"), "")
													uikit.RenderStyledInput(p, "ltpl-prof-note", &lm.Note, i18n.T("t_local_tpl_note_ph"), i18n.T("t_local_tpl_field_note"), false)
												})
											})
											renderModalCheckboxRow(p, "ltpl-bak", i18n.T("t_local_tpl_opt_backup_current"), lm.BackupCurrent, func() {
												lm.BackupCurrent = !lm.BackupCurrent
												m.bumpModal()
											})
											renderModalCheckboxRow(p, "ltpl-apply", i18n.T("t_local_tpl_opt_apply_now"), lm.ApplyNow, func() {
												lm.ApplyNow = !lm.ApplyNow
												m.bumpModal()
											})
										}
									})
								}
							})
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					// 底部操作栏（复制按钮点击时动态读取最新参数，不随输入重建）
					ui.DynamicOn(func() localTplFormKey {
						m.modalRev.Track()
						return localTplFormKey{
							modalRev:      m.modalRev.Peek(),
							tab:           lm.Tab,
							engineID:      lm.EngineID,
							targetAgentID: lm.TargetAgentID,
							agentKey:      lm.AgentKey,
							applyNow:      lm.ApplyNow,
						}
					}, func(_ localTplFormKey) {
						canCloneTarget := registry.LocalClientTargetCanClone(lm.TargetAgentID)
						cloneAgents := m.cloneableAgentsForLocalTarget(lm.TargetAgentID)

						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.NoShrink(true)).Children(func() {
							if lm.Tab == 0 {
								uikit.RenderPillButton(p, "ltpl-foot-copy", uikit.IconCopy, i18n.T("t_local_tpl_btn_copy_snippet"), false, func() {
									tpl := registry.RenderLocalClientTemplate(m.currentLocalTemplateParams())
									m.copyTextToClipboard(i18n.T("t_local_tpl_copy_label"), tpl.Snippet)
								})
							} else {
								uikit.RenderPillButton(p, "ltpl-foot-copy-cfg", uikit.IconCopy, i18n.T("t_local_tpl_btn_copy_srv_cfg"), false, func() {
									tpl := registry.RenderLocalServerTemplate(m.currentLocalTemplateParams())
									m.copyTextToClipboard(i18n.T("t_local_tpl_srv_cfg_copy_label"), tpl.ConfigSnippet)
								})
								uikit.RenderPillButton(p, "ltpl-foot-copy-cmd", uikit.IconTerminal, i18n.T("t_local_tpl_btn_copy_srv_cmd"), false, func() {
									tpl := registry.RenderLocalServerTemplate(m.currentLocalTemplateParams())
									m.copyTextToClipboard(i18n.T("t_local_tpl_srv_cmd_copy_label"), tpl.LaunchCommand)
								})
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "ltpl-foot-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								lm.Open = false
								m.bumpModal()
							})
							if lm.Tab == 0 && canCloneTarget && len(cloneAgents) > 0 {
								primaryLbl := i18n.T("t_local_tpl_btn_clone_save")
								if lm.ApplyNow {
									primaryLbl = i18n.T("t_local_tpl_btn_clone_apply")
								}
								uikit.RenderPrimaryAction(p, "ltpl-foot-clone", uikit.IconCheck, primaryLbl, func() {
									m.commitLocalTemplateClone()
								})
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderLocalTemplateCodeBlock(p uikit.Palette, key, title, formatBadge, code, copyBtnLabel string) {
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip),
	).Children(func() {
		ui.Row().Style(
			s.Padding(7, 11), s.Gap(8), s.Align(s.Center),
			s.Background(p.SurfaceSub), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Divider),
		).Children(func() {
			ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(m.maskPath(title)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			uikit.RenderTinyTag(p, p.Card, p.TextMuted, formatBadge)
			uikit.RenderPillButton(p, key+"-copy", uikit.IconCopy, copyBtnLabel, false, func() {
				m.copyTextToClipboard(title, code)
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12)).Direction(ui.LeftToRight).Children(func() {
			ui.Text(m.maskConfigText(strings.TrimRight(code, "\n"))).Style(
				s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
				s.TextColor(p.Text), s.LineHeight(1.45),
			)
		})
	})
}
