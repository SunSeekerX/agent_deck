package termkit

import (
	"bytes"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// ProgressState 描述 Windows Terminal / ConEmu OSC 9;4 任务栏进度状态。
type ProgressState int

const (
	ProgressCleared       ProgressState = 0
	ProgressNormal        ProgressState = 1
	ProgressError         ProgressState = 2
	ProgressIndeterminate ProgressState = 3
	ProgressPaused        ProgressState = 4
)

// ProgressReport 描述单次解析或聚合后的任务栏进度状态与百分比（0..100）。
type ProgressReport struct {
	State   ProgressState
	Percent int
}

// ProgramStatusState 描述由 OSC 7501 / OSC 21337 上报的终端程序运行状态。
type ProgramStatusState string

const (
	ProgramStatusClear   ProgramStatusState = "clear"
	ProgramStatusIdle    ProgramStatusState = "idle"
	ProgramStatusWorking ProgramStatusState = "working"
	ProgramStatusWaiting ProgramStatusState = "waiting"
	ProgramStatusDone    ProgramStatusState = "done"
	ProgramStatusError   ProgramStatusState = "error"
)

// ProgramStatusReport 描述由 OSC 7501（Antigravity CLI / Codex）或 OSC 21337（Codex / cmux）解析出的程序状态。
type ProgramStatusReport struct {
	Protocol    string             // "osc7501" | "osc21337"
	State       ProgramStatusState // clear | idle | working | waiting | done | error
	RawState    string             // 原始状态值（如 blocked / working / done / error）
	Kind        string             // 细分类别（如 permission / question / auth）
	ID          string
	App         string
	Title       string
	Message     string
	Progress    int
	HasProgress bool
}

// Summary 将程序状态上报的标题与说明合并为简洁单行摘要（两者均为空时返回空串）。
func (r ProgramStatusReport) Summary() string {
	t := strings.TrimSpace(r.Title)
	m := strings.TrimSpace(r.Message)
	if t != "" && m != "" && !strings.EqualFold(t, m) {
		return t + " · " + m
	}
	if t != "" {
		return t
	}
	return m
}

// OSC7501SupportReply 是终端对 OSC 7501 能力探针（\x1b]7501;?\x07）的标准肯定应答。
var OSC7501SupportReply = []byte("\x1b]7501;?\x07")

// CommandMark 记录一条由 OSC 133 Shell Integration 捕获的命令执行轨迹。
type CommandMark struct {
	memoryOnly bool
	Command    string
	ExitCode   *int
	StartedAt  time.Time
	FinishedAt time.Time
}

// StreamCallbacks 定义 TerminalStreamSniffer 的事件回调集合（任一字段均可为 nil）。
type StreamCallbacks struct {
	OnNotify             func(title, body string)
	OnProgress           func(ProgressReport)
	OnProgramStatus      func(ProgramStatusReport)
	OnProgramStatusQuery func()
	OnPromptStart        func()
	OnCommandStart       func()
	OnCommandExec        func()
	OnCommandEnd         func(exitCode int, hasCode bool)
	OnCommandRecorded    func(CommandMark)
	OnCWD                func(path string)
	OnMissingCommand     func(cmd string)
}

const (
	maxOSCStreamBuf               = 16384
	minVisibleAlertProgress       = 10
	DefaultCommandHistoryLimit    = 200
	DefaultCommandOutputTailBytes = 32 * 1024
	maxCapturedCommandBytes       = 4096
)

var (
	oscPrefix94     = []byte("9;4;")
	oscPrefix99CWD  = []byte("9;9;")
	oscMark912      = []byte("9;12")
	oscMark912Semi  = []byte("9;12;")
	oscPrefix7      = []byte("7;")
	oscPrefix633    = []byte("633;")
	oscPrefix7501   = []byte("7501;")
	oscPrefix99     = []byte("99;")
	oscPrefix133    = []byte("133;")
	oscMark1337     = []byte("1337;SetMark")
	oscMark1337Semi = []byte("1337;SetMark;")
	oscPrefix9001   = []byte("9001;CmdNotFound;")
	oscPrefix21337  = []byte("21337;")
)

// TerminalStreamSniffer 是单趟零分配（热路径）的流式 VT/OSC 嗅探状态机，
// 统一解析 OSC 9;4 / 9;9 / 9;12 / 7 / 99 / 133 A-D / 1337;SetMark / 7501 / 9001;CmdNotFound / 21337，
// 支持任意字节边界分片与 BEL (\x07) / ST (\x1b\\) 双终止符。
type TerminalStreamSniffer struct {
	feedMu sync.Mutex

	metaMu            sync.RWMutex
	cb                StreamCallbacks
	queryReplyHandler func()
	history           *CommandHistoryRing
	scrollbar         atomic.Pointer[ScrollbarTracker]
	lastProgress      ProgressReport
	lastProgramStatus ProgramStatusReport

	state    uint8 // 0=ground, 1=sawESC, 2=inOSC, 3=inOSC_sawESC
	buf      [maxOSCStreamBuf]byte
	bufLen   int
	overflow bool
	osc99    OSC99Sniffer
}

// NewTerminalStreamSniffer 创建统一流式 OSC 嗅探器。
func NewTerminalStreamSniffer(cb StreamCallbacks) *TerminalStreamSniffer {
	return &TerminalStreamSniffer{cb: cb}
}

// SetCallbacks 动态替换回调集合（并发安全）。
func (s *TerminalStreamSniffer) SetCallbacks(cb StreamCallbacks) {
	if s == nil {
		return
	}
	s.metaMu.Lock()
	s.cb = cb
	s.metaMu.Unlock()
}

// SetCommandHistory 绑定（或解绑 nil）命令历史环形缓冲，由 OSC 133 A/B/C/D 自动驱动记录。
func (s *TerminalStreamSniffer) SetCommandHistory(ring *CommandHistoryRing) {
	if s == nil {
		return
	}
	s.metaMu.Lock()
	s.history = ring
	s.metaMu.Unlock()
}

// CommandHistory 返回当前绑定的命令历史环形缓冲。
func (s *TerminalStreamSniffer) CommandHistory() *CommandHistoryRing {
	if s == nil {
		return nil
	}
	s.metaMu.RLock()
	h := s.history
	s.metaMu.RUnlock()
	return h
}

// SetScrollbarTracker 绑定（或解绑 nil）终端滚动条状态追踪器（无锁热路径喂入字节流）。
func (s *TerminalStreamSniffer) SetScrollbarTracker(tr *ScrollbarTracker) {
	if s == nil {
		return
	}
	s.scrollbar.Store(tr)
}

// ScrollbarTracker 返回当前绑定的滚动条状态追踪器。
func (s *TerminalStreamSniffer) ScrollbarTracker() *ScrollbarTracker {
	if s == nil {
		return nil
	}
	return s.scrollbar.Load()
}

// LastProgress 返回最近一次解析到的任务栏进度状态。
func (s *TerminalStreamSniffer) LastProgress() ProgressReport {
	if s == nil {
		return ProgressReport{}
	}
	s.metaMu.RLock()
	p := s.lastProgress
	s.metaMu.RUnlock()
	return p
}

// LastProgramStatus 返回最近一次由 OSC 7501 / OSC 21337 解析到的终端程序状态。
func (s *TerminalStreamSniffer) LastProgramStatus() ProgramStatusReport {
	if s == nil {
		return ProgramStatusReport{}
	}
	s.metaMu.RLock()
	st := s.lastProgramStatus
	s.metaMu.RUnlock()
	return st
}

// SetProgramStatusQueryHandler 绑定（或传入 nil 解绑）底层连接对 OSC 7501 能力探针的自动应答处理器。
func (s *TerminalStreamSniffer) SetProgramStatusQueryHandler(fn func()) {
	if s == nil {
		return
	}
	s.metaMu.Lock()
	s.queryReplyHandler = fn
	s.metaMu.Unlock()
}

// Feed 输入一段原始终端输出字节流（允许任意位置截断跨分片）。
func (s *TerminalStreamSniffer) Feed(data []byte) {
	if s == nil || len(data) == 0 {
		return
	}
	if tr := s.scrollbar.Load(); tr != nil {
		tr.FeedBytes(data)
	}
	s.feedMu.Lock()
	defer s.feedMu.Unlock()

	s.metaMu.RLock()
	cb := s.cb
	queryReply := s.queryReplyHandler
	history := s.history
	s.metaMu.RUnlock()

	i := 0
	for i < len(data) {
		switch s.state {
		case 0: // ground
			esc := bytes.IndexByte(data[i:], 0x1b)
			if esc < 0 {
				if history != nil {
					history.feedRaw(data[i:])
				}
				return
			}
			if esc > 0 {
				if history != nil {
					history.feedRaw(data[i : i+esc])
				}
				i += esc
			}
			s.state = 1
			i++

		case 1: // sawESC
			b := data[i]
			i++
			switch b {
			case ']':
				s.state = 2
				s.bufLen = 0
				s.overflow = false
			case 0x1b:
				if history != nil {
					history.feedRawByte(0x1b)
				}
				s.state = 1
			default:
				if history != nil {
					var pair [2]byte
					pair[0] = 0x1b
					pair[1] = b
					history.feedRaw(pair[:])
				}
				s.state = 0
			}

		case 2: // inOSC
			b := data[i]
			i++
			switch b {
			case 0x07: // BEL 终止
				if !s.overflow {
					s.dispatchOSC(s.buf[:s.bufLen], &cb, queryReply, history)
				}
				s.state = 0
			case 0x1b: // 可能为 ST (\x1b\\)
				s.state = 3
			case 0x18, 0x1a: // CAN / SUB 中止转义序列
				s.state = 0
			default:
				if s.bufLen < maxOSCStreamBuf {
					s.buf[s.bufLen] = b
					s.bufLen++
				} else {
					s.overflow = true
				}
			}

		case 3: // inOSC_sawESC
			b := data[i]
			i++
			switch b {
			case '\\': // ST 终止
				if !s.overflow {
					s.dispatchOSC(s.buf[:s.bufLen], &cb, queryReply, history)
				}
				s.state = 0
			case ']': // 未闭合 OSC 后紧跟新 OSC
				s.state = 2
				s.bufLen = 0
				s.overflow = false
			case 0x1b:
				s.state = 3
			default:
				if history != nil {
					var pair [2]byte
					pair[0] = 0x1b
					pair[1] = b
					history.feedRaw(pair[:])
				}
				s.state = 0
			}
		}
	}
}

func (s *TerminalStreamSniffer) dispatchOSC(raw []byte, cb *StreamCallbacks, queryReply func(), history *CommandHistoryRing) {
	if len(raw) == 0 {
		return
	}

	// 1. OSC 133;A / B / C / D[;exitCode]
	if bytes.HasPrefix(raw, oscPrefix133) {
		s.handleOSC133(raw[len(oscPrefix133):], cb, history)
		return
	}

	// 1.5 OSC 633;E;<escaped_command>[;<nonce>] (VS Code / AgentDeck 精准命令行上报)
	if raw[0] == '6' && bytes.HasPrefix(raw, oscPrefix633) {
		s.handleOSC633(raw[len(oscPrefix633):], history)
		return
	}

	// 2. OSC 9;4;<state>[;<progress>] / OSC 9;9;<path> / OSC 9;12
	if raw[0] == '9' {
		if bytes.HasPrefix(raw, oscPrefix94) {
			s.handleOSC94(raw[len(oscPrefix94):], cb)
			return
		}
		if bytes.HasPrefix(raw, oscPrefix99CWD) {
			s.handleOSC99CWD(raw[len(oscPrefix99CWD):], cb)
			return
		}
		if bytes.Equal(raw, oscMark912) || bytes.HasPrefix(raw, oscMark912Semi) {
			if cb.OnPromptStart != nil {
				cb.OnPromptStart()
			}
			return
		}
		// 3. OSC 99;... (Kitty 通知，直接复用 OSC99Sniffer)
		if bytes.HasPrefix(raw, oscPrefix99) {
			if nf, ok := s.osc99.parseOSC(raw); ok && cb.OnNotify != nil {
				cb.OnNotify(nf[0], nf[1])
			}
			return
		}
		// 4. OSC 9001;CmdNotFound;<cmd>
		if bytes.HasPrefix(raw, oscPrefix9001) {
			cmd := strings.TrimSpace(string(raw[len(oscPrefix9001):]))
			if cmd != "" && cb.OnMissingCommand != nil {
				cb.OnMissingCommand(cmd)
			}
			return
		}
		return
	}

	// 5. OSC 7;file://<host>/<path> 与 OSC 7501;<program-status>
	if raw[0] == '7' {
		if bytes.HasPrefix(raw, oscPrefix7) {
			if path, ok := parseOSC7FilePath(raw[len(oscPrefix7):]); ok && cb.OnCWD != nil {
				cb.OnCWD(path)
			}
			return
		}
		if bytes.HasPrefix(raw, oscPrefix7501) {
			s.handleOSC7501(raw[len(oscPrefix7501):], cb, queryReply)
			return
		}
		return
	}

	// 6. OSC 21337;status=...;indicator=...;status-color=...;detail=... (Codex / cmux 程序状态)
	if raw[0] == '2' && bytes.HasPrefix(raw, oscPrefix21337) {
		s.handleOSC21337(raw[len(oscPrefix21337):], cb)
		return
	}

	// 7. OSC 1337;SetMark
	if bytes.Equal(raw, oscMark1337) || bytes.HasPrefix(raw, oscMark1337Semi) {
		if cb.OnPromptStart != nil {
			cb.OnPromptStart()
		}
		return
	}
}

func (s *TerminalStreamSniffer) handleOSC7501(rest []byte, cb *StreamCallbacks, queryReply func()) {
	trimmed := bytes.TrimSpace(rest)
	if len(trimmed) == 0 {
		return
	}
	if len(trimmed) == 1 && trimmed[0] == '?' {
		if queryReply != nil {
			queryReply()
		}
		if cb.OnProgramStatusQuery != nil {
			cb.OnProgramStatusQuery()
		}
		return
	}

	rep, ok := parseOSC7501Payload(string(trimmed))
	if !ok {
		return
	}
	s.metaMu.Lock()
	s.lastProgramStatus = rep
	s.metaMu.Unlock()
	if cb.OnProgramStatus != nil {
		cb.OnProgramStatus(rep)
	}
}

func (s *TerminalStreamSniffer) handleOSC21337(rest []byte, cb *StreamCallbacks) {
	rep, ok := parseOSC21337Payload(string(bytes.TrimSpace(rest)))
	if !ok {
		return
	}
	s.metaMu.Lock()
	s.lastProgramStatus = rep
	s.metaMu.Unlock()
	if cb.OnProgramStatus != nil {
		cb.OnProgramStatus(rep)
	}
}

// parseOSC7501Payload 解析 OSC 7501 键值对载荷（同时兼容 Antigravity CLI 的 ';' 分隔与 Codex 的 ':' 分隔）。
func parseOSC7501Payload(raw string) (ProgramStatusReport, bool) {
	rep := ProgramStatusReport{Protocol: "osc7501"}
	seenAny := false
	for _, seg := range strings.Split(raw, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		for _, kv := range splitOSC7501ColonTokens(seg) {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(k))
			val := strings.TrimSpace(v)
			switch key {
			case "state":
				seenAny = true
				rep.RawState = val
				rep.State = normalizeProgramStatusState(val)
			case "kind":
				seenAny = true
				rep.Kind = strings.ToLower(val)
			case "id":
				seenAny = true
				rep.ID = val
			case "app":
				seenAny = true
				rep.App = val
			case "title":
				seenAny = true
				rep.Title = SanitizeTerminalTitle(val)
			case "msg", "message", "detail":
				seenAny = true
				rep.Message = SanitizeTerminalTitle(val)
			case "progress":
				if p, pOK := parseASCIIInt([]byte(val)); pOK {
					seenAny = true
					rep.Progress = clampProgressPercent(p)
					rep.HasProgress = true
				}
			}
		}
	}
	if !seenAny || rep.State == "" {
		return ProgramStatusReport{}, false
	}
	return rep, true
}

