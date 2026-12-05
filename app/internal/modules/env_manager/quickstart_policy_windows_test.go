//go:build windows

package envmgr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestQuickstartFixPwshConfigPreparation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "powershell.config.json")
	old, out, existed, err := preparePwshPolicyConfig(p)
	if err != nil || existed || len(old) != 0 || ParsePwshConfigExecutionPolicy(out) != "RemoteSigned" {
		t.Fatalf("new config: %s %v %v", out, existed, err)
	}
	if _, e := os.Stat(p); !os.IsNotExist(e) {
		t.Fatal("preparation wrote a file")
	}
	body := `{"Microsoft.PowerShell:ExecutionPolicy":"Restricted","Unrelated":true}`
	if e := os.WriteFile(p, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	old, out, existed, err = preparePwshPolicyConfig(p)
	var obj map[string]any
	_ = json.Unmarshal(out, &obj)
	if err != nil || !existed || string(old) != body || obj["Unrelated"] != true || ParsePwshConfigExecutionPolicy(out) != "RemoteSigned" {
		t.Fatalf("existing config not preserved: %s %v", out, err)
	}
	if e := os.WriteFile(p, []byte(`{broken`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e := preparePwshPolicyConfig(p); e == nil {
		t.Fatal("corrupt config accepted")
	}
}
