//go:build windows

package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

// runElevatedTerminalApp 以独立受管进程运行经 UAC 提权的管理员终端窗口，
// 零抢占主实例单实例锁与存储数据库锁，完整复用用户字体/主题配置、ConPTY(0x08)、
// 动态环境重建与热重连保活，并在窗口关闭时借 Windows Job Object 干净回收整棵子进程树。
func runElevatedTerminalApp(spec termkit.ElevatedLaunchSpec) error {
	isDev := detectDevMode()
	opts := parseElevatedConfigOverrides(os.Args[1:], isDev)

	cfg := appcfg.DefaultConfig()
	var customSchemes []termkit.ColorScheme
	if layout, err := appcfg.ResolveLayout(opts.layout); err == nil && strings.TrimSpace(layout.ConfigFile) != "" {
		appcfg.SetActiveLayout(layout)
		if res, lerr := appcfg.Load(layout.ConfigFile); lerr == nil {
			cfg = res.Config
		}
		if schemes, serr := termkit.LoadCustomSchemes(filepath.Join(filepath.Dir(layout.ConfigFile), "terminal_themes.json")); serr == nil {
			customSchemes = schemes
		}
	}
	cfg.Normalize()

	mygo.App.SetName("AgentDeck Admin Terminal")
	mygo.App.SetLanguages(i18n.SupportedTags()...)
	mygo.App.SetMenu(nil)

	appearanceMode := cfg.Appearance()
	if opts.themeArg != "" {
		appearanceMode = appcfg.ParseAppearance(opts.themeArg)
	}
	mygo.Theme.SetSource(toThemeSource(appearanceMode))

	prefLangs := mygo.App.PreferredLanguages()
	activeLocale := i18n.ResolveLocale(opts.langArg, cfg.NormalizedLanguage(), prefLangs)
	i18n.SetActive(activeLocale)
	mygo.App.SetLocale(i18n.HostLocaleTarget(opts.langArg, cfg.NormalizedLanguage(), prefLangs))

	cmd, launchSpec, workDir, baseTitle := resolveElevatedLaunch(spec, cfg)
	if len(cmd) == 0 {
		return fmt.Errorf("elevated terminal: unable to resolve shell command")
	}

	lightTh, darkTh := termtheme.Resolve(cfg, customSchemes)
	appIcon := uikit.AppIconPNG()
	if isDev {
		appIcon = uikit.DevAppIconPNG()
	}

	var (
		mu             sync.Mutex
		win            *mygo.Window
		term           *terminal.Terminal
		reconn         *termkit.ReconnectableConn
		termHandle     ui.Element
		dynamicTitle   string
		exited         bool
		exitCode       int
		initialFocused bool
		pendingToasts  []ui.Toast
		lastBtnTheme   mygo.ThemeSource
		cachedTheme    *ui.Theme
		cachedDark     bool
		cleanupOnce    sync.Once
		searchInp      *ui.TextInputElement
	)
	revSig := ui.NewSignal[uint64](0)
	bumpElev := func() { revSig.Set(revSig.Peek() + 1) }
	searchOpenSig := ui.NewSignal(false)
	searchQuerySig := ui.NewSignal("")
	searchStatusSig := ui.NewSignal(terminal.SearchStatus{})
	closeSearch := func() {
		searchOpenSig.Set(false)
		searchStatusSig.Set(terminal.SearchStatus{})
		if term != nil {
			term.EndSearch()
		}
		termHandle.Focus()
	}
	openSearch := func() {
		searchOpenSig.Set(true)
		if searchInp != nil {
			searchInp.Focus()
			searchInp.SetTextSelection(0, math.MaxInt)
		}
		if q := strings.TrimSpace(searchQuerySig.Peek()); q != "" && term != nil {
			term.Search(q)
		}
	}

	pushToast := func(title, desc, kind string) {
		mu.Lock()
		pendingToasts = append(pendingToasts, ui.Toast{
			Title:       title,
			Description: desc,
			Type:        kind,
			Timeout:     3200 * time.Millisecond,
		})
		w := win
		mu.Unlock()
		if w != nil && !w.IsDestroyed() {
			w.Update(bumpElev)
		}
	}
	warnCMDPaths := func(files []string) bool {
		if !termkit.NeedsCMDPathPasteWarning(files, launchSpec) {
			return false
		}
		raw := strings.Join(files, "\r\n")
		mu.Lock()
		pendingToasts = append(pendingToasts, ui.Toast{
			Title: i18n.T("t_terminal_cmd_path_title"), Description: i18n.T("t_terminal_cmd_path_desc"),
			Type: "warning", Action: i18n.T("t_terminal_copy_original_paths"),
			OnAction: func() { mygo.Clipboard.WriteText(raw) },
		})
		w := win
		mu.Unlock()
		if w != nil && !w.IsDestroyed() {
			w.Update(bumpElev)
		}
		return true
	}

	cleanup := func() {
		cleanupOnce.Do(func() {
			mu.Lock()
			t, rc := term, reconn
			mu.Unlock()
			if rc != nil {
				_ = rc.Close()
			}
			if t != nil {
				_ = t.Close()
			}
		})
	}

	restartInPlace := func() {
		mu.Lock()
		rc := reconn
		mu.Unlock()
		if rc == nil {
			return
		}
		if err := rc.Restart(); err != nil {
			pushToast(i18n.T("t_terminal_toast_restart_failed"), err.Error(), "error")
			return
		}
		mu.Lock()
		exited = false
		exitCode = 0
		w := win
		mu.Unlock()
		termHandle.Focus()
		if w != nil && !w.IsDestroyed() {
			w.Update(bumpElev)
		}
	}

	reconn = termkit.NewReconnectableConn(termkit.ReconnectableOptions{
		InitialCols: 120,
		InitialRows: 34,
		Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
			return spawnElevatedConPTY(cmd, workDir, cols, rows)
		},
		FormatExitBanner: func(code int) string {
			key := "t_term_exit_banner_ok"
			ansiColor := "\x1b[32m"
			if code != 0 {
				key = "t_term_exit_banner_err"
				ansiColor = "\x1b[31m"
			}
			msg := i18n.Tf(key, i18n.Args{"code": code})
			return "\r\n" + ansiColor + "[ " + msg + " ]\x1b[0m\r\n"
		},
		OnProcessExit: func(code int) {
			mu.Lock()
			exited = true
			exitCode = code
			w := win
			mu.Unlock()
			if w != nil && !w.IsDestroyed() {
				w.Update(bumpElev)
			}
		},
	})

	clearScreen := func() bool {
		mu.Lock()
		t, rc := term, reconn
		mu.Unlock()
		if t == nil {
			return false
		}
		cleared := t.ClearScreen()
		if rc != nil {
			_ = rc.ClearConsole()
		}
		return cleared
	}

	termOpts := terminal.Options{
		Conn:             reconn,
		NoExitMessage:    true,
		Font:             buildElevatedTerminalFont(cfg),
		Theme:            lightTh,
		DarkTheme:        darkTh,
		Cursor:           resolveElevatedCursorStyle(cfg.Terminal.CursorStyle),
		NoBlink:          cfg.Terminal.CursorNoBlink,
		Scrollback:       termkit.ResolveScrollbackBytes(cfg.Terminal.ScrollbackMB, 1),
		ScrollMultiplier: buildElevatedScrollMultiplier(cfg.Terminal.EffectiveScrollMultiplier()),
		Padding:          resolveElevatedPadding(cfg.Terminal.PaddingPreset),
		PaddingColor:     terminal.PaddingExtend,
		MinimumContrast:  cfg.Terminal.MinimumContrast,
		CopyOnSelect:     resolveElevatedCopyOnSelect(cfg.Terminal.CopyOnSelect),
		RightClick:       resolveElevatedRightClick(cfg.Terminal.RightClickAction),
		NoClipboardWrite: !cfg.Terminal.ClipboardWriteEnabled(),
		ClipboardRead:    resolveElevatedClipboardRead(cfg.Terminal.NormalizedClipboardReadMode()),
		OnSearch: func(st terminal.SearchStatus) {
			mu.Lock()
			w := win
			mu.Unlock()
			if w != nil && !w.IsDestroyed() {
				w.Update(func() { searchStatusSig.Set(st) })
			}
		},
		OnTitle: func(title string) {
			trimmed := strings.TrimSpace(title)
			if trimmed == "" {
				return
			}
			mu.Lock()
			dynamicTitle = trimmed
			w := win
			mu.Unlock()
			if w != nil && !w.IsDestroyed() {
				w.Update(func() {
					w.SetTitle(i18n.Tf("t_term_elevated_win_title", i18n.Args{"title": trimmed}))
					bumpElev()
				})
			}
		},
		OnClear: func(_ terminal.Clear) bool {
			return clearScreen()
		},
		OnPaste: func(d transfer.Data) bool {
			if txt, err := d.Read(transfer.Text); err == nil && len(txt) > 0 {
				return false
			}
			if files, err := d.Files(); err == nil && len(files) > 0 {
				if warnCMDPaths(files) {
					return true
				}
				mu.Lock()
				t := term
				mu.Unlock()
				if t != nil {
					if formatted := termkit.FormatPathsForLaunchSpec(files, launchSpec); formatted != "" {
						t.Paste(formatted)
						return true
					}
				}
			}
			return false
		},
		OnDrop: func(files []string) bool {
			if len(files) == 0 {
				return false
			}
			if warnCMDPaths(files) {
				return true
			}
			mu.Lock()
			t := term
			mu.Unlock()
			if t == nil {
				return false
			}
			if formatted := termkit.FormatPathsForLaunchSpec(files, launchSpec); formatted != "" {
				t.Paste(formatted)
				return true
			}
			return false
		},
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if mods == ui.Cmd && key == ui.KeyF {
				openSearch()
				return true
			}
			if mods == 0 && key == ui.KeyEscape && searchOpenSig.Peek() {
				closeSearch()
				return true
			}
			if reconn.IsExited() {
				if mods == 0 && key == ui.KeyEnter {
					restartInPlace()
					return true
				}
				if mods == ui.Ctrl && key == ui.KeyD {
					mu.Lock()
					w := win
					mu.Unlock()
					if w != nil && !w.IsDestroyed() {
						w.Close()
					}
					return true
				}
			}
			return false
		},
	}

	var err error
	term, err = terminal.New(termOpts)
	if err != nil {
		_ = reconn.Close()
		return fmt.Errorf("elevated terminal: start emulator: %w", err)
	}

	mygo.App.OnWindowAllClosed(func() {
		cleanup()
		mygo.App.Quit()
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		cleanup()
	})

	renderView := func() {
		c := ui.Current()
		c.SetZoom(cfg.EffectiveUIScaleFactor())
		dark := c.Theme().Dark
		switch appearanceMode {
		case appcfg.AppearanceLight:
			dark = false
		case appcfg.AppearanceDark:
			dark = true
		}
		p := uikit.PaletteForOptions(cfg.NormalizedThemePreset(), dark, cfg.EffectiveThemeBrightness())
		p.FontScale, p.FontWeight = cfg.EffectiveFontScale(), cfg.EffectiveFontWeight()
		p.MonoFont, p.MonoFontWeight = uikit.EffectiveMonoFontFamily(cfg.MonoFontFamily), cfg.EffectiveMonoFontWeight()
		loc := i18n.Active()
		if cachedTheme == nil || cachedDark != dark {
			uiFont := uikit.EffectiveUIFontFamilyForLocale(cfg.NormalizedFontStyle(), cfg.CustomFontFamily, loc)
			cachedTheme = uikit.BuildUIThemeWithOptions(p, uiFont, p.FS(12))
			cachedDark = dark
		}
		c.SetTheme(cachedTheme)
		c.SetMenuPresentation(ui.PopoverMenus)

		flushToasts := func() {
			btnSrc := mygo.ThemeLight
			if dark {
				btnSrc = mygo.ThemeDark
			}
			mu.Lock()
			w := win
			toasts := pendingToasts
			pendingToasts = nil
			prevBtnTheme := lastBtnTheme
			if w != nil && prevBtnTheme != btnSrc {
				lastBtnTheme = btnSrc
			}
			mu.Unlock()
			if w != nil && prevBtnTheme != btnSrc {
				w.SetWindowButtonsTheme(btnSrc)
			}
			for _, toast := range toasts {
				c.AddToast(toast)
			}
		}
		flushToasts()
		ui.Watch(revSig.Get, func(_, _ uint64) { flushToasts() })
		ui.Watch(searchQuerySig.Get, func(q, prev string) {
			if q == prev || term == nil || !searchOpenSig.Peek() {
				return
			}
			trimmed := strings.TrimSpace(q)
			if trimmed == "" {
				term.EndSearch()
				searchStatusSig.Set(terminal.SearchStatus{})
			} else {
				term.Search(trimmed)
			}
		})
		ui.Shortcut(ui.Cmd, ui.KeyF, openSearch)
		ui.Shortcut(0, ui.KeyEscape, func() {
			if searchOpenSig.Peek() {
				closeSearch()
			}
		})

		activeTermBG := termtheme.Active(lightTh, darkTh, dark).Background
		dir := ui.LeftToRight
		if i18n.IsRTL(loc) {
			dir = ui.RightToLeft
		}

		c.Root().Lang(loc).Direction(dir).Style(style.Background(activeTermBG), style.TextColor(p.Text), style.FontWeight(style.Weight(p.FW(400))))

		bar := c.TitleBar().Peek()
		barH := max(float32(44), max(bar.Height, bar.Bottom))
		rightPad := max(float32(12), bar.Right+10)
		leftPad := max(float32(12), bar.Left+10)
		uacAccent := style.Hex("#EA580C")
		uacBg := p.TopBar.Mix(uacAccent, 0.12)
		if dark {
			uacBg = p.TopBar.Mix(uacAccent, 0.18)
		}

		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			// 顶部 2px 橙红管理员警示条纹
			ui.Box().Style(style.Width(style.Fill), style.Height(2), style.Background(uacAccent), style.NoShrink(true))
			// UAC 管理员警示顶栏（含 Admin 徽章 + 标题 + 原地重连 / 查找 / 复制全部 / 清屏 文字按钮）
			ui.DynamicOn(revSig.Get, func(_ uint64) {
				mu.Lock()
				curTitle := firstNonEmptyElevated(dynamicTitle, baseTitle)
				isExited, code := exited, exitCode
				mu.Unlock()
				ui.Row().Unselectable().Style(style.Height(barH), style.NoShrink(true), style.Padding(0, rightPad, 0, leftPad), style.Gap(8), style.Align(style.Center), style.Background(uacBg), style.BorderColor(uacAccent.Alpha(0.45)), style.Overflow(style.Clip), style.BorderWidth(0, 0, 1, 0)).DragWindow().Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), style.TextColor(uacAccent), style.NoShrink(true))
					uikit.RenderBadge(p, uacAccent, style.Hex("#FFFFFF"), i18n.T("t_term_badge_admin"))
					ui.Text(curTitle).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
					if workDir != "" {
						ui.Text(workDir).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true), style.Shrink(1))
					}
					if isExited {
						if code == 0 {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_term_badge_exit_ok"))
						} else {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": code}))
						}
					}
					ui.Spacer()
					uikit.RenderPillButton(p, "elev-find", uikit.IconSearch, i18n.T("t_codews_btn_find_in_file"), searchOpenSig.Peek(), func() {
						if searchOpenSig.Peek() {
							closeSearch()
						} else {
							openSearch()
						}
					})
					uikit.RenderPillButton(p, "elev-restart", uikit.IconRefresh, i18n.T("t_term_btn_restart_keep"), isExited, func() {
						restartInPlace()
					})
					uikit.RenderPillButton(p, "elev-copy-all", uikit.IconCopy, i18n.T("t_terminal_copy_all_short"), false, func() {
						txt := strings.TrimRight(term.Text(), "\r\n")
						if strings.TrimSpace(txt) == "" {
							pushToast(i18n.T("t_terminal_copy_all_short"), i18n.T("t_terminal_copy_all_empty"), "info")
						} else {
							mygo.Clipboard.WriteText(txt)
							lines := strings.Count(txt, "\n") + 1
							pushToast(i18n.T("t_terminal_copy_all_short"), i18n.Tf("t_terminal_copy_all_toast", i18n.Args{"lines": lines}), "success")
						}
					})
					uikit.RenderPillButton(p, "elev-clear", uikit.IconEraser, i18n.T("t_terminal_kb_act_clear_screen"), false, func() {
						_ = clearScreen()
						termHandle.Focus()
					})
				})
			})

			ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
				tv := terminal.View(term).Key("elevated-terminal-view").Style(style.Width(style.Fill), style.Height(style.Fill)).Ref(&termHandle)
				termtheme.BoostNativeDragAutoscroll(tv)
				if !initialFocused {
					initialFocused = true
					termHandle.Focus()
				}
				ui.Show(searchOpenSig.Get, func() {
					uikit.RenderFloatingFindOverlay(p, uikit.FloatingFindBarProps{
						Key:         "elev-term",
						Query:       searchQuerySig,
						InputRef:    &searchInp,
						Placeholder: i18n.T("t_term_parity_search_placeholder"),
						AriaLabel:   i18n.T("t_codews_btn_find_in_file"),
						StatusText: func() string {
							q := strings.TrimSpace(searchQuerySig.Get())
							if q == "" {
								return ""
							}
							st := searchStatusSig.Get()
							if !st.Searching && st.Total == 0 {
								return i18n.T("t_codews_find_no_match")
							}
							if st.Total > 0 {
								if st.Selected > 0 {
									return fmt.Sprintf("%d / %d", st.Selected, st.Total)
								}
								return fmt.Sprintf("%d", st.Total)
							}
							return ""
						},
						StatusIsEmpty: func() bool {
							st := searchStatusSig.Get()
							return strings.TrimSpace(searchQuerySig.Get()) != "" && !st.Searching && st.Total == 0
						},
						PrevLabel: i18n.T("t_codews_find_prev"),
						NextLabel: i18n.T("t_codews_find_next"),
						CloseTip:  i18n.T("t_common_close_esc"),
						OnPrev: func() {
							if term != nil {
								term.SearchPrevious()
							}
						},
						OnNext: func() {
							if term != nil {
								term.SearchNext()
							}
						},
						OnClose: closeSearch,
					})
				})
			})
		})

		ui.ToastViewportBase(func(vp ui.Element) {
			vp.Style(style.Position(style.Absolute), style.Bottom(20), style.InsetEnd(16), style.Align(style.End), style.Gap(8))
		}, func(tb ui.ToastParts) {
			t := tb.Toast
			col := p.Accent
			ico := uikit.IconSparkle
			if t.Type == "success" {
				col, ico = p.Success, uikit.IconCheck
			} else if t.Type == "error" || t.Type == "warning" {
				col, ico = p.Danger, uikit.IconAlert
			}
			uikit.StyleFloatingPanel(tb.Root.Style(style.MaxWidth(360), style.Padding(8, 12)), p, max(p.CardRadius, 8), false)
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(ico).Style(uikit.SizeAttr(14, 14), style.TextColor(col), style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
					ui.Text(t.Title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
					if t.Description != "" {
						ui.Text(t.Description).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.MaxLines(2))
					}
				})
			})
		})
	}

	mygo.App.WhenReady(func() {
		_ = mygo.App.Dock.SetIcon(appIcon)
		bgExpr := fmt.Sprintf("light-dark(#%02x%02x%02x, #%02x%02x%02x)",
			lightTh.Background.R, lightTh.Background.G, lightTh.Background.B,
			darkTh.Background.R, darkTh.Background.G, darkTh.Background.B)
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:           i18n.Tf("t_term_elevated_win_title", i18n.Args{"title": baseTitle}),
			Width:           1040,
			Height:          680,
			MinWidth:        640,
			MinHeight:       400,
			TitleBarStyle:   mygo.TitleBarHiddenInset,
			TitleBarHeight:  44,
			BackgroundColor: bgExpr,
			Vibrancy:        toWindowVibrancy(cfg.Terminal.NormalizedWindowVibrancy()),
			Content:         ui.View(renderView),
		})
		if op := cfg.Terminal.EffectiveBackgroundOpacity(); op < 100 {
			w.SetOpacity(float64(op) / 100.0)
		}
		_ = w.SetIcon(appIcon)
		_ = uikit.SetWindowCornerPreference(w.NativeHandle(), uikit.WindowCornerRound)
		w.OnClose(func(*mygo.CloseEvent) { cleanup() })
		w.OnClosed(cleanup)
		mu.Lock()
		win = w
		mu.Unlock()
	})

	defer cleanup()
	return mygo.App.Run()
}

