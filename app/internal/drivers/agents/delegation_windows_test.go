//go:build windows

package registry

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const cliTestMessage = "material & text | 42 中文\nsecond line"

// This process speaks a small deterministic subset of each CLI's
// documented output. No real agent, model or user directory is touched.
func TestDelegationChild(t *testing.T) {
	p := slices.Index(os.Args, "--")
	if p < 0 || p+1 >= len(os.Args) {
		return
	}
	id := os.Args[p+1]
	if id == "overflow" {
		// Leave stdin unread to exercise cancellation of a simultaneous write.
		fmt.Print(strings.Repeat("x", maxCLIOutput+1))
		time.Sleep(25 * time.Second)
		os.Exit(5)
	}
	if id == "failed" {
		fmt.Print("partial")
		os.Exit(3)
	}
	if id == "hang" {
		time.Sleep(30 * time.Second)
		os.Exit(4)
	}
	if strings.Contains(strings.Join(os.Args, " "), "material & text") {
		os.Exit(30)
	}
	for _, s := range headlessCommands {
		if id == s.id && !slices.Equal(s.args, os.Args[p+2:]) {
			os.Exit(43)
		}
	}
	cwd, e := os.Getwd()
	if e != nil || !strings.HasPrefix(filepath.Base(cwd), "agent_deck_task_") || !strings.EqualFold(os.TempDir(), cwd) {
		os.Exit(31)
	}
	if id == "dsh" {
		scan := bufio.NewScanner(os.Stdin)
		for i, m := range []string{"initialize", "session/new", "session/prompt", "session/close"} {
			if !scan.Scan() {
				os.Exit(32)
			}
			var req struct {
				Method string
				ID     int
				Params struct {
					CWD, SessionID string
					Prompt         []struct{ Text string }
				}
			}
			if json.Unmarshal(scan.Bytes(), &req) != nil || req.Method != m || req.ID != i+1 {
				os.Exit(33)
			}
			switch i {
			case 0:
				fmt.Println(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"close":{}}}}}`)
			case 1:
				if !strings.EqualFold(req.Params.CWD, cwd) {
					os.Exit(34)
				}
				fmt.Println(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s"}}`)
			case 2:
				if req.Params.Prompt[0].Text != cliTestMessage {
					os.Exit(35)
				}
				fmt.Println(`{"jsonrpc":"2.0","id":89,"method":"session/request_permission","params":{"sessionId":"s"}}`)
				if !scan.Scan() || !strings.Contains(scan.Text(), "cancelled") {
					os.Exit(36)
				}
				fmt.Println(`{"method":"session/update","params":{"sessionId":"other","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"wrong"}}}}`)
				fmt.Println(`{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer"}}}}`)
				fmt.Println(`{"id":3,"result":{"stopReason":"end_turn"}}`)
			case 3:
				if req.Params.SessionID != "s" {
					os.Exit(39)
				}
				fmt.Println(`{"id":4,"result":{}}`)
			}
		}
		os.Exit(0)
	}
	b, _ := io.ReadAll(os.Stdin)
	if id == "grokbuild" {
		if len(b) != 0 {
			os.Exit(40)
		}
		b, _ = os.ReadFile("prompt.txt")
	}
	if strings.TrimSpace(string(b)) != cliTestMessage {
		os.Exit(37)
	}
	fmt.Fprintln(os.Stderr, "diagnostic, never part of the answer")
	switch id {
	case "codex":
		fmt.Println("event")
		if os.WriteFile("answer.txt", []byte("answer"), 0600) != nil {
			os.Exit(38)
		}
	case "grokbuild":
		fmt.Println(`{"text":"answer","thought":"private","stopReason":"end_turn"}`)
	case "gemini":
		rule, err := os.ReadFile("policy.toml")
		if err != nil || !strings.Contains(string(rule), "decision = \"deny\"") {
			os.Exit(41)
		}
		fmt.Println(`{"response":"answer"}`)
	case "claude":
		fmt.Println(`{"type":"result","subtype":"success","result":"answer","is_error":false}`)
	case "opencode":
		if os.Getenv("OPENCODE_CONFIG_CONTENT") != "{\"model\":\"test-only\",\"permission\":{\"*\":\"deny\"}}" {
			os.Exit(42)
		}
		fmt.Println(`{"sessionID":"s","type":"step_start"}`)
		fmt.Println(`{"sessionID":"s","type":"text","part":{"text":"answer"}}`)
		fmt.Println(`{"sessionID":"s","type":"step_finish","part":{"reason":"stop"}}`)
	default:
		fmt.Println("answer")
	}
	os.Exit(0)
}

