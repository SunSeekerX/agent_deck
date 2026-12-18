package termtheme

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/fuzzy"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CommandHistoryModalState 保存终端命令历史模糊检索浮层的交互状态（由主终端与代码工作台各自持有）。
type CommandHistoryModalState struct {
	Open          bool
	Sending       bool
	Query         string
	Scope         termkit.HistoryScope
	SelectedIdx   int
	SessionID     string
	PaneID        string
	WindowTitle   string
	WorkDir       string
	ShellFamily   string
	IsWSL         bool
	WSLDistro     string
	EnvKey        string
	GlobalEntries []termkit.CommandHistoryEntry
	DirEntries    []termkit.CommandHistoryEntry
	GlobalLoading bool
	LoadSeq       uint64
	Input         *ui.TextInputElement
}

// ResetForOpen 重置打开态并绑定目标窗格上下文（清空上一窗口全局缓存，杜绝跨窗口残留误提交）。
func (st *CommandHistoryModalState) ResetForOpen(sessionID, paneID, title, workDir, shellFamily string) {
	st.ResetForOpenWithEnv(sessionID, paneID, title, workDir, shellFamily, false, "")
}

// ResetForOpenWithEnv 重置打开态并绑定含 WSL 发行版上下文的目标窗格。
func (st *CommandHistoryModalState) ResetForOpenWithEnv(sessionID, paneID, title, workDir, shellFamily string, isWSL bool, wslDistro string) {
	if st == nil {
		return
	}
	fam := strings.ToLower(strings.TrimSpace(shellFamily))
	dist := strings.ToLower(strings.TrimSpace(wslDistro))
	nextEnvKey := fmt.Sprintf("%s|%v|%s", fam, isWSL, dist)
	// 严格隔离跨窗口/跨环境的全局历史：只要目标会话、窗格或环境发生变化，立刻清空旧 GlobalEntries。
	st.GlobalEntries = nil
	st.DirEntries = nil
	st.Open = true
	st.Sending = false
	st.Query = ""
	st.Scope = termkit.HistoryScopeAll
	st.SelectedIdx = 0
	st.SessionID = sessionID
	st.PaneID = paneID
	st.WindowTitle = strings.TrimSpace(title)
	st.WorkDir = strings.TrimSpace(workDir)
	st.ShellFamily = fam
	st.IsWSL = isWSL
	st.WSLDistro = strings.TrimSpace(wslDistro)
	st.EnvKey = nextEnvKey
	st.GlobalLoading = true
	st.LoadSeq++
}

// Close 关闭弹窗并清空临时搜索态与全局列表引用，避免关闭后残留跨窗口数据。
func (st *CommandHistoryModalState) Close() {
	if st == nil {
		return
	}
	st.Open = false
	st.Sending = false
	st.Query = ""
	st.SelectedIdx = 0
	st.GlobalLoading = false
	st.GlobalEntries = nil
	st.DirEntries = nil
	st.Input = nil
}

// CommandHistoryModalProps 定义共享命令历史检索弹窗的数据源与动作回调。
type CommandHistoryModalProps struct {
	KeyPrefix          string
	State              *CommandHistoryModalState
	TrackRev           func()
	WindowMarks        func() []termkit.CommandMark
	DirEntries         func() []termkit.CommandHistoryEntry
	StoreGlobalEntries func() []termkit.CommandHistoryEntry
	OnClose            func()
	OnSelect           func(command string, execute bool)
	OnCopy             func(command string)
}

type histModalRow struct {
	Key        string
	Index      int
	Item       termkit.RankedCommandHistoryItem
	IsSelected bool
}

