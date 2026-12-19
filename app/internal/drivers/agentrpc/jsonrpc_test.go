package agentrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

func TestRPCConnBidirectionalWithAndWithoutVersion(t *testing.T) {
	t.Parallel()

	for _, includeVersion := range []bool{true, false} {
		includeVersion := includeVersion
		name := "versionless"
		if includeVersion {
			name = "jsonrpc_2_0"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			srvToCliR, srvToCliW := io.Pipe()
			cliToSrvR, cliToSrvW := io.Pipe()

			notifCh := make(chan string, 4)
			var serverReplyMu sync.Mutex
			serverReplies := make(map[string]map[string]any)
			serverReplyDone := make(chan struct{}, 2)

			conn := newRPCConn(
				srvToCliR,
				cliToSrvW,
				includeVersion,
				func(method string, params json.RawMessage) {
					notifCh <- method + ":" + string(params)
				},
				func(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) (any, error) {
					if method == "server/fail" {
						return nil, &rpcError{Code: -32042, Message: "declined"}
					}
					return map[string]any{"echo": method, "id": canonicalReqID(id)}, nil
				},
				nil,
			)
			defer conn.Close()

			// Mock peer reading client->server frames and writing server->client frames.
			peerDone := make(chan struct{})
			go func() {
				defer close(peerDone)
				defer srvToCliW.Close()
				br := bufio.NewReader(cliToSrvR)
				for {
					line, err := readLineLimited(br, maxRPCLineBytes)
					if err != nil {
						return
					}
					var msg map[string]json.RawMessage
					if json.Unmarshal(line, &msg) != nil {
						continue
					}
					_, hasVer := msg["jsonrpc"]
					if includeVersion && !hasVer {
						t.Errorf("expected outgoing jsonrpc field, got %s", string(line))
					}
					if !includeVersion && hasVer {
						t.Errorf("expected versionless outgoing frame, got %s", string(line))
					}

					if methodRaw, hasMethod := msg["method"]; hasMethod {
						var method string
						_ = json.Unmarshal(methodRaw, &method)
						if idRaw, hasID := msg["id"]; hasID {
							var reply map[string]any
							if includeVersion {
								reply = map[string]any{"jsonrpc": "2.0", "id": idRaw, "result": map[string]any{"ok": method}}
							} else {
								reply = map[string]any{"id": idRaw, "result": map[string]any{"ok": method}}
							}
							b, _ := json.Marshal(reply)
							_, _ = srvToCliW.Write(append(b, '\n'))
						}
					} else if idRaw, hasID := msg["id"]; hasID {
						var full map[string]any
						_ = json.Unmarshal(line, &full)
						serverReplyMu.Lock()
						serverReplies[canonicalReqID(idRaw)] = full
						serverReplyMu.Unlock()
						serverReplyDone <- struct{}{}
					}
				}
			}()

			// 1. Concurrent client->server Calls.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			var wg sync.WaitGroup
			for _, m := range []string{"ping/a", "ping/b"} {
				m := m
				wg.Add(1)
				go func() {
					defer wg.Done()
					var out struct {
						OK string `json:"ok"`
					}
					if err := conn.Call(ctx, m, map[string]any{"k": m}, &out); err != nil {
						t.Errorf("Call(%s) failed: %v", m, err)
						return
					}
					if out.OK != m {
						t.Errorf("Call(%s) got %q, want %q", m, out.OK, m)
					}
				}()
			}
			wg.Wait()

			// 2. Server->client notification (test both with and without jsonrpc field).
			_, _ = srvToCliW.Write([]byte(`{"method":"progress","params":{"step":1}}` + "\n"))
			select {
			case got := <-notifCh:
				if !strings.HasPrefix(got, "progress:") {
					t.Fatalf("unexpected notification: %s", got)
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for notification")
			}

			// 3. Server->client bidirectional requests (numeric 0 ID and string ID).
			_, _ = srvToCliW.Write([]byte(`{"jsonrpc":"2.0","id":0,"method":"server/ask","params":{}}` + "\n"))
			_, _ = srvToCliW.Write([]byte(`{"id":"req-err","method":"server/fail","params":{}}` + "\n"))

			for i := 0; i < 2; i++ {
				select {
				case <-serverReplyDone:
				case <-ctx.Done():
					t.Fatal("timed out waiting for server request replies")
				}
			}

			serverReplyMu.Lock()
			r0 := serverReplies["0"]
			rErr := serverReplies["req-err"]
			serverReplyMu.Unlock()

			if r0 == nil {
				t.Fatal("missing reply for numeric id 0")
			}
			resMap, _ := r0["result"].(map[string]any)
			if resMap["echo"] != "server/ask" || resMap["id"] != "0" {
				t.Fatalf("unexpected reply for id 0: %#v", r0)
			}
			if rErr == nil {
				t.Fatal("missing reply for string id req-err")
			}
			errMap, _ := rErr["error"].(map[string]any)
			if errMap == nil || errMap["code"] != float64(-32042) {
				t.Fatalf("unexpected error reply for req-err: %#v", rErr)
			}

			_ = conn.Close()
			_ = cliToSrvR.Close()
			<-peerDone
		})
	}
}

