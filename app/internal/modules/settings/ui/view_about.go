package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/buildinfo"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// renderSettingsSectionAbout 渲染「偏好设置 -> 关于」：版本与构建信息、明文展示且可点击/可复制的开源仓库地址及全量依赖清单
func (m *Controller) renderSettingsSectionAbout(c *ui.Context, p uikit.Palette, secRad float32, secBg ui.Color, inDrawer bool) {
	m.ensureAboutSnapshotLoaded()
	s := m.about.Snapshot

	// 1. 品牌与版本 Hero 卡片
	ui.Column(c).Gap(10).Padding(14, 15).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(12).Wrap().Children(func() {
			ui.Box(c).Size(46, 46).Radius(12).Background(p.AccentSoft).Border(1, p.AccentBorder).Center().Shrink(0).Children(func() {
				ui.Image(c, uikit.IconBrand).Size(38, 38)
			})
			ui.Column(c).Grow(1).MinWidth(200).Gap(3).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Text(c, "AgentDeck").FontSize(p.FS(17)).FontWeight(p.FW(800)).TextColor(p.Text).SingleLine()

					verBtn := ui.ButtonBase(c.Key("about-ver-pill")).Height(22).Padding(0, 8).Radius(99).
						Background(p.AccentSoft).Border(1, p.AccentBorder).
						AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).
						Label(s.DisplayVersion).Shrink(0).Direction(ui.LeftToRight)
					verBtn.Children(func() {
						ui.Text(c, s.DisplayVersion).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).
							FontFeatures("tnum").TextColor(p.Accent).SingleLine()
					})
					if verBtn.Clicked() {
						m.copyAboutSummary()
					}

					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, aboutModeLabel(s))
					uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, s.DataMode.Label())
				})
				ui.Text(c, i18n.T("t_about_tagline")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				if repoURL := normalizeGitHubRepoURL(m.cfg().Updater.GitHubRepo); repoURL != "" {
					m.renderAboutURLBar(c, p, "about-self-repo", "GitHub", repoURL)
				}
			})
		})
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			chkLbl := i18n.T("t_about_btn_check_update")
			if m.updateChecking {
				chkLbl = i18n.T("t_settings_updater_checking")
			}
			if uikit.RenderPrimaryAction(c, p, "about-check-upd", uikit.IconRefresh, chkLbl) {
				m.checkForUpdatesAsync(false)
			}
			if uikit.RenderPillButton(c, p, "about-copy-diag", uikit.IconCopy, i18n.T("t_about_btn_copy_diag"), false) {
				m.copyAboutDiagnostics()
			}
			if uikit.RenderPillButton(c, p, "about-refresh", uikit.IconMonitor, i18n.T("t_about_btn_refresh_diag"), false) {
				m.refreshAboutSnapshot()
			}
			if uikit.RenderPillButton(c, p, "about-open-app", uikit.IconFolder, i18n.T("t_about_btn_open_app_dir"), false) {
				m.openAppExecutableFolder()
			}
			if uikit.RenderPillButton(c, p, "about-open-data", uikit.IconDisk, i18n.T("t_about_btn_open_data_dir"), false) {
				m.openAppDataFolder()
			}
			if uikit.RenderPillButton(c, p, "about-open-logs", uikit.IconFile, i18n.T("t_about_btn_open_logs_dir"), false) {
				m.openAppLogsFolder()
			}
			if uikit.RenderPillButton(c, p, "about-view-logs", uikit.IconAlert, i18n.T("t_about_btn_view_logs"), false) {
				m.JumpSection("logs")
			}
			if uikit.RenderPillButton(c, p, "about-export-diag", uikit.IconDownload, i18n.T("t_about_btn_export_diag"), false) && !m.logs.ExportBusy {
				m.exportDiagnosticBundleAsync()
			}
		})
	})

	// 2. 构建与编译工具链卡片
	ui.Column(c).Gap(7).Padding(12, 14).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		renderAboutSectionHeader(c, p, i18n.T("t_about_build_card_title"), i18n.T("t_about_build_card_hint"), inDrawer)
		m.renderAboutKVRow(c, p, i18n.T("t_about_field_version"), fmt.Sprintf("%s · PE %s", updater.DisplayVersion(), updater.PEVersion()), true)
		goText := fmt.Sprintf("%s · %s/%s", s.Runtime.GoVersion, s.Runtime.GOOS, s.Runtime.GOARCH)
		if s.Runtime.GOAMD64 != "" {
			goText += " (" + s.Runtime.GOAMD64 + ")"
		}
		m.renderAboutKVRow(c, p, i18n.T("t_about_field_go_version"), goText, true)
		cgoText := i18n.T("t_about_cgo_off")
		if s.Runtime.CGOEnabled == "1" || s.Runtime.CCompiler != "" {
			cgoText = i18n.T("t_about_cgo_on")
		}
		if s.Runtime.CCompiler != "" {
			cgoText += " · " + s.Runtime.CCompiler
		}
		m.renderAboutKVRow(c, p, i18n.T("t_about_field_cgo"), cgoText, false)
		if s.BuildTime != "" {
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_build_time"), s.BuildTime, true)
		}
		if s.BuildCommit != "" {
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_commit"), s.BuildCommit, true)
		}
		if s.Runtime.ExePath != "" {
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_exe_path"), s.Runtime.ExePath, true)
		}
		if s.Runtime.ExeSHA256 != "" {
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_binary_sha256"), s.Runtime.ExeSHA256, true)
		} else if m.about.ExeHashLoading {
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_binary_sha256"), i18n.T("t_about_sha256_computing"), false)
		}
		if s.DataRoot != "" {
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_data_root"), s.DataRoot, true)
		}
		if len(s.Runtime.BuildTags) > 0 {
			ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
				ui.Text(c, i18n.T("t_about_field_build_tags")).FontSize(p.FS(11)).TextColor(p.TextSecondary).Shrink(0)
				ui.Row(c).Gap(4).Wrap().Direction(ui.LeftToRight).Children(func() {
					for _, tag := range s.Runtime.BuildTags {
						bg, fg := p.SurfaceSub, p.TextSecondary
						if tag == "mygo_noinspector" || tag == "mygo_nowebview" {
							bg, fg = p.AccentSoft, p.Accent
						}
						uikit.RenderTinyTag(c, p, bg, fg, tag)
					}
				})
			})
		}
	})

	// 3. 运行环境与宿主诊断卡片（全部 16 语国际化，实时展示可用物理内存与存储状态）
	ui.Column(c).Gap(8).Padding(12, 14).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		runtimeHint := ""
		if !s.CollectedAt.IsZero() {
			runtimeHint = i18n.Tf("t_about_runtime_card_hint", i18n.Args{"time": m.formatDateTimeWithTZ(s.CollectedAt)})
		}
		renderAboutSectionHeader(c, p, i18n.T("t_about_runtime_card_title"), runtimeHint, inDrawer)
		ui.Row(c).Gap(8).Wrap().Children(func() {
			uikit.RenderMetricTile(c, p,
				i18n.T("t_about_metric_heap_alloc"),
				buildinfo.FormatHumanBytes(int64(s.Runtime.HeapAllocBytes)),
				i18n.Tf("t_about_metric_sys_mem_fmt", i18n.Args{"size": buildinfo.FormatHumanBytes(int64(s.Runtime.SysMemBytes))}),
				p.Accent,
			)
			uikit.RenderMetricTile(c, p,
				i18n.T("t_about_metric_goroutines"),
				fmt.Sprintf("%d", s.Runtime.NumGoroutine),
				i18n.Tf("t_about_cores_suffix", i18n.Args{"cores": s.Host.CPUCores}),
				p.Cyan,
			)
			uikit.RenderMetricTile(c, p,
				i18n.T("t_about_metric_agents"),
				fmt.Sprintf("%d", s.AgentCount),
				i18n.Tf("t_about_metric_envs_sessions_fmt", i18n.Args{"envs": s.EnvCount, "sessions": s.SessionCount}),
				p.Success,
			)
			uikit.RenderMetricTile(c, p,
				i18n.T("t_about_metric_storage"),
				buildinfo.FormatHumanBytes(s.Storage.TotalDiskBytes),
				i18n.Tf("t_about_metric_storage_sub_fmt", i18n.Args{"docs": s.Storage.IndexedDocs, "backups": s.Storage.BackupCount}),
				p.Text,
			)
		})
		if s.Host.OSName != "" {
			osVal := s.Host.OSName
			if s.Host.OSBuild != "" {
				osVal += " (" + s.Host.OSBuild + ")"
			}
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_os"), osVal, false)
		}
		if s.Host.TotalMemoryBytes > 0 {
			memVal := i18n.Tf("t_about_mem_avail", i18n.Args{
				"avail": buildinfo.FormatHumanBytes(int64(s.Host.AvailMemoryBytes)),
				"total": buildinfo.FormatHumanBytes(int64(s.Host.TotalMemoryBytes)),
			})
			m.renderAboutKVRow(c, p, i18n.T("t_about_field_memory"), memVal, false)
		}
	})

	// 4. 核心技术栈与底层引擎卡片（明文展示 GitHub/开源地址，支持点击直达与一键复制）
	if len(s.CoreStack) > 0 {
		ui.Column(c).Gap(8).Padding(12, 14).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
			renderAboutSectionHeader(c, p, i18n.T("t_about_stack_card_title"), i18n.T("t_about_stack_card_hint"), inDrawer)
			renderCoreCard := func(it buildinfo.CoreStackItem) {
				card := ui.Column(c.Key("about-st-"+it.ID)).Padding(9, 11).Gap(5).Radius(8).
					Background(p.SurfaceSub).Border(1, p.Border)
				if inDrawer {
					card.FillWidth()
				} else {
					card.MinWidth(360).Grow(1)
				}
				card.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						m.renderAboutTitleLink(c, p, "about-st-title-"+it.ID, it.Name, it.URL, 12, false)
						if it.Version != "" {
							uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, it.Version)
						}
					})
					if it.RoleKey != "" {
						ui.Text(c, i18n.T(it.RoleKey)).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
					}
					ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
						if it.License != "" {
							uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, it.License)
						}
						if it.Detail != "" {
							ui.Text(c, it.Detail).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.TextMuted).Grow(1).SingleLine().Direction(ui.LeftToRight)
						}
					})
					if strings.TrimSpace(it.URL) != "" {
						m.renderAboutURLBar(c, p, "about-st-url-"+it.ID, it.Name, it.URL)
					}
				})
			}
			if inDrawer {
				ui.Column(c).FillWidth().Gap(7).Children(func() {
					for _, item := range s.CoreStack {
						renderCoreCard(item)
					}
				})
			} else {
				ui.Row(c).Gap(7).Wrap().AlignItems(ui.Stretch).Children(func() {
					for _, item := range s.CoreStack {
						renderCoreCard(item)
					}
				})
			}
		})
	}

	// 5. 原生动态库与内嵌开源字体（抽屉模式强制单列确保完整展示 GitHub 仓库地址）
	if len(s.NativeLibs) > 0 || len(s.EmbeddedFonts) > 0 {
		ui.Column(c).Gap(8).Padding(12, 14).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
			renderAboutSectionHeader(c, p, i18n.T("t_about_native_card_title"), i18n.T("t_about_native_card_hint"), inDrawer)
			if len(s.NativeLibs) > 0 {
				renderLibCard := func(lb buildinfo.NativeLibInfo) {
					card := ui.Column(c.Key("about-lib-"+lb.ID)).Padding(8, 10).Gap(4).Radius(8).
						Background(p.SurfaceSub).Border(1, p.Border)
					if inDrawer {
						card.FillWidth()
					} else {
						card.MinWidth(360).Grow(1)
					}
					card.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							m.renderAboutTitleLink(c, p, "about-lib-title-"+lb.ID, lb.DisplayName, lb.URL, 11.5, false)
							stBg, stFg, stKey := p.WarningSoft, p.Warning, "t_about_native_missing"
							if lb.RuntimeActive {
								stBg, stFg, stKey = p.SuccessSoft, p.Success, "t_about_native_active"
							} else if lb.Present {
								stBg, stFg, stKey = p.CyanSoft, p.Cyan, "t_about_native_present"
							}
							uikit.RenderTinyTag(c, p, stBg, stFg, i18n.T(stKey))
						})
						if lb.RoleKey != "" {
							ui.Text(c, i18n.T(lb.RoleKey)).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
						}
						meta := lb.Name
						if lb.SizeBytes > 0 {
							meta += " · " + buildinfo.FormatHumanBytes(lb.SizeBytes)
						}
						if lb.License != "" {
							meta += " · " + lb.License
						}
						ui.Text(c, meta).FontSize(p.FS(10)).Font(p.Mono()).TextColor(p.TextMuted).SingleLine().Direction(ui.LeftToRight)
						if strings.TrimSpace(lb.URL) != "" {
							m.renderAboutURLBar(c, p, "about-lib-url-"+lb.ID, lb.DisplayName, lb.URL)
						}
					})
				}
				if inDrawer {
					ui.Column(c).FillWidth().Gap(7).Children(func() {
						for _, lib := range s.NativeLibs {
							renderLibCard(lib)
						}
					})
				} else {
					ui.Row(c).Gap(7).Wrap().AlignItems(ui.Stretch).Children(func() {
						for _, lib := range s.NativeLibs {
							renderLibCard(lib)
						}
					})
				}
			}
			if len(s.EmbeddedFonts) > 0 {
				renderFontCard := func(ft buildinfo.EmbeddedFontInfo) {
					card := ui.Column(c.Key("about-font-"+ft.FileName)).Padding(8, 10).Gap(4).Radius(8).
						Background(p.SurfaceSub).Border(1, p.Border)
					if inDrawer {
						card.FillWidth()
					} else {
						card.MinWidth(360).Grow(1)
					}
					card.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							m.renderAboutTitleLink(c, p, "about-font-title-"+ft.FileName, ft.Name, ft.URL, 11.5, false)
							if ft.License != "" {
								uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, ft.License)
							}
						})
						if ft.CoverageKey != "" {
							ui.Text(c, i18n.T(ft.CoverageKey)).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
						}
						ui.Text(c, fmt.Sprintf("%s · %s", ft.FileName, buildinfo.FormatHumanBytes(ft.SizeBytes))).
							FontSize(p.FS(10)).Font(p.Mono()).TextColor(p.TextMuted).SingleLine().Direction(ui.LeftToRight)
						if strings.TrimSpace(ft.URL) != "" {
							m.renderAboutURLBar(c, p, "about-font-url-"+ft.FileName, ft.Name, ft.URL)
						}
					})
				}
				if inDrawer {
					ui.Column(c).FillWidth().Gap(7).Children(func() {
						for _, f := range s.EmbeddedFonts {
							renderFontCard(f)
						}
					})
				} else {
					ui.Row(c).Gap(7).Wrap().AlignItems(ui.Stretch).Children(func() {
						for _, f := range s.EmbeddedFonts {
							renderFontCard(f)
						}
					})
				}
			}
		})
	}

	// 6. 虚拟化可搜索 Go 开源依赖清单（明文展示 GitHub/开源地址，支持点击直达与一键复制）
	coreCount := 0
	for _, d := range s.Dependencies {
		if d.Highlight {
			coreCount++
		}
	}
	filteredDeps := m.filteredAboutDeps()
	ui.Column(c).Gap(8).Padding(12, 14).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		renderAboutSectionHeader(c, p, i18n.T("t_about_deps_card_title"), i18n.Tf("t_about_deps_card_hint", i18n.Args{
			"direct":   s.DirectCount,
			"indirect": s.IndirectCount,
			"total":    len(s.Dependencies),
		}), inDrawer)

		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			if uikit.RenderToggleChip(c, p, "about-dep-sc-core", i18n.Tf("t_about_deps_tab_core", i18n.Args{"count": coreCount}), m.about.DepScope == "core") {
				m.about.DepScope = "core"
			}
			if uikit.RenderToggleChip(c, p, "about-dep-sc-direct", i18n.Tf("t_about_deps_tab_direct", i18n.Args{"count": s.DirectCount}), m.about.DepScope == "direct") {
				m.about.DepScope = "direct"
			}
			if uikit.RenderToggleChip(c, p, "about-dep-sc-all", i18n.Tf("t_about_deps_tab_all", i18n.Args{"count": len(s.Dependencies)}), m.about.DepScope == "all") {
				m.about.DepScope = "all"
			}
			ui.Column(c).Grow(1).MinWidth(160).Children(func() {
				uikit.RenderStyledInput(c, p, "about-dep-q", &m.about.DepSearch, i18n.T("t_about_deps_search_placeholder"), i18n.T("t_about_deps_search_a11y"), false)
			})
		})

		listH := float32(340)
		if inDrawer {
			listH = 250
		}
		if len(filteredDeps) == 0 {
			ui.Box(c).FillWidth().Height(64).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Center().Children(func() {
				ui.Text(c, i18n.T("t_about_deps_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
		} else {
			ui.Box(c).FillWidth().Height(listH).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Clip().Children(func() {
				ui.List(c.Key("about-deps-list"), &m.about.DepListState, len(filteredDeps), func(i int) {
					d := filteredDeps[i]
					spec := d.Path
					if d.Version != "" {
						spec += "@" + d.Version
					}
					targetURL := strings.TrimSpace(d.Homepage)
					if targetURL == "" {
						targetURL = strings.TrimSpace(d.DocsURL)
					}
					title := firstNonEmpty(d.DisplayName, d.Path)

					ui.Column(c.Key("dep-"+d.Path)).FillWidth().Padding(7, 10).Gap(4).
						Radius(6).Background(p.Card).Border(1, p.Border).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							m.renderAboutTitleLink(c, p, "dep-title-"+d.Path, title, targetURL, 11.5, d.DisplayName == "")
							if d.Version != "" {
								verTag := ui.ButtonBase(c.Key("dep-ver-"+d.Path)).Height(18).Padding(0, 6).Radius(99).
									Background(p.AccentSoft).AlignItems(ui.Center).Cursor(ui.CursorPointer).
									Label(spec).Shrink(0).Direction(ui.LeftToRight)
								verTag.Children(func() {
									ui.Text(c, d.Version).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.FW(600)).
										FontFeatures("tnum").TextColor(p.Accent).SingleLine()
								})
								if verTag.Clicked() {
									m.copyToClipboard(d.Path, spec)
								}
							}
							if d.Direct {
								uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_about_deps_badge_direct"))
							} else {
								uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_about_deps_badge_indirect"))
							}
							if d.Category != "" {
								uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.T(aboutDepCategoryLabelKey(d.Category)))
							}
							if d.License != "" {
								uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, d.License)
							}
						})
						if d.RoleKey != "" {
							ui.Text(c, i18n.T(d.RoleKey)).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
						}
						if targetURL != "" {
							m.renderAboutURLBar(c, p, "dep-url-"+d.Path, title, targetURL)
						}
					})
				}).Fill().Padding(6).Gap(5)
			})
		}

		// Go Tool 声明（明文展示仓库地址，可点击打开与一键复制）
		if len(s.ToolModules) > 0 {
			ui.Column(c).Gap(4).Padding(2, 0, 0, 0).Children(func() {
				for _, tm := range s.ToolModules {
					toolMod := tm
					toolURL := buildinfo.ResolveModuleHomepage(toolMod, "")
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.Tf("t_about_deps_tool_label", i18n.Args{"tools": toolMod})).
							FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.TextMuted).Direction(ui.LeftToRight).Shrink(0)
					})
					if toolURL != "" {
						m.renderAboutURLBar(c, p, "about-tool-url-"+toolMod, toolMod, toolURL)
					}
				}
			})
		}
	})

	// 7. 开源致谢与版权条
	ui.Column(c).Gap(4).Padding(11, 14).Radius(secRad).Background(secBg).Border(1, p.Border).Children(func() {
		ui.Text(c, i18n.T("t_about_footer_acknowledgement")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
		ui.Text(c, s.Copyright+" · "+s.AppIdentifier).FontSize(p.FS(10.5)).Font(p.Mono()).
			TextColor(p.TextMuted).Direction(ui.LeftToRight)
	})
}

