package ui

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo"
	"github.com/google/uuid"
)

// --- 专业运维扩展模态与抽屉状态结构体 ---

type sshKeyVaultModalState struct {
	Open         bool
	Tab          int // 0=密钥列表, 1=生成新密钥, 2=导入私钥
	NewName      string
	NewType      string // ed25519 | rsa
	NewPass      string
	ImportName   string
	ImportPath   string
	ImportPass   string
	DeployKeyID  string
	DeployHostID string
	Busy         bool
	Deploying    bool
	ErrMsg       string
	StatusMsg    string
}

type sshChallengeResponse struct {
	Answers []string
	Err     error
}

type pendingSSHChallenge struct {
	Req    sshcore.AuthChallengeRequest
	RespCh chan sshChallengeResponse
}

type sshChallengeModalState struct {
	Open    bool
	Req     sshcore.AuthChallengeRequest
	Answers []string
	RespCh  chan sshChallengeResponse
	Queue   []pendingSSHChallenge
}

type pendingSSHHostKey struct {
	Req    sshcore.HostKeyConfirmRequest
	RespCh chan bool
}

type sshHostKeyConfirmModalState struct {
	Open   bool
	Req    sshcore.HostKeyConfirmRequest
	RespCh chan bool
	Queue  []pendingSSHHostKey
}

type sshDangerGuardModalState struct {
	Open            bool
	Command         string
	RuleID          string
	MatchedPattern  string
	TargetSummary   string
	Broadcast       bool
	TabID           string
	AutoEnter       bool
	FromTypingEnter bool
	SubmitKey       uv.KeyPressEvent
	Targets         []sshInputTarget
	Unverified      bool
	Paste           bool
	Payload         string
}

type sshSnippetParamModalState struct {
	Open      bool
	Snippet   sshcore.QuickSnippet
	Params    []sshcore.SnippetParam
	Values    map[string]string
	Broadcast bool
}

type sshPaletteModalState struct {
	Open   bool
	Query  string
	Filter string // all | hosts | snippets | history
}

type sshSFTPOpModalState struct {
	Open        bool
	Kind        string // rename | chmod | newfile
	HostID      string
	TargetPath  string
	CurrentName string
	InputText   string
	ModeOctal   string
	ErrMsg      string
}

type sshInspectDrawerState struct {
	Open       bool
	SubTab     int // 0=进程 Top, 1=监听端口, 2=Docker 容器, 3=多盘与多卡 GPU
	HostID     string
	RequestSeq uint64
	Loading    bool
	ProcFilter string
	Snap       *sshcore.RemoteInspectSnapshot
	ErrMsg     string
}

// --- 1. 自动重连与 Tmux 续活 ---

func effectiveSSHStartupCmd(host sshcore.HostProfile) string {
	if cmd := strings.TrimSpace(host.StartupCmd); cmd != "" {
		return cmd
	}
	if sess := strings.TrimSpace(host.TmuxSession); sess != "" {
		safe := strings.ReplaceAll(sess, "'", "")
		if safe != "" {
			return fmt.Sprintf("tmux new-session -As '%s' 2>/dev/null || true", safe)
		}
	}
	return ""
}

func (a *Module) scheduleSSHAutoReconnect(tab *sshTerminalTab) {
	if tab == nil || tab.Profile == nil || tab.UserClosed || tab.Connecting || tab.Connected || a.isSSHVaultLocked() {
		return
	}
	delays := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}
	if tab.ReconnectAttempt >= len(delays) {
		tab.StatusText = i18n.T("t_ssh_reconnect_exhausted")
		return
	}
	delay := delays[tab.ReconnectAttempt]
	attempt := tab.ReconnectAttempt + 1
	tab.ReconnectAttempt = attempt
	if tab.ReconnectCancel != nil {
		tab.ReconnectCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	tab.ReconnectCancel = cancel
	tab.StatusText = i18n.Tf("t_ssh_reconnect_scheduled", i18n.Args{
		"sec":     int(delay.Seconds()),
		"attempt": attempt,
		"max":     len(delays),
	})

	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case <-timer.C:
			a.updateUI(func() {
				if tab.UserClosed || tab.Connected || tab.Connecting {
					return
				}
				a.reconnectTab(tab, true)
			})
		}
	}()
}

// --- 2. 终端会话日志录制与纯文本导出 ---

func (a *Module) effectiveSSHLogDir() string {
	if d := strings.TrimSpace(a.sshCfg.LogDir); d != "" {
		return d
	}
	if a.dataDir() != "" {
		return filepath.Join(a.dataDir(), "logs", "ssh")
	}
	return appcfg.TempSubDir("agent_deck_ssh_logs")
}

func sanitizeLogFilename(name string) string {
	out := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, strings.TrimSpace(name))
	if out == "" {
		return "session"
	}
	return out
}

func (a *Module) startTabSessionLogQuiet(tab *sshTerminalTab, sess *termemu.Session) {
	if tab == nil || sess == nil || a.isDemo() {
		return
	}
	fname := fmt.Sprintf("%s_%s.log", sanitizeLogFilename(tab.Title), time.Now().Format("20060102_150405"))
	fullPath := filepath.Join(a.effectiveSSHLogDir(), fname)
	_ = sess.StartLogging(fullPath, "AgentDeck SSH · "+tab.Title)
}

func (a *Module) toggleTabSessionLogging(tab *sshTerminalTab) {
	if tab == nil || tab.session == nil {
		return
	}
	a.touchSSHVaultActivity()
	if tab.session.IsLogging() {
		p := tab.session.LogPath()
		transcript := tab.session.ExportTranscript()
		tab.session.StopLogging()
		a.archiveSSHLogToFTSAsync(tab.HostID, tab.HostName, tab.Title, transcript)
		a.pushToast(i18n.T("t_ssh_log_stopped"), p, "info")
		return
	}
	fname := fmt.Sprintf("%s_%s.log", sanitizeLogFilename(tab.Title), time.Now().Format("20060102_150405"))
	fullPath := filepath.Join(a.effectiveSSHLogDir(), fname)
	if err := tab.session.StartLogging(fullPath, "AgentDeck SSH · "+tab.Title); err != nil {
		a.pushToast(i18n.T("t_ssh_log_start_failed"), err.Error(), "error")
		return
	}
	a.pushToast(i18n.T("t_ssh_log_started"), fullPath, "success")
}

