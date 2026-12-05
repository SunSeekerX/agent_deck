package ui

import (
	"agent_deck/internal/core/uikit"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/google/uuid"
)

// --- 万能智能导入与多格式导出状态控制 ---

func (a *Module) openSSHImportModal(kind string) {
	if a.sshWS == nil {
		return
	}
	srcTab := 0
	defaultPath := ""
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "ssh_config", "openssh":
		srcTab = 1
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			defaultPath = filepath.Join(home, ".ssh", "config")
		}
	case "mobaxterm", "file":
		srcTab = 1
	}

	buf := editor.NewBuffer("")
	a.sshWS.importModal = sshImportModalState{
		Open:            true,
		SourceTab:       srcTab,
		FormatHint:      sshcore.ImportFormatAuto,
		FilePath:        defaultPath,
		PasteBuf:        buf,
		PasteEditor:     &editor.State{Buffer: buf, SoftWrap: true},
		DuplicatePolicy: sshcore.DuplicateSkip,
	}
	if srcTab == 1 && defaultPath != "" {
		if _, err := os.Stat(defaultPath); err == nil {
			a.refreshSSHImportPreview()
		}
	}
}

func exportNeedsVaultSecrets(m sshExportModalState) bool {
	return m.IncludeSecrets || m.Format == sshcore.ExportFormatAgentDeckEncrypted
}

func hasExportableSSHData(ws *sshWorkspaceState) bool {
	if ws == nil {
		return false
	}
	return len(ws.hosts) > 0 ||
		len(ws.folders) > 0 ||
		len(ws.tunnelRules) > 0 ||
		len(ws.snippets) > 0 ||
		len(ws.keys) > 0 ||
		len(ws.macros) > 0 ||
		len(ws.sftpBookmarks) > 0 ||
		len(ws.hlRules) > 0
}

func canExportSSHFormat(ws *sshWorkspaceState, format sshcore.ExportFormat) bool {
	if ws == nil {
		return false
	}
	switch format {
	case sshcore.ExportFormatAgentDeckJSON,
		sshcore.ExportFormatAgentDeckEncrypted,
		sshcore.ExportFormatMobaXterm:
		return hasExportableSSHData(ws)
	default:
		return len(ws.hosts) > 0
	}
}

func hasImportablePreviewData(prev *sshcore.ImportPreview) bool {
	if prev == nil {
		return false
	}
	return len(prev.Items) > 0 ||
		len(prev.Folders) > 0 ||
		len(prev.FolderConfigs) > 0 ||
		len(prev.Tunnels) > 0 ||
		len(prev.Snippets) > 0 ||
		len(prev.Keys) > 0 ||
		len(prev.Macros) > 0 ||
		len(prev.SFTPBookmarks) > 0 ||
		len(prev.HighlightRules) > 0
}

func (a *Module) openSSHExportModal(format sshcore.ExportFormat) {
	if a.sshWS == nil {
		return
	}
	if format == "" {
		format = sshcore.ExportFormatURI
	}
	if format == sshcore.ExportFormatAgentDeckEncrypted && a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	a.sshWS.exportModal = sshExportModalState{
		Open:           true,
		Format:         format,
		IncludeSecrets: false,
	}
	a.refreshSSHExportPreview()
}

func (a *Module) refreshSSHImportPreview() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.importModal
	m.ErrMsg = ""
	m.Preview = nil

	var (
		prev sshcore.ImportPreview
		err  error
	)
	if m.SourceTab == 0 {
		raw := ""
		if m.PasteBuf != nil {
			raw = m.PasteBuf.String()
		}
		if strings.TrimSpace(raw) == "" {
			m.ErrMsg = i18n.T("t_ssh_portability_err_empty_input")
			return
		}
		prev, err = sshcore.ParseUniversalImport(ws.hosts, raw, "paste", sshcore.ImportFormatAuto, m.Passphrase)
	} else {
		fp := strings.TrimSpace(m.FilePath)
		if fp == "" {
			m.ErrMsg = i18n.T("t_ssh_portability_err_empty_input")
			return
		}
		prev, err = sshcore.ParseUniversalImportFile(ws.hosts, fp, sshcore.ImportFormatAuto, m.Passphrase)
	}

	if err != nil {
		// 即使解密口令错，也保留 NeedsPassphrase / EncryptedMeta 方便继续重试口令
		if prev.DetectedFormat == sshcore.ImportFormatAgentDeckEncrypted {
			prev.NeedsPassphrase = true
			pCopy := prev
			m.Preview = &pCopy
		}
		m.ErrMsg = err.Error()
		return
	}

	pCopy := prev
	m.Preview = &pCopy
	if !prev.NeedsPassphrase && !hasImportablePreviewData(&prev) {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_hosts")
	}
}

