package ui

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
)

// bottomSessionDisplay 聚合底部终端坞以“路径为主、命令为辅”的展示信息，
// 屏蔽 Windows 提权前缀（如“管理员:”）与无信息量的裸 Shell 标题。
type bottomSessionDisplay struct {
	FullDir    string
	ShortPath  string
	ParentPath string
	Command    string
	CmdRunning bool
	Pane       *embeddedTermPane
}

func (d bottomSessionDisplay) primaryHeaderLine(sess *embeddedTermSession, maxRunes int) string {
	if d.FullDir != "" {
		return truncatePathMiddle(d.FullDir, maxRunes)
	}
	if d.Command != "" {
		return uikit.TruncateText(d.Command, maxRunes)
	}
	if sess != nil {
		return uikit.TruncateText(sess.displayTitle(), maxRunes)
	}
	return ""
}

func (d bottomSessionDisplay) primaryZoneLine(sess *embeddedTermSession) string {
	if d.ShortPath != "" {
		return d.ShortPath
	}
	if d.FullDir != "" {
		return truncatePathMiddle(d.FullDir, 30)
	}
	if d.Command != "" {
		return uikit.TruncateText(d.Command, 30)
	}
	if sess != nil {
		return uikit.TruncateText(sess.displayTitle(), 30)
	}
	return ""
}

func (d bottomSessionDisplay) secondaryCommandLine(maxRunes int) string {
	if d.Command == "" {
		return ""
	}
	text := d.Command
	if d.CmdRunning {
		text = "▸ " + text
	}
	return uikit.TruncateText(text, maxRunes)
}

func (d bottomSessionDisplay) secondaryZoneLine() string {
	if cmd := d.secondaryCommandLine(34); cmd != "" {
		return cmd
	}
	return d.ParentPath
}

// truncatePathMiddle 按字符数中段省略路径，保留根前缀与末级目录以便一眼识别工作目录。
func truncatePathMiddle(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" || maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 5 {
		return string(runes[:maxRunes-1]) + "…"
	}
	sep := '/'
	if strings.ContainsRune(s, '\\') {
		sep = '\\'
	}

	budget := maxRunes - 1 // 预留 '…'
	headMax := max(3, budget*38/100)
	tailMax := budget - headMax

	// 优先把尾部完整对齐到最后一个或最后两个目录分隔符，保证末级目录名完整可读。
	tailStart := len(runes) - tailMax
	if tailStart < 0 {
		tailStart = 0
	}
	for i := tailStart; i < len(runes)-1; i++ {
		if runes[i] == sep {
			if len(runes)-i <= tailMax && len(runes)-i >= max(4, tailMax/2) {
				tailStart = i
				break
			}
		}
	}

	headEnd := budget - (len(runes) - tailStart)
	if headEnd < 3 {
		headEnd = 3
	}
	if headEnd >= tailStart {
		headEnd = max(1, tailStart-1)
	}
	// 若头部附近有分隔符，尽量对齐到目录边界（保留盘符或根斜杠）。
	for i := headEnd; i >= 3; i-- {
		if runes[i-1] == sep {
			if i >= max(3, headEnd/2) {
				headEnd = i
				break
			}
		}
	}

	out := string(runes[:headEnd]) + "…" + string(runes[tailStart:])
	if utf8.RuneCountInString(out) > maxRunes {
		// 兜底硬裁剪，严格遵守 maxRunes 上限
		h := max(2, (maxRunes-1)/2)
		t := maxRunes - 1 - h
		return string(runes[:h]) + "…" + string(runes[len(runes)-t:])
	}
	return out
}