func TestRPCConnLargeLineOver1MB(t *testing.T) {
	t.Parallel()

	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()

	conn := newRPCConn(srvToCliR, cliToSrvW, true, nil, nil, nil)
	defer conn.Close()

	largePayload := strings.Repeat("A", 1500*1024) // 1.5 MiB single JSON line

	go func() {
		defer srvToCliW.Close()
		br := bufio.NewReader(cliToSrvR)
		line, err := readLineLimited(br, maxRPCLineBytes)
		if err != nil {
			return
		}
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(line, &req)
		resp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"blob": largePayload},
		})
		_, _ = srvToCliW.Write(append(resp, '\n'))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var out struct {
		Blob string `json:"blob"`
	}
	if err := conn.Call(ctx, "big/echo", nil, &out); err != nil {
		t.Fatalf("Call with >1MB response failed: %v", err)
	}
	if len(out.Blob) != len(largePayload) {
		t.Fatalf("blob length mismatch: got %d, want %d", len(out.Blob), len(largePayload))
	}
	_ = cliToSrvR.Close()
}

func TestReadLineLimitedEnforcesCap(t *testing.T) {
	t.Parallel()

	raw := bytes.Repeat([]byte("x"), 2048)
	br := bufio.NewReaderSize(bytes.NewReader(raw), 64)
	if _, err := readLineLimited(br, 1024); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}
}

type failingReadCloser struct {
	err error
}

func (f failingReadCloser) Read([]byte) (int, error) { return 0, f.err }
func (f failingReadCloser) Close() error             { return nil }