// renderAboutTitleLink 渲染可点击打开开源主页的标题行
func (m *Controller) renderAboutTitleLink(c *ui.Context, p uikit.Palette, key, title, rawURL string, fontSize float32, mono bool) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		t := ui.Text(c, title).FontSize(p.FS(fontSize)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine().Direction(ui.LeftToRight)
		if mono {
			t.Font(p.Mono())
		}
		return
	}
	btn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Padding(1, 3).Radius(4).
		Justify(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(title).Direction(ui.LeftToRight)
	fg := p.Text
	if btn.Hovered() {
		fg = p.Accent
		btn.Background(p.AccentSoft.Alpha(0.45))
	}
	btn.Children(func() {
		t := ui.Text(c, title).FontSize(p.FS(fontSize)).FontWeight(p.FW(700)).TextColor(fg).SingleLine()
		if mono {
			t.Font(p.Mono())
		}
	})
	if btn.Clicked() {
		m.openAboutURL(u)
	}
}

// renderAboutURLBar 明文展示开源 GitHub/官网地址（点击即浏览器打开）并紧邻「复制」按钮（一键复制地址）
func (m *Controller) renderAboutURLBar(c *ui.Context, p uikit.Palette, key, label, rawURL string) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return
	}
	copyLbl := i18n.T("t_about_deps_btn_copy")
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		linkBtn := ui.ButtonBase(c.Key(key+"-open")).Grow(1).MinWidth(0).MinHeight(22).Padding(2, 6).Radius(5).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(u).Direction(ui.LeftToRight)
		if linkBtn.Hovered() {
			linkBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
		} else {
			linkBtn.Background(p.Canvas).Border(1, p.Border)
		}
		linkBtn.Children(func() {
			ui.Icon(c, uikit.IconExternalLink).Size(10.5, 10.5).TextColor(p.Accent).Shrink(0)
			ui.Text(c, u).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Accent).Grow(1).MinWidth(0)
		})
		if linkBtn.Clicked() {
			m.openAboutURL(u)
		}
		cpBtn := ui.ButtonBase(c.Key(key+"-cp")).MinHeight(22).Padding(2, 7).Radius(5).
			AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(copyLbl + " " + u).Shrink(0)
		cpFg := p.TextSecondary
		if cpBtn.Hovered() {
			cpFg = p.Accent
			cpBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
		} else {
			cpBtn.Background(p.Card).Border(1, p.Border)
		}
		cpBtn.Children(func() {
			ui.Icon(c, uikit.IconCopy).Size(10.5, 10.5).TextColor(cpFg).Shrink(0)
			ui.Text(c, copyLbl).FontSize(p.FS(10.5)).FontWeight(p.FW(500)).TextColor(cpFg).SingleLine()
		})
		if cpBtn.Clicked() {
			m.copyToClipboard(label, u)
		}
	})
}

func normalizeGitHubRepoURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return s
	}
	s = strings.Trim(s, "/")
	if strings.Count(s, "/") == 1 {
		return "https://github.com/" + s
	}
	return ""
}

func renderAboutSectionHeader(c *ui.Context, p uikit.Palette, title, hint string, inDrawer bool) {
	if inDrawer {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			if hint != "" {
				ui.Text(c, hint).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			}
		})
		return
	}
	uikit.RenderFieldLabel(c, p, title, hint)
}

func (m *Controller) renderAboutKVRow(c *ui.Context, p uikit.Palette, label, value string, mono bool) {
	ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(3, 0).Children(func() {
		ui.Text(c, label).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Width(uikit.KVLabelWidth(m.effectiveLocale(), 100, 128)).Shrink(0).SingleLine()
		val := ui.Text(c, strings.TrimSpace(value)).FontSize(p.FS(11.5)).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		if mono {
			val.Font(p.Mono()).Direction(ui.LeftToRight)
		}
		if strings.TrimSpace(value) != "" {
			uikit.RenderCopyPillButton(c, p, "about-cp-"+label, i18n.T("t_about_deps_btn_copy"), label, value, m.copyToClipboard)
		}
	})
}
