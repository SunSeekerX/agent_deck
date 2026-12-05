package syspower

import (
	"errors"
	"testing"
)

func TestBuildAutoStartCommand(t *testing.T) {
	cases := []struct {
		name string
		exe  string
		args []string
		want string
	}{
		{
			name: "empty_exe",
			exe:  "   ",
			args: []string{"--portable"},
			want: "",
		},
		{
			name: "plain_exe_no_args",
			exe:  `C:\Users\dev\AppData\Local\Programs\agent_deck\agent_deck.exe`,
			args: nil,
			want: `"C:\Users\dev\AppData\Local\Programs\agent_deck\agent_deck.exe"`,
		},
		{
			name: "exe_with_spaces_and_flags",
			exe:  `C:\Program Files\Agent Deck\agent_deck.exe`,
			args: []string{"--portable", "--minimized", "  "},
			want: `"C:\Program Files\Agent Deck\agent_deck.exe" --portable --minimized`,
		},
		{
			name: "arg_with_spaces_and_trailing_backslash",
			exe:  `D:\apps\agent_deck.exe`,
			args: []string{"--data-dir", `D:\My Data\agent deck\`},
			want: `"D:\apps\agent_deck.exe" --data-dir "D:\My Data\agent deck\\"`,
		},
		{
			name: "arg_with_embedded_quotes_and_backslashes",
			exe:  `D:\apps\agent_deck.exe`,
			args: []string{"--note", `say \"hi\"`},
			want: `"D:\apps\agent_deck.exe" --note "say \\\"hi\\\""`,
		},
		{
			name: "exe_trailing_backslash_and_special_chars",
			exe:  `C:\Program Files\agent_deck\`,
			args: []string{"--tag", "a&b"},
			want: `"C:\Program Files\agent_deck\\" --tag "a&b"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildAutoStartCommand(tc.exe, tc.args)
			if got != tc.want {
				t.Fatalf("BuildAutoStartCommand(%q, %v) = %q, want %q", tc.exe, tc.args, got, tc.want)
			}
		})
	}
}

func TestAwakeStateMachineIdempotencyAndErrorRecovery(t *testing.T) {
	origFn := setExecutionStateFn
	t.Cleanup(func() {
		setExecutionStateFn = origFn
		resetAwakeStateForTest()
	})
	resetAwakeStateForTest()

	var calls []uintptr
	var failNext error
	setExecutionStateFn = func(flags uintptr) error {
		calls = append(calls, flags)
		if failNext != nil {
			err := failNext
			failNext = nil
			return err
		}
		return nil
	}

	// 初始未激活时调用 ClearAwake 应幂等跳过系统调用
	if err := ClearAwake(); err != nil {
		t.Fatalf("initial ClearAwake failed: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("expected 0 syscalls on initial ClearAwake, got %d", len(calls))
	}

	// 首次 SetAwake(false) 触发 ES_CONTINUOUS | ES_SYSTEM_REQUIRED
	if err := SetAwake(false); err != nil {
		t.Fatalf("SetAwake(false) failed: %v", err)
	}
	if len(calls) != 1 || calls[0] != (esContinuous|esSystemRequired) {
		t.Fatalf("unexpected calls after SetAwake(false): %x", calls)
	}
	if active, disp := IsAwake(); !active || disp {
		t.Fatalf("expected active=true keepDisplay=false, got (%v, %v)", active, disp)
	}

	// 重复 SetAwake(false) 幂等不重复系统调用
	if err := SetAwake(false); err != nil {
		t.Fatalf("repeat SetAwake(false) failed: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("expected idempotent repeat SetAwake(false) to stay at 1 call, got %d", len(calls))
	}

	// 升级至保持亮屏 SetAwake(true) 触发包含 ES_DISPLAY_REQUIRED 的调用
	if err := SetAwake(true); err != nil {
		t.Fatalf("SetAwake(true) failed: %v", err)
	}
	if len(calls) != 2 || calls[1] != (esContinuous|esSystemRequired|esDisplayRequired) {
		t.Fatalf("unexpected calls after SetAwake(true): %x", calls)
	}
	if active, disp := IsAwake(); !active || !disp {
		t.Fatalf("expected active=true keepDisplay=true, got (%v, %v)", active, disp)
	}

	// 重复 SetAwake(true) 幂等
	if err := SetAwake(true); err != nil {
		t.Fatalf("repeat SetAwake(true) failed: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected idempotent repeat SetAwake(true) to stay at 2 calls, got %d", len(calls))
	}

	// ClearAwake 失败时应保留原活跃状态，便于后续重试
	failNext = errors.New("simulated win32 error")
	if err := ClearAwake(); err == nil {
		t.Fatal("expected ClearAwake error when syscall fails")
	}
	if active, disp := IsAwake(); !active || !disp {
		t.Fatalf("failed ClearAwake must preserve state, got (%v, %v)", active, disp)
	}

	// 重试 ClearAwake 成功并清零状态
	if err := ClearAwake(); err != nil {
		t.Fatalf("retry ClearAwake failed: %v", err)
	}
	if len(calls) != 4 || calls[3] != esContinuous {
		t.Fatalf("unexpected calls after ClearAwake: %x", calls)
	}
	if active, disp := IsAwake(); active || disp {
		t.Fatalf("expected active=false keepDisplay=false after ClearAwake, got (%v, %v)", active, disp)
	}

	// 再次 ClearAwake 幂等不调用
	if err := ClearAwake(); err != nil {
		t.Fatalf("repeat ClearAwake failed: %v", err)
	}
	if len(calls) != 4 {
		t.Fatalf("expected repeat ClearAwake to stay at 4 calls, got %d", len(calls))
	}
}
