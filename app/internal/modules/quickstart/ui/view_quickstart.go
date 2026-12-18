package ui

import (
	"fmt"
	"math"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/modules/quickstart/model_fetch"
	"agent_deck/internal/modules/quickstart/relay_dir"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type quickstartHeaderKey struct {
	stepRev         uint64
	step            int
	protocolRegDone bool
	privacyMask     bool
}

type quickstartBodyKey struct {
	stepRev                  uint64
	step                     int
	targetID                 string
	targetCategory           string
	envID                    string
	syncVSCode               bool
	doctorBusy               bool
	doctorFixing             bool
	doctorScanned            bool
	doctorSeq                uint64
	doctorNote               string
	doctorCheckCnt           int
	selectedConflictCnt      int
	preferChinaMirror        bool
	installCheckedUnix       int64
	lookPathFound            bool
	step4CompactExpanded     bool
	relayTierFilter          string
	selectedRelayID          string
	selectedLineURL          string
	lineProbing              bool
	lineSeq                  uint64
	lineResCnt               int
	showAPIKey               bool
	showAdvanced             bool
	claudeAuthMode           string
	disableClaude1M          bool
	codexReasoning           string
	codexContextWindow       string
	codexContextWindowEdited bool
	codexSandbox             string
	codexApproval            string
	codexWinSandbox          string
	model                    string
	fastModel                string
	codexModel               string
	geminiModel              string
	fetchingModels           bool
	fetchSeq                 uint64
	fetchResPtr              *modelfetch.FetchResult
	fetchErr                 string
	includeNonChat           bool
	modelsExpanded           bool
	inspectResPtr            *modelfetch.KeyInspectResult
	selectedGroup            string
	useAccRoute              bool
	saving                   bool
	draftRev                 uint64
	saveGen                  uint64
	savedDraftValid          bool
	saveResPtr               *registry.QuickstartApplyResult
	reloadPlanPtr            *registry.ClientReloadPlan
	saveErr                  string
	probing                  bool
	probeSeq                 uint64
	probeResPtr              *modelfetch.ProbeResult
	relayTotalCnt            int
	privacyMask              bool
}

type quickstartDockKey struct {
	stepRev     uint64
	step        int
	envID       string
	targetID    string
	saving      bool
	doctorBusy  bool
	privacyMask bool
}

func (m *Module) makeQuickstartBodyKey() quickstartBodyKey {
	m.stepRev.Track()
	qs := &m.state
	relayTotal := 0
	if m.relayDir != nil {
		relayTotal = m.relayDir.Status(m.cfg().RelayDir.FeedURL).TotalCount
	}
	return quickstartBodyKey{
		stepRev:                  m.stepRev.Peek(),
		step:                     qs.Step,
		targetID:                 qs.TargetID,
		targetCategory:           qs.TargetCategory,
		envID:                    qs.EnvID,
		syncVSCode:               qs.SyncVSCodePlugin,
		doctorBusy:               qs.DoctorBusy,
		doctorFixing:             qs.DoctorFixing,
		doctorScanned:            qs.DoctorScanned,
		doctorSeq:                qs.DoctorSeq,
		doctorNote:               qs.DoctorNote,
		doctorCheckCnt:           len(qs.Doctor.Checks),
		selectedConflictCnt:      len(qs.SelectedConflictKeys),
		preferChinaMirror:        qs.PreferChinaMirror,
		installCheckedUnix:       qs.InstallCheckedAt.UnixNano(),
		lookPathFound:            qs.lookPathCacheFound,
		step4CompactExpanded:     qs.Step4CompactRelaysExpanded,
		relayTierFilter:          qs.RelayTierFilter,
		selectedRelayID:          qs.SelectedRelayID,
		selectedLineURL:          qs.SelectedLineURL,
		lineProbing:              qs.LineProbing,
		lineSeq:                  qs.LineSeq,
		lineResCnt:               len(qs.LineResults),
		showAPIKey:               qs.ShowAPIKey,
		showAdvanced:             qs.ShowAdvanced,
		claudeAuthMode:           qs.ClaudeAuthMode,
		disableClaude1M:          qs.DisableClaude1M,
		codexReasoning:           qs.CodexReasoning,
		codexContextWindow:       qs.CodexContextWindow,
		codexContextWindowEdited: qs.CodexContextWindowEdited,
		codexSandbox:             qs.CodexSandbox,
		codexApproval:            qs.CodexApproval,
		codexWinSandbox:          qs.CodexWindowsSandbox,
		model:                    qs.Model,
		fastModel:                qs.FastModel,
		codexModel:               qs.CodexModel,
		geminiModel:              qs.GeminiModel,
		fetchingModels:           qs.FetchingModels,
		fetchSeq:                 qs.FetchSeq,
		fetchResPtr:              qs.FetchResult,
		fetchErr:                 qs.FetchErr,
		includeNonChat:           qs.IncludeNonChat,
		modelsExpanded:           qs.ModelsExpanded,
		inspectResPtr:            qs.InspectResult,
		selectedGroup:            qs.SelectedGroup,
		useAccRoute:              qs.UseAccRoute,
		saving:                   qs.Saving,
		draftRev:                 qs.DraftRev,
		saveGen:                  qs.SaveGen,
		savedDraftValid:          qs.SavedDraftValid,
		saveResPtr:               qs.SaveResult,
		reloadPlanPtr:            qs.ReloadPlan,
		saveErr:                  qs.SaveErr,
		probing:                  qs.Probing,
		probeSeq:                 qs.ProbeSeq,
		probeResPtr:              qs.ProbeResult,
		relayTotalCnt:            relayTotal,
		privacyMask:              m.privacyMask(),
	}
}

// renderQuickstartModule 渲染 5 步新手快速引导主视图（三段式全高视口：顶部固定引导头 + 中间自适应主区 + 底部固定目标环境与步骤停靠坞）
func (m *Module) renderQuickstartModule(p uikit.Palette) {
	m.initQuickstartWorkspace()
	m.reconcileQuickstartEndpointEdits()
	qs := &m.state

	rootCol := ui.Column().Key("qs-root").Selectable().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	rootSize := rootCol.Size()
	ui.Watch(func() float32 { return rootSize.Get().Height }, func(h, _ float32) {
		if h > 0 {
			qs.LayoutRootH = h
		}
	})
	rootCol.Children(func() {
		// 1. 顶部固定区：紧凑页头 + 5 步横向导航进度条
		headerCol := ui.Column().Key("qs-header").Style(s.Width(s.Fill), s.Padding(10, 16, 6, 16), s.Gap(8), s.NoShrink(true))
		headerSize := headerCol.Size()
		ui.Watch(func() float32 { return headerSize.Get().Height }, func(h, _ float32) {
			if h > 0 {
				qs.LayoutHeaderH = h
			}
		})
		headerCol.Children(func() {
			ui.DynamicOn(func() quickstartHeaderKey {
				m.stepRev.Track()
				return quickstartHeaderKey{
					stepRev:         m.stepRev.Peek(),
					step:            qs.Step,
					protocolRegDone: qs.ProtocolRegDone,
					privacyMask:     m.privacyMask(),
				}
			}, func(_ quickstartHeaderKey) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					m.renderQuickstartHeader(p)
					m.renderQuickstartStepper(p)
				})
			})
		})

		// 2. 中间自适应主区：外层仅在切换步骤（1..5）时重建，各步骤内的 ScrollView / 分栏 / 搜索输入框均保持单次挂载永不弹回顶部
		ui.DynamicOn(func() int {
			m.stepRev.Track()
			return qs.Step
		}, func(step int) {
			m.reconcileQuickstartEndpointEdits()
			ui.Column().Key(fmt.Sprintf("qs-step-%d", step)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), uikit.PageEnterMotion).Children(func() {
				switch step {
				case 1:
					m.renderQuickstartStep1(p)
				case 2:
					m.renderQuickstartStep2(p)
				case 3:
					m.renderQuickstartStep3(p)
				case 4:
					m.renderQuickstartStep4(p)
				default:
					m.renderQuickstartStep5(p)
				}
			})
		})

		// 3. 底部固定停靠坞：全 5 步常驻目标运行环境切换 + 上/下一步导航
		ui.DynamicOn(func() quickstartDockKey {
			m.stepRev.Track()
			return quickstartDockKey{
				stepRev:     m.stepRev.Peek(),
				step:        qs.Step,
				envID:       qs.EnvID,
				targetID:    qs.TargetID,
				saving:      qs.Saving,
				doctorBusy:  qs.DoctorBusy,
				privacyMask: m.privacyMask(),
			}
		}, func(_ quickstartDockKey) {
			m.renderQuickstartBottomDock(p)
		})
	})
}

func (m *Module) renderQuickstartHeader(p uikit.Palette) {
	qs := &m.state
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
		ui.Spacer()
		uikit.RenderPrivacyToggleButton(p, "qs-privacy", m.privacyMask(), true, func() {
			m.togglePrivacyMask()
		})
		uikit.RenderPillButton(p, "qs-import-uri", uikit.IconLink, i18n.T("t_quickstart_btn_import_uri"), false, func() {
			qs.ImportModal.Open = true
			qs.ImportModal.ErrMsg = ""
			m.bumpModal()
		})

		uikit.RenderPillButton(p, "qs-sync-dir", uikit.IconGlobe, i18n.T("t_quickstart_btn_sync_dir"), false, func() {
			qs.SyncModal.Open = true
			qs.SyncModal.ErrMsg = ""
			if qs.SyncModal.FeedURLDraft == "" {
				qs.SyncModal.FeedURLDraft = m.cfg().RelayDir.FeedURL
			}
			m.bumpModal()
		})

		protoLbl := i18n.T("t_quickstart_btn_reg_proto")
		if qs.ProtocolRegDone {
			protoLbl = i18n.T("t_quickstart_btn_proto_ready")
		}
		uikit.RenderPillButton(p, "qs-reg-proto", uikit.IconShield, protoLbl, qs.ProtocolRegDone, func() {
			m.registerAgentDeckProtocolAction()
		})

	})
}

func (m *Module) renderQuickstartStepper(p uikit.Palette) {
	qs := &m.state
	steps := []struct {
		num      int
		labelKey string
	}{
		{1, "t_quickstart_step1_short"},
		{2, "t_quickstart_step2_short"},
		{3, "t_quickstart_step3_short"},
		{4, "t_quickstart_step4_short"},
		{5, "t_quickstart_step5_short"},
	}

	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		for idx, st := range steps {
			stCopy := st
			active := qs.Step == stCopy.num
			done := qs.Step > stCopy.num
			stepStyle := s.Hover(s.Background(p.SurfaceSub))
			if active {
				stepStyle = s.Background(p.AccentSoft)
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("qs-step-%d", stCopy.num)).Style(s.MinHeight(30), s.Padding(4, 10), s.Radius(8), s.Align(s.Center), s.Gap(6), s.NoShrink(true), s.Cursor(s.CursorPointer), stepStyle).Label(i18n.T(stCopy.labelKey))
			btn.Children(func() {
				numBg := p.SurfaceSub
				numFg := p.TextMuted
				if active {
					numBg = p.Accent
					numFg = p.AccentText
				} else if done {
					numBg = p.SuccessSoft
					numFg = p.Success
				}

				ui.Box().Style(uikit.SizeAttr(20, 20), s.Radius(99), s.Background(numBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {

					if done {

						ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), s.TextColor(numFg))
					} else {

						ui.Textf("%d", stCopy.num).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(numFg), s.SingleLine(true))
					}
				})
				fg := p.TextMuted
				fw := 500
				if active {
					fg = p.Accent
					fw = 700
				} else if done {
					fg = p.Text
					fw = 600
				}

				ui.Text(i18n.T(stCopy.labelKey)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(fw))), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(m.stepRev.Action(func() {
				qs.ShowAPIKey = false
				qs.Step = stCopy.num
				if stCopy.num == 2 && !qs.DoctorScanned && !qs.DoctorBusy {
					m.runQuickstartDoctorAsync(true)
				}
			}))
			if idx < len(steps)-1 {
				lineCol := p.Divider
				if qs.Step > stCopy.num {
					lineCol = p.Success.Alpha(0.45)
				}

				ui.Box().Style(s.Grow(1), s.MinWidth(14), s.Height(1.5), s.Radius(99), s.Background(lineCol))
			}
		}
	})
}

