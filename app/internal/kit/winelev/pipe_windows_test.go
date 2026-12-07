//go:build windows

package winelev

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestElevatedRequestLifecycle(t *testing.T) {
	if mode := os.Getenv("AGENT_DECK_TEST_HELPER_MODE"); mode != "" {
		if mode == "early_exit" {
			os.Exit(7)
		}
		if mode == "never_connect" {
			event, err := windows.CreateEvent(nil, 1, 0, nil)
			if err != nil {
				os.Exit(8)
			}
			fmt.Fprintln(os.Stdout, "ready")
			_, _ = windows.WaitForSingleObject(event, windows.INFINITE)
			os.Exit(9)
		}
		RegisterHandler("test.lifecycle", func(ctx context.Context, _ json.RawMessage) (json.RawMessage, bool, error) {
			if mode == "uncooperative" {
				child := exec.Command(os.Args[0], "-test.run=^TestElevatedRequestLifecycle$")
				child.Env = append(os.Environ(), "AGENT_DECK_TEST_HELPER_MODE=never_connect")
				if err := child.Start(); err != nil {
					return nil, false, err
				}
				_ = os.WriteFile(os.Getenv("AGENT_DECK_TEST_HELPER_MARKER"), []byte(strconv.Itoa(child.Process.Pid)), 0600)
				fmt.Fprintln(os.Stdout, "ready")
				event, err := windows.CreateEvent(nil, 1, 0, nil)
				if err != nil {
					return nil, false, err
				}
				_, _ = windows.WaitForSingleObject(event, windows.INFINITE)
			}
			if mode == "active_cancel" {
				fmt.Fprintln(os.Stdout, "ready")
				<-ctx.Done()
				_ = os.WriteFile(os.Getenv("AGENT_DECK_TEST_HELPER_MARKER"), []byte("cancelled"), 0600)
				return nil, false, ctx.Err()
			}
			return json.RawMessage(`{"done":true}`), false, nil
		})
		parent, _ := strconv.ParseUint(os.Getenv("AGENT_DECK_TEST_HELPER_PARENT"), 10, 32)
		_ = serveElevatedPipe(os.Getenv("AGENT_DECK_TEST_HELPER_PIPE"), uint32(parent), os.Getenv("AGENT_DECK_TEST_HELPER_DIGEST"))
		os.Exit(0)
	}

	for _, scenario := range []struct {
		name, mode string
		cancel     bool
		timeoutMS  int64
	}{
		{"success", "success", false, 10000},
		{"early_exit", "early_exit", false, 10000},
		{"cancel_before_connection", "never_connect", true, 10000},
		{"deadline_before_connection", "never_connect", false, 200},
		{"cancel_active_handler", "active_cancel", true, 10000},
		{"cancel_uncooperative_tree", "uncooperative", true, 10000},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			marker := filepath.Join(t.TempDir(), "cancelled.txt")
			var exited <-chan struct{}
			descendant := make(chan windows.Handle, 1)
			launcher := func(exe, params string) (windows.Handle, error) {
				args := strings.Fields(params)
				if len(args) != 4 {
					return 0, fmt.Errorf("unexpected helper arguments: %q", params)
				}
				cmd, ready, done := startElevatedTestHelper(t, scenario.mode, strings.Trim(args[1], `"`), args[2], args[3], marker)
				exited = done
				if scenario.cancel {
					go func() {
						select {
						case <-ready:
							if scenario.mode == "uncooperative" {
								b, _ := os.ReadFile(marker)
								pid, _ := strconv.ParseUint(string(b), 10, 32)
								handle, _ := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
								descendant <- handle
							}
							cancel()
						case <-done:
						}
					}()
				}
				return windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
			}
			start := time.Now()
			resp, err := executeElevatedWithLauncher(ctx, Request{Op: "test.lifecycle", TimeoutMS: scenario.timeoutMS}, launcher)
			if time.Since(start) > 9*time.Second {
				t.Fatalf("helper cleanup exceeded its bound: %v", err)
			}
			if scenario.mode == "success" {
				if err != nil || !resp.OK || string(resp.Payload) != `{"done":true}` {
					t.Fatalf("successful request failed: %+v %v", resp, err)
				}
			} else if err == nil {
				t.Fatal("failed or cancelled request was reported successful")
			}
			if scenario.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation was lost: %v", err)
			}
			if scenario.name == "deadline_before_connection" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline was lost: %v", err)
			}
			select {
			case <-exited:
			case <-time.After(time.Second):
				t.Fatal("request returned while its helper was still running")
			}
			if scenario.mode == "active_cancel" {
				if b, err := os.ReadFile(marker); err != nil || string(b) != "cancelled" {
					t.Fatalf("active handler did not finish cancellation: %q %v", b, err)
				}
			}
			if scenario.mode == "uncooperative" {
				select {
				case process := <-descendant:
					if process == 0 {
						t.Fatal("could not observe the owned descendant before cancellation")
					}
					defer windows.CloseHandle(process)
					status, err := windows.WaitForSingleObject(process, 1000)
					if err != nil || status != windows.WAIT_OBJECT_0 {
						t.Fatalf("cancelled helper left a live descendant: %d %v", status, err)
					}
				default:
					t.Fatal("uncooperative handler did not start its descendant")
				}
			}
		})
	}

	t.Run("already_cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := executeElevatedWithLauncher(ctx, Request{}, func(string, string) (windows.Handle, error) {
			t.Fatal("already-cancelled request launched a helper")
			return 0, nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected cancelled result: %v", err)
		}
	})
}

