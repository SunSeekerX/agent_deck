package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/telemetry"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/uistore"
	agentsui "agent_deck/internal/modules/agents/ui"
	chatui "agent_deck/internal/modules/chat/ui"
	codewsui "agent_deck/internal/modules/code_workspace/ui"
	"agent_deck/internal/modules/gateway"
	mcpsyncui "agent_deck/internal/modules/mcp_sync/ui"
	sessionsui "agent_deck/internal/modules/sessions/ui"
	settingsui "agent_deck/internal/modules/settings/ui"
	sshui "agent_deck/internal/modules/ssh/ui"
	terminalui "agent_deck/internal/modules/terminal/ui"
	"agent_deck/internal/shell"
)

type stubRemoteDiscoveryProvider struct {
	snap registry.RemoteDiscoverySnapshot
}

func (p *stubRemoteDiscoveryProvider) RemoteSnapshot() registry.RemoteDiscoverySnapshot {
	return p.snap
}

type stubRemoteFilePort struct {
	files     map[string]string
	readCount atomic.Int32
}

func (p *stubRemoteFilePort) ReadRemoteFile(_ context.Context, hostID, remotePath string) ([]byte, string, time.Time, error) {
	p.readCount.Add(1)
	if p.files == nil {
		return nil, "RemoteHost", time.Now(), os.ErrNotExist
	}
	content, ok := p.files[hostID+":"+remotePath]
	if !ok {
		return nil, "RemoteHost", time.Now(), os.ErrNotExist
	}
	return []byte(content), "RemoteHost-" + hostID, time.Now(), nil
}

func (p *stubRemoteFilePort) WriteRemoteFile(_ context.Context, hostID, remotePath string, content []byte) (time.Time, error) {
	if p.files == nil {
		p.files = make(map[string]string)
	}
	p.files[hostID+":"+remotePath] = string(content)
	return time.Now(), nil
}

// TestCrossModuleSharedSessionAnnotations 验证会话页与 Chat 共享单一 session_annotations.json 存储，互不覆盖。
func TestCrossModuleSharedSessionAnnotations(t *testing.T) {
	dir := t.TempDir()
	sessMod := sessionsui.New()
	chatMod := chatui.New()

	opts := shell.Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}
	attachStorageHooks(&opts)
	app := shell.New(opts, sessMod, chatMod)
	defer func() { _ = app.Shutdown() }()

	sessMod.TogglePinSession("sess-from-sessions")
	chatMod.TogglePinSession("sess-from-chat")

	if !chatMod.IsSessionPinned("sess-from-sessions") {
		t.Fatal("Chat module did not observe pin created by Sessions module")
	}
	if err := app.HostContext().SaveQueues().FlushAll(); err != nil {
		t.Fatalf("FlushAll failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(app.DataDir(), "config", "session_annotations.json"))
	if err != nil {
		t.Fatalf("read session_annotations.json: %v", err)
	}
	var persisted map[string]host.SessionAnnotation
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("unmarshal session_annotations.json: %v", err)
	}
	if !persisted["sess-from-sessions"].Pinned || !persisted["sess-from-chat"].Pinned {
		t.Fatalf("expected both pins preserved on disk without overwrite, got: %+v", persisted)
	}
}