type elevatedConfigOverrides struct {
	layout   appcfg.LayoutOptions
	themeArg string
	langArg  string
}

func parseElevatedConfigOverrides(args []string, isDev bool) elevatedConfigOverrides {
	out := elevatedConfigOverrides{
		layout: appcfg.LayoutOptions{
			DevMode:     isDev,
			UseRealData: strings.TrimSpace(os.Getenv("AGENT_DECK_USE_REAL_DATA")) == "1",
		},
		themeArg: strings.TrimSpace(os.Getenv("AGENT_DECK_THEME")),
		langArg:  strings.TrimSpace(os.Getenv("AGENT_DECK_LANG")),
	}
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		low := strings.ToLower(tok)
		switch {
		case low == "--portable" || low == "-portable":
			out.layout.ForcePortable = true
		case low == "--real-data" || low == "-real-data":
			out.layout.UseRealData = true
		case (low == "--data-dir" || low == "-data-dir") && i+1 < len(args):
			out.layout.DataDir = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(low, "--data-dir="):
			out.layout.DataDir = strings.TrimSpace(tok[len("--data-dir="):])
		case (low == "--config" || low == "-config") && i+1 < len(args):
			out.layout.ConfigPath = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(low, "--config="):
			out.layout.ConfigPath = strings.TrimSpace(tok[len("--config="):])
		case (low == "--theme" || low == "-theme") && i+1 < len(args):
			out.themeArg = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(low, "--theme="):
			out.themeArg = strings.TrimSpace(tok[len("--theme="):])
		case (low == "--lang" || low == "-lang") && i+1 < len(args):
			out.langArg = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(low, "--lang="):
			out.langArg = strings.TrimSpace(tok[len("--lang="):])
		}
	}
	return out
}

