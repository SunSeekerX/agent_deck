package applog

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRedactStringAndSensitiveAttrs(t *testing.T) {
	raw := strings.Join([]string{
		"Authorization: Bearer sk-ant-api03-secretvalue1234567890",
		"proxy=http://alice:superSecretPass@127.0.0.1:7890",
		`{"api_key":"sk-proj-abcdef1234567890","access_token":"ya29.a0AfH6SMB_secret_token_val","model":"claude-sonnet-4"}`,
		"github=ghp_1234567890abcdef1234567890",
		"aws=AKIAIOSFODNN7EXAMPLE",
		"jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature12345",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA1234567890\n-----END RSA PRIVATE KEY-----",
		"curl -u admin:myCurlPass https://example.com",
	}, "\n")

	red := RedactString(raw)
	forbidden := []string{
		"sk-ant-api03-secretvalue1234567890",
		"superSecretPass",
		"sk-proj-abcdef1234567890",
		"ya29.a0AfH6SMB_secret_token_val",
		"ghp_1234567890abcdef1234567890",
		"AKIAIOSFODNN7EXAMPLE",
		"signature12345",
		"MIIEowIBAAKCAQEA1234567890",
		"myCurlPass",
	}
	for _, secret := range forbidden {
		if strings.Contains(red, secret) {
			t.Errorf("secret %q leaked in redacted output:\n%s", secret, red)
		}
	}
	if !strings.Contains(red, "claude-sonnet-4") {
		t.Errorf("non-secret model field should be preserved, got:\n%s", red)
	}
	if !strings.Contains(red, "http://alice:[REDACTED]@127.0.0.1:7890") {
		t.Errorf("expected URL username preserved and password redacted, got:\n%s", red)
	}

	// 验证属性键名感知脱敏：敏感键脱敏，但模型 Token 用量计数不被误伤
	if !IsSensitiveKey("api_key") || !IsSensitiveKey("auth_token") || !IsSensitiveKey("client_secret") || !IsSensitiveKey("password") {
		t.Fatalf("expected sensitive keys to be flagged")
	}
	for _, metricKey := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "total_tokens", "max_tokens"} {
		if IsSensitiveKey(metricKey) {
			t.Errorf("token metric key %q must not be redacted", metricKey)
		}
	}

	a := RedactAttr(slog.String("custom_secret", "top-secret-value"))
	if a.Value.String() != RedactedToken {
		t.Fatalf("expected sensitive attr value redacted, got %q", a.Value.String())
	}
	m := RedactAttr(slog.Int("input_tokens", 1234))
	if m.Value.Int64() != 1234 {
		t.Fatalf("expected input_tokens preserved, got %v", m.Value)
	}
}