func (m *Module) renderQuickstartStep1(p uikit.Palette) {
	qs := &m.state
	targetSearchRev := ui.NewSignal[uint64](0)
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(10, 16)).Children(func() {
		card := ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
		uikit.StyleCard(card, p, false, false).Children(func() {
			// 卡片固定顶栏：标题、VS Code 插件同步选项、搜索与分类筛选

			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14, 10, 14), s.Gap(9), s.NoShrink(true), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(1)).Children(func() {

						ui.Text(i18n.T("t_quickstart_step1_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

						ui.Text(i18n.T("t_quickstart_step1_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
					// Claude Code / 通用模式附带 VS Code 插件同步开关，紧随目标选择不占列表高度
					ui.DynamicOn(func() [2]any {
						m.stepRev.Track()
						return [2]any{qs.TargetID == "claude" || qs.TargetID == "universal", qs.SyncVSCodePlugin}
					}, func(st [2]any) {
						if st[0].(bool) {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
								uikit.RenderToggleChip(p, "qs-vscode-sync", i18n.T("t_quickstart_sync_vscode_plugin"), qs.SyncVSCodePlugin, func() {
									m.setQuickstartSyncVSCodePlugin(!qs.SyncVSCodePlugin)
									m.bumpStep()
								})

								ui.Text(i18n.T("t_quickstart_sync_vscode_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							})
						}
					})
				})

				// 目标客户端分类筛选 + 实时检索
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Width(210), s.NoShrink(true)).Children(func() {
						uikit.RenderStyledInput(p, "qs-target-search", &qs.TargetSearch, i18n.T("t_quickstart_target_search_ph"), i18n.T("t_quickstart_target_search_ph"), false).OnChange(func() {
							targetSearchRev.Set(targetSearchRev.Peek() + 1)
						})
					})
					ui.DynamicOn(func() string {
						m.stepRev.Track()
						if qs.TargetCategory == "" {
							return "all"
						}
						return qs.TargetCategory
					}, func(activeCat string) {
						cats := []struct {
							id  string
							key string
						}{
							{"all", "t_quickstart_cat_all"},
							{"featured", "t_quickstart_cat_featured"},
							{"cli", "t_quickstart_cat_cli"},
							{"desktop", "t_quickstart_cat_desktop"},
							{"ide", "t_quickstart_cat_ide"},
						}
						for _, cat := range cats {
							cCopy := cat
							lbl := i18n.Tf(cCopy.key, i18n.Args{"count": m.quickstartTargetCategoryCount(cCopy.id)})
							uikit.RenderToggleChip(p, "qs-tcat-"+cCopy.id, lbl, activeCat == cCopy.id, func() {
								qs.TargetCategory = cCopy.id
								m.bumpStep()
							})
						}
					})
				})
			})

			// 目标客户端全高自适应网格（ScrollView 位于 DynamicOn 外部只挂载一次，滚距永不回顶）
			step1SV := ui.ScrollView().Key("qs-step1-targets-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			uikit.AttachResponsiveWheelScroll(step1SV, nil)
			step1SV.Children(func() {
				ui.DynamicOn(func() [3]any {
					m.stepRev.Track()
					return [3]any{targetSearchRev.Get(), qs.TargetID, qs.TargetCategory}
				}, func(_ [3]any) {
					targets := m.quickstartFilteredTargets()
					ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14, 14, 14)).Children(func() {
						if len(targets) == 0 {
							ui.Row().Style(s.Width(s.Fill), s.Padding(14, 14), s.Radius(9), s.Background(p.SurfaceSub), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(15, 15), s.TextColor(p.TextMuted), s.NoShrink(true))
								ui.Text(i18n.T("t_quickstart_target_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
							})
							return
						}
						ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
							for _, tgt := range targets {
								tCopy := tgt
								selected := qs.TargetID == tCopy.ID
								tileStyle := s.Of(s.Background(p.SurfaceSub), s.Hover(s.Background(p.CardHover)))
								if selected {
									tileStyle = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1.5), s.BorderColor(p.Accent))
								}
								tile := ui.ButtonBase().Key("qs-tgt-"+tCopy.ID).Style(s.Grow(1), s.MinWidth(216), s.MinHeight(78), s.Padding(9, 11), s.Radius(10), s.Justify(s.Start), s.Align(s.Start), s.Cursor(s.CursorPointer), tileStyle).Label(i18n.T(tCopy.TitleKey))
								tile.Children(func() {
									ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
											renderQuickstartTargetIcon(p, tCopy.ID, 28)
											fg := p.Text
											if selected {
												fg = p.Accent
											}

											ui.Text(i18n.T(tCopy.TitleKey)).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
											renderQuickstartTargetBadge(p, tCopy)
										})

										ui.Text(i18n.T(tCopy.DescKey)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.MaxLines(2))
									})
								})
								tile.OnClick(uikit.Action(func() {
									m.setQuickstartTarget(tCopy.ID)
								}))
							}
						})
					})
				})
			})
		})
	})
}

func renderQuickstartTargetBadge(p uikit.Palette, t quickstartTargetMeta) {
	switch t.BadgeKind {
	case "recommended":
		uikit.RenderBadge(p, p.Card, p.Accent, i18n.T("t_onboarding_recommended"))
	case "desktop":
		uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.T("t_quickstart_badge_desktop"))
	case "ide":
		uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.T("t_quickstart_badge_ide"))
	case "extension":
		uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.T("t_quickstart_badge_extension"))
	case "manual":
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_manual"))
	}
}

func renderQuickstartTargetIcon(p uikit.Palette, targetID string, boxSize float32) {
	id := strings.ToLower(strings.TrimSpace(targetID))
	switch id {
	case "codex_desktop":
		uikit.RenderAgentIcon(p, "codex", boxSize)
	case "universal":
		radius := max(float32(6), boxSize*0.26)

		ui.Box().Style(uikit.SizeAttr(boxSize, boxSize), s.Radius(radius), s.Background(p.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {

			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(boxSize*0.58, boxSize*0.58), s.TextColor(p.Accent))
		})
	default:
		if uikit.LookupBrandIcon(id) == nil {
			var fallback string
			switch id {
			case "cline_cli":
				fallback = "cline"
			case "kilo_cli":
				fallback = "kilocode"
			case "trae_cli":
				fallback = "trae_cn"
			case "qoder_cli":
				fallback = "qoder"
			case "mimo_desktop":
				fallback = "mimo_code"
			case "zeroclaw_desktop":
				fallback = "zeroclaw"
			}
			if fallback != "" && uikit.LookupBrandIcon(fallback) != nil {
				id = fallback
			}
		}
		uikit.RenderAgentIcon(p, id, boxSize)
	}
}

func (m *Module) renderQuickstartEnvDockChip(p uikit.Palette, env envscan.Environment, active bool, onClick func()) {
	chipStyle := s.Of(
		s.Background(p.SurfaceSub),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	)
	if active {
		chipStyle = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1.5), s.BorderColor(p.Accent))
	}
	envLbl := m.maskEnvLabel(env.Label)
	chip := ui.ButtonBase().Key("qs-env-"+env.ID).Style(s.MinHeight(36), s.Padding(4, 10), s.Radius(9), s.Align(s.Center), s.Justify(s.Start), s.Gap(7), s.NoShrink(true), s.Cursor(s.CursorPointer), chipStyle).Label(envLbl)

	fg := p.Text
	iconTint := p.TextSecondary
	iconBg := p.Card
	if active {
		fg = p.Accent
		iconTint = p.Accent
	}
	sub := m.maskPath(strings.TrimSpace(env.HomeDir))
	if env.Kind == envscan.KindSSH && strings.TrimSpace(env.SSHHost) != "" {
		sub = m.maskEndpoint(env.SSHHost)
	} else if sub == "" && env.OSPrettyName != "" {
		sub = env.OSPrettyName
	}

	chip.Children(func() {

		ui.Box().Style(uikit.SizeAttr(24, 24), s.Radius(6), s.Background(iconBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			if env.Kind == envscan.KindSSH {

				ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(14, 14), s.TextColor(iconTint), s.NoShrink(true))
			} else {
				uikit.RenderOSIcon(p, m.resolveEnvOSFamily(env.ID, env.Label), 15, iconTint)
			}
		})
		ui.Column().Style(s.Gap(1), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {

				ui.Text(envLbl).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.SingleLine(true))
				if active {

					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
				}
			})
			if sub != "" {

				ui.Text(uikit.TruncateText(sub, 24)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})
	})
	if onClick != nil {
		chip.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderQuickstartStep2(p uikit.Palette) {
	qs := &m.state

	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(10, 16)).Children(func() {
		card := ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
		uikit.StyleCard(card, p, false, false).Children(func() {

			ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14, 10, 14), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.NoShrink(true), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(1)).Children(func() {

					ui.Text(i18n.T("t_quickstart_step2_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

					ui.Text(i18n.T("t_quickstart_step2_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				})
				ui.DynamicOn(func() [2]any {
					m.stepRev.Track()
					return [2]any{qs.TargetID, qs.Doctor.SafeFixCount}
				}, func(_ [2]any) {
					if envDoc, ok := m.envDoctor(); ok {
						uikit.RenderPillButton(p, "qs-open-env-doctor", uikit.IconEnv, i18n.T("t_env_tab_preflight"), false, func() {
							envDoc.OpenAgentDoctor(qs.TargetID)
						})

					}
					uikit.RenderPillButton(p, "qs-doc-rescan", uikit.IconRefresh, i18n.T("t_quickstart_btn_rescan"), false, func() {
						m.runQuickstartDoctorAsync(true)
					})

					if qs.Doctor.SafeFixCount > 0 {
						uikit.RenderPrimaryAction(p, "qs-doc-fix-all", uikit.IconBolt, i18n.Tf("t_quickstart_btn_fix_all_safe", i18n.Args{"count": qs.Doctor.SafeFixCount}), func() {
							m.fixAllSafeQuickstartIssuesAsync()
						})

					}
				})
			})

			ui.ScrollView().Key("qs-step2-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(m.makeQuickstartBodyKey, func(_ quickstartBodyKey) {
					dr := qs.Doctor
					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 14, 14), s.Gap(10)).Children(func() {
					if qs.DoctorBusy || qs.DoctorFixing {
						uikit.RenderBusyLoadingCard(p, "qs-doctor-busy", i18n.T("t_quickstart_doctor_scanning"), i18n.T("t_quickstart_step2_desc"), "", "", false, 0, "", nil)
					}

					// 体检条目列表

					if len(dr.Checks) == 0 && !qs.DoctorBusy {

						ui.Row().Style(s.Padding(12, 14), s.Radius(9), s.Background(p.SurfaceSub), s.Align(s.Center), s.Gap(8)).Children(func() {

							ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))

							ui.Text(i18n.T("t_quickstart_doctor_click_scan")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						})
					} else {
						ui.Column().Style(s.Gap(6)).Children(func() {
							for idx, chk := range dr.Checks {
								cCopy := chk
								stBg := p.SuccessSoft
								stFg := p.Success
								stLbl := i18n.T("t_quickstart_status_ok")

								var rowBorder s.Attr
								switch cCopy.Severity {
								case doctorError:
									stBg = p.DangerSoft
									stFg = p.Danger
									stLbl = i18n.T("t_quickstart_status_error")
									rowBorder = s.Of(s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)))
								case doctorWarn:
									stBg = p.WarningSoft
									stFg = p.Warning
									stLbl = i18n.T("t_quickstart_status_warn")
									rowBorder = s.Of(s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)))
								}
								row := ui.Row().Key(fmt.Sprintf("qs-chk-%d-%s", idx, cCopy.ID)).Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Background(p.SurfaceSub), s.Align(s.Center), s.Gap(10), s.Wrap(true), rowBorder)
								row.Children(func() {
									uikit.RenderBadge(p, stBg, stFg, stLbl)
									ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

											ui.Text(cCopy.Title).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
											if cCopy.RequiresUAC {
												uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_uac"))
											}
										})

										ui.Text(m.maskPath(m.maskFreeText(cCopy.Detail))).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
									})
									if cCopy.FixKind != fixNone && cCopy.FixKind != fixCleanEnvConflicts {
										btnLbl := cCopy.FixLabel
										if btnLbl == "" {
											btnLbl = i18n.T("t_quickstart_btn_fix_item")
										}
										uikit.RenderPillButton(p, fmt.Sprintf("qs-fix-%d-%s", idx, cCopy.ID), uikit.IconBolt, btnLbl, false, func() {
											m.applyQuickstartDoctorFixAsync(cCopy)
										})

									}
								})
							}
						})
					}

					// 若检出相关环境变量，支持逐项勾选清理 / 保留或永久忽略（严格遵循写前透明与尊重用户自配）

					if len(dr.Conflicts) > 0 {
						selectedList := m.selectedQuickstartConflicts()
						selCount := len(selectedList)
						selNeedsUAC := false
						for _, sc := range selectedList {
							if sc.RequiresUAC {
								selNeedsUAC = true
								break
							}
						}

						ui.Column().Style(s.Width(s.Fill), s.Padding(11, 13), s.Radius(10), s.Background(p.SurfaceSub), s.Gap(8)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

								ui.Text(i18n.T("t_quickstart_conflicts_preview_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(200))
								if len(dr.Conflicts) > 1 {
									if selCount < len(dr.Conflicts) {
										uikit.RenderPillButton(p, "qs-cf-all", uikit.IconCheck, i18n.T("t_quickstart_conflicts_select_all"), false, func() {
											m.setAllQuickstartConflictsSelected(true)
										})

									}
									if selCount > 0 {
										uikit.RenderPillButton(p, "qs-cf-none", nil, i18n.T("t_quickstart_conflicts_keep_all"), false, func() {
											m.setAllQuickstartConflictsSelected(false)
										})

									}
								}
								if selCount > 0 {
									if selNeedsUAC {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_uac"))
									}
									uikit.RenderPrimaryAction(p, "qs-clean-sel-env", uikit.IconBolt, i18n.Tf("t_quickstart_btn_clean_selected", i18n.Args{"count": selCount}), func() {
										m.cleanSelectedQuickstartConflictsAsync()
									})

								}
							})
							ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
								for idx, cf := range dr.Conflicts {
									cfCopy := cf
									checked := m.isQuickstartConflictSelected(cfCopy)

									ui.Row().Key(fmt.Sprintf("qs-cf-row-%d-%s", idx, cfCopy.Name)).Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Background(p.Card), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
										chipLbl := i18n.T("t_quickstart_conflict_keep")
										if checked {
											chipLbl = i18n.T("t_quickstart_conflict_will_clean")
										}
										uikit.RenderToggleChip(p, fmt.Sprintf("qs-cf-sel-%d-%s", idx, cfCopy.Name), chipLbl, checked, func() {
											m.toggleQuickstartConflict(cfCopy)
										})

										uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, string(cfCopy.Scope))
										if cfCopy.IsPreference {
											uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_quickstart_conflict_tag_pref"))
										} else {
											uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_conflict_tag_risk"))
										}
										if cfCopy.RequiresUAC {
											uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_uac"))
										}

										ui.Text(cfCopy.Name+" = "+m.maskFreeText(cfCopy.MaskedValue)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.MinWidth(180)).Direction(ui.LeftToRight)
										uikit.RenderPillButton(p, fmt.Sprintf("qs-cf-ign-%d-%s", idx, cfCopy.Name), uikit.IconCheck, i18n.T("t_quickstart_conflict_btn_ignore"), false, func() {
											m.ignoreQuickstartEnvVar(cfCopy.Name)
										})

									})
								}
							})
						})
					}

					// 已永久忽略的环境变量支持随时一键恢复检测
					ignoredVars := m.cfg().IgnoredDoctorEnvVars

					if len(ignoredVars) > 0 {

						ui.Row().Style(s.Width(s.Fill), s.Padding(9, 12), s.Radius(9), s.Background(p.SurfaceSub), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

							ui.Text(i18n.T("t_quickstart_conflicts_ignored_title")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
							for idx, name := range ignoredVars {
								nCopy := name
								uikit.RenderPillButton(p, fmt.Sprintf("qs-cf-unign-%d-%s", idx, nCopy), uikit.IconRefresh, i18n.Tf("t_quickstart_conflict_btn_restore", i18n.Args{"name": nCopy}), false, func() {
									m.unignoreQuickstartEnvVar(nCopy)
								})

							}
						})
					}
					})
				})
			})
		})
	})
}

