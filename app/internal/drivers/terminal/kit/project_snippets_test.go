package termkit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverProjectSnippetsHierarchyPriorityAndJSONC(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "packages", "web")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}

	// 根级 .wt.json（含 JSONC 注释与尾逗号）
	rootWT := "\uFEFF" + `{
		// 根目录公共片段
		"snippets": [
			{
				"name": "Build",
				"input": "npm run build:root\r",
				"description": "Root build",
			},
			{
				"name": "Lint",
				"input": "npm run lint\r",
				"description": "Root lint",
			},
		],
	}`
	if err := os.WriteFile(filepath.Join(root, ".wt.json"), []byte(rootWT), 0o644); err != nil {
		t.Fatalf("write root .wt.json: %v", err)
	}

	// 子目录 .wt.json 覆盖根级 Build（大小写不敏感）
	childWT := `{
		/* 子目录覆盖 */
		"snippets": [
			{ "name": "build", "input": "npm run build:web\r", "description": "Web wt build" },
			{ "name": "Dev", "input": "npm run dev:wt\r", "description": "Web wt dev" },
		]
	}`
	if err := os.WriteFile(filepath.Join(child, ".wt.json"), []byte(childWT), 0o644); err != nil {
		t.Fatalf("write child .wt.json: %v", err)
	}

	// 同目录 .deck_snippets.json 优先于 .wt.json
	childDeck := `{
		"snippets": [
			{ "name": "Dev", "input": "npm run dev:deck\r", "description": "Deck dev override" }
		]
	}`
	if err := os.WriteFile(filepath.Join(child, ".deck_snippets.json"), []byte(childDeck), 0o644); err != nil {
		t.Fatalf("write child .deck_snippets.json: %v", err)
	}

	gotAll := DiscoverProjectSnippets(child)
	var got []ProjectSnippet
	for _, s := range gotAll {
		if rel, err := filepath.Rel(root, s.SourcePath); err == nil && rel != ".." && !filepath.IsAbs(rel) && (len(rel) < 3 || rel[:3] != ".."+string(filepath.Separator)) {
			got = append(got, s)
		}
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 deduplicated snippets under temp root, got %d: %+v", len(got), got)
	}

	byName := make(map[string]ProjectSnippet, len(got))
	for _, s := range got {
		byName[s.Name] = s
	}

	// Dev 来自子目录 .deck_snippets.json
	if s, ok := byName["Dev"]; !ok || s.Input != "npm run dev:deck\r" || filepath.Base(s.SourcePath) != ".deck_snippets.json" {
		t.Fatalf("unexpected Dev snippet: %+v (ok=%v)", s, ok)
	}
	// build 来自子目录 .wt.json（覆盖根级 Build）
	if s, ok := byName["build"]; !ok || s.Input != "npm run build:web\r" || s.SourcePath != filepath.Join(child, ".wt.json") {
		t.Fatalf("unexpected build snippet: %+v (ok=%v)", s, ok)
	}
	// Lint 继承自根级 .wt.json
	if s, ok := byName["Lint"]; !ok || s.Input != "npm run lint\r" || s.SourcePath != filepath.Join(root, ".wt.json") {
		t.Fatalf("unexpected Lint snippet: %+v (ok=%v)", s, ok)
	}

	// 再次调用命中缓存且返回一致结果
	gotCachedAll := DiscoverProjectSnippets(child)
	if len(gotCachedAll) != len(gotAll) {
		t.Fatalf("expected %d snippets on cached read, got %d", len(gotAll), len(gotCachedAll))
	}
}

func TestSaveProjectSnippetPreservesOtherFieldsAndUpdatesByName(t *testing.T) {
	dir := t.TempDir()
	wtPath := filepath.Join(dir, ".wt.json")

	initial := `{
		// 已有配置与其他自定义字段
		"$schema": "https://aka.ms/terminal-profiles-schema",
		"customFlag": true,
		"snippets": [
			{ "name": "Test", "input": "go test ./...", "description": "Old desc", "extra": 123 },
			{ "name": "Clean", "input": "rm -rf dist" },
		],
	}`
	if err := os.WriteFile(wtPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial .wt.json: %v", err)
	}

	// 按大小写不敏感 Name 更新已有项
	savedPath, err := SaveProjectSnippet(dir, ProjectSnippet{
		Name:        "test",
		Input:       "go test -race ./...",
		Description: "Race tests",
	})
	if err != nil {
		t.Fatalf("SaveProjectSnippet update failed: %v", err)
	}
	if savedPath != wtPath {
		t.Fatalf("savedPath = %q, want %q", savedPath, wtPath)
	}

	// 追加新项
	if _, err := SaveProjectSnippet(dir, ProjectSnippet{
		Name:        "Build",
		Input:       "npm run pkg",
		Description: "Package release",
	}); err != nil {
		t.Fatalf("SaveProjectSnippet append failed: %v", err)
	}

	// 验证原顶层字段与其他片段完整保留
	raw, err := os.ReadFile(wtPath)
	if err != nil {
		t.Fatalf("read saved .wt.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal saved .wt.json: %v", err)
	}
	if doc["$schema"] != "https://aka.ms/terminal-profiles-schema" || doc["customFlag"] != true {
		t.Fatalf("expected top-level fields preserved, got %+v", doc)
	}

	// 通过 DiscoverProjectSnippets 验证缓存已失效并读取到最新 3 条片段
	var discovered []ProjectSnippet
	for _, s := range DiscoverProjectSnippets(dir) {
		if s.SourcePath == wtPath {
			discovered = append(discovered, s)
		}
	}
	if len(discovered) != 3 {
		t.Fatalf("expected 3 snippets after save, got %d: %+v", len(discovered), discovered)
	}
	if discovered[0].Name != "test" || discovered[0].Input != "go test -race ./..." || discovered[0].Description != "Race tests" {
		t.Fatalf("expected updated first snippet, got %+v", discovered[0])
	}
	if discovered[1].Name != "Clean" || discovered[2].Name != "Build" {
		t.Fatalf("unexpected remaining snippets: %+v", discovered)
	}

	// 损坏的 .wt.json 不得被静默覆盖
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, ".wt.json"), []byte("{ invalid json"), 0o644); err != nil {
		t.Fatalf("write broken json: %v", err)
	}
	if _, err := SaveProjectSnippet(badDir, ProjectSnippet{Name: "A", Input: "echo a"}); err == nil {
		t.Fatalf("expected error on corrupted existing .wt.json")
	}
}
