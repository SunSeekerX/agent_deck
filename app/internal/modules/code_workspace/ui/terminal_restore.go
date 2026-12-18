package ui

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
)

func workspaceProfileHash(profile termkit.Profile) string {
	// Changing a profile's arguments may change the target user, shell or startup program.
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q", []string{profile.ID, profile.Kind, profile.Program, profile.CommandLine, profile.StartingDir, profile.Distro, profile.User, fmt.Sprint(profile.Elevate), strings.Join(profile.Args, "\x00")}))))
}

func paneRestoreTarget(p *embeddedTermPane) string {
	if p.Spec.IsWSL || isWSLTermProfile(p.Profile) {
		if distro := firstNonEmpty(p.Spec.Distro, p.Profile.Distro, p.Env.Distro); distro != "" {
			return "wsl:" + distro
		}
		return "wsl"
	}
	return "win"
}

func captureWorkspaceLaunch(p *embeddedTermPane, content bool) (*codews.WorkspacePaneLaunch, string) {
	opts := p.LaunchOpts
	state := codews.WorkspacePaneLaunch{
		ProfileHash: workspaceProfileHash(p.Profile), Target: paneRestoreTarget(p), User: p.Profile.User, Running: p.Running && !p.Exited,
		Elevated: p.Elevated, SanitizeEnv: opts.SanitizeEnv, SanitizeAgentID: opts.SanitizeAgentID,
		StrictWorkDir: opts.StrictWorkDir, ExitOnComplete: opts.ExitOnComplete, ShellScrub: opts.ShellScrub,
	}
	if p.LazyPending && p.LazyLaunch != nil {
		state = *p.LazyLaunch
	}
	state.ManualOnly = state.ManualOnly || p.ManualStartOnly || !state.Running || p.Elevated || len(p.ExtraEnv) > 0
	command := p.Command
	if command != "" && (!content || state.Elevated || p.Elevated || termkit.IsSensitiveCommand(command) || len(p.ExtraEnv) > 0) {
		state.ManualOnly = true
		command = ""
	}
	return &state, command
}

func safeWorkspaceTerminalTitle(title, cmd string) string {
	if (cmd != "" && strings.Contains(title, cmd)) || termkit.IsSensitiveCommand(title) {
		return ""
	}
	return title
}

func safeWorkspaceTerminalAutoTitle(title, cmd string) string {
	t := safeWorkspaceTerminalTitle(title, cmd)
	if t == "" {
		return ""
	}
	cleaned, _ := termkit.StripElevatedTitlePrefixes(t, i18n.T("t_terminal_admin_prefix"))
	return cleaned
}

func sanitizeWorkspaceTerminal(rec *codews.PersistedWorkspaceTerm, content bool) {
	filter := func(command, title *string, tail, history *[]string, launch **codews.WorkspacePaneLaunch, elevated bool) {
		if *launch != nil {
			elevated = elevated || (*launch).Elevated
		}
		*title = safeWorkspaceTerminalAutoTitle(*title, *command)
		sensitive := *command != "" && termkit.IsSensitiveCommand(*command)
		if !content || elevated || sensitive {
			if *command != "" || elevated {
				var state codews.WorkspacePaneLaunch
				if *launch != nil {
					state = **launch
				}
				state.ManualOnly = true
				state.Elevated = elevated
				*launch = &state
			}
			*command = ""
			*tail = nil
		}
		if !content || elevated {
			*history = nil
		}
	}
	rec.CustomTitle = safeWorkspaceTerminalTitle(rec.CustomTitle, rec.Command)
	filter(&rec.Command, &rec.Title, &rec.RestoredTail, &rec.RecentCommands, &rec.Launch, false)
	rec.Panes = append([]codews.PersistedWorkspacePane(nil), rec.Panes...)
	for i := range rec.Panes {
		p := &rec.Panes[i]
		filter(&p.Command, &p.Title, &p.RestoredTail, &p.RecentCommands, &p.Launch, p.Elevated)
	}
}

func (m *Module) resolveRestoredWorkspaceTarget(profileID, program, target string) string {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	if profileID != "" {
		for _, p := range m.term.Profiles {
			if strings.EqualFold(p.ID, profileID) {
				return "profile:" + p.ID
			}
		}
	}
	if program != "" {
		match := ""
		for _, p := range m.term.Profiles {
			if !strings.EqualFold(filepath.Clean(program), filepath.Clean(p.Program)) || p.Elevate {
				continue
			}
			if isWSLTermProfile(p) {
				if !strings.EqualFold(target, "wsl:"+p.Distro) {
					continue
				}
			} else if strings.HasPrefix(strings.ToLower(target), "wsl") {
				continue
			}
			if match != "" {
				return target
			}
			match = "profile:" + p.ID
		}
		if match != "" {
			return match
		}
	}
	return target
}

