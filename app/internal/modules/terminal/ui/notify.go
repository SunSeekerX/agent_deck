package ui

import (
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	"agent_deck/internal/kit/i18n"
)

const (
	// 单会话轻提醒冷却窗口，防止程序连续发出多次 BEL 响铃刷屏
	terminalGentleAlertCooldown = 5 * time.Second
	// 当前直接聚焦终端刚发生键盘输入后的按键边界 BEL 过滤窗口（过滤退格/Tab 补全误响）
	terminalTypingBellIgnoreWindow = 1200 * time.Millisecond
	// 真机 PTY 创建初期的启动宽限期（加载 Shell 提示符/CLI 欢迎横幅不算任务完成）
	terminalStartupGraceWindow = 8 * time.Second
)

// detectTerminalTitleActivity 委托 L2 termkit 精确识别终端 OSC 标题的工作态与提醒类别：
//   - state: "working" | "attention" | ""
//   - kind:  "working" | "action_required" (明确需要审批/确认/输入) | "ready" (完成/就绪) | ""
func detectTerminalTitleActivity(title string) (state string, kind string) {
	st, k, _ := termkit.DetectTitleActivityKind(title)
	return st, k
}

// fnv64aNormalizedTail 规范化终端尾部输出（去除每行尾空白与末尾纯空行），避免窗口缩放/重排/空行抖动误触发状态雷达
func fnv64aNormalizedTail(s string, maxTail int) (uint64, int) {
	return termkit.FingerprintOutputTail(s, maxTail)
}

// hasExplicitTerminalAlert 判断会话是否存在明确且未读的终端提醒信号（响铃 / OSC 通知 / 明确完成或待确认 / 退出），
// 排除基于输出停顿推测的 idle 提醒。
func hasExplicitTerminalAlert(s *terminalSession) bool {
	return hasVisibleTerminalAlert(s, false)
}

// hasVisibleTerminalAlert 根据静默兼容模式配置判断会话是否应向用户展示未读提醒（含侧栏标记、待处理计数与 Alt+N 跳转）。
func hasVisibleTerminalAlert(s *terminalSession, idleFallback bool) bool {
	if s == nil || !s.NeedsAttention {
		return false
	}
	if s.AttentionKind == "idle" {
		return idleFallback
	}
	return true
}

func (m *Module) hasVisibleTerminalAlert(s *terminalSession) bool {
	return hasVisibleTerminalAlert(s, m.cfg().Terminal.IdleAttentionFallback)
}

// isMainWindowInteractable 判断主窗口当前是否可见、未最小化且处于前台聚焦状态（无头/测试态回退 true）
func (m *Module) isMainWindowInteractable() bool {
	if m.windowHidden.Load() {
		return false
	}
	if !m.disableDesktop() && m.host != nil {
		if win := m.host.Window(); win != nil {
			if win.IsMinimized() || !win.IsVisible() {
				return false
			}
			return win.IsFocused()
		}
	}
	return true
}

// isSessionVisibleInActiveView 仅把当前控制台中实际持有键盘焦点的终端视为正在查看。
func (m *Module) isSessionVisibleInActiveView(sessID string) bool {
	if m.focusContext == nil || m.isWorkspaceMode() || m.activeModule() != host.ModuleTerminal {
		return false
	}
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return false
	}
	for _, pane := range sess.Panes {
		if pane != nil && pane.ViewHandle.Focused() {
			return true
		}
	}
	return false
}

