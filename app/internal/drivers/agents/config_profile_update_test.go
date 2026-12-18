package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func TestCodexProfileWindowIsolation(t *testing.T) {
	for _, id := range []string{"codex", "codex_desktop"} {
		t.Run(id, func(t *testing.T) {
			dataDir := t.TempDir()
			const url = "https://relay.example/a/v1"
			ag := makeProfileUpdateFixtureAgent(t, id, map[string]string{
				"config": "model_context_window = 262144\nmodel_provider = 'relay'\n[model_providers.relay]\nname = 'relay'\nbase_url = '" + url + "'\nrequires_openai_auth = true\n",
				"auth":   `{"OPENAI_API_KEY":"fixture","auth_mode":"apikey"}`,
			})
			p, err := CaptureCurrentConfigProfile(dataDir, ag, "original", "")
			if err != nil {
				t.Fatal(err)
			}
			for _, edited := range []bool{false, true} {
				input := UpstreamProfileInput{Name: "B", BaseURL: "https://relay.example/b/v1", APIKey: "fixture",
					ModelContextWindow: "262144", ContextWindowEdited: edited}
				next, err := UpdateUpstreamConfigProfile(dataDir, p.ID, ag, input)
				if err != nil {
					t.Fatal(err)
				}
				got := ReadConfigProfileVisual(ag, next)
				if (got.ModelContextWindow == "262144") != edited || (!edited && got.ModelContextWindow != "") {
					t.Fatalf("edited=%t, window=%q", edited, got.ModelContextWindow)
				}
			}
			same, err := CreateUpstreamConfigProfile(dataDir, ag, UpstreamProfileInput{Name: "same", BaseURL: url, APIKey: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			if w := ReadConfigProfileVisual(ag, same).ModelContextWindow; w != "" {
				t.Fatalf("inherited window %q", w)
			}
			official, err := CreateUpstreamConfigProfile(dataDir, ag, UpstreamProfileInput{Name: "default", OfficialDefault: true, AuthMode: "chatgpt", ModelContextWindow: "872K"})
			if err != nil {
				t.Fatal(err)
			}
			v := ReadConfigProfileVisual(ag, official)
			if v.AuthMode != "chatgpt" || v.BaseURL != "" || v.APIKey != "" || v.ModelContextWindow != "872000" {
				t.Fatalf("unexpected official profile mode=%q url=%q window=%q", v.AuthMode, v.BaseURL, v.ModelContextWindow)
			}
		})
	}
}

func TestCodexEndpointEditsPreserveURLAndAuth(t *testing.T) {
	for _, tc := range []struct{ name, before, after, catalog string }{
		{"path_case", "https://relay.example/TeamA/v1", "https://relay.example/teama/v1", "https://relay.example/teama/v1/models"},
		{"query_case", "https://relay.example/v1?route=TeamA", "https://relay.example/v1?route=teama", "https://relay.example/v1/models?route=teama"},
		{"path_slash", "https://relay.example/v1", "https://relay.example/v1/", "https://catalog.example/keep"},
		{"query_slash", "https://relay.example/v1?route=team", "https://relay.example/v1?route=team/", "https://relay.example/v1/models?route=team/"},
		{"host_case", "https://relay.example/v1", "https://RELAY.example/v1", "https://catalog.example/keep"},
		{"escaped_path", "https://relay.example/Team%2FA/v1?route=Blue", "https://relay.example/Team%2Fa/v1?route=blue", "https://relay.example/Team%2Fa/v1/models?route=blue"},
	} {
		for _, mode := range []string{"direct", "draft", "profile"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				t.Parallel()
				configBefore := fmt.Sprintf("# keep settings\nmodel = \"test-model\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = %q\nmodel_catalog_url = \"https://catalog.example/keep\"\nenv_key = \"TEAM_KEY\"\nrequires_openai_auth = false\n", tc.before)
				const authBefore = "{\"auth_mode\":\"chatgpt\",\"tokens\":{\"access_token\":\"test-personal-token\"}}\n"
				ag := makeProfileUpdateFixtureAgent(t, "codex", map[string]string{"config": configBefore, "auth": authBefore})
				visual := ReadVisualConfig(ag)
				visual.BaseURL = tc.after
				if !SameModelEndpoint(tc.before, tc.after) {
					visual.CodexCatalogURL = tc.catalog
				}
				var configAfter, authAfter string
				switch mode {
				case "direct":
					if err := ApplyVisualConfig(ag, visual, t.TempDir(), 5); err != nil {
						t.Fatal(err)
					}
				case "draft":
					draft, err := LoadConfigDraft(ag)
					if err != nil {
						t.Fatal(err)
					}
					if err := draft.ApplyVisual(visual); err != nil {
						t.Fatal(err)
					}
					if _, err := draft.Save(t.TempDir(), 5); err != nil {
						t.Fatal(err)
					}
				case "profile":
					dataDir := t.TempDir()
					original, err := CaptureCurrentConfigProfile(dataDir, ag, "Team", "keep note")
					if err != nil {
						t.Fatal(err)
					}
					_, err = UpdateUpstreamConfigProfile(dataDir, original.ID, ag, UpstreamProfileInput{
						Name: original.Name, Note: original.Note, BaseURL: visual.BaseURL, CodexCatalogURL: visual.CodexCatalogURL,
						Model: visual.Model, APIKey: visual.APIKey, AuthMode: visual.AuthMode, WireAPI: visual.WireAPI,
					})
					if err != nil {
						t.Fatal(err)
					}
					profiles, err := ListConfigProfiles(dataDir)
					if err != nil || len(profiles) != 1 {
						t.Fatalf("read saved profile: count=%d err=%v", len(profiles), err)
					}
					updated := profiles[0]
					if updated.ID != original.ID || updated.Name != original.Name || updated.Note != original.Note || updated.SortOrder != original.SortOrder {
						t.Fatal("endpoint edit changed profile identity or metadata")
					}
					if updated.BaseURL != tc.after || updated.Fingerprint == original.Fingerprint {
						t.Fatalf("profile endpoint not persisted: got %q want %q", updated.BaseURL, tc.after)
					}
					for _, file := range updated.Files {
						switch file.Role {
						case "config":
							configAfter = file.Content
						case "auth":
							authAfter = file.Content
						}
					}
					live, err := os.ReadFile(ag.PrimaryConfigPath)
					if err != nil || string(live) != configBefore {
						t.Fatalf("editing saved profile changed live config: %v", err)
					}
				}
				if mode != "profile" {
					configRaw, err := os.ReadFile(ag.PrimaryConfigPath)
					if err != nil {
						t.Fatal(err)
					}
					authFile, _ := ag.FileByRole("auth")
					authRaw, err := os.ReadFile(authFile.AbsPath)
					if err != nil {
						t.Fatal(err)
					}
					configAfter, authAfter = string(configRaw), string(authRaw)
				}
				doc, err := formats.ParseTOML(configAfter)
				if err != nil {
					t.Fatal(err)
				}
				provider := mapField(mapField(doc, "model_providers"), "relay")
				if got := stringField(provider, "base_url"); got != tc.after {
					t.Fatalf("endpoint edit discarded: got %q want %q", got, tc.after)
				}
				if got := stringField(provider, "model_catalog_url"); got != tc.catalog {
					t.Fatalf("model catalog URL changed incorrectly: got %q want %q", got, tc.catalog)
				}
				if stringField(provider, "env_key") != "TEAM_KEY" || provider["requires_openai_auth"] != false || authAfter != authBefore {
					t.Fatal("same-upstream URL edit changed credential source or auth file")
				}
				if !strings.Contains(configAfter, "# keep settings") {
					t.Fatal("endpoint edit removed an unrelated comment")
				}
			})
		}
	}
}

