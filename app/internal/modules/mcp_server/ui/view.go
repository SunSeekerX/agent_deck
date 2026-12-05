package ui

import (
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	mcpserver "agent_deck/internal/modules/mcp_server"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderPanelCard(c *ui.Context, p uikit.Palette) {
	st := m.ensureState()
	cfg := m.cfg()
	secRad := max(p.CardRadius-1, 6)

	ui.Column(c.Key("set-mcpsrv-card")).FillWidth().Gap(9).Padding(11, 12).Radius(secRad).
		Background(p.Card).Border(1, p.Border).Children(func() {
		// 1. Title, live status badge, and enable switch
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconMCP).Size(15, 15).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_mcpsrv_card_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()

			switch {
			case m.Running():
				addr := firstNonEmpty(st.boundAddr, cfg.EffectiveMCPServerAddr())
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_mcpsrv_status_running", i18n.Args{"addr": addr}))
			case st.lastErr != "":
				uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_mcpsrv_status_error"))
			default:
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_mcpsrv_status_stopped"))
			}

			ui.Spacer(c)

			enabled := cfg.MCPServerEnabled
			ui.Text(c, i18n.T("t_mcpsrv_switch_label")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).SingleLine()
			if ui.Switch(c.Key("set-mcpsrv-enabled"), &enabled).Label(i18n.T("t_mcpsrv_switch_a11y")).Changed() {
				m.SetEnabled(enabled)
			}
		})

		ui.Text(c, i18n.T("t_mcpsrv_card_desc")).FontSize(p.FS(11)).TextColor(p.TextSecondary)

		// 2. Loopback security boundary notice
		ui.Row(c).FillWidth().Padding(7, 9).Radius(7).Gap(6).AlignItems(ui.Center).
			Background(p.AccentSoft).Border(1, p.AccentBorder).Children(func() {
			ui.Icon(c, uikit.IconShield).Size(13, 13).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_mcpsrv_loopback_notice")).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).Grow(1)
		})

		// 3. HTTP loopback listen address editor & validation
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			uikit.RenderFieldLabel(c, p, i18n.T("t_mcpsrv_addr_label"), appcfg.DefaultMCPServerListenAddr)
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(180).Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(c, p, "set-mcpsrv-addr", &st.listenAddrDraft, appcfg.DefaultMCPServerListenAddr, i18n.T("t_mcpsrv_addr_a11y"), false)
				})
				if uikit.RenderPillButton(c, p, "set-mcpsrv-apply", uikit.IconCheck, i18n.T("t_mcpsrv_btn_apply_addr"), false) {
					m.ApplyListenAddr()
				}
				if strings.TrimSpace(st.listenAddrDraft) != appcfg.DefaultMCPServerListenAddr {
					if uikit.RenderPillButton(c, p, "set-mcpsrv-reset", uikit.IconRefresh, i18n.T("t_mcpsrv_btn_reset_addr"), false) {
						st.listenAddrDraft = appcfg.DefaultMCPServerListenAddr
						m.ApplyListenAddr()
					}
				}
			})
			if st.lastErr != "" {
				ui.Text(c, st.lastErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		// 4. One-click index Rules / Skills / personal command snippets into hybrid memory search
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(200).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_mcpsrv_index_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text)
					if st.lastIndexCount > 0 {
						uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_mcpsrv_index_badge_count", i18n.Args{"count": st.lastIndexCount}))
					}
				})
				ui.Text(c, i18n.T("t_mcpsrv_index_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			})
			idxLbl := i18n.T("t_mcpsrv_btn_index_memory")
			if st.indexing {
				idxLbl = i18n.T("t_mcpsrv_btn_indexing")
			}
			if uikit.RenderPillButton(c, p, "set-mcpsrv-index", uikit.IconSearch, idxLbl, st.indexing) && !st.indexing {
				m.IndexRulesAndSkillsToSearchAsync()
			}
		})
		if st.lastIndexErr != "" {
			ui.Text(c, st.lastIndexErr).FontSize(p.FS(10.5)).TextColor(p.Danger)
		}

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		// 5. Claude / Cursor / Codex MCP client JSON snippet (Stdio / HTTP toggle + copy)
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_mcpsrv_snippet_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
				if uikit.RenderToggleChip(c, p, "mcpsrv-mode-stdio", i18n.T("t_mcpsrv_snippet_mode_stdio"), st.snippetMode == "stdio") {
					st.snippetMode = "stdio"
				}
				if uikit.RenderToggleChip(c, p, "mcpsrv-mode-http", i18n.T("t_mcpsrv_snippet_mode_http"), st.snippetMode == "http") {
					st.snippetMode = "http"
				}
				snippet := m.BuildClientJSON(st.snippetMode)
				if uikit.RenderPrimaryAction(c, p, "set-mcpsrv-copy-json", uikit.IconCopy, i18n.T("t_mcpsrv_btn_copy_config")) {
					m.copyToClipboard(i18n.T("t_mcpsrv_copy_config_label"), snippet)
				}
			})
			snippet := m.BuildClientJSON(st.snippetMode)
			ui.Box(c).FillWidth().Padding(8, 10).Radius(p.ControlRadius).
				Background(p.CodeBg).Border(1, p.Border).Direction(ui.LeftToRight).Children(func() {
				ui.Text(c, snippet).Selectable().Font(p.Mono()).FontWeight(p.MonoWeight()).
					FontSize(p.FS(11)).LineHeight(1.4).TextColor(p.Text).Direction(ui.LeftToRight)
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		// 6. Exposed 6 MCP tools security boundary manifest
		specs := mcpserver.ToolSpecs()
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_mcpsrv_tools_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text)
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcpsrv_tools_count", i18n.Args{"count": len(specs)}))
			})
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				for _, tool := range specs {
					desc := tool.Description
					if k := mcpServerToolDescKey(tool.Name); k != "" {
						desc = i18n.T(k)
					}
					ui.Column(c.Key("mcpsrv-tool-"+tool.Name)).FillWidth().Padding(7, 9).Gap(3).
						Radius(p.ControlRadius).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, tool.Name).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontSize(p.FS(11)).
								TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
							if tool.ReadOnly {
								uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_mcpsrv_badge_readonly"))
							} else {
								uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_mcpsrv_badge_local_action"))
							}
						})
						ui.Text(c, desc).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
					})
				}
			})
		})
	})
}
