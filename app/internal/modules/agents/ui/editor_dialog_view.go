package ui

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/agents/contract"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type editorDrawerMountKey struct {
	open       bool
	remoteMode bool
	agentKey   string
	remoteHost string
	remotePath string
}

type editorHeaderKey struct {
	agentKey         string
	remoteMode       bool
	remoteHostName   string
	remotePath       string
	loadedPath       string
	subTab           int
	fileIdx          int
	fileCount        int
	dirtyMask        uint64
	snapCount        int
	externalModified bool
	validationErr    string
	privacyMask      bool
}

type editorContentKey struct {
	subTab      int
	codeEd      *editor.State
	diffEd      *editor.DiffState
	remote      bool
	agentKey    string
	privacyMask bool
	redactedGen uint64
}

type editorVisualTOCKey struct {
	agentKey      string
	activeSection int
	paramCount    int
	profileCount  int
	accountCount  int
	mapRuleCount  int
	basicDirty    bool
	paramsDirty   bool
}

type editorVisualSectionMountKey struct {
	agentKey string
	section  int
}

type editorBasicPresetsKey struct {
	agentKey        string
	baseURL         string
	presetsExpanded bool
}

type editorBasicToolsKey struct {
	wire         string
	online       bool
	contextKey   string
	pickerOpen   bool
	fetching     bool
	fetchErr     string
	fetchResPtr  *endpointFetchResult
	probing      bool
	probeResPtr  *endpointProbeResult
	ollamaActive bool
	lmsActive    bool
	privacyMask  bool
}

type editorBasicChipsKey struct {
	agentKey string
	wireAPI  string
	authMode string
}

type editorContextWindowKey struct {
	agentKey    string
	current     string
	initial     string
	compactCur  string
	model       string
	fetchResPtr *endpointFetchResult
}

type editorAutoCompactKey struct {
	agentKey string
	envKind  envscan.Kind
	current  string
	initial  string
}

type editorParamsListKey struct {
	agentKey        string
	fileIdx         int
	loadedPath      string
	filter          string
	paramsStructRev uint64
	bufVersion      uint64
	privacyMask     bool
}

type editorRawTOCKey struct {
	loadedPath    string
	loadedFormat  formats.Format
	bufVersion    uint64
	origLen       int
	activeTOCID   string
	activeTOCLine int
	privacyMask   bool
}

type editorFooterKey struct {
	agentKey          string
	remoteMode        bool
	subTab            int
	visualSec         int
	saving            bool
	paramsDirty       bool
	hasBaseline       bool
	snapCount         int
	loadedPath        string
	reloadKey         string
	blockingCnt       int
	activeProfileID   string
	activeProfileName string
	syncActiveProfile bool
	upstreamChanged   bool
	privacyMask       bool
}

func dialogWidthForWindow(winW float32) float32 {
	if winW <= 0 {
		return 960
	}
	w := min(float32(1080), max(float32(720), winW*0.82))
	maxW := max(float32(320), winW-48)
	if w > maxW {
		w = maxW
	}
	return w
}

func dialogHeightForWindow(winH float32) float32 {
	if winH <= 0 {
		return 680
	}
	h := min(float32(780), max(float32(520), winH*0.84))
	maxH := max(float32(320), winH-48)
	if h > maxH {
		h = maxH
	}
	return h
}

func dialogTOCWidthForWindow(winW float32) float32 {
	if winW > 0 && winW < 880 {
		return 178
	}
	return 210
}

// 密集文字保持实底，避免卡片和编辑区叠字，也省去整块弹窗的背景采样。
func styleAgentDialog(panel ui.Element, p uikit.Palette, radius float32) {
	p.UseLiquidGlass, p.DrawerBlurRadius = false, 0
	p.Drawer = p.Drawer.Alpha(1)
	uikit.StyleFloatingPanel(panel, p, radius, false)
}

// renderEditorDrawer 渲染 Agent 居中配置大弹窗 Dialog（左侧双模式 TOC + 新手减负可视化 + 源码大纲跳转）。
func (m *Module) renderEditorDrawer(p uikit.Palette) {
	winSize := ui.Current().Size()

	ui.DynamicOn(func() editorDrawerMountKey {
		m.editorRev.Track()
		if !m.editorDrawer.Open {
			return editorDrawerMountKey{}
		}
		_, _, hasAgent := m.findAgentByKey(m.editorDrawer.AgentKey)
		if !hasAgent && !m.editorDrawer.RemoteMode {
			return editorDrawerMountKey{}
		}
		mk := editorDrawerMountKey{
			open:       true,
			remoteMode: m.editorDrawer.RemoteMode,
			agentKey:   m.editorDrawer.AgentKey,
		}
		if m.editorDrawer.RemoteMode && !hasAgent {
			mk.remoteHost = m.editorDrawer.RemoteHostID
			mk.remotePath = m.editorDrawer.RemotePath
		}
		return mk
	}, func(mk editorDrawerMountKey) {
		if !mk.open {
			return
		}
		ag, _, hasAgent := m.findAgentByKey(m.editorDrawer.AgentKey)
		if !hasAgent && !m.editorDrawer.RemoteMode {
			return
		}

		ui.Overlay(func() {
			// 注意：MyGo 1.0 仅对 ui.Overlay 直接一级子元素触发 Enter/Exit 动效，禁止在外层再套无动效包装 Box！
			mask := uikit.NewDialogMaskLock("agents_editor_drawer", uikit.DialogMaskLockOptions{
				OnClose: m.editorRev.Action(func() {
					m.CloseEditorDrawer()
					if m.editorDrawer.Open {
						uikit.TriggerDialogMaskShake("agents_editor_drawer")
					}
				}),
				Busy: func() bool {
					m.editorRev.Track()
					return m.editorDrawer.Saving || m.editorDrawer.Loading
				},
			})
			back := ui.Box().Key("agent-editor-backdrop").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(20), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 20)

			drawerTitle := i18n.Tf("t_agents_drawer_title", i18n.Args{"name": ag.Spec.Name})
			if m.editorDrawer.RemoteMode {
				drawerTitle = i18n.Tf("t_agents_drawer_remote_title", i18n.Args{"file": path.Base(m.editorDrawer.RemotePath)})
			}

			// 使用直接一级 Overlay 全屏 Flex 居中容器挂接 EditorModalMotion，确保在开发态 Inspector 停靠、
			// 任意显示缩放与窗口尺寸下始终严格居中，同时对称预留顶栏安全区与底部遮罩提示留空。
			padV := max(float32(48), uikit.OverlaySafeTop(ui.Current())+2)
			ui.Column().Key("agent-editor-center-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Padding(padV, 24, padV, 24),
				style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(21), uikit.EditorModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("agent-editor-panel").Selectable().Style(
					style.Width(func() float32 { return dialogWidthForWindow(winSize.Get().Width) }),
					style.MaxWidth(style.Percent(100)),
					style.Height(func() float32 { return dialogHeightForWindow(winSize.Get().Height) }),
					style.MaxHeight(style.Percent(100)),
					style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.Tf("t_agents_drawer_aria_label", i18n.Args{"title": drawerTitle})).Disabled(func() bool {
					m.editorRev.Track()
					return m.editorDrawer.Saving
				})
				styleAgentDialog(panel, p, 14)
				mask.BindPanel(panel)

				panel.Children(func() {
					// 1. 顶栏 + 子页签 + 文件切换药丸 + 外部变更/校验警告
					m.renderEditorDialogHeader(p)

					// 2. 主内容区（含左侧双模式 TOC；ScrollView 挂载在局部 DynamicOn 外部永不回顶）
					ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Disabled(func() bool {
						m.editorRev.Track()
						return m.editorDrawer.Loading
					}).Children(func() {
						ui.DynamicOn(func() editorContentKey {
							m.editorRev.Track()
							subTab := m.editorDrawer.SubTab
							if m.editorDrawer.RemoteMode && subTab != 1 && subTab != 2 {
								subTab = 1
							}
							ck := editorContentKey{
								subTab:      subTab,
								remote:      m.editorDrawer.RemoteMode,
								agentKey:    m.editorDrawer.AgentKey,
								privacyMask: m.privacyMask() && !m.editorDrawer.RevealRawForEdit,
							}
							if ck.privacyMask {
								ck.redactedGen = m.editorDrawer.redactedCacheGen
							}
							if subTab == 1 {
								ck.codeEd = m.editorDrawer.CodeEditor
							} else if subTab == 2 {
								ck.diffEd = m.editorDrawer.DiffViewer
							}
							return ck
						}, func(ck editorContentKey) {
							switch ck.subTab {
							case 0:
								m.renderEditorVisualWorkspace(p, winSize)
							case 1:
								m.renderEditorRawWorkspace(p, winSize)
							case 2:
								m.renderEditorDiffTab(p)
							case 3:
								m.renderEditorSnapshotsWorkspace(p)
							}
						})
					})

					// 3. 底部操作保存栏
					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					m.renderEditorFooterRegion(p)
				})
			})
		})
	})
}

func (m *Module) isEditorConfigFileDirty(absPath string, idx int) bool {
	d := &m.editorDrawer
	if f := d.DraftFiles[absPath]; f != nil && f.buffer != nil {
		return f.modified()
	}
	if idx == d.FileIndex && d.EditBuf != nil {
		if d.EditBuf.Modified() {
			return true
		}
		return d.EditBuf.String() != d.OriginalText
	}
	return false
}

func (m *Module) renderEditorDialogHeader(p uikit.Palette) {
	ui.DynamicOn(func() editorHeaderKey {
		m.editorRev.Track()
		curAg, _, _ := m.findAgentByKey(m.editorDrawer.AgentKey)
		var dirtyMask uint64
		for i, f := range curAg.Files {
			if i < 64 && m.isEditorConfigFileDirty(f.AbsPath, i) {
				dirtyMask |= 1 << uint(i)
			}
		}
		return editorHeaderKey{
			agentKey:         m.editorDrawer.AgentKey,
			remoteMode:       m.editorDrawer.RemoteMode,
			remoteHostName:   m.editorDrawer.RemoteHostName,
			remotePath:       m.editorDrawer.RemotePath,
			loadedPath:       m.editorDrawer.LoadedPath,
			subTab:           m.editorDrawer.SubTab,
			fileIdx:          m.editorDrawer.FileIndex,
			fileCount:        len(curAg.Files),
			dirtyMask:        dirtyMask,
			snapCount:        len(m.editorDrawer.Snapshots),
			externalModified: m.editorDrawer.ExternalModified,
			validationErr:    m.editorDrawer.ValidationErr,
			privacyMask:      m.privacyMask(),
		}
	}, func(hk editorHeaderKey) {
		curAg, _, curHasAgent := m.findAgentByKey(hk.agentKey)
		curTitle := i18n.Tf("t_agents_drawer_title", i18n.Args{"name": curAg.Spec.Name})
		curSub := m.maskEnvLabel(curAg.Env.Label) + " · " + m.maskPath(hk.loadedPath)
		if hk.remoteMode {
			curTitle = i18n.Tf("t_agents_drawer_remote_title", i18n.Args{"file": path.Base(hk.remotePath)})
			curSub = "SSH · " + m.maskEnvLabel(hk.remoteHostName) + ":" + m.maskPath(hk.remotePath)
		}

		ui.Column().Style(style.Width(style.Fill), style.NoShrink(true)).Children(func() {
			// 第 1 行：Agent 图标、标题、环境与路径、快捷操作与关闭按钮
			ui.Row().Selectable().Style(
				style.Height(50), style.NoShrink(true), style.Padding(0, 16), style.Align(style.Center), style.Gap(8), style.Background(p.Card),
			).Children(func() {
				if hk.remoteMode && !curHasAgent {
					ui.Box().Style(
						uikit.SizeAttr(28, 28), style.Radius(7), style.Background(p.AccentSoft),
						style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					).Children(func() {
						ui.Icon(uikit.IconSFTP).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent))
					})
				} else {
					uikit.RenderAgentIcon(p, curAg.Spec.ID, 28)
				}
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Text(curTitle).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
					ui.Text(curSub).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
				})
				if hk.remoteMode {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_agents_drawer_sftp_badge"))
				}
				uikit.RenderPrivacyToggleButton(p, "ed-privacy", hk.privacyMask, true, func() {
					m.togglePrivacyMask()
				})
				if strings.TrimSpace(hk.loadedPath) != "" {
					uikit.RenderCopyPillButton(p, "ed-copy-path", i18n.T("t_agents_cfg_copy_path"), i18n.T("t_agents_copy_file_path"), hk.loadedPath, m.copyTextToClipboard)
				}
				uikit.RenderPillButton(p, "ed-open-dir", uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false, func() {
					if m.editorDrawer.RemoteMode {
						if wsPort, ok := host.UseService[sshcore.WorkspacePort](m.host); ok && wsPort != nil {
							wsPort.OpenRemoteFileInSFTP(m.editorDrawer.RemoteHostID, m.editorDrawer.RemotePath)
						} else {
							m.openRemoteParentInSFTP(m.editorDrawer.LoadedPath)
						}
					} else if !m.openRemoteParentInSFTP(m.editorDrawer.LoadedPath) {
						_ = registry.OpenInExplorer(m.editorDrawer.LoadedPath)
					}
					uikit.MarkScopedUpdate()
				})
				uikit.RenderIconButton(p, "ed-close", uikit.IconClose, i18n.T("t_agents_drawer_close_tip"), false, func() {
					m.CloseEditorDrawer()
				})
			})

			ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

			// 第 2 行：子模式分段切换（可视化 / 源码 / 差异 / 快照）+ 配置文件切换药丸
			ui.Row().Style(style.Padding(8, 16), style.Gap(8), style.Align(style.Center), style.Wrap(true), style.Background(p.SurfaceSub)).Children(func() {
				if hk.remoteMode {
					remTab := 0
					if hk.subTab == 2 {
						remTab = 1
					}
					remSig := uikit.BindInt(&remTab, func(v int) {
						m.editorDrawer.RevealRawForEdit = false
						m.editorDrawer.SubTab = v + 1
						m.bumpEditor()
					})
					uikit.RenderSegmented(p, remSig,
						i18n.T("t_agents_tab_raw"),
						i18n.T("t_agents_tab_diff"),
					).Key("ed-subtab-remote")
				} else {
					tabSig := uikit.BindInt(&m.editorDrawer.SubTab, func(_ int) {
						m.editorDrawer.RevealRawForEdit = false
						m.editorDrawer.ShowAPIKey = false
						m.bumpEditor()
					})
					uikit.RenderSegmented(p, tabSig,
						i18n.T("t_agents_tab_visual"),
						i18n.T("t_agents_tab_raw"),
						i18n.T("t_agents_tab_diff"),
						i18n.Tf("t_agents_tab_snapshots", i18n.Args{"count": hk.snapCount}),
					).Key("ed-subtab")
				}
				ui.Spacer()
				if len(curAg.Files) > 0 {
					ui.Row().Style(style.Gap(5), style.Align(style.Center), style.Wrap(true)).Children(func() {
						for i, f := range curAg.Files {
							idx := i
							fCopy := f
							label := filepath.Base(fCopy.AbsPath)
							if label == "" || label == "." {
								label = agentsSpecFileLabel(curAg.Spec.ID, fCopy.Spec)
							}
							exists := fCopy.Exists
							if m.isDemo() {
								_, exists = m.demoFiles[fCopy.AbsPath]
							}
							active := hk.fileIdx == idx
							btnAttrs := []style.Attr{
								style.Height(25), style.Padding(0, 9), style.Radius(99), style.Align(style.Center),
								style.Gap(5), style.Cursor(style.CursorPointer), style.NoShrink(true),
								style.BorderWidth(1), uikit.ControlMotion,
							}
							if active {
								btnAttrs = append(btnAttrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
							} else {
								btnAttrs = append(btnAttrs,
									style.Background(p.Card), style.BorderColor(p.Border),
									style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
								)
							}
							dirtyFile := idx < 64 && (hk.dirtyMask&(1<<uint(idx))) != 0
							dotCol := p.TextMuted
							if dirtyFile {
								dotCol = p.Warning
							} else if exists {
								dotCol = p.Success
							}
							fg := p.TextSecondary
							fw := 500
							if active {
								fg = p.Accent
								fw = 600
							} else if dirtyFile {
								fg = p.Text
							}
							pillAria := label
							if dirtyFile {
								pillAria = i18n.Tf("t_codews_tab_unsaved_a11y", i18n.Args{"file": label})
							}
							btn := ui.ButtonBase().Key(fmt.Sprintf("ed-file-%d", idx)).Style(btnAttrs...).Label(pillAria)
							btn.Children(func() {
								ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
								ui.Text(label).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.SingleLine(true)).Direction(ui.LeftToRight)
							})
							btn.OnClick(m.editorRev.Action(func() {
								if m.editorDrawer.RemoteMode {
									if rh, rp, isRem := parseRemoteURI(fCopy.AbsPath); isRem {
										if err := m.OpenRemoteFileInEditor(rh, curAg.Env.Label, rp, m.editorDrawer.SubTab); err == nil {
											m.editorDrawer.AgentKey = curAg.Key
											m.editorDrawer.FileIndex = idx
										}
									}
								} else {
									m.switchEditorFileAt(idx)
								}
							}))
						}
					})
				}
			})

			ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

			if hk.externalModified {
				ui.Row().Selectable().Style(style.Padding(7, 16), style.Gap(8), style.Background(p.WarningSoft), style.Align(style.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(i18n.T("t_agents_drawer_external_modified")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Warning), style.Grow(1))
					uikit.RenderPillButton(p, "ed-reload-disk", uikit.IconRefresh, i18n.T("t_agents_action_reload_disk"), false, func() {
						m.loadEditorFileAt(m.editorDrawer.FileIndex)
						m.bumpEditor()
					})
				})
			}

			if hk.validationErr != "" {
				ui.Row().Selectable().Style(style.Padding(7, 16), style.Gap(8), style.Background(p.DangerSoft), style.Align(style.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
					ui.Text(hk.validationErr).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger), style.Grow(1))
				})
			}
		})
	})
}

