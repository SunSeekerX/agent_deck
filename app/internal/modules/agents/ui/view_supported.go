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
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderSupportedAgentsModule(c *ui.Context, p uikit.Palette) {
	catalog := registry.Catalog()

	installedByID := make(map[string][]registry.DiscoveredAgent, len(m.agents))
	for _, ag := range m.agents {
		if ag.Installed {
			installedByID[ag.Spec.ID] = append(installedByID[ag.Spec.ID], ag)
		}
	}

	var probeMap map[string]host.NetProbeInfo
	var probeTotal, probePending int
	if np, ok := m.networkProbe(); ok && np != nil {
		probeMap = np.AgentProbeResults()
		probeTotal, probePending, _ = np.Summary()
	}

	targetPlat := m.preferredInstallPlatform()

	q := strings.ToLower(strings.TrimSpace(m.query()))
	if m.host != nil && m.host.ActiveModule() != host.ModuleSupported {
		q = ""
	}

	coreCount, extCount, openSourceCount, detectedSpecCount := 0, 0, 0, 0
	siteChecked, siteReachable, siteFailed := 0, 0, 0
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

	filtered := make([]registry.AgentSpec, 0, len(catalog))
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

	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(12).Children(func() {
		ui.Row(c).Selectable().FillWidth().Padding(11, 14).Gap(12).Radius(11).AlignItems(ui.Center).Wrap().
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
			ui.Column(c).Grow(1).MinWidth(240).Gap(3).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_supported_header_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_supported_badge_builtin", i18n.Args{"count": len(catalog)}))
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_supported_badge_detected", i18n.Args{"count": detectedSpecCount}))
					uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.Tf("t_supported_badge_opensource", i18n.Args{"count": openSourceCount}))
					if siteChecked > 0 {
						if siteFailed == 0 {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_supported_badge_sites_ok", i18n.Args{"ok": siteReachable, "total": siteChecked}))
						} else {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_supported_badge_sites_warn", i18n.Args{"ok": siteReachable, "total": siteChecked, "fail": siteFailed}))
						}
					} else if probePending > 0 && probeTotal > 0 {
						done := max(0, probeTotal-probePending)
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_supported_badge_sites_probing", i18n.Args{"done": done, "total": probeTotal}))
					}
				})
				ui.Text(c, i18n.T("t_supported_header_subtitle")).
					FontSize(p.FS(11.5)).TextColor(p.TextSecondary).SingleLine()
			})
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				if uikit.RenderPillButton(c, p, "sup-goto-env", uikit.IconEnv, i18n.T("t_supported_btn_env_check"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleEnv, nil)
					}
				}
				if uikit.RenderPillButton(c, p, "sup-goto-net", uikit.IconNetwork, i18n.T("t_supported_btn_net_diag"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleNetwork, 0)
					}
				}
				if uikit.RenderPillButton(c, p, "sup-back-agents", uikit.IconAgents, i18n.T("t_supported_btn_detected_configs"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleAgents, nil)
					}
				}
			})
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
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
				if uikit.RenderToggleChip(c, p, "supf-"+f.id, f.label, m.supportedFilter == f.id) {
					m.supportedFilter = f.id
				}
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tf("t_supported_count_filtered", i18n.Args{"count": len(filtered)})).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		})

		if len(filtered) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, uikit.IconLayers).Size(28, 28).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_supported_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Text)
				if uikit.RenderPillButton(c, p, "sup-reset", uikit.IconRefresh, i18n.Tf("t_supported_btn_show_all", i18n.Args{"count": len(catalog)}), false) {
					m.supportedFilter = "all"
					m.setQuery("")
				}
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			cols := masonryColumnCount(m.mainContentWidth(c), 400, 10, 3)
			buckets := distributeMasonry(len(filtered), cols, func(i int) int {
				return estimateSupportedCardHeight(filtered[i], targetPlat)
			})
			ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(10).Padding(0, 2, 14, 0).Children(func() {
				for colIdx := 0; colIdx < cols; colIdx++ {
					idxs := buckets[colIdx]
					ui.Column(c.Key(fmt.Sprintf("sup-mcol-%d", colIdx))).Grow(1).MinWidth(0).Gap(10).Children(func() {
						for _, i := range idxs {
							spec := filtered[i]
							probeRes, hasProbe := probeMap[spec.ID]
							m.renderSupportedAgentCard(c, p, spec, installedByID[spec.ID], targetPlat, probeRes, hasProbe)
						}
					})
				}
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

func (m *Module) renderSupportedAgentCard(c *ui.Context, p uikit.Palette, spec registry.AgentSpec, detected []registry.DiscoveredAgent, targetPlat string, probeRes host.NetProbeInfo, hasProbe bool) {
	card := ui.Column(c.Key("supcard-"+spec.ID)).Selectable().FillWidth().MinWidth(0).Padding(12, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard)
	if card.Hovered() {
		card.Background(p.CardHover).Border(1, p.BorderStrong)
	}

	card.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(9).Children(func() {
			uikit.RenderAgentIcon(c, p, spec.ID, 34)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, spec.Name).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
				})
				ui.Text(c, spec.Vendor+" · "+spec.Category).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
			})
			if hasProbe {
				m.renderAgentNetBadge(c, p, spec.ID, probeRes)
			}
			if len(detected) > 1 {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_supported_badge_detected_multi", i18n.Args{"count": len(detected)}))
			} else if len(detected) == 1 {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_supported_badge_detected_one"))
			} else if spec.RepoURL != "" {
				uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.T("t_supported_badge_open_source"))
			} else {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_supported_badge_official"))
			}
		})

		ui.Text(c, localizedAgentDesc(spec)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

		ui.Column(c).Gap(4).Padding(7, 10).Radius(8).Background(p.SurfaceSub).Children(func() {
			if spec.Homepage != "" {
				m.renderExplicitURLRow(c, p, "sup-url-home-"+spec.ID, i18n.T("t_supported_url_homepage"), spec.Homepage, i18n.Tf("t_supported_url_homepage_title", i18n.Args{"name": spec.Name}))
			}
			if spec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(spec.RepoURL, "/"), strings.TrimRight(spec.Homepage, "/")) {
				m.renderExplicitURLRow(c, p, "sup-url-repo-"+spec.ID, i18n.T("t_supported_url_repo"), spec.RepoURL, i18n.Tf("t_supported_url_repo_title", i18n.Args{"name": spec.Name}))
			}
			if spec.DocsURL != "" &&
				!strings.EqualFold(strings.TrimRight(spec.DocsURL, "/"), strings.TrimRight(spec.Homepage, "/")) &&
				!strings.EqualFold(strings.TrimRight(spec.DocsURL, "/"), strings.TrimRight(spec.RepoURL, "/")) {
				m.renderExplicitURLRow(c, p, "sup-url-docs-"+spec.ID, i18n.T("t_supported_url_docs"), spec.DocsURL, i18n.Tf("t_supported_url_docs_title", i18n.Args{"name": spec.Name}))
			}
		})

		ui.Column(c).Gap(5).Padding(7, 10).Radius(8).Background(p.SurfaceSub).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_supported_card_protocol")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, protocolDisplayLabel(spec.Protocol)).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
				ui.Text(c, localizedReloadKindShort(spec.ReloadKind)).FontSize(p.FS(10)).TextColor(p.TextMuted).Shrink(0).SingleLine()
			})
			cfgPath := primaryRelPath(spec)
			if len(spec.ConfigFiles) > 1 {
				cfgPath += fmt.Sprintf(" (+%d)", len(spec.ConfigFiles)-1)
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_supported_card_config")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, cfgPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
				uikit.RenderCopyIconButton(c, p, "sup-cfg-"+spec.ID, i18n.T("t_supported_copy_config_path"), cfgPath, m.copyTextToClipboard)
			})
			if recMethod, ok := registry.RecommendedInstallMethod(spec, targetPlat); ok && strings.TrimSpace(recMethod.Command) != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_supported_card_install")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					ui.Box(c).Grow(1).MinWidth(0).Padding(2, 6).Radius(5).Background(p.CodeBg).Border(1, p.Border).Direction(ui.LeftToRight).Children(func() {
						ui.Text(c, recMethod.Command).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).SingleLine()
					})
					uikit.RenderCopyIconButton(c, p, "sup-inst-"+spec.ID, i18n.Tf("t_supported_copy_install_cmd", i18n.Args{"name": spec.Name}), recMethod.Command, m.copyTextToClipboard)
				})
			}
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				if spec.Tier == registry.TierCore {
					uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_supported_cap_core"))
				}
				if spec.MCPTarget {
					uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_supported_cap_mcp"))
				}
				if spec.RulesPath != "" {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, i18n.T("t_supported_cap_rules"))
				}
				if spec.SkillsRelPath != "" {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, i18n.T("t_supported_cap_skills"))
				}
				if spec.ResumeTemplate != "" {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, i18n.T("t_supported_cap_resume"))
				}
			})
		})

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if spec.Homepage != "" {
				if renderLinkButton(c, p, "sup-home-"+spec.ID, uikit.IconGlobe, i18n.T("t_supported_btn_homepage"), spec.Homepage) {
					m.openExternalURL(i18n.Tf("t_supported_url_homepage_title", i18n.Args{"name": spec.Name}), spec.Homepage)
				}
			}
			if spec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(spec.RepoURL, "/"), strings.TrimRight(spec.Homepage, "/")) {
				if renderLinkButton(c, p, "sup-repo-"+spec.ID, uikit.IconCode, i18n.T("t_supported_btn_repo"), spec.RepoURL) {
					m.openExternalURL(i18n.Tf("t_supported_url_repo_title", i18n.Args{"name": spec.Name}), spec.RepoURL)
				}
			}
			ui.Spacer(c)
			if hasBuiltinCommandGuide(spec.ID) {
				if uikit.RenderPillButton(c, p, "sup-cmd-"+spec.ID, uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), false) {
					m.openCommandGuideForAgent(spec.ID)
				}
			}
			if spec.Install != nil && len(spec.Install.Methods) > 0 {
				if uikit.RenderPillButton(c, p, "sup-check-"+spec.ID, uikit.IconEnv, i18n.T("t_supported_btn_install_check"), false) {
					m.openEnvPreflightForAgent(spec.ID)
				}
			}
			if len(detected) > 0 {
				if uikit.RenderPillButton(c, p, "sup-open-"+spec.ID, uikit.IconEdit, i18n.T("t_supported_btn_configure"), true) {
					if m.host != nil {
						m.host.Navigate(host.ModuleAgents, nil)
					}
					m.OpenAgentEditor(detected[0].Key, 0)
				}
			}
		})
	})
}