// TestCrossModuleStartupAndRefreshDiscovery 验证非演示模式下 RefreshAll 同时驱动 Agent 与 Sessions 扫描发现。
func TestCrossModuleStartupAndRefreshDiscovery(t *testing.T) {
	dir := t.TempDir()
	testHome := filepath.Join(dir, "home")
	sessionFile := filepath.Join(testHome, ".claude", "projects", "fixture", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(sessionFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionFile, []byte(`{"type":"user","sessionId":"fixture-session","timestamp":"2026-12-04T00:00:00Z","message":{"role":"user","content":"isolated refresh fixture"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	agMod := agentsui.New()
	sessMod := sessionsui.New()
	agMod.SetVersionCheckFunc(func(context.Context, []registry.DiscoveredAgent, registry.VersionCheckOptions) map[string]registry.AgentVersionInfo {
		return nil
	})

	var agentScans atomic.Int32
	var sessionEvents atomic.Int32
	agMod.SetDiscoverFunc(func(envs []envscan.Environment, _ []appcfg.CustomConfigEntry, _ map[string]string) []registry.DiscoveredAgent {
		agentScans.Add(1)
		return []registry.DiscoveredAgent{
			{
				Key:       "windows:claude",
				Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows"},
				Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
				Installed: true,
			},
		}
	})

	opts := shell.Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}
	attachStorageHooks(&opts)
	app := shell.New(opts, agMod, sessMod)
	defer func() { _ = app.Shutdown() }()

	uistore.Subscribe(app.Events(), func(host.SessionsRefreshedEvent) {
		sessionEvents.Add(1)
	})

	// Initialize native database libraries before redirecting file discovery to the isolated home.
	for _, key := range []string{"USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, testHome)
	}
	app.HostContext().UpdateConfig(func(cfg *appcfg.Config) { cfg.IncludeWSL = false })
	app.RefreshAll()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if agentScans.Load() > 0 && sessionEvents.Load() > 0 && len(agMod.Agents()) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if agentScans.Load() == 0 {
		t.Fatal("RefreshAll did not trigger Agents discovery")
	}
	if sessionEvents.Load() == 0 {
		t.Fatal("RefreshAll did not trigger Sessions discovery")
	}
	found := false
	for _, meta := range sessMod.AllSessions() {
		if meta.SourcePath == sessionFile {
			found = true
		}
	}
	if !found {
		t.Fatal("global refresh did not discover the isolated session fixture")
	}
}

// TestCrossModuleKiroStreamingGateway 验证 Kiro 上游跨协议流式响应输出合法 SSE 且不会返回空 200。
func TestCrossModuleKiroStreamingGateway(t *testing.T) {
	kiroUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bin, err := kiro.New().EncodeResponse(&ir.CanonicalResponse{
			ID:         "kiro_e2e",
			Model:      "claude-sonnet-4",
			Role:       "assistant",
			StopReason: "end_turn",
			Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Kiro E2E stream OK"}},
			Usage:      ir.Usage{InputTokens: 20, OutputTokens: 10},
		}, "claude-sonnet-4")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", kiro.EventStreamContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bin)
	}))
	defer kiroUp.Close()

	srv := gateway.NewServer()
	srv.ReloadConfig(appcfg.GatewayConfig{
		Enabled:     true,
		ModelRoutes: map[string]string{"kiro-e2e": "up-kiro"},
		Upstreams: []appcfg.GatewayUpstream{{
			ID:           "up-kiro",
			Name:         "Kiro",
			Protocol:     appcfg.ProtocolKiroEventStream,
			BaseURL:      kiroUp.URL,
			APIKey:       "tok",
			DefaultModel: "claude-sonnet-4",
			Priority:     1,
			Enabled:      true,
		}},
	})
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	reqBody := []byte(`{"model":"kiro-e2e","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	resp, err := http.Post(gw.URL+"/v1/messages", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("POST /v1/messages failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Kiro E2E stream OK") {
		t.Fatalf("expected non-empty Anthropic SSE stream from Kiro upstream, status=%d body=%q", resp.StatusCode, string(body))
	}
	if st := srv.Stats(); st.FailedRequests != 0 || st.SuccessRequests != 1 {
		t.Fatalf("unexpected gateway stats: %+v", st)
	}
}

// TestCrossModuleRemoteFileEditingFlow 验证 Shell.Editor().OpenFile 经 RemoteFilePort 打开任意远程文件编辑抽屉。
func TestCrossModuleRemoteFileEditingFlow(t *testing.T) {
	agMod := agentsui.New()
	sshMod := sshui.New()

	app := shell.New(shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}, agMod, sshMod)
	defer func() { _ = app.Shutdown() }()

	if _, ok := host.LookupService[sshcore.RemoteFilePort](app.Services()); !ok {
		t.Fatal("ssh/ui did not register sshcore.RemoteFilePort")
	}

	mockRF := &stubRemoteFilePort{
		files: map[string]string{
			"prod-1:/etc/nginx/nginx.conf": "worker_processes auto;\n",
		},
	}
	host.RegisterService[sshcore.RemoteFilePort](app.Services(), mockRF)

	err := app.HostContext().Editor().OpenFile(host.EditorOpenRequest{
		RemoteHost: "prod-1",
		RemotePath: "/etc/nginx/nginx.conf",
		Title:      "nginx.conf",
	})
	if err != nil {
		t.Fatalf("Editor().OpenFile for remote file failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && mockRF.readCount.Load() == 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if mockRF.readCount.Load() == 0 {
		t.Fatal("expected RemoteFilePort.ReadRemoteFile to be invoked for arbitrary remote file")
	}
	if !app.Overlays().HandleEscape() {
		t.Fatal("expected Agents editor drawer overlay to open in remote mode and close on Escape")
	}
}

// TestCrossModuleSSHRemoteSyncPropagation 验证 SSH 远程同步结果流向 Shell 环境、Agents、Sessions 与 Rules 全局页面。
func TestCrossModuleSSHRemoteSyncPropagation(t *testing.T) {
	dir := t.TempDir()
	agMod := agentsui.New()
	sessMod := sessionsui.New()
	mcpFeat, rulesFeat := mcpsyncui.NewFeaturePair()

	opts := shell.Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}
	attachStorageHooks(&opts)
	app := shell.New(opts, agMod, sessMod, mcpFeat, rulesFeat)
	defer func() { _ = app.Shutdown() }()

	remoteEnv := envscan.Environment{
		ID:        "ssh:prod-cluster",
		Kind:      envscan.KindSSH,
		Label:     "SSH · prod-cluster",
		HomeDir:   "/home/ops",
		Available: true,
	}
	remoteAgent := registry.DiscoveredAgent{
		Key:       "ssh:prod-cluster:claude",
		Env:       remoteEnv,
		Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
		Installed: true,
	}
	remoteSess := model.SessionMeta{
		Key:      "ssh:prod-cluster:claude:s1",
		EnvID:    remoteEnv.ID,
		EnvLabel: remoteEnv.Label,
		AgentID:  "claude",
		Title:    "Remote deploy session",
	}
	remoteRule := model.RuleFile{
		ID:       "ssh:prod-cluster:claude:CLAUDE.md",
		EnvID:    remoteEnv.ID,
		EnvLabel: remoteEnv.Label,
		AgentID:  "claude",
		Title:    "CLAUDE.md",
		Path:     "ssh://prod-cluster/home/ops/.claude/CLAUDE.md",
		Exists:   true,
	}

	host.RegisterService[registry.RemoteDiscoveryProvider](app.Services(), &stubRemoteDiscoveryProvider{
		snap: registry.RemoteDiscoverySnapshot{
			Envs:     []envscan.Environment{remoteEnv},
			Agents:   []registry.DiscoveredAgent{remoteAgent},
			Sessions: []model.SessionMeta{remoteSess},
			Rules:    []model.RuleFile{remoteRule},
		},
	})

	uistore.Publish(app.Events(), host.RemoteHostSyncEvent{
		Env:      remoteEnv,
		Sessions: []model.SessionMeta{remoteSess},
		Rules:    []model.RuleFile{remoteRule},
	})

	// 1. Shell environments
	foundEnv := false
	for _, e := range app.Environments() {
		if e.ID == remoteEnv.ID {
			foundEnv = true
			break
		}
	}
	if !foundEnv {
		t.Fatalf("shell environments missing synced SSH env %q", remoteEnv.ID)
	}
	// 2. Agents module
	foundAgent := false
	for _, a := range agMod.Agents() {
		if a.Key == remoteAgent.Key {
			foundAgent = true
			break
		}
	}
	if !foundAgent {
		t.Fatalf("agents module missing synced SSH agent %q", remoteAgent.Key)
	}
	// 3. Sessions module
	foundSess := false
	for _, s := range sessMod.AllSessions() {
		if s.Key == remoteSess.Key {
			foundSess = true
			break
		}
	}
	if !foundSess {
		t.Fatalf("sessions module missing synced SSH session %q", remoteSess.Key)
	}
	// 4. Rules module (mcp_sync)
	foundRule := false
	for _, r := range rulesFeat.Controller().RuleFiles() {
		if r.Path == remoteRule.Path {
			foundRule = true
			break
		}
	}
	if !foundRule {
		t.Fatalf("rules module missing synced SSH rule %q", remoteRule.Path)
	}
}

// TestCrossModuleSharedTelemetryCollector 验证 Shell 与 Settings/Heatmap 共享同一份遥测采集器实例。
func TestCrossModuleSharedTelemetryCollector(t *testing.T) {
	dir := t.TempDir()
	setFeat, histFeat, heatFeat := settingsui.NewFeatureSet()

	opts := shell.Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}
	attachStorageHooks(&opts)
	app := shell.New(opts, setFeat, histFeat, heatFeat)
	defer func() { _ = app.Shutdown() }()

	shared, ok := host.LookupService[*telemetry.Collector](app.Services())
	if !ok || shared == nil {
		t.Fatal("shell did not register shared *telemetry.Collector in HostContext.Services()")
	}
	if setFeat.Controller().Telemetry() != shared {
		t.Fatal("settings/heatmap created a duplicate telemetry.Collector instead of reusing shell collector")
	}

	app.HostContext().TrackFeature(string(telemetry.CategoryClick), "open_agents", "agents", nil)
	shared.Flush()
	if snap := setFeat.Controller().Telemetry().Snapshot(); snap.TotalEvents == 0 {
		t.Fatal("expected shell TrackFeature event to appear in heatmap telemetry snapshot")
	}
	if err := setFeat.Controller().Telemetry().Clear(); err != nil {
		t.Fatalf("Clear telemetry failed: %v", err)
	}
	if snap := shared.Snapshot(); snap.TotalEvents != 0 {
		t.Fatalf("expected shared collector cleared cleanly, got TotalEvents=%d", snap.TotalEvents)
	}
}

// TestCrossModuleChatRulesResolution 验证 mcp_sync 暴露 RulesRuntimePort，Chat 与 Agents 均可解析已发现 Rules。
func TestCrossModuleChatRulesResolution(t *testing.T) {
	dir := t.TempDir()
	rulePath := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(rulePath, []byte("# Team Rules\n"), 0o600); err != nil {
		t.Fatalf("write rule fixture: %v", err)
	}

	agMod := agentsui.New()
	mcpFeat, rulesFeat := mcpsyncui.NewFeaturePair()
	chatMod := chatui.New()

	opts := shell.Options{
		DataDir:              dir,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}
	attachStorageHooks(&opts)
	app := shell.New(opts, agMod, mcpFeat, rulesFeat, chatMod)
	defer func() { _ = app.Shutdown() }()

	rp, ok := host.LookupService[host.RulesRuntimePort](app.Services())
	if !ok {
		t.Fatal("mcp_sync/ui did not register host.RulesRuntimePort")
	}

	uistore.Publish(app.Events(), host.RemoteHostSyncEvent{
		Env: envscan.Environment{ID: "ssh:rules-test", Kind: envscan.KindSSH, Label: "SSH · rules"},
		Rules: []model.RuleFile{{
			ID:      "ssh:rules-test:claude:CLAUDE.md",
			EnvID:   "ssh:rules-test",
			AgentID: "claude",
			Title:   "CLAUDE.md",
			Path:    rulePath,
			Exists:  true,
		}},
	})

	if got := rp.RuleFiles(); len(got) == 0 || got[0].Path != rulePath {
		t.Fatalf("expected RulesRuntimePort to expose %q, got %+v", rulePath, got)
	}
	if got := agMod.RuleFiles(); len(got) == 0 || got[0].Path != rulePath {
		t.Fatalf("expected AgentRuntimePort.RuleFiles() fallback to delegate to RulesRuntimePort, got %+v", got)
	}
}

// TestCrossModuleWorktreeRouteOpensWorkspaceModal 验证 Worktree 审查/合并路由在工作台正常打开对应弹窗。
func TestCrossModuleWorktreeRouteOpensWorkspaceModal(t *testing.T) {
	repoDir := t.TempDir()
	termMod := terminalui.New()
	cwMod := codewsui.New()

	app := shell.New(shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}, termMod, cwMod)
	defer func() { _ = app.Shutdown() }()

	app.HostContext().Navigate(host.ModuleCodeWorkspace, host.WorkspaceRoutePayload{
		GitAction: "review",
		Path:      repoDir,
		Branch:    "main",
	})
	if !app.Overlays().HasBlockingModal() {
		t.Fatal("expected Git Review modal overlay to open via WorkspaceRoutePayload")
	}
	app.Overlays().HandleEscape()

	app.HostContext().Navigate(host.ModuleCodeWorkspace, map[string]any{
		"gitAction": "merge",
		"path":      repoDir,
		"branch":    "feat/worktree",
	})
	if !app.Overlays().HasBlockingModal() {
		t.Fatal("expected Worktree Manager modal overlay to open via map[string]any payload")
	}
}