func (a *Module) exportTabTranscript(tab *sshTerminalTab) {
	if tab == nil || tab.session == nil {
		return
	}
	a.touchSSHVaultActivity()
	content := tab.session.ExportTranscript()
	a.archiveSSHLogToFTSAsync(tab.HostID, tab.HostName, tab.Title, content)
	defaultName := fmt.Sprintf("%s_transcript_%s.log", sanitizeLogFilename(tab.Title), time.Now().Format("20060102_150405"))
	if a.isDemo() || a.disableDesktop() {
		a.pushToast(i18n.T("t_ssh_log_exported_demo"), fmt.Sprintf("%s (%d B)", defaultName, len(content)), "success")
		return
	}
	saveTitle := i18n.T("t_ssh_log_export_dialog_title")
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.win(),
			Title:       saveTitle,
			DefaultPath: defaultName,
			Filters: []mygo.FileFilter{
				{Name: "Log / Text", Extensions: []string{"log", "txt"}},
			},
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		if werr := os.WriteFile(dest, []byte(content), 0o644); werr != nil {
			a.updateUI(func() {
				a.pushToast(i18n.T("t_ssh_log_export_failed"), werr.Error(), "error")
			})
			return
		}
		a.updateUI(func() {
			a.pushToast(i18n.T("t_ssh_log_exported"), dest, "success")
		})
	}()
}

// --- 3. 生产环境高危命令拦截护栏 ---

func (a *Module) shouldGuardDangerousCommand(tab *sshTerminalTab, broadcast bool) bool {
	mode := strings.ToLower(strings.TrimSpace(a.sshCfg.DangerGuardMode))
	if mode == "" {
		mode = "prod_and_broadcast"
	}
	if mode == "off" {
		return false
	}
	if mode == "all" {
		return true
	}
	// 默认策略：仅拦截 PROD 生产主机与 MultiExec 广播
	if broadcast {
		return true
	}
	if tab != nil && tab.Profile != nil && strings.EqualFold(tab.Profile.EnvTier, "prod") {
		return true
	}
	return false
}

func (a *Module) openDangerGuardModal(cmd string, match sshcore.DangerRuleMatch, tab *sshTerminalTab, broadcast bool, autoEnter bool, fromTypingEnter bool) {
	if a.sshWS == nil {
		return
	}
	target := i18n.T("t_ssh_danger_target_active")
	if broadcast {
		target = i18n.T("t_ssh_danger_target_broadcast")
	} else if tab != nil {
		target = tab.Title
		if tab.Profile != nil && tab.Profile.EnvTier == "prod" {
			target = "[PROD] " + tab.Title
		}
	}
	tabID := ""
	if tab != nil {
		tabID = tab.ID
	}
	targets := a.captureSSHInputTargets(tab, broadcast, fromTypingEnter)
	if broadcast {
		labels := make([]string, 0, len(targets))
		for _, recipient := range targets {
			labels = append(labels, firstNonEmpty(recipient.tab.Title, recipient.tab.HostID, recipient.tab.ID))
		}
		target += ": " + strings.Join(labels, ", ")
	}
	a.sshWS.dangerModal = sshDangerGuardModalState{
		Open:            true,
		Command:         cmd,
		Payload:         cmd,
		RuleID:          match.RuleID,
		MatchedPattern:  match.Pattern,
		TargetSummary:   target,
		Broadcast:       broadcast,
		TabID:           tabID,
		AutoEnter:       autoEnter,
		FromTypingEnter: fromTypingEnter,
		SubmitKey:       uv.KeyPressEvent{Code: vt.KeyEnter},
		Targets:         targets,
	}
}

func (a *Module) confirmDangerGuard() {
	if a.sshWS == nil || !a.sshWS.dangerModal.Open {
		return
	}
	m := a.sshWS.dangerModal
	a.sshWS.dangerModal = sshDangerGuardModalState{}
	for _, target := range m.Targets {
		if !a.sshInputTargetValid(target) {
			a.pushToast(i18n.T("t_ssh_toast_not_connected"), m.TargetSummary, "warning")
			return
		}
	}
	for _, target := range m.Targets {
		tab := target.tab
		if m.Paste {
			trackSSHInputText(tab, m.Payload)
			target.session.Paste(m.Payload)
		} else if m.FromTypingEnter {
			tab.inputLineBuf = ""
			tab.inputLineDirty = false
			target.session.SendKey(m.SubmitKey)
		} else {
			a.deliverSSHCommand(target, m.Payload, m.AutoEnter, !m.Unverified)
		}
	}
	if tab := a.sshWS.tabs[m.TabID]; tab != nil {
		a.focusTerminalWidget(tab)
	}
}

func (a *Module) cancelDangerGuard() {
	if a.sshWS == nil || !a.sshWS.dangerModal.Open {
		return
	}
	m := a.sshWS.dangerModal
	a.sshWS.dangerModal = sshDangerGuardModalState{}
	if m.FromTypingEnter && !m.Unverified {
		for _, target := range m.Targets {
			if !a.sshInputTargetValid(target) {
				continue
			}
			tab := target.tab
			tab.inputLineBuf = ""
			tab.inputLineDirty = false
			// 发送 Ctrl+U 清除远端当前未提交的危险输入行，避免误按回车
			target.session.SendKey(uv.KeyPressEvent{Code: 'u', Mod: vt.ModCtrl})
		}
		if tab := a.sshWS.tabs[m.TabID]; tab != nil {
			a.focusTerminalWidget(tab)
		}
	}
}

// --- 4. 交互式 2FA/OTP 挑战与首次未知主机指纹核验（FIFO 并发队列，防止多主机并发连接互相覆盖） ---