// --- 可视化双栏工作区：左侧 210px 固定 TOC + 右侧单屏内容（ScrollView 挂载在外永不回顶） ---

func (m *Module) renderEditorVisualWorkspace(p uikit.Palette, winSize ui.Reader[ui.Size]) {
	visualScroll := ui.NewScrollState()

	ui.Row().Key("ed-visual-split").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Align(style.Stretch)).Children(func() {
		// 左侧固定大纲 TOC 栏（独立持久化 ScrollView）
		ui.Column().Key("ed-visual-toc-rail").Style(
			style.Width(func() float32 { return dialogTOCWidthForWindow(winSize.Get().Width) }),
			style.NoShrink(true),
			style.Height(style.Fill),
			style.Background(p.Rail),
			style.BorderColor(p.Divider),
			style.BorderWidth(style.Pad(0, 1, 0, 0).Logical()),
		).Children(func() {
			ui.Row().Style(style.Padding(10, 12, 6, 12), style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(i18n.T("t_agents_cfg_toc_visual_title")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextMuted), style.SingleLine(true))
			})

			ui.ScrollView().Key("ed-visual-toc-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.DynamicOn(func() editorVisualTOCKey {
					m.editorRev.Track()
					m.listRev.Track()
					curAg, _, ok := m.findAgentByKey(m.editorDrawer.AgentKey)
					profCnt, accCnt, ruleCnt := 0, 0, 0
					if ok {
						profCnt = len(m.configProfilesForAgent(curAg.Env.ID, curAg.Spec.ID))
						accCnt = len(m.savedAccountsForAgent(curAg.Spec.ID, curAg.Env.ID))
						ruleCnt = len(m.agentGatewayModelMap(curAg))
					}
					return editorVisualTOCKey{
						agentKey:      m.editorDrawer.AgentKey,
						activeSection: clampVisualSection(m.editorDrawer.VisualSection),
						paramCount:    m.editorDrawer.visualParamCount(),
						profileCount:  profCnt,
						accountCount:  accCnt,
						mapRuleCount:  ruleCnt,
						basicDirty:    m.editorDrawer.hasAutoCompactChanges() || m.editorDrawer.hasContextWindowChanges(),
						paramsDirty:   m.editorDrawer.ParamsDirty,
					}
				}, func(tk editorVisualTOCKey) {
					tocItems := []struct {
						idx   int
						icon  *ui.SVG
						title string
						desc  string
						badge int
						dot   bool
					}{
						{0, uikit.IconLink, i18n.T("t_agents_cfg_sec_basic"), i18n.T("t_agents_cfg_sec_basic_desc"), 0, tk.basicDirty},
						{1, uikit.IconSliders, i18n.T("t_agents_cfg_sec_params"), i18n.T("t_agents_cfg_sec_params_desc"), tk.paramCount, tk.paramsDirty},
						{2, uikit.IconUser, i18n.T("t_agents_cfg_sec_profiles"), i18n.T("t_agents_cfg_sec_profiles_desc"), tk.profileCount + tk.accountCount, false},
						{3, uikit.IconSwitch, i18n.T("t_agents_cfg_sec_gateway"), i18n.T("t_agents_cfg_sec_gateway_desc"), tk.mapRuleCount, false},
					}

					ui.Column().Style(style.Padding(4, 8, 12, 8), style.Gap(4)).Children(func() {
						for _, it := range tocItems {
							item := it
							active := tk.activeSection == item.idx
							attrs := []style.Attr{
								style.Width(style.Fill),
								style.Padding(8, 8),
								style.Radius(8),
								style.Align(style.Center),
								style.Gap(7),
								style.Cursor(style.CursorPointer),
								style.BorderWidth(1),
								uikit.ControlMotion,
							}
							if active {
								attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
							} else {
								attrs = append(attrs,
									style.Background(style.Color{}),
									style.BorderColor(style.Color{}),
									style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Divider)),
								)
							}
							btn := ui.ButtonBase().Key(fmt.Sprintf("ed-vtoc-%d", item.idx)).Style(attrs...).Label(item.title)
							fg := p.TextSecondary
							fw := 500
							if active {
								fg = p.Accent
								fw = 700
							}
							btn.Children(func() {
								if active {
									ui.Box().Key("ed-vtoc-ind").Style(
										style.Width(2.5), style.Height(22), style.Radius(99), style.Background(p.Accent), style.NoShrink(true),
										uikit.TabIndicatorMotion("agent-cfg-toc"),
									)
								} else {
									ui.Box().Style(style.Width(2.5), style.Height(22), style.NoShrink(true))
								}
								ui.Icon(item.icon).Style(uikit.SizeAttr(14, 14), style.TextColor(fg), style.NoShrink(true))
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
										ui.Text(item.title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))
										if item.dot {
											ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(p.Warning), style.NoShrink(true))
										}
										if item.badge > 0 {
											ui.Box().Style(style.Padding(1, 5), style.Radius(99), style.Background(p.Card), style.NoShrink(true)).Children(func() {
												ui.Text(fmt.Sprintf("%d", item.badge)).
													Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true)).
													ContentTransition(uikit.NumericTransition)
											})
										}
									})
									ui.Text(item.desc).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted), style.SingleLine(true))
								})
							})
							btn.OnClick(m.editorRev.Action(func() {
								if m.editorDrawer.VisualSection != item.idx {
									m.editorDrawer.ShowAPIKey = false
									m.editorDrawer.VisualSection = item.idx
									visualScroll.ScrollTo(0, 0)
								}
							}))
						}
					})
				})
			})
		})

		// 右侧单屏内容区：ScrollView 位于 DynamicOn 外部只挂载一次，永不因局部交互重置滚距
		ui.ScrollView().Key("ed-visual-main-scroll").TrackScroll(visualScroll).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
			firstSection := true
			ui.DynamicOn(func() editorVisualSectionMountKey {
				m.editorRev.Track()
				return editorVisualSectionMountKey{
					agentKey: m.editorDrawer.AgentKey,
					section:  clampVisualSection(m.editorDrawer.VisualSection),
				}
			}, func(vk editorVisualSectionMountKey) {
				ag, _, ok := m.findAgentByKey(vk.agentKey)
				if !ok {
					return
				}
				section := ui.Column().Key(fmt.Sprintf("ed-vsec-%s-%d", vk.agentKey, vk.section)).Selectable().Style(
					style.Width(style.Fill), style.Padding(14, 18, 20, 18), style.Gap(12),
				)
				if !firstSection {
					section.Style(uikit.PageEnterMotion)
				}
				firstSection = false
				section.Children(func() {
					if (vk.section == 0 || vk.section == 3) && !registry.SupportsVisualConnection(ag.Spec.ID) {
						ui.Text(i18n.T("t_provider_raw_only")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
						uikit.RenderPillButton(p, "ed-connection-raw", uikit.IconCode, i18n.T("t_agents_cfg_params_goto_raw"), true, func() {
							m.editorDrawer.SubTab = 1
							m.bumpEditor()
						})
						return
					}
					switch vk.section {
					case 0:
						m.renderEditorVisualBasicSection(p, ag)
					case 1:
						m.renderEditorVisualParamsSection(p, ag)
					case 2:
						m.renderEditorVisualProfilesAccountsSection(p, ag)
					case 3:
						m.renderEditorVisualGatewaySection(p, ag)
					}
				})
			})
		})
	})
}

func clampVisualSection(sec int) int {
	if sec < 0 || sec > 3 {
		return 0
	}
	return sec
}

// --- 可视化第 1 组：基础连接（默认直达，首屏零滚动看到 URL / Key / 拉模型探活 / 主模型 / 协议与认证芯片） ---

