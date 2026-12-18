package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"gopkg.in/yaml.v3"
)

func providerTestEnv(t *testing.T) envscan.Environment {
	root := t.TempDir()
	return envscan.Environment{ID: "provider-tests", Kind: envscan.KindWindows, HomeDir: root, AppDataDir: filepath.Join(root, "Roaming"), LocalAppDataDir: filepath.Join(root, "Local")}
}

func writeProviderFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func providerRequest(env envscan.Environment, id string) QuickstartApplyRequest {
	return QuickstartApplyRequest{Env: env, TargetID: id, BaseURL: "https://new.example.test", APIKey: "new-test-key", Model: "test-model", ProviderID: "relay"}
}

func TestQuickstartProviderLayouts(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"kimi", "jcode", "codewhale", "trae_cli", "picoclaw", "nanocoder", "claurst"} {
		t.Run(id, func(t *testing.T) {
			env := providerTestEnv(t)
			req := providerRequest(env, id)
			if id == "codewhale" {
				req.Model = "claude-test"
			}
			if id == "claurst" {
				writeProviderFixture(t, env.JoinHome(".claurst", "settings.json"), `{"existing":true}`)
			}
			if id == "picoclaw" {
				writeProviderFixture(t, env.JoinHome(".picoclaw", "config.json"), `{"version":3,"model_list":[{"model_name":"local","model":"old"}]}`)
				writeProviderFixture(t, env.JoinHome(".picoclaw", ".security.yml"), "model_list:\n  local:0:\n    api_keys: [old-test-key]\n")
			}
			paths := PreviewQuickstartTargetPaths(req)
			res, err := ApplyQuickstartConfig(req, t.TempDir(), 3)
			if err != nil {
				t.Fatal(err)
			}
			if len(paths) != len(res.WrittenPaths) {
				t.Fatalf("preview %v wrote %v", paths, res.WrittenPaths)
			}
			raw := mustReadFile(t, paths[0])
			switch id {
			case "kimi":
				if !strings.Contains(raw, `type = "openai"`) {
					t.Fatal(raw)
				}
				oldEnv := providerTestEnv(t)
				req.Env = oldEnv
				legacy := oldEnv.JoinHome(".kimi", "config.toml")
				writeProviderFixture(t, legacy, "")
				if PreviewQuickstartTargetPaths(req)[0] != legacy {
					t.Fatal("wrong Kimi preview")
				}
				req.PreviewPath = legacy
				writeProviderFixture(t, oldEnv.JoinHome(".kimi-code", "config.toml"), "# changed")
				if _, err := ApplyQuickstartConfig(req, t.TempDir(), 3); err == nil {
					t.Fatal("changed target was not rejected")
				}
			case "jcode":
				doc, err := formats.ParseTOML(raw)
				if err != nil {
					t.Fatal(err)
				}
				provider := mapField(doc, "provider")
				profile := mapField(mapField(doc, "providers"), stringField(provider, "default_provider"))
				if profile["base_url"] != req.BaseURL+"/v1" || profile["api_key"] != req.APIKey || profile["type"] != "openai-compatible" || provider["api_key"] != nil {
					t.Fatal(raw)
				}
			case "codewhale":
				if !strings.Contains(raw, `wire = "anthropic"`) {
					t.Fatal(raw)
				}
			case "trae_cli":
				var doc map[string]any
				if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
					t.Fatal(err)
				}
				cfg := mapField(mapField(doc, "agents"), "trae_agent")
				m := mapField(mapField(doc, "models"), stringField(cfg, "model"))
				for _, k := range []string{"temperature", "top_p", "top_k", "parallel_tool_calls", "max_retries"} {
					if _, ok := m[k]; !ok {
						t.Fatal(k)
					}
				}
				if cfg["max_steps"] == nil || cfg["enable_lakeview"] != false || QuickstartRuntimeEnv(req)["TRAE_CONFIG_FILE"] != paths[0] {
					t.Fatal(raw)
				}
			case "picoclaw":
				obj, err := formats.ParseJSONObject(raw)
				if err != nil {
					t.Fatal(err)
				}
				alias := stringField(mapField(mapField(obj, "agents"), "defaults"), "model_name")
				list := obj["model_list"].([]any)
				if len(list) != 2 || list[1].(map[string]any)["model_name"] != alias || strings.Contains(raw, req.APIKey) {
					t.Fatal(raw)
				}
				var sec map[string]any
				secret := mustReadFile(t, paths[1])
				if err := yaml.Unmarshal([]byte(secret), &sec); err != nil {
					t.Fatal(err)
				}
				if mapField(mapField(sec, "model_list"), alias+":0")["api_keys"].([]any)[0] != req.APIKey || !strings.Contains(secret, "old-test-key") {
					t.Fatal("unexpected security file")
				}
			case "nanocoder":
				if AgentFilePath(env, id, "") != paths[0] || paths[0] != env.JoinAppData("nanocoder", "agents.config.json") {
					t.Fatal(paths)
				}
			case "claurst":
				if paths[0] != env.JoinHome(".claurst", "settings.json") || !strings.Contains(raw, "existing") {
					t.Fatal(paths)
				}
			}
		})
	}
}

