package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/kit/formats"
)

func TestLocalEnginesAndTemplatesIntegrity(t *testing.T) {
	t.Parallel()
	engines := LocalEngineSpecs()
	if len(engines) != 6 {
		t.Fatalf("expected 6 built-in local engines, got %d", len(engines))
	}
	wantEngines := []string{"strata", "llamacpp", "ollama", "lmstudio", "vllm", "sglang"}
	for i, want := range wantEngines {
		if engines[i].ID != want {
			t.Fatalf("engine[%d] = %q, want %q", i, engines[i].ID, want)
		}
		if _, ok := FindLocalEngineSpec(want); !ok {
			t.Fatalf("FindLocalEngineSpec(%q) failed", want)
		}
		for _, target := range LocalClientTargetIDs() {
			params := DefaultLocalTemplateParams(want, target)
			tpl := RenderLocalClientTemplate(params)
			if strings.TrimSpace(tpl.Snippet) == "" {
				t.Fatalf("empty client snippet for %s/%s", want, target)
			}
			if err := formats.Validate(tpl.Format, tpl.Snippet); err != nil {
				t.Fatalf("invalid %s client template for %s/%s: %v\n%s", tpl.Format, want, target, err, tpl.Snippet)
			}
		}
		srv := RenderLocalServerTemplate(DefaultLocalTemplateParams(want, "claude"))
		if strings.TrimSpace(srv.ConfigSnippet) == "" || strings.TrimSpace(srv.LaunchCommand) == "" {
			t.Fatalf("empty server template for %s", want)
		}
		if want == "vllm" || want == "sglang" {
			if srv.LaunchFormat != "SH" {
				t.Fatalf("POSIX command mislabeled as %q for %s", srv.LaunchFormat, want)
			}
		} else if srv.LaunchFormat != "CMD (.cmd)" || srv.LaunchTitleKey != "t_local_tpl_srv_launch_batch" || !strings.HasPrefix(srv.LaunchCommand, "setlocal DisableDelayedExpansion\n") {
			t.Fatalf("Windows template must identify its batch format and disable delayed expansion: %s", want)
		}
		if srv.ConfigFormat == formats.FormatJSON {
			if err := formats.Validate(formats.FormatJSON, srv.ConfigSnippet); err != nil {
				t.Fatalf("invalid JSON server config for %s: %v", want, err)
			}
		}
	}
}

