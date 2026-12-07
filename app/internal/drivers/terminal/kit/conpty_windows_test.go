//go:build windows

package termkit

import (
	"bytes"
	"encoding/hex"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func TestBuildWindowsEnvBlockDeduplicatesCaseInsensitively(t *testing.T) {
	block := buildWindowsEnvBlock([]string{
		"term=dumb",
		"PATH=C:\\Windows",
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	})
	if len(block) < 2 || block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatalf("expected double-NUL terminated UTF-16 env block, got len=%d", len(block))
	}
	parts := strings.Split(string(utf16.Decode(block[:len(block)-2])), "\x00")
	joined := strings.Join(parts, "|")
	if strings.Contains(joined, "term=dumb") {
		t.Fatalf("older case-variant key should be overridden, got %q", joined)
	}
	if !strings.Contains(joined, "TERM=xterm-256color") || !strings.Contains(joined, "COLORTERM=truecolor") {
		t.Fatalf("expected TERM and COLORTERM in env block, got %q", joined)
	}
}

func TestConPTYBackendAndCmdCtrlC(t *testing.T) {
	dllPath, modern, err := ConPTYBackendInfo()
	if err != nil {
		t.Fatalf("ConPTYBackendInfo error: %v", err)
	}
	if dllPath == "" {
		t.Fatalf("expected non-empty ConPTY backend dllPath")
	}
	t.Logf("active ConPTY backend: dll=%s modern=%v", dllPath, modern)

	cmdExe, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Skip("cmd.exe not found")
	}
	p, err := OpenConPTY(100, 30)
	if err != nil {
		t.Fatalf("OpenConPTY failed: %v", err)
	}
	defer p.Close()

	pid, hProc, err := p.Spawn(cmdExe, []string{cmdExe, "/C", "ping -n 30 127.0.0.1"}, t.TempDir(), os.Environ())
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	defer windows.CloseHandle(hProc)
	if pid <= 0 {
		t.Fatalf("expected positive pid, got %d", pid)
	}

	var outMu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := p.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				outMu.Lock()
				out.Write(chunk)
				outMu.Unlock()
				if bytes.Contains(chunk, []byte("\x1b[c")) {
					_, _ = p.Write([]byte("\x1b[?62;c"))
				}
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
		if strings.Contains(s, "127.0.0.1") {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	if err := p.Resize(110, 32); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}
	if err := p.ClearConsole(); err != nil {
		t.Fatalf("ClearConsole failed: %v", err)
	}
	if _, err := p.Write([]byte{0x03}); err != nil {
		t.Fatalf("Write 0x03 failed: %v", err)
	}
	w, err := windows.WaitForSingleObject(hProc, 3000)
	if err != nil || w != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(hProc, 1)
		t.Fatalf("expected cmd ping to exit after Ctrl+C, wait=0x%x err=%v", w, err)
	}
}

func TestModernConPTYPreservesWSLBracketedPaste(t *testing.T) {
	_, modern, err := ConPTYBackendInfo()
	if err != nil || !modern {
		t.Skip("modern ConPTY backend not active on this host")
	}
	wslExe, err := exec.LookPath("wsl.exe")
	if err != nil {
		t.Skip("wsl.exe not installed")
	}

	p, err := OpenConPTY(100, 30)
	if err != nil {
		t.Fatalf("OpenConPTY failed: %v", err)
	}
	defer p.Close()

	// 在默认 WSL 发行版中以 raw tty 模式读回 15 字节（\x03 + \x1b[200~HI\x1b[201~）并打印 hex，
	// 严格验证现代 ConPTY 完整透传 Bracketed Paste 边界序列而不会被旧版 conhost.exe 吞掉。
	pyScript := `import sys,termios,tty,os; fd=0; old=termios.tcgetattr(fd); tty.setraw(fd); os.write(1,b"READY\r\n"); data=b"";
while len(data)<15:
 c=os.read(fd,64)
 if not c: break
 data+=c
termios.tcsetattr(fd,termios.TCSADRAIN,old); os.write(1,b"HEX:"+data.hex().encode()+b"\r\n")`
	args := []string{wslExe, "--", "python3", "-c", pyScript}
	_, hProc, err := p.Spawn(wslExe, args, "", append(os.Environ(), "TERM=xterm-256color"))
	if err != nil {
		t.Skipf("unable to spawn wsl.exe for bracketed paste test: %v", err)
	}
	defer func() {
		_ = windows.TerminateProcess(hProc, 0)
		_ = windows.CloseHandle(hProc)
	}()

	var outMu sync.Mutex
	var out bytes.Buffer
	da1Answered := false
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := p.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				outMu.Lock()
				out.Write(chunk)
				needDA1 := !da1Answered && bytes.Contains(out.Bytes(), []byte("\x1b[c"))
				if needDA1 {
					da1Answered = true
				}
				outMu.Unlock()
				if needDA1 {
					_, _ = p.Write([]byte("\x1b[?62;c"))
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	ready := false
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		outMu.Lock()
		s := out.String()
		outMu.Unlock()
		if strings.Contains(s, "READY") {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Skip("default WSL distro or python3 not ready within timeout")
	}

	payload := []byte("\x03\x1b[200~HI\x1b[201~")
	wantHex := hex.EncodeToString(payload)
	if _, err := p.Write(payload); err != nil {
		t.Fatalf("Write bracketed paste payload failed: %v", err)
	}

	gotHex := ""
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		outMu.Lock()
		s := out.String()
		outMu.Unlock()
		if idx := strings.Index(s, "HEX:"); idx >= 0 {
			rest := s[idx+4:]
			if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
				gotHex = strings.TrimSpace(rest[:nl])
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if gotHex != wantHex {
		t.Fatalf("WSL bracketed paste bytes corrupted by ConPTY: got %q, want %q", gotHex, wantHex)
	}
}