func (m *Module) renderQuickstartStep3(p uikit.Palette) {
	qs := &m.state

	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(10, 16)).Children(func() {
		card := ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
		uikit.StyleCard(card, p, false, false).Children(func() {

			ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14, 10, 14), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.NoShrink(true), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(1)).Children(func() {

					ui.Text(i18n.T("t_quickstart_step3_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

					ui.Text(i18n.T("t_quickstart_step3_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
				})
				uikit.RenderPillButton(p, "qs-recheck-inst", uikit.IconRefresh, i18n.T("t_quickstart_btn_recheck"), false, func() {
					m.recheckQuickstartInstallAsync()
				})

			})

			ui.ScrollView().Key("qs-step3-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(m.makeQuickstartBodyKey, func(_ quickstartBodyKey) {
					env := m.quickstartActiveEnv()
					meta := m.quickstartTargetMetaByID(qs.TargetID)
					installed, version, loc := m.quickstartTargetInstallStatus()
					plan := buildRecommendedInstallPlan(qs.TargetID, env, qs.PreferChinaMirror)
					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 14, 14), s.Gap(12)).Children(func() {
					// 当前安装状态卡
					stBg := p.WarningSoft
					stFg := p.Warning
					stText := i18n.T("t_quickstart_not_installed")
					if installed {
						stBg = p.SuccessSoft
						stFg = p.Success
						stText = i18n.T("t_quickstart_installed")
					}

					ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Radius(10), s.Background(p.SurfaceSub), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
						renderQuickstartTargetIcon(p, qs.TargetID, 32)
						uikit.RenderBadge(p, stBg, stFg, stText)
						ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
							title := i18n.T(meta.TitleKey)
							if version != "" {
								title += " · " + version
							}

							ui.Text(title).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

							if loc != "" {

								ui.Text(m.maskPath(loc)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
							}
						})
						if !plan.IsDesktop {
							uikit.RenderToggleChip(p, "qs-mirror-cn", i18n.T("t_quickstart_use_cn_mirror"), qs.PreferChinaMirror, func() {
								qs.PreferChinaMirror = !qs.PreferChinaMirror
								qs.MirrorTouched = true
								m.bumpStep()
							})

						}
					})

					// 推荐安装命令区

					if plan.InstallCmd != "" {

						ui.Column().Style(s.Width(s.Fill), s.Padding(11, 13), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Gap(8)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

								ui.Text(i18n.T("t_quickstart_install_cmd_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
								if plan.UsesMirror {
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_quickstart_mirror_cn"))
								}
								ui.Spacer()
								uikit.RenderCopyPillButton(p, "qs-inst-copy", i18n.T("t_common_copy"), i18n.T("t_quickstart_install_cmd_label"), plan.InstallCmd, m.copyTextToClipboard)
							})

							ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(7), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {

								ui.Text(plan.InstallCmd).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
							ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
								uikit.RenderPrimaryAction(p, "qs-run-install", uikit.IconTerminal, i18n.T("t_quickstart_btn_install_terminal"), func() {
									m.runQuickstartTerminalCommand(i18n.T(meta.TitleKey), plan.InstallCmd)
								})

								if installed && plan.UpgradeCmd != "" {
									uikit.RenderPillButton(p, "qs-run-upgrade", uikit.IconDownload, i18n.T("t_quickstart_btn_upgrade_terminal"), false, func() {
										m.runQuickstartTerminalCommand(i18n.T(meta.TitleKey), plan.UpgradeCmd)
									})

								}
								if plan.StoreURL != "" {
									uikit.RenderPillButton(p, "qs-open-store", uikit.IconExternalLink, i18n.T("t_quickstart_btn_open_store"), false, func() {
										m.openExternalURL(i18n.T(meta.TitleKey), plan.StoreURL)
									})

								}
								if plan.DownloadURL != "" {
									uikit.RenderPillButton(p, "qs-open-dl", uikit.IconGlobe, i18n.T("t_quickstart_btn_open_download"), false, func() {
										m.openExternalURL(i18n.T(meta.TitleKey), plan.DownloadURL)
									})

								}
							})
						})
					} else if plan.DownloadURL != "" {
						ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
							uikit.RenderPrimaryAction(p, "qs-open-dl-only", uikit.IconExternalLink, i18n.T("t_quickstart_btn_open_download"), func() {
								m.openExternalURL(i18n.T(meta.TitleKey), plan.DownloadURL)
							})

						})
					}

					// 若为桌面版特别提示

					if qs.TargetID == "codex_desktop" {

						ui.Text(i18n.T("t_quickstart_codex_desktop_note")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					} else if qs.TargetID == "claude_desktop" {

						ui.Text(i18n.T("t_quickstart_claude_desktop_note")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					}
					})
				})
			})
		})
	})
}

func (m *Module) renderQuickstartStep4(p uikit.Palette) {
	c := ui.Current()
	qs := &m.state
	winSize := c.Size()

	// 以 Step 4 宿主容器的真实可用高度（扣除顶部引导头、多行底部环境栏与调试面板）驱动布局切换与默认分栏比例
	step4Wrap := ui.Column().Key("qs-step4-body").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), s.Padding(8, 16, 10, 16))
	wrapSize := step4Wrap.Size()

	resolveLayout := func(measuredH, winH float32) (bodyH float32, compact bool, defRatio float32) {
		bodyH = measuredH
		if bodyH <= 0 && qs.LayoutRootH > 0 && qs.LayoutHeaderH > 0 && qs.LayoutDockH > 0 {
			if est := qs.LayoutRootH - qs.LayoutHeaderH - qs.LayoutDockH; est > 0 {
				bodyH = est
			}
		}
		if bodyH <= 0 && winH > 0 {
			if est := winH - 245; est > 0 {
				bodyH = est
			}
		}
		const step4SplitMinBodyH float32 = 390
		compact = bodyH > 0 && bodyH < step4SplitMinBodyH
		defRatio = m.quickstartStep4DefaultSplitRatio(bodyH)
		return bodyH, compact, defRatio
	}

	initBodyH, initCompact, initDefRatio := resolveLayout(wrapSize.Peek().Height, winSize.Peek().Height)
	// 仅在未手动拖动或存在非法越界数值时应用默认比例；高窗口下合法拖动至靠近上下极限绝不强制弹回
	invalidRatio := math.IsNaN(float64(qs.Step4SplitRatio)) || qs.Step4SplitRatio <= 0 || qs.Step4SplitRatio >= 100
	if !qs.Step4SplitTouched || invalidRatio {
		qs.Step4SplitRatio = initDefRatio
	}
	qs.Step4RenderedBodyH = initBodyH
	qs.Step4RenderedCompact = initCompact

	compactSig := ui.NewSignal(initCompact)
	splitRatioSig := uikit.BindFloat32(&qs.Step4SplitRatio)
	resetRatio := initDefRatio

	ui.Watch(func() [2]float32 {
		return [2]float32{wrapSize.Get().Height, winSize.Get().Height}
	}, func(cur, _ [2]float32) {
		bodyH, compact, defRatio := resolveLayout(cur[0], cur[1])
		qs.Step4RenderedBodyH = bodyH
		qs.Step4RenderedCompact = compact
		resetRatio = defRatio
		invalid := math.IsNaN(float64(qs.Step4SplitRatio)) || qs.Step4SplitRatio <= 0 || qs.Step4SplitRatio >= 100
		if !qs.Step4SplitTouched || invalid {
			qs.Step4SplitRatio = defRatio
			splitRatioSig.Set(defRatio)
		}
		compactSig.Set(compact)
	})

	step4Wrap.Children(func() {
		ui.DynamicOn(compactSig.Get, func(compactStack bool) {
			if compactStack {
				// 可用高度不足（如打开底部调试面板或环境停靠坞折行）时切为唯一单层主滚动，彻底杜绝表单被遮挡或嵌套滚动卡死
				compactSV := ui.ScrollView().Key("qs-step4-compact-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
				uikit.AttachResponsiveWheelScroll(compactSV, nil)
				compactSV.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						m.renderQuickstartStep4RelayDirCard(p, false)
						m.renderQuickstartStep4FormCard(p, false)
					})
				})
				return
			}
			// 标准全高视口：站点目录按真实剩余高度自适应默认放大至 ~70%-76%，下方表单紧凑保底并支持自由上下拖曳
			sp := ui.SplitVerticalPercent(splitRatioSig,
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Padding(0, 0, 4, 0)).Children(func() {
						m.renderQuickstartStep4RelayDirCard(p, true)
					})
				},
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Padding(4, 0, 0, 0)).Children(func() {
						m.renderQuickstartStep4FormCard(p, true)
					})
				},
			).Limits(ui.SplitLimits{FirstMin: 175, SecondMin: 175}).Reset(resetRatio)
			sp.Key("qs-step4-split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnChange(func() {
				qs.Step4SplitTouched = true
			})
		})
	})
	m.reconcileQuickstartEndpointEdits()
}

