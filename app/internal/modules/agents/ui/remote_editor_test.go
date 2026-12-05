package ui

import (
	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	registry "agent_deck/internal/drivers/agents"
	sshcore "agent_deck/internal/drivers/ssh"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type remoteEditorHost struct {
	*stubAgentsHost
	updates chan func()
	snapDir string
}

func (h *remoteEditorHost) DisableDesktop() bool { return false }
func (h *remoteEditorHost) UpdateUI(fn func())   { h.updates <- fn }
func (h *remoteEditorHost) SnapDir() string      { return h.snapDir }
func applyEditorUpdate(t *testing.T, h *remoteEditorHost) {
	t.Helper()
	select {
	case fn := <-h.updates:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("UI callback timeout")
	}
}
func newRemoteEditorTest(t *testing.T) (*Module, *remoteEditorHost, *stubRemoteFilePort) {
	t.Helper()
	h := &remoteEditorHost{stubAgentsHost: newStubAgentsHost(false), updates: make(chan func(), 10), snapDir: t.TempDir()}
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Shutdown(context.Background()) })
	p := &stubRemoteFilePort{content: []byte(`{"model":"old"}`), hostName: "review", readMtime: time.Now()}
	host.ProvideService[sshcore.RemoteFilePort](h, p)
	if err := m.OpenRemoteFileInEditor("host", "review", "/home/u/.claude/settings.json", 1); err != nil {
		t.Fatal(err)
	}
	applyEditorUpdate(t, h)
	return m, h, p
}
func TestRemoteSavePreservesEditsMadeInFlight(t *testing.T) {
	m, h, _ := newRemoteEditorTest(t)
	m.editorDrawer.EditBuf.Reset(`{"model":"submitted"}`)
	m.saveRemoteRawEditorConfig(false)
	var done func()
	select {
	case done = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("save timeout")
	}
	m.editorDrawer.EditBuf.Reset(`{"model":"new_unsaved_edit"}`)
	done()
	if got := m.editorDrawer.EditBuf.String(); got != `{"model":"new_unsaved_edit"}` {
		t.Fatalf("successful save discarded newer editor text: %s", got)
	}
}
func TestRemoteSaveCreatesSnapshot(t *testing.T) {
	m, h, p := newRemoteEditorTest(t)
	m.editorDrawer.EditBuf.Reset(`{"model":"submitted"}`)
	m.saveRemoteRawEditorConfig(false)
	applyEditorUpdate(t, h)
	var files []string
	filepath.WalkDir(h.snapDir, func(p string, d os.DirEntry, e error) error {
		if e == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if p.writeCalls != 1 || len(files) == 0 {
		t.Fatalf("expected one write and a snapshot, writes=%d snapshots=%d", p.writeCalls, len(files))
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil || string(raw) != `{"model":"old"}` {
			t.Fatalf("snapshot did not preserve old contents: %s %v", raw, err)
		}
	}
}

func TestRemoteSnapshotRollbackRoundTrip(t *testing.T) {
	m, h, port := newRemoteEditorTest(t)
	m.editorDrawer.EditBuf.Reset(`{"model":"submitted"}`)
	m.saveRemoteRawEditorConfig(false)
	applyEditorUpdate(t, h)
	if len(h.changes) != 1 {
		t.Fatalf("expected saved change: %+v", h.changes)
	}
	dataDir := t.TempDir()
	undo, err := appcfg.RollbackChange(h.snapDir, dataDir, h.changes[0], 10)
	if err != nil || string(port.content) != `{"model":"old"}` {
		t.Fatalf("remote rollback failed: %s %v", port.content, err)
	}
	if _, err := appcfg.RollbackChange(h.snapDir, dataDir, undo, 10); err != nil || string(port.content) != `{"model":"submitted"}` {
		t.Fatalf("remote rollback undo failed: %s %v", port.content, err)
	}
}

func TestRemoteSaveBackupFailurePreventsWrite(t *testing.T) {
	m, h, port := newRemoteEditorTest(t)
	h.snapDir = filepath.Join(h.snapDir, "blocked")
	if err := os.WriteFile(h.snapDir, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	m.editorDrawer.EditBuf.Reset(`{"model":"submitted"}`)
	m.saveRemoteRawEditorConfig(false)
	applyEditorUpdate(t, h)
	if port.writeCalls != 0 || m.editorDrawer.ValidationErr == "" {
		t.Fatal("backup failure must block remote write")
	}
}

func TestRemoteSaveRejectsChangedRemoteContent(t *testing.T) {
	m, h, port := newRemoteEditorTest(t)
	port.content = []byte(`{"model":"external_change"}`)
	m.editorDrawer.EditBuf.Reset(`{"model":"submitted"}`)
	m.saveRemoteRawEditorConfig(false)
	applyEditorUpdate(t, h)
	if port.writeCalls != 0 || m.editorDrawer.ValidationErr == "" {
		t.Fatal("external change must block overwrite")
	}
}

func TestRemoteSaveCloseDoesNotCloseAnotherFile(t *testing.T) {
	m, h, _ := newRemoteEditorTest(t)
	m.editorDrawer.EditBuf.Reset(`{"model":"submitted"}`)
	m.saveRemoteRawEditorConfig(true)
	var saved func()
	select {
	case saved = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("save timeout")
	}
	if err := m.OpenRemoteFileInEditor("other", "other", "/etc/other.json", 1); err != nil {
		t.Fatal(err)
	}
	applyEditorUpdate(t, h)
	saved()
	if !m.editorDrawer.Open || m.editorDrawer.RemoteHostID != "other" {
		t.Fatal("old save closed a different file")
	}
}

type remoteSnapshotProvider struct {
	mu    sync.Mutex
	snap  registry.RemoteDiscoverySnapshot
	taken chan struct{}
}

func (p *remoteSnapshotProvider) RemoteSnapshot() registry.RemoteDiscoverySnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.taken != nil {
		close(p.taken)
		p.taken = nil
	}
	return p.snap
}
func TestAgentRefreshPreservesNewRemoteSync(t *testing.T) {
	h := &remoteEditorHost{stubAgentsHost: newStubAgentsHost(false), updates: make(chan func(), 10)}
	h.activeMod = host.ModuleQuickstart
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	env := envscan.Environment{ID: "ssh:prod", Kind: envscan.KindSSH}
	old := registry.DiscoveredAgent{Key: "old", Env: env}
	fresh := registry.DiscoveredAgent{Key: "fresh", Env: env}
	p := &remoteSnapshotProvider{snap: registry.RemoteDiscoverySnapshot{Envs: []envscan.Environment{env}, Agents: []registry.DiscoveredAgent{old}}}
	host.ProvideService[registry.RemoteDiscoveryProvider](h, p)
	m.discoverFn = func([]envscan.Environment, []appcfg.CustomConfigEntry, map[string]string) []registry.DiscoveredAgent {
		return nil
	}
	m.RefreshAgentsForEnvsAsync([]envscan.Environment{{ID: "windows", Kind: envscan.KindWindows}})
	var apply func()
	select {
	case apply = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh callback timeout")
	}
	p.mu.Lock()
	p.snap.Agents = []registry.DiscoveredAgent{fresh}
	p.mu.Unlock()
	m.mergeRemoteAgentsForEnv(env.ID)
	apply()
	list := m.Agents()
	if len(list) != 1 || list[0].Key != "fresh" {
		t.Fatalf("late local refresh reverted newer remote scan: %+v", list)
	}
}

func TestSSHShortcutKeepsRemoteFileIndexTarget(t *testing.T) {
	h := newStubAgentsHost(false)
	h.snapDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	port := &stubRemoteFilePort{content: []byte(`{"model":"old"}`), hostName: "review"}
	host.ProvideService[sshcore.RemoteFilePort](h, port)
	meta := registry.DiscoveredAgent{Key: "ssh:h:codex", Spec: registry.AgentSpec{ID: "codex", Name: "Codex"}, Env: envscan.Environment{ID: "ssh:h", Kind: envscan.KindSSH}, PrimaryConfigPath: "ssh://h/home/u/.codex/config.toml", Files: []registry.DiscoveredFile{{AbsPath: "ssh://h/home/u/.codex/config.toml"}, {AbsPath: "ssh://h/home/u/.codex/auth.json"}}}
	m.SetAgents([]registry.DiscoveredAgent{meta})
	if err := m.OpenAgentConfig(meta.Key, 1); err != nil {
		t.Fatal(err)
	}
	if m.editorDrawer.EditBuf == nil {
		t.Fatal("no buffer")
	}
	t.Logf("after SSH edit shortcut: loaded=%s remoteTarget=%s buffer=%q", m.editorDrawer.LoadedPath, m.editorDrawer.RemotePath, m.editorDrawer.EditBuf.String())
	m.editorDrawer.EditBuf.Reset(`{"token":"changed"}`)
	m.saveRemoteRawEditorConfig(false)
	if port.lastPath != "/home/u/.codex/auth.json" {
		t.Fatalf("editing secondary config wrote primary config instead: %s", port.lastPath)
	}
}
