package uikit

import (
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RenderModuleCrashBoundary 渲染模块级渲染异常隔离降级卡片，保留工作台其他终端与草稿并引导用户重试或查看崩溃日志
func RenderModuleCrashBoundary(p Palette, crashMsg, crashFile string, onRetry, onOpenLogs func()) {
	ui.Column().Key("mod-crash-boundary").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(28), s.Gap(10)).Children(func() {
		ui.Icon(IconAlert).Style(s.Width(28), s.Height(28), s.TextColor(p.Danger))
		ui.Text(i18n.T("t_logs_err_boundary_title")).Style(s.FontSize(p.FS(15)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
		if crashMsg != "" {
			ui.Text(crashMsg).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.MaxLines(4)).Direction(ui.LeftToRight)
		}
		if crashFile != "" {
			ui.Text(crashFile).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
		}
		ui.Row().Style(s.Gap(8)).Children(func() {
			RenderPrimaryAction(p, "crash-retry", IconRefresh, i18n.T("t_logs_err_boundary_retry"), onRetry)
			RenderPillButton(p, "crash-logs", IconFile, i18n.T("t_logs_err_boundary_open"), false, onOpenLogs)
		})
	})
}
