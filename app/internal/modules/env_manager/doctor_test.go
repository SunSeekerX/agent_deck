package envmgr

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"agent_deck/internal/core/env"
)

func TestScanAgentEnvConflictsStrictAllowlist(t *testing.T) {
	t.Parallel()
	state := WinEnvState{
		IsAdmin: false,
		Vars: []EnvVarEntry{
			{Name: "ANTHROPIC_API_KEY", Value: "sk-ant-secret-123456", Scope: ScopeUser, IsSecret: true},
			{Name: "ANTHROPIC_BASE_URL", Value: "https://old-relay.example", Scope: ScopeMachine},
			// 绝对不能误伤的云厂商/功能变量
			{Name: "ANTHROPIC_VERTEX_PROJECT_ID", Value: "my-gcp-project", Scope: ScopeUser},
			{Name: "CLAUDE_CODE_USE_BEDROCK", Value: "1", Scope: ScopeUser},
			{Name: "CLAUDE_CODE_GIT_BASH_PATH", Value: `C:\Program Files\Git\bin\bash.exe`, Scope: ScopeUser},
			{Name: "OPENAI_API_KEY", Value: "sk-openai-123456", Scope: ScopeUser, IsSecret: true},
			{Name: "NEXUS_OAI_KEY", Value: "sk-nexus-123456", Scope: ScopeMachine, IsSecret: true},
			{Name: "PATH", Value: `C:\Windows`, Scope: ScopeMachine},
		},
	}

	claudeConflicts := ScanAgentEnvConflicts("claude", state)
	if len(claudeConflicts) != 2 {
		t.Fatalf("claude 期望检出 2 条精确冲突，实际 %d: %+v", len(claudeConflicts), claudeConflicts)
	}
	for _, c := range claudeConflicts {
		if strings.Contains(c.Name, "VERTEX") || strings.Contains(c.Name, "BEDROCK") || strings.Contains(c.Name, "GIT_BASH") {
			t.Fatalf("不应误报受保护变量: %s", c.Name)
		}
		if c.Name == "ANTHROPIC_API_KEY" && strings.Contains(c.MaskedValue, "secret-123456") {
			t.Fatalf("敏感环境变量必须脱敏展示，实际: %q", c.MaskedValue)
		}
		if c.Name == "ANTHROPIC_BASE_URL" && !c.RequiresUAC {
			t.Fatalf("非管理员模式下 Machine 作用域冲突应标记 RequiresUAC=true")
		}
	}

	codexConflicts := ScanAgentEnvConflicts("codex", state)
	if len(codexConflicts) != 2 {
		t.Fatalf("codex 期望检出 OPENAI_API_KEY 与 NEXUS_OAI_KEY，实际 %d: %+v", len(codexConflicts), codexConflicts)
	}
}

func TestRunQuickstartDoctorGitVersionAndNodeChecks(t *testing.T) {
	t.Parallel()
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: t.TempDir(),
	}
	report := &EnvReport{
		Env: env,
		WinEnv: WinEnvState{
			IsAdmin: false,
			Vars: []EnvVarEntry{
				{Name: "ANTHROPIC_BASE_URL", Value: "https://stale.example", Scope: ScopeUser},
			},
		},
		Tools: []ToolInfo{
			{ID: "git", Name: "Git", Installed: true, InPath: true, Version: "2.24.0"},
			{ID: "node", Name: "Node.js", Installed: true, InPath: true, Version: "18.19.0"},
		},
		Shadows: []CommandShadow{
			{Command: "node", ActivePath: `C:\nodejs\node.exe`, Candidates: []string{`C:\nodejs\node.exe`, `D:\nvm\node.exe`}, HasConflict: true},
		},
		PathDiags: []PathDiagnostic{
			{ID: "win_npm", Dir: `C:\Users\demo\AppData\Roaming\npm`, ExistsOnDisk: true, InPath: false, CanAutoFix: true},
		},
	}

	dr := RunQuickstartDoctor(context.Background(), "codex", env, report, false)
	var hasOldGit, hasOldNode, hasShadow, hasPathFix bool
	for _, chk := range dr.Checks {
		switch chk.ID {
		case "git":
			if chk.Severity == DoctorWarn {
				hasOldGit = true
			}
		case "node":
			if chk.Severity == DoctorWarn {
				hasOldNode = true
			}
		case "node_shadow":
			if chk.Severity == DoctorWarn {
				hasShadow = true
			}
		case "path_win_npm":
			if chk.FixKind == FixAppendUserPath && chk.SafeAutoFix {
				hasPathFix = true
			}
		}
	}
	if !hasOldGit {
		t.Fatalf("Git 2.24.0 应触发旧版本中文路径告警")
	}
	if !hasOldNode {
		t.Fatalf("Codex 要求 Node >= 20，Node 18.19.0 应触发告警")
	}
	if !hasShadow {
		t.Fatalf("多路径 node 遮蔽应触发告警")
	}
	if !hasPathFix {
		t.Fatalf("缺失的 npm 全局目录应提供一键安全追加 PATH 修复")
	}
}

