package termkit

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"agent_deck/internal/core/env"
)

func TestParseWindowsTerminalSettingsJSONC(t *testing.T) {
	raw := "\uFEFF" + `{
		// 用户自定义注释与尾逗号
		"defaultProfile": "{574e775e-4f2a-5b96-ac1e-a2962a402336}",
		"profiles": {
			"defaults": {
				"startingDirectory": "%USERPROFILE%\\code",
				"font": { "face": "Maple Mono NF CN", "size": 13 },
			},
			"list": [
				{
					"guid": "{574e775e-4f2a-5b96-ac1e-a2962a402336}",
					"name": "PowerShell 7",
					"source": "Windows.Terminal.PowershellCore",
				},
				{
					"guid": "{0caa0dad-35be-5f56-a8ff-afceeeaa6101}",
					"name": "命令提示符",
					"commandline": "\"%SystemRoot%\\System32\\cmd.exe\" /Q",
				},
				{
					"guid": "{2c4de342-38b7-51cf-b940-2309a097f518}",
					"name": "Ubuntu-24.04",
					"source": "Windows.Terminal.Wsl",
				},
				{
					"guid": "{deadbeef-0000-0000-0000-000000000001}",
					"name": "隐藏配置",
					"commandline": "cmd.exe",
					"hidden": true,
				},
				{
					"guid": "{deadbeef-0000-0000-0000-000000000002}",
					"name": "非法自循环 WT",
					"commandline": "C:\\Windows\\System32\\wt.exe",
				},
			],
		},
	}`

	envMap := map[string]string{
		"USERPROFILE": `C:\Users\ssx`,
		"SystemRoot":  `C:\Windows`,
	}
	profiles, meta, err := ParseWindowsTerminalSettings(raw, func(k string) (string, bool) {
		v, ok := envMap[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if meta.DefaultFont != "Maple Mono NF CN" || meta.FontSize != 13 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	if len(profiles) != 3 {
		t.Fatalf("expected 3 visible non-wt profiles, got %d: %+v", len(profiles), profiles)
	}

	if !profiles[0].IsDefault || profiles[0].Program != "pwsh.exe" || profiles[0].StartingDir != `C:\Users\ssx\code` {
		t.Fatalf("unexpected pwsh profile: %+v", profiles[0])
	}
	if profiles[1].Program != `C:\Windows\System32\cmd.exe` || !reflect.DeepEqual(profiles[1].Args, []string{"/Q"}) {
		t.Fatalf("unexpected cmd profile: %+v", profiles[1])
	}
	if profiles[2].Kind != "wsl" || profiles[2].Distro != "Ubuntu-24.04" || profiles[2].OSFamily != "ubuntu" {
		t.Fatalf("unexpected wsl profile: %+v", profiles[2])
	}
}

func TestSplitWindowsCommandLine(t *testing.T) {
	got := SplitWindowsCommandLine(`"C:\Program Files\PowerShell\7\pwsh.exe" -NoLogo -Command "echo \"hi\""`)
	want := []string{`C:\Program Files\PowerShell\7\pwsh.exe`, `-NoLogo`, `-Command`, `echo "hi"`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}

	// 验证 Windows Terminal 中常见的无引号含空格可执行路径（如 Git Bash）
	got2 := SplitWindowsCommandLine(`C:\Program Files\Git\bin\bash.exe -i -l`)
	want2 := []string{`C:\Program Files\Git\bin\bash.exe`, `-i`, `-l`}
	if !reflect.DeepEqual(got2, want2) {
		t.Fatalf("unquoted exe path got %#v, want %#v", got2, want2)
	}
}

func TestBuildLaunchSpecWSLAndWindows(t *testing.T) {
	wslProf := Profile{
		ID:       "wsl:ubuntu",
		Name:     "Ubuntu-24.04",
		Kind:     "wsl",
		Program:  "wsl.exe",
		Distro:   "Ubuntu-24.04",
		OSFamily: "ubuntu",
	}
	wslEnv := envscan.Environment{
		ID:      "wsl:ubuntu-24.04:ssx",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu-24.04",
		HomeDir: `\\wsl.localhost\Ubuntu-24.04\home\ssx`,
	}
	spec := BuildLaunchSpec(wslProf, `\\wsl.localhost\Ubuntu-24.04\home\ssx\proj`, "claude --resume abc", wslEnv)
	if !spec.IsWSL || spec.Dir != "" || spec.DisplayDir != "/home/ssx/proj" {
		t.Fatalf("unexpected wsl spec: %+v", spec)
	}
	joined := strings.Join(spec.Command, " ")
	if !strings.Contains(joined, "-d Ubuntu-24.04") || !strings.Contains(joined, "-u ssx") || !strings.Contains(joined, "--cd /home/ssx/proj") || !strings.Contains(joined, "claude --resume abc") {
		t.Fatalf("unexpected wsl command: %v", spec.Command)
	}

	winProf := Profile{
		ID:      "builtin:pwsh",
		Name:    "PowerShell 7",
		Kind:    "windows",
		Program: "pwsh.exe",
		Args:    []string{"-NoLogo"},
	}
	winSpec := BuildLaunchSpec(winProf, t.TempDir(), "codex resume 123", envscan.Environment{Kind: envscan.KindWindows})
	if winSpec.IsWSL || len(winSpec.Command) < 4 || winSpec.Command[0] != "pwsh.exe" || winSpec.Command[len(winSpec.Command)-1] != "codex resume 123" {
		t.Fatalf("unexpected windows command spec: %+v", winSpec)
	}
}

func TestSplitTreeOperations(t *testing.T) {
	root := NewLeaf("p1")
	if root.PaneCount() != 1 {
		t.Fatalf("expected 1 pane, got %d", root.PaneCount())
	}
	if !root.SplitPane("p1", "p2", SplitHorizontal) {
		t.Fatal("expected split p1 -> p2")
	}
	if !root.SplitPane("p2", "p3", SplitVertical) {
		t.Fatal("expected split p2 -> p3")
	}
	ids := root.PaneIDs()
	if !reflect.DeepEqual(ids, []string{"p1", "p2", "p3"}) {
		t.Fatalf("unexpected ids: %v", ids)
	}
	if got := root.AdjacentPane("p2", 1); got != "p3" {
		t.Fatalf("expected next p3, got %s", got)
	}
	if got := root.AdjacentPane("p1", -1); got != "p3" {
		t.Fatalf("expected wrap prev p3, got %s", got)
	}

	var ok bool
	root, ok = RemovePane(root, "p2")
	if !ok || root.PaneCount() != 2 {
		t.Fatalf("expected 2 panes after removing p2, got %d", root.PaneCount())
	}
	if !reflect.DeepEqual(root.PaneIDs(), []string{"p1", "p3"}) {
		t.Fatalf("unexpected remaining ids: %v", root.PaneIDs())
	}
	root, ok = RemovePane(root, "p1")
	if !ok || !root.IsLeaf() || root.PaneID != "p3" {
		t.Fatalf("expected collapsed leaf p3, got %+v", root)
	}
	root, ok = RemovePane(root, "p3")
	if !ok || root != nil {
		t.Fatalf("expected nil after removing last pane, got %+v", root)
	}
}

func TestImportColorSchemesAllTerminalFormats(t *testing.T) {
	cases := []struct {
		name     string
		hint     string
		raw      string
		wantSrc  string
		wantCnt  int
		wantBG   string
		wantFG   string
		wantDark bool
	}{
		{
			name: "WindowsTerminalSettingsJSONC",
			hint: "settings.json",
			raw: `{
				// WT schemes array
				"schemes": [
					{
						"name": "One Half Custom",
						"background": "#282c34",
						"foreground": "#dcdfe4",
						"cursorColor": "#a3b3cc",
						"black": "#282c34", "red": "#e06c75", "green": "#98c379", "yellow": "#e5c07b",
						"blue": "#61afef", "purple": "#c678dd", "cyan": "#56b6c2", "white": "#dcdfe4",
					},
				],
			}`,
			wantSrc: "wt", wantCnt: 1, wantBG: "#282C34", wantFG: "#DCDFE4", wantDark: true,
		},
		{
			name: "iTerm2Plist",
			hint: "Solarized_Light.itermcolors",
			raw: `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>Background Color</key><dict><key>Red Component</key><real>0.992</real><key>Green Component</key><real>0.965</real><key>Blue Component</key><real>0.890</real></dict>
	<key>Foreground Color</key><dict><key>Red Component</key><real>0.396</real><key>Green Component</key><real>0.482</real><key>Blue Component</key><real>0.514</real></dict>
	<key>Ansi 1 Color</key><dict><key>Red Component</key><real>0.863</real><key>Green Component</key><real>0.196</real><key>Blue Component</key><real>0.184</real></dict>
</dict></plist>`,
			wantSrc: "iterm2", wantCnt: 1, wantBG: "#FDF6E3", wantFG: "#657B83", wantDark: false,
		},
		{
			name: "GhosttyTheme",
			hint: "MyGhostty",
			raw: `
background = #1e1e2e
foreground = #cdd6f4
cursor-color = #f5e0dc
palette = 0=#45475a
palette = 1=#f38ba8
`,
			wantSrc: "ghostty", wantCnt: 1, wantBG: "#1E1E2E", wantFG: "#CDD6F4", wantDark: true,
		},
		{
			name: "AlacrittyTOML",
			hint: "tokyo.toml",
			raw: `
[colors.primary]
background = "0x1a1b26"
foreground = "0xc0caf5"
[colors.normal]
black = "#15161e"
red = "#f7768e"
`,
			wantSrc: "alacritty", wantCnt: 1, wantBG: "#1A1B26", wantFG: "#C0CAF5", wantDark: true,
		},
		{
			name: "WezTermTOML",
			hint: "wez.toml",
			raw: `
[metadata]
name = "Wez Ocean"
[colors]
background = "#0f111a"
foreground = "#8f93a2"
ansi = ["#000000", "#ff5370", "#c3e88d", "#ffcb6b", "#82aaff", "#c792ea", "#89ddff", "#ffffff"]
`,
			wantSrc: "wezterm", wantCnt: 1, wantBG: "#0F111A", wantFG: "#8F93A2", wantDark: true,
		},
		{
			name: "KittyConf",
			hint: "kitty_nord.conf",
			raw: `
background #2e3440
foreground #d8dee9
cursor #88c0d0
color0 #3b4252
color1 #bf616a
`,
			wantSrc: "kitty", wantCnt: 1, wantBG: "#2E3440", wantFG: "#D8DEE9", wantDark: true,
		},
		{
			name: "VSCodeTerminalJSON",
			hint: "vscode.json",
			raw: `{
				"workbench.colorCustomizations": {
					"terminal.background": "#111827",
					"terminal.foreground": "#e5e7eb",
					"terminal.ansiRed": "#ef4444"
				}
			}`,
			wantSrc: "vscode", wantCnt: 1, wantBG: "#111827", wantFG: "#E5E7EB", wantDark: true,
		},
		{
			name: "Xresources",
			hint: "gruv.Xresources",
			raw: `
! Gruvbox dark
*.background: #282828
*.foreground: #ebdbb2
*.color1: #cc241d
`,
			wantSrc: "xresources", wantCnt: 1, wantBG: "#282828", wantFG: "#EBDBB2", wantDark: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, src, err := ImportColorSchemes([]byte(tc.raw), tc.hint)
			if err != nil {
				t.Fatalf("import failed: %v", err)
			}
			if src != tc.wantSrc || len(got) != tc.wantCnt {
				t.Fatalf("got src=%s len=%d, want src=%s len=%d", src, len(got), tc.wantSrc, tc.wantCnt)
			}
			if got[0].Background != tc.wantBG || got[0].Foreground != tc.wantFG || got[0].IsDark != tc.wantDark {
				t.Fatalf("unexpected scheme colors: %+v", got[0])
			}
			// 往返导出验证（Ghostty & WT JSON 均可再次导入解析）
			if reparsed, _, err := ImportColorSchemes([]byte(ExportGhosttyFormat(got[0])), got[0].Name); err != nil || len(reparsed) != 1 || reparsed[0].Background != tc.wantBG {
				t.Fatalf("ghostty roundtrip failed: err=%v reparsed=%+v", err, reparsed)
			}
			if reparsed, _, err := ImportColorSchemes([]byte(ExportWindowsTerminalJSON(got[0])), got[0].Name); err != nil || len(reparsed) != 1 || reparsed[0].Background != tc.wantBG {
				t.Fatalf("wt json roundtrip failed: err=%v reparsed=%+v", err, reparsed)
			}
		})
	}
}

func TestCustomSchemeMergePersistenceAndFonts(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/terminal_themes.json"

	s1, _, err := ImportColorSchemes([]byte("background = #101010\nforeground = #eeeeee\n"), "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	merged, added, updated := MergeColorSchemes(nil, s1)
	if added != 1 || updated != 0 || len(merged) != 1 {
		t.Fatalf("unexpected merge1: added=%d updated=%d len=%d", added, updated, len(merged))
	}
	if err := SaveCustomSchemesAtomic(path, merged); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCustomSchemes(path)
	if err != nil || len(loaded) != 1 || loaded[0].Name != "Alpha" {
		t.Fatalf("reload failed: err=%v loaded=%+v", err, loaded)
	}

	fonts := ListSystemFonts()
	if len(fonts) == 0 {
		t.Fatal("expected non-empty system font list")
	}
	stack := ComposeFontStack("Sarasa Term SC Nerd", "Cascadia Code, Sarasa Term SC Nerd, Consolas")
	if !strings.HasPrefix(stack, "Sarasa Term SC Nerd, Cascadia Code, Consolas") || !strings.HasSuffix(stack, "monospace") {
		t.Fatalf("unexpected composed font stack: %q", stack)
	}
}

func TestWorkspacesPathsBatchRadarTranscriptAndPersistence(t *testing.T) {
	// 1. Win <-> WSL 路径互转与项目目录解析
	if wsl, ok := WindowsToWSLPath(`D:\code\ssx\agent_deck`); !ok || wsl != "/mnt/d/code/ssx/agent_deck" {
		t.Fatalf("WindowsToWSLPath failed: got (%q, %v)", wsl, ok)
	}
	if win, ok := WSLToWindowsPath("/mnt/d/code/ssx/agent_deck"); !ok || win != `D:\code\ssx\agent_deck` {
		t.Fatalf("WSLToWindowsPath failed: got (%q, %v)", win, ok)
	}
	proj := ProjectWorkspace{
		ID:         "proj-1",
		Name:       "agent_deck",
		WindowsDir: `D:\code\ssx\agent_deck`,
		WSLDir:     "/mnt/d/code/ssx/agent_deck",
		WSLDistro:  "Ubuntu-24.04",
	}
	wslProf := Profile{ID: "wsl:u24", Kind: "wsl", Program: "wsl.exe", Distro: "Ubuntu-24.04"}
	winProf := Profile{ID: "win:pwsh", Kind: "windows", Program: "pwsh.exe"}
	if d, isWSL, dist := ResolveProjectDir(proj, wslProf, "app"); !isWSL || dist != "Ubuntu-24.04" || d != "/mnt/d/code/ssx/agent_deck/app" {
		t.Fatalf("ResolveProjectDir WSL unexpected: (%q, %v, %q)", d, isWSL, dist)
	}
	if d, isWSL, _ := ResolveProjectDir(proj, winProf, "admin"); isWSL || !strings.HasSuffix(d, "admin") {
		t.Fatalf("ResolveProjectDir Win unexpected: (%q, %v)", d, isWSL)
	}

	// 2. 批量拆需求列表解析
	batch := ParseBatchSubtasks("1. 修复支付重试\n- [ ] 优化导出分页\n* 补充单测\n\n2、核验部署脚本")
	wantBatch := []string{"修复支付重试", "优化导出分页", "补充单测", "核验部署脚本"}
	if len(batch) != len(wantBatch) {
		t.Fatalf("ParseBatchSubtasks len=%d, want %d: %v", len(batch), len(wantBatch), batch)
	}
	for i := range wantBatch {
		if batch[i] != wantBatch[i] {
			t.Fatalf("batch[%d]=%q, want %q", i, batch[i], wantBatch[i])
		}
	}

	// 3. 状态雷达 OSC 标题检测（agy Working / Ready）
	if st, _ := DetectActivityFromTitle("⠸ agent_deck | Working"); st != "working" {
		t.Fatalf("expected working from spinner title, got %q", st)
	}
	if st, _ := DetectActivityFromTitle("xb | Ready"); st != "attention" {
		t.Fatalf("expected attention from Ready title, got %q", st)
	}

	// 4. 文件路径 + 行号列号解析
	if p, l, c := ParsePathLineCol(`D:\code\app\main.go:42:10`); p != `D:\code\app\main.go` || l != 42 || c != 10 {
		t.Fatalf("ParsePathLineCol win failed: (%q, %d, %d)", p, l, c)
	}
	if p, l, c := ParsePathLineCol("src/view.ts(18,5)"); p != "src/view.ts" || l != 18 || c != 5 {
		t.Fatalf("ParsePathLineCol parens failed: (%q, %d, %d)", p, l, c)
	}
	if p, l, c := ParsePathLineCol("/mnt/d/code/a.go#L99C3"); p != "/mnt/d/code/a.go" || l != 99 || c != 3 {
		t.Fatalf("ParsePathLineCol hash failed: (%q, %d, %d)", p, l, c)
	}

	// 5. 终端文本清理与归档摘要
	tr, sum := CleanTerminalTranscript("line1   \r\nline2\r\n✓ all tests passed\n[Process exited]\n\n", 10, 4096)
	if sum != "✓ all tests passed" || !strings.Contains(tr, "line1") {
		t.Fatalf("CleanTerminalTranscript unexpected: sum=%q tr=%q", sum, tr)
	}

	// 6. 项目分组与次抛归档原子持久化
	tmp := t.TempDir()
	wsPath := tmp + "/terminal_workspaces.json"
	if err := SaveWorkspacesAtomic(wsPath, []ProjectWorkspace{proj}); err != nil {
		t.Fatal(err)
	}
	loadedWS, err := LoadWorkspaces(wsPath)
	if err != nil || len(loadedWS) != 1 || loadedWS[0].Name != "agent_deck" {
		t.Fatalf("LoadWorkspaces failed: err=%v list=%+v", err, loadedWS)
	}
	arcPath := tmp + "/terminal_archives.json"
	arcs := []ArchivedConversation{{ID: "arc-1", Title: "agy · 测试归档", SummaryLine: sum, Transcript: tr}}
	if err := SaveArchivesAtomic(arcPath, arcs); err != nil {
		t.Fatal(err)
	}
	loadedArcs, err := LoadArchives(arcPath)
	if err != nil || len(loadedArcs) != 1 || loadedArcs[0].ID != "arc-1" {
		t.Fatalf("LoadArchives failed: err=%v list=%+v", err, loadedArcs)
	}
}

func TestSystemFontEnumerationAndSearch(t *testing.T) {
	norm := NormalizeFontList([]SystemFont{
		{Family: "Microsoft YaHei", DisplayName: "微软雅黑", Monospace: false},
		{Family: "microsoft yahei", DisplayName: "", Monospace: false},
		{Family: "Maple Mono NF CN", DisplayName: "Maple Mono NF CN", Monospace: true},
		{Family: "@SimSun", DisplayName: "@宋体", Monospace: true},
	})
	if len(norm) != 2 {
		t.Fatalf("expected 2 deduplicated non-vertical fonts, got %d: %+v", len(norm), norm)
	}
	if norm[0].Family != "Maple Mono NF CN" || !norm[0].Monospace || norm[0].DisplayName != "" {
		t.Fatalf("unexpected first font: %+v", norm[0])
	}
	if norm[1].Family != "Microsoft YaHei" || norm[1].DisplayName != "微软雅黑" || norm[1].Label() != "微软雅黑 · Microsoft YaHei" {
		t.Fatalf("unexpected second font: %+v (label=%q)", norm[1], norm[1].Label())
	}
	if !norm[1].MatchesQuery("雅黑") || !norm[1].MatchesQuery("yahei") || norm[1].MatchesQuery("consolas") {
		t.Fatalf("MatchesQuery failed for %+v", norm[1])
	}

	// 验证真实系统字体枚举可稳定返回且不崩溃
	sysFonts := ListSystemFonts()
	if len(sysFonts) == 0 {
		t.Fatalf("ListSystemFonts returned empty list")
	}
	t.Logf("ListSystemFonts returned %d fonts (first 5: %+v)", len(sysFonts), sysFonts[:min(5, len(sysFonts))])
}

func TestConcurrentAtomicSaveWorkspacesAndArchives(t *testing.T) {
	dir := t.TempDir()
	wsPath := filepath.Join(dir, "terminal_workspaces.json")
	arcPath := filepath.Join(dir, "terminal_archives.json")

	var wg sync.WaitGroup
	errCh := make(chan error, 128)
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 6 {
				ws := []ProjectWorkspace{{
					ID:         fmt.Sprintf("proj-%d-%d", worker, i),
					Name:       fmt.Sprintf("project-%d-%d", worker, i),
					WindowsDir: dir,
				}}
				if err := SaveWorkspacesAtomic(wsPath, ws); err != nil {
					errCh <- fmt.Errorf("SaveWorkspacesAtomic(%d,%d): %w", worker, i, err)
					return
				}
				arcs := []ArchivedConversation{{
					ID:         fmt.Sprintf("arc-%d-%d", worker, i),
					Title:      "snapshot",
					Transcript: fmt.Sprintf("worker=%d iter=%d", worker, i),
				}}
				if err := SaveArchivesAtomic(arcPath, arcs); err != nil {
					errCh <- fmt.Errorf("SaveArchivesAtomic(%d,%d): %w", worker, i, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	wsLoaded, err := LoadWorkspaces(wsPath)
	if err != nil || len(wsLoaded) != 1 {
		t.Fatalf("expected valid workspaces json after concurrent writes: err=%v list=%+v", err, wsLoaded)
	}
	arcLoaded, err := LoadArchives(arcPath)
	if err != nil || len(arcLoaded) != 1 {
		t.Fatalf("expected valid archives json after concurrent writes: err=%v list=%+v", err, arcLoaded)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("unexpected leftover temp file: %s", e.Name())
		}
	}
}

func TestBuildLaunchSpecServiceExitOnCompleteAndStrictWorkDir(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does_not_exist_subdir")
	svcOpts := LaunchOptions{ExitOnComplete: true, StrictWorkDir: true}

	// #7 + #12: PowerShell 服务模式不带 -NoExit、透传退出码，且 StrictWorkDir 不退回父目录
	pwshProf := Profile{ID: "win:pwsh", Name: "PowerShell 7", Kind: "windows", Program: "pwsh.exe", Args: []string{"-NoLogo"}}
	pwshSpec := BuildLaunchSpecWithOptions(pwshProf, missingDir, "go run ./cmd/api", envscan.Environment{Kind: envscan.KindWindows}, svcOpts)
	pwshJoined := strings.Join(pwshSpec.Command, " ")
	if strings.Contains(pwshJoined, "-NoExit") {
		t.Fatalf("service pwsh spec must not use -NoExit: %v", pwshSpec.Command)
	}
	if !strings.Contains(pwshJoined, "-Command") || !strings.Contains(pwshJoined, "$LASTEXITCODE") {
		t.Fatalf("service pwsh spec must propagate exit code: %v", pwshSpec.Command)
	}
	if filepath.Clean(pwshSpec.Dir) != filepath.Clean(missingDir) {
		t.Fatalf("StrictWorkDir fell back to %q instead of keeping %q", pwshSpec.Dir, missingDir)
	}

	// #7: CMD 服务模式使用 /C 而非 /K
	cmdProf := Profile{ID: "win:cmd", Name: "CMD", Kind: "windows", Program: "cmd.exe"}
	cmdSpec := BuildLaunchSpecWithOptions(cmdProf, missingDir, "pnpm dev", envscan.Environment{Kind: envscan.KindWindows}, svcOpts)
	if !reflect.DeepEqual(cmdSpec.Command, []string{"cmd.exe", "/C", "pnpm dev"}) {
		t.Fatalf("unexpected service cmd spec: %v", cmdSpec.Command)
	}

	// #7: Git Bash 服务模式使用 -lc 且不附加 exec interactive shell
	bashProf := Profile{ID: "win:bash", Name: "Git Bash", Kind: "windows", Program: "bash.exe"}
	bashSpec := BuildLaunchSpecWithOptions(bashProf, missingDir, "npm run dev", envscan.Environment{Kind: envscan.KindWindows}, svcOpts)
	if !reflect.DeepEqual(bashSpec.Command, []string{"bash.exe", "-lc", "npm run dev"}) {
		t.Fatalf("unexpected service bash spec: %v", bashSpec.Command)
	}

	// #7: WSL 服务模式不附加 exec interactive shell
	wslProf := Profile{ID: "wsl:u24", Name: "Ubuntu-24.04", Kind: "wsl", Program: "wsl.exe", Distro: "Ubuntu-24.04"}
	wslEnv := envscan.Environment{Kind: envscan.KindWSL, Distro: "Ubuntu-24.04"}
	wslSpec := BuildLaunchSpecWithOptions(wslProf, "/mnt/d/code/app", "make serve", wslEnv, svcOpts)
	wslJoined := strings.Join(wslSpec.Command, " ")
	if strings.Contains(wslJoined, "exec ") {
		t.Fatalf("service wsl spec must not keep interactive shell alive: %v", wslSpec.Command)
	}
	wantWSLCommand := []string{
		"wsl.exe", "-d", "Ubuntu-24.04", "--cd", "/mnt/d/code/app",
		"--", "bash", "-lc", "cd -- '/mnt/d/code/app' || exit $?\nmake serve",
	}
	if !reflect.DeepEqual(wslSpec.Command, wantWSLCommand) {
		t.Fatalf("unexpected service wsl command: got %#v, want %#v", wslSpec.Command, wantWSLCommand)
	}

	// 交互式默认模式仍然保持 -NoExit / exec 互动行为
	interactiveSpec := BuildLaunchSpec(pwshProf, t.TempDir(), "agy", envscan.Environment{Kind: envscan.KindWindows})
	if !strings.Contains(strings.Join(interactiveSpec.Command, " "), "-NoExit") {
		t.Fatalf("interactive pwsh spec should preserve -NoExit: %v", interactiveSpec.Command)
	}
}

func TestValidateServiceWorkDirStrict(t *testing.T) {
	existingDir := t.TempDir()
	if err := ValidateServiceWorkDir(existingDir, false, ""); err != nil {
		t.Fatalf("expected existing local dir to pass: %v", err)
	}
	dirInfo, err := os.Stat(existingDir)
	if err != nil {
		t.Fatal(err)
	}
	wslStatCalls := 0
	wslStat := func(path string) (os.FileInfo, error) {
		wslStatCalls++
		switch path {
		case `\\wsl.localhost\TestDistro\mnt\d\project`:
			return dirInfo, nil
		case `\\wsl.localhost\TestDistro\mnt\d\project\missing_service_dir`:
			return nil, os.ErrNotExist
		default:
			t.Fatalf("unexpected WSL stat path: %q", path)
			return nil, os.ErrNotExist
		}
	}
	if err := validateServiceWorkDir("/mnt/d/project", true, "TestDistro", wslStat); err != nil {
		t.Fatalf("expected simulated WSL directory to pass: %v", err)
	}

	missingDir := filepath.Join(existingDir, "missing_service_dir")
	if err := ValidateServiceWorkDir(missingDir, false, ""); err == nil {
		t.Fatalf("expected nonexistent dir %q to fail validation", missingDir)
	}
	if err := validateServiceWorkDir("/mnt/d/project/missing_service_dir", true, "TestDistro", wslStat); err == nil {
		t.Fatal("expected simulated missing WSL directory to fail validation")
	}

	regularFile := filepath.Join(existingDir, "not_a_dir.txt")
	if err := os.WriteFile(regularFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateServiceWorkDir(regularFile, false, ""); err == nil {
		t.Fatalf("expected regular file %q to fail dir validation", regularFile)
	}
	if err := ValidateServiceWorkDir("", false, ""); err == nil {
		t.Fatal("expected empty dir to fail validation")
	}
	if err := validateServiceWorkDir("~", true, "TestDistro", wslStat); err == nil {
		t.Fatal("expected tilde placeholder to fail validation")
	}
	if err := validateServiceWorkDir("/home/ssx/nonexistent", true, "", wslStat); err == nil {
		t.Fatal("expected WSL dir without distro to fail validation")
	}
	if wslStatCalls != 2 {
		t.Fatalf("WSL stat calls = %d, want 2", wslStatCalls)
	}
}

func TestDetectTitleActivityKindWordBoundaryAndCJK(t *testing.T) {
	cases := []struct {
		title     string
		wantState string
		wantKind  string
	}{
		// ASCII word-boundary protection must NOT be bypassed by CJK or Unicode symbols
		{"项目 | already", "", ""},
		{"项目 | abandoned", "", ""},
		{"✓ already", "", ""},
		{"✓ abandoned", "", ""},
		{"already | undone | unfinished", "", ""},
		// Chinese approval/input prompts must classify as action_required (not ready)
		{"项目 | 待确认", "attention", "action_required"},
		{"项目 | 等待输入", "attention", "action_required"},
		{"codex | approval required", "attention", "action_required"},
		{"claude | input required", "attention", "action_required"},
		// Completion / Ready states
		{"项目 | 已完成", "attention", "ready"},
		{"项目 | 就绪", "attention", "ready"},
		{"xb | Ready", "attention", "ready"},
		{"agent | completed", "attention", "ready"},
		// Working states
		{"项目 | 执行中", "working", "working"},
		{"项目 | 思考中", "working", "working"},
		{"⠸ agent_deck | Working", "working", "working"},
	}
	for _, tc := range cases {
		st, kind, _ := DetectTitleActivityKind(tc.title)
		if st != tc.wantState || kind != tc.wantKind {
			t.Errorf("DetectTitleActivityKind(%q) = (%q, %q), want (%q, %q)", tc.title, st, kind, tc.wantState, tc.wantKind)
		}
		stCompat, _ := DetectActivityFromTitle(tc.title)
		if stCompat != tc.wantState {
			t.Errorf("DetectActivityFromTitle(%q) = %q, want %q", tc.title, stCompat, tc.wantState)
		}
	}
}

func TestOSC99SnifferShared(t *testing.T) {
	var sn OSC99Sniffer
	// OSC 9;4 progress sequence must be ignored
	if got := sn.Feed([]byte("\x1b]9;4;1;50\x07normal text")); len(got) != 0 {
		t.Fatalf("expected OSC 9;4 ignored, got %+v", got)
	}
	got := sn.Feed([]byte("\x1b]99;i=7:d=0:p=title;Agent\x07\x1b]99;i=7:d=1:p=body;All done\x1b\\"))
	if len(got) != 1 || got[0][0] != "Agent" || got[0][1] != "All done" {
		t.Fatalf("OSC99Sniffer parsed %+v, want [[Agent All done]]", got)
	}
}

func TestStripVTSequencesAndCleanPreviewNoGarbledEscapeText(t *testing.T) {
	// 模拟真实 ConPTY 4096 字节环形缓冲截断 + OSC 133/7 + CSI 24-bit 色码 + DEC 私有模式 + TUI 边框/旋转符号
	raw := "38;2;148;163;184m?2026h7;file://DESKTOP/mnt/d/code\x07" +
		"\x1b[?2004h\x1b]133;A\x07\x1b[1;32mssx@dev\x1b[0m \ue0b0 \x1b[34m~/proj\x1b[0m\x1b]133;B\x07\r\n" +
		"compiling 10%\rcompiling 50%\r\x1b[32mbuild succeeded\x1b[0m\r\n" +
		"\x1b[38;2;99;102;241m╭────────────────────╮\x1b[0m\r\n" +
		"\x1b[2K⠋\r\n" +
		"\x1b]133;D;0" // 尾部截断的未闭合 OSC

	tr, sum := CleanTerminalTranscript(raw, 20, 4096)
	for _, forbidden := range []string{"133;", "2026h", "2004h", "38;2;", "file://DESKTOP", "\x1b", "\x07", "compiling 10%"} {
		if strings.Contains(tr, forbidden) || strings.Contains(sum, forbidden) {
			t.Fatalf("garbled VT sequence %q leaked into transcript=%q summary=%q", forbidden, tr, sum)
		}
	}
	if sum != "build succeeded" {
		t.Fatalf("expected clean meaningful summary %q (skipping box border & spinner), got %q (tr=%q)", "build succeeded", sum, tr)
	}
	if got := FormatPreviewLine("╭────────╮ ⠋ \ue0b0"); got != "" {
		t.Fatalf("expected decorative-only preview line skipped, got %q", got)
	}
	if got := SanitizeTerminalTitle("\x1b]0;bad\x07 \ue0b0  claude · agent_deck \r\n\t"); got != "claude · agent_deck" {
		t.Fatalf("SanitizeTerminalTitle unexpected: %q", got)
	}
}

func TestMergeWTFragmentProfilesDeduplicatesWSLAndRespectsHidden(t *testing.T) {
	settingsJSON := `{
		"profiles": {
			"list": [
				{
					"guid": "{d8e96812-b789-5068-a5ae-10b2fb53e95f}",
					"name": "Ubuntu 24.04.1 LTS",
					"source": "CanonicalGroupLimited.Ubuntu24.04LTS_79rhkp1fndgsc",
					"commandline": "wsl.exe -d Ubuntu-24.04"
				},
				{
					"guid": "{4ff56d04-d9cf-57ea-bae2-ad396374e7e3}",
					"name": "Ubuntu 22.04.5 LTS",
					"source": "CanonicalGroupLimited.Ubuntu22.04LTS_79rhkp1fndgsc",
					"commandline": "wsl.exe -d Ubuntu-22.04"
				},
				{
					"guid": "{0677abbc-9e1e-577d-a051-eff6d3a56ae2}",
					"name": "Ubuntu-24.04",
					"source": "Microsoft.WSL"
				},
				{
					"guid": "{5dd5868d-2f6f-53f9-8ceb-65af79aef6e2}",
					"name": "Ubuntu-22.04",
					"source": "Microsoft.WSL"
				},
				{
					"guid": "{11111111-1111-1111-1111-111111111111}",
					"name": "Debian",
					"source": "Microsoft.WSL",
					"hidden": true
				},
				{
					"guid": "{22222222-2222-2222-2222-222222222222}",
					"name": "docker-desktop",
					"source": "Microsoft.WSL"
				}
			]
		}
	}`
	base, meta, err := ParseWindowsTerminalSettings(settingsJSON, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("ParseWindowsTerminalSettings failed: %v", err)
	}
	if len(base) != 2 {
		t.Fatalf("expected 2 deduplicated WSL profiles from settings.json, got %d: %+v", len(base), base)
	}

	fragU24 := `{
		"profiles": [
			{
				"guid": "{0677abbc-9e1e-577d-a051-eff6d3a56ae2}",
				"name": "Ubuntu-24.04",
				"commandline": "C:\\Windows\\system32\\wsl.exe --distribution-id {62660f89-fad8-4056-921f-d85e4da18433}",
				"startingDirectory": "~"
			}
		]
	}`
	fragU22 := `{
		"profiles": [
			{
				"guid": "{5dd5868d-2f6f-53f9-8ceb-65af79aef6e2}",
				"name": "Ubuntu-22.04",
				"commandline": "C:\\Windows\\system32\\wsl.exe --distribution-id {1739e594-92e0-4abc-b717-9215abf2fa4e}",
				"startingDirectory": "~"
			}
		]
	}`
	fragHiddenDebian := `{
		"profiles": [
			{
				"guid": "{11111111-1111-1111-1111-111111111111}",
				"name": "Debian",
				"commandline": "C:\\Windows\\system32\\wsl.exe --distribution-id {33333333-3333-3333-3333-333333333333}"
			}
		]
	}`
	var frags []Profile
	for _, raw := range []string{fragU24, fragU22, fragHiddenDebian} {
		fps, _, _, perr := ParseWTFragmentJSON(raw, "Microsoft.WSL")
		if perr != nil {
			t.Fatalf("ParseWTFragmentJSON failed: %v", perr)
		}
		frags = append(frags, fps...)
	}

	merged := MergeWTFragmentProfiles(base, meta.HiddenGUIDs, frags, nil)
	if len(merged) != 2 {
		t.Fatalf("expected exactly 2 unique WSL profiles after fragment merge (no 4x duplicate and no hidden resurrection), got %d: %+v", len(merged), merged)
	}
	if merged[0].Distro != "Ubuntu-24.04" || merged[1].Distro != "Ubuntu-22.04" {
		t.Fatalf("unexpected merged WSL distros: %+v", merged)
	}
}

func TestElevatedTerminalTitleStrippingAndIdempotency(t *testing.T) {
	t.Parallel()

	zhAdmin := string([]rune{0x7ba1, 0x7406, 0x5458, ' ', 0x00b7, ' '})
	zhOS := string([]rune{0x7ba1, 0x7406, 0x5458, ':'})

	// 1. Multi-layer polluted elevated prefix stripped completely regardless of depth or locale mix.
	polluted := strings.Repeat(zhAdmin, 6) + "Admin \u00b7 " + zhOS + " Windows PowerShell"
	cleaned, elevated := StripElevatedTitlePrefixes(polluted, zhAdmin)
	if !elevated || cleaned != "Windows PowerShell" {
		t.Fatalf("StripElevatedTitlePrefixes(%q) = (%q, %v), want (%q, true)", polluted, cleaned, elevated, "Windows PowerShell")
	}

	// 2. Non-elevated titles containing "Admin" word without prefix separator remain untouched.
	plain, isElev := StripElevatedTitlePrefixes("Admin Console", "Admin \u00b7 ")
	if isElev || plain != "Admin Console" {
		t.Fatalf("StripElevatedTitlePrefixes plain = (%q, %v), want (%q, false)", plain, isElev, "Admin Console")
	}

	// 3. Repeated save/restore cycles with elevated powershell.exe OSC title stay strictly idempotent.
	fallback := "Windows PowerShell"
	rawOSC := zhOS + ` C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	for round := 0; round < 8; round++ {
		title := FriendlyTerminalTitle(rawOSC, fallback, zhAdmin)
		want := zhAdmin + "Windows PowerShell"
		if title != want {
			t.Fatalf("round %d: FriendlyTerminalTitle = %q, want %q", round, title, want)
		}
		// Even if previous rendered title is fed back as fallback, prefix must never stack.
		fallback = title
	}

	// 4. Legacy multi-prefixed title self-heals to a single prefix for current locale.
	if got := FriendlyTerminalTitle(strings.Repeat(zhAdmin, 5)+"npm run dev", "PowerShell", "Admin \u00b7 "); got != "Admin \u00b7 npm run dev" {
		t.Fatalf("cross-locale self-heal = %q, want %q", got, "Admin \u00b7 npm run dev")
	}

	// 5. Non-elevated OSC powershell.exe ignores any stale elevated prefix on fallback.
	if got := FriendlyTerminalTitle(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, zhAdmin+"Windows PowerShell", zhAdmin); got != "Windows PowerShell" {
		t.Fatalf("non-elevated exe fallback = %q, want %q", got, "Windows PowerShell")
	}
}

func TestRedactSensitiveCommandDisplay(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		// Single-token bare secret pasted into terminal must never leak full key.
		{"sk-proj-1234567890abcdef1234", "***"},
		{"ghp_1234567890abcdef1234567890", "***"},
		// Single-token or first-token URL with embedded credentials must never leak.
		{"https://admin:supersecret@api.example.com/v1", "***"},
		{"https://admin:supersecret@api.example.com/v1 --retry", "***"},
		{"sk-proj-1234567890abcdef1234 extra-arg", "***"},
		// Leading-space ignorespace privacy command must be fully redacted.
		{"  echo my-private-note", "***"},
		// Normal command with sensitive flag keeps short command name only.
		{"curl -H 'Authorization: Bearer sk-1234567890abcdef' https://api.example.com", "curl ***"},
		{"export OPENAI_API_KEY=sk-1234567890abcdef", "export ***"},
		// Safe env assignment keeps identifier key only.
		{"OPENAI_API_KEY=sk-1234567890abcdef npm run dev", "OPENAI_API_KEY=***"},
		// Normal command passes through untouched.
		{"npm run dev", "npm run dev"},
	}
	for _, tc := range cases {
		if got := RedactSensitiveCommandDisplay(tc.raw); got != tc.want {
			t.Fatalf("RedactSensitiveCommandDisplay(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
