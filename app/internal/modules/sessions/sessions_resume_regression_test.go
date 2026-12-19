package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"agent_deck/internal/core/env"
)

// TestRecheck29UpgradeCacheResumeCommand 回归测试 #9：
// 无论来自缓存命中（ScanAllWithCache）还是数据库载入（OpenStore / LoadAllSessions），旧版不安全或过时 ResumeCommand 都必须被自动升级修复。
func TestRecheck29UpgradeCacheResumeCommand(t *testing.T) {
	home := t.TempDir()
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: home, Available: true}
	wslEnv := envscan.Environment{ID: "wsl:ubuntu:ssx", Kind: envscan.KindWSL, Label: "WSL · Ubuntu", HomeDir: home, Available: true}

	// 1. 构造真实 Kiro CLI 会话文件 + 旧缓存（含过时的 kiro-cli chat --resume）
	kiroDir := filepath.Join(home, ".kiro", "sessions", "cli")
	if err := os.MkdirAll(kiroDir, 0o755); err != nil {
		t.Fatal(err)
	}
	kiroFile := filepath.Join(kiroDir, "s1.json")
	if err := os.WriteFile(kiroFile, []byte(`{"id":"kiro-id; calc","title":"Kiro","messages":[{"role":"user","content":"hi"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	kInfo, _ := os.Stat(kiroFile)

	// 2. 构造真实 Codex 会话文件 + 旧缓存（含未转义的注入 ID）
	codexDir := filepath.Join(home, ".codex", "sessions")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexFile := filepath.Join(codexDir, "rollout-1.jsonl")
	if err := os.WriteFile(codexFile, []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"bad; echo pwn\",\"cwd\":\"D:/repo\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cInfo, _ := os.Stat(codexFile)

	// 3. 构造 Pi WSL 会话的旧缓存（含未转换的 \\wsl.localhost UNC 路径）
	piFile := filepath.Join(home, ".pi", "sessions", "my sess.jsonl")
	if err := os.MkdirAll(filepath.Dir(piFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(piFile, []byte("{\"type\":\"session\",\"id\":\"pi-1\",\"title\":\"Pi\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pInfo, _ := os.Stat(piFile)

	staleCached := []SessionMeta{
		{
			Key:           "windows:kiro:kiro-id; calc",
			AgentID:       "kiro",
			EnvID:         "windows",
			SessionID:     "kiro-id; calc",
			SourcePath:    kiroFile,
			SourceSize:    kInfo.Size(),
			SourceMtime:   kInfo.ModTime().UnixMilli(),
			Format:        "kiro-cli-json",
			ResumeCommand: "kiro-cli chat --resume", // 旧版不安全/不精准命令
		},
		{
			Key:           "windows:codex:bad; echo pwn",
			AgentID:       "codex",
			EnvID:         "windows",
			SessionID:     "bad; echo pwn",
			SourcePath:    codexFile,
			SourceSize:    cInfo.Size(),
			SourceMtime:   cInfo.ModTime().UnixMilli(),
			Format:        "codex-jsonl",
			ResumeCommand: "codex resume bad; echo pwn", // 旧版未转义命令
		},
		{
			Key:           "wsl:ubuntu:ssx:pi:pi-1",
			AgentID:       "pi",
			EnvID:         "wsl:ubuntu:ssx",
			SessionID:     "pi-1",
			SourcePath:    piFile,
			SourceSize:    pInfo.Size(),
			SourceMtime:   pInfo.ModTime().UnixMilli(),
			Format:        "pi-jsonl",
			ResumeCommand: `pi --session \\wsl.localhost\Ubuntu\home\u\my sess.jsonl`, // 旧版未转义 UNC
		},
	}

	got := ScanAllWithCache([]envscan.Environment{winEnv, wslEnv}, staleCached)
	byKey := map[string]SessionMeta{}
	for _, m := range got {
		byKey[m.Key] = m
	}
	if cmd := byKey["windows:kiro:kiro-id; calc"].ResumeCommand; !strings.HasPrefix(cmd, "kiro-cli chat --resume-id ") || !strings.Contains(cmd, "'kiro-id; calc'") {
		t.Fatalf("stale cached Kiro resume command was NOT upgraded: %q", cmd)
	}
	if cmd := byKey["windows:codex:bad; echo pwn"].ResumeCommand; cmd != "codex resume 'bad; echo pwn'" {
		t.Fatalf("stale cached Codex resume command was NOT quoted: %q", cmd)
	}
	if cmd := byKey["wsl:ubuntu:ssx:pi:pi-1"].ResumeCommand; strings.Contains(cmd, `\\wsl.localhost`) || !strings.Contains(cmd, `'`) {
		t.Fatalf("stale cached Pi resume command was NOT safely rebuilt: %q", cmd)
	}

	// 验证 WSL UNC 路径在 BuildSafeResumeCommand 下被转为 Linux 内部路径并单引号包裹
	piWSL := BuildSafeResumeCommand(wslEnv, SessionMeta{
		AgentID:    "pi",
		EnvID:      "wsl:ubuntu:ssx",
		SessionID:  "pi-unc",
		SourcePath: `\\wsl.localhost\Ubuntu\home\ssx\.pi\sessions\my sess.jsonl`,
	})
	if piWSL != "pi --session '/home/ssx/.pi/sessions/my sess.jsonl'" {
		t.Fatalf("expected WSL Linux quoted path for Pi, got %q", piWSL)
	}

	// Verify Antigravity CLI resume command is preserved and safely quoted.
	agyCmd := BuildSafeResumeCommand(wslEnv, SessionMeta{
		AgentID:   "antigravity",
		EnvID:     "wsl:ubuntu:ssx",
		SessionID: "conv-1234-abcd",
	})
	if agyCmd != "agy --conversation conv-1234-abcd" {
		t.Fatalf("expected safe agy resume command, got %q", agyCmd)
	}
	agyCLICmd := BuildSafeResumeCommand(winEnv, SessionMeta{
		AgentID:   "antigravity_cli",
		EnvID:     "windows",
		SessionID: "conv; echo pwn",
	})
	if agyCLICmd != "agy --conversation 'conv; echo pwn'" {
		t.Fatalf("expected quoted antigravity_cli resume command, got %q", agyCLICmd)
	}
}