func TestDecideChinaMirrorAndInstallPlans(t *testing.T) {
	t.Parallel()
	if !DecideChinaMirror(false, true, true, false) {
		t.Fatalf("claude.ai 不可达且 npmmirror 可达时应推荐国内镜像")
	}
	if DecideChinaMirror(true, true, true, false) {
		t.Fatalf("claude.ai 直连可达时不强制切换国内镜像")
	}

	winEnv := envscan.Environment{Kind: envscan.KindWindows}
	planCN := BuildRecommendedInstallPlan("claude", winEnv, true)
	if !planCN.UsesMirror || !strings.Contains(planCN.InstallCmd, "registry.npmmirror.com") {
		t.Fatalf("国内镜像模式下 Claude Code 应推荐 npmmirror 安装命令，实际: %+v", planCN)
	}
	planDirect := BuildRecommendedInstallPlan("claude", winEnv, false)
	if planDirect.UsesMirror || !strings.Contains(planDirect.InstallCmd, "claude.ai/install.ps1") {
		t.Fatalf("直连模式下 Windows Claude Code 应推荐官方 ps1 安装器，实际: %+v", planDirect)
	}
	planCodexDesk := BuildRecommendedInstallPlan("codex_desktop", winEnv, false)
	if !planCodexDesk.IsDesktop || !strings.Contains(planCodexDesk.InstallCmd, "9PLM9XGG6VKS") || !strings.Contains(planCodexDesk.StoreURL, "9PLM9XGG6VKS") {
		t.Fatalf("Codex Desktop 应提供微软商店产品 ID 9PLM9XGG6VKS 安装方案，实际: %+v", planCodexDesk)
	}
}

func TestNormalizePSExecutionPolicyRejectsErrorsAndMojibake(t *testing.T) {
	t.Parallel()
	if got, ok := NormalizePSExecutionPolicy("  remotesigned \r\n"); !ok || got != "RemoteSigned" {
		t.Fatalf("合法策略应规范化为 RemoteSigned，实际 (%q, %v)", got, ok)
	}
	if got, ok := NormalizePSExecutionPolicy("Restricted"); !ok || got != "Restricted" {
		t.Fatalf("合法策略应规范化为 Restricted，实际 (%q, %v)", got, ok)
	}
	for _, bad := range []string{
		"",
		"Get-ExecutionPolicy : 无法加载模块 Microsoft.PowerShell.Security",
		"Get-ExecutionPolicy : \ufffd\ufffd\ufffd",
	} {
		if got, ok := NormalizePSExecutionPolicy(bad); ok || got != "" {
			t.Fatalf("错误或乱码输出不应被当作有效策略: in=%q got=(%q, %v)", bad, got, ok)
		}
	}
}

func TestDoctorPreferenceEnvVarsAndIgnoreFilter(t *testing.T) {
	t.Parallel()
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: t.TempDir(),
	}
	report := &EnvReport{
		Env: env,
		WinEnv: WinEnvState{
			IsAdmin: false,
			Vars: []EnvVarEntry{
				{Name: "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", Value: "1", Scope: ScopeMachine},
			},
		},
	}

	dr := RunQuickstartDoctorWithOptions(context.Background(), "claude", env, report, false, nil)
	if len(dr.Conflicts) != 1 || !dr.Conflicts[0].IsPreference {
		t.Fatalf("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC 应标记为个人偏好而非 401 冲突: %+v", dr.Conflicts)
	}
	for _, chk := range dr.Checks {
		if chk.ID == "env_conflicts" {
			if chk.Severity != DoctorWarn || chk.SafeAutoFix || chk.RequiresUAC {
				t.Fatalf("仅存在个人偏好变量时应为柔和提醒而非阻塞错误/UAC: %+v", chk)
			}
		}
	}

	// 用户选择忽略该变量后，体检应直接显示正常并记录到 IgnoredConflicts
	drIgn := RunQuickstartDoctorWithOptions(context.Background(), "claude", env, report, false, []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"})
	if len(drIgn.Conflicts) != 0 || len(drIgn.IgnoredConflicts) != 1 {
		t.Fatalf("已忽略变量不应继续出现在活跃列表: active=%+v ignored=%+v", drIgn.Conflicts, drIgn.IgnoredConflicts)
	}
	for _, chk := range drIgn.Checks {
		if chk.ID == "env_conflicts" && chk.Severity != DoctorOK {
			t.Fatalf("全部忽略后 env_conflicts 应为 DoctorOK，实际: %+v", chk)
		}
	}
}

