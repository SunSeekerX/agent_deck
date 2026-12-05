package codews

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVSCodeWorkspaceFileJSONCAndMerge(t *testing.T) {
	tmp := t.TempDir()
	wsFile := filepath.Join(tmp, "code.code-workspace")
	raw := `// VS Code multi-root workspace
{
	"folders": [
		{ "name": "agent_deck", "path": "ssx/agent_deck" },
		/* block comment */
		{ "path": "ssx/llysc" },
		{ "name": "dup_ignored", "path": "ssx/agent_deck" },
		{ "name": "claude_cfg", "path": "C:/Users/ssx/.claude" },
	],
	"settings": {},
}
`
	if err := os.WriteFile(wsFile, []byte(raw), 0o600); err != nil {
		t.Fatalf("write workspace file: %v", err)
	}

	folders, err := ParseVSCodeWorkspaceFile(wsFile)
	if err != nil {
		t.Fatalf("ParseVSCodeWorkspaceFile failed: %v", err)
	}
	if len(folders) != 3 {
		t.Fatalf("expected 3 deduplicated folders, got %d: %+v", len(folders), folders)
	}
	if folders[0].Name != "agent_deck" || !strings.HasSuffix(filepath.ToSlash(folders[0].Path), "/ssx/agent_deck") {
		t.Fatalf("unexpected first folder: %+v", folders[0])
	}
	if folders[1].Name != "llysc" {
		t.Fatalf("expected fallback basename llysc, got %q", folders[1].Name)
	}
	if folders[2].Name != "claude_cfg" || !strings.Contains(filepath.ToSlash(folders[2].Path), "C:/Users/ssx/.claude") {
		t.Fatalf("unexpected absolute folder: %+v", folders[2])
	}

	// 验证合并保留用户手动项目与已置顶标记
	manual := WorkspaceFolder{
		ID:     FolderIDForPath(filepath.Join(tmp, "manual_proj")),
		Name:   "manual_proj",
		Path:   filepath.Join(tmp, "manual_proj"),
		Source: "manual",
		Pinned: true,
	}
	pinnedWS := folders[0]
	pinnedWS.Pinned = true
	merged := MergeWorkspaceFolders([]WorkspaceFolder{manual, pinnedWS}, folders, wsFile)
	if len(merged) != 4 {
		t.Fatalf("expected 4 merged folders, got %d", len(merged))
	}
	foundPinned := false
	for _, f := range merged {
		if f.Name == "agent_deck" && f.Pinned {
			foundPinned = true
		}
	}
	if !foundPinned {
		t.Fatalf("expected pinned flag on agent_deck to be preserved across re-import")
	}
}

func TestListSearchReadSaveAndQuickCommands(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	srcFile := filepath.Join(root, "src", "main.go")
	if err := os.WriteFile(srcFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "pkg", "ignored.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts":{"dev":"vite","test":"vitest run"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binFile := filepath.Join(root, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 单层目录列表（目录在前、忽略 .git）
	entries, err := ListDirEntries(root, false)
	if err != nil {
		t.Fatalf("ListDirEntries: %v", err)
	}
	for _, e := range entries {
		if e.Name == ".git" {
			t.Fatalf(".git should be skipped when showHidden=false")
		}
	}
	if len(entries) < 2 || !entries[0].IsDir {
		t.Fatalf("expected directories sorted before files, got %+v", entries)
	}

	// 2. 有界文件搜索跳过 node_modules
	hits := SearchWorkspaceFiles([]WorkspaceFolder{{ID: "f1", Name: "demo", Path: root}}, "main", 20)
	if len(hits) != 1 || hits[0].FileName != "main.go" {
		t.Fatalf("expected main.go hit, got %+v", hits)
	}
	ignored := SearchWorkspaceFiles([]WorkspaceFolder{{ID: "f1", Name: "demo", Path: root}}, "ignored", 20)
	if len(ignored) != 0 {
		t.Fatalf("node_modules should be skipped, got %+v", ignored)
	}

	// 3. 安全读取（文本、二进制、超大文件保护）与原子写回
	res, err := ReadEditableTextFile(srcFile, 1024)
	if err != nil || res.IsBinary || res.TooLarge || res.Content != "package main\n" {
		t.Fatalf("unexpected text read result: %+v, err=%v", res, err)
	}
	binRes, err := ReadEditableTextFile(binFile, 1024)
	if err != nil || !binRes.IsBinary {
		t.Fatalf("expected binary file detection, got %+v, err=%v", binRes, err)
	}
	largeRes, err := ReadEditableTextFile(srcFile, 4)
	if err != nil || !largeRes.TooLarge {
		t.Fatalf("expected too-large guard, got %+v, err=%v", largeRes, err)
	}
	if _, err := SaveTextFileAtomic(srcFile, "package main\n// updated\n"); err != nil {
		t.Fatalf("SaveTextFileAtomic: %v", err)
	}
	after, _ := os.ReadFile(srcFile)
	if string(after) != "package main\n// updated\n" {
		t.Fatalf("unexpected saved content: %q", string(after))
	}

	// 4. 自动识别 pnpm + go.mod 快捷脚本
	cmds := DetectProjectQuickCommands(root)
	hasPnpmDev, hasGoTest := false, false
	for _, cmd := range cmds {
		if cmd.Command == "pnpm dev" {
			hasPnpmDev = true
		}
		if cmd.Command == "go test ./..." {
			hasGoTest = true
		}
	}
	if !hasPnpmDev || !hasGoTest {
		t.Fatalf("expected pnpm dev and go test commands, got %+v", cmds)
	}

	// 5. 状态持久化往返
	stPath := filepath.Join(root, "code_workspace.json")
	st := DefaultState()
	st.LayoutMode = LayoutSplitV
	st.SplitPercent = 60
	st.TerminalTarget = "wsl:Ubuntu-24.04"
	st.Folders = []WorkspaceFolder{{ID: "f1", Name: "demo", Path: root}}
	if err := SaveStateAtomic(stPath, st); err != nil {
		t.Fatalf("SaveStateAtomic: %v", err)
	}
	loaded, err := LoadState(stPath)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if loaded.LayoutMode != LayoutSplitV || loaded.SplitPercent != 60 || loaded.TerminalTarget != "wsl:Ubuntu-24.04" || len(loaded.Folders) != 1 {
		t.Fatalf("state roundtrip mismatch: %+v", loaded)
	}
}

func TestParseRealLocalVSCodeWorkspaceIfPresent(t *testing.T) {
	realWS := `D:\code\code.code-workspace`
	if _, err := os.Stat(realWS); err != nil {
		t.Skip("local D:\\code\\code.code-workspace not present on this machine")
	}
	folders, err := ParseVSCodeWorkspaceFile(realWS)
	if err != nil {
		t.Fatalf("ParseVSCodeWorkspaceFile(%s) failed: %v", realWS, err)
	}
	if len(folders) < 3 {
		t.Fatalf("expected multiple folders from real workspace, got %d", len(folders))
	}
	t.Logf("Parsed %d folders from %s (first=%q -> %s)", len(folders), realWS, folders[0].Name, folders[0].Path)
}
