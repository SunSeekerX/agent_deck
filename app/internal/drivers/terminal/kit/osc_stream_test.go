package termkit

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestTerminalStreamSnifferAllSequencesAndFragmentation(t *testing.T) {
	var (
		notifies   [][2]string
		progresses []ProgressReport
		cwds       []string
		missing    []string
		events     []string
	)

	sniffer := NewTerminalStreamSniffer(StreamCallbacks{
		OnNotify: func(title, body string) {
			notifies = append(notifies, [2]string{title, body})
		},
		OnProgress: func(r ProgressReport) {
			progresses = append(progresses, r)
		},
		OnPromptStart: func() {
			events = append(events, "prompt")
		},
		OnCommandStart: func() {
			events = append(events, "cmd_start")
		},
		OnCommandExec: func() {
			events = append(events, "cmd_exec")
		},
		OnCommandEnd: func(code int, hasCode bool) {
			events = append(events, fmt.Sprintf("cmd_end:%d:%v", code, hasCode))
		},
		OnCWD: func(path string) {
			cwds = append(cwds, path)
		},
		OnMissingCommand: func(cmd string) {
			missing = append(missing, cmd)
		},
	})

	stream := strings.Join([]string{
		"plain prefix ",
		// OSC 9;4 进度（BEL 与 ST 混合）
		"\x1b]9;4;1;45\x07",
		"\x1b]9;4;1;180\x1b\\",
		"\x1b]9;4;1;-9\x07",
		"\x1b]9;4;1;62\x07",
		"\x1b]9;4;1\x1b\\",   // 空进度保留上次值 62
		"\x1b]9;4;2;0\x07",   // Error 且 0 保留上次值 62
		"\x1b]9;4;0\x07",     // Cleared 重置为 0
		"\x1b]9;4;4;0\x1b\\", // Paused 且 0、上次为 0 -> 最小可见 10%
		"\x1b]9;4;3\x07",     // Indeterminate
		"\x1b]9;4;2\x07",     // Error 且空进度、上次为 0 -> 最小可见 10%
		// CWD: OSC 9;9（带双引号/不带双引号）与 OSC 7（URL 解码 + Windows 盘符）
		"\x1b]9;9;\"D:\\code\\ssx\\agent_deck\"\x07",
		"\x1b]9;9;C:\\Users\\ssx\x1b\\",
		"\x1b]7;file://DESKTOP-DEV/home/ssx/my%20project\x07",
		"\x1b]7;file:///C:/Users/Test%20User/repo\x1b\\",
		// Prompt marks: OSC 9;12 与 OSC 1337;SetMark
		"\x1b]9;12\x07",
		"\x1b]1337;SetMark\x1b\\",
		// OSC 133 全 4 阶段（含扩展参数与无退出码情况）
		"\x1b]133;A;aid=42\x07",
		"\x1b]133;B\x1b\\",
		"\x1b]133;C\x07",
		"\x1b]133;D;127;aid=42\x1b\\",
		"\x1b]133;D\x07",
		// OSC 9001;CmdNotFound
		"\x1b]9001;CmdNotFound;rg\x07",
		// OSC 99 多段通知
		"\x1b]99;i=build1:d=0:p=title;AgentDeck\x1b\\",
		"\x1b]99;i=build1:d=1:p=body;Build finished\x07",
		" trailing text",
	}, "")

	// 逐字节喂入，彻底测试所有跨分片截断边界（含 ESC \ 跨分片）
	raw := []byte(stream)
	for i := 0; i < len(raw); i++ {
		sniffer.Feed(raw[i : i+1])
	}

	wantProgress := []ProgressReport{
		{State: ProgressNormal, Percent: 45},
		{State: ProgressNormal, Percent: 100},
		{State: ProgressNormal, Percent: 0},
		{State: ProgressNormal, Percent: 62},
		{State: ProgressNormal, Percent: 62},
		{State: ProgressError, Percent: 62},
		{State: ProgressCleared, Percent: 0},
		{State: ProgressPaused, Percent: 10},
		{State: ProgressIndeterminate, Percent: 0},
		{State: ProgressError, Percent: 10},
	}
	if len(progresses) != len(wantProgress) {
		t.Fatalf("progress count = %d (%+v), want %d (%+v)", len(progresses), progresses, len(wantProgress), wantProgress)
	}
	for i := range wantProgress {
		if progresses[i] != wantProgress[i] {
			t.Fatalf("progress[%d] = %+v, want %+v", i, progresses[i], wantProgress[i])
		}
	}
	if last := sniffer.LastProgress(); last != wantProgress[len(wantProgress)-1] {
		t.Fatalf("LastProgress = %+v, want %+v", last, wantProgress[len(wantProgress)-1])
	}

	wantCWDs := []string{
		`D:\code\ssx\agent_deck`,
		`C:\Users\ssx`,
		`/home/ssx/my project`,
		`C:/Users/Test User/repo`,
	}
	if len(cwds) != len(wantCWDs) {
		t.Fatalf("cwds = %#v, want %#v", cwds, wantCWDs)
	}
	for i := range wantCWDs {
		if cwds[i] != wantCWDs[i] {
			t.Fatalf("cwds[%d] = %q, want %q", i, cwds[i], wantCWDs[i])
		}
	}

	wantEvents := []string{
		"prompt", // OSC 9;12
		"prompt", // OSC 1337;SetMark
		"prompt", // OSC 133;A
		"cmd_start",
		"cmd_exec",
		"cmd_end:127:true",
		"cmd_end:0:false",
	}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}

	if len(missing) != 1 || missing[0] != "rg" {
		t.Fatalf("missing commands = %#v, want [rg]", missing)
	}
	if len(notifies) != 1 || notifies[0] != [2]string{"AgentDeck", "Build finished"} {
		t.Fatalf("notifies = %#v, want [[AgentDeck Build finished]]", notifies)
	}
}