// splitBottomDisplayPath 将完整路径拆分为“近两级短路径 + 上级前缀”，用于右侧窄列表两行展示。
func splitBottomDisplayPath(fullDir string) (shortPath, parentPath string) {
	s := strings.TrimSpace(fullDir)
	if s == "" {
		return "", ""
	}
	if s == "~" || s == "/" {
		return s, ""
	}
	sep := "/"
	if strings.Contains(s, `\`) {
		sep = `\`
	}
	// 保留 Windows 盘符根路径（如 C:\）
	if len(s) == 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return s, ""
	}
	trimmed := strings.TrimRight(s, `/\`)
	if trimmed == "" {
		return s, ""
	}
	if len(trimmed) == 2 && trimmed[1] == ':' {
		return trimmed + `\`, ""
	}

	rawParts := strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' })
	if len(rawParts) <= 2 {
		return truncatePathMiddle(trimmed, 32), ""
	}

	lastTwo := rawParts[len(rawParts)-2] + sep + rawParts[len(rawParts)-1]
	shortPath = truncatePathMiddle(lastTwo, 32)

	// 定位倒数两段之前的父路径前缀
	idxLast := strings.LastIndexAny(trimmed, `/\`)
	if idxLast <= 0 {
		return shortPath, ""
	}
	idxPrev := strings.LastIndexAny(trimmed[:idxLast], `/\`)
	if idxPrev <= 0 {
		return shortPath, ""
	}
	parent := trimmed[:idxPrev]
	if len(parent) == 2 && parent[1] == ':' {
		parent += `\`
	}
	return shortPath, truncatePathMiddle(parent, 34)
}

var bareShellTitleSet = map[string]struct{}{
	"powershell":         {},
	"powershell 7":       {},
	"windows powershell": {},
	"pwsh":               {},
	"powershell.exe":     {},
	"pwsh.exe":           {},
	"cmd":                {},
	"cmd.exe":            {},
	"command prompt":     {},
	string([]rune{0x547d, 0x4ee4, 0x63d0, 0x793a, 0x7b26}): {},
	"bash":       {},
	"bash.exe":   {},
	"zsh":        {},
	"sh":         {},
	"fish":       {},
	"git bash":   {},
	"mingw64":    {},
	"mingw32":    {},
	"msys":       {},
	"msys2":      {},
	"wsl":        {},
	"wsl.exe":    {},
	"ubuntu":     {},
	"debian":     {},
	"kali":       {},
	"kali-linux": {},
	"arch":       {},
	"fedora":     {},
	"alpine":     {},
	"opensuse":   {},
	"nixos":      {},
	"terminal":   {},
}

// stripAdminAndBareShellTitle 去除“管理员:”等提权前缀，并过滤无信息量的裸 Shell 默认标题。
func stripAdminAndBareShellTitle(rawTitle string, pane *embeddedTermPane) string {
	t := termkit.SanitizeTerminalTitle(rawTitle)
	if t == "" {
		return ""
	}
	// 去除各语言提权前缀及应用内本地化前缀
	stripOnce := func(s string) (string, bool) {
		low := strings.ToLower(s)
		for _, pref := range osElevatedTitlePrefixes {
			if strings.HasPrefix(s, pref) {
				return strings.TrimSpace(strings.TrimPrefix(s, pref)), true
			}
			if strings.HasPrefix(low, pref) {
				return strings.TrimSpace(s[len(pref):]), true
			}
		}
		if locPref := strings.TrimSpace(i18n.T("t_terminal_admin_prefix")); locPref != "" {
			if strings.HasPrefix(s, locPref) {
				return strings.TrimSpace(strings.TrimPrefix(s, locPref)), true
			}
			if strings.HasPrefix(low, strings.ToLower(locPref)) {
				return strings.TrimSpace(s[len(locPref):]), true
			}
		}
		return s, false
	}
	for i := 0; i < 2; i++ {
		next, stripped := stripOnce(t)
		t = next
		if !stripped || t == "" {
			break
		}
	}
	if t == "" {
		return ""
	}

	tl := strings.ToLower(t)
	if _, bare := bareShellTitleSet[tl]; bare {
		return ""
	}
	if strings.HasPrefix(tl, "windows powershell") ||
		strings.HasPrefix(tl, "powershell 7") ||
		strings.HasPrefix(tl, "powershell 5") ||
		strings.HasPrefix(tl, "mingw64:") ||
		strings.HasPrefix(tl, "msys:") ||
		strings.HasPrefix(tl, "ubuntu-") ||
		strings.HasPrefix(tl, "ubuntu ") {
		return ""
	}
	// 裸可执行文件路径（如 C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe 或 /bin/bash）
	if strings.ContainsAny(t, `/\`) {
		base := strings.ToLower(filepath.Base(strings.TrimRight(t, `/\`)))
		if _, bare := bareShellTitleSet[base]; bare {
			return ""
		}
	}
	// 标准 Linux/WSL 默认 Shell 提示符标题（user@host: /path 或 user@host: ~）仅重复路径，直接过滤
	if atIdx := strings.IndexByte(t, '@'); atIdx > 0 {
		if colonIdx := strings.IndexByte(t[atIdx+1:], ':'); colonIdx > 0 {
			rest := strings.TrimSpace(t[atIdx+1+colonIdx+1:])
			if rest == "~" || strings.HasPrefix(rest, "~/") || strings.HasPrefix(rest, "/") {
				return ""
			}
		}
	}
	if strings.EqualFold(t, strings.TrimSpace(i18n.T("t_terminal_default_title"))) ||
		strings.EqualFold(t, strings.TrimSpace(i18n.T("t_terminal_default_session_title"))) {
		return ""
	}
	if pane != nil {
		for _, cand := range []string{pane.Profile.Name, pane.Spec.ProfileName, pane.Profile.Distro, pane.Spec.Distro} {
			if c := strings.TrimSpace(cand); c != "" && strings.EqualFold(t, c) {
				return ""
			}
		}
		if curDir := strings.TrimSpace(pane.currentDir()); curDir != "" {
			if strings.EqualFold(strings.TrimRight(t, `/\`), strings.TrimRight(curDir, `/\`)) {
				return ""
			}
		}
	}
	return t
}

func resolveBottomSessionDisplay(sess *embeddedTermSession) bottomSessionDisplay {
	if sess == nil {
		return bottomSessionDisplay{}
	}
	ap := sess.activePane()
	fullDir := ""
	if ap != nil {
		fullDir = strings.TrimSpace(ap.currentDir())
	}
	if fullDir == "" {
		fullDir = strings.TrimSpace(sess.cachedOwnerDir)
	}
	shortPath, parentPath := splitBottomDisplayPath(fullDir)

	var cmdText string
	var cmdRunning bool
	custom := strings.TrimSpace(sess.CustomTitle)
	if ap != nil {
		paneAlive := ap.Running && !ap.Exited
		if histCmd, running := ap.CommandHistory.LatestCommand(); histCmd != "" {
			cmdText = histCmd
			cmdRunning = running && paneAlive
		} else if custom != "" {
			cmdText = custom
		} else if launchCmd := strings.TrimSpace(ap.Command); launchCmd != "" {
			cmdText = launchCmd
			cmdRunning = paneAlive
		} else {
			rawTitle := strings.TrimSpace(ap.Title)
			if rawTitle == "" && ap.Term != nil {
				rawTitle = strings.TrimSpace(ap.Term.Title())
			}
			if proc := stripAdminAndBareShellTitle(rawTitle, ap); proc != "" {
				cmdText = proc
				cmdRunning = paneAlive && sess.Activity == "working"
			}
		}
	} else if custom != "" {
		cmdText = custom
	}
	if custom != "" && cmdText != "" && !strings.EqualFold(custom, cmdText) {
		cmdText = custom + " · " + cmdText
	}

	return bottomSessionDisplay{
		FullDir:    fullDir,
		ShortPath:  shortPath,
		ParentPath: parentPath,
		Command:    cmdText,
		CmdRunning: cmdRunning,
		Pane:       ap,
	}
}

func (m *Module) resolveDockBottomTopBarTarget() (fullDir, cmdSummary string, cmdRunning bool, pane *embeddedTermPane) {
	_, bottomList, zones, activeZone, activeFolder := m.dockBottomScopedView()
	displayPanes := m.dockBottomDisplayPanes(bottomList, zones, activeZone)

	var focusedHost *embeddedTermSession
	if m.codeWS.DockFocusedBottomID != "" {
		for _, s := range displayPanes {
			if s != nil && s.ID == m.codeWS.DockFocusedBottomID {
				focusedHost = s
				break
			}
		}
	}
	if focusedHost == nil && activeZone != nil && activeZone.ActivePaneID != "" {
		for _, s := range displayPanes {
			if s != nil && s.ID == activeZone.ActivePaneID {
				focusedHost = s
				break
			}
		}
	}
	if focusedHost == nil && len(displayPanes) > 0 {
		focusedHost = displayPanes[0]
	}

	if focusedHost != nil {
		_, _, activeSub := m.cardTabSessions(focusedHost)
		if activeSub == nil {
			activeSub = focusedHost
		}
		disp := resolveBottomSessionDisplay(activeSub)
		fullDir = disp.FullDir
		cmdSummary = disp.Command
		cmdRunning = disp.CmdRunning
		pane = disp.Pane
	}
	if fullDir == "" {
		scope := m.activeDockScope()
		fullDir = strings.TrimSpace(scope.Dir)
	}
	if fullDir == "" && activeFolder != nil {
		fullDir = strings.TrimSpace(activeFolder.Path)
	}
	return fullDir, cmdSummary, cmdRunning, pane
}

func (m *Module) copyBottomDirPath(dir string) {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return
	}
	m.copyToClipboard(clean)
	m.toast(i18n.T("t_common_copied"), clean, "info")
}

func (m *Module) openBottomDirInExplorer(dir string, pane *embeddedTermPane) {
	target := strings.TrimSpace(dir)
	if target == "" && pane != nil {
		target = strings.TrimSpace(pane.currentDir())
	}
	if target == "" {
		target = strings.TrimSpace(m.activeWorkingDir())
	}
	if target == "" {
		return
	}
	distro := ""
	if pane != nil {
		distro = firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro)
	}
	if strings.HasPrefix(target, "/") {
		if unc := termkit.WSLUnixToUNCPath(distro, target); unc != "" {
			target = unc
		}
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_terminal_toast_revealed_in_explorer"), target, "info")
		return
	}
	opener := m.term.ExplorerLauncher
	if opener == nil {
		opener = registry.OpenInExplorer
	}
	go func(path string) {
		err := opener(path)
		m.updateUI(func() {
			if err != nil {
				m.toast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
			} else {
				m.toast(i18n.T("t_terminal_toast_revealed_in_explorer"), path, "success")
			}
			m.bumpFromAsync()
		})
	}(target)
}

func (m *Module) openBottomDirInVSCode(dir string, pane *embeddedTermPane) {
	target := strings.TrimSpace(dir)
	if target == "" {
		return
	}
	opts := registry.VSCodeOpenOptions{Path: target}
	if strings.HasPrefix(target, "/") {
		opts.IsWSL = true
		if pane != nil {
			opts.Distro = firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro)
		}
	} else if pane != nil && (pane.Spec.IsWSL || strings.EqualFold(pane.Profile.Kind, "wsl")) {
		opts.IsWSL = true
		opts.Distro = firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro)
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_codews_menu_open_vscode"), target, "info")
		return
	}
	launcher := m.term.VSCodeLauncher
	if launcher == nil {
		launcher = registry.OpenInVSCode
	}
	go func(o registry.VSCodeOpenOptions) {
		err := launcher(o)
		if err != nil {
			m.updateUI(func() {
				m.toast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
				m.bumpFromAsync()
			})
		}
	}(opts)
}
