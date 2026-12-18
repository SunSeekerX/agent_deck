package formats

import (
	"strings"
	"testing"
)

func TestTOMLWindowPatchPreservesMultilineInstructions(t *testing.T) {
	for _, quote := range []string{"\"\"\"", "'''"} {
		prompt := "developer_instructions = " + quote + "\r\nmodel_context_window = 123\r\n[features]\r\napi_key_model_discovery = false\r\n" + quote + "\r\n"
		raw := prompt + "model_context_window = 200000\r\n[features]\r\napi_key_model_discovery = false\r\n"
		out, err := PatchTOMLKey(raw, "", "model_context_window", 872000)
		if err != nil {
			t.Fatal(err)
		}
		out, err = PatchTOMLKey(out, "features", "api_key_model_discovery", true)
		if err != nil || out != prompt+"model_context_window = 872000\r\n[features]\r\napi_key_model_discovery = true\r\n" {
			t.Fatalf("patch changed instruction text: %q / %v", out, err)
		}
		out, err = DeleteTOMLKey(out, "", "model_context_window")
		if err != nil || out != prompt+"[features]\r\napi_key_model_discovery = true\r\n" {
			t.Fatalf("delete changed instruction text: %q / %v", out, err)
		}
	}
}

func TestTOMLDiscoveryPreservesInlineAndDottedFeatures(t *testing.T) {
	for _, raw := range []string{
		"features = { api_key_model_discovery = false, other = false } # retain\n",
		"features.api_key_model_discovery = false # retain\nfeatures.other = false\n",
		"features.other = false # retain\n",
	} {
		for _, key := range []string{"api_key_model_discovery", "untrusted_as_tool_output"} {
			out, err := PatchTOMLKey(raw, "features", key, key == "api_key_model_discovery")
			if err != nil {
				t.Fatalf("patch %q: %v", raw, err)
			}
			raw = out
		}
		doc, err := ParseTOML(raw)
		if err != nil {
			t.Fatal(err)
		}
		features := doc["features"].(map[string]any)
		if features["api_key_model_discovery"] != true || features["other"] != false || features["untrusted_as_tool_output"] != false || !strings.Contains(raw, "# retain") {
			t.Fatalf("feature patch lost settings: %s", raw)
		}
	}
}

func TestJSONCStripAndPatchPreservesComments(t *testing.T) {
	src := `{
  // 用户保留注释
  "model": "old-model",
  /* 块注释 */
  "theme": "dark",
}
`
	if err := Validate(FormatJSONC, src); err != nil {
		t.Fatalf("expected valid jsonc: %v", err)
	}
	patched, err := PatchJSONPath(src, []string{"model"}, "claude-sonnet-4-5")
	if err != nil {
		t.Fatalf("PatchJSONPath failed: %v", err)
	}
	if !strings.Contains(patched, "// 用户保留注释") {
		t.Fatalf("expected comment to be preserved, got:\n%s", patched)
	}
	if !strings.Contains(patched, `"claude-sonnet-4-5"`) {
		t.Fatalf("expected updated model value, got:\n%s", patched)
	}
}

func TestTOMLPatchPreservesCommentsAndSections(t *testing.T) {
	src := `# Codex 顶层注释
model = "gpt-5" # 行尾注释
model_provider = "openai"

[model_providers.custom]
name = "Custom"
base_url = "https://old.example/v1"
wire_api = "responses"

[mcp_servers.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem"]
`
	updated, err := PatchTOMLKey(src, "", "model", "gpt-5.4")
	if err != nil {
		t.Fatalf("PatchTOMLKey root failed: %v", err)
	}
	updated, err = PatchTOMLKey(updated, "model_providers.custom", "base_url", "https://api.openai.com/v1")
	if err != nil {
		t.Fatalf("PatchTOMLKey table failed: %v", err)
	}
	if !strings.Contains(updated, "# Codex 顶层注释") || !strings.Contains(updated, "# 行尾注释") {
		t.Fatalf("expected comments preserved:\n%s", updated)
	}
	if !strings.Contains(updated, "[mcp_servers.filesystem]") {
		t.Fatalf("expected unrelated section preserved:\n%s", updated)
	}
	parsed, err := ParseTOML(updated)
	if err != nil {
		t.Fatalf("ParseTOML failed: %v", err)
	}
	if parsed["model"] != "gpt-5.4" {
		t.Fatalf("expected model=gpt-5.4, got %v", parsed["model"])
	}
}

func TestEnvPatchPreservesCommentsAndExport(t *testing.T) {
	src := "# Gemini CLI env\nexport GEMINI_API_KEY=old-key\nKEEP_ME=hello\n"
	updated := PatchEnv(src, map[string]string{
		"GEMINI_API_KEY":         "new-key",
		"GOOGLE_GEMINI_BASE_URL": "https://relay.example/v1beta",
	}, nil)
	if !strings.Contains(updated, "# Gemini CLI env") {
		t.Fatalf("comment lost:\n%s", updated)
	}
	if !strings.Contains(updated, "export GEMINI_API_KEY=new-key") {
		t.Fatalf("export style lost:\n%s", updated)
	}
	parsed := ParseEnv(updated)
	if parsed["GEMINI_API_KEY"] != "new-key" || parsed["KEEP_ME"] != "hello" || parsed["GOOGLE_GEMINI_BASE_URL"] != "https://relay.example/v1beta" {
		t.Fatalf("unexpected parsed env: %+v", parsed)
	}
}