// TestRecheck29LongConversationFullText 回归测试 #21：
// 超过 256KB 的长对话尾部关键词必须保留在 ExtractDetailPlainText 中，且超 8MB 极端长对话保留首尾且不切断 UTF-8 字符。
func TestRecheck29LongConversationFullText(t *testing.T) {
	filler := strings.Repeat("普通代码上下文与日志输出 filler_segment_0123456789 ", 10000) // ~500KB
	detail := SessionDetail{
		Messages: []SessionMessage{
			{Role: "user", PlainText: "START_TOKEN_ALPHA " + filler},
			{Role: "assistant", PlainText: "TAIL_KEYWORD_OMEGA_998877 最终排障结论"},
		},
	}
	plain := ExtractDetailPlainText(detail)
	if !strings.Contains(plain, "START_TOKEN_ALPHA") || !strings.Contains(plain, "TAIL_KEYWORD_OMEGA_998877") {
		t.Fatalf("long conversation tail keyword was truncated! len=%d", len(plain))
	}
	if !utf8.ValidString(plain) {
		t.Fatal("ExtractDetailPlainText produced invalid UTF-8")
	}

	// 极端 >8MB 文本：首尾窗口均必须可检索且合法 UTF-8
	huge := strings.Repeat("中文日志段落内容测试", 900000) // ~27MB
	hugeDetail := SessionDetail{
		Messages: []SessionMessage{
			{Role: "user", PlainText: "HEAD_ANCHOR_111 " + huge + " TAIL_ANCHOR_999"},
		},
	}
	hugePlain := ExtractDetailPlainText(hugeDetail)
	if !strings.Contains(hugePlain, "HEAD_ANCHOR_111") || !strings.Contains(hugePlain, "TAIL_ANCHOR_999") {
		t.Fatalf("extreme >8MB transcript lost head or tail anchor! len=%d", len(hugePlain))
	}
	if !utf8.ValidString(hugePlain) {
		t.Fatal("extreme >8MB ExtractDetailPlainText broke UTF-8 boundary")
	}
}