func (a *Module) handlePoolAuthChallenge(ctx context.Context, req sshcore.AuthChallengeRequest) ([]string, error) {
	if a.sshWS == nil {
		return nil, i18n.NewError("t_err_ssh_2fa_canceled", "Interactive 2FA authentication canceled", nil, nil)
	}
	respCh := make(chan sshChallengeResponse, 1)
	a.updateUI(func() {
		a.sshWS.authModalMu.Lock()
		defer a.sshWS.authModalMu.Unlock()
		m := &a.sshWS.challengeModal
		if !m.Open {
			m.Open = true
			m.Req = req
			m.Answers = make([]string, len(req.Questions))
			m.RespCh = respCh
		} else {
			m.Queue = append(m.Queue, pendingSSHChallenge{Req: req, RespCh: respCh})
		}
	})
	select {
	case <-ctx.Done():
		a.updateUI(func() {
			a.sshWS.authModalMu.Lock()
			defer a.sshWS.authModalMu.Unlock()
			m := &a.sshWS.challengeModal
			if m.RespCh == respCh {
				a.advanceChallengeModalLocked(m)
				return
			}
			for i := range m.Queue {
				if m.Queue[i].RespCh == respCh {
					m.Queue = append(m.Queue[:i], m.Queue[i+1:]...)
					break
				}
			}
		})
		return nil, ctx.Err()
	case r := <-respCh:
		return r.Answers, r.Err
	}
}

func (a *Module) advanceChallengeModalLocked(m *sshChallengeModalState) {
	if len(m.Queue) > 0 {
		next := m.Queue[0]
		m.Queue = m.Queue[1:]
		m.Open = true
		m.Req = next.Req
		m.Answers = make([]string, len(next.Req.Questions))
		m.RespCh = next.RespCh
		return
	}
	m.Open = false
	m.RespCh = nil
	m.Answers = nil
}

func (a *Module) submitChallengeModal(canceled bool) {
	if a.sshWS == nil {
		return
	}
	a.sshWS.authModalMu.Lock()
	m := &a.sshWS.challengeModal
	if !m.Open {
		a.sshWS.authModalMu.Unlock()
		return
	}
	ch := m.RespCh
	ans := append([]string(nil), m.Answers...)
	a.advanceChallengeModalLocked(m)
	a.sshWS.authModalMu.Unlock()
	if ch == nil {
		return
	}
	if canceled {
		ch <- sshChallengeResponse{Err: i18n.NewError("t_err_ssh_2fa_canceled", "Interactive 2FA authentication canceled", nil, nil)}
		return
	}
	ch <- sshChallengeResponse{Answers: ans}
}

func (a *Module) handlePoolHostKeyConfirm(ctx context.Context, req sshcore.HostKeyConfirmRequest) (bool, error) {
	if a.sshWS == nil {
		return false, i18n.NewError("t_err_ssh_hostkey_rejected", "Connection rejected: untrusted host fingerprint for {host}", i18n.Args{"host": req.HostAddr}, nil)
	}
	respCh := make(chan bool, 1)
	a.updateUI(func() {
		a.sshWS.authModalMu.Lock()
		defer a.sshWS.authModalMu.Unlock()
		m := &a.sshWS.hostKeyModal
		if !m.Open {
			m.Open = true
			m.Req = req
			m.RespCh = respCh
		} else {
			m.Queue = append(m.Queue, pendingSSHHostKey{Req: req, RespCh: respCh})
		}
	})
	select {
	case <-ctx.Done():
		a.updateUI(func() {
			a.sshWS.authModalMu.Lock()
			defer a.sshWS.authModalMu.Unlock()
			m := &a.sshWS.hostKeyModal
			if m.RespCh == respCh {
				a.advanceHostKeyModalLocked(m)
				return
			}
			for i := range m.Queue {
				if m.Queue[i].RespCh == respCh {
					m.Queue = append(m.Queue[:i], m.Queue[i+1:]...)
					break
				}
			}
		})
		return false, ctx.Err()
	case approved := <-respCh:
		return approved, nil
	}
}

func (a *Module) advanceHostKeyModalLocked(m *sshHostKeyConfirmModalState) {
	if len(m.Queue) > 0 {
		next := m.Queue[0]
		m.Queue = m.Queue[1:]
		m.Open = true
		m.Req = next.Req
		m.RespCh = next.RespCh
		return
	}
	m.Open = false
	m.RespCh = nil
}

func (a *Module) submitHostKeyConfirmModal(approved bool) {
	if a.sshWS == nil {
		return
	}
	a.sshWS.authModalMu.Lock()
	m := &a.sshWS.hostKeyModal
	if !m.Open {
		a.sshWS.authModalMu.Unlock()
		return
	}
	ch := m.RespCh
	a.advanceHostKeyModalLocked(m)
	a.sshWS.authModalMu.Unlock()
	if ch != nil {
		ch <- approved
	}
}

// --- 5. SSH 密钥库与一键部署公钥 (ssh-copy-id) ---

func (a *Module) openKeyVaultModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	defHost := ws.selectedHostID
	if defHost == "" && len(ws.hosts) > 0 {
		defHost = ws.hosts[0].ID
	}
	ws.keyVaultModal = sshKeyVaultModalState{
		Open:         true,
		Tab:          0,
		NewType:      "ed25519",
		DeployHostID: defHost,
	}
}

func (a *Module) generateVaultKey() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.keyVaultModal
	if m.Busy {
		return
	}
	m.ErrMsg = ""
	m.StatusMsg = ""
	if !a.isDemo() {
		if ro := a.sshStorageReadOnlyErr(); ro != "" {
			m.ErrMsg = ro
			return
		}
	}
	name, keyType, pass := m.NewName, m.NewType, m.NewPass
	isDemo := a.isDemo()
	store := ws.store
	m.Busy = true

	// 密钥生成（特别是 RSA-3072 与口令 bcrypt 派生）与 DPAPI 落盘全程后台协程执行，零阻塞 UI 主线程
	go func() {
		rec, err := sshcore.GenerateSSHKeyPair(name, keyType, pass)
		if err != nil {
			a.updateUI(func() {
				m.Busy = false
				m.ErrMsg = i18n.FormatError(err)
			})
			return
		}
		if !isDemo {
			saved, serr := store.SaveKey(rec)
			if serr != nil {
				a.updateUI(func() {
					m.Busy = false
					m.ErrMsg = i18n.FormatError(serr)
				})
				return
			}
			rec = saved
		}
		a.updateUI(func() {
			m.Busy = false
			if isDemo {
				rec.ID = "demo-key-" + uuid.NewString()[:6]
				rec.CreatedAt = time.Now().UnixMilli()
				ws.keys = append([]sshcore.SSHKeyRecord{rec}, ws.keys...)
			} else {
				a.reloadSSHStoreLocked()
			}
			m.NewName = ""
			m.NewPass = ""
			m.Tab = 0
			m.StatusMsg = i18n.Tf("t_ssh_keyvault_generated_ok", i18n.Args{"name": rec.Name, "fp": rec.Fingerprint})
		})
	}()
}