func resolveElevatedLaunch(spec termkit.ElevatedLaunchSpec, cfg appcfg.Config) (cmd []string, ls termkit.LaunchSpec, workDir, title string) {
	if prog := strings.TrimSpace(spec.Program); prog != "" {
		cmd = append([]string{prog}, spec.Args...)
		workDir = sanitizeElevatedWorkDir(spec.WorkDir)
		title = firstNonEmptyElevated(spec.Title, filepath.Base(prog), i18n.T("t_terminal_default_title"))
		ls = termkit.LaunchSpec{Command: cmd, Dir: workDir, DisplayDir: workDir, ProfileName: title}
		return cmd, ls, workDir, title
	}

	profiles, _ := termkit.DiscoverProfilesWithOptions(nil, termkit.ProfileDiscoveryOptions{
		IncludeWTFragments: cfg.Terminal.WTFragmentsEnabled(),
		IncludeVS:          true,
		IncludeOpenSSH:     cfg.Terminal.OpenSSHProfilesEnabled(),
	})

	var prof termkit.Profile
	matchProfile := func(target string) (termkit.Profile, bool) {
		target = strings.TrimSpace(target)
		if target == "" {
			return termkit.Profile{}, false
		}
		for _, p := range profiles {
			if strings.EqualFold(p.ID, target) || strings.EqualFold(p.Name, target) || (p.WTGuid != "" && strings.EqualFold(p.WTGuid, target)) {
				return p, true
			}
		}
		return termkit.Profile{}, false
	}

	if p, ok := matchProfile(spec.ProfileID); ok {
		prof = p
	} else if p, ok := matchProfile(cfg.Terminal.DefaultProfileID); ok {
		prof = p
	} else {
		for _, p := range profiles {
			if p.IsDefault {
				prof = p
				break
			}
		}
		if prof.Program == "" && len(profiles) > 0 {
			prof = profiles[0]
		}
	}
	if prof.Program == "" {
		prog := "powershell.exe"
		if p, err := exec.LookPath("pwsh.exe"); err == nil && p != "" {
			prog = p
		} else if p, err := exec.LookPath("powershell.exe"); err == nil && p != "" {
			prog = p
		}
		prof = termkit.Profile{ID: "builtin:elevated", Name: filepath.Base(prog), Kind: "windows", Program: prog, Args: []string{"-NoLogo"}}
	}

	ls = termkit.BuildLaunchSpec(prof, spec.WorkDir, "", envscan.Environment{Kind: envscan.KindWindows})
	cmd = append([]string(nil), ls.Command...)
	if len(spec.Args) > 0 {
		cmd = append(cmd, spec.Args...)
	}
	workDir = sanitizeElevatedWorkDir(firstNonEmptyElevated(ls.Dir, spec.WorkDir))
	title = firstNonEmptyElevated(spec.Title, ls.ProfileName, prof.Name, i18n.T("t_terminal_default_title"))
	return cmd, ls, workDir, title
}

func sanitizeElevatedWorkDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		clean := filepath.Clean(dir)
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			return clean
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return home
	}
	return ""
}

// elevatedPTYConn 封装单次 ConPTY + Job Object 子进程树生命周期，确保关闭/重启时零孤儿进程残留。
type elevatedPTYConn struct {
	mu           sync.Mutex
	closeOnce    sync.Once
	pty          *termkit.ConPTY
	job          windows.Handle
	process      windows.Handle
	outFilter    termkit.ConPTYOutputFilter
	readOverflow []byte
	closed       bool
	exitCode     atomic.Int32
	done         chan struct{}
}

func spawnElevatedConPTY(cmd []string, workDir string, cols, rows int) (io.ReadWriteCloser, func() int, error) {
	if len(cmd) == 0 || strings.TrimSpace(cmd[0]) == "" {
		return nil, nil, fmt.Errorf("elevated conpty: empty command")
	}
	program := cmd[0]
	if resolved, err := exec.LookPath(program); err == nil && resolved != "" {
		program = resolved
	}
	pty, err := termkit.OpenConPTY(max(1, cols), max(1, rows))
	if err != nil {
		return nil, nil, err
	}
	env := termkit.RegenerateWindowsEnvironment()
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	_, hProc, err := pty.Spawn(program, cmd, workDir, env)
	if err != nil {
		_ = pty.Close()
		return nil, nil, err
	}
	job := assignElevatedProcessJob(hProc)
	c := &elevatedPTYConn{
		pty:     pty,
		job:     job,
		process: hProc,
		done:    make(chan struct{}),
	}
	c.exitCode.Store(-1)
	go func() {
		_, _ = windows.WaitForSingleObject(hProc, windows.INFINITE)
		var code uint32
		if windows.GetExitCodeProcess(hProc, &code) == nil {
			c.exitCode.Store(int32(code))
		}
		c.mu.Lock()
		_ = windows.CloseHandle(hProc)
		c.process = 0
		c.mu.Unlock()
		close(c.done)
		time.Sleep(80 * time.Millisecond)
		_ = c.Close()
	}()
	return c, func() int { return int(c.exitCode.Load()) }, nil
}