func TestAggregateTaskbarProgressPriority(t *testing.T) {
	cases := []struct {
		name    string
		reports []ProgressReport
		want    ProgressReport
	}{
		{
			name:    "empty",
			reports: nil,
			want:    ProgressReport{State: ProgressCleared, Percent: 0},
		},
		{
			name: "indeterminate_beats_cleared",
			reports: []ProgressReport{
				{State: ProgressCleared, Percent: 0},
				{State: ProgressIndeterminate, Percent: 50},
			},
			want: ProgressReport{State: ProgressIndeterminate, Percent: 0},
		},
		{
			name: "normal_beats_indeterminate_takes_max",
			reports: []ProgressReport{
				{State: ProgressIndeterminate, Percent: 0},
				{State: ProgressNormal, Percent: 35},
				{State: ProgressNormal, Percent: 82},
			},
			want: ProgressReport{State: ProgressNormal, Percent: 82},
		},
		{
			name: "paused_beats_normal",
			reports: []ProgressReport{
				{State: ProgressNormal, Percent: 95},
				{State: ProgressPaused, Percent: 40},
				{State: ProgressPaused, Percent: 60},
			},
			want: ProgressReport{State: ProgressPaused, Percent: 60},
		},
		{
			name: "error_beats_all",
			reports: []ProgressReport{
				{State: ProgressNormal, Percent: 99},
				{State: ProgressPaused, Percent: 80},
				{State: ProgressError, Percent: 25},
				{State: ProgressError, Percent: 55},
				{State: ProgressIndeterminate, Percent: 0},
			},
			want: ProgressReport{State: ProgressError, Percent: 55},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AggregateTaskbarProgress(tc.reports); got != tc.want {
				t.Fatalf("AggregateTaskbarProgress = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCommandHistoryRingExtractionOutputCapAndEviction(t *testing.T) {
	ring := NewCommandHistoryRing(3)
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{})
	sniffer.SetCommandHistory(ring)

	// 初始启动提示符的 133;D 不应制造空历史条目
	sniffer.Feed([]byte("\x1b]133;D\x07\x1b]133;A\x07PS> "))
	if ring.Len() != 0 {
		t.Fatalf("startup 133;D must not push bogus command, got len=%d", ring.Len())
	}

	// 命令 1：带 ANSI 着色与退格编辑，验证干净提取命令与输出
	sniffer.Feed([]byte("\x1b]133;B\x07\x1b[93mgit\x1b[0m stauts\x08\x08\x08tus\r\n\x1b]133;C\x07"))
	sniffer.Feed([]byte("\x1b[32mOn branch main\x1b[0m\r\n"))
	sniffer.Feed([]byte("\x1b]133;D;0\x07"))

	if code, ok := ring.LastExitCode(); !ok || code != 0 {
		t.Fatalf("LastExitCode = (%d, %v), want (0, true)", code, ok)
	}
	if firstCmds := ring.RecentCommands(); len(firstCmds) != 1 || firstCmds[0].Command != "git status" {
		t.Fatalf("first command = %+v, want [git status]", firstCmds)
	}
	if out := ring.LastCommandOutput(); out != "On branch main\n" {
		t.Fatalf("LastCommandOutput = %q, want %q", out, "On branch main\n")
	}

	// 命令 2、3、4：触发容量上限 3 环形淘汰，同时测试命令 4 超过 32KB 的 UTF-8 输出截断
	for i := 2; i <= 4; i++ {
		sniffer.Feed([]byte(fmt.Sprintf("\x1b]133;A\x07$ \x1b]133;B\x07cmd-%d\r\n\x1b]133;C\x07", i)))
		if i == 4 {
			// 输出 48KB 的多字节 UTF-8（每个中文 3 字节）+ 结尾标记
			chunk := strings.Repeat("日志", 8000) + "TAIL_END"
			sniffer.Feed([]byte(chunk))
		} else {
			sniffer.Feed([]byte(fmt.Sprintf("out-%d\n", i)))
		}
		sniffer.Feed([]byte(fmt.Sprintf("\x1b]133;D;%d\x07", i)))
	}

	cmds := ring.RecentCommands()
	if len(cmds) != 3 {
		t.Fatalf("expected 3 retained commands in ring, got %d: %+v", len(cmds), cmds)
	}
	wantCmds := []string{"cmd-2", "cmd-3", "cmd-4"}
	wantCodes := []int{2, 3, 4}
	for i := range wantCmds {
		if cmds[i].Command != wantCmds[i] {
			t.Fatalf("cmds[%d].Command = %q, want %q", i, cmds[i].Command, wantCmds[i])
		}
		if cmds[i].ExitCode == nil || *cmds[i].ExitCode != wantCodes[i] {
			t.Fatalf("cmds[%d].ExitCode = %v, want %d", i, cmds[i].ExitCode, wantCodes[i])
		}
		if cmds[i].FinishedAt.Before(cmds[i].StartedAt) {
			t.Fatalf("cmds[%d] timestamps inverted: start=%v end=%v", i, cmds[i].StartedAt, cmds[i].FinishedAt)
		}
	}

	lastOut := ring.LastCommandOutput()
	if len(lastOut) > DefaultCommandOutputTailBytes {
		t.Fatalf("LastCommandOutput len = %d exceeds 32KB cap %d", len(lastOut), DefaultCommandOutputTailBytes)
	}
	if !strings.HasSuffix(lastOut, "TAIL_END") {
		t.Fatalf("LastCommandOutput missing tail suffix")
	}
	if !utf8.ValidString(lastOut) {
		t.Fatalf("LastCommandOutput produced invalid UTF-8 after 32KB truncation")
	}
	if code, ok := ring.LastExitCode(); !ok || code != 4 {
		t.Fatalf("LastExitCode = (%d, %v), want (4, true)", code, ok)
	}

	// 并发读写安全验证
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07echo ok\r\n\x1b]133;C\x07ok\r\n\x1b]133;D;0\x07"))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = ring.RecentCommands()
			_ = ring.LastCommandOutput()
			_, _ = ring.LastExitCode()
		}
	}()
	wg.Wait()
}

