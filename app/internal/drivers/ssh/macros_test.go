package sshcore

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMacroRecorderMergeAndSplit(t *testing.T) {
	t.Parallel()
	rec := NewMacroRecorder()

	// 未启动录制时所有记录操作应被忽略
	rec.RecordText("ignored")
	rec.RecordKey("ctrl+c")
	rec.AddDelay(100)
	rec.AddWaitPattern("Opt>", 1000)
	if rec.IsRecording() || rec.StepCount() != 0 {
		t.Fatalf("expected idle recorder with 0 steps, got recording=%v count=%d", rec.IsRecording(), rec.StepCount())
	}

	rec.Start("host-prod-01")
	if !rec.IsRecording() || rec.HostID() != "host-prod-01" {
		t.Fatalf("expected active recording on host-prod-01, got recording=%v host=%q", rec.IsRecording(), rec.HostID())
	}

	// 连续文本应自动合并并在遇到 \r 时在上一步标记 AutoEnter
	rec.RecordText("l")
	rec.RecordText("s")
	rec.RecordText(" -la")
	if rec.StepCount() != 1 {
		t.Fatalf("expected 1 merged step, got %d", rec.StepCount())
	}
	rec.RecordText("\r")
	if rec.StepCount() != 1 {
		t.Fatalf("expected Enter to mark AutoEnter on previous step, got count=%d", rec.StepCount())
	}

	// 多行文本自动按 \r\n / \n 切分，末尾未换行保持 AutoEnter=false
	rec.RecordText("cd /var/log\r\ntail -n 20 app.log\npwd")
	rec.RecordText("\n")
	// 前一步已封口，再次独立回车记录为 send_key: enter
	rec.RecordText("\r")
	rec.RecordKey("ctrl+c")
	rec.RecordKey("tab")
	rec.AddWaitPattern("Opt>", 5000)
	rec.AddDelay(250)

	steps := rec.Stop()
	if rec.IsRecording() {
		t.Fatalf("expected IsRecording()==false after Stop")
	}
	if again := rec.Stop(); again != nil {
		t.Fatalf("expected second Stop() to return nil, got %+v", again)
	}

	want := []MacroStep{
		{Type: MacroStepSendText, Value: "ls -la", AutoEnter: true},
		{Type: MacroStepSendText, Value: "cd /var/log", AutoEnter: true},
		{Type: MacroStepSendText, Value: "tail -n 20 app.log", AutoEnter: true},
		{Type: MacroStepSendText, Value: "pwd", AutoEnter: true},
		{Type: MacroStepSendKey, Value: "enter"},
		{Type: MacroStepSendKey, Value: "ctrl+c"},
		{Type: MacroStepSendKey, Value: "tab"},
		{Type: MacroStepWaitPattern, Value: "Opt>", TimeoutMs: 5000},
		{Type: MacroStepDelay, DelayMs: 250},
	}
	if len(steps) != len(want) {
		t.Fatalf("step count mismatch: got %d (%+v), want %d", len(steps), steps, len(want))
	}
	for i := range want {
		if steps[i] != want[i] {
			t.Fatalf("step[%d] mismatch: got %+v, want %+v", i, steps[i], want[i])
		}
	}
}

func TestMacroRecorderConcurrentSafety(t *testing.T) {
	t.Parallel()
	rec := NewMacroRecorder()
	rec.Start("host-race")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				rec.RecordText("a")
				_ = rec.StepCount()
				_ = rec.IsRecording()
			}
			rec.RecordKey("ctrl+c")
		}()
	}
	wg.Wait()

	steps := rec.Stop()
	if len(steps) == 0 {
		t.Fatalf("expected recorded steps from concurrent writers")
	}
}

func TestMacroKeyBytesMapping(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		want []byte
	}{
		{"enter", []byte{'\r'}},
		{"Return", []byte{'\r'}},
		{"tab", []byte{'\t'}},
		{"ctrl+c", []byte{0x03}},
		{"CTRL-C", []byte{0x03}},
		{"ctrl+d", []byte{0x04}},
		{"ctrl+z", []byte{0x1a}},
		{"esc", []byte{0x1b}},
		{"Escape", []byte{0x1b}},
		{"up", []byte("\x1b[A")},
		{"down", []byte("\x1b[B")},
		{"right", []byte("\x1b[C")},
		{"left", []byte("\x1b[D")},
		{"backspace", []byte{0x7f}},
		{"delete", []byte("\x1b[3~")},
		{"unknown_xyz", nil},
	}
	for _, tc := range cases {
		got := MacroKeyBytes(tc.name)
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("MacroKeyBytes(%q) = %x, want %x", tc.name, got, tc.want)
		}
	}
}

