package ui

import (
	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

var (
	sshMacroGenMu  sync.Mutex
	sshMacroGenSeq uint64
	sshMacroRunGen = map[string]uint64{}
)

func nextTabMacroGen(tabID string) uint64 {
	sshMacroGenMu.Lock()
	defer sshMacroGenMu.Unlock()
	sshMacroGenSeq++
	sshMacroRunGen[tabID] = sshMacroGenSeq
	return sshMacroGenSeq
}

func isCurrentTabMacroGen(tabID string, gen uint64) bool {
	sshMacroGenMu.Lock()
	defer sshMacroGenMu.Unlock()
	return sshMacroRunGen[tabID] == gen
}

func invalidateTabMacroGen(tabID string) {
	sshMacroGenMu.Lock()
	defer sshMacroGenMu.Unlock()
	sshMacroGenSeq++
	sshMacroRunGen[tabID] = sshMacroGenSeq
}

// --- 1. Zmodem (rz/sz) 挂接与交互 ---

func sanitizeZmodemFileName(raw string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	base := filepath.Base(cleaned)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "download.bin"
	}
	return base
}

func defaultZmodemDownloadDir() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		dl := filepath.Join(home, "Downloads")
		if err := os.MkdirAll(dl, 0o755); err == nil {
			return dl
		}
	}
	return appcfg.TempSubDir("agent_deck_downloads")
}

func uniqueDownloadPath(dir, base string) string {
	candidate := filepath.Join(dir, base)
	if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = "file"
	}
	for i := 1; i <= 9999; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, time.Now().UnixMilli(), ext))
}

// attachZmodemToSession 为终端会话挂载 Zmodem (rz/sz) 自动文件收发回调与进度条联动
func (a *Module) attachZmodemToSession(tab *sshTerminalTab, sess *termemu.Session) {
	if tab == nil || sess == nil {
		return
	}
	var lastProgMs atomic.Int64

	sess.SetZmodemCallbacks(termemu.ZmodemCallbacks{
		OnDownloadStart: func(fileName string, size int64) (string, bool) {
			base := sanitizeZmodemFileName(fileName)
			var targetDir string
			if a.isDemo() || a.disableDesktop() {
				targetDir = appcfg.TempSubDir("agent_deck_zmodem")
			} else {
				targetDir = defaultZmodemDownloadDir()
			}
			savePath := uniqueDownloadPath(targetDir, base)
			a.updateUI(func() {
				tab.Zmodem = sshZmodemNotice{
					Active:    true,
					Direction: "download",
					FileName:  base,
					Done:      0,
					Total:     size,
					UpdatedAt: time.Now(),
				}
				a.pushToast(
					i18n.T("t_ssh_zmodem_dl_start_title"),
					i18n.Tf("t_ssh_zmodem_dl_start_desc", i18n.Args{"file": base, "path": savePath}),
					"info",
				)
			})
			return savePath, true
		},
		OnUploadRequest: func() ([]string, bool) {
			if a.isDemo() || a.disableDesktop() {
				return nil, false
			}
			title := i18n.T("t_ssh_zmodem_pick_upload_title")
			resCh := make(chan []string, 1)
			go func() {
				paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent:   a.win(),
					Title:    title,
					Multiple: true,
				})
				if err != nil || len(paths) == 0 {
					resCh <- nil
					return
				}
				resCh <- paths
			}()

			select {
			case <-a.stopCh:
				return nil, false
			case paths := <-resCh:
				if len(paths) == 0 {
					return nil, false
				}
				firstName := filepath.Base(paths[0])
				a.updateUI(func() {
					tab.Zmodem = sshZmodemNotice{
						Active:    true,
						Direction: "upload",
						FileName:  firstName,
						Done:      0,
						Total:     0,
						UpdatedAt: time.Now(),
					}
				})
				return paths, true
			}
		},
		OnProgress: func(dir string, fileName string, done, total int64) {
			nowMs := time.Now().UnixMilli()
			prev := lastProgMs.Load()
			if total > 0 && done < total && nowMs-prev < 60 {
				return
			}
			lastProgMs.Store(nowMs)
			a.updateUI(func() {
				tab.Zmodem = sshZmodemNotice{
					Active:    true,
					Direction: dir,
					FileName:  fileName,
					Done:      done,
					Total:     total,
					UpdatedAt: time.Now(),
				}
			})
		},
		OnComplete: func(dir string, fileName string, savePath string, err error) {
			a.updateUI(func() {
				tab.Zmodem.Active = false
				tab.Zmodem.UpdatedAt = time.Now()
				if errors.Is(err, termemu.ErrZmodemCancelled) {
					a.pushToast(i18n.T("t_ssh_zmodem_canceled_title"), fileName, "info")
					return
				}
				if err != nil {
					a.pushToast(i18n.T("t_ssh_zmodem_failed_title"), i18n.FormatError(err), "error")
					return
				}
				if dir == "upload" {
					a.pushToast(i18n.T("t_ssh_zmodem_ul_done_title"), fileName, "success")
				} else {
					a.pushToast(i18n.T("t_ssh_zmodem_dl_done_title"), firstNonEmpty(savePath, fileName), "success")
				}
			})
		},
	})
}

func (a *Module) cancelTabZmodem(tab *sshTerminalTab) {
	if tab == nil {
		return
	}
	if tab.session != nil {
		tab.session.CancelZmodem()
	}
	tab.Zmodem.Active = false
}

// --- 2. Macros 录制、管理与自动回放 ---

func (a *Module) toggleMacroRecording() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if ws.macroRecorder == nil {
		ws.macroRecorder = sshcore.NewMacroRecorder()
	}
	if !ws.macroRecorder.IsRecording() {
		hostID := ""
		if tab := a.focusedTerminalTab(); tab != nil {
			hostID = tab.HostID
		}
		ws.macroRecorder.Start(hostID)
		a.pushToast(i18n.T("t_ssh_macro_rec_started"), i18n.T("t_ssh_macro_rec_started_desc"), "info")
		return
	}

	steps := ws.macroRecorder.Stop()
	if len(steps) == 0 {
		a.pushToast(i18n.T("t_ssh_macro_rec_empty"), "", "info")
		return
	}
	ws.macroModal = sshMacroModalState{
		Open:      true,
		Tab:       1,
		Name:      i18n.Tf("t_ssh_macro_recorded_default_name", i18n.Args{"time": time.Now().Format("15:04:05")}),
		Category:  "ops",
		Steps:     steps,
		StepsText: formatMacroStepsText(steps),
		StatusMsg: i18n.Tf("t_ssh_macro_rec_stopped_desc", i18n.Args{"count": len(steps)}),
	}
}

func (a *Module) openMacroModal() {
	if a.sshWS == nil {
		return
	}
	m := &a.sshWS.macroModal
	m.Open = true
	m.Tab = 0
	m.ErrMsg = ""
	m.StatusMsg = ""
}

func (a *Module) openEditMacroModal(rec sshcore.MacroRecord) {
	if a.sshWS == nil {
		return
	}
	stepsCopy := append([]sshcore.MacroStep(nil), rec.Steps...)
	a.sshWS.macroModal = sshMacroModalState{
		Open:        true,
		Tab:         1,
		EditID:      rec.ID,
		Name:        rec.Name,
		Category:    rec.Category,
		Description: rec.Description,
		Steps:       stepsCopy,
		StepsText:   formatMacroStepsText(stepsCopy),
		RunningID:   a.sshWS.macroModal.RunningID,
	}
}