func TestCreateLocalTemplateProfileClaudePreservesExistingAndRoundTrips(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	origSettings := `{
  "model": "claude-sonnet-4-5",
  "permissions": {
    "allow": ["Bash", "Read", "Edit"],
    "deny": ["Bash(sudo *)"]
  },
  "hooks": {
    "PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "echo ok"}]}]
  },
  "statusLine": {
    "type": "command",
    "command": "ccline"
  },
  "env": {
    "ANTHROPIC_BASE_URL": "https://api.anthropic.com",
    "ANTHROPIC_AUTH_TOKEN": "sk-cloud-real-token"
  }
}
`
	mustWriteFile(t, settingsPath, origSettings)

	agent := makeTestAgent(t, "claude", home)
	// 先备份原始云端方案
	cloudProf, err := CaptureCurrentConfigProfile(dataDir, agent, "Cloud Official", "cloud backup")
	if err != nil {
		t.Fatalf("CaptureCurrentConfigProfile failed: %v", err)
	}

	params := DefaultLocalTemplateParams("strata", "claude")
	params.BaseURL = "http://127.0.0.1:8080/v1" // 验证自动去除多余 /v1
	params.Model = "qwen4-35b-a3b-dealignai"
	params.ContextWindow = 262144
	params.MaxOutputTokens = 32768
	params.ReasoningEffort = "medium"
	params.SingleSlotSafe = true

	localProf, err := CreateLocalTemplateProfile(dataDir, agent, params, "Strata 256K Local", "local strata")
	if err != nil {
		t.Fatalf("CreateLocalTemplateProfile(claude) failed: %v", err)
	}

	// 合成过程不得修改当前磁盘真实文件
	diskBeforeSwitch, _ := os.ReadFile(settingsPath)
	if !strings.Contains(string(diskBeforeSwitch), "sk-cloud-real-token") {
		t.Fatalf("CreateLocalTemplateProfile mutated live settings.json before switch")
	}

	// 切换至本地模板方案
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, localProf, agent); err != nil {
		t.Fatalf("SwitchToConfigProfile(local) failed: %v", err)
	}

	afterLocalRaw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read switched settings.json: %v", err)
	}
	obj, err := formats.ParseJSONObject(string(afterLocalRaw))
	if err != nil {
		t.Fatalf("parse switched settings.json: %v", err)
	}
	envMap := mapField(obj, "env")
	if stringField(envMap, "ANTHROPIC_BASE_URL") != "http://127.0.0.1:8080" {
		t.Fatalf("ANTHROPIC_BASE_URL should strip /v1, got %q", stringField(envMap, "ANTHROPIC_BASE_URL"))
	}
	if stringField(envMap, "ANTHROPIC_AUTH_TOKEN") != "strata-local" {
		t.Fatalf("ANTHROPIC_AUTH_TOKEN = %q, want strata-local", stringField(envMap, "ANTHROPIC_AUTH_TOKEN"))
	}
	if stringField(envMap, "CLAUDE_CODE_MAX_CONTEXT_TOKENS") != "262144" {
		t.Fatalf("CLAUDE_CODE_MAX_CONTEXT_TOKENS = %q, want 262144", stringField(envMap, "CLAUDE_CODE_MAX_CONTEXT_TOKENS"))
	}
	if stringField(envMap, "CLAUDE_CODE_MAX_OUTPUT_TOKENS") != "32768" {
		t.Fatalf("CLAUDE_CODE_MAX_OUTPUT_TOKENS = %q, want 32768", stringField(envMap, "CLAUDE_CODE_MAX_OUTPUT_TOKENS"))
	}
	if stringField(envMap, "CLAUDE_CODE_DISABLE_AUTO_MEMORY") != "1" {
		t.Fatalf("CLAUDE_CODE_DISABLE_AUTO_MEMORY = %q, want 1", stringField(envMap, "CLAUDE_CODE_DISABLE_AUTO_MEMORY"))
	}
	if stringField(obj, "effortLevel") != "medium" {
		t.Fatalf("effortLevel = %q, want medium", stringField(obj, "effortLevel"))
	}
	// 既有权限/hooks/statusLine 必须完整保留
	if mapField(obj, "permissions") == nil || mapField(obj, "hooks") == nil || mapField(obj, "statusLine") == nil {
		t.Fatalf("existing permissions/hooks/statusLine were lost after local template switch")
	}

	// 切回云端方案应无痕恢复原始配置
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, cloudProf, agent); err != nil {
		t.Fatalf("SwitchToConfigProfile(cloud) failed: %v", err)
	}
	restoredRaw, _ := os.ReadFile(settingsPath)
	restoredObj, _ := formats.ParseJSONObject(string(restoredRaw))
	restoredEnv := mapField(restoredObj, "env")
	if stringField(restoredEnv, "ANTHROPIC_AUTH_TOKEN") != "sk-cloud-real-token" {
		t.Fatalf("cloud token was not restored cleanly: %q", stringField(restoredEnv, "ANTHROPIC_AUTH_TOKEN"))
	}
	if stringField(restoredEnv, "CLAUDE_CODE_MAX_CONTEXT_TOKENS") != "" {
		t.Fatalf("local-only CLAUDE_CODE_MAX_CONTEXT_TOKENS leaked into cloud profile")
	}
}

