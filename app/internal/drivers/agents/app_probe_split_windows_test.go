//go:build windows

package registry

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestConfirmedDesktopPathRequiresGUISubsystem(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "Programs", "OpenCode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		subsystem uint16
		validPE   bool
		want      bool
	}{
		{"gui.exe", 2, true, true},
		{"console.exe", 3, true, false},
		{"unknown.exe", 0, false, false},
	} {
		data := make([]byte, 160)
		if tc.validPE {
			copy(data, "MZ")
			binary.LittleEndian.PutUint32(data[60:64], 64)
			copy(data[64:], "PE\x00\x00")
			binary.LittleEndian.PutUint16(data[84:86], 72)
			binary.LittleEndian.PutUint16(data[88:90], 0x20b)
			binary.LittleEndian.PutUint16(data[156:158], tc.subsystem)
		}
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := isConfirmedDesktopPath(path); got != tc.want {
			t.Fatalf("%s confirmed GUI = %v, want %v", tc.name, got, tc.want)
		}
	}
	if isConfirmedDesktopPath(filepath.Join(dir, "unreadable.exe")) {
		t.Fatal("unreadable executable must never be eligible for desktop restart")
	}
}

func TestProbeDesktopAppVersionPrefersProductIDEVersion(t *testing.T) {
	t.Parallel()

	// 1. Antigravity IDE: product.json 含 ideVersion=1.20.5 与 VS Code 底座 version=1.107.0
	agyDir := t.TempDir()
	agyAppDir := filepath.Join(agyDir, "resources", "app")
	if err := os.MkdirAll(agyAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyAppDir, "product.json"), []byte(`{"version":"1.107.0","ideVersion":"1.20.5"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyAppDir, "package.json"), []byte(`{"version":"1.107.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := probeDesktopAppVersionFromFiles(filepath.Join(agyDir, "Antigravity.exe")); got != "1.20.5" {
		t.Fatalf("Antigravity IDE version = %q, want 1.20.5 (must prefer product.json ideVersion over VS Code base 1.107.0)", got)
	}

	// 2. Kiro IDE: product.json 含 version=1.6.8（无 ideVersion），package.json 为 1.102.0
	kiroDir := t.TempDir()
	kiroAppDir := filepath.Join(kiroDir, "resources", "app")
	if err := os.MkdirAll(kiroAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kiroAppDir, "product.json"), []byte(`{"version":"1.6.8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kiroAppDir, "package.json"), []byte(`{"version":"1.102.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := probeDesktopAppVersionFromFiles(filepath.Join(kiroDir, "Kiro.exe")); got != "1.6.8" {
		t.Fatalf("Kiro IDE version = %q, want 1.6.8 (must prefer product.json version over package.json)", got)
	}

	// 3. 仅有 package.json 的普通 Electron 应用 -> 正常回退 package.json
	elecDir := t.TempDir()
	elecAppDir := filepath.Join(elecDir, "resources", "app")
	if err := os.MkdirAll(elecAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elecAppDir, "package.json"), []byte(`{"version":"2.4.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := probeDesktopAppVersionFromFiles(filepath.Join(elecDir, "Electron.exe")); got != "2.4.1" {
		t.Fatalf("fallback Electron package.json version = %q, want 2.4.1", got)
	}
}
