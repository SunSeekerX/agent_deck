package ui

import (
	"strings"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"
)

type sshInputTarget struct {
	tab     *sshTerminalTab
	session *termemu.Session
	history string
}

type sshInputContext struct {
	command   string
	verified  bool
	sensitive bool
}

func inspectSSHInputTarget(target sshInputTarget) sshInputContext {
	target.session.ScrollToBottom()
	snap := target.session.Snapshot()
	prompt, screen, hasPrompt := extractTerminalPromptAndCommand(snap)
	rowPrompt := false
	if snap.CursorY >= 0 && snap.CursorY < len(snap.Lines) {
		line, _ := buildLineTextWithColMap(snap.Lines[snap.CursorY].Cells)
		prefix, _, ok := splitShellPromptPrefix(line)
		rowPrompt = ok && strings.TrimSpace(prefix) != ">"
	}
	if prompt == "" && snap.CursorY >= 0 && snap.CursorY < len(snap.Lines) {
		line, _ := buildLineTextWithColMap(snap.Lines[snap.CursorY].Cells)
		if prefix, _, ok := splitShellPromptPrefix(line); ok {
			prompt = prefix
		} else {
			prompt = line
		}
	}
	tab := target.tab
	return sshInputContext{
		command:   screen,
		sensitive: !rowPrompt && isSensitiveTerminalPrompt(prompt),
		verified: !snap.AltScreen && hasPrompt && rowPrompt && !tab.inputLineDirty &&
			(tab.inputLineBuf == "" || strings.TrimRight(tab.inputLineBuf, " \t") == strings.TrimRight(screen, " \t")),
	}
}

func isTerminalSubmission(key uv.KeyPressEvent) bool {
	return key.Code == vt.KeyEnter || key.Mod&vt.ModCtrl != 0 && (key.Code == 'm' || key.Code == 'j')
}

func (a *Module) captureSSHInputTargets(source *sshTerminalTab, broadcast, typing bool) []sshInputTarget {
	var tabs []*sshTerminalTab
	if broadcast && typing {
		tabs = a.broadcastTargets(source)
	} else if broadcast {
		for id, tab := range a.sshWS.tabs {
			if !tab.BroadcastMuted && (a.sshWS.broadcastAll || a.sshWS.broadcastMembers[id]) {
				tabs = append(tabs, tab)
			}
		}
	} else if source != nil {
		tabs = []*sshTerminalTab{source}
	}
	var targets []sshInputTarget
	for _, tab := range tabs {
		if tab.session != nil && !tab.UserClosed && !tab.session.IsExited() {
			targets = append(targets, sshInputTarget{tab: tab, session: tab.session})
		}
	}
	return targets
}

func (a *Module) sshInputTargetValid(target sshInputTarget) bool {
	return a.sshWS != nil && target.tab != nil && a.sshWS.tabs[target.tab.ID] == target.tab &&
		!target.tab.UserClosed && target.tab.session == target.session && target.session != nil && !target.session.IsExited()
}

func (a *Module) guardTerminalSubmission(source *sshTerminalTab, key uv.KeyPressEvent) bool {
	if a.sshWS == nil {
		return false
	}
	broadcast := a.sshWS.broadcastEnabled
	targets := a.captureSSHInputTargets(source, broadcast, true)
	unknown := false
	var matched sshcore.DangerRuleMatch
	preview := ""
	for _, target := range targets {
		tab := target.tab
		if !a.shouldGuardDangerousCommand(tab, broadcast) {
			continue
		}
		state := inspectSSHInputTarget(target)
		if state.sensitive {
			continue
		}
		if !state.verified {
			unknown = true
			continue
		}
		if match, dangerous := sshcore.DetectDangerousCommand(state.command); dangerous && matched.RuleID == "" {
			if isSensitiveCommandText(state.command) {
				unknown = true
				continue
			}
			matched = match
			preview = strings.TrimSpace(state.command)
		}
	}
	if !unknown && matched.RuleID == "" {
		return false
	}
	if unknown {
		preview = ""
		matched = sshcore.DangerRuleMatch{}
	}
	a.openDangerGuardModal(preview, matched, source, broadcast, true, true)
	m := &a.sshWS.dangerModal
	m.Unverified = unknown
	m.SubmitKey = key
	m.Targets = targets
	return true
}

func (a *Module) pasteTerminalText(source *sshTerminalTab, text string) {
	a.touchSSHVaultActivity()
	if !strings.ContainsAny(text, "\r\n") {
		a.dispatchTerminalPaste(source, text)
		return
	}
	broadcast := a.sshWS.broadcastEnabled
	targets := a.captureSSHInputTargets(source, broadcast, true)
	unknown := false
	var matched sshcore.DangerRuleMatch
	for _, target := range targets {
		if !a.shouldGuardDangerousCommand(target.tab, broadcast) {
			continue
		}
		state := inspectSSHInputTarget(target)
		if state.sensitive {
			continue
		}
		if !state.verified || isSensitiveCommandText(text) || hasSSHInputControls(text) {
			unknown = true
			continue
		}
		if match, hit := sshcore.DetectDangerousCommand(state.command + text); hit && matched.RuleID == "" {
			matched = match
		}
	}
	if unknown || matched.RuleID != "" {
		preview := strings.TrimSpace(text)
		if unknown {
			preview, matched = "", sshcore.DangerRuleMatch{}
		}
		a.openDangerGuardModal(preview, matched, source, broadcast, false, false)
		m := &a.sshWS.dangerModal
		m.Unverified, m.Paste, m.Payload, m.Targets = unknown, true, text, targets
		return
	}
	a.dispatchTerminalPaste(source, text)
}