func (a *Module) saveMacroFromModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.macroModal
	m.ErrMsg = ""
	m.StatusMsg = ""

	name := strings.TrimSpace(m.Name)
	if name == "" {
		m.ErrMsg = i18n.T("t_ssh_macro_err_name_required")
		return
	}
	steps := parseMacroStepsText(m.StepsText)
	if len(steps) == 0 && len(m.Steps) > 0 && strings.TrimSpace(m.StepsText) == "" {
		steps = append([]sshcore.MacroStep(nil), m.Steps...)
	}
	if len(steps) == 0 {
		m.ErrMsg = i18n.T("t_ssh_macro_err_steps_required")
		return
	}
	for _, st := range steps {
		if st.Type == sshcore.MacroStepWaitPattern {
			if _, err := regexp.Compile(st.Value); err != nil {
				m.ErrMsg = i18n.Tf("t_ssh_macro_err_invalid_wait", i18n.Args{"pattern": st.Value})
				return
			}
		}
		if st.Type == sshcore.MacroStepSendKey && len(sshcore.MacroKeyBytes(st.Value)) == 0 {
			m.ErrMsg = i18n.Tf("t_ssh_macro_err_unknown_key", i18n.Args{"key": st.Value})
			return
		}
	}

	rec := sshcore.MacroRecord{
		ID:          m.EditID,
		Name:        name,
		Category:    firstNonEmpty(strings.TrimSpace(m.Category), "ops"),
		Description: strings.TrimSpace(m.Description),
		Steps:       steps,
	}

	if a.isDemo() {
		now := time.Now().UnixMilli()
		if rec.ID == "" {
			rec.ID = "demo-mac-" + uuid.NewString()[:6]
			rec.CreatedAt = now
			rec.UpdatedAt = now
			ws.macros = append(ws.macros, rec)
		} else {
			rec.UpdatedAt = now
			replaced := false
			for i := range ws.macros {
				if ws.macros[i].ID == rec.ID {
					rec.CreatedAt = ws.macros[i].CreatedAt
					ws.macros[i] = rec
					replaced = true
					break
				}
			}
			if !replaced {
				ws.macros = append(ws.macros, rec)
			}
		}
		m.EditID, m.Name, m.Category, m.Description, m.StepsText, m.Steps = "", "", "", "", "", nil
		m.Tab = 0
		m.StatusMsg = i18n.Tf("t_ssh_macro_saved_ok", i18n.Args{"name": rec.Name})
		a.pushToast(i18n.T("t_ssh_macro_saved_title"), rec.Name, "success")
		return
	}

	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	saved, err := ws.store.SaveMacro(rec)
	if err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	m.EditID, m.Name, m.Category, m.Description, m.StepsText, m.Steps = "", "", "", "", "", nil
	m.Tab = 0
	m.StatusMsg = i18n.Tf("t_ssh_macro_saved_ok", i18n.Args{"name": saved.Name})
	a.pushToast(i18n.T("t_ssh_macro_saved_title"), saved.Name, "success")
}

func (a *Module) addSampleMacro(sample sshcore.MacroRecord) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	rec := sample
	rec.ID = ""
	rec.Steps = append([]sshcore.MacroStep(nil), sample.Steps...)
	if a.isDemo() {
		rec.ID = "demo-mac-" + uuid.NewString()[:6]
		rec.CreatedAt = time.Now().UnixMilli()
		rec.UpdatedAt = rec.CreatedAt
		ws.macros = append(ws.macros, rec)
		ws.macroModal.StatusMsg = i18n.Tf("t_ssh_macro_saved_ok", i18n.Args{"name": rec.Name})
		a.pushToast(i18n.T("t_ssh_macro_saved_title"), rec.Name, "success")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		ws.macroModal.ErrMsg = ro
		return
	}
	saved, err := ws.store.SaveMacro(rec)
	if err != nil {
		ws.macroModal.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	ws.macroModal.StatusMsg = i18n.Tf("t_ssh_macro_saved_ok", i18n.Args{"name": saved.Name})
	a.pushToast(i18n.T("t_ssh_macro_saved_title"), saved.Name, "success")
}

func (a *Module) deleteMacro(id string) {
	ws := a.sshWS
	if ws == nil || id == "" {
		return
	}
	if a.isDemo() {
		kept := make([]sshcore.MacroRecord, 0, len(ws.macros))
		for _, item := range ws.macros {
			if item.ID != id {
				kept = append(kept, item)
			}
		}
		ws.macros = kept
		a.pushToast(i18n.T("t_ssh_macro_deleted_title"), "", "info")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		ws.macroModal.ErrMsg = ro
		return
	}
	if err := ws.store.DeleteMacro(id); err != nil {
		ws.macroModal.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	a.pushToast(i18n.T("t_ssh_macro_deleted_title"), "", "info")
}

func (a *Module) findMacroByID(id string) (sshcore.MacroRecord, bool) {
	if a.sshWS == nil || id == "" {
		return sshcore.MacroRecord{}, false
	}
	for _, m := range a.sshWS.macros {
		if m.ID == id {
			return m, true
		}
	}
	return sshcore.MacroRecord{}, false
}

// runAutoMacroAfterConnect 在 SSH 会话连接就绪 400ms 后自动执行绑定的登录宏
func (a *Module) runAutoMacroAfterConnect(tab *sshTerminalTab, macroID string) {
	ws := a.sshWS
	if ws == nil || tab == nil || strings.TrimSpace(macroID) == "" {
		return
	}
	m, ok := a.findMacroByID(macroID)
	if !ok {
		return
	}
	connSeq := tab.ConnectSeq
	go func() {
		timer := time.NewTimer(400 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-a.stopCh:
			return
		case <-timer.C:
		}
		a.updateUI(func() {
			if a.sshWS != ws || tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq || !tab.Connected || tab.session == nil {
				return
			}
			a.runMacroOnTab(tab, m)
		})
	}()
}

// runMacroOnTab 在后台协程顺序回放终端自动化宏步骤（支持 Expect 正则等待与中途取消）
func (a *Module) runMacroOnTab(tab *sshTerminalTab, m sshcore.MacroRecord) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if tab == nil {
		tab = a.focusedTerminalTab()
	}
	if tab == nil || tab.session == nil || tab.session.IsExited() {
		a.pushToast(i18n.T("t_ssh_toast_no_active_terminal"), i18n.T("t_ssh_toast_no_active_terminal_desc"), "warning")
		return
	}
	if len(m.Steps) == 0 {
		return
	}
	if tab.MacroRunning {
		a.stopTabMacro(tab)
	}

	ctx, cancel := context.WithCancel(context.Background())
	gen := nextTabMacroGen(tab.ID)
	tab.MacroRunning = true
	tab.MacroCancel = cancel
	ws.macroModal.RunningID = m.ID
	ws.macroModal.ErrMsg = ""

	sess := tab.session
	steps := append([]sshcore.MacroStep(nil), m.Steps...)
	macroName := m.Name
	macroID := m.ID
	tabID := tab.ID
	tabTitle := tab.Title

	a.pushToast(i18n.T("t_ssh_macro_running_title"), fmt.Sprintf("%s -> %s", macroName, tabTitle), "info")

	go func() {
		doneCh := make(chan struct{})
		defer close(doneCh)
		go func() {
			select {
			case <-a.stopCh:
				cancel()
			case <-doneCh:
			}
		}()

		err := sshcore.RunMacro(
			ctx,
			steps,
			func(data []byte) error {
				return sess.SendRaw(data)
			},
			func() string {
				return sess.TailPlainText(40)
			},
			func(idx, total int, _ sshcore.MacroStep) {
				stepNo := idx + 1
				a.updateUI(func() {
					if a.sshWS == ws && ws.macroModal.RunningID == macroID {
						ws.macroModal.StatusMsg = i18n.Tf("t_ssh_macro_step_progress", i18n.Args{
							"name":  macroName,
							"step":  stepNo,
							"total": total,
						})
					}
				})
			},
		)
		cancel()

		a.updateUI(func() {
			if !isCurrentTabMacroGen(tabID, gen) {
				return
			}
			if a.sshWS == ws {
				if cur, ok := ws.tabs[tabID]; ok && cur == tab {
					cur.MacroRunning = false
					cur.MacroCancel = nil
				}
				if ws.macroModal.RunningID == macroID {
					ws.macroModal.RunningID = ""
				}
			}
			switch {
			case errors.Is(err, context.Canceled):
				a.pushToast(i18n.T("t_ssh_macro_stopped_title"), macroName, "info")
			case err != nil:
				a.pushToast(i18n.T("t_ssh_macro_failed_title"), macroName+" · "+i18n.FormatError(err), "error")
			default:
				a.pushToast(i18n.T("t_ssh_macro_done_title"), fmt.Sprintf("%s (%s)", macroName, tabTitle), "success")
			}
		})
	}()
}

