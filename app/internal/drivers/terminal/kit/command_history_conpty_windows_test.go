//go:build windows

package termkit

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestSeedFileWindowsCurrentUserACL 验证 Windows 下历史种子目录与文件已收紧为仅当前用户可访问的受保护 DACL（P1-9）。
func TestSeedFileWindowsCurrentUserACL(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	seedPath, _, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "acl-pane", []string{"git status"})
	if err != nil || seedPath == "" {
		t.Fatalf("WriteShellHistorySeedFile: path=%q err=%v", seedPath, err)
	}

	sd, err := windows.GetNamedSecurityInfo(
		seedPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	sddl := sd.String()
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		t.Fatalf("OpenCurrentProcessToken: %v", err)
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	userSID := tu.User.Sid.String()
	if !strings.Contains(sddl, "D:P") {
		t.Fatalf("seed file DACL must be protected (D:P), got SDDL=%q", sddl)
	}
	if !strings.Contains(sddl, userSID) {
		t.Fatalf("seed file DACL missing current user SID %s, got SDDL=%q", userSID, sddl)
	}
	for _, forbidden := range []string{";;;WD)", ";;;BU)", ";;;AU)"} {
		if strings.Contains(sddl, forbidden) {
			t.Fatalf("seed file DACL unexpectedly grants %s: %q", forbidden, sddl)
		}
	}
}

type conptyTestHarness struct {
	cp      *ConPTY
	proc    windows.Handle
	mu      sync.Mutex
	rawOut  bytes.Buffer
	prompts int
	ring    *CommandHistoryRing
	sniffer *TerminalStreamSniffer
	done    chan struct{}
}

