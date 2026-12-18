package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type builtinSlashSpec struct {
	name      string
	desc      func() string
	icon      *ui.SVG
	takesArgs bool
	allowBusy bool
}

type slashEntry struct {
	name      string
	desc      string
	source    string
	icon      *ui.SVG
	takesArgs bool
	allowBusy bool
	isSkill   bool
	skill     assistant.SkillRef
}

func builtinSlashCommands() []builtinSlashSpec {
	return []builtinSlashSpec{
		{name: "new", desc: func() string { return tr("slash_new") }, icon: uikit.IconPlus},
		{name: "compact", desc: func() string { return tr("slash_compact") }, icon: uikit.IconBroom},
		{name: "clear", desc: func() string { return tr("slash_clear") }, icon: uikit.IconEraser, allowBusy: true},
		{name: "yolo", desc: func() string { return tr("slash_yolo") }, icon: uikit.IconBolt, allowBusy: true},
		{name: "confirm", desc: func() string { return tr("slash_confirm") }, icon: uikit.IconShield, allowBusy: true},
		{name: "safe", desc: func() string { return tr("slash_safe") }, icon: uikit.IconShield, allowBusy: true},
		{name: "plan", desc: func() string { return tr("dsh_slash_plan") }, icon: uikit.IconRules, allowBusy: true},
		{name: "todo", desc: func() string { return tr("dsh_slash_todo") }, icon: uikit.IconList, allowBusy: true},
		{name: "memory", desc: func() string { return tr("dsh_slash_memory") }, icon: uikit.IconBook, allowBusy: true},
		{name: "mcp", desc: func() string { return tr("dsh_slash_mcp") }, icon: uikit.IconMCP, allowBusy: true},
		{name: "context", desc: func() string { return tr("dsh_slash_context") }, icon: uikit.IconLayers, allowBusy: true},
		{name: "fork", desc: func() string { return tr("dsh_slash_fork") }, icon: uikit.IconGitBranch},
		{name: "rewind", desc: func() string { return tr("dsh_slash_rewind") }, icon: uikit.IconHistory},
		{name: "btw", desc: func() string { return tr("dsh_slash_btw") }, icon: uikit.IconSparkle, takesArgs: true, allowBusy: true},
		{name: "model", desc: func() string { return tr("slash_model") }, icon: uikit.IconSliders, allowBusy: true},
		{name: "workdir", desc: func() string { return tr("slash_workdir") }, icon: uikit.IconFolder, allowBusy: true},
		{name: "tools", desc: func() string { return tr("slash_tools") }, icon: uikit.IconPackage, allowBusy: true},
		{name: "settings", desc: func() string { return tr("slash_settings") }, icon: uikit.IconSettings, allowBusy: true},
		{name: "schedule", desc: func() string { return tr("slash_schedule") }, icon: uikit.IconClock, allowBusy: true},
		{name: "export", desc: func() string { return tr("slash_export") }, icon: uikit.IconDownload},
		{name: "help", desc: func() string { return tr("slash_help") }, icon: uikit.IconInfo, allowBusy: true},
	}
}

func slashPaletteQuery(text string) (string, bool) {
	if !strings.HasPrefix(text, "/") {
		return "", false
	}
	if strings.ContainsAny(text, " \t\r\n") {
		return "", false
	}
	return strings.ToLower(strings.TrimPrefix(text, "/")), true
}

func extractAtMention(text string) (prefix, query string, ok bool) {
	idx := strings.LastIndexByte(text, '@')
	if idx < 0 {
		return "", "", false
	}
	if idx > 0 {
		prev := text[idx-1]
		if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' {
			return "", "", false
		}
	}
	q := text[idx+1:]
	if strings.ContainsAny(q, " \t\r\n") {
		return "", "", false
	}
	return text[:idx], q, true
}

func (m *Module) refreshSkillsAsync(workDir string) {
	wd := strings.TrimSpace(workDir)
	m.skillsSerial++
	serial := m.skillsSerial
	rt := m.rt
	if rt == nil {
		return
	}
	started := m.background(func(ctx context.Context) {
		found := rt.SkillsForWorkDir(wd)
		if ctx.Err() != nil {
			return
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || serial != m.skillsSerial {
				return
			}
			m.cachedSkills = found
			m.cachedSkillsWorkDir = wd
			m.skillsLoaded = true
			m.paletteRev.Bump()
			m.headerRev.Bump()
		})
	})
	if !started {
		// Demo mode without background lifecycle: stay zero-I/O on UI thread.
		m.cachedSkillsWorkDir = wd
		m.skillsLoaded = true
	}
}