func TestRunMacroExpectBastionFlow(t *testing.T) {
	t.Parallel()
	var (
		mu       sync.Mutex
		screen   = "JumpServer Bastion\nOpt> "
		sent     bytes.Buffer
		stepLogs []int
	)

	sendFn := func(p []byte) error {
		mu.Lock()
		sent.Write(p)
		cmd := string(p)
		mu.Unlock()

		// 异步模拟远端延迟回显，检验轮询与基线增量匹配
		go func(input string) {
			time.Sleep(45 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case input == "2\r":
				screen += "2\nConnecting to prod-02...\nroot@prod-02:~# "
			case input == "uptime\r":
				screen += "uptime\n 12:00:01 up 30 days, load average: 0.12, 0.10, 0.08\nroot@prod-02:~# "
			}
		}(cmd)
		return nil
	}

	screenTailFn := func() string {
		mu.Lock()
		defer mu.Unlock()
		return screen
	}

	steps := []MacroStep{
		{Type: MacroStepWaitPattern, Value: `Opt>\s*$`, TimeoutMs: 2000},
		{Type: MacroStepSendText, Value: "2", AutoEnter: true},
		{Type: MacroStepDelay, DelayMs: 20},
		{Type: MacroStepWaitPattern, Value: `root@prod-02:.*#\s*$`, TimeoutMs: 2000},
		{Type: MacroStepSendKey, Value: "ctrl+l"},
		{Type: MacroStepSendText, Value: "uptime", AutoEnter: true},
		// 再次等待相同的提示符，验证不会误命中发送前的旧提示符
		{Type: MacroStepWaitPattern, Value: `root@prod-02:~#\s*$`, TimeoutMs: 2000},
	}

	runner := &MacroRunner{PollInterval: 20 * time.Millisecond, DefaultTimeout: 2 * time.Second}
	err := runner.Run(context.Background(), steps, sendFn, screenTailFn, func(idx int, total int, step MacroStep) {
		if total != len(steps) {
			t.Errorf("unexpected total=%d, want %d", total, len(steps))
		}
		stepLogs = append(stepLogs, idx)
	})
	if err != nil {
		t.Fatalf("RunMacro failed: %v", err)
	}
	if len(stepLogs) != len(steps) {
		t.Fatalf("expected %d onStep callbacks, got %d", len(steps), len(stepLogs))
	}
	if !strings.Contains(screenTailFn(), "load average:") {
		t.Fatalf("expected second prompt wait to wait for new command output, got screen=%q", screenTailFn())
	}

	mu.Lock()
	gotSent := sent.Bytes()
	mu.Unlock()
	wantSent := []byte("2\r\x0cuptime\r")
	if !bytes.Equal(gotSent, wantSent) {
		t.Fatalf("sent bytes mismatch: got %q, want %q", string(gotSent), string(wantSent))
	}
}

func TestRunMacroTimeoutCancelAndValidation(t *testing.T) {
	t.Parallel()
	// 1. 等待模式超时应返回含 DeadlineExceeded 的错误
	err := RunMacro(
		context.Background(),
		[]MacroStep{{Type: MacroStepWaitPattern, Value: "NEVER_MATCHES", TimeoutMs: 180}},
		func([]byte) error { return nil },
		func() string { return "still running..." },
		nil,
	)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded error on wait timeout, got %v", err)
	}

	// 2. 上下文取消应迅速中断 wait_pattern 与 delay_ms
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err = RunMacro(
		ctx,
		[]MacroStep{{Type: MacroStepWaitPattern, Value: "NEVER", TimeoutMs: 5000}},
		func([]byte) error { return nil },
		func() string { return "waiting..." },
		nil,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("cancel took too long: %v", elapsed)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel2()
	}()
	err = RunMacro(ctx2, []MacroStep{{Type: MacroStepDelay, DelayMs: 5000}}, nil, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during delay, got %v", err)
	}

	// 3. 非法正则与未知按键校验
	if err := RunMacro(context.Background(), []MacroStep{{Type: MacroStepWaitPattern, Value: "[unclosed"}}, nil, func() string { return "" }, nil); err == nil {
		t.Fatalf("expected error for invalid wait regex")
	}
	if err := RunMacro(context.Background(), []MacroStep{{Type: MacroStepSendKey, Value: "bad_key_name"}}, func([]byte) error { return nil }, nil, nil); err == nil {
		t.Fatalf("expected error for unknown macro key")
	}
}

func TestDefaultSampleMacros(t *testing.T) {
	t.Parallel()
	samples := DefaultSampleMacros()
	if len(samples) < 2 {
		t.Fatalf("expected at least 2 sample macros, got %d", len(samples))
	}
	seenIDs := make(map[string]bool)
	hasBastion := false
	hasSudo := false
	for _, m := range samples {
		if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Name) == "" || len(m.Steps) == 0 {
			t.Fatalf("invalid sample macro: %+v", m)
		}
		if seenIDs[m.ID] {
			t.Fatalf("duplicate sample macro id: %q", m.ID)
		}
		seenIDs[m.ID] = true
		if strings.Contains(strings.ToLower(m.Name), "opt>") || strings.Contains(strings.ToLower(m.Category), "bastion") {
			hasBastion = true
		}
		for _, st := range m.Steps {
			if st.Type == MacroStepSendText && strings.Contains(st.Value, "sudo su -") {
				hasSudo = true
			}
			if st.Type == MacroStepWaitPattern {
				if _, err := regexp.Compile(st.Value); err != nil {
					t.Fatalf("sample macro %q has invalid regex %q: %v", m.ID, st.Value, err)
				}
			}
		}
	}
	if !hasBastion || !hasSudo {
		t.Fatalf("expected sample macros to include bastion Opt> and sudo su - examples")
	}
}
