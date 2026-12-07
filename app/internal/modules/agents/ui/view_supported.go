package ui

import (
	"fmt"
	"strings"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type supportedViewKey struct {
	listRev    uint64
	filter     string
	query      string
	agentCount int
	probeTotal int
	probePend  int
	probeDone  int
	cols       int
}

func (m *Module) computeSupportedViewData() (
	catalog []registry.AgentSpec,
	installedByID map[string][]registry.DiscoveredAgent,
	probeMap map[string]host.NetProbeInfo,
	probeTotal, probePending int,
	targetPlat string,
	coreCount, extCount, openSourceCount, detectedSpecCount int,
	siteChecked, siteReachable, siteFailed int,
	filtered []registry.AgentSpec,
) {
	catalog = registry.Catalog()
	installedByID = make(map[string][]registry.DiscoveredAgent, len(m.agents))
	for _, ag := range m.agents {
		if ag.Installed {
			installedByID[ag.Spec.ID] = append(installedByID[ag.Spec.ID], ag)
		}
	}
	if np, ok := m.networkProbe(); ok && np != nil {
		probeMap = np.AgentProbeResults()
		probeTotal, probePending, _ = np.Summary()
	}
	targetPlat = m.preferredInstallPlatform()

	q := strings.ToLower(strings.TrimSpace(m.query()))
	if m.host != nil && m.host.ActiveModule() != host.ModuleSupported {
		q = ""
	}

	for _, spec := range catalog {
		if spec.Tier == registry.TierCore {
			coreCount++
		} else {
			extCount++
		}
		if spec.RepoURL != "" {
			openSourceCount++
		}
		if len(installedByID[spec.ID]) > 0 {
			detectedSpecCount++
		}
		if pr, ok := probeMap[spec.ID]; ok {
			siteChecked++
			if pr.OK {
				siteReachable++
			} else {
				siteFailed++
			}
		}
	}

	filtered = make([]registry.AgentSpec, 0, len(catalog))
	for _, spec := range catalog {
		switch m.supportedFilter {
		case "core":
			if spec.Tier != registry.TierCore {
				continue
			}
		case "extended":
			if spec.Tier != registry.TierExtended {
				continue
			}
		case "cli":
			if !strings.EqualFold(spec.Category, "CLI") {
				continue
			}
		case "ide":
			if !strings.EqualFold(spec.Category, "IDE") {
				continue
			}
		case "desktop":
			if !strings.EqualFold(spec.Category, "Desktop") {
				continue
			}
		case "extension":
			if !strings.EqualFold(spec.Category, "Extension") {
				continue
			}
		case "opensource":
			if strings.TrimSpace(spec.RepoURL) == "" {
				continue
			}
		case "installed":
			if len(installedByID[spec.ID]) == 0 {
				continue
			}
		case "net_fail":
			pr, ok := probeMap[spec.ID]
			if !ok || pr.OK {
				continue
			}
		}

		if q != "" {
			cmdPreview := ""
			methodLabel := ""
			methodNotes := ""
			if im, ok := registry.RecommendedInstallMethod(spec, targetPlat); ok {
				cmdPreview = im.Command
				methodLabel = localizedInstallMethodLabel(spec.ID, im) + " " + im.Label
				methodNotes = localizedInstallMethodNotes(spec.ID, im) + " " + im.Notes
			}
			locDesc := localizedAgentDesc(spec)
			locSummary := localizedInstallSummary(spec)
			rawSummary := ""
			if spec.Install != nil {
				rawSummary = spec.Install.Summary
			}
			hay := strings.ToLower(spec.Name + " " + spec.ID + " " + spec.Vendor + " " +
				spec.Category + " " + spec.Description + " " + locDesc + " " + rawSummary + " " + locSummary + " " +
				methodLabel + " " + methodNotes + " " + spec.Homepage + " " + spec.RepoURL + " " + spec.DocsURL + " " +
				cmdPreview + " " + protocolDisplayLabel(spec.Protocol) + " " + primaryRelPath(spec))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, spec)
	}
	return
}

func (m *Module) renderSupportedAgentsModule(p uikit.Palette) {
	winSize := ui.Current().Size()
	probeSigKey := func() (int, int, int) {
		if np, ok := m.networkProbe(); ok && np != nil {
			total, pend, fail := np.Summary()
			return total, pend, fail
		}
		return 0, 0, 0
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 16), s.Gap(12)).Children(func() {
		ui.DynamicOn(func() supportedViewKey {
			m.listRev.Track()
			uikit.TrackQuery()
			pt, pp, pf := probeSigKey()
			return supportedViewKey{
				listRev:    m.listRev.Peek(),
				filter:     m.supportedFilter,
				query:      m.query(),
				agentCount: len(m.agents),
				probeTotal: pt,
				probePend:  pp,
				probeDone:  pf,
			}
		}, func(_ supportedViewKey) {
			catalog, _, _, probeTotal, probePending, _, coreCount, extCount, openSourceCount, detectedSpecCount, siteChecked, siteReachable, siteFailed, filtered := m.computeSupportedViewData()

			ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.NoShrink(true)).Children(func() {
				ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(12), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(3)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_supported_header_title")).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_supported_badge_builtin", i18n.Args{"count": len(catalog)}))
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_supported_badge_detected", i18n.Args{"count": detectedSpecCount}))
							uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.Tf("t_supported_badge_opensource", i18n.Args{"count": openSourceCount}))
							if siteChecked > 0 {
								if siteFailed == 0 {
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_supported_badge_sites_ok", i18n.Args{"ok": siteReachable, "total": siteChecked}))
								} else {
									uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_supported_badge_sites_warn", i18n.Args{"ok": siteReachable, "total": siteChecked, "fail": siteFailed}))
								}
							} else if probePending > 0 && probeTotal > 0 {
								done := max(0, probeTotal-probePending)
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_supported_badge_sites_probing", i18n.Args{"done": done, "total": probeTotal}))
							}
						})
						ui.Text(i18n.T("t_supported_header_subtitle")).
							Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
					})
					ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
						uikit.RenderPillButton(p, "sup-goto-env", uikit.IconEnv, i18n.T("t_supported_btn_env_check"), false, func() {
							if m.host != nil {
								m.host.Navigate(host.ModuleEnv, nil)
							}
							uikit.MarkScopedUpdate()
						})
						uikit.RenderPillButton(p, "sup-goto-net", uikit.IconNetwork, i18n.T("t_supported_btn_net_diag"), false, func() {
							if m.host != nil {
								m.host.Navigate(host.ModuleNetwork, 0)
							}
							uikit.MarkScopedUpdate()
						})
						uikit.RenderPillButton(p, "sup-back-agents", uikit.IconAgents, i18n.T("t_supported_btn_detected_configs"), false, func() {
							if m.host != nil {
								m.host.Navigate(host.ModuleAgents, nil)
							}
							uikit.MarkScopedUpdate()
						})
					})
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					filters := []struct {
						id    string
						label string
					}{
						{"all", i18n.Tf("t_supported_filter_all", i18n.Args{"count": len(catalog)})},
						{"core", i18n.Tf("t_supported_filter_core", i18n.Args{"count": coreCount})},
						{"extended", i18n.Tf("t_supported_filter_extended", i18n.Args{"count": extCount})},
						{"installed", i18n.Tf("t_supported_filter_installed", i18n.Args{"count": detectedSpecCount})},
						{"opensource", i18n.Tf("t_supported_filter_opensource", i18n.Args{"count": openSourceCount})},
						{"cli", i18n.T("t_supported_filter_cli")},
						{"ide", i18n.T("t_supported_filter_ide")},
						{"desktop", i18n.T("t_supported_filter_desktop")},
						{"extension", i18n.T("t_supported_filter_extension")},
					}
					if siteFailed > 0 {
						filters = append(filters, struct {
							id    string
							label string
						}{"net_fail", i18n.Tf("t_supported_filter_net_fail", i18n.Args{"count": siteFailed})})
					}
					for _, f := range filters {
						fCopy := f
						uikit.RenderToggleChip(p, "supf-"+fCopy.id, fCopy.label, m.supportedFilter == fCopy.id, func() {
							m.supportedFilter = fCopy.id
							m.bumpList()
						})
					}
					ui.Spacer()
					ui.Text(i18n.Tf("t_supported_count_filtered", i18n.Args{"count": len(filtered)})).Style(s.FontSize(p.FS(11.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
			})
		})

		ui.Show(func() bool {
			m.listRev.Track()
			uikit.TrackQuery()
			_, _, _, _, _, _, _, _, _, _, _, _, _, filtered := m.computeSupportedViewData()
			return len(filtered) == 0
		}, func() {
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
				ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
				ui.Text(i18n.T("t_supported_empty_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				uikit.RenderPillButton(p, "sup-reset", uikit.IconRefresh, i18n.Tf("t_supported_btn_show_all", i18n.Args{"count": registry.CatalogCount()}), false, func() {
					m.supportedFilter = "all"
					m.setQuery("")
					m.bumpList()
				})
			})
		}, func() {
			// ScrollView 放在 DynamicOn 外部只挂载一次，滚距永不回顶
			ui.ScrollView().Key("supported-main-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(func() supportedViewKey {
					m.listRev.Track()
					uikit.TrackQuery()
					pt, pp, pf := probeSigKey()
					return supportedViewKey{
						listRev:    m.listRev.Peek(),
						filter:     m.supportedFilter,
						query:      m.query(),
						agentCount: len(m.agents),
						probeTotal: pt,
						probePend:  pp,
						probeDone:  pf,
						cols:       masonryColumnCount(m.mainContentWidthFor(winSize.Get().Width), 400, 10, 3),
					}
				}, func(vk supportedViewKey) {
					_, installedByID, probeMap, _, _, targetPlat, _, _, _, _, _, _, _, filtered := m.computeSupportedViewData()
					buckets := distributeMasonry(len(filtered), vk.cols, func(i int) int {
						return estimateSupportedCardHeight(filtered[i], targetPlat)
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(10), s.Padding(0, 2, 14, 0)).Children(func() {
						for colIdx := 0; colIdx < vk.cols; colIdx++ {
							idxs := buckets[colIdx]
							ui.Column().Key(fmt.Sprintf("sup-mcol-%d", colIdx)).Style(s.Grow(1), s.MinWidth(0), s.Gap(10)).Children(func() {
								for _, i := range idxs {
									spec := filtered[i]
									probeRes, hasProbe := probeMap[spec.ID]
									m.renderSupportedAgentCard(p, spec, installedByID[spec.ID], targetPlat, probeRes, hasProbe)
								}
							})
						}
					})
				})
			})
		})
	})
}