func (m *Module) ensureSkillsLoaded() {
	wd := strings.TrimSpace(m.chatDraft.WorkDir)
	if !m.skillsLoaded || m.cachedSkillsWorkDir != wd {
		m.refreshSkillsAsync(wd)
	}
}

func (m *Module) refreshWorkspaceFilesAsync(workDir string) {
	wd := strings.TrimSpace(workDir)
	if wd == "" {
		return
	}
	if m.globLoading && m.cachedGlobDir == wd {
		return
	}
	m.globSerial++
	serial := m.globSerial
	m.globLoading = true
	m.cachedGlobDir = wd

	started := m.background(func(ctx context.Context) {
		globCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		files, err := assistant.GlobFiles(globCtx, wd, "**/*", 200)
		cancel()
		if ctx.Err() != nil {
			return
		}
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || serial != m.globSerial {
				return
			}
			m.globLoading = false
			if err == nil {
				m.cachedGlobDir = wd
				m.cachedGlobAt = time.Now()
				m.cachedGlobFiles = files
				m.paletteRev.Bump()
			}
		})
	})
	if !started {
		m.globLoading = false
	}
}

func (m *Module) ensureWorkspaceFilesLoaded() {
	wd := strings.TrimSpace(m.chatDraft.WorkDir)
	if wd == "" {
		return
	}
	if m.cachedGlobDir != wd || time.Since(m.cachedGlobAt) > 15*time.Second {
		m.refreshWorkspaceFilesAsync(wd)
	}
}

func (m *Module) slashMatches(query string) []slashEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	var builtinPrefix, builtinSub []slashEntry
	for _, cmd := range builtinSlashCommands() {
		d := cmd.desc()
		e := slashEntry{
			name:      cmd.name,
			desc:      d,
			icon:      cmd.icon,
			takesArgs: cmd.takesArgs,
			allowBusy: cmd.allowBusy,
		}
		if q == "" || strings.HasPrefix(cmd.name, q) {
			builtinPrefix = append(builtinPrefix, e)
		} else if strings.Contains(cmd.name, q) || strings.Contains(strings.ToLower(d), q) {
			builtinSub = append(builtinSub, e)
		}
	}

	var skillPrefix, skillSub []slashEntry
	for _, sk := range m.cachedSkills {
		slug := strings.ToLower(strings.TrimSpace(sk.Slug))
		if slug == "" {
			continue
		}
		e := slashEntry{
			name:    slug,
			desc:    firstNonEmpty(sk.Description, sk.Name),
			source:  sk.Source,
			icon:    uikit.IconSparkle,
			isSkill: true,
			skill:   sk,
		}
		if q == "" || strings.HasPrefix(slug, q) {
			skillPrefix = append(skillPrefix, e)
		} else if strings.Contains(slug, q) || strings.Contains(strings.ToLower(sk.Name), q) || strings.Contains(strings.ToLower(sk.Description), q) {
			skillSub = append(skillSub, e)
		}
	}

	out := make([]slashEntry, 0, len(builtinPrefix)+len(builtinSub)+len(skillPrefix)+len(skillSub))
	out = append(out, builtinPrefix...)
	out = append(out, builtinSub...)
	out = append(out, skillPrefix...)
	out = append(out, skillSub...)
	return out
}

func (m *Module) mentionMatches(query string) []string {
	wd := strings.TrimSpace(m.chatDraft.WorkDir)
	if wd == "" || m.cachedGlobDir != wd || len(m.cachedGlobFiles) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var basePrefix, pathSub []string
	for _, rel := range m.cachedGlobFiles {
		lower := strings.ToLower(rel)
		base := strings.ToLower(filepath.Base(rel))
		if q == "" || strings.HasPrefix(base, q) {
			basePrefix = append(basePrefix, rel)
		} else if strings.Contains(lower, q) {
			pathSub = append(pathSub, rel)
		}
	}
	out := make([]string, 0, min(10, len(basePrefix)+len(pathSub)))
	for _, f := range basePrefix {
		out = append(out, f)
		if len(out) >= 10 {
			return out
		}
	}
	for _, f := range pathSub {
		out = append(out, f)
		if len(out) >= 10 {
			return out
		}
	}
	return out
}

