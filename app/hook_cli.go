package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// handleEarlyHookAndSkillsCLI runs zero-UI / zero-DB CLI subcommands before flag parsing or MyGo startup:
//   - `agent_deck hook <agent> [event]` — fast native Windows/WSL lifecycle hook emitter (eliminates cmd+curl)
//   - `agent_deck skills get <topic>` / `agent_deck skills list` — version-locked built-in orchestration guides
func handleEarlyHookAndSkillsCLI(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "hook":
		return true, runAgentHookCLI(args[1:])
	case "skills":
		return true, runSkillsCLI(args[1:])
	default:
		return false, 0
	}
}

type hookEndpointCoord struct {
	Endpoint string `json:"endpoint"`
	Token    string `json:"token,omitempty"`
}

func runAgentHookCLI(args []string) int {
	agentID := "unknown"
	eventHint := ""
	if len(args) >= 1 {
		agentID = strings.ToLower(strings.TrimSpace(args[0]))
	}
	if len(args) >= 2 {
		eventHint = strings.TrimSpace(args[1])
	}

	// Always emit the exact stdout contract expected by AGY before exiting.
	// CRITICAL: AGY PreToolUse MUST print empty stdout (even "{}" overrides its built-in reviewer!).
	emitHookReply := func() {
		if agentID == "antigravity" || agentID == "antigravity_cli" || agentID == "agy" {
			switch strings.ToLower(eventHint) {
			case "pretooluse", "pre_tool_use":
				// Intentionally empty stdout.
				return
			case "stop":
				_, _ = io.WriteString(os.Stdout, `{"decision":""}`)
				return
			default:
				_, _ = io.WriteString(os.Stdout, `{}`)
				return
			}
		}
	}

	// Gate strictly on AGENT_DECK_SESSION_ID so external terminals outside AgentDeck are 0-cost no-op.
	sessionID := strings.TrimSpace(os.Getenv("AGENT_DECK_SESSION_ID"))
	if sessionID == "" {
		emitHookReply()
		return 0
	}

	// Bounded streaming stdin JSON reader (firstByte 2s / idle 1s / total 3s) so Windows AGY
	// never hangs when it leaves child stdin open after writing one JSON object.
	rawPayload := readBoundedHookStdin(os.Stdin, 2*time.Second, 1*time.Second, 3*time.Second, 256<<10)

	endpoint, token := resolveHookEndpoint()
	if endpoint == "" {
		emitHookReply()
		return 0
	}

	bodyMap := map[string]any{
		"agentId":    agentID,
		"sessionId":  sessionID,
		"eventName":  eventHint,
		"workDir":    strings.TrimSpace(os.Getenv("AGENT_DECK_WORK_DIR")),
		"receivedAt": time.Now().UTC().Format(time.RFC3339Nano),
	}
	if len(rawPayload) > 0 {
		var parsed any
		if json.Unmarshal(rawPayload, &parsed) == nil {
			bodyMap["payload"] = parsed
		} else {
			bodyMap["raw"] = string(rawPayload)
		}
	}
	encoded, err := json.Marshal(bodyMap)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		targetURL := strings.TrimRight(endpoint, "/") + "/hook/" + agentID
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(encoded))
		if reqErr == nil {
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("X-AgentDeck-Hook-Token", token)
			}
			client := &http.Client{
				Timeout:   2 * time.Second,
				Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
			}
			resp, postErr := client.Do(req)
			if postErr == nil && resp != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
			}
		}
	}

	// Fail-open: hook telemetry must NEVER block or fail the host coding agent.
	emitHookReply()
	return 0
}

// readBoundedHookStdin reads one JSON object or bounded payload without blocking forever when
// the parent process keeps stdin open (Windows AGY hook behavior).
func readBoundedHookStdin(r io.Reader, firstByteTimeout, idleTimeout, totalTimeout time.Duration, maxBytes int) []byte {
	if r == nil {
		return nil
	}
	// If stdin is a TTY/character device with nothing piped, skip waiting.
	if f, ok := r.(*os.File); ok {
		if st, err := f.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) != 0 {
			return nil
		}
	}
	chunkCh := make(chan []byte, 8)
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case chunkCh <- cp:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()

	var out bytes.Buffer
	totalTimer := time.NewTimer(totalTimeout)
	defer totalTimer.Stop()
	stepTimer := time.NewTimer(firstByteTimeout)
	defer stepTimer.Stop()

	for {
		select {
		case chunk := <-chunkCh:
			remain := maxBytes - out.Len()
			if remain > 0 {
				if len(chunk) > remain {
					chunk = chunk[:remain]
				}
				out.Write(chunk)
			}
			trimmed := bytes.TrimSpace(out.Bytes())
			if len(trimmed) > 0 && json.Valid(trimmed) {
				return trimmed
			}
			if out.Len() >= maxBytes {
				return bytes.TrimSpace(out.Bytes())
			}
			if !stepTimer.Stop() {
				select {
				case <-stepTimer.C:
				default:
				}
			}
			stepTimer.Reset(idleTimeout)
		case <-doneCh:
			for {
				select {
				case chunk := <-chunkCh:
					if out.Len() < maxBytes {
						out.Write(chunk)
					}
				default:
					return bytes.TrimSpace(out.Bytes())
				}
			}
		case <-stepTimer.C:
			return bytes.TrimSpace(out.Bytes())
		case <-totalTimer.C:
			return bytes.TrimSpace(out.Bytes())
		}
	}
}

