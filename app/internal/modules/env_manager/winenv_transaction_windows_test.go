//go:build windows

package envmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	winreg "golang.org/x/sys/windows/registry"
)

func isolatedEnvRegistry(t *testing.T) (string, winreg.Key) {
	t.Helper()
	path := fmt.Sprintf(`Software\AgentDeckEnvTest_%d_%d`, os.Getpid(), time.Now().UnixNano())
	key, _, err := winreg.CreateKey(winreg.CURRENT_USER, path, winreg.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = key.Close()
		if err := winreg.DeleteKey(winreg.CURRENT_USER, path); err != nil {
			t.Errorf("remove owned test key: %v", err)
		}
	})
	for _, name := range []string{"First", "Second"} {
		if err := key.SetStringValue(name, "original"); err != nil {
			t.Fatal(err)
		}
	}
	return path, key
}

func envTransactionChanges() []EnvVarChange {
	var changes []EnvVarChange
	for _, name := range []string{"First", "Second"} {
		changes = append(changes, EnvVarChange{Scope: ScopeUser, Name: name, Value: "updated", RegType: "REG_SZ",
			Expected: &EnvSnapshotVarState{Scope: ScopeUser, Name: name, Existed: true, Value: "original", RegType: "REG_SZ"}})
	}
	return changes
}

func assertEnvRegistryValue(t *testing.T, key winreg.Key, name, want string) {
	t.Helper()
	value, _, err := key.GetStringValue(name)
	if err != nil || value != want {
		t.Fatalf("%s=%q, want %q, error=%v", name, value, want, err)
	}
}

func TestEnvRegistryTransactionAtomicityAndConflicts(t *testing.T) {
	t.Run("commit", func(t *testing.T) {
		path, key := isolatedEnvRegistry(t)
		if err := applyRegEnvChangesDirect(winreg.CURRENT_USER, path, envTransactionChanges()); err != nil {
			t.Fatal(err)
		}
		assertEnvRegistryValue(t, key, "First", "updated")
		assertEnvRegistryValue(t, key, "Second", "updated")
	})
	t.Run("conflict_preserves_other_writer", func(t *testing.T) {
		path, key := isolatedEnvRegistry(t)
		if err := key.SetStringValue("Second", "external"); err != nil {
			t.Fatal(err)
		}
		if err := applyRegEnvChangesDirect(winreg.CURRENT_USER, path, envTransactionChanges()); !errors.Is(err, ErrEnvChanged) {
			t.Fatalf("expected conflict, got %v", err)
		}
		assertEnvRegistryValue(t, key, "First", "original")
		assertEnvRegistryValue(t, key, "Second", "external")
	})
	t.Run("unexpanded_path_value", func(t *testing.T) {
		path, key := isolatedEnvRegistry(t)
		changes := envTransactionChanges()
		if err := key.SetExpandStringValue("First", `%TEMP%\old`); err != nil {
			t.Fatal(err)
		}
		changes[0].Expected.Value, changes[0].Expected.RegType = `%TEMP%\old`, "REG_EXPAND_SZ"
		changes[0].Value, changes[0].RegType = `%TEMP%\new`, "REG_EXPAND_SZ"
		if err := applyRegEnvChangesDirect(winreg.CURRENT_USER, path, changes); err != nil {
			t.Fatal(err)
		}
		value, kind, err := key.GetStringValue("First")
		if err != nil || value != `%TEMP%\new` || kind != winreg.EXPAND_SZ {
			t.Fatalf("expanded registry value changed: %q kind=%d err=%v", value, kind, err)
		}
	})
	t.Run("second_write_failure_rolls_back_first", func(t *testing.T) {
		path, key := isolatedEnvRegistry(t)
		changes := envTransactionChanges()
		changes[1].Value = "invalid\x00value"
		if err := applyRegEnvChangesDirect(winreg.CURRENT_USER, path, changes); !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("expected injected second write failure, got %v", err)
		}
		assertEnvRegistryValue(t, key, "First", "original")
		assertEnvRegistryValue(t, key, "Second", "original")
	})
	t.Run("concurrent_nontransactional_writer", func(t *testing.T) {
		path, key := isolatedEnvRegistry(t)
		done := make(chan error, 1)
		var otherErr error
		finished := false
		started := false
		txErr := withEnvRegistryTransaction(winreg.CURRENT_USER, path, func(txKey winreg.Key) error {
			if err := txKey.SetStringValue("First", "updated"); err != nil {
				return err
			}
			started = true
			go func() { done <- key.SetStringValue("First", "external") }()
			select {
			case otherErr = <-done:
				finished = true
			case <-time.After(40 * time.Millisecond):
			}
			return nil
		})
		if !started {
			t.Fatalf("transaction setup failed: %v", txErr)
		}
		if !finished {
			select {
			case otherErr = <-done:
			case <-time.After(12 * time.Second):
				t.Fatal("concurrent writer did not exit")
			}
		}
		if otherErr == nil {
			assertEnvRegistryValue(t, key, "First", "external")
		} else if txErr != nil {
			t.Fatalf("both writers failed: transaction=%v other=%v", txErr, otherErr)
		}
	})
}