func TestTerminalStreamSnifferZeroAllocHotPath(t *testing.T) {
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{})
	payload := []byte(strings.Repeat("normal terminal output line without escape sequences\r\n", 16))
	allocs := testing.AllocsPerRun(200, func() {
		sniffer.Feed(payload)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocations on plain text hot path, got %.2f", allocs)
	}
}

func TestCommandHistoryRingPlainSpanZeroAllocAndUTF8Boundaries(t *testing.T) {
	ring := NewCommandHistoryRing(8)
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{})
	sniffer.SetCommandHistory(ring)

	// Start a running command and warm up the bounded 64KB activeOut backing buffer.
	sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07build\r\n\x1b]133;C\x07"))
	payload := []byte(strings.Repeat("compiling module/file.go: ok\r\n", 32))
	for i := 0; i < 80; i++ {
		sniffer.Feed(payload)
	}

	allocs := testing.AllocsPerRun(200, func() {
		sniffer.Feed(payload)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocations on CommandHistoryRing running plain-text hot path, got %.2f", allocs)
	}

	// Verify multi-byte UTF-8 split across chunks plus interleaved CSI sequences.
	sniffer.Feed([]byte("\x1b]133;D;0\x07\x1b]133;A\x07$ \x1b]133;B\x07echo ok\r\n\x1b]133;C\x07"))
	utf8Msg := []byte("prefix-\x1b[36m中文测试\x1b[0m-done\r\n")
	for _, b := range utf8Msg {
		sniffer.Feed([]byte{b})
	}
	sniffer.Feed([]byte("\x1b]133;D;0\x07"))
	if got := ring.LastCommandOutput(); got != "prefix-中文测试-done\n" {
		t.Fatalf("LastCommandOutput after byte-by-byte UTF-8 + CSI = %q, want %q", got, "prefix-中文测试-done\n")
	}
}

