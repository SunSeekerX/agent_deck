package ui

import (
	"agent_deck/internal/core/uikit"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/google/uuid"
)

var sshImportProtocolOrder = []sshcore.HostProtocol{
	sshcore.ProtocolSSH,
	sshcore.ProtocolRDP,
	sshcore.ProtocolTelnet,
	sshcore.ProtocolSerial,
	sshcore.ProtocolDocker,
	sshcore.ProtocolK8s,
}

// --- 万能智能导入与多格式导出状态控制 ---

func (a *Module) nextSSHImportParseSeq() uint64 {
	if a.sshWS == nil {
		return 0
	}
	a.sshWS.importParseSeq++
	a.sshWS.importModal.ParseSeq = a.sshWS.importParseSeq
	return a.sshWS.importParseSeq
}

func (a *Module) nextSSHImportCommitSeq() uint64 {
	if a.sshWS == nil {
		return 0
	}
	a.sshWS.importCommitSeq++
	a.sshWS.importModal.CommitSeq = a.sshWS.importCommitSeq
	return a.sshWS.importCommitSeq
}

func (a *Module) closeSSHImportModal() bool {
	if a.sshWS == nil {
		return true
	}
	m := &a.sshWS.importModal
	if m.Committing || a.sshWS.importCommitActive.Load() {
		return false
	}
	a.nextSSHImportParseSeq()
	m.Parsing = false
	m.Open = false
	return true
}