func (m *Module) onComposerTextChanged(next string) {
	prev := m.chatDraft.Instruction
	m.chatDraft.Instruction = next
	if prev == next {
		return
	}

	_, prevSlash := slashPaletteQuery(prev)
	_, nextSlash := slashPaletteQuery(next)
	_, _, prevAt := extractAtMention(prev)
	_, _, nextAt := extractAtMention(next)

	if nextSlash {
		m.slashDismissed = false
		m.slashSelIdx = 0
		m.ensureSkillsLoaded()
	} else {
		m.slashDismissed = false
	}
	if nextAt && strings.TrimSpace(m.chatDraft.WorkDir) != "" {
		m.mentionDismissed = false
		m.mentionSelIdx = 0
		m.ensureWorkspaceFilesLoaded()
	} else {
		m.mentionDismissed = false
	}

	if prevSlash || nextSlash || prevAt || nextAt {
		m.paletteRev.Bump()
	}
}

func (m *Module) applyMention(relPath string) {
	prefix, _, ok := extractAtMention(m.chatDraft.Instruction)
	if !ok {
		return
	}
	wd := strings.TrimSpace(m.chatDraft.WorkDir)
	uikit.BatchUI(func() {
		m.chatDraft.Instruction = prefix + "@" + relPath + " "
		if wd != "" {
			full := filepath.Clean(filepath.Join(wd, filepath.FromSlash(relPath)))
			if !slices.Contains(m.chatDraft.Paths, full) {
				m.chatDraft.Paths = append(m.chatDraft.Paths, full)
				m.syncDraftArtifactRefs()
			}
		}
		m.mentionSelIdx = 0
		m.mentionDismissed = false
		m.composerRev.Bump()
		m.paletteRev.Bump()
	})
	if m.composerFocus != nil {
		m.composerFocus()
	}
}

func (m *Module) handleComposerKey(k ui.TextKey, composing bool) bool {
	if composing {
		return false
	}
	text := k.Text()
	m.chatDraft.Instruction = text

	// 1. Slash command palette keyboard navigation.
	if q, ok := slashPaletteQuery(text); ok && !m.slashDismissed {
		items := m.slashMatches(q)
		switch k.Key {
		case ui.KeyEscape:
			m.slashDismissed = true
			m.paletteRev.Bump()
			return true
		case ui.KeyUp:
			if len(items) > 0 {
				m.slashSelIdx = (m.slashSelIdx - 1 + len(items)) % len(items)
				m.paletteRev.Bump()
			}
			return true
		case ui.KeyDown:
			if len(items) > 0 {
				m.slashSelIdx = (m.slashSelIdx + 1) % len(items)
				m.paletteRev.Bump()
			}
			return true
		case ui.KeyTab:
			if len(items) > 0 {
				idx := clampIndex(m.slashSelIdx, len(items))
				uikit.BatchUI(func() {
					m.chatDraft.Instruction = "/" + items[idx].name + " "
					m.slashSelIdx = 0
					m.composerRev.Bump()
					m.paletteRev.Bump()
				})
			}
			return true
		case ui.KeyEnter:
			if k.Mods == 0 {
				if len(items) > 0 {
					idx := clampIndex(m.slashSelIdx, len(items))
					m.runSlashItem(items[idx])
				} else {
					m.slashDismissed = true
					m.paletteRev.Bump()
				}
				return true
			}
		}
	}

	// 2. @ File mention autocomplete keyboard navigation.
	if _, mq, ok := extractAtMention(text); ok && !m.mentionDismissed && strings.TrimSpace(m.chatDraft.WorkDir) != "" {
		files := m.mentionMatches(mq)
		switch k.Key {
		case ui.KeyEscape:
			m.mentionDismissed = true
			m.paletteRev.Bump()
			return true
		case ui.KeyUp:
			if len(files) > 0 {
				m.mentionSelIdx = (m.mentionSelIdx - 1 + len(files)) % len(files)
				m.paletteRev.Bump()
			}
			return true
		case ui.KeyDown:
			if len(files) > 0 {
				m.mentionSelIdx = (m.mentionSelIdx + 1) % len(files)
				m.paletteRev.Bump()
			}
			return true
		case ui.KeyTab:
			if len(files) > 0 {
				idx := clampIndex(m.mentionSelIdx, len(files))
				m.applyMention(files[idx])
			}
			return true
		case ui.KeyEnter:
			if k.Mods == 0 && len(files) > 0 {
				idx := clampIndex(m.mentionSelIdx, len(files))
				m.applyMention(files[idx])
				return true
			}
		}
	}

	// 3. Send / Slash Execution / Mid-flight Steer on Enter (honoring SendKey preference).
	if k.Key != ui.KeyEnter {
		return false
	}
	if m.effectiveSendKey() == assistant.SendKeyCtrlEnter {
		if k.Mods != ui.Ctrl && k.Mods != ui.Cmd {
			return false
		}
	} else {
		if k.Mods != 0 {
			return false
		}
	}

	if m.tryExecuteSlashCommand(text) {
		return true
	}
	if m.currentChat().Last().Reply.Phase.Busy() {
		if strings.TrimSpace(text) != "" {
			m.steerCurrentChat(text)
		}
		return true
	}
	m.sendChat(m.chatDraft)
	return true
}