func TestTerminalStreamSnifferOSC7501AndOSC21337(t *testing.T) {
	t.Parallel()
	var (
		reports     []ProgramStatusReport
		queryCount  int
		replyCount  int
	)
	sniffer := NewTerminalStreamSniffer(StreamCallbacks{
		OnProgramStatus: func(rep ProgramStatusReport) {
			reports = append(reports, rep)
		},
		OnProgramStatusQuery: func() {
			queryCount++
		},
	})
	sniffer.SetProgramStatusQueryHandler(func() {
		replyCount++
	})

	stream := strings.Join([]string{
		// 1. OSC 7501 能力探针（BEL 与 ST 双终止符）
		"\x1b]7501;?\x07",
		"\x1b]7501;?\x1b\\",
		// 2. Antigravity CLI OSC 7501（分号分隔、含进度与含冒号的消息文本）
		"\x1b]7501;state=working;progress=42;app=antigravity\x07",
		"\x1b]7501;state=blocked;kind=permission;title=Approve plan;msg=Run: git push\x1b\\",
		"\x1b]7501;state=done;title=Task complete;msg=All checks passed\x07",
		"\x1b]7501;state=error;title=Sign-in failed\x07",
		"\x1b]7501;state=idle\x07",
		"\x1b]7501;state=clear\x1b\\",
		// 3. Codex OSC 7501（冒号分隔键值）
		"\x1b]7501;state=working:app=codex\x07",
		"\x1b]7501;state=clear:app=codex\x07",
		// 4. Codex / cmux OSC 21337
		"\x1b]21337;status=Working;indicator=spinner;status-color=#5f87ff;detail=Building\x07",
		"\x1b]21337;status=Waiting;indicator=alert;status-color=#ff9500;detail=Needs approval\x1b\\",
		"\x1b]21337;status=;indicator=;status-color=;detail=\x07",
	}, "")

	// 逐字节喂入验证跨分片解析
	raw := []byte(stream)
	for i := 0; i < len(raw); i++ {
		sniffer.Feed(raw[i : i+1])
	}

	if queryCount != 2 || replyCount != 2 {
		t.Fatalf("OSC 7501 probe counts = (query=%d, reply=%d), want (2, 2)", queryCount, replyCount)
	}

	want := []ProgramStatusReport{
		{Protocol: "osc7501", State: ProgramStatusWorking, RawState: "working", App: "antigravity", Progress: 42, HasProgress: true},
		{Protocol: "osc7501", State: ProgramStatusWaiting, RawState: "blocked", Kind: "permission", Title: "Approve plan", Message: "Run: git push"},
		{Protocol: "osc7501", State: ProgramStatusDone, RawState: "done", Title: "Task complete", Message: "All checks passed"},
		{Protocol: "osc7501", State: ProgramStatusError, RawState: "error", Title: "Sign-in failed"},
		{Protocol: "osc7501", State: ProgramStatusIdle, RawState: "idle"},
		{Protocol: "osc7501", State: ProgramStatusClear, RawState: "clear"},
		{Protocol: "osc7501", State: ProgramStatusWorking, RawState: "working", App: "codex"},
		{Protocol: "osc7501", State: ProgramStatusClear, RawState: "clear", App: "codex"},
		{Protocol: "osc21337", State: ProgramStatusWorking, RawState: "Working", Kind: "spinner", Title: "Working", Message: "Building"},
		{Protocol: "osc21337", State: ProgramStatusWaiting, RawState: "Waiting", Kind: "alert", Title: "Waiting", Message: "Needs approval"},
		{Protocol: "osc21337", State: ProgramStatusClear},
	}

	if len(reports) != len(want) {
		t.Fatalf("program status count = %d (%+v), want %d", len(reports), reports, len(want))
	}
	for i := range want {
		if reports[i] != want[i] {
			t.Fatalf("report[%d] = %+v, want %+v", i, reports[i], want[i])
		}
	}
	if got := reports[1].Summary(); got != "Approve plan · Run: git push" {
		t.Fatalf("Summary() = %q, want %q", got, "Approve plan · Run: git push")
	}
	if last := sniffer.LastProgramStatus(); last != want[len(want)-1] {
		t.Fatalf("LastProgramStatus() = %+v, want %+v", last, want[len(want)-1])
	}
}