func TestUpsertTOMLTableSinglePassAndValidateJSONFastPath(t *testing.T) {
	src := "# Header comment\r\nmodel = \"gpt-4\" # keep inline\r\n\r\n[model_providers.custom]\r\nname = \"Old\" # name comment\r\n\r\n[mcp_servers.fs]\r\ncommand = \"npx\"\r\n"
	kv := map[string]any{
		"name":     "Custom",
		"base_url": "https://api.example.com/v1",
		"wire_api": "responses",
	}
	got, err := UpsertTOMLTable(src, "model_providers.custom", kv)
	if err != nil {
		t.Fatalf("UpsertTOMLTable existing section failed: %v", err)
	}
	// Verify byte-for-byte parity with sequential PatchTOMLKey in sorted key order.
	want := src
	for _, k := range []string{"base_url", "name", "wire_api"} {
		want, err = PatchTOMLKey(want, "model_providers.custom", k, kv[k])
		if err != nil {
			t.Fatalf("PatchTOMLKey(%s) failed: %v", k, err)
		}
	}
	if got != want {
		t.Fatalf("UpsertTOMLTable diverged from sequential PatchTOMLKey:\ngot:\n%q\nwant:\n%q", got, want)
	}
	if !strings.Contains(got, "# name comment") || !strings.Contains(got, "\r\n") {
		t.Fatalf("expected inline comment and CRLF preserved:\n%q", got)
	}

	// New section creation + empty kv no-op
	unchanged, err := UpsertTOMLTable(got, "new_sec", nil)
	if err != nil || unchanged != got {
		t.Fatalf("empty kv should be no-op: err=%v", err)
	}
	withNew, err := UpsertTOMLTable(got, "model_providers.added", map[string]any{"url": "https://added.example", "enabled": true})
	if err != nil {
		t.Fatalf("UpsertTOMLTable new section failed: %v", err)
	}
	if !strings.Contains(withNew, "[model_providers.added]\r\nenabled = true\r\nurl = \"https://added.example\"\r\n") {
		t.Fatalf("unexpected new section output:\n%q", withNew)
	}

	// Validate JSON/JSONC valid and invalid error reporting
	if err := Validate(FormatJSON, `{"ok":true,"n":42}`); err != nil {
		t.Fatalf("Validate valid JSON failed: %v", err)
	}
	if err := Validate(FormatJSON, `{"bad":}`); err == nil {
		t.Fatalf("expected Validate to reject invalid JSON")
	}
	if err := Validate(FormatJSONC, `{ // cmt`+"\n"+`"bad":}`); err == nil {
		t.Fatalf("expected Validate to reject invalid JSONC")
	}
}

func TestPatchTOMLKeyQuotedVsNestedDottedPaths(t *testing.T) {
	src := "[model_providers.\"a.b\"]\nbase_url = \"https://quoted.example\"\n\n[model_providers.a.b]\nbase_url = \"https://nested.example\"\n"

	// FormatTOMLTablePath must distinguish ["model_providers","a.b"] from ["model_providers","a","b"].
	quotedTable := FormatTOMLTablePath([]string{"model_providers", "a.b"})
	nestedTable := FormatTOMLTablePath([]string{"model_providers", "a", "b"})
	if quotedTable != `model_providers."a.b"` || nestedTable != "model_providers.a.b" {
		t.Fatalf("unexpected formatted tables: quoted=%q nested=%q", quotedTable, nestedTable)
	}

	// Patching model_providers.a.b must NOT overwrite model_providers."a.b".
	updated, err := PatchTOMLKey(src, nestedTable, "base_url", "https://nested-new.example")
	if err != nil {
		t.Fatalf("PatchTOMLKey(nested) failed: %v", err)
	}
	parsed, err := ParseTOML(updated)
	if err != nil {
		t.Fatalf("ParseTOML failed: %v", err)
	}
	mp := parsed["model_providers"].(map[string]any)
	if got := mp["a.b"].(map[string]any)["base_url"]; got != "https://quoted.example" {
		t.Fatalf("quoted provider was overwritten: got %v", got)
	}
	if got := mp["a"].(map[string]any)["b"].(map[string]any)["base_url"]; got != "https://nested-new.example" {
		t.Fatalf("nested provider was not updated: got %v", got)
	}

	// Patching model_providers."a.b" must NOT overwrite model_providers.a.b.
	updated2, err := PatchTOMLKey(updated, quotedTable, "base_url", "https://quoted-new.example")
	if err != nil {
		t.Fatalf("PatchTOMLKey(quoted) failed: %v", err)
	}
	parsed2, err := ParseTOML(updated2)
	if err != nil {
		t.Fatalf("ParseTOML(2) failed: %v", err)
	}
	mp2 := parsed2["model_providers"].(map[string]any)
	if got := mp2["a.b"].(map[string]any)["base_url"]; got != "https://quoted-new.example" {
		t.Fatalf("quoted provider was not updated: got %v", got)
	}
	if got := mp2["a"].(map[string]any)["b"].(map[string]any)["base_url"]; got != "https://nested-new.example" {
		t.Fatalf("nested provider was overwritten: got %v", got)
	}
}