// emitTerminalGentleReminder 在终端程序发出响铃、完成通知或关键状态切换时分发温和轻提醒：
//   - 带单会话冷却防抖，绝不连环轰炸；
//   - 前台未直接聚焦时：温和轻提示音 + 宿主统一路由的 1 条去重轻 Toast（带「查看」一键跳转）；
//   - 前台正聚焦该终端（且用户手已离开键盘）时：仅播放极轻柔完成提示音（不贴未读标记、不刷 Toast）；
//   - 窗口在后台/最小化/托盘时：温和轻提示音 + 宿主统一路由的 1 条静音系统原生通知 + 柔和任务栏提示。
func (m *Module) emitTerminalGentleReminder(sess *terminalSession, kind, rawTitle, rawBody string, focusedNow bool) {
	if sess == nil || sess.IsService {
		return
	}
	cfg := m.cfg()
	if !cfg.Terminal.BellNotifyEnabled() {
		return
	}

	now := time.Now()
	if !sess.LastAlertSoundAt.IsZero() && now.Sub(sess.LastAlertSoundAt) < terminalGentleAlertCooldown {
		return
	}
	sess.LastAlertSoundAt = now

	winActive := m.isMainWindowInteractable()
	soundOn := cfg.Terminal.NotifySoundEnabled()

	// 1. 温和轻提示音（非无头、非 Demo 模式；支持自定义 WAV 数组随机播放并回退内置风铃）
	if soundOn && !m.isDemo() && !m.disableDesktop() {
		termkit.PlayBellSound(cfg.Terminal.BellSounds)
	}

	// 若用户此刻正盯着这个终端看且窗口在前台，声音已轻柔提醒完毕，不再额外弹 Toast 或桌面通知
	if focusedNow && winActive {
		return
	}

	sessID := sess.ID
	sessName := sess.displayTitle()
	toastTitle := i18n.Tf("t_term_alert_toast_title", i18n.Args{"name": sessName})
	toastDesc := strings.TrimSpace(rawBody)
	if t := strings.TrimSpace(rawTitle); t != "" {
		if toastDesc != "" && !strings.EqualFold(t, toastDesc) {
			toastDesc = t + " · " + toastDesc
		} else {
			toastDesc = t
		}
	}
	if toastDesc == "" {
		switch kind {
		case "bell":
			toastDesc = i18n.T("t_term_alert_desc_bell")
		case "notify":
			toastDesc = i18n.T("t_term_alert_desc_notify")
		case "action_required":
			toastDesc = firstNonEmpty(sess.AttentionReason, i18n.T("t_termcmd_radar_waiting_reason"))
		case "ready":
			toastDesc = i18n.T("t_term_alert_desc_ready")
		case "exit_error":
			toastDesc = firstNonEmpty(sess.AttentionReason, i18n.T("t_term_alert_desc_exit"))
		default:
			toastDesc = firstNonEmpty(sess.AttentionReason, i18n.T("t_term_alert_desc_done"))
		}
	}

	// 2. 交由宿主统一通知管线单次分发：写入通知中心，并按前后台状态精确路由为 1 条去重 Toast 或 1 条静音系统桌面通知。
	// 系统通知始终设置 Silent: true——开启提示音时已由自定义温和风铃发声（避免双重响铃），关闭提示音时必须保持彻底静音。
	notifLevel := "info"
	if kind == "exit_error" {
		notifLevel = "warning"
	}
	m.notify(host.NotificationSpec{
		ID:          "term-alert-" + string(m.ID()) + "-" + sessID,
		Category:    "terminal",
		Title:       toastTitle,
		Body:        toastDesc,
		Level:       notifLevel,
		ToastKind:   "bell",
		ActionLabel: i18n.T("t_term_alert_action_view"),
		Timeout:     4200 * time.Millisecond,
		Silent:      true,
		FlashFrame:  true,
		OnClick: func() {
			m.FocusTerminalSessionSmart(sessID)
		},
	})
}

// PlayTerminalChimePreview 供设置界面试听温和完成轻提示音
func (m *Module) PlayTerminalChimePreview() {
	if !m.disableDesktop() {
		termkit.PlayBellSound(m.cfg().Terminal.BellSounds)
	}
	m.toastSpec(host.ToastSpec{
		ID:          "term-alert-preview",
		Title:       i18n.T("t_term_alert_preview_title"),
		Description: i18n.T("t_term_alert_preview_desc"),
		Kind:        "bell",
		Timeout:     2600 * time.Millisecond,
	})
}

// FocusTerminalSessionSmart 无论当前处于「代码工作台」还是「配置控制台」，均一键精准切到目标终端并清除提醒
func (m *Module) FocusTerminalSessionSmart(sessID string) bool {
	sess := m.findTerminalSession(sessID)
	if sess == nil {
		return false
	}
	if m.host != nil {
		m.host.SetSidebarMode("console")
		m.host.Navigate(host.ModuleTerminal, nil)
	}
	m.SelectTerminalSession(sess.ID)
	return true
}

// osc99Sniffer 复用 L2 termkit 的轻量 Kitty OSC 99 通知流解析器。
type osc99Sniffer = termkit.OSC99Sniffer

func attachTerminalNotifySniffer(opts *terminal.Options, onNotify func(title, body string)) {
	if opts == nil || opts.Conn == nil || onNotify == nil {
		return
	}
	opts.Conn = termkit.WrapNotifySniffConn(opts.Conn, onNotify)
}