func startConPTYHarness(t *testing.T, exe string, args []string, dir string, env []string) *conptyTestHarness {
	t.Helper()
	cp, err := OpenConPTY(120, 32)
	if err != nil {
		t.Fatalf("OpenConPTY: %v", err)
	}
	argv := append([]string{exe}, args...)
	_, proc, err := cp.Spawn(exe, argv, dir, env)
	if err != nil {
		_ = cp.Close()
		t.Fatalf("ConPTY Spawn %s: %v", exe, err)
	}
	h := &conptyTestHarness{
		cp:   cp,
		proc: proc,
		ring: NewCommandHistoryRing(DefaultCommandHistoryLimit),
		done: make(chan struct{}),
	}
	h.sniffer = NewTerminalStreamSniffer(StreamCallbacks{
		OnCommandStart: func() {
			h.mu.Lock()
			h.prompts++
			h.mu.Unlock()
		},
	})
	h.sniffer.SetCommandHistory(h.ring)

	go func() {
		defer close(h.done)
		buf := make([]byte, 8192)
		var tail []byte
		for {
			n, rerr := cp.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				h.sniffer.Feed(chunk)
				h.mu.Lock()
				h.rawOut.Write(chunk)
				h.mu.Unlock()

				// 应答 ConPTY / MSYS2 常见终端能力探针（DA1 / CPR），防止无 UI 宿主的子进程等待应答阻塞
				combined := append(tail, chunk...)
				if bytes.Contains(combined, []byte("\x1b[6n")) {
					_, _ = cp.Write([]byte("\x1b[1;1R"))
				}
				if bytes.Contains(combined, []byte("\x1b[c")) || bytes.Contains(combined, []byte("\x1b[0c")) {
					_, _ = cp.Write([]byte("\x1b[?62;c"))
				}
				if len(combined) > 8 {
					tail = append(tail[:0], combined[len(combined)-8:]...)
				} else {
					tail = append(tail[:0], combined...)
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	t.Cleanup(func() {
		_ = windows.TerminateProcess(proc, 0)
		_ = cp.Close()
		_, _ = windows.WaitForSingleObject(proc, 3000)
		_ = windows.CloseHandle(proc)
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
		}
	})
	return h
}

func (h *conptyTestHarness) waitPrompts(target int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		p := h.prompts
		h.mu.Unlock()
		if p >= target {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func (h *conptyTestHarness) waitOutputContains(substr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		ok := strings.Contains(h.rawOut.String(), substr)
		h.mu.Unlock()
		if ok {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func (h *conptyTestHarness) outputString() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rawOut.String()
}

func (h *conptyTestHarness) send(s string) error {
	_, err := h.cp.Write([]byte(s))
	return err
}

func (h *conptyTestHarness) waitExit(timeout time.Duration) bool {
	res, _ := windows.WaitForSingleObject(h.proc, uint32(timeout.Milliseconds()))
	return res == windows.WAIT_OBJECT_0
}

func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for k := range overrides {
		seen[strings.ToUpper(k)] = true
	}
	for _, kv := range base {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			if seen[strings.ToUpper(kv[:idx])] {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

// withIsolatedPSHistory 在不修改 shell_integration 初始化脚本的前提下，通过薄包装脚本先绑定隔离 PSReadLine 历史文件，
// 再原样点源执行 PrepareShellIntegration 生成的初始化脚本，绝不触碰用户真实的 ConsoleHost_history.txt。
func withIsolatedPSHistory(t *testing.T, tmp string, args []string, style, histPath string) []string {
	t.Helper()
	out := append([]string(nil), args...)
	for i := 0; i < len(out)-1; i++ {
		if strings.EqualFold(out[i], "-File") {
			origScript := out[i+1]
			wrapperPath := filepath.Join(tmp, "isolated_wrapper_"+style+".ps1")
			body := strings.Join([]string{
				"Import-Module PSReadLine -ErrorAction SilentlyContinue",
				"Set-PSReadLineOption -HistorySaveStyle " + style + " -HistorySavePath '" + strings.ReplaceAll(histPath, "'", "''") + "'",
				". '" + strings.ReplaceAll(origScript, "'", "''") + "'",
			}, "\r\n")
			if err := os.WriteFile(wrapperPath, []byte(body), 0o600); err != nil {
				t.Fatalf("write isolated wrapper: %v", err)
			}
			out[i+1] = wrapperPath
			return out
		}
	}
	t.Fatalf("expected -File in PowerShell integration args, got %#v", args)
	return out
}

// TestConPTYPowerShellRealInteractiveHistoryZeroPollution 在真实 Windows ConPTY 中对 PowerShell 7 与 5.1 执行完整交互回归：
// 验证 ↑ 优先命中本窗口种子、前导空格隐私隐藏与 Ctrl+C 绝不进环、真实新命令正常落盘且绝不重复、未执行种子零污染隔离全局历史文件（P1-4, P1-6, P1-9）。
func TestConPTYPowerShellRealInteractiveHistoryZeroPollution(t *testing.T) {
	var shells []string
	for _, cand := range []string{"pwsh.exe", "powershell.exe"} {
		if exe, err := exec.LookPath(cand); err == nil {
			shells = append(shells, exe)
		}
	}
	if len(shells) == 0 {
		t.Skip("no PowerShell executable found")
	}

	for _, shellExe := range shells {
		shellName := filepath.Base(shellExe)
		t.Run(shellName+"_UpArrowAndPrivacy", func(t *testing.T) {
			tmp := t.TempDir()
			histPath := filepath.Join(tmp, "isolated_consolehost_history.txt")
			if err := os.WriteFile(histPath, []byte("echo existing_global_entry\r\n"), 0o600); err != nil {
				t.Fatalf("write histPath: %v", err)
			}

			plan := PrepareShellIntegration("pwsh", false, shellExe, []string{"-NoLogo", "-NoProfile"}, tmp, true)
			if !plan.Injected {
				t.Fatalf("expected Injected=true")
			}
			args := withIsolatedPSHistory(t, tmp, plan.Args, "SaveIncrementally", histPath)

			seedCmds := []string{"echo seed_alpha_91", "echo seed_beta_92"}
			seedPath, seedEnv, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "conpty-"+shellName, seedCmds)
			if err != nil {
				t.Fatalf("WriteShellHistorySeedFile: %v", err)
			}
			overrides := map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}
			for k, v := range seedEnv {
				overrides[k] = v
			}

			h := startConPTYHarness(t, plan.Program, args, tmp, mergeEnv(os.Environ(), overrides))
			if !h.waitPrompts(1, 15*time.Second) {
				t.Fatalf("%s did not reach initial prompt\nout=%q", shellName, h.outputString())
			}
			// 1. 按 ↑ 召回本窗口最新种子 echo seed_beta_92 并回车执行
			time.Sleep(150 * time.Millisecond)
			_ = h.send("\x1b[A")
			time.Sleep(150 * time.Millisecond)
			_ = h.send("\r")
			if !h.waitPrompts(2, 10*time.Second) {
				t.Fatalf("%s did not complete UpArrow seeded command\nout=%q", shellName, h.outputString())
			}
			if !h.waitOutputContains("seed_beta_92", 2*time.Second) {
				t.Fatalf("%s UpArrow did not recall/run seed_beta_92\nout=%q", shellName, h.outputString())
			}

			// 2. 前导空格隐私命令（必须执行但不进 CommandHistoryRing 且不进全局历史）
			_ = h.send(" echo leading_space_hidden_93\r")
			if !h.waitPrompts(3, 10*time.Second) {
				t.Fatalf("%s did not complete leading-space command", shellName)
			}

			// 3. Ctrl+C 取消未执行输入（绝不得进入 CommandHistoryRing）
			_ = h.send("echo aborted_ctrlc_94")
			time.Sleep(120 * time.Millisecond)
			_ = h.send("\x03")
			if !h.waitPrompts(4, 10*time.Second) {
				t.Fatalf("%s did not recover after Ctrl+C", shellName)
			}

			// 4. 真实新命令（进入 CommandHistoryRing 且精准落盘 1 次到隔离全局历史）
			_ = h.send("echo genuine_ps_cmd_95\r")
			if !h.waitPrompts(5, 10*time.Second) {
				t.Fatalf("%s did not complete genuine command", shellName)
			}

			// 5. 正常退出
			_ = h.send("exit\r")
			if !h.waitExit(8 * time.Second) {
				t.Fatalf("%s did not exit cleanly", shellName)
			}

			if _, statErr := os.Stat(seedPath); !os.IsNotExist(statErr) {
				t.Fatalf("%s seed file still exists after session: %v", shellName, statErr)
			}

			captured := h.ring.ExportSafeCommands(32)
			joinedCap := strings.Join(captured, "\n")
			if strings.Contains(joinedCap, "leading_space_hidden_93") {
				t.Fatalf("%s CommandHistoryRing leaked leading-space command: %#v", shellName, captured)
			}
			if strings.Contains(joinedCap, "aborted_ctrlc_94") || strings.Contains(joinedCap, "^C") {
				t.Fatalf("%s CommandHistoryRing leaked Ctrl+C command: %#v", shellName, captured)
			}
			if !strings.Contains(joinedCap, "echo genuine_ps_cmd_95") {
				t.Fatalf("%s CommandHistoryRing missing genuine command: %#v", shellName, captured)
			}

			rawHist, err := os.ReadFile(histPath)
			if err != nil {
				t.Fatalf("read isolated histPath: %v", err)
			}
			histText := string(rawHist)
			if strings.Contains(histText, "seed_alpha_91") {
				t.Fatalf("%s POLLUTED isolated global history with unexecuted seed_alpha_91:\n%s", shellName, histText)
			}
			if strings.Contains(histText, "leading_space_hidden_93") {
				t.Fatalf("%s leaked leading-space command into isolated global history:\n%s", shellName, histText)
			}
			if !strings.Contains(histText, "echo existing_global_entry") {
				t.Fatalf("%s lost pre-existing global history:\n%s", shellName, histText)
			}
			if cnt := strings.Count(histText, "echo genuine_ps_cmd_95"); cnt != 1 {
				t.Fatalf("%s genuine command count in isolated global history = %d, want 1:\n%s", shellName, cnt, histText)
			}
		})

		t.Run(shellName+"_DirectTypeNoDuplicateAndZeroPollution", func(t *testing.T) {
			tmp := t.TempDir()
			histPath := filepath.Join(tmp, "isolated_direct_history.txt")
			if err := os.WriteFile(histPath, []byte("echo existing_global_2\r\n"), 0o600); err != nil {
				t.Fatalf("write histPath: %v", err)
			}

			plan := PrepareShellIntegration("pwsh", false, shellExe, []string{"-NoLogo", "-NoProfile"}, tmp, true)
			args := withIsolatedPSHistory(t, tmp, plan.Args, "SaveIncrementally", histPath)
			seedPath, seedEnv, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "conpty-direct-"+shellName, []string{"echo never_pollute_1", "echo never_pollute_2"})
			if err != nil {
				t.Fatalf("WriteShellHistorySeedFile: %v", err)
			}
			overrides := map[string]string{"TERM": "xterm-256color"}
			for k, v := range seedEnv {
				overrides[k] = v
			}
			h := startConPTYHarness(t, plan.Program, args, tmp, mergeEnv(os.Environ(), overrides))
			if !h.waitPrompts(1, 15*time.Second) {
				t.Fatalf("%s did not reach prompt", shellName)
			}
			_ = h.send("echo direct_first_96\r")
			if !h.waitPrompts(2, 10*time.Second) {
				t.Fatalf("%s did not complete direct_first_96", shellName)
			}
			_ = h.send("echo direct_second_97\r")
			if !h.waitPrompts(3, 10*time.Second) {
				t.Fatalf("%s did not complete direct_second_97", shellName)
			}
			_ = h.send("exit\r")
			if !h.waitExit(8 * time.Second) {
				t.Fatalf("%s did not exit cleanly", shellName)
			}
			if _, statErr := os.Stat(seedPath); !os.IsNotExist(statErr) {
				t.Fatalf("%s seed file leaked: %v", shellName, statErr)
			}
			rawHist, err := os.ReadFile(histPath)
			if err != nil {
				t.Fatalf("read histPath: %v", err)
			}
			histText := string(rawHist)
			if strings.Contains(histText, "never_pollute_") {
				t.Fatalf("%s POLLUTED isolated global history with seeds:\n%s", shellName, histText)
			}
			if cnt := strings.Count(histText, "echo direct_first_96"); cnt != 1 {
				t.Fatalf("%s direct_first_96 count = %d, want 1:\n%s", shellName, cnt, histText)
			}
			if cnt := strings.Count(histText, "echo direct_second_97"); cnt != 1 {
				t.Fatalf("%s direct_second_97 count = %d, want 1:\n%s", shellName, cnt, histText)
			}
		})

		t.Run(shellName+"_SaveAtExitZeroPollution", func(t *testing.T) {
			tmp := t.TempDir()
			histPath := filepath.Join(tmp, "isolated_saveatexit_history.txt")
			if err := os.WriteFile(histPath, []byte("echo existing_saveatexit\r\n"), 0o600); err != nil {
				t.Fatalf("write histPath: %v", err)
			}
			plan := PrepareShellIntegration("pwsh", false, shellExe, []string{"-NoLogo", "-NoProfile"}, tmp, true)
			args := withIsolatedPSHistory(t, tmp, plan.Args, "SaveAtExit", histPath)
			_, seedEnv, err := WriteShellHistorySeedFile(tmp, "pwsh", false, "conpty-atexit-"+shellName, []string{"echo atexit_seed_1", "echo atexit_seed_2"})
			if err != nil {
				t.Fatalf("WriteShellHistorySeedFile: %v", err)
			}
			overrides := map[string]string{"TERM": "xterm-256color"}
			for k, v := range seedEnv {
				overrides[k] = v
			}
			h := startConPTYHarness(t, plan.Program, args, tmp, mergeEnv(os.Environ(), overrides))
			if !h.waitPrompts(1, 15*time.Second) {
				t.Fatalf("%s SaveAtExit did not reach prompt", shellName)
			}
			_ = h.send("echo atexit_real_98\r")
			if !h.waitPrompts(2, 10*time.Second) {
				t.Fatalf("%s SaveAtExit did not complete command", shellName)
			}
			_ = h.send("exit\r")
			if !h.waitExit(8 * time.Second) {
				t.Fatalf("%s SaveAtExit did not exit cleanly", shellName)
			}
			rawHist, err := os.ReadFile(histPath)
			if err != nil {
				t.Fatalf("read SaveAtExit histPath: %v", err)
			}
			histText := string(rawHist)
			if strings.Contains(histText, "atexit_seed_") {
				t.Fatalf("%s SaveAtExit polluted global history with seeds:\n%s", shellName, histText)
			}
			if cnt := strings.Count(histText, "echo atexit_real_98"); cnt != 1 {
				t.Fatalf("%s SaveAtExit real command count = %d, want 1:\n%s", shellName, cnt, histText)
			}
		})
	}
}

// TestConPTYGitBashRealInteractivePrivacyAndZeroPollution 在真实 Git Bash ConPTY 中验证前导空格、Ctrl+C 取消与种子零污染（P1-6, P1-9）。
func TestConPTYGitBashRealInteractivePrivacyAndZeroPollution(t *testing.T) {
	bashExe := ""
	for _, cand := range []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
	} {
		if _, err := os.Stat(cand); err == nil {
			bashExe = cand
			break
		}
	}
	if bashExe == "" {
		t.Skip("Git Bash not found")
	}

	tmp := t.TempDir()
	isoHome := filepath.Join(tmp, "home")
	if err := os.MkdirAll(isoHome, 0o700); err != nil {
		t.Fatalf("mkdir isoHome: %v", err)
	}
	histFile := filepath.Join(isoHome, ".bash_history")
	if err := os.WriteFile(histFile, []byte("echo bash_global_existing\n"), 0o600); err != nil {
		t.Fatalf("write histFile: %v", err)
	}

	plan := PrepareShellIntegration("bash", false, bashExe, []string{"--login", "-i"}, tmp, true)
	if !plan.Injected {
		t.Fatalf("expected Git Bash Injected=true")
	}
	seedPath, seedEnv, err := WriteShellHistorySeedFile(tmp, "bash", false, "conpty-gitbash", []string{"echo bash_seed_alpha", "echo bash_seed_beta"})
	if err != nil {
		t.Fatalf("WriteShellHistorySeedFile: %v", err)
	}

	overrides := map[string]string{
		"HOME":        isoHome,
		"HISTFILE":    histFile,
		"HISTCONTROL": "ignorespace",
		"TERM":        "xterm-256color",
	}
	for k, v := range seedEnv {
		overrides[k] = v
	}

	h := startConPTYHarness(t, plan.Program, plan.Args, tmp, mergeEnv(os.Environ(), overrides))
	if !h.waitPrompts(1, 15*time.Second) {
		t.Fatalf("Git Bash did not reach prompt\nout=%q", h.outputString())
	}

	// 1. 前导空格隐私命令 -> 绝不进入 CommandHistoryRing
	_ = h.send(" echo bash_leading_hidden\r")
	if !h.waitPrompts(2, 10*time.Second) {
		t.Fatalf("Git Bash did not complete leading-space command")
	}
	// 2. Ctrl+C 取消未执行输入 -> 绝不进入 CommandHistoryRing（零 ^C 残留）
	_ = h.send("echo bash_cancel_ctrlc")
	time.Sleep(120 * time.Millisecond)
	_ = h.send("\x03")
	if !h.waitPrompts(3, 10*time.Second) {
		t.Fatalf("Git Bash did not recover from Ctrl+C")
	}
	// 3. 真实普通命令 -> 必须捕获
	_ = h.send("echo bash_real_ok\r")
	if !h.waitPrompts(4, 10*time.Second) {
		t.Fatalf("Git Bash did not complete bash_real_ok")
	}
	_ = h.send("exit\r")
	if !h.waitExit(8 * time.Second) {
		t.Fatalf("Git Bash did not exit cleanly")
	}

	if _, statErr := os.Stat(seedPath); !os.IsNotExist(statErr) {
		t.Fatalf("Git Bash seed file not removed: %v", statErr)
	}
	captured := h.ring.ExportSafeCommands(32)
	joined := strings.Join(captured, "\n")
	if strings.Contains(joined, "bash_leading_hidden") {
		t.Fatalf("Git Bash CommandHistoryRing leaked leading-space command: %#v", captured)
	}
	if strings.Contains(joined, "bash_cancel_ctrlc") || strings.Contains(joined, "^C") {
		t.Fatalf("Git Bash CommandHistoryRing leaked Ctrl+C input: %#v", captured)
	}
	if !strings.Contains(joined, "echo bash_real_ok") {
		t.Fatalf("Git Bash CommandHistoryRing missing bash_real_ok: %#v", captured)
	}
	rawHist, err := os.ReadFile(histFile)
	if err != nil {
		t.Fatalf("read bash histFile: %v", err)
	}
	if strings.Contains(string(rawHist), "bash_seed_") {
		t.Fatalf("Git Bash polluted global histFile with seeds:\n%s", string(rawHist))
	}
}

// TestConPTYWSLZshRealChineseAndOverwriteMode 在真实 WSL Zsh ConPTY 中验证：
// 1) 中文种子（echo 七号）回注后按 ↑ 不产生 <e4><b8> 乱码且可执行；
// 2) 覆盖保存模式（关闭 APPEND_HISTORY / INC_APPEND_HISTORY / SHARE_HISTORY）下退出零污染隔离全局 HISTFILE（P1-5, P2-13）。
func TestConPTYWSLZshRealChineseAndOverwriteMode(t *testing.T) {
	wslExe, err := exec.LookPath("wsl.exe")
	if err != nil {
		t.Skip("wsl.exe not found")
	}
	// 检查默认 WSL 发行版是否存在 zsh
	chk := exec.Command(wslExe, "-e", "/bin/sh", "-c", "command -v zsh")
	zshPathBytes, err := chk.Output()
	zshPath := strings.TrimSpace(string(zshPathBytes))
	if err != nil || zshPath == "" {
		t.Skip("zsh not installed in default WSL distro")
	}

	tmp := t.TempDir()
	zdotWin := filepath.Join(tmp, "zdot")
	if err := os.MkdirAll(zdotWin, 0o700); err != nil {
		t.Fatalf("mkdir zdotWin: %v", err)
	}
	histWin := filepath.Join(tmp, "zsh_global_hist")
	if err := os.WriteFile(histWin, []byte("echo zsh_existing_global\n"), 0o600); err != nil {
		t.Fatalf("write histWin: %v", err)
	}
	// .zshrc 显式配置为覆盖保存模式（全部关闭 append/inc_append/share），并指向隔离 HISTFILE
	zshrc := "export HISTFILE=\"$AD_TEST_HIST\"\nHISTSIZE=500\nSAVEHIST=500\nunsetopt APPEND_HISTORY INC_APPEND_HISTORY INC_APPEND_HISTORY_TIME SHARE_HISTORY EXTENDED_HISTORY\n"
	if err := os.WriteFile(filepath.Join(zdotWin, ".zshrc"), []byte(zshrc), 0o600); err != nil {
		t.Fatalf("write .zshrc: %v", err)
	}

	plan := PrepareShellIntegration("wsl", true, wslExe, nil, tmp, true)
	if !plan.Injected {
		t.Fatalf("expected WSL Injected=true")
	}
	seedPath, seedEnv, err := WriteShellHistorySeedFile(tmp, "zsh", true, "conpty-wsl-zsh", []string{"echo zsh_seed_unrun_1", "echo 七号"})
	if err != nil {
		t.Fatalf("WriteShellHistorySeedFile: %v", err)
	}

	overrides := map[string]string{
		"SHELL":                        zshPath,
		"ZDOTDIR":                      zdotWin,
		"AD_TEST_HIST":                 histWin,
		"AGENT_DECK_SHELL_INTEGRATION": "1",
		"AGENT_DECK_HIST_SEED":         seedEnv["AGENT_DECK_HIST_SEED"],
		"WSLENV":                       "SHELL/u:ZDOTDIR/p:AD_TEST_HIST/p:AGENT_DECK_HIST_SEED/p:AGENT_DECK_SHELL_INTEGRATION/u",
		"TERM":                         "xterm-256color",
		"LANG":                         "C.UTF-8",
	}

	h := startConPTYHarness(t, plan.Program, plan.Args, tmp, mergeEnv(os.Environ(), overrides))
	if !h.waitPrompts(1, 20*time.Second) {
		t.Fatalf("WSL Zsh did not reach prompt\nout=%q", h.outputString())
	}

	// 1. 按 ↑ 召回中文种子 "echo 七号" 并回车执行，校验输出含真实 "七号" 且不含 <e4><b8> 乱码
	time.Sleep(150 * time.Millisecond)
	_ = h.send("\x1b[A")
	time.Sleep(150 * time.Millisecond)
	_ = h.send("\r")
	if !h.waitPrompts(2, 10*time.Second) {
		t.Fatalf("WSL Zsh did not complete UpArrow Chinese seed\nout=%q", h.outputString())
	}
	if !h.waitOutputContains("七号", 2*time.Second) {
		t.Fatalf("WSL Zsh UpArrow Chinese seed failed to output 七号\nout=%q", h.outputString())
	}
	if strings.Contains(h.outputString(), "<e4><b8>") {
		t.Fatalf("WSL Zsh Chinese seed corrupted into metafy bytes:\nout=%q", h.outputString())
	}

	// 2. 执行一条真实新命令后正常退出
	_ = h.send("echo zsh_real_new_cmd\r")
	if !h.waitPrompts(3, 10*time.Second) {
		t.Fatalf("WSL Zsh did not complete zsh_real_new_cmd")
	}
	_ = h.send("exit\r")
	if !h.waitExit(8 * time.Second) {
		t.Fatalf("WSL Zsh did not exit cleanly")
	}

	if _, statErr := os.Stat(seedPath); !os.IsNotExist(statErr) {
		t.Fatalf("WSL Zsh seed file not removed: %v", statErr)
	}
	rawHist, err := os.ReadFile(histWin)
	if err != nil {
		t.Fatalf("read isolated zsh histWin: %v", err)
	}
	histText := string(rawHist)
	if strings.Contains(histText, "zsh_seed_unrun_1") {
		t.Fatalf("WSL Zsh overwrite mode POLLUTED global HISTFILE with unrun seed:\n%s", histText)
	}
	if !strings.Contains(histText, "zsh_existing_global") {
		t.Fatalf("WSL Zsh lost existing global history:\n%s", histText)
	}
	if !strings.Contains(histText, "echo zsh_real_new_cmd") {
		t.Fatalf("WSL Zsh failed to persist genuine new command:\n%s", histText)
	}
}

// TestConPTYCMDRealSetPAndCursorEdit 在真实 Windows cmd.exe ConPTY 中挂载 CmdLineInputTracker 验证：
// 1) 中间光标插入 ac + Left + b -> 精准捕获 abc；
// 2) set /p 交互提示符下输入的私密回答绝不作为历史命令捕获（P2-11, P2-12）。
func TestConPTYCMDRealSetPAndCursorEdit(t *testing.T) {
	cmdExe, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Skip("cmd.exe not found")
	}
	tmp := t.TempDir()
	cp, err := OpenConPTY(120, 32)
	if err != nil {
		t.Fatalf("OpenConPTY cmd: %v", err)
	}
	_, proc, err := cp.Spawn(cmdExe, []string{cmdExe, "/K"}, tmp, os.Environ())
	if err != nil {
		_ = cp.Close()
		t.Fatalf("Spawn cmd.exe: %v", err)
	}
	var mu sync.Mutex
	var raw bytes.Buffer
	tracker := &CmdLineInputTracker{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, rerr := cp.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				mu.Lock()
				raw.Write(chunk)
				tracker.NoteOutput(chunk)
				mu.Unlock()
			}
			if rerr != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = windows.TerminateProcess(proc, 0)
		_ = cp.Close()
		_, _ = windows.WaitForSingleObject(proc, 3000)
		_ = windows.CloseHandle(proc)
		<-done
	})

	waitFor := func(sub string, timeout time.Duration) bool {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			mu.Lock()
			ok := strings.Contains(raw.String(), sub)
			mu.Unlock()
			if ok {
				return true
			}
			time.Sleep(25 * time.Millisecond)
		}
		return false
	}

	if !waitFor(">", 10*time.Second) {
		t.Fatalf("cmd.exe did not show initial prompt")
	}
	time.Sleep(150 * time.Millisecond)

	// 1. 中间光标插入：输入 "echo ac" + Left + "b" + Enter -> 实际执行 "echo abc"，tracker 也必须精确捕获 "echo abc"
	input1 := []byte("echo ac\x1b[Db\r")
	mu.Lock()
	cmds1 := tracker.Feed(input1)
	mu.Unlock()
	_, _ = cp.Write(input1)
	if !waitFor("abc", 5*time.Second) {
		t.Fatalf("cmd.exe did not execute edited command echo abc")
	}
	if len(cmds1) != 1 || cmds1[0] != "echo abc" {
		t.Fatalf("CMD tracker cursor edit captured %#v, want [echo abc]", cmds1)
	}

	// 2. 启动 set /p 交互提示，输入私密回答 -> tracker 必须拒绝捕获该交互回答
	time.Sleep(150 * time.Millisecond)
	inputSetP := []byte("set /p AD_SECRET=Enter pin: \r")
	mu.Lock()
	_ = tracker.Feed(inputSetP)
	mu.Unlock()
	_, _ = cp.Write(inputSetP)
	if !waitFor("Enter pin:", 5*time.Second) {
		t.Fatalf("cmd.exe did not show set /p prompt")
	}
	time.Sleep(150 * time.Millisecond)

	secretAns := []byte("super_private_answer_42\r")
	mu.Lock()
	cmdsSecret := tracker.Feed(secretAns)
	mu.Unlock()
	_, _ = cp.Write(secretAns)
	if len(cmdsSecret) != 0 {
		t.Fatalf("CMD tracker leaked set /p interactive answer: %#v", cmdsSecret)
	}

	_, _ = cp.Write([]byte("exit\r"))
	_, _ = windows.WaitForSingleObject(proc, 5000)
}

