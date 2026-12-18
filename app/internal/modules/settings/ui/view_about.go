package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/buildinfo"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSettingsSectionAbout 渲染「偏好设置 -> 关于」：版本与构建信息、明文展示且可点击/可复制的开源仓库地址及全量依赖清单
func (m *Controller) renderSettingsSectionAbout(p uikit.Palette, secRad float32, secBg style.Color, inDrawer bool) {
	m.ensureAboutSnapshotLoaded()
	s := m.about.Snapshot

	// 1. 品牌与版本 Hero 卡片

	ui.Column().Style(style.Gap(10), style.Padding(14, 15), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(12), style.Wrap(true)).Children(func() {

			ui.Box().Style(uikit.SizeAttr(46, 46), style.Radius(12), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
				ui.Image(uikit.IconBrand).Style(uikit.SizeAttr(38, 38))
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(200), style.Gap(3)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {

					ui.Text("AgentDeck").Style(style.FontSize(p.FS(17)), style.FontWeight(style.Weight(p.FW(800))), style.TextColor(p.Text), style.SingleLine(true))

					verBtn := ui.ButtonBase().Key("about-ver-pill").Style(style.Height(22), style.Padding(0, 8), style.Radius(99), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true)).Label(s.DisplayVersion).Direction(ui.LeftToRight)
					verBtn.Children(func() {

						ui.Text(s.DisplayVersion).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.SingleLine(true))
					})
					verBtn.OnClick(uikit.Action(func() {
						m.copyAboutSummary()
					}))

					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, aboutModeLabel(s))
					uikit.RenderBadge(p, p.CyanSoft, p.Cyan, s.DataMode.Label())
				})

				ui.Text(i18n.T("t_about_tagline")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				if repoURL := normalizeGitHubRepoURL(m.cfg().Updater.GitHubRepo); repoURL != "" {
					m.renderAboutURLBar(p, "about-self-repo", "GitHub", repoURL)
				}
			})
		})
		ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
			ui.DynamicOn(func() struct {
				rev    uint64
				locale string
			} {
				m.settingsRev.Track()
				return struct {
					rev    uint64
					locale string
				}{m.appUpdate.rev, i18n.Active()}
			}, func(_ struct {
				rev    uint64
				locale string
			}) {
				snap := m.Snapshot()
				switch snap.Phase {
				case host.AppUpdateReady:
					uikit.RenderPrimaryAction(p, "about-upd-restart", uikit.IconRefresh, i18n.Tf("t_settings_updater_topbar_ready", i18n.Args{"version": snap.LatestVersion}), func() {
						m.OpenUpdateModal()
					})
				case host.AppUpdateDownloading:
					uikit.RenderPrimaryAction(p, "about-upd-progress", uikit.IconDownload, i18n.Tf("t_settings_updater_topbar_downloading", i18n.Args{"version": snap.LatestVersion, "pct": snap.Percent}), func() {
						m.OpenUpdateModal()
					})
				case host.AppUpdateAvailable:
					uikit.RenderPrimaryAction(p, "about-upd-avail", uikit.IconDownload, i18n.Tf("t_settings_updater_topbar_available", i18n.Args{"version": snap.LatestVersion}), func() {
						m.OpenUpdateModal()
					})
				default:
					chkLbl := i18n.T("t_about_btn_check_update")
					if snap.Phase == host.AppUpdateChecking {
						chkLbl = i18n.T("t_settings_updater_checking")
					}
					uikit.RenderPrimaryAction(p, "about-check-upd", uikit.IconRefresh, chkLbl, func() {
						m.OpenUpdateModal()
						m.CheckNow(true)
					})
				}
			})

			uikit.RenderPillButton(p, "about-copy-diag", uikit.IconCopy, i18n.T("t_about_btn_copy_diag"), false, func() {
				m.copyAboutDiagnostics()
			})

			uikit.RenderPillButton(p, "about-refresh", uikit.IconMonitor, i18n.T("t_about_btn_refresh_diag"), false, func() {
				m.refreshAboutSnapshot()
				m.settingsRev.Bump()
			})

			uikit.RenderPillButton(p, "about-open-app", uikit.IconFolder, i18n.T("t_about_btn_open_app_dir"), false, func() {
				m.openAppExecutableFolder()
			})

			uikit.RenderPillButton(p, "about-open-data", uikit.IconDisk, i18n.T("t_about_btn_open_data_dir"), false, func() {
				m.openAppDataFolder()
			})

			uikit.RenderPillButton(p, "about-open-logs", uikit.IconFile, i18n.T("t_about_btn_open_logs_dir"), false, func() {
				m.openAppLogsFolder()
			})

			uikit.RenderPillButton(p, "about-view-logs", uikit.IconAlert, i18n.T("t_about_btn_view_logs"), false, func() {
				m.JumpSection("logs")
			})

			uikit.RenderPillButton(p, "about-export-diag", uikit.IconDownload, i18n.T("t_about_btn_export_diag"), false, func() {
				if !m.logs.ExportBusy {
					m.exportDiagnosticBundleAsync()
				}
			})

		})
	})

	// 2-6. 技术详情与开源致谢清单（默认折叠保持简约，按需展开查看构建信息、运行诊断、核心依赖与开源地址）
	techExpandedSig := ui.NewSignal(m.about.ShowTechDetails)
	ui.DynamicOn(func() struct {
		expanded bool
		locale   string
	} {
		return struct {
			expanded bool
			locale   string
		}{techExpandedSig.Get(), i18n.Active()}
	}, func(st struct {
		expanded bool
		locale   string
	}) {
		toggleLabel := i18n.T("t_about_btn_show_tech_details")
		toggleIcon := uikit.IconChevronRight
		if st.expanded {
			toggleLabel = i18n.T("t_about_btn_hide_tech_details")
			toggleIcon = uikit.IconChevronDown
		}
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			uikit.RenderPillButton(p, "about-toggle-tech-details", toggleIcon, toggleLabel, st.expanded, func() {
				next := !m.about.ShowTechDetails
				m.about.ShowTechDetails = next
				techExpandedSig.Set(next)
				uikit.MarkScopedUpdate()
			})
		})
		if !st.expanded {
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
			// 2. 构建与编译工具链卡片

			ui.Column().Style(style.Gap(7), style.Padding(12, 14), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		renderAboutSectionHeader(p, i18n.T("t_about_build_card_title"), "", inDrawer)
		m.renderAboutKVRow(p, i18n.T("t_about_field_version"), fmt.Sprintf("%s · PE %s", updater.DisplayVersion(), updater.PEVersion()), true)
		goText := fmt.Sprintf("%s · %s/%s", s.Runtime.GoVersion, s.Runtime.GOOS, s.Runtime.GOARCH)
		if s.Runtime.GOAMD64 != "" {
			goText += " (" + s.Runtime.GOAMD64 + ")"
		}
		m.renderAboutKVRow(p, i18n.T("t_about_field_go_version"), goText, true)
		cgoText := i18n.T("t_about_cgo_off")
		if s.Runtime.CGOEnabled == "1" || s.Runtime.CCompiler != "" {
			cgoText = i18n.T("t_about_cgo_on")
		}
		if s.Runtime.CCompiler != "" {
			cgoText += " · " + s.Runtime.CCompiler
		}
		m.renderAboutKVRow(p, i18n.T("t_about_field_cgo"), cgoText, false)
		if s.BuildTime != "" {
			m.renderAboutKVRow(p, i18n.T("t_about_field_build_time"), s.BuildTime, true)
		}
		if s.BuildCommit != "" {
			m.renderAboutKVRow(p, i18n.T("t_about_field_commit"), s.BuildCommit, true)
		}
		if s.Runtime.ExePath != "" {
			m.renderAboutPathKVRow(p, i18n.T("t_about_field_exe_path"), s.Runtime.ExePath)
		}
		if s.Runtime.ExeSHA256 != "" {
			m.renderAboutKVRow(p, i18n.T("t_about_field_binary_sha256"), s.Runtime.ExeSHA256, true)
		} else if m.about.ExeHashLoading {
			m.renderAboutKVRow(p, i18n.T("t_about_field_binary_sha256"), i18n.T("t_about_sha256_computing"), false)
		}
		if s.DataRoot != "" {
			m.renderAboutPathKVRow(p, i18n.T("t_about_field_data_root"), s.DataRoot)
		}

		if len(s.Runtime.BuildTags) > 0 {
			ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center), style.Padding(4, 0, 0, 0)).Children(func() {

				ui.Text(i18n.T("t_about_field_build_tags")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.NoShrink(true))
				ui.Row().Style(style.Gap(4), style.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
					for _, tag := range s.Runtime.BuildTags {
						bg, fg := p.SurfaceSub, p.TextSecondary
						if tag == "mygo_noinspector" || tag == "mygo_nowebview" {
							bg, fg = p.AccentSoft, p.Accent
						}
						uikit.RenderTinyTag(p, bg, fg, tag)
					}
				})
			})
		}
	})

	// 3. 运行环境与宿主诊断卡片（全部 16 语国际化，实时展示可用物理内存与存储状态）

	ui.Column().Style(style.Gap(8), style.Padding(12, 14), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		runtimeHint := ""
		if !s.CollectedAt.IsZero() {
			runtimeHint = i18n.Tf("t_about_runtime_card_hint", i18n.Args{"time": m.formatDateTimeWithTZ(s.CollectedAt)})
		}
		renderAboutSectionHeader(p, i18n.T("t_about_runtime_card_title"), runtimeHint, inDrawer)
		ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
			uikit.RenderMetricTile(p,
				i18n.T("t_about_metric_heap_alloc"),
				buildinfo.FormatHumanBytes(int64(s.Runtime.HeapAllocBytes)),
				i18n.Tf("t_about_metric_sys_mem_fmt", i18n.Args{"size": buildinfo.FormatHumanBytes(int64(s.Runtime.SysMemBytes))}),
				p.Accent,
			)
			uikit.RenderMetricTile(p,
				i18n.T("t_about_metric_goroutines"),
				fmt.Sprintf("%d", s.Runtime.NumGoroutine),
				i18n.Tf("t_about_cores_suffix", i18n.Args{"cores": s.Host.CPUCores}),
				p.Cyan,
			)
			uikit.RenderMetricTile(p,
				i18n.T("t_about_metric_agents"),
				fmt.Sprintf("%d", s.AgentCount),
				i18n.Tf("t_about_metric_envs_sessions_fmt", i18n.Args{"envs": s.EnvCount, "sessions": s.SessionCount}),
				p.Success,
			)
			uikit.RenderMetricTile(p,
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
			m.renderAboutKVRow(p, i18n.T("t_about_field_os"), osVal, false)
		}
		if s.Host.TotalMemoryBytes > 0 {
			memVal := i18n.Tf("t_about_mem_avail", i18n.Args{
				"avail": buildinfo.FormatHumanBytes(int64(s.Host.AvailMemoryBytes)),
				"total": buildinfo.FormatHumanBytes(int64(s.Host.TotalMemoryBytes)),
			})
			m.renderAboutKVRow(p, i18n.T("t_about_field_memory"), memVal, false)
		}
	})

	// 4. 核心技术栈与底层引擎卡片（明文展示 GitHub/开源地址，支持点击直达与一键复制）

	if len(s.CoreStack) > 0 {

		ui.Column().Style(style.Gap(8), style.Padding(12, 14), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			renderAboutSectionHeader(p, i18n.T("t_about_stack_card_title"), "", inDrawer)
			renderCoreCard := func(it buildinfo.CoreStackItem) {

				sizeAttr := style.Of(style.MinWidth(360), style.Grow(1))
				if inDrawer {
					sizeAttr = style.Width(style.Fill)
				}
				card := ui.Column().Key("about-st-"+it.ID).Style(style.Padding(9, 11), style.Gap(5), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), sizeAttr)
				card.Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						m.renderAboutTitleLink(p, "about-st-title-"+it.ID, it.Name, it.URL, 12, false)
						if it.Version != "" {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, it.Version)
						}
					})
					if it.RoleKey != "" {

						ui.Text(i18n.T(it.RoleKey)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
					}
					ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {
						if it.License != "" {
							uikit.RenderTinyTag(p, p.Card, p.TextMuted, it.License)
						}
						if it.Detail != "" {

							ui.Text(it.Detail).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
						}
					})
					if strings.TrimSpace(it.URL) != "" {
						m.renderAboutURLBar(p, "about-st-url-"+it.ID, it.Name, it.URL)
					}
				})
			}
			if inDrawer {
				ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
					for _, item := range s.CoreStack {
						renderCoreCard(item)
					}
				})
			} else {
				ui.Row().Style(style.Gap(7), style.Wrap(true), style.Align(style.Stretch)).Children(func() {
					for _, item := range s.CoreStack {
						renderCoreCard(item)
					}
				})
			}
		})
	}

	// 5. 原生动态库与内嵌开源字体（抽屉模式强制单列确保完整展示 GitHub 仓库地址）

	if len(s.NativeLibs) > 0 || len(s.EmbeddedFonts) > 0 {

		ui.Column().Style(style.Gap(8), style.Padding(12, 14), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
			renderAboutSectionHeader(p, i18n.T("t_about_native_card_title"), "", inDrawer)
			if len(s.NativeLibs) > 0 {
				renderLibCard := func(lb buildinfo.NativeLibInfo) {

					sizeAttr := style.Of(style.MinWidth(360), style.Grow(1))
					if inDrawer {
						sizeAttr = style.Width(style.Fill)
					}
					card := ui.Column().Key("about-lib-"+lb.ID).Style(style.Padding(8, 10), style.Gap(4), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), sizeAttr)
					card.Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
							m.renderAboutTitleLink(p, "about-lib-title-"+lb.ID, lb.DisplayName, lb.URL, 11.5, false)
							stBg, stFg, stKey := p.WarningSoft, p.Warning, "t_about_native_missing"
							if lb.RuntimeActive {
								stBg, stFg, stKey = p.SuccessSoft, p.Success, "t_about_native_active"
							} else if lb.Present {
								stBg, stFg, stKey = p.CyanSoft, p.Cyan, "t_about_native_present"
							}
							uikit.RenderTinyTag(p, stBg, stFg, i18n.T(stKey))
						})
						if lb.RoleKey != "" {

							ui.Text(i18n.T(lb.RoleKey)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
						}
						meta := lb.Name
						if lb.SizeBytes > 0 {
							meta += " · " + buildinfo.FormatHumanBytes(lb.SizeBytes)
						}
						if lb.License != "" {
							meta += " · " + lb.License
						}

						ui.Text(meta).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						if strings.TrimSpace(lb.URL) != "" {
							m.renderAboutURLBar(p, "about-lib-url-"+lb.ID, lb.DisplayName, lb.URL)
						}
					})
				}
				if inDrawer {
					ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
						for _, lib := range s.NativeLibs {
							renderLibCard(lib)
						}
					})
				} else {
					ui.Row().Style(style.Gap(7), style.Wrap(true), style.Align(style.Stretch)).Children(func() {
						for _, lib := range s.NativeLibs {
							renderLibCard(lib)
						}
					})
				}
			}
			if len(s.EmbeddedFonts) > 0 {
				renderFontCard := func(ft buildinfo.EmbeddedFontInfo) {

					sizeAttr := style.Of(style.MinWidth(360), style.Grow(1))
					if inDrawer {
						sizeAttr = style.Width(style.Fill)
					}
					card := ui.Column().Key("about-font-"+ft.FileName).Style(style.Padding(8, 10), style.Gap(4), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), sizeAttr)
					card.Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
							m.renderAboutTitleLink(p, "about-font-title-"+ft.FileName, ft.Name, ft.URL, 11.5, false)
							if ft.License != "" {
								uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, ft.License)
							}
						})
						if ft.CoverageKey != "" {

							ui.Text(i18n.T(ft.CoverageKey)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
						}

						ui.Textf("%s · %s", ft.FileName, buildinfo.FormatHumanBytes(ft.SizeBytes)).
							Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						if strings.TrimSpace(ft.URL) != "" {
							m.renderAboutURLBar(p, "about-font-url-"+ft.FileName, ft.Name, ft.URL)
						}
					})
				}
				if inDrawer {
					ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
						for _, f := range s.EmbeddedFonts {
							renderFontCard(f)
						}
					})
				} else {
					ui.Row().Style(style.Gap(7), style.Wrap(true), style.Align(style.Stretch)).Children(func() {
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
	depSearchRev := ui.NewSignal(0)

	ui.Column().Style(style.Gap(8), style.Padding(12, 14), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		renderAboutSectionHeader(p, i18n.T("t_about_deps_card_title"), i18n.Tf("t_about_deps_card_hint", i18n.Args{
			"direct":   s.DirectCount,
			"indirect": s.IndirectCount,
			"total":    len(s.Dependencies),
		}), inDrawer)

		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			ui.DynamicOn(func() struct {
				rev    int
				scope  string
				locale string
			} {
				return struct {
					rev    int
					scope  string
					locale string
				}{depSearchRev.Get(), m.about.DepScope, i18n.Active()}
			}, func(_ struct {
				rev    int
				scope  string
				locale string
			}) {
				uikit.RenderToggleChip(p, "about-dep-sc-core", i18n.Tf("t_about_deps_tab_core", i18n.Args{"count": coreCount}), m.about.DepScope == "core", func() {
					m.about.DepScope = "core"
					depSearchRev.Set(depSearchRev.Peek() + 1)
					uikit.MarkScopedUpdate()
				})

				uikit.RenderToggleChip(p, "about-dep-sc-direct", i18n.Tf("t_about_deps_tab_direct", i18n.Args{"count": s.DirectCount}), m.about.DepScope == "direct", func() {
					m.about.DepScope = "direct"
					depSearchRev.Set(depSearchRev.Peek() + 1)
					uikit.MarkScopedUpdate()
				})

				uikit.RenderToggleChip(p, "about-dep-sc-all", i18n.Tf("t_about_deps_tab_all", i18n.Args{"count": len(s.Dependencies)}), m.about.DepScope == "all", func() {
					m.about.DepScope = "all"
					depSearchRev.Set(depSearchRev.Peek() + 1)
					uikit.MarkScopedUpdate()
				})
			})

			ui.Column().Style(style.Grow(1), style.MinWidth(160)).Children(func() {
				renderBoundInput(p, "about-dep-q", &m.about.DepSearch, i18n.T("t_about_deps_search_placeholder"), i18n.T("t_about_deps_search_a11y"), false, func(string) {
					depSearchRev.Set(depSearchRev.Peek() + 1)
				})
			})
		})

		listH := float32(340)
		if inDrawer {
			listH = 250
		}

		ui.DynamicOn(depSearchRev.Get, func(_ int) {
			filteredDeps := m.filteredAboutDeps()
			if len(filteredDeps) == 0 {
				ui.Box().Style(style.Width(style.Fill), style.Height(64), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Text(i18n.T("t_about_deps_empty")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				})
				return
			}

			ui.Box().Style(style.Width(style.Fill), style.Height(listH), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
				ui.List(filteredDeps, func(d buildinfo.DependencyInfo) string { return d.Path }, func(d buildinfo.DependencyInfo, _ ui.ListRow) {
					spec := d.Path
					if d.Version != "" {
						spec += "@" + d.Version
					}
					targetURL := strings.TrimSpace(d.Homepage)
					if targetURL == "" {
						targetURL = strings.TrimSpace(d.DocsURL)
					}
					title := firstNonEmpty(d.DisplayName, d.Path)

					ui.Column().Key("dep-"+d.Path).Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(4), style.Radius(6), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
						ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
							m.renderAboutTitleLink(p, "dep-title-"+d.Path, title, targetURL, 11.5, d.DisplayName == "")
							if d.Version != "" {
								verTag := ui.ButtonBase().Key("dep-ver-"+d.Path).Style(style.Height(18), style.Padding(0, 6), style.Radius(99), style.Background(p.AccentSoft), style.Align(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true)).Label(spec).Direction(ui.LeftToRight)
								verTag.Children(func() {
									ui.Text(d.Version).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.SingleLine(true))
								})
								verTag.OnClick(uikit.Action(func() {
									m.copyToClipboard(d.Path, spec)
								}))
							}
							if d.Direct {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_about_deps_badge_direct"))
							} else {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_about_deps_badge_indirect"))
							}
							if d.Category != "" {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T(aboutDepCategoryLabelKey(d.Category)))
							}
							if d.License != "" {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, d.License)
							}
						})
						if d.RoleKey != "" {
							ui.Text(i18n.T(d.RoleKey)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
						}
						if targetURL != "" {
							m.renderAboutURLBar(p, "dep-url-"+d.Path, title, targetURL)
						}
					})
				}).Key("about-deps-list").
					Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(6), style.Gap(5))
			})
		})

		// Go Tool 声明（明文展示仓库地址，可点击打开与一键复制）

		if len(s.ToolModules) > 0 {
			ui.Column().Style(style.Gap(4), style.Padding(2, 0, 0, 0)).Children(func() {
				for _, tm := range s.ToolModules {
					toolMod := tm
					toolURL := buildinfo.ResolveModuleHomepage(toolMod, "")
					ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {

						ui.Text(i18n.Tf("t_about_deps_tool_label", i18n.Args{"tools": toolMod})).
							Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.NoShrink(true)).Direction(ui.LeftToRight)
					})
					if toolURL != "" {
						m.renderAboutURLBar(p, "about-tool-url-"+toolMod, toolMod, toolURL)
					}
				}
			})
		}
	})
		})
	})

	// 7. 开源致谢与版权条

	ui.Column().Style(style.Gap(4), style.Padding(11, 14), style.Radius(secRad), style.Background(secBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

		ui.Text(i18n.T("t_about_footer_acknowledgement")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))

		ui.Text(s.Copyright+" · "+s.AppIdentifier).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
	})
}