func TestResolvePSExecutionPolicyOfficialPrecedenceAndPwsh(t *testing.T) {
	t.Parallel()
	// 1. MachinePolicy 必须严格优先于 ProcessPolicy 和 CurrentUser（修复 Process 误置于组策略之前的缺陷）
	st := ResolvePSExecutionPolicy(PSExecutionPolicySources{
		MachinePolicy: "Restricted",
		ProcessPolicy: "Bypass",
		CurrentUser:   "RemoteSigned",
	})
	if st.EffectivePolicy != "Restricted" || st.EffectiveScope != "MachinePolicy" || !st.LockedByGPO || !st.BlocksScripts {
		t.Fatalf("MachinePolicy 应优先于 Process/CurrentUser 并标为 GPO 锁定: %+v", st)
	}

	// 2. UserPolicy 优先于 ProcessPolicy
	stUser := ResolvePSExecutionPolicy(PSExecutionPolicySources{
		UserPolicy:    "AllSigned",
		ProcessPolicy: "Unrestricted",
	})
	if stUser.EffectivePolicy != "AllSigned" || stUser.EffectiveScope != "UserPolicy" || !stUser.LockedByGPO || !stUser.BlocksScripts {
		t.Fatalf("UserPolicy 应优先于 ProcessPolicy: %+v", stUser)
	}

	// 3. Windows PowerShell 5.1 正常但 PowerShell 7 powershell.config.json 受限时必须暴露阻塞
	pwshCfg := []byte("\xef\xbb\xbf{\"Microsoft.PowerShell:ExecutionPolicy\":\"Restricted\"}")
	if got := ParsePwshConfigExecutionPolicy(pwshCfg); got != "Restricted" {
		t.Fatalf("ParsePwshConfigExecutionPolicy 解析失败: %q", got)
	}
	stPwsh := ResolvePSExecutionPolicy(PSExecutionPolicySources{
		CurrentUser:     "RemoteSigned",
		PwshInstalled:   true,
		PwshCurrentUser: ParsePwshConfigExecutionPolicy(pwshCfg),
	})
	if stPwsh.EffectivePolicy != "Restricted" || stPwsh.EffectiveScope != "PwshCurrentUser" || !stPwsh.BlocksScripts {
		t.Fatalf("pwsh 7 受限时必须准确暴露阻断状态: %+v", stPwsh)
	}
}

func TestSavePSPolicySnapshotRecordsPriorExistenceAndValue(t *testing.T) {
	t.Parallel()
	snapDir := t.TempDir()
	snapPath, err := SavePSPolicySnapshot(snapDir, PSPolicySnapshotPayload{
		Summary:      "Set CurrentUser PowerShell ExecutionPolicy to RemoteSigned",
		RegKeyPath:   `HKCU\SOFTWARE\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell\ExecutionPolicy`,
		RegExisted:   false,
		RegPrevValue: "",
		NewPolicy:    "RemoteSigned",
	})
	if err != nil {
		t.Fatalf("SavePSPolicySnapshot 失败: %v", err)
	}
	if !strings.HasSuffix(strings.ToLower(snapPath), ".pspolicysnap.json") {
		t.Fatalf("快照文件应带 .pspolicysnap.json 后缀以便回滚引擎识别，实际: %s", snapPath)
	}
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("读取快照失败: %v", err)
	}
	var pl PSPolicySnapshotPayload
	if err := json.Unmarshal(raw, &pl); err != nil {
		t.Fatalf("解析快照失败: %v", err)
	}
	if pl.RegExisted || pl.NewPolicy != "RemoteSigned" {
		t.Fatalf("快照字段不正确: %+v", pl)
	}
}

func TestDoctorChecksUVRequirementForPythonCLIs(t *testing.T) {
	t.Parallel()
	env := envscan.Environment{
		ID:      "windows:local",
		Kind:    envscan.KindWindows,
		HomeDir: t.TempDir(),
	}
	for _, target := range []string{"kimi", "aider", "openhands", "openinterpreter"} {
		// 缺少 uv 时应产生阻塞错误与安装命令
		repMissing := &EnvReport{
			Env:   env,
			Tools: []ToolInfo{{ID: "uv", Installed: false}},
		}
		dr := RunQuickstartDoctor(context.Background(), target, env, repMissing, false)
		foundMissing := false
		for _, chk := range dr.Checks {
			if chk.ID == "uv" {
				if chk.Severity != DoctorError || chk.FixKind != FixRunCommand || !strings.Contains(strings.ToLower(chk.FixArg), "uv") {
					t.Fatalf("%s 缺 uv 时应返回 DoctorError 与安装命令，实际: %+v", target, chk)
				}
				foundMissing = true
			}
		}
		if !foundMissing {
			t.Fatalf("%s 体检未包含 uv 检查项: %+v", target, dr.Checks)
		}

		// 已安装 uv 时应返回 DoctorOK
		repOK := &EnvReport{
			Env:   env,
			Tools: []ToolInfo{{ID: "uv", Installed: true, InPath: true, Version: "0.6.10"}},
		}
		drOK := RunQuickstartDoctor(context.Background(), target, env, repOK, false)
		foundOK := false
		for _, chk := range drOK.Checks {
			if chk.ID == "uv" && chk.Severity == DoctorOK {
				foundOK = true
			}
		}
		if !foundOK {
			t.Fatalf("%s 已安装 uv 时应返回 DoctorOK: %+v", target, drOK.Checks)
		}
	}
}