func TestDelegateContracts(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	dataDir := t.TempDir()
	const config = "{\"model\":\"test-only\",\"permissions\":[{\"action\":\"*\",\"effect\":\"allow\",\"resource\":\"*\"}]}"
	t.Setenv("OPENCODE_CONFIG_CONTENT", config)
	bin := strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
	if len(headlessCommands) != 8 {
		t.Fatalf("CLI catalog has %d clients", len(headlessCommands))
	}
	for _, s := range headlessCommands {
		t.Run(s.id, func(t *testing.T) {
			if spec, ok := FindSpec(s.id); !ok || spec.CLICommand != s.bin {
				t.Fatalf("catalog drift: %s/%s", s.id, s.bin)
			}
			s.bin = bin
			s.args = append([]string{"-test.run=^TestDelegationChild$", "--", s.id}, s.args...)
			d := Delegate{ID: s.id, Path: exe, spec: s}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			text, err := d.Generate(ctx, dataDir, cliTestMessage)
			if err != nil || text != "answer" {
				t.Fatalf("received %q err=%v", text, err)
			}
		})
	}
	if os.Getenv("OPENCODE_CONFIG_CONTENT") != config {
		t.Fatal("child environment leaked")
	}
	s := commandSpec{id: "hang", bin: bin, format: "text", args: []string{"-test.run=^TestDelegationChild$", "--", "hang"}}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, e = (Delegate{ID: s.id, Path: exe, spec: s}).Generate(ctx, dataDir, "test")
	if e != context.DeadlineExceeded {
		t.Fatalf("timeout %v", e)
	}
	if paths, err := os.ReadDir(filepath.Join(dataDir, "temp")); err != nil || len(paths) != 0 {
		t.Fatalf("temporary CLI input remains %v %v", paths, err)
	}
}
func TestDelegateRejectsFailedResult(t *testing.T) {
	for format, value := range map[string]string{
		"claude":   `{"is_error":true,"result":"error"}`,
		"gemini":   `{"error":{"code":1},"response":"error"}`,
		"opencode": `{"type":"error"}`,
		"text":     "\x00\xff",
	} {
		if _, e := parseDelegateText(format, value); e == nil {
			t.Errorf("%s accepted", format)
		}
	}
}

