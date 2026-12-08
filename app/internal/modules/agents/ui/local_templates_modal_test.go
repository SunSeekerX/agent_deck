package ui

import (
	"os"
	"slices"
	"strings"
	"testing"

	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestLocalTemplatesModalOpenSwitchAndCloneCodex(t *testing.T) {
	m, h, cfgPath := newProfileInPlaceModuleFixture(t, "codex", map[string]string{
		"config": "model = \"gpt-5.6-sol\"\nmodel_provider = \"cloud_relay\"\n[features]\nmemories = true\nenable_request_compression = true\nresponses_websockets_v2 = true\n[projects.'D:\\\\code\\\\ssx\\\\agent_deck']\ntrust_level = \"trusted\"\n[model_providers.cloud_relay]\nname = \"Cloud\"\nbase_url = \"https://relay.example/v1\"\nwire_api = \"responses\"\nrequires_openai_auth = true\n",
	})
	ag := m.agents[0]

	// 打开本地模板库并预选当前 Codex Agent
	m.OpenLocalTemplatesModal(ag.Key, "strata")
	if !m.localTplModal.Open {
		t.Fatalf("expected local templates modal open")
	}
	if m.localTplModal.TargetAgentID != "codex" || m.localTplModal.EngineID != "strata" {
		t.Fatalf("unexpected initial selection: target=%q engine=%q", m.localTplModal.TargetAgentID, m.localTplModal.EngineID)
	}
	if !strings.HasSuffix(m.localTplModal.BaseURL, "/v1") {
		t.Fatalf("codex BaseURL should end with /v1, got %q", m.localTplModal.BaseURL)
	}

	// 切换至 Claude 目标应自动去掉 /v1，切回 Codex 应自动补齐 /v1
	m.selectLocalTemplateTarget("claude")
	if strings.HasSuffix(strings.ToLower(m.localTplModal.BaseURL), "/v1") {
		t.Fatalf("claude BaseURL should omit /v1, got %q", m.localTplModal.BaseURL)
	}
	m.selectLocalTemplateTarget("codex")
	if !strings.HasSuffix(m.localTplModal.BaseURL, "/v1") {
		t.Fatalf("codex BaseURL should restore /v1, got %q", m.localTplModal.BaseURL)
	}

	// 克隆并立即切换生效
	m.localTplModal.Model = "qwen4-35b-a3b-dealignai"
	m.localTplModal.ProfileName = "Strata 256K Codex"
	m.localTplModal.BackupCurrent = true
	m.localTplModal.ApplyNow = true
	m.commitLocalTemplateClone()

	if m.localTplModal.Open {
		t.Fatalf("modal should close after clone commit")
	}
	// 应生成 2 个方案（原始云端自动备份 + 新本地模板方案）
	profs, err := registry.ListConfigProfiles(m.dataDir())
	if err != nil {
		t.Fatalf("ListConfigProfiles failed: %v", err)
	}
	if len(profs) < 2 {
		t.Fatalf("expected backup + cloned local profile (>=2), got %d", len(profs))
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read switched config.toml: %v", err)
	}
	parsed, err := formats.ParseTOML(string(raw))
	if err != nil {
		t.Fatalf("parse switched config.toml: %v", err)
	}
	providers, _ := parsed["model_providers"].(map[string]any)
	strata, _ := providers["strata_local"].(map[string]any)
	caps, _ := strata["capabilities"].(map[string]any)
	if caps["remote_compaction"] != "unsupported" {
		t.Fatalf("expected remote_compaction=unsupported, got %#v", caps["remote_compaction"])
	}
	if providers["cloud_relay"] == nil {
		t.Fatalf("existing cloud_relay provider table should be preserved")
	}

	// 验证 Esc 键关闭弹窗与命令面板已注册本地模板命令
	m.OpenLocalTemplatesModal(ag.Key, "ollama")
	if !h.Overlays().HandleEscape() || m.localTplModal.Open {
		t.Fatalf("Escape should close local templates modal")
	}
	foundCmd := false
	for _, cmd := range m.Commands() {
		if cmd.ID == "agents.local_templates" {
			foundCmd = true
			break
		}
	}
	if !foundCmd {
		t.Fatalf("expected agents.local_templates command registered")
	}
}

func TestLocalTemplatesModalCloneClaudePreservesPermissions(t *testing.T) {
	m, _, settingsPath := newProfileInPlaceModuleFixture(t, "claude", map[string]string{
		"settings": "{\n  \"permissions\": {\"allow\": [\"Bash\", \"Read\"]},\n  \"env\": {\"ANTHROPIC_BASE_URL\": \"https://api.anthropic.com\"}\n}\n",
	})
	ag := m.agents[0]
	m.OpenLocalTemplatesModal(ag.Key, "strata")
	m.localTplModal.Model = "qwen4-35b-a3b-dealignai"
	m.localTplModal.ApplyNow = true
	m.commitLocalTemplateClone()

	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	obj, err := formats.ParseJSONObject(string(raw))
	if err != nil {
		t.Fatalf("parse settings.json: %v", err)
	}
	if obj["permissions"] == nil {
		t.Fatalf("existing permissions lost after local template clone")
	}
	envMap, _ := obj["env"].(map[string]any)
	if envMap["ANTHROPIC_AUTH_TOKEN"] != "strata-local" {
		t.Fatalf("expected placeholder ANTHROPIC_AUTH_TOKEN=strata-local, got %#v", envMap["ANTHROPIC_AUTH_TOKEN"])
	}
	if envMap["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "262144" {
		t.Fatalf("expected CLAUDE_CODE_MAX_CONTEXT_TOKENS=262144, got %#v", envMap["CLAUDE_CODE_MAX_CONTEXT_TOKENS"])
	}
}

func TestLocalTemplatesModalContinuousTypingKeepsFocus(t *testing.T) {
	h := newStubAgentsHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())
	m.LoadDemoData()
	m.OpenLocalTemplatesModal("", "strata")

	p := uikit.PaletteFor(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 800)
	tt.Frame()

	clickTextField := func(name string) {
		t.Helper()
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleTextField && a.Name == name && !a.Offscreen && a.Bounds.W > 0 {
				tt.ClickAt(a.Bounds.Center())
				tt.Frame()
				return
			}
		}
		t.Fatalf("text field %q not found among accessible controls", name)
	}

	// Issue 1: 连续逐字键入模型名称时不得失焦，必须保留全部字符且同步更新实时预览
	clickTextField(i18n.T("t_local_tpl_field_model"))
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("expected model input to be active after click")
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("x")
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("model input lost focus after first character 'x'")
	}
	tt.Type("y")
	tt.Frame()
	tt.Type("z")
	tt.Frame()
	if m.localTplModal.Model != "xyz" {
		t.Fatalf("continuous typing lost characters: got %q, want %q", m.localTplModal.Model, "xyz")
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), `"xyz"`) {
		t.Fatalf("live preview did not reflect typed model \"xyz\"")
	}

	// Token 输入框同样连续键入校验
	clickTextField(i18n.T("t_local_tpl_field_token"))
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("k")
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("token input lost focus after first character 'k'")
	}
	tt.Type("1")
	tt.Frame()
	tt.Type("2")
	tt.Frame()
	if m.localTplModal.APIKey != "k12" {
		t.Fatalf("token input lost characters: got %q, want %q", m.localTplModal.APIKey, "k12")
	}

	// BaseURL 与上下文窗口输入框同样连续键入校验
	clickTextField(i18n.T("t_local_tpl_field_base_url"))
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("http://127.0.0.1:")
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("base URL input lost focus mid-typing")
	}
	tt.Type("9090")
	tt.Frame()
	if m.localTplModal.BaseURL != "http://127.0.0.1:9090" {
		t.Fatalf("base URL lost characters: got %q", m.localTplModal.BaseURL)
	}

	clickTextField(i18n.T("t_local_tpl_field_context"))
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("6")
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("context input lost focus after first character '6'")
	}
	tt.Type("5536")
	tt.Frame()
	if m.localTplModal.ContextText != "65536" {
		t.Fatalf("context input lost characters: got %q", m.localTplModal.ContextText)
	}
}