func (m *Module) renderEditorVisualBasicSection(p uikit.Palette, ag registry.DiscoveredAgent) {
	// 稳定信号：所有基础连接输入框绑定同一套 Signal，局部刷新绝不失焦
	baseURLSig := m.bindEditorBasicField(&m.editorDrawer.BaseURL, func(string) {
		m.editorDrawer.ShowAPIKey = false
		m.endpointURLChanged(&m.editorTools, m.editorEndpointTarget(ag))
	})
	showKeySig := ui.NewSignal(m.editorDrawer.ShowAPIKey)
	var apiKeySig *ui.Signal[string]
	var authModeSig *ui.Signal[string]
	apiKeySig = m.bindEditorBasicField(&m.editorDrawer.APIKey, func(v string) {
		m.editorDrawer.AuthEdited = true
		m.editorTools.DefaultCredential = false
		if strings.TrimSpace(v) != "" {
			m.editorTools.CredBaseURL = strings.TrimSpace(m.editorDrawer.BaseURL)
		} else {
			m.editorTools.CredBaseURL = ""
		}
		if (ag.Spec.ID == "codex" || ag.Spec.ID == "codex_desktop") && v != "" && authModeSig != nil && authModeSig.Peek() != "api_key" {
			m.editorDrawer.AuthMode = "api_key"
			authModeSig.Set("api_key")
		}
		m.scheduleAutoFetchModels(&m.editorTools, m.editorEndpointTarget(ag), endpointAutoFetchDebounce)
	})
	modelSig := m.bindEditorBasicField(&m.editorDrawer.Model, nil)
	fastModelSig := m.bindEditorBasicField(&m.editorDrawer.FastModel, nil)
	wireAPISig := m.bindEditorBasicField(&m.editorDrawer.WireAPI, nil)
	contextWindowSig := m.bindEditorBasicField(&m.editorDrawer.ModelContextWindow, func(string) {
		m.editorDrawer.ContextWindowEdited = true
	})
	compactSig := m.bindEditorBasicField(&m.editorDrawer.AutoCompactThreshold, func(string) {
		m.editorDrawer.AutoCompactEdited = true
	})
	authModeSig = m.bindEditorBasicField(&m.editorDrawer.AuthMode, func(v string) {
		m.editorDrawer.ShowAPIKey = false
		m.editorDrawer.AuthEdited = true
		if ag.Spec.ID == "codex" || ag.Spec.ID == "codex_desktop" {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "chatgpt", "oauth", "none", "no_auth":
				if apiKeySig != nil && apiKeySig.Peek() != "" {
					m.editorDrawer.ShowAPIKey = false
					m.editorDrawer.APIKey = ""
					apiKeySig.Set("")
				}
				m.editorTools.CredBaseURL = ""
				m.clearEndpointToolsResults(&m.editorTools)
			}
		}
	})

	// 当点击预设芯片、拉取模型芯片或外部重载更新 m.editorDrawer 字段时，无重建同步回各输入框 Signal
	ui.Watch(func() uint64 { return m.editorRev.Get() }, func(_, _ uint64) {
		if baseURLSig.Peek() != m.editorDrawer.BaseURL {
			baseURLSig.Set(m.editorDrawer.BaseURL)
		}
		if apiKeySig.Peek() != m.editorDrawer.APIKey {
			apiKeySig.Set(m.editorDrawer.APIKey)
		}
		if modelSig.Peek() != m.editorDrawer.Model {
			modelSig.Set(m.editorDrawer.Model)
		}
		if fastModelSig.Peek() != m.editorDrawer.FastModel {
			fastModelSig.Set(m.editorDrawer.FastModel)
		}
		if wireAPISig.Peek() != m.editorDrawer.WireAPI {
			wireAPISig.Set(m.editorDrawer.WireAPI)
		}
		if authModeSig.Peek() != m.editorDrawer.AuthMode {
			authModeSig.Set(m.editorDrawer.AuthMode)
		}
		if showKeySig.Peek() != m.editorDrawer.ShowAPIKey {
			showKeySig.Set(m.editorDrawer.ShowAPIKey)
		}
		if compactSig.Peek() != m.editorDrawer.AutoCompactThreshold {
			compactSig.Set(m.editorDrawer.AutoCompactThreshold)
		}
		if contextWindowSig.Peek() != m.editorDrawer.ModelContextWindow {
			contextWindowSig.Set(m.editorDrawer.ModelContextWindow)
		}
	})

	// 紧凑单行生效状态徽标条（避免挤占首屏核心输入空间）
	m.renderEditorCompactAuthStrip(p, ag)

	// 1. 接口地址 Base URL + 精简快捷预设标签
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		uikit.RenderFieldLabel(p, i18n.T("t_agents_form_base_url"), i18n.T("t_agents_form_base_url_hint"))
		ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
			renderStyledInputSigPassword(p, "ed-baseurl", baseURLSig, i18n.T("t_agents_form_base_url_placeholder"), i18n.T("t_agents_form_base_url_aria"), func() bool {
				m.editorRev.Track()
				return m.privacyMask() && privacy.IsPrivateEndpoint(baseURLSig.Get())
			})
		})

		presets := registry.PresetsForProtocol(ag.Spec.Protocol)
		if len(presets) > 0 {
			ui.DynamicOn(func() editorBasicPresetsKey {
				m.editorRev.Track()
				return editorBasicPresetsKey{
					agentKey:        ag.Key,
					baseURL:         strings.TrimRight(m.editorDrawer.BaseURL, "/"),
					presetsExpanded: m.editorDrawer.PresetsExpanded,
				}
			}, func(pk editorBasicPresetsKey) {
				const compactPresetCap = 5
				maxShow := min(len(presets), compactPresetCap)
				if pk.presetsExpanded {
					maxShow = min(len(presets), 12)
				}
				ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
					ui.Text(i18n.T("t_agents_presets_title")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
					for _, pre := range presets[:maxShow] {
						preCopy := pre
						ep := strings.TrimRight(preCopy.BaseURLs[ag.Spec.Protocol], "/")
						active := ep != "" && strings.EqualFold(pk.baseURL, ep)
						uikit.RenderToggleChip(p, "pre-"+preCopy.ID, agentsPresetLabel(preCopy), active, func() {
							prevURL := m.editorDrawer.BaseURL
							nextURL := preCopy.BaseURLs[ag.Spec.Protocol]
							if preCopy.ID == "agentdeck_gateway" {
								nextURL = m.gatewayProxyURLForAgent(ag)
								m.editorDrawer.ShowAPIKey = false
								m.editorDrawer.BaseURL = nextURL
								m.editorDrawer.APIKey = m.gatewayClientKey()
								m.editorTools.CredBaseURL = nextURL
								m.editorTools.ReplaceMismatchedModel = true
							} else if nextURL != "" {
								m.editorDrawer.ShowAPIKey = false
								m.editorDrawer.BaseURL = nextURL
								if registry.IsDifferentUpstreamEndpoint(prevURL, nextURL) {
									// 切换至不同供应商预设时必须清空原密钥，杜绝自动拉模把旧密钥发给新供应商
									m.editorDrawer.APIKey = ""
									m.editorDrawer.AuthEdited = false
									m.editorTools.CredBaseURL = ""
									m.editorTools.ReplaceMismatchedModel = true
									m.clearEndpointToolsResults(&m.editorTools)
								}
							}
							if dm := preCopy.DefaultModels[ag.Spec.Protocol]; dm != "" {
								m.editorDrawer.Model = dm
							}
							if fm := preCopy.FastModels[ag.Spec.Protocol]; fm != "" {
								m.editorDrawer.FastModel = fm
							}
							if preCopy.WireAPI != "" {
								m.editorDrawer.WireAPI = preCopy.WireAPI
							}
							m.scheduleAutoFetchModels(&m.editorTools, m.editorEndpointTarget(ag), 0)
							m.bumpEditor()
						})
					}
					if len(presets) > compactPresetCap {
						moreLbl := i18n.Tf("t_agents_cfg_presets_more", i18n.Args{"count": min(len(presets), 12) - compactPresetCap})
						if pk.presetsExpanded {
							moreLbl = i18n.T("t_agents_cfg_presets_less")
						}
						uikit.RenderToggleChip(p, "pre-more", moreLbl, pk.presetsExpanded, func() {
							m.editorDrawer.PresetsExpanded = !m.editorDrawer.PresetsExpanded
							m.bumpEditor()
						})
					}
				})
			})
		}
	})

	// 2. API 密钥（显隐无缝切换不丢焦点 + 复制密钥文字按钮）
	ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(i18n.T("t_agents_form_api_key")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
			ui.Show(func() bool { return strings.TrimSpace(apiKeySig.Get()) != "" }, func() {
				uikit.RenderPillButton(p, "ed-copy-key", uikit.IconCopy, i18n.T("t_agents_cfg_copy_key"), false, func() {
					m.copyTextToClipboard(i18n.T("t_agents_form_api_key"), m.editorDrawer.APIKey)
					uikit.MarkScopedUpdate()
				})
			})
			ui.DynamicOn(func() bool {
				m.editorRev.Track()
				return showKeySig.Get() && m.editorDrawer.ShowAPIKey
			}, func(shown bool) {
				eyeLabel := i18n.T("t_agents_form_show_key")
				if shown {
					eyeLabel = i18n.T("t_agents_form_hide_key")
				}
				uikit.RenderToggleChip(p, "toggle-key", eyeLabel, shown, func() {
					next := !(showKeySig.Get() && m.editorDrawer.ShowAPIKey)
					m.editorDrawer.ShowAPIKey = next
					showKeySig.Set(next)
					uikit.MarkScopedUpdate()
				})
			})
		})
		ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
			renderStyledInputSigPassword(p, "ed-apikey", apiKeySig, i18n.T("t_agents_form_api_key_placeholder"), i18n.T("t_agents_form_api_key_aria"), func() bool {
				m.editorRev.Track()
				return !(showKeySig.Get() && m.editorDrawer.ShowAPIKey)
			})
		})
	})

	// 3. 测试连通性 / 拉取模型 / 本地模型与预设目录工具条（细粒度挂载，打字不重建外层输入框）
	ui.DynamicOn(func() editorBasicToolsKey {
		m.editorRev.Track()
		lowURL := strings.ToLower(strings.TrimSpace(m.editorDrawer.BaseURL))
		return editorBasicToolsKey{
			wire: m.editorDrawer.WireAPI, online: m.editorTools.UseOnlineCatalog,
			contextKey:   ag.Key,
			pickerOpen:   m.editorTools.PickerOpen,
			fetching:     m.editorTools.FetchingModels,
			fetchErr:     m.editorTools.FetchErr,
			fetchResPtr:  m.editorTools.FetchResult,
			probing:      m.editorTools.Probing,
			probeResPtr:  m.editorTools.ProbeResult,
			ollamaActive: strings.HasPrefix(lowURL, "http://127.0.0.1:11434") || strings.HasPrefix(lowURL, "http://localhost:11434"),
			lmsActive:    strings.HasPrefix(lowURL, "http://127.0.0.1:1234") || strings.HasPrefix(lowURL, "http://localhost:1234"),
			privacyMask:  m.privacyMask(),
		}
	}, func(_ editorBasicToolsKey) {
		m.renderEndpointToolbar(p, &m.editorTools, m.editorEndpointTarget(ag))
	})

	// 4. 主模型 + 可选轻量模型
	ui.Row().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_form_model"), "")
			ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
				renderStyledInputSig(p, "ed-model", modelSig, "claude-sonnet-4-5 / gpt-5.4", i18n.T("t_agents_form_model_aria"), false)
			})
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_form_fast_model"), i18n.T("t_agents_form_optional"))
			ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
				renderStyledInputSig(p, "ed-fastmodel", fastModelSig, "claude-haiku-4-5 / o4-mini", i18n.T("t_agents_form_fast_model_aria"), false)
			})
		})
	})

	// 5. 协议（按官方 CLI 真实支持收口，单一协议 Agent 自动隐藏）与认证方式（紧凑芯片，零冗长说明）
	wireOpts := registry.WireAPIOptionsForAgent(ag.Spec.ID)
	ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Start)).Children(func() {
		if len(wireOpts) > 0 {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_agents_form_wire_api"), "")
				ui.DynamicOn(func() editorBasicChipsKey {
					m.editorRev.Track()
					return editorBasicChipsKey{agentKey: ag.Key, wireAPI: strings.ToLower(strings.TrimSpace(wireAPISig.Get()))}
				}, func(ck editorBasicChipsKey) {
					ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
						for _, opt := range wireOpts {
							o := opt
							active := strings.EqualFold(ck.wireAPI, o.Value) ||
								(o.Value == "chat_completions" && ck.wireAPI == "chat") ||
								(o.Value == "messages" && ck.wireAPI == "anthropic")
							uikit.RenderToggleChip(p, "ed-wire-chip-"+o.Value, o.Label, active, func() {
								m.editorDrawer.WireAPI = o.Value
								wireAPISig.Set(o.Value)
								m.scheduleAutoFetchModels(&m.editorTools, m.editorEndpointTarget(ag), 0)
								m.bumpEditor()
							})
						}
					})
				})
			})
		}

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_agents_form_auth_mode"), "")
			ui.DynamicOn(func() editorBasicChipsKey {
				m.editorRev.Track()
				return editorBasicChipsKey{agentKey: ag.Key, authMode: strings.ToLower(strings.TrimSpace(authModeSig.Get()))}
			}, func(ck editorBasicChipsKey) {
				var authOpts []struct{ val, label string }
				if strings.EqualFold(ag.Spec.ID, "codex") || strings.EqualFold(ag.Spec.ID, "codex_desktop") {
					authOpts = []struct{ val, label string }{
						{"api_key", i18n.T("t_agents_cfg_auth_api_key")},
						{"chatgpt", i18n.T("t_agents_auth_badge_chatgpt_oauth")},
						{"none", i18n.T("t_agents_cfg_auth_none")},
					}
				} else {
					authOpts = []struct{ val, label string }{
						{"api_key", i18n.T("t_agents_cfg_auth_api_key")},
						{"oauth", i18n.T("t_agents_cfg_auth_oauth")},
						{"none", i18n.T("t_agents_cfg_auth_none")},
					}
				}
				ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
					for _, opt := range authOpts {
						o := opt
						active := ck.authMode == o.val || (o.val == "api_key" && (ck.authMode == "api-key" || ck.authMode == "apikey"))
						uikit.RenderToggleChip(p, "ed-auth-chip-"+o.val, o.label, active, func() {
							m.editorDrawer.ShowAPIKey = false
							m.editorDrawer.AuthMode = o.val
							m.editorDrawer.AuthEdited = true
							authModeSig.Set(o.val)
							if (strings.EqualFold(ag.Spec.ID, "codex") || strings.EqualFold(ag.Spec.ID, "codex_desktop")) && o.val != "api_key" {
								m.editorDrawer.ShowAPIKey = false
								m.editorDrawer.APIKey = ""
								apiKeySig.Set("")
								m.editorTools.CredBaseURL = ""
								m.clearEndpointToolsResults(&m.editorTools)
							}
							m.bumpEditor()
						})
					}
				})
			})
		})
	})

	// 6. 自动压缩阈值设置与推荐预设挡位（按驱动能力注册表按需渲染，三态高光 + 一键还原）
	m.renderEditorAutoCompactCard(p, ag, compactSig)

	// 7. Codex 上下文窗口上限覆盖（联动在线目录能力与自动压缩阈值冲突告警）
	m.renderEditorCodexContextWindowCard(p, ag, contextWindowSig, compactSig, modelSig)
}