func resolveHookEndpoint() (endpoint, token string) {
	return resolveHookEndpointWith(os.Getenv, os.Executable, os.UserConfigDir)
}

func resolveHookEndpointWith(
	getenv func(string) string,
	executable func() (string, error),
	userConfigDir func() (string, error),
) (endpoint, token string) {
	if getenv != nil {
		endpoint = strings.TrimSpace(getenv("AGENT_DECK_HOOK_ENDPOINT"))
		token = strings.TrimSpace(getenv("AGENT_DECK_HOOK_TOKEN"))
		if endpoint != "" {
			return endpoint, token
		}
		if coordFile := strings.TrimSpace(getenv("AGENT_DECK_HOOK_COORD_FILE")); coordFile != "" {
			if ep, tok := readHookEndpointCoordFile(coordFile); ep != "" {
				return ep, tok
			}
			return "", ""
		}
	}
	if executable != nil {
		if exePath, err := executable(); err == nil && strings.TrimSpace(exePath) != "" {
			portableCoord := filepath.Join(filepath.Dir(exePath), "data", "hook_endpoint.json")
			if ep, tok := readHookEndpointCoordFile(portableCoord); ep != "" {
				return ep, tok
			}
		}
	}
	if userConfigDir != nil {
		if cfgDir, err := userConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
			defaultCoord := filepath.Join(cfgDir, "agent_deck", "hook_endpoint.json")
			if ep, tok := readHookEndpointCoordFile(defaultCoord); ep != "" {
				return ep, tok
			}
		}
	}
	return "", ""
}

func readHookEndpointCoordFile(path string) (endpoint, token string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var coord hookEndpointCoord
	if json.Unmarshal(raw, &coord) != nil {
		return "", ""
	}
	return strings.TrimSpace(coord.Endpoint), strings.TrimSpace(coord.Token)
}

var embeddedSkillGuides = map[string]string{
	"review_loop": `# AgentDeck AGY × Codex Orchestration Guide

Use AgentDeck MCP tools to coordinate planning/implementation (AGY) with independent read-only code review (Codex):

1. Inspect active tasks: call ` + "`workflow_list_tasks`" + ` or ` + "`workflow_get_task`" + `.
2. After finishing a development round and running verification, call ` + "`workflow_submit_for_review`" + ` with ` + "`task_id`" + ` to trigger an isolated read-only Codex review against the turn checkpoint and base diff.
3. End your turn after submitting — do NOT poll in a loop. AgentDeck wakes/feeds back selected findings when Codex completes.
4. Retrieve structured findings via ` + "`workflow_list_findings`" + ` and record confirmed architectural decisions via ` + "`workflow_record_decision`" + `.
`,
	"hooks": `# AgentDeck Native Lifecycle Hooks

AgentDeck installs environment-gated hooks (` + "`AGENT_DECK_SESSION_ID`" + `) so sessions outside AgentDeck incur zero overhead:

- AGY (` + "`~/.gemini/config/hooks.json`" + `): ` + "`PreInvocation`" + `, ` + "`PostInvocation`" + `, ` + "`PreToolUse`" + ` (empty stdout), ` + "`PostToolUse`" + `, ` + "`Stop`" + `.
- Codex (` + "`~/.codex/hooks.json`" + ` + ` + "`config.toml`" + ` SHA trust): ` + "`SessionStart`" + `, ` + "`UserPromptSubmit`" + `, ` + "`PreToolUse`" + `, ` + "`PermissionRequest`" + `, ` + "`PostToolUse`" + `, ` + "`Stop`" + `, ` + "`Interrupt`" + `.
`,
}

func runSkillsCLI(args []string) int {
	if len(args) == 0 || strings.EqualFold(args[0], "list") {
		fmt.Println("review_loop")
		fmt.Println("hooks")
		return 0
	}
	if strings.EqualFold(args[0], "get") && len(args) >= 2 {
		topic := strings.ToLower(strings.TrimSpace(args[1]))
		if body, ok := embeddedSkillGuides[topic]; ok {
			fmt.Print(body)
			return 0
		}
		fmt.Fprintf(os.Stderr, "unknown skill topic: %s\n", topic)
		return 1
	}
	fmt.Fprintln(os.Stderr, "usage: agent_deck skills [list | get <topic>]")
	return 1
}