func (a *Module) stopTabMacro(tab *sshTerminalTab) {
	if tab == nil {
		return
	}
	invalidateTabMacroGen(tab.ID)
	if tab.MacroCancel != nil {
		tab.MacroCancel()
		tab.MacroCancel = nil
	}
	tab.MacroRunning = false
	if a.sshWS != nil {
		a.sshWS.macroModal.RunningID = ""
	}
}

// parseMacroStepsText 解析每行一条的宏步骤文本（TEXT: / ENTER: / KEY: / WAIT:pattern:ms / DELAY:ms）
func parseMacroStepsText(raw string) []sshcore.MacroStep {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	lines := strings.Split(norm, "\n")
	out := make([]sshcore.MacroStep, 0, len(lines))

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon > 0 {
			prefix := strings.ToUpper(strings.TrimSpace(trimmed[:colon]))
			rest := trimmed[colon+1:]
			switch prefix {
			case "TEXT":
				out = append(out, sshcore.MacroStep{
					Type:      sshcore.MacroStepSendText,
					Value:     rest,
					AutoEnter: false,
				})
				continue
			case "ENTER":
				out = append(out, sshcore.MacroStep{
					Type:      sshcore.MacroStepSendText,
					Value:     rest,
					AutoEnter: true,
				})
				continue
			case "KEY":
				k := strings.TrimSpace(rest)
				if k != "" {
					out = append(out, sshcore.MacroStep{
						Type:  sshcore.MacroStepSendKey,
						Value: k,
					})
				}
				continue
			case "WAIT":
				pat := rest
				timeoutMs := 10000
				if lastColon := strings.LastIndexByte(rest, ':'); lastColon > 0 {
					if ms, err := strconv.Atoi(strings.TrimSpace(rest[lastColon+1:])); err == nil && ms > 0 {
						pat = rest[:lastColon]
						timeoutMs = ms
					}
				}
				pat = strings.TrimSpace(pat)
				if pat != "" {
					out = append(out, sshcore.MacroStep{
						Type:      sshcore.MacroStepWaitPattern,
						Value:     pat,
						TimeoutMs: timeoutMs,
					})
				}
				continue
			case "DELAY":
				ms, err := strconv.Atoi(strings.TrimSpace(rest))
				if err != nil || ms <= 0 {
					ms = 300
				}
				out = append(out, sshcore.MacroStep{
					Type:    sshcore.MacroStepDelay,
					DelayMs: ms,
				})
				continue
			}
		}
		// 无前缀行默认按带回车的文本命令处理
		out = append(out, sshcore.MacroStep{
			Type:      sshcore.MacroStepSendText,
			Value:     trimmed,
			AutoEnter: true,
		})
	}
	return out
}

// formatMacroStepsText 将结构化宏步骤格式化为简洁可编辑的行协议文本
func formatMacroStepsText(steps []sshcore.MacroStep) string {
	if len(steps) == 0 {
		return ""
	}
	lines := make([]string, 0, len(steps))
	for _, st := range steps {
		switch st.Type {
		case sshcore.MacroStepSendText:
			if st.AutoEnter {
				lines = append(lines, "ENTER:"+st.Value)
			} else {
				lines = append(lines, "TEXT:"+st.Value)
			}
		case sshcore.MacroStepSendKey:
			lines = append(lines, "KEY:"+st.Value)
		case sshcore.MacroStepWaitPattern:
			ms := st.TimeoutMs
			if ms <= 0 {
				ms = 10000
			}
			lines = append(lines, fmt.Sprintf("WAIT:%s:%d", st.Value, ms))
		case sshcore.MacroStepDelay:
			ms := st.DelayMs
			if ms <= 0 {
				ms = 300
			}
			lines = append(lines, fmt.Sprintf("DELAY:%d", ms))
		}
	}
	return strings.Join(lines, "\n")
}

// --- 3. 自定义日志高亮规则管理 ---

func (a *Module) openHighlightRulesModal() {
	if a.sshWS == nil {
		return
	}
	a.sshWS.hlRulesModal = sshHighlightRulesModalState{
		Open:     true,
		Profile:  normalizeHighlightProfile(a.sshCfg.HighlightProfile),
		ColorHex: "#38BDF8",
		BgHex:    "",
		Bold:     false,
	}
}

func (a *Module) openEditHighlightRule(r sshcore.HighlightRule) {
	if a.sshWS == nil {
		return
	}
	a.sshWS.hlRulesModal = sshHighlightRulesModalState{
		Open:     true,
		EditID:   r.ID,
		Profile:  firstNonEmpty(r.ProfileName, "custom"),
		Name:     r.Name,
		Pattern:  r.Pattern,
		ColorHex: firstNonEmpty(r.ColorHex, "#38BDF8"),
		BgHex:    r.BgHex,
		Bold:     r.Bold,
	}
}

func (a *Module) saveHighlightRuleFromModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.hlRulesModal
	m.ErrMsg = ""

	name := strings.TrimSpace(m.Name)
	pattern := strings.TrimSpace(m.Pattern)
	if name == "" || pattern == "" {
		m.ErrMsg = i18n.T("t_ssh_hl_err_required")
		return
	}
	if _, err := regexp.Compile(pattern); err != nil {
		m.ErrMsg = i18n.Tf("t_ssh_hl_err_regex", i18n.Args{"err": err.Error()})
		return
	}
	colorHex := strings.TrimSpace(m.ColorHex)
	if colorHex == "" {
		colorHex = "#38BDF8"
	}
	if _, ok := parseHexColor(colorHex); !ok {
		m.ErrMsg = i18n.T("t_ssh_hl_err_color")
		return
	}
	bgHex := strings.TrimSpace(m.BgHex)
	if bgHex != "" {
		if _, ok := parseHexColor(bgHex); !ok {
			m.ErrMsg = i18n.T("t_ssh_hl_err_bg_color")
			return
		}
	}

	prof := firstNonEmpty(strings.TrimSpace(m.Profile), "custom")
	rule := sshcore.HighlightRule{
		ID:          m.EditID,
		ProfileName: prof,
		Name:        name,
		Pattern:     pattern,
		ColorHex:    colorHex,
		BgHex:       bgHex,
		Bold:        m.Bold,
		Enabled:     true,
	}

	if a.isDemo() {
		if rule.ID == "" {
			rule.ID = "demo-hl-" + uuid.NewString()[:6]
			ws.hlRules = append(ws.hlRules, rule)
		} else {
			replaced := false
			for i := range ws.hlRules {
				if ws.hlRules[i].ID == rule.ID {
					rule.Enabled = ws.hlRules[i].Enabled
					ws.hlRules[i] = rule
					replaced = true
					break
				}
			}
			if !replaced {
				ws.hlRules = append(ws.hlRules, rule)
			}
		}
		invalidateHighlightRuleCache()
		m.EditID, m.Name, m.Pattern, m.BgHex, m.Bold = "", "", "", "", false
		a.pushToast(i18n.T("t_ssh_hl_saved_title"), rule.Name, "success")
		return
	}

	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		m.ErrMsg = ro
		return
	}
	saved, err := ws.store.SaveHighlightRule(rule)
	if err != nil {
		m.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	invalidateHighlightRuleCache()
	m.EditID, m.Name, m.Pattern, m.BgHex, m.Bold = "", "", "", "", false
	a.pushToast(i18n.T("t_ssh_hl_saved_title"), saved.Name, "success")
}