func (a *Module) importVaultKey() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.keyVaultModal
	if m.Busy {
		return
	}
	m.ErrMsg = ""
	m.StatusMsg = ""
	if !a.isDemo() {
		if ro := a.sshStorageReadOnlyErr(); ro != "" {
			m.ErrMsg = ro
			return
		}
	}
	name, keyPath, pass := m.ImportName, m.ImportPath, m.ImportPass
	isDemo := a.isDemo()
	store := ws.store
	m.Busy = true

	// 私钥文件读取、口令解密与落盘全程后台协程执行，零阻塞 UI 主线程
	go func() {
		rec, err := sshcore.ImportSSHKeyFile(name, keyPath, pass)
		if err != nil {
			a.updateUI(func() {
				m.Busy = false
				m.ErrMsg = i18n.FormatError(err)
			})
			return
		}
		if !isDemo {
			saved, serr := store.SaveKey(rec)
			if serr != nil {
				a.updateUI(func() {
					m.Busy = false
					m.ErrMsg = i18n.FormatError(serr)
				})
				return
			}
			rec = saved
		}
		a.updateUI(func() {
			m.Busy = false
			if isDemo {
				rec.ID = "demo-key-" + uuid.NewString()[:6]
				rec.CreatedAt = time.Now().UnixMilli()
				ws.keys = append([]sshcore.SSHKeyRecord{rec}, ws.keys...)
			} else {
				a.reloadSSHStoreLocked()
			}
			m.ImportName = ""
			m.ImportPath = ""
			m.ImportPass = ""
			m.Tab = 0
			m.StatusMsg = i18n.Tf("t_ssh_keyvault_imported_ok", i18n.Args{"name": rec.Name})
		})
	}()
}

func (a *Module) deleteVaultKey(id string) {
	ws := a.sshWS
	if ws == nil || id == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	if a.isDemo() {
		next := make([]sshcore.SSHKeyRecord, 0, len(ws.keys))
		for _, k := range ws.keys {
			if k.ID != id {
				next = append(next, k)
			}
		}
		ws.keys = next
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		ws.keyVaultModal.ErrMsg = ro
		return
	}
	if err := ws.store.DeleteKey(id); err != nil {
		ws.keyVaultModal.ErrMsg = i18n.FormatError(err)
		return
	}
	a.reloadSSHStoreLocked()
}

func (a *Module) findVaultKey(id string) (sshcore.SSHKeyRecord, bool) {
	if a.sshWS == nil {
		return sshcore.SSHKeyRecord{}, false
	}
	for _, k := range a.sshWS.keys {
		if k.ID == id {
			return k, true
		}
	}
	return sshcore.SSHKeyRecord{}, false
}

func (a *Module) deployVaultKeyToHostAsync(keyID, hostID string) {
	ws := a.sshWS
	if ws == nil || keyID == "" || hostID == "" {
		return
	}
	if a.guardSSHVaultLocked() {
		return
	}
	a.touchSSHVaultActivity()
	keyRec, ok := a.findVaultKey(keyID)
	if !ok {
		return
	}
	host, ok := a.findSSHHost(hostID)
	if !ok {
		return
	}
	effective, _ := sshcore.ResolveEffectiveHost(host, ws.folders)
	m := &ws.keyVaultModal
	m.ErrMsg = ""
	m.StatusMsg = ""
	if a.isDemo() {
		m.StatusMsg = i18n.Tf("t_ssh_keyvault_deployed_ok", i18n.Args{"key": keyRec.Name, "host": host.Name})
		return
	}
	m.Deploying = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		lease, acquired := ws.pool.GetActiveLease(host.ID)
		needRelease := false
		if !acquired {
			var err error
			lease, err = ws.pool.Acquire(ctx, effective)
			if err != nil {
				a.updateUI(func() {
					ws.keyVaultModal.Deploying = false
					ws.keyVaultModal.ErrMsg = i18n.FormatError(err)
				})
				return
			}
			needRelease = true
		}
		already, derr := sshcore.DeployPublicKey(ctx, lease, keyRec.PublicKey)
		if needRelease {
			ws.pool.Release(lease.HostID, true)
		}
		a.updateUI(func() {
			ws.keyVaultModal.Deploying = false
			if derr != nil {
				ws.keyVaultModal.ErrMsg = i18n.FormatError(derr)
				return
			}
			if already {
				ws.keyVaultModal.StatusMsg = i18n.Tf("t_ssh_keyvault_already_present", i18n.Args{"key": keyRec.Name, "host": host.Name})
			} else {
				ws.keyVaultModal.StatusMsg = i18n.Tf("t_ssh_keyvault_deployed_ok", i18n.Args{"key": keyRec.Name, "host": host.Name})
			}
		})
	}()
}

// --- 6. 参数化快捷命令片段与跨主机命令历史 / Ctrl+Shift+P 面板 ---

func (a *Module) executeSnippet(sn sshcore.QuickSnippet, broadcast bool) {
	a.touchSSHVaultActivity()
	params := sshcore.ParseSnippetParams(sn.Command)
	if len(params) == 0 {
		a.sendCommandToTerminal(sn.Command, sn.AutoEnter, broadcast)
		return
	}
	vals := make(map[string]string, len(params))
	for _, pr := range params {
		vals[pr.Name] = pr.DefaultValue
	}
	a.sshWS.snippetParamModal = sshSnippetParamModalState{
		Open:      true,
		Snippet:   sn,
		Params:    params,
		Values:    vals,
		Broadcast: broadcast,
	}
}

func (a *Module) commitSnippetParamModal() {
	m := &a.sshWS.snippetParamModal
	if !m.Open {
		return
	}
	rendered := sshcore.RenderSnippetTemplate(m.Snippet.Command, m.Values)
	autoEnter := m.Snippet.AutoEnter
	broadcast := m.Broadcast
	m.Open = false
	a.sendCommandToTerminal(rendered, autoEnter, broadcast)
}