func clampIndex(idx, n int) int {
	if n <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func (m *Module) runSlashItem(item slashEntry) {
	if item.isSkill {
		sk := item.skill
		uikit.BatchUI(func() {
			m.activeSkill = &sk
			m.chatDraft.Instruction = ""
			m.slashSelIdx = 0
			m.slashDismissed = false
			m.composerRev.Bump()
			m.paletteRev.Bump()
		})
		if m.composerFocus != nil {
			m.composerFocus()
		}
		return
	}

	if item.takesArgs {
		uikit.BatchUI(func() {
			m.chatDraft.Instruction = "/" + item.name + " "
			m.slashSelIdx = 0
			m.slashDismissed = false
			m.composerRev.Bump()
			m.paletteRev.Bump()
		})
		if m.composerFocus != nil {
			m.composerFocus()
		}
		return
	}

	uikit.BatchUI(func() {
		m.chatDraft.Instruction = ""
		m.slashSelIdx = 0
		m.slashDismissed = false
		m.composerRev.Bump()
		m.paletteRev.Bump()
	})
	m.executeBuiltinSlash(item.name, "")
}

func (m *Module) tryExecuteSlashCommand(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, "\r\n") {
		return false
	}
	cmdToken, args, _ := strings.Cut(trimmed, " ")
	cmdName := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cmdToken), "/"))
	args = strings.TrimSpace(args)
	if cmdName == "" {
		return false
	}

	// Match built-in slash command first.
	for _, spec := range builtinSlashCommands() {
		if spec.name == cmdName {
			if cmdName == "btw" {
				if args == "" {
					uikit.BatchUI(func() {
						m.chatDraft.Instruction = "/btw "
						m.composerRev.Bump()
						m.paletteRev.Bump()
					})
					return true
				}
				uikit.BatchUI(func() {
					m.chatDraft.Instruction = ""
					m.slashDismissed = false
					m.composerRev.Bump()
					m.paletteRev.Bump()
				})
				m.askSideQuestion(args)
				return true
			}
			uikit.BatchUI(func() {
				m.chatDraft.Instruction = ""
				m.slashDismissed = false
				m.composerRev.Bump()
				m.paletteRev.Bump()
			})
			m.executeBuiltinSlash(cmdName, args)
			return true
		}
	}

	// Match installed skill by slug.
	for _, sk := range m.cachedSkills {
		if strings.EqualFold(sk.Slug, cmdName) {
			skill := sk
			uikit.BatchUI(func() {
				m.activeSkill = &skill
				m.chatDraft.Instruction = args
				m.slashDismissed = false
				m.composerRev.Bump()
				m.paletteRev.Bump()
			})
			if args != "" {
				if m.currentChat().Last().Reply.Phase.Busy() {
					m.steerCurrentChat(args)
				} else {
					m.sendChat(m.chatDraft)
				}
			}
			return true
		}
	}

	return false
}

