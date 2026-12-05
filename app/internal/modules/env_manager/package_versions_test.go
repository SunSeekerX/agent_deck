package envmgr

import "testing"

func TestUIRoundVersionOrdering(t *testing.T) {
	if got := parseNpmLatestVersion("pnpm warn \"obsolete\" option\n\"2.0.0\"\n"); got != "2.0.0" {
		t.Fatalf("CLI warning parsed as a version: %q", got)
	}
	if got := parseNpmLatestVersion(`"not a version"`); got != "" {
		t.Fatal("invalid metadata marked as checked")
	}
	for _, tc := range []struct {
		current, latest string
		want            bool
	}{
		{"1.0.0-9", "1.0.0-1a", true}, {"1.0.0-1a", "1.0.0-9", false},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", true}, {"1.0.0+1", "1.0.0+2", false},
		{"2026.11.10", "2026.12.2", true}, {"2.0.0", "1.0.0", false},
		{"garbage", "1.0.0", false}, {"1.0.0-A", "1.0.0-a", true},
	} {
		if got := IsVersionOutdated(tc.current, tc.latest); got != tc.want {
			t.Errorf("SemVer %q -> %q = %v", tc.current, tc.latest, got)
		}
	}
	ordered := []string{"1.dev0", "1.0.dev456", "1.0a1", "1.0a2.dev456", "1.0a12.dev456", "1.0a12", "1.0b1.dev456", "1.0b2", "1.0b2.post345.dev456", "1.0b2.post345", "1.0rc1.dev456", "1.0rc1", "1.0", "1.0+abc.5", "1.0+abc.7", "1.0+5", "1.0.post456.dev34", "1.0.post456", "1.0.15", "1.1.dev1", "1!0.1"}
	for i, a := range ordered {
		for j, b := range ordered {
			for _, manager := range []string{"pip", "uv_tool"} {
				if got := IsPackageVersionOutdated(manager, a, b); got != (i < j) {
					t.Fatalf("%s %q -> %q = %v; want %v", manager, a, b, got, i < j)
				}
			}
		}
	}
	for _, pair := range [][2]string{{"1.0", "1.0.0"}, {"v1.0RC1", "1.0-preview1"}, {"1.0-2", "1.0.post2"}, {"1.0+ABC_01", "1.0+abc.1"}} {
		if n, ok := comparePythonVersions(pair[0], pair[1]); !ok || n != 0 {
			t.Errorf("PEP440 aliases differ: %v, cmp=%d valid=%v", pair, n, ok)
		}
	}
}