// splitOSC7501ColonTokens 仅在遇到已知 OSC 7501 键名前缀（如 ":app=" / ":state="）时拆分冒号段，
// 既兼容 Codex 的 "state=working:app=codex" 写法，又完整保留 title/msg 文本内的冒号（如 "Error: timeout"）。
func splitOSC7501ColonTokens(seg string) []string {
	if !strings.ContainsRune(seg, ':') {
		return []string{seg}
	}
	var out []string
	start := 0
	for i := 0; i < len(seg); i++ {
		if seg[i] != ':' {
			continue
		}
		if hasKnownOSC7501KeyPrefix(seg[i+1:]) {
			if part := strings.TrimSpace(seg[start:i]); part != "" {
				out = append(out, part)
			}
			start = i + 1
		}
	}
	if tail := strings.TrimSpace(seg[start:]); tail != "" {
		out = append(out, tail)
	}
	if len(out) == 0 {
		return []string{seg}
	}
	return out
}

func hasKnownOSC7501KeyPrefix(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq <= 0 || eq > 12 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(s[:eq])) {
	case "state", "kind", "id", "app", "title", "msg", "message", "detail", "progress":
		return true
	default:
		return false
	}
}

// parseOSC21337Payload 解析 Codex / cmux 的 OSC 21337 程序状态报文：
// status=<label>;indicator=<kind>;status-color=<#hex>;detail=<text>。
func parseOSC21337Payload(raw string) (ProgramStatusReport, bool) {
	if raw == "" {
		return ProgramStatusReport{}, false
	}
	var statusVal, indicatorVal, detailVal string
	seenAny := false
	for _, seg := range strings.Split(raw, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		k, v, ok := strings.Cut(seg, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "status":
			seenAny = true
			statusVal = val
		case "indicator":
			seenAny = true
			indicatorVal = strings.ToLower(val)
		case "status-color", "color":
			seenAny = true
		case "detail", "msg", "message":
			seenAny = true
			detailVal = SanitizeTerminalTitle(val)
		}
	}
	if !seenAny {
		return ProgramStatusReport{}, false
	}
	if statusVal == "" && indicatorVal == "" && detailVal == "" {
		return ProgramStatusReport{
			Protocol: "osc21337",
			State:    ProgramStatusClear,
		}, true
	}
	st := normalizeProgramStatusState(statusVal)
	if st == "" && indicatorVal != "" {
		st = normalizeProgramStatusState(indicatorVal)
	}
	if st == "" {
		if stTitle, kindTitle, _ := DetectTitleActivityKind(statusVal); stTitle == "working" {
			st = ProgramStatusWorking
		} else if stTitle == "attention" {
			if kindTitle == "action_required" {
				st = ProgramStatusWaiting
			} else {
				st = ProgramStatusDone
			}
		}
	}
	if st == "" {
		return ProgramStatusReport{}, false
	}
	return ProgramStatusReport{
		Protocol: "osc21337",
		State:    st,
		RawState: statusVal,
		Kind:     indicatorVal,
		Title:    SanitizeTerminalTitle(statusVal),
		Message:  detailVal,
	}, true
}

