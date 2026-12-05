package ui

import (
	"strings"

	"agent_deck/internal/core/host"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
)

func (m *Module) confirmCompatibleWindowsShell(prof termkit.Profile, dir string, launch func(string)) bool {
	if strings.HasPrefix(dir, "/") {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.Tf("t_codews_unc_unknown_distro", i18n.Args{"path": dir}), "error")
		return true
	}
	if !strings.HasPrefix(dir, `\\`) || termkit.SupportsUNCWorkingDir(prof) {
		return false
	}
	message := i18n.Tf("t_codews_unc_shell_message", i18n.Args{"path": dir, "shell": prof.Name})
	for _, compatible := range m.workspaceAvailableWinProfiles() {
		if termkit.SupportsUNCWorkingDir(compatible) {
			id := compatible.ID
			m.confirm(host.ConfirmSpec{
				Title:        i18n.T("t_terminal_toast_new_failed"),
				Message:      message,
				ConfirmLabel: i18n.Tf("t_codews_unc_use_shell", i18n.Args{"shell": compatible.Name}),
				OnConfirm:    func() { launch(id) },
			})
			return true
		}
	}
	m.toast(i18n.T("t_terminal_toast_new_failed"), message, "error")
	return true
}