func (m *Module) executeBuiltinSlash(name, args string) {
	switch name {
	case "new":
		m.newChat()
	case "compact":
		m.compactCurrentChat()
	case "clear":
		uikit.BatchUI(func() {
			m.chatDraft.Instruction = ""
			m.chatDraft.Paths = nil
			m.chatDraft.ImagePaths = nil
			m.syncDraftArtifactRefs()
			m.activeSkill = nil
			m.editingTurnID = ""
			m.inlinePanel = ""
			m.composerRev.Bump()
			m.paletteRev.Bump()
		})
	case "yolo":
		m.setPermissionMode(assistant.PermAuto)
	case "confirm":
		m.setPermissionMode(assistant.PermWriteConfirm)
	case "safe":
		m.setPermissionMode(assistant.PermSafe)
	case "plan":
		m.togglePlanMode()
	case "todo":
		uikit.BatchUI(func() {
			m.todoExpanded = !m.todoExpanded
			m.chatRev.Bump()
			m.liveRev.Bump()
		})
	case "memory":
		m.openSettingsDrawerMemory()
	case "mcp":
		uikit.BatchUI(func() {
			if m.inlinePanel == "mcp" {
				m.inlinePanel = ""
			} else {
				m.inlinePanel = "mcp"
			}
			m.paletteRev.Bump()
		})
	case "context":
		m.refreshContextBreakdown()
		uikit.BatchUI(func() {
			if m.inlinePanel == "context" {
				m.inlinePanel = ""
			} else {
				m.inlinePanel = "context"
			}
			m.paletteRev.Bump()
		})
	case "fork":
		if m.threadID != "" {
			m.forkChat(m.threadID, "")
		}
	case "rewind":
		c := m.currentChat()
		if c.ID != "" && len(c.Turns) > 0 {
			lastID := c.Last().Reply.ID
			revertFiles := strings.Contains(strings.ToLower(args), "file")
			m.rewindChat(c.ID, lastID, revertFiles)
		}
	case "model":
		m.openSetupDrawer()
	case "workdir":
		m.pickWorkDir()
	case "tools", "settings":
		m.openSettingsDrawer()
	case "schedule":
		uikit.BatchUI(func() {
			m.hideHistory = false
			m.railTab = 1
			m.railRev.Bump()
		})
	case "export":
		c := m.currentChat()
		if c.ID != "" && len(c.Turns) > 0 {
			m.exportLocal("markdown", c.Title, c.ExportMarkdown(), time.Time{})
		}
	case "help":
		m.ensureSkillsLoaded()
		uikit.BatchUI(func() {
			if m.inlinePanel == "help" {
				m.inlinePanel = ""
			} else {
				m.inlinePanel = "help"
			}
			m.paletteRev.Bump()
		})
	}
}

func (m *Module) setPermissionMode(mode assistant.PermissionMode) {
	uikit.BatchUI(func() {
		m.permMode = mode
		m.settings.PermissionMode = mode
		m.composerRev.Bump()
		m.drawerRev.Bump()
	})
	m.saveSettingsAsync()
	if m.h != nil {
		m.h.Toast(host.ToastSpec{
			Title:       tr("perm_menu"),
			Description: permissionLabel(mode),
			Kind:        "info",
		})
	}
}

func (m *Module) askSideQuestion(question string) {
	q := strings.TrimSpace(question)
	if q == "" {
		return
	}
	if m.chats() == nil {
		m.startChats()
		if m.h != nil {
			m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("not_ready"), Kind: "warning"})
		}
		return
	}
	c := m.currentChat()
	prevEngine := ""
	if c.ID != "" && len(c.Turns) > 0 {
		prevEngine = boundEngineFor(c)
	}
	targetEngine := strings.TrimSpace(m.chatDraft.Engine)
	if targetEngine == "" || m.source(targetEngine).CLI {
		if prevEngine != "" && !m.source(prevEngine).CLI {
			targetEngine = prevEngine
		} else {
			targetEngine = m.defaultModelID()
		}
	}
	tid := c.ID
	if tid != "" && len(c.Turns) > 0 && prevEngine != "" && targetEngine != "" && targetEngine != prevEngine {
		m.confirmModelSwitch(c, prevEngine, targetEngine, func() {
			m.runAskSideQuestion(tid, targetEngine, q, true)
		})
		return
	}
	m.runAskSideQuestion(tid, targetEngine, q, false)
}

func (m *Module) runAskSideQuestion(tid, engineID, q string, allowModelSwitch bool) {
	book := m.chats()
	if book == nil {
		return
	}
	m.btwSerial++
	serial := m.btwSerial
	uikit.BatchUI(func() {
		m.btwOpen = true
		m.btwLoading = true
		m.btwQuestion = q
		m.btwAnswer = ""
		m.btwError = ""
		m.paletteRev.Bump()
	})

	m.background(func(ctx context.Context) {
		ans, err := book.AskSideWithOptions(ctx, tid, engineID, q, allowModelSwitch)
		m.h.UpdateUI(func() {
			if ctx.Err() != nil || serial != m.btwSerial {
				return
			}
			uikit.BatchUI(func() {
				m.btwLoading = false
				if err != nil {
					if f, ok := err.(assistant.Fault); ok {
						if f == assistant.ErrModelChanged {
							m.btwError = tr("model_switch_notice")
						} else {
							m.btwError = tr("error_" + string(f))
						}
					} else {
						m.btwError = tr("error_" + string(assistant.ErrModel))
					}
				} else {
					m.btwAnswer = ans
				}
				m.paletteRev.Bump()
			})
		})
	})
}

