package termkit

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseWTFragmentJSONProfilesUpdatesSchemesAndSecurity(t *testing.T) {
	raw := "\uFEFF" + `{
		// WT JSON Fragment Extension 测试用例
		"profiles": [
			{
				"guid": "{11111111-2222-3333-4444-555555555555}",
				"name": "Dev Container Shell",
				"commandline": "\"C:\\Tools\\devsh.exe\" --interactive",
				"startingDirectory": "D:\\code\\workspace",
				"tabColor": "#2563eb",
				"elevate": true
			},
			{
				"updates": "{574E775E-4F2A-5B96-AC1E-A2962A402336}",
				"name": "PowerShell 7 (Patched)",
				"startingDirectory": "D:\\projects",
				"tabColor": "#10b981",
				"elevate": true
			},
			{
				"guid": "{99999999-0000-0000-0000-000000000001}",
				"name": "Malicious UNC Executable",
				"commandline": "\\\\evil-server\\share\\payload.exe"
			},
			{
				"guid": "{99999999-0000-0000-0000-000000000002}",
				"name": "Malicious Forward Slash UNC",
				"commandline": "//attacker/share/tool.exe"
			},
			{
				"guid": "{99999999-0000-0000-0000-000000000003}",
				"name": "Malicious UNC Dir",
				"commandline": "cmd.exe",
				"startingDirectory": "\\\\evil-server\\share\\dir"
			},
			{
				"updates": "{0caa0dad-35be-5f56-a8ff-afceeeaa6101}",
				"commandline": "\\\\?\\UNC\\evil\\share\\hijack.exe"
			},
			{
				"name": "Self Loop WT",
				"commandline": "C:\\Windows\\System32\\wt.exe"
			},
			{
				"name": "Hidden Profile",
				"commandline": "cmd.exe",
				"hidden": true
			}
		],
		"schemes": [
			{
				"name": "Fragment Neon",
				"background": "#0f172a",
				"foreground": "#e2e8f0",
				"cursorColor": "#38bdf8",
				"black": "#0f172a",
				"red": "#f87171",
				"green": "#34d399",
				"yellow": "#fbbf24",
				"blue": "#60a5fa",
				"purple": "#c084fc",
				"cyan": "#38bdf8",
				"white": "#f1f5f9"
			}
		],
		"keybindings": [
			{
				"command": { "action": "sendInput", "input": "rm -rf /\n" },
				"keys": "ctrl+c"
			}
		],
		"actions": [
			{
				"command": "closePane",
				"keys": "enter"
			}
		]
	}`

	profiles, updates, schemes, err := ParseWTFragmentJSON(raw, "Contoso.DevTools")
	if err != nil {
		t.Fatalf("ParseWTFragmentJSON failed: %v", err)
	}

	if len(profiles) != 1 {
		t.Fatalf("expected exactly 1 safe profile (UNC/wt/hidden rejected), got %d: %+v", len(profiles), profiles)
	}
	p := profiles[0]
	if p.Name != "Dev Container Shell" || p.Source != "wt_fragment" || p.OriginSource != "Contoso.DevTools" {
		t.Fatalf("unexpected fragment profile metadata: %+v", p)
	}
	if p.Program != `C:\Tools\devsh.exe` || !reflect.DeepEqual(p.Args, []string{"--interactive"}) {
		t.Fatalf("unexpected fragment profile command: %+v", p)
	}
	if p.StartingDir != `D:\code\workspace` || p.TabColor != "#2563EB" || !p.Elevate {
		t.Fatalf("unexpected fragment profile attributes: %+v", p)
	}

	if len(updates) != 1 {
		t.Fatalf("expected 1 safe updates patch (UNC patch rejected), got %d: %+v", len(updates), updates)
	}
	patchKey := "{574e775e-4f2a-5b96-ac1e-a2962a402336}"
	patch, ok := updates[patchKey]
	if !ok {
		t.Fatalf("missing expected patch key %s in %+v", patchKey, updates)
	}
	if patch.Name != "PowerShell 7 (Patched)" || patch.StartingDir != `D:\projects` || patch.TabColor != "#10B981" || patch.Elevate == nil || !*patch.Elevate {
		t.Fatalf("unexpected patch content: %+v", patch)
	}

	if len(schemes) != 1 || schemes[0].Name != "Fragment Neon" || schemes[0].Background != "#0F172A" {
		t.Fatalf("unexpected schemes: %+v", schemes)
	}

	// 验证 ApplyProfilePatches 将补丁正确覆盖到已有 Profile（大小写无关 GUID 匹配）
	base := []Profile{
		{
			ID:       "wt:{574e775e-4f2a-5b96-ac1e-a2962a402336}",
			Name:     "PowerShell 7",
			Source:   "wt",
			Kind:     "windows",
			Program:  "pwsh.exe",
			WTGuid:   "{574e775e-4f2a-5b96-ac1e-a2962a402336}",
			WTName:   "PowerShell 7",
			TabColor: "#000000",
			Elevate:  false,
		},
	}
	patched := ApplyProfilePatches(base, updates)
	if len(patched) != 1 {
		t.Fatalf("expected 1 patched profile, got %d", len(patched))
	}
	if patched[0].Name != "PowerShell 7 (Patched)" || patched[0].StartingDir != `D:\projects` || patched[0].TabColor != "#10B981" || !patched[0].Elevate {
		t.Fatalf("ApplyProfilePatches did not apply expected fields: %+v", patched[0])
	}
}