func (m *Module) renderEditorCodexContextWindowCard(p uikit.Palette, ag registry.DiscoveredAgent, contextWindowSig, compactSig, modelSig *ui.Signal[string]) {
	if !isCodexAgentID(ag.Spec.ID) {
		return
	}

	evalState := func(current, saved string) (dirty, nonDefault, invalid bool) {
		value := strings.TrimSpace(current)
		dirty = value != strings.TrimSpace(saved)
		_, err := registry.NormalizeCodexContextWindow(value)
		return dirty, value != "", dirty && err != nil
	}
	contextKey := func() editorContextWindowKey {
		m.editorRev.Track()
		return editorContextWindowKey{
			agentKey:    ag.Key,
			current:     strings.TrimSpace(contextWindowSig.Get()),
			initial:     strings.TrimSpace(m.editorDrawer.SavedContextWindow),
			compactCur:  strings.TrimSpace(compactSig.Get()),
			model:       strings.TrimSpace(modelSig.Get()),
			fetchResPtr: m.editorTools.FetchResult,
		}
	}

	ui.Row().Key("ed-ctxwin-card").Style(
		style.Width(style.Fill),
		style.Radius(10),
		style.Overflow(style.Clip),
		style.BorderWidth(1),
		style.Background(func() style.Color {
			m.editorRev.Track()
			dirty, nonDefault, invalid := evalState(contextWindowSig.Get(), m.editorDrawer.SavedContextWindow)
			switch {
			case invalid:
				return p.DangerSoft
			case dirty:
				return p.WarningSoft
			case nonDefault:
				return p.AccentSoft
			default:
				return p.Card
			}
		}),
		style.BorderColor(func() style.Color {
			m.editorRev.Track()
			dirty, nonDefault, invalid := evalState(contextWindowSig.Get(), m.editorDrawer.SavedContextWindow)
			switch {
			case invalid:
				return p.Danger.Alpha(0.42)
			case dirty:
				return p.Warning.Alpha(0.42)
			case nonDefault:
				return p.AccentBorder
			default:
				return p.Border
			}
		}),
	).Children(func() {
		ui.Box().Style(
			style.Width(3),
			style.Height(style.Fill),
			style.NoShrink(true),
			style.Background(func() style.Color {
				m.editorRev.Track()
				dirty, nonDefault, invalid := evalState(contextWindowSig.Get(), m.editorDrawer.SavedContextWindow)
				switch {
				case invalid:
					return p.Danger
				case dirty:
					return p.Warning
				case nonDefault:
					return p.Accent
				default:
					return style.Color{}
				}
			}),
		)

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(10, 12), style.Gap(8)).Children(func() {
			ui.DynamicOn(contextKey, func(ck editorContextWindowKey) {
				dirty, nonDefault, invalid := evalState(ck.current, ck.initial)
				window := findFetchedModelWindow(&m.editorTools, ck.model)

				ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_agents_ctxwin_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
						ui.Box().Style(
							style.Padding(1.5, 6), style.Radius(5), style.Background(p.SurfaceSub),
							style.BorderWidth(1), style.BorderColor(p.Divider), style.NoShrink(true),
						).Direction(ui.LeftToRight).Children(func() {
							ui.Text("model_context_window").Style(
								style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())),
								style.TextColor(p.TextSecondary), style.SingleLine(true),
							)
						})
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_agents_compact_storage_config"))
						ui.Spacer()
						if invalid {
							uikit.RenderBadge(p, p.Danger.Alpha(0.18), p.Danger, i18n.T("t_agents_compact_state_invalid"))
						}
						switch {
						case dirty:
							uikit.RenderPillButton(p, "ed-ctxwin-revert", uikit.IconRefresh, i18n.T("t_agents_compact_pending_revert"), false, func() {
								initVal := m.editorDrawer.SavedContextWindow
								m.editorDrawer.ModelContextWindow = initVal
								m.editorDrawer.ContextWindowEdited = true
								contextWindowSig.Set(initVal)
								m.bumpEditor()
							})
						case !invalid && nonDefault:
							dispVal := ck.current
							if parsed, ok := registry.ParseCodexContextWindowInt(ck.current); ok {
								if usable := window.Usable(ck.current); usable > 0 {
									dispVal = registry.FormatCodexTokensShort(usable) + " (" + registry.FormatCodexTokensShort(parsed) + ")"
								}
							}
							uikit.RenderBadge(p, p.Card, p.Accent, i18n.Tf("t_agents_ctxwin_state_custom", i18n.Args{"value": dispVal}))
						case !invalid:
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_agents_ctxwin_state_catalog"))
						}
					})

					if window.MaxContextWindow == 0 {
						ui.Text(i18n.T("t_agents_ctxwin_unknown")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning))
					} else if window.MaxContextWindow > window.Resolve("") {
						ui.Text(i18n.Tf("t_agents_ctxwin_catalog_unlock_hint", i18n.Args{
							"defUsable": registry.FormatCodexTokensShort(window.DefaultUsableWindow()),
							"maxUsable": registry.FormatCodexTokensShort(window.MaxUsableWindow()),
							"maxRaw":    registry.FormatCodexTokensShort(window.MaxContextWindow),
						})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Accent))
					} else {
						ui.Text(i18n.Tf("t_agents_ctxwin_catalog_fixed_hint", i18n.Args{
							"defUsable": registry.FormatCodexTokensShort(window.DefaultUsableWindow()),
							"defRaw":    registry.FormatCodexTokensShort(window.Resolve("")),
						})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
					}

					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
						ui.Text(i18n.T("t_agents_ctxwin_presets_label")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
						for _, preset := range window.Presets() {
							uikit.RenderToggleChip(p, "ed-ctxwin-pre-"+preset.ID, preset.Label, registry.CodexContextWindowPresetMatches(ck.current, preset.Value), func() {
								m.editorDrawer.ModelContextWindow = preset.Value
								m.editorDrawer.ContextWindowEdited = true
								contextWindowSig.Set(preset.Value)
								m.bumpEditor()
							})
						}
					})
				})
			})

			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Grow(1), style.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
					renderStyledInputSig(p, "ed-ctxwin", contextWindowSig, i18n.T("t_agents_ctxwin_input_ph"), i18n.T("t_agents_ctxwin_input_aria"), false)
				})
				ui.Show(func() bool { return strings.TrimSpace(contextWindowSig.Get()) != "" }, func() {
					uikit.RenderPillButton(p, "ed-ctxwin-clear", uikit.IconRefresh, i18n.T("t_agents_compact_reset_default"), false, func() {
						m.editorDrawer.ModelContextWindow = ""
						m.editorDrawer.ContextWindowEdited = true
						contextWindowSig.Set("")
						m.bumpEditor()
					})
				})
			})

			ui.DynamicOn(contextKey, func(ck editorContextWindowKey) {
				window := findFetchedModelWindow(&m.editorTools, ck.model)
				if _, valErr := registry.NormalizeCodexContextWindow(ck.current); valErr != nil && ck.current != ck.initial {
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))
						ui.Text(i18n.FormatError(valErr)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger), style.Grow(1))
					})
					return
				}
				if window.CompactConflict(ck.current, ck.compactCur) {
					winLabel := registry.FormatCodexTokensShort(window.Resolve(ck.current))
					compactLabel := ck.compactCur
					if compactLabel == "" {
						compactLabel = registry.FormatCodexTokensShort(window.DefaultCompactLimit(ck.current))
					}
					ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))
							ui.Text(i18n.Tf("t_agents_ctxwin_compact_conflict", i18n.Args{
								"compact": compactLabel,
								"window":  winLabel,
							})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning), style.Grow(1))
						})
						if ck.compactCur != "" {
							uikit.RenderPillButton(p, "ed-ctxwin-clear-compact", uikit.IconRefresh, i18n.T("t_agents_ctxwin_compact_clear_btn"), false, func() {
								m.editorDrawer.AutoCompactThreshold = ""
								m.editorDrawer.AutoCompactEdited = true
								compactSig.Set("")
								m.bumpEditor()
							})
						}
					})
				}
				if window.AutoCompactTokenLimit != nil && window.Resolve(ck.current) > 0 {
					ui.Text(i18n.Tf("t_agents_ctxwin_catalog_compact", i18n.Args{"limit": registry.FormatCodexTokensShort(window.DefaultCompactLimit(ck.current))})).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
				}
				if window.ExceedsStandardTier(ck.current) {
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Warning), style.NoShrink(true))
						ui.Text(i18n.T("t_agents_ctxwin_tier_warn")).Style(style.FontSize(p.FS(10)), style.TextColor(p.Warning), style.Grow(1))
					})
				}
			})

			ui.Text(i18n.T("t_agents_ctxwin_note")).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
		})
	})
}

func (m *Module) renderEditorAutoCompactCard(p uikit.Palette, ag registry.DiscoveredAgent, compactSig *ui.Signal[string]) {
	spec, ok := registry.LookupAutoCompactSpec(ag.Spec.ID)
	if !ok || !spec.Supported {
		return
	}

	evalVisualState := func(curRaw, initRaw string) (dirty, nonDefault, invalid bool, valErr error, cliffWarn bool) {
		curTrim := strings.TrimSpace(curRaw)
		initTrim := strings.TrimSpace(initRaw)
		dirty = curTrim != initTrim
		nonDefault = curTrim != ""
		if curTrim != "" {
			if _, err := registry.NormalizeAutoCompactValue(spec, curTrim); err != nil {
				invalid = true
				valErr = err
			} else {
				cliffWarn = registry.AutoCompactCacheCliffWarning(spec, curTrim)
			}
		}
		return
	}

	storageBadge := func(envKind envscan.Kind) string {
		if spec.StorageKind == contract.AutoCompactStorageEnv {
			if envKind == envscan.KindWindows || envKind == "" {
				return i18n.T("t_agents_compact_storage_win_env")
			}
			return i18n.T("t_agents_compact_storage_shell_rc")
		}
		return i18n.T("t_agents_compact_storage_config")
	}

	ui.Row().Key("ed-autocompact-card").Style(
		style.Width(style.Fill),
		style.Radius(10),
		style.Overflow(style.Clip),
		style.BorderWidth(1),
		style.Background(func() style.Color {
			m.editorRev.Track()
			dirty, nonDefault, invalid, _, _ := evalVisualState(compactSig.Get(), m.editorDrawer.SavedAutoCompact)
			switch {
			case invalid:
				return p.DangerSoft
			case dirty:
				return p.WarningSoft
			case nonDefault:
				return p.AccentSoft
			default:
				return p.Card
			}
		}),
		style.BorderColor(func() style.Color {
			m.editorRev.Track()
			dirty, nonDefault, invalid, _, _ := evalVisualState(compactSig.Get(), m.editorDrawer.SavedAutoCompact)
			switch {
			case invalid:
				return p.Danger.Alpha(0.42)
			case dirty:
				return p.Warning.Alpha(0.42)
			case nonDefault:
				return p.AccentBorder
			default:
				return p.Border
			}
		}),
	).Children(func() {
		// 左侧 3px 三态能量竖条（错误红 / 待保存琥珀 / 已启用主题蓝 / 默认透明）
		ui.Box().Style(
			style.Width(3),
			style.Height(style.Fill),
			style.NoShrink(true),
			style.Background(func() style.Color {
				m.editorRev.Track()
				dirty, nonDefault, invalid, _, _ := evalVisualState(compactSig.Get(), m.editorDrawer.SavedAutoCompact)
				switch {
				case invalid:
					return p.Danger
				case dirty:
					return p.Warning
				case nonDefault:
					return p.Accent
				default:
					return style.Color{}
				}
			}),
		)

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(10, 12), style.Gap(8)).Children(func() {
			// 顶部状态栏 + 预设推荐挡位（细粒度动态更新，不触碰下方输入框焦点）
			ui.DynamicOn(func() editorAutoCompactKey {
				m.editorRev.Track()
				return editorAutoCompactKey{
					agentKey: ag.Key,
					envKind:  ag.Env.Kind,
					current:  strings.TrimSpace(compactSig.Get()),
					initial:  strings.TrimSpace(m.editorDrawer.SavedAutoCompact),
				}
			}, func(ck editorAutoCompactKey) {
				dirty, nonDefault, invalid, _, _ := evalVisualState(ck.current, ck.initial)
				ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_agents_compact_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
						ui.Box().Style(
							style.Padding(1.5, 6), style.Radius(5), style.Background(p.SurfaceSub),
							style.BorderWidth(1), style.BorderColor(p.Divider), style.NoShrink(true),
						).Direction(ui.LeftToRight).Children(func() {
							ui.Text(spec.KeyName).Style(
								style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())),
								style.TextColor(p.TextSecondary), style.SingleLine(true),
							)
						})
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, storageBadge(ck.envKind))
						ui.Spacer()
						if invalid {
							uikit.RenderBadge(p, p.Danger.Alpha(0.18), p.Danger, i18n.T("t_agents_compact_state_invalid"))
						}
						switch {
						case dirty:
							uikit.RenderPillButton(p, "ed-compact-revert", uikit.IconRefresh, i18n.T("t_agents_compact_pending_revert"), false, func() {
								initVal := m.editorDrawer.SavedAutoCompact
								m.editorDrawer.AutoCompactThreshold = initVal
								m.editorDrawer.AutoCompactEdited = true
								compactSig.Set(initVal)
								m.bumpEditor()
							})
						case !invalid && nonDefault:
							uikit.RenderBadge(p, p.Card, p.Accent, i18n.Tf("t_agents_compact_state_custom", i18n.Args{"value": ck.current}))
						case !invalid:
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T(spec.DefaultLabelKey))
						}
					})

					// 推荐预设挡位芯片行
					var activeHint string
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
						ui.Text(i18n.T("t_agents_compact_presets_label")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
						for _, pre := range spec.Presets {
							preCopy := pre
							active := registry.AutoCompactPresetMatches(spec, ck.current, preCopy.Value)
							if active && preCopy.HintKey != "" {
								activeHint = i18n.T(preCopy.HintKey)
							}
							lbl := i18n.T(preCopy.LabelKey)
							if preCopy.Recommended {
								lbl = i18n.Tf("t_agents_compact_preset_rec_fmt", i18n.Args{"label": lbl})
							}
							uikit.RenderToggleChip(p, "ed-compact-pre-"+preCopy.ID, lbl, active, func() {
								m.editorDrawer.AutoCompactThreshold = preCopy.Value
								m.editorDrawer.AutoCompactEdited = true
								compactSig.Set(preCopy.Value)
								m.bumpEditor()
							})
						}
					})
					if activeHint != "" {
						ui.Text(activeHint).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
					}
				})
			})

			// 自定义输入框与恢复默认按钮（位于稳定外层作用域，输入过程永不失焦）
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Grow(1), style.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
					renderStyledInputSig(p, "ed-autocompact", compactSig, spec.Placeholder, i18n.T("t_agents_compact_input_aria"), false)
				})
				ui.Show(func() bool { return strings.TrimSpace(compactSig.Get()) != "" }, func() {
					uikit.RenderPillButton(p, "ed-compact-clear", uikit.IconRefresh, i18n.T("t_agents_compact_reset_default"), false, func() {
						m.editorDrawer.AutoCompactThreshold = ""
						m.editorDrawer.AutoCompactEdited = true
						compactSig.Set("")
						m.bumpEditor()
					})
				})
			})

			// 内联格式错误或缓存断崖风险提示
			ui.DynamicOn(func() string {
				m.editorRev.Track()
				return strings.TrimSpace(compactSig.Get())
			}, func(cur string) {
				_, _, invalid, valErr, cliffWarn := evalVisualState(cur, m.editorDrawer.SavedAutoCompact)
				if invalid && valErr != nil {
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))
						ui.Text(i18n.FormatError(valErr)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Danger), style.Grow(1))
					})
				} else if cliffWarn {
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))
						ui.Text(i18n.T("t_agents_compact_cliff_warn")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.Warning), style.Grow(1))
					})
				}
			})

			if spec.NoteKey != "" {
				ui.Text(i18n.T(spec.NoteKey)).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
			}
		})
	})
}

