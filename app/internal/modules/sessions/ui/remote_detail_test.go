package ui

import (
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	sshcore "agent_deck/internal/drivers/ssh"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

type sessionRemotePort struct{ calls int }

func (p *sessionRemotePort) ReadRemoteFile(context.Context, string, string) ([]byte, string, time.Time, error) {
	p.calls++
	return []byte(`{"type":"user","message":{"role":"user","content":"hello"}}`), "review", time.Now(), nil
}
func (p *sessionRemotePort) WriteRemoteFile(context.Context, string, string, []byte) (time.Time, error) {
	return time.Time{}, nil
}
func TestSyncedRemoteSessionCanLoadBody(t *testing.T) {
	h := newStubSessionsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	port := &sessionRemotePort{}
	host.ProvideService[sshcore.RemoteFilePort](h, port)
	meta := model.SessionMeta{Key: "ssh:review:claude:s1", EnvID: "ssh:review", AgentID: "claude", SessionID: "s1", SourcePath: "ssh://review/home/u/.claude/projects/p/s1.jsonl"}
	m.remoteSessionsByEnv = map[string][]model.SessionMeta{meta.EnvID: {meta}}
	m.remoteEnvs = map[string]envscan.Environment{meta.EnvID: {ID: meta.EnvID, Kind: envscan.KindSSH}}
	m.allSessions = []model.SessionMeta{meta}
	detail, err := m.Reader().LoadDetail(meta)
	if err != nil {
		t.Fatalf("remote reads=%d err=%v", port.calls, err)
	}
	if port.calls != 1 || detail.Meta.SourcePath != meta.SourcePath || len(detail.Messages) == 0 {
		t.Fatalf("remote session not parsed: %+v", detail)
	}
}

type sessionStreamPort struct {
	raw    string
	closed bool
}
type sessionTestReader struct {
	io.Reader
	owner *sessionStreamPort
}

func (r *sessionTestReader) Close() error { r.owner.closed = true; return nil }
func (p *sessionStreamPort) OpenRemoteFile(context.Context, string, string) (io.ReadCloser, error) {
	return &sessionTestReader{Reader: strings.NewReader(p.raw), owner: p}, nil
}
func TestRemoteClaudeAndCodexStreamParsers(t *testing.T) {
	for _, tc := range []struct{ agent, raw string }{
		{"claude", `{"type":"user","message":{"role":"user","content":"hello"}}`},
		{"codex", `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}`},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			h := newStubSessionsHost(false)
			m := New()
			if err := m.Init(h); err != nil {
				t.Fatal(err)
			}
			defer m.Shutdown(context.Background())
			p := &sessionStreamPort{raw: strings.Repeat(" ", 3*1024*1024) + "\n" + tc.raw}
			host.ProvideService[sshcore.RemoteFileReaderPort](h, p)
			meta := model.SessionMeta{Key: "ssh:host:" + tc.agent + ":s1", EnvID: "ssh:host", AgentID: tc.agent, SourcePath: "ssh://host/home/u/s1.jsonl"}
			detail, err := m.Reader().LoadDetail(meta)
			if err != nil || detail == nil || len(detail.Messages) == 0 || !p.closed {
				t.Fatalf("stream decode/close failed: %+v %v closed=%v", detail, err, p.closed)
			}
			if detail.Meta.SourcePath != meta.SourcePath {
				t.Fatal("remote URI lost during decoding")
			}
		})
	}
}