func TestCommandHistoryRingLatestCommandAndHasOutput(t *testing.T) {
	t.Parallel()
	ring := NewCommandHistoryRing(4)
	if cmd, running := ring.LatestCommand(); cmd != "" || running {
		t.Fatalf("empty ring LatestCommand = (%q, %v), want (\"\", false)", cmd, running)
	}
	if ring.HasLastCommandOutput() {
		t.Fatal("empty ring HasLastCommandOutput = true, want false")
	}

	sniffer := NewTerminalStreamSniffer(StreamCallbacks{})
	sniffer.SetCommandHistory(ring)

	// Start running command (OSC 133 B -> C)
	sniffer.Feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07go test ./...\r\n\x1b]133;C\x07ok  agent_deck\r\n"))
	if cmd, running := ring.LatestCommand(); cmd != "go test ./..." || !running {
		t.Fatalf("running LatestCommand = (%q, %v), want (%q, true)", cmd, running, "go test ./...")
	}
	if !ring.HasLastCommandOutput() {
		t.Fatal("expected HasLastCommandOutput = true while output captured")
	}

	// Complete command (OSC 133 D) and return to empty prompt
	sniffer.Feed([]byte("\x1b]133;D;0\x07\x1b]133;A\x07$ \x1b]133;B\x07"))
	if cmd, running := ring.LatestCommand(); cmd != "go test ./..." || running {
		t.Fatalf("completed LatestCommand = (%q, %v), want (%q, false)", cmd, running, "go test ./...")
	}
	if !ring.HasLastCommandOutput() {
		t.Fatal("expected HasLastCommandOutput = true after command finished")
	}

	// Process exits (e.g. "exit") after OSC 133;C without sending OSC 133;D -> MarkProcessExited must clear running state
	sniffer.Feed([]byte("exit\r\n\x1b]133;C\x07"))
	if cmd, running := ring.LatestCommand(); cmd != "exit" || !running {
		t.Fatalf("pre-exit LatestCommand = (%q, %v), want (\"exit\", true)", cmd, running)
	}
	ring.MarkProcessExited(0)
	if cmd, running := ring.LatestCommand(); cmd != "exit" || running {
		t.Fatalf("post-MarkProcessExited LatestCommand = (%q, %v), want (\"exit\", false)", cmd, running)
	}
	if code, ok := ring.LastExitCode(); !ok || code != 0 {
		t.Fatalf("post-MarkProcessExited LastExitCode = (%d, %v), want (0, true)", code, ok)
	}
}
