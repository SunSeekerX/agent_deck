//go:build windows

package registry

import (
	envscan "agent_deck/internal/core/env"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityIDEProbePrefersIDEOverDesktopApp(t *testing.T) {
	cand, ok := desktopCandidatesByID["antigravity"]
	if !ok {
		t.Fatal("missing desktopCandidatesByID[antigravity]")
	}
	if len(cand.exeNames) != 1 || cand.exeNames[0] != "antigravity ide.exe" {
		t.Fatalf("antigravity exeNames should prioritize antigravity ide.exe first, got %v", cand.exeNames)
	}
	if len(cand.knownRelPaths) < 2 || !strings.Contains(strings.ToLower(cand.knownRelPaths[0]), "antigravity ide") {
		t.Fatalf("antigravity knownRelPaths should prioritize Antigravity IDE first, got %v", cand.knownRelPaths)
	}

	spec, ok := FindSpec("antigravity")
	if !ok {
		t.Fatal("missing antigravity spec")
	}
	if len(spec.ProcessNames) != 1 {
		t.Fatalf("unexpected process names: %v", spec.ProcessNames)
	}
	hasIDEProc := false
	for _, pn := range spec.ProcessNames {
		if strings.EqualFold(pn, "Antigravity IDE.exe") {
			hasIDEProc = true
			break
		}
	}
	if !hasIDEProc {
		t.Fatalf("antigravity spec.ProcessNames missing Antigravity IDE.exe: %v", spec.ProcessNames)
	}

	// Simulate both Desktop App and IDE installed under LOCALAPPDATA: IDE must win!
	tmpLocal := t.TempDir()
	desktopExe := filepath.Join(tmpLocal, "Programs", "Antigravity", "Antigravity.exe")
	ideExe := filepath.Join(tmpLocal, "Programs", "Antigravity IDE", "Antigravity IDE.exe")
	for _, p := range []string{desktopExe, ideExe} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("MZ"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOCALAPPDATA", tmpLocal)
	t.Setenv("ProgramFiles", tmpLocal)

	gotPath, gotName := probeDesktopAppExe("antigravity", nil, nil)
	if !strings.EqualFold(gotPath, ideExe) {
		t.Fatalf("probeDesktopAppExe(antigravity) = %q (%q), want IDE %q", gotPath, gotName, ideExe)
	}
	if err := os.Remove(ideExe); err != nil {
		t.Fatal(err)
	}
	snap := &installedDesktopSnapshot{byDisplayHint: map[string]string{"antigravity ide": desktopExe}}
	if path, _ := probeDesktopAppExe("antigravity", nil, snap); path != "" {
		t.Fatalf("desktop identified as IDE: %s", path)
	}
}

func TestAutoCompactShellValidationRequiresWSL(t *testing.T) {
	env := envscan.Environment{Kind: envscan.KindWSL, HomeDir: t.TempDir()}
	if err := validateWSLShellSyntaxPlatform(env, ".bashrc", "bad", "bad"); err == nil {
		t.Fatal("accepted missing WSL identity")
	}
}