func estimateSupportedCardHeight(spec registry.AgentSpec, targetPlat string) int {
	h := 185
	descLen := len([]rune(localizedAgentDesc(spec)))
	h += ((descLen + 37) / 38) * 16
	if spec.Homepage != "" {
		h += 24
	}
	if spec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(spec.RepoURL, "/"), strings.TrimRight(spec.Homepage, "/")) {
		h += 24
	}
	if spec.DocsURL != "" &&
		!strings.EqualFold(strings.TrimRight(spec.DocsURL, "/"), strings.TrimRight(spec.Homepage, "/")) &&
		!strings.EqualFold(strings.TrimRight(spec.DocsURL, "/"), strings.TrimRight(spec.RepoURL, "/")) {
		h += 24
	}
	if recMethod, ok := registry.RecommendedInstallMethod(spec, targetPlat); ok && strings.TrimSpace(recMethod.Command) != "" {
		h += 30
	}
	return h
}

func (m *Module) renderSupportedAgentCard(p uikit.Palette, spec registry.AgentSpec, detected []registry.DiscoveredAgent, targetPlat string, probeRes host.NetProbeInfo, hasProbe bool) {
	card := ui.Column().Key("supcard-"+spec.ID).Selectable().Style(
		s.Width(s.Fill), s.MinWidth(0), s.Padding(12, 14), s.Gap(8), s.Radius(11),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	)

	card.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(9)).Children(func() {
			uikit.RenderAgentIcon(p, spec.ID, 34)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(spec.Name).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
				})

				ui.Text(spec.Vendor+" · "+spec.Category).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
			if hasProbe {
				m.renderAgentNetBadge(p, spec.ID, probeRes)
			}
			if len(detected) > 1 {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_supported_badge_detected_multi", i18n.Args{"count": len(detected)}))
			} else if len(detected) == 1 {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_supported_badge_detected_one"))
			} else if spec.RepoURL != "" {
				uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.T("t_supported_badge_open_source"))
			} else {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_supported_badge_official"))
			}
		})

		ui.Text(localizedAgentDesc(spec)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

		ui.Column().Style(s.Gap(4), s.Padding(7, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
			if spec.Homepage != "" {
				m.renderExplicitURLRow(p, "sup-url-home-"+spec.ID, i18n.T("t_supported_url_homepage"), spec.Homepage, i18n.Tf("t_supported_url_homepage_title", i18n.Args{"name": spec.Name}))
			}
			if spec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(spec.RepoURL, "/"), strings.TrimRight(spec.Homepage, "/")) {
				m.renderExplicitURLRow(p, "sup-url-repo-"+spec.ID, i18n.T("t_supported_url_repo"), spec.RepoURL, i18n.Tf("t_supported_url_repo_title", i18n.Args{"name": spec.Name}))
			}
			if spec.DocsURL != "" &&
				!strings.EqualFold(strings.TrimRight(spec.DocsURL, "/"), strings.TrimRight(spec.Homepage, "/")) &&
				!strings.EqualFold(strings.TrimRight(spec.DocsURL, "/"), strings.TrimRight(spec.RepoURL, "/")) {
				m.renderExplicitURLRow(p, "sup-url-docs-"+spec.ID, i18n.T("t_supported_url_docs"), spec.DocsURL, i18n.Tf("t_supported_url_docs_title", i18n.Args{"name": spec.Name}))
			}
		})

		ui.Column().Style(s.Gap(5), s.Padding(7, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_supported_card_protocol")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

				ui.Text(protocolDisplayLabel(spec.Protocol)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))

				ui.Text(localizedReloadKindShort(spec.ReloadKind)).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
			})
			cfgPath := primaryRelPath(spec)
			if len(spec.ConfigFiles) > 1 {
				cfgPath += fmt.Sprintf(" (+%d)", len(spec.ConfigFiles)-1)
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_supported_card_config")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

				ui.Text(cfgPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
				uikit.RenderCopyIconButton(p, "sup-cfg-"+spec.ID, i18n.T("t_supported_copy_config_path"), cfgPath, m.copyTextToClipboard)
			})
			if recMethod, ok := registry.RecommendedInstallMethod(spec, targetPlat); ok && strings.TrimSpace(recMethod.Command) != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(i18n.T("t_supported_card_install")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Padding(2, 6), s.Radius(5), s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border)).Direction(ui.LeftToRight).Children(func() {

						ui.Text(recMethod.Command).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true))
					})
					uikit.RenderCopyIconButton(p, "sup-inst-"+spec.ID, i18n.Tf("t_supported_copy_install_cmd", i18n.Args{"name": spec.Name}), recMethod.Command, m.copyTextToClipboard)
				})
			}
			ui.Row().Style(s.Gap(4), s.Wrap(true), s.Align(s.Center)).Children(func() {
				if spec.Tier == registry.TierCore {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_supported_cap_core"))
				}
				if spec.MCPTarget {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_supported_cap_mcp"))
				}
				if spec.RulesPath != "" {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, i18n.T("t_supported_cap_rules"))
				}
				if spec.SkillsRelPath != "" {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, i18n.T("t_supported_cap_skills"))
				}
				if spec.ResumeTemplate != "" {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, i18n.T("t_supported_cap_resume"))
				}
			})
		})

		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			if spec.Homepage != "" {
				renderLinkButton(p, "sup-home-"+spec.ID, uikit.IconGlobe, i18n.T("t_supported_btn_homepage"), spec.Homepage, func() {
					m.openExternalURL(i18n.Tf("t_supported_url_homepage_title", i18n.Args{"name": spec.Name}), spec.Homepage)
				})
			}
			if spec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(spec.RepoURL, "/"), strings.TrimRight(spec.Homepage, "/")) {
				renderLinkButton(p, "sup-repo-"+spec.ID, uikit.IconCode, i18n.T("t_supported_btn_repo"), spec.RepoURL, func() {
					m.openExternalURL(i18n.Tf("t_supported_url_repo_title", i18n.Args{"name": spec.Name}), spec.RepoURL)
				})
			}
			ui.Spacer()
			if hasBuiltinCommandGuide(spec.ID) {
				uikit.RenderPillButton(p, "sup-cmd-"+spec.ID, uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), false, func() {
					m.openCommandGuideForAgent(spec.ID)
				})

			}
			if spec.Install != nil && len(spec.Install.Methods) > 0 {
				uikit.RenderPillButton(p, "sup-check-"+spec.ID, uikit.IconEnv, i18n.T("t_supported_btn_install_check"), false, func() {
					m.openEnvPreflightForAgent(spec.ID)
				})

			}
			if len(detected) > 0 {
				uikit.RenderPillButton(p, "sup-open-"+spec.ID, uikit.IconEdit, i18n.T("t_supported_btn_configure"), true, func() {
					if m.host != nil {
						m.host.Navigate(host.ModuleAgents, nil)
					}
					m.OpenAgentEditor(detected[0].Key, 0)
				})

			}
		})
	})
}