func assignElevatedProcessJob(hProc windows.Handle) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || job == 0 {
		return 0
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	if err := windows.AssignProcessToJobObject(job, hProc); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}

func (c *elevatedPTYConn) Read(b []byte) (int, error) {
	if len(c.readOverflow) > 0 {
		n := copy(b, c.readOverflow)
		c.readOverflow = c.readOverflow[n:]
		return n, nil
	}
	for {
		n, err := c.pty.Read(b)
		if n > 0 {
			filtered := c.outFilter.Filter(b[:n])
			if len(filtered) == 0 {
				if err != nil {
					return 0, err
				}
				continue
			}
			copied := copy(b, filtered)
			if copied < len(filtered) {
				c.readOverflow = append(c.readOverflow[:0], filtered[copied:]...)
			}
			return copied, err
		}
		return 0, err
	}
}

func (c *elevatedPTYConn) Write(b []byte) (int, error) {
	return c.pty.Write(b)
}

func (c *elevatedPTYConn) Resize(cols, rows int) error {
	c.mu.Lock()
	pty, closed := c.pty, c.closed
	c.mu.Unlock()
	if closed || pty == nil {
		return nil
	}
	return pty.Resize(cols, rows)
}

func (c *elevatedPTYConn) ClearConsole() error {
	c.mu.Lock()
	pty, closed := c.pty, c.closed
	c.mu.Unlock()
	if closed || pty == nil {
		return nil
	}
	return pty.ClearConsole()
}

