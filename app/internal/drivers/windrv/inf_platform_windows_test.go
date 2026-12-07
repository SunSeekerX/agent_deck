//go:build windows

package windrv

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"testing"
)

func TestApplicableInfMetadataUsesNativePlatform(t *testing.T) {
	t.Parallel()
	const id = `PCI\VEN_1234&DEV_5678`
	build := windows.RtlGetVersion().BuildNumber
	cases := []struct {
		name, manufacturer, sections string
		want                         bool
	}{
		{"amd64", "Models,NTamd64", "[Models.NTamd64]\nDevice=Install," + id, true},
		{"x86", "Models,NTx86", "[Models.NTx86]\nDevice=Install," + id, false},
		{"arm64", "Models,NTarm64", "[Models.NTarm64]\nDevice=Install," + id, false},
		{"future_build", fmt.Sprintf("Models,NTamd64.10.0...%d", build+100000), fmt.Sprintf("[Models.NTamd64.10.0...%d]\nDevice=Install,%s", build+100000, id), false},
		{"new_section_replaces_older", "Models,NTamd64,NTamd64.10.0", "[Models.NTamd64]\nDevice=Install," + id + "\n[Models.NTamd64.10.0]\nDevice=Install,PCI\\VEN_1234&DEV_9999", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "device.inf")
			content := "[Version]\nSignature=\"$Windows NT$\"\nClass=System\nClassGuid={4d36e97d-e325-11ce-bfc1-08002be10318}\nProvider=Acme\nDriverVer=01/01/2026,1.0.0.0\nCatalogFile.NTx86=x86.cat\nCatalogFile.NTamd64=amd64.cat\n[Manufacturer]\nAcme=" + tc.manufacturer + "\n" + tc.sections + "\n"
			if err := os.WriteFile(p, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			meta, err := LoadApplicableInfMetadata(p)
			got := err == nil && meta.MatchesAnyHardwareID([]string{id})
			if got != tc.want {
				t.Fatalf("matches=%v want=%v err=%v metadata=%+v", got, tc.want, err, meta)
			}
			if tc.want {
				cats := meta.DeclaredCatalogFiles()
				if len(cats) != 1 || cats[0] != "amd64.cat" {
					t.Fatalf("wrong platform catalog: %v", cats)
				}
			}
		})
	}
}
