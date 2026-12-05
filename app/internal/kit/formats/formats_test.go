package formats

import (
	"strings"
	"testing"
)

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