// TestCrossModuleWorkspaceTerminalFocus 验证工作台模式下终端提醒跳转不把会话 ID 当作文件路径打开。
func TestCrossModuleWorkspaceTerminalFocus(t *testing.T) {
	termMod := terminalui.New()
	cwMod := codewsui.New()

	app := shell.New(shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}, termMod, cwMod)
	defer func() { _ = app.Shutdown() }()

	cwPort, ok := host.LookupService[host.CodeWorkspacePort](app.Services())
	if !ok {
		t.Fatal("code_workspace/ui did not register host.CodeWorkspacePort")
	}
	app.SetSidebarMode("workspace")

	// 不存在的会话 ID 必须干净返回 false，不得误调 JumpToLocation 创建伪文件页签
	if cwPort.FocusTerminalSession("nonexistent-session-id") {
		t.Fatal("expected FocusTerminalSession to return false for unknown session ID")
	}
	if termMod.FocusTerminalSessionSmart("nonexistent-session-id") {
		t.Fatal("expected FocusTerminalSessionSmart to return false for unknown session ID")
	}
}

// TestCrossModuleSmartAwakeActivityTracking 验证终端与代码工作台模块均实现 AwakeActivityProvider 接入智能防休眠。
func TestCrossModuleSmartAwakeActivityTracking(t *testing.T) {
	termMod := terminalui.New()
	cwMod := codewsui.New()

	var _ host.AwakeActivityProvider = termMod
	var _ host.AwakeActivityProvider = cwMod

	app := shell.New(shell.Options{
		Demo:                 true,
		DisableDesktop:       true,
		DisableTrayAndHotKey: true,
		LanguageOverride:     "en",
	}, termMod, cwMod)
	defer func() { _ = app.Shutdown() }()

	if active, reason := termMod.AwakeActivityReason(); active && reason != "terminal" {
		t.Fatalf("unexpected terminal awake reason %q", reason)
	}
	if active, reason := cwMod.AwakeActivityReason(); active && reason != "terminal" {
		t.Fatalf("unexpected code_workspace awake reason %q", reason)
	}
}
