package envscan

import "testing"

func TestToWSLUnixPath(t *testing.T) {
	distro, unixPath, ok := ToWSLUnixPath(`\\wsl.localhost\Ubuntu\home\ssx\.claude\settings.json`)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if distro != "Ubuntu" || unixPath != "/home/ssx/.claude/settings.json" {
		t.Fatalf("got distro=%q unix=%q", distro, unixPath)
	}
	if !IsWSLPath(`\\wsl$\Debian\root\.codex`) {
		t.Fatal("expected IsWSLPath=true for wsl$ path")
	}
	if IsWSLPath(`C:\Users\ssx\.claude`) {
		t.Fatal("expected IsWSLPath=false for local Windows path")
	}
}

func TestDiscoverPrimaryEnvironment(t *testing.T) {
	envs := Discover(false)
	if len(envs) == 0 || !envs[0].IsPrimary || envs[0].HomeDir == "" {
		t.Fatalf("unexpected primary environments: %+v", envs)
	}
	if envs[0].OSFamily == "" {
		t.Fatalf("expected OSFamily detected on primary env: %+v", envs[0])
	}
}

func TestParseOSReleaseAndResolveOSInfo(t *testing.T) {
	rel := ParseOSRelease("ID=ubuntu\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n")
	fam, ver := ResolveOSInfo(KindWSL, "Ubuntu", "", "", rel)
	if fam != "ubuntu" || ver != "24.04" {
		t.Fatalf("expected ubuntu/24.04, got %s/%s", fam, ver)
	}

	cases := []struct {
		distro  string
		wantFam string
		wantVer string
	}{
		{"Ubuntu-22.04", "ubuntu", "22.04"},
		{"Debian", "debian", ""},
		{"Arch", "arch", ""},
		{"kali-linux", "kali", ""},
		{"openSUSE-Tumbleweed", "opensuse", "Tumbleweed"},
		{"Fedora-41", "fedora", "41"},
		{"Alpine", "alpine", ""},
		{"NixOS", "nixos", ""},
		{"Rocky-9", "rocky", "9"},
		{"AlmaLinux-9", "almalinux", "9"},
		{"OracleLinux_9_1", "redhat", "9"},
		{"Gentoo", "gentoo", ""},
		{"CustomWSL", "linux", ""},
	}
	for _, tc := range cases {
		f, v := ResolveOSInfo(KindWSL, tc.distro, "wsl:"+tc.distro+":ssx", "", OSReleaseInfo{})
		if f != tc.wantFam || v != tc.wantVer {
			t.Errorf("distro %q: got (%q, %q), want (%q, %q)", tc.distro, f, v, tc.wantFam, tc.wantVer)
		}
	}
}

func TestTranslatePathForEnvCrossOSAndMultiWSL(t *testing.T) {
	t.Parallel()
	winEnv := Environment{ID: "windows", Kind: KindWindows, Label: "Windows"}
	wsl22 := Environment{ID: "wsl:Ubuntu-22.04:ssx", Kind: KindWSL, Distro: "Ubuntu-22.04", Label: "WSL (Ubuntu-22.04)"}
	wsl24 := Environment{ID: "wsl:Ubuntu-24.04:ssx", Kind: KindWSL, Distro: "Ubuntu-24.04", Label: "WSL (Ubuntu-24.04)"}

	cases := []struct {
		name    string
		raw     string
		target  Environment
		want    string
		wantErr bool
	}{
		{"win_drive_to_wsl24", `D:\code\ssx\agent_deck`, wsl24, "/mnt/d/code/ssx/agent_deck", false},
		{"win_drive_to_wsl22", `D:\code\ssx\agent_deck`, wsl22, "/mnt/d/code/ssx/agent_deck", false},
		{"wsl_mnt_to_win", "/mnt/d/code/ssx/agent_deck", winEnv, `D:\code\ssx\agent_deck`, false},
		{"wsl_unc_same_distro", `\\wsl.localhost\Ubuntu-24.04\home\ssx\proj`, wsl24, "/home/ssx/proj", false},
		{"wsl_unc_different_distro_rejected", `\\wsl.localhost\Ubuntu-22.04\home\ssx\proj`, wsl24, "", true},
		{"wsl_unc_to_win_kept", `\\wsl.localhost\Ubuntu-24.04\home\ssx\proj`, winEnv, `\\wsl.localhost\Ubuntu-24.04\home\ssx\proj`, false},
		{"wsl_unc_mnt_to_win_drive", `\\wsl.localhost\Ubuntu-24.04\mnt\d\code\ssx`, winEnv, `D:\code\ssx`, false},
		{"bare_unix_to_win_rejected", "/home/ssx/proj", winEnv, "", true},
		{"bare_unix_to_wsl", "/home/ssx/proj", wsl24, "/home/ssx/proj", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := TranslatePathForEnv(tc.raw, tc.target)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for raw=%q target=%s, got %q", tc.raw, tc.target.ID, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for raw=%q target=%s: %v", tc.raw, tc.target.ID, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCanonicalizeAndTranslatePathBetweenEnvs(t *testing.T) {
	t.Parallel()
	wsl22 := Environment{ID: "wsl:Ubuntu-22.04:ssx", Kind: KindWSL, Distro: "Ubuntu-22.04"}
	wsl24 := Environment{ID: "wsl:Ubuntu-24.04:ssx", Kind: KindWSL, Distro: "Ubuntu-24.04"}
	winEnv := Environment{ID: "windows", Kind: KindWindows}

	if got := CanonicalizeProjectPath("/home/ssx/proj", wsl22); got != `\\wsl.localhost\Ubuntu-22.04\home\ssx\proj` {
		t.Fatalf("CanonicalizeProjectPath = %q", got)
	}
	// Shared /mnt/d path stays cross-accessible between distros and Windows.
	if got, err := TranslatePathBetweenEnvs("/mnt/d/code/ssx/agent_deck", wsl22, wsl24); err != nil || got != "/mnt/d/code/ssx/agent_deck" {
		t.Fatalf("shared /mnt/d failed: got=%q err=%v", got, err)
	}
	if got, err := TranslatePathBetweenEnvs("/mnt/d/code/ssx/agent_deck", wsl22, winEnv); err != nil || got != `D:\code\ssx\agent_deck` {
		t.Fatalf("shared /mnt/d -> win failed: got=%q err=%v", got, err)
	}
	// Bare Linux home path on Ubuntu-22.04 MUST be rejected when targeting Ubuntu-24.04.
	if got, err := TranslatePathBetweenEnvs("/home/ssx/proj", wsl22, wsl24); err == nil {
		t.Fatalf("expected cross-distro bare Linux path rejection, got %q", got)
	}
	// Same distro succeeds cleanly.
	if got, err := TranslatePathBetweenEnvs("/home/ssx/proj", wsl22, wsl22); err != nil || got != "/home/ssx/proj" {
		t.Fatalf("same distro failed: got=%q err=%v", got, err)
	}
}