// renderAboutTitleLink 渲染可点击打开开源主页的标题行
func (m *Controller) renderAboutTitleLink(p uikit.Palette, key, title, rawURL string, fontSize float32, mono bool) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		attrs := []style.Attr{
			style.FontSize(p.FS(fontSize)),
			style.FontWeight(style.Weight(p.FW(700))),
			style.TextColor(p.Text),
			style.Grow(1),
			style.SingleLine(true),
		}
		if mono {
			attrs = append(attrs, style.Font(p.Mono()))
		}
		ui.Text(title).Style(attrs...).Direction(ui.LeftToRight)
		return
	}
	btn := ui.ButtonBase().Key(key).Style(
		style.Grow(1),
		style.MinWidth(0),
		style.Padding(1, 3),
		style.Radius(4),
		style.Justify(style.Start),
		style.Align(style.Center),
		style.Cursor(style.CursorPointer),
		style.TextColor(p.Text),
		style.Hover(style.Background(p.AccentSoft.Alpha(0.45)), style.TextColor(p.Accent)),
	).Label(title).Direction(ui.LeftToRight)
	btn.Children(func() {
		attrs := []style.Attr{
			style.FontSize(p.FS(fontSize)),
			style.FontWeight(style.Weight(p.FW(700))),
			style.SingleLine(true),
		}
		if mono {
			attrs = append(attrs, style.Font(p.Mono()))
		}
		ui.Text(title).Style(attrs...)
	})
	btn.OnClick(uikit.Action(func() {
		m.openAboutURL(u)
	}))
}

