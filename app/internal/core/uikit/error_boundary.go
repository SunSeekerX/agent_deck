package uikit

import (
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// RenderModuleCrashBoundary 渲染模块级渲染异常隔离降级卡片，保留工作台其他终端与草稿并引导用户重试或查看崩溃日志
func RenderModuleCrashBoundary(c *ui.Context, p Palette, crashMsg, crashFile string, onRetry, onOpenLogs func()) {
	ui.Column(c.Key("mod-crash-boundary")).Fill().Center().Padding(28).Gap(10).Children(func() {
		ui.Icon(c, IconAlert).Size(28, 28).TextColor(p.Danger)
		ui.Text(c, i18n.T("t_logs_err_boundary_title")).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text)
		if crashMsg != "" {
			ui.Text(c, crashMsg).FontSize(p.FS(12)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).MaxLines(4)
		}
		if crashFile != "" {
			ui.Text(c, crashFile).FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextMuted)
		}
		ui.Row(c).Gap(8).Children(func() {
			if RenderPrimaryAction(c, p, "crash-retry", IconRefresh, i18n.T("t_logs_err_boundary_retry")) && onRetry != nil {
				onRetry()
			}
			if RenderPillButton(c, p, "crash-logs", IconFile, i18n.T("t_logs_err_boundary_open"), false) && onOpenLogs != nil {
				onOpenLogs()
			}
		})
	})
}
