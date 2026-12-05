package formats

import (
	"testing"
)

// TestRecheck29EncodeTOMLAnySliceAndMap 回归测试 #16：
// PatchTOMLTable 必须支持 BurntSushi/toml 解码产生的 []any 数组与 map[string]any 行内表（如 disabled_tools = ["danger"]）。
func TestRecheck29EncodeTOMLAnySliceAndMap(t *testing.T) {
	patched, err := PatchTOMLKey("", "mcp_servers.demo", "command", "npx")
	if err != nil {
		t.Fatalf("PatchTOMLKey(command) failed: %v", err)
	}
	patched, err = PatchTOMLKey(patched, "mcp_servers.demo", "disabled_tools", []any{"danger", "drop_table"})
	if err != nil {
		t.Fatalf("PatchTOMLKey([]any) failed: %v", err)
	}
	patched, err = PatchTOMLKey(patched, "mcp_servers.demo", "meta", map[string]any{"retries": int64(3), "strict": true})
	if err != nil {
		t.Fatalf("PatchTOMLKey(map[string]any) failed: %v", err)
	}
	parsed, err := ParseTOML(patched)
	if err != nil {
		t.Fatalf("resulting TOML invalid: %v\n%s", err, patched)
	}
	ms, _ := parsed["mcp_servers"].(map[string]any)
	demo, _ := ms["demo"].(map[string]any)
	dt, ok := demo["disabled_tools"].([]any)
	if !ok || len(dt) != 2 || dt[0] != "danger" || dt[1] != "drop_table" {
		t.Fatalf("expected disabled_tools round-tripped, got %#v\nTOML:\n%s", demo["disabled_tools"], patched)
	}
}
