package sshcore

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
)

const (
	defaultMacroPollInterval = 80 * time.Millisecond
	defaultMacroWaitTimeout  = 10 * time.Second
	defaultMacroTimeoutMs    = 10000
)

// MacroRecorder 以线程安全方式录制终端按键、文本与自动化等待步骤
type MacroRecorder struct {
	mu        sync.Mutex
	recording bool
	hostID    string
	steps     []MacroStep
}

// NewMacroRecorder 创建一个新的终端宏录制器
func NewMacroRecorder() *MacroRecorder {
	return &MacroRecorder{}
}

// Start 开启一次新的录制并清空先前缓冲步骤
func (r *MacroRecorder) Start(hostID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recording = true
	r.hostID = strings.TrimSpace(hostID)
	r.steps = r.steps[:0]
}

// Stop 结束当前录制并返回录制的步骤副本
func (r *MacroRecorder) Stop() []MacroStep {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording {
		return nil
	}
	r.recording = false
	if len(r.steps) == 0 {
		return nil
	}
	out := make([]MacroStep, len(r.steps))
	copy(out, r.steps)
	r.steps = nil
	return out
}

// IsRecording 返回当前是否正处于录制状态
func (r *MacroRecorder) IsRecording() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}

// StepCount 返回当前已录制的步骤数
func (r *MacroRecorder) StepCount() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.steps)
}

// HostID 返回当前录制关联的主机 ID
func (r *MacroRecorder) HostID() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hostID
}

// RecordText 记录文本输入，自动合并连续字符并在遇到回车换行时切分且标注 AutoEnter
func (r *MacroRecorder) RecordText(text string) {
	if r == nil || text == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording {
		return
	}

	var seg strings.Builder
	flushSegment := func(withEnter bool) {
		chunk := seg.String()
		seg.Reset()

		if chunk != "" {
			if n := len(r.steps); n > 0 && r.steps[n-1].Type == MacroStepSendText && !r.steps[n-1].AutoEnter {
				r.steps[n-1].Value += chunk
				if withEnter {
					r.steps[n-1].AutoEnter = true
				}
				return
			}
			r.steps = append(r.steps, MacroStep{
				Type:      MacroStepSendText,
				Value:     chunk,
				AutoEnter: withEnter,
			})
			return
		}

		if withEnter {
			if n := len(r.steps); n > 0 && r.steps[n-1].Type == MacroStepSendText && !r.steps[n-1].AutoEnter {
				r.steps[n-1].AutoEnter = true
				return
			}
			r.steps = append(r.steps, MacroStep{
				Type:  MacroStepSendKey,
				Value: "enter",
			})
		}
	}

	for i := 0; i < len(text); i++ {
		ch := text[i]
		if ch == '\r' || ch == '\n' {
			if ch == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			flushSegment(true)
			continue
		}
		seg.WriteByte(ch)
	}
	if seg.Len() > 0 {
		flushSegment(false)
	}
}

// RecordKey 记录一个命名终端控制按键步骤
func (r *MacroRecorder) RecordKey(keyName string) {
	if r == nil {
		return
	}
	norm := normalizeMacroKeyName(keyName)
	if norm == "" || len(MacroKeyBytes(norm)) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording {
		return
	}
	r.steps = append(r.steps, MacroStep{
		Type:  MacroStepSendKey,
		Value: norm,
	})
}

// AddWaitPattern 插入一条等待终端输出匹配正则表达式的步骤
func (r *MacroRecorder) AddWaitPattern(pattern string, timeoutMs int) {
	if r == nil {
		return
	}
	p := strings.TrimSpace(pattern)
	if p == "" {
		return
	}
	if timeoutMs <= 0 {
		timeoutMs = defaultMacroTimeoutMs
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording {
		return
	}
	r.steps = append(r.steps, MacroStep{
		Type:      MacroStepWaitPattern,
		Value:     p,
		TimeoutMs: timeoutMs,
	})
}

// AddDelay 插入一条固定延时步骤（毫秒）
func (r *MacroRecorder) AddDelay(delayMs int) {
	if r == nil || delayMs <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording {
		return
	}
	r.steps = append(r.steps, MacroStep{
		Type:    MacroStepDelay,
		DelayMs: delayMs,
	})
}

func normalizeMacroKeyName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "+")
	switch s {
	case "return", "cr":
		return "enter"
	case "escape":
		return "esc"
	case "bs":
		return "backspace"
	case "del":
		return "delete"
	case "pageup", "page_up", "pgup":
		return "pgup"
	case "pagedown", "page_down", "pgdn":
		return "pgdn"
	case "backtab", "shift+tab":
		return "shift+tab"
	default:
		return s
	}
}