func (m *Module) renderQuickstartStep4RelayDirCard(p uikit.Palette, fillPane bool) {
	qs := &m.state
	relaySearchRev := ui.NewSignal[uint64](0)

	if !fillPane {
		// 紧凑单滚模式下，外层 qs-step4-compact-scroll 已单次挂载在外部，本卡片按语义 Key 局部刷新不重建滚距
		ui.DynamicOn(func() [6]any {
			m.stepRev.Track()
			relayTotal := 0
			if m.relayDir != nil {
				relayTotal = m.relayDir.Status(m.cfg().RelayDir.FeedURL).TotalCount
			}
			return [6]any{qs.Step4CompactRelaysExpanded, qs.SelectedRelayID, qs.LineProbing, len(qs.LineResults), qs.RelayTierFilter, relayTotal}
		}, func(_ [6]any) {
			m.renderQuickstartStep4RelayDirCardInner(p, false, relaySearchRev)
		})
		return
	}
	m.renderQuickstartStep4RelayDirCardInner(p, true, relaySearchRev)
}

func (m *Module) renderQuickstartStep4RelayDirCardInner(p uikit.Palette, fillPane bool, relaySearchRev *ui.Signal[uint64]) {
	qs := &m.state
	// 紧凑单滚模式下（如打开底部调试面板）默认折叠站点目录卡片体，让下方密钥与模型表单首屏直接完整可见可操作
	compactCollapsed := !fillPane && !qs.Step4CompactRelaysExpanded

	var dirCardExtra s.Attr
	if fillPane {
		dirCardExtra = s.Of(s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip))
	}
	dirCard := ui.Column().Style(s.Width(s.Fill), dirCardExtra)
	uikit.StyleCard(dirCard, p, false, false).Children(func() {
		// 目录顶栏（紧凑化排版，无多余硬分隔线，并将滚轮无缝透传至下方站点滚动区，杜绝顶栏滚轮死区）
		header := ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12, 6, 12), s.Gap(6), s.NoShrink(true))
		header.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(1)).Children(func() {

					ui.Text(i18n.T("t_quickstart_relaydir_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

					if !compactCollapsed {

						ui.Text(i18n.T("t_quickstart_relaydir_clean_note")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
					}
				})
				ui.DynamicOn(func() [4]any {
					m.stepRev.Track()
					gwRunning := false
					if gw, ok := m.gatewayRuntime(); ok && gw.Running() && strings.TrimSpace(gw.Addr()) != "" {
						gwRunning = true
					}
					return [4]any{qs.Step4CompactRelaysExpanded, gwRunning, qs.SelectedRelayID != "", qs.LineProbing}
				}, func(_ [4]any) {
					if !fillPane {
						if compactCollapsed {
							entriesCount := len(m.quickstartFilteredRelays())
							uikit.RenderPillButton(p, "qs-rel-expand", uikit.IconChevronDown, i18n.Tf("t_quickstart_relays_expand_all", i18n.Args{"count": entriesCount}), false, func() {
								qs.Step4CompactRelaysExpanded = true
								m.bumpStep()
							})

						} else {
							uikit.RenderPillButton(p, "qs-rel-collapse", uikit.IconArrowUp, i18n.T("t_quickstart_relays_collapse"), false, func() {
								qs.Step4CompactRelaysExpanded = false
								m.bumpStep()
							})

						}
					}
					if gw, ok := m.gatewayRuntime(); ok && gw.Running() && strings.TrimSpace(gw.Addr()) != "" {
						uikit.RenderPillButton(p, "qs-use-local-gw", uikit.IconGateway, i18n.T("t_gateway_copy_addr"), false, func() {
							m.useLocalGatewayEndpoint()
						})

					}
					if qs.SelectedRelayID != "" {
						probeLbl := i18n.T("t_quickstart_btn_probe_lines")
						if qs.LineProbing {
							probeLbl = i18n.T("t_quickstart_probing")
						}
						uikit.RenderPillButton(p, "qs-probe-lines", uikit.IconNetwork, probeLbl, false, func() {
							m.probeQuickstartRelayLinesAsync()
						})

					}
					uikit.RenderPillButton(p, "qs-dir-manage", uikit.IconDownload, i18n.T("t_quickstart_btn_sync_dir"), false, func() {
						qs.SyncModal.Open = true
						qs.SyncModal.ErrMsg = ""
						m.bumpModal()
					})
				})

			})

			// 搜索 + 分类筛选（折叠态下隐藏，展开目录时完整显示）

			if !compactCollapsed {
				ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Width(210), s.NoShrink(true)).Children(func() {
						uikit.RenderStyledInput(p, "qs-relay-search", &qs.RelaySearch, i18n.T("t_quickstart_relay_search_placeholder"), i18n.T("t_quickstart_relay_search_placeholder"), false).OnChange(func() {
							relaySearchRev.Set(relaySearchRev.Peek() + 1)
						})
					})
					ui.DynamicOn(func() string {
						m.stepRev.Track()
						return qs.RelayTierFilter
					}, func(tierFilter string) {
						cats := []struct {
							id  string
							key string
						}{
							{"", "t_relaydir_cat_all"},
							{string(relaydir.TierFeaturedEcosystem), "t_relaydir_cat_ecosystem"},
							{string(relaydir.TierRelayVerified), "t_relaydir_cat_verified"},
							{string(relaydir.TierCNCloud), "t_relaydir_cat_cn_cloud"},
							{string(relaydir.TierOfficial), "t_relaydir_cat_official"},
							{"self_hosted", "t_relaydir_cat_self_hosted"},
							{string(relaydir.TierCommunity), "t_relaydir_cat_community"},
						}
						for _, cat := range cats {
							cCopy := cat
							uikit.RenderToggleChip(p, "qs-rcat-"+cCopy.id, i18n.T(cCopy.key), tierFilter == cCopy.id, func() {
								qs.RelayTierFilter = cCopy.id
								m.bumpStep()
							})

						}
					})
				})
			}
		})

		if !compactCollapsed {
			// 站点卡片网格（ScrollView 挂载在 DynamicOn 外部永不弹回顶部）
			renderEntries := func() {
				ui.DynamicOn(func() [4]any {
					m.stepRev.Track()
					relayTotal := 0
					if m.relayDir != nil {
						relayTotal = m.relayDir.Status(m.cfg().RelayDir.FeedURL).TotalCount
					}
					return [4]any{relaySearchRev.Get(), qs.RelayTierFilter, qs.SelectedRelayID, relayTotal}
				}, func(_ [4]any) {
					entries := m.quickstartFilteredRelays()
					ui.Column().Style(s.Width(s.Fill), s.Padding(6, 12, 10, 12), s.Gap(7)).Children(func() {
						ui.Row().Style(s.Gap(7), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
							for _, e := range entries {
								eCopy := e
								selected := qs.SelectedRelayID == eCopy.ID
								boxStyle := s.Background(p.SurfaceSub.Alpha(0.75))
								if selected {
									boxStyle = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder))
								}
								box := ui.Column().Key("qs-rel-"+eCopy.ID).Style(s.Grow(1), s.MinWidth(216), s.Padding(7, 9), s.Radius(9), s.Gap(3), boxStyle)
								box.Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
										m.renderRelayIcon(p, eCopy, 24)
										fg := p.Text
										if selected {
											fg = p.Accent
										}

										ui.Text(eCopy.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
										uikit.RenderTinyTag(p, p.Card, p.TextSecondary, relayTierLabel(eCopy))
										if eCopy.IsSponsor {
											uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_relaydir_badge_sponsor"))
										}
									})
									if desc := eCopy.EffectiveDescription(m.effectiveLocale()); desc != "" {

										ui.Text(desc).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.MaxLines(2))
									}
									ui.Spacer()
									ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
										selLbl := i18n.T("t_quickstart_btn_select_relay")
										selBg, selFg := p.Card, p.TextSecondary
										if selected {
											selLbl = i18n.T("t_quickstart_btn_selected")
											selBg, selFg = p.Accent, p.AccentText
										}
										selBtn := ui.ButtonBase().Key("pb-qs-sel-"+eCopy.ID).Style(
											s.MinHeight(24), s.Padding(2, 8), s.Radius(6),
											s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
											s.Background(selBg), s.Hover(s.Background(p.AccentSoft)),
										).Label(selLbl)
										selBtn.Children(func() {
											ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(selFg), s.NoShrink(true))
											ui.Text(selLbl).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(selFg), s.SingleLine(true))
										})
										selBtn.OnClick(uikit.Action(func() {
											m.selectQuickstartRelay(eCopy)
										}))

										if eCopy.APIKeyURL != "" || eCopy.Homepage != "" {
											urlTarget := eCopy.APIKeyURL
											if urlTarget == "" {
												urlTarget = eCopy.Homepage
											}
											keyLbl := i18n.T("t_quickstart_btn_get_key")
											keyBtn := ui.ButtonBase().Key("pb-qs-key-"+eCopy.ID).Style(
												s.MinHeight(24), s.Padding(2, 8), s.Radius(6),
												s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
												s.Background(p.Card.Alpha(0.8)), s.Hover(s.Background(p.CardHover)),
											).Label(keyLbl)
											keyBtn.Children(func() {
												ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextSecondary), s.NoShrink(true))
												ui.Text(keyLbl).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
											})
											keyBtn.OnClick(uikit.Action(func() {
												m.openExternalURL(eCopy.Name, urlTarget)
											}))
										}
									})
								})
							}
						})
					})
				})
			}
			if fillPane {
				relaysSV := ui.ScrollView().Key("qs-step4-relays-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
				uikit.AttachResponsiveWheelScroll(relaysSV, nil, header)
				relaysSV.Children(renderEntries)
			} else {
				renderEntries()
			}
		}

		// 若存在线路测速结果，固定展示在目录卡底栏便于一键切换
		ui.DynamicOn(func() [4]any {
			m.stepRev.Track()
			return [4]any{qs.LineSeq, len(qs.LineResults), qs.BaseURL, m.privacyMask()}
		}, func(_ [4]any) {
			if len(qs.LineResults) > 0 {

				ui.Row().Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(6), s.Wrap(true), s.Align(s.Center), s.NoShrink(true), s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0)).Children(func() {

					ui.Text(i18n.T("t_quickstart_lines_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
					for idx, lr := range qs.LineResults {
						lCopy := lr
						dispURL := m.maskEndpoint(lCopy.URL)
						lbl := fmt.Sprintf("%s · %dms", uikit.TruncateText(dispURL, 36), lCopy.LatencyMs)
						if !lCopy.Reachable {
							lbl = uikit.TruncateText(dispURL, 30) + " · " + i18n.T("t_quickstart_line_timeout")
						}
						uikit.RenderToggleChip(p, fmt.Sprintf("qs-line-%d", idx), lbl, strings.EqualFold(qs.BaseURL, lCopy.URL), func() {
							m.applyQuickstartSelectedLineURL(lCopy.URL)
						})

					}
				})
			}
		})
	})
}