func makeProfileUpdateFixtureAgent(t *testing.T, id string, contents map[string]string) DiscoveredAgent {
	t.Helper()
	home := t.TempDir()
	spec, _ := FindSpec(id)
	ag := DiscoveredAgent{
		Key:       "profupd:" + id,
		Spec:      spec,
		Env:       envscan.Environment{ID: "profupd", Kind: envscan.KindWindows, HomeDir: home},
		Installed: true,
	}
	paths := map[string]string{
		"settings": ".claude/settings.json",
		"config":   ".codex/config.toml",
		"auth":     ".codex/auth.json",
		"env":      ".gemini/.env",
	}
	if id == "gemini" {
		paths["settings"] = ".gemini/settings.json"
	} else if id == "grokbuild" {
		paths["config"] = ".grok/config.toml"
	}
	for role, content := range contents {
		rel := paths[role]
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		f := formats.Detect(p)
		primary := (id == "claude" && role == "settings") ||
			(id == "codex" && role == "config") ||
			(id == "gemini" && role == "env") ||
			(id == "grokbuild" && role == "config")
		ag.Files = append(ag.Files, DiscoveredFile{
			Spec:    ConfigFileSpec{Role: role, RelPath: rel, Format: f, Editable: true, Primary: primary},
			AbsPath: p,
			Format:  f,
			Exists:  true,
		})
		if primary {
			ag.PrimaryConfigPath = p
		}
	}
	ag.Visual = ReadVisualConfig(ag)
	RefreshAgentConfigFingerprint(&ag)
	return ag
}