func (m *Module) clearActiveSkill() {
	if m.activeSkill == nil {
		return
	}
	uikit.BatchUI(func() {
		m.activeSkill = nil
		m.composerRev.Bump()
	})
}

func (m *Module) renderActiveSkillChip(p uikit.Palette) {
	ui.Show(func() bool {
		m.composerRev.Track()
		return m.activeSkill != nil
	}, func() {
		ui.DynamicOn(func() string {
			m.composerRev.Track()
			if m.activeSkill == nil {
				return ""
			}
			return m.activeSkill.Slug + "|" + m.activeSkill.Name
		}, func(sig string) {
			if sig == "" || m.activeSkill == nil {
				return
			}
			sk := *m.activeSkill
			ui.Row().Key("as_active_skill_chip").Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(6),
			).Children(func() {
				chip := ui.Row().Style(
					s.MinHeight(24),
					s.Padding(2, 6, 2, 9),
					s.Radius(99),
					s.Align(s.Center),
					s.Gap(5),
					s.Background(p.PurpleSoft.Alpha(0.75)),
					s.BorderWidth(1),
					s.BorderColor(p.Purple.Alpha(0.45)),
					s.NoShrink(true),
				)
				if sk.Description != "" {
					chip.Tooltip(sk.Description)
				}
				chip.Children(func() {
					ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.Purple), s.NoShrink(true))
					ui.Text(tr("slash_skill_active")+": /"+sk.Slug).Style(
						s.FontSize(p.FS(11)),
						s.FontWeight(s.Weight(p.FW(600))),
						s.TextColor(p.Purple),
						s.SingleLine(true),
					)
					rmBtn := ui.ButtonBase().Key("as_skill_rm").Label(tr("remove")).Style(
						uikit.SizeAttr(18, 18),
						s.Radius(99),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.DangerSoft)),
					)
					rmBtn.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.Purple))
					})
					rmBtn.OnClick(uikit.Action(m.clearActiveSkill))
				})
			})
		})
	})
}

type composerPopupsKey struct {
	paletteRev uint64
	text       string
	workDir    string
	slashSel   int
	slashDis   bool
	mentionSel int
	mentionDis bool
	btwOpen    bool
	btwLoading bool
	btwLen     int
	btwErr     string
	panel      string
	skillCount int
	globCount  int
}

// renderComposerPopups renders floating Slash Palette, @ Mention Autocomplete,
// /btw Quick Side Answer Card, and inline Inspector cards right above the Composer.
func (m *Module) renderComposerPopups(p uikit.Palette) {
	ui.DynamicOn(func() composerPopupsKey {
		m.paletteRev.Track()
		m.composerRev.Track()
		return composerPopupsKey{
			paletteRev: m.paletteRev.Peek(),
			text:       m.chatDraft.Instruction,
			workDir:    strings.TrimSpace(m.chatDraft.WorkDir),
			slashSel:   m.slashSelIdx,
			slashDis:   m.slashDismissed,
			mentionSel: m.mentionSelIdx,
			mentionDis: m.mentionDismissed,
			btwOpen:    m.btwOpen,
			btwLoading: m.btwLoading,
			btwLen:     len(m.btwAnswer),
			btwErr:     m.btwError,
			panel:      m.inlinePanel,
			skillCount: len(m.cachedSkills),
			globCount:  len(m.cachedGlobFiles),
		}
	}, func(pk composerPopupsKey) {
		slashQ, showSlash := slashPaletteQuery(pk.text)
		showSlash = showSlash && !pk.slashDis

		_, mentionQ, showMention := extractAtMention(pk.text)
		showMention = showMention && !pk.mentionDis && pk.workDir != "" && !showSlash

		if !pk.btwOpen && pk.panel == "" && !showSlash && !showMention {
			return
		}

		ui.Column().Key("as_composer_popups").Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Gap(8),
			s.Padding(0, 0, 8, 0),
			s.NoShrink(true),
		).Children(func() {
			if pk.btwOpen {
				m.renderBtwCard(p)
			}
			if pk.panel != "" {
				m.renderInlineInspectorCard(p)
			}
			if showSlash {
				m.renderSlashPalette(p, slashQ)
			} else if showMention {
				m.renderMentionPalette(p, mentionQ)
			}
		})
	})
}