func (m *Module) renderEditorCompactAuthStrip(p uikit.Palette, ag registry.DiscoveredAgent) {
	ui.DynamicOn(func() string {
		m.listRev.Track()
		m.editorRev.Track()
		curAg, _, ok := m.findAgentByKey(ag.Key)
		if !ok {
			curAg = ag
		}
		_, _, authLbl := m.agentAuthBadge(curAg, p)
		epText, _ := m.agentEffectiveEndpointDisplay(curAg)
		return authLbl + "\x00" + epText
	}, func(_ string) {
		curAg, _, ok := m.findAgentByKey(ag.Key)
		if !ok {
			curAg = ag
		}
		bg, fg, authLbl := m.agentAuthBadge(curAg, p)
		protoBg, protoFg, protoLbl, _ := m.agentProtocolBadge(curAg, p)
		epText, _ := m.agentEffectiveEndpointDisplay(curAg)
		ui.Row().Style(
			style.Width(style.Fill), style.Padding(7, 11), style.Radius(9), style.Background(p.SurfaceSub),
			style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(7), style.Wrap(true),
		).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), style.TextColor(fg), style.NoShrink(true))
			uikit.RenderBadge(p, bg, fg, authLbl)
			if protoLbl != "" {
				uikit.RenderTinyTag(p, protoBg, protoFg, protoLbl)
			}
			ui.Text(epText).Style(
				style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())),
				style.TextColor(p.TextSecondary), style.Grow(1), style.MinWidth(120), style.SingleLine(true),
			).Direction(ui.LeftToRight)
		})
	})
}

// --- 可视化第 2 组：参数可视化（自动解析 TOML/JSON/JSONC/YAML/ENV 顶层与关键段落，实时保真回写缓冲区） ---

func (m *Module) renderEditorVisualParamsSection(p uikit.Palette, ag registry.DiscoveredAgent) {
	filterSig := uikit.BindString(&m.editorDrawer.ParamsFilter, func(_ string) {
		uikit.MarkScopedUpdate()
	})

	// 顶部标题与过滤栏（固定不随列表刷新重建，过滤输入框永不失焦）
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(14.5, 14.5), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_agents_cfg_params_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			ui.DynamicOn(func() [2]int {
				m.editorRev.Track()
				return [2]int{len(m.editorDrawer.LoadedFormat), m.editorDrawer.visualParamCount()}
			}, func(info [2]int) {
				if m.editorDrawer.LoadedFormat != "" {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, m.editorDrawer.LoadedFormat.DisplayName())
				}
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_agents_cfg_params_count", i18n.Args{"count": info[1]}))
			})
			ui.Spacer()
			ui.Row().Style(
				style.Width(210), style.Height(28), style.Padding(0, 8), style.Gap(5), style.Radius(7),
				style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center),
			).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
				inp := ui.TextInputBase(filterSig).Placeholder(i18n.T("t_agents_cfg_params_filter_ph"))
				inp.Key("ed-params-filter").
					Label(i18n.T("t_agents_cfg_params_filter_ph")).
					Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text))
			})
		})

		// 未保存参数编辑提示横幅
		ui.Show(func() bool {
			m.editorRev.Track()
			return m.editorDrawer.ParamsDirty
		}, func() {
			ui.Row().Style(
				style.Width(style.Fill), style.Padding(7, 11), style.Radius(8), style.Gap(8), style.Align(style.Center),
				style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.35)),
			).Children(func() {
				ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Warning), style.NoShrink(true))
				ui.Text(i18n.T("t_agents_cfg_params_unsaved")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning), style.Grow(1))
				uikit.RenderPillButton(p, "ed-params-diff", uikit.IconDiff, i18n.T("t_agents_cfg_params_view_diff"), false, func() {
					m.editorDrawer.SubTab = 2
					m.bumpEditor()
				})
			})
		})
	})

	// 参数段落列表（仅在过滤词、文件切换、离散按钮修改或源码缓冲区外部改动时重建；输入文本时不重建！）
	ui.DynamicOn(func() editorParamsListKey {
		m.editorRev.Track()
		var externalVer uint64
		if m.editorDrawer.EditBuf != nil {
			v := m.editorDrawer.EditBuf.Version()
			if v != m.editorDrawer.ParamsSyncedVer {
				externalVer = v
			}
		}
		return editorParamsListKey{
			agentKey:        ag.Key,
			fileIdx:         m.editorDrawer.FileIndex,
			loadedPath:      m.editorDrawer.LoadedPath,
			filter:          strings.ToLower(strings.TrimSpace(filterSig.Get())),
			paramsStructRev: m.editorDrawer.ParamsStructRev,
			bufVersion:      externalVer,
			privacyMask:     m.privacyMask(),
		}
	}, func(pk editorParamsListKey) {
		sections := m.editorDrawer.cachedVisualParamSections()
		filtered := filterVisualParamSections(sections, pk.filter)

		if len(filtered) == 0 {
			ui.Column().Style(
				style.Width(style.Fill), style.Padding(24, 16), style.Gap(8), style.Radius(10),
				style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
				style.Align(style.Center), style.Justify(style.Center),
			).Children(func() {
				ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(22, 22), style.TextColor(p.TextMuted))
				ui.Text(i18n.T("t_agents_cfg_params_empty_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
				ui.Text(i18n.T("t_agents_cfg_params_empty_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
				uikit.RenderPillButton(p, "ed-params-open-raw", uikit.IconCode, i18n.T("t_agents_cfg_params_goto_raw"), true, func() {
					m.editorDrawer.SubTab = 1
					m.bumpEditor()
				})
			})
			return
		}

		ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
			for secIdx, sec := range filtered {
				secCopy := sec
				secTitle := secCopy.Name
				isRoot := secTitle == ""
				if isRoot {
					secTitle = i18n.T("t_agents_cfg_params_root_section")
				} else {
					secTitle = m.maskFreeText(m.maskPath(secTitle))
					if effectiveOutlineFormat(m.editorDrawer.LoadedFormat, m.editorDrawer.currentRawContent()) == formats.FormatTOML {
						secTitle = "[" + secTitle + "]"
					}
				}

				ui.Column().Key(fmt.Sprintf("ed-psec-%d-%s", secIdx, secCopy.Name)).Style(
					style.Width(style.Fill), style.Padding(12, 14), style.Gap(9), style.Radius(10),
					style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
				).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
						titleEl := ui.Text(secTitle).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
						if !isRoot {
							titleEl.Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700)))).Direction(ui.LeftToRight)
						}
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", len(secCopy.Items)))
						if secCopy.Line > 0 {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("L%d", secCopy.Line))
						}
						ui.Spacer()
						if secCopy.Line > 0 {
							targetLine := secCopy.Line
							uikit.RenderPillButton(p, fmt.Sprintf("ed-psec-jump-%d", secIdx), uikit.IconCode, i18n.T("t_agents_cfg_params_goto_raw"), false, func() {
								m.jumpEditorToLine(targetLine, "", p.AccentSoft)
							})
						}
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						for _, item := range secCopy.Items {
							m.renderVisualParamRow(p, item)
						}
					})
				})
			}
		})
	})
}

func filterVisualParamSections(sections []visualParamSection, q string) []visualParamSection {
	lowQ := strings.ToLower(strings.TrimSpace(q))
	if lowQ == "" {
		return sections
	}
	out := make([]visualParamSection, 0, len(sections))
	for _, sec := range sections {
		secDesc := resolveSectionDoc(sec.Name).Description
		secMatch := strings.Contains(strings.ToLower(sec.Name), lowQ) ||
			strings.Contains(strings.ToLower(secDesc), lowQ)
		var matched []visualParamItem
		for _, it := range sec.Items {
			if secMatch || paramMatchesQuery(sec.Name, it, lowQ) {
				matched = append(matched, it)
			}
		}
		if len(matched) > 0 {
			out = append(out, visualParamSection{Name: sec.Name, Line: sec.Line, Items: matched})
		}
	}
	return out
}

func (m *Module) renderVisualParamRow(p uikit.Palette, item visualParamItem) {
	itemCopy := item
	doc := resolveParamDoc(itemCopy.Section, itemCopy.Key, itemCopy.Kind)

	ui.Column().Key("ed-pitem-"+itemCopy.ID).Style(
		style.Width(style.Fill), style.Padding(9, 11), style.Gap(6), style.Radius(8),
		style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Divider),
	).Children(func() {
		// 1. 顶部：参数名称 + 原始键名等宽微标签 + 跳转源码行按钮
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
			ui.Text(doc.Title).Style(
				style.FontSize(p.FS(12.2)), style.FontWeight(style.Weight(p.FW(600))),
				style.TextColor(p.Text),
			)
			ui.Box().Style(
				style.Padding(1.5, 6), style.Radius(5), style.Background(p.Card),
				style.BorderWidth(1), style.BorderColor(p.Divider), style.NoShrink(true),
			).Direction(ui.LeftToRight).Children(func() {
				ui.Text(itemCopy.Key).Style(
					style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())),
					style.TextColor(p.TextSecondary), style.SingleLine(true),
				)
			})
			ui.Spacer()
			if itemCopy.Line > 0 {
				targetLine := itemCopy.Line
				uikit.RenderPillButton(p, "vp-jump-"+itemCopy.ID, uikit.IconCode, i18n.Tf("t_agents_param_jump_line", i18n.Args{"line": targetLine}), false, func() {
					m.jumpEditorToLine(targetLine, "", p.AccentSoft)
				})
			}
		})

		// 2. 参数交互控件（布尔开关 / 枚举芯片 / 数值与文本输入框）
		switch itemCopy.Kind {
		case "bool":
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				uikit.RenderToggleChip(p, "vp-on-"+itemCopy.ID, i18n.T("t_common_on"), itemCopy.BoolVal, func() {
					if !itemCopy.BoolVal {
						m.applyVisualParamEdit(itemCopy, true, true)
					}
				})
				uikit.RenderToggleChip(p, "vp-off-"+itemCopy.ID, i18n.T("t_common_off"), !itemCopy.BoolVal, func() {
					if itemCopy.BoolVal {
						m.applyVisualParamEdit(itemCopy, false, true)
					}
				})
			})
		case "enum":
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				for _, opt := range itemCopy.Options {
					o := opt
					uikit.RenderToggleChip(p, "vp-opt-"+itemCopy.ID+"-"+o, o, strings.EqualFold(itemCopy.StrVal, o), func() {
						m.applyVisualParamEdit(itemCopy, o, true)
					})
				}
			})
		default:
			draft := itemCopy.StrVal
			if invalid, ok := m.editorDrawer.ParamDraftValues[itemCopy.ID]; ok {
				draft = invalid
			}
			valSig := uikit.BindString(&draft, func(v string) {
				m.applyVisualParamEdit(itemCopy, v, false)
			})
			isSensitiveKey := itemCopy.Sensitive || privacy.IsSensitiveKeyName(itemCopy.Key)
			isIdentKey := privacy.IsIdentityKeyName(itemCopy.Key)
			isEpKey := privacy.IsEndpointKeyName(itemCopy.Key)
			ui.Box().Style(style.Width(style.Fill), style.MinWidth(180)).Direction(ui.LeftToRight).Children(func() {
				renderStyledInputSigPassword(p, "vp-in-"+itemCopy.ID, valSig, itemCopy.Key, doc.Title, func() bool {
					m.editorRev.Track()
					if !m.privacyMask() {
						return false
					}
					v := strings.TrimSpace(valSig.Get())
					if v == "" {
						return false
					}
					if isSensitiveKey || isIdentKey {
						return true
					}
					if isEpKey && privacy.IsPrivateEndpoint(v) {
						return true
					}
					return privacy.MaskPath(v) != v || privacy.MaskFreeText(v) != v
				})
			})
		}
	})
}

// --- 可视化第 3 组：方案与账号 ---

type editorProfilesAccountsKey struct {
	agentKey      string
	listRev       uint64
	activeProfile string
	profileCount  int
	accountCount  int
	oauthActive   bool
	oauthAccount  string
	privacyMask   bool
}

