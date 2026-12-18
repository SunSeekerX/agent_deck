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
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/kit/formats"
	"github.com/google/uuid"
)

const maxCLIOutput = 2 << 20

var errCLIResult = errors.New("CLI did not return a complete text result")

type Delegate struct {
	ID, Name, Path string
	spec           commandSpec
}

type commandSpec struct {
	id, name, bin string
	args          []string
	format        string
}

// Only fixed arguments go through shims. User messages never enter a
// command line. Each CLI still owns its login and user-level configuration.
var headlessCommands = []commandSpec{
	{"codex", "Codex", "codex", []string{"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--disable", "shell_tool", "--disable", "multi_agent", "-c", "web_search=disabled", "--output-last-message", "answer.txt", "-"}, "file"},
	{"claude", "Claude Code", "claude", []string{"--print", "--output-format", "json", "--tools", "", "--no-session-persistence", "--disable-slash-commands", "--strict-mcp-config", "--disallowedTools", "mcp__*", "--permission-mode", "dontAsk"}, "claude"},
	{"gemini", "Gemini CLI", "gemini", []string{"--prompt", "Answer the supplied task using only the provided text.", "--approval-mode", "plan", "--admin-policy", "policy.toml", "--output-format", "json"}, "gemini"},
	{"pi", "Pi", "pi", []string{"--print", "--no-tools", "--no-session", "--no-mcp", "--no-extensions", "--no-skills", "--no-context-files"}, "text"},
	{"dsh", "DeepSeek Harness", "dsh", []string{"--profile", "acp"}, "acp"},
	// Grok treats an empty --tools as its default tool set. Exclude the sole
	// allowlisted tool explicitly, then disable web and subagent access.
	{"grokbuild", "Grok Build", "grok", []string{"--prompt-file", "prompt.txt", "--permission-mode", "plan", "--no-subagents", "--disable-web-search", "--no-memory", "--tools", "read_file", "--disallowed-tools", "read_file", "--output-format", "json"}, "grok"},
	{"opencode", "OpenCode", "opencode", []string{"run", "--format", "json"}, "opencode"},
	{"kiro_cli", "Kiro CLI", "kiro-cli", []string{"chat", "--no-interactive", "--trust-tools=", "--wrap", "never", "--output-format", "text"}, "text"},
}

func InstalledDelegates() []Delegate {
	var out []Delegate
	for _, s := range headlessCommands {
		path := delegatePath(s.bin)
		if path == "" {
			continue
		}
		out = append(out, Delegate{ID: s.id, Name: s.name, Path: path, spec: s})
	}
	return out
}

type cliDialog struct {
	dir      string
	acp      bool
	env      map[string]string
	exchange func(io.WriteCloser, io.Reader) (string, error)
}