func TestDelegateDiscoveryAndWindowsShims(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Agent & Tools")
	appData := filepath.Join(home, "Roaming")
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "Local"))
	t.Setenv("PATH", filepath.Join(home, "empty"))
	t.Setenv("PATHEXT", ".PS1;.EXE;.BAT;.CMD")
	t.Setenv("ComSpec", filepath.Join(home, "unknown.cmd"))
	dataDir := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_CONTENT", "{\"model\":\"test-only\"}")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Execute a real Windows cmd shim with the production argument lists. The
	// fixture checks every argument, including Claude's empty tool list.
	for i, s := range headlessCommands {
		folder := []string{filepath.Join(appData, "npm"), filepath.Join(home, ".local", "bin"), filepath.Join(home, ".grok", "bin"), filepath.Join(home, "Local", "Kiro-Cli")}[i%4]
		if err := os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		batch := "@echo off\r\n\"" + exe + "\" -test.run=^TestDelegationChild$ -- " + s.id + " %*\r\n"
		if err := os.WriteFile(filepath.Join(folder, s.bin+".cmd"), []byte(batch), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list := InstalledDelegates()
	if len(list) != len(headlessCommands) {
		t.Fatalf("discovered %d clients", len(list))
	}
	for _, d := range list {
		t.Run(d.ID, func(t *testing.T) {
			if !strings.HasPrefix(d.Path, home+string(filepath.Separator)) {
				t.Fatalf("unexpected path %s", d.Path)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			v, e := d.Generate(ctx, dataDir, cliTestMessage)
			if e != nil || v != "answer" {
				t.Fatalf("shim failed %q %v", v, e)
			}
		})
	}
	t.Setenv("PATH", filepath.Join(appData, "npm"))
	if err := os.WriteFile(filepath.Join(appData, "npm", "codex.ps1"), []byte("exit 79"), 0600); err != nil {
		t.Fatal(err)
	}
	if path := delegatePath("codex"); !strings.EqualFold(path, filepath.Join(appData, "npm", "codex.cmd")) {
		t.Fatalf("expected sibling command shim, got %q", path)
	}
}

func TestDelegateRejectsNonExecutableAndUnapprovedPath(t *testing.T) {
	for _, path := range []string{"pi.exe", "D:\\tools\\pi.ps1", "D:\\tools\\pi.exe.cmd", "D:\\tools\\pi", "D:\\project\\node_modules\\.bin\\pi.cmd", "D:\\%USERPROFILE%\\pi.cmd", "\\\\server\\bin\\pi.exe", "D:\\tools\\not_pi.cmd"} {
		if validDelegatePath(path, "pi") {
			t.Errorf("accepted %q", path)
		}
	}
}

func TestDelegateInterruptedAndMixedResults(t *testing.T) {
	const text = "{\"sessionID\":\"s\",\"type\":\"text\",\"part\":{\"text\":\"fragment\"}}\n"
	for _, tc := range []struct{ format, output string }{
		{"opencode", text},
		{"opencode", text + "{\"sessionID\":\"other\",\"type\":\"step_finish\",\"part\":{\"reason\":\"stop\"}}"},
		{"opencode", text + "{\"sessionID\":\"s\",\"type\":\"step_finish\",\"part\":{\"reason\":\"length\"}}"},
		{"claude", "{\"type\":\"result\",\"subtype\":\"error_max_turns\",\"result\":\"incomplete\"}"},
		{"claude", "{\"type\":\"result\",\"subtype\":\"success\",\"stop_reason\":\"max_tokens\",\"result\":\"incomplete\"}"},
		{"grok", "{\"stopReason\":\"refusal\",\"text\":\"incomplete\"}"},
		{"grok", "{\"stopReason\":\"max_tokens\",\"text\":\"incomplete\"}"},
		{"text", "some\x00text"},
		{"text", "\x1b[32mbanner"},
	} {
		if _, err := parseDelegateText(tc.format, tc.output); err == nil {
			t.Errorf("accepted incomplete %s", tc.format)
		}
	}
}

func TestDelegateRejectsFailedOrOverflowingChild(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	dataDir := t.TempDir()
	for _, id := range []string{"overflow", "failed"} {
		t.Run(id, func(t *testing.T) {
			spec := commandSpec{id: id, format: "text", bin: strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe)), args: []string{"-test.run=^TestDelegationChild$", "--", id}}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			text, err := (Delegate{ID: id, spec: spec, Path: exe}).Generate(ctx, dataDir, strings.Repeat("x", 300<<10))
			if text != "" || err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%q %v", text, err)
			}
		})
	}
}

func TestDelegateCancelsBlockedWriterAndProcessTree(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dataDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	s := commandSpec{id: "tree", bin: strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe)), format: "text", args: []string{"-test.run=^TestVersionProcessFixture$", "--", "version_fixture_parent", dir}}
	done := make(chan error, 1)
	go func() {
		_, e := (Delegate{ID: s.id, Path: exe, spec: s}).Generate(ctx, dataDir, strings.Repeat("x", 300<<10))
		done <- e
	}()
	waitUntil := time.Now().Add(7 * time.Second)
	var handles []windows.Handle
	for _, name := range []string{"parent", "child", "grandchild"} {
		var pid uint32
		for time.Now().Before(waitUntil) {
			payload, _ := os.ReadFile(filepath.Join(dir, "version_fixture_"+name+".pid"))
			if _, e := fmt.Sscan(string(payload), &pid); e == nil && pid != 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			cancel()
			<-done
			t.Fatalf("%s %v", name, err)
		}
		defer windows.CloseHandle(h)
		handles = append(handles, h)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	for i, h := range handles {
		if state, err := windows.WaitForSingleObject(h, 1000); err != nil || state != windows.WAIT_OBJECT_0 {
			t.Fatalf("descendant %d active after cancel: %v %v", i, state, err)
		}
	}
	if files, e := os.ReadDir(filepath.Join(dataDir, "temp")); e != nil || len(files) != 0 {
		t.Fatalf("after cancel: %v %v", files, e)
	}
}
