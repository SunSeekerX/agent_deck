package ui

import (
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/terminal/emu"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
)

type sshWebLink struct {
	target     string
	start, end int
}

// hitCell clamps a selection drag to the grid. A timestamp or margin is
// outside the text and must not open a link in the first or last column.
func (w *terminalWidgetState) insideTextGrid(x, y float32) bool {
	left := termPadX + w.timestampPrefixWidth(w.lastSnap)
	return x >= left && y >= termPadY && x < left+float32(w.lastSnap.Cols)*w.cellW && y < termPadY+float32(w.lastSnap.Rows)*w.cellH
}

// 远端输出只允许打开网页。OSC 8 优先，禁止把不支持的协议显示文字再解释为网址。
func sshWebLinkAt(snap termemu.FrameSnapshot, pos termCellPos) sshWebLink {
	row := pos.line - (snap.ScrollbackLen - snap.ScrollOffset)
	if row < 0 || row >= len(snap.Lines) {
		return sshWebLink{}
	}
	cells := snap.Lines[row].Cells
	if pos.col < 0 || pos.col >= len(cells) {
		return sshWebLink{}
	}
	if pos.col > 0 && cells[pos.col].Width == 0 && cells[pos.col-1].Width == 2 {
		pos.col--
	}
	target := cells[pos.col].LinkURL
	start, end := pos.col, pos.col+1
	if target != "" {
		for start > 0 && cells[start-1].LinkURL == target {
			start--
		}
		for end < len(cells) && cells[end].LinkURL == target {
			end++
		}
	} else {
		text := make([]rune, 0, len(cells))
		cols := make([]int, 0, len(cells))
		for col, cell := range cells {
			if cell.Width == 0 {
				continue
			}
			s := cell.Text
			if s == "" {
				s = " "
			}
			for _, r := range s {
				text = append(text, r)
				cols = append(cols, col)
			}
		}
		target, start, end = termkit.PrintedURLAt(text, cols, pos.col)
	}
	scheme, _, ok := strings.Cut(target, "://")
	if !ok || !strings.EqualFold(scheme, "https") && !strings.EqualFold(scheme, "http") {
		return sshWebLink{}
	}
	return sshWebLink{target, start, end}
}

func (a *Module) openSSHWebLink(target string) {
	val := termkit.ValidateTerminalLink(target, a.hostConfig().Terminal.EffectiveSafeURISchemes(), "")
	if val.Risk == termkit.LinkBlocked || val.Scheme != "http" && val.Scheme != "https" {
		a.pushToast(i18n.T("t_term_link_confirm_title"), i18n.T("t_term_link_blocked_unsafe"), "warning")
		return
	}
	open := func() {
		if a.disableDesktop() {
			a.pushToast(i18n.T("t_ssh_toast_url_opened"), val.Normalized, "info")
			return
		}
		go func() {
			err := registry.OpenURL(val.Normalized)
			a.updateUI(func() {
				if err != nil {
					a.pushToast(i18n.T("t_ssh_sftp_op_failed"), err.Error(), "error")
					return
				}
				a.pushToast(i18n.T("t_ssh_toast_url_opened"), val.Normalized, "info")
			})
		}()
	}
	if val.Risk == termkit.LinkNeedsConfirm || val.IDNWarning != "" {
		msg := i18n.Tf("t_term_link_confirm_scheme", i18n.Args{"scheme": val.Scheme, "target": val.Normalized})
		if val.IDNWarning != "" {
			msg = i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": val.IDNWarning})
		}
		a.confirm(host.ConfirmSpec{Title: i18n.T("t_term_link_confirm_title"), Message: msg, Details: val.Normalized, ConfirmLabel: i18n.T("t_term_link_btn_open"), Danger: true, OnConfirm: open})
		return
	}
	open()
}