func (d Delegate) Generate(ctx context.Context, dataDir, prompt string) (answer string, resultErr error) {
	if d.spec.id == "" || d.ID != d.spec.id || !filepath.IsAbs(dataDir) || !validDelegatePath(d.Path, d.spec.bin) || len(prompt) > 600<<10 || !utf8.ValidString(prompt) || strings.TrimSpace(prompt) == "" {
		return "", errCLIResult
	}
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Work in an empty per-invocation directory inside this installation.
	// Never use a document's directory as the CLI workspace.
	root, e := os.OpenRoot(dataDir)
	if e != nil {
		return "", e
	}
	defer root.Close()
	if e = root.MkdirAll("temp", 0700); e != nil {
		return "", e
	}
	subdir := filepath.Join("temp", "agent_deck_task_"+uuid.NewString())
	if e = root.Mkdir(subdir, 0700); e != nil {
		return "", e
	}
	defer func() {
		// Windows can release descendant handles slightly after job accounting
		// reaches zero. Never silently leave a prompt or a reply on disk.
		for i := 0; i < 4; i++ {
			if e := root.RemoveAll(subdir); e == nil {
				return
			}
			if i != 3 {
				time.Sleep(25 * time.Millisecond << i)
			}
		}
		if resultErr == nil {
			answer, resultErr = "", errCLIResult
		}
	}()
	work, e := root.OpenRoot(subdir)
	if e != nil {
		return "", e
	}
	defer work.Close()
	dir := filepath.Join(dataDir, subdir)
	c := &cliDialog{dir: dir, acp: d.spec.format == "acp", env: map[string]string{"NO_COLOR": "1", "TMP": dir, "TEMP": dir}}
	switch d.spec.format {
	case "gemini":
		const denyTools = "[[rule]]\ntoolName = \"*\"\ndecision = \"deny\"\npriority = 999\n"
		if e = work.WriteFile("policy.toml", []byte(denyTools), 0600); e != nil {
			return "", e
		}
	case "opencode":
		// Preserve the selected account and model from inline settings. V2
		// imports the V1 wildcard before its native ordered permission rules.
		config := map[string]json.RawMessage{}
		if raw := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_CONTENT")); raw != "" {
			if json.Unmarshal([]byte(formats.StripJSONCComments(raw)), &config) != nil || config == nil {
				return "", errCLIResult
			}
		}
		delete(config, "permissions")
		config["permission"] = json.RawMessage("{\"*\":\"deny\"}")
		encoded, err := json.Marshal(config)
		if err != nil {
			return "", errCLIResult
		}
		c.env["OPENCODE_CONFIG_CONTENT"] = string(encoded)
	case "grok":
		if e = work.WriteFile("prompt.txt", []byte(prompt), 0600); e != nil {
			return "", e
		}
		prompt = ""
	}
	c.exchange = func(in io.WriteCloser, out io.Reader) (string, error) {
		if c.acp {
			return runACP(in, out, dir, prompt)
		}
		sent := make(chan error, 1)
		go func() {
			var err error
			if prompt != "" {
				_, err = io.WriteString(in, prompt+"\n")
			}
			_ = in.Close()
			sent <- err
		}()
		data, e := io.ReadAll(io.LimitReader(out, maxCLIOutput+1))
		if e != nil || len(data) > maxCLIOutput {
			return "", errCLIResult
		}
		if e = <-sent; e != nil {
			return "", e
		}
		return string(data), nil
	}
	response, e := runDelegation(ctx, c, d.Path, d.spec.args)
	if e != nil {
		return "", e
	}
	if d.spec.format == "file" {
		info, err := work.Lstat("answer.txt")
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxCLIOutput {
			return "", errCLIResult
		}
		b, err := work.ReadFile("answer.txt")
		if err != nil {
			return "", err
		}
		response = string(b)
	}
	return parseDelegateText(d.spec.format, response)
}

func parseDelegateText(kind, raw string) (string, error) {
	if !utf8.ValidString(raw) || len(raw) > maxCLIOutput {
		return "", errCLIResult
	}
	var answer string
	switch kind {
	case "claude", "gemini", "grok":
		var msg struct {
			Type, Subtype    string
			Text, StopReason string
			ClaudeStop       string `json:"stop_reason"`
			Result           string
			Response         string
			IsError          bool `json:"is_error"`
			Error            json.RawMessage
		}
		if json.Unmarshal([]byte(raw), &msg) != nil || msg.IsError || len(msg.Error) > 0 && string(msg.Error) != "null" {
			return "", errCLIResult
		}
		switch kind {
		case "claude":
			if msg.Type != "result" || msg.Subtype != "success" || msg.ClaudeStop != "" && msg.ClaudeStop != "end_turn" && msg.ClaudeStop != "stop_sequence" {
				return "", errCLIResult
			}
			answer = msg.Result
		case "gemini":
			answer = msg.Response
		case "grok":
			if msg.StopReason != "end_turn" {
				return "", errCLIResult
			}
			answer = msg.Text
		}
	case "opencode":
		var out strings.Builder
		var session string
		complete := false
		for line := range strings.SplitSeq(raw, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var msg struct {
				Type, SessionID string
				Part            struct{ Text, Reason, SessionID string }
			}
			if json.Unmarshal([]byte(line), &msg) != nil || msg.Type == "" || msg.SessionID == "" || session != "" && msg.SessionID != session || msg.Part.SessionID != "" && msg.Part.SessionID != msg.SessionID {
				return "", errCLIResult
			}
			session = msg.SessionID
			switch msg.Type {
			case "error", "tool_use":
				return "", errCLIResult
			case "step_start", "retry":
				out.Reset()
				complete = false
			case "step_finish":
				complete = msg.Part.Reason == "stop"
			case "text":
				complete = false
				out.WriteString(msg.Part.Text)
			}
		}
		if !complete {
			return "", errCLIResult
		}
		answer = out.String()
	case "text", "acp", "file":
		answer = raw
	default:
		return "", errCLIResult
	}
	answer = strings.TrimSpace(answer)
	if answer == "" || strings.ContainsAny(answer, "\x00\x1b") {
		return "", errCLIResult
	}
	return answer, nil
}