// MacroKeyBytes 将命名按键转换为发送至远端 PTY 的原始字节序列
func MacroKeyBytes(name string) []byte {
	norm := normalizeMacroKeyName(name)
	switch norm {
	case "enter":
		return []byte{'\r'}
	case "lf", "newline":
		return []byte{'\n'}
	case "tab":
		return []byte{'\t'}
	case "shift+tab":
		return []byte("\x1b[Z")
	case "space":
		return []byte{' '}
	case "backspace":
		return []byte{0x7f}
	case "delete":
		return []byte("\x1b[3~")
	case "esc":
		return []byte{0x1b}
	case "up":
		return []byte("\x1b[A")
	case "down":
		return []byte("\x1b[B")
	case "right":
		return []byte("\x1b[C")
	case "left":
		return []byte("\x1b[D")
	case "home":
		return []byte("\x1b[H")
	case "end":
		return []byte("\x1b[F")
	case "pgup":
		return []byte("\x1b[5~")
	case "pgdn":
		return []byte("\x1b[6~")
	}

	if strings.HasPrefix(norm, "ctrl+") && len(norm) == 6 {
		ch := norm[5]
		if ch >= 'a' && ch <= 'z' {
			return []byte{ch - 'a' + 1}
		}
		switch ch {
		case '[':
			return []byte{0x1b}
		case '\\':
			return []byte{0x1c}
		case ']':
			return []byte{0x1d}
		case '^':
			return []byte{0x1e}
		case '_':
			return []byte{0x1f}
		}
	}
	return nil
}

// MacroRunner 执行自动化宏步骤（支持 Expect 正则等待、延时与上下文取消）
type MacroRunner struct {
	PollInterval   time.Duration
	DefaultTimeout time.Duration
}

// NewMacroRunner 创建带有默认轮询周期（80ms）与超时（10s）的宏执行器
func NewMacroRunner() *MacroRunner {
	return &MacroRunner{
		PollInterval:   defaultMacroPollInterval,
		DefaultTimeout: defaultMacroWaitTimeout,
	}
}

// RunMacro 使用默认配置依次执行终端自动化宏步骤
func RunMacro(
	ctx context.Context,
	steps []MacroStep,
	sendFn func([]byte) error,
	screenTailFn func() string,
	onStep func(idx int, total int, step MacroStep),
) error {
	return NewMacroRunner().Run(ctx, steps, sendFn, screenTailFn, onStep)
}

// Run 按顺序执行宏步骤并响应上下文取消
func (r *MacroRunner) Run(
	ctx context.Context,
	steps []MacroStep,
	sendFn func([]byte) error,
	screenTailFn func() string,
	onStep func(idx int, total int, step MacroStep),
) error {
	if len(steps) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	pollInterval := defaultMacroPollInterval
	defaultTimeout := defaultMacroWaitTimeout
	if r != nil {
		if r.PollInterval > 0 {
			pollInterval = r.PollInterval
		}
		if r.DefaultTimeout > 0 {
			defaultTimeout = r.DefaultTimeout
		}
	}

	total := len(steps)
	var beforeSendTail string
	hasBaseline := false

	for idx, step := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if onStep != nil {
			onStep(idx, total, step)
		}

		switch step.Type {
		case MacroStepSendText:
			if sendFn == nil {
				return i18n.NewError("t_err_ssh_macro_no_sender", "Macro sender callback is not configured", nil, nil)
			}
			if screenTailFn != nil {
				beforeSendTail = screenTailFn()
				hasBaseline = true
			}
			payload := step.Value
			if step.AutoEnter {
				payload += "\r"
			}
			if payload != "" {
				if err := sendFn([]byte(payload)); err != nil {
					return err
				}
			}
			if step.DelayMs > 0 {
				if err := sleepWithContext(ctx, time.Duration(step.DelayMs)*time.Millisecond); err != nil {
					return err
				}
			}

		case MacroStepSendKey:
			if sendFn == nil {
				return i18n.NewError("t_err_ssh_macro_no_sender", "Macro sender callback is not configured", nil, nil)
			}
			raw := MacroKeyBytes(step.Value)
			if len(raw) == 0 {
				return i18n.NewError("t_err_ssh_macro_unknown_key", "Unknown macro key: {key}", i18n.Args{"key": step.Value}, nil)
			}
			if screenTailFn != nil {
				beforeSendTail = screenTailFn()
				hasBaseline = true
			}
			if err := sendFn(raw); err != nil {
				return err
			}
			if step.DelayMs > 0 {
				if err := sleepWithContext(ctx, time.Duration(step.DelayMs)*time.Millisecond); err != nil {
					return err
				}
			}

		case MacroStepDelay:
			ms := step.DelayMs
			if ms <= 0 && step.Value != "" {
				if parsed, err := strconv.Atoi(strings.TrimSpace(step.Value)); err == nil {
					ms = parsed
				}
			}
			if ms > 0 {
				if err := sleepWithContext(ctx, time.Duration(ms)*time.Millisecond); err != nil {
					return err
				}
			}

		case MacroStepWaitPattern:
			pattern := step.Value
			if strings.TrimSpace(pattern) == "" {
				return i18n.NewError("t_err_ssh_macro_empty_pattern", "Wait pattern cannot be empty", nil, nil)
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return i18n.NewError("t_err_ssh_macro_invalid_pattern", "Invalid wait regex pattern: {pattern}", i18n.Args{"pattern": pattern}, err)
			}
			if screenTailFn == nil {
				return i18n.NewError("t_err_ssh_macro_no_screen", "Macro screen reader callback is not configured", nil, nil)
			}
			timeout := defaultTimeout
			if step.TimeoutMs > 0 {
				timeout = time.Duration(step.TimeoutMs) * time.Millisecond
			}
			matchedTail, err := waitForScreenPattern(ctx, re, pattern, pollInterval, timeout, beforeSendTail, hasBaseline, screenTailFn)
			if err != nil {
				return err
			}
			beforeSendTail = matchedTail
			hasBaseline = false

		default:
			return i18n.NewError("t_err_ssh_macro_unsupported_step", "Unsupported macro step type: {type}", i18n.Args{"type": string(step.Type)}, nil)
		}
	}

	return nil
}

