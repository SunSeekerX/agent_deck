package termemu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFormatLogFilenameSanitizationAndReservedNames(t *testing.T) {
	now := time.Date(2026, 12, 6, 15, 4, 5, 0, time.UTC)

	name := FormatLogFilename(SessionLogOptions{
		Template:    "{host}_{user}_{date}_{time}.log",
		Host:        "../../prod:01",
		User:        "ops/admin",
		SessionName: "web",
	}, now)
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.Contains(name, "..") {
		t.Fatalf("FormatLogFilename leaked unsafe chars: %q", name)
	}
	if !strings.HasSuffix(name, ".log") {
		t.Fatalf("expected .log suffix, got %q", name)
	}

	// Windows 保留设备名（CON / NUL）必须被安全替换
	reserved := FormatLogFilename(SessionLogOptions{Template: "CON.log"}, now)
	if strings.EqualFold(strings.TrimSuffix(reserved, ".log"), "CON") {
		t.Fatalf("Windows reserved device name CON was not sanitized: %q", reserved)
	}
}

func TestOpenSessionLoggerWithOptionsNonOverwritingAndRotation(t *testing.T) {
	dir := t.TempDir()
	opts := SessionLogOptions{
		Template:          "fixed_name.log",
		SessionName:       "dev",
		IncludeTimestamps: true,
		MaxSizeMB:         1,
	}

	// 两次使用相同模板打开不得覆盖已有文件，自动生成 _001 后缀
	l1, err := OpenSessionLoggerWithOptions(dir, opts)
	if err != nil {
		t.Fatalf("open l1: %v", err)
	}
	l2, err := OpenSessionLoggerWithOptions(dir, opts)
	if err != nil {
		t.Fatalf("open l2: %v", err)
	}
	if l1.Path() == l2.Path() {
		t.Fatalf("expected non-overwriting paths, both got %q", l1.Path())
	}

	// 调小 maxBytes 验证行边界大小轮转
	l1.mu.Lock()
	l1.maxBytes = 40
	l1.mu.Unlock()

	origPath := l1.Path()
	l1.WriteRaw([]byte("line-one-payload-over-forty-bytes-long-1234567890\n"))
	l1.WriteRaw([]byte("line-two-in-rotated-part\n"))
	rotatedPath := l1.Path()

	_ = l1.Close()
	_ = l2.Close()

	if rotatedPath == origPath || !strings.Contains(filepath.Base(rotatedPath), ".part001.") {
		t.Fatalf("expected rotation to .part001, orig=%q rotated=%q", origPath, rotatedPath)
	}
	partRaw, err := os.ReadFile(rotatedPath)
	if err != nil || !strings.Contains(string(partRaw), "line-two-in-rotated-part") {
		t.Fatalf("rotated file missing line two: err=%v content=%q", err, string(partRaw))
	}
}

func TestSessionLoggerRotationFailureDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	logger, err := OpenSessionLoggerWithOptions(dir, SessionLogOptions{
		Template:          "rot_fail.log",
		SessionName:       "dev",
		IncludeTimestamps: true,
		MaxSizeMB:         1,
	})
	if err != nil {
		t.Fatalf("open logger: %v", err)
	}

	// 强制触发轮转且令新分片目标父目录不存在，确保 openNonOverwritingLogFile 必然失败
	logger.mu.Lock()
	logger.maxBytes = 10
	logger.basePath = filepath.Join(dir, "missing_subdir_for_rotation_fail", "rot_fail.log")
	logger.mu.Unlock()

	// 同一写入块包含多行：第一行触发轮转失败，后续行绝不可触发 nil writer panic
	logger.WriteRaw([]byte("line-one-triggers-rotation\nline-two-same-chunk\nline-three-same-chunk\n"))
	logger.WriteRaw([]byte("line-four-after-failure\n"))

	if logger.LastError() == nil {
		t.Fatalf("expected non-nil LastError after failed rotation")
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("Close after rotation failure returned unexpected error: %v", err)
	}
}

func TestStreamANSIStripperAcrossSplitChunks(t *testing.T) {
	var st StreamANSIStripper
	var out strings.Builder
	chunks := [][]byte{
		[]byte("\x1b[3"),
		[]byte("1mER"),
		[]byte("ROR\x1b[0"),
		[]byte("m: \xe4\xb8"),
		[]byte("\xad\xe6\x96\x87\n"),
	}
	for _, ch := range chunks {
		out.WriteString(st.Feed(ch))
	}
	if got := out.String(); got != "ERROR: 中文\n" {
		t.Fatalf("StreamANSIStripper got %q, want %q", got, "ERROR: 中文\n")
	}
}