func (a *Module) deleteHighlightRule(id string) {
	ws := a.sshWS
	if ws == nil || id == "" {
		return
	}
	if a.isDemo() {
		kept := make([]sshcore.HighlightRule, 0, len(ws.hlRules))
		for _, r := range ws.hlRules {
			if r.ID != id {
				kept = append(kept, r)
			}
		}
		ws.hlRules = kept
		invalidateHighlightRuleCache()
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		ws.hlRulesModal.ErrMsg = ro
		return
	}
	if err := ws.store.DeleteHighlightRule(id); err != nil {
		ws.hlRulesModal.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	invalidateHighlightRuleCache()
}

func (a *Module) toggleHighlightRule(id string) {
	ws := a.sshWS
	if ws == nil || id == "" {
		return
	}
	idx := -1
	for i := range ws.hlRules {
		if ws.hlRules[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	updated := ws.hlRules[idx]
	updated.Enabled = !updated.Enabled
	if a.isDemo() {
		ws.hlRules[idx] = updated
		invalidateHighlightRuleCache()
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		ws.hlRulesModal.ErrMsg = ro
		return
	}
	if _, err := ws.store.SaveHighlightRule(updated); err != nil {
		ws.hlRulesModal.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
	invalidateHighlightRuleCache()
}

// --- 4. 多行粘贴安全预览 ---

func countPasteLines(text string) int {
	if text == "" {
		return 0
	}
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	trimmed := strings.TrimRight(norm, "\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

// checkAndOpenMultilinePaste 检测多行剪贴板文本并按配置弹出粘贴安全预览弹窗
func (a *Module) checkAndOpenMultilinePaste(tab *sshTerminalTab, text string) bool {
	if a.sshWS == nil || tab == nil || text == "" || !a.sshCfg.ConfirmMultilinePaste {
		return false
	}
	lineCount := countPasteLines(text)
	if lineCount < 2 {
		return false
	}
	delayMs := a.sshWS.multilinePasteModal.DelayMs
	if delayMs < 10 || delayMs > 5000 {
		delayMs = 80
	}
	a.sshWS.multilinePasteModal = sshMultilinePasteModalState{
		Open:      true,
		TabID:     tab.ID,
		Text:      text,
		LineCount: lineCount,
		DelayMs:   delayMs,
	}
	return true
}

func mergePasteSingleLine(raw string) string {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	parts := strings.Split(norm, "\n")
	var out strings.Builder
	prevSep := false
	for _, p := range parts {
		line := strings.TrimSpace(p)
		if line == "" {
			continue
		}
		line = strings.TrimSuffix(line, "\\")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if out.Len() > 0 {
			if prevSep {
				out.WriteByte(' ')
			} else {
				out.WriteString("; ")
			}
		}
		out.WriteString(line)
		prevSep = strings.HasSuffix(line, ";") || strings.HasSuffix(line, "&&") || strings.HasSuffix(line, "||") || strings.HasSuffix(line, "|")
	}
	return out.String()
}

// commitMultilinePaste 执行用户确认的多行粘贴模式（direct | line_by_line | single_line）
func (a *Module) commitMultilinePaste(mode string) {
	ws := a.sshWS
	if ws == nil || !ws.multilinePasteModal.Open {
		return
	}
	m := ws.multilinePasteModal
	ws.multilinePasteModal.Open = false
	tab := ws.tabs[m.TabID]
	if tab == nil {
		tab = a.focusedTerminalTab()
	}
	if tab == nil || tab.session == nil || m.Text == "" {
		return
	}

	switch mode {
	case "single_line":
		merged := mergePasteSingleLine(m.Text)
		if merged != "" {
			a.pasteTerminalText(tab, merged)
		}
		a.focusTerminalWidget(tab)

	case "line_by_line":
		// 逐行慢速粘贴前先严格通过高危护栏校验，绝不绕过生产安全检查
		broadcast := ws.broadcastEnabled
		targets := a.captureSSHInputTargets(tab, broadcast, true)
		needGuard := false
		for _, target := range targets {
			if !a.shouldGuardDangerousCommand(target.tab, broadcast) {
				continue
			}
			state := inspectSSHInputTarget(target)
			if state.sensitive {
				continue
			}
			if !state.verified || isSensitiveCommandText(m.Text) || hasSSHInputControls(m.Text) {
				needGuard = true
				break
			}
			if _, hit := sshcore.DetectDangerousCommand(state.command + m.Text); hit {
				needGuard = true
				break
			}
		}
		if needGuard {
			a.pasteTerminalText(tab, m.Text)
			return
		}
		if len(targets) == 0 {
			targets = []sshInputTarget{{tab: tab, session: tab.session}}
		}
		norm := strings.ReplaceAll(m.Text, "\r\n", "\n")
		norm = strings.ReplaceAll(norm, "\r", "\n")
		endsWithNL := strings.HasSuffix(norm, "\n")
		lines := strings.Split(strings.TrimRight(norm, "\n"), "\n")
		delayMs := m.DelayMs
		if delayMs < 10 {
			delayMs = 80
		}
		if delayMs > 5000 {
			delayMs = 5000
		}
		delay := time.Duration(delayMs) * time.Millisecond
		a.focusTerminalWidget(tab)

		go func() {
			for i, line := range lines {
				payload := line
				if i < len(lines)-1 || endsWithNL {
					payload += "\r"
				}
				sentAny := false
				for _, target := range targets {
					if target.session != nil && !target.session.IsExited() {
						_ = target.session.SendRaw([]byte(payload))
						sentAny = true
					}
				}
				if !sentAny {
					return
				}
				if i < len(lines)-1 {
					timer := time.NewTimer(delay)
					select {
					case <-a.stopCh:
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}
		}()

	default:
		a.pasteTerminalText(tab, m.Text)
		a.focusTerminalWidget(tab)
	}
}

// --- 5. 输出静默 / 关键词监控提醒 ---

func (a *Module) openTabWatchModal(tab *sshTerminalTab) {
	if a.sshWS == nil {
		return
	}
	if tab == nil {
		tab = a.focusedTerminalTab()
	}
	if tab == nil {
		return
	}
	cfg := tab.WatchCfg
	if tab.session != nil {
		cfg = tab.session.OutputWatch()
	}
	enabled := cfg.Enabled
	silTxt := ""
	notifyOnce := cfg.NotifyOnce
	if cfg.SilenceSec > 0 {
		silTxt = strconv.Itoa(cfg.SilenceSec)
	}
	// 首次打开且尚未配置条件时预填常用默认值，减少重复输入
	if !cfg.Enabled && cfg.SilenceSec == 0 && strings.TrimSpace(cfg.Pattern) == "" {
		enabled = true
		silTxt = "10"
		notifyOnce = true
	}
	a.sshWS.watchModal = sshWatchModalState{
		Open:          true,
		TabID:         tab.ID,
		Enabled:       enabled,
		SilenceSecTxt: silTxt,
		Pattern:       cfg.Pattern,
		NotifyOnce:    notifyOnce,
		ErrMsg:        "",
	}
}

func (a *Module) commitTabWatchModal() {
	ws := a.sshWS
	if ws == nil || !ws.watchModal.Open {
		return
	}
	m := &ws.watchModal
	m.ErrMsg = ""

	tab := ws.tabs[m.TabID]
	if tab == nil {
		tab = a.focusedTerminalTab()
	}
	if tab == nil {
		m.Open = false
		return
	}

	silenceSec := 0
	if rawSil := strings.TrimSpace(m.SilenceSecTxt); rawSil != "" {
		v, err := strconv.Atoi(rawSil)
		if err != nil || v < 0 || v > 86400 {
			m.ErrMsg = i18n.T("t_ssh_watch_err_silence_invalid")
			return
		}
		silenceSec = v
	}

	pattern := strings.TrimSpace(m.Pattern)
	if m.Enabled && pattern != "" {
		if _, err := regexp.Compile(pattern); err != nil {
			m.ErrMsg = i18n.Tf("t_ssh_watch_err_regex", i18n.Args{"err": err.Error()})
			return
		}
	}
	if m.Enabled && silenceSec == 0 && pattern == "" {
		m.ErrMsg = i18n.T("t_ssh_watch_err_empty_condition")
		return
	}

	cfg := termemu.OutputWatchConfig{
		Enabled:    m.Enabled,
		SilenceSec: silenceSec,
		Pattern:    pattern,
		NotifyOnce: m.NotifyOnce,
	}
	tab.WatchCfg = cfg

	tabID := tab.ID
	tabTitle := firstNonEmpty(tab.Title, tab.HostName, tab.ID)
	if tab.session != nil {
		if !cfg.Enabled {
			tab.session.SetOutputWatch(cfg, nil)
		} else {
			sess := tab.session
			tab.session.SetOutputWatch(cfg, func(reason string, detail string) {
				a.updateUI(func() {
					if a.sshWS == ws {
						if cur, ok := ws.tabs[tabID]; ok && cur == tab {
							cur.WatchCfg = sess.OutputWatch()
						}
					}
					title := i18n.Tf("t_ssh_watch_hit_pattern_title", i18n.Args{"host": tabTitle})
					if reason == "silence" {
						title = i18n.Tf("t_ssh_watch_hit_silence_title", i18n.Args{"host": tabTitle})
					}
					body := uikit.TruncateText(strings.TrimSpace(detail), 140)
					// 无论窗口可见与否均推送应用内 Toast 队列
					a.pushToast(title, body, "warning")

					if !a.isDemo() && !a.disableDesktop() {
						if a.hostConfig().Terminal.NotifySoundEnabled() {
							playGentleTerminalChime()
						}
						if !a.isMainWindowInteractable() {
							if a.hostConfig().NotifyDesktop {
								notif := mygo.NewNotification(mygo.NotificationOptions{
									ID:     "agent-deck-ssh-watch-" + tabID,
									Title:  title,
									Body:   body,
									Silent: a.hostConfig().Terminal.NotifySoundEnabled(),
								})
								notif.OnClick(func() {
									a.updateUI(func() {
										a.showAndFocus()
										a.navigate(host.ModuleSSH)
										a.focusSSHTab(tabID)
									})
								})
								go func() {
									_ = notif.Show()
								}()
							}
							if a.isWindowVisible() {
								a.win().FlashFrame(true)
							}
						}
					}
				})
			})
		}
	}

	m.Open = false
	if cfg.Enabled {
		a.pushToast(i18n.T("t_ssh_watch_enabled_title"), tabTitle, "success")
	} else {
		a.pushToast(i18n.T("t_ssh_watch_disabled_title"), tabTitle, "info")
	}
}

// --- 6. 分屏布局与标签增强 ---

func collectOrderedLeafTabIDs(node *sshPaneNode, seen map[string]bool, out *[]string) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		if node.TabID != "" && !seen[node.TabID] {
			seen[node.TabID] = true
			*out = append(*out, node.TabID)
		}
		return
	}
	collectOrderedLeafTabIDs(node.First, seen, out)
	collectOrderedLeafTabIDs(node.Second, seen, out)
}

func buildBalancedGrid2x2Tree(tabIDs []string) *sshPaneNode {
	switch len(tabIDs) {
	case 0:
		return nil
	case 1:
		return &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[0]}
	case 2:
		return &sshPaneNode{
			ID:        "pane-" + uuid.NewString()[:8],
			IsSplit:   true,
			Direction: splitHorizontal,
			Ratio:     50,
			First:     &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[0]},
			Second:    &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[1]},
		}
	case 3:
		top := &sshPaneNode{
			ID:        "pane-" + uuid.NewString()[:8],
			IsSplit:   true,
			Direction: splitHorizontal,
			Ratio:     50,
			First:     &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[0]},
			Second:    &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[1]},
		}
		return &sshPaneNode{
			ID:        "pane-" + uuid.NewString()[:8],
			IsSplit:   true,
			Direction: splitVertical,
			Ratio:     50,
			First:     top,
			Second:    &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[2]},
		}
	default:
		top := &sshPaneNode{
			ID:        "pane-" + uuid.NewString()[:8],
			IsSplit:   true,
			Direction: splitHorizontal,
			Ratio:     50,
			First:     &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[0]},
			Second:    &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[1]},
		}
		bottom := &sshPaneNode{
			ID:        "pane-" + uuid.NewString()[:8],
			IsSplit:   true,
			Direction: splitHorizontal,
			Ratio:     50,
			First:     &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[2]},
			Second:    &sshPaneNode{ID: "pane-" + uuid.NewString()[:8], TabID: tabIDs[3]},
		}
		return &sshPaneNode{
			ID:        "pane-" + uuid.NewString()[:8],
			IsSplit:   true,
			Direction: splitVertical,
			Ratio:     50,
			First:     top,
			Second:    bottom,
		}
	}
}