func TestRPCConnOnDisconnectUnexpectedVsExplicitClose(t *testing.T) {
	t.Parallel()

	t.Run("unexpected_eof", func(t *testing.T) {
		t.Parallel()
		srvToCliR, srvToCliW := io.Pipe()
		cliToSrvR, cliToSrvW := io.Pipe()
		defer cliToSrvR.Close()

		disconnCh := make(chan error, 2)
		conn := newRPCConn(srvToCliR, cliToSrvW, true, nil, nil, func(err error) {
			disconnCh <- err
		})
		defer conn.Close()

		_ = srvToCliW.Close()

		select {
		case err := <-disconnCh:
			if !errors.Is(err, io.EOF) {
				t.Fatalf("expected io.EOF on unexpected pipe close, got %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for onDisconnect callback")
		}
		<-conn.Done()
		if len(disconnCh) != 0 {
			t.Fatalf("expected onDisconnect to fire once, got extra %d calls", len(disconnCh))
		}
	})

	t.Run("pipe_read_error_and_line_too_long", func(t *testing.T) {
		t.Parallel()
		for _, wantErr := range []error{errors.New("broken pipe"), ErrLineTooLong} {
			wantErr := wantErr
			_, cliToSrvW := io.Pipe()
			disconnCh := make(chan error, 2)
			conn := newRPCConn(failingReadCloser{err: wantErr}, cliToSrvW, true, nil, nil, func(err error) {
				disconnCh <- err
			})
			select {
			case gotErr := <-disconnCh:
				if !errors.Is(gotErr, wantErr) {
					t.Fatalf("onDisconnect err = %v, want %v", gotErr, wantErr)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out waiting for onDisconnect(%v)", wantErr)
			}
			_ = conn.Close()
		}
	})

	t.Run("explicit_close_does_not_fire", func(t *testing.T) {
		t.Parallel()
		srvToCliR, srvToCliW := io.Pipe()
		cliToSrvR, cliToSrvW := io.Pipe()
		defer srvToCliW.Close()
		defer cliToSrvR.Close()

		fired := make(chan error, 1)
		conn := newRPCConn(srvToCliR, cliToSrvW, true, nil, nil, func(err error) {
			fired <- err
		})
		if err := conn.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		select {
		case err := <-fired:
			t.Fatalf("onDisconnect must not fire on explicit Close(), got %v", err)
		default:
		}
	})
}

func TestDisarmQuotedSlashCommands(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "leading_commands",
			in:   "/plan\n/review check this\n/goal ship it",
			want: "/\u2060plan\n/\u2060review check this\n/\u2060goal ship it",
		},
		{
			name: "inline_and_quoted",
			in:   "> /compact and `/model` or (/effort) plus /resume, /clear.",
			want: "> /\u2060compact and `/\u2060model` or (/\u2060effort) plus /\u2060resume, /\u2060clear.",
		},
		{
			name: "preserve_urls_and_paths",
			in:   "See https://example.com/plan and /usr/local/plan and src/review and /plan/v1 and /planning.",
			want: "See https://example.com/plan and /usr/local/plan and src/review and /plan/v1 and /planning.",
		},
		{
			name: "idempotent",
			in:   "/\u2060plan and /\u2060review",
			want: "/\u2060plan and /\u2060review",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DisarmQuotedSlashCommands(tc.in); got != tc.want {
				t.Fatalf("DisarmQuotedSlashCommands(%q)\ngot:  %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTranslatePathForEnvEdgeCases(t *testing.T) {
	t.Parallel()

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	wsl22 := envscan.Environment{ID: "wsl:ubuntu-22.04:ssx", Kind: envscan.KindWSL, Distro: "Ubuntu-22.04"}
	wsl24 := envscan.Environment{ID: "wsl:ubuntu-24.04:root", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04"}

	if got, err := envscan.TranslatePathForEnv(`D:\code\ssx\agent_deck`, wsl22); err != nil || got != "/mnt/d/code/ssx/agent_deck" {
		t.Fatalf("win->wsl drive translation: got (%q, %v)", got, err)
	}
	if got, err := envscan.TranslatePathForEnv(`\\wsl.localhost\Ubuntu-22.04\home\ssx\repo`, wsl22); err != nil || got != "/home/ssx/repo" {
		t.Fatalf("unc->same wsl translation: got (%q, %v)", got, err)
	}
	if _, err := envscan.TranslatePathForEnv(`\\wsl.localhost\Ubuntu-22.04\home\ssx\repo`, wsl24); err == nil {
		t.Fatal("expected cross-distro WSL path translation to fail")
	}
	if got, err := envscan.TranslatePathForEnv("/mnt/d/code/ssx/agent_deck", winEnv); err != nil || got != `D:\code\ssx\agent_deck` {
		t.Fatalf("wsl mount->win translation: got (%q, %v)", got, err)
	}
	if _, err := envscan.TranslatePathForEnv("/home/ssx/repo", winEnv); err == nil {
		t.Fatal("expected unix-only path for Windows target to fail")
	}
}

func TestBuildWSLProcessArgs(t *testing.T) {
	t.Parallel()

	env := envscan.Environment{
		ID:      "wsl:ubuntu-22.04:ssx",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu-22.04",
		HomeDir: `\\wsl.localhost\Ubuntu-22.04\home\ssx`,
	}

	args, err := buildWSLProcessArgs(
		env,
		"/mnt/d/code/repo",
		"/home/ssx/.nvm/versions/node/v22.14.0/bin/codex",
		[]string{"app-server", "--listen", "stdio://"},
		map[string]string{"FOO": "bar=baz", "AGY_CLI_DISABLE_AUTO_UPDATE": "true"},
	)
	if err != nil {
		t.Fatalf("buildWSLProcessArgs failed: %v", err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"-d Ubuntu-22.04", "-u ssx", "--cd /mnt/d/code/repo", "/bin/sh -c", "/home/ssx/.nvm/versions/node/v22.14.0/bin", "/usr/bin/env", "FOO=bar=baz", "app-server"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in wsl args: %v", want, args)
		}
	}

	relArgs, err := buildWSLProcessArgs(env, "", "agy", []string{"acp", "--stdio"}, nil)
	if err != nil {
		t.Fatalf("buildWSLProcessArgs relative failed: %v", err)
	}
	relJoined := strings.Join(relArgs, " ")
	if !strings.Contains(relJoined, "--cd ~") || !strings.Contains(relJoined, "/bin/sh -lc") {
		t.Fatalf("expected login shell + home cd for relative binary, got %v", relArgs)
	}
}

func TestDiscoverRuntimesPassive(t *testing.T) {
	t.Parallel()

	winHome := t.TempDir()
	winLocal := filepath.Join(winHome, "AppData", "Local")
	mustTouchFile(t, filepath.Join(winHome, ".gemini", "antigravity-cli", "bin", "agy.exe"))
	mustTouchFile(t, filepath.Join(winLocal, "OpenAI", "Codex", "bin", "0.145.0", "codex.exe"))
	mustTouchFile(t, filepath.Join(winLocal, "OpenAI", "Codex", "bin", "0.147.0", "codex.exe"))

	wslHome := t.TempDir()
	mustTouchFile(t, filepath.Join(wslHome, ".local", "bin", "agy"))
	mustTouchFile(t, filepath.Join(wslHome, ".nvm", "versions", "node", "v20.11.0", "bin", "codex"))
	mustTouchFile(t, filepath.Join(wslHome, ".nvm", "versions", "node", "v22.14.0", "bin", "codex"))

	envs := []envscan.Environment{
		{
			ID:              "windows",
			Kind:            envscan.KindWindows,
			HomeDir:         winHome,
			LocalAppDataDir: winLocal,
			Available:       true,
		},
		{
			ID:        "wsl:ubuntu-22.04:ssx",
			Kind:      envscan.KindWSL,
			Distro:    "Ubuntu-22.04",
			HomeDir:   wslHome,
			Available: true,
		},
	}

	got := DiscoverRuntimes(envs)
	if len(got) != 4 {
		t.Fatalf("expected 4 runtime entries, got %d", len(got))
	}

	byKey := make(map[string]DiscoveredRuntime, len(got))
	for _, r := range got {
		byKey[r.Env.ID+"|"+string(r.Harness)] = r
	}

	winAGY := byKey["windows|antigravity_cli"]
	if !winAGY.Available || !strings.HasSuffix(filepath.ToSlash(winAGY.BinaryPath), ".gemini/antigravity-cli/bin/agy.exe") {
		t.Fatalf("unexpected Windows AGY discovery: %+v", winAGY)
	}
	winCodex := byKey["windows|codex"]
	if !winCodex.Available || !strings.Contains(filepath.ToSlash(winCodex.BinaryPath), "0.147.0/codex.exe") {
		t.Fatalf("expected newest Windows Codex 0.147.0, got: %+v", winCodex)
	}
	wslAGY := byKey["wsl:ubuntu-22.04:ssx|antigravity_cli"]
	if !wslAGY.Available || !strings.HasSuffix(wslAGY.BinaryPath, "/.local/bin/agy") {
		t.Fatalf("unexpected WSL AGY discovery: %+v", wslAGY)
	}
	wslCodex := byKey["wsl:ubuntu-22.04:ssx|codex"]
	if !wslCodex.Available || !strings.HasSuffix(wslCodex.BinaryPath, "/.nvm/versions/node/v22.14.0/bin/codex") {
		t.Fatalf("expected newest WSL nvm Codex v22.14.0, got: %+v", wslCodex)
	}
}

func mustTouchFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte("stub"), 0755); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}