// TestRecheck29DisconnectPreservesCachedSessions 回归测试 #22：
// WSL 环境临时断连（Available=false 或 HomeDir 不可达）时，扫描与增量同步必须保留其既有缓存与索引，绝不误删；
// 同时在线 Windows 环境中真实删除的会话仍能正常清理。
func TestRecheck29DisconnectPreservesCachedSessions(t *testing.T) {
	winHome := t.TempDir()
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows", HomeDir: winHome, Available: true}
	wslOffline := envscan.Environment{ID: "wsl:ubuntu:ssx", Kind: envscan.KindWSL, Label: "WSL", HomeDir: filepath.Join(t.TempDir(), "nonexistent_wsl_mount"), Available: true}

	// Windows 侧先放一个会话，WSL 侧已有缓存会话
	winFile := filepath.Join(winHome, ".codex", "sessions", "win1.jsonl")
	if err := os.MkdirAll(filepath.Dir(winFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(winFile, []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"win-s1\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wInfo, _ := os.Stat(winFile)

	cached := []SessionMeta{
		{
			Key:         "windows:codex:win-s1",
			AgentID:     "codex",
			EnvID:       "windows",
			SessionID:   "win-s1",
			Title:       "Win Active",
			SourcePath:  winFile,
			SourceSize:  wInfo.Size(),
			SourceMtime: wInfo.ModTime().UnixMilli(),
		},
		{
			Key:         "wsl:ubuntu:ssx:codex:wsl-s1",
			AgentID:     "codex",
			EnvID:       "wsl:ubuntu:ssx",
			SessionID:   "wsl-s1",
			Title:       "WSL Cached History",
			SourcePath:  `\\wsl.localhost\Ubuntu\home\ssx\.codex\sessions\wsl-s1.jsonl`,
			SourceSize:  128,
			SourceMtime: 1733000000000,
		},
	}

	report := ScanAllWithCacheReport([]envscan.Environment{winEnv, wslOffline}, cached)
	if !report.ScannedEnvIDs["windows"] {
		t.Fatalf("expected windows marked scanned, got %+v", report.ScannedEnvIDs)
	}
	if !report.PreserveEnvIDs["wsl:ubuntu:ssx"] {
		t.Fatalf("expected unreachable WSL env marked preserved, got %+v", report.PreserveEnvIDs)
	}

	foundWSL := false
	for _, s := range report.Sessions {
		if s.Key == "wsl:ubuntu:ssx:codex:wsl-s1" {
			foundWSL = true
		}
	}
	if !foundWSL {
		t.Fatalf("disconnected WSL cached session was wiped instead of preserved! got=%+v", report.Sessions)
	}

	// 验证 SyncSessionsIncrementalScoped 在 WSL 完全缺席 envs 时仍保留 WSL，但删除 Windows 已删会话
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if _, _, err := store.SyncSessionsIncremental(cached); err != nil {
		t.Fatal(err)
	}
	// 删除 Windows 侧真实文件并只扫描 Windows
	_ = os.Remove(winFile)
	report2 := ScanAllWithCacheReport([]envscan.Environment{winEnv}, cached)
	if _, _, err := store.SyncSessionsIncrementalScoped(report2.Sessions, report2.ScannedEnvIDs, report2.PreserveEnvIDs); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadAllSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].Key != "wsl:ubuntu:ssx:codex:wsl-s1" {
		t.Fatalf("expected WSL session preserved and deleted Windows session pruned, got %+v", loaded)
	}

	// 验证 IndexSessionBodyIfExists 绝不复活已删除会话 (#20)
	updated, err := store.IndexSessionBodyIfExists(cached[0], "should not resurrect")
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("expected IndexSessionBodyIfExists to return updated=false for deleted session")
	}
	loaded2, _ := store.LoadAllSessions()
	if len(loaded2) != 1 {
		t.Fatalf("deleted session was resurrected by background body index: %+v", loaded2)
	}
}