func normalizeProgramStatusState(raw string) ProgramStatusState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "clear":
		return ProgramStatusClear
	case "idle", "inactive", "none":
		return ProgramStatusIdle
	case "working", "running", "busy", "thinking", "generating", "streaming", "starting", "progress", "spinner", "pulse":
		return ProgramStatusWorking
	case "blocked", "waiting", "attention", "input", "approval", "permission", "question", "confirm", "paused", "alert", "bell":
		return ProgramStatusWaiting
	case "done", "complete", "completed", "ready", "finished", "success", "ok", "check":
		return ProgramStatusDone
	case "error", "failed", "fail", "crashed", "cross":
		return ProgramStatusError
	default:
		return ""
	}
}

func (s *TerminalStreamSniffer) handleOSC94(rest []byte, cb *StreamCallbacks) {
	if len(rest) == 0 {
		return
	}
	stateBytes := rest
	var progBytes []byte
	hasProg := false
	if idx := bytes.IndexByte(rest, ';'); idx >= 0 {
		stateBytes = rest[:idx]
		progBytes = rest[idx+1:]
		// 若存在额外分号字段，仅取进度字段本身
		if extra := bytes.IndexByte(progBytes, ';'); extra >= 0 {
			progBytes = progBytes[:extra]
		}
		hasProg = len(bytes.TrimSpace(progBytes)) > 0
	}

	stVal, ok := parseASCIIInt(bytes.TrimSpace(stateBytes))
	if !ok || stVal < int(ProgressCleared) || stVal > int(ProgressPaused) {
		return
	}
	state := ProgressState(stVal)

	s.metaMu.RLock()
	prev := s.lastProgress.Percent
	s.metaMu.RUnlock()
	if prev < 0 {
		prev = 0
	} else if prev > 100 {
		prev = 100
	}

	percent := 0
	switch state {
	case ProgressCleared, ProgressIndeterminate:
		percent = 0
	case ProgressNormal:
		if !hasProg {
			percent = prev
		} else if pVal, pOK := parseASCIIInt(bytes.TrimSpace(progBytes)); pOK {
			percent = clampProgressPercent(pVal)
		} else {
			percent = prev
		}
	case ProgressError, ProgressPaused:
		if !hasProg {
			if prev > 0 {
				percent = prev
			} else {
				percent = minVisibleAlertProgress
			}
		} else if pVal, pOK := parseASCIIInt(bytes.TrimSpace(progBytes)); pOK {
			clamped := clampProgressPercent(pVal)
			if clamped == 0 {
				if prev > 0 {
					percent = prev
				} else {
					percent = minVisibleAlertProgress
				}
			} else {
				percent = clamped
			}
		} else {
			if prev > 0 {
				percent = prev
			} else {
				percent = minVisibleAlertProgress
			}
		}
	}

	report := ProgressReport{State: state, Percent: percent}
	s.metaMu.Lock()
	s.lastProgress = report
	s.metaMu.Unlock()

	if cb.OnProgress != nil {
		cb.OnProgress(report)
	}
}