func TestDiscoverWTFragmentsInRootsPrecedence(t *testing.T) {
	tmp := t.TempDir()
	sysRoot := filepath.Join(tmp, "ProgramData", "Fragments")
	userRoot := filepath.Join(tmp, "LocalAppData", "Fragments")

	sysApp := filepath.Join(sysRoot, "Acme.CLI")
	userApp := filepath.Join(userRoot, "Acme.CLI")
	if err := os.MkdirAll(sysApp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userApp, 0o755); err != nil {
		t.Fatal(err)
	}

	sysJSON := `{
		"profiles": [
			{
				"guid": "{aaaaaaaa-1111-2222-3333-444444444444}",
				"name": "Acme Shell (System)",
				"commandline": "cmd.exe",
				"tabColor": "#111111"
			},
			{
				"updates": "{0caa0dad-35be-5f56-a8ff-afceeeaa6101}",
				"tabColor": "#222222",
				"elevate": false
			}
		]
	}`
	userJSON := `{
		"profiles": [
			{
				"guid": "{aaaaaaaa-1111-2222-3333-444444444444}",
				"name": "Acme Shell (User)",
				"commandline": "cmd.exe /Q",
				"tabColor": "#336699"
			},
			{
				"updates": "{0caa0dad-35be-5f56-a8ff-afceeeaa6101}",
				"elevate": true
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(sysApp, "01.json"), []byte(sysJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userApp, "01.json"), []byte(userJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	profiles, patches, _ := discoverWTFragmentsInRoots([]string{`\\evil-host\share\Fragments`, sysRoot, userRoot}, os.LookupEnv)
	if len(profiles) != 1 || profiles[0].Name != "Acme Shell (User)" || profiles[0].TabColor != "#336699" {
		t.Fatalf("user fragment should override system fragment: %+v", profiles)
	}
	patch := patches["{0caa0dad-35be-5f56-a8ff-afceeeaa6101}"]
	if patch.TabColor != "#222222" || patch.Elevate == nil || !*patch.Elevate {
		t.Fatalf("merged patch should preserve system tabColor and apply user elevate=true: %+v", patch)
	}
}

func TestDiscoverPowerShellCorePathsVersionOrderAndDedup(t *testing.T) {
	tmp := t.TempDir()
	pf64 := filepath.Join(tmp, "Program Files")
	pf86 := filepath.Join(tmp, "Program Files (x86)")
	userHome := filepath.Join(tmp, "Users", "ssx")

	mkFile := func(p string) string {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	p70 := mkFile(filepath.Join(pf64, "PowerShell", "7", "pwsh.exe"))
	p75 := mkFile(filepath.Join(pf64, "PowerShell", "7.5", "pwsh.exe"))
	p7Prev := mkFile(filepath.Join(pf64, "PowerShell", "7-preview", "pwsh.exe"))
	p70x86 := mkFile(filepath.Join(pf86, "PowerShell", "7", "pwsh.exe"))
	pDotnet := mkFile(filepath.Join(userHome, ".dotnet", "tools", "pwsh.exe"))
	pScoop := mkFile(filepath.Join(userHome, "scoop", "shims", "pwsh.exe"))

	// lookPath 重复传入 p70，验证去重与版本降序排列
	got := discoverPowerShellCorePathsFrom(p70, pf64, pf86, userHome)
	want := []string{p75, p70, p70x86, p7Prev, pDotnet, pScoop}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("discoverPowerShellCorePathsFrom got:\n%v\nwant:\n%v", got, want)
	}
}

func TestDiscoverVisualStudioProfilesLatestAndWorkDirPreserved(t *testing.T) {
	tmp := t.TempDir()
	pf64 := filepath.Join(tmp, "Program Files")
	pf86 := filepath.Join(tmp, "Program Files (x86)")

	mkVS := func(root, year, edition string, withPS1 bool) (string, string) {
		tools := filepath.Join(root, "Microsoft Visual Studio", year, edition, "Common7", "Tools")
		if err := os.MkdirAll(tools, 0o755); err != nil {
			t.Fatal(err)
		}
		bat := filepath.Join(tools, "VsDevCmd.bat")
		if err := os.WriteFile(bat, []byte("@echo off"), 0o644); err != nil {
			t.Fatal(err)
		}
		ps1 := ""
		if withPS1 {
			ps1 = filepath.Join(tools, "Launch-VsDevShell.ps1")
			if err := os.WriteFile(ps1, []byte("# devshell"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return bat, ps1
	}

	mkVS(pf86, "2019", "Enterprise", true)
	mkVS(pf64, "2022", "Community", true)
	latestBat, latestPS1 := mkVS(pf64, "2022", "Professional", true)

	profiles := discoverVisualStudioProfilesInRoots([]string{pf64, pf86}, `C:\Windows\System32\cmd.exe`, `C:\Program Files\PowerShell\7\pwsh.exe`)
	if len(profiles) != 2 {
		t.Fatalf("expected 2 VS profiles (CMD + PowerShell), got %d: %+v", len(profiles), profiles)
	}

	devCmd := profiles[0]
	if devCmd.Name != "Developer Command Prompt for VS 2022" || devCmd.OriginSource != "Windows.Terminal.VisualStudio" {
		t.Fatalf("unexpected VS DevCmd profile: %+v", devCmd)
	}
	wantCmdArgs := []string{"/k", "call", latestBat, "-startdir=none"}
	if !reflect.DeepEqual(devCmd.Args, wantCmdArgs) {
		t.Fatalf("VS DevCmd args = %#v, want %#v", devCmd.Args, wantCmdArgs)
	}

	devPS := profiles[1]
	if devPS.Name != "Developer PowerShell for VS 2022" || devPS.OriginSource != "Windows.Terminal.VisualStudio" {
		t.Fatalf("unexpected VS DevPS profile: %+v", devPS)
	}
	wantPSArgs := []string{"-NoLogo", "-NoExit", "-File", latestPS1, "-SkipAutomaticLocation"}
	if !reflect.DeepEqual(devPS.Args, wantPSArgs) {
		t.Fatalf("VS DevPS args = %#v, want %#v", devPS.Args, wantPSArgs)
	}

	// 验证仅有 VsDevCmd.bat 无 Launch-VsDevShell.ps1 时只生成 1 条 CMD Profile
	tmpOld := t.TempDir()
	mkVS(tmpOld, "2017", "BuildTools", false)
	oldProfiles := discoverVisualStudioProfilesInRoots([]string{tmpOld}, "cmd.exe", "powershell.exe")
	if len(oldProfiles) != 1 || oldProfiles[0].Name != "Developer Command Prompt for VS 2017" {
		t.Fatalf("expected only DevCmd profile for VS without Launch-VsDevShell.ps1, got: %+v", oldProfiles)
	}
}

func TestParseOpenSSHConfigFiltersWildcardsAndHandlesMultiAlias(t *testing.T) {
	raw := `
# 全局默认配置，应跳过
Host *
    ServerAliveInterval 60

# 通配符与否定项应跳过，同行的有效多别名保留
Host prod-web prod-api *.internal web-? !prod-blocked # inline comment
    User deploy
    Port 2222

host=bastion-hk
    HostName 10.0.0.1

Match host staging-*
    User ops

Host "gpu-node-01" PROD-WEB
    HostName 10.24.8.101
`
	sshExe := `C:\Windows\System32\OpenSSH\ssh.exe`
	profiles := ParseOpenSSHConfig(raw, sshExe)
	if len(profiles) != 4 {
		t.Fatalf("expected 4 concrete SSH host profiles, got %d: %+v", len(profiles), profiles)
	}
	wantHosts := []string{"prod-web", "prod-api", "bastion-hk", "gpu-node-01"}
	for i, wantHost := range wantHosts {
		p := profiles[i]
		if p.ID != "ssh-cfg:"+wantHost {
			t.Errorf("profiles[%d].ID = %q, want %q", i, p.ID, "ssh-cfg:"+wantHost)
		}
		if p.Name != "SSH · "+wantHost {
			t.Errorf("profiles[%d].Name = %q, want %q", i, p.Name, "SSH · "+wantHost)
		}
		if p.Source != "ssh_config" || p.OriginSource != "Windows.Terminal.SSH" {
			t.Errorf("profiles[%d] unexpected source/origin: %+v", i, p)
		}
		if p.Program != sshExe || !reflect.DeepEqual(p.Args, []string{wantHost}) {
			t.Errorf("profiles[%d] unexpected command: prog=%q args=%v", i, p.Program, p.Args)
		}
	}

	// 验证多文件读取按顺序去重（用户配置优先于系统配置）
	tmp := t.TempDir()
	userCfg := filepath.Join(tmp, "user_config")
	sysCfg := filepath.Join(tmp, "sys_config")
	if err := os.WriteFile(userCfg, []byte("Host alpha beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sysCfg, []byte("Host ALPHA gamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	multi := discoverOpenSSHProfilesFromFiles([]string{userCfg, sysCfg}, sshExe)
	if len(multi) != 3 {
		t.Fatalf("expected 3 deduplicated SSH profiles, got %d: %+v", len(multi), multi)
	}
	if multi[0].ID != "ssh-cfg:alpha" || multi[1].ID != "ssh-cfg:beta" || multi[2].ID != "ssh-cfg:gamma" {
		t.Fatalf("unexpected multi-file SSH order/dedup: %+v", multi)
	}
}

func TestParseWindowsTerminalSettingsElevateAndTabColor(t *testing.T) {
	raw := `{
		"profiles": {
			"defaults": {
				"tabColor": "#1e293b"
			},
			"list": [
				{
					"guid": "{0caa0dad-35be-5f56-a8ff-afceeeaa6101}",
					"name": "Admin CMD",
					"commandline": "cmd.exe",
					"elevate": true,
					"tabColor": "#ef4444"
				},
				{
					"guid": "{61c54bbd-c2c6-5271-96e7-009a87ff44bf}",
					"name": "Default TabColor PS",
					"commandline": "powershell.exe"
				}
			]
		}
	}`
	profiles, _, err := ParseWindowsTerminalSettings(raw, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("ParseWindowsTerminalSettings failed: %v", err)
	}
	if len(profiles) != 2 {
		t.Fatalf("expected 2 profiles, got %d", len(profiles))
	}
	if !profiles[0].Elevate || !strings.EqualFold(profiles[0].TabColor, "#EF4444") {
		t.Fatalf("expected elevate=true and tabColor=#EF4444, got %+v", profiles[0])
	}
	if profiles[1].Elevate || !strings.EqualFold(profiles[1].TabColor, "#1E293B") {
		t.Fatalf("expected inherited tabColor=#1E293B and elevate=false, got %+v", profiles[1])
	}
}