// RenderCommandHistoryModal 渲染统一的三层优先级（本窗口 -> 同目录 -> 全局）终端命令历史模糊检索弹窗。
// 遵循 MyGo 1.0 Overlay 动效铁律（遮罩与居中面板直挂 ui.Overlay）、OverlaySafeTop 安全区与 ui.List 虚拟化。
func RenderCommandHistoryModal(p uikit.Palette, props CommandHistoryModalProps) {
	st := props.State
	if st == nil {
		return
	}
	c := ui.Current()
	keyPrefix := strings.TrimSpace(props.KeyPrefix)
	if keyPrefix == "" {
		keyPrefix = "term-hist"
	}

	ui.DynamicOn(func() uint64 {
		if props.TrackRev != nil {
			props.TrackRev()
		}
		if !st.Open {
			return 0
		}
		return st.LoadSeq
	}, func(seq uint64) {
		if !st.Open {
			return
		}
		localRev := ui.NewSignal[uint64](0)
		bumpLocal := func() {
			localRev.Set(localRev.Peek() + 1)
		}
		selSig := ui.NewSignal(st.SelectedIdx)
		var listEl *ui.ListElement[histModalRow, string]
		selectedCommand := ""

		resultMemo := ui.NewMemoFunc(func() termkit.CommandHistorySearchResult {
			if props.TrackRev != nil {
				props.TrackRev()
			}
			_ = localRev.Get()
			_ = i18n.Active()
			var winMarks []termkit.CommandMark
			if props.WindowMarks != nil {
				winMarks = props.WindowMarks()
			}
			var dirEntries []termkit.CommandHistoryEntry
			if props.DirEntries != nil {
				dirEntries = props.DirEntries()
			}
			var storeGlobal []termkit.CommandHistoryEntry
			if props.StoreGlobalEntries != nil {
				storeGlobal = props.StoreGlobalEntries()
			}
			mergedGlobal := make([]termkit.CommandHistoryEntry, 0, len(storeGlobal)+len(st.GlobalEntries))
			mergedGlobal = append(mergedGlobal, storeGlobal...)
			mergedGlobal = append(mergedGlobal, st.GlobalEntries...)

			return termkit.RankTerminalCommandHistory(termkit.CommandHistoryQuery{
				Query:         st.Query,
				ScopeFilter:   st.Scope,
				WindowMarks:   winMarks,
				DirEntries:    dirEntries,
				GlobalEntries: mergedGlobal,
				Limit:         240,
			})
		}, func(a, b termkit.CommandHistorySearchResult) bool {
			if a.WindowCount != b.WindowCount || a.DirCount != b.DirCount || a.GlobalCount != b.GlobalCount || a.TotalCount != b.TotalCount || len(a.Items) != len(b.Items) {
				return false
			}
			for i := range a.Items {
				x, y := a.Items[i], b.Items[i]
				if x.Scope != y.Scope || x.Entry.Command != y.Entry.Command || x.Score != y.Score || x.Entry.LastUsedAt != y.Entry.LastUsedAt || !slices.Equal(x.Positions, y.Positions) || historyExitCode(x) != historyExitCode(y) {
					return false
				}
			}
			return true
		})

		rowsMemo := ui.NewMemoFunc(func() []histModalRow {
			res := resultMemo.Get()
			rows := make([]histModalRow, len(res.Items))
			for i, item := range res.Items {
				rows[i] = histModalRow{
					Key:   fmt.Sprintf("%s:%d:%d:%d:%v:%s", item.Scope, i, historyExitCode(item), item.Entry.LastUsedAt, item.Positions, item.Entry.Command),
					Index: i,
					Item:  item,
				}
			}
			return rows
		}, func(a, b []histModalRow) bool {
			if len(a) != len(b) {
				return false
			}
			for i := range a {
				if a[i].Key != b[i].Key || a[i].Index != b[i].Index {
					return false
				}
			}
			return true
		})

		syncSelectionScroll := func(idx int) {
			items := ui.Untrack(resultMemo.Get).Items
			if idx < 0 || idx >= len(items) {
				return
			}
			selectedCommand = items[idx].Entry.Command
			st.SelectedIdx = idx
			selSig.Set(idx)
			if listEl != nil && listEl.Valid() {
				vis := ui.Untrack(func() [2]int {
					f, l := listEl.Visible()
					return [2]int{f, l}
				})
				if vis[1] <= vis[0] || idx < vis[0] || idx >= vis[1] {
					listEl.ScrollTo(idx, s.Center)
				}
			}
		}

		ui.Overlay(func() {
			back := ui.Box().Key(keyPrefix+"-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(42), uikit.BackdropMotion,
			)
			back.OnClick(uikit.Action(func() {
				if props.OnClose != nil {
					props.OnClose()
				}
			}))

			modalW := float32(720)
			if sz := c.Size().Peek(); sz.Width > 0 && sz.Width-32 < modalW {
				modalW = max(float32(360), sz.Width-32)
			}

			ui.Column().Key(keyPrefix+"-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(0),
				s.Align(s.Center), s.Justify(s.Center), s.ZIndex(43), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key(keyPrefix+"-panel").Selectable().Style(
					s.Width(modalW),
					s.MaxWidth(s.Percent(100)),
					s.MaxHeight(uikit.OverlayMaxHeightFunc(c, 580, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_hist_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. 紧凑搜索栏（无多余二级大标题/废话副标题）
					ui.Row().Style(
						s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Align(s.Center),
						s.Background(p.Card), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Divider), s.NoShrink(true),
					).Children(func() {
						ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))

						searchWrap := ui.Row().Style(
							s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Gap(6), s.Align(s.Center),
							s.Background(func() s.Color {
								_ = localRev.Get()
								if strings.TrimSpace(st.Query) != "" {
									return p.AccentSoft.Alpha(0.35)
								}
								return p.Input
							}),
							s.BorderWidth(1),
							s.BorderColor(func() s.Color {
								_ = localRev.Get()
								if strings.TrimSpace(st.Query) != "" {
									return p.AccentBorder
								}
								return p.Border
							}),
						)
						searchWrap.Children(func() {
							ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(13, 13), s.TextColor(p.TextMuted), s.NoShrink(true))
							qSig := uikit.BindString(&st.Query, func(_ string) {
								selectedCommand = ""
								st.SelectedIdx = 0
								selSig.Set(0)
								bumpLocal()
								if listEl != nil && listEl.Valid() {
									listEl.ScrollTo(0, s.Start)
								}
							})
							inp := ui.TextInputBase(qSig).
								Placeholder(i18n.T("t_term_hist_search_placeholder")).
								OnTextKey(func(k ui.TextKey) bool {
									switch k.Key {
									case ui.KeyEscape:
										uikit.Action(func() {
											if props.OnClose != nil {
												props.OnClose()
											}
										})()
										return true
									case ui.KeyDown:
										uikit.Action(func() {
											res := ui.Untrack(resultMemo.Get)
											if len(res.Items) > 0 {
												next := (clampHistIndex(st.SelectedIdx, len(res.Items)) + 1) % len(res.Items)
												syncSelectionScroll(next)
											}
										})()
										return true
									case ui.KeyUp:
										uikit.Action(func() {
											res := ui.Untrack(resultMemo.Get)
											if len(res.Items) > 0 {
												next := (clampHistIndex(st.SelectedIdx, len(res.Items)) - 1 + len(res.Items)) % len(res.Items)
												syncSelectionScroll(next)
											}
										})()
										return true
									case ui.KeyEnter:
										if k.Mods & ^ui.Shift != 0 {
											return true
										}
										uikit.Action(func() {
											res := ui.Untrack(resultMemo.Get)
											if len(res.Items) == 0 {
												return
											}
											idx := clampHistIndex(st.SelectedIdx, len(res.Items))
											cmd := res.Items[idx].Entry.Command
											if cmd != selectedCommand {
												return
											}
											execute := (k.Mods & ui.Shift) != 0
											if st.Open && st.LoadSeq == seq && props.OnSelect != nil && cmd != "" {
												props.OnSelect(cmd, execute)
											}
										})()
										return true
									}
									return false
								})
							inp.Key(keyPrefix+"-q").AutoFocus().
								Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text)).
								Label(i18n.T("t_term_hist_title"))
							st.Input = inp
						})

						uikit.RenderIconButton(p, keyPrefix+"-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if props.OnClose != nil {
								props.OnClose()
							}
						})
					})

					// 2. 分层筛选芯片条（随查询、分层、异步全局加载联动）
					type chipRenderKey struct {
						rev     uint64
						query   string
						scope   termkit.HistoryScope
						loading bool
						gCount  int
						winCnt  int
						dirCnt  int
						totCnt  int
						locale  string
					}
					ui.DynamicOn(func() chipRenderKey {
						res := resultMemo.Get()
						return chipRenderKey{
							rev:     localRev.Get(),
							query:   st.Query,
							scope:   st.Scope,
							loading: st.GlobalLoading,
							gCount:  res.GlobalCount,
							winCnt:  res.WindowCount,
							dirCnt:  res.DirCount,
							totCnt:  res.TotalCount,
							locale:  i18n.Active(),
						}
					}, func(_ chipRenderKey) {
						res := ui.Untrack(resultMemo.Get)
						if len(res.Items) == 0 {
							st.SelectedIdx = 0
						} else if st.SelectedIdx >= len(res.Items) || st.SelectedIdx < 0 {
							st.SelectedIdx = clampHistIndex(st.SelectedIdx, len(res.Items))
						}
						if selSig.Peek() != st.SelectedIdx {
							selSig.Set(st.SelectedIdx)
						}

						ui.Row().Unselectable().Style(
							s.Width(s.Fill), s.Padding(7, 14), s.Gap(6), s.Align(s.Center), s.Wrap(true),
							s.Background(p.SurfaceSub), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Divider), s.NoShrink(true),
						).Children(func() {
							scopes := []struct {
								id    termkit.HistoryScope
								label string
							}{
								{termkit.HistoryScopeAll, fmt.Sprintf("%s (%d)", i18n.T("t_term_hist_scope_all"), res.TotalCount)},
								{termkit.HistoryScopeWindow, fmt.Sprintf("%s (%d)", i18n.T("t_term_hist_scope_window"), res.WindowCount)},
								{termkit.HistoryScopeDir, fmt.Sprintf("%s (%d)", i18n.T("t_term_hist_scope_dir"), res.DirCount)},
								{termkit.HistoryScopeGlobal, fmt.Sprintf("%s (%d)", i18n.T("t_term_hist_scope_global"), res.GlobalCount)},
							}
							curScope := st.Scope
							if curScope == "" {
								curScope = termkit.HistoryScopeAll
							}
							for _, sc := range scopes {
								scCopy := sc
								uikit.RenderToggleChip(p, keyPrefix+"-sc-"+string(scCopy.id), scCopy.label, curScope == scCopy.id, func() {
									st.Scope = scCopy.id
									selectedCommand = ""
									st.SelectedIdx = 0
									selSig.Set(0)
									bumpLocal()
									if listEl != nil && listEl.Valid() {
										listEl.ScrollTo(0, s.Start)
									}
									if st.Input != nil && st.Input.Valid() {
										st.Input.Focus()
									}
								})
							}
							ui.Spacer()
							if st.GlobalLoading {
								ui.Text(i18n.T("t_term_hist_loading_global")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
							} else if st.WindowTitle != "" {
								ui.Text(st.WindowTitle).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true), s.MaxWidth(210)).Direction(ui.LeftToRight)
							}
						})
					})

					// 3. 稳定虚拟化结果列表或空态（键盘上下选不销毁重建 List，确保 ScrollTo 同步滚进可见视口）
					ui.Show(func() bool {
						return len(rowsMemo.Get()) == 0
					}, func() {
						ui.Column().Style(s.Width(s.Fill), s.Height(180), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(16, 20)).Children(func() {
							ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(22, 22), s.TextColor(p.TextMuted))
							ui.Text(func() string {
								_ = localRev.Get()
								if strings.TrimSpace(st.Query) != "" {
									return i18n.T("t_term_hist_no_match")
								}
								return i18n.T("t_term_hist_empty")
							}).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
						})
					})

					ui.Show(func() bool {
						return len(rowsMemo.Get()) > 0
					}, func() {
						const rowH float32 = 38
						listEl = ui.List(func() []histModalRow {
							rows := rowsMemo.Get()
							if len(rows) > 0 {
								idx := clampHistIndex(st.SelectedIdx, len(rows))
								for i, r := range rows {
									if r.Item.Entry.Command == selectedCommand {
										idx = i
										break
									}
								}
								if selectedCommand != rows[idx].Item.Entry.Command || idx != st.SelectedIdx {
									syncSelectionScroll(idx)
								}
							}
							return rows
						}, func(r histModalRow) string { return r.Key }, func(r histModalRow, _ ui.ListRow) {
							rCopy := r
							renderCommandHistoryRow(p, keyPrefix, rCopy, selSig, func() {
								syncSelectionScroll(rCopy.Index)
								if st.Open && st.LoadSeq == seq && props.OnSelect != nil {
									props.OnSelect(rCopy.Item.Entry.Command, false)
								}
							}, func() {
								syncSelectionScroll(rCopy.Index)
								if st.Open && st.LoadSeq == seq && props.OnSelect != nil {
									props.OnSelect(rCopy.Item.Entry.Command, true)
								}
							})
						})
						listEl.RowHeight(rowH).Key(keyPrefix+"-list").Style(
							s.Width(s.Fill),
							s.Height(func() float32 {
								n := len(rowsMemo.Get())
								h := float32(n) * rowH
								if h > 380 {
									return 380
								}
								if h < 140 {
									return 140
								}
								return h
							}),
							s.Padding(4, 8),
						)
					})

					// 4. 紧凑底部快捷键提示条 + 选中项快捷复制
					ui.Row().Unselectable().Style(
						s.Width(s.Fill), s.Padding(7, 14), s.Gap(8), s.Align(s.Center),
						s.Background(p.SurfaceSub), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.Divider), s.NoShrink(true),
					).Children(func() {
						ui.Text(i18n.T("t_term_hist_footer_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
						ui.Show(func() bool {
							return len(resultMemo.Get().Items) > 0 && props.OnCopy != nil
						}, func() {
							uikit.RenderPillButton(p, keyPrefix+"-copy-sel", uikit.IconCopy, i18n.T("t_term_hist_btn_copy"), false, func() {
								res := ui.Untrack(resultMemo.Get)
								if len(res.Items) == 0 || props.OnCopy == nil {
									return
								}
								selCmd := res.Items[clampHistIndex(st.SelectedIdx, len(res.Items))].Entry.Command
								props.OnCopy(selCmd)
							})
						})
					})
				})
			})
		})
	})
}