func TestConPTYPowerShellHistoryPolicy(t *testing.T) {
	for _, name := range []string{"pwsh.exe", "powershell.exe"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			t.Skip(err)
		}
		for _, policy := range []string{"boolean", "skip", "private", "saveNothing", "reset", "locked", "shared"} {
			t.Run(name+"/"+policy, func(t *testing.T) {
				dir := t.TempDir()
				hist := filepath.Join(dir, "isolated.txt")
				if err := os.WriteFile(hist, []byte("echo ORIGINAL\r\n"), 0600); err != nil {
					t.Fatal(err)
				}
				plan := PrepareShellIntegration(ShellFamily(bin, false), false, bin, []string{"-NoLogo", "-NoProfile"}, dir, true)
				seed, env, err := WriteShellHistorySeedFile(dir, "pwsh", false, "test", []string{"echo WINDOW_ONE", "echo WINDOW_TWO"})
				if err != nil || !plan.Injected {
					t.Fatal(err)
				}
				setup, after := "", ""
				lines := []string{"echo FIRST", "echo SECOND", "echo THIRD"}
				switch policy {
				case "boolean":
					setup = "Set-PSReadLineOption -AddToHistoryHandler {param($line) $true}"
				case "skip":
					setup = "Set-PSReadLineOption -AddToHistoryHandler {param($line) 'SkipAdding'}"
				case "private":
					lines[0] = " echo SPACE"
					setup = "Set-PSReadLineOption -AddToHistoryHandler {param($line) if ($line -like '*SECOND*') {return [Microsoft.PowerShell.AddToHistoryOption]::MemoryOnly}; return [Microsoft.PowerShell.AddToHistoryOption]::MemoryAndFile}"
				case "saveNothing":
					after = "if($i -eq 0){Set-PSReadLineOption -HistorySaveStyle SaveNothing}"
				case "reset":
					after = "if($i -eq 0){Set-PSReadLineOption -HistorySaveStyle SaveIncrementally}"
				case "locked":
					after = "if($i -eq 0){$lk=[IO.File]::Open($h,'Open','Read','Read')} elseif ($i -eq 1) {$lk.Close()}"
				case "shared":
					lines[0] = "\x1b[A"
					lines[1] = "\x12FROM_OUTSIDE"
					after = "if($i -eq 0){[IO.File]::AppendAllText($h,'echo FROM_OUTSIDE'+[Environment]::NewLine)}"
				}
				body := strings.Join([]string{
					"$ErrorActionPreference='Stop'",
					"Import-Module PSReadLine",
					"$h=Join-Path $PSScriptRoot 'isolated.txt'",
					"Set-PSReadLineOption -HistorySaveStyle SaveIncrementally -HistorySavePath $h -PredictionSource None -EditMode Windows",
					"if ((Get-PSReadLineOption).HistorySavePath -ne $h){throw 'history isolation failed'}",
					setup,
					". (Join-Path $PSScriptRoot '" + filepath.Base(plan.TempFiles[0]) + "')",
					"for($i=0;$i -lt 3;$i++){[Console]::Write((prompt));$r=PSConsoleHostReadLine;[Console]::WriteLine('ACCEPT='+$r)",
					after,
					"}",
					"[Console]::Write((prompt))",
					"Set-PSReadLineOption -HistorySaveStyle SaveNothing",
				}, "\r\n")
				driver := filepath.Join(dir, "policy.ps1")
				if err := os.WriteFile(driver, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				h := startConPTYHarness(t, bin, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", driver}, dir, mergeEnv(os.Environ(), env))
				for i, line := range lines {
					if !h.waitPrompts(i+1, 10*time.Second) {
						t.Fatal("prompt missing")
					}
					if err := h.send(line); err != nil {
						t.Fatal(err)
					}
					if err := h.send("\r"); err != nil {
						t.Fatal(err)
					}
				}
				if !h.waitPrompts(4, 10*time.Second) || !h.waitExit(10*time.Second) {
					t.Fatal("shell did not complete")
				}
				if _, err := os.Stat(seed); !os.IsNotExist(err) {
					t.Fatal("seed not consumed")
				}
				data, err := os.ReadFile(hist)
				if err != nil {
					t.Fatal(err)
				}
				file, window := string(data), strings.Join(h.ring.ExportSafeCommands(20), "\n")
				if strings.Contains(file, "WINDOW_ONE") || !strings.Contains(file, "ORIGINAL") {
					t.Fatal(file)
				}
				if policy == "shared" {
					if !strings.Contains(h.outputString(), "ACCEPT=echo FROM_OUTSIDE") {
						t.Fatal("Ctrl+R did not see external history")
					}
					return
				}
				for i, line := range lines {
					want := policy != "skip" && (policy != "saveNothing" || i == 0) && (policy != "private" || i == 2)
					if (strings.Count(file, line) == 1) != want || strings.Contains(window, line) != want || strings.Count(file, line) > 1 {
						t.Fatalf("policy=%s file=%q window=%q", policy, file, window)
					}
				}
			})
		}
	}
}

func TestConPTYBashRunningCommandAndErasedups(t *testing.T) {
	bin := filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin", "bash.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	plan := PrepareShellIntegration("bash", false, bin, []string{"--login", "-i"}, dir, true)
	seed, extra, err := WriteShellHistorySeedFile(dir, "bash", false, "test", []string{"echo WINDOW", "echo OTHER"})
	if err != nil {
		t.Fatal(err)
	}
	hist := filepath.Join(dir, "isolated.txt")
	if err := os.WriteFile(hist, []byte("echo previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".bash_profile"), []byte("HISTCONTROL=erasedups:ignorespace\nPS1='TEST> '\n"), 0600); err != nil {
		t.Fatal(err)
	}
	extra["HOME"] = filepath.ToSlash(dir)
	extra["HISTFILE"] = filepath.ToSlash(hist)
	extra["INPUTRC"] = "/dev/null"
	extra["HISTCONTROL"] = "erasedups:ignorespace"
	extra["TERM"] = "xterm-256color"
	h := startConPTYHarness(t, bin, plan.Args, dir, mergeEnv(os.Environ(), extra))
	if !h.waitPrompts(1, 12*time.Second) {
		t.Fatal("initial prompt missing")
	}
	const first = "read -r -p WAIT_FOR_INPUT var"
	_ = h.send(first + "\r")
	deadline := time.Now().Add(5 * time.Second)
	for len(h.ring.ExportSafeCommands(1)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if cmd, running := h.ring.LatestCommand(); cmd != first || !running {
		t.Fatalf("running=%t command=%q", running, cmd)
	}
	for i, cmd := range []string{"sample", "echo WINDOW", " echo PRIVATE", "echo previous"} {
		_ = h.send(cmd + "\r")
		if !h.waitPrompts(i+2, 8*time.Second) {
			t.Fatal("prompt missing")
		}
	}
	_ = h.send("exit\r")
	if !h.waitExit(6 * time.Second) {
		t.Fatal("Bash did not exit")
	}
	if _, err := os.Stat(seed); !os.IsNotExist(err) {
		t.Fatal("seed not consumed")
	}
	got := strings.Join(h.ring.ExportSafeCommands(10), "\n")
	if !strings.Contains(got, "echo WINDOW") || !strings.Contains(got, "echo previous") || strings.Contains(got, "PRIVATE") {
		t.Fatal(got)
	}
}