func TestRotatingWriterSizeRotationGzipAndRetention(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(RotatorConfig{
		Dir:           dir,
		FileName:      "app.jsonl",
		MaxSizeMB:     1,
		MaxFiles:      2,
		MaxAgeDays:    14,
		Compress:      true,
		FlushInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	defer w.Close()

	// 制造 3 次轮转，应只保留最新 2 份 gzip 归档
	for i := 0; i < 3; i++ {
		payload := []byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:00Z","level":"INFO","msg":"hello"}` + "\n")
		if err := w.WriteRecord(payload, true); err != nil {
			t.Fatalf("WriteRecord %d: %v", i, err)
		}
		time.Sleep(15 * time.Millisecond)
		if err := w.RotateNow(); err != nil {
			t.Fatalf("RotateNow %d: %v", i, err)
		}
	}
	if err := w.WriteRecord([]byte(`{"app":"agent_deck","ts":"2026-12-05T00:01:00Z","level":"INFO","msg":"active"}`+"\n"), true); err != nil {
		t.Fatalf("WriteRecord active: %v", err)
	}

	activeBytes, archCount, archBytes, rotations, writeErrs, _ := w.DiskStats()
	if activeBytes == 0 || archCount != 2 || archBytes == 0 || rotations != 3 || writeErrs != 0 {
		t.Fatalf("unexpected rotator stats: active=%d archCount=%d archBytes=%d rotations=%d writeErrs=%d",
			activeBytes, archCount, archBytes, rotations, writeErrs)
	}

	// 校验至少一份 .jsonl.gz 可正常解压并包含原始内容
	matches, err := filepath.Glob(filepath.Join(dir, "app_*.jsonl.gz"))
	if err != nil || len(matches) != 2 {
		t.Fatalf("expected 2 gzipped archives, got %v (err=%v)", matches, err)
	}
	f, err := os.Open(matches[0])
	if err != nil {
		t.Fatalf("open gz: %v", err)
	}
	gr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		t.Fatalf("gzip reader: %v", err)
	}
	raw, err := io.ReadAll(gr)
	_ = gr.Close()
	_ = f.Close()
	if err != nil || !strings.Contains(string(raw), `"msg":"hello"`) {
		t.Fatalf("unexpected gzip archive content: %q (err=%v)", string(raw), err)
	}

	removed, freed := w.ClearArchives()
	if removed != 2 || freed <= 0 {
		t.Fatalf("ClearArchives got removed=%d freed=%d", removed, freed)
	}
	if _, err := os.Stat(filepath.Join(dir, "app.jsonl")); err != nil {
		t.Fatalf("active log should remain after ClearArchives: %v", err)
	}
}

func TestLoggerLevelHotSwitchStdLogBridgeAndRingFilter(t *testing.T) {
	dir := t.TempDir()
	prev, err := Init(Options{
		LogsDir:            dir,
		Level:              LevelInfo,
		MaxSizeMB:          5,
		MaxFiles:           5,
		MaxAgeDays:         7,
		Compress:           true,
		KeepCrashReports:   10,
		MirrorStderr:       false,
		EnableCrashCapture: false,
		EnableSentinel:     true,
		BridgeStdLog:       true,
		AppVersion:         "v1",
		DataMode:           "custom",
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if prev != nil {
		t.Fatalf("expected nil previous crash on clean dir, got %+v", prev)
	}

	var notifyCount atomic.Int32
	unsub := Subscribe(func() { notifyCount.Add(1) })
	defer unsub()

	L("test.comp").Debug("suppressed debug line")
	L("test.comp").Info("visible info line", "api_key", "sk-secret123456789", "input_tokens", 88)
	log.Printf("stdlib bridged warn with Bearer secretTokenValue999")

	SetLevel(LevelDebug)
	if CurrentLevel() != LevelDebug {
		t.Fatalf("expected LevelDebug after SetLevel")
	}
	L("test.comp").Debug("now visible debug line")
	L("test.comp").Error("disk write error", "path", `D:\tmp\a.txt`)

	if err := Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if notifyCount.Load() < 4 {
		t.Fatalf("expected subscriber notifications >= 4, got %d", notifyCount.Load())
	}

	all := Recent(EntryFilter{MinLevel: LevelDebug, Limit: 100})
	joined := FormatEntriesText(all, time.UTC)
	if strings.Contains(joined, "suppressed debug line") {
		t.Fatalf("suppressed debug line should not be logged")
	}
	if !strings.Contains(joined, "now visible debug line") {
		t.Fatalf("expected debug line after hot level switch")
	}
	if strings.Contains(joined, "sk-secret123456789") || strings.Contains(joined, "secretTokenValue999") {
		t.Fatalf("secrets leaked into ring buffer:\n%s", joined)
	}
	if !strings.Contains(joined, "input_tokens=88") {
		t.Fatalf("expected input_tokens preserved:\n%s", joined)
	}

	errOnly := Recent(EntryFilter{MinLevel: LevelError, ExactOnly: true, Limit: 50})
	if len(errOnly) != 1 || !strings.Contains(errOnly[0].Message, "disk write error") {
		t.Fatalf("unexpected error-only filter result: %+v", errOnly)
	}

	// 验证磁盘 JSONL 每行均为合法 JSON 且零凭据泄漏
	rawDisk, err := os.ReadFile(filepath.Join(dir, "app.jsonl"))
	if err != nil {
		t.Fatalf("read app.jsonl: %v", err)
	}
	if strings.Contains(string(rawDisk), "sk-secret123456789") || strings.Contains(string(rawDisk), "secretTokenValue999") {
		t.Fatalf("secret leaked to disk app.jsonl")
	}
	lines := strings.Split(strings.TrimSpace(string(rawDisk)), "\n")
	if len(lines) < 4 {
		t.Fatalf("expected >=4 JSONL lines on disk, got %d", len(lines))
	}
	for i, ln := range lines {
		var obj map[string]any
		if uerr := json.Unmarshal([]byte(ln), &obj); uerr != nil {
			t.Fatalf("line %d invalid JSON: %v (%s)", i, uerr, ln)
		}
		if obj["app"] != "agent_deck" {
			t.Fatalf("line %d missing app=agent_deck: %v", i, obj)
		}
	}

	// 验证优雅 Close 自动清理 session_active.json
	if err := Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, SessionSentinelFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected session_active.json removed after clean Close, stat err=%v", err)
	}
}

func TestPanicRecoveryAndUncleanSentinelDetection(t *testing.T) {
	dir := t.TempDir()
	_, err := Init(Options{
		LogsDir:            dir,
		Level:              LevelInfo,
		EnableCrashCapture: true,
		EnableSentinel:     true,
		KeepCrashReports:   2,
		AppVersion:         "v2",
		BuildCommit:        "abc1234",
		BuildProfile:       "test",
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer Close()

	panicDone := make(chan CrashReport, 1)
	SetPanicCallback(func(rep CrashReport) {
		if rep.Kind == CrashKindPanic && rep.FilePath != "" {
			select {
			case panicDone <- rep:
			default:
			}
		}
	})

	L("shell").Info("before panic breadcrumb")
	Go("worker", "boom_task", func() {
		panic("boom with api_key=sk-panicsecret987654321")
	})
	select {
	case <-panicDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected panic callback to be invoked")
	}

	crashesDir := filepath.Join(dir, "crashes")
	reports, err := ListCrashReports(crashesDir)
	if err != nil || len(reports) != 1 {
		t.Fatalf("expected 1 crash report, got %d (err=%v)", len(reports), err)
	}
	content, _, err := ReadCrashReport(reports[0].FilePath)
	if err != nil {
		t.Fatalf("ReadCrashReport: %v", err)
	}
	if strings.Contains(content, "sk-panicsecret987654321") {
		t.Fatalf("secret leaked in crash report:\n%s", content)
	}
	if !strings.Contains(content, CrashReportHeader) || !strings.Contains(content, "before panic breadcrumb") {
		t.Fatalf("crash report missing header or recent log tail:\n%s", content)
	}

	// 验证干净关闭删除空的 runtime_crash_*.log
	if err := Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rtMatches, _ := filepath.Glob(filepath.Join(crashesDir, "runtime_crash_*.log"))
	if len(rtMatches) != 0 {
		t.Fatalf("expected empty runtime_crash_*.log cleaned up on clean Close, left: %v", rtMatches)
	}

	// 模拟上一次进程未清理 session_active.json 即意外退出（无 runtime_crash 输出 -> 合成 unclean_exit 报告）
	deadSentinel := SessionSentinel{
		Schema:        SessionSentinelSchema,
		SessionID:     "20261205_000000_999999",
		PID:           999999,
		StartedAt:     time.Now().UTC().Add(-2 * time.Minute),
		AppVersion:    "v2",
		ActiveLogPath: filepath.Join(dir, "app.jsonl"),
	}
	rawSent, _ := json.Marshal(deadSentinel)
	if err := os.WriteFile(filepath.Join(dir, SessionSentinelFileName), rawSent, 0o600); err != nil {
		t.Fatalf("write fake sentinel: %v", err)
	}

	prev, err := Init(Options{
		LogsDir:            dir,
		Level:              LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     true,
		AppVersion:         "v2",
	})
	if err != nil {
		t.Fatalf("second Init: %v", err)
	}
	defer Close()

	if prev == nil || prev.Kind != CrashKindUncleanExit {
		t.Fatalf("expected CrashKindUncleanExit detected from stale sentinel, got %+v", prev)
	}
	uncleanBody, _, err := ReadCrashReport(prev.FilePath)
	if err != nil || !strings.Contains(uncleanBody, "before panic breadcrumb") {
		t.Fatalf("expected unclean exit report to embed tail of previous log, got:\n%s", uncleanBody)
	}
}

// TestSubprocessRuntimeSetCrashOutputCapture 验证真实子进程发生未捕获致命崩溃时，
// Go runtime 通过 debug.SetCrashOutput 直接落盘完整堆栈，且下一次启动由哨兵自动识别。
func TestSubprocessRuntimeSetCrashOutputCapture(t *testing.T) {
	if os.Getenv("AGENT_DECK_TEST_CRASH_SUBPROC") == "1" {
		logsDir := os.Getenv("AGENT_DECK_TEST_CRASH_DIR")
		_, _ = Init(Options{
			LogsDir:            logsDir,
			Level:              LevelInfo,
			EnableCrashCapture: true,
			EnableSentinel:     true,
			AppVersion:         "v99",
		})
		L("subproc").Info("about to crash fatally")
		_ = Sync()
		panic("deliberate fatal runtime crash for SetCrashOutput verification")
	}

	logsDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSubprocessRuntimeSetCrashOutputCapture$")
	cmd.Env = append(os.Environ(),
		"AGENT_DECK_TEST_CRASH_SUBPROC=1",
		"AGENT_DECK_TEST_CRASH_DIR="+logsDir,
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected subprocess to exit non-zero on panic, output:\n%s", string(out))
	}

	// 下一次启动应自动从残留哨兵关联到 Go runtime 写出的 runtime_crash_*.log
	prev, initErr := Init(Options{
		LogsDir:            logsDir,
		Level:              LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     true,
		AppVersion:         "v99",
	})
	if initErr != nil {
		t.Fatalf("recovery Init failed: %v", initErr)
	}
	defer Close()

	if prev == nil {
		t.Fatalf("expected PreviousUncleanCrash to be detected after subprocess crash")
	}
	if prev.Kind != CrashKindRuntime {
		t.Fatalf("expected CrashKindRuntime, got %s (%+v)", prev.Kind, prev)
	}
	body, _, rerr := ReadCrashReport(prev.FilePath)
	if rerr != nil {
		t.Fatalf("ReadCrashReport: %v", rerr)
	}
	if !strings.Contains(body, "deliberate fatal runtime crash for SetCrashOutput verification") || !strings.Contains(body, "goroutine ") {
		t.Fatalf("runtime crash file missing expected panic message/stack:\n%s", body)
	}
}

func TestNestedAttributeAndCrashContextRedaction(t *testing.T) {
	type innerCreds struct {
		Password string `json:"password"`
		secret   string
		SafeName string `json:"safe_name"`
	}
	type cyclicNode struct {
		Token string
		Next  *cyclicNode
	}
	node := &cyclicNode{Token: "PlainCycleSecret987654"}
	node.Next = node

	payload := map[string]any{
		"password": "PlainPassword987654",
		"token":    "PlainToken987654",
		"nested": innerCreds{
			Password: "PlainStructPass987654",
			secret:   "PlainUnexportedSecret987654",
			SafeName: "visible-user",
		},
		"list": []map[string]string{
			{"api_key": "PlainListApiKey987654", "model": "claude-sonnet-4"},
		},
		"cycle": node,
	}

	attr := RedactAttr(slog.Any("payload", payload))
	out := attr.Value.String()
	for _, secret := range []string{
		"PlainPassword987654",
		"PlainToken987654",
		"PlainStructPass987654",
		"PlainUnexportedSecret987654",
		"PlainListApiKey987654",
		"PlainCycleSecret987654",
	} {
		if strings.Contains(out, secret) {
			t.Fatalf("nested secret %q leaked in RedactAttr output: %s", secret, out)
		}
	}
	if !strings.Contains(out, "visible-user") || !strings.Contains(out, "claude-sonnet-4") {
		t.Fatalf("expected non-secret nested fields preserved, got: %s", out)
	}
}

func TestStdlibErrorAndFatalPersistence(t *testing.T) {
	if os.Getenv("AGENT_DECK_TEST_STDLIB_FATAL") == "1" {
		logsDir := os.Getenv("AGENT_DECK_TEST_STDLIB_DIR")
		_, _ = Init(Options{
			LogsDir:        logsDir,
			Level:          LevelError,
			BridgeStdLog:   true,
			EnableSentinel: false,
			AppVersion:     "v1",
		})
		// 不含 "error"/"fatal" 关键字的 log.Fatal 也必须按 ERROR 强制落盘并 fsync 后退出
		log.Fatal("abrupt database startup abort")
	}

	// 1. ERROR 级别下标准库错误日志绝不能被 slog.SetDefault 降级为 INFO 而丢弃
	dir := t.TempDir()
	_, err := Init(Options{
		LogsDir:        dir,
		Level:          LevelError,
		BridgeStdLog:   true,
		EnableSentinel: false,
		AppVersion:     "v1",
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer Close()

	log.Printf("error: downstream transport failed")
	if err := Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "app.jsonl"))
	if err != nil || !strings.Contains(string(raw), "downstream transport failed") {
		t.Fatalf("expected stdlib error log persisted at ERROR threshold, got %q (err=%v)", string(raw), err)
	}

	// 2. 子进程执行 log.Fatal 后磁盘 app.jsonl 必须非空且包含 Fatal 日志
	fatalDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStdlibErrorAndFatalPersistence$")
	cmd.Env = append(os.Environ(),
		"AGENT_DECK_TEST_STDLIB_FATAL=1",
		"AGENT_DECK_TEST_STDLIB_DIR="+fatalDir,
	)
	if err := cmd.Run(); err == nil {
		t.Fatalf("expected log.Fatal subprocess to exit non-zero")
	}
	fatalRaw, err := os.ReadFile(filepath.Join(fatalDir, "app.jsonl"))
	if err != nil || len(fatalRaw) == 0 || !strings.Contains(string(fatalRaw), "abrupt database startup abort") {
		t.Fatalf("expected log.Fatal persisted to disk, bytes=%d content=%q err=%v", len(fatalRaw), string(fatalRaw), err)
	}
}

type flakyLogSink struct {
	mu       sync.Mutex
	failNext int
	calls    int
	buf      strings.Builder
}

func (f *flakyLogSink) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failNext > 0 {
		f.failNext--
		return 0, os.ErrPermission
	}
	return f.buf.Write(p)
}
func (f *flakyLogSink) Sync() error                { return nil }
func (f *flakyLogSink) Close() error               { return nil }
func (f *flakyLogSink) Stat() (os.FileInfo, error) { return nil, nil }

func TestRotatingWriterTemporaryWriteFailureAndReopenFailureSafety(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(RotatorConfig{
		Dir:           dir,
		FileName:      "app.jsonl",
		MaxSizeMB:     1,
		FlushInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	defer w.Close()

	// 1. 瞬时写失败后必须清除 bufio.Writer 粘性错误并在底层恢复后继续落盘
	sink := &flakyLogSink{failNext: 1}
	w.mu.Lock()
	_ = w.file.Close()
	w.file = sink
	w.pending = nil
	w.mu.Unlock()

	if err := w.WriteRecord([]byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:00Z","level":"ERROR","msg":"first"}`+"\n"), true); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected first write permission error, got %v", err)
	}
	if err := w.WriteRecord([]byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:01Z","level":"ERROR","msg":"recovered"}`+"\n"), true); err != nil {
		t.Fatalf("expected writer to recover after transient error, got %v", err)
	}
	sink.mu.Lock()
	calls, content := sink.calls, sink.buf.String()
	sink.mu.Unlock()
	if calls < 2 || !strings.Contains(content, `"msg":"recovered"`) {
		t.Fatalf("expected underlying sink retried and persisted, calls=%d content=%q", calls, content)
	}

	// 2. 轮转重开失败绝不能引发空指针 panic，而是安全返回错误并在恢复后自愈
	w.mu.Lock()
	w.size = 2 * 1024 * 1024
	w.openFileFn = func(string) (logSink, error) { return nil, os.ErrPermission }
	w.mu.Unlock()

	if err := w.WriteRecord([]byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:02Z","level":"INFO","msg":"during_fail"}`+"\n"), true); err == nil {
		t.Fatalf("expected rotation reopen failure error, got nil")
	}

	// 恢复 openFileFn 后应可自动重新打开并落盘
	w.mu.Lock()
	w.openFileFn = func(p string) (logSink, error) {
		return os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	}
	w.mu.Unlock()
	if err := w.WriteRecord([]byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:03Z","level":"INFO","msg":"healed"}`+"\n"), true); err != nil {
		t.Fatalf("expected writer healed after reopen recovery, got %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "app.jsonl"))
	if err != nil || !strings.Contains(string(raw), `"msg":"healed"`) {
		t.Fatalf("expected healed log written to disk, got %q (err=%v)", string(raw), err)
	}
}

func TestRotatingWriterPreservesUnknownArchivesAndConcurrentMCPFiles(t *testing.T) {
	dir := t.TempDir()
	oldTime := time.Now().Add(-30 * 24 * time.Hour)

	// 写入无关用户文件（含同前缀与伪造时间戳），初始化保留清理绝不能误删
	userNotes := filepath.Join(dir, "app_user_notes.jsonl")
	fakeStamped := filepath.Join(dir, "app_20200101_000000_000.jsonl")
	realExpired := filepath.Join(dir, "app_20200101_000000_001.jsonl")
	for p, body := range map[string]string{
		userNotes:   "my personal notes\n",
		fakeStamped: `{"note":"unrelated json"}` + "\n",
		realExpired: `{"app":"agent_deck","ts":"2020-01-01T00:00:00Z","level":"INFO","msg":"old"}` + "\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, oldTime, oldTime)
	}

	w, err := NewRotatingWriter(RotatorConfig{
		Dir:        dir,
		FileName:   "app.jsonl",
		MaxSizeMB:  1,
		MaxFiles:   5,
		MaxAgeDays: 7,
		Compress:   false,
	})
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	defer w.Close()

	if _, err := os.Stat(userNotes); err != nil {
		t.Fatalf("app_user_notes.jsonl must be preserved: %v", err)
	}
	if _, err := os.Stat(fakeStamped); err != nil {
		t.Fatalf("non-AgentDeck file with stamped name must be preserved: %v", err)
	}
	if _, err := os.Stat(realExpired); !os.IsNotExist(err) {
		t.Fatalf("genuine expired AgentDeck archive should have been pruned")
	}

	// 验证双并发 MCP 实例使用 PID 独立文件时各自 1MB 轮转零锁冲突
	mcpDir := t.TempDir()
	w1, err := NewRotatingWriter(RotatorConfig{Dir: mcpDir, FileName: "mcp_serve_pid10001.jsonl", ArchivePrefix: "mcp_serve_", MaxSizeMB: 1, MaxFiles: 10, Compress: false})
	if err != nil {
		t.Fatalf("w1: %v", err)
	}
	defer w1.Close()
	w2, err := NewRotatingWriter(RotatorConfig{Dir: mcpDir, FileName: "mcp_serve_pid10002.jsonl", ArchivePrefix: "mcp_serve_", MaxSizeMB: 1, MaxFiles: 10, Compress: false})
	if err != nil {
		t.Fatalf("w2: %v", err)
	}
	defer w2.Close()

	chunk := []byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:00Z","level":"INFO","msg":"` + strings.Repeat("x", 4000) + `"}` + "\n")
	for i := 0; i < 320; i++ {
		if err := w1.WriteRecord(chunk, false); err != nil {
			t.Fatalf("w1 write %d: %v", i, err)
		}
		if err := w2.WriteRecord(chunk, false); err != nil {
			t.Fatalf("w2 write %d: %v", i, err)
		}
	}
	_, rot1, err1, _ := w1.MemoryStats()
	_, rot2, err2, _ := w2.MemoryStats()
	if rot1 == 0 || rot2 == 0 || err1 != 0 || err2 != 0 {
		t.Fatalf("expected both PID-scoped MCP writers to rotate cleanly, w1=(rot=%d err=%d) w2=(rot=%d err=%d)", rot1, err1, rot2, err2)
	}
}

func TestConcurrentCrashReportsAndInitFailureAndFatalSentinel(t *testing.T) {
	// 1. 48 个并发崩溃报告必须全部生成唯一文件、零相互覆盖
	crashesDir := filepath.Join(t.TempDir(), "crashes")
	state := &crashRuntimeState{crashesDir: crashesDir, keepReports: 100}
	const total = 48
	paths := make([]string, total)
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := state.writeReport(CrashKindPanic, "conc", fmt.Sprintf("panic #%d", idx), nil, nil, nil)
			if err == nil {
				paths[idx] = rep.FilePath
			}
		}()
	}
	wg.Wait()
	uniq := map[string]bool{}
	for _, p := range paths {
		if p != "" {
			uniq[p] = true
		}
	}
	if len(uniq) != total {
		t.Fatalf("expected %d unique crash report files, got %d", total, len(uniq))
	}

	// 2. 磁盘日志初始化失败必须体现在 Stats.Initialized=false、WriteErrors>0 与 LastWriteError/InitError
	badDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badDir, "app.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, initErr := Init(Options{LogsDir: badDir, Level: LevelInfo, EnableSentinel: false})
	if initErr == nil {
		t.Fatalf("expected Init error when app.jsonl is a directory")
	}
	st := ActiveStats()
	mem := LiveMemoryStats()
	if st.Initialized || mem.Initialized || st.WriteErrors == 0 || st.LastWriteError == "" || InitError() == "" {
		t.Fatalf("expected init failure reflected in stats/InitError, active=%+v mem=%+v initErr=%q", st, mem, InitError())
	}
	_ = Close()

	// 3. 主线程致命异常调用 CloseAbnormal(&rep) 后，下次启动必须收到崩溃提醒
	fatalDir := t.TempDir()
	_, err := Init(Options{LogsDir: fatalDir, Level: LevelInfo, EnableSentinel: true, AppVersion: "v7"})
	if err != nil {
		t.Fatalf("Init fatalDir: %v", err)
	}
	fatalRep := RecordFatalError("main", "mygo_app_run", errors.New("gpu init failed"), nil)
	if err := CloseAbnormal(&fatalRep); err != nil {
		t.Fatalf("CloseAbnormal: %v", err)
	}
	prev, err := Init(Options{LogsDir: fatalDir, Level: LevelInfo, EnableSentinel: true, AppVersion: "v7"})
	if err != nil {
		t.Fatalf("re-Init fatalDir: %v", err)
	}
	defer Close()
	if prev == nil || prev.FilePath != fatalRep.FilePath {
		t.Fatalf("expected previous fatal report %q surfaced after CloseAbnormal, got %+v", fatalRep.FilePath, prev)
	}

	// 4. PID 复用场景（旧时间戳哨兵与当前进程 PID 相同）：必须识别为上次异常退出而非存活会话
	_ = Close()
	reuseDir := t.TempDir()
	staleSent := SessionSentinel{
		Schema:     SessionSentinelSchema,
		SessionID:  "stale_reuse",
		PID:        os.Getpid(),
		StartedAt:  time.Now().UTC().Add(-2 * time.Hour),
		AppVersion: "v7",
	}
	rawSent, _ := json.Marshal(staleSent)
	if err := os.WriteFile(filepath.Join(reuseDir, SessionSentinelFileName), rawSent, 0o600); err != nil {
		t.Fatal(err)
	}
	prevReuse, err := Init(Options{LogsDir: reuseDir, Level: LevelInfo, EnableSentinel: true, AppVersion: "v7"})
	if err != nil {
		t.Fatalf("Init reuseDir: %v", err)
	}
	defer Close()
	if prevReuse == nil || prevReuse.Kind != CrashKindUncleanExit {
		t.Fatalf("expected PID-reused stale sentinel to be detected as unclean exit, got %+v", prevReuse)
	}
}

func TestInitSuppressSyntheticUncleanExitPreservesRealCrashes(t *testing.T) {
	// 1. 开发态热重载强杀：仅残留死 PID 哨兵与 0 字节崩溃占位文件 -> 不应合成 unclean_exit 误报或落盘垃圾报告
	devDir := t.TempDir()
	crashesDir := filepath.Join(devDir, "crashes")
	if err := os.MkdirAll(crashesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	emptyRT := filepath.Join(crashesDir, "runtime_crash_20261209_010000_pid999999.log")
	if err := os.WriteFile(emptyRT, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sent := SessionSentinel{
		Schema:           SessionSentinelSchema,
		SessionID:        "dev_hot_reload",
		PID:              999999,
		StartedAt:        time.Now().UTC().Add(-2 * time.Minute),
		AppVersion:       "v3",
		BuildProfile:     "dev",
		DataMode:         "dev",
		RuntimeCrashFile: emptyRT,
	}
	raw, _ := json.Marshal(sent)
	if err := os.WriteFile(filepath.Join(devDir, SessionSentinelFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	prev, err := Init(Options{
		LogsDir:                      devDir,
		Level:                        LevelInfo,
		EnableSentinel:               true,
		SuppressSyntheticUncleanExit: true,
		AppVersion:                   "v3",
		BuildProfile:                 "dev",
		DataMode:                     "dev",
	})
	if err != nil {
		t.Fatalf("Init devDir: %v", err)
	}
	defer Close()
	if prev != nil {
		t.Fatalf("expected synthetic unclean_exit suppressed in dev mode, got %+v", prev)
	}
	if _, serr := os.Stat(emptyRT); !os.IsNotExist(serr) {
		t.Fatalf("expected empty runtime crash placeholder removed, stat err=%v", serr)
	}
	if list, lerr := ListCrashReports(crashesDir); lerr != nil || len(list) != 0 {
		t.Fatalf("expected 0 synthetic crash reports written in dev mode, got list=%+v err=%v", list, lerr)
	}
	_ = Close()

	// 2. 开发态发生真实 runtime 崩溃（非空崩溃堆栈文件）：即使 SuppressSyntheticUncleanExit=true 也必须完整上报
	realDir := t.TempDir()
	realCrashes := filepath.Join(realDir, "crashes")
	if err := os.MkdirAll(realCrashes, 0o755); err != nil {
		t.Fatal(err)
	}
	realRT := filepath.Join(realCrashes, "runtime_crash_20261209_010100_pid999998.log")
	if err := os.WriteFile(realRT, []byte("fatal error: unexpected signal during runtime execution\ngoroutine 1 [running]:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	realSent := SessionSentinel{
		Schema:           SessionSentinelSchema,
		SessionID:        "dev_real_crash",
		PID:              999998,
		StartedAt:        time.Now().UTC().Add(-1 * time.Minute),
		AppVersion:       "v3",
		BuildProfile:     "dev",
		DataMode:         "dev",
		RuntimeCrashFile: realRT,
	}
	rawReal, _ := json.Marshal(realSent)
	if err := os.WriteFile(filepath.Join(realDir, SessionSentinelFileName), rawReal, 0o600); err != nil {
		t.Fatal(err)
	}
	prevReal, err := Init(Options{
		LogsDir:                      realDir,
		Level:                        LevelInfo,
		EnableSentinel:               true,
		SuppressSyntheticUncleanExit: true,
		AppVersion:                   "v3",
		BuildProfile:                 "dev",
		DataMode:                     "dev",
	})
	if err != nil {
		t.Fatalf("Init realDir: %v", err)
	}
	defer Close()
	if prevReal == nil || prevReal.Kind != CrashKindRuntime {
		t.Fatalf("expected real runtime crash surfaced even in dev mode, got %+v", prevReal)
	}
	_ = Close()

	// 3. 共用 --data-dir 目录时，正式版异常退出后由开发版启动：绝不可吞掉正式版的无堆栈 unclean_exit
	for _, prevProfile := range []string{"release", ""} {
		sharedDir := t.TempDir()
		relSent := SessionSentinel{
			Schema:       SessionSentinelSchema,
			SessionID:    "release_unclean_" + prevProfile,
			PID:          999997,
			StartedAt:    time.Now().UTC().Add(-5 * time.Minute),
			AppVersion:   "v3",
			BuildProfile: prevProfile,
			DataMode:     "custom",
		}
		rawRel, _ := json.Marshal(relSent)
		if err := os.WriteFile(filepath.Join(sharedDir, SessionSentinelFileName), rawRel, 0o600); err != nil {
			t.Fatal(err)
		}
		prevRel, err := Init(Options{
			LogsDir:                      sharedDir,
			Level:                        LevelInfo,
			EnableSentinel:               true,
			SuppressSyntheticUncleanExit: true,
			AppVersion:                   "v3",
			BuildProfile:                 "dev",
			DataMode:                     "custom",
		})
		if err != nil {
			t.Fatalf("Init sharedDir (%q): %v", prevProfile, err)
		}
		_ = Close()
		if prevRel == nil || prevRel.Kind != CrashKindUncleanExit {
			t.Fatalf("expected release/unknown (%q) unclean_exit preserved when dev starts on shared dir, got %+v", prevProfile, prevRel)
		}
	}
}

func TestRedactStringGatingCoverageAndLoggerCache(t *testing.T) {
	// Verify every regex branch still redacts after keyword/byte gating.
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{"pem_trunc", "-----BEGIN EC PRIVATE KEY-----\nMIIEowIBAAKCAQEA1234567890", "MIIEowIBAAKCAQEA1234567890"},
		{"auth_header_upper", "PROXY-AUTHORIZATION: BASIC dXNlcjpwYXNzMTIzNA==", "dXNlcjpwYXNzMTIzNA=="},
		{"inline_basic", "header Basic dXNlcjpwYXNzMTIzNA==", "dXNlcjpwYXNzMTIzNA=="},
		{"gsk_key", "key gsk_1234567890abcdef", "gsk_1234567890abcdef"},
		{"xai_key", "key xai-1234567890abcdef", "xai-1234567890abcdef"},
		{"gh_pat", "pat github_pat_1234567890abcdef", "github_pat_1234567890abcdef"},
		{"aiza", "google AIzaSyA1234567890abcd", "AIzaSyA1234567890abcd"},
		{"xoxb", "slack xoxb-1234567890-abcdef", "xoxb-1234567890-abcdef"},
		{"glpat", "gitlab glpat-1234567890abcd", "glpat-1234567890abcd"},
		{"hf_tok", "hf hf_1234567890abcdef12", "hf_1234567890abcdef12"},
		{"json_cookie", `{"cookie":"session_val_987654"}`, "session_val_987654"},
		{"eq_cred", "my_credential=superSecretCred99", "superSecretCred99"},
		{"colon_cookie", "set-cookie: sid=cookieSecret777", "cookieSecret777"},
		{"cli_secret", "tool --api-key myCliApiSecret888", "myCliApiSecret888"},
		{"curl_user_upper", "CURL -U bob:myUpperCurlPass99 https://example.com", "myUpperCurlPass99"},
		{"unicode_fold", "api_\u212aey=unicodeFoldSecret123", "unicodeFoldSecret123"},
	}
	for _, tc := range cases {
		out := RedactString(tc.input)
		if strings.Contains(out, tc.secret) {
			t.Errorf("[%s] secret %q leaked in %q", tc.name, tc.secret, out)
		}
	}

	// Clean strings must pass through untouched.
	clean := "gateway listening on 127.0.0.1:8080 (status=ok, latency=12ms)"
	if got := RedactString(clean); got != clean {
		t.Fatalf("clean log altered: got %q want %q", got, clean)
	}

	// Component loggers must be cached per active system and reset across Init.
	l1 := L("cache_probe")
	l2 := L("cache_probe")
	if l1 != l2 {
		t.Fatalf("expected L(component) to return cached *slog.Logger pointer")
	}
	_, err := Init(Options{Level: LevelInfo})
	if err != nil {
		t.Fatalf("Init memory system: %v", err)
	}
	defer Close()
	l3 := L("cache_probe")
	if l3 == l1 {
		t.Fatalf("expected Init to reset component logger cache")
	}
}