func startElevatedTestHelper(t *testing.T, mode, pipe, parent, digest, marker string) (*exec.Cmd, <-chan struct{}, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestElevatedRequestLifecycle$")
	cmd.Env = append(os.Environ(), "AGENT_DECK_TEST_HELPER_MODE="+mode, "AGENT_DECK_TEST_HELPER_PIPE="+pipe,
		"AGENT_DECK_TEST_HELPER_PARENT="+parent, "AGENT_DECK_TEST_HELPER_DIGEST="+digest, "AGENT_DECK_TEST_HELPER_MARKER="+marker)
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	ready, scanned, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(scanned)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			if scanner.Text() == "ready" {
				close(ready)
				return
			}
		}
	}()
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Error("owned test helper did not exit")
		}
		select {
		case <-scanned:
		case <-time.After(time.Second):
			t.Error("owned helper output reader did not exit")
		}
	})
	return cmd, ready, exited
}

func TestElevatedPipeCancellationBeforeRequest(t *testing.T) {
	pipe, cancelEvent, name, err := newRestrictedPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pipe)
	defer windows.CloseHandle(cancelEvent)
	_, _, exited := startElevatedTestHelper(t, "success", name, strconv.Itoa(os.Getpid()), "unused", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := connectPipe(ctx, pipe); err != nil {
		t.Fatal(err)
	}
	if err := windows.SetEvent(cancelEvent); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal("helper did not observe cancellation before request delivery")
	}
}

func TestElevatedPipeCancellationLifecycle(t *testing.T) {
	const op = "test.wait_for_cancel"
	if pipe := os.Getenv("AGENT_DECK_TEST_ELEV_PIPE"); pipe != "" {
		RegisterHandler(op, func(ctx context.Context, _ json.RawMessage) (json.RawMessage, bool, error) {
			fmt.Fprintln(os.Stdout, "ready")
			<-ctx.Done()
			_ = os.WriteFile(os.Getenv("AGENT_DECK_TEST_ELEV_MARKER"), []byte("cancelled"), 0600)
			return nil, false, ctx.Err()
		})
		parent, _ := strconv.ParseUint(os.Getenv("AGENT_DECK_TEST_ELEV_PARENT"), 10, 32)
		_ = serveElevatedPipe(pipe, uint32(parent), os.Getenv("AGENT_DECK_TEST_ELEV_DIGEST"))
		os.Exit(0)
	}
	pipe, cancelEvent, name, err := newRestrictedPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pipe)
	defer windows.CloseHandle(cancelEvent)
	raw, _ := json.Marshal(Request{Op: op, TimeoutMS: 10000})
	sum := sha256.Sum256(raw)
	marker := t.TempDir() + `\cancelled.txt`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestElevatedPipeCancellationLifecycle$")
	cmd.Env = append(os.Environ(), "AGENT_DECK_TEST_ELEV_PIPE="+name, "AGENT_DECK_TEST_ELEV_PARENT="+strconv.Itoa(os.Getpid()), "AGENT_DECK_TEST_ELEV_DIGEST="+hex.EncodeToString(sum[:]), "AGENT_DECK_TEST_ELEV_MARKER="+marker)
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() { cancel(); <-done }()
	if err := connectPipe(ctx, pipe); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(ctx, pipe, raw); err != nil {
		t.Fatal(err)
	}
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(output)
		ready <- scanner.Scan() && scanner.Text() == "ready"
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("helper handler did not start")
		}
	case <-ctx.Done():
		t.Fatal("helper handler start timed out")
	}
	if err := windows.SetEvent(cancelEvent); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("cancelled helper did not exit")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "cancelled" {
		t.Fatalf("handler did not observe cancellation: %q %v", b, err)
	}
}