func TestLocalTemplatesModalRooTargetAndCopyOnlyGuards(t *testing.T) {
	m, h, mcpPath := newProfileInPlaceModuleFixture(t, "roo", map[string]string{
		"mcp": "{\n  \"mcpServers\": {}\n}\n",
	})
	rooAgent := m.agents[0]

	// Issue 7: 从 Roo Code 打开模板库应选中 Cline / Roo Code 目标（而非 openai_generic）
	m.OpenLocalTemplatesModal(rooAgent.Key, "strata")
	if m.localTplModal.TargetAgentID != "cline" {
		t.Fatalf("expected roo to map to cline target, got %q", m.localTplModal.TargetAgentID)
	}
	if m.localTplModal.AgentKey != "" {
		t.Fatalf("copy-only cline target should not preselect AgentKey, got %q", m.localTplModal.AgentKey)
	}

	// Issue 5 & 6: cline 与 openai_generic 均不列出克隆候选，且不渲染主克隆按钮，强制调用也拒绝落盘
	for _, tgt := range []string{"cline", "openai_generic"} {
		m.selectLocalTemplateTarget(tgt)
		if cands := m.cloneableAgentsForLocalTarget(tgt); len(cands) != 0 {
			t.Fatalf("target %q should have 0 cloneable agents, got %d", tgt, len(cands))
		}
		p := uikit.PaletteFor(false)
		tt := ui.NewTester(func() {
			h.Overlays().RenderAll(p)
		}, 1280, 800)
		tt.Frame()
		var names []string
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleButton && !a.Offscreen {
				names = append(names, a.Name)
			}
		}
		if slices.Contains(names, i18n.T("t_local_tpl_btn_clone_apply")) || slices.Contains(names, i18n.T("t_local_tpl_btn_clone_save")) {
			t.Fatalf("copy-only target %q must not render clone primary button; buttons=%v", tgt, names)
		}
		m.commitLocalTemplateClone()
		if m.localTplModal.ErrMsg == "" {
			t.Fatalf("commitLocalTemplateClone(%q) should populate error message", tgt)
		}
	}

	raw, _ := os.ReadFile(mcpPath)
	if strings.Contains(string(raw), "baseUrl") || strings.Contains(string(raw), "openAiBaseUrl") {
		t.Fatalf("roo mcp_settings.json must stay unmodified:\n%s", string(raw))
	}
}