func TestEnvElevatedScriptTransaction(t *testing.T) {
	for _, scenario := range []string{"commit", "expand", "conflict", "second_write_failure"} {
		t.Run(scenario, func(t *testing.T) {
			path, key := isolatedEnvRegistry(t)
			changes := envTransactionChanges()
			if scenario == "expand" {
				if err := key.SetExpandStringValue("First", `%TEMP%\old`); err != nil {
					t.Fatal(err)
				}
				changes[0].Expected.Value, changes[0].Expected.RegType = `%TEMP%\old`, "REG_EXPAND_SZ"
				changes[0].Value, changes[0].RegType = `%TEMP%\new`, "REG_EXPAND_SZ"
			}
			if scenario == "conflict" {
				if err := key.SetStringValue("Second", "external"); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "second_write_failure" {
				changes[1].RegType = "invalid"
			}
			dir := t.TempDir()
			payload, result, script := filepath.Join(dir, "changes.json"), filepath.Join(dir, "result.json"), filepath.Join(dir, "apply.ps1")
			data, err := json.Marshal(changes)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(payload, data, 0600); err != nil {
				t.Fatal(err)
			}
			// Run the production helper against an owned HKCU key, without elevation or real environment mutations.
			if err := os.WriteFile(script, []byte(buildEnvRegistryApplyScript(payload, result, winreg.CURRENT_USER, path)), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
			cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			output, runErr := cmd.CombinedOutput()
			data, err = os.ReadFile(result)
			if err != nil {
				t.Fatalf("helper result missing: %v, run=%v, output=%s", err, runErr, output)
			}
			var report struct {
				OK          bool
				Conflict    bool
				Name, Error string
			}
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			if scenario == "commit" || scenario == "expand" {
				if runErr != nil || !report.OK {
					t.Fatalf("helper failed: %+v, run=%v, output=%s", report, runErr, output)
				}
				assertEnvRegistryValue(t, key, "First", changes[0].Value)
				if scenario == "expand" {
					_, kind, err := key.GetStringValue("First")
					if err != nil || kind != winreg.EXPAND_SZ {
						t.Fatalf("registry kind changed: %d %v", kind, err)
					}
				}
				assertEnvRegistryValue(t, key, "Second", "updated")
			} else {
				if runErr == nil || report.OK {
					t.Fatalf("expected helper failure, got %+v", report)
				}
				assertEnvRegistryValue(t, key, "First", "original")
				want := "original"
				if scenario == "conflict" {
					want = "external"
					if !report.Conflict || report.Name != "Second" {
						t.Fatalf("missing conflict detail: %+v", report)
					}
				} else if report.Error != "Unsupported registry type" {
					t.Fatalf("helper failed before injected second write: %+v", report)
				}
				assertEnvRegistryValue(t, key, "Second", want)
			}
		})
	}
}