func TestCreateLocalTemplateProfileCodexPatchesCompactionAndPreservesProjects(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	origTOML := `model = "gpt-5.6-sol"
model_provider = "nexus_cloud"
model_reasoning_effort = "max"

[agents]
max_threads = 4

[features]
memories = true
enable_request_compression = true
responses_websockets_v2 = true
unified_exec = true

[desktop]
ambient-suggestions-enabled = true

[projects.'D:\code\ssx\agent_deck']
trust_level = "trusted"

[model_providers.nexus_cloud]
name = "OpenAI"
base_url = "https://cloud.example/v1"
wire_api = "responses"
requires_openai_auth = true
`
	mustWriteFile(t, cfgPath, origTOML)

	agent := makeTestAgent(t, "codex", home)
	cloudProf, err := CaptureCurrentConfigProfile(dataDir, agent, "Codex Cloud", "orig")
	if err != nil {
		t.Fatalf("CaptureCurrentConfigProfile(codex) failed: %v", err)
	}

	params := DefaultLocalTemplateParams("strata", "codex")
	params.BaseURL = "http://127.0.0.1:8080" // 验证自动补齐 /v1
	params.Model = "qwen4-35b-a3b-dealignai"
	params.ContextWindow = 262144
	params.MaxOutputTokens = 32768
	params.ReasoningEffort = "low"
	params.SingleSlotSafe = true

	localProf, err := CreateLocalTemplateProfile(dataDir, agent, params, "Codex Strata Local", "local")
	if err != nil {
		t.Fatalf("CreateLocalTemplateProfile(codex) failed: %v", err)
	}

	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, localProf, agent); err != nil {
		t.Fatalf("SwitchToConfigProfile(codex local) failed: %v", err)
	}

	switchedRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read switched config.toml: %v", err)
	}
	parsed, err := formats.ParseTOML(string(switchedRaw))
	if err != nil {
		t.Fatalf("parse switched config.toml: %v\n%s", err, string(switchedRaw))
	}
	if stringField(parsed, "model") != "qwen4-35b-a3b-dealignai" {
		t.Fatalf("model = %q", stringField(parsed, "model"))
	}
	if stringField(parsed, "model_provider") != "strata_local" {
		t.Fatalf("model_provider = %q, want strata_local", stringField(parsed, "model_provider"))
	}
	providers := mapField(parsed, "model_providers")
	strataTbl := mapField(providers, "strata_local")
	if stringField(strataTbl, "base_url") != "http://127.0.0.1:8080/v1" {
		t.Fatalf("base_url = %q, want http://127.0.0.1:8080/v1", stringField(strataTbl, "base_url"))
	}
	capTbl := mapField(strataTbl, "capabilities")
	if stringField(capTbl, "remote_compaction") != "unsupported" {
		t.Fatalf("remote_compaction = %q, want unsupported", stringField(capTbl, "remote_compaction"))
	}
	// 云端 provider 表和 projects 信任列表必须保留
	if mapField(providers, "nexus_cloud") == nil {
		t.Fatalf("existing cloud provider table nexus_cloud was lost")
	}
	if mapField(parsed, "projects") == nil {
		t.Fatalf("existing projects trust table was lost")
	}
	feats := mapField(parsed, "features")
	if b, ok := feats["memories"].(bool); !ok || b {
		t.Fatalf("features.memories should be false, got %#v", feats["memories"])
	}
	if b, ok := feats["enable_request_compression"].(bool); !ok || b {
		t.Fatalf("features.enable_request_compression should be false, got %#v", feats["enable_request_compression"])
	}
	if b, ok := feats["responses_websockets_v2"].(bool); !ok || b {
		t.Fatalf("features.responses_websockets_v2 should be false, got %#v", feats["responses_websockets_v2"])
	}
	if b, ok := feats["unified_exec"].(bool); !ok || !b {
		t.Fatalf("unrelated feature unified_exec should stay true, got %#v", feats["unified_exec"])
	}

	// 切回云端方案应完整恢复 memories=true 与 nexus_cloud
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, cloudProf, agent); err != nil {
		t.Fatalf("SwitchToConfigProfile(codex cloud) failed: %v", err)
	}
	restoredRaw, _ := os.ReadFile(cfgPath)
	restoredParsed, _ := formats.ParseTOML(string(restoredRaw))
	if stringField(restoredParsed, "model_provider") != "nexus_cloud" {
		t.Fatalf("restored model_provider = %q, want nexus_cloud", stringField(restoredParsed, "model_provider"))
	}
	if b, ok := mapField(restoredParsed, "features")["memories"].(bool); !ok || !b {
		t.Fatalf("restored features.memories should be true")
	}
}