func TestLocalTemplatesModalExcludesClaudeDesktopFromClaudeCodeClone(t *testing.T) {
	m, _, desktopCfgPath := newProfileInPlaceModuleFixture(t, "claude_desktop", map[string]string{
		"config": "{\n  \"mcpServers\": {}\n}\n",
	})
	desktopAg := m.agents[0]

	// 仅有 Claude Desktop 时，打开模板库（无论全局入口还是从 Desktop 卡片入口）均不得将其选为 Claude Code 克隆目标
	m.OpenLocalTemplatesModal("", "strata")
	if m.localTplModal.AgentKey != "" {
		t.Fatalf("claude_desktop must not be auto-selected for claude target, got AgentKey=%q", m.localTplModal.AgentKey)
	}
	if cands := m.cloneableAgentsForLocalTarget("claude"); len(cands) != 0 {
		t.Fatalf("expected 0 cloneable claude agents when only claude_desktop exists, got %d", len(cands))
	}

	m.OpenLocalTemplatesModal(desktopAg.Key, "strata")
	if m.localTplModal.TargetAgentID == "claude" || m.localTplModal.AgentKey != "" {
		t.Fatalf("claude_desktop must not map to claude clone target: target=%q key=%q", m.localTplModal.TargetAgentID, m.localTplModal.AgentKey)
	}
	m.commitLocalTemplateClone()
	raw, _ := os.ReadFile(desktopCfgPath)
	if strings.Contains(string(raw), "ANTHROPIC_BASE_URL") || strings.Contains(string(raw), "effortLevel") {
		t.Fatalf("claude_desktop_config.json was unexpectedly mutated:\n%s", string(raw))
	}
}