func (a *Module) openSSHImportModal(kind string) {
	if a.sshWS == nil {
		return
	}
	// 若后台导入仍在落库，仅重新展示当前导入弹窗，严禁清空或重置状态
	if a.sshWS.importModal.Committing || a.sshWS.importCommitActive.Load() {
		a.sshWS.importModal.Open = true
		return
	}
	defaultPath := ""
	showPaste := true
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "ssh_config", "openssh":
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cand := filepath.Join(home, ".ssh", "config")
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				defaultPath = cand
				showPaste = false
			}
		}
	case "mobaxterm", "file":
		showPaste = false
	}

	// 递增工作区级单调序号，确保上次关闭弹窗后滞留的后台解析结果绝不能覆盖新预览
	a.sshWS.importParseSeq++
	buf := editor.NewBuffer("")
	a.sshWS.importModal = sshImportModalState{
		Open:            true,
		FormatHint:      sshcore.ImportFormatAuto,
		FilePath:        defaultPath,
		PasteBuf:        buf,
		PasteEditor:     &editor.State{Buffer: buf, SoftWrap: true},
		ShowPasteEditor: showPaste,
		DuplicatePolicy: sshcore.DuplicateSkip,
		ParseSeq:        a.sshWS.importParseSeq,
		CommitSeq:       a.sshWS.importCommitSeq,
	}
	if defaultPath != "" {
		a.refreshSSHImportPreview()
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

// detectLocalFilePathInput 识别用户在剪贴板或文本框中直接粘贴的单行本地配置文件路径，免去手动切换文件选择器。
func detectLocalFilePathInput(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return "", false
	}
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return "", false
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			s = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(s[1:], "/"), `\`))
		}
	}
	info, err := os.Stat(s)
	if err != nil || info.IsDir() {
		return "", false
	}
	return s, true
}

func (a *Module) clearSSHImportModal() {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.importModal
	a.nextSSHImportParseSeq()
	m.Parsing = false
	m.FilePath = ""
	if m.PasteBuf != nil {
		m.PasteBuf.Set("")
	}
	m.Passphrase = ""
	m.Preview = nil
	m.EffectivePreview = nil
	m.Result = nil
	m.EnabledProtocols = nil
	m.ProtoCounts = nil
	m.FilterQuery = ""
	m.PreviewRev++
	m.cachedPrevPtr = nil
	m.cachedPrevLen = 0
	m.cachedMatchedIdx = nil
	m.ErrMsg = ""
	m.StatusMsg = ""
	m.ShowPasteEditor = true
}

func (a *Module) loadSSHImportFile(fp string) {
	if a.sshWS == nil {
		return
	}
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return
	}
	m := &a.sshWS.importModal
	m.FilePath = fp
	if m.PasteBuf != nil && m.PasteBuf.Len() > 0 {
		m.PasteBuf.Set("")
	}
	m.ShowPasteEditor = false
	m.Passphrase = ""
	m.ErrMsg = ""
	a.refreshSSHImportPreview()
}

func (a *Module) handleSSHImportDroppedFiles(paths []string) {
	if a.sshWS == nil || a.sshWS.importModal.Committing {
		return
	}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			a.loadSSHImportFile(p)
			return
		}
	}
}

func (a *Module) rebuildEffectiveImportPreview() {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.importModal
	m.Result = nil
	m.StatusMsg = ""
	m.PreviewRev++
	m.cachedPrevPtr = nil
	m.cachedPrevLen = 0
	m.cachedMatchedIdx = nil
	if m.Preview == nil {
		m.EffectivePreview = nil
		return
	}
	if len(m.ProtoCounts) <= 1 || m.EnabledProtocols == nil {
		pCopy := *m.Preview
		m.EffectivePreview = &pCopy
		return
	}
	filtered := sshcore.FilterImportPreviewByProtocols(*m.Preview, m.EnabledProtocols)
	m.EffectivePreview = &filtered
}

func filteredImportPreviewIndices(m *sshImportModalState, prev *sshcore.ImportPreview) []int {
	if m == nil || prev == nil || len(prev.Items) == 0 {
		return nil
	}
	if m.cachedPrevPtr == prev && m.cachedPrevLen == len(prev.Items) &&
		m.cachedFilterRev == m.PreviewRev && m.cachedFilterQuery == m.FilterQuery {
		return m.cachedMatchedIdx
	}
	q := strings.ToLower(strings.TrimSpace(m.FilterQuery))
	matched := make([]int, 0, len(prev.Items))
	if q == "" {
		for idx := range prev.Items {
			matched = append(matched, idx)
		}
	} else {
		for idx := range prev.Items {
			it := &prev.Items[idx]
			if !strings.Contains(strings.ToLower(it.Profile.Name), q) &&
				!strings.Contains(strings.ToLower(it.Profile.EndpointLabel()), q) &&
				!strings.Contains(strings.ToLower(it.FolderPath), q) &&
				!strings.Contains(strings.ToLower(string(it.Profile.EffectiveProtocol())), q) {
				continue
			}
			matched = append(matched, idx)
		}
	}
	m.cachedPrevPtr = prev
	m.cachedPrevLen = len(prev.Items)
	m.cachedFilterRev = m.PreviewRev
	m.cachedFilterQuery = m.FilterQuery
	m.cachedMatchedIdx = matched
	return matched
}

func (a *Module) activeImportPreview() *sshcore.ImportPreview {
	if a.sshWS == nil {
		return nil
	}
	m := &a.sshWS.importModal
	if m.EffectivePreview != nil {
		return m.EffectivePreview
	}
	return m.Preview
}

func (a *Module) applySSHImportParsedResult(seq uint64, sourceKind, sourceLabel string, prev sshcore.ImportPreview, err error, elapsed time.Duration) {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.importModal
	if !m.Open || seq != m.ParseSeq || seq != a.sshWS.importParseSeq {
		return
	}
	m.Parsing = false
	if err != nil {
		applog.L("ssh.import").Warn("ssh import parse failed",
			"source_kind", sourceKind,
			"source", sourceLabel,
			"format", string(prev.DetectedFormat),
			"encoding", prev.DetectedEncoding,
			"elapsed_ms", elapsed.Milliseconds(),
			"error", err,
		)
		// 即使解密口令错，也保留 NeedsPassphrase / EncryptedMeta 方便继续重试口令
		if prev.DetectedFormat == sshcore.ImportFormatAgentDeckEncrypted {
			prev.NeedsPassphrase = true
			pCopy := prev
			m.Preview = &pCopy
			m.EffectivePreview = &pCopy
		}
		m.ErrMsg = i18n.FormatError(err)
		return
	}

	pCopy := prev
	m.Preview = &pCopy
	m.ProtoCounts = sshcore.ImportPreviewProtocolCounts(pCopy)
	if len(m.ProtoCounts) > 0 {
		m.EnabledProtocols = make(map[sshcore.HostProtocol]bool, len(m.ProtoCounts))
		for proto := range m.ProtoCounts {
			m.EnabledProtocols[proto] = true
		}
	} else {
		m.EnabledProtocols = nil
	}
	m.FilterQuery = ""
	a.rebuildEffectiveImportPreview()

	applog.L("ssh.import").Info("ssh import preview parsed",
		"source_kind", sourceKind,
		"source", sourceLabel,
		"format", string(pCopy.DetectedFormat),
		"encoding", pCopy.DetectedEncoding,
		"items", len(pCopy.Items),
		"folders", len(pCopy.Folders),
		"duplicates", pCopy.DuplicateCount,
		"warnings", len(pCopy.Warnings),
		"elapsed_ms", elapsed.Milliseconds(),
	)

	if !pCopy.NeedsPassphrase && !hasImportablePreviewData(&pCopy) {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_hosts")
	}
}

func (a *Module) refreshSSHImportPreview() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.importModal
	// 无论后续是否因空输入提前返回，先递增单调序号并结束旧解析态，防止在途旧任务回写过时预览
	seq := a.nextSSHImportParseSeq()
	m.Parsing = false
	m.ErrMsg = ""
	m.StatusMsg = ""
	m.Result = nil
	m.Preview = nil
	m.EffectivePreview = nil
	m.ProtoCounts = nil
	m.EnabledProtocols = nil
	m.PreviewRev++
	m.cachedPrevPtr = nil
	m.cachedPrevLen = 0
	m.cachedMatchedIdx = nil

	fp := strings.TrimSpace(m.FilePath)
	raw := ""
	if m.PasteBuf != nil {
		raw = m.PasteBuf.String()
	}

	sourceKind := "paste"
	sourceLabel := "paste"
	usePaste := m.ShowPasteEditor && strings.TrimSpace(raw) != ""
	if fp != "" && !usePaste {
		sourceKind = "file"
		sourceLabel = filepath.Base(fp)
	} else {
		if strings.TrimSpace(raw) == "" {
			if fp != "" {
				sourceKind = "file"
				sourceLabel = filepath.Base(fp)
			} else {
				m.ErrMsg = i18n.T("t_ssh_portability_err_empty_input")
				return
			}
		} else {
			// 若用户把本地文件路径直接贴进文本框，自动识别并转为本地文件读取
			if detectedPath, ok := detectLocalFilePathInput(raw); ok {
				fp = detectedPath
				m.FilePath = detectedPath
				if m.PasteBuf != nil {
					m.PasteBuf.Set("")
				}
				m.ShowPasteEditor = false
				sourceKind = "file"
				sourceLabel = filepath.Base(fp)
			} else {
				m.FilePath = ""
			}
		}
	}

	existingSnap := append([]sshcore.HostProfile(nil), ws.hosts...)
	passphrase := m.Passphrase

	runParse := func() (sshcore.ImportPreview, error, time.Duration) {
		t0 := time.Now()
		var (
			prev sshcore.ImportPreview
			err  error
		)
		if sourceKind == "file" {
			prev, err = sshcore.ParseUniversalImportFile(existingSnap, fp, sshcore.ImportFormatAuto, passphrase)
		} else {
			prev, err = sshcore.ParseUniversalImport(existingSnap, raw, "paste", sshcore.ImportFormatAuto, passphrase)
		}
		return prev, err, time.Since(t0)
	}

	// 真实窗口下异步读盘与解析，避免大文件阻塞 UI 主线程；无头测试直接同步执行确保确定性
	if a.win() != nil && (sourceKind == "file" || len(raw) > 4096) {
		m.Parsing = true
		go func() {
			defer applog.Recover("ssh.import", "parse_preview", nil)
			prev, err, elapsed := runParse()
			a.updateUI(func() {
				a.applySSHImportParsedResult(seq, sourceKind, sourceLabel, prev, err, elapsed)
			})
		}()
		return
	}

	prev, err, elapsed := runParse()
	a.applySSHImportParsedResult(seq, sourceKind, sourceLabel, prev, err, elapsed)
}

func (a *Module) commitImportModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.importModal
	if m.Committing || m.Parsing {
		return
	}
	if m.Result != nil {
		a.refreshSSHImportPreview()
		return
	}
	if m.Preview == nil {
		a.refreshSSHImportPreview()
		if m.Parsing {
			return
		}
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
		if m.Parsing || m.Preview == nil || m.Preview.NeedsPassphrase || m.ErrMsg != "" {
			return
		}
	}

	effPrev := a.activeImportPreview()
	if effPrev == nil {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_hosts")
		return
	}
	if len(m.Preview.Items) > 0 && len(effPrev.Items) == 0 && len(m.ProtoCounts) > 1 {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_proto_selected")
		return
	}
	if !hasImportablePreviewData(effPrev) {
		m.ErrMsg = i18n.T("t_ssh_portability_err_no_hosts")
		return
	}

	policy := m.DuplicatePolicy
	if policy == "" {
		policy = sshcore.DuplicateSkip
	}

	if a.isDemo() {
		res := a.applyDemoImportPreview(*effPrev, policy)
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

	prevCopy := *effPrev
	store := ws.store
	m.ErrMsg = ""
	seq := a.nextSSHImportCommitSeq()

	finishCommit := func(res sshcore.ImportResult, err error, elapsed time.Duration) {
		if a.sshWS == nil || a.sshWS.importModal.CommitSeq != seq || a.sshWS.importCommitSeq != seq {
			return
		}
		im := &a.sshWS.importModal
		im.Committing = false
		im.Result = &res
		im.StatusMsg = i18n.Tf("t_ssh_portability_import_done_desc", i18n.Args{
			"added": res.HostsImported, "updated": res.HostsUpdated,
			"skipped": res.HostsSkipped, "folders": res.FoldersCreated,
		})
		a.reloadSSHStoreLocked()
		if err != nil {
			applog.L("ssh.import").Error("ssh import commit failed",
				"format", string(prevCopy.DetectedFormat),
				"encoding", prevCopy.DetectedEncoding,
				"policy", string(policy),
				"items", len(prevCopy.Items),
				"folders", len(prevCopy.Folders),
				"elapsed_ms", elapsed.Milliseconds(),
				"error", err,
			)
			im.ErrMsg = i18n.FormatError(err)
			return
		}
		applog.L("ssh.import").Info("ssh import committed",
			"format", res.DetectedFormat,
			"encoding", prevCopy.DetectedEncoding,
			"policy", string(policy),
			"added", res.HostsImported,
			"updated", res.HostsUpdated,
			"skipped", res.HostsSkipped,
			"folders", res.FoldersCreated,
			"warnings", len(res.Warnings),
			"elapsed_ms", elapsed.Milliseconds(),
		)
		if len(res.CommitWarnings) > 0 {
			// 仅记录落库提交阶段生成的结构化失败原因（不含解析期可能夹带位置式明文密码的原始文本行）
			sampleN := min(len(res.CommitErrors), 5)
			applog.L("ssh.import").Warn("ssh import completed with commit failures",
				"format", res.DetectedFormat,
				"count", len(res.CommitWarnings),
				"added", res.HostsImported,
				"updated", res.HostsUpdated,
				"skipped", res.HostsSkipped,
				"errors", res.CommitErrors[:sampleN],
			)
		} else if len(res.Warnings) > 0 {
			// 仅解析期警告：绝不输出可能包含简写行位置式密码的原始警告文本
			applog.L("ssh.import").Warn("ssh import completed with warnings",
				"format", res.DetectedFormat,
				"count", len(res.Warnings),
				"added", res.HostsImported,
				"updated", res.HostsUpdated,
				"skipped", res.HostsSkipped,
			)
		}
		desc := i18n.Tf("t_ssh_portability_import_done_desc", i18n.Args{
			"added":   res.HostsImported,
			"updated": res.HostsUpdated,
			"skipped": res.HostsSkipped,
			"folders": res.FoldersCreated,
		})
		if len(res.CommitWarnings) > 0 {
			// 落库阶段存在真实保存失败：保留弹窗并把具体原因写入可划选可一键复制的错误横幅与告警区
			errN := min(len(res.CommitWarnings), 6)
			im.ErrMsg = strings.Join(res.CommitWarnings[:errN], "\n")
			desc += i18n.Tf("t_ssh_portability_import_done_warn_suffix", i18n.Args{"warnings": len(res.CommitWarnings)})
			a.pushToast(i18n.T("t_ssh_portability_import_result_title"), desc, "warning")
			return
		}
		if len(res.Warnings) > 0 {
			a.pushToast(i18n.T("t_ssh_portability_import_result_title"), desc, "warning")
			return
		}
		a.nextSSHImportParseSeq()
		im.Parsing = false
		im.Open = false
		a.pushToast(i18n.T("t_ssh_portability_import_done_title"), desc, "success")
	}

	if a.win() != nil {
		m.Committing = true
		commitCtx, cancelCommit := context.WithCancel(context.Background())
		ws.importCommitMu.Lock()
		ws.importCommitCancel = cancelCommit
		ws.importCommitMu.Unlock()
		ws.importCommitActive.Store(true)
		ws.importCommitWG.Add(1)
		go func() {
			defer applog.Recover("ssh.import", "commit_import", nil)
			var (
				res     sshcore.ImportResult
				err     error
				elapsed time.Duration
			)
			func() {
				defer func() {
					cancelCommit()
					ws.importCommitMu.Lock()
					ws.importCommitCancel = nil
					ws.importCommitMu.Unlock()
					ws.importCommitActive.Store(false)
					ws.importCommitWG.Done()
				}()
				t0 := time.Now()
				res, err = sshcore.ApplyImportPreviewContext(commitCtx, store, prevCopy, policy)
				elapsed = time.Since(t0)
			}()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				applog.L("ssh.import").Warn("ssh import stopped before completion",
					"added", res.HostsImported, "updated", res.HostsUpdated,
					"folders", res.FoldersCreated, "error", err)
			}
			if a.isStopped() {
				return
			}
			a.updateUI(func() {
				finishCommit(res, err, elapsed)
			})
		}()
		return
	}

	t0 := time.Now()
	res, err := sshcore.ApplyImportPreview(store, prevCopy, policy)
	finishCommit(res, err, time.Since(t0))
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
				Expanded: false,
			}
			ws.folders = append(ws.folders, nf)
			ws.folderExpanded[nf.ID] = false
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
	ws.treeRev++
	ws.expandedRev++
	ws.snippetsRev++
	ws.hlRulesRev++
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

	var (
		res sshcore.ExportResult
		err error
	)
	opts := sshcore.ExportOptions{
		Format:         m.Format,
		IncludeSecrets: m.IncludeSecrets,
	}
	if m.IncludeSecrets && !a.isDemo() && ws.store != nil {
		res, err = sshcore.ExportFromStore(ws.store, opts)
	} else {
		res, err = sshcore.ExportDatasetContent(a.currentExportDataset(), opts)
	}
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

// --- 万能导入预览弹窗（零 Tab 单页流 + 整窗拖放 + 全文可复制） & 多格式导出弹窗 UI ---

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

func importProtocolShortLabel(proto sshcore.HostProtocol) string {
	switch proto {
	case sshcore.ProtocolRDP:
		return "RDP"
	case sshcore.ProtocolTelnet:
		return "Telnet"
	case sshcore.ProtocolSerial:
		return "Serial"
	case sshcore.ProtocolDocker:
		return "Docker"
	case sshcore.ProtocolK8s:
		return "K8s"
	default:
		return "SSH"
	}
}

func (a *Module) browseSSHImportFileAsync() {
	if a.isDemo() || a.sshWS == nil || a.sshWS.importModal.Committing {
		return
	}
	pickTitle := i18n.T("t_ssh_dialog_pick_import_file")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win(),
			Title:  pickTitle,
		})
		if err == nil && len(paths) > 0 {
			a.updateUI(func() {
				a.loadSSHImportFile(paths[0])
			})
		}
	}()
}

type importPreviewRowItem struct {
	idx            int
	item           sshcore.ParsedHostItem
	showProtoBadge bool
}

func (a *Module) renderSSHImportModal(p uikit.Palette) {
	c := ui.Current()
	m := &a.sshWS.importModal
	panelW := a.sshModalWidth(710, 750)
	winH := c.Size().Peek().Height
	maxH := float32(740)
	if winH > 0 && winH-40-uikit.DialogMaskHintReserve < maxH {
		maxH = max(float32(380), winH-40-uikit.DialogMaskHintReserve)
	}
	modalDragOver := ui.NewSignal(false)
	filterRev := ui.NewSignal[uint64](0)

	if !m.Open {
		return
	}
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_import_modal", uikit.DialogMaskLockOptions{
			Busy: func() bool {
				a.portRev.Track()
				a.modalRev.Track()
				return m.Committing || a.sshWS.importCommitActive.Load()
			},
			OnClose: a.modalRev.Action(func() {
				a.closeSSHImportModal()
			}),
		})
		back := ui.Box().Key("sshi-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("sshi-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_portability_import_title")

			panel := ui.Column().Key("sshi-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(maxH), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)

				panel.OnFileDragOver(func(over bool) {
					modalDragOver.Set(over)
				})
				panel.OnFileDrop(func(files []string) {
					modalDragOver.Set(false)
					if len(files) > 0 {
						a.handleSSHImportDroppedFiles(files)
						a.bumpPort()
						a.bumpModal()
					}
				})

				panel.Children(func() {
					// 顶栏
					ui.Row().Unselectable().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Icon(uikit.IconDownload).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						ui.DynamicOn(func() [3]string {
							a.portRev.Track()
							a.modalRev.Track()
							if m.Preview == nil {
								return [3]string{}
							}
							return [3]string{"1", string(m.Preview.DetectedFormat), strings.TrimSpace(m.Preview.DetectedEncoding)}
						}, func(k [3]string) {
							if k[0] == "1" && m.Preview != nil {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_portability_format_detected", i18n.Args{
									"format": importFormatLabel(m.Preview.DetectedFormat),
								}))
								if enc := k[2]; enc != "" && enc != "UTF-8" {
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_ssh_portability_encoding_converted", i18n.Args{
										"encoding": enc,
									}))
								}
							} else {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_ssh_portability_format_auto"))
							}
						})
						uikit.RenderIconButton(p, "sshi-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							a.closeSSHImportModal()
							a.bumpModal()
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					// 主体内容（可滚动、全文可选中复制，零 Tab 单页操作流；ScrollView 稳定挂载在外层）
					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.Column().Disabled(func() bool {
							a.portRev.Track()
							a.modalRev.Track()
							return m.Committing
						}).Style(style.Padding(12, 16), style.Gap(10)).Children(func() {
							// 上半区：来源区 + 错误横幅 + 解锁区 + 重复策略 + 协议筛选（按语义快照键细粒度更新）
							ui.DynamicOn(func() uint64 {
								a.portRev.Track()
								a.modalRev.Track()
								h := newSSHHash64()
								h.writeString(strings.TrimSpace(m.FilePath))
								h.writeBool(m.ShowPasteEditor)
								if m.PasteBuf != nil {
									h.writeBool(m.PasteBuf.Len() > 0)
								}
								h.writeString(m.StatusMsg)
								h.writeString(m.ErrMsg)
								h.writeBool(m.Parsing)
								h.writeString(string(m.DuplicatePolicy))
								h.writeBool(m.Result != nil)
								if m.Preview != nil {
									h.writeBool(true)
									h.writeBool(m.Preview.NeedsPassphrase)
									h.writeString(string(m.Preview.DetectedFormat))
									if meta := m.Preview.EncryptedMeta; meta != nil {
										h.writeInt(meta.HostCount)
										h.writeInt(meta.FolderCount)
										h.writeInt(meta.TunnelCount)
										h.writeInt(meta.SnippetCount)
									}
								}
								h.writeInt(len(m.ProtoCounts))
								for _, proto := range sshImportProtocolOrder {
									h.writeInt(m.ProtoCounts[proto])
									h.writeBool(m.EnabledProtocols[proto])
								}
								return h.sum()
							}, func(_ uint64) {
								hasAnyInput := strings.TrimSpace(m.FilePath) != "" || m.Preview != nil || (m.PasteBuf != nil && m.PasteBuf.Len() > 0)

								ui.Column().Key("sshi-src-card").Style(
									style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(9),
									style.BorderWidth(1.5),
									style.Background(func() style.Color {
										if modalDragOver.Get() {
											return p.AccentSoft
										}
										return p.SurfaceSub
									}),
									style.BorderColor(func() style.Color {
										if modalDragOver.Get() {
											return p.Accent
										}
										return p.Border
									}),
								).Children(func() {
									ui.Row().Unselectable().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
										if strings.TrimSpace(m.FilePath) == "" && m.Preview == nil {
											uikit.RenderPrimaryAction(p, "sshi-pick-top", uikit.IconFolder, i18n.T("t_ssh_modal_import_pick_file"), func() {
												a.browseSSHImportFileAsync()
											})
										} else {
											uikit.RenderPillButton(p, "sshi-pick-top", uikit.IconFolder, i18n.T("t_ssh_portability_btn_change_file"), false, func() {
												a.browseSSHImportFileAsync()
											})
										}
										uikit.RenderPillButton(p, "sshi-load-sshcfg", uikit.IconKey, i18n.T("t_ssh_portability_quick_ssh_cfg"), false, func() {
											if home, err := os.UserHomeDir(); err == nil && home != "" {
												a.loadSSHImportFile(filepath.Join(home, ".ssh", "config"))
												a.bumpPort()
											}
										})
										uikit.RenderPillButton(p, "sshi-clip", uikit.IconCopy, i18n.T("t_ssh_portability_btn_paste_clip"), false, func() {
											if !a.isDemo() {
												if txt := mygo.Clipboard.ReadText(); strings.TrimSpace(txt) != "" {
													if detectedPath, ok := detectLocalFilePathInput(txt); ok {
														a.loadSSHImportFile(detectedPath)
													} else if m.PasteBuf != nil {
														m.FilePath = ""
														m.PasteBuf.Set(txt)
														m.ShowPasteEditor = true
														a.refreshSSHImportPreview()
													}
													a.bumpPort()
												}
											}
										})
										uikit.RenderToggleChip(p, "sshi-paste-tgl", i18n.T("t_ssh_portability_btn_paste_toggle"), m.ShowPasteEditor, func() {
											m.ShowPasteEditor = !m.ShowPasteEditor
											a.bumpPort()
										})
										ui.Spacer()
										if hasAnyInput {
											uikit.RenderPillButton(p, "sshi-clr", uikit.IconTrash, i18n.T("t_ssh_portability_btn_clear"), false, func() {
												a.clearSSHImportModal()
												a.bumpPort()
											})
										}
									})

									ui.Show(modalDragOver.Get, func() {
										ui.Text(i18n.T("t_ssh_portability_drop_active")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent))
									}, func() {
										ui.Text(i18n.T("t_ssh_portability_drop_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
									})

									if strings.TrimSpace(m.FilePath) != "" {
										ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
											ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
											ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
												a.renderSSHLTRInput(p, "sshi-path", &m.FilePath, `C:\Users\name\.ssh\config`, i18n.T("t_ssh_modal_import_path_a11y"), false)
											})
											uikit.RenderPillButton(p, "sshi-reparse-file", uikit.IconRefresh, i18n.T("t_ssh_portability_btn_reparse"), false, func() {
												a.refreshSSHImportPreview()
												a.bumpPort()
											})
										})
									}

									if m.ShowPasteEditor {
										ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
											ui.Row().Unselectable().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
												ui.Text(i18n.T("t_ssh_portability_paste_label")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1))
												a.renderSSHTinyBtn(p, "sshi-sample", uikit.IconSparkle, i18n.T("t_ssh_portability_btn_fill_sample"), false, func() {
													if m.PasteBuf != nil {
														m.FilePath = ""
														m.PasteBuf.Set(i18n.T("t_ssh_portability_sample_text"))
														a.refreshSSHImportPreview()
														a.bumpPort()
													}
												})
												a.renderSSHTinyBtn(p, "sshi-parse-paste", uikit.IconRefresh, i18n.T("t_ssh_portability_btn_parse"), false, func() {
													m.FilePath = ""
													a.refreshSSHImportPreview()
													a.bumpPort()
												})
											})
											if m.PasteBuf == nil {
												m.PasteBuf = editor.NewBuffer("")
												m.PasteEditor = &editor.State{Buffer: m.PasteBuf, SoftWrap: true}
											}
											uikit.AttachEditorFont(m.PasteEditor, p, -1)
											ui.Box().Style(style.Width(style.Fill), style.Height(112), style.Radius(8), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
												editor.View(m.PasteEditor).Style(style.Width(style.Fill), style.Height(style.Fill))
											})
										})
									}
								})

								if m.StatusMsg != "" {
									ui.Text(m.StatusMsg).Selectable().Key("sshi-result-summary").Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
								}
								if m.ErrMsg != "" {
									ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(8), style.Radius(7), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)), style.Align(style.Center)).Children(func() {
										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
										ui.Text(m.ErrMsg).Selectable().Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(0))
										ui.Box().Unselectable().Style(style.NoShrink(true)).Children(func() {
											uikit.RenderPillButton(p, "sshi-copy-err", uikit.IconCopy, i18n.T("t_ssh_portability_btn_copy_error"), false, func() {
												copyError := m.ErrMsg
												if m.Result != nil && len(m.Result.CommitWarnings) > 0 {
													copyError = strings.Join(m.Result.CommitWarnings, "\n")
												}
												a.copyTextToClipboard(i18n.T("t_ssh_portability_error_copied_label"), copyError)
											})
										})
									})
								}

								if m.Parsing {
									ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(6), style.Radius(7), style.Background(p.AccentSoft), style.Align(style.Center)).Children(func() {
										ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
										ui.Text(i18n.T("t_ssh_portability_parsing_busy")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.Grow(1))
									})
								}

								if m.Preview != nil && m.Preview.NeedsPassphrase {
									ui.Column().Style(style.Padding(10, 12), style.Gap(7), style.Radius(9), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder)).Children(func() {
										ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
											ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
											ui.Text(i18n.T("t_ssh_portability_enc_detected")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Accent))
										})
										if meta := m.Preview.EncryptedMeta; meta != nil {
											ui.Text(i18n.Tf("t_ssh_portability_enc_meta", i18n.Args{
												"hosts":    meta.HostCount,
												"folders":  meta.FolderCount,
												"tunnels":  meta.TunnelCount,
												"snippets": meta.SnippetCount,
											})).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
										}
										uikit.RenderFieldLabel(p, i18n.T("t_ssh_portability_enc_pass_label"), "")
										ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
											ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
												a.renderSSHLTRInput(p, "sshi-enc-pass", &m.Passphrase, i18n.T("t_ssh_portability_enc_pass_placeholder"), i18n.T("t_ssh_portability_enc_pass_label"), true)
											})
											uikit.RenderPrimaryAction(p, "sshi-unlock", uikit.IconKey, i18n.T("t_ssh_portability_enc_unlock"), func() {
												a.refreshSSHImportPreview()
												a.bumpPort()
											})
										})
									})
								}

								ui.Row().Unselectable().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
									ui.Text(i18n.T("t_ssh_portability_dup_policy_label")+":").Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
									for _, opt := range []struct {
										val   sshcore.DuplicatePolicy
										label string
									}{
										{sshcore.DuplicateSkip, i18n.T("t_ssh_portability_dup_skip")},
										{sshcore.DuplicateOverwrite, i18n.T("t_ssh_portability_dup_overwrite")},
										{sshcore.DuplicateKeepBoth, i18n.T("t_ssh_portability_dup_keep_both")},
									} {
										optCopy := opt
										uikit.RenderToggleChip(p, "sshi-dup-"+string(optCopy.val), optCopy.label, m.DuplicatePolicy == optCopy.val, func() {
											m.DuplicatePolicy = optCopy.val
											a.bumpPort()
										})
									}
								})

								if m.Preview != nil && !m.Preview.NeedsPassphrase && m.Preview.DetectedFormat == sshcore.ImportFormatMobaXterm {
									ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(7), style.Radius(7), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Align(style.Center)).Children(func() {
										ui.Icon(uikit.IconInfo).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
										ui.Text(i18n.T("t_ssh_portability_mobaxterm_no_passwords_hint")).Selectable().Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.Grow(1), style.MinWidth(0))
									})
								}

								if m.Preview != nil && !m.Preview.NeedsPassphrase && len(m.ProtoCounts) > 1 {
									allSelected := true
									for proto := range m.ProtoCounts {
										if !m.EnabledProtocols[proto] {
											allSelected = false
											break
										}
									}
									onlySSHSelected := m.ProtoCounts[sshcore.ProtocolSSH] > 0 && m.EnabledProtocols[sshcore.ProtocolSSH]
									if onlySSHSelected {
										for proto := range m.ProtoCounts {
											if proto != sshcore.ProtocolSSH && m.EnabledProtocols[proto] {
												onlySSHSelected = false
												break
											}
										}
									}

									ui.Row().Unselectable().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(6), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_ssh_portability_proto_filter_label")+":").Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
										for _, proto := range sshImportProtocolOrder {
											protoCopy := proto
											cnt := m.ProtoCounts[protoCopy]
											if cnt == 0 {
												continue
											}
											lbl := fmt.Sprintf("%s (%d)", importProtocolShortLabel(protoCopy), cnt)
											uikit.RenderToggleChip(p, "sshi-proto-"+string(protoCopy), lbl, m.EnabledProtocols[protoCopy], func() {
												if m.EnabledProtocols == nil {
													m.EnabledProtocols = make(map[sshcore.HostProtocol]bool)
												}
												m.EnabledProtocols[protoCopy] = !m.EnabledProtocols[protoCopy]
												a.rebuildEffectiveImportPreview()
												a.bumpPort()
											})
										}
										ui.Spacer()
										if m.ProtoCounts[sshcore.ProtocolSSH] > 0 && !onlySSHSelected {
											a.renderSSHTinyBtn(p, "sshi-proto-only-ssh", nil, i18n.T("t_ssh_portability_proto_only_ssh"), false, func() {
												m.EnabledProtocols = map[sshcore.HostProtocol]bool{sshcore.ProtocolSSH: true}
												a.rebuildEffectiveImportPreview()
												a.bumpPort()
											})
										}
										if !allSelected {
											a.renderSSHTinyBtn(p, "sshi-proto-all", nil, i18n.T("t_ssh_portability_proto_select_all"), false, func() {
												m.EnabledProtocols = make(map[sshcore.HostProtocol]bool, len(m.ProtoCounts))
												for proto := range m.ProtoCounts {
													m.EnabledProtocols[proto] = true
												}
												a.rebuildEffectiveImportPreview()
												a.bumpPort()
											})
										}
									})
								}
							})

							// 解析预览卡片（搜索框稳定驻留，虚拟化 ui.List 细粒度响应过滤）
							ui.Show(func() bool {
								a.portRev.Track()
								a.modalRev.Track()
								effPrev := a.activeImportPreview()
								return effPrev != nil && !effPrev.NeedsPassphrase
							}, func() {
								ui.Column().Style(style.Padding(9, 11), style.Gap(6), style.Radius(9), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
										ui.Text(func() string {
											a.portRev.Track()
											a.modalRev.Track()
											prev := a.activeImportPreview()
											if prev == nil {
												return ""
											}
											return i18n.Tf("t_ssh_portability_preview_header", i18n.Args{
												"total":   len(prev.Items),
												"folders": len(prev.Folders),
												"dups":    prev.DuplicateCount,
											})
										}).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
										ui.Show(func() bool {
											a.portRev.Track()
											a.modalRev.Track()
											prev := a.activeImportPreview()
											return prev != nil && (len(prev.Tunnels) > 0 || len(prev.Snippets) > 0)
										}, func() {
											renderSSHBadgeReactive(p, p.AccentSoft, p.Accent, func() string {
												a.portRev.Track()
												a.modalRev.Track()
												prev := a.activeImportPreview()
												if prev == nil {
													return ""
												}
												return i18n.Tf("t_ssh_portability_preview_extra", i18n.Args{
													"tunnels":  len(prev.Tunnels),
													"snippets": len(prev.Snippets),
												})
											})
										})
									})

									ui.Show(func() bool {
										a.portRev.Track()
										a.modalRev.Track()
										prev := a.activeImportPreview()
										return prev != nil && len(prev.Items) > 12
									}, func() {
										ui.Row().Style(style.Width(style.Fill), style.Height(27), style.Padding(0, 8), style.Gap(5), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
											ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
											filterSig := uikit.BindString(&m.FilterQuery, func(_ string) {
												filterRev.Set(filterRev.Peek() + 1)
											})
											ui.Watch(func() string {
												a.portRev.Track()
												a.modalRev.Track()
												return m.FilterQuery
											}, func(next, _ string) {
												if filterSig.Peek() != next {
													filterSig.Set(next)
												}
											})
											ui.TextInputBase(filterSig).
												Placeholder(i18n.T("t_ssh_portability_preview_filter_placeholder")).
												Key("sshi-filter").
												Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
												Label(i18n.T("t_ssh_portability_preview_filter_placeholder"))
										})
									})

									const importPreviewRowH = float32(28)
									const importPreviewRowGap = float32(4)
									ui.Show(func() bool {
										a.portRev.Track()
										a.modalRev.Track()
										filterRev.Get()
										prev := a.activeImportPreview()
										return prev != nil && len(filteredImportPreviewIndices(m, prev)) > 0
									}, func() {
										itemsFn := func() []importPreviewRowItem {
											a.portRev.Track()
											a.modalRev.Track()
											filterRev.Get()
											prev := a.activeImportPreview()
											if prev == nil {
												return nil
											}
											matchedIdx := filteredImportPreviewIndices(m, prev)
											showProtoBadge := len(m.ProtoCounts) > 1
											rows := make([]importPreviewRowItem, 0, len(matchedIdx))
											for _, idx := range matchedIdx {
												if idx >= 0 && idx < len(prev.Items) {
													rows = append(rows, importPreviewRowItem{
														idx:            idx,
														item:           prev.Items[idx],
														showProtoBadge: showProtoBadge,
													})
												}
											}
											return rows
										}
										ui.List(itemsFn, func(row importPreviewRowItem) int {
											return row.idx
										}, func(row importPreviewRowItem, _ ui.ListRow) {
											it := row.item
											proto := it.Profile.EffectiveProtocol()
											ui.Row().Key(fmt.Sprintf("imp-prev-%d", row.idx)).Style(style.Width(style.Fill), style.Height(importPreviewRowH), style.Padding(0, 8), style.Gap(6), style.Radius(6), style.Background(p.SurfaceSub), style.Align(style.Center)).Children(func() {
												if it.Duplicate {
													uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_ssh_portability_badge_dup"))
												} else {
													uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_portability_badge_new"))
												}
												if row.showProtoBadge || proto != sshcore.ProtocolSSH {
													protoBg := p.Card
													protoFg := p.TextSecondary
													if proto != sshcore.ProtocolSSH {
														protoBg = p.AccentSoft
														protoFg = p.Accent
													}
													uikit.RenderBadge(p, protoBg, protoFg, importProtocolShortLabel(proto))
												}
												ui.Text(it.Profile.Name).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true))
												ui.Text(a.maskSSHEndpoint(it.Profile.EndpointLabel())).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).Direction(ui.LeftToRight)
												if it.FolderPath != "" {
													uikit.RenderBadge(p, p.Card, p.TextMuted, uikit.TruncateText(it.FolderPath, 20))
												}
												if it.Profile.Password != "" || it.Profile.KeyPath != "" {
													uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_ssh_portability_badge_has_secret"))
												}
											})
										}).RowHeight(importPreviewRowH + importPreviewRowGap).Key("sshi-prev-list").
											Style(
												style.Width(style.Fill),
												style.Height(func() style.Length {
													a.portRev.Track()
													a.modalRev.Track()
													filterRev.Get()
													prev := a.activeImportPreview()
													n := len(filteredImportPreviewIndices(m, prev))
													return style.Px(min(float32(208), float32(n)*(importPreviewRowH+importPreviewRowGap)))
												}),
												style.Gap(importPreviewRowGap),
											)
									})

									ui.DynamicOn(func() uint64 {
										a.portRev.Track()
										a.modalRev.Track()
										prev := a.activeImportPreview()
										if prev == nil {
											return 0
										}
										warnings := prev.Warnings
										if m.Result != nil {
											warnings = m.Result.Warnings
										}
										h := newSSHHash64()
										h.writeInt(len(warnings))
										for _, w := range warnings[:min(len(warnings), 6)] {
											h.writeString(w)
										}
										return h.sum()
									}, func(_ uint64) {
										prev := a.activeImportPreview()
										if prev == nil {
											return
										}
										warnings := prev.Warnings
										if m.Result != nil {
											warnings = m.Result.Warnings
										}
										if len(warnings) > 0 {
											ui.Column().Style(style.Padding(7, 9), style.Gap(4), style.Radius(6), style.Background(p.WarningSoft)).Children(func() {
												ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
													ui.Text(i18n.Tf("t_ssh_portability_warn_count", i18n.Args{"count": len(warnings)})).
														Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.Grow(1))
													ui.Box().Unselectable().Style(style.NoShrink(true)).Children(func() {
														a.renderSSHTinyBtn(p, "sshi-copy-warns", uikit.IconCopy, i18n.T("t_ssh_portability_btn_copy_warnings"), false, func() {
															a.copyTextToClipboard(i18n.T("t_ssh_portability_warnings_copied_label"), strings.Join(warnings, "\n"))
														})
													})
												})
												warnLim := min(len(warnings), 6)
												for wi := 0; wi < warnLim; wi++ {
													ui.Text(warnings[wi]).Selectable().Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary))
												}
											})
										}
									})
								})
							}, func() {
								ui.Show(func() bool {
									a.portRev.Track()
									a.modalRev.Track()
									return m.Preview == nil && !m.Parsing
								}, func() {
									ui.Row().Style(style.Padding(10, 12), style.Radius(8), style.Background(p.SurfaceSub)).Children(func() {
										ui.Text(i18n.T("t_ssh_portability_preview_empty")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
									})
								})
							})
						})
					})

					// 底部操作栏（稳定挂载，仅响应式更新文案与禁用态）
					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Unselectable().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Show(func() bool {
							a.portRev.Track()
							a.modalRev.Track()
							return m.Committing
						}, func() {
							ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.T("t_ssh_portability_importing_busy")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent))
						})
						ui.Spacer()
						renderSSHPillButtonReactive(p, "sshi-cancel", nil, func() string {
							a.portRev.Track()
							a.modalRev.Track()
							if m.Result != nil {
								return i18n.T("t_ssh_action_close")
							}
							return i18n.T("t_ssh_action_cancel")
						}, func() {
							a.closeSSHImportModal()
							a.bumpModal()
						})

						submitLabelFn := func() string {
							a.portRev.Track()
							a.modalRev.Track()
							effPrev := a.activeImportPreview()
							if m.Committing {
								return i18n.T("t_ssh_portability_importing_busy")
							}
							if m.Result != nil {
								return i18n.T("t_ssh_portability_btn_reparse")
							}
							if effPrev != nil && !effPrev.NeedsPassphrase && len(effPrev.Items) > 0 {
								effCount := len(effPrev.Items)
								if m.DuplicatePolicy == sshcore.DuplicateSkip {
									effCount = max(0, effCount-effPrev.DuplicateCount)
								}
								return i18n.Tf("t_ssh_portability_confirm_import", i18n.Args{"count": effCount})
							}
							return i18n.T("t_ssh_modal_import_submit")
						}
						subBtn := ui.ButtonBase().Key("pa-sshi-go").Disabled(func() bool {
							a.portRev.Track()
							a.modalRev.Track()
							return m.Committing || m.Parsing
						}).Style(
							style.MinHeight(29), style.Padding(5, 13), style.Radius(p.ControlRadius),
							style.Align(style.Center), style.Justify(style.Center), style.Gap(5),
							style.Cursor(style.CursorPointer), style.NoShrink(true),
							style.Background(p.Accent), uikit.ControlMotion,
							style.Hover(style.Background(p.AccentHover)),
						).Label(submitLabelFn)
						subBtn.Children(func() {
							ui.Icon(uikit.IconDownload).Style(style.Width(13), style.Height(13), style.TextColor(p.AccentText), style.NoShrink(true))
							ui.Text(submitLabelFn).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.AccentText), style.SingleLine(true))
						})
						subBtn.OnClick(uikit.Action(func() {
							a.commitImportModal()
							a.bumpPort()
							a.bumpTreeAndChrome()
						}))
					})
				})
			})
	})
}

func (a *Module) renderSSHExportModal(p uikit.Palette) {
	m := &a.sshWS.exportModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(620, 660)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_export_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshe-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(32), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 32)
		ui.Column().Key("sshe-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_portability_export_title")

			panel := ui.Column().Key("sshe-panel").Selectable().Style(style.Width(panelW), style.MaxHeight(680), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), style.Overflow(style.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
					ui.Row().Unselectable().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center)).Children(func() {

						ui.Icon(uikit.IconUpload).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))

						ui.Text(title).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderIconButton(p, "sshe-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							m.Open = false
						})

					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
							ui.Show(func() bool {
								a.portRev.Track()
								a.modalRev.Track()
								return m.ErrMsg != ""
							}, func() {
								ui.Row().Style(style.Padding(8, 10), style.Gap(8), style.Radius(7), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)), style.Align(style.Center)).Children(func() {
									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Danger), style.NoShrink(true))
									ui.Text(func() string {
										a.portRev.Track()
										a.modalRev.Track()
										return m.ErrMsg
									}).Selectable().Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(0))
									ui.Box().Unselectable().Style(style.NoShrink(true)).Children(func() {
										uikit.RenderPillButton(p, "sshe-copy-err", uikit.IconCopy, i18n.T("t_ssh_portability_btn_copy_error"), false, func() {
											a.copyTextToClipboard(i18n.T("t_ssh_portability_error_copied_label"), m.ErrMsg)
										})
									})
								})
							})

							uikit.RenderFieldLabel(p, i18n.T("t_ssh_portability_export_format_label"), "")
							ui.Row().Unselectable().Style(style.Gap(6), style.Wrap(true)).Children(func() {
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
									optCopy := opt
									renderSSHToggleChipReactive(p, "exp-fmt-"+string(optCopy.fmt),
										func() string { return optCopy.label },
										func() bool {
											a.portRev.Track()
											a.modalRev.Track()
											return m.Format == optCopy.fmt
										},
										func() {
											if optCopy.fmt == sshcore.ExportFormatAgentDeckEncrypted && a.guardSSHVaultLocked() {
												m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
											} else {
												m.Format = optCopy.fmt
												a.refreshSSHExportPreview()
											}
											a.bumpPort()
											a.bumpModal()
										})
								}
							})

							ui.Text(func() string {
								a.portRev.Track()
								a.modalRev.Track()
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
								return i18n.T(descKey)
							}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))

							// 纯文本格式（CSV / URI）可选包含明文凭据开关（默认脱敏关闭）
							ui.Show(func() bool {
								a.portRev.Track()
								a.modalRev.Track()
								return m.Format == sshcore.ExportFormatCSV || m.Format == sshcore.ExportFormatURI
							}, func() {
								ui.Column().Style(style.Gap(6), style.Padding(9, 11), style.Radius(8), style.Background(p.SurfaceSub)).Children(func() {
									ui.Row().Unselectable().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
										renderSSHToggleChipReactive(p, "exp-inc-sec",
											func() string { return i18n.T("t_ssh_portability_export_include_secrets") },
											func() bool {
												a.portRev.Track()
												a.modalRev.Track()
												return m.IncludeSecrets
											},
											func() {
												if !m.IncludeSecrets && a.guardSSHVaultLocked() {
													m.IncludeSecrets = false
													m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
												} else {
													m.IncludeSecrets = !m.IncludeSecrets
													a.refreshSSHExportPreview()
												}
												a.bumpPort()
												a.bumpModal()
											})
									})
									ui.Text(func() string {
										a.portRev.Track()
										a.modalRev.Track()
										if m.IncludeSecrets {
											return i18n.T("t_ssh_portability_export_secrets_warn")
										}
										return i18n.T("t_ssh_portability_export_secrets_safe")
									}).Style(style.FontSize(p.FS(11)), style.TextColor(func() style.Color {
										a.portRev.Track()
										a.modalRev.Track()
										if m.IncludeSecrets {
											return p.Warning
										}
										return p.Success
									}))
								})
							})

							// 口令加密备份包 vs 实时纯文本预览区
							ui.Show(func() bool {
								a.portRev.Track()
								a.modalRev.Track()
								return m.Format == sshcore.ExportFormatAgentDeckEncrypted
							}, func() {
								ui.Column().Style(style.Gap(8), style.Padding(11, 13), style.Radius(9), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder)).Children(func() {
									ui.Show(func() bool {
										a.portRev.Track()
										a.modalRev.Track()
										return m.PreviewResult != nil
									}, func() {
										ui.Text(func() string {
											a.portRev.Track()
											a.modalRev.Track()
											r := m.PreviewResult
											if r == nil {
												return ""
											}
											return i18n.Tf("t_ssh_portability_export_summary_full", i18n.Args{
												"hosts":    r.HostCount,
												"folders":  r.FolderCount,
												"tunnels":  r.TunnelCount,
												"snippets": r.SnippetCount,
											})
										}).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent))
									})
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_portability_export_pass_label"), i18n.T("t_ssh_portability_export_pass_hint"))
									a.renderSSHLTRInput(p, "sshe-pass", &m.Passphrase, i18n.T("t_ssh_portability_export_pass_placeholder"), i18n.T("t_ssh_portability_export_pass_label"), true)
									uikit.RenderFieldLabel(p, i18n.T("t_ssh_portability_export_confirm_label"), "")
									a.renderSSHLTRInput(p, "sshe-pass2", &m.ConfirmPass, i18n.T("t_ssh_portability_export_confirm_placeholder"), i18n.T("t_ssh_portability_export_confirm_label"), true)
								})
							}, func() {
								ui.Show(func() bool {
									a.portRev.Track()
									a.modalRev.Track()
									return m.PreviewResult != nil
								}, func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
										ui.Text(i18n.T("t_ssh_portability_export_preview_label")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
										ui.Text(func() string {
											a.portRev.Track()
											a.modalRev.Track()
											r := m.PreviewResult
											if r == nil {
												return ""
											}
											return i18n.Tf("t_ssh_portability_export_summary", i18n.Args{
												"hosts":   r.HostCount,
												"folders": r.FolderCount,
											})
										}).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
									})
								})

								ui.ScrollView().Style(style.MaxHeight(220), style.Radius(8), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									ui.Column().Selectable().Style(style.Padding(10, 12)).Direction(ui.LeftToRight).Children(func() {
										ui.Text(func() string {
											a.portRev.Track()
											a.modalRev.Track()
											return m.PreviewText
										}).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
									})
								})
							})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
					ui.Row().Unselectable().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Show(func() bool {
							a.portRev.Track()
							a.modalRev.Track()
							return m.Format != sshcore.ExportFormatAgentDeckEncrypted
						}, func() {
							uikit.RenderPillButton(p, "sshe-copy", uikit.IconCopy, i18n.T("t_ssh_portability_export_copy"), false, func() {
								a.copySSHExportToClipboard()
							})
						})
						ui.Spacer()
						uikit.RenderPillButton(p, "sshe-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							m.Open = false
							a.bumpModal()
						})

						uikit.RenderPrimaryAction(p, "sshe-save", uikit.IconUpload, i18n.T("t_ssh_portability_export_save"), func() {
							a.saveSSHExportToFile()
							a.bumpPort()
							a.bumpModal()
						})
					})
				})
			})
	})
}