func (m *Module) renderQuickstartStep4FormCard(p uikit.Palette, fillPane bool) {
	qs := &m.state
	var formCardExtra s.Attr
	if fillPane {
		formCardExtra = s.Of(s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip))
	}
	formCard := ui.Column().Style(s.Width(s.Fill), formCardExtra)
	uikit.StyleCard(formCard, p, false, false).Children(func() {
		// 标题栏紧凑展示标题、实时拉取数量徽标、高级设置与分享链接按钮
		var headerBorder s.Attr
		if fillPane {
			headerBorder = s.Of(s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Divider))
		}
		header := ui.Row().Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.NoShrink(true), headerBorder)
		header.Children(func() {
			ui.DynamicOn(func() [3]any {
				m.stepRev.Track()
				return [3]any{m.quickstartLiveModelCount(), qs.ShowAdvanced, strings.TrimSpace(qs.BaseURL) != ""}
			}, func(_ [3]any) {
				advLbl := i18n.T("t_quickstart_btn_show_advanced")
				if qs.ShowAdvanced {
					advLbl = i18n.T("t_quickstart_btn_hide_advanced")
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(180), s.Align(s.Center), s.Gap(7)).Children(func() {

					ui.Text(i18n.T("t_quickstart_key_section_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
					if cnt := m.quickstartLiveModelCount(); cnt > 0 {
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_quickstart_model_picker_live_badge", i18n.Args{"count": cnt}))
					}
				})
				uikit.RenderPillButton(p, "qs-adv-toggle", uikit.IconSliders, advLbl, qs.ShowAdvanced, func() {
					qs.ShowAdvanced = !qs.ShowAdvanced
					m.bumpStep()
				})

				if strings.TrimSpace(qs.BaseURL) != "" {
					uikit.RenderPillButton(p, "qs-copy-share", uikit.IconLink, i18n.T("t_quickstart_btn_copy_share_link"), false, func() {
						m.copyQuickstartShareLink()
					})

				}
			})
		})

		renderFormBody := func() {
			ui.DynamicOn(m.makeQuickstartBodyKey, func(_ quickstartBodyKey) {
				ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(10), s.Wrap(true), s.Align(s.End)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(3)).Children(func() {
						uikit.RenderFieldLabel(p, i18n.T("t_quickstart_field_base_url"), "")
						uikit.RenderStyledInputDynamicPassword(p, "qs-base-url", &qs.BaseURL, "https://...", i18n.T("t_quickstart_field_base_url"), func() bool {
							m.stepRev.Track()
							return m.privacyMask() && privacy.IsPrivateEndpoint(qs.BaseURL)
						}).OnChange(func() {
							m.reconcileQuickstartEndpointEdits()
						})
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(250), s.Gap(3)).Children(func() {
						uikit.RenderFieldLabel(p, i18n.T("t_quickstart_field_api_key"), "")
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
								uikit.RenderStyledInputDynamicPassword(p, "qs-api-key", &qs.APIKey, "sk-...", i18n.T("t_quickstart_field_api_key"), func() bool {
									m.stepRev.Track()
									return !qs.ShowAPIKey
								}).OnChange(func() {
									m.reconcileQuickstartEndpointEdits()
								})
							})
							keyShown := qs.ShowAPIKey
							visLbl := i18n.T("t_heatmap_btn_show_token")
							if keyShown {
								visLbl = i18n.T("t_heatmap_btn_hide_token")
							}
							uikit.RenderPillButton(p, "qs-key-vis", uikit.IconEye, visLbl, keyShown, func() {
								qs.ShowAPIKey = !qs.ShowAPIKey
								m.bumpStep()
							})

						})
					})
					fetchLbl := i18n.T("t_quickstart_btn_fetch_models")
					if qs.FetchingModels {
						fetchLbl = i18n.T("t_quickstart_fetching_models")
					}
					uikit.RenderPrimaryAction(p, "qs-fetch-models", uikit.IconSparkle, fetchLbl, func() {
						m.fetchQuickstartModelsAndInspectAsync()
					})

				})
				m.reconcileQuickstartEndpointEdits()

				// 模型拉取失败时醒目展示错误原因卡片
				if qs.FetchErr != "" {

					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(9), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.38))).Children(func() {

						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Danger), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {

							ui.Text(i18n.T("t_quickstart_models_fetch_failed")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger))

							ui.Text(m.maskFreeText(qs.FetchErr)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
						})
						uikit.RenderPillButton(p, "qs-fetch-err-dismiss", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							qs.FetchErr = ""
							m.bumpStep()
						})

					})
				}

				// 若查到余额、分组或国内加速专线，实时展示
				if qs.InspectResult != nil && (qs.InspectResult.Balance.Supported || len(qs.InspectResult.Groups) > 0 || quickstartInspectHasAccRoute(qs.InspectResult)) {
					ins := qs.InspectResult
					balStr := formatBalanceDisplay(ins.Balance)
					hasAcc := quickstartInspectHasAccRoute(ins)

					ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(9), s.Background(p.SuccessSoft), s.BorderWidth(1), s.BorderColor(p.Success.Alpha(0.35)), s.Gap(6)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							uikit.RenderBadge(p, p.Card, p.Success, string(ins.Adapter))
							if balStr != "" {

								ui.Text(i18n.Tf("t_quickstart_inspect_balance", i18n.Args{"balance": balStr})).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							}
							if ins.Balance.ExpireAt != "" {

								ui.Text(i18n.Tf("t_quickstart_inspect_expires", i18n.Args{"date": ins.Balance.ExpireAt})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
							}
							if ins.Balance.InvalidReason != "" {

								ui.Text(ins.Balance.InvalidReason).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
							}
							if hasAcc {
								ui.Spacer()
								uikit.RenderToggleChip(p, "qs-acc-route", i18n.T("t_quickstart_acc_route_chip"), qs.UseAccRoute, func() {
									m.toggleQuickstartAccRoute()
								})

							}
						})
						if len(ins.Groups) > 0 {
							ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {

								ui.Text(i18n.T("t_quickstart_inspect_groups")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
								if ins.UnifiedBaseURL != "" || ins.UnifiedAccURL != "" {
									uikit.RenderToggleChip(p, "qs-grp-common", i18n.T("t_quickstart_group_unified"), qs.SelectedGroup == "" || qs.SelectedGroup == "common", func() {
										ep := quickstartGroupEndpointURL(ins, "common", qs.TargetID, qs.UseAccRoute)
										m.applyQuickstartGroupURL("common", ep)
									})

								}
								for _, grp := range ins.Groups {
									gCopy := grp
									// Claude Desktop 3P 严格自动跳过仅限 Claude Code 的分组
									if qs.TargetID == "claude_desktop" && gCopy.ClaudeCodeOnly {
										continue
									}
									lbl := gCopy.Name
									if lbl == "" {
										lbl = gCopy.ID
									}
									uikit.RenderToggleChip(p, "qs-grp-"+gCopy.ID, lbl, qs.SelectedGroup == gCopy.ID, func() {
										chosenEP := quickstartGroupEndpointURL(ins, gCopy.ID, qs.TargetID, qs.UseAccRoute)
										m.applyQuickstartGroupURL(gCopy.ID, chosenEP)
									})

								}
							})
						}
					})
				}

				// 模型选择区：所有模型字段统一提供「可手填输入框 + 可搜索模型下拉选择面板」
				ui.Row().Style(s.Gap(10), s.Wrap(true)).Children(func() {
					m.renderQuickstartModelCombobox(p, "model", "qs-model-inp", &qs.Model, "claude-sonnet-4-5-20250929", i18n.T("t_quickstart_field_model"), 240)
					if qs.TargetID == "claude" || qs.TargetID == "vscode_claude" || qs.TargetID == "crush" || qs.TargetID == "kilocode" || qs.TargetID == "kilo_cli" || qs.TargetID == "universal" {
						m.renderQuickstartModelCombobox(p, "fast", "qs-fast-model-inp", &qs.FastModel, "claude-haiku-4-5-20251001", i18n.T("t_quickstart_field_fast_model"), 240)
					}
					if qs.TargetID == "universal" {
						m.renderQuickstartModelCombobox(p, "codex", "qs-codex-model-inp", &qs.CodexModel, "gpt-5.4", i18n.T("t_quickstart_field_codex_model"), 220)
						m.renderQuickstartModelCombobox(p, "gemini", "qs-gemini-model-inp", &qs.GeminiModel, "gemini-2.5-pro", i18n.T("t_quickstart_field_gemini_model"), 220)
					}
				})

				if qs.ShowAdvanced {

					ui.Column().Style(s.Width(s.Fill), s.Padding(9, 12), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Gap(8)).Children(func() {
						if qs.TargetID == "claude" || qs.TargetID == "vscode_claude" || qs.TargetID == "universal" {
							ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {

								ui.Text(i18n.T("t_quickstart_adv_claude_auth")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
								uikit.RenderToggleChip(p, "qs-auth-tok", "ANTHROPIC_AUTH_TOKEN", qs.ClaudeAuthMode != "api_key", func() {
									m.setQuickstartClaudeAuthMode("auth_token")
									m.bumpStep()
								})

								uikit.RenderToggleChip(p, "qs-auth-key", "ANTHROPIC_API_KEY", qs.ClaudeAuthMode == "api_key", func() {
									m.setQuickstartClaudeAuthMode("api_key")
									m.bumpStep()
								})

								uikit.RenderToggleChip(p, "qs-no-1m", i18n.T("t_quickstart_adv_disable_1m"), qs.DisableClaude1M, func() {
									m.setQuickstartDisableClaude1M(!qs.DisableClaude1M)
									m.bumpStep()
								})

							})
						}
						if qs.TargetID == "codex" || qs.TargetID == "codex_desktop" || qs.TargetID == "universal" {
							ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {

								ui.Text(i18n.T("t_quickstart_adv_codex_reasoning")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
								for _, ef := range []string{"low", "medium", "high", "xhigh"} {
									efCopy := ef
									uikit.RenderToggleChip(p, "qs-ef-"+efCopy, efCopy, qs.CodexReasoning == efCopy, func() {
										m.setQuickstartCodexReasoning(efCopy)
										m.bumpStep()
									})

								}
							})
							window := m.quickstartCodexWindow()
							ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
								ui.Text(i18n.T("t_quickstart_adv_codex_ctxwin")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
								uikit.RenderToggleChip(p, "qs-ctxwin-keep", i18n.T("t_agents_ctxwin_keep"), !qs.CodexContextWindowEdited, func() {
									m.setQuickstartCodexContextWindow("", false)
									m.bumpStep()
								})
								for _, preset := range window.Presets() {
									active := qs.CodexContextWindowEdited && qs.CodexContextWindow == preset.Value
									uikit.RenderToggleChip(p, "qs-ctxwin-"+preset.ID, preset.Label, active, func() {
										m.setQuickstartCodexContextWindow(preset.Value, true)
										m.bumpStep()
									})
								}
							})
							if window.MaxContextWindow == 0 {
								ui.Text(i18n.T("t_agents_ctxwin_unknown")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning))
							}
							if window.ExceedsStandardTier(qs.CodexContextWindow) {
								ui.Text(i18n.T("t_agents_ctxwin_tier_warn")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning))
							}
							if m.quickstartActiveEnv().Kind == envscan.KindWindows {
								ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
									ui.Text(i18n.T("t_sec_codex_win_sandbox_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
									for _, sb := range []string{"", "unelevated", "elevated"} {
										sbCopy := sb
										lbl := sbCopy
										chipKey := "qs-wsb-" + sbCopy
										if lbl == "" {
											lbl = i18n.T("t_sec_codex_opt_default")
											chipKey = "qs-wsb-default"
										}
										uikit.RenderToggleChip(p, chipKey, lbl, qs.CodexWindowsSandbox == sbCopy, func() {
											m.setQuickstartCodexWindowsSandbox(sbCopy)
											m.bumpStep()
										})
									}
									if qs.CodexWindowsSandbox == "elevated" {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sec_codex_win_elevated_badge"))
									}
								})
								winHintColor := p.TextMuted
								if qs.CodexWindowsSandbox == "elevated" {
									winHintColor = p.Warning
								}
								ui.Text(i18n.T("t_sec_codex_win_sandbox_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(winHintColor))
							}
						}
					})
				}
				})
			})
		}
		if fillPane {
			formSV := ui.ScrollView().Key("qs-step4-form-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			uikit.AttachResponsiveWheelScroll(formSV, nil)
			formSV.Children(renderFormBody)
		} else {
			renderFormBody()
		}
	})
}

