package ui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	gitops "agent_deck/internal/drivers/git"
	termkit "agent_deck/internal/drivers/terminal/kit"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

func TestWorkspaceGitIgnoreTrackedIndexRefresh(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("init", "--quiet")
	for name, contents := range map[string]string{".gitignore": "*.log\n", "tracked.log": "content\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st := gitops.RepoStatus{IsRepo: true, RepoRoot: root}
	g := m.ensureGitUI()
	g.refreshIgnoreIndex(st)
	key := normalizeGitFolderKey(root)
	before := g.IgnoreCache[key]
	if before == nil || !before.Match("tracked.log", false) {
		t.Fatal("untracked file must initially be ignored")
	}
	run("add", "-f", "tracked.log")
	g.refreshIgnoreIndex(st)
	if g.IgnoreCache[key] != before || before.Match("tracked.log", false) {
		t.Fatal("Git refresh must update tracked paths without dropping loaded ignore rules")
	}
	run("update-index", "--force-remove", "tracked.log")
	g.refreshIgnoreIndex(st)
	if !before.Match("tracked.log", false) {
		t.Fatal("Git refresh must observe removed index entries")
	}
}

func TestWorkspaceDefaultShowsDotfilesAndHidesGitDir(t *testing.T) {

	// 1. Brand-new default state shows dotfiles (.env/.vscode/.github) and hides .git
	def := codews.DefaultState()
	if !def.ShowHiddenFiles || def.ShowGitDir || !def.ShowHiddenInitialized {
		t.Fatalf("unexpected DefaultState hidden flags: showHidden=%v showGit=%v init=%v", def.ShowHiddenFiles, def.ShowGitDir, def.ShowHiddenInitialized)
	}

	// 2. Legacy saved state (ShowHiddenInitialized=false, ShowHiddenFiles=false) auto-migrates to ShowHiddenFiles=true
	legacy := codews.CodeWorkspaceState{Version: 1}
	legacy.Normalize()
	if !legacy.ShowHiddenFiles || legacy.ShowGitDir || !legacy.ShowHiddenInitialized {
		t.Fatalf("expected legacy workspace to auto-migrate ShowHiddenFiles=true, got %+v", legacy)
	}

	// 3. Explicit user opt-out after initialization is preserved
	optOut := codews.CodeWorkspaceState{Version: 1, ShowHiddenInitialized: true, ShowHiddenFiles: false}
	optOut.Normalize()
	if optOut.ShowHiddenFiles {
		t.Fatal("expected explicit ShowHiddenFiles=false to stay false when ShowHiddenInitialized=true")
	}

	// 4. Tree rows verify .env and .github appear by default, .git is hidden until ToggleWorkspaceShowGitDir
	root := t.TempDir()
	for _, d := range []string{".git", ".github", "src"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{".env", ".gitignore", "main.go"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mod, _ := newTestCodeWSModule(t, false)
	folder := codews.WorkspaceFolder{ID: "f1", Name: "proj", Path: root}
	mod.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	mod.setWorkspaceDirExpanded("f1", root, root, true)

	collectNames := func() map[string]bool {
		rows, _ := mod.ensureSidebarTreeRows(mod.codeWS.Data.Folders, nil, nil)
		out := make(map[string]bool, len(rows))
		for _, r := range rows {
			if r.Kind == sidebarRowDir || r.Kind == sidebarRowFile {
				out[r.Entry.Name] = true
			}
		}
		return out
	}

	names := collectNames()
	for _, want := range []string{".env", ".gitignore", ".github", "src", "main.go"} {
		if !names[want] {
			t.Fatalf("expected %q to be visible by default, got %+v", want, names)
		}
	}
	if names[".git"] {
		t.Fatalf("expected .git internal directory to be hidden by default, got %+v", names)
	}

	mod.ToggleWorkspaceShowGitDir()
	namesWithGit := collectNames()
	if !namesWithGit[".git"] {
		t.Fatalf("expected .git to appear after ToggleWorkspaceShowGitDir, got %+v", namesWithGit)
	}

	mod.ToggleWorkspaceShowHiddenFiles()
	namesNoDot := collectNames()
	for _, hidden := range []string{".env", ".gitignore", ".github", ".git"} {
		if namesNoDot[hidden] {
			t.Fatalf("expected %q to hide when ShowHiddenFiles toggled off", hidden)
		}
	}
	if !namesNoDot["src"] || !namesNoDot["main.go"] {
		t.Fatalf("expected non-hidden entries to remain visible, got %+v", namesNoDot)
	}
}

func TestWorkspaceGitIgnoreAndSubRepoStatusPropagation(t *testing.T) {

	container := t.TempDir()
	subRepo := filepath.Join(container, "agent_deck")
	if err := os.MkdirAll(filepath.Join(subRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(subRepo, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(subRepo, "app", "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRepo, ".gitignore"), []byte("dist/\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRepo, "dist", "bundle.exe"), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRepo, "debug.log"), []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subRepo, "app", "ui", "view.go"), []byte("package ui"), 0o644); err != nil {
		t.Fatal(err)
	}

	mod, _ := newTestCodeWSModule(t, false)
	mod.codeWS.DirMetaCache = map[string]codews.DirMeta{
		codews.PathKey(container): {HasGit: false, HasProjectMarker: false},
		codews.PathKey(subRepo):   {HasGit: true, HasProjectMarker: true},
	}

	// Effective git root for file inside sub-project resolves to subRepo instead of container
	fileInside := filepath.Join(subRepo, "app", "ui", "view.go")
	if got := mod.effectiveGitRootForPath(container, fileInside); !equalPath(got, subRepo) {
		t.Fatalf("effectiveGitRootForPath=%q, want %q", got, subRepo)
	}

	// Seed cached Git status for subRepo and verify directory status propagation
	st := gitops.RepoStatus{
		IsRepo:   true,
		RepoRoot: subRepo,
		Changes: []gitops.FileChange{
			{RelPath: "app/ui/view.go", Code: "M"},
		},
	}
	entry := newGitFolderCacheEntry(subRepo, st, time.Now())
	g := mod.ensureGitUI()
	g.statusMu.Lock()
	g.StatusCache[normalizeGitFolderKey(subRepo)] = entry
	g.statusMu.Unlock()

	if code, _ := mod.workspaceDirGitBadgeWithEntry(entry, "app"); code != "M" {
		t.Fatalf("expected ancestor dir 'app' to propagate M status, got %q", code)
	}
	if code, _ := mod.workspaceDirGitBadgeWithEntry(entry, "app/ui"); code != "M" {
		t.Fatalf("expected ancestor dir 'app/ui' to propagate M status, got %q", code)
	}

	// Verify .gitignore evaluation for ignored dir, nested ignored file, ignored pattern, and normal source file
	if !mod.isPathGitIgnoredCached(subRepo, filepath.Join(subRepo, "dist"), true) {
		t.Fatal("expected dist/ directory to be marked gitignored")
	}
	if !mod.isPathGitIgnoredCached(subRepo, filepath.Join(subRepo, "dist", "bundle.exe"), false) {
		t.Fatal("expected dist/bundle.exe inside ignored dir to be marked gitignored")
	}
	if !mod.isPathGitIgnoredCached(subRepo, filepath.Join(subRepo, "debug.log"), false) {
		t.Fatal("expected debug.log to be marked gitignored")
	}
	if mod.isPathGitIgnoredCached(subRepo, fileInside, false) {
		t.Fatal("did not expect app/ui/view.go to be marked gitignored")
	}
}

func TestResolveEditorLanguageJenkinsfileAndDevFormats(t *testing.T) {
	t.Parallel()

	jenkinsSample := "@Library('ci@main') _\npipeline {\n    agent any\n    stages {\n        stage('Build') {\n            steps {\n                sh \"\"\"echo \"${env.BUILD_NUMBER}\"\"\"\"\n            }\n        }\n    }\n}\n"

	for _, name := range []string{"Jenkinsfile", "jenkinsfile", "Jenkinsfile.prod", "Jenkinsfile_release", "deploy.jenkinsfile", "build.groovy", "build.gradle"} {
		lang := resolveEditorLanguage(name, jenkinsSample)
		if lang == nil || lang.Name != "Jenkinsfile / Groovy" {
			t.Fatalf("resolveEditorLanguage(%q) = %v, want Jenkinsfile / Groovy", name, lang)
		}
	}

	// .gradle.kts should remain Kotlin from MyGo built-in languages
	if lang := resolveEditorLanguage("build.gradle.kts", "plugins { kotlin(\"jvm\") }"); lang == nil || lang.Name != "Kotlin" {
		t.Fatalf("expected build.gradle.kts to resolve as Kotlin, got %v", lang)
	}

	// Verify tokenizer produces meaningful distinct token kinds across Jenkinsfile lines
	tok := jenkinsfileGroovyLanguage.Tokenizer
	var state uint64
	seen := map[editor.TokenKind]bool{}
	for _, line := range []string{
		"@Library('shared') _ // header",
		"pipeline {",
		"    stages {",
		"        stage('Build') {",
		"            steps {",
		`                sh """`,
		`                    echo "v=${env.BUILD_NUMBER}"`,
		`                """`,
		`                archiveArtifacts artifacts: 'dist/*.zip', fingerprint: true`,
		"            }",
		"        }",
		"    }",
		"}",
	} {
		var toks []editor.Token
		toks, state = tok.Tokenize(line, state, nil)
		for _, tk := range toks {
			seen[tk.Kind] = true
		}
	}
	for _, want := range []editor.TokenKind{
		editor.TokenMeta,
		editor.TokenComment,
		editor.TokenKeyword,
		editor.TokenFunction,
		editor.TokenProperty,
		editor.TokenString,
		editor.TokenEscape,
		editor.TokenConstant,
	} {
		if !seen[want] {
			t.Fatalf("expected Jenkinsfile tokenizer to emit token kind %v, seen=%+v", want, seen)
		}
	}

	// Extensionless Jenkinsfile content fallback
	if lang := resolveEditorLanguage("ci_job", "pipeline {\n  agent any\n}\n"); lang == nil || lang.Name != "Jenkinsfile / Groovy" {
		t.Fatalf("expected extensionless pipeline content to resolve as Jenkinsfile / Groovy, got %v", lang)
	}

	// .gitignore, .env.local, Dockerfile.prod, PowerShell
	if lang := resolveEditorLanguage(".gitignore", "*.log\n!keep.log\n"); lang == nil || lang.Name != "Git Ignore" {
		t.Fatalf("expected .gitignore language, got %v", lang)
	}
	if lang := resolveEditorLanguage(".env.production", "API_URL=\"https://example.com\"\n"); lang == nil || lang.Name != "DotEnv" {
		t.Fatalf("expected .env.production language, got %v", lang)
	}
	if lang := resolveEditorLanguage("Dockerfile.prod", "FROM golang:1.24\n"); lang == nil || lang.Name != "Dockerfile" {
		t.Fatalf("expected Dockerfile.prod to resolve as Dockerfile, got %v", lang)
	}
	psLang := resolveEditorLanguage("build.ps1", "$p = \"C:\\foo\\\"\nWrite-Host $p\n")
	if psLang == nil || psLang.Name != "PowerShell" {
		t.Fatalf("expected build.ps1 to resolve as PowerShell, got %v", psLang)
	}
	// Verify Windows backslash path inside PowerShell double quotes closes properly (backtick is PS escape, not \)
	psToks, _ := psLang.Tokenizer.Tokenize(`$p = "C:\foo\" # trailing comment`, 0, nil)
	hasComment := false
	for _, tk := range psToks {
		if tk.Kind == editor.TokenComment {
			hasComment = true
		}
	}
	if !hasComment {
		t.Fatalf("expected PowerShell string ending with backslash before quote to close cleanly so trailing # comment highlights: %+v", psToks)
	}

	// Verify default terminal scrollbar config normalization sanity check
	cfg := appcfg.DefaultConfig()
	if cfg.Terminal.NormalizedScrollbarMode() != "always" || cfg.Terminal.EffectiveScrollbarWidth() != 10 {
		t.Fatalf("unexpected default terminal scrollbar config: %+v", cfg.Terminal)
	}
}

func TestSidebarWSLUNCSubdirTerminalAggregation(t *testing.T) {

	m, _ := newTestCodeWSModule(t, false)
	root := `\\wsl.localhost\Ubuntu\mnt\d\code`
	child := root + `\project`
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "root", Name: "code", Path: root}}
	m.term.Sessions = []*embeddedTermSession{{
		ID:           "s1",
		WorkspaceKey: m.activeWorkspaceScopeKey(),
		ProjectID:    "root",
		Profile:      termkit.Profile{Kind: "wsl", Distro: "Ubuntu"},
		ActivePaneID: "p1",
		Panes: map[string]*embeddedTermPane{
			"p1": {ID: "p1", WorkDir: "/mnt/d/code/project", Running: true},
		},
	}}

	_, _, dirs, dirRun := m.aggregateSidebarDirSessions(m.codeWS.Data.Folders)
	if len(dirs[codews.PathKey(child)]) != 1 {
		t.Fatalf("expected 1 session under WSL UNC child key %q, got %d (map=%v)", codews.PathKey(child), len(dirs[codews.PathKey(child)]), dirs)
	}
	if dirRun[codews.PathKey(child)] != 1 {
		t.Fatalf("expected dirRun=1 for WSL UNC child key, got %d", dirRun[codews.PathKey(child)])
	}
	if got := lookupSidebarDirTerms(dirs, child); len(got) != 1 {
		t.Fatalf("lookupSidebarDirTerms(%q) len=%d, want 1", child, len(got))
	}
	if got := lookupSidebarDirRun(dirRun, child); got != 1 {
		t.Fatalf("lookupSidebarDirRun(%q)=%d, want 1", child, got)
	}
}

func TestWorkspaceRenameMigratesScopeAndContainerOverrides(t *testing.T) {

	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	oldDir := filepath.Join(root, "old_proj")
	oldNested := filepath.Join(oldDir, "sub")
	newDir := filepath.Join(root, "new_proj")
	newNested := filepath.Join(newDir, "sub")

	m.codeWS.Data.Folders = []codews.WorkspaceFolder{{ID: "root", Name: "root", Path: root}}
	m.codeWS.Data.ActiveFolderID = "root"
	m.codeWS.Data.ActiveSubDir = oldNested
	m.codeWS.Data.ScopedSubDirs = map[string]bool{
		codews.PathKey(oldDir):    true,
		codews.PathKey(oldNested): true,
	}
	m.codeWS.Data.ContainerFolders = map[string]bool{
		codews.PathKey(oldDir): false,
	}
	m.codeWS.ExpandedDirTerms = map[string]bool{
		sidebarDirTermKey("root", oldDir): true,
	}

	m.remapWorkspacePathsAfterRename(oldDir, newDir, true)

	if !m.codeWS.Data.ScopedSubDirs[codews.PathKey(newDir)] || !m.codeWS.Data.ScopedSubDirs[codews.PathKey(newNested)] {
		t.Fatalf("expected ScopedSubDirs to migrate to new paths, got %+v", m.codeWS.Data.ScopedSubDirs)
	}
	if m.codeWS.Data.ScopedSubDirs[codews.PathKey(oldDir)] {
		t.Fatalf("old ScopedSubDirs key should be removed: %+v", m.codeWS.Data.ScopedSubDirs)
	}
	if val, ok := m.codeWS.Data.ContainerFolders[codews.PathKey(newDir)]; !ok || val {
		t.Fatalf("expected explicit ContainerFolders=false override to migrate, got ok=%v val=%v map=%+v", ok, val, m.codeWS.Data.ContainerFolders)
	}
	if !equalPath(m.codeWS.Data.ActiveSubDir, newNested) {
		t.Fatalf("ActiveSubDir=%q, want %q", m.codeWS.Data.ActiveSubDir, newNested)
	}
	if !m.codeWS.ExpandedDirTerms[sidebarDirTermKey("root", newDir)] {
		t.Fatalf("expected ExpandedDirTerms to migrate, got %+v", m.codeWS.ExpandedDirTerms)
	}

	m.cleanupWorkspacePathsAfterDelete(newDir, true)
	if len(m.codeWS.Data.ScopedSubDirs) != 0 || len(m.codeWS.Data.ContainerFolders) != 0 || m.codeWS.Data.ActiveSubDir != "" {
		t.Fatalf("expected deleted directory scope/container/activeSubDir to be cleaned up: scoped=%+v containers=%+v active=%q",
			m.codeWS.Data.ScopedSubDirs, m.codeWS.Data.ContainerFolders, m.codeWS.Data.ActiveSubDir)
	}
}

func TestWorkspaceIgnoreCacheRefreshesOnTreeMutation(t *testing.T) {

	m, _ := newTestCodeWSModule(t, false)
	root := t.TempDir()
	ignorePath := filepath.Join(root, ".gitignore")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignorePath, []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := m.ensureGitUI()
	g.StatusCache[normalizeGitFolderKey(root)] = newGitFolderCacheEntry(root, gitops.RepoStatus{IsRepo: true, RepoRoot: root}, time.Now())

	target := filepath.Join(root, "debug.log")
	if !m.isPathGitIgnoredCached(root, target, false) {
		t.Fatal("expected debug.log to be ignored before renaming .gitignore")
	}
	renamed := filepath.Join(root, "ignore_backup.txt")
	if err := os.Rename(ignorePath, renamed); err != nil {
		t.Fatal(err)
	}
	m.remapWorkspacePathsAfterRename(ignorePath, renamed, false)
	m.invalidateTreeDirAndReload(root)
	if m.isPathGitIgnoredCached(root, target, false) {
		t.Fatal("expected stale .gitignore rules to clear immediately after tree rename")
	}
}

func TestSidebarRenameClaimsSingleLocationSlot(t *testing.T) {

	m, _ := newTestCodeWSModule(t, false)
	s := &embeddedTermSession{ID: "term-1"}
	rootLoc := termRenameSidebar + ":f-root"
	subLoc := termRenameSidebar + ":d-root::d:/code/project"

	// Generic termRenameSidebar narrows to the first sublist that renders it, preventing dual handle binding.
	m.beginRenameWorkspaceTermAt(s, termRenameSidebar)
	if !m.renamingWorkspaceTermAt(s.ID, rootLoc) {
		t.Fatal("expected first sidebar sublist to claim generic termRenameSidebar")
	}
	if m.renamingWorkspaceTermAt(s.ID, subLoc) {
		t.Fatal("expected second sidebar sublist NOT to bind RenameTermInput in the same frame")
	}
	if !m.renamingWorkspaceTermAt(s.ID, rootLoc) {
		t.Fatal("expected claimed location to stay active on subsequent frames")
	}

	// Explicit subdir rename stays pinned to the subdir sublist only.
	m.beginRenameWorkspaceTermAt(s, subLoc)
	if m.renamingWorkspaceTermAt(s.ID, rootLoc) {
		t.Fatal("root sublist must not steal explicit subdir rename")
	}
	if !m.renamingWorkspaceTermAt(s.ID, subLoc) {
		t.Fatal("subdir sublist must match its explicit rename location")
	}
}