func (s *TerminalStreamSniffer) handleOSC99CWD(rest []byte, cb *StreamCallbacks) {
	trimmed := bytes.TrimSpace(rest)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = trimmed[1 : len(trimmed)-1]
	}
	path := strings.TrimSpace(string(trimmed))
	if path != "" && cb.OnCWD != nil {
		cb.OnCWD(path)
	}
}

func (s *TerminalStreamSniffer) handleOSC633(rest []byte, history *CommandHistoryRing) {
	if history == nil || len(rest) < 2 || rest[1] != ';' {
		return
	}
	switch rest[0] {
	case 'P':
		if bytes.Contains(rest[2:], []byte("HasExplicitCmd=1")) {
			history.enableExplicitMode()
		}
	case 'E':
		payload := rest[2:]
		if semi := bytes.IndexByte(payload, ';'); semi >= 0 {
			payload = payload[:semi]
		}
		if len(payload) == 0 {
			history.onExplicitSuppressed()
			return
		}
		cmd := UnescapeOSC633Value(payload)
		if cmd == "" {
			history.onExplicitSuppressed()
			return
		}
		history.onExplicitCommand(cmd)
	}
}

// StripOSC633Sequences 剥离字节流中全部 OSC 633 控制序列（含 BEL / ST 终止符），
// 防止持久化 VT 滚动缓冲（buf_*.vt）在磁盘上残留 OSC 633;E 原始命令行与敏感赋值文本。
func StripOSC633Sequences(raw []byte) []byte {
	if len(raw) == 0 || !bytes.Contains(raw, []byte("\x1b]633;")) {
		return raw
	}
	out := make([]byte, 0, len(raw))
	i := 0
	for i < len(raw) {
		idx := bytes.Index(raw[i:], []byte("\x1b]633;"))
		if idx < 0 {
			out = append(out, raw[i:]...)
			break
		}
		out = append(out, raw[i:i+idx]...)
		j := i + idx + len("\x1b]633;")
		for j < len(raw) {
			if raw[j] == 0x07 {
				j++
				break
			}
			if raw[j] == 0x1b && j+1 < len(raw) && raw[j+1] == '\\' {
				j += 2
				break
			}
			j++
		}
		i = j
	}
	return out
}

// UnescapeOSC633Value 解码 OSC 633;E 转义序列（\\ -> \、\xHH -> 对应字节）。
func UnescapeOSC633Value(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		return string(raw)
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			out = append(out, raw[i])
			continue
		}
		next := raw[i+1]
		if next == '\\' {
			out = append(out, '\\')
			i++
			continue
		}
		if (next == 'x' || next == 'X') && i+3 < len(raw) {
			hi, okHi := parseHexNibble(raw[i+2])
			lo, okLo := parseHexNibble(raw[i+3])
			if okHi && okLo {
				out = append(out, (hi<<4)|lo)
				i += 3
				continue
			}
		}
		out = append(out, raw[i])
	}
	return string(out)
}

func parseHexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func (s *TerminalStreamSniffer) handleOSC133(rest []byte, cb *StreamCallbacks, history *CommandHistoryRing) {
	if len(rest) == 0 {
		return
	}
	kind := rest[0]
	if len(rest) > 1 && rest[1] != ';' {
		return
	}
	switch kind {
	case 'A':
		var recorded CommandMark
		var ok bool
		if history != nil {
			recorded, ok = history.onPromptStart()
		}
		if ok && cb.OnCommandRecorded != nil {
			cb.OnCommandRecorded(recorded)
		}
		if cb.OnPromptStart != nil {
			cb.OnPromptStart()
		}
	case 'B':
		if history != nil {
			history.onCommandStart()
		}
		if cb.OnCommandStart != nil {
			cb.OnCommandStart()
		}
	case 'C':
		if history != nil {
			history.onCommandExec()
		}
		if cb.OnCommandExec != nil {
			cb.OnCommandExec()
		}
	case 'D':
		exitCode := 0
		hasCode := false
		if len(rest) > 2 {
			codePart := rest[2:]
			if semi := bytes.IndexByte(codePart, ';'); semi >= 0 {
				codePart = codePart[:semi]
			}
			codePart = bytes.TrimSpace(codePart)
			if len(codePart) > 0 {
				if parsed, ok := parseASCIIInt(codePart); ok {
					exitCode = parsed
					hasCode = true
				}
			}
		}
		var recorded CommandMark
		var ok bool
		if history != nil {
			recorded, ok = history.onCommandEnd(exitCode, hasCode)
		}
		if ok && cb.OnCommandRecorded != nil {
			cb.OnCommandRecorded(recorded)
		}
		if cb.OnCommandEnd != nil {
			cb.OnCommandEnd(exitCode, hasCode)
		}
	}
}

func parseOSC7FilePath(raw []byte) (string, bool) {
	uri := strings.TrimSpace(string(raw))
	if len(uri) < 7 || !strings.EqualFold(uri[:7], "file://") {
		return "", false
	}
	rest := uri[7:]
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return "", false
	}
	rawPath := rest[slash:]
	decoded, err := url.PathUnescape(rawPath)
	if err != nil {
		decoded = rawPath
	}
	// Windows file:///C:/Users/... 去掉前导斜杠还原盘符路径 C:/Users/...
	if len(decoded) >= 3 && decoded[0] == '/' && isASCIIAlphaByte(decoded[1]) && decoded[2] == ':' {
		decoded = decoded[1:]
	}
	if decoded == "" {
		return "", false
	}
	return decoded, true
}

func isASCIIAlphaByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func parseASCIIInt(b []byte) (int, bool) {
	if len(b) == 0 {
		return 0, false
	}
	neg := false
	i := 0
	if b[0] == '-' {
		neg = true
		i = 1
	} else if b[0] == '+' {
		i = 1
	}
	if i >= len(b) {
		return 0, false
	}
	val := 0
	for ; i < len(b); i++ {
		c := b[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		// 防止超长数字溢出
		if val < 1_000_000_000 {
			val = val*10 + int(c-'0')
		}
	}
	if neg {
		val = -val
	}
	return val, true
}

func clampProgressPercent(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func progressStatePriority(st ProgressState) int {
	switch st {
	case ProgressError:
		return 4
	case ProgressPaused:
		return 3
	case ProgressNormal:
		return 2
	case ProgressIndeterminate:
		return 1
	default:
		return 0
	}
}

// AggregateTaskbarProgress 按 Windows Terminal 优先级（Error > Paused > Normal > Indeterminate > Cleared）
// 聚合多个并发终端会话的任务栏进度报告；同优先级存在多个会话时取最大进度百分比。
func AggregateTaskbarProgress(reports []ProgressReport) ProgressReport {
	best := ProgressReport{State: ProgressCleared, Percent: 0}
	bestRank := 0
	for _, r := range reports {
		rank := progressStatePriority(r.State)
		if rank == 0 {
			continue
		}
		pct := clampProgressPercent(r.Percent)
		if r.State == ProgressIndeterminate {
			pct = 0
		}
		if rank > bestRank {
			bestRank = rank
			best = ProgressReport{State: r.State, Percent: pct}
		} else if rank == bestRank && pct > best.Percent {
			best.Percent = pct
		}
	}
	return best
}

const (
	cmdPhaseIdle uint8 = iota
	cmdPhasePrompt
	cmdPhaseInput
	cmdPhaseRunning
)

// CommandHistoryRing 是线程安全的环形命令历史缓冲（默认上限 200 条），
// 结合 OSC 133 A/B/C/D 与 OSC 633;E 自动记录精确命令文本、最近命令输出尾（上限 32KB）与退出码。
type CommandHistoryRing struct {
	persistence    *atomic.Bool
	privateInput   bool
	mu             sync.Mutex
	limit          int
	maxOutputBytes int

	ring     []CommandMark
	writeIdx int
	count    int
	seq      uint64

	phase              uint8
	cleaner            streamANSICleaner
	cmdBuf             []byte
	cmdOverflow        bool
	explicitMode       bool
	explicitSuppressed bool
	explicitCmd        string
	hasExplicitCmd     bool
	currentCommand     string
	currentStart       time.Time

	activeOut   []byte
	lastOut     []byte
	lastExit    int
	hasLastExit bool
}

// NewCommandHistoryRing 创建指定容量的命令历史环形队列（limit <= 0 时默认 100 条）。
func NewCommandHistoryRing(limit int) *CommandHistoryRing {
	if limit <= 0 {
		limit = DefaultCommandHistoryLimit
	}
	return &CommandHistoryRing{
		limit:          limit,
		maxOutputBytes: DefaultCommandOutputTailBytes,
		ring:           make([]CommandMark, limit),
	}
}

func (r *CommandHistoryRing) ensureInitLocked() {
	if r.limit <= 0 {
		r.limit = DefaultCommandHistoryLimit
	}
	if r.maxOutputBytes <= 0 {
		r.maxOutputBytes = DefaultCommandOutputTailBytes
	}
	if len(r.ring) != r.limit {
		r.ring = make([]CommandMark, r.limit)
		r.writeIdx = 0
		r.count = 0
	}
}

func (r *CommandHistoryRing) onPromptStart() (CommandMark, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	var recorded CommandMark
	var ok bool
	// 若上一条命令处于执行态且未收到 133;D（例如被中断直接回到提示符），先落库保存其轨迹。
	if r.phase == cmdPhaseRunning {
		r.flushCleanerLocked()
		r.commitActiveOutputLocked()
		if clean := sanitizeRingCommand(r.currentCommand); clean != "" {
			mark := CommandMark{
				Command:    clean,
				StartedAt:  r.currentStart,
				FinishedAt: time.Now(),
			}
			mark.memoryOnly = r.privateInput || r.memoryOnly()
			r.pushMarkLocked(mark)
			recorded = cloneCommandMark(mark)
			ok = true
		}
	}
	r.phase = cmdPhasePrompt
	r.cmdBuf = r.cmdBuf[:0]
	r.cmdOverflow = false
	r.explicitCmd = ""
	r.hasExplicitCmd = false
	r.explicitSuppressed = false
	r.currentCommand = ""
	r.cleaner.reset()
	return recorded, ok
}

// BindPersistence is called before attaching the ring to a stream. Marks made
// in layout-only or disabled mode remain local even after a settings change.
func (r *CommandHistoryRing) BindPersistence(enabled *atomic.Bool) { r.persistence = enabled }
func (r *CommandHistoryRing) memoryOnly() bool                     { return r.persistence != nil && !r.persistence.Load() }

func (r *CommandHistoryRing) onCommandStart() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	r.phase = cmdPhaseInput
	r.privateInput = r.memoryOnly()
	r.cmdBuf = r.cmdBuf[:0]
	r.cmdOverflow = false
	r.explicitCmd = ""
	r.hasExplicitCmd = false
	r.explicitSuppressed = false
	r.currentCommand = ""
	r.currentStart = time.Now()
	r.cleaner.reset()
}

func (r *CommandHistoryRing) enableExplicitMode() {
	r.mu.Lock()
	r.explicitMode = true
	r.mu.Unlock()
}

func (r *CommandHistoryRing) onExplicitSuppressed() { r.onExplicitCommand("") }

func (r *CommandHistoryRing) onExplicitCommand(raw string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase != cmdPhaseInput {
		return
	}
	r.explicitMode = true
	r.explicitCmd = sanitizeRingCommand(normalizeExplicitCommand(raw))
	r.hasExplicitCmd = true
	r.explicitSuppressed = r.explicitCmd == ""
}

func (r *CommandHistoryRing) onCommandExec() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	r.flushCleanerLocked()
	if r.explicitSuppressed {
		r.currentCommand = ""
	} else if r.hasExplicitCmd {
		r.currentCommand = sanitizeRingCommand(r.explicitCmd)
	} else if !r.explicitMode && !r.cmdOverflow {
		r.currentCommand = sanitizeRingCommand(normalizeCapturedCommand(r.cmdBuf))
	} else {
		// Shell 已声明支持 OSC 633;E（如 Shell 已跳过隐私输入），
		// 绝不回退采集噪声 PTY 回显（防止灰字预测、前导空格与 Ctrl+C 泄露）。
		r.currentCommand = ""
	}
	r.cmdBuf = r.cmdBuf[:0]
	r.cmdOverflow = false
	r.explicitCmd = ""
	r.hasExplicitCmd = false
	r.activeOut = r.activeOut[:0]
	r.currentStart = time.Now()
	r.phase = cmdPhaseRunning
	r.privateInput = r.privateInput || r.memoryOnly()
	r.cleaner.reset()
}

func (r *CommandHistoryRing) onCommandEnd(exitCode int, hasCode bool) (CommandMark, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	now := time.Now()
	if hasCode {
		r.lastExit = exitCode
		r.hasLastExit = true
	}

	var recorded CommandMark
	var ok bool
	switch r.phase {
	case cmdPhaseRunning:
		r.flushCleanerLocked()
		r.commitActiveOutputLocked()
		var codePtr *int
		if hasCode {
			c := exitCode
			codePtr = &c
		}
		clean := sanitizeRingCommand(r.currentCommand)
		if clean != "" {
			mark := CommandMark{
				Command:    clean,
				ExitCode:   codePtr,
				StartedAt:  r.currentStart,
				FinishedAt: now,
			}
			mark.memoryOnly = r.privateInput || r.memoryOnly()
			r.pushMarkLocked(mark)
			recorded = cloneCommandMark(mark)
			ok = true
		} else if !r.explicitSuppressed && !r.explicitMode {
			// 纯 OSC 133 兼容模式允许保留空命令的退出码轨迹（不含敏感文本）
			r.pushMarkLocked(CommandMark{
				ExitCode:   codePtr,
				StartedAt:  r.currentStart,
				FinishedAt: now,
			})
		}

	case cmdPhaseInput:
		// 兼容未发送 133;C 的外部 Shell（仅发 A/B/D）：
		// 显式模式下仅信任非抑制的 633;E；否则严格过滤前导空格、敏感词与 Ctrl+C 取消行。
		r.flushCleanerLocked()
		cmd := ""
		var restOut string
		var hasNL bool
		if r.explicitSuppressed {
			cmd = ""
		} else if r.hasExplicitCmd {
			cmd = sanitizeRingCommand(r.explicitCmd)
		} else if !r.explicitMode && !r.cmdOverflow && len(bytes.TrimSpace(r.cmdBuf)) > 0 {
			raw := string(r.cmdBuf)
			cmdLine, rest, nl := strings.Cut(raw, "\n")
			cmd = sanitizeRingCommand(normalizeCapturedCommand([]byte(cmdLine)))
			restOut = rest
			hasNL = nl
		}
		if cmd != "" {
			r.activeOut = r.activeOut[:0]
			if hasNL {
				r.appendActiveOutBytesLocked([]byte(restOut))
			}
			r.commitActiveOutputLocked()
			var codePtr *int
			if hasCode {
				c := exitCode
				codePtr = &c
			}
			started := r.currentStart
			if started.IsZero() {
				started = now
			}
			mark := CommandMark{
				Command:    cmd,
				ExitCode:   codePtr,
				StartedAt:  started,
				FinishedAt: now,
			}
			mark.memoryOnly = r.privateInput || r.memoryOnly()
			r.pushMarkLocked(mark)
			recorded = cloneCommandMark(mark)
			ok = true
		}
	}

	r.phase = cmdPhaseIdle
	r.cmdBuf = r.cmdBuf[:0]
	r.cmdOverflow = false
	r.explicitCmd = ""
	r.hasExplicitCmd = false
	r.explicitSuppressed = false
	r.currentCommand = ""
	r.cleaner.reset()
	return recorded, ok
}