func (a *Module) recordSSHCommandHistory(tab *sshTerminalTab, cmd string) {
	ws := a.sshWS
	trimmed := strings.TrimSpace(cmd)
	if ws == nil || len(trimmed) < 2 || len(trimmed) > 600 || strings.ContainsAny(trimmed, "\r\n") || isSensitiveCommandText(cmd) {
		return
	}
	cmd = trimmed
	hostID, hostName := "", "local"
	if tab != nil {
		hostID = tab.HostID
		hostName = tab.Title
	}
	if a.isDemo() {
		for i := range ws.cmdHistory {
			if ws.cmdHistory[i].Command == cmd {
				ws.cmdHistory[i].UsedCount++
				ws.cmdHistory[i].LastUsedAt = time.Now().UnixMilli()
				return
			}
		}
		ws.cmdHistory = append([]sshcore.CommandHistoryEntry{{
			ID:         "demo-h-" + uuid.NewString()[:6],
			HostID:     hostID,
			HostName:   hostName,
			Command:    cmd,
			UsedCount:  1,
			LastUsedAt: time.Now().UnixMilli(),
		}}, ws.cmdHistory...)
		return
	}
	if a.sshStorageReadOnlyErr() == "" {
		store := ws.store
		go func() {
			_ = store.RecordCommandHistory(hostID, hostName, cmd)
			if list, err := store.ListCommandHistory(150); err == nil {
				a.updateUI(func() { ws.cmdHistory = list })
			}
		}()
	}
}

func (a *Module) openSSHCommandPalette() {
	if a.sshWS == nil {
		return
	}
	a.touchSSHVaultActivity()
	a.sshWS.paletteModal = sshPaletteModalState{
		Open:   true,
		Query:  "",
		Filter: "all",
	}
}

// --- 7. SFTP 专业增强操作（拖拽上传 / 重命名 / chmod / 新建文件 / 终端 cd 联动 / 过滤排序） ---

func (a *Module) uploadDroppedFilesToSSH(hostID, remoteDir string, localPaths []string) {
	ws := a.sshWS
	if ws == nil || hostID == "" || len(localPaths) == 0 {
		return
	}
	dir := strings.TrimSpace(remoteDir)
	displayDir := firstNonEmpty(dir, "~")
	if a.isDemo() {
		a.pushToast(i18n.T("t_ssh_toast_demo_mode"), i18n.Tn("t_ssh_toast_upload_enqueued_desc", len(localPaths), i18n.Args{"dir": displayDir}), "success")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	paths := append([]string(nil), localPaths...)
	xferQueue := ws.xferQueue
	// 全部本地 Stat 与上传队列入队均在后台协程执行，杜绝拖入大目录或慢速盘卡死 UI 主线程
	go func() {
		enqueued := 0
		var firstErr error
		for _, lp := range paths {
			if _, err := xferQueue.EnqueueUpload(lease, lp, dir); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				enqueued++
			}
		}
		a.updateUI(func() {
			if enqueued > 0 {
				a.pushToast(i18n.T("t_ssh_toast_upload_enqueued"), i18n.Tn("t_ssh_toast_upload_enqueued_desc", enqueued, i18n.Args{"dir": displayDir}), "info")
			} else if firstErr != nil {
				a.pushToast(i18n.T("t_ssh_sftp_op_failed"), i18n.FormatError(firstErr), "error")
			}
		})
	}()
}

func (a *Module) openSFTPRenameModal(entry sftpEntry) {
	a.sshWS.sftpOpModal = sshSFTPOpModalState{
		Open:        true,
		Kind:        "rename",
		HostID:      a.sshWS.sftpHostID,
		TargetPath:  entry.Path,
		CurrentName: entry.Name,
		InputText:   entry.Name,
	}
}

func (a *Module) openSFTPChmodModal(entry sftpEntry) {
	oct := "644"
	if entry.Mode != 0 {
		oct = sftpFormatPOSIXOctalMode(entry.Mode)
	}
	a.sshWS.sftpOpModal = sshSFTPOpModalState{
		Open:        true,
		Kind:        "chmod",
		HostID:      a.sshWS.sftpHostID,
		TargetPath:  entry.Path,
		CurrentName: entry.Name,
		ModeOctal:   oct,
	}
}

func (a *Module) openSFTPNewFileModal() {
	a.sshWS.sftpOpModal = sshSFTPOpModalState{
		Open:       true,
		Kind:       "newfile",
		HostID:     a.sshWS.sftpHostID,
		TargetPath: firstNonEmpty(a.sshWS.sftpPath, "/"),
	}
}