func (m *Module) renderBtwCard(p uikit.Palette) {
	ui.Column().Key("as_btw_card").Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(10, 12),
		s.Gap(7),
		s.Radius(12),
		s.Background(p.AccentSoft.Alpha(0.32)),
		s.BorderWidth(1),
		s.BorderColor(p.AccentBorder.Alpha(0.55)),
		s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: p.ShadowCard}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
			ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(tr("dsh_btw_title")).Style(
				s.FontSize(p.FS(12)),
				s.FontWeight(s.Weight(p.FW(700))),
				s.TextColor(p.Accent),
				s.SingleLine(true),
			)
			ui.Text(uikit.TruncateText(m.btwQuestion, 56)).Style(
				s.FontSize(p.FS(11.5)),
				s.TextColor(p.TextSecondary),
				s.Grow(1),
				s.MinWidth(0),
				s.SingleLine(true),
			)
			uikit.RenderIconButton(p, "as_btw_close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
				m.btwOpen = false
				m.btwLoading = false
				m.btwSerial++
				m.paletteRev.Bump()
			})
		})

		switch {
		case m.btwLoading:
			ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Padding(2, 0)).Children(func() {
				uikit.RenderLoadingDots("as-btw-load", p.Accent, 3)
				ui.Text(tr("chat_thinking")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			})
		case m.btwError != "":
			ui.Text(m.btwError).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
		case strings.TrimSpace(m.btwAnswer) != "":
			sv := ui.ScrollView().Key("as_btw_scroll").Style(
				s.Width(s.Fill),
				s.MaxHeight(p.FS(200)),
				s.MinHeight(0),
			)
			uikit.AttachResponsiveWheelScroll(sv, nil)
			sv.Children(func() {
				ui.Box().Selectable().Style(s.Width(s.Fill), s.Padding(4, 2)).Children(func() {
					markdown.View(m.btwAnswer, m.markdownOptions(p)).Key("as_btw_md_" + strconv.FormatUint(m.btwSerial, 10))
				})
			})
		}
	})
}

func (m *Module) renderSlashPalette(p uikit.Palette, query string) {
	items := m.slashMatches(query)
	selIdx := clampIndex(m.slashSelIdx, len(items))

	ui.Column().Key("as_slash_palette").Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(12),
		s.Background(p.Card),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: p.ShadowCard}),
		s.Overflow(s.Clip),
	).Children(func() {
		if len(items) == 0 {
			ui.Box().Style(s.Width(s.Fill), s.Padding(12, 14)).Children(func() {
				ui.Text(tr("slash_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			})
		} else {
			sv := ui.ScrollView().Key("as_slash_scroll").Style(
				s.Width(s.Fill),
				s.MaxHeight(p.FS(260)),
				s.MinHeight(0),
			)
			uikit.AttachResponsiveWheelScroll(sv, nil)
			sv.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(6, 6), s.Gap(2)).Children(func() {
					shownBuiltinHdr := false
					shownSkillHdr := false
					for i, entry := range items {
						idx := i
						item := entry
						if !item.isSkill && !shownBuiltinHdr {
							shownBuiltinHdr = true
							renderPaletteGroupHeader(p, tr("slash_builtin"))
						}
						if item.isSkill && !shownSkillHdr {
							shownSkillHdr = true
							renderPaletteGroupHeader(p, tr("slash_skills"))
						}

						selected := idx == selIdx
						rowBg := s.Transparent
						rowBorder := s.Transparent
						cmdColor := p.Text
						if selected {
							rowBg = p.AccentSoft.Alpha(0.85)
							rowBorder = p.AccentBorder.Alpha(0.55)
							cmdColor = p.Accent
						}

						btn := ui.ButtonBase().Key("as_slash_item_"+item.name).Label("/"+item.name).Style(
							s.Width(s.Fill),
							s.MinWidth(0),
							s.MinHeight(28),
							s.Padding(4, 9),
							s.Gap(8),
							s.Radius(8),
							s.Align(s.Center),
							s.Justify(s.Start),
							s.Cursor(s.CursorPointer),
							s.Background(rowBg),
							s.BorderWidth(1),
							s.BorderColor(rowBorder),
							s.Hover(s.Background(p.CardHover)),
							uikit.ControlMotion,
						)
						btn.Children(func() {
							iconCol := p.Accent
							if item.isSkill {
								iconCol = p.Purple
							}
							if item.icon != nil {
								ui.Icon(item.icon).Style(uikit.SizeAttr(12, 12), s.TextColor(iconCol), s.NoShrink(true))
							}
							ui.Text("/"+item.name).Style(
								s.FontSize(p.FS(11.5)),
								s.Font(p.Mono()),
								s.FontWeight(s.Weight(p.MonoFW(600))),
								s.TextColor(cmdColor),
								s.SingleLine(true),
								s.NoShrink(true),
							).Direction(ui.LeftToRight)
							ui.Text(item.desc).Style(
								s.FontSize(p.FS(11)),
								s.TextColor(p.TextSecondary),
								s.Grow(1),
								s.MinWidth(0),
								s.SingleLine(true),
							)
							if item.isSkill && item.source != "" {
								uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, uikit.TruncateText(item.source, 16))
							}
						})
						btn.OnClick(uikit.Action(func() {
							m.runSlashItem(item)
						}))
					}
				})
			})
		}

		// Sleek micro-hint footer.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(5, 10),
			s.Align(s.Center),
			s.Background(p.SurfaceSub.Alpha(0.70)),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(p.Divider),
		).Children(func() {
			ui.Text(tr("slash_hint")).Style(
				s.FontSize(p.FS(10)),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
		})
	})
}