func renderCommandHistoryRow(p uikit.Palette, keyPrefix string, r histModalRow, selSig *ui.Signal[int], onInsert, onRun func()) {
	isSel := func() bool {
		return selSig.Get() == r.Index
	}

	row := ui.Row().Key(fmt.Sprintf("%s-row-%d", keyPrefix, r.Index)).Style(
		s.Width(s.Fill), s.Height(34), s.Margin(2, 0), s.Padding(0, 8), s.Gap(7), s.Radius(7),
		s.Align(s.Center),
		s.Background(func() s.Color {
			if isSel() {
				return p.CardSelected
			}
			return s.Color{}
		}),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if isSel() {
				return p.AccentBorder
			}
			return s.Color{}
		}),
		s.Hover(s.Background(p.CardHover)), s.Cursor(s.CursorPointer), uikit.ControlMotion,
	)
	row.OnClick(uikit.Action(onInsert))
	row.Children(func() {
		// 选中态左侧主题色高亮竖条
		ui.Box().Style(
			uikit.SizeAttr(3, 18), s.Radius(2), s.NoShrink(true),
			s.Background(func() s.Color {
				if isSel() {
					return p.Accent
				}
				return s.Color{}
			}),
		)

		// 层级徽标（本窗口 / 同目录 / 全局）
		switch r.Item.Scope {
		case termkit.HistoryScopeWindow:
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_hist_badge_window"))
		case termkit.HistoryScopeDir:
			uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_term_hist_badge_dir"))
		default:
			uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_term_hist_badge_global"))
		}

		// 命令文本（支持模糊匹配高亮；多行命令以 " ↵ " 单行预览）
		displayCmd := formatHistoryCommandSingleLine(r.Item.Entry.Command)
		renderHighlightedCommand(p, displayCmd, r.Item.Positions)

		// 退出码徽标（仅非零异常退出时以柔和告警色标示）
		if r.Item.Entry.ExitCode != nil && *r.Item.Entry.ExitCode != 0 {
			uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, fmt.Sprintf("exit %d", *r.Item.Entry.ExitCode))
		}

		// 时间戳
		if r.Item.Entry.LastUsedAt > 0 {
			ts := uikit.FormatShortTime(r.Item.Entry.LastUsedAt, time.Local)
			ui.Text(ts).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
		}

		// 文字标签快捷操作按钮（零纯图标、零 hover 隐藏）
		insertBtn := ui.ButtonBase().Key(fmt.Sprintf("%s-ins-%d", keyPrefix, r.Index)).Style(
			s.Height(22), s.Padding(0, 7), s.Radius(5),
			s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
			s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder)),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
		).Label(i18n.T("t_term_hist_btn_insert"))
		insertBtn.Children(func() {
			ui.Text(i18n.T("t_term_hist_btn_insert")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
		insertBtn.OnClick(uikit.Action(onInsert))

		runBtn := ui.ButtonBase().Key(fmt.Sprintf("%s-run-%d", keyPrefix, r.Index)).Style(
			s.Height(22), s.Padding(0, 7), s.Radius(5),
			s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder),
			s.Hover(s.Background(p.Accent.Alpha(0.22)), s.BorderColor(p.Accent)),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
		).Label(i18n.T("t_term_hist_btn_run"))
		runBtn.Children(func() {
			ui.Text(i18n.T("t_term_hist_btn_run")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
		})
		runBtn.OnClick(uikit.Action(onRun))
	})
}

