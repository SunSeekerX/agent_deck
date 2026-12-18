package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

func assertRecordAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal("file still present", p, err)
		}
	}
}
func TestKimiRecordTimeAndCleanup(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)
	dir := env.JoinHome(".kimi-code", "sessions", "workspace", "sid")
	wire := filepath.Join(dir, "agents", "main", "wire.jsonl")
	state := filepath.Join(dir, "state.json")
	other := filepath.Join(dir, "data", "attachment.txt")
	mustWriteFile(t, wire, `{"type":"context.append_message","time":1740000001000,"message":{"role":"user","content":"prompt"}}
{"type":"context.append_message","time":1740000002000,"message":{"role":"assistant","content":"answer"}}
{"type":"turn.ended","time":1740000003000,"reason":"stop"}
`)
	mustWriteFile(t, state, `{"title":"chat"}`)
	mustWriteFile(t, other, "preserve")
	meta := scanKimi(env, nil)[0]
	detail, err := LoadDetail(meta)
	if err != nil || len(detail.Messages) < 2 || detail.Messages[1].Timestamp != 1740000002000 || meta.CreatedAt != 1740000001000 || meta.LastActiveAt != 1740000003000 {
		t.Fatalf("time not recovered %+v %+v %v", meta, detail.Messages, err)
	}
	wrong := meta
	wrong.SessionID = "another"
	if err := DeleteSession(wrong); err == nil {
		t.Fatal("accepted wrong session id")
	}
	if err := DeleteSession(meta); err != nil {
		t.Fatal(err)
	}
	assertRecordAbsent(t, wire, state)
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
	legacy := env.JoinHome(".kimi", "sessions", "hash", "old")
	for _, n := range []string{"wire.jsonl", "context.jsonl"} {
		mustWriteFile(t, filepath.Join(legacy, n), `{"role":"user","content":"old"}`)
	}
	if err := DeleteSession(scanKimi(env, nil)[0]); err != nil {
		t.Fatal(err)
	}
	if got := scanKimi(env, nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestDSHRecordVersionsAndOwnership(t *testing.T) {
	t.Parallel()
	env := makeEcosystemTestEnv(t)
	dir := env.JoinHome(".dsh", "sessions", "work", "hash")
	older := filepath.Join(dir, "session.v1.jsonl")
	latest := filepath.Join(dir, "session.v2.jsonl.zstd")
	other := filepath.Join(dir, "attachment.jsonl")
	mustWriteFile(t, older, `{"type":"session","id":"other"}`)
	mustWriteFile(t, other, "preserve")
	header := `{"type":"session","id":"dsh-id"}` + "\n"
	if err := os.WriteFile(latest, mustEncodeZstdFrame(t, []byte(header)), 0600); err != nil {
		t.Fatal(err)
	}
	meta := scanDSH(env, nil)[0]
	if err := DeleteSession(meta); err == nil {
		t.Fatal("mixed session deleted")
	}
	if _, err := os.Stat(latest); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, older, header)
	if err := DeleteSession(meta); err != nil {
		t.Fatal(err)
	}
	assertRecordAbsent(t, older, latest)
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
	if got := scanDSH(env, nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestVibeRecordsRefreshAndDeletion(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"classic", "single", "multiple"} {
		t.Run(mode, func(t *testing.T) {
			env := makeEcosystemTestEnv(t)
			dir := env.JoinHome(".vibe", "logs", "session", "classic")
			if mode != "classic" {
				dir = env.JoinHome(".vibe", "logs", "session", "unified", "session-id")
			}
			metaPath := filepath.Join(dir, "meta.json")
			mustWriteFile(t, metaPath, `{"session_id":"session-id"}`)
			first := filepath.Join(dir, "messages.jsonl")
			if mode != "classic" {
				first = filepath.Join(dir, "logs", "0000000000000001-00000000000000000000000000000001.jsonl")
			}
			if mode == "multiple" {
				mustWriteFile(t, filepath.Join(dir, "logs", "002.jsonl"), `{"role":"assistant","content":"answer"}`)
			}
			mustWriteFile(t, first, `{"role":"user","content":"hello"}`)
			other := filepath.Join(dir, "logs", "attachment.jsonl")
			mustWriteFile(t, other, "preserve")
			meta := scanMistralVibe(env, nil)[0]
			mustWriteFile(t, first, `{"role":"user","content":"new message"}`)
			if err := DeleteSession(meta); err == nil {
				t.Fatal("stale record deleted")
			}
			if err := DeleteSession(scanMistralVibe(env, nil)[0]); err != nil {
				t.Fatal(err)
			}
			assertRecordAbsent(t, first, metaPath)
			if _, err := os.Stat(other); err != nil {
				t.Fatal(err)
			}
			if got := scanMistralVibe(env, nil); len(got) != 0 {
				t.Fatal(got)
			}
		})
	}
}