func waitForScreenPattern(
	ctx context.Context,
	re *regexp.Regexp,
	pattern string,
	pollInterval time.Duration,
	timeout time.Duration,
	baseline string,
	hasBaseline bool,
	screenTailFn func() string,
) (string, error) {
	check := func() (string, bool) {
		cur := screenTailFn()
		if !hasBaseline {
			return cur, re.MatchString(cur)
		}
		delta := extractMacroScreenDelta(baseline, cur)
		if delta == "" {
			return cur, false
		}
		if re.MatchString(delta) {
			return cur, true
		}
		// 屏幕已发生变化但跨行正则可能横跨基线边界时，检查当前尾部整体
		if cur != baseline && !re.MatchString(baseline) && re.MatchString(cur) {
			return cur, true
		}
		return cur, false
	}

	if cur, ok := check(); ok {
		return cur, nil
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return "", i18n.NewError("t_err_ssh_macro_wait_timeout", "Timed out waiting for pattern: {pattern}", i18n.Args{"pattern": pattern}, context.DeadlineExceeded)
		case <-ticker.C:
			if cur, ok := check(); ok {
				return cur, nil
			}
		}
	}
}

// extractMacroScreenDelta 提取终端滚屏或追加输出后的新增尾部文本
func extractMacroScreenDelta(before, current string) string {
	if before == "" {
		return current
	}
	if current == before {
		return ""
	}
	if strings.HasPrefix(current, before) {
		return current[len(before):]
	}

	beforeLines := strings.Split(before, "\n")
	curLines := strings.Split(current, "\n")
	maxOverlap := len(beforeLines)
	if len(curLines) < maxOverlap {
		maxOverlap = len(curLines)
	}
	for overlap := maxOverlap; overlap > 0; overlap-- {
		matched := true
		bStart := len(beforeLines) - overlap
		for i := 0; i < overlap; i++ {
			if beforeLines[bStart+i] != curLines[i] {
				matched = false
				break
			}
		}
		if matched {
			return strings.Join(curLines[overlap:], "\n")
		}
	}
	return current
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// DefaultSampleMacros 返回一组内置终端自动化宏示例（堡垒机选机、提权与巡检模板）
func DefaultSampleMacros() []MacroRecord {
	return []MacroRecord{
		{
			ID:          "sample_bastion_opt_jump",
			Name:        "Bastion Jump (Opt>)",
			Category:    "bastion",
			Description: "Wait for JumpServer Opt> prompt, select node 1, and wait for remote shell prompt.",
			SortOrder:   1,
			Steps: []MacroStep{
				{Type: MacroStepWaitPattern, Value: `(?i)(Opt>|Select\s+host|Host\s+ID)`, TimeoutMs: 12000},
				{Type: MacroStepSendText, Value: "1", AutoEnter: true},
				{Type: MacroStepWaitPattern, Value: `[\$#>]\s*$`, TimeoutMs: 15000},
			},
		},
		{
			ID:          "sample_sudo_root",
			Name:        "Switch to Root (sudo su -)",
			Category:    "privilege",
			Description: "Elevate to root shell with sudo su - and verify current user.",
			SortOrder:   2,
			Steps: []MacroStep{
				{Type: MacroStepSendText, Value: "sudo su -", AutoEnter: true},
				{Type: MacroStepWaitPattern, Value: `(#\s*$|(?i)password.*:)`, TimeoutMs: 8000},
				{Type: MacroStepDelay, DelayMs: 150},
				{Type: MacroStepSendText, Value: "id", AutoEnter: true},
			},
		},
		{
			ID:          "sample_system_health",
			Name:        "Quick System Health Snapshot",
			Category:    "ops",
			Description: "Inspect uptime, disk usage, and memory summary on the target host.",
			SortOrder:   3,
			Steps: []MacroStep{
				{Type: MacroStepSendText, Value: "uptime && df -h / && free -m", AutoEnter: true},
				{Type: MacroStepWaitPattern, Value: `[\$#>]\s*$`, TimeoutMs: 10000},
			},
		},
		{
			ID:          "sample_tail_service_logs",
			Name:        "Inspect Recent Journal Logs",
			Category:    "ops",
			Description: "Print the latest 80 systemd journal lines without paging.",
			SortOrder:   4,
			Steps: []MacroStep{
				{Type: MacroStepSendText, Value: "journalctl -n 80 --no-pager", AutoEnter: true},
				{Type: MacroStepDelay, DelayMs: 200},
			},
		},
	}
}
