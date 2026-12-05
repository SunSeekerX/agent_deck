package codews

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeckWorkspaceFileRoundTripSmartPathsAndShorthand(t *testing.T) {
	root := t.TempDir()
	projA := filepath.Join(root, "sub", "proj_a")
	projB := filepath.Join(root, "sub", "proj_b")
	externalRoot := t.TempDir()
	extProj := filepath.Join(externalRoot, "outside_repo")
	for _, d := range []string{projA, projB, extProj} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 验证读取支持 JSONC 注释、尾随逗号与纯字符串路径简写
	wsPath := filepath.Join(root, "core_dev.deck_ws.json")
	raw := `// AgentDeck concise workspace
{
  "version": 1,
  "name": "Core Dev",
  "folders": [
    "sub/proj_a",
    { "path": "sub/proj_b", "name": "Backend B", "pinned": true },
    { "path": "` + toPortableSlash(extProj) + `" },
    /* duplicate ignored */
    "sub/proj_a",
  ],
}
`
	if err := os.WriteFile(wsPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	doc, folders, err := LoadWorkspaceFile(wsPath)
	if err != nil {
		t.Fatalf("LoadWorkspaceFile failed: %v", err)
	}
	if doc.Name != "Core Dev" {
		t.Fatalf("expected doc name 'Core Dev', got %q", doc.Name)
	}
	if len(folders) != 3 {
		t.Fatalf("expected 3 deduplicated folders, got %d: %+v", len(folders), folders)
	}
	if folders[0].Name != "proj_a" || folders[1].Name != "Backend B" || !folders[1].Pinned {
		t.Fatalf("unexpected parsed folders: %+v", folders)
	}

	// 2. 验证保存时智能相对/绝对路径 + 同名别名省略
	savedPath := filepath.Join(root, "saved.deck_ws.json")
	if err := SaveWorkspaceFileAtomic(savedPath, "Core Dev", folders); err != nil {
		t.Fatalf("SaveWorkspaceFileAtomic failed: %v", err)
	}
	savedRaw, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatal(err)
	}
	savedText := string(savedRaw)
	if !strings.Contains(savedText, `"path": "sub/proj_a"`) {
		t.Fatalf("expected relative path for descendant subdir, got:\n%s", savedText)
	}
	if strings.Contains(savedText, `"name": "proj_a"`) {
		t.Fatalf("expected default basename alias omitted for cleanliness, got:\n%s", savedText)
	}
	if !strings.Contains(savedText, `"name": "Backend B"`) || !strings.Contains(savedText, `"pinned": true`) {
		t.Fatalf("expected custom alias and pinned preserved, got:\n%s", savedText)
	}
	if !strings.Contains(savedText, toPortableSlash(extProj)) {
		t.Fatalf("expected external dir saved as absolute path, got:\n%s", savedText)
	}

	// 3. 验证安全护栏：SaveWorkspaceFileAtomic 严禁覆写外部 IDE/工具原始工作区文件
	for _, forbidden := range []string{
		filepath.Join(root, "keep.code-workspace"),
		filepath.Join(root, "go.work"),
		filepath.Join(root, "app.sln"),
		filepath.Join(root, "pnpm-workspace.yaml"),
	} {
		if err := SaveWorkspaceFileAtomic(forbidden, "Forbidden", folders); err == nil {
			t.Fatalf("expected SaveWorkspaceFileAtomic to refuse non-AgentDeck file %q", forbidden)
		}
	}

	// 4. 验证导出为 VS Code .code-workspace 并回读一致
	vsExport := filepath.Join(root, "exported.code-workspace")
	if err := ExportVSCodeWorkspaceAtomic(vsExport, folders); err != nil {
		t.Fatalf("ExportVSCodeWorkspaceAtomic failed: %v", err)
	}
	vsBack, err := ParseVSCodeWorkspaceFile(vsExport)
	if err != nil {
		t.Fatalf("ParseVSCodeWorkspaceFile on exported failed: %v", err)
	}
	if len(vsBack) != 3 || vsBack[1].Name != "Backend B" {
		t.Fatalf("unexpected vscode export roundtrip: %+v", vsBack)
	}

	// 4. 验证托管工作区文件名规范化、唯一路径与列表扫描
	if got := SanitizeWorkspaceFileName("AI 网关 / Core-Dev"); got != "ai_网关_core_dev.deck_ws.json" {
		t.Fatalf("unexpected sanitized filename: %q", got)
	}
	managedDir := filepath.Join(root, "workspaces")
	p1 := UniqueManagedWorkspacePath(managedDir, "My Lab")
	if err := SaveWorkspaceFileAtomic(p1, "My Lab", folders[:1]); err != nil {
		t.Fatal(err)
	}
	p2 := UniqueManagedWorkspacePath(managedDir, "My Lab")
	if p1 == p2 || !strings.HasSuffix(p2, "_2.deck_ws.json") {
		t.Fatalf("expected unique suffix _2, got p1=%q p2=%q", p1, p2)
	}
	if err := SaveWorkspaceFileAtomic(p2, "My Lab 2", folders[:2]); err != nil {
		t.Fatal(err)
	}
	list, err := ListManagedWorkspaces(managedDir)
	if err != nil {
		t.Fatalf("ListManagedWorkspaces failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 managed workspaces, got %d", len(list))
	}
	for _, s := range list {
		if !s.Managed || !s.Exists || s.FolderCount == 0 {
			t.Fatalf("unexpected managed summary: %+v", s)
		}
	}
}