func TestCreateLocalTemplateProfileOpenCodePreservesExistingKeys(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	cfgPath := filepath.Join(home, ".config", "opencode", "opencode.json")
	mustWriteFile(t, cfgPath, `{
  "theme": "dark",
  "autoupdate": false
}
`)
	agent := makeTestAgent(t, "opencode", home)
	params := DefaultLocalTemplateParams("llamacpp", "opencode")
	params.Model = "qwen4-35b"
	params.ContextWindow = 65536
	params.MaxOutputTokens = 8192

	prof, err := CreateLocalTemplateProfile(dataDir, agent, params, "OpenCode llama.cpp", "")
	if err != nil {
		t.Fatalf("CreateLocalTemplateProfile(opencode) failed: %v", err)
	}
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, prof, agent); err != nil {
		t.Fatalf("SwitchToConfigProfile(opencode) failed: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	obj, err := formats.ParseJSONObject(string(raw))
	if err != nil {
		t.Fatalf("parse opencode.json: %v", err)
	}
	if stringField(obj, "theme") != "dark" {
		t.Fatalf("existing theme key lost")
	}
	if stringField(obj, "model") != "llamacpp_local/qwen4-35b" {
		t.Fatalf("opencode model = %q", stringField(obj, "model"))
	}
	if mapField(mapField(obj, "providers"), "llamacpp_local") == nil {
		t.Fatalf("opencode provider llamacpp_local missing")
	}
}

func TestLocalTemplatesReviewRegressions(t *testing.T) {
	t.Parallel()

	// Issue 2: 全 6 个引擎的 Codex 预览与克隆均强制 wire_api = "responses"（禁用已废弃的 chat）
	for _, eng := range LocalEngineSpecs() {
		tpl := RenderLocalClientTemplate(DefaultLocalTemplateParams(eng.ID, "codex"))
		if !strings.Contains(tpl.Snippet, `wire_api = "responses"`) {
			t.Fatalf("codex template for %s missing wire_api = \"responses\":\n%s", eng.ID, tpl.Snippet)
		}
		if strings.Contains(tpl.Snippet, `wire_api = "chat"`) {
			t.Fatalf("codex template for %s must not emit wire_api = \"chat\":\n%s", eng.ID, tpl.Snippet)
		}
	}
	for _, engID := range []string{"lmstudio", "sglang"} {
		home := t.TempDir()
		dataDir := t.TempDir()
		snapDir := filepath.Join(t.TempDir(), "snaps")
		cfgPath := filepath.Join(home, ".codex", "config.toml")
		mustWriteFile(t, cfgPath, "model = \"gpt-5\"\n")
		agent := makeTestAgent(t, "codex", home)
		prof, err := CreateLocalTemplateProfile(dataDir, agent, DefaultLocalTemplateParams(engID, "codex"), "Codex "+engID, "")
		if err != nil {
			t.Fatalf("CreateLocalTemplateProfile(codex/%s) failed: %v", engID, err)
		}
		if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, prof, agent); err != nil {
			t.Fatalf("SwitchToConfigProfile(codex/%s) failed: %v", engID, err)
		}
		raw, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(raw), `wire_api = "responses"`) || strings.Contains(string(raw), `wire_api = "chat"`) {
			t.Fatalf("cloned codex config for %s must use responses:\n%s", engID, string(raw))
		}
	}

	// Issue 3 & Issue 4: Strata 服务端配置必须包含 tokenizer 与完整 vision 块；默认仅监听 127.0.0.1 且尊重用户 API Key（禁用 --no-api-key）
	strataParams := DefaultLocalTemplateParams("strata", "claude")
	strataParams.APIKey = "sk-strata-secret-99"
	strataSrv := RenderLocalServerTemplate(strataParams)
	strataObj, err := formats.ParseJSONObject(strataSrv.ConfigSnippet)
	if err != nil {
		t.Fatalf("parse strata server config: %v", err)
	}
	if stringField(strataObj, "tokenizer") == "" {
		t.Fatalf("strata server config missing tokenizer field")
	}
	if stringField(strataObj, "cwd") == "" {
		t.Fatalf("strata server config missing cwd field")
	}
	visionObj := mapField(strataObj, "vision")
	if visionObj == nil || stringField(visionObj, "exe") == "" || stringField(visionObj, "mmproj") == "" || stringField(visionObj, "model") == "" {
		t.Fatalf("strata server config missing complete vision block: %#v", visionObj)
	}
	if stringField(strataObj, "host") != "127.0.0.1" {
		t.Fatalf("strata server default host should be 127.0.0.1, got %q", stringField(strataObj, "host"))
	}
	if stringField(strataObj, "api_key") != "sk-strata-secret-99" {
		t.Fatalf("strata server api_key = %q, want sk-strata-secret-99", stringField(strataObj, "api_key"))
	}
	if strings.Contains(strataSrv.LaunchCommand, "--no-api-key") {
		t.Fatalf("strata launch command must not hardcode --no-api-key:\n%s", strataSrv.LaunchCommand)
	}
	if !strings.Contains(strataSrv.LaunchCommand, "--host 127.0.0.1") || !strings.Contains(strataSrv.LaunchCommand, `--api-key "sk-strata-secret-99"`) {
		t.Fatalf("strata launch command missing loopback host or api-key:\n%s", strataSrv.LaunchCommand)
	}

	// Issue 4 (全引擎): 默认服务端均不暴露 0.0.0.0，且用户填写 Key 时均生效
	for _, eng := range LocalEngineSpecs() {
		p := DefaultLocalTemplateParams(eng.ID, "claude")
		p.APIKey = "sk-custom-key-42"
		srv := RenderLocalServerTemplate(p)
		if strings.Contains(srv.ConfigSnippet, "0.0.0.0") || strings.Contains(srv.LaunchCommand, "0.0.0.0") {
			t.Fatalf("server template for %s should default to loopback, not 0.0.0.0:\ncfg:\n%s\ncmd:\n%s", eng.ID, srv.ConfigSnippet, srv.LaunchCommand)
		}
		if eng.ID == "strata" || eng.ID == "llamacpp" {
			if !strings.Contains(srv.LaunchCommand, `--api-key "sk-custom-key-42"`) {
				t.Fatalf("server launch command for %s did not apply user API key:\n%s", eng.ID, srv.LaunchCommand)
			}
		} else if eng.ID == "vllm" || eng.ID == "sglang" {
			if !strings.Contains(srv.LaunchCommand, `--api-key 'sk-custom-key-42'`) {
				t.Fatalf("server launch command for %s did not apply user API key:\n%s", eng.ID, srv.LaunchCommand)
			}
		}
	}

	// Issue 5, 6 & 7: roo 正确映射到 cline；cline/openai_generic 为纯复制参考且 CreateLocalTemplateProfile 拒绝污染 MCP 文件
	if got := DefaultLocalTemplateParams("strata", "roo").AgentID; got != "cline" {
		t.Fatalf("roo should normalize to cline target, got %q", got)
	}
	if LocalClientTargetCanClone("cline") || LocalClientTargetCanClone("roo") || LocalClientTargetCanClone("openai_generic") {
		t.Fatalf("cline/roo/openai_generic must not be direct-cloneable")
	}
	if RenderLocalClientTemplate(DefaultLocalTemplateParams("strata", "cline")).CanCloneProfile {
		t.Fatalf("cline preview template must report CanCloneProfile=false")
	}
	for _, extID := range []string{"cline", "roo"} {
		home := t.TempDir()
		dataDir := t.TempDir()
		ag := makeTestAgent(t, extID, home)
		origMCP := "{\n  \"mcpServers\": {\"demo\": {\"command\": \"npx\"}}\n}\n"
		mustWriteFile(t, ag.PrimaryConfigPath, origMCP)
		if _, err := CreateLocalTemplateProfile(dataDir, ag, DefaultLocalTemplateParams("strata", extID), "ShouldFail", ""); err == nil {
			t.Fatalf("CreateLocalTemplateProfile(%s) should return unsupported error, got nil", extID)
		}
		afterMCP, _ := os.ReadFile(ag.PrimaryConfigPath)
		if string(afterMCP) != origMCP {
			t.Fatalf("%s MCP file must stay untouched after rejected clone:\n%s", extID, string(afterMCP))
		}
	}

	// Issue 8: Claude 选择 off 时预览与克隆均关闭思考（alwaysThinkingEnabled=false 且清除旧 effortLevel）
	offParams := DefaultLocalTemplateParams("strata", "claude")
	offParams.ReasoningEffort = "off"
	offPreview := RenderLocalClientTemplate(offParams)
	offPreviewObj, err := formats.ParseJSONObject(offPreview.Snippet)
	if err != nil {
		t.Fatalf("parse claude off preview: %v", err)
	}
	if v, ok := offPreviewObj["alwaysThinkingEnabled"].(bool); !ok || v {
		t.Fatalf("claude off preview must set alwaysThinkingEnabled=false, got %#v", offPreviewObj["alwaysThinkingEnabled"])
	}
	if _, exists := offPreviewObj["effortLevel"]; exists {
		t.Fatalf("claude off preview must omit effortLevel, got %#v", offPreviewObj["effortLevel"])
	}
	{
		home := t.TempDir()
		dataDir := t.TempDir()
		snapDir := filepath.Join(t.TempDir(), "snaps")
		settingsPath := filepath.Join(home, ".claude", "settings.json")
		mustWriteFile(t, settingsPath, "{\n  \"effortLevel\": \"high\",\n  \"alwaysThinkingEnabled\": true,\n  \"permissions\": {\"allow\": [\"Read\"]}\n}\n")
		ag := makeTestAgent(t, "claude", home)
		prof, err := CreateLocalTemplateProfile(dataDir, ag, offParams, "Claude Off", "")
		if err != nil {
			t.Fatalf("CreateLocalTemplateProfile(claude off) failed: %v", err)
		}
		if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, prof, ag); err != nil {
			t.Fatalf("SwitchToConfigProfile(claude off) failed: %v", err)
		}
		raw, _ := os.ReadFile(settingsPath)
		obj, _ := formats.ParseJSONObject(string(raw))
		if v, ok := obj["alwaysThinkingEnabled"].(bool); !ok || v {
			t.Fatalf("claude off clone must set alwaysThinkingEnabled=false, got %#v", obj["alwaysThinkingEnabled"])
		}
		if _, exists := obj["effortLevel"]; exists {
			t.Fatalf("claude off clone must delete stale effortLevel, got %#v\n%s", obj["effortLevel"], string(raw))
		}
	}

	// Issue 9: vLLM 与 SGLang 默认 Qwen3-Coder 必须使用 qwen3_coder 工具调用解析器
	vllmSrv := RenderLocalServerTemplate(DefaultLocalTemplateParams("vllm", "claude"))
	if !strings.Contains(vllmSrv.LaunchCommand, "--tool-call-parser qwen3_coder") {
		t.Fatalf("vLLM default Qwen3-Coder command must use --tool-call-parser qwen3_coder:\n%s", vllmSrv.LaunchCommand)
	}
	sglangSrv := RenderLocalServerTemplate(DefaultLocalTemplateParams("sglang", "claude"))
	if !strings.Contains(sglangSrv.LaunchCommand, "--tool-call-parser qwen3_coder") {
		t.Fatalf("SGLang default Qwen3-Coder command must use --tool-call-parser qwen3_coder:\n%s", sglangSrv.LaunchCommand)
	}
}