func hasSSHInputControls(text string) bool {
	for _, ch := range text {
		if ch == 0x7f || ch < 0x20 && ch != '\n' && ch != '\r' && ch != '\t' {
			return true
		}
	}
	return false
}

func (a *Module) sendSSHCommand(source *sshTerminalTab, command string, autoEnter, broadcast bool) bool {
	a.touchSSHVaultActivity()
	targets := a.captureSSHInputTargets(source, broadcast, false)
	if len(targets) == 0 {
		a.pushToast(i18n.T("t_ssh_toast_no_active_terminal"), i18n.T("t_ssh_toast_no_active_terminal_desc"), "warning")
		return false
	}
	maySubmit := autoEnter || strings.ContainsAny(command, "\r\n")
	unknown := false
	var matched sshcore.DangerRuleMatch
	preview := ""
	for i, target := range targets {
		state := inspectSSHInputTarget(target)
		if state.sensitive {
			continue
		}
		combined := state.command + command
		if state.verified && autoEnter && !isSensitiveCommandText(combined) && !hasSSHInputControls(combined) {
			targets[i].history = combined
		}
		if !a.shouldGuardDangerousCommand(target.tab, broadcast) {
			continue
		}
		if !state.verified {
			combined = command
			if maySubmit {
				unknown = true
			}
		}
		if maySubmit && hasSSHInputControls(command) {
			unknown = true
		}
		if match, hit := sshcore.DetectDangerousCommand(combined); hit {
			if !state.verified || isSensitiveCommandText(combined) {
				unknown = true
			} else if matched.RuleID == "" {
				matched, preview = match, strings.TrimSpace(combined)
			}
		}
	}
	if unknown || matched.RuleID != "" {
		if unknown {
			preview, matched = "", sshcore.DangerRuleMatch{}
		}
		a.openDangerGuardModal(preview, matched, source, broadcast, autoEnter, false)
		m := &a.sshWS.dangerModal
		m.Payload, m.Targets, m.Unverified = command, targets, unknown
		return true
	}
	for _, target := range targets {
		a.deliverSSHCommand(target, command, autoEnter, true)
	}
	if broadcast {
		a.pushToast(i18n.T("t_ssh_toast_broadcast_sent"), i18n.Tn("t_ssh_toast_broadcast_sent_desc", len(targets), nil), "info")
	}
	return true
}

func (a *Module) deliverSSHCommand(target sshInputTarget, command string, autoEnter, record bool) {
	payload := command
	if autoEnter {
		payload += "\r"
		target.tab.inputLineBuf, target.tab.inputLineDirty = "", false
	} else {
		trackSSHInputText(target.tab, command)
	}
	_ = target.session.SendRaw([]byte(payload))
	if record && target.history != "" {
		a.recordSSHCommandHistory(target.tab, target.history)
	}
}

func trackSSHInputText(tab *sshTerminalTab, text string) {
	if strings.ContainsAny(text, "\r\n") || len(tab.inputLineBuf)+len(text) > 4096 {
		tab.inputLineBuf = ""
		tab.inputLineDirty = true
		return
	}
	tab.inputLineBuf += text
}

func (a *Module) trackSSHInputKey(source *sshTerminalTab, ev ui.InputEvent) {
	for _, tab := range a.broadcastTargets(source) {
		ctrl, alt := ev.Mods&ui.Ctrl != 0, ev.Mods&ui.Alt != 0
		switch {
		case ctrl && ev.Key == ui.KeyC:
			tab.inputLineBuf, tab.inputLineDirty = "", false
		case ctrl && ev.Key == ui.KeyL:
		case ev.Key == ui.KeyBackspace && !ctrl && !alt && !tab.inputLineDirty:
			if runes := []rune(tab.inputLineBuf); len(runes) > 0 {
				tab.inputLineBuf = string(runes[:len(runes)-1])
			} else {
				tab.inputLineDirty = true
			}
		case ctrl || alt || ev.Key == ui.KeyLeft || ev.Key == ui.KeyRight || ev.Key == ui.KeyUp || ev.Key == ui.KeyDown ||
			ev.Key == ui.KeyHome || ev.Key == ui.KeyEnd || ev.Key == ui.KeyTab || ev.Key == ui.KeyDelete || ev.Key == ui.KeyBackspace || ev.Key == ui.KeyEscape:
			tab.inputLineDirty = true
		}
	}
}