func (r *CommandHistoryRing) feedRawByte(b byte) {
	var single [1]byte
	single[0] = b
	r.feedRaw(single[:])
}

func (r *CommandHistoryRing) feedRaw(p []byte) {
	if len(p) == 0 {
		return
	}
	r.mu.Lock()
	phase := r.phase
	if phase != cmdPhaseInput && phase != cmdPhaseRunning {
		r.mu.Unlock()
		return
	}
	r.ensureInitLocked()
	r.cleaner.feedLocked(p, r, phase == cmdPhaseInput)
	r.mu.Unlock()
}

func (r *CommandHistoryRing) flushCleanerLocked() {
	if r.phase == cmdPhaseInput {
		r.cleaner.flushLocked(r, true)
	} else if r.phase == cmdPhaseRunning {
		r.cleaner.flushLocked(r, false)
	}
}

func (r *CommandHistoryRing) emitCommandRuneLocked(ch rune) {
	switch ch {
	case '\r', 0x00, 0x07:
		return
	case 0x08, 0x7f: // BS / DEL：编辑命令行时回删前一个 UTF-8 字符
		if len(r.cmdBuf) > 0 {
			_, sz := utf8.DecodeLastRune(r.cmdBuf)
			if sz > 0 && sz <= len(r.cmdBuf) {
				r.cmdBuf = r.cmdBuf[:len(r.cmdBuf)-sz]
			}
		}
		return
	}
	if r.cmdOverflow || len(r.cmdBuf)+utf8.RuneLen(ch) > maxCapturedCommandBytes {
		if ch != '\n' {
			r.cmdOverflow = true
		}
		return
	}
	r.cmdBuf = utf8.AppendRune(r.cmdBuf, ch)
}

func (r *CommandHistoryRing) appendCommandBytesLocked(p []byte) {
	if r.cmdOverflow || len(p) == 0 {
		return
	}
	if len(r.cmdBuf)+len(p) > maxCapturedCommandBytes {
		r.cmdOverflow = true
		return
	}
	r.cmdBuf = append(r.cmdBuf, p...)
}

func (r *CommandHistoryRing) emitOutputRuneLocked(ch rune) {
	if ch == '\r' || ch == 0x00 || ch == 0x07 || ch == 0x08 {
		return
	}
	var tmp [utf8.UTFMax]byte
	n := utf8.EncodeRune(tmp[:], ch)
	r.appendActiveOutBytesLocked(tmp[:n])
}

func (r *CommandHistoryRing) appendActiveOutBytesLocked(p []byte) {
	if len(p) == 0 {
		return
	}
	limit := r.maxOutputBytes
	if len(p) >= limit {
		trim := trimLeadingUTF8Continuations(p[len(p)-limit:])
		r.activeOut = append(r.activeOut[:0], trim...)
		return
	}
	r.activeOut = append(r.activeOut, p...)
	if len(r.activeOut) > limit*2 {
		trim := trimLeadingUTF8Continuations(r.activeOut[len(r.activeOut)-limit:])
		copy(r.activeOut, trim)
		r.activeOut = r.activeOut[:len(trim)]
	}
}

func (r *CommandHistoryRing) commitActiveOutputLocked() {
	tail := r.activeOut
	if len(tail) > r.maxOutputBytes {
		tail = tail[len(tail)-r.maxOutputBytes:]
		tail = trimLeadingUTF8Continuations(tail)
	}
	r.lastOut = append(r.lastOut[:0], tail...)
	r.activeOut = r.activeOut[:0]
}

func (r *CommandHistoryRing) pushMarkLocked(mark CommandMark) {
	mark.memoryOnly = mark.memoryOnly || r.memoryOnly()
	r.ring[r.writeIdx] = mark
	r.writeIdx = (r.writeIdx + 1) % r.limit
	if r.count < r.limit {
		r.count++
	}
	r.seq++
}

func cloneCommandMark(m CommandMark) CommandMark {
	if m.ExitCode != nil {
		c := *m.ExitCode
		m.ExitCode = &c
	}
	return m
}

// Seq 返回环形缓冲的单调变更序号，供视图层与记忆化缓存 O(1) 判定脏态。
func (r *CommandHistoryRing) Seq() uint64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

// SeedCommands 将持久化恢复的本窗口历史命令（按从旧到新顺序）预热回环形缓冲，
// 自动跳过前导空白与敏感凭据命令，且不污染 LastCommandOutput / LastExitCode。
func (r *CommandHistoryRing) SeedCommands(cmds []string) int {
	if r == nil || len(cmds) == 0 {
		return 0
	}
	cleaned := SanitizeWindowCommands(cmds, r.limit)
	if len(cleaned) == 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()
	for _, cmd := range cleaned {
		r.pushMarkLocked(CommandMark{Command: cmd})
	}
	return len(cleaned)
}

// RecordExplicitCommand 直接记录一条显式提交的命令（供无 OSC 133 的 CMD 或历史面板直发使用）。
func (r *CommandHistoryRing) RecordExplicitCommand(cmd string, exitCode *int) (CommandMark, bool) {
	if r == nil {
		return CommandMark{}, false
	}
	if cmd == "" || cmd[0] == ' ' || cmd[0] == '\t' {
		return CommandMark{}, false
	}
	clean := normalizeExplicitCommand(cmd)
	if clean == "" || IsSensitiveCommand(clean) {
		return CommandMark{}, false
	}
	now := time.Now()
	mark := CommandMark{
		Command:    clean,
		StartedAt:  now,
		FinishedAt: now,
	}
	if exitCode != nil {
		c := *exitCode
		mark.ExitCode = &c
	}
	r.mu.Lock()
	r.ensureInitLocked()
	mark.memoryOnly = r.memoryOnly()
	r.pushMarkLocked(mark)
	r.mu.Unlock()
	return cloneCommandMark(mark), true
}