func (m *Module) renderEditorVisualProfilesAccountsSection(p uikit.Palette, ag registry.DiscoveredAgent) {
	ui.DynamicOn(func() editorProfilesAccountsKey {
		m.listRev.Track()
		m.editorRev.Track()
		curAg, _, ok := m.findAgentByKey(ag.Key)
		if !ok {
			curAg = ag
		}
		oaActive := curAg.OAuth != nil && curAg.OAuth.Active
		oaAcc := ""
		if curAg.OAuth != nil {
			oaAcc = curAg.OAuth.Account
		}
		return editorProfilesAccountsKey{
			agentKey:      curAg.Key,
			listRev:       m.listRev.Peek(),
			activeProfile: curAg.ActiveProfileID,
			profileCount:  len(m.configProfilesForAgent(curAg.Env.ID, curAg.Spec.ID)),
			accountCount:  len(m.savedAccountsForAgent(curAg.Spec.ID, curAg.Env.ID)),
			oauthActive:   oaActive,
			oauthAccount:  oaAcc,
			privacyMask:   m.privacyMask(),
		}
	}, func(_ editorProfilesAccountsKey) {
		curAg, _, ok := m.findAgentByKey(ag.Key)
		if !ok {
			curAg = ag
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
			m.renderEditorProfilesPanel(p, curAg)
			m.renderEditorOAuthAccountCard(p, curAg)
		})
	})
}

func (m *Module) renderEditorOAuthAccountCard(p uikit.Palette, ag registry.DiscoveredAgent) {
	if ag.OAuth == nil {
		return
	}
	oa := ag.OAuth
	savedList := m.savedAccountsForAgent(ag.Spec.ID, ag.Env.ID)

	ui.Column().Style(style.Width(style.Fill), style.Gap(7), style.Padding(11, 13), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconUser).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_agents_oauth_panel_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			if oa.Plan != "" {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, oa.Plan)
			}
			if !oa.Active {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_agents_oauth_inactive"))
			} else if oa.Expired && oa.HasRefreshToken {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_agents_oauth_token_auto_refresh"))
			} else if oa.Expired {
				uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_agents_oauth_token_expired"))
			} else {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_agents_oauth_signed_in"))
			}
			ui.Spacer()
			if oa.Active && oa.CanSwitch {
				uikit.RenderPillButton(p, "ed-oa-cap", uikit.IconPlus, i18n.T("t_agents_oauth_save_account"), false, func() {
					m.captureAgentAccountAsync(ag, "")
				})
			}
			uikit.RenderPillButton(p, "ed-oa-mgr", uikit.IconSwitch, i18n.Tf("t_agents_oauth_manage_accounts", i18n.Args{"count": len(savedList)}), false, func() {
				m.CloseEditorDrawer()
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, ag.Spec.ID)
				}
			})
		})

		ui.Column().Style(style.Gap(4), style.Padding(8, 10), style.Radius(7), style.Background(p.SurfaceSub)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Text(i18n.T("t_agents_oauth_current_account")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(m.formatAccountDisplay(oa.Account)).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.MonoFW(600))), style.Font(p.Mono()), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
				uikit.RenderCopyPillButton(p, "ed-oa-acc", i18n.T("t_common_copy"), i18n.T("t_agents_copy_oauth_account"), oa.Account, m.copyTextToClipboard)
			})
			metaLine := oa.Provider
			if oa.DisplayName != "" {
				metaLine += " · " + m.formatAccountDisplay(oa.DisplayName)
			}
			if !oa.ExpiresAt.IsZero() {
				metaLine += " · " + i18n.Tf("t_agents_oauth_expires_at", i18n.Args{"time": m.formatDateTimeWithTZ(oa.ExpiresAt)})
			}
			ui.Text(metaLine).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
			if oa.SourcePath != "" {
				ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_agents_oauth_cred_file")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
					ui.Text(m.maskPath(oa.SourcePath)).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
					uikit.RenderCopyPillButton(p, "ed-oa-path", i18n.T("t_common_copy"), i18n.T("t_agents_copy_cred_path"), oa.SourcePath, m.copyTextToClipboard)
				})
			}
		})

		if len(savedList) > 0 {
			ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.Text(i18n.T("t_agents_oauth_quick_switch")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
				for _, acc := range savedList {
					accCopy := acc
					active := m.isSavedAccountCurrentlyActive(accCopy)
					lbl := m.formatAccountDisplay(accCopy.Account)
					if accCopy.Note != "" {
						lbl = m.maskFreeText(accCopy.Note) + " (" + uikit.TruncateText(lbl, 16) + ")"
					}
					uikit.RenderToggleChip(p, "ed-sw-"+accCopy.ID, lbl, active, func() {
						if !active {
							m.confirmSwitchAccount(accCopy)
						}
					})
				}
			})
		}
	})
}

// --- 可视化第 4 组：网关与路由 ---

type editorGatewaySectionKey struct {
	agentKey    string
	gatewayMode string
	ruleCount   int
	listRev     uint64
	privacyMask bool
}

func (m *Module) renderEditorVisualGatewaySection(p uikit.Palette, ag registry.DiscoveredAgent) {
	// 1. 网关代理模式卡片
	ui.DynamicOn(func() editorGatewaySectionKey {
		m.listRev.Track()
		m.editorRev.Track()
		curAg, _, ok := m.findAgentByKey(ag.Key)
		if !ok {
			curAg = ag
		}
		return editorGatewaySectionKey{
			agentKey:    curAg.Key,
			gatewayMode: string(m.gatewayModeForAgent(curAg)),
			ruleCount:   len(m.agentGatewayModelMap(curAg)),
			listRev:     m.listRev.Peek(),
			privacyMask: m.privacyMask(),
		}
	}, func(gk editorGatewaySectionKey) {
		curAg, _, ok := m.findAgentByKey(ag.Key)
		if !ok {
			curAg = ag
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(7), style.Padding(11, 13), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_agents_gateway_title"), i18n.T("t_agents_gateway_hint"))
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
					for _, gm := range []struct {
						id    appcfg.RouteMode
						label string
					}{
						{appcfg.RouteDirect, i18n.T("t_agents_gateway_direct")},
						{appcfg.RouteRouting, i18n.T("t_agents_gateway_routing")},
						{appcfg.RouteAggregation, i18n.T("t_agents_gateway_aggregation")},
					} {
						gmCopy := gm
						uikit.RenderToggleChip(p, "gwmode-"+string(gmCopy.id), gmCopy.label, gk.gatewayMode == string(gmCopy.id), func() {
							m.applyAgentGatewayMode(curAg, gmCopy.id)
							m.bumpEditor()
						})
					}
				})
			})

			m.renderEditorModelMappingCard(p, curAg)
			m.renderEditorAuthDiagnosticCard(p, curAg)
		})
	})
}

func (m *Module) renderEditorModelMappingCard(p uikit.Palette, ag registry.DiscoveredAgent) {
	isClaude := strings.EqualFold(ag.Spec.ID, "claude")
	gwRules := m.agentGatewayModelMap(ag)
	ruleKeys := make([]string, 0, len(gwRules))
	for k := range gwRules {
		ruleKeys = append(ruleKeys, k)
	}
	sort.Strings(ruleKeys)

	sonnetSig := uikit.BindString(&m.editorDrawer.SonnetModel)
	opusSig := uikit.BindString(&m.editorDrawer.OpusModel)
	haikuSig := uikit.BindString(&m.editorDrawer.HaikuModel)
	subagentSig := uikit.BindString(&m.editorDrawer.SubagentModel)
	reasonSig := uikit.BindString(&m.editorDrawer.ReasoningModel)

	ui.Column().Style(style.Width(style.Fill), style.Gap(9), style.Padding(11, 13), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_agents_model_map_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			if len(ruleKeys) > 0 {
				uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, fmt.Sprintf("%d", len(ruleKeys)))
			}
			ui.Spacer()
			if isClaude {
				uikit.RenderPillButton(p, "ed-mm-fill", uikit.IconSparkle, i18n.T("t_agents_model_map_fill_all"), false, func() {
					base := strings.TrimSpace(m.editorDrawer.Model)
					if base != "" {
						m.editorDrawer.SonnetModel = base
						m.editorDrawer.OpusModel = base
						m.editorDrawer.HaikuModel = base
						m.editorDrawer.SubagentModel = base
						m.editorDrawer.ReasoningModel = base
						sonnetSig.Set(base)
						opusSig.Set(base)
						haikuSig.Set(base)
						subagentSig.Set(base)
						reasonSig.Set(base)
					}
					uikit.MarkScopedUpdate()
				})
				uikit.RenderPillButton(p, "ed-mm-clear", uikit.IconTrash, i18n.T("t_agents_model_map_clear"), false, func() {
					m.editorDrawer.SonnetModel = ""
					m.editorDrawer.OpusModel = ""
					m.editorDrawer.HaikuModel = ""
					m.editorDrawer.SubagentModel = ""
					m.editorDrawer.ReasoningModel = ""
					sonnetSig.Set("")
					opusSig.Set("")
					haikuSig.Set("")
					subagentSig.Set("")
					reasonSig.Set("")
					uikit.MarkScopedUpdate()
				})
			}
		})

		if isClaude {
			ui.Text(i18n.T("t_agents_model_map_claude_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_agents_model_map_sonnet"), "ANTHROPIC_DEFAULT_SONNET_MODEL")
					ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
						renderStyledInputSig(p, "ed-mm-sonnet", sonnetSig, "claude-sonnet-4-5", i18n.T("t_agents_model_map_sonnet"), false)
					})
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_agents_model_map_opus"), "ANTHROPIC_DEFAULT_OPUS_MODEL")
					ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
						renderStyledInputSig(p, "ed-mm-opus", opusSig, "claude-opus-4-6", i18n.T("t_agents_model_map_opus"), false)
					})
				})
			})
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_agents_model_map_haiku"), "ANTHROPIC_DEFAULT_HAIKU_MODEL")
					ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
						renderStyledInputSig(p, "ed-mm-haiku", haikuSig, "claude-haiku-4-5", i18n.T("t_agents_model_map_haiku"), false)
					})
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
					uikit.RenderFieldLabel(p, i18n.T("t_agents_model_map_subagent"), "CLAUDE_CODE_SUBAGENT_MODEL")
					ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
						renderStyledInputSig(p, "ed-mm-subagent", subagentSig, "claude-sonnet-4-5", i18n.T("t_agents_model_map_subagent"), false)
					})
				})
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_agents_model_map_reasoning"), "ANTHROPIC_REASONING_MODEL")
				ui.Box().Style(style.Width(style.Fill)).Direction(ui.LeftToRight).Children(func() {
					renderStyledInputSig(p, "ed-mm-reason", reasonSig, "claude-opus-4-6", i18n.T("t_agents_model_map_reasoning"), false)
				})
			})

			ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
		}

		ui.Text(i18n.T("t_agents_model_map_gateway_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))

		if len(ruleKeys) == 0 {
			ui.Box().Style(style.Width(style.Fill), style.Padding(7, 9), style.Radius(7), style.Background(p.SurfaceSub)).Children(func() {
				ui.Text(i18n.T("t_agents_model_map_empty")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
			})
		} else {
			ui.Column().Style(style.Gap(5)).Children(func() {
				for _, from := range ruleKeys {
					fromKey := from
					toVal := gwRules[fromKey]
					ui.Row().Key("ed-gwmm-"+fromKey).Style(
						style.Width(style.Fill), style.Padding(6, 9), style.Radius(7), style.Background(p.SurfaceSub),
						style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(7),
					).Children(func() {
						ui.Text(fromKey).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
						ui.Text("->").Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(toVal).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Cyan), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderPillButton(p, "ed-gwmm-del-"+fromKey, uikit.IconTrash, i18n.T("t_profiles_action_delete"), false, func() {
							m.deleteAgentGatewayModelMapRule(ag, fromKey)
							m.bumpList()
							m.bumpEditor()
						})
					})
				}
			})
		}

		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(p, "ed-gwmm-from", &m.editorDrawer.ModelMapFromDraft, i18n.T("t_agents_model_map_from_ph"), i18n.T("t_agents_model_map_from_ph"), false)
			})
			ui.Text("->").Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(p, "ed-gwmm-to", &m.editorDrawer.ModelMapToDraft, i18n.T("t_agents_model_map_to_ph"), i18n.T("t_agents_model_map_to_ph"), false)
			})
			uikit.RenderPillButton(p, "ed-gwmm-add", uikit.IconPlus, i18n.T("t_agents_model_map_add"), true, func() {
				m.addAgentGatewayModelMapRule(ag, m.editorDrawer.ModelMapFromDraft, m.editorDrawer.ModelMapToDraft)
				m.bumpList()
				m.bumpEditor()
			})
		})
	})
}

// --- 源码双栏工作区：左侧 210px 真实配置段落大纲 TOC（含行号与点击跳转） + 右侧稳定 CodeEditor ---