func (a *Module) commitSFTPOpModal() {
	ws := a.sshWS
	m := &ws.sftpOpModal
	m.ErrMsg = ""
	if !m.Open || m.HostID == "" {
		return
	}
	switch m.Kind {
	case "rename":
		newName := strings.TrimSpace(m.InputText)
		if newName == "" || strings.ContainsAny(newName, "/\\") {
			m.ErrMsg = i18n.T("t_ssh_sftp_op_err_invalid_name")
			return
		}
		newPath := path.Join(path.Dir(m.TargetPath), newName)
		if newPath == m.TargetPath {
			m.Open = false
			return
		}
		if a.isDemo() {
			for _, e := range ws.sftpEntries {
				if e.Path == newPath {
					m.ErrMsg = fmt.Sprintf("destination path already exists: %s", newName)
					return
				}
			}
			for i := range ws.sftpEntries {
				if ws.sftpEntries[i].Path == m.TargetPath {
					ws.sftpEntries[i].Name = newName
					ws.sftpEntries[i].Path = newPath
				}
			}
			m.Open = false
			return
		}
		lease, ok := ws.pool.GetActiveLease(m.HostID)
		if !ok {
			m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			return
		}
		oldPath, hostID, curDir := m.TargetPath, m.HostID, ws.sftpPath
		m.Open = false
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := ws.sftpMgr.Rename(ctx, lease, oldPath, newPath)
			a.updateUI(func() {
				if err != nil {
					a.pushToast(i18n.T("t_ssh_sftp_op_failed"), err.Error(), "error")
					return
				}
				a.loadSFTPDirAsync(hostID, curDir)
			})
		}()

	case "chmod":
		mode, err := sftpParsePOSIXOctalMode(m.ModeOctal)
		if err != nil {
			m.ErrMsg = i18n.T("t_ssh_sftp_op_err_invalid_mode")
			return
		}
		if a.isDemo() {
			for i := range ws.sftpEntries {
				if ws.sftpEntries[i].Path == m.TargetPath {
					ws.sftpEntries[i].Mode = mode
				}
			}
			m.Open = false
			a.pushToast("chmod "+m.ModeOctal, m.CurrentName, "success")
			return
		}
		lease, ok := ws.pool.GetActiveLease(m.HostID)
		if !ok {
			m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			return
		}
		target, hostID, curDir, oct := m.TargetPath, m.HostID, ws.sftpPath, m.ModeOctal
		m.Open = false
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := ws.sftpMgr.Chmod(ctx, lease, target, mode)
			a.updateUI(func() {
				if err != nil {
					a.pushToast(i18n.T("t_ssh_sftp_op_failed"), err.Error(), "error")
					return
				}
				a.pushToast("chmod "+oct, path.Base(target), "success")
				a.loadSFTPDirAsync(hostID, curDir)
			})
		}()

	case "newfile":
		name := strings.TrimSpace(m.InputText)
		if name == "" || strings.ContainsAny(name, "/\\") {
			m.ErrMsg = i18n.T("t_ssh_sftp_op_err_invalid_name")
			return
		}
		target := path.Join(m.TargetPath, name)
		if a.isDemo() {
			ws.sftpEntries = append(ws.sftpEntries, sftpEntry{Name: name, Path: target, Size: 0, Mode: 0o644, ModTime: time.Now()})
			ws.demoSFTPFiles[target] = ""
			m.Open = false
			return
		}
		lease, ok := ws.pool.GetActiveLease(m.HostID)
		if !ok {
			m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
			return
		}
		hostID, curDir := m.HostID, ws.sftpPath
		m.Open = false
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := ws.sftpMgr.CreateEmptyFile(ctx, lease, target)
			a.updateUI(func() {
				if err != nil {
					a.pushToast(i18n.T("t_ssh_sftp_op_failed"), err.Error(), "error")
					return
				}
				a.loadSFTPDirAsync(hostID, curDir)
			})
		}()
	}
}

// findTerminalTabForHost 查找归属于指定 hostID 的活跃终端（优先当前聚焦窗格，绝不错发给其他主机）
func (a *Module) findTerminalTabForHost(hostID string) *sshTerminalTab {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return nil
	}
	if focused := a.focusedTerminalTab(); focused != nil && focused.Kind == "ssh" && focused.HostID == hostID && focused.session != nil && !focused.session.IsExited() {
		return focused
	}
	for _, t := range ws.tabs {
		if t.Kind == "ssh" && t.HostID == hostID && t.session != nil && !t.session.IsExited() {
			return t
		}
	}
	return nil
}

// sendCommandToHostTerminal 将运维联动命令精准发送到指定 hostID 的终端（防止下钻面板/SFTP 目标与焦点主机错配）
func (a *Module) sendCommandToHostTerminal(hostID, cmd string, autoEnter bool) bool {
	tab := a.findTerminalTabForHost(hostID)
	if tab == nil {
		hostName := hostID
		if h, ok := a.findSSHHost(hostID); ok {
			hostName = h.Name
		}
		a.pushToast(i18n.T("t_ssh_toast_not_connected"), hostName, "warning")
		return false
	}
	if !a.sendSSHCommand(tab, cmd, autoEnter, false) {
		return false
	}
	a.focusSSHTab(tab.ID)
	a.focusTerminalWidget(tab)
	return true
}

func (a *Module) syncTerminalCDToSFTP(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" || a.sshWS == nil {
		return
	}
	safe := strings.ReplaceAll(dir, "'", `'\''`)
	hostID := a.sshWS.sftpHostID
	if hostID != "" {
		a.sendCommandToHostTerminal(hostID, fmt.Sprintf("cd '%s'", safe), true)
		return
	}
	a.sendCommandToTerminal(fmt.Sprintf("cd '%s'", safe), true, false)
}

func (a *Module) filteredSortedSFTPEntries() []sftpEntry {
	ws := a.sshWS
	if ws == nil || len(ws.sftpEntries) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(ws.sftpFilter))
	out := make([]sftpEntry, 0, len(ws.sftpEntries))
	for _, e := range ws.sftpEntries {
		if !ws.sftpShowHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		switch ws.sftpSortBy {
		case "size":
			if out[i].Size != out[j].Size {
				return out[i].Size > out[j].Size
			}
		case "mtime":
			if !out[i].ModTime.Equal(out[j].ModTime) {
				return out[i].ModTime.After(out[j].ModTime)
			}
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// --- 8. 底部动态监控栏深度下钻浮层（进程 / 端口转隧道 / Docker / 多盘多卡） ---

func (a *Module) openSSHInspectDrawer(hostID string, subTab int) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	a.touchSSHVaultActivity()
	d := &ws.inspectDrawer
	if d.Open && d.HostID == hostID && d.SubTab == subTab {
		d.Open = false
		return
	}
	switchedHost := d.HostID != hostID
	d.Open = true
	d.HostID = hostID
	d.SubTab = subTab
	d.ErrMsg = ""
	if switchedHost {
		// 切换主机立即清空旧主机快照并递增请求序号，防止旧主机 PID/端口误操作新主机
		d.Snap = nil
		d.ProcFilter = ""
		d.Loading = false
		d.RequestSeq++
	}
	if a.isDemo() {
		if d.Snap == nil || d.Snap.HostID != hostID {
			a.seedDemoInspectSnapForHost(hostID)
		}
		return
	}
	a.refreshSSHInspectAsync(hostID)
}

func (a *Module) refreshSSHInspectAsync(hostID string) {
	ws := a.sshWS
	if ws == nil || hostID == "" || a.isDemo() {
		return
	}
	d := &ws.inspectDrawer
	if !d.Open || d.HostID != hostID {
		return
	}
	if d.Snap != nil && d.Snap.HostID != hostID {
		d.Snap = nil
	}
	d.RequestSeq++
	reqSeq := d.RequestSeq
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		d.Loading = false
		d.Snap = nil
		d.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	d.Loading = true
	d.ErrMsg = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		snap, err := sshcore.CollectRemoteInspect(ctx, lease)
		a.updateUI(func() {
			// 严格校验请求归属与序号，丢弃已过期或旧主机的异步采集结果
			if !d.Open || d.HostID != hostID || d.RequestSeq != reqSeq {
				return
			}
			d.Loading = false
			if err != nil {
				d.ErrMsg = i18n.FormatError(err)
				return
			}
			sCopy := snap
			sCopy.HostID = hostID
			d.Snap = &sCopy
		})
	}()
}