// ACP is a duplex exchange. Wait for each server response and only accept
// text produced by this session. Never grant filesystem/terminal RPCs.
func runACP(in io.Writer, out io.Reader, dir, prompt string) (string, error) {
	enc := json.NewEncoder(in)
	scan := bufio.NewScanner(io.LimitReader(out, 8<<20))
	scan.Buffer(make([]byte, 8192), maxCLIOutput)
	var result strings.Builder
	var session string
	var canClose bool
	request := func(id int, method string, params any) error {
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			return err
		}
		for scan.Scan() {
			var ev struct {
				ID     json.RawMessage
				Error  json.RawMessage
				Method string
				Params struct {
					SessionID string
					Update    struct {
						SessionUpdate string
						Content       struct{ Type, Text string }
					}
				}
				Result struct {
					SessionID         string
					ProtocolVersion   int
					StopReason        string
					AgentCapabilities struct {
						SessionCapabilities struct{ Close *struct{} }
					}
				}
			}
			if json.Unmarshal(scan.Bytes(), &ev) != nil {
				return errCLIResult
			}
			if ev.Method != "" {
				if len(ev.ID) > 0 {
					reply := map[string]any{"jsonrpc": "2.0", "id": ev.ID}
					if ev.Method == "session/request_permission" {
						reply["result"] = map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
					} else {
						reply["error"] = map[string]any{"code": -32601, "message": "Not supported"}
					}
					if err := enc.Encode(reply); err != nil {
						return err
					}
				}
				u := ev.Params.Update
				if id == 3 && ev.Method == "session/update" && ev.Params.SessionID == session && u.SessionUpdate == "agent_message_chunk" && u.Content.Type == "text" {
					result.WriteString(u.Content.Text)
					if result.Len() > maxCLIOutput {
						return errCLIResult
					}
				}
				continue
			}
			if string(ev.ID) != fmt.Sprint(id) || len(ev.Error) > 0 && string(ev.Error) != "null" {
				return errCLIResult
			}
			if id == 1 {
				if ev.Result.ProtocolVersion != 1 {
					return errCLIResult
				}
				canClose = ev.Result.AgentCapabilities.SessionCapabilities.Close != nil
			}
			if id == 2 {
				session = ev.Result.SessionID
				if session == "" {
					return errCLIResult
				}
			}
			if id == 3 && ev.Result.StopReason != "end_turn" {
				return errCLIResult
			}
			return nil
		}
		return errCLIResult
	}
	if e := request(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}); e != nil {
		return "", e
	}
	if e := request(2, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}); e != nil {
		return "", e
	}
	if e := request(3, "session/prompt", map[string]any{"sessionId": session, "prompt": []any{map[string]string{"type": "text", "text": prompt}}}); e != nil {
		return "", e
	}
	if canClose {
		// DSH drains pending updates and releases its session before disconnect.
		if e := request(4, "session/close", map[string]any{"sessionId": session}); e != nil {
			return "", e
		}
	}
	return result.String(), nil
}