func TestIsDifferentUpstreamEndpoint(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{"both_official", "", "", false},
		{"official_to_relay", "", "https://relay.example/v1", true},
		{"relay_to_official", "https://relay.example/v1", "", true},
		{"same_host_path_tweak", "https://relay.example", "https://relay.example/v1", false},
		{"same_host_group_route", "https://relay.example/v1", "https://relay.example/codex/v1", false},
		{"different_host", "https://relay-a.example/v1", "https://relay-b.example/v1", true},
		{"different_port", "http://127.0.0.1:18765/proxy/claude", "http://127.0.0.1:11434/v1", true},
		{"gateway_vs_direct_same_port", "http://127.0.0.1:18765/proxy/claude", "http://127.0.0.1:18765/v1", true},
	}
	for _, tc := range cases {
		if got := IsDifferentUpstreamEndpoint(tc.before, tc.after); got != tc.want {
			t.Errorf("%s: IsDifferentUpstreamEndpoint(%q, %q) = %v, want %v", tc.name, tc.before, tc.after, got, tc.want)
		}
	}
}

func TestReadConfigProfileVisualPureMemory(t *testing.T) {
	t.Parallel()
	ag := makeProfileUpdateFixtureAgent(t, "claude", map[string]string{
		"settings": "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://live.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-live\"\n  }\n}\n",
	})
	prof := ConfigProfile{
		ID:      "p1",
		AgentID: "claude",
		EnvID:   ag.Env.ID,
		Name:    "Saved Relay",
		Kind:    "custom",
		Files: []ConfigProfileFile{
			{
				Role:    "settings",
				RelPath: ".claude/settings.json",
				Format:  formats.FormatJSON,
				Exists:  true,
				Content: "{\n  \"model\": \"claude-opus-4-6\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://saved.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-saved-123\"\n  }\n}\n",
			},
		},
	}
	v := ReadConfigProfileVisual(ag, prof)
	if v.BaseURL != "https://saved.example" || v.APIKey != "sk-saved-123" || v.Model != "claude-opus-4-6" {
		t.Fatalf("ReadConfigProfileVisual returned unexpected values: %+v", v)
	}
}

