package sftpdrv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/model"
	sshcore "agent_deck/internal/drivers/ssh"
)

func TestRemoteSessionMetaDoesNotUseMetadataAsFirstMessage(t *testing.T) {
	t.Parallel()
	codexMetaLine := `{"timestamp":"2026-12-09T01:00:00Z","type":"session_meta","payload":{"id":"cx-remote-1","cwd":"/srv/app","instructions":"Always obey system policy"}}`
	meta := buildRemoteSessionMeta("codex", "prod-1", "SSH prod-1", "/home/demo/.codex/sessions/rollout-cx-remote-1.jsonl", 512, 1700000000000, codexMetaLine)
	if meta.FirstMessage != "" {
		t.Fatalf("metadata instructions must not be used as FirstMessage, got %q", meta.FirstMessage)
	}
	if meta.ProjectDir != "/srv/app" || meta.SessionID != "cx-remote-1" {
		t.Fatalf("expected metadata fields preserved, got dir=%q id=%q", meta.ProjectDir, meta.SessionID)
	}
}

func TestRemoteSessionsBatchV2ExtractsFirstLastAndEndStatus(t *testing.T) {
	t.Parallel()
	batchOut := strings.Join([]string{
		"__SESS_OK_V2__",
		"FILE\tcodex\t/home/demo/.codex/sessions/rollout-1.jsonl\t1024\t1765242000",
		`HEAD	{"timestamp":"2026-12-09T01:00:00Z","type":"session_meta","payload":{"id":"cx-1","cwd":"/srv/api","instructions":"Always obey system policy"}}`,
		`HEAD	{"timestamp":"2026-12-09T01:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Inspect remote gateway logs"}}`,
		`TAIL	{"timestamp":"2026-12-09T01:00:10Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":"Remote gateway healthy."}}`,
		"END",
		"FILE\tclaude\t/home/demo/.claude/projects/repo/cl-1.jsonl\t2048\t1765242100",
		`HEAD	{"type":"user","sessionId":"cl-1","cwd":"/srv/web","timestamp":"2026-12-09T01:01:00Z","message":{"role":"user","content":"Fix TLS reload"}}`,
		`TAIL	{"type":"user","sessionId":"cl-1","timestamp":"2026-12-09T01:01:10Z","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
		"END",
	}, "\n")

	list := parseRemoteSessionsBatchOutput(batchOut, "prod-1", "SSH prod-1")
	if len(list) != 2 {
		t.Fatalf("expected 2 remote sessions, got %d: %+v", len(list), list)
	}
	byID := map[string]model.SessionMeta{}
	for _, s := range list {
		byID[s.SessionID] = s
	}

	cx := byID["cx-1"]
	if cx.FirstMessage != "Inspect remote gateway logs" || cx.LastMessage != "Remote gateway healthy." || cx.LastMessageRole != "assistant" || cx.EndStatus != model.SessionStatusCompleted {
		t.Fatalf("unexpected codex remote preview: %+v", cx)
	}
	cl := byID["cl-1"]
	if cl.FirstMessage != "Fix TLS reload" || cl.LastMessageRole != "system" || cl.EndStatus != model.SessionStatusInterrupted {
		t.Fatalf("unexpected claude remote preview: %+v", cl)
	}
}

func TestRemoteSessionUsesLatestTitleAndRelocation(t *testing.T) {
	msg := `{"type":"assistant","sessionId":"s1","message":{"role":"assistant","stop_reason":"end_turn","content":"Done"}}`
	tail := []string{msg,
		`{"type":"custom-title","customTitle":"Old title"}`,
		`{"type":"relocated","relocatedCwd":"/old/project"}`,
		`{"type":"custom-title","customTitle":"New title"}`,
		`{"type":"relocated","relocatedCwd":"/new/project"}`,
	}
	got := buildRemoteSessionMetaFromLines("claude", "h1", "Remote", "/home/u/s1.jsonl", 100, 1000, []string{msg}, tail)
	if got.Title != "New title" || got.ProjectDir != "/new/project" {
		t.Fatalf("reverse scan selected earlier metadata: title=%q dir=%q", got.Title, got.ProjectDir)
	}
}

func TestRemoteSessionSkipsInjectedUserInstructions(t *testing.T) {
	lines := []string{
		`{"type":"session_meta","payload":{"id":"cx1","cwd":"/repo"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<user_instructions>Always follow project rules.</user_instructions>"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Actual user request"}]}}`,
	}
	got := buildRemoteSessionMetaFromLines("codex", "h1", "Remote", "/home/u/cx1.jsonl", 1000, 1000, lines, lines)
	if got.FirstMessage != "Actual user request" {
		t.Fatalf("injected user instructions shown as first utterance: %q", got.FirstMessage)
	}
}

func TestRemoteSessionSFTPReadsCompleteTailAtWindowBoundary(t *testing.T) {
	home := t.TempDir()
	user := `{"type":"user","sessionId":"s1","message":{"role":"user","content":"First request"}}`
	answer := `{"type":"assistant","sessionId":"s1","message":{"role":"assistant","stop_reason":"end_turn","content":"` + strings.Repeat("answer ", 1500) + `"}}`
	raw := user + "\n" + answer
	file := filepath.Join(home, "session.jsonl")
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	addr, port, stop := startTestSFTPServer(t, home, "testpass")
	defer stop()
	store, err := sshcore.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile, err := store.SaveHost(sshcore.HostProfile{Name: "preview", Host: addr, Port: port, User: "test", AuthType: sshcore.AuthPassword, Password: "testpass"})
	if err != nil {
		t.Fatal(err)
	}
	pool := sshcore.NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager()
	defer manager.CloseAll()
	cli, _, err := manager.Client(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Stat("session.jsonl"); err != nil {
		t.Fatalf("remote fixture unavailable: %v", err)
	}
	head, tail := readRemoteHeadTailLinesSFTP(cli, "session.jsonl", int64(len(raw)), int64(len(answer)))
	meta := buildRemoteSessionMetaFromLines("claude", "preview", "Remote", "/session.jsonl", int64(len(raw)), 1000, head, tail)
	if meta.FirstMessage != "First request" || meta.EndStatus != model.SessionStatusCompleted || meta.LastMessageRole != "assistant" {
		t.Fatalf("last complete line was discarded at the byte boundary: %+v", meta)
	}
}

func TestRemoteClaudeKeepsUserXMLPrompt(t *testing.T) {
	line := `{"type":"user","sessionId":"s1","message":{"role":"user","content":"<task>Implement the parser</task>"}}`
	meta := buildRemoteSessionMetaFromLines("claude", "h1", "Remote", "/s1.jsonl", 100, 1000, []string{line}, []string{line})
	if meta.FirstMessage != "<task>Implement the parser</task>" || meta.EndStatus != model.SessionStatusWaitingReply {
		t.Fatalf("agent-specific injection filter discarded a real prompt: %+v", meta)
	}
}