func (m *Module) renderExplicitURLRow(c *ui.Context, p uikit.Palette, key, badgeLabel, rawURL, toastTitle string) {
	ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, badgeLabel).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
		linkBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Height(21).Padding(0, 4).Radius(5).
			Justify(ui.Start).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).
			Label(i18n.Tf("t_supported_url_open_a11y", i18n.Args{"title": toastTitle, "url": rawURL}))
		if linkBtn.Hovered() {
			linkBtn.Background(p.AccentSoft)
		}
		fg := p.Accent
		if linkBtn.Hovered() {
			fg = p.AccentHover
		}
		linkBtn.Children(func() {
			ui.Text(c, rawURL).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(fg).Direction(ui.LeftToRight).Grow(1).SingleLine()
			ui.Icon(c, uikit.IconExternalLink).Size(9.5, 9.5).TextColor(fg).Shrink(0)
		})
		if linkBtn.Clicked() {
			m.openExternalURL(toastTitle, rawURL)
		}
		uikit.RenderCopyIconButton(c, p, key+"-cp", i18n.Tf("t_supported_copy_link_label", i18n.Args{"title": toastTitle}), rawURL, m.copyTextToClipboard)
	})
}

func (m *Module) renderAgentNetBadge(c *ui.Context, p uikit.Palette, agentID string, pr host.NetProbeInfo) {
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
	btn := ui.ButtonBase(c.Key("sup-netb-"+agentID)).Padding(2, 6).Radius(99).Background(bg).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Direction(ui.LeftToRight).Label(i18n.T("t_supported_net_badge_a11y")).Shrink(0)
	btn.Children(func() {
		ui.Box(c).Size(5.5, 5.5).Radius(99).Background(fg).Shrink(0)
		ui.Text(c, label).FontSize(p.FS(10)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	if btn.Clicked() && m.host != nil {
		m.host.Navigate(host.ModuleNetwork, 0)
	}
}

func (m *Module) preferredInstallPlatform() string {
	for _, env := range m.environments() {
		if env.IsPrimary && env.Kind != envscan.KindWindows {
			return "unix"
		}
	}
	return "windows"
}

func renderLinkButton(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label, rawURL string) bool {
	btn := ui.ButtonBase(c.Key("lnk-"+key)).Height(26).Padding(0, 8).Radius(7).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label + " " + rawURL).Shrink(0)
	if btn.Hovered() {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if btn.Hovered() {
		fg = p.Accent
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(12, 12).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
		ui.Icon(c, uikit.IconExternalLink).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
	})
	return btn.Clicked()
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