func (a *Module) commitImportModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.importModal
	if m.Preview == nil {
		a.refreshSSHImportPreview()
	}
	if m.Preview == nil {
		return
	}
	if m.Preview.NeedsPassphrase {
		if strings.TrimSpace(m.Passphrase) == "" {
			m.ErrMsg = i18n.T("t_ssh_portability_err_need_unlock")
			return
		}
		a.refreshSSHImportPreview()
		if m.Preview == nil || m.Preview.NeedsPassphrase || m.ErrMsg != "" {
			return
		}
	}
	if !hasImportablePreviewData(m.Preview) {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_hosts")
		return
	}

	policy := m.DuplicatePolicy
	if policy == "" {
		policy = sshcore.DuplicateSkip
	}

	if a.isDemo() {
		res := a.applyDemoImportPreview(*m.Preview, policy)
		m.Open = false
		a.pushToast(
			i18n.T("t_ssh_portability_import_done_demo"),
			i18n.Tf("t_ssh_portability_import_done_desc", i18n.Args{
				"added":   res.HostsImported,
				"updated": res.HostsUpdated,
				"skipped": res.HostsSkipped,
				"folders": res.FoldersCreated,
			}),
			"success",
		)
		return
	}

	res, err := sshcore.ApplyImportPreview(ws.store, *m.Preview, policy)
	if err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	m.Open = false
	a.pushToast(
		i18n.T("t_ssh_portability_import_done_title"),
		i18n.Tf("t_ssh_portability_import_done_desc", i18n.Args{
			"added":   res.HostsImported,
			"updated": res.HostsUpdated,
			"skipped": res.HostsSkipped,
			"folders": res.FoldersCreated,
		}),
		"success",
	)
}