func (m *Module) restoredWorkspacePane(saved codews.PersistedWorkspacePane, target string, now time.Time) *embeddedTermPane {
	state := saved.Launch
	if state != nil && state.Target != "" {
		target = state.Target
	}
	chosen := m.resolveRestoredWorkspaceTarget(saved.ProfileID, saved.Program, target)
	prof, isWSL, env, err := m.workspaceResolveTerminalTarget(chosen)
	missing := err != nil
	if missing {
		prof = termkit.Profile{ID: saved.ProfileID, Program: saved.Program, Name: firstNonEmpty(saved.ProfileID, target)}
		if strings.HasPrefix(strings.ToLower(target), "wsl:") {
			prof.Kind = "wsl"
			prof.Distro = target[4:]
			isWSL = true
			env = envscan.Environment{Kind: envscan.KindWSL, Distro: prof.Distro}
		}
	}
	matches := !missing && (saved.ProfileID == "" || strings.EqualFold(prof.ID, saved.ProfileID)) && (saved.Program == "" || strings.EqualFold(filepath.Clean(prof.Program), filepath.Clean(saved.Program)))
	if (state != nil || saved.ProfileID == "") && target != "" {
		if isWSL {
			matches = matches && strings.EqualFold(target, "wsl:"+prof.Distro) && prof.Distro != ""
		} else {
			matches = matches && !strings.HasPrefix(strings.ToLower(target), "wsl")
		}
	}
	if d, _, ok := envscan.ToWSLUnixPath(saved.WorkDir); ok && isWSL && !strings.EqualFold(d, prof.Distro) {
		matches = false
		missing = true
	}
	opts := termkit.LaunchOptions{SanitizeEnv: m.cfg().Terminal.DefaultSanitizedEnv}
	manual := saved.Command != "" || saved.Elevated
	if state != nil {
		matches = matches && state.ProfileHash == workspaceProfileHash(prof) && state.User == prof.User
		manual = state.ManualOnly || !state.Running || state.Elevated || saved.Elevated
		opts.SanitizeEnv = opts.SanitizeEnv || state.SanitizeEnv
		opts.SanitizeAgentID = state.SanitizeAgentID
		opts.StrictWorkDir = state.StrictWorkDir
		opts.ExitOnComplete = state.ExitOnComplete
		opts.ShellScrub = state.ShellScrub
		saved.Elevated = saved.Elevated || state.Elevated
	}
	if saved.Command != "" {
		opts.StrictWorkDir = true
	}
	if !matches || m.isPaneElevated(prof.Elevate) != saved.Elevated && (state != nil || saved.Command != "") {
		manual = true
		saved.RecentCommands = nil
		saved.RestoredTail = nil
		saved.Command = ""
	}
	if saved.Command != "" && (saved.WorkDir == "" || isWSL && prof.Distro == "") {
		manual = true
	}
	p := m.buildLazyWorkspacePane(prof, isWSL, env, saved.WorkDir, saved.Command, saved.Title, saved.Elevated, saved.RestoredTail, saved.RecentCommands, now, opts)
	p.LazyLaunch = state
	p.ManualStartOnly = manual || p.Elevated && (saved.Elevated || saved.Command != "")
	p.MissingProfile = missing
	return p
}

func (m *Module) canMaterializeWorkspacePane(p *embeddedTermPane) bool {
	if p.MissingProfile {
		m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.Tf("t_codews_err_missing_profile", i18n.Args{"name": p.Profile.Name}), "warning")
		return false
	}
	if p.LazyLaunch != nil && (p.Command != "" || len(p.LazyHistory) > 0) {
		live, ok := m.findTerminalProfile(p.Profile.ID)
		if !ok || p.LazyLaunch.ProfileHash != workspaceProfileHash(live) {
			m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.Tf("t_codews_err_missing_profile", i18n.Args{"name": p.Profile.Name}), "warning")
			return false
		}
	}
	return true
}

func (m *Module) materializeRestorablePanes(sess *embeddedTermSession) bool {
	if sess == nil || sess.ManualStartOnly {
		return false
	}
	started := false
	for _, p := range sess.Panes {
		if p != nil && p.LazyPending && !p.ManualStartOnly && m.materializeLazyPane(sess, p) {
			started = true
		}
	}
	return started
}