func (m *Module) renderExplicitURLRow(p uikit.Palette, key, badgeLabel, rawURL, toastTitle string) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text(badgeLabel).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
		linkBtn := ui.ButtonBase().Key(key).Style(
			s.Grow(1), s.MinWidth(0), s.Height(21), s.Padding(0, 4), s.Radius(5),
			s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
			s.TextColor(p.Accent),
			s.Hover(s.Background(p.AccentSoft), s.TextColor(p.AccentHover)),
		).Label(i18n.Tf("t_supported_url_open_a11y", i18n.Args{"title": toastTitle, "url": rawURL}))
		linkBtn.Children(func() {
			ui.Text(rawURL).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(9.5, 9.5), s.NoShrink(true))
		})
		linkBtn.OnClick(uikit.Action(func() {
			m.openExternalURL(toastTitle, rawURL)
		}))
		uikit.RenderCopyIconButton(p, key+"-cp", i18n.Tf("t_supported_copy_link_label", i18n.Args{"title": toastTitle}), rawURL, m.copyTextToClipboard)
	})
}

func (m *Module) renderAgentNetBadge(p uikit.Palette, agentID string, pr host.NetProbeInfo) {
	bg, fg, label := p.SuccessSoft, p.Success, fmt.Sprintf("%dms", pr.LatencyMs)
	if pr.OK {
		if pr.Status == 401 || pr.Status == 403 {
			bg, fg = p.CyanSoft, p.Cyan
			label = fmt.Sprintf("%d·%dms", pr.Status, pr.LatencyMs)
		} else if pr.LatencyMs > 1200 {
			bg, fg = p.WarningSoft, p.Warning
		}
	} else {
		bg, fg = p.DangerSoft, p.Danger
		label = firstNonEmpty(pr.ErrorCode, i18n.T("t_supported_net_unreachable"))
	}

	btn := ui.ButtonBase().Key("sup-netb-"+agentID).Style(s.Padding(2, 6), s.Radius(99), s.Background(bg), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true)).Direction(ui.LeftToRight).Label(i18n.T("t_supported_net_badge_a11y"))
	btn.Children(func() {
		ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(fg), s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
	})
	btn.OnClick(uikit.Action(func() {
		if m.host != nil {
			m.host.Navigate(host.ModuleNetwork, 0)
		}
	}))
}