func (a *Module) applyDemoImportPreview(prev sshcore.ImportPreview, policy sshcore.DuplicatePolicy) sshcore.ImportResult {
	ws := a.sshWS
	res := sshcore.ImportResult{
		Source:         prev.Source,
		DetectedFormat: string(prev.DetectedFormat),
	}

	ensureDemoFolder := func(fp string) string {
		if fp == "" {
			return ""
		}
		parentID := ""
		for _, part := range strings.Split(strings.ReplaceAll(fp, `\`, "/"), "/") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			found := ""
			for _, f := range ws.folders {
				if f.ParentID == parentID && strings.EqualFold(f.Name, part) {
					found = f.ID
					break
				}
			}
			if found != "" {
				parentID = found
				continue
			}
			nf := sshcore.Folder{
				ID:       "demo-fld-" + uuid.NewString()[:6],
				ParentID: parentID,
				Name:     part,
			}
			ws.folders = append(ws.folders, nf)
			ws.folderExpanded[nf.ID] = true
			parentID = nf.ID
			res.FoldersCreated++
		}
		return parentID
	}

	for _, bf := range prev.FolderConfigs {
		fp := strings.TrimSpace(firstNonEmpty(bf.Path, bf.Name))
		if fp == "" {
			continue
		}
		fid := ensureDemoFolder(fp)
		for i := range ws.folders {
			if ws.folders[i].ID != fid {
				continue
			}
			ws.folders[i].Color = bf.Color
			ws.folders[i].Icon = bf.Icon
			ws.folders[i].DefaultEnvTier = bf.DefaultEnvTier
			ws.folders[i].DefaultUser = bf.DefaultUser
			ws.folders[i].DefaultKeyID = bf.DefaultKeyID
			ws.folders[i].DefaultProxyType = bf.DefaultProxyType
			ws.folders[i].DefaultProxyHost = bf.DefaultProxyHost
			ws.folders[i].DefaultProxyPort = bf.DefaultProxyPort
			ws.folders[i].DefaultProxyUser = bf.DefaultProxyUser
			if prev.IncludesSecrets {
				ws.folders[i].DefaultProxyPass = bf.DefaultProxyPass
			}
			ws.folders[i].DefaultProxyCommand = bf.DefaultProxyCommand
			if bf.SortOrder != 0 {
				ws.folders[i].SortOrder = bf.SortOrder
			}
			ws.folders[i].Expanded = bf.Expanded
			ws.folderExpanded[fid] = bf.Expanded
			break
		}
	}
	for _, fp := range prev.Folders {
		_ = ensureDemoFolder(fp)
	}

	usedNames := map[string]bool{}
	for _, h := range ws.hosts {
		usedNames[strings.ToLower(strings.TrimSpace(h.Name))] = true
	}

	for _, it := range prev.Items {
		prof := it.Profile
		if it.FolderPath != "" {
			prof.FolderID = ensureDemoFolder(it.FolderPath)
		}
		if it.Duplicate {
			switch policy {
			case sshcore.DuplicateSkip:
				res.HostsSkipped++
				continue
			case sshcore.DuplicateOverwrite:
				updated := false
				for i := range ws.hosts {
					if ws.hosts[i].ID == it.DuplicateHostID {
						prof.ID = ws.hosts[i].ID
						ws.hosts[i] = prof
						updated = true
						res.HostsUpdated++
						break
					}
				}
				if updated {
					continue
				}
			case sshcore.DuplicateKeepBoth:
				base := prof.Name
				for n := 2; n < 999; n++ {
					cand := fmt.Sprintf("%s (%d)", base, n)
					if !usedNames[strings.ToLower(cand)] {
						prof.Name = cand
						break
					}
				}
			}
		}
		prof.ID = "demo-ssh-" + uuid.NewString()[:6]
		ws.hosts = append(ws.hosts, prof)
		usedNames[strings.ToLower(strings.TrimSpace(prof.Name))] = true
		res.HostsImported++
	}
	if len(prev.Snippets) > 0 {
		seenSnip := make(map[string]bool, len(ws.snippets))
		for _, s := range ws.snippets {
			seenSnip[strings.ToLower(strings.TrimSpace(s.Name))] = true
		}
		for _, sn := range prev.Snippets {
			key := strings.ToLower(strings.TrimSpace(sn.Name))
			if key == "" || seenSnip[key] {
				continue
			}
			sn.ID = "demo-snip-" + uuid.NewString()[:6]
			ws.snippets = append(ws.snippets, sn)
			seenSnip[key] = true
			res.SnippetsImported++
		}
	}
	if len(prev.Macros) > 0 {
		seenMacro := make(map[string]bool, len(ws.macros))
		for _, mc := range ws.macros {
			seenMacro[strings.ToLower(strings.TrimSpace(mc.Name))] = true
		}
		for _, mc := range prev.Macros {
			key := strings.ToLower(strings.TrimSpace(mc.Name))
			if key == "" || seenMacro[key] {
				continue
			}
			mc.ID = "demo-macro-" + uuid.NewString()[:6]
			ws.macros = append(ws.macros, mc)
			seenMacro[key] = true
		}
	}
	if len(prev.HighlightRules) > 0 {
		seenHL := make(map[string]bool, len(ws.hlRules))
		for _, hr := range ws.hlRules {
			seenHL[strings.ToLower(strings.TrimSpace(hr.Name))] = true
		}
		for _, hr := range prev.HighlightRules {
			key := strings.ToLower(strings.TrimSpace(hr.Name))
			if key == "" || seenHL[key] {
				continue
			}
			hr.ID = "demo-hl-" + uuid.NewString()[:6]
			ws.hlRules = append(ws.hlRules, hr)
			seenHL[key] = true
		}
	}
	return res
}

func (a *Module) currentExportDataset() sshcore.ExportDataset {
	ws := a.sshWS
	if ws == nil {
		return sshcore.ExportDataset{}
	}
	return sshcore.ExportDataset{
		Folders:        ws.folders,
		Hosts:          ws.hosts,
		Tunnels:        ws.tunnelRules,
		Snippets:       ws.snippets,
		Keys:           ws.keys,
		Macros:         ws.macros,
		SFTPBookmarks:  ws.sftpBookmarks,
		HighlightRules: ws.hlRules,
	}
}

func (a *Module) refreshSSHExportPreview() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.exportModal
	m.ErrMsg = ""
	m.PreviewText = ""
	m.PreviewResult = nil

	if a.isSSHVaultLocked() && exportNeedsVaultSecrets(*m) {
		m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}

	if !canExportSSHFormat(ws, m.Format) {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_hosts_export")
		return
	}

	if m.Format == sshcore.ExportFormatAgentDeckEncrypted {
		// 加密包仅在保存时使用口令即时加密，不在界面预览展示密文，只汇总打包计数
		res := sshcore.ExportResult{
			Format:        sshcore.ExportFormatAgentDeckEncrypted,
			HostCount:     len(ws.hosts),
			FolderCount:   len(ws.folders),
			TunnelCount:   len(ws.tunnelRules),
			SnippetCount:  len(ws.snippets),
			KeyCount:      len(ws.keys),
			Encrypted:     true,
			HasSecrets:    true,
			SuggestedName: "agentdeck_ssh_vault.agentdeck-ssh.json",
		}
		m.PreviewResult = &res
		return
	}

	res, err := sshcore.ExportDatasetContent(a.currentExportDataset(), sshcore.ExportOptions{
		Format:         m.Format,
		IncludeSecrets: m.IncludeSecrets,
	})
	if err != nil {
		m.ErrMsg = err.Error()
		return
	}
	m.PreviewResult = &res
	m.PreviewText = res.Content
}

func (a *Module) buildFinalExportResult() (sshcore.ExportResult, error) {
	ws := a.sshWS
	if ws == nil {
		return sshcore.ExportResult{}, fmt.Errorf("%s", i18n.T("t_ssh_portability_err_no_hosts_export"))
	}
	m := &ws.exportModal
	if a.isSSHVaultLocked() && exportNeedsVaultSecrets(*m) {
		return sshcore.ExportResult{}, fmt.Errorf("%s", i18n.T("t_ssh_vault_locked_desc"))
	}
	if !canExportSSHFormat(ws, m.Format) {
		return sshcore.ExportResult{}, fmt.Errorf("%s", i18n.T("t_ssh_portability_err_no_hosts_export"))
	}
	opts := sshcore.ExportOptions{
		Format:         m.Format,
		IncludeSecrets: m.IncludeSecrets,
	}
	if m.Format == sshcore.ExportFormatAgentDeckEncrypted {
		pass := strings.TrimSpace(m.Passphrase)
		if len([]rune(pass)) < 4 {
			return sshcore.ExportResult{}, fmt.Errorf("%s", i18n.T("t_ssh_portability_err_pass_short"))
		}
		if m.Passphrase != m.ConfirmPass {
			return sshcore.ExportResult{}, fmt.Errorf("%s", i18n.T("t_ssh_portability_err_pass_mismatch"))
		}
		opts.Passphrase = pass
	}
	if !a.isDemo() && ws.store != nil {
		return sshcore.ExportFromStore(ws.store, opts)
	}
	return sshcore.ExportDatasetContent(a.currentExportDataset(), opts)
}

func (a *Module) copySSHExportToClipboard() {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.exportModal
	if exportNeedsVaultSecrets(*m) && a.guardSSHVaultLocked() {
		m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()
	res, err := a.buildFinalExportResult()
	if err != nil {
		m.ErrMsg = err.Error()
		return
	}
	m.ErrMsg = ""
	a.copyTextToClipboard(i18n.T("t_ssh_portability_export_copied_title"), res.Content)
}

func (a *Module) saveSSHExportToFile() {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.exportModal
	if exportNeedsVaultSecrets(*m) && a.guardSSHVaultLocked() {
		m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()
	res, err := a.buildFinalExportResult()
	if err != nil {
		m.ErrMsg = err.Error()
		return
	}
	m.ErrMsg = ""

	if a.isDemo() {
		m.Open = false
		a.pushToast(i18n.T("t_ssh_portability_export_saved_title"), res.SuggestedName, "success")
		return
	}

	saveTitle := i18n.T("t_ssh_portability_export_save_dialog")
	defaultName := res.SuggestedName
	content := res.Content
	go func() {
		targetPath, derr := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.win(),
			Title:       saveTitle,
			DefaultPath: defaultName,
		})
		if derr != nil || strings.TrimSpace(targetPath) == "" {
			return
		}
		werr := sshcore.WriteExportFileAtomic(targetPath, content)
		a.updateUI(func() {
			if werr != nil {
				a.sshWS.exportModal.ErrMsg = werr.Error()
				return
			}
			a.sshWS.exportModal.Open = false
			a.pushToast(i18n.T("t_ssh_portability_export_saved_title"), filepath.Base(targetPath), "success")
		})
	}()
}

// --- 万能导入预览弹窗 & 多格式导出弹窗 UI ---

func importFormatLabel(f sshcore.ImportFormat) string {
	switch f {
	case sshcore.ImportFormatAgentDeckJSON:
		return i18n.T("t_ssh_portability_fmt_agentdeck_json")
	case sshcore.ImportFormatAgentDeckEncrypted:
		return i18n.T("t_ssh_portability_fmt_agentdeck_encrypted")
	case sshcore.ImportFormatOpenSSH:
		return i18n.T("t_ssh_portability_fmt_openssh")
	case sshcore.ImportFormatMobaXterm:
		return i18n.T("t_ssh_portability_fmt_mobaxterm")
	case sshcore.ImportFormatAnsible:
		return i18n.T("t_ssh_portability_fmt_ansible")
	case sshcore.ImportFormatCSV:
		return i18n.T("t_ssh_portability_fmt_csv")
	case sshcore.ImportFormatGenericJSON:
		return i18n.T("t_ssh_portability_fmt_generic_json")
	case sshcore.ImportFormatGenericYAML:
		return i18n.T("t_ssh_portability_fmt_generic_yaml")
	case sshcore.ImportFormatXshell:
		return "Xshell (.xsh)"
	case sshcore.ImportFormatPuTTY:
		return "PuTTY (.reg)"
	case sshcore.ImportFormatTabby:
		return "Tabby (YAML)"
	case sshcore.ImportFormatFinalShell:
		return "FinalShell (JSON)"
	case sshcore.ImportFormatSecureCRT:
		return "SecureCRT (.ini)"
	case sshcore.ImportFormatWindTerm:
		return "WindTerm (JSON)"
	default:
		return i18n.T("t_ssh_portability_fmt_lines")
	}
}

func (a *Module) renderSSHImportModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.importModal
	panelW := a.sshModalWidth(c, 680, 720)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-imp-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshi-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_portability_import_title")
				panel := ui.Column(c.Key("sshi-panel")).Width(panelW).MaxHeight(720).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					// 顶栏
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconDownload).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if m.Preview != nil {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_portability_format_detected", i18n.Args{
								"format": importFormatLabel(m.Preview.DetectedFormat),
							}))
						} else {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_ssh_portability_format_auto"))
						}
						if uikit.RenderIconButton(c, p, "sshi-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					// 主体内容（可滚动，确保小窗口绝不裁切）
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(12, 16).Gap(10).Children(func() {
							// 输入方式切换（多行粘贴 vs 本地文件）
							prevTab := m.SourceTab
							ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
								ui.Segmented(c.Key("sshi-srctab"), &m.SourceTab,
									i18n.T("t_ssh_portability_tab_paste"),
									i18n.T("t_ssh_portability_tab_file"),
								)
								ui.Spacer(c)
								if m.SourceTab == 0 {
									if a.renderSSHTinyBtn(c, p, "sshi-clip", uikit.IconCopy, i18n.T("t_ssh_portability_btn_paste_clip"), false) && !a.isDemo() {
										if txt := mygo.Clipboard.ReadText(); strings.TrimSpace(txt) != "" && m.PasteBuf != nil {
											m.PasteBuf.Set(txt)
											a.refreshSSHImportPreview()
										}
									}
									if a.renderSSHTinyBtn(c, p, "sshi-sample", uikit.IconSparkle, i18n.T("t_ssh_portability_btn_fill_sample"), false) && m.PasteBuf != nil {
										m.PasteBuf.Set(i18n.T("t_ssh_portability_sample_text"))
										a.refreshSSHImportPreview()
									}
									if a.renderSSHTinyBtn(c, p, "sshi-clr", uikit.IconTrash, i18n.T("t_ssh_portability_btn_clear"), false) && m.PasteBuf != nil {
										m.PasteBuf.Set("")
										m.Preview = nil
										m.ErrMsg = ""
									}
								} else {
									if a.renderSSHTinyBtn(c, p, "sshi-load-sshcfg", uikit.IconKey, i18n.T("t_ssh_portability_quick_ssh_cfg"), false) {
										if home, err := os.UserHomeDir(); err == nil && home != "" {
											m.FilePath = filepath.Join(home, ".ssh", "config")
											a.refreshSSHImportPreview()
										}
									}
								}
							})
							if m.SourceTab != prevTab {
								m.ErrMsg = ""
								m.Preview = nil
							}

							if m.ErrMsg != "" {
								ui.Row(c).Padding(7, 10).Gap(6).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
									ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
								})
							}

							// 输入区
							if m.SourceTab == 0 {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_portability_paste_label"), i18n.T("t_ssh_portability_paste_hint"))
								if m.PasteBuf == nil {
									m.PasteBuf = editor.NewBuffer("")
									m.PasteEditor = &editor.State{Buffer: m.PasteBuf, SoftWrap: true}
								}
								m.PasteEditor.Font = ui.Font{Family: p.Mono(), Size: p.FS(12), Weight: p.MonoWeight()}
								ui.Box(c).FillWidth().Height(148).Radius(8).Background(p.Input).Border(1, p.Border).Clip().Children(func() {
									editor.View(c, m.PasteEditor).Fill()
								})
							} else {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_import_path_label"), "")
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Box(c).Grow(1).MinWidth(0).Children(func() {
										a.renderSSHLTRInput(c, p, "sshi-path", &m.FilePath, `C:\Users\name\.ssh\config`, i18n.T("t_ssh_modal_import_path_a11y"), false)
									})
									if uikit.RenderPillButton(c, p, "sshi-pick", uikit.IconFolder, i18n.T("t_ssh_modal_import_pick_file"), false) && !a.isDemo() {
										pickTitle := i18n.T("t_ssh_dialog_pick_import_file")
										go func() {
											paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
												Parent: a.win(),
												Title:  pickTitle,
											})
											if err == nil && len(paths) > 0 {
												a.updateUI(func() {
													m.FilePath = paths[0]
													a.refreshSSHImportPreview()
												})
											}
										}()
									}
								})
								ui.Text(c, i18n.T("t_ssh_portability_file_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
							}

							// 加密备份包口令解锁区
							if m.Preview != nil && m.Preview.NeedsPassphrase {
								ui.Column(c).Padding(10, 12).Gap(7).Radius(9).Background(p.AccentSoft).Border(1, p.AccentBorder).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
										ui.Icon(c, uikit.IconShield).Size(14, 14).TextColor(p.Accent).Shrink(0)
										ui.Text(c, i18n.T("t_ssh_portability_enc_detected")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Accent)
									})
									if meta := m.Preview.EncryptedMeta; meta != nil {
										ui.Text(c, i18n.Tf("t_ssh_portability_enc_meta", i18n.Args{
											"hosts":    meta.HostCount,
											"folders":  meta.FolderCount,
											"tunnels":  meta.TunnelCount,
											"snippets": meta.SnippetCount,
										})).FontSize(p.FS(11)).TextColor(p.TextSecondary)
									}
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_portability_enc_pass_label"), "")
									ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Box(c).Grow(1).MinWidth(0).Children(func() {
											a.renderSSHLTRInput(c, p, "sshi-enc-pass", &m.Passphrase, i18n.T("t_ssh_portability_enc_pass_placeholder"), i18n.T("t_ssh_portability_enc_pass_label"), true)
										})
										if uikit.RenderPrimaryAction(c, p, "sshi-unlock", uikit.IconKey, i18n.T("t_ssh_portability_enc_unlock")) {
											a.refreshSSHImportPreview()
										}
									})
								})
							}

							// 重复主机合并策略三态选择（跳过 / 覆盖更新 / 保留副本）
							ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.T("t_ssh_portability_dup_policy_label")+":").FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text)
								for _, opt := range []struct {
									val   sshcore.DuplicatePolicy
									label string
								}{
									{sshcore.DuplicateSkip, i18n.T("t_ssh_portability_dup_skip")},
									{sshcore.DuplicateOverwrite, i18n.T("t_ssh_portability_dup_overwrite")},
									{sshcore.DuplicateKeepBoth, i18n.T("t_ssh_portability_dup_keep_both")},
								} {
									if uikit.RenderToggleChip(c, p, "sshi-dup-"+string(opt.val), opt.label, m.DuplicatePolicy == opt.val) {
										m.DuplicatePolicy = opt.val
									}
								}
								ui.Spacer(c)
								if uikit.RenderPillButton(c, p, "sshi-parse", uikit.IconSparkle, i18n.T("t_ssh_portability_btn_parse"), false) {
									a.refreshSSHImportPreview()
								}
							})

							// 解析预览表格
							if m.Preview != nil && !m.Preview.NeedsPassphrase {
								prev := m.Preview
								ui.Column(c).Padding(9, 11).Gap(6).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
										ui.Text(c, i18n.Tf("t_ssh_portability_preview_header", i18n.Args{
											"total":   len(prev.Items),
											"folders": len(prev.Folders),
											"dups":    prev.DuplicateCount,
										})).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
										if len(prev.Tunnels) > 0 || len(prev.Snippets) > 0 {
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_portability_preview_extra", i18n.Args{
												"tunnels":  len(prev.Tunnels),
												"snippets": len(prev.Snippets),
											}))
										}
									})

									if len(prev.Items) > 0 {
										ui.Scroll(c).MaxHeight(180).Children(func() {
											ui.Column(c).Gap(4).Children(func() {
												limit := min(len(prev.Items), 80)
												for idx := 0; idx < limit; idx++ {
													it := prev.Items[idx]
													ui.Row(c.Key(fmt.Sprintf("imp-prev-%d", idx))).FillWidth().Padding(5, 8).Gap(6).Radius(6).
														Background(p.SurfaceSub).AlignItems(ui.Center).Children(func() {
														if it.Duplicate {
															uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_ssh_portability_badge_dup"))
														} else {
															uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_portability_badge_new"))
														}
														ui.Text(c, it.Profile.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine().Shrink(0)
														ui.Text(c, it.Profile.EndpointLabel()).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).SingleLine()
														if it.FolderPath != "" {
															uikit.RenderBadge(c, p, p.Card, p.TextMuted, uikit.TruncateText(it.FolderPath, 18))
														}
														if it.Profile.Password != "" || it.Profile.KeyPath != "" {
															uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_ssh_portability_badge_has_secret"))
														}
													})
												}
											})
										})
									}

									if len(prev.Warnings) > 0 {
										ui.Column(c).Padding(6, 8).Gap(2).Radius(6).Background(p.WarningSoft).Children(func() {
											ui.Text(c, i18n.Tf("t_ssh_portability_warn_count", i18n.Args{"count": len(prev.Warnings)})).
												FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Warning)
											warnLim := min(len(prev.Warnings), 4)
											for wi := 0; wi < warnLim; wi++ {
												ui.Text(c, prev.Warnings[wi]).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
											}
										})
									}
								})
							} else if m.Preview == nil {
								ui.Row(c).Padding(10, 12).Radius(8).Background(p.SurfaceSub).Children(func() {
									ui.Text(c, i18n.T("t_ssh_portability_preview_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
								})
							}
						})
					})

					// 底部操作栏
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshi-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						submitLabel := i18n.T("t_ssh_modal_import_submit")
						if m.Preview != nil && !m.Preview.NeedsPassphrase && len(m.Preview.Items) > 0 {
							effCount := len(m.Preview.Items)
							if m.DuplicatePolicy == sshcore.DuplicateSkip {
								effCount = max(0, effCount-m.Preview.DuplicateCount)
							}
							submitLabel = i18n.Tf("t_ssh_portability_confirm_import", i18n.Args{"count": effCount})
						}
						if uikit.RenderPrimaryAction(c, p, "sshi-go", uikit.IconDownload, submitLabel) {
							a.commitImportModal()
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHExportModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.exportModal
	panelW := a.sshModalWidth(c, 620, 660)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-exp-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshe-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_portability_export_title")
				panel := ui.Column(c.Key("sshe-panel")).Width(panelW).MaxHeight(680).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconUpload).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sshe-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								ui.Row(c).Padding(7, 10).Gap(6).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
									ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
								})
							}

							uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_portability_export_format_label"), "")
							ui.Row(c).Gap(6).Wrap().Children(func() {
								for _, opt := range []struct {
									fmt   sshcore.ExportFormat
									label string
								}{
									{sshcore.ExportFormatOpenSSH, i18n.T("t_ssh_portability_export_fmt_openssh")},
									{sshcore.ExportFormatMobaXterm, "MobaXterm (.mxtsessions)"},
									{sshcore.ExportFormatCSV, i18n.T("t_ssh_portability_export_fmt_csv")},
									{sshcore.ExportFormatURI, i18n.T("t_ssh_portability_export_fmt_uri")},
									{sshcore.ExportFormatAgentDeckEncrypted, i18n.T("t_ssh_portability_export_fmt_enc")},
								} {
									if uikit.RenderToggleChip(c, p, "exp-fmt-"+string(opt.fmt), opt.label, m.Format == opt.fmt) {
										if opt.fmt == sshcore.ExportFormatAgentDeckEncrypted && a.guardSSHVaultLocked() {
											m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
										} else {
											m.Format = opt.fmt
											a.refreshSSHExportPreview()
										}
									}
								}
							})

							descKey := "t_ssh_portability_export_desc_uri"
							switch m.Format {
							case sshcore.ExportFormatOpenSSH:
								descKey = "t_ssh_portability_export_desc_openssh"
							case sshcore.ExportFormatMobaXterm:
								descKey = "t_ssh_portability_export_desc_mobaxterm"
							case sshcore.ExportFormatCSV:
								descKey = "t_ssh_portability_export_desc_csv"
							case sshcore.ExportFormatAgentDeckEncrypted:
								descKey = "t_ssh_portability_export_desc_enc"
							}
							ui.Text(c, i18n.T(descKey)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

							// 纯文本格式（CSV / URI）可选包含明文凭据开关（默认脱敏关闭）
							if m.Format == sshcore.ExportFormatCSV || m.Format == sshcore.ExportFormatURI {
								ui.Column(c).Gap(6).Padding(9, 11).Radius(8).Background(p.SurfaceSub).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
										if uikit.RenderToggleChip(c, p, "exp-inc-sec", i18n.T("t_ssh_portability_export_include_secrets"), m.IncludeSecrets) {
											if !m.IncludeSecrets && a.guardSSHVaultLocked() {
												m.IncludeSecrets = false
												m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
											} else {
												m.IncludeSecrets = !m.IncludeSecrets
												a.refreshSSHExportPreview()
											}
										}
									})
									if m.IncludeSecrets {
										ui.Text(c, i18n.T("t_ssh_portability_export_secrets_warn")).FontSize(p.FS(11)).TextColor(p.Warning)
									} else {
										ui.Text(c, i18n.T("t_ssh_portability_export_secrets_safe")).FontSize(p.FS(11)).TextColor(p.Success)
									}
								})
							}

							// 口令加密备份包：输入并确认迁移口令
							if m.Format == sshcore.ExportFormatAgentDeckEncrypted {
								ui.Column(c).Gap(8).Padding(11, 13).Radius(9).Background(p.AccentSoft).Border(1, p.AccentBorder).Children(func() {
									if r := m.PreviewResult; r != nil {
										ui.Text(c, i18n.Tf("t_ssh_portability_export_summary_full", i18n.Args{
											"hosts":    r.HostCount,
											"folders":  r.FolderCount,
											"tunnels":  r.TunnelCount,
											"snippets": r.SnippetCount,
										})).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Accent)
									}
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_portability_export_pass_label"), i18n.T("t_ssh_portability_export_pass_hint"))
									a.renderSSHLTRInput(c, p, "sshe-pass", &m.Passphrase, i18n.T("t_ssh_portability_export_pass_placeholder"), i18n.T("t_ssh_portability_export_pass_label"), true)
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_portability_export_confirm_label"), "")
									a.renderSSHLTRInput(c, p, "sshe-pass2", &m.ConfirmPass, i18n.T("t_ssh_portability_export_confirm_placeholder"), i18n.T("t_ssh_portability_export_confirm_label"), true)
								})
							} else {
								// 实时纯文本预览区
								if r := m.PreviewResult; r != nil {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_portability_export_preview_label"), i18n.Tf("t_ssh_portability_export_summary", i18n.Args{
										"hosts":   r.HostCount,
										"folders": r.FolderCount,
									}))
								}
								ui.Scroll(c).MaxHeight(220).Radius(8).Background(p.Input).Border(1, p.Border).Children(func() {
									ui.Column(c).Selectable().Padding(10, 12).Direction(ui.LeftToRight).Children(func() {
										ui.Text(c, m.PreviewText).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text)
									})
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						if m.Format != sshcore.ExportFormatAgentDeckEncrypted {
							if uikit.RenderPillButton(c, p, "sshe-copy", uikit.IconCopy, i18n.T("t_ssh_portability_export_copy"), false) {
								a.copySSHExportToClipboard()
							}
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshe-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshe-save", uikit.IconUpload, i18n.T("t_ssh_portability_export_save")) {
							a.saveSSHExportToFile()
						}
					})
				})
			})
		})
	})
}
