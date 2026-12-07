//go:build windows

package wintweak

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	winreg "golang.org/x/sys/windows/registry"
)

func TestRegistryTreeNativeAndPowerShellRestoreRawValues(t *testing.T) {
	path := `Software\AgentDeckVerification_` + uuid.NewString()
	root, _, err := winreg.CreateKey(winreg.CURRENT_USER, path, winreg.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("temporary registry tree: HKCU\\%s", path)
	defer func() {
		if err := deleteKeyRecursive(winreg.CURRENT_USER, path); err != nil {
			t.Errorf("registry fixture cleanup failed: %v", err)
		}
	}()
	defer func() {
		if root != 0 {
			root.Close()
		}
	}()
	if err := root.SetQWordValue("large", 0xfedcba9876543210); err != nil {
		t.Fatal(err)
	}
	if err := root.SetStringsValue("multi", []string{"alpha", "beta"}); err != nil {
		t.Fatal(err)
	}
	if err := root.SetExpandStringValue("expand", `%USERPROFILE%\literal`); err != nil {
		t.Fatal(err)
	}
	child, _, err := winreg.CreateKey(root, `child\empty`, winreg.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	child.Close()
	backend := &windowsBackend{}
	tree, err := backend.ReadRegTree("HKCU", path)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := regTreeRestoreOps(tree)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	root = 0
	if err := deleteKeyRecursive(winreg.CURRENT_USER, path); err != nil {
		t.Fatal(err)
	}
	if err := backend.ApplyRegOps(ops); err != nil {
		t.Fatal(err)
	}
	check := func() {
		key, err := winreg.OpenKey(winreg.CURRENT_USER, path, winreg.READ)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		got, kind, err := key.GetIntegerValue("large")
		if err != nil || kind != winreg.QWORD || got != 0xfedcba9876543210 {
			t.Fatalf("QWORD roundtrip: %x type=%d err=%v", got, kind, err)
		}
		values, _, err := key.GetStringsValue("multi")
		if err != nil || len(values) != 2 || values[1] != "beta" {
			t.Fatalf("MULTI_SZ roundtrip: %v %v", values, err)
		}
		child, err := winreg.OpenKey(key, `child\empty`, winreg.READ)
		if err != nil {
			t.Fatal(err)
		}
		child.Close()
	}
	check()
	if err := backend.ApplyRegOps([]RegOp{{Root: "HKCU", Path: path, Name: "large", Kind: RegDWORD, DWORDValue: 7}}); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(t.TempDir(), "restore.ps1")
	resultPath := filepath.Join(filepath.Dir(scriptPath), "result.json")
	script := BuildElevatedScript(ops, nil, nil, SystemOverview{}, resultPath)
	if err := os.WriteFile(scriptPath, append([]byte{0xef, 0xbb, 0xbf}, []byte(script)...), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("PowerShell restore: %v %s", err, out)
	}
	rawResult, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(rawResult), "\ufeff")), &result); err != nil || !result.OK {
		t.Fatalf("PowerShell restore result: %+v %v", result, err)
	}
	check()
	for _, key := range tree.Keys {
		for _, value := range key.Values {
			if value.Name == "large" && binary.LittleEndian.Uint64(value.BinaryValue) != 0xfedcba9876543210 {
				t.Fatal("raw snapshot data was mutated")
			}
		}
	}
}
