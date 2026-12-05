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
