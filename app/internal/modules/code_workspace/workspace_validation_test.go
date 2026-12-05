package codews

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceNativeSchemaErrorsPreserveAllEntries(t *testing.T) {
	for _, raw := range []string{
		`null`, `{}`, `{"folders":null}`,
		`{"folders":[null]}`, `{"folders":[""]}`, `{"folders":[{}]}`,
		`{"folders":[{"path":"valid"},{"path":"repo","pinned":"true"}]}`,
		`{"folders":[{"path":42}]}`, `{"version":2,"folders":[]}`,
	} {
		t.Run(raw, func(t *testing.T) {
			_, _, err := ParseWorkspaceDocumentContent("test.deck_ws.json", t.TempDir(), raw)
			if err == nil {
				t.Fatal("invalid native document accepted")
			}
		})
	}
	_, folders, err := ParseWorkspaceDocumentContent("test.deck_ws.json", t.TempDir(), `{"folders":["repo",{"path":"other","pinned":true}]}`)
	if err != nil || len(folders) != 2 {
		t.Fatalf("valid shorthand/optional version rejected: folders=%v error=%v", folders, err)
	}
}

func TestWorkspacePnpmRootSurvivesMemberExclusions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"root"}`), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := ParseAnyWorkspaceContent("pnpm-workspace.yaml", root, "packages:\n  - '!**'\n")
	if err != nil || len(result.Items) != 1 || !SamePath(result.Items[0].Path, root) {
		t.Fatalf("root package excluded: %+v error=%v", result, err)
	}
}

func TestWorkspaceGlobNormalisesIncludeAndExcludeSegments(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "packages", "nested", "app")
	if err := os.MkdirAll(app, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "package.json"), []byte(`{"name":"app"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"packages/**", "packages//**", "packages/../packages/**", "./packages/./**"} {
		result, err := ParseAnyWorkspaceContent("pnpm-workspace.yaml", root, "packages:\n  - '"+pattern+"'\n")
		if err != nil || len(result.Items) != 1 || !SamePath(result.Items[0].Path, app) {
			t.Errorf("include %q: %+v error=%v", pattern, result, err)
		}
	}
	result, err := ParseAnyWorkspaceContent("pnpm-workspace.yaml", root, "packages:\n  - 'packages/**'\n  - '!packages//nested/../nested/**'\n")
	if err != nil || len(result.Items) != 0 {
		t.Fatalf("normalised exclusion failed: %+v error=%v", result, err)
	}
}