func TestUpdateUpstreamConfigProfileInPlaceAndAuthSafety(t *testing.T) {
	t.Run("metadata_only_preserves_exact_fingerprint_and_identity", func(t *testing.T) {
		dataDir := t.TempDir()
		ag := makeProfileUpdateFixtureAgent(t, "claude", map[string]string{
			"settings": "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://relay.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-keep\"\n  }\n}\n",
		})
		orig, err := CaptureCurrentConfigProfile(dataDir, ag, "Relay A", "old note")
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateUpstreamConfigProfile(dataDir, orig.ID, ag, UpstreamProfileInput{
			Name:    "Relay A Renamed",
			Note:    "new note",
			BaseURL: "https://relay.example",
			APIKey:  "sk-keep",
			Model:   "claude-sonnet-4-5",
		})
		if err != nil {
			t.Fatal(err)
		}
		if updated.ID != orig.ID || updated.SortOrder != orig.SortOrder || updated.Fingerprint != orig.Fingerprint {
			t.Fatalf("metadata-only edit changed identity or fingerprint: orig=%+v updated=%+v", orig, updated)
		}
		if updated.Name != "Relay A Renamed" || updated.Note != "new note" {
			t.Fatalf("metadata not updated: %+v", updated)
		}
		list, err := ListConfigProfiles(dataDir)
		if err != nil || len(list) != 1 {
			t.Fatalf("expected exactly 1 profile after in-place update, got %d (err=%v)", len(list), err)
		}
	})

	t.Run("model_only_edit_preserves_codex_env_key_without_mutating_live", func(t *testing.T) {
		dataDir := t.TempDir()
		origConfig := "# keep comment\nmodel = \"old-model\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"https://relay.example/v1\"\nenv_key = \"TEAM_KEY\"\nrequires_openai_auth = false\n"
		ag := makeProfileUpdateFixtureAgent(t, "codex", map[string]string{
			"config": origConfig,
			"auth":   `{"auth_mode":"chatgpt","tokens":{"access_token":"personal-token"}}`,
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, ag, "Team Codex", "")
		if err != nil {
			t.Fatal(err)
		}
		// Change live disk to something else so we verify update synthesizes from the saved profile's own files, not live disk.
		if err := os.WriteFile(ag.PrimaryConfigPath, []byte("model = \"live-other\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, ag, UpstreamProfileInput{
			Name:    "Team Codex",
			BaseURL: "https://relay.example/v1",
			Model:   "gpt-5.4",
		})
		if err != nil {
			t.Fatal(err)
		}
		if updated.ID != prof.ID || updated.Model != "gpt-5.4" {
			t.Fatalf("unexpected updated profile: %+v", updated)
		}
		var cfgContent string
		for _, f := range updated.Files {
			if f.Role == "config" {
				cfgContent = f.Content
			}
		}
		if !strings.Contains(cfgContent, "TEAM_KEY") || !strings.Contains(cfgContent, `model = "gpt-5.4"`) || !strings.Contains(cfgContent, "# keep comment") {
			t.Fatalf("model-only update lost env_key or comments: %s", cfgContent)
		}
		liveRaw, _ := os.ReadFile(ag.PrimaryConfigPath)
		if string(liveRaw) != "model = \"live-other\"\n" {
			t.Fatalf("UpdateUpstreamConfigProfile unexpectedly mutated live disk: %s", liveRaw)
		}
	})

	t.Run("endpoint_change_without_new_credentials_does_not_reuse_old_key", func(t *testing.T) {
		dataDir := t.TempDir()
		claudeAg := makeProfileUpdateFixtureAgent(t, "claude", map[string]string{
			"settings": "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://old.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-old-secret\"\n  }\n}\n",
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, claudeAg, "Old Relay", "")
		if err != nil {
			t.Fatal(err)
		}
		// Simulate user editing BaseURL in modal without editing APIKey (modal still passed prefilled old key, AuthEdited=false).
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, claudeAg, UpstreamProfileInput{
			Name:       "New Relay",
			BaseURL:    "https://new.example",
			APIKey:     "sk-old-secret",
			Model:      "claude-sonnet-4-5",
			AuthEdited: false,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range updated.Files {
			if strings.Contains(f.Content, "sk-old-secret") {
				t.Fatalf("changing upstream reused old secret in Claude profile: %s", f.Content)
			}
		}

		grokAg := makeProfileUpdateFixtureAgent(t, "grokbuild", map[string]string{
			"config": "[models]\ndefault = \"grok-4\"\n[model.\"grok-4\"]\nname = \"grok-4\"\nmodel = \"grok-4\"\nbase_url = \"https://old-grok.example/v1\"\napi_key = \"sk-grok-old\"\napi_backend = \"responses\"\n",
		})
		grokProf, err := CaptureCurrentConfigProfile(dataDir, grokAg, "Old Grok", "")
		if err != nil {
			t.Fatal(err)
		}
		grokUpdated, err := UpdateUpstreamConfigProfile(dataDir, grokProf.ID, grokAg, UpstreamProfileInput{
			Name:       "New Grok",
			BaseURL:    "https://new-grok.example/v1",
			APIKey:     "sk-grok-old",
			Model:      "grok-4",
			AuthEdited: false,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range grokUpdated.Files {
			if strings.Contains(f.Content, "sk-grok-old") {
				t.Fatalf("changing upstream reused old secret in Grok profile: %s", f.Content)
			}
		}
	})

	t.Run("endpoint_change_with_explicit_new_key_updates_in_place", func(t *testing.T) {
		dataDir := t.TempDir()
		claudeAg := makeProfileUpdateFixtureAgent(t, "claude", map[string]string{
			"settings": "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"alwaysThinkingEnabled\": true,\n  \"env\": {\n    \"ANTHROPIC_BASE_URL\": \"https://old.example\",\n    \"ANTHROPIC_AUTH_TOKEN\": \"sk-old-secret\"\n  }\n}\n",
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, claudeAg, "Relay", "")
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, claudeAg, UpstreamProfileInput{
			Name:       "Relay V2",
			BaseURL:    "https://new.example",
			APIKey:     "sk-new-secret",
			Model:      "claude-opus-4-6",
			AuthEdited: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if updated.ID != prof.ID || updated.BaseURL != "https://new.example" || updated.Model != "claude-opus-4-6" {
			t.Fatalf("unexpected updated profile: %+v", updated)
		}
		v := ReadConfigProfileVisual(claudeAg, updated)
		if v.APIKey != "sk-new-secret" || v.BaseURL != "https://new.example" {
			t.Fatalf("unexpected visual after explicit key update: %+v", v)
		}
		for _, f := range updated.Files {
			if f.Role == "settings" && !strings.Contains(f.Content, `"alwaysThinkingEnabled": true`) {
				t.Fatalf("unrelated setting was lost during in-place profile update: %s", f.Content)
			}
		}
	})

	t.Run("gemini_upstream_change_clears_google_api_key_in_extra_env", func(t *testing.T) {
		dataDir := t.TempDir()
		gemAg := makeProfileUpdateFixtureAgent(t, "gemini", map[string]string{
			"env":      "GOOGLE_API_KEY=old-google-secret\nGOOGLE_GEMINI_BASE_URL=https://old-gem.example/v1\nGEMINI_MODEL=gemini-2.5-pro\nCUSTOM_KEEP=1\n",
			"settings": `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, gemAg, "Old Gemini", "")
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, gemAg, UpstreamProfileInput{
			Name:       "New Gemini",
			BaseURL:    "https://new-gem.example/v1",
			APIKey:     "old-google-secret",
			Model:      "gemini-2.5-pro",
			AuthEdited: false,
		})
		if err != nil {
			t.Fatal(err)
		}
		v := ReadConfigProfileVisual(gemAg, updated)
		if v.APIKey != "" {
			t.Fatalf("expected empty Gemini APIKey after upstream switch without new key, got %q", v.APIKey)
		}
		for _, f := range updated.Files {
			if strings.Contains(f.Content, "old-google-secret") || strings.Contains(f.Content, "GOOGLE_API_KEY") {
				t.Fatalf("stale GOOGLE_API_KEY leaked into updated Gemini profile: %s", f.Content)
			}
		}
	})

	t.Run("claude_bedrock_model_edit_preserves_cloud_auth_track", func(t *testing.T) {
		dataDir := t.TempDir()
		bedrockAg := makeProfileUpdateFixtureAgent(t, "claude", map[string]string{
			"settings": "{\n  \"model\": \"us.anthropic.claude-sonnet-4-5-v1:0\",\n  \"env\": {\n    \"CLAUDE_CODE_USE_BEDROCK\": \"1\",\n    \"AWS_REGION\": \"us-west-2\",\n    \"AWS_BEARER_TOKEN_BEDROCK\": \"bedrock-secret-999\"\n  }\n}\n",
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, bedrockAg, "Claude Bedrock", "")
		if err != nil {
			t.Fatal(err)
		}
		// 即使调用方因无 BaseURL 传入 OfficialDefault=true 但未显式修改认证（仅改模型），也不得关闭 Bedrock 轨道
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, bedrockAg, UpstreamProfileInput{
			Name:            "Claude Bedrock",
			OfficialDefault: true,
			Model:           "us.anthropic.claude-opus-4-6-v1:0",
			AuthEdited:      false,
		})
		if err != nil {
			t.Fatal(err)
		}
		v := ReadConfigProfileVisual(bedrockAg, updated)
		if v.ExtraEnv["CLAUDE_CODE_USE_BEDROCK"] != "1" || v.ExtraEnv["AWS_BEARER_TOKEN_BEDROCK"] != "bedrock-secret-999" {
			t.Fatalf("model-only update on Claude Bedrock broke cloud auth track: %+v", v.ExtraEnv)
		}
		if v.Model != "us.anthropic.claude-opus-4-6-v1:0" {
			t.Fatalf("expected updated Bedrock model, got %q", v.Model)
		}
	})

	t.Run("same_host_path_adjustment_preserves_existing_api_key", func(t *testing.T) {
		dataDir := t.TempDir()
		codexAg := makeProfileUpdateFixtureAgent(t, "codex", map[string]string{
			"config": "model = \"gpt-5\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"Relay\"\nbase_url = \"https://relay.example.com/v1\"\nwire_api = \"responses\"\n",
			"auth":   `{"OPENAI_API_KEY":"sk-same-host-keep"}`,
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, codexAg, "Same Host Relay", "")
		if err != nil {
			t.Fatal(err)
		}
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, codexAg, UpstreamProfileInput{
			Name:       "Same Host Relay",
			BaseURL:    "https://relay.example.com/codex/v1",
			APIKey:     "sk-same-host-keep",
			Model:      "gpt-5",
			AuthEdited: false,
		})
		if err != nil {
			t.Fatal(err)
		}
		v := ReadConfigProfileVisual(codexAg, updated)
		if v.BaseURL != "https://relay.example.com/codex/v1" {
			t.Fatalf("expected path updated to /codex/v1, got %q", v.BaseURL)
		}
		if v.APIKey != "sk-same-host-keep" {
			t.Fatalf("same-host path edit unexpectedly cleared APIKey, got %q", v.APIKey)
		}
	})

	t.Run("codex_profile_context_window_update_and_rename_preservation", func(t *testing.T) {
		dataDir := t.TempDir()
		codexAg := makeProfileUpdateFixtureAgent(t, "codex", map[string]string{
			"config": "model = \"gpt-5.6-sol\"\nmodel_provider = \"relay\"\n[model_providers.relay]\nname = \"OpenAI\"\nbase_url = \"https://nexus.itssx.com/api/claude_max_lite\"\nmodel_catalog_url = \"https://nexus.itssx.com/api/claude_max_lite/models\"\nwire_api = \"responses\"\nrequires_openai_auth = true\n",
			"auth":   `{"OPENAI_API_KEY":"sk-keep","auth_mode":"apikey"}`,
		})
		prof, err := CaptureCurrentConfigProfile(dataDir, codexAg, "Claude Max Lite", "")
		if err != nil {
			t.Fatal(err)
		}
		// 仅更新 ModelContextWindow 不得误走 RenameConfigProfile 早退
		updated, err := UpdateUpstreamConfigProfile(dataDir, prof.ID, codexAg, UpstreamProfileInput{
			Name:                "Claude Max Lite",
			BaseURL:             "https://nexus.itssx.com/api/claude_max_lite",
			APIKey:              "sk-keep",
			Model:               "gpt-5.6-sol",
			ModelContextWindow:  "872000",
			ContextWindowEdited: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		v := ReadConfigProfileVisual(codexAg, updated)
		if v.ModelContextWindow != "872000" {
			t.Fatalf("expected ModelContextWindow=872000 saved in profile, got %q", v.ModelContextWindow)
		}
		// 仅改名（ContextWindowEdited=false, ModelContextWindow=""）必须保留已有 872000
		renamed, err := UpdateUpstreamConfigProfile(dataDir, updated.ID, codexAg, UpstreamProfileInput{
			Name:    "Claude Max Lite 828K",
			BaseURL: "https://nexus.itssx.com/api/claude_max_lite",
			APIKey:  "sk-keep",
			Model:   "gpt-5.6-sol",
		})
		if err != nil {
			t.Fatal(err)
		}
		v2 := ReadConfigProfileVisual(codexAg, renamed)
		if v2.ModelContextWindow != "872000" {
			t.Fatalf("rename-only update unexpectedly dropped ModelContextWindow: got %q", v2.ModelContextWindow)
		}
		// 切换到磁盘生效并验证写盘保留 872000
		if _, err := SwitchToConfigProfile(dataDir, t.TempDir(), 5, renamed, codexAg); err != nil {
			t.Fatal(err)
		}
		if live := ReadVisualConfig(codexAg); live.ModelContextWindow != "872000" {
			t.Fatalf("SwitchToConfigProfile dropped ModelContextWindow: got %q", live.ModelContextWindow)
		}
	})
}