// ExportSafeCommands 导出本窗口去重、按旧到新排序且经敏感词过滤的安全命令列表（上限 limit）。
func (r *CommandHistoryRing) ExportSafeCommands(limit int) []string {
	if r == nil {
		return nil
	}
	if limit <= 0 {
		limit = DefaultCommandHistoryLimit
	}
	r.mu.Lock()
	hasRunningCmd := r.phase == cmdPhaseRunning && r.currentCommand != "" && !r.privateInput
	if r.count == 0 && !hasRunningCmd {
		r.mu.Unlock()
		return nil
	}
	raw := make([]string, 0, r.count+1)
	if r.count > 0 {
		start := (r.writeIdx - r.count + r.limit) % r.limit
		for i := 0; i < r.count; i++ {
			if mark := r.ring[(start+i)%r.limit]; mark.Command != "" && !mark.memoryOnly {
				raw = append(raw, mark.Command)
			}
		}
	}
	if hasRunningCmd {
		raw = append(raw, r.currentCommand)
	}
	r.mu.Unlock()
	return SanitizeWindowCommands(raw, limit)
}

// RecentCommands 按时间从旧到新返回当前环形队列中的全部命令记录副本。
func (r *CommandHistoryRing) RecentCommands() []CommandMark {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.count == 0 {
		return nil
	}
	out := make([]CommandMark, r.count)
	start := (r.writeIdx - r.count + r.limit) % r.limit
	for i := 0; i < r.count; i++ {
		m := r.ring[(start+i)%r.limit]
		if m.ExitCode != nil {
			c := *m.ExitCode
			m.ExitCode = &c
		}
		out[i] = m
	}
	return out
}

// LastCommandOutput 返回最近一条命令的输出尾文本（严格上限 32KB，保持合法 UTF-8）。
func (r *CommandHistoryRing) LastCommandOutput() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	src := r.lastOut
	if r.phase == cmdPhaseRunning && len(r.activeOut) > 0 {
		src = r.activeOut
	}
	if len(src) > r.maxOutputBytes {
		src = src[len(src)-r.maxOutputBytes:]
		src = trimLeadingUTF8Continuations(src)
	}
	return string(src)
}

// HasLastCommandOutput 以 O(1) 零分配判断是否存在最近一条命令的输出尾文本。
func (r *CommandHistoryRing) HasLastCommandOutput() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase == cmdPhaseRunning && len(r.activeOut) > 0 {
		return true
	}
	return len(r.lastOut) > 0
}