func (a *Module) killRemoteProcessAsync(hostID string, pid int, force bool) {
	ws := a.sshWS
	if ws == nil || hostID == "" || pid <= 1 {
		return
	}
	if a.isDemo() {
		if ws.inspectDrawer.Snap != nil && ws.inspectDrawer.Snap.HostID == hostID {
			kept := make([]sshcore.RemoteProcess, 0, len(ws.inspectDrawer.Snap.Processes))
			for _, pr := range ws.inspectDrawer.Snap.Processes {
				if pr.PID != pid {
					kept = append(kept, pr)
				}
			}
			ws.inspectDrawer.Snap.Processes = kept
		}
		a.pushToast(i18n.T("t_ssh_inspect_kill_done"), fmt.Sprintf("PID %d", pid), "info")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := sshcore.KillRemoteProcess(ctx, lease, pid, force)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_inspect_action_failed"), err.Error(), "error")
				return
			}
			a.pushToast(i18n.T("t_ssh_inspect_kill_done"), fmt.Sprintf("PID %d", pid), "success")
			a.refreshSSHInspectAsync(hostID)
		})
	}()
}

// quickForwardRemotePort 从监听端口列表一键创建并立即启动本地 -L 端口转发隧道
func (a *Module) quickForwardRemotePort(hostID string, lp sshcore.RemoteListeningPort) {
	ws := a.sshWS
	if ws == nil || hostID == "" || lp.Port <= 0 {
		return
	}
	// 若该主机已有相同目标端口的隧道规则，直接切换启动
	for _, r := range ws.tunnelRules {
		if r.HostID == hostID && r.Mode == sshcore.TunnelLocal && r.TargetPort == lp.Port {
			if !a.isTunnelRunning(r.ID) {
				a.toggleTunnelAsync(r)
			} else {
				a.pushToast(i18n.T("t_ssh_toast_tunnel_running"), fmt.Sprintf("127.0.0.1:%d -> %d", r.ListenPort, r.TargetPort), "info")
			}
			return
		}
	}
	name := fmt.Sprintf("Forward :%d", lp.Port)
	if lp.ProcessName != "" {
		name = fmt.Sprintf("%s :%d", lp.ProcessName, lp.Port)
	}
	targetHost := lp.BindAddr
	if targetHost == "" || targetHost == "0.0.0.0" || targetHost == "::" {
		targetHost = "127.0.0.1"
	}
	rule := sshcore.TunnelRule{
		HostID:     hostID,
		Name:       name,
		Mode:       sshcore.TunnelLocal,
		BindHost:   "127.0.0.1",
		ListenPort: lp.Port,
		TargetHost: targetHost,
		TargetPort: lp.Port,
	}
	if a.isDemo() {
		rule.ID = "demo-tun-" + uuid.NewString()[:6]
		ws.tunnelRules = append(ws.tunnelRules, rule)
		ws.demoTunnelsOn[rule.ID] = true
		a.pushToast(i18n.T("t_ssh_toast_tunnel_started_demo"), fmt.Sprintf("127.0.0.1:%d -> %s:%d", rule.ListenPort, rule.TargetHost, rule.TargetPort), "success")
		return
	}
	if ro := a.sshStorageReadOnlyErr(); ro != "" {
		a.pushToast(i18n.T("t_ssh_toast_tunnel_start_failed"), ro, "error")
		return
	}
	saved, err := ws.store.SaveTunnel(rule)
	if err != nil {
		a.pushToast(i18n.T("t_ssh_toast_tunnel_start_failed"), i18n.FormatError(err), "error")
		return
	}
	a.reloadSSHStoreLocked()
	a.toggleTunnelAsync(saved)
}

func (a *Module) runRemoteDockerActionAsync(hostID, containerID, action string) {
	ws := a.sshWS
	if ws == nil || hostID == "" || containerID == "" {
		return
	}
	if a.isDemo() {
		if ws.inspectDrawer.Snap != nil && ws.inspectDrawer.Snap.HostID == hostID {
			for i := range ws.inspectDrawer.Snap.Containers {
				if ws.inspectDrawer.Snap.Containers[i].ID == containerID {
					if action == "stop" {
						ws.inspectDrawer.Snap.Containers[i].State = "exited"
						ws.inspectDrawer.Snap.Containers[i].Status = "Exited (0) just now"
					} else {
						ws.inspectDrawer.Snap.Containers[i].State = "running"
						ws.inspectDrawer.Snap.Containers[i].Status = "Up 1 second"
					}
				}
			}
		}
		a.pushToast("Docker "+action, containerID, "success")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := sshcore.DockerContainerAction(ctx, lease, containerID, action)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_inspect_action_failed"), err.Error(), "error")
				return
			}
			a.pushToast("Docker "+action, containerID, "success")
			a.refreshSSHInspectAsync(hostID)
		})
	}()
}

// --- Demo 高仿真专业运维数据装配 ---

