package formats

import (
	"testing"
)

// TestAuditTOMLPatchRespectsArrayOfTablesBoundary 回归测试 #29：
// 修改顶层键时必须把 [[skills.config]] 识别为表头边界，不得将顶层 model 误写入数组表内部。
func TestAuditTOMLPatchRespectsArrayOfTablesBoundary(t *testing.T) {
	src := `# 顶层注释
model_provider = "openai"

[[skills.config]]
name = "deploy"
enabled = true
`
	updated, err := PatchTOMLKey(src, "", "model", "gpt-5.4")
	if err != nil {
		t.Fatalf("PatchTOMLKey failed: %v", err)
	}

	parsed, err := ParseTOML(updated)
	if err != nil {
		t.Fatalf("ParseTOML failed:\n%s\nerr=%v", updated, err)
	}
	if parsed["model"] != "gpt-5.4" {
		t.Fatalf("expected top-level model=gpt-5.4, got parsed=%+v\nTOML:\n%s", parsed, updated)
	}

	// 验证 [[skills.config]] 内没有被污染 model 字段
	skillsMap, ok := parsed["skills"].(map[string]any)
	if !ok {
		t.Fatalf("expected skills table preserved, got %+v", parsed)
	}
	cfgs, ok := skillsMap["config"].([]map[string]any)
	if !ok {
		if rawSlice, ok2 := skillsMap["config"].([]any); ok2 && len(rawSlice) > 0 {
			if first, ok3 := rawSlice[0].(map[string]any); ok3 {
				if _, leaked := first["model"]; leaked {
					t.Fatalf("top-level model leaked into [[skills.config]]:\n%s", updated)
				}
			}
		}
	} else if len(cfgs) > 0 {
		if _, leaked := cfgs[0]["model"]; leaked {
			t.Fatalf("top-level model leaked into [[skills.config]]:\n%s", updated)
		}
	}
}
