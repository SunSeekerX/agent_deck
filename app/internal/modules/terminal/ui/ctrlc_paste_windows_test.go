//go:build windows

package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

type kittyProbeConn struct {
	mu     sync.Mutex
	filter termkit.ConPTYOutputFilter
	rx     chan []byte
	tx     bytes.Buffer
	closed chan struct{}
	once   sync.Once
}

func (c *kittyProbeConn) Read(b []byte) (int, error) {
	for {
		select {
		case chunk, ok := <-c.rx:
			if !ok {
				return 0, io.EOF
			}
			filtered := c.filter.Filter(chunk)
			if len(filtered) == 0 {
				continue
			}
			return copy(b, filtered), nil
		case <-c.closed:
			return 0, io.EOF
		}
	}
}

func (c *kittyProbeConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tx.Write(b)
}

func (c *kittyProbeConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *kittyProbeConn) Sent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tx.String()
}

func (c *kittyProbeConn) TakeSent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.tx.String()
	c.tx.Reset()
	return s
}

func TestTerminalViewCtrlCSelectionCopiesAndUnselectedInterrupts(t *testing.T) {
	conn := &kittyProbeConn{
		rx:     make(chan []byte, 4),
		closed: make(chan struct{}),
	}
	var copiedCount int
	var copiedText string
	term, err := terminal.New(terminal.Options{
		Conn:         conn,
		CopyOnSelect: terminal.CopyOnSelectNone,
		OnCopy: func(text string, by terminal.CopySource) {
			if by == terminal.CopyUser {
				copiedCount++
				copiedText = text
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	var handle ui.Element
	tt := ui.NewTester(func() {
		terminal.View(term).Ref(&handle).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 640, 360)
	tt.Frame()
	handle.Focus()
	tt.Frame()

	conn.rx <- []byte("HELLO_AGENT_DECK_SELECTION_TEST\r\n")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if strings.Contains(term.Text(), "HELLO_AGENT_DECK_SELECTION_TEST") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	conn.TakeSent()

	// 1. 未选中文本按 Ctrl+C：必须直接发送 0x03 打断，不得触发复制
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.Sent()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sent := conn.TakeSent(); sent != "\x03" {
		t.Fatalf("Ctrl+C without selection want 0x03, got %q", sent)
	}
	if copiedCount != 0 {
		t.Fatalf("Ctrl+C without selection should not copy, copiedCount=%d", copiedCount)
	}

	// 2. 鼠标拖选第一行文本后按 Ctrl+C：必须复制选区并清除选区，绝不发送 0x03
	tt.Drag(ui.Point{X: 12, Y: 12}, ui.Point{X: 220, Y: 12})
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	time.Sleep(120 * time.Millisecond)
	if copiedCount != 1 || strings.TrimSpace(copiedText) == "" {
		t.Fatalf("Ctrl+C with selection should copy selected text, count=%d text=%q", copiedCount, copiedText)
	}
	if sent := conn.TakeSent(); sent != "" {
		t.Fatalf("Ctrl+C with selection must NOT send interrupt bytes, got %q", sent)
	}

	// 3. 复制清除选区后再按 Ctrl+C：必须恢复为发送 0x03 打断
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.Sent()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sent := conn.TakeSent(); sent != "\x03" {
		t.Fatalf("Ctrl+C after selection cleared want 0x03, got %q", sent)
	}
	if copiedCount != 1 {
		t.Fatalf("second Ctrl+C should not copy again, copiedCount=%d", copiedCount)
	}

	// 4. 单击终端区域（无拖选）按 Ctrl+C：仍必须发送 0x03 打断
	tt.ClickAt(ui.Point{X: 60, Y: 12})
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.Sent()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sent := conn.TakeSent(); sent != "\x03" {
		t.Fatalf("Ctrl+C after single click want 0x03, got %q", sent)
	}
}

func TestConPTYOutputFilterKeepsCtrlCAsETXForCodex(t *testing.T) {
	conn := &kittyProbeConn{
		rx:     make(chan []byte, 4),
		closed: make(chan struct{}),
	}

	var handle ui.Element
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	tt := ui.NewTester(func() {
		terminal.View(term).Ref(&handle).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 640, 360)
	tt.Frame()
	handle.Focus()
	tt.Frame()

	// 模拟 WSL/本地 codex 启动时发送 Kitty Keyboard Protocol 与 Bracketed Paste 协商序列
	conn.rx <- []byte("\x1b[?2004h\x1b[>7u\x1b[?uREADY")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if strings.Contains(term.Text(), "READY") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 发送 UI Ctrl+C：必须编码为标准 0x03，绝不可发出 Windows ConPTY 无法解析的 \x1b[99;5u
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.Sent()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	sent := conn.Sent()
	if strings.Contains(sent, "\x1b[99;5") {
		t.Fatalf("Ctrl+C was encoded as Kitty CSI u (%q), which Windows ConPTY drops", sent)
	}
	if !strings.Contains(sent, "\x03") {
		t.Fatalf("expected standard ETX 0x03 for Ctrl+C, got %q", sent)
	}
}

func TestPreviewPTYRestoresCtrlCAfterInheritedIgnoreFlag(t *testing.T) {
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	proc := k32.NewProc("SetConsoleCtrlHandler")
	// 模拟父进程（如 mygo dev / CREATE_NEW_PROCESS_GROUP）向当前进程注入的 CONSOLE_IGNORE_CTRL_C 标记。
	if r, _, err := proc.Call(0, 1); r == 0 {
		t.Fatalf("SetConsoleCtrlHandler(NULL, TRUE) failed: %v", err)
	}
	defer func() { _, _, _ = proc.Call(0, 0) }()

	for _, tc := range []struct {
		name  string
		cmd   []string
		ready string
	}{
		{"cmd_ping", []string{"cmd.exe", "/C", "ping -n 30 127.0.0.1"}, "127.0.0.1"},
		{"pwsh_sleep", []string{"powershell.exe", "-NoProfile", "-NoLogo", "-Command", "Write-Output READY; Start-Sleep -Seconds 30"}, "READY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 每个子用例启动前再次强制置位，验证 previewPTY.start() 会自行恢复 Ctrl+C 传递。
			_, _, _ = proc.Call(0, 1)

			p := &previewPTY{
				opts:    terminal.Options{Command: tc.cmd, Dir: t.TempDir()},
				preview: &terminalOutputPreview{},
				cols:    80,
				rows:    24,
				done:    make(chan struct{}),
			}
			defer p.Close()

			var outMu sync.Mutex
			var out bytes.Buffer
			go func() {
				buf := make([]byte, 4096)
				for {
					n, rerr := p.Read(buf)
					if n > 0 {
						outMu.Lock()
						out.Write(buf[:n])
						outMu.Unlock()
					}
					if rerr != nil {
						return
					}
				}
			}()

			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				outMu.Lock()
				s := out.String()
				outMu.Unlock()
				if strings.Contains(s, tc.ready) {
					break
				}
				time.Sleep(40 * time.Millisecond)
			}

			if _, err := p.Write([]byte{0x03}); err != nil {
				t.Fatalf("write 0x03 failed: %v", err)
			}
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
				t.Fatalf("%s did not interrupt after sending Ctrl+C (0x03)", tc.name)
			}
		})
	}
}

func TestTerminalViewCustomShiftEnterSendsNewlineWithoutCR(t *testing.T) {
	conn := &kittyProbeConn{
		rx:     make(chan []byte, 4),
		closed: make(chan struct{}),
	}
	rules := appcfg.DefaultTerminalKeybindings()
	var term *terminal.Terminal
	var err error
	term, err = terminal.New(terminal.Options{
		Conn: conn,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if kb, ok := termtheme.MatchCustomKeybinding(mods, key, rules); ok {
				switch kb.Action {
				case termkit.KeyActionInsertNewline:
					term.Send(termkit.ResolveInsertNewlineBytes(termkit.LaunchSpec{IsWSL: true}, 0))
					return true
				case termkit.KeyActionSendInput:
					term.Send(termkit.DecodeSendInput(kb.Input))
					return true
				}
			}
			return false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	var handle ui.Element
	tt := ui.NewTester(func() {
		terminal.View(term).Ref(&handle).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 640, 360)
	tt.Frame()
	handle.Focus()
	tt.Frame()
	conn.TakeSent()

	// 按下 Shift+Enter：在 WSL/Codex 场景下必须精确发送 \x1b\r（ESC+CR），不得再附带普通回车的单独 \r
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.Sent()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sent := conn.TakeSent(); sent != "\x1b\r" {
		t.Fatalf("Shift+Enter custom keybinding want \"\\x1b\\r\", got %q", sent)
	}

	// 普通 Enter 仍发送标准 \r
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	deadline = time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if len(conn.Sent()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sent := conn.TakeSent(); sent != "\r" {
		t.Fatalf("plain Enter want \"\\r\", got %q", sent)
	}
}

func TestNativePowerShellPasteDoesNotReplaceReadKeyInput(t *testing.T) {
	psExe, err := exec.LookPath("pwsh.exe")
	if err != nil {
		psExe, err = exec.LookPath("powershell.exe")
		if err != nil {
			t.Skip("PowerShell executable not found")
		}
	}

	h := newStubHost(false)
	h.dataDir = t.TempDir()
	h.cfgPath = filepath.Join(h.dataDir, "config.toml")
	h.disableDesk = false
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())

	prof := termkit.Profile{
		ID:      "pwsh-readkey-test",
		Name:    "PowerShell ReadKey Test",
		Kind:    "windows",
		Program: psExe,
		Args:    []string{"-NoLogo", "-NoProfile"},
	}
	scriptCmd := `[Console]::WriteLine('REVIEW_READY'); $k = [Console]::ReadKey($true); [Console]::WriteLine('REVIEW_KEY=' + $k.Key)`
	pane, err := m.createTerminalPaneWithOptsAndEnv("sess-rk", prof, t.TempDir(), scriptCmd, envscan.Environment{Kind: envscan.KindWindows}, "ReadKey", termkit.LaunchOptions{}, nil, "")
	if err != nil {
		t.Fatalf("createTerminalPaneWithOptsAndEnv failed: %v", err)
	}
	defer func() {
		if pane.Term != nil {
			_ = pane.Term.Close()
		}
		if pane.Conn != nil {
			_ = pane.Conn.Close()
		}
	}()

	deadline := time.Now().Add(8 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if pane.OutputPreview != nil && strings.Contains(pane.OutputPreview.Text(), "REVIEW_READY") {
			ready = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		out := ""
		if pane.OutputPreview != nil {
			out = pane.OutputPreview.Text()
		}
		t.Fatalf("timed out waiting for PowerShell ReadKey script readiness; output=%q", out)
	}

	payload := strings.Repeat("A", 65)
	if handled := m.handleTerminalPanePaste("sess-rk", pane, []byte(payload)); handled {
		out := ""
		if pane.OutputPreview != nil {
			out = pane.OutputPreview.Text()
		}
		t.Fatalf("running PowerShell ReadKey script paste was hijacked by Shift+Insert (handled=true); output=%q", out)
	}

	// 放行标准粘贴通道，脚本应收到真实首字符 A 而非 Insert
	pane.Term.Paste(payload)
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		out := ""
		if pane.OutputPreview != nil {
			out = pane.OutputPreview.Text()
		}
		if strings.Contains(out, "REVIEW_KEY=Insert") {
			t.Fatalf("PowerShell ReadKey received Insert instead of pasted text: output=%q", out)
		}
		if strings.Contains(out, "REVIEW_KEY=A") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if out := pane.OutputPreview.Text(); !strings.Contains(out, "REVIEW_KEY=A") {
		t.Fatalf("expected REVIEW_KEY=A after normal paste, got output=%q", out)
	}

	// 同时验证交互式 OSC 133 提示符状态机：133;B 置位就绪，写入回车或收到 133;C 立即清除就绪态
	pane.shellIntegrationPS = true
	pane.Sniffer.Feed([]byte("\x1b]133;A\x07PS> \x1b]133;B\x07"))
	if !pane.psPromptReady.Load() {
		t.Fatal("expected OSC 133;B to mark interactive PowerShell prompt ready")
	}
	pane.Sniffer.Feed([]byte("\x1b]133;C\x07"))
	if pane.psPromptReady.Load() {
		t.Fatal("expected OSC 133;C to clear PowerShell prompt ready state")
	}
	pane.Sniffer.Feed([]byte("\x1b]133;B\x07"))
	if !pane.psPromptReady.Load() {
		t.Fatal("expected second OSC 133;B to restore prompt ready state")
	}
	if !termkit.ShouldClearPromptReadyOnWrite([]byte("\r")) {
		t.Fatal("expected CR write to clear prompt ready state")
	}
}

func TestClipboardPasteAtReadyPromptPreservesPayload(t *testing.T) {
	m, _ := newIsolatedTerminalModule(t, false)
	defer m.Shutdown(context.Background())
	conn := &kittyProbeConn{rx: make(chan []byte, 1), closed: make(chan struct{})}
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	pane := &terminalPane{Term: term, Spec: termkit.LaunchSpec{Command: []string{"pwsh.exe"}}, RootPID: func() int {
		t.Error("clipboard paste must not infer or invoke PSReadLine key bindings")
		return 0
	}}
	pane.psPromptReady.Store(true)
	payload := strings.Repeat("payload", 20)
	if !m.handleTerminalPanePaste("", pane, []byte(payload)) {
		pane.Term.Paste(payload)
	}
	deadline := time.Now().Add(time.Second)
	for conn.Sent() == "" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := conn.Sent(); got != payload {
		t.Fatalf("paste was replaced by a shortcut or changed: %q", got)
	}
}

func TestCMDPathPasteWarningCopiesOriginalPaths(t *testing.T) {
	m, h := newIsolatedTerminalModule(t, true)
	defer m.Shutdown(context.Background())
	paths := []string{`C:\My Dir\!USER!.txt`}
	if !m.warnCMDPathPaste(paths, termkit.LaunchSpec{Command: []string{"cmd.exe"}}) {
		t.Fatal("unsafe CMD path paste was not consumed")
	}
	if len(h.copied) != 0 || len(h.toasts) == 0 {
		t.Fatal("warning must offer copying without changing clipboard")
	}
	notice := h.toasts[len(h.toasts)-1]
	if notice.OnAction == nil || notice.Action == "" {
		t.Fatal("warning has no copy action")
	}
	notice.OnAction()
	if len(h.copied) != 1 || h.copied[0] != paths[0] {
		t.Fatalf("original paths changed: %v", h.copied)
	}
}

func TestPowerShellPromptPastePreservesLongPayload(t *testing.T) {
	psExe, err := exec.LookPath("pwsh.exe")
	if err != nil {
		t.Skip("PowerShell 7 not installed")
	}
	dir := t.TempDir()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	resultPath := filepath.Join(dir, "accepted.txt")
	plan := termkit.PrepareShellIntegration("pwsh", false, psExe, nil, dir, true)
	if len(plan.TempFiles) != 1 {
		t.Fatal("missing shell integration script")
	}
	script := `Import-Module PSReadLine
Set-PSReadLineOption -HistorySaveStyle SaveNothing -PredictionSource History
Set-PSReadLineKeyHandler -Chord Shift+Insert -Function BackwardDeleteChar
$global:PasteTestReader = (Get-Item Function:\PSConsoleHostReadLine).ScriptBlock
function global:PSConsoleHostReadLine {
    $line = & $global:PasteTestReader
    [IO.File]::WriteAllText(` + quote(resultPath) + `, $line)
    return '#'
}
function global:prompt { 'PASTE_PROMPT> ' }
. ` + quote(plan.TempFiles[0]) + "\n"
	scriptPath := filepath.Join(dir, "paste_prompt.ps1")
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	pane := &terminalPane{}
	opts := terminal.Options{Command: []string{psExe, "-NoLogo", "-NoProfile", "-NoExit", "-File", scriptPath}, Dir: dir}
	attachTerminalManagedConn(&opts, pane, managedConnConfig{DisableKeepAlive: true})
	defer pane.Conn.Close()
	pane.Term, err = terminal.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer pane.Term.Close()
	deadline := time.Now().Add(8 * time.Second)
	for !strings.Contains(pane.OutputPreview.Text(), "PASTE_PROMPT>") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(pane.OutputPreview.Text(), "PASTE_PROMPT>") {
		t.Fatalf("PowerShell prompt not ready: %s", pane.OutputPreview.Text())
	}
	payload := "#" + strings.Repeat("abcdef", 680) + "_END"
	started := time.Now()
	pane.Term.Paste(payload)
	pane.Term.Send([]byte("\r"))
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got, readErr := os.ReadFile(resultPath)
		if readErr == nil && len(got) > 0 {
			if string(got) != payload {
				t.Fatalf("accepted paste changed: got %d bytes, want %d", len(got), len(payload))
			}
			t.Logf("PowerShell accepted %d bytes in %v with a customized Shift+Insert binding", len(got), time.Since(started))
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("PowerShell did not accept the pasted payload: %s", pane.OutputPreview.Text())
}

func TestTerminalOnPastePreservesKittyMultiFormatFiles(t *testing.T) {
	h := newStubHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}

	conn := &kittyProbeConn{
		rx:     make(chan []byte, 4),
		closed: make(chan struct{}),
	}
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	conn.rx <- []byte("\x1b[?5522hREADY")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.Text(), "READY") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	conn.TakeSent()

	samplePath := `D:\code\ssx\agent_deck\docs`
	fd, err := transfer.FileData(samplePath)
	if err != nil {
		t.Fatalf("transfer.FileData: %v", err)
	}
	flBytes, err := fd.Read(transfer.FileList)
	if err != nil {
		t.Fatalf("read FileList: %v", err)
	}
	uriBytes, err := fd.Read(transfer.URIList)
	if err != nil {
		t.Fatalf("read URIList: %v", err)
	}
	// Include a trailing newline in Text to also verify TrimPaste does not downgrade Kitty multi-format data.
	dualData := transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.FileList, flBytes),
		transfer.Bytes(transfer.URIList, uriBytes),
		transfer.Bytes(transfer.Text, []byte(samplePath+"\n")),
	))

	pane := &terminalPane{
		ID:   "pane-term-kitty",
		Term: term,
		Spec: termkit.LaunchSpec{IsWSL: true},
	}
	pane.kittyPasteMode.Store(true)
	if m.handleTerminalOnPaste("sess-term-kitty", pane, dualData) {
		t.Fatal("expected handleTerminalOnPaste to return false in Kitty 5522 mode so text/uri-list is preserved")
	}

	term.PasteData(dualData)
	deadline = time.Now().Add(time.Second)
	var offer string
	for time.Now().Before(deadline) {
		if s := conn.TakeSent(); s != "" {
			offer += s
			if strings.Contains(offer, "status=DONE") {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	marker := "mime=Lg==:"
	idx := strings.Index(offer, marker)
	if idx < 0 {
		t.Fatalf("expected Kitty 5522 mime list frame in %q", offer)
	}
	rest := offer[idx+len(marker):]
	semi := strings.IndexByte(rest, ';')
	st := strings.Index(rest[semi+1:], "\x1b\\")
	if semi < 0 || st < 0 {
		t.Fatalf("malformed Kitty 5522 DATA frame in %q", offer)
	}
	decoded, err := base64.StdEncoding.DecodeString(rest[semi+1 : semi+1+st])
	if err != nil {
		t.Fatalf("decode Kitty 5522 mime list: %v", err)
	}
	if !strings.Contains(string(decoded), "text/uri-list") || !strings.Contains(string(decoded), "text/plain") {
		t.Fatalf("expected Kitty 5522 paste offer to include text/uri-list and text/plain, decoded=%q raw=%q", string(decoded), offer)
	}

	// Non-Kitty WSL mode still converts dual-format D:\... -> /mnt/d/...
	conn.rx <- []byte("\x1b[?5522lDONE")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.Text(), "DONE") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	conn.TakeSent()
	pane.kittyPasteMode.Store(false)
	if !m.handleTerminalOnPaste("sess-term-kitty", pane, dualData) {
		t.Fatal("expected handleTerminalOnPaste to intercept dual-format file path when Kitty mode is off")
	}
	deadline = time.Now().Add(time.Second)
	var pasted string
	for time.Now().Before(deadline) {
		if s := conn.TakeSent(); s != "" {
			pasted += s
			if strings.Contains(pasted, "/mnt/d/code/ssx/agent_deck/docs") {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(pasted, "/mnt/d/code/ssx/agent_deck/docs") {
		t.Fatalf("expected WSL path paste '/mnt/d/code/ssx/agent_deck/docs', got %q", pasted)
	}
}

func TestTerminalKittyPasteConfirmationKeepsClipboardSnapshot(t *testing.T) {
	m, h := newIsolatedTerminalModule(t, false)
	defer func() { _ = m.Shutdown(context.Background()) }()
	h.cfg.Terminal.MultiLinePasteWarn = "always"
	conn := &kittyProbeConn{rx: make(chan []byte, 4), closed: make(chan struct{})}
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	conn.rx <- []byte("\x1b[?5522hREADY")
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(term.Text(), "READY") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(term.Text(), "READY") {
		t.Fatal("terminal was not ready")
	}
	conn.TakeSent()
	pane := &terminalPane{ID: "confirmed-pane", Term: term}
	pane.kittyPasteMode.Store(true)
	sess := &terminalSession{ID: "confirmed-session", ActivePaneID: pane.ID, Root: termkit.NewLeaf(pane.ID), Panes: map[string]*terminalPane{pane.ID: pane}}
	m.ws.Sessions = append(m.ws.Sessions, sess)
	files, err := transfer.FileData(`D:\docs\one.txt`, `D:\docs\two.txt`)
	if err != nil {
		t.Fatal(err)
	}
	items := append(files.Items(), transfer.NewItem(transfer.Bytes(transfer.Text, []byte("D:\\docs\\one.txt\nD:\\docs\\two.txt"))))
	data := transfer.New(items...)
	if !m.handleTerminalOnPaste(sess.ID, pane, data) || !m.ws.PasteConfirm.Open {
		t.Fatal("expected multiline confirmation")
	}
	if paths, err := m.ws.PasteConfirm.ClipboardData.Files(); err != nil || len(paths) != 2 {
		t.Fatalf("confirmation lost its file list: %v, %v", paths, err)
	}
	m.confirmPasteModal(false)
	if m.ws.PasteConfirm.Open || len(m.ws.PasteConfirm.ClipboardData.Formats()) > 0 {
		t.Fatal("confirmation retained its clipboard snapshot")
	}
	var offer string
	deadline = time.Now().Add(2 * time.Second)
	for !strings.Contains(offer, "status=DONE") && time.Now().Before(deadline) {
		offer += conn.TakeSent()
		time.Sleep(5 * time.Millisecond)
	}
	_, frame, ok := strings.Cut(offer, "mime=Lg==:")
	if !ok {
		t.Fatalf("missing Kitty MIME offer: %q", offer)
	}
	_, payload, ok := strings.Cut(frame, ";")
	encoded, _, done := strings.Cut(payload, "\x1b\\")
	mimes, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || !done || err != nil || !strings.Contains(string(mimes), "text/uri-list") || !strings.Contains(string(mimes), "text/plain") {
		t.Fatalf("confirmation lost formats: %q, %v", mimes, err)
	}
	if !m.handleTerminalOnPaste(sess.ID, pane, data) {
		t.Fatal("expected another confirmation")
	}
	m.closePasteConfirmModal()
	if len(m.ws.PasteConfirm.ClipboardData.Formats()) > 0 {
		t.Fatal("cancellation retained its clipboard snapshot")
	}
	if !m.handleTerminalOnPaste(sess.ID, pane, data) {
		t.Fatal("expected single-line paste confirmation")
	}
	m.confirmPasteModal(true)
	offer = ""
	deadline = time.Now().Add(2 * time.Second)
	for !strings.Contains(offer, "status=DONE") && time.Now().Before(deadline) {
		offer += conn.TakeSent()
		time.Sleep(5 * time.Millisecond)
	}
	_, frame, ok = strings.Cut(offer, "mime=Lg==:")
	_, payload, _ = strings.Cut(frame, ";")
	encoded, _, done = strings.Cut(payload, "\x1b\\")
	mimes, err = base64.StdEncoding.DecodeString(encoded)
	if !ok || !done || err != nil || strings.Contains(string(mimes), "text/uri-list") || !strings.Contains(string(mimes), "text/plain") {
		t.Fatalf("explicit single-line paste must send text only: %q, %v", mimes, err)
	}
}