func (c *elevatedPTYConn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		pty := c.pty
		job := c.job
		c.job = 0
		hProc := c.process
		c.mu.Unlock()

		if pty != nil {
			_ = pty.Close()
		}
		if job != 0 {
			_ = windows.TerminateJobObject(job, 1)
			_ = windows.CloseHandle(job)
			return
		}
		if hProc != 0 {
			go func() {
				select {
				case <-c.done:
					return
				case <-time.After(1500 * time.Millisecond):
				}
				c.mu.Lock()
				defer c.mu.Unlock()
				if c.process != 0 {
					_ = windows.TerminateProcess(c.process, 1)
				}
			}()
		}
	})
	return nil
}

func buildElevatedTerminalFont(cfg appcfg.Config) terminal.Font {
	primary := firstNonEmptyElevated(cfg.Terminal.FontFamily, "Maple Mono NF CN")
	fallback := firstNonEmptyElevated(cfg.Terminal.FallbackFonts, "Cascadia Code, Consolas, Microsoft YaHei UI, monospace")
	sz := cfg.Terminal.FontSize
	if sz < 10 || sz > 24 {
		sz = appcfg.DefaultTerminalFontSize
	}
	weight := cfg.Terminal.FontWeight
	if weight < 100 || weight > 900 {
		weight = 400
	}
	lh := cfg.Terminal.LineHeight
	if lh < 0.95 || lh > 1.80 {
		lh = 1.15
	}
	cw := cfg.Terminal.CellWidth
	if cw < 0.90 || cw > 1.30 {
		cw = 1.00
	}
	var features []string
	if cfg.Terminal.DisableLigatures {
		features = append(features, "-calt", "-liga")
	}
	if extra := strings.TrimSpace(cfg.Terminal.FontFeatures); extra != "" {
		for _, tok := range strings.FieldsFunc(extra, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
			if t := strings.TrimSpace(tok); t != "" {
				features = append(features, t)
			}
		}
	}
	return terminal.Font{
		Family:     termkit.ComposeFontStack(primary, fallback),
		Size:       sz,
		Weight:     weight,
		LineHeight: lh,
		CellWidth:  cw,
		Features:   features,
	}
}

func resolveElevatedCursorStyle(raw string) terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "block":
		return terminal.CursorBlock
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBar
	}
}

func resolveElevatedPadding(raw string) terminal.Padding {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "compact":
		return terminal.Padding{X: 6, Y: 4}
	case "spacious":
		return terminal.Padding{X: 16, Y: 12}
	default:
		return terminal.Padding{X: 10, Y: 8}
	}
}

func resolveElevatedCopyOnSelect(on bool) terminal.CopyOnSelect {
	if on {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func resolveElevatedRightClick(raw string) terminal.RightClickAction {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "copy_or_paste":
		return terminal.RightClickCopyOrPaste
	case "paste":
		return terminal.RightClickPaste
	default:
		return terminal.RightClickContextMenu
	}
}

func resolveElevatedClipboardRead(raw string) terminal.ClipboardAccess {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow":
		return terminal.ClipboardAllow
	case "deny":
		return terminal.ClipboardDeny
	default:
		return terminal.ClipboardAsk
	}
}

func buildElevatedScrollMultiplier(m float32) terminal.ScrollMultiplier {
	if m <= 0 {
		m = 1.0
	}
	return terminal.ScrollMultiplier{Precision: m, Discrete: 3 * m}
}

func firstNonEmptyElevated(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
