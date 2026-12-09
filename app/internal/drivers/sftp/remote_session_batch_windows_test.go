package sftpdrv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/model"
)

func TestRemoteSessionBatchPreservesLongJSON(t *testing.T) {
	var bash string
	for _, candidate := range []string{filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe")} {
		if _, err := os.Stat(candidate); err == nil {
			bash = candidate
			break
		}
	}
	if bash == "" {
		t.Skip("Git Bash is required to execute the remote discovery script on Windows")
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "repo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	first := `{"type":"user","sessionId":"s1","message":{"role":"user","content":"First request"}}`
	answer := `{"type":"assistant","sessionId":"s1","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"` + strings.Repeat("Long answer 中文 ", 2500) + `"}]}}`
	for _, newline := range []bool{false, true} {
		raw := first + "\n" + answer
		if newline {
			raw += "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-c", remoteSessionsBatchScript(filepath.ToSlash(home)))
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("batch script: %v\n%s", err, out)
		}
		if !strings.HasSuffix(strings.TrimSpace(string(out)), "__SESS_DONE__") {
			t.Fatalf("batch incomplete: %s", out)
		}
		list := parseRemoteSessionsBatchOutput(string(out), "h1", "Remote")
		if len(list) != 1 || list[0].FirstMessage != "First request" || list[0].EndStatus != model.SessionStatusCompleted || list[0].LastMessageRole != "assistant" || !strings.HasPrefix(list[0].LastMessage, "Long answer 中文") {
			t.Fatalf("long JSON lost (newline=%v): %+v", newline, list)
		}
	}
}