func (m *Module) renderEditorRawWorkspace(p uikit.Palette, winSize ui.Reader[ui.Size]) {
	st := m.editorDrawer.CodeEditor
	if st == nil {
		ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Text(i18n.T("t_agents_raw_no_file")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
		})
		return
	}
	privacyOn := m.privacyMask() && !m.editorDrawer.RevealRawForEdit
	displaySt := st
	if privacyOn {
		if red := m.editorDrawer.ensureRedactedCodeEditor(); red != nil {
			displaySt = red
		}
	}
	st.SoftWrap = m.editorDrawer.SoftWrap
	displaySt.SoftWrap = m.editorDrawer.SoftWrap
	wrapSig := ui.NewSignal(m.editorDrawer.SoftWrap)
	diffViewer := m.editorDrawer.DiffViewer

	type rawEditorSnapshot struct {
		bufVer    uint64
		modified  bool
		lineCount int
		line      int
		col       int
	}
	rawSnapSig := ui.NewSignal(rawEditorSnapshot{
		bufVer:    st.Buffer.Version(),
		modified:  st.Buffer.Modified(),
		lineCount: displaySt.Buffer.LineCount(),
	})

	ui.Row().Key("ed-raw-split").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Align(style.Stretch)).Children(func() {
		// 左侧源码大纲 TOC（独立 ScrollView 挂载在外永不回顶）
		ui.Column().Key("ed-raw-toc-rail").Style(
			style.Width(func() float32 { return dialogTOCWidthForWindow(winSize.Get().Width) }),
			style.NoShrink(true),
			style.Height(style.Fill),
			style.Background(p.Rail),
			style.BorderColor(p.Divider),
			style.BorderWidth(style.Pad(0, 1, 0, 0).Logical()),
		).Children(func() {
			ui.Row().Style(style.Padding(10, 12, 6, 12), style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(i18n.T("t_agents_cfg_toc_raw_title")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
				ui.Text(func() string {
					_ = rawSnapSig.Get().bufVer
					return i18n.Tf("t_agents_cfg_toc_raw_count", i18n.Args{"count": len(m.editorDrawer.cachedOutlineEntries())})
				}).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true)).ContentTransition(uikit.NumericTransition)
			})

			ui.ScrollView().Key("ed-raw-toc-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.DynamicOn(func() editorRawTOCKey {
					m.editorRev.Track()
					ver := rawSnapSig.Get().bufVer
					return editorRawTOCKey{
						loadedPath:    m.editorDrawer.LoadedPath,
						loadedFormat:  m.editorDrawer.LoadedFormat,
						bufVersion:    ver,
						origLen:       len(m.editorDrawer.OriginalText),
						activeTOCID:   m.editorDrawer.ActiveTOCID,
						activeTOCLine: m.editorDrawer.ActiveTOCLine,
						privacyMask:   m.privacyMask(),
					}
				}, func(rk editorRawTOCKey) {
					entries := m.editorDrawer.cachedOutlineEntries()
					if len(entries) == 0 {
						ui.Column().Style(style.Padding(16, 12), style.Align(style.Center)).Children(func() {
							ui.Text(i18n.T("t_agents_cfg_toc_raw_empty")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
						})
						return
					}
					ui.Column().Style(style.Padding(4, 6, 12, 6), style.Gap(2)).Children(func() {
						for _, entry := range entries {
							eCopy := entry
							active := (rk.activeTOCID != "" && rk.activeTOCID == eCopy.ID) || (rk.activeTOCID == "" && rk.activeTOCLine > 0 && rk.activeTOCLine == eCopy.Line)
							padStart := float32(6 + min(eCopy.Depth, 2)*10)
							attrs := []style.Attr{
								style.Width(style.Fill),
								style.MinHeight(26),
								style.Padding(3, 7, 3, padStart),
								style.Radius(6),
								style.Align(style.Center),
								style.Gap(5),
								style.Cursor(style.CursorPointer),
								style.BorderWidth(1),
								uikit.ControlMotion,
							}
							if active {
								attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
							} else {
								attrs = append(attrs,
									style.Background(style.Color{}),
									style.BorderColor(style.Color{}),
									style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Divider)),
								)
							}
							fg := p.TextSecondary
							fw := 500
							if eCopy.Kind == "section" || eCopy.Kind == "array" || eCopy.Kind == "object" {
								fg = p.Text
								fw = 600
							}
							if active {
								fg = p.Accent
								fw = 700
							}
							tocLabel := m.maskFreeText(m.maskPath(eCopy.Label))
							btn := ui.ButtonBase().Key("ed-rtoc-" + eCopy.ID).Style(attrs...).Label(fmt.Sprintf("%s L%d", tocLabel, eCopy.Line))
							btn.Children(func() {
								if active {
									ui.Box().Key("ed-rtoc-ind").Style(
										style.Width(2.5), style.Height(14), style.Radius(99), style.Background(p.Accent), style.NoShrink(true),
										uikit.TabIndicatorMotion("agent-cfg-raw-toc"),
									)
								}
								ui.Text(tocLabel).Style(
									style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(fw))),
									style.TextColor(fg), style.Grow(1), style.MinWidth(0), style.SingleLine(true),
								).Direction(ui.LeftToRight)
								ui.Text(fmt.Sprintf("L%d", eCopy.Line)).Style(
									style.FontSize(p.FS(9.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true),
								)
							})
							btn.OnClick(m.editorRev.Action(func() {
								m.jumpEditorToLine(eCopy.Line, eCopy.ID, p.AccentSoft)
							}))
						}
					})
				})
			})
		})

		// 右侧源码编辑器（editor.View 保持稳定，绝不因外部 BumpUI 或 TOC 点击重建）
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
			ui.Row().Style(style.Padding(6, 14), style.Gap(8), style.Align(style.Center), style.Background(p.SurfaceSub), style.NoShrink(true)).Children(func() {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, m.editorDrawer.LoadedFormat.DisplayName())
				ui.Show(func() bool {
					return rawSnapSig.Get().modified
				}, func() {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_agents_raw_modified"))
				})
				ui.Spacer()
				if !privacyOn {
					uikit.RenderPillButton(p, "ed-pretty", uikit.IconSparkle, i18n.T("t_agents_raw_format"), false, func() {
						if formatted, err := formats.PrettyFormat(m.editorDrawer.LoadedFormat, st.Buffer.String()); err != nil {
							m.editorDrawer.ValidationErr = i18n.FormatError(err)
						} else {
							st.Buffer.Set(formatted)
							m.editorDrawer.ValidationErr = ""
						}
						m.bumpEditor()
					})
				}
				ui.DynamicOn(wrapSig.Get, func(wrap bool) {
					uikit.RenderToggleChip(p, "ed-wrap", i18n.T("t_agents_raw_soft_wrap"), wrap, func() {
						m.editorDrawer.SoftWrap = !m.editorDrawer.SoftWrap
						st.SoftWrap = m.editorDrawer.SoftWrap
						st.Refresh()
						if displaySt != st {
							displaySt.SoftWrap = m.editorDrawer.SoftWrap
							displaySt.Refresh()
						}
						if diffViewer != nil {
							diffViewer.Wrap = m.editorDrawer.SoftWrap
							diffViewer.Refresh()
						}
						wrapSig.Set(m.editorDrawer.SoftWrap)
						uikit.MarkScopedUpdate()
					})
				})
				ui.DynamicOn(func() bool {
					_ = uikit.EditorMinimapRev().Get()
					return uikit.EditorMinimapVisible()
				}, func(mmVis bool) {
					uikit.RenderToggleChip(p, "ed-minimap", i18n.T("t_editor_minimap_label"), mmVis, func() {
						uikit.ToggleEditorMinimap()
						uikit.MarkScopedUpdate()
					})
				})
			})
			if privacyOn {
				ui.Row().Style(
					style.Width(style.Fill), style.Padding(6, 14), style.Gap(8), style.Align(style.Center),
					style.Background(p.AccentSoft.Alpha(0.75)), style.BorderColor(p.AccentBorder.Alpha(0.55)),
					style.BorderWidth(0, 0, 1, 0), style.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconEyeOff).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_privacy_raw_readonly_notice")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
					uikit.RenderPillButton(p, "ed-raw-reveal-edit", uikit.IconEye, i18n.T("t_privacy_action_reveal_edit"), true, func() {
						m.editorDrawer.RevealRawForEdit = true
						m.editorRev.Bump()
					})
				})
			} else if m.privacyMask() && m.editorDrawer.RevealRawForEdit {
				ui.Row().Style(
					style.Width(style.Fill), style.Padding(6, 14), style.Gap(8), style.Align(style.Center),
					style.Background(p.WarningSoft.Alpha(0.75)), style.BorderColor(p.Warning.Alpha(0.45)),
					style.BorderWidth(0, 0, 1, 0), style.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconEye).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(i18n.T("t_privacy_toast_off_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
					uikit.RenderPillButton(p, "ed-raw-relock", uikit.IconEyeOff, i18n.T("t_privacy_btn_on"), false, func() {
						m.editorDrawer.RevealRawForEdit = false
						m.editorRev.Bump()
					})
				})
			}
			edKey := "agents-raw-ed"
			if privacyOn {
				edKey = "agents-raw-ed-redacted"
			}
			uikit.RenderEditorWithMinimap(displaySt, p, uikit.EditorMinimapOptions{
				Key:        edKey,
				CursorLine: func() int { return rawSnapSig.Peek().line },
			})
			ui.Row().Style(style.Padding(4, 14), style.Gap(12), style.Background(p.StatusBar), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(func() string {
					snap := rawSnapSig.Get()
					return i18n.Tf("t_agents_raw_cursor_pos", i18n.Args{"line": snap.line + 1, "col": snap.col + 1})
				}).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
				if diffViewer != nil {
					ui.Text(func() string {
						add, del := diffViewer.Stats()
						return fmt.Sprintf("+%d -%d", add, del)
					}).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Cyan)).Direction(ui.LeftToRight)
				}
				ui.Spacer()
				ui.Text(func() string {
					return i18n.Tn("t_agents_raw_line_count", rawSnapSig.Get().lineCount, nil)
				}).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
			})
		})
	})

	// 单一 Watch 订阅编辑器变更，避免在多个视图绑定中重复调用 st.ensure()/notifyChanges() 触发 OwnedWrites
	ui.Watch(func() rawEditorSnapshot {
		pos := displaySt.CursorPos()
		if displaySt != st {
			_ = st.CursorPos()
		}
		return rawEditorSnapshot{
			bufVer:    st.Buffer.Version(),
			modified:  st.Buffer.Modified(),
			lineCount: displaySt.Buffer.LineCount(),
			line:      pos.Line,
			col:       pos.Col,
		}
	}, func(cur, prev rawEditorSnapshot) {
		rawSnapSig.Set(cur)
		if cur.bufVer != prev.bufVer && cur.bufVer != m.editorDrawer.DraftBufferVersion {
			if m.syncEditorRawDraft() {
				m.editorDrawer.ParamValidationErrs = nil
				m.editorDrawer.ParamDraftValues = nil
				if f := m.editorDrawer.DraftFiles[m.editorDrawer.LoadedPath]; f != nil {
					f.paramErrs, f.paramValues = nil, nil
				}
			}
			m.editorRev.Bump()
		}
	})
}

func (m *Module) renderEditorDiffTab(p uikit.Palette) {
	rawDiff := m.editorDrawer.DiffViewer
	if rawDiff == nil {
		return
	}
	privacyOn := m.privacyMask() && !m.editorDrawer.RevealRawForEdit
	d := rawDiff
	if privacyOn {
		if red := m.editorDrawer.ensureRedactedDiffViewer(); red != nil {
			d = red
		}
	}
	rawDiff.Wrap = m.editorDrawer.SoftWrap
	d.Wrap = m.editorDrawer.SoftWrap
	layoutSig := ui.NewSignal(d.Layout)
	if !privacyOn {
		ui.Watch(func() uint64 {
			_, _ = d.Stats()
			return d.New.Version()
		}, func(version, _ uint64) {
			if version != m.editorDrawer.DraftBufferVersion {
				m.syncEditorRawDraft()
				m.editorRev.Bump()
			}
		})
	}

	ui.Show(func() bool {
		// 始终以真实未脱敏 Diff 判断是否存在变更，防止仅修改密钥时误报“无变更”
		m.editorRev.Track()
		return len(rawDiff.Hunks()) == 0 && !rawDiff.Comparing()
	}, func() {
		ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(6)).Children(func() {
			ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_agents_diff_no_changes")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
		})
	}, func() {
		ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
			if privacyOn {
				ui.Row().Style(
					style.Width(style.Fill), style.Padding(6, 12), style.Gap(8), style.Align(style.Center),
					style.Background(p.AccentSoft.Alpha(0.75)), style.BorderColor(p.AccentBorder.Alpha(0.55)),
					style.BorderWidth(0, 0, 1, 0), style.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconEyeOff).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_privacy_raw_readonly_notice")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
					uikit.RenderPillButton(p, "ed-diff-reveal-edit", uikit.IconEye, i18n.T("t_privacy_action_reveal_edit"), true, func() {
						m.editorDrawer.RevealRawForEdit = true
						m.editorRev.Bump()
					})
				})
			} else if m.privacyMask() && m.editorDrawer.RevealRawForEdit {
				ui.Row().Style(
					style.Width(style.Fill), style.Padding(6, 12), style.Gap(8), style.Align(style.Center),
					style.Background(p.WarningSoft.Alpha(0.75)), style.BorderColor(p.Warning.Alpha(0.45)),
					style.BorderWidth(0, 0, 1, 0), style.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconEye).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(i18n.T("t_privacy_toast_off_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
					uikit.RenderPillButton(p, "ed-diff-relock", uikit.IconEyeOff, i18n.T("t_privacy_btn_on"), false, func() {
						m.editorDrawer.RevealRawForEdit = false
						m.editorRev.Bump()
					})
				})
			}
			ui.DynamicOn(func() editor.DiffLayout {
				return layoutSig.Get()
			}, func(curLayout editor.DiffLayout) {
				ui.Row().Unselectable().Style(
					style.Width(style.Fill), style.NoShrink(true),
					style.Padding(6, 12), style.Gap(6), style.Align(style.Center), style.Wrap(true),
					style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
				).Children(func() {
					ui.Spacer()
					uikit.RenderDiffHunkNav(d, p, "ed-diff")
					uikit.RenderToggleChip(p, "ed-diff-split", i18n.T("t_codews_ext_diff_split"), curLayout == editor.DiffSplit, func() {
						rawDiff.Layout = editor.DiffSplit
						d.Layout = editor.DiffSplit
						layoutSig.Set(editor.DiffSplit)
					})
					uikit.RenderToggleChip(p, "ed-diff-unified", i18n.T("t_codews_ext_diff_unified"), curLayout == editor.DiffUnified, func() {
						rawDiff.Layout = editor.DiffUnified
						d.Layout = editor.DiffUnified
						layoutSig.Set(editor.DiffUnified)
					})
				})
				diffKeyPrefix := "ed-diff"
				if privacyOn {
					diffKeyPrefix = "ed-diff-redacted"
				}
				uikit.RenderDiffWithMinimap(d, p, uikit.DiffMinimapOptions{
					Key: fmt.Sprintf("%s-%d", diffKeyPrefix, curLayout),
				})
			})
		})
	})
}