func (m *Module) preferredInstallPlatform() string {
	for _, env := range m.environments() {
		if env.IsPrimary && env.Kind != envscan.KindWindows {
			return "unix"
		}
	}
	return "windows"
}

func renderLinkButton(p uikit.Palette, key string, icon *ui.SVG, label, rawURL string, onClick func()) {
	btn := ui.ButtonBase().Key("lnk-"+key).Style(
		s.Height(26), s.Padding(0, 8), s.Radius(7), s.Align(s.Center), s.Gap(4),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.TextColor(p.TextSecondary),
		s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder), s.TextColor(p.Accent)),
	).Label(label + " " + rawURL)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(12, 12), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.SingleLine(true))
		ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) openExternalURL(title, rawURL string) {
	if m.isDemo() {
		m.toast(i18n.T("t_supported_toast_demo_mode"), title+": "+rawURL, "info")
		return
	}
	if err := registry.OpenURL(rawURL); err != nil {
		m.toast(i18n.T("t_supported_toast_open_url_failed"), i18n.FormatError(err), "error")
	}
}

func protocolDisplayLabel(proto appcfg.Protocol) string {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "Claude Messages"
	case appcfg.ProtocolOpenAIResponses:
		return "OpenAI Responses"
	case appcfg.ProtocolOpenAIChat:
		return "OpenAI Chat"
	case appcfg.ProtocolGemini:
		return "Google Gemini"
	case appcfg.ProtocolGrokResponses:
		return "Grok Responses"
	default:
		return string(proto)
	}
}