// LatestCommand 返回当前正在执行或最近一次已执行的命令文本及是否处于执行中状态（O(1) 零切片分配）。
func (r *CommandHistoryRing) LatestCommand() (cmd string, running bool) {
	if r == nil {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase == cmdPhaseRunning {
		if c := strings.TrimSpace(r.currentCommand); c != "" {
			return c, true
		}
	}
	if r.count <= 0 || len(r.ring) == 0 {
		return "", false
	}
	limit := len(r.ring)
	for i := 0; i < r.count; i++ {
		idx := (r.writeIdx - 1 - i) % limit
		if idx < 0 {
			idx += limit
		}
		if c := strings.TrimSpace(r.ring[idx].Command); c != "" {
			return c, false
		}
	}
	return "", false
}

// MarkProcessExited 在终端底层进程退出时收尾未闭合的 OSC 133 执行态（例如执行 exit 或进程被终止前未发出 133;D），
// 防止命令历史永久停留在 cmdPhaseRunning 并导致界面误显运行中状态。
func (r *CommandHistoryRing) MarkProcessExited(exitCode int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureInitLocked()

	now := time.Now()
	r.lastExit = exitCode
	r.hasLastExit = true

	if r.phase == cmdPhaseRunning {
		r.flushCleanerLocked()
		r.commitActiveOutputLocked()
		c := exitCode
		started := r.currentStart
		if started.IsZero() {
			started = now
		}
		if clean := sanitizeRingCommand(r.currentCommand); clean != "" {
			r.pushMarkLocked(CommandMark{
				memoryOnly: r.privateInput,
				Command:    clean,
				ExitCode:   &c,
				StartedAt:  started,
				FinishedAt: now,
			})
		}
	}
	r.phase = cmdPhaseIdle
	r.cmdBuf = r.cmdBuf[:0]
	r.cmdOverflow = false
	r.explicitCmd = ""
	r.hasExplicitCmd = false
	r.explicitSuppressed = false
	r.currentCommand = ""
	r.cleaner.reset()
}

// LastExitCode 返回最近一次捕获到的命令退出码及是否存在有效退出码。
func (r *CommandHistoryRing) LastExitCode() (int, bool) {
	if r == nil {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastExit, r.hasLastExit
}

// Len 返回当前已记录的命令条数。
func (r *CommandHistoryRing) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

// Clear 清空环形历史记录与输出尾。
func (r *CommandHistoryRing) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeIdx = 0
	r.count = 0
	r.seq++
	r.phase = cmdPhaseIdle
	r.cmdBuf = r.cmdBuf[:0]
	r.cmdOverflow = false
	r.explicitCmd = ""
	r.hasExplicitCmd = false
	r.currentCommand = ""
	r.activeOut = r.activeOut[:0]
	r.lastOut = r.lastOut[:0]
	r.lastExit = 0
	r.hasLastExit = false
	r.cleaner.reset()
}

func sanitizeRingCommand(cmd string) string {
	if cmd == "" || cmd[0] == ' ' || cmd[0] == '\t' {
		return ""
	}
	if IsSensitiveCommand(cmd) {
		return ""
	}
	return cmd
}

func normalizeExplicitCommand(raw string) string {
	if len(raw) > maxCapturedCommandBytes {
		return ""
	}
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimRight(s, " \t\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	// 超过安全上限时直接放弃，绝不截断成半残命令保存为可执行历史。
	if len(s) > maxCapturedCommandBytes {
		return ""
	}
	return s
}

func normalizeCapturedCommand(buf []byte) string {
	if len(buf) == 0 {
		return ""
	}
	s := string(buf)
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[:nl]
	}
	// 严禁在检查前导空白前 TrimSpace，遵守前导空格隐私抑制约定。
	if s == "" || s[0] == ' ' || s[0] == '\t' {
		return ""
	}
	s = strings.TrimRight(s, " \t\r")
	if s == "" || len(s) > maxCapturedCommandBytes {
		return ""
	}
	// 拦截被 Ctrl+C 中断取消的 PTY 回显（如 "echo foo^C" / "^C"）。
	if strings.HasSuffix(s, "^C") || strings.ContainsRune(s, 0x03) {
		return ""
	}
	return s
}

func trimLeadingUTF8Continuations(b []byte) []byte {
	for len(b) > 0 && (b[0]&0xc0) == 0x80 {
		b = b[1:]
	}
	return b
}

// streamANSICleaner 是零外部依赖的轻量流式 ANSI 剥离器与 UTF-8 跨分块重组器，
// 供 CommandHistoryRing 从命令回显与命令输出中提取可读文本。
type streamANSICleaner struct {
	state   uint8 // 0=normal, 1=esc, 2=csi, 3=osc, 4=oscEsc, 5=dcs, 6=dcsEsc, 7=charset
	utf8Buf [4]byte
	utf8Len int
}

func (c *streamANSICleaner) reset() {
	c.state = 0
	c.utf8Len = 0
}

func (c *streamANSICleaner) feedLocked(p []byte, r *CommandHistoryRing, isInput bool) {
	i := 0
	for i < len(p) {
		switch c.state {
		case 0: // normal
			esc := bytes.IndexByte(p[i:], 0x1b)
			spanEnd := len(p)
			if esc >= 0 {
				spanEnd = i + esc
			}
			if spanEnd > i {
				if isInput {
					c.feedCommandPlainSpanLocked(p[i:spanEnd], r)
				} else {
					c.feedOutputPlainSpanLocked(p[i:spanEnd], r)
				}
				i = spanEnd
			}
			if i < len(p) {
				// p[i] == 0x1b
				c.flushLocked(r, isInput)
				c.state = 1
				i++
			}
		case 1: // esc
			b := p[i]
			i++
			switch b {
			case '[':
				c.state = 2
			case ']':
				c.state = 3
			case 'P', '^', '_':
				c.state = 5
			case '(', ')', '*', '+':
				c.state = 7
			default:
				c.state = 0
			}
		case 2: // csi
			b := p[i]
			i++
			if b >= 0x40 && b <= 0x7e {
				c.state = 0
			}
		case 3: // osc
			b := p[i]
			i++
			if b == 0x07 {
				c.state = 0
			} else if b == 0x1b {
				c.state = 4
			}
		case 4: // oscEsc
			b := p[i]
			i++
			if b == '\\' {
				c.state = 0
			} else if b != 0x1b {
				c.state = 3
			}
		case 5: // dcs
			b := p[i]
			i++
			if b == 0x1b {
				c.state = 6
			}
		case 6: // dcsEsc
			b := p[i]
			i++
			if b == '\\' {
				c.state = 0
			} else if b != 0x1b {
				c.state = 5
			}
		case 7: // charset
			i++
			c.state = 0
		}
	}
}

func (c *streamANSICleaner) feedOutputPlainSpanLocked(span []byte, r *CommandHistoryRing) {
	j := 0
	for j < len(span) && c.utf8Len > 0 {
		c.feedUTF8Locked(span[j], r, false)
		j++
	}
	runStart := j
	for j < len(span) {
		b := span[j]
		if b < utf8.RuneSelf {
			if b == '\r' || b == 0x00 || b == 0x07 || b == 0x08 {
				if j > runStart {
					r.appendActiveOutBytesLocked(span[runStart:j])
				}
				j++
				runStart = j
				continue
			}
			j++
			continue
		}
		if utf8.FullRune(span[j:]) {
			_, sz := utf8.DecodeRune(span[j:])
			if sz > 1 {
				j += sz
				continue
			}
		}
		if j > runStart {
			r.appendActiveOutBytesLocked(span[runStart:j])
		}
		c.feedUTF8Locked(b, r, false)
		j++
		for j < len(span) && c.utf8Len > 0 {
			c.feedUTF8Locked(span[j], r, false)
			j++
		}
		runStart = j
	}
	if j > runStart {
		r.appendActiveOutBytesLocked(span[runStart:j])
	}
}

func (c *streamANSICleaner) feedCommandPlainSpanLocked(span []byte, r *CommandHistoryRing) {
	j := 0
	for j < len(span) && c.utf8Len > 0 {
		c.feedUTF8Locked(span[j], r, true)
		j++
	}
	runStart := j
	for j < len(span) {
		b := span[j]
		if b < utf8.RuneSelf {
			if b == '\r' || b == 0x00 || b == 0x07 {
				if j > runStart {
					r.appendCommandBytesLocked(span[runStart:j])
				}
				j++
				runStart = j
				continue
			}
			if b == 0x08 || b == 0x7f {
				if j > runStart {
					r.appendCommandBytesLocked(span[runStart:j])
				}
				r.emitCommandRuneLocked(rune(b))
				j++
				runStart = j
				continue
			}
			j++
			continue
		}
		if utf8.FullRune(span[j:]) {
			_, sz := utf8.DecodeRune(span[j:])
			if sz > 1 {
				j += sz
				continue
			}
		}
		if j > runStart {
			r.appendCommandBytesLocked(span[runStart:j])
		}
		c.feedUTF8Locked(b, r, true)
		j++
		for j < len(span) && c.utf8Len > 0 {
			c.feedUTF8Locked(span[j], r, true)
			j++
		}
		runStart = j
	}
	if j > runStart {
		r.appendCommandBytesLocked(span[runStart:j])
	}
}

func (c *streamANSICleaner) emitRuneLocked(ch rune, r *CommandHistoryRing, isInput bool) {
	if isInput {
		r.emitCommandRuneLocked(ch)
	} else {
		r.emitOutputRuneLocked(ch)
	}
}

func (c *streamANSICleaner) feedUTF8Locked(b byte, r *CommandHistoryRing, isInput bool) {
	if c.utf8Len == 0 && b < utf8.RuneSelf {
		c.emitRuneLocked(rune(b), r, isInput)
		return
	}
	if c.utf8Len > 0 && utf8.RuneStart(b) {
		c.flushLocked(r, isInput)
		if b < utf8.RuneSelf {
			c.emitRuneLocked(rune(b), r, isInput)
			return
		}
	}
	c.utf8Buf[c.utf8Len] = b
	c.utf8Len++
	if utf8.FullRune(c.utf8Buf[:c.utf8Len]) {
		ch, sz := utf8.DecodeRune(c.utf8Buf[:c.utf8Len])
		c.emitRuneLocked(ch, r, isInput)
		rem := c.utf8Len - sz
		if rem > 0 {
			copy(c.utf8Buf[:], c.utf8Buf[sz:c.utf8Len])
		}
		c.utf8Len = rem
	} else if c.utf8Len == len(c.utf8Buf) {
		c.flushLocked(r, isInput)
	}
}

func (c *streamANSICleaner) flushLocked(r *CommandHistoryRing, isInput bool) {
	for c.utf8Len > 0 {
		ch, sz := utf8.DecodeRune(c.utf8Buf[:c.utf8Len])
		c.emitRuneLocked(ch, r, isInput)
		rem := c.utf8Len - sz
		if rem > 0 {
			copy(c.utf8Buf[:], c.utf8Buf[sz:c.utf8Len])
		}
		c.utf8Len = rem
	}
}

// HistoryPreviewFilter drops OSC 633 before a bounded preview can trim away
// the escape prefix. The caller serializes Feed and consumes its result inline.
type HistoryPreviewFilter struct {
	prefix   int
	skipping bool
	escape   bool
	scratch  []byte
}

func (f *HistoryPreviewFilter) Feed(data []byte) []byte {
	const prefix = "\x1b]633;"
	if f.prefix == 0 && !f.skipping && bytes.IndexByte(data, 0x1b) < 0 {
		return data
	}
	out := f.scratch[:0]
	for len(data) > 0 {
		if f.skipping {
			b := data[0]
			data = data[1:]
			if b == 7 || f.escape && b == '\\' {
				f.skipping = false
			}
			f.escape = b == 0x1b
			continue
		}
		if f.prefix == 0 {
			idx := bytes.IndexByte(data, 0x1b)
			if idx < 0 {
				out = append(out, data...)
				break
			}
			out = append(out, data[:idx]...)
			data = data[idx:]
		}
		if data[0] != prefix[f.prefix] {
			out = append(out, prefix[:f.prefix]...)
			f.prefix = 0
			continue
		}
		data = data[1:]
		f.prefix++
		if f.prefix == len(prefix) {
			f.prefix = 0
			f.skipping = true
			f.escape = false
		}
	}
	if cap(out) <= 64*1024 {
		f.scratch = out[:0]
	}
	return out
}
