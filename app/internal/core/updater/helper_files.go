package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const helperOwnerFileName = ".agent_deck_helper.json"

type helperOwnerRecord struct {
	Owner      string `json:"owner"`
	Directory  string `json:"directory"`
	Executable string `json:"executable"`
	SHA256     string `json:"sha256"`
	PID        int    `json:"pid"`
	CreatedAt  string `json:"createdAt"`
}

func copyOwnedHelper(source, destination string) error {
	if err := copyFileSynced(source, destination); err != nil {
		return err
	}
	digest, _, err := fileSHA256AndSize(destination)
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(filepath.Dir(destination))
	if err != nil {
		return err
	}
	return writeHelperOwner(dir, helperOwnerRecord{
		Owner: stageOwnerMarkerValue, Directory: dir, Executable: filepath.Base(destination),
		SHA256: digest, PID: os.Getpid(), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func writeHelperOwner(dir string, owner helperOwnerRecord) error {
	raw, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, helperOwnerFileName)
	f, err := os.OpenFile(p+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(raw)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func readHelperOwner(dir string) (helperOwnerRecord, error) {
	var owner helperOwnerRecord
	for _, p := range []string{dir, filepath.Join(dir, helperOwnerFileName)} {
		info, err := os.Lstat(p)
		if err != nil {
			return owner, err
		}
		if info.Mode()&os.ModeSymlink != 0 || isWindowsReparsePoint(p) {
			return owner, errors.New("helper ownership path is a link")
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, helperOwnerFileName))
	if err != nil {
		return owner, err
	}
	if err := json.Unmarshal(raw, &owner); err != nil {
		return owner, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return owner, err
	}
	if owner.Owner != stageOwnerMarkerValue || !sameDirectoryPath(abs, owner.Directory) ||
		owner.PID <= 0 || !isValidSHA256Hex(owner.SHA256) {
		return owner, errors.New("invalid helper ownership")
	}
	switch owner.Executable {
	case "agent_deck_elevated_helper.exe", "agent_deck_apply_helper.exe", "agent_deck_rollback_helper.exe":
	default:
		return owner, errors.New("unrecognized helper executable")
	}
	return owner, nil
}

func claimOwnedHelper(exe string) error {
	dir := filepath.Dir(exe)
	owner, err := readHelperOwner(dir)
	if err != nil {
		return err
	}
	digest, _, err := fileSHA256AndSize(exe)
	if err != nil || filepath.Base(exe) != owner.Executable || !strings.EqualFold(digest, owner.SHA256) {
		return fmt.Errorf("helper content does not match ownership: %w", err)
	}
	owner.PID = os.Getpid()
	return writeHelperOwner(dir, owner)
}

// cleanupOwnedHelperDir 只删除已退出助手的原始文件；未知内容、变更内容和活跃进程均保留。
func cleanupOwnedHelperDir(dir string, cutoff time.Time) bool {
	owner, err := readHelperOwner(dir)
	if err != nil {
		return false
	}
	created, err := time.Parse(time.RFC3339Nano, owner.CreatedAt)
	if err != nil || !created.Before(cutoff) || !waitProcessExit(owner.PID, time.Millisecond) {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != helperOwnerFileName && name != owner.Executable && !(name == stageOwnerMarkerName && isOwnedStageDir(dir)) {
			return false
		}
		if !entry.Type().IsRegular() || isWindowsReparsePoint(filepath.Join(dir, name)) {
			return false
		}
	}
	exe := filepath.Join(dir, owner.Executable)
	digest, _, err := fileSHA256AndSize(exe)
	if err != nil || !strings.EqualFold(digest, owner.SHA256) {
		return false
	}
	if err := os.Remove(exe); err != nil {
		return false
	}
	if err := os.Remove(filepath.Join(dir, helperOwnerFileName)); err != nil {
		return false
	}
	if isOwnedStageDir(dir) {
		_ = os.Remove(filepath.Join(dir, stageOwnerMarkerName))
	}
	return os.Remove(dir) == nil
}