func localizedAgentDesc(spec registry.AgentSpec) string {
	desc := strings.TrimSpace(i18n.Lookup("t_registry_agent_"+spec.ID+"_desc", spec.Description))
	if desc == "" {
		desc = i18n.Lookup("t_registry_agent_"+spec.ID+"_reload_hint", spec.ReloadHint)
	}
	return desc
}

func localizedInstallSummary(spec registry.AgentSpec) string {
	if spec.Install == nil {
		return ""
	}
	return i18n.Lookup("t_registry_install_"+spec.ID+"_summary", spec.Install.Summary)
}

func localizedInstallMethodLabel(agentID string, im registry.InstallMethod) string {
	return i18n.Lookup("t_registry_install_"+agentID+"_"+im.ID+"_label", im.Label)
}

func localizedInstallMethodNotes(agentID string, im registry.InstallMethod) string {
	return i18n.Lookup("t_registry_install_"+agentID+"_"+im.ID+"_notes", im.Notes)
}

func localizedReloadKindShort(k registry.ReloadKind) string {
	return i18n.Lookup("t_supported_reload_"+string(k), reloadKindShort(k))
}

func primaryRelPath(spec registry.AgentSpec) string {
	for _, cf := range spec.ConfigFiles {
		if cf.Primary {
			return formatDisplayRelPath(cf)
		}
	}
	if len(spec.ConfigFiles) > 0 {
		return formatDisplayRelPath(spec.ConfigFiles[0])
	}
	return "-"
}

func formatDisplayRelPath(cf registry.ConfigFileSpec) string {
	switch cf.BaseDir {
	case "home":
		return "~/" + cf.RelPath
	case "xdg_config":
		return "~/.config/" + cf.RelPath
	case "xdg_data":
		return "~/.local/share/" + cf.RelPath
	case "appdata":
		return "%APPDATA%/" + cf.RelPath
	default:
		return cf.RelPath
	}
}