func (m *Module) renderQuickstartModelCombobox(p uikit.Palette, fieldID, inputKey string, value *string, placeholder, label string, minW float32) {
	qs := &m.state
	liveCnt, hasLive := m.quickstartLiveModelCountForField(fieldID)
	pickLbl := i18n.T("t_quickstart_btn_pick_model")
	if hasLive {
		pickLbl = i18n.Tf("t_quickstart_btn_pick_model_count", i18n.Args{"count": liveCnt})
	}
	pickerActive := qs.ModelPicker.Open && qs.ModelPicker.Field == fieldID
	ui.Column().Style(s.Grow(1), s.MinWidth(minW), s.Gap(3)).Children(func() {
		uikit.RenderFieldLabel(p, label, "")
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				uikit.RenderStyledInput(p, inputKey, value, placeholder, label, false).OnChange(func() {
					m.reconcileQuickstartEndpointEdits()
				})
			})
			uikit.RenderPillButton(p, "qs-pick-"+fieldID, uikit.IconChevronDown, pickLbl, pickerActive || (hasLive && liveCnt > 0), func() {
				m.openQuickstartModelPicker(fieldID)
			})

		})
	})
}

func (m *Module) renderQuickstartStep5(p uikit.Palette) {
	qs := &m.state
	if !m.isDemo() {
		m.refreshTargetPreview(m.buildQuickstartApplyRequest())
	}

	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(10, 16)).Children(func() {
		card := ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
		uikit.StyleCard(card, p, false, false).Children(func() {

			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14, 10, 14), s.Gap(1), s.NoShrink(true), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {

				ui.Text(i18n.T("t_quickstart_step5_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

				ui.Text(i18n.T("t_quickstart_step5_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			})

			ui.ScrollView().Key("qs-step5-scroll").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(m.makeQuickstartBodyKey, func(_ quickstartBodyKey) {
					req := m.buildQuickstartApplyRequest()
					guide := registry.BuildQuickstartManualGuide(req)
					if !m.isDemo() && qs.previewKey != previewKeyFor(req) {
						m.refreshTargetPreview(req)
					}
					if qs.previewBusy {
						ui.Text(i18n.T("t_common_loading")).Style(s.TextColor(p.TextSecondary))
						return
					}
					if qs.previewErr != "" {
						ui.Text(qs.previewErr).Style(s.TextColor(p.Danger))
						uikit.RenderPillButton(p, "qs-preview-refresh", nil, i18n.T("t_common_refresh"), false, func() { m.refreshTargetPreview(req) })
						return
					}
					paths := qs.preview.Paths
					if m.isDemo() {
						paths = registry.StaticQuickstartPaths(req)
					}
					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14, 14, 14), s.Gap(12)).Children(func() {
					// 配置摘要预览

					ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Radius(10), s.Background(p.SurfaceSub), s.Gap(7)).Children(func() {
						ui.Row().Style(s.Gap(10), s.Wrap(true), s.Align(s.Center)).Children(func() {
							renderQuickstartTargetIcon(p, qs.TargetID, 26)

							ui.Text(i18n.T("t_quickstart_summary_target")+": "+i18n.T(m.quickstartTargetMetaByID(qs.TargetID).TitleKey)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

							ui.Text(i18n.T("t_quickstart_field_model")+": "+qs.Model).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Accent)).Direction(ui.LeftToRight)
						})

						if qs.TargetID == "universal" {

							ui.Text("Claude: "+m.maskEndpoint(req.ClaudeBaseURL)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)

							ui.Text("Codex: "+m.maskEndpoint(req.CodexBaseURL)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)

							ui.Text("Gemini: "+m.maskEndpoint(req.GeminiBaseURL)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
						} else {

							ui.Text(i18n.T("t_quickstart_field_base_url")+": "+m.maskEndpoint(req.BaseURL)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
						}

						ui.Text(i18n.T("t_quickstart_field_api_key")+": "+privacy.MaskSecret(qs.APIKey, m.privacyMask())).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						if guide.IsManualOnly {
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_manual"))

								ui.Text(i18n.T("t_quickstart_manual_section_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							})
							if guide.MenuPath != "" {

								ui.Text(i18n.T("t_quickstart_manual_menu_label")+": "+guide.MenuPath).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
							}
							if guide.Note != "" {
								ui.Text(guide.Note).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
							}
							renderManualCopyRow := func(key, label, displayVal, copyVal string) {

								ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Background(p.Card), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

									ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.MinWidth(110))

									ui.Text(displayVal).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.MinWidth(180)).Direction(ui.LeftToRight)
									uikit.RenderCopyPillButton(p, key, i18n.T("t_common_copy"), label, copyVal, m.copyTextToClipboard)
								})
							}
							if guide.BaseURL != "" {
								renderManualCopyRow("qs-man-url", i18n.T("t_quickstart_field_base_url"), m.maskEndpoint(guide.BaseURL), guide.BaseURL)
							}
							if strings.TrimSpace(qs.APIKey) != "" {
								renderManualCopyRow("qs-man-key", i18n.T("t_quickstart_field_api_key"), privacy.MaskSecret(qs.APIKey, m.privacyMask()), strings.TrimSpace(qs.APIKey))
							}
							if guide.Model != "" {
								renderManualCopyRow("qs-man-model", i18n.T("t_quickstart_field_model"), guide.Model, guide.Model)
							}
							if guide.EnvSnippet != "" {
								ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {

									ui.Text(i18n.T("t_quickstart_manual_env_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
									uikit.RenderCopyPillButton(p, "qs-man-env", i18n.T("t_common_copy"), i18n.T("t_quickstart_manual_env_label"), guide.EnvSnippet, m.copyTextToClipboard)
								})

								ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.Card)).Children(func() {

									ui.Text(m.maskConfigText(guide.EnvSnippet)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
								})
							}
						} else {

							ui.Text(i18n.T("t_quickstart_files_to_write")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
							if len(qs.preview.AgentNames) > 1 {
								ui.Text(i18n.T("t_zero_choose_agent")).Style(s.TextColor(p.Text))
								ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
									for _, name := range qs.preview.AgentNames {
										uikit.RenderPillButton(p, "qs-agent-"+name, nil, name, qs.zeroClawAgent == name, func() {
											qs.zeroClawAgent = name
											m.invalidateQuickstartSaveState()
											m.bumpStep()
										})
									}
								})
							}
							for _, fp := range paths {

								ui.Text(m.maskPath(fp)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
							}
							if guide.EnvSnippet != "" {

								ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
								ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {

									ui.Text(i18n.T("t_quickstart_manual_extra_label")+": "+guide.MenuPath).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
									uikit.RenderCopyPillButton(p, "qs-ext-env", i18n.T("t_common_copy"), i18n.T("t_quickstart_manual_extra_label"), guide.EnvSnippet, m.copyTextToClipboard)
								})

								ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.Card)).Children(func() {

									ui.Text(m.maskConfigText(guide.EnvSnippet)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
								})
							}
						}
					})

					// 主操作按钮组：安全落盘（文件型客户端） + 连通探活 + Claude Desktop 1P 还原
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
						probeLbl := i18n.T("t_quickstart_btn_probe_conn")
						if qs.Probing {
							probeLbl = i18n.T("t_quickstart_probing")
						}
						if !guide.IsManualOnly {
							if len(qs.preview.AgentNames) > 1 && req.ZeroClawAgent == "" {
								return
							}
							saveLbl := i18n.T("t_quickstart_btn_save_config")
							if qs.Saving {
								saveLbl = i18n.T("t_quickstart_saving")
							}
							uikit.RenderPrimaryAction(p, "qs-save-cfg", uikit.IconCheck, saveLbl, func() {
								m.applyQuickstartConfigAsync()
							})

							uikit.RenderPillButton(p, "qs-probe-conn", uikit.IconBolt, probeLbl, false, func() {
								m.probeQuickstartConnectionAsync()
							})

						} else {
							uikit.RenderPrimaryAction(p, "qs-probe-conn", uikit.IconBolt, probeLbl, func() {
								m.probeQuickstartConnectionAsync()
							})

						}
						if qs.TargetID == "claude_desktop" {
							uikit.RenderPillButton(p, "qs-cd-1p", uikit.IconHistory, i18n.T("t_quickstart_btn_restore_1p"), false, func() {
								m.restoreClaudeDesktop1PAsync()
							})

						}
					})

					if qs.SaveErr != "" {

						ui.Box().Style(s.Width(s.Fill), s.Padding(9, 12), s.Radius(8), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35))).Children(func() {

							ui.Text(m.maskPath(m.maskFreeText(qs.SaveErr))).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
						})
					}

					if m.hasCurrentQuickstartSaveResult(req) {

						ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Background(p.SuccessSoft), s.BorderWidth(1), s.BorderColor(p.Success.Alpha(0.35)), s.Gap(3)).Children(func() {

							ui.Text(i18n.Tf("t_quickstart_save_ok_desc", i18n.Args{"count": len(qs.SaveResult.WrittenPaths)})).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Success))
							if qs.SaveResult.ReloadHint != "" {

								ui.Text(qs.SaveResult.ReloadHint).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
							}
						})
					}

					if m.hasCurrentQuickstartReloadPlan(req) && qs.ReloadPlan.RequiredBlockingCount() > 0 {
						planCopy := *qs.ReloadPlan

						ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Gap(10), s.Align(s.Center), s.Wrap(true), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.45))).Children(func() {

							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Warning), s.NoShrink(true))

							ui.Text(i18n.Tf("t_client_reload_banner_title", i18n.Args{"count": planCopy.RequiredBlockingCount()})).
								Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Warning), s.Grow(1))
							uikit.RenderPrimaryAction(p, "qs-manage-reload", uikit.IconRefresh, i18n.T("t_client_reload_banner_btn_manage"), func() {
								if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
									reloadPort.PromptClientReload(planCopy)
								}
							})

						})
					}

					if qs.ProbeResult != nil {
						pr := *qs.ProbeResult
						bg, fg := p.WarningSoft, p.Warning
						if pr.OK {
							bg, fg = p.SuccessSoft, p.Success
						} else if pr.Category == modelfetch.ProbeAuth || pr.Category == modelfetch.ProbeQuota {
							bg, fg = p.DangerSoft, p.Danger
						}

						ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(fg.Alpha(0.35))).Children(func() {

							ui.Text(m.maskFreeText(localizeProbeDiagnosis(pr))).Style(s.FontSize(p.FS(12)), s.TextColor(fg))
						})
					}

					// 一键启动区

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Row().Style(s.Gap(10), s.Wrap(true), s.Align(s.End)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(260), s.Gap(4)).Children(func() {
							uikit.RenderFieldLabel(p, i18n.T("t_quickstart_field_workdir"), "")
							uikit.RenderStyledInputDynamicPassword(p, "qs-workdir-inp", &qs.LaunchWorkDir, m.maskPath(m.quickstartActiveEnv().HomeDir), i18n.T("t_quickstart_field_workdir"), func() bool {
								m.stepRev.Track()
								return m.privacyMask() && privacy.MaskPath(qs.LaunchWorkDir) != qs.LaunchWorkDir
							})
						})
						uikit.RenderPrimaryAction(p, "qs-launch-now", uikit.IconPlay, i18n.T("t_quickstart_btn_launch_now"), func() {
							m.launchQuickstartTarget()
						})

						uikit.RenderPillButton(p, "qs-go-agents", uikit.IconAgents, i18n.T("t_quickstart_btn_open_agents"), false, func() {
							if m.host != nil {
								m.host.Navigate(host.ModuleAgents, nil)
							}
						})

					})
					})
				})
			})
		})
	})
}