// applyQuickGrid2x2Layout 将当前会话池中最多 4 个已开终端排成 2x2 平衡分屏树
func (a *Module) applyQuickGrid2x2Layout() {
	ws := a.sshWS
	if ws == nil || len(ws.tabs) < 2 {
		a.pushToast(i18n.T("t_ssh_grid2x2_need_more"), "", "info")
		return
	}

	seen := map[string]bool{}
	ordered := make([]string, 0, len(ws.tabs))
	// 优先保留当前激活工作区中的窗格顺序
	if active := a.activeWorkspaceTab(); active != nil && active.Root != nil {
		collectOrderedLeafTabIDs(active.Root, seen, &ordered)
	}
	for _, w := range ws.workspaces {
		collectOrderedLeafTabIDs(w.Root, seen, &ordered)
	}
	// 补充可能游离的已开终端（按 ID 排序保证确定性）
	var extra []string
	for id := range ws.tabs {
		if !seen[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	ordered = append(ordered, extra...)

	// 过滤掉已不存在的 tabID 并最多取 4 个
	selected := make([]string, 0, 4)
	selectedSet := map[string]bool{}
	for _, id := range ordered {
		if _, ok := ws.tabs[id]; !ok {
			continue
		}
		selected = append(selected, id)
		selectedSet[id] = true
		if len(selected) == 4 {
			break
		}
	}
	if len(selected) < 2 {
		a.pushToast(i18n.T("t_ssh_grid2x2_need_more"), "", "info")
		return
	}

	// 从其他工作区中剥离已并入 2x2 网格的终端叶节点
	keptWS := make([]*sshWorkspaceTab, 0, len(ws.workspaces)+1)
	for _, w := range ws.workspaces {
		curRoot := w.Root
		for id := range selectedSet {
			curRoot, _ = removePaneNode(curRoot, id)
		}
		if curRoot != nil {
			w.Root = curRoot
			if w.ZoomedTabID != "" && selectedSet[w.ZoomedTabID] {
				w.ZoomedTabID = ""
			}
			keptWS = append(keptWS, w)
		}
	}

	titles := make([]string, 0, len(selected))
	for _, id := range selected {
		if t := ws.tabs[id]; t != nil {
			titles = append(titles, uikit.TruncateText(t.Title, 12))
		}
	}
	gridWS := &sshWorkspaceTab{
		ID:    "ws-" + uuid.NewString()[:8],
		Title: "2x2 · " + strings.Join(titles, " | "),
		Root:  buildBalancedGrid2x2Tree(selected),
	}
	ws.workspaces = append([]*sshWorkspaceTab{gridWS}, keptWS...)
	ws.activeWSID = gridWS.ID
	ws.focusedTabID = selected[0]
	a.syncTerminalVisibility()
	if first := ws.tabs[selected[0]]; first != nil {
		a.focusTerminalWidget(first)
	}
	a.pushToast(i18n.T("t_ssh_grid2x2_applied_title"), i18n.Tf("t_ssh_grid2x2_applied_desc", i18n.Args{"count": len(selected)}), "success")
}

// togglePaneZoom 临时最大化当前分屏中的单个窗格，再次点击恢复原分屏布局
func (a *Module) togglePaneZoom(w *sshWorkspaceTab, tabID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if w == nil {
		w = a.activeWorkspaceTab()
	}
	if w == nil || w.Root == nil {
		return
	}
	if tabID == "" {
		tabID = ws.focusedTabID
	}
	if tabID == "" {
		tabID = firstLeafTabID(w.Root)
	}
	if w.ZoomedTabID == tabID {
		w.ZoomedTabID = ""
		a.syncTerminalVisibility()
		return
	}
	leaves := map[string]bool{}
	collectLeafTabIDs(w.Root, leaves)
	if !leaves[tabID] {
		return
	}
	w.ZoomedTabID = tabID
	a.focusSSHTab(tabID)
	a.syncTerminalVisibility()
}

// reorderWorkspaceTab 将源工作区标签拖拽重排至目标标签位置
func (a *Module) reorderWorkspaceTab(srcWSID, dstWSID string) {
	ws := a.sshWS
	if ws == nil || srcWSID == "" || dstWSID == "" || srcWSID == dstWSID {
		return
	}
	srcIdx, dstIdx := -1, -1
	for i, w := range ws.workspaces {
		if w.ID == srcWSID {
			srcIdx = i
		}
		if w.ID == dstWSID {
			dstIdx = i
		}
	}
	if srcIdx < 0 || dstIdx < 0 || srcIdx == dstIdx {
		return
	}
	item := ws.workspaces[srcIdx]
	without := make([]*sshWorkspaceTab, 0, len(ws.workspaces))
	without = append(without, ws.workspaces[:srcIdx]...)
	without = append(without, ws.workspaces[srcIdx+1:]...)

	reordered := make([]*sshWorkspaceTab, 0, len(ws.workspaces))
	reordered = append(reordered, without[:dstIdx]...)
	reordered = append(reordered, item)
	reordered = append(reordered, without[dstIdx:]...)
	ws.workspaces = reordered
}

func (a *Module) openTabRenameModal(w *sshWorkspaceTab) {
	if a.sshWS == nil {
		return
	}
	if w == nil {
		w = a.activeWorkspaceTab()
	}
	if w == nil {
		return
	}
	a.sshWS.tabRenameModal = sshTabRenameModalState{
		Open:        true,
		WorkspaceID: w.ID,
		Title:       w.Title,
		Color:       w.Color,
	}
}

func (a *Module) commitTabRenameModal() {
	ws := a.sshWS
	if ws == nil || !ws.tabRenameModal.Open {
		return
	}
	m := ws.tabRenameModal
	ws.tabRenameModal.Open = false
	for _, w := range ws.workspaces {
		if w.ID == m.WorkspaceID {
			if title := strings.TrimSpace(m.Title); title != "" {
				w.Title = title
			}
			w.Color = strings.TrimSpace(m.Color)
			return
		}
	}
}

func (a *Module) toggleWorkspaceTabLock(wsID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if wsID == "" {
		wsID = ws.activeWSID
	}
	for _, w := range ws.workspaces {
		if w.ID == wsID {
			w.Locked = !w.Locked
			if w.Locked {
				a.pushToast(i18n.T("t_ssh_tab_locked_title"), w.Title, "info")
			} else {
				a.pushToast(i18n.T("t_ssh_tab_unlocked_title"), w.Title, "info")
			}
			return
		}
	}
}

// exportSearchMatchedLines 提取当前终端全部命中搜索条件的行并复制至剪贴板
func (a *Module) exportSearchMatchedLines() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	tab := a.focusedTerminalTab()
	if tab == nil || tab.session == nil {
		a.pushToast(i18n.T("t_ssh_toast_no_active_terminal"), i18n.T("t_ssh_toast_no_active_terminal_desc"), "warning")
		return
	}
	if strings.TrimSpace(ws.searchQuery) == "" {
		a.pushToast(i18n.T("t_ssh_search_export_empty_query"), "", "warning")
		return
	}
	content, count, err := tab.session.ExportMatchedLines(termemu.SearchOptions{
		Query:         ws.searchQuery,
		Regex:         ws.searchOpts.Regex,
		CaseSensitive: ws.searchOpts.CaseSensitive,
		WholeWord:     ws.searchOpts.WholeWord,
	})
	if err != nil {
		a.pushToast(i18n.T("t_ssh_search_export_failed"), i18n.FormatError(err), "error")
		return
	}
	if count == 0 || content == "" {
		a.pushToast(i18n.T("t_ssh_search_zero_matches"), "", "info")
		return
	}
	if !a.disableDesktop() {
		mygo.Clipboard.WriteText(content)
	}
	a.pushToast(
		i18n.T("t_ssh_search_exported_title"),
		i18n.Tf("t_ssh_search_exported_desc", i18n.Args{"count": count}),
		"success",
	)
}

// --- 7. 统一终端扩展弹窗渲染 ---

// renderSSHTermExtModals 统一渲染宏库 / 日志高亮规则 / 多行粘贴预览 / 输出监控 / 标签重命名弹窗
func (a *Module) renderSSHTermExtModals(c *ui.Context, p uikit.Palette) {
	if a.sshWS == nil {
		return
	}
	a.renderSSHMacroModal(c, p)
	a.renderSSHHighlightRulesModal(c, p)
	a.renderSSHMultilinePasteModal(c, p)
	a.renderSSHWatchModal(c, p)
	a.renderSSHTabRenameModal(c, p)
}

func (a *Module) renderSSHMacroModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.macroModal
	panelW := a.sshModalWidth(c, 640, 680)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-macro-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(35).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshmac-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_macro_modal_title")
				panel := ui.Column(c.Key("sshmac-panel")).Width(panelW).MaxHeight(680).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					recording := ws.macroRecorder != nil && ws.macroRecorder.IsRecording()
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconBolt).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						recLbl := i18n.T("t_ssh_macro_rec_start_btn")
						recIcon := uikit.IconPlay
						if recording {
							recLbl = i18n.Tf("t_ssh_macro_rec_stop_btn", i18n.Args{"count": ws.macroRecorder.StepCount()})
							recIcon = uikit.IconStop
						}
						if a.renderSSHTinyBtn(c, p, "mac-rec-tog", recIcon, recLbl, recording) {
							a.toggleMacroRecording()
						}
						if uikit.RenderIconButton(c, p, "sshmac-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Row(c).Padding(0, 16, 10, 16).Gap(6).Children(func() {
						if uikit.RenderToggleChip(c, p, "mac-tab-0", i18n.Tf("t_ssh_macro_tab_list", i18n.Args{"count": len(ws.macros)}), m.Tab == 0) {
							m.Tab = 0
							m.ErrMsg = ""
						}
						editTabLbl := i18n.T("t_ssh_macro_tab_new")
						if m.EditID != "" {
							editTabLbl = i18n.T("t_ssh_macro_tab_edit")
						}
						if uikit.RenderToggleChip(c, p, "mac-tab-1", editTabLbl, m.Tab == 1) {
							m.Tab = 1
							m.ErrMsg = ""
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}
							if m.StatusMsg != "" {
								ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SuccessSoft).Children(func() {
									ui.Text(c, m.StatusMsg).FontSize(p.FS(11.5)).TextColor(p.Success)
								})
							}

							if m.Tab == 0 {
								if len(ws.macros) == 0 {
									ui.Column(c).FillWidth().Padding(18).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Text(c, i18n.T("t_ssh_macro_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
									})
								} else {
									focused := a.focusedTerminalTab()
									for _, rec := range ws.macros {
										rc := rec
										isRunning := focused != nil && focused.MacroRunning && m.RunningID == rc.ID
										ui.Column(c.Key("mac-item-"+rc.ID)).FillWidth().Padding(10, 12).Gap(5).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
											ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
												ui.Text(c, rc.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
												if rc.Category != "" {
													uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, rc.Category)
												}
												uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_ssh_macro_steps_count", i18n.Args{"count": len(rc.Steps)}))
											})
											if rc.Description != "" {
												ui.Text(c, rc.Description).FontSize(p.FS(11)).TextColor(p.TextSecondary)
											}
											ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
												if isRunning {
													if uikit.RenderDangerAction(c, p, "mac-stop-"+rc.ID, uikit.IconStop, i18n.T("t_ssh_macro_stop_btn")) {
														a.stopTabMacro(focused)
													}
												} else {
													if a.renderSSHTinyBtn(c, p, "mac-run-"+rc.ID, uikit.IconPlay, i18n.T("t_ssh_macro_run_btn"), true) {
														a.runMacroOnTab(focused, rc)
													}
												}
												if a.renderSSHTinyBtn(c, p, "mac-ed-"+rc.ID, uikit.IconEdit, i18n.T("t_ssh_action_edit"), false) {
													a.openEditMacroModal(rc)
												}
												ui.Spacer(c)
												if a.renderSSHTinyBtn(c, p, "mac-del-"+rc.ID, uikit.IconTrash, i18n.T("t_ssh_action_delete"), false) {
													a.deleteMacro(rc.ID)
												}
											})
										})
									}
								}

								// 内置示例一键添加
								ui.Box(c).Height(1).FillWidth().Background(p.Divider)
								ui.Text(c, i18n.T("t_ssh_macro_samples_heading")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.TextSecondary)
								for _, sm := range sshcore.DefaultSampleMacros() {
									sc := sm
									ui.Row(c.Key("mac-sm-"+sc.ID)).FillWidth().Padding(8, 10).Gap(8).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
										ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
											ui.Text(c, sc.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
											ui.Text(c, sc.Description).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
										})
										if a.renderSSHTinyBtn(c, p, "mac-add-sm-"+sc.ID, uikit.IconPlus, i18n.T("t_ssh_macro_add_sample_btn"), false) {
											a.addSampleMacro(sc)
										}
									})
								}
							} else {
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_macro_name_label"), "")
								uikit.RenderStyledInput(c, p, "mac-name", &m.Name, i18n.T("t_ssh_macro_name_placeholder"), i18n.T("t_ssh_macro_name_label"), false)
								ui.Row(c).Gap(8).Children(func() {
									ui.Column(c).Width(160).Shrink(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_macro_category_label"), "")
										uikit.RenderStyledInput(c, p, "mac-cat", &m.Category, "bastion / ops", i18n.T("t_ssh_macro_category_label"), false)
									})
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_macro_desc_label"), "")
										uikit.RenderStyledInput(c, p, "mac-desc", &m.Description, i18n.T("t_ssh_macro_desc_placeholder"), i18n.T("t_ssh_macro_desc_label"), false)
									})
								})
								parsedCnt := len(parseMacroStepsText(m.StepsText))
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_macro_steps_label"), "")
									ui.Spacer(c)
									uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_ssh_macro_steps_count", i18n.Args{"count": parsedCnt}))
								})
								ui.Text(c, i18n.T("t_ssh_macro_steps_syntax_hint")).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted)
								box := ui.Box(c).FillWidth().Height(156).Padding(8, 10).Direction(ui.LeftToRight)
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextAreaBase(c.Key("mac-steps-area"), &m.StepsText).
										Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
										Direction(ui.LeftToRight).TextColor(p.Text).
										Placeholder("WAIT:Opt>:10000\nENTER:1\nDELAY:300\nENTER:uptime").
										Label(i18n.T("t_ssh_macro_steps_label"))
								})
								ui.Row(c).Gap(8).Children(func() {
									ui.Spacer(c)
									if uikit.RenderPillButton(c, p, "mac-edit-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
										m.EditID, m.Name, m.Category, m.Description, m.StepsText, m.Steps = "", "", "", "", "", nil
										m.Tab = 0
									}
									if uikit.RenderPrimaryAction(c, p, "mac-save", uikit.IconCheck, i18n.T("t_ssh_macro_save_btn")) {
										a.saveMacroFromModal()
									}
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "sshmac-done", uikit.IconCheck, i18n.T("t_ssh_settings_done")) {
							m.Open = false
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHHighlightRulesModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.hlRulesModal
	panelW := a.sshModalWidth(c, 640, 680)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-hl-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(35).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshhl-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_hl_modal_title")
				panel := ui.Column(c.Key("sshhl-panel")).Width(panelW).MaxHeight(690).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconPalette).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sshhl-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							// 1. 内置场景高亮模板切换
							activeProf := normalizeHighlightProfile(a.sshCfg.HighlightProfile)
							ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, i18n.T("t_ssh_hl_profile_section")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Row(c).Gap(6).Wrap().Children(func() {
									profiles := []struct {
										id    string
										label string
									}{
										{"general", i18n.T("t_ssh_hl_profile_general")},
										{"nginx", "Nginx / HTTP"},
										{"k8s", "Kubernetes"},
										{"dev", i18n.T("t_ssh_hl_profile_dev")},
										{"sql", "SQL"},
										{"network", i18n.T("t_ssh_hl_profile_network")},
									}
									for _, pr := range profiles {
										if uikit.RenderToggleChip(c, p, "hl-pr-"+pr.id, pr.label, activeProf == pr.id) {
											a.sshCfg.HighlightProfile = pr.id
											a.applySSHSettingsToTabs()
										}
									}
								})
							})

							// 2. 自定义规则表单（新建/编辑）
							ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
								formTitle := i18n.T("t_ssh_hl_new_rule_heading")
								if m.EditID != "" {
									formTitle = i18n.T("t_ssh_hl_edit_rule_heading")
								}
								ui.Text(c, formTitle).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
								if m.ErrMsg != "" {
									ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
								}
								ui.Row(c).Gap(8).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_hl_name_label"), "")
										uikit.RenderStyledInput(c, p, "hl-name", &m.Name, i18n.T("t_ssh_hl_name_placeholder"), i18n.T("t_ssh_hl_name_label"), false)
									})
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_hl_pattern_label"), "")
										a.renderSSHLTRInput(c, p, "hl-pat", &m.Pattern, `(?i)\b(TRACE|DEBUG)\b`, i18n.T("t_ssh_hl_pattern_label"), false)
									})
								})
								ui.Row(c).Gap(8).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_hl_fg_label"), "")
										a.renderSSHLTRInput(c, p, "hl-fg", &m.ColorHex, "#38BDF8", i18n.T("t_ssh_hl_fg_label"), false)
									})
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_hl_bg_label"), i18n.T("t_ssh_hl_bg_optional"))
										a.renderSSHLTRInput(c, p, "hl-bg", &m.BgHex, "#3F1D2B", i18n.T("t_ssh_hl_bg_label"), false)
									})
								})
								// 精选色板快捷选择（每项均含色点 + 文字标签）
								ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
									swatches := []struct {
										hex   string
										label string
									}{
										{"#F87171", i18n.T("t_ssh_color_red")},
										{"#FBBF24", i18n.T("t_ssh_color_amber")},
										{"#34D399", i18n.T("t_ssh_color_green")},
										{"#38BDF8", i18n.T("t_ssh_color_cyan")},
										{"#60A5FA", i18n.T("t_ssh_color_blue")},
										{"#C084FC", i18n.T("t_ssh_color_purple")},
									}
									for _, sw := range swatches {
										sc := sw
										active := strings.EqualFold(strings.TrimSpace(m.ColorHex), sc.hex)
										btn := ui.ButtonBase(c.Key("hl-sw-"+sc.hex)).Height(24).Padding(0, 7).Radius(6).
											AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(sc.label).Shrink(0)
										if active {
											btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
										} else if btn.Hovered() {
											btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
										} else {
											btn.Background(p.Card).Border(1, p.Border)
										}
										btn.Children(func() {
											ui.Box(c).Size(8, 8).Radius(99).Background(ui.Hex(sc.hex)).Shrink(0)
											ui.Text(c, sc.label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
										})
										if btn.Clicked() {
											m.ColorHex = sc.hex
										}
									}
									if uikit.RenderToggleChip(c, p, "hl-bold", i18n.T("t_ssh_hl_bold_toggle"), m.Bold) {
										m.Bold = !m.Bold
									}
								})
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									scopeCustom := m.Profile == "" || m.Profile == "custom" || m.Profile == "all"
									if uikit.RenderToggleChip(c, p, "hl-sc-all", i18n.T("t_ssh_hl_scope_all"), scopeCustom) {
										m.Profile = "custom"
									}
									if uikit.RenderToggleChip(c, p, "hl-sc-cur", i18n.Tf("t_ssh_hl_scope_profile", i18n.Args{"profile": activeProf}), !scopeCustom) {
										m.Profile = activeProf
									}
									ui.Spacer(c)
									if m.EditID != "" {
										if uikit.RenderPillButton(c, p, "hl-ed-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
											m.EditID, m.Name, m.Pattern, m.BgHex, m.Bold = "", "", "", "", false
										}
									}
									saveLbl := i18n.T("t_ssh_hl_add_rule_btn")
									if m.EditID != "" {
										saveLbl = i18n.T("t_ssh_hl_save_rule_btn")
									}
									if uikit.RenderPrimaryAction(c, p, "hl-save", uikit.IconPlus, saveLbl) {
										a.saveHighlightRuleFromModal()
									}
								})
							})

							// 3. 已保存自定义规则列表
							ui.Text(c, i18n.Tf("t_ssh_hl_rules_list_title", i18n.Args{"count": len(ws.hlRules)})).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.TextSecondary)
							if len(ws.hlRules) == 0 {
								ui.Text(c, i18n.T("t_ssh_hl_rules_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
							} else {
								for _, r := range ws.hlRules {
									rc := r
									fgCol, ok := parseHexColor(rc.ColorHex)
									if !ok {
										fgCol = p.Accent
									}
									ui.Row(c.Key("hl-row-"+rc.ID)).FillWidth().Padding(7, 10).Gap(8).Radius(8).
										Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
										ui.Box(c).Size(9, 9).Radius(99).Background(fgCol).Shrink(0)
										ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
											ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
												ui.Text(c, rc.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
												if rc.ProfileName != "" && rc.ProfileName != "custom" {
													uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, rc.ProfileName)
												}
											})
											ui.Text(c, rc.Pattern).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
										})
										togLbl := i18n.T("t_ssh_hl_state_off")
										if rc.Enabled {
											togLbl = i18n.T("t_ssh_hl_state_on")
										}
										if uikit.RenderToggleChip(c, p, "hl-tog-"+rc.ID, togLbl, rc.Enabled) {
											a.toggleHighlightRule(rc.ID)
										}
										if a.renderSSHTinyBtn(c, p, "hl-ed-"+rc.ID, uikit.IconEdit, i18n.T("t_ssh_action_edit"), false) {
											a.openEditHighlightRule(rc)
										}
										if a.renderSSHTinyBtn(c, p, "hl-del-"+rc.ID, uikit.IconTrash, i18n.T("t_ssh_action_delete"), false) {
											a.deleteHighlightRule(rc.ID)
										}
									})
								}
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "sshhl-done", uikit.IconCheck, i18n.T("t_ssh_settings_done")) {
							m.Open = false
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHMultilinePasteModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.multilinePasteModal
	panelW := a.sshModalWidth(c, 560, 600)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-mlpaste-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(37).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshmlp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_paste_modal_title")
				panel := ui.Column(c.Key("sshmlp-panel")).Width(panelW).MaxHeight(580).Radius(13).Background(p.Drawer).
					Border(1, p.Warning.Alpha(0.55)).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					curLines := countPasteLines(m.Text)
					m.LineCount = curLines
					ui.Row(c).Padding(12, 16).Gap(8).Background(p.WarningSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(16, 16).TextColor(p.Warning).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Warning).Grow(1).SingleLine()
						uikit.RenderBadge(c, p, p.Card, p.Warning, i18n.Tf("t_ssh_paste_lines_badge", i18n.Args{"count": curLines}))
						if uikit.RenderIconButton(c, p, "sshmlp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, i18n.T("t_ssh_paste_modal_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						box := ui.Box(c).FillWidth().Height(196).Padding(8, 10).Direction(ui.LeftToRight)
						uikit.StyleInputBox(box, p, false)
						box.Children(func() {
							ui.TextAreaBase(c.Key("sshmlp-text"), &m.Text).
								Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
								Direction(ui.LeftToRight).TextColor(p.Text).
								Label(i18n.T("t_ssh_paste_preview_label"))
						})
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_ssh_paste_delay_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							for _, ms := range []int{30, 80, 150, 300} {
								if uikit.RenderToggleChip(c, p, fmt.Sprintf("mlp-dl-%d", ms), fmt.Sprintf("%dms", ms), m.DelayMs == ms) {
									m.DelayMs = ms
								}
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						if uikit.RenderPillButton(c, p, "sshmlp-cancel", uikit.IconClose, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshmlp-single", uikit.IconCopy, i18n.T("t_ssh_paste_single_line_btn"), false) {
							a.commitMultilinePaste("single_line")
						}
						if uikit.RenderPillButton(c, p, "sshmlp-slow", uikit.IconPlay, i18n.T("t_ssh_paste_line_by_line_btn"), false) {
							a.commitMultilinePaste("line_by_line")
						}
						if uikit.RenderPrimaryAction(c, p, "sshmlp-direct", uikit.IconCheck, i18n.T("t_ssh_paste_direct_btn")) {
							a.commitMultilinePaste("direct")
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHWatchModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.watchModal
	panelW := a.sshModalWidth(c, 460, 500)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-watch-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(35).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshwat-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_watch_modal_title")
				panel := ui.Column(c.Key("sshwat-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconBell).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sshwat-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
						if t := ws.tabs[m.TabID]; t != nil {
							ui.Text(c, i18n.Tf("t_ssh_watch_target_host", i18n.Args{"host": t.Title})).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Accent)
						}
						ui.Row(c).Gap(6).Wrap().Children(func() {
							if uikit.RenderToggleChip(c, p, "wat-en", i18n.T("t_ssh_watch_enable_toggle"), m.Enabled) {
								m.Enabled = !m.Enabled
							}
							if uikit.RenderToggleChip(c, p, "wat-once", i18n.T("t_ssh_watch_notify_once"), m.NotifyOnce) {
								m.NotifyOnce = !m.NotifyOnce
							}
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_watch_silence_label"), i18n.T("t_ssh_watch_silence_hint"))
						a.renderSSHLTRInput(c, p, "wat-sil", &m.SilenceSecTxt, "10", i18n.T("t_ssh_watch_silence_label"), false)
						ui.Row(c).Gap(5).Wrap().Children(func() {
							for _, sec := range []string{"0", "5", "10", "30", "60"} {
								lbl := sec + "s"
								if sec == "0" {
									lbl = i18n.T("t_ssh_watch_silence_off")
								}
								if uikit.RenderToggleChip(c, p, "wat-sp-"+sec, lbl, strings.TrimSpace(m.SilenceSecTxt) == sec) {
									m.SilenceSecTxt = sec
								}
							}
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_watch_pattern_label"), i18n.T("t_ssh_watch_pattern_hint"))
						a.renderSSHLTRInput(c, p, "wat-pat", &m.Pattern, `(?i)(done|completed|error|ready)`, i18n.T("t_ssh_watch_pattern_label"), false)
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshwat-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshwat-save", uikit.IconCheck, i18n.T("t_ssh_watch_save_btn")) {
							a.commitTabWatchModal()
						}
					})
				})
			})
		})
	})
}