// renderAboutURLBar 明文展示开源 GitHub/官网地址（点击即浏览器打开）并紧邻「复制」按钮（一键复制地址）
func (m *Controller) renderAboutURLBar(p uikit.Palette, key, label, rawURL string) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return
	}
	copyLbl := i18n.T("t_about_deps_btn_copy")
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
		linkBtn := ui.ButtonBase().Key(key+"-open").Style(
			style.Grow(1),
			style.MinWidth(0),
			style.MinHeight(22),
			style.Padding(2, 6),
			style.Radius(5),
			style.Justify(style.Start),
			style.Align(style.Center),
			style.Gap(5),
			style.Cursor(style.CursorPointer),
			style.Background(p.Canvas),
			style.BorderWidth(1),
			style.BorderColor(p.Border),
			style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder)),
		).Label(u).Direction(ui.LeftToRight)
		linkBtn.Children(func() {
			ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(u).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.Accent), style.Grow(1), style.MinWidth(0))
		})
		linkBtn.OnClick(uikit.Action(func() {
			m.openAboutURL(u)
		}))
		cpBtn := ui.ButtonBase().Key(key+"-cp").Style(
			style.MinHeight(22),
			style.Padding(2, 7),
			style.Radius(5),
			style.Align(style.Center),
			style.Gap(4),
			style.Cursor(style.CursorPointer),
			style.NoShrink(true),
			style.Background(p.Card),
			style.BorderWidth(1),
			style.BorderColor(p.Border),
			style.TextColor(p.TextSecondary),
			style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder), style.TextColor(p.Accent)),
		).Label(copyLbl + " " + u)
		cpBtn.Children(func() {
			ui.Icon(uikit.IconCopy).Style(uikit.SizeAttr(10.5, 10.5), style.NoShrink(true))
			ui.Text(copyLbl).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(500))), style.SingleLine(true))
		})
		cpBtn.OnClick(uikit.Action(func() {
			m.copyToClipboard(label, u)
		}))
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

