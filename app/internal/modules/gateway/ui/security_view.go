package ui

import (
	"strings"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/gateway"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func gatewaySecurityAlertTitle(kind string) string {
	switch kind {
	case "loop_repeat", "loop_rpm":
		return i18n.T("t_gateway_sec_alert_loop_title")
	case "token_burst":
		return i18n.T("t_gateway_sec_alert_burst_title")
	case "model_downgrade":
		return i18n.T("t_gateway_sec_alert_downgrade_title")
	case "plaintext_relay":
		return i18n.T("t_gateway_sec_alert_plaintext_title")
	case "relay_secret_leak":
		return i18n.T("t_gateway_sec_alert_secret_title")
	default:
		return i18n.T("t_gateway_sec_guard_title")
	}
}

func (m *Module) renderGatewaySecurityGuardBar(p uikit.Palette, cfg appcfg.Config) {
	var alerts []gateway.SecurityAlert
	if m.gw != nil {
		alerts = m.gw.RecentSecurityAlerts(5)
	}

	bar := ui.Column().Key("gw-sec-guard-bar").Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(7))
	uikit.StyleCard(bar, p, false, false).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(i18n.T("t_gateway_sec_guard_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

			// Loop guard auto-429 switch
			loopOn := cfg.Gateway.LoopGuardEnabled
			ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {

				ui.Text(i18n.T("t_gateway_sec_loop_block_label")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
				loopSig := uikit.BindBool(&loopOn, func(v bool) {
					m.updateConfig(func(cf *appcfg.Config) {
						cf.Gateway.LoopGuardEnabled = v
					})
					m.Reload()
					m.saveConfigAsync()
					m.statusRev.Bump()
				})
				ui.Switch(loopSig, "").Key("gw-sec-loop-block").Label(i18n.T("t_gateway_sec_loop_block_label"))
			})

			// Third-party relay outbound secret guard mode chips
			mode := strings.ToLower(strings.TrimSpace(cfg.Gateway.RelayLeakGuard))
			if mode == "" {
				mode = "warn"
			}
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {

				ui.Text(i18n.T("t_gateway_sec_secret_mode_label")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
				for _, opt := range []struct {
					val string
					key string
				}{
					{"warn", "t_gateway_sec_mode_warn"},
					{"redact", "t_gateway_sec_mode_redact"},
					{"block", "t_gateway_sec_mode_block"},
					{"off", "t_gateway_sec_mode_off"},
				} {
					v := opt.val
					uikit.RenderToggleChip(p, "gw-sec-mode-"+v, i18n.T(opt.key), mode == v, func() {
						if mode != v {
							m.updateConfig(func(cf *appcfg.Config) {
								cf.Gateway.RelayLeakGuard = v
							})
							m.Reload()
							m.saveConfigAsync()
							m.statusRev.Bump()
						}
					})

				}
			})

			ui.Spacer()

			if len(alerts) > 0 {
				uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_gateway_sec_alerts_count", i18n.Args{"count": len(alerts)}))
				uikit.RenderPillButton(p, "gw-sec-reset-loop", uikit.IconRefresh, i18n.T("t_gateway_sec_btn_reset_loop"), false, func() {
					if m.gw != nil {
						m.gw.ResetLoopGuard()
					}
					m.toast(i18n.T("t_gateway_sec_toast_loop_reset"), "", "info")
				})

				uikit.RenderPillButton(p, "gw-sec-clear-alerts", uikit.IconClose, i18n.T("t_gateway_sec_btn_clear_alerts"), false, func() {
					if m.gw != nil {
						m.gw.ClearSecurityAlerts()
					}
					m.statusRev.Bump()
				})

			} else {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_gateway_sec_status_clean"))
			}
		})

		if len(alerts) > 0 {
			latest := alerts[0]

			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(6), s.Gap(8), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger)).Children(func() {

				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))

				ui.Text(gatewaySecurityAlertTitle(latest.Kind)+": "+m.maskFreeText(latest.Detail)).
					Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
			})
		}
	})
}
