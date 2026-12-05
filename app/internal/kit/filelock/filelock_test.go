package filelock

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInspectFileLocksDetectsSelfOpenHandle(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "locked_config.json")
	f, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open test file failed: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(`{"locked":true}`); err != nil {
		t.Fatal(err)
	}

	lockers, err := InspectFileLocks(target)
	if err != nil {
		t.Fatalf("InspectFileLocks failed: %v", err)
	}
	if runtime.GOOS == "windows" {
		selfPID := uint32(os.Getpid())
		foundSelf := false
		for _, l := range lockers {
			if l.PID == selfPID && l.IsSelf {
				foundSelf = true
				break
			}
		}
		if !foundSelf {
			t.Fatalf("expected Restart Manager to detect current test process PID %d, got: %+v", selfPID, lockers)
		}
	}

	// 验证自我进程保护：绝不允许结束自己
	results := TerminateLockers([]LockerProcess{{PID: uint32(os.Getpid()), Name: "self.exe", IsSelf: true}}, true)
	if len(results) != 1 || !results[0].Skipped || results[0].Success {
		t.Fatalf("expected self process to be skipped, got: %+v", results)
	}

	// 验证系统关键进程保护
	sysResults := TerminateLockers([]LockerProcess{{PID: 4, Name: "explorer.exe", Critical: true}}, true)
	if len(sysResults) != 1 || !sysResults[0].Skipped || sysResults[0].Success {
		t.Fatalf("expected system critical process to be skipped, got: %+v", sysResults)
	}
}