func TestUniversalParserAllCommonFormats(t *testing.T) {
	root := t.TempDir()
	mustDir := func(rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mustFile := func(rel, content string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mustDir("packages/ui")
	mustDir("packages/core")
	mustDir("packages/legacy_skip")
	mustDir("apps/web")
	mustDir("services/api")
	mustDir("crates/engine")
	mustDir("py/agent")
	mustDir("dotnet/Api")
	mustDir("dotnet/Worker")

	// 1. VS Code (.code-workspace 含 uri file:/// 与 vscode-remote://wsl+...)
	vsFile := mustFile("dev.code-workspace", `{
		"folders": [
			{ "name": "UI", "path": "packages/ui" },
			{ "uri": "vscode-remote://wsl+Ubuntu-24.04/home/ssx/demo_wsl" },
		]
	}`)
	res, err := ParseAnyWorkspaceFile(vsFile)
	if err != nil || res.Format != FormatVSCode || len(res.Items) != 2 {
		t.Fatalf("vscode parse failed: res=%+v err=%v", res, err)
	}
	if !res.Items[0].Exists || !strings.Contains(strings.ToLower(toPortableSlash(res.Items[1].Path)), "wsl.localhost/ubuntu-24.04/home/ssx/demo_wsl") {
		t.Fatalf("unexpected vscode items: %+v", res.Items)
	}

	// 2. Sublime Project & Workspace 关联
	subProj := mustFile("demo.sublime-project", `// sublime
	{ "folders": [ { "name": "Core", "path": "packages/core" }, { "path": "apps/web" } ] }`)
	subWS := mustFile("demo.sublime-workspace", `{ "project": "demo.sublime-project" }`)
	res, err = ParseAnyWorkspaceFile(subProj)
	if err != nil || res.Format != FormatSublime || len(res.Items) != 2 {
		t.Fatalf("sublime project parse failed: res=%+v err=%v", res, err)
	}
	res, err = ParseAnyWorkspaceFile(subWS)
	if err != nil || res.Format != FormatSublime || len(res.Items) != 2 {
		t.Fatalf("sublime workspace link parse failed: res=%+v err=%v", res, err)
	}

	// 3. Visual Studio .sln & .slnx
	slnFile := mustFile("suite.sln", `Microsoft Visual Studio Solution File, Format Version 12.00
Project("{2150E333-8FDC-42A3-9474-1A3956D46DE8}") = "Solution Items", "Solution Items", "{1111}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "ApiSvc", "dotnet\Api\Api.csproj", "{2222}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "WorkerSvc", "dotnet\Worker\Worker.csproj", "{3333}"
EndProject
`)
	res, err = ParseAnyWorkspaceFile(slnFile)
	if err != nil || res.Format != FormatVisualStudio || len(res.Items) != 2 {
		t.Fatalf("sln parse failed: res=%+v err=%v", res, err)
	}
	if res.Items[0].Name != "ApiSvc" || !res.Items[0].Exists {
		t.Fatalf("unexpected sln first item: %+v", res.Items[0])
	}

	slnxFile := mustFile("suite.slnx", `<Solution><Folder Name="/src/"><Project Path="dotnet/Api/Api.csproj" /></Folder><Project Path="dotnet/Worker/Worker.csproj" /></Solution>`)
	res, err = ParseAnyWorkspaceFile(slnxFile)
	if err != nil || res.Format != FormatVisualStudio || len(res.Items) != 2 {
		t.Fatalf("slnx parse failed: res=%+v err=%v", res, err)
	}

	// 4. JetBrains .idea/modules.xml & recentProjects.xml
	ideaMod := mustFile(".idea/modules.xml", `<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="ProjectModuleManager">
    <modules>
      <module fileurl="file://$PROJECT_DIR$/apps/web/web.iml" filepath="$PROJECT_DIR$/apps/web/web.iml" />
      <module filepath="$PROJECT_DIR$/services/api/api.iml" />
    </modules>
  </component>
</project>`)
	res, err = ParseAnyWorkspaceFile(ideaMod)
	if err != nil || res.Format != FormatJetBrains || len(res.Items) != 2 {
		t.Fatalf("jetbrains modules.xml parse failed: res=%+v err=%v", res, err)
	}
	recentXML := mustFile("recentProjects.xml", `<application><component name="RecentProjectsManager"><option name="additionalInfo"><map><entry key="`+toPortableSlash(filepath.Join(root, "apps/web"))+`" /><entry key="`+toPortableSlash(filepath.Join(root, "services/api"))+`" /></map></option></component></application>`)
	res, err = ParseAnyWorkspaceFile(recentXML)
	if err != nil || res.Format != FormatJetBrains || len(res.Items) != 2 {
		t.Fatalf("jetbrains recentProjects.xml parse failed: res=%+v err=%v", res, err)
	}

	// 5. pnpm-workspace.yaml (含 glob 与 !exclude)
	pnpmFile := mustFile("pnpm-workspace.yaml", "packages:\n  - 'packages/*'\n  - 'apps/*'\n  - '!packages/legacy_*'\n")
	res, err = ParseAnyWorkspaceFile(pnpmFile)
	if err != nil || res.Format != FormatPnpm || len(res.Items) != 3 {
		t.Fatalf("pnpm parse failed: res=%+v err=%v", res, err)
	}
	for _, it := range res.Items {
		if strings.Contains(it.Path, "legacy_skip") {
			t.Fatalf("excluded pnpm package leaked into result: %+v", res.Items)
		}
	}

	// 6. package.json workspaces / lerna.json / rush.json
	pkgWS := mustFile("package.json", `{"name":"mono_demo","workspaces":{"packages":["packages/*","!packages/legacy_*"]}}`)
	res, err = ParseAnyWorkspaceFile(pkgWS)
	if err != nil || res.Format != FormatNodeWorkspaces || len(res.Items) != 2 {
		t.Fatalf("package.json workspaces parse failed: res=%+v err=%v", res, err)
	}
	if !IsLikelyWorkspaceFile(pkgWS) {
		t.Fatalf("expected package.json with workspaces to be detected as workspace file")
	}
	plainPkg := mustFile("apps/web/package.json", `{"name":"plain_web","scripts":{"dev":"vite"}}`)
	if IsLikelyWorkspaceFile(plainPkg) {
		t.Fatalf("plain package.json without workspaces should NOT be treated as workspace file")
	}

	rushFile := mustFile("rush.json", `// rush
	{"projects":[{"packageName":"@demo/ui","projectFolder":"packages/ui"},{"packageName":"@demo/core","projectFolder":"packages/core"}]}`)
	res, err = ParseAnyWorkspaceFile(rushFile)
	if err != nil || res.Format != FormatNodeWorkspaces || len(res.Items) != 2 || res.Items[0].Name != "@demo/ui" {
		t.Fatalf("rush.json parse failed: res=%+v err=%v", res, err)
	}

	// 7. go.work
	goWork := mustFile("go.work", "go 1.27\n\nuse (\n\t./services/api // api mod\n\t./apps/web\n)\n")
	res, err = ParseAnyWorkspaceFile(goWork)
	if err != nil || res.Format != FormatGoWork || len(res.Items) != 2 {
		t.Fatalf("go.work parse failed: res=%+v err=%v", res, err)
	}

	// 8. Cargo.toml & pyproject.toml
	cargoFile := mustFile("Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n")
	res, err = ParseAnyWorkspaceFile(cargoFile)
	if err != nil || res.Format != FormatCargo || len(res.Items) != 1 || !res.Items[0].Exists {
		t.Fatalf("Cargo.toml parse failed: res=%+v err=%v", res, err)
	}
	pyFile := mustFile("pyproject.toml", "[project]\nname = \"py_mono\"\n[tool.uv.workspace]\nmembers = [\"py/*\"]\n")
	res, err = ParseAnyWorkspaceFile(pyFile)
	if err != nil || res.Format != FormatPyProject || len(res.Items) != 2 || res.SuggestedName != "py_mono" {
		t.Fatalf("pyproject.toml parse failed: res=%+v err=%v", res, err)
	}

	// 9. 纯文本路径清单（支持 别名 = 路径 与注释）
	txtRes, err := ParseAnyWorkspaceContent("paste", root, "# comment\nAPI = services/api\napps/web\n")
	if err != nil || txtRes.Format != FormatTextList || len(txtRes.Items) != 2 || txtRes.Items[0].Name != "API" {
		t.Fatalf("text list parse failed: res=%+v err=%v", txtRes, err)
	}

	// 10. 通用未知 JSON/YAML 嗅探
	genRes, err := ParseAnyWorkspaceContent("custom.json", root, `{"title":"Custom Suite","roots":[{"label":"Core","dir":"packages/core"},{"dir":"apps/web"}]}`)
	if err != nil || genRes.Format != FormatGeneric || len(genRes.Items) != 2 || genRes.SuggestedName != "Custom Suite" {
		t.Fatalf("generic structured parse failed: res=%+v err=%v", genRes, err)
	}
}

func TestNaturalSortAndVSCodeFolderReordering(t *testing.T) {
	// 1. VS Code 自然数字排序：file2 < file10
	if !NaturalLess("file2.go", "file10.go") || NaturalLess("file10.go", "file2.go") {
		t.Fatalf("expected natural sort file2.go < file10.go")
	}
	if !NaturalLess("Alpha", "beta") {
		t.Fatalf("expected case-insensitive Alpha < beta")
	}

	tmp := t.TempDir()
	for _, nm := range []string{"file10.go", "file2.go", "file1.go"} {
		if err := os.WriteFile(filepath.Join(tmp, nm), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := ListDirEntries(tmp, false)
	if err != nil || len(entries) != 3 {
		t.Fatalf("ListDirEntries failed: %+v err=%v", entries, err)
	}
	if entries[0].Name != "file1.go" || entries[1].Name != "file2.go" || entries[2].Name != "file10.go" {
		t.Fatalf("expected natural sorted dir entries, got %+v", entries)
	}

	// 2. 文件夹多种排序模式 + 置顶分组保持在前
	folders := []WorkspaceFolder{
		{ID: "a", Name: "proj10", Path: "/z/proj10", LastOpenedAt: "2026-12-01T10:00:00Z"},
		{ID: "b", Name: "proj2", Path: "/a/proj2", LastOpenedAt: "2026-12-04T10:00:00Z"},
		{ID: "c", Name: "zeta", Path: "/m/zeta", Pinned: true, LastOpenedAt: "2026-12-02T10:00:00Z"},
	}
	asc := SortWorkspaceFolders(folders, FolderSortNameAsc)
	if asc[0].ID != "c" || asc[1].ID != "b" || asc[2].ID != "a" {
		t.Fatalf("unexpected name_asc order: %+v", asc)
	}
	desc := SortWorkspaceFolders(folders, FolderSortNameDesc)
	if desc[0].ID != "c" || desc[1].ID != "a" || desc[2].ID != "b" {
		t.Fatalf("unexpected name_desc order: %+v", desc)
	}
	rec := SortWorkspaceFolders(folders, FolderSortRecent)
	if rec[0].ID != "c" || rec[1].ID != "b" || rec[2].ID != "a" {
		t.Fatalf("unexpected recent order: %+v", rec)
	}

	// 3. 拖拽重排（含跨置顶边界自动对齐置顶态）、上移/下移与置顶/置底
	reordered, ok := MoveFolderRelative(folders, "b", "a", false)
	if !ok || reordered[0].ID != "c" || reordered[1].ID != "b" || reordered[2].ID != "a" {
		t.Fatalf("unexpected MoveFolderRelative within group: %+v ok=%v", reordered, ok)
	}
	promoted, ok := MoveFolderRelative(reordered, "a", "c", false)
	if !ok || !promoted[0].Pinned || promoted[0].ID != "a" {
		t.Fatalf("expected dragging onto pinned slot to promote pinned=true, got %+v", promoted)
	}
	stepped, ok := StepMoveFolder(promoted, "a", 1)
	if !ok || stepped[0].ID != "c" || stepped[1].ID != "a" {
		t.Fatalf("unexpected StepMoveFolder: %+v ok=%v", stepped, ok)
	}
	edged, ok := MoveFolderToEdge(stepped, "a", true)
	if !ok || edged[0].ID != "a" {
		t.Fatalf("unexpected MoveFolderToEdge: %+v ok=%v", edged, ok)
	}
}

// TestSublimeWorkspaceCycleNoInfiniteRecursion 回归审查 #4：Sublime project 关联循环绝不无限递归
func TestSublimeWorkspaceCycleNoInfiniteRecursion(t *testing.T) {
	root := t.TempDir()
	selfCycle := filepath.Join(root, "cycle.sublime-workspace")
	if err := os.WriteFile(selfCycle, []byte(`{"project":"cycle.sublime-workspace"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := ParseAnyWorkspaceFile(selfCycle)
	if err != nil {
		t.Fatalf("self-referencing sublime workspace should terminate safely, got err=%v", err)
	}
	if len(res.Warnings) == 0 {
		t.Fatalf("expected circular reference warning for self-referencing sublime workspace, got %+v", res)
	}

	// 双文件互引用
	fileA := filepath.Join(root, "a.sublime-workspace")
	fileB := filepath.Join(root, "b.sublime-workspace")
	if err := os.WriteFile(fileA, []byte(`{"project":"b.sublime-workspace"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte(`{"project":"a.sublime-workspace"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res2, err := ParseAnyWorkspaceFile(fileA)
	if err != nil {
		t.Fatalf("mutual-cycle sublime workspace should terminate safely, got err=%v", err)
	}
	if len(res2.Warnings) == 0 {
		t.Fatalf("expected cycle/depth warning for mutual sublime cycle, got %+v", res2)
	}
}

// TestWSLUncCaseSensitivityPreserved 回归审查 #6：WSL Linux 路径区分大小写，不能错误去重
func TestWSLUncCaseSensitivityPreserved(t *testing.T) {
	pUpper := `\\wsl.localhost\Ubuntu-24.04\home\ssx\Foo`
	pLower := `\\wsl.localhost\Ubuntu-24.04\home\ssx\foo`
	pHostCase := `\\WSL.LOCALHOST\ubuntu-24.04\home\ssx\Foo`

	if FolderIDForPath(pUpper) == FolderIDForPath(pLower) {
		t.Fatalf("WSL paths differing in Linux path case must have distinct IDs: %s vs %s", pUpper, pLower)
	}
	if SamePath(pUpper, pLower) {
		t.Fatalf("WSL paths %q and %q must NOT be treated as same path", pUpper, pLower)
	}
	if !SamePath(pUpper, pHostCase) {
		t.Fatalf("WSL paths differing only in host/distro case should match: %q vs %q", pUpper, pHostCase)
	}

	root := t.TempDir()
	ws := filepath.Join(root, "wsl_case.code-workspace")
	content := `{
		"folders": [
			{"uri": "vscode-remote://wsl+Ubuntu-24.04/home/ssx/Foo"},
			{"uri": "vscode-remote://wsl+Ubuntu-24.04/home/ssx/foo"}
		]
	}`
	if err := os.WriteFile(ws, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := ParseAnyWorkspaceFile(ws)
	if err != nil {
		t.Fatalf("ParseAnyWorkspaceFile failed: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected both case-distinct WSL folders preserved, got %d: %+v", len(res.Items), res.Items)
	}
}

// TestURINoDoubleUnescape 回归审查 #7：file:// 与 vscode-remote:// 不重复 percent-decoding
func TestURINoDoubleUnescape(t *testing.T) {
	gotFile := resolveURIPath("file:///D:/code/repo%2520name")
	if !strings.HasSuffix(toPortableSlash(gotFile), "/code/repo%20name") {
		t.Fatalf("expected single percent-decode preserving literal %%20, got %q", gotFile)
	}
	if strings.Contains(gotFile, "repo name") {
		t.Fatalf("double percent-decoding occurred on file URI: %q", gotFile)
	}

	gotWSL := resolveURIPath("vscode-remote://wsl+Ubuntu-24.04/home/ssx/repo%2520name")
	if !strings.HasSuffix(toPortableSlash(gotWSL), "/home/ssx/repo%20name") {
		t.Fatalf("expected single percent-decode on WSL URI, got %q", gotWSL)
	}
	if strings.Contains(gotWSL, "repo name") {
		t.Fatalf("double percent-decoding occurred on WSL URI: %q", gotWSL)
	}

	gotDrive := resolveURIPath("file:///c%3A/Users/ssx/.claude")
	if !strings.HasPrefix(strings.ToLower(toPortableSlash(gotDrive)), "c:/users/ssx/.claude") {
		t.Fatalf("expected encoded Windows drive colon decoded once, got %q", gotDrive)
	}
}

// TestGoWorkOfficialParserQuotedParens 回归审查 #8：合法带括号的 go.work 引号路径不会提前结束 use 块
func TestGoWorkOfficialParserQuotedParens(t *testing.T) {
	root := t.TempDir()
	svc1 := filepath.Join(root, "svc(test)")
	svc2 := filepath.Join(root, "other")
	for _, d := range []string{svc1, svc2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gw := filepath.Join(root, "go.work")
	content := "go 1.27\n\nuse (\n\t\"./svc(test)\"\n\t./other\n)\n"
	if err := os.WriteFile(gw, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := ParseAnyWorkspaceFile(gw)
	if err != nil {
		t.Fatalf("parse go.work failed: %v", err)
	}
	if res.Format != FormatGoWork || len(res.Items) != 2 {
		t.Fatalf("expected 2 go.work modules including quoted parens path, got %+v", res.Items)
	}
	if !SamePath(res.Items[0].Path, svc1) || !SamePath(res.Items[1].Path, svc2) {
		t.Fatalf("unexpected go.work paths: %+v", res.Items)
	}
}

// TestDoubleStarGlobDeepProjectAndTruncationWarning 回归审查 #9：** 深度项目发现、容器目录过滤与截断告警
func TestDoubleStarGlobDeepProjectAndTruncationWarning(t *testing.T) {
	root := t.TempDir()
	deepApp := filepath.Join(root, "packages", "domain", "team", "app")
	if err := os.MkdirAll(deepApp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deepApp, "package.json"), []byte(`{"name":"deep-app"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pnpm := filepath.Join(root, "pnpm-workspace.yaml")
	if err := os.WriteFile(pnpm, []byte("packages:\n  - 'packages/**'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := ParseAnyWorkspaceFile(pnpm)
	if err != nil {
		t.Fatalf("parse pnpm-workspace.yaml failed: %v", err)
	}
	if len(res.Items) != 1 || !SamePath(res.Items[0].Path, deepApp) {
		t.Fatalf("expected only 4th-level app package (no container dirs), got %+v", res.Items)
	}

	// 制造超过 16 层的嵌套目录，校验显式截断告警
	cur := filepath.Join(root, "packages")
	for i := 0; i < 18; i++ {
		cur = filepath.Join(cur, "lvl")
	}
	if err := os.MkdirAll(cur, 0o755); err != nil {
		t.Fatal(err)
	}
	resDeep, err := ParseAnyWorkspaceFile(pnpm)
	if err != nil {
		t.Fatalf("parse deep pnpm-workspace.yaml failed: %v", err)
	}
	hasDepthWarn := false
	for _, w := range resDeep.Warnings {
		if strings.Contains(strings.ToLower(w), "max depth") {
			hasDepthWarn = true
			break
		}
	}
	if !hasDepthWarn {
		t.Fatalf("expected explicit max depth truncation warning, got warnings=%+v", resDeep.Warnings)
	}
}

// TestImplicitRootProjectsForCargoUvPnpm 回归审查 #10：Cargo、uv、pnpm 仅含根项目时保留隐式根项目
func TestImplicitRootProjectsForCargoUvPnpm(t *testing.T) {
	// 1. Cargo 根包 + 空成员 workspace
	cargoRoot := t.TempDir()
	cargoFile := filepath.Join(cargoRoot, "Cargo.toml")
	if err := os.WriteFile(cargoFile, []byte("[package]\nname = \"root_crate\"\nversion = \"0.1.0\"\n\n[workspace]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cRes, err := ParseAnyWorkspaceFile(cargoFile)
	if err != nil || len(cRes.Items) != 1 || !SamePath(cRes.Items[0].Path, cargoRoot) || cRes.Items[0].Name != "root_crate" {
		t.Fatalf("expected Cargo implicit root package, got res=%+v err=%v", cRes, err)
	}

	// 纯虚拟 Cargo workspace（无 [package]）不误加根目录
	virtRoot := t.TempDir()
	virtCargo := filepath.Join(virtRoot, "Cargo.toml")
	if err := os.WriteFile(virtCargo, []byte("[workspace]\nmembers = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vRes, err := ParseAnyWorkspaceFile(virtCargo)
	if err != nil || len(vRes.Items) != 0 {
		t.Fatalf("virtual Cargo workspace without [package] should have 0 items, got %+v err=%v", vRes, err)
	}

	// 2. uv 根项目 + 空成员 workspace
	uvRoot := t.TempDir()
	uvFile := filepath.Join(uvRoot, "pyproject.toml")
	if err := os.WriteFile(uvFile, []byte("[project]\nname = \"uv_root_app\"\nversion = \"0.1.0\"\n\n[tool.uv.workspace]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	uRes, err := ParseAnyWorkspaceFile(uvFile)
	if err != nil || len(uRes.Items) != 1 || !SamePath(uRes.Items[0].Path, uvRoot) || uRes.Items[0].Name != "uv_root_app" {
		t.Fatalf("expected uv implicit root project, got res=%+v err=%v", uRes, err)
	}

	// 3. pnpm 根包 + 空成员 workspace
	pnpmRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(pnpmRoot, "package.json"), []byte(`{"name":"@org/root-web"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pnpmFile := filepath.Join(pnpmRoot, "pnpm-workspace.yaml")
	if err := os.WriteFile(pnpmFile, []byte("packages:\n  - 'packages/*'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pRes, err := ParseAnyWorkspaceFile(pnpmFile)
	if err != nil || len(pRes.Items) != 1 || !SamePath(pRes.Items[0].Path, pnpmRoot) || pRes.Items[0].Name != "@org/root-web" {
		t.Fatalf("expected pnpm implicit root package, got res=%+v err=%v", pRes, err)
	}
}

// TestPlainTextListSimpleRelativeDirNames 回归审查 #11：纯文本清单接受普通单段相对目录名
func TestPlainTextListSimpleRelativeDirNames(t *testing.T) {
	root := t.TempDir()
	dir1 := filepath.Join(root, "agent_deck")
	dir2 := filepath.Join(root, "llysc")
	dir3 := filepath.Join(root, "core_gw")
	for _, d := range []string{dir1, dir2, dir3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	res, err := ParseAnyWorkspaceContent("dirs.txt", root, "# repos\nagent_deck\nllysc\nGateway = core_gw\n")
	if err != nil {
		t.Fatalf("plain text relative dir list parse failed: %v", err)
	}
	if res.Format != FormatTextList || len(res.Items) != 3 {
		t.Fatalf("expected 3 relative dir items, got format=%s items=%+v", res.Format, res.Items)
	}
	if !SamePath(res.Items[0].Path, dir1) || !SamePath(res.Items[1].Path, dir2) || !SamePath(res.Items[2].Path, dir3) || res.Items[2].Name != "Gateway" {
		t.Fatalf("unexpected parsed relative dir items: %+v", res.Items)
	}
}