type editorSnapshotsKey struct {
	agentKey   string
	loadedPath string
	snapCount  int
	firstID    string
}

func (m *Module) renderEditorSnapshotsWorkspace(p uikit.Palette) {
	// ScrollView 挂载在 DynamicOn 外部，永不因刷新弹回顶部
	ui.ScrollView().Key("ed-snaps-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.DynamicOn(func() editorSnapshotsKey {
			m.editorRev.Track()
			firstID := ""
			if len(m.editorDrawer.Snapshots) > 0 {
				firstID = m.editorDrawer.Snapshots[0].ID
			}
			return editorSnapshotsKey{
				agentKey:   m.editorDrawer.AgentKey,
				loadedPath: m.editorDrawer.LoadedPath,
				snapCount:  len(m.editorDrawer.Snapshots),
				firstID:    firstID,
			}
		}, func(sk editorSnapshotsKey) {
			ag, _, ok := m.findAgentByKey(sk.agentKey)
			if !ok {
				return
			}
			snaps := m.editorDrawer.Snapshots
			if len(snaps) == 0 {
				ui.Column().Style(style.Width(style.Fill), style.Padding(48, 20), style.Align(style.Center), style.Justify(style.Center), style.Gap(6)).Children(func() {
					ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_agents_snapshots_empty_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
					ui.Text(i18n.T("t_agents_snapshots_empty_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				})
				return
			}
			ui.Column().Selectable().Style(style.Padding(12, 16), style.Gap(8)).Children(func() {
				for i, snap := range snaps {
					snapCopy := snap
					if snapCopy.IsBaseline {
						ui.Row().Key("snap-baseline").Style(
							style.Width(style.Fill), style.Padding(11, 13), style.Gap(10), style.Radius(10), style.Align(style.Center),
							style.Background(p.SuccessSoft), style.BorderWidth(1), style.BorderColor(p.Success.Alpha(0.38)),
						).Children(func() {
							ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Success), style.NoShrink(true))
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_agents_snapshots_baseline_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
									uikit.RenderTinyTag(p, p.Card, p.Success, i18n.T("t_agents_snapshots_baseline_tag"))
								})
								ui.Text(i18n.Tf("t_agents_snapshots_saved_at", i18n.Args{
									"time": m.formatDateTimeWithTZ(snapCopy.CreatedAt),
									"size": uikit.FormatBytes(snapCopy.Size),
								})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true))
							})
							uikit.RenderPrimaryAction(p, "restore-baseline", uikit.IconHistory, i18n.T("t_agents_snapshots_restore_baseline"), func() {
								m.confirm(host.ConfirmSpec{
									Title:        i18n.T("t_agents_snapshots_confirm_baseline_title"),
									Message:      i18n.Tf("t_agents_snapshots_confirm_baseline_msg", i18n.Args{"file": filepath.Base(m.editorDrawer.LoadedPath)}),
									ConfirmLabel: i18n.T("t_agents_snapshots_confirm_baseline_ok"),
									OnConfirm: func() {
										m.restoreBaselineAsync(ag.Spec.ID, ag.Spec.Name, ag.Env.ID, ag.Env.Label, m.editorDrawer.LoadedPath)
									},
								})
								uikit.MarkScopedUpdate()
							})
						})
						continue
					}

					ui.Row().Key(fmt.Sprintf("snap-%d", i)).Style(
						style.Width(style.Fill), style.Padding(10, 12), style.Gap(10), style.Radius(9), style.Align(style.Center),
						style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
					).Children(func() {
						ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Text(m.formatDateTimeWithTZ(snapCopy.CreatedAt)).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true))
							ui.Text(snapCopy.FileName+" · "+uikit.FormatBytes(snapCopy.Size)).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						})
						uikit.RenderPillButton(p, fmt.Sprintf("restore-%d", i), uikit.IconRefresh, i18n.T("t_agents_snapshots_rollback"), false, func() {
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
							uikit.MarkScopedUpdate()
						})
					})
				}
			})
		})
	})
}

func (m *Module) renderEditorFooterRegion(p uikit.Palette) {
	ui.DynamicOn(func() editorFooterKey {
		m.editorRev.Track()
		hasBaseline := false
		for _, s := range m.editorDrawer.Snapshots {
			if s.IsBaseline {
				hasBaseline = true
				break
			}
		}
		reloadKey := ""
		blocking := 0
		if rel := m.editorDrawer.LastReload; rel != nil {
			reloadKey = string(rel.Kind) + "|" + rel.ActionLabel + "|" + rel.Message
			if rel.Plan != nil {
				blocking = rel.Plan.RequiredBlockingCount()
			}
		}
		return editorFooterKey{
			agentKey:          m.editorDrawer.AgentKey,
			remoteMode:        m.editorDrawer.RemoteMode,
			subTab:            m.editorDrawer.SubTab,
			visualSec:         clampVisualSection(m.editorDrawer.VisualSection),
			saving:            m.editorDrawer.Saving,
			paramsDirty:       m.editorDrawer.ParamsDirty,
			hasBaseline:       hasBaseline,
			snapCount:         len(m.editorDrawer.Snapshots),
			loadedPath:        m.editorDrawer.LoadedPath,
			reloadKey:         reloadKey,
			blockingCnt:       blocking,
			activeProfileID:   m.editorDrawer.ActiveProfileID,
			activeProfileName: m.editorDrawer.ActiveProfileName,
			syncActiveProfile: m.editorDrawer.SyncActiveProfile,
			upstreamChanged:   m.editorDrawer.UpstreamChanged,
			privacyMask:       m.privacyMask(),
		}
	}, func(fk editorFooterKey) {
		ag, _, _ := m.findAgentByKey(fk.agentKey)
		ui.Column().Selectable().Style(style.Padding(10, 16), style.Gap(8), style.NoShrink(true), style.Background(p.Card)).Children(func() {
			if rel := m.editorDrawer.LastReload; rel != nil {
				actionLbl, relMsg := agentsReloadFeedback(rel, ag)
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, actionLbl)
					ui.Text(relMsg).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
					if rel.Plan != nil && rel.Plan.RequiredBlockingCount() > 0 {
						planCopy := cloneClientReloadPlan(*rel.Plan)
						uikit.RenderDangerAction(p, "rel-manage-clients", uikit.IconAlert, i18n.Tf("t_client_reload_drawer_btn_manage", i18n.Args{"count": planCopy.RequiredBlockingCount()}), func() {
							m.OpenClientReloadModal(planCopy)
						})
					}
					if rel.Kind == registry.ReloadCLIRestart && rel.Command != "" {
						uikit.RenderPillButton(p, "rel-term", uikit.IconTerminal, i18n.T("t_agents_reload_run_embedded"), false, func() {
							if m.host != nil && m.host.Terminal() != nil {
								if err := m.host.Terminal().Open(host.TerminalLaunchRequest{Title: ag.Spec.Name, Command: rel.Command, Env: ag.Env, AgentID: ag.Spec.ID}); err != nil {
									m.toast(i18n.T("t_agents_toast_term_launch_failed"), i18n.FormatError(err), "error")
								}
							}
							uikit.MarkScopedUpdate()
						})
						uikit.RenderPillButton(p, "rel-term-wt", uikit.IconExternalLink, i18n.T("t_agents_action_external_wt_short"), false, func() {
							if m.host != nil && m.host.Terminal() != nil {
								if err := m.host.Terminal().Open(host.TerminalLaunchRequest{Title: ag.Spec.Name, Command: rel.Command, Env: ag.Env, AgentID: ag.Spec.ID, ForceExternal: true}); err != nil {
									m.toast(i18n.T("t_agents_toast_wt_launch_failed"), i18n.FormatError(err), "error")
								}
							}
							uikit.MarkScopedUpdate()
						})
					} else if rel.Kind == registry.ReloadAppRestart && rel.NeedsConfirm {
						uikit.RenderDangerAction(p, "rel-restart", uikit.IconRefresh, i18n.T("t_agents_reload_graceful_restart"), func() {
							m.confirm(host.ConfirmSpec{
								Title:        i18n.Tf("t_agents_reload_confirm_restart_title", i18n.Args{"name": ag.Spec.Name}),
								Message:      i18n.T("t_agents_reload_confirm_restart_msg"),
								ConfirmLabel: i18n.T("t_agents_reload_confirm_restart_ok"),
								Danger:       true,
								OnConfirm: func() {
									m.gracefulRestartAgentAsync(ag.Spec)
								},
							})
							uikit.MarkScopedUpdate()
						})
					}
				})
			}

			if !fk.remoteMode && (fk.subTab == 0 || fk.subTab == 1) && fk.activeProfileID != "" && fk.upstreamChanged && !fk.syncActiveProfile {
				shortName := uikit.TruncateText(m.maskFreeText(fk.activeProfileName), 22)
				ui.Row().Style(
					style.Width(style.Fill), style.Padding(6, 10), style.Radius(8), style.Gap(8), style.Align(style.Center), style.Wrap(true),
					style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.38)),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(i18n.Tf("t_agents_editor_upstream_changed_warn", i18n.Args{"name": shortName})).
						Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning), style.Grow(1), style.MinWidth(160))
					uikit.RenderPillButton(p, "ed-keep-sync-prof", uikit.IconRefresh, i18n.Tf("t_agents_editor_keep_updating_profile", i18n.Args{"name": shortName}), false, func() {
						m.editorDrawer.SyncActiveProfile = true
						m.editorDrawer.SyncProfileManual = true
						m.bumpEditor()
					})
					uikit.RenderPillButton(p, "ed-save-new-prof", uikit.IconPlus, i18n.T("t_agents_editor_save_as_new_profile"), true, func() {
						m.saveEditorConfigWithOptions(false, true)
					})
				})
			}

			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
				if fk.hasBaseline {
					uikit.RenderPillButton(p, "ed-restore-base", uikit.IconHistory, i18n.T("t_agents_snapshots_restore_baseline"), false, func() {
						m.confirm(host.ConfirmSpec{
							Title:        i18n.T("t_agents_snapshots_confirm_baseline_title"),
							Message:      i18n.Tf("t_agents_snapshots_confirm_baseline_msg_short", i18n.Args{"file": filepath.Base(m.editorDrawer.LoadedPath)}),
							ConfirmLabel: i18n.T("t_agents_snapshots_confirm_baseline_ok"),
							OnConfirm: func() {
								m.restoreBaselineAsync(ag.Spec.ID, ag.Spec.Name, ag.Env.ID, ag.Env.Label, m.editorDrawer.LoadedPath)
							},
						})
						uikit.MarkScopedUpdate()
					})
				}
				if !fk.remoteMode && (fk.subTab == 0 || fk.subTab == 1) && fk.activeProfileID != "" {
					syncLbl := i18n.Tf("t_agents_editor_sync_profile", i18n.Args{"name": uikit.TruncateText(m.maskFreeText(fk.activeProfileName), 20)})
					btnAttrs := []style.Attr{
						style.Height(26), style.Padding(0, 9), style.Radius(7), style.Align(style.Center), style.Gap(6),
						style.Cursor(style.CursorPointer), style.NoShrink(true), style.BorderWidth(1),
					}
					if fk.syncActiveProfile {
						btnAttrs = append(btnAttrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
					} else {
						btnAttrs = append(btnAttrs,
							style.Background(p.SurfaceSub), style.BorderColor(p.Border),
							style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
						)
					}
					syncBtn := ui.ButtonBase().Key("ed-sync-active-prof").Style(btnAttrs...).Label(syncLbl)
					syncBtn.Children(func() {
						boxAttrs := []style.Attr{
							uikit.SizeAttr(13, 13), style.Radius(3.5), style.Align(style.Center), style.Justify(style.Center),
							style.NoShrink(true), style.BorderWidth(1),
						}
						if fk.syncActiveProfile {
							boxAttrs = append(boxAttrs, style.Background(p.Accent), style.BorderColor(p.Accent))
							ui.Box().Style(boxAttrs...).Children(func() {
								ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(9, 9), style.TextColor(p.AccentText))
							})
						} else {
							boxAttrs = append(boxAttrs, style.Background(p.Card), style.BorderColor(p.BorderStrong))
							ui.Box().Style(boxAttrs...)
						}
						fg := p.TextSecondary
						fw := 500
						if fk.syncActiveProfile {
							fg = p.Accent
							fw = 600
						}
						ui.Text(syncLbl).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.SingleLine(true))
					})
					syncBtn.OnClick(m.editorRev.Action(func() {
						m.editorDrawer.SyncActiveProfile = !m.editorDrawer.SyncActiveProfile
						m.editorDrawer.SyncProfileManual = true
					}))
				}
				ui.Spacer()
				uikit.RenderPillButton(p, "ed-cancel", nil, i18n.T("t_agents_action_close"), false, func() {
					m.CloseEditorDrawer()
				})

				if fk.subTab == 0 || fk.subTab == 1 {
					saveLabel := i18n.T("t_agents_action_save")
					if fk.remoteMode {
						if fk.saving {
							saveLabel = i18n.T("t_agents_action_sftp_uploading")
						} else {
							saveLabel = i18n.T("t_agents_action_sftp_upload")
						}
					}
					runSave := func(closeAfter bool) {
						m.saveEditorConfig(closeAfter)
					}
					uikit.RenderPillButton(p, "ed-save", uikit.IconCheck, saveLabel, false, func() {
						runSave(false)
					})
					uikit.RenderPrimaryAction(p, "ed-save-close", uikit.IconCheck, i18n.T("t_agents_action_save_close"), func() {
						runSave(true)
					})
				}
			})
		})
	})
}