func historyExitCode(item termkit.RankedCommandHistoryItem) int {
	if item.Entry.ExitCode != nil {
		return *item.Entry.ExitCode
	}
	return 0
}

func renderHighlightedCommand(p uikit.Palette, text string, positions []int) {
	if len(positions) == 0 {
		ui.Text(text).Style(
			s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()),
			s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true),
		).Direction(ui.LeftToRight)
		return
	}
	spans := fuzzy.HighlightSpans(text, positions)
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
		for _, sp := range spans {
			col := p.Text
			fw := p.MonoWeight()
			if sp.Matched {
				col = p.Accent
				fw = p.FW(700)
			}
			ui.Text(sp.Text).Style(
				s.FontSize(p.FS(11.5)), s.Font(p.Mono()),
				s.FontWeight(s.Weight(fw)), s.TextColor(col), s.SingleLine(true),
			)
		}
	})
}

func formatHistoryCommandSingleLine(cmd string) string {
	if !strings.ContainsAny(cmd, "\r\n") {
		return cmd
	}
	// 保持 1:1 字符索引映射，确保 fuzzy.HighlightSpans 位置与单行展示完全对齐。
	normalized := strings.ReplaceAll(cmd, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.ReplaceAll(normalized, "\n", "↵")
}

func clampHistIndex(idx, total int) int {
	if total <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= total {
		return total - 1
	}
	return idx
}