func (a *Module) seedDemoSSHProData() {
	ws := a.sshWS
	now := time.Now()
	ws.keys = []sshcore.SSHKeyRecord{
		{
			ID:          "demo-key-ed25519",
			Name:        "prod-ed25519-main",
			KeyType:     "ed25519",
			Fingerprint: "SHA256:9fA4kLxQ2mP7wR8vT1yC5nB3jH6dG0sE4uI2oK8pM1c",
			PublicKey:   "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleDemoKeyMaterialForAgentDeck prod-ed25519-main@agentdeck",
			CreatedAt:   now.Add(-14 * 24 * time.Hour).UnixMilli(),
		},
		{
			ID:          "demo-key-rsa",
			Name:        "legacy-rsa-3072",
			KeyType:     "rsa",
			Fingerprint: "SHA256:3bN8qWzX5rL2vK9mP4tY7cH1fJ6dS0aE8uG2iO4nR7w",
			PublicKey:   "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCExampleDemoRSAKey legacy-rsa-3072@agentdeck",
			CreatedAt:   now.Add(-45 * 24 * time.Hour).UnixMilli(),
		},
	}
	ws.cmdHistory = []sshcore.CommandHistoryEntry{
		{ID: "dh-1", HostID: "ssh-gpu-01", HostName: "prod-gpu-01", Command: "nvidia-smi --query-gpu=utilization.gpu,memory.used --format=csv", UsedCount: 14, LastUsedAt: now.Add(-4 * time.Minute).UnixMilli()},
		{ID: "dh-2", HostID: "ssh-gpu-01", HostName: "prod-gpu-01", Command: "docker logs -f --tail=200 vllm-h100", UsedCount: 9, LastUsedAt: now.Add(-12 * time.Minute).UnixMilli()},
		{ID: "dh-3", HostID: "ssh-api-01", HostName: "gateway-hk-01", Command: "ss -tulpn | grep -E '8000|443|18787'", UsedCount: 7, LastUsedAt: now.Add(-35 * time.Minute).UnixMilli()},
		{ID: "dh-4", HostID: "ssh-gpu-01", HostName: "prod-gpu-01", Command: "journalctl -u docker -n 100 --no-pager", UsedCount: 5, LastUsedAt: now.Add(-2 * time.Hour).UnixMilli()},
		{ID: "dh-5", HostID: "ssh-gpu-02", HostName: "prod-gpu-02", Command: "tmux new-session -As train", UsedCount: 4, LastUsedAt: now.Add(-3 * time.Hour).UnixMilli()},
	}
	a.seedDemoInspectSnapForHost("ssh-gpu-01")
}

func (a *Module) seedDemoInspectSnapForHost(hostID string) {
	ws := a.sshWS
	if ws == nil || hostID == "" {
		return
	}
	now := time.Now()
	ws.inspectDrawer.HostID = hostID
	ws.inspectDrawer.Snap = &sshcore.RemoteInspectSnapshot{
		HostID:    hostID,
		SampledAt: now,
		HasDocker: true,
		Processes: []sshcore.RemoteProcess{
			{PID: 4120, User: "deploy", CPUPct: 21.4, MemPct: 14.2, RSSMB: 9310, Command: "python3 -m vllm.entrypoints.openai.api_server --model Qwen3-32B --port 8000"},
			{PID: 1842, User: "root", CPUPct: 4.1, MemPct: 3.8, RSSMB: 2490, Command: "/usr/bin/dockerd -H fd:// --containerd=/run/containerd/containerd.sock"},
			{PID: 2911, User: "postgres", CPUPct: 2.3, MemPct: 5.1, RSSMB: 3340, Command: "postgres: 16/main: writer process"},
			{PID: 5032, User: "deploy", CPUPct: 1.1, MemPct: 1.4, RSSMB: 918, Command: "redis-server 127.0.0.1:6379"},
			{PID: 912, User: "root", CPUPct: 0.4, MemPct: 0.3, RSSMB: 196, Command: "sshd: deploy [priv]"},
		},
		Ports: []sshcore.RemoteListeningPort{
			{Proto: "tcp", BindAddr: "127.0.0.1", Port: 8000, ProcessName: "vllm", PID: 4120},
			{Proto: "tcp", BindAddr: "127.0.0.1", Port: 5432, ProcessName: "postgres", PID: 2911},
			{Proto: "tcp", BindAddr: "127.0.0.1", Port: 6379, ProcessName: "redis-server", PID: 5032},
			{Proto: "tcp", BindAddr: "0.0.0.0", Port: 9090, ProcessName: "prometheus", PID: 3110},
			{Proto: "tcp", BindAddr: "0.0.0.0", Port: 22, ProcessName: "sshd", PID: 912},
		},
		Containers: []sshcore.RemoteDockerContainer{
			{ID: "c81f2a90b1d4", Name: "vllm-h100", Image: "vllm/vllm-openai:v0.7.3", State: "running", Status: "Up 18 days", Ports: "127.0.0.1:8000->8000/tcp"},
			{ID: "a903e4b21c10", Name: "redis-cache", Image: "redis:7.4-alpine", State: "running", Status: "Up 18 days", Ports: "127.0.0.1:6379->6379/tcp"},
			{ID: "f774c109ab2e", Name: "eval-runner", Image: "ghcr.io/agent/eval:latest", State: "exited", Status: "Exited (0) 2 hours ago", Ports: ""},
		},
		Disks: []sshcore.RemoteDiskMount{
			{Filesystem: "/dev/nvme0n1p2", Mount: "/", TotalGB: 980, UsedGB: 412, UsedPct: 42},
			{Filesystem: "/dev/nvme1n1", Mount: "/data/models", TotalGB: 3840, UsedGB: 2918, UsedPct: 76},
			{Filesystem: "/dev/nvme2n1", Mount: "/var/lib/docker", TotalGB: 1920, UsedGB: 710, UsedPct: 37},
		},
		GPUs: []sshcore.RemoteGPUDevice{
			{Index: 0, Name: "NVIDIA H100 80GB HBM3", UtilPct: 34, MemUsedMB: 28410, MemTotalMB: 81559, TempC: 54},
			{Index: 1, Name: "NVIDIA H100 80GB HBM3", UtilPct: 68, MemUsedMB: 51200, MemTotalMB: 81559, TempC: 63},
		},
		HasSystemd: true,
		Services: []sshcore.RemoteSystemdUnit{
			{Unit: "nginx.service", Load: "loaded", Active: "active", Sub: "running", Description: "A high performance web server and reverse proxy"},
			{Unit: "docker.service", Load: "loaded", Active: "active", Sub: "running", Description: "Docker Application Container Engine"},
			{Unit: "vllm-inference.service", Load: "loaded", Active: "active", Sub: "running", Description: "vLLM OpenAI-Compatible GPU Inference Server"},
			{Unit: "node-exporter.service", Load: "loaded", Active: "inactive", Sub: "dead", Description: "Prometheus Node Exporter"},
		},
		CronJobs: []sshcore.RemoteCronJob{
			{Schedule: "0 3 * * *", Source: "user", Command: "/home/deploy/scripts/backup_pg.sh --compress"},
			{Schedule: "*/15 * * * *", Source: "/etc/cron.d/gpu-watch", Command: "/usr/local/bin/gpu_health_check.sh"},
		},
	}
}