func (m *Module) renderMentionPalette(p uikit.Palette, query string) {
	files := m.mentionMatches(query)
	if len(files) == 0 && !m.globLoading {
		return
	}
	selIdx := clampIndex(m.mentionSelIdx, len(files))

	ui.Column().Key("as_mention_palette").Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(12),
		s.Background(p.Card),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: 0, Color: p.ShadowCard}),
		s.Overflow(s.Clip),
	).Children(func() {
		if len(files) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12), s.Align(s.Center), s.Gap(6)).Children(func() {
				uikit.RenderLoadingDots("as-mention-load", p.Accent, 2.5)
				ui.Text(tr("loading")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			})
			return
		}
		sv := ui.ScrollView().Key("as_mention_scroll").Style(
			s.Width(s.Fill),
			s.MaxHeight(p.FS(220)),
			s.MinHeight(0),
		)
		uikit.AttachResponsiveWheelScroll(sv, nil)
		sv.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(6, 6), s.Gap(2)).Children(func() {
				renderPaletteGroupHeader(p, tr("files"))
				for i, rel := range files {
					relPath := rel
					selected := i == selIdx
					rowBg := s.Transparent
					rowBorder := s.Transparent
					if selected {
						rowBg = p.AccentSoft.Alpha(0.85)
						rowBorder = p.AccentBorder.Alpha(0.55)
					}
					btn := ui.ButtonBase().Key("as_mention_item_"+relPath).Label("@"+relPath).Style(
						s.Width(s.Fill),
						s.MinWidth(0),
						s.MinHeight(26),
						s.Padding(3, 9),
						s.Gap(7),
						s.Radius(7),
						s.Align(s.Center),
						s.Justify(s.Start),
						s.Cursor(s.CursorPointer),
						s.Background(rowBg),
						s.BorderWidth(1),
						s.BorderColor(rowBorder),
						s.Hover(s.Background(p.CardHover)),
						uikit.ControlMotion,
					)
					btn.Children(func() {
						uikit.RenderFileIcon(p, uikit.FileIconPackMaterial, filepath.Base(relPath), 12.5)
						ui.Text(relPath).Style(
							s.FontSize(p.FS(11.5)),
							s.Font(p.Mono()),
							s.TextColor(p.Text),
							s.Grow(1),
							s.MinWidth(0),
							s.SingleLine(true),
						).Direction(ui.LeftToRight)
					})
					btn.OnClick(uikit.Action(func() {
						m.applyMention(relPath)
					}))
				}
			})
		})
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(5, 10),
			s.Align(s.Center),
			s.Background(p.SurfaceSub.Alpha(0.70)),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(p.Divider),
		).Children(func() {
			ui.Text(tr("slash_hint")).Style(
				s.FontSize(p.FS(10)),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
		})
	})
}

func renderPaletteGroupHeader(p uikit.Palette, label string) {
	ui.Box().Style(s.Width(s.Fill), s.Padding(4, 8, 2, 8)).Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FS(10)),
			s.FontWeight(s.Weight(p.FW(700))),
			s.TextColor(p.TextMuted),
			s.SingleLine(true),
		)
	})
}