func (a *Module) renderSSHTabRenameModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.tabRenameModal
	panelW := a.sshModalWidth(c, 420, 460)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-tabren-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(35).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshtr-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_tab_rename_title")
				panel := ui.Column(c.Key("sshtr-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconTag).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "sshtr-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_tab_rename_name_label"), "")
						uikit.RenderStyledInput(c, p, "sshtr-title", &m.Title, i18n.T("t_ssh_tab_rename_name_placeholder"), i18n.T("t_ssh_tab_rename_name_label"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_tab_rename_color_label"), "")
						ui.Row(c).Gap(6).Wrap().Children(func() {
							colors := []struct {
								id    string
								hex   string
								label string
							}{
								{"", "", i18n.T("t_ssh_color_none")},
								{"blue", "#60A5FA", i18n.T("t_ssh_color_blue")},
								{"green", "#34D399", i18n.T("t_ssh_color_green")},
								{"amber", "#FBBF24", i18n.T("t_ssh_color_amber")},
								{"red", "#F87171", i18n.T("t_ssh_color_red")},
								{"purple", "#C084FC", i18n.T("t_ssh_color_purple")},
								{"cyan", "#38BDF8", i18n.T("t_ssh_color_cyan")},
							}
							for _, co := range colors {
								cc := co
								active := m.Color == cc.id
								btn := ui.ButtonBase(c.Key("tr-col-"+cc.id)).Height(25).Padding(0, 8).Radius(6).
									AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(cc.label).Shrink(0)
								if active {
									btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
								} else if btn.Hovered() {
									btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
								} else {
									btn.Background(p.Card).Border(1, p.Border)
								}
								btn.Children(func() {
									if cc.hex != "" {
										ui.Box(c).Size(8, 8).Radius(99).Background(ui.Hex(cc.hex)).Shrink(0)
									}
									ui.Text(c, cc.label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
								})
								if btn.Clicked() {
									m.Color = cc.id
								}
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshtr-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshtr-save", uikit.IconCheck, i18n.T("t_ssh_tab_rename_save_btn")) {
							a.commitTabRenameModal()
						}
					})
				})
			})
		})
	})
}
