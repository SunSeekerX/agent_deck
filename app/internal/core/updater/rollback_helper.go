package updater

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func rollbackNeedsExit(appDir string) bool {
	exe, err := os.Executable()
	return err == nil && isExeInsideTargetDir(exe, appDir)
}

func startRollbackAfterExit(appDir, dataDir string, st updateRollbackState, beforeRelaunch []func()) StartCheckResult {
	fail := func(err error) StartCheckResult {
		CancelElevatedHandoff()
		return StartCheckResult{Action: StartActionAbort, Err: err}
	}
	self, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	handoff, err := PrepareElevatedHandoff(dataDir)
	if err != nil {
		return fail(err)
	}
	rawArgs, err := json.Marshal(updateRestartArgs(os.Args[1:], dataDir))
	if err != nil {
		return fail(err)
	}
	args := []string{
		"--updater-rollback", "--app-dir", appDir, "--data-dir", dataDir,
		"--tx-id", st.TxID, "--parent-pid", strconv.Itoa(os.Getpid()),
		"--handoff-file", handoff, "--args-b64", base64.RawURLEncoding.EncodeToString(rawArgs),
	}
	if !CanWriteAppDir(appDir) && !isCurrentProcessElevated() {
		args = append(args, "--must-deelevate")
		err = launchElevatedRollback(self, args)
	} else {
		var helperDir string
		if isCurrentProcessElevated() {
			helperDir, err = createAdminOnlyTempDir("agent_deck_elev_exec_")
			args = append(args, "--must-deelevate")
		} else {
			base := filepath.Join(dataDir, "tmp")
			if dataDir == "" {
				base = os.TempDir()
			}
			if err = os.MkdirAll(base, 0o755); err == nil {
				helperDir, err = os.MkdirTemp(base, "update_helper_")
			}
			if err == nil {
				err = EnsureOwnedStageDir(helperDir, st.FromVersion)
			}
		}
		if err == nil {
			helperExe := filepath.Join(helperDir, "agent_deck_rollback_helper.exe")
			err = copyOwnedHelper(self, helperExe)
			if err == nil {
				cmd := exec.Command(helperExe, args...)
				cmd.Dir = helperDir
				configureHiddenHelperProcess(cmd)
				err = cmd.Start()
				if err == nil {
					_ = cmd.Process.Release()
				}
			}
		}
		if err != nil && helperDir != "" {
			_ = os.RemoveAll(helperDir)
		}
	}
	if err != nil {
		return fail(fmt.Errorf("start rollback helper: %w", err))
	}
	if err := CommitElevatedHandoffAndWaitLock(12 * time.Second); err != nil {
		return fail(err)
	}
	for _, release := range beforeRelaunch {
		if release != nil {
			release()
		}
	}
	return StartCheckResult{Action: StartActionRelaunched, RestoredVersion: st.FromVersion}
}

func runRollbackHelper(args []string) int {
	fs := flag.NewFlagSet("updater-rollback", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	appDir := fs.String("app-dir", "", "")
	dataDir := fs.String("data-dir", "", "")
	txID := fs.String("tx-id", "", "")
	parentPID := fs.Int("parent-pid", 0, "")
	handoff := fs.String("handoff-file", "", "")
	argsB64 := fs.String("args-b64", "", "")
	mustDeElevate := fs.Bool("must-deelevate", false, "")
	reexec := fs.Bool("elevated-reexec", false, "")
	if err := fs.Parse(args); err != nil || strings.TrimSpace(*appDir) == "" {
		return 2
	}
	self, err := os.Executable()
	if err != nil {
		return 1
	}
	if !*reexec && isExeInsideTargetDir(self, *appDir) {
		if started, err := reexecElevatedFromAdminTemp(self, *appDir, "--updater-rollback", args); err != nil || !started {
			_ = writeElevatedHandoffHelper(*handoff, handoffHelperStateAborted)
			return 1
		}
		return 0
	}
	if err := claimOwnedHelper(self); err != nil {
		_ = writeElevatedHandoffHelper(*handoff, handoffHelperStateAborted)
		return 1
	}
	lock, err := waitForParentCommitAcquireLockAndExit(*parentPID, *handoff, *appDir, 0)
	if err != nil {
		return 1
	}
	defer lock.Release()
	defer os.Remove(*handoff)
	defer os.Remove(handoffHelperPath(*handoff))
	var launchArgs []string
	if raw, err := base64.RawURLEncoding.DecodeString(*argsB64); err == nil {
		_ = json.Unmarshal(raw, &launchArgs)
	}
	prev := filepath.Join(*appDir, updatePreviousDirName)
	st, exists, err := inspectRollbackDir(prev)
	if err != nil {
		return 1
	}
	if exists {
		if *txID != "" && st.TxID != *txID {
			return 0
		}
		if err := restoreFromPreviousLocked(*appDir, prev, st); err != nil {
			appendUpdaterLog(filepath.Join(*dataDir, "logs", "updater.log"), "rollback helper failed: %v", err)
			return 1
		}
		_ = RefreshUninstallVersion(*appDir, st.FromVersion)
		if *dataDir != "" {
			_ = writeRolledBackNotice(*dataDir, RolledBackNotice{
				RolledBackVersion: st.ToVersion, RestoredVersion: st.FromVersion,
				At: time.Now().UTC().Format(time.RFC3339),
			})
		}
	}
	lock.Release()
	_, err = relaunchGUIPID(filepath.Join(*appDir, "agent_deck.exe"), *appDir, FilterRestartArgs(launchArgs), *mustDeElevate)
	if err != nil && !errors.Is(err, ErrDeElevationFailed) {
		return 1
	}
	return 0
}