func renderAboutSectionHeader(p uikit.Palette, title, hint string, inDrawer bool) {
	if inDrawer {
		ui.Column().Style(style.Gap(2)).Children(func() {

			ui.Text(title).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			if hint != "" {

				ui.Text(hint).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
			}
		})
		return
	}
	uikit.RenderFieldLabel(p, title, hint)
}

func (m *Controller) renderAboutKVRow(p uikit.Palette, label, value string, mono bool) {
	ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Padding(3, 0)).Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Width(uikit.KVLabelWidth(m.effectiveLocale(), 100, 128)), style.NoShrink(true), style.SingleLine(true))

		valAttrs := []style.Attr{
			style.FontSize(p.FS(11.5)),
			style.TextColor(p.Text),
			style.Grow(1),
			style.MinWidth(0),
			style.SingleLine(true),
		}
		if mono {
			valAttrs = append(valAttrs, style.Font(p.Mono()))
		}
		val := ui.Text(strings.TrimSpace(value)).Style(valAttrs...)
		if mono {
			val.Direction(ui.LeftToRight)
		}
		if strings.TrimSpace(value) != "" {
			uikit.RenderCopyPillButton(p, "about-cp-"+label, i18n.T("t_about_deps_btn_copy"), label, value, m.copyToClipboard)
		}
	})
}

func (m *Controller) renderAboutPathKVRow(p uikit.Palette, label, rawPath string) {
	trimmed := strings.TrimSpace(rawPath)
	ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Padding(3, 0)).Children(func() {
		ui.Text(label).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Width(uikit.KVLabelWidth(m.effectiveLocale(), 100, 128)), style.NoShrink(true), style.SingleLine(true))
		ui.Text(func() string {
			m.settingsRev.Track()
			return m.maskPath(trimmed)
		}).Style(
			style.FontSize(p.FS(11.5)),
			style.Font(p.Mono()),
			style.TextColor(p.Text),
			style.Grow(1),
			style.MinWidth(0),
			style.SingleLine(true),
		).Direction(ui.LeftToRight)
		if trimmed != "" {
			uikit.RenderCopyPillButton(p, "about-cp-"+label, i18n.T("t_about_deps_btn_copy"), label, trimmed, m.copyToClipboard)
		}
	})
}