func (m *Module) renderQuickstartBottomDock(p uikit.Palette) {
	qs := &m.state
	envs := m.quickstartSelectableEnvs()

	dockRow := ui.Row().Key("qs-bottom-dock").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 16), s.Gap(12), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Border), s.BorderWidth(1, 0, 0, 0))
	dockSize := dockRow.Size()
	ui.Watch(func() float32 { return dockSize.Get().Height }, func(h, _ float32) {
		if h > 0 {
			qs.LayoutDockH = h
		}
	})
	dockRow.Children(func() {
		// 左侧：目标运行环境常驻切换条（覆盖本机与 WSL，全 5 步随时可看可切；极多环境时限高滚动防侵占主内容区）
		ui.Row().Style(s.Grow(1), s.MinWidth(260), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {

				ui.Icon(uikit.IconEnv).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))

				ui.Text(i18n.T("t_quickstart_env_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			})
			renderChips := func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					for _, e := range envs {
						eCopy := e
						active := qs.EnvID == eCopy.ID || (qs.EnvID == "" && eCopy.IsPrimary)
						m.renderQuickstartEnvDockChip(p, eCopy, active, func() {
							m.setQuickstartEnv(eCopy)
						})
					}
				})
			}

			if len(envs) > 6 {
				ui.ScrollView().Key("qs-env-dock-scroll").Style(s.Grow(1), s.MinWidth(0), s.MaxHeight(84)).Children(renderChips)
			} else {
				renderChips()
			}
		})

		// 右侧：步骤前后切换动作按钮
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
			if qs.Step > 1 {
				uikit.RenderPillButton(p, "qs-prev", nil, i18n.T("t_quickstart_btn_prev"), false, func() {
					qs.ShowAPIKey = false
					qs.Step--
				})

			}
			if qs.Step < 5 {
				uikit.RenderPrimaryAction(p, "qs-next", uikit.IconChevronRight, i18n.T("t_quickstart_btn_next"), func() {
					qs.ShowAPIKey = false
					qs.Step++
					if qs.Step == 2 && !qs.DoctorScanned && !qs.DoctorBusy {
						m.runQuickstartDoctorAsync(true)
					}
				})

			}
		})
	})
}

func relayTierLabel(e relaydir.RelayEntry) string {
	if e.IsTemplate {
		return i18n.T("t_relaydir_cat_self_hosted")
	}
	switch e.Tier {
	case relaydir.TierFeaturedEcosystem:
		return i18n.T("t_relaydir_cat_ecosystem")
	case relaydir.TierRelayVerified:
		return i18n.T("t_relaydir_cat_verified")
	case relaydir.TierCNCloud:
		return i18n.T("t_relaydir_cat_cn_cloud")
	case relaydir.TierOfficial:
		return i18n.T("t_relaydir_cat_official")
	default:
		return i18n.T("t_relaydir_cat_community")
	}
}

type qsSyncModalBodyKey struct {
	modalRev     uint64
	busy         bool
	editID       string
	statusMsg    string
	errMsg       string
	totalCount   int
	onlineCount  int
	userEntryCnt int
	privacyMask  bool
}

func (m *Module) renderQuickstartSyncModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.state.SyncModal.Open
	}, func() {
		sm := &m.state.SyncModal
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("quickstart-sync-modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					if !sm.Busy {
						sm.Open = false
					}
				}),
				Busy: func() bool {
					m.modalRev.Track()
					return sm.Busy
				},
			})
			back := ui.Box().Key("qs-sync-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(37)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 37)
			ui.Column().Key("qs-sync-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(38)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("qs-sync-panel").Selectable().Style(s.Width(m.coreModalWidth(580, 40)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 680, 16)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_relaydir_sync_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_relaydir_sync_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderIconButton(p, "qs-sync-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !sm.Busy {
								sm.Open = false
								m.bumpModal()
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					})

					// ScrollView 放在 DynamicOn 外部只挂载一次，滚距永不回顶
					ui.ScrollView().Key("qs-sync-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() qsSyncModalBodyKey {
							m.modalRev.Track()
							totalCnt, onlineCnt := 0, 0
							if m.relayDir != nil {
								st := m.relayDir.Status(m.cfg().RelayDir.FeedURL)
								totalCnt = st.TotalCount
								onlineCnt = st.OnlineCount
							}
							return qsSyncModalBodyKey{
								modalRev:     m.modalRev.Peek(),
								busy:         sm.Busy,
								editID:       sm.EditID,
								statusMsg:    sm.StatusMsg,
								errMsg:       sm.ErrMsg,
								totalCount:   totalCnt,
								onlineCount:  onlineCnt,
								userEntryCnt: len(m.userCustomRelayEntries()),
								privacyMask:  m.privacyMask(),
							}
						}, func(_ qsSyncModalBodyKey) {
							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								feedURL := m.cfg().RelayDir.FeedURL

								if m.relayDir != nil {
									st := m.relayDir.Status(feedURL)
									ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_relaydir_status_total", i18n.Args{"count": st.TotalCount}))
										uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_relaydir_status_builtin", i18n.Args{"count": st.BuiltinCount}))
										if st.OnlineCount > 0 {
											uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_relaydir_status_online", i18n.Args{"count": st.OnlineCount}))
										}
									})
								}
								uikit.RenderFieldLabel(p, i18n.T("t_relaydir_feed_url_label"), "")
								uikit.RenderStyledInputDynamicPassword(p, "qs-sync-feed", &sm.FeedURLDraft, "https://.../manifest.json", i18n.T("t_relaydir_feed_url_label"), func() bool {
									m.modalRev.Track()
									return m.privacyMask() && privacy.IsPrivateEndpoint(sm.FeedURLDraft)
								})
								ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
									syncLbl := i18n.T("t_relaydir_btn_sync_now")
									if sm.Busy {
										syncLbl = i18n.T("t_quickstart_probing")
									}
									uikit.RenderPrimaryAction(p, "qs-sync-go", uikit.IconRefresh, syncLbl, func() {
										if !sm.Busy {
											m.syncRelayDirectoryOnlineAsync()
											m.bumpModal()
										} else {
											uikit.MarkScopedUpdate()
										}
									})

									if m.relayDir != nil && m.relayDir.Status(feedURL).OnlineCount > 0 {
										uikit.RenderPillButton(p, "qs-sync-clear", uikit.IconTrash, i18n.T("t_relaydir_btn_clear_online"), false, func() {
											_ = m.relayDir.ClearOnline()
											sm.StatusMsg = i18n.T("t_relaydir_online_cleared")
											m.bumpModal()
											m.bumpStep()
										})
									}
								})

								ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
								formTitle := i18n.T("t_relaydir_custom_title")
								submitLbl := i18n.T("t_relaydir_btn_add_custom")
								submitIco := uikit.IconPlus
								if strings.TrimSpace(sm.EditID) != "" {
									formTitle = i18n.T("t_relaydir_custom_edit_title")
									submitLbl = i18n.T("t_relaydir_btn_save_custom")
									submitIco = uikit.IconCheck
								}

								ui.Text(formTitle).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(180)).Children(func() {
										uikit.RenderStyledInput(p, "qs-add-name", &sm.AddName, i18n.T("t_relaydir_custom_name_ph"), i18n.T("t_relaydir_custom_name_ph"), false)
									})
									ui.Column().Style(s.Grow(1), s.MinWidth(220)).Children(func() {
										uikit.RenderStyledInputDynamicPassword(p, "qs-add-url", &sm.AddBaseURL, "https://api.example.com/v1", i18n.T("t_quickstart_field_base_url"), func() bool {
											m.modalRev.Track()
											return m.privacyMask() && privacy.IsPrivateEndpoint(sm.AddBaseURL)
										})
									})
								})
								uikit.RenderStyledInputDynamicPassword(p, "qs-add-home", &sm.AddHomepage, i18n.T("t_relaydir_custom_homepage_ph"), i18n.T("t_relaydir_custom_homepage_ph"), func() bool {
									m.modalRev.Track()
									return m.privacyMask() && privacy.IsPrivateEndpoint(sm.AddHomepage)
								})
								ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
									uikit.RenderPillButton(p, "qs-add-submit", submitIco, submitLbl, strings.TrimSpace(sm.EditID) != "", func() {
										m.addCustomUserRelayEntry()
										m.bumpModal()
										m.bumpStep()
									})

									if strings.TrimSpace(sm.EditID) != "" {
										uikit.RenderPillButton(p, "qs-add-cancel-edit", uikit.IconClose, i18n.T("t_modals_action_cancel"), false, func() {
											m.cancelEditCustomUserRelay()
											m.bumpModal()
										})
									}
								})

								if sm.StatusMsg != "" {
									ui.Text(m.maskFreeText(sm.StatusMsg)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Success))
								}

								if sm.ErrMsg != "" {
									ui.Text(m.maskFreeText(sm.ErrMsg)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
								}

								// 已保存的用户自定义中转列表（支持编辑 / 删除）
								userEntries := m.userCustomRelayEntries()
								if len(userEntries) > 0 {
									ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(i18n.T("t_relaydir_custom_list_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
										uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d", len(userEntries)))
									})
									ui.Column().Style(s.Gap(6)).Children(func() {
										for _, ue := range userEntries {
											uCopy := ue
											isEditing := sm.EditID == uCopy.ID
											rowBg := p.SurfaceSub
											rowBorder := p.Border
											if isEditing {
												rowBg = p.AccentSoft
												rowBorder = p.AccentBorder
											}

											ui.Row().Key("qs-uentry-"+uCopy.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder)).Children(func() {
												ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
													ui.Text(m.maskFreeText(uCopy.Name)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
													ui.Text(m.maskEndpoint(firstNonEmpty(primaryEndpointOfRelay(uCopy), uCopy.Homepage, "-"))).
														Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
												})
												uikit.RenderPillButton(p, "qs-ued-"+uCopy.ID, uikit.IconEdit, i18n.T("t_relaydir_btn_edit_custom"), isEditing, func() {
													m.startEditCustomUserRelay(uCopy)
													m.bumpModal()
												})

												uikit.RenderPillButton(p, "qs-udel-"+uCopy.ID, uikit.IconTrash, i18n.T("t_relaydir_btn_delete_custom"), false, func() {
													m.deleteCustomUserRelayEntry(uCopy)
													m.bumpModal()
													m.bumpStep()
												})
											})
										}
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderQuickstartImportModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.state.ImportModal.Open
	}, func() {
		im := &m.state.ImportModal
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("quickstart-import-modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					im.Open = false
				}),
			})
			back := ui.Box().Key("qs-imp-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(37)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 37)
			ui.Column().Key("qs-imp-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(38)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("qs-imp-panel").Selectable().Style(s.Width(m.coreModalWidth(540, 40)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_quickstart_import_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_quickstart_import_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderIconButton(p, "qs-imp-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							im.Open = false
							m.bumpModal()
						})
					})
					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						ui.Text(i18n.T("t_quickstart_import_desc")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						uikit.RenderStyledInputDynamicPassword(p, "qs-imp-uri-inp", &im.RawURI, "agentdeck://v1/import?... / ccswitch://v1/import?...", i18n.T("t_quickstart_import_title"), func() bool {
							m.modalRev.Track()
							return m.privacyMask() && strings.TrimSpace(im.RawURI) != ""
						})
						ui.Show(func() bool {
							m.modalRev.Track()
							return im.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return im.ErrMsg
							}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "qs-imp-cancel", nil, i18n.T("t_accounts_action_cancel"), false, func() {
							im.Open = false
							m.bumpModal()
						})

						uikit.RenderPrimaryAction(p, "qs-imp-apply", uikit.IconCheck, i18n.T("t_quickstart_import_apply"), func() {
							m.applyImportURIInUI(im.RawURI, false)
							m.bumpModal()
							m.bumpStep()
						})
					})
				})
			})
		})
	})
}

