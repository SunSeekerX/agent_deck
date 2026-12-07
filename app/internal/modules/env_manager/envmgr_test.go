package envmgr

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents"
)

func TestExtractAndCompareVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
	}{
		{"v22.14.0", "22.14.0"},
		{"git version 2.47.1.windows.2", "2.47.1"},
		{"Python 3.12.8", "3.12.8"},
		{"go version go1.27.3 windows/amd64", "1.27.3"},
		{"uv 0.6.3 (a1b2c3 2025-02-20)", "0.6.3"},
		{"10.9.2", "10.9.2"},
		{"v20.1", "20.1.0"},
		{"\xff\xfeW\x00S\x00L\x00 \x002\x00.\x004\x00.\x001\x001\x00", "2.4.11"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ExtractVersion(tc.raw); got != tc.want {
			t.Errorf("ExtractVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if cmp, ok := CompareVersion("22.14.0", "20.0.0"); !ok || cmp <= 0 {
		t.Fatalf("expected 22.14.0 > 20.0.0, got cmp=%d ok=%v", cmp, ok)
	}
	if cmp, ok := CompareVersion("18.20.4", "20.0.0"); !ok || cmp >= 0 {
		t.Fatalf("expected 18.20.4 < 20.0.0, got cmp=%d ok=%v", cmp, ok)
	}
	if cmp, ok := CompareVersion("20.0.0", "20.0.0"); !ok || cmp != 0 {
		t.Fatalf("expected 20.0.0 == 20.0.0, got cmp=%d ok=%v", cmp, ok)
	}
}

func TestParseWindowsProxyAndScripts(t *testing.T) {
	t.Parallel()
	pref, m := ParseWindowsProxyServer("127.0.0.1:7897")
	if pref != "http://127.0.0.1:7897" || m["https"] != "http://127.0.0.1:7897" {
		t.Fatalf("unexpected simple proxy parse: %q %v", pref, m)
	}

	pref2, m2 := ParseWindowsProxyServer("http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892")
	if pref2 != "http://127.0.0.1:7891" || m2["socks"] != "socks5://127.0.0.1:7892" {
		t.Fatalf("unexpected multi-scheme proxy parse: %q %v", pref2, m2)
	}

	resolved := ResolveProxyConfig(ProxyConfig{
		SysProxyEnabled: true,
		SysProxyServer:  "127.0.0.1:7897",
	})
	if resolved.EffectiveProxy != "http://127.0.0.1:7897" || resolved.Source != "windows_system" || resolved.Warning == "" {
		t.Fatalf("expected windows system proxy with terminal hint warning, got %+v", resolved)
	}

	scripts := BuildProxyScripts("127.0.0.1:7897")
	if !strings.Contains(scripts.PowerShellSet, `'http://127.0.0.1:7897'`) || !strings.Contains(scripts.BashSet, `HTTPS_PROXY='http://127.0.0.1:7897'`) || !strings.Contains(scripts.CMDSet, `set "HTTPS_PROXY=http://127.0.0.1:7897"`) {
		t.Fatalf("unexpected scripts: %+v", scripts)
	}

	// #2 代理脚本命令注入回归：带查询参数与 PowerShell/Bash 表达式的恶意载荷必须被拒绝并安全引用
	if got := NormalizeProxyURL("http://127.0.0.1:7890/?x=$([Console]::WriteLine('AUDIT_MARKER'))", "http"); got != "" {
		t.Fatalf("expected malicious proxy URL with query rejected, got %q", got)
	}
	injScripts := BuildProxyScripts("http://u:p$(id)`whoami`@127.0.0.1:7890")
	if strings.Contains(injScripts.PowerShellSet, `"`) || !strings.Contains(injScripts.PowerShellSet, "$env:HTTP_PROXY='") {
		t.Fatalf("expected PowerShell script single-quoted to prevent interpolation: %s", injScripts.PowerShellSet)
	}
	if strings.Contains(injScripts.BashSet, `"`) || !strings.Contains(injScripts.BashSet, "HTTP_PROXY='") {
		t.Fatalf("expected Bash script single-quoted to prevent interpolation: %s", injScripts.BashSet)
	}
	if red := RedactProxyURL("http://alice:s3cr3tPass@127.0.0.1:7890"); red != "http://127.0.0.1:7890" || strings.Contains(red, "alice") || strings.Contains(red, "s3cr3tPass") {
		t.Fatalf("expected credentials completely redacted, got %q", red)
	}
}

func TestPreflightOfficialContractsKimiPiOpenClawCopilot(t *testing.T) {
	t.Parallel()
	// #5 SemVer 复合区间验证（OpenClaw: >=24.16.0 <25 || >=26.1.0）
	openclawRange := ">=24.16.0 <25 || >=26.1.0"
	rangeCases := []struct {
		ver  string
		want bool
	}{
		{"22.14.0", false},
		{"23.11.0", false},
		{"24.15.9", false},
		{"24.16.0", true},
		{"24.19.1", true},
		{"25.0.0", false},
		{"25.9.9", false},
		{"26.0.9", false},
		{"26.1.0", true},
		{"26.5.2", true},
	}
	for _, tc := range rangeCases {
		got, valid := SatisfiesVersionConstraint(tc.ver, openclawRange)
		if !valid || got != tc.want {
			t.Errorf("SatisfiesVersionConstraint(%q, %q) = (%v, %v), want (%v, true)", tc.ver, openclawRange, got, valid, tc.want)
		}
	}

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11", HomeDir: `C:\Users\dev`}
	baseReport := func(nodeVer string, withGitBash, withPwsh bool) *EnvReport {
		tools := []ToolInfo{
			{ID: "node", Name: "Node.js", Installed: true, InPath: true, Version: nodeVer, Path: `C:\nodejs\node.exe`, Status: ToolStatusOK},
			{ID: "npm", Name: "npm", Installed: true, InPath: true, Version: "10.9.0", Path: `C:\nodejs\npm.cmd`, Status: ToolStatusOK},
			{ID: "winget", Name: "WinGet", Installed: true, InPath: true, Version: "1.9.0", Path: `C:\winget.exe`, Status: ToolStatusOK},
		}
		if withGitBash {
			tools = append(tools, ToolInfo{ID: "git_bash", Name: "Git Bash", Installed: true, InPath: true, Version: "5.2.0", Path: `C:\Program Files\Git\bin\bash.exe`, Status: ToolStatusOK})
		}
		if withPwsh {
			tools = append(tools, ToolInfo{ID: "pwsh", Name: "PowerShell 7", Installed: true, InPath: true, Version: "7.5.0", Path: `C:\Program Files\PowerShell\7\pwsh.exe`, Status: ToolStatusOK})
		}
		return &EnvReport{Env: winEnv, Tools: tools}
	}

	// Kimi: Node 20 应阻塞；缺少 Git Bash 应阻塞 ps1 与 npm；Node 22.19 + Git Bash 才放行
	kimiSpec, _ := registry.FindSpec("kimi")
	pfKimiOld := EvaluateAgentPreflight(kimiSpec, winEnv, baseReport("20.0.0", false, false), false)
	for _, m := range pfKimiOld.Methods {
		if m.Ready {
			t.Fatalf("expected kimi method %s NOT ready with Node 20 & no git_bash", m.Method.ID)
		}
	}
	pfKimiGood := EvaluateAgentPreflight(kimiSpec, winEnv, baseReport("22.19.0", true, false), false)
	for _, m := range pfKimiGood.Methods {
		if !m.Ready {
			t.Fatalf("expected kimi method %s ready with Node 22.19 & git_bash", m.Method.ID)
		}
	}

	// Pi: Node 20 阻塞，22.19 放行
	piSpec, _ := registry.FindSpec("pi")
	if pf := EvaluateAgentPreflight(piSpec, winEnv, baseReport("20.0.0", false, false), false); pf.Methods[0].Ready {
		t.Fatal("expected pi npm NOT ready with Node 20.0.0")
	}
	if pf := EvaluateAgentPreflight(piSpec, winEnv, baseReport("22.19.0", false, false), false); !pf.Methods[0].Ready {
		t.Fatal("expected pi npm ready with Node 22.19.0")
	}

	// OpenClaw: Node 22 和 25 阻塞，24.16.0 和 26.1.0 放行
	ocSpec, _ := registry.FindSpec("openclaw")
	for _, bad := range []string{"22.14.0", "25.0.0"} {
		if pf := EvaluateAgentPreflight(ocSpec, winEnv, baseReport(bad, false, false), false); pf.Methods[0].Ready {
			t.Fatalf("expected openclaw NOT ready with Node %s", bad)
		}
	}
	for _, good := range []string{"24.16.0", "26.1.0"} {
		if pf := EvaluateAgentPreflight(ocSpec, winEnv, baseReport(good, false, false), false); !pf.Methods[0].Ready {
			t.Fatalf("expected openclaw ready with Node %s", good)
		}
	}

	// Copilot: Windows 下缺少 pwsh>=6 时 npm 与 winget 均必须阻塞；安装 pwsh 7.5 后放行
	copSpec, _ := registry.FindSpec("copilot")
	pfCopNoPwsh := EvaluateAgentPreflight(copSpec, winEnv, baseReport("22.14.0", false, false), false)
	for _, m := range pfCopNoPwsh.Methods {
		if m.Ready {
			t.Fatalf("expected copilot method %s blocked without pwsh>=6 on Windows", m.Method.ID)
		}
	}
	pfCopReady := EvaluateAgentPreflight(copSpec, winEnv, baseReport("22.14.0", false, true), false)
	for _, m := range pfCopReady.Methods {
		if !m.Ready {
			t.Fatalf("expected copilot method %s ready with Node 22 & pwsh 7.5", m.Method.ID)
		}
	}
}

func TestWSLScriptRealPathAndIncompleteScan(t *testing.T) {
	t.Parallel()
	// #6 确认 WSL 脚本保留真实 $ORIG_PATH、不强选 nvm 最高版本，且带 META|DONE|1 结束标记
	script := buildWSLProbeScript(registry.Catalog())
	if !strings.Contains(script, `ORIG_PATH="$PATH"`) || !strings.Contains(script, `printf 'META|PATH|%s\n' "$ORIG_PATH"`) {
		t.Fatalf("expected WSL script to report unmodified ORIG_PATH")
	}
	if strings.Contains(script, "sort -V | tail -n 1") {
		t.Fatalf("WSL script must not forcibly activate highest installed nvm version")
	}
	if !strings.Contains(script, "META|DONE|1") {
		t.Fatalf("expected WSL script completion sentinel META|DONE|1")
	}

	wslEnv := envscan.Environment{ID: "wsl:ubuntu:ssx", Kind: envscan.KindWSL, Distro: "Ubuntu"}
	// #6 6 字段格式：node 在真实 PATH（18.x），bun 仅在额外目录（inPath=0）
	raw := strings.Join([]string{
		"META|ARCH|x86_64",
		"META|PATH|/usr/local/bin:/usr/bin",
		"TOOL|node|1|1|/usr/bin/node|v18.20.0",
		"TOOL|bun|1|0|/home/ssx/.bun/bin/bun|1.2.0",
		"DIR|/home/ssx/.bun/bin|1",
	}, "\n")
	rep := parseWSLProbeOutputWithState(wslEnv, raw, registry.Catalog(), true)
	node, _ := rep.FindTool("node")
	if !node.Installed || !node.InPath || node.Version != "18.20.0" {
		t.Fatalf("unexpected real-PATH node result: %+v", node)
	}
	bun, _ := rep.FindTool("bun")
	if !bun.Installed || bun.InPath || bun.Status != ToolStatusWarn {
		t.Fatalf("expected out-of-PATH bun marked inPath=false warn, got %+v", bun)
	}
	// #7 & 复核 #9：不完整扫描下未扫描到的工具必须标为 ToolStatusUnknown，且安装体检不得计入缺失依赖
	goTool, _ := rep.FindTool("go")
	if goTool.Status != ToolStatusUnknown {
		t.Fatalf("expected unscanned tool during incomplete WSL probe marked ToolStatusUnknown, got %+v", goTool)
	}

	// 复核 #9：node 与 npm 均未扫描到时，preflight 必须记为告警而非缺失（MissingCount == 0）
	partialOnlyMeta := "META|ARCH|x86_64\nMETA|PATH|/usr/local/bin:/usr/bin\n"
	incRep := parseWSLProbeOutputWithState(wslEnv, partialOnlyMeta, registry.Catalog(), true)
	nodeUnscanned, _ := incRep.FindTool("node")
	if nodeUnscanned.Status != ToolStatusUnknown || nodeUnscanned.Installed {
		t.Fatalf("expected unscanned node status=unknown installed=false, got %+v", nodeUnscanned)
	}
	codexSpec, ok := registry.FindSpec("codex")
	if !ok {
		t.Fatal("codex spec missing")
	}
	pf := EvaluateAgentPreflight(codexSpec, wslEnv, &incRep, false)
	if len(pf.Methods) == 0 {
		t.Fatal("expected at least one install method for codex on WSL")
	}
	for _, m := range pf.Methods {
		if m.MissingCount != 0 {
			t.Fatalf("expected unscanned WSL tools NOT counted as missing in method %s, got missing=%d warn=%d checks=%+v",
				m.Method.ID, m.MissingCount, m.WarnCount, m.Checks)
		}
		if len(m.Checks) > 0 && (m.WarnCount == 0 || m.Ready) {
			t.Fatalf("expected unscanned required deps to warn and block ready in method %s, got ready=%v warn=%d",
				m.Method.ID, m.Ready, m.WarnCount)
		}
	}

	// 复核 #4：CMD 代理脚本不得把合法百分号编码凭据（如 p%40ss）破坏成 p%%40ss
	pctScripts := BuildProxyScripts("http://audit:p%40ss@127.0.0.1:7890")
	if !strings.Contains(pctScripts.CMDSet, `set "HTTP_PROXY=http://audit:p%40ss@127.0.0.1:7890"`) || strings.Contains(pctScripts.CMDSet, "p%%40ss") {
		t.Fatalf("CMDSet corrupted percent-encoded proxy password: %q", pctScripts.CMDSet)
	}
}

func TestEvaluateCodexAndClaudePreflightOnWindows(t *testing.T) {
	t.Parallel()
	winEnv := envscan.Environment{
		ID:      "windows",
		Kind:    envscan.KindWindows,
		Label:   "Windows 11",
		HomeDir: `C:\Users\dev`,
	}

	// 场景 1：Node.js 版本偏低 (18.x)，npm 可用，winget 可用
	reportLowNode := &EnvReport{
		Env: winEnv,
		Tools: []ToolInfo{
			{ID: "node", Name: "Node.js", Installed: true, InPath: true, Version: "18.19.0", Path: `C:\Program Files\nodejs\node.exe`, Status: ToolStatusOK},
			{ID: "npm", Name: "npm", Installed: true, InPath: true, Version: "10.2.0", Path: `C:\Program Files\nodejs\npm.cmd`, Status: ToolStatusOK},
			{ID: "winget", Name: "WinGet", Installed: true, InPath: true, Version: "1.9.25", Path: `C:\Windows\...\winget.exe`, Status: ToolStatusOK},
			{ID: "git", Name: "Git", Installed: true, InPath: true, Version: "2.47.1", Path: `C:\Program Files\Git\cmd\git.exe`, Status: ToolStatusOK},
		},
	}

	codexSpec, ok := registry.FindSpec("codex")
	if !ok {
		t.Fatal("missing codex spec")
	}
	pf := EvaluateAgentPreflight(codexSpec, winEnv, reportLowNode, false)
	if len(pf.Methods) < 2 {
		t.Fatalf("expected npm + winget methods for codex on windows, got %d", len(pf.Methods))
	}
	if pf.Methods[0].Ready {
		t.Fatalf("expected npm method NOT ready when Node is 18.19.0 (< 20)")
	}
	if !pf.Methods[1].Ready {
		t.Fatalf("expected winget method ready")
	}
	// 智能推荐应当自动切换到已就绪的 WinGet 方式
	if pf.RecommendedIdx != 1 {
		t.Fatalf("expected recommended method index 1 (winget ready), got %d", pf.RecommendedIdx)
	}

	// 场景 2：升级 Node.js 到 22.14.0，npm 方式立刻就绪且成为推荐
	reportGoodNode := &EnvReport{
		Env: winEnv,
		Tools: []ToolInfo{
			{ID: "node", Name: "Node.js", Installed: true, InPath: true, Version: "22.14.0", Path: `C:\Program Files\nodejs\node.exe`, Status: ToolStatusOK},
			{ID: "npm", Name: "npm", Installed: true, InPath: true, Version: "10.9.2", Path: `C:\Program Files\nodejs\npm.cmd`, Status: ToolStatusOK},
			{ID: "winget", Name: "WinGet", Installed: true, InPath: true, Version: "1.9.25", Status: ToolStatusOK},
		},
	}
	pf2 := EvaluateAgentPreflight(codexSpec, winEnv, reportGoodNode, true)
	if !pf2.Methods[0].Ready || pf2.RecommendedIdx != 0 {
		t.Fatalf("expected npm method ready & recommended with Node 22, got ready=%v idx=%d", pf2.Methods[0].Ready, pf2.RecommendedIdx)
	}

	// 场景 3：Claude Code 在 Windows 下缺少 Git Bash 应告警阻塞
	claudeSpec, _ := registry.FindSpec("claude")
	pfClaude := EvaluateAgentPreflight(claudeSpec, winEnv, reportGoodNode, false)
	if len(pfClaude.Methods) == 0 || pfClaude.Methods[0].Ready {
		t.Fatalf("expected claude windows install method blocked without git_bash")
	}
	if pfClaude.Methods[0].MissingCount == 0 {
		t.Fatalf("expected missing git_bash recorded")
	}
}

func TestParseWSLProbeOutput(t *testing.T) {
	t.Parallel()
	wslEnv := envscan.Environment{
		ID:     "wsl:ubuntu:ssx",
		Kind:   envscan.KindWSL,
		Label:  "WSL · Ubuntu 24.04 (ssx)",
		Distro: "Ubuntu",
	}
	raw := strings.Join([]string{
		"META|ARCH|x86_64",
		"META|SHELL|/bin/bash",
		"META|PATH|/home/ssx/.local/bin:/usr/local/bin:/usr/bin",
		"META|NPM_REG|https://registry.npmmirror.com/",
		"META|NPM_PREFIX|/home/ssx/.npm-global",
		"ENV|HTTPS_PROXY|http://127.0.0.1:7897",
		"TOOL|node|1|/usr/bin/node|v22.12.0",
		"TOOL|npm|1|/usr/bin/npm|10.9.0",
		"TOOL|git|1|/usr/bin/git|git version 2.43.0",
		"TOOL|uv|0||",
		"CLI|codex|codex|1|/home/ssx/.npm-global/bin/codex|codex-cli 0.25.0",
		"DIR|/home/ssx/.local/bin|1",
		"DIR|/home/ssx/.cargo/bin|0",
	}, "\n")

	rep := parseWSLProbeOutput(wslEnv, raw, registry.Catalog())
	if rep.OSArch != "linux/x86_64" || rep.NpmRegistry != "https://registry.npmmirror.com/" {
		t.Fatalf("unexpected wsl meta: %+v", rep)
	}
	if rep.Proxy.EffectiveProxy != "http://127.0.0.1:7897" {
		t.Fatalf("expected wsl proxy parsed, got %+v", rep.Proxy)
	}
	node, ok := rep.FindTool("node")
	if !ok || !node.Installed || node.Version != "22.12.0" {
		t.Fatalf("expected node 22.12.0, got %+v", node)
	}
	cli, ok := rep.FindAgentCLI("codex")
	if !ok || !cli.Installed || cli.Version != "0.25.0" {
		t.Fatalf("expected codex cli 0.25.0, got %+v", cli)
	}
	txt := FormatDiagnosticReport(rep)
	if !strings.Contains(txt, "Node.js") || !strings.Contains(txt, "Codex CLI") {
		t.Fatalf("unexpected diagnostic report: %s", txt)
	}
}

func TestReadOnlyRealEnvScanSmoke(t *testing.T) {
	if os.Getenv("AGENT_DECK_REAL_SMOKE") != "1" {
		t.Skip("set AGENT_DECK_REAL_SMOKE=1 for read-only real machine env scan smoke")
	}
	envs := envscan.Discover(true)
	if len(envs) == 0 {
		t.Fatal("expected at least 1 discovered environment")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rep := ScanEnvironment(ctx, envs[0])
	t.Logf("REAL_ENV_SCAN env=%s elapsed=%dms arch=%s shell=%q proxy=%q(%s) npmReg=%q tools=%d clis=%d pathDiags=%d",
		rep.Env.Label, rep.ElapsedMs, rep.OSArch, rep.Shell, rep.Proxy.EffectiveProxy, rep.Proxy.Source,
		rep.NpmRegistry, len(rep.Tools), len(rep.AgentCLIs), len(rep.PathDiags))
	for _, tool := range rep.Tools {
		if tool.Installed {
			t.Logf("  TOOL %-14s v%-10s inPath=%v path=%s", tool.Name, tool.Version, tool.InPath, tool.Path)
		}
	}
	for _, cli := range rep.AgentCLIs {
		if cli.Installed {
			t.Logf("  CLI  %-14s v%-10s inPath=%v path=%s", cli.Name, cli.Version, cli.InPath, cli.Path)
		}
	}
	codexSpec, _ := registry.FindSpec("codex")
	pf := EvaluateAgentPreflight(codexSpec, envs[0], &rep, false)
	t.Logf("  CODEX_PREFLIGHT cliInstalled=%v ver=%q recIdx=%d methods=%d", pf.CLIInstalled, pf.CLIVersion, pf.RecommendedIdx, len(pf.Methods))
	for _, m := range pf.Methods {
		t.Logf("    method=%s ready=%v missing=%d warn=%d", m.Method.Label, m.Ready, m.MissingCount, m.WarnCount)
	}
}
