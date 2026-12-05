//go:build windows

package updater

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func audit4WriteZip(t *testing.T, root string, payload []byte) string {
	t.Helper()
	path := filepath.Join(root, "update.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("AgentDeck/agent_deck.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(payload); err != nil {
		t.Fatal(err)
	}
	w, err = z.Create("AgentDeck/resources/new_asset.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("new resource")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func audit4SkipOldPID(t *testing.T, script string) string {
	t.Helper()
	raw, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(raw), "$oldPid = "+strconv.Itoa(os.Getpid()), "$oldPid = -1", 1)
}

func TestAudit4RollbackFailurePreservesOriginalBackup(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(appDir, "agent_deck.exe")
	old := []byte("ORIGINAL_BINARY")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatal(err)
	}
	zipPath := audit4WriteZip(t, root, []byte("BAD_NEW_BINARY"))
	stage := filepath.Join(root, "stage")
	script, err := PrepareApplyScriptWithArgs("portable_zip", zipPath, target, stage, nil)
	if err != nil {
		t.Fatal(err)
	}
	patched := audit4SkipOldPID(t, script)
	// 用真实文件占用阻止旧文件移回目标，验证失败时保留备份而不是清理它。
	patched = strings.Replace(patched, "$null = Start-TargetProcess", `$lock = [IO.File]::Open($targetExe, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::None)
    throw 'AUDIT4_LAUNCH_FAILURE'`, 1)
	if err = os.WriteFile(script, []byte(patched), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected launch and rollback failure: %s", out)
	}
	backups, err := filepath.Glob(filepath.Join(appDir, ".upgrade_rollback_*", "agent_deck.exe"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected preserved original backup: %v, %v", backups, err)
	}
	got, err := os.ReadFile(backups[0])
	if err != nil || !bytes.Equal(got, old) {
		t.Fatalf("original backup damaged: %q, %v", got, err)
	}
	log, err := os.ReadFile(filepath.Join(stage, "upgrade_error.log"))
	if err != nil || !strings.Contains(string(log), "AUDIT4_LAUNCH_FAILURE") || !strings.Contains(string(log), "Rollback incomplete") {
		t.Fatalf("missing failure details: %s, %v", log, err)
	}
	if _, err := os.Stat(filepath.Join(appDir, "resources")); !os.IsNotExist(err) {
		t.Fatalf("new-only resources survived failed upgrade: %v", err)
	}
}

func TestAudit4RestartRetainsWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "probe.go")
	code := `package main
import("encoding/json";"os";"path/filepath")
func main(){if len(os.Args)>1 && os.Args[1]=="/S" {return};cwd,_:=os.Getwd();data,_:=filepath.Abs(".");cfg,_:=filepath.Abs("config/custom.toml");env,_:=filepath.Abs(os.Getenv("AGENT_DECK_HOME"));b,_:=json.Marshal(map[string]any{"cwd":cwd,"data":data,"config":cfg,"env":env,"args":os.Args[1:]});os.WriteFile(os.Getenv("AUDIT4_REPORT"),b,0600)}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "probe.exe")
	build := exec.Command("go", "build", "-o", exe, src)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build probe: %v %s", err, out)
	}
	payload, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"portable_zip", "installer"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			originalDir := filepath.Join(dir, "原始 工作目录")
			appDir := filepath.Join(dir, "app")
			for _, path := range []string{originalDir, appDir} {
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(originalDir)
			report := filepath.Join(dir, "report.json")
			t.Setenv("AUDIT4_REPORT", report)
			t.Setenv("AGENT_DECK_HOME", "relative_data")
			target := filepath.Join(appDir, "agent_deck.exe")
			if err := os.WriteFile(target, payload, 0o755); err != nil {
				t.Fatal(err)
			}
			download := exe
			if kind == "portable_zip" {
				download = audit4WriteZip(t, dir, payload)
			}
			args := []string{"--data-dir", ".", "--config", "config/custom.toml", "--lang", "zh-Hans"}
			script, err := PrepareApplyScriptWithArgs(kind, download, target, filepath.Join(dir, "stage"), args)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, []byte(audit4SkipOldPID(t, script)), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
			cmd.Dir = appDir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("apply: %v %s", err, out)
			}
			var raw []byte
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
				raw, err = os.ReadFile(report)
				if err == nil && json.Valid(raw) {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			var got struct {
				Cwd, Data, Config, Env string
				Args                   []string
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("read report: %v %s", err, raw)
			}
			if got.Cwd != originalDir || got.Data != originalDir || got.Config != filepath.Join(originalDir, "config", "custom.toml") || got.Env != filepath.Join(originalDir, "relative_data") || strings.Join(got.Args, "|") != strings.Join(args, "|") {
				t.Fatalf("restart changed path semantics: %+v (expected cwd %s)", got, originalDir)
			}
		})
	}
}