type qsModelPickerHeaderKey struct {
	modalRev  uint64
	field     string
	isLive    bool
	liveCount int
}

type qsModelPickerControlsKey struct {
	modalRev        uint64
	field           string
	hasCreds        bool
	fetching        bool
	isLive          bool
	includeNonChat  bool
	filteredNonChat int
	fieldErr        string
}

type qsModelPickerListKey struct {
	modalRev       uint64
	field          string
	search         string
	searchRev      uint64
	curVal         string
	isLive         bool
	liveCount      int
	includeNonChat bool
	fieldErr       string
}

func (m *Module) renderQuickstartModelPickerModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.state.ModelPicker.Open
	}, func() {
		mp := &m.state.ModelPicker
		qs := &m.state
		c := ui.Current()
		mpSearchRev := ui.NewSignal[uint64](0)

		effectiveField := func() string {
			if mp.Field == "" {
				return "model"
			}
			return mp.Field
		}

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("quickstart-model-picker", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					mp.Open = false
				}),
			})
			back := ui.Box().Key("qs-mp-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)
			ui.Column().Key("qs-mp-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37)).PassThrough(true).Style(uikit.ModalMotion).Children(func() {
				panel := ui.Column().Key("qs-mp-panel").Selectable().Style(s.Width(m.coreModalWidth(540, 40)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 580, 16)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.Tf("t_quickstart_model_picker_title", i18n.Args{"field": m.quickstartModelFieldLabel(effectiveField())}))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					// 标题栏：字段名 + 实时/预设来源徽标 + 关闭按钮
					ui.DynamicOn(func() qsModelPickerHeaderKey {
						m.modalRev.Track()
						m.stepRev.Track()
						fid := effectiveField()
						fieldRes, _, isLive := m.quickstartFetchStateForField(fid)
						liveCnt := 0
						if fieldRes != nil {
							liveCnt = len(fieldRes.Models)
						}
						return qsModelPickerHeaderKey{
							modalRev:  m.modalRev.Peek(),
							field:     fid,
							isLive:    isLive,
							liveCount: liveCnt,
						}
					}, func(hk qsModelPickerHeaderKey) {
						fieldLbl := m.quickstartModelFieldLabel(hk.field)
						ui.Row().Style(s.Padding(11, 15), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(i18n.Tf("t_quickstart_model_picker_title", i18n.Args{"field": fieldLbl})).
								Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
							if hk.isLive {
								badgeBg, badgeFg := p.SuccessSoft, p.Success
								if hk.liveCount == 0 {
									badgeBg, badgeFg = p.WarningSoft, p.Warning
								}
								uikit.RenderBadge(p, badgeBg, badgeFg, i18n.Tf("t_quickstart_model_picker_live_badge", i18n.Args{"count": hk.liveCount}))
							} else {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_quickstart_model_picker_preset_badge"))
							}
							uikit.RenderIconButton(p, "qs-mp-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								mp.Open = false
								m.bumpModal()
							})
						})
					})

					// 固定搜索筛选与拉取控制栏（输入框位于 DynamicOn 外部，打字永不失焦）
					ui.Column().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.NoShrink(true), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(200)).Children(func() {
								uikit.RenderStyledInput(p, "qs-mp-search", &mp.Search, i18n.T("t_quickstart_model_filter_placeholder"), i18n.T("t_quickstart_model_filter_placeholder"), false).OnChange(func() {
									mpSearchRev.Set(mpSearchRev.Peek() + 1)
								})
							})
							ui.DynamicOn(func() [2]bool {
								m.modalRev.Track()
								m.stepRev.Track()
								return [2]bool{strings.TrimSpace(qs.BaseURL) != "" && strings.TrimSpace(qs.APIKey) != "", qs.FetchingModels}
							}, func(flags [2]bool) {
								if !flags[0] {
									return
								}
								fetchLbl := i18n.T("t_quickstart_btn_fetch_models")
								if flags[1] {
									fetchLbl = i18n.T("t_quickstart_fetching_models")
								}
								uikit.RenderPillButton(p, "qs-mp-fetch", uikit.IconRefresh, fetchLbl, flags[1], func() {
									m.fetchQuickstartModelsAndInspectAsync()
									m.bumpModal()
								})
							})
						})

						ui.DynamicOn(func() qsModelPickerControlsKey {
							m.modalRev.Track()
							m.stepRev.Track()
							fid := effectiveField()
							fieldRes, fieldErr, isLive := m.quickstartFetchStateForField(fid)
							nonChat := 0
							if fieldRes != nil {
								nonChat = fieldRes.FilteredNonChat
							}
							return qsModelPickerControlsKey{
								modalRev:        m.modalRev.Peek(),
								field:           fid,
								hasCreds:        strings.TrimSpace(qs.BaseURL) != "" && strings.TrimSpace(qs.APIKey) != "",
								fetching:        qs.FetchingModels,
								isLive:          isLive,
								includeNonChat:  qs.IncludeNonChat,
								filteredNonChat: nonChat,
								fieldErr:        fieldErr,
							}
						}, func(ck qsModelPickerControlsKey) {
							if ck.isLive || ck.filteredNonChat > 0 {
								nonChatLbl := i18n.T("t_quickstart_include_non_chat")
								if !ck.includeNonChat && ck.filteredNonChat > 0 {
									nonChatLbl = i18n.Tf("t_quickstart_include_non_chat_count", i18n.Args{"count": ck.filteredNonChat})
								}
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
									uikit.RenderToggleChip(p, "qs-mp-nonchat", nonChatLbl, ck.includeNonChat, func() {
										qs.IncludeNonChat = !qs.IncludeNonChat
										if strings.TrimSpace(qs.BaseURL) != "" && strings.TrimSpace(qs.APIKey) != "" {
											m.fetchQuickstartModelsAndInspectAsync()
										}
										m.bumpModal()
										m.bumpStep()
									})
								})
							} else {
								ui.Text(i18n.T("t_quickstart_model_picker_preset_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
							}
						})
					})

					// 固定上限错误提示条
					ui.DynamicOn(func() [2]any {
						m.modalRev.Track()
						m.stepRev.Track()
						_, fieldErr, _ := m.quickstartFetchStateForField(effectiveField())
						return [2]any{fieldErr, m.privacyMask()}
					}, func(st [2]any) {
						fieldErr := st[0].(string)
						if fieldErr == "" {
							return
						}
						ui.ScrollView().Key("qs-mp-err-scroll").Style(s.Width(s.Fill), s.MaxHeight(84), s.NoShrink(true), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12), s.Background(p.DangerSoft)).Children(func() {
								ui.Text(m.maskFreeText(fieldErr)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Danger)).Direction(ui.LeftToRight)
							})
						})
					})

					ui.DynamicOn(func() qsModelPickerListKey {
						m.modalRev.Track()
						m.stepRev.Track()
						fid := effectiveField()
						fieldRes, fieldErr, isLive := m.quickstartFetchStateForField(fid)
						liveCnt := 0
						if fieldRes != nil {
							liveCnt = len(fieldRes.Models)
						}
						return qsModelPickerListKey{
							modalRev:       m.modalRev.Peek(),
							field:          fid,
							search:         mp.Search,
							searchRev:      mpSearchRev.Get(),
							curVal:         strings.TrimSpace(m.quickstartModelFieldValue(fid)),
							isLive:         isLive,
							liveCount:      liveCnt,
							includeNonChat: qs.IncludeNonChat,
							fieldErr:       fieldErr,
						}
					}, func(lk qsModelPickerListKey) {
						options, _, exactMatched := m.quickstartModelOptionsAndExactMatch(lk.field, lk.search)
						searchTrim := strings.TrimSpace(lk.search)

						ui.Column().Style(s.Width(s.Fill)).Children(func() {
							// 中间虚拟化模型列表（300-600+ 模型下仅构建可视窗口行）
							if len(options) == 0 {
								emptyMsg := i18n.T("t_quickstart_model_picker_empty")
								if lk.isLive && searchTrim == "" {
									emptyMsg = i18n.T("t_quickstart_model_picker_live_empty")
								}
								ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12)).Children(func() {
									ui.Row().Style(s.Width(s.Fill), s.Padding(14, 12), s.Radius(9), s.Background(p.SurfaceSub), s.Align(s.Center), s.Gap(8)).Children(func() {
										ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(14, 14), s.TextColor(p.TextMuted), s.NoShrink(true))
										ui.Text(emptyMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
									})
								})
							} else {
								winH := c.Size().Peek().Height
								maxListH := float32(340)
								if lk.fieldErr != "" {
									maxListH = 260
								}
								if winH > 0 {
									avail := winH - 250
									if lk.fieldErr != "" {
										avail -= 84
									}
									if avail < 140 {
										avail = 140
									}
									if avail < maxListH {
										maxListH = avail
									}
								}
								listH := maxListH
								if est := float32(len(options))*40 + 16; est < listH {
									if est < 140 {
										listH = 140
									} else {
										listH = est
									}
								}
								ui.Box().Style(s.Width(s.Fill), s.Height(listH), s.Overflow(s.Clip)).Children(func() {
									ui.List(options, func(o quickstartModelOption) string { return o.ID }, func(oCopy quickstartModelOption, _ ui.ListRow) {
										active := strings.EqualFold(lk.curVal, oCopy.ID)
										rowStyle := s.Of(s.Background(p.Card), s.Hover(s.Background(p.CardHover)))
										if active {
											rowStyle = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.Accent))
										}
										row := ui.ButtonBase().Key("qs-mp-opt-"+oCopy.ID).Style(s.Width(s.Fill), s.MinHeight(34), s.Padding(6, 10), s.Radius(8), s.Align(s.Center), s.Justify(s.Start), s.Gap(8), s.Cursor(s.CursorPointer), rowStyle).Label(oCopy.ID)
										fg := p.Text
										if active {
											fg = p.Accent
										}
										row.Children(func() {
											ui.Text(oCopy.ID).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(fg), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
											if oCopy.Recommended {
												uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_onboarding_recommended"))
											}
											if oCopy.OwnedBy != "" {
												uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, oCopy.OwnedBy)
											}
											if active {
												ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
											}
										})
										row.OnClick(m.modalRev.Action(func() {
											m.applyQuickstartModelSelection(lk.field, oCopy.ID)
										}))
									}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8, 12), s.Gap(4)).Key("qs-mp-list-" + lk.field)
								})
							}

							// 底部操作条：支持一键套用自定义搜索词或关闭
							ui.Row().Style(s.Width(s.Fill), s.Padding(9, 14), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
								if searchTrim != "" && !exactMatched {
									uikit.RenderPrimaryAction(p, "qs-mp-use-custom", uikit.IconCheck, i18n.Tf("t_quickstart_model_picker_use_custom", i18n.Args{"model": uikit.TruncateText(searchTrim, 28)}), func() {
										m.applyQuickstartModelSelection(lk.field, searchTrim)
									})
								}
								ui.Spacer()
								uikit.RenderPillButton(p, "qs-mp-cancel", nil, i18n.T("t_modals_action_close"), false, func() {
									mp.Open = false
									m.bumpModal()
								})
							})
						})
					})
				})
			})
		})
	})
}