func TestLocalTemplatesRecheckFourP2Regressions(t *testing.T) {
	t.Parallel()

	// Recheck 1: 精确保留局域网 IP 与 IPv6 ::1，禁止擅自扩成 0.0.0.0 或强转协议族
	lanParams := DefaultLocalTemplateParams("strata", "claude")
	lanParams.BaseURL = "http://192.168.1.50:8080"
	lanParams.APIKey = "lan-secret"
	lanSrv := RenderLocalServerTemplate(lanParams)
	lanObj, err := formats.ParseJSONObject(lanSrv.ConfigSnippet)
	if err != nil {
		t.Fatalf("parse lan strata cfg: %v", err)
	}
	if stringField(lanObj, "host") != "192.168.1.50" {
		t.Fatalf("expected exact LAN IP 192.168.1.50, got %q", stringField(lanObj, "host"))
	}
	if !strings.Contains(lanSrv.LaunchCommand, "--host 192.168.1.50") || strings.Contains(lanSrv.LaunchCommand, "0.0.0.0") {
		t.Fatalf("LAN launch command must bind exact IP 192.168.1.50 without 0.0.0.0:\n%s", lanSrv.LaunchCommand)
	}

	ipv6Params := DefaultLocalTemplateParams("strata", "codex")
	ipv6Params.BaseURL = "http://[::1]:8080/v1"
	ipv6Params.APIKey = "ipv6-secret"
	ipv6Srv := RenderLocalServerTemplate(ipv6Params)
	ipv6Obj, _ := formats.ParseJSONObject(ipv6Srv.ConfigSnippet)
	if stringField(ipv6Obj, "host") != "::1" {
		t.Fatalf("expected IPv6 loopback ::1 preserved, got %q", stringField(ipv6Obj, "host"))
	}
	if !strings.Contains(ipv6Srv.LaunchCommand, "--host ::1") || strings.Contains(ipv6Srv.LaunchCommand, "127.0.0.1") {
		t.Fatalf("IPv6 loopback launch command must preserve ::1:\n%s", ipv6Srv.LaunchCommand)
	}
	ollamaIPv6 := DefaultLocalTemplateParams("ollama", "codex")
	ollamaIPv6.BaseURL = "http://[::1]:11434/v1"
	ollamaIPv6Srv := RenderLocalServerTemplate(ollamaIPv6)
	if !strings.Contains(ollamaIPv6Srv.ConfigSnippet, "OLLAMA_HOST=[::1]:11434") {
		t.Fatalf("Ollama IPv6 loopback must bracket host:\n%s", ollamaIPv6Srv.ConfigSnippet)
	}

	// Recheck 2: 包含反斜杠的 API Key 在 Windows CMD 与 POSIX Shell 启动命令中均保持字面值一致
	for _, engID := range []string{"strata", "llamacpp"} {
		p := DefaultLocalTemplateParams(engID, "claude")
		p.APIKey = `probe\literal`
		srv := RenderLocalServerTemplate(p)
		if !strings.Contains(srv.LaunchCommand, `--api-key "probe\literal"`) {
			t.Fatalf("%s Windows CMD launch command corrupted backslash API key:\n%s", engID, srv.LaunchCommand)
		}
		if strings.Contains(srv.LaunchCommand, `probe\\literal`) {
			t.Fatalf("%s Windows CMD launch command must not double literal backslash:\n%s", engID, srv.LaunchCommand)
		}
	}
	if got := quoteWindowsCMDArg(`trail\`); got != `"trail\\"` {
		t.Fatalf("trailing backslash before closing quote must double: got %s", got)
	}
	if got := quoteWindowsArgvW(`a\"b`); got != `"a\\\"b"` {
		t.Fatalf("backslash before quote must escape cleanly in argvW: got %s", got)
	}
	if got := quoteWindowsCMDArg(`a\"b`); got != `^"a\\\^"b^"` {
		t.Fatalf("quoteWindowsCMDArg must caret-escape quotes for outer cmd.exe: got %s", got)
	}

	// Recheck 5 (Scoped IPv6): 带网卡编号/作用域的 IPv6 地址不得被回退为 127.0.0.1
	for _, engID := range []string{"strata", "llamacpp", "ollama", "lmstudio", "vllm", "sglang"} {
		sp := DefaultLocalTemplateParams(engID, "codex")
		sp.BaseURL = "http://[fe80::1234%2512]:8080/v1"
		sp.APIKey = "scoped-secret"
		ssrv := RenderLocalServerTemplate(sp)
		if !strings.Contains(ssrv.ConfigSnippet, "fe80::1234%12") {
			t.Fatalf("%s server config lost scoped IPv6 fe80::1234%%12:\n%s", engID, ssrv.ConfigSnippet)
		}
		if strings.Contains(ssrv.ConfigSnippet, "127.0.0.1") {
			t.Fatalf("%s server config must not fall back scoped IPv6 to 127.0.0.1:\n%s", engID, ssrv.ConfigSnippet)
		}
		if engID == "ollama" && !strings.Contains(ssrv.ConfigSnippet, "OLLAMA_HOST=[fe80::1234%12]:8080") {
			t.Fatalf("ollama scoped IPv6 must use bracketed host:port:\n%s", ssrv.ConfigSnippet)
		}
		if engID == "strata" || engID == "llamacpp" {
			if !strings.Contains(ssrv.LaunchCommand, `^"fe80::1234%%12^"`) {
				t.Fatalf("%s Windows CMD launch command must protect %%12 in scoped IPv6:\n%s", engID, ssrv.LaunchCommand)
			}
		}
		if engID == "vllm" || engID == "sglang" {
			if !strings.Contains(ssrv.LaunchCommand, `'fe80::1234%12'`) {
				t.Fatalf("%s POSIX launch command must preserve scoped IPv6:\n%s", engID, ssrv.LaunchCommand)
			}
		}
	}
	for _, engID := range []string{"vllm", "sglang"} {
		p := DefaultLocalTemplateParams(engID, "claude")
		p.APIKey = `probe\literal`
		srv := RenderLocalServerTemplate(p)
		if !strings.Contains(srv.LaunchCommand, `--api-key 'probe\literal'`) {
			t.Fatalf("%s POSIX launch command must single-quote literal backslash API key:\n%s", engID, srv.LaunchCommand)
		}
	}

	// Recheck 3: Claude Desktop 不得归一化为 Claude Code，也不得开放克隆写入 claude_desktop_config.json
	if LocalClientTargetCanClone("claude_desktop") {
		t.Fatalf("claude_desktop must not be cloneable as Claude Code")
	}
	if got := normalizeLocalTargetAgent("claude_desktop"); got == "claude" {
		t.Fatalf("claude_desktop must not normalize to claude, got %q", got)
	}
	{
		home := t.TempDir()
		dataDir := t.TempDir()
		ag := makeTestAgent(t, "claude_desktop", home)
		orig := "{\n  \"mcpServers\": {\"fs\": {\"command\": \"npx\"}}\n}\n"
		mustWriteFile(t, ag.PrimaryConfigPath, orig)
		if _, err := CreateLocalTemplateProfile(dataDir, ag, DefaultLocalTemplateParams("strata", "claude"), "BadDesktopClone", ""); err == nil {
			t.Fatalf("CreateLocalTemplateProfile(claude_desktop) must fail, got nil")
		}
		after, _ := os.ReadFile(ag.PrimaryConfigPath)
		if string(after) != orig {
			t.Fatalf("claude_desktop_config.json must stay untouched:\n%s", string(after))
		}
	}

	// Recheck 4: Qwen4 模型在 vLLM 与 SGLang 均应使用 --tool-call-parser qwen4 与 --reasoning-parser qwen4
	for _, engID := range []string{"vllm", "sglang"} {
		for _, modelName := range []string{"Qwen/Qwen4-35B-A3B", "Qwen/Qwen4-35B-A3B-FP8", "qwen4-35b-a3b-dealignai"} {
			p := DefaultLocalTemplateParams(engID, "claude")
			p.Model = modelName
			srv := RenderLocalServerTemplate(p)
			if !strings.Contains(srv.LaunchCommand, "--tool-call-parser qwen4") {
				t.Fatalf("%s/%s missing --tool-call-parser qwen4:\n%s", engID, modelName, srv.LaunchCommand)
			}
			if !strings.Contains(srv.LaunchCommand, "--reasoning-parser qwen4") {
				t.Fatalf("%s/%s missing --reasoning-parser qwen4:\n%s", engID, modelName, srv.LaunchCommand)
			}
			if strings.Contains(srv.LaunchCommand, "--tool-call-parser hermes") || strings.Contains(srv.LaunchCommand, "--tool-call-parser qwen25") {
				t.Fatalf("%s/%s must not fall back to hermes/qwen25:\n%s", engID, modelName, srv.LaunchCommand)
			}
		}
	}
}