func TestQwenRetainsOtherEndpointsAndKeys(t *testing.T) {
	t.Parallel()
	env := providerTestEnv(t)
	req := providerRequest(env, "qwen_code")
	path := env.JoinHome(".qwen", "settings.json")
	writeProviderFixture(t, path, `{"model":{"name":"test-model","baseUrl":"https://old.example/v1","param":123},"env":{"OPENAI_API_KEY":"existing"},"modelProviders":{"openai":[{"id":"test-model","baseUrl":"https://old.example/v1","envKey":"OPENAI_API_KEY"}]}}`)
	for range 2 {
		if _, err := ApplyQuickstartConfig(req, t.TempDir(), 3); err != nil {
			t.Fatal(err)
		}
	}
	obj, err := formats.ParseJSONObject(mustReadFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	list := mapField(obj, "modelProviders")["openai"].([]any)
	keys := mapField(obj, "env")
	if len(list) != 2 || keys["OPENAI_API_KEY"] != "existing" || keys[stringField(list[1].(map[string]any), "envKey")] != req.APIKey || mapField(obj, "model")["param"] == nil {
		t.Fatal("lost a sibling provider or metadata")
	}
	spec, _ := FindSpec(req.TargetID)
	v := ReadVisualConfig(buildSyntheticAgent(spec, env))
	if v.APIKey != req.APIKey || v.BaseURL != req.BaseURL+"/v1" {
		t.Fatal("wrong active provider")
	}
}

func TestProviderModelEditDoesNotMoveFastModel(t *testing.T) {
	t.Parallel()
	env := providerTestEnv(t)
	spec, _ := FindSpec("kilo_cli")
	path := env.JoinXDGConfig("kilo", "kilo.jsonc")
	writeProviderFixture(t, path, `{"model":"one/main","small_model":"two/fast","provider":{"one":{"models":{"main":{}},"options":{"baseURL":"https://first.example"}}}}`)
	agent := buildSyntheticAgent(spec, env)
	v := ReadVisualConfig(agent)
	v.Model = "updated"
	if err := ApplyVisualConfig(agent, v, t.TempDir(), 3); err != nil {
		t.Fatal(err)
	}
	obj, err := formats.ParseJSONObject(mustReadFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if obj["small_model"] != "two/fast" || obj["model"] != "one/updated" || strings.Contains(mustReadFile(t, path), "apiKey") {
		t.Fatal("model-only edit changed connection or fast model")
	}
}

func TestZeroClawScopedQuickstart(t *testing.T) {
	t.Parallel()
	env := providerTestEnv(t)
	req := providerRequest(env, "zeroclaw")
	path := env.JoinHome(".zeroclaw", "config.toml")
	before := `schema_version = 4
[agents.alice]
model_provider = "custom.agentdeck"
mcp_bundles = ["trusted"]
[agents.bob]
model_provider = "custom.agentdeck"
[providers.models.custom.agentdeck]
uri = "https://old.example"
model = "before"
`
	writeProviderFixture(t, path, before)
	preview, err := InspectQuickstartTarget(req)
	if err != nil || strings.Join(preview.AgentNames, ",") != "alice,bob" {
		t.Fatal(preview, err)
	}
	if _, err := ApplyQuickstartConfig(req, t.TempDir(), 4); err == nil || mustReadFile(t, path) != before {
		t.Fatal("ambiguous target changed")
	}
	req.ZeroClawAgent = "alice"
	if _, err := ApplyQuickstartConfig(req, t.TempDir(), 4); err != nil {
		t.Fatal(err)
	}
	raw := mustReadFile(t, path)
	doc, err := formats.ParseTOML(raw)
	if err != nil {
		t.Fatal(err)
	}
	agents := mapField(doc, "agents")
	if mapField(agents, "bob")["model_provider"] != "custom.agentdeck" || mapField(agents, "alice")["model_provider"] != "custom.agentdeck_2" || !strings.Contains(raw, "trusted") || !strings.Contains(raw, "https://old.example") || doc["api_key"] != nil {
		t.Fatal(raw)
	}
	for _, name := range []string{"single", "default"} {
		doc := map[string]any{"agents": map[string]any{name: map[string]any{}}}
		if name == "default" {
			mapField(doc, "agents")["second"] = map[string]any{}
		}
		got, err := zeroClawAgentNames(doc)
		if err != nil || len(got) != 1 || got[0] != name {
			t.Fatal(got, err)
		}
	}
}

func TestStructuredProviderProfileRoundTrip(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"kimi", "jcode", "codewhale", "zeroclaw", "zeroclaw_desktop"} {
		t.Run(id, func(t *testing.T) {
			env := providerTestEnv(t)
			snap := t.TempDir()
			req := providerRequest(env, id)
			if _, err := ApplyQuickstartConfig(req, snap, 3); err != nil {
				t.Fatal(err)
			}
			spec, _ := FindSpec(id)
			agent := buildSyntheticAgent(spec, env)
			v := ReadVisualConfig(agent)
			if v.BaseURL != req.BaseURL+"/v1" || v.APIKey != req.APIKey || v.Model != req.Model {
				t.Fatalf("provider read failed %q: %+v", id, v)
			}
			v.Model = "second"
			if err := ApplyVisualConfig(agent, v, snap, 3); err != nil {
				t.Fatal(err)
			}
			got := ReadVisualConfig(agent)
			if got.Model != v.Model || got.BaseURL != v.BaseURL || got.APIKey != v.APIKey {
				t.Fatal("profile update lost provider or credentials")
			}
			v.BaseURL = "https://second.example/v1"
			if err := ApplyVisualConfig(agent, v, snap, 3); err == nil {
				t.Fatal("did not require a new key")
			}
		})
	}
}

func TestProviderVisualRoundTripAndProtection(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"qwen_code", "cline", "cline_cli", "mimo_code", "mimo_desktop", "kilo_cli", "kilocode", "nanobot", "jetbrains", "comate", "nanoclaw", "twinny"} {
		t.Run(id, func(t *testing.T) {
			env := providerTestEnv(t)
			snap := t.TempDir()
			spec, _ := FindSpec(id)
			req := providerRequest(env, id)
			unsafe := id == "jetbrains" || id == "comate" || id == "nanoclaw" || id == "twinny"
			if unsafe {
				agent := buildSyntheticAgent(spec, env)
				if err := ApplyVisualConfig(agent, VisualConfig{APIKey: "must-not-write", Model: "x"}, snap, 2); err == nil {
					t.Fatal("unsafe basic form accepted")
				}
				if _, err := os.Stat(agent.PrimaryConfigPath); !os.IsNotExist(err) {
					t.Fatal("unexpected file")
				}
				return
			}
			paths := PreviewQuickstartTargetPaths(req)
			if strings.HasSuffix(paths[0], ".jsonc") {
				writeProviderFixture(t, paths[0], "{\n // preserved\n \"theme\":\"dark\",\"model\":\"old/default\"\n}")
				writeProviderFixture(t, strings.TrimSuffix(paths[0], "c"), `{"model":"stale"}`)
			}
			res, err := ApplyQuickstartConfig(req, snap, 4)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.WrittenPaths) != 1 || res.WrittenPaths[0] != paths[0] {
				t.Fatal(res)
			}
			agent := buildSyntheticAgent(spec, env)
			v := ReadVisualConfig(agent)
			if v.APIKey != req.APIKey || v.Model != req.Model || v.BaseURL == "" {
				t.Fatalf("visual read %s: %+v", id, v)
			}
			v.Model = "next-model"
			d, err := LoadConfigDraft(agent)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.ApplyVisual(v); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Save(snap, 4); err != nil {
				t.Fatal(err)
			}
			raw := mustReadFile(t, paths[0])
			obj, err := formats.ParseJSONObject(raw)
			if err != nil {
				t.Fatal(err)
			}
			if obj["apiKey"] != nil || obj["baseUrl"] != nil || !strings.Contains(raw, "next-model") {
				t.Fatal(raw)
			}
			if id == "qwen_code" && mapField(obj, "model")["name"] != "next-model" {
				t.Fatal(raw)
			}
			if strings.HasSuffix(paths[0], ".jsonc") && (!strings.Contains(raw, "preserved") || mustReadFile(t, strings.TrimSuffix(paths[0], "c")) != `{"model":"stale"}`) {
				t.Fatal(raw)
			}
			v.BaseURL = "https://other.example"
			if err := ApplyVisualConfig(agent, v, snap, 3); err == nil {
				t.Fatal("reused old credential when changing endpoint")
			}
		})
	}
}
