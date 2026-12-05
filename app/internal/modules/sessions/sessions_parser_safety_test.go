package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

// TestAuditShellQuoteNeutralizesInjectionAndSpaces 回归测试 #15 & #26
func TestAuditShellQuoteNeutralizesInjectionAndSpaces(t *testing.T) {
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows}
	wslEnv := envscan.Environment{ID: "wsl:ubuntu:ssx", Kind: envscan.KindWSL}

	// 安全无元字符 ID 保持简洁可读
	if got := QuoteShellArg(winEnv, "7f8e9a12-4c3b-4d21-9012-abcdef012345"); got != "7f8e9a12-4c3b-4d21-9012-abcdef012345" {
		t.Fatalf("expected clean UUID unquoted, got %q", got)
	}

	// 含 Shell 注入载荷与单引号必须按对应 Shell 语法严格单引号转义
	payload := "abc$(calc); rm -rf '/tmp/x'"
	winQuoted := QuoteShellArg(winEnv, payload)
	if !strings.HasPrefix(winQuoted, "'") || !strings.HasSuffix(winQuoted, "'") || !strings.Contains(winQuoted, "''/tmp/x''") {
		t.Fatalf("unexpected PowerShell quoting for injection payload: %q", winQuoted)
	}
	wslQuoted := QuoteShellArg(wslEnv, payload)
	if !strings.HasPrefix(wslQuoted, "'") || !strings.HasSuffix(wslQuoted, "'") || !strings.Contains(wslQuoted, `'\''/tmp/x'\''`) {
		t.Fatalf("unexpected POSIX quoting for injection payload: %q", wslQuoted)
	}

	// 含空格路径必须加引号
	if got := QuoteShellArg(wslEnv, "/home/u/my sessions/s1.jsonl"); got != "'/home/u/my sessions/s1.jsonl'" {
		t.Fatalf("expected spaced path quoted, got %q", got)
	}

	// WSL UNC 路径必须转为 Linux 内部路径
	unc := `\\wsl.localhost\Ubuntu-24.04\home\ssx\.pi\sessions\my sess.jsonl`
	if linuxPath := WSLPathForCommand(wslEnv, unc); linuxPath != "/home/ssx/.pi/sessions/my sess.jsonl" {
		t.Fatalf("expected Linux path from WSL UNC, got %q", linuxPath)
	}
	uncDollar := `\\wsl$\Debian\home\dev\.omp\s1.jsonl`
	if linuxPath := WSLPathForCommand(wslEnv, uncDollar); linuxPath != "/home/dev/.omp/s1.jsonl" {
		t.Fatalf("expected Linux path from \\\\wsl$ UNC, got %q", linuxPath)
	}
}

// TestAuditKiroResumeUsesResumeIDAndQuotes 回归测试 #25 & #15
func TestAuditKiroResumeUsesResumeIDAndQuotes(t *testing.T) {
	home := t.TempDir()
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	sessDir := filepath.Join(home, ".kiro", "sessions", "cli")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(sessDir, "chat_1.json")
	body := `{"id":"kiro-sess-42; echo pwn","title":"Kiro Test","messages":[{"role":"user","content":"hello"}]}`
	if err := os.WriteFile(sessFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	list := scanKiroCached(env, nil)
	if len(list) != 1 {
		t.Fatalf("expected 1 kiro session, got %d", len(list))
	}
	cmd := list[0].ResumeCommand
	if !strings.HasPrefix(cmd, "kiro-cli chat --resume-id ") {
		t.Fatalf("expected kiro-cli chat --resume-id prefix, got %q", cmd)
	}
	if !strings.Contains(cmd, "'kiro-sess-42; echo pwn'") {
		t.Fatalf("expected malicious kiro session ID single-quoted, got %q", cmd)
	}
}

// TestAuditStoreBodyIndexAndFTS5FullTextSearch 回归测试 #23：
// 同步元数据后可识别未索引正文会话，写入正文后 FTS5 即可检索正文中未出现在标题里的关键词，且未改动文件不会重复回查。
func TestAuditStoreBodyIndexAndFTS5FullTextSearch(t *testing.T) {
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	meta := SessionMeta{
		Key:          "windows:codex:s1",
		AgentID:      "codex",
		AgentName:    "Codex CLI",
		EnvID:        "windows",
		EnvLabel:     "Windows",
		SessionID:    "s1",
		Title:        "日常排查",
		Summary:      "简短摘要",
		SourcePath:   "D:/fake/s1.jsonl",
		SourceSize:   512,
		SourceMtime:  1733000000000,
		LastActiveAt: 1733000000000,
	}
	if _, _, err := store.SyncSessionsIncremental([]SessionMeta{meta}); err != nil {
		t.Fatal(err)
	}

	need, err := store.SessionsNeedingBodyIndex(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(need) != 1 || need[0].Key != meta.Key {
		t.Fatalf("expected 1 session needing body index, got %+v", need)
	}

	// 写入正文索引（含标题与摘要里都没有的关键词）
	if err := store.IndexSessionContent(meta, "这里包含核心排障关键字 QuantumFluxSignature9981 与详细堆栈"); err != nil {
		t.Fatal(err)
	}

	// 再次查询未索引队列应为空（相同 SourceMtime 不重复解析）
	need2, err := store.SessionsNeedingBodyIndex(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(need2) != 0 {
		t.Fatalf("expected 0 sessions needing body index after indexing, got %+v", need2)
	}

	// FTS5 应能直接搜到正文关键词
	found, err := store.Search(SearchQuery{Text: "QuantumFluxSignature9981"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Key != meta.Key {
		t.Fatalf("expected FTS5 body search hit for %q, got %+v", meta.Key, found)
	}
}

// TestStartupSQLiteMultiSessionCacheAndWALInvalidation 验证启动磁盘 IO 优化：
// 多会话 SQLite 数据库未变化时直接命中缓存（不打开 SQLite），一旦 -wal 发生变化立即失效穿透。
func TestStartupSQLiteMultiSessionCacheAndWALInvalidation(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "opencode.db")
	if err := os.WriteFile(dbPath, []byte("sqlite-placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	sz, mtime, ok := effectiveSQLiteStat(dbPath)
	if !ok {
		t.Fatal("expected effectiveSQLiteStat ok")
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Win"}
	cached := []SessionMeta{
		{
			Key:         "windows:opencode:s1",
			AgentID:     "opencode",
			EnvID:       "windows",
			SessionID:   "s1",
			SourcePath:  formatOpenCodeSQLiteSource(dbPath, "s1"),
			SourceSize:  sz,
			SourceMtime: mtime,
			Format:      "opencode-sqlite",
		},
		{
			Key:         "windows:opencode:s2",
			AgentID:     "opencode",
			EnvID:       "windows",
			SessionID:   "s2",
			SourcePath:  formatOpenCodeSQLiteSource(dbPath, "s2"),
			SourceSize:  sz,
			SourceMtime: mtime,
			Format:      "opencode-sqlite",
		},
	}

	sc := newScanCache(cached)
	hit, ok := sc.hitMulti(env, "opencode", dbPath, sz, mtime)
	if !ok || len(hit) != 2 {
		t.Fatalf("expected multi-session SQLite cache hit with 2 items, got ok=%v len=%d", ok, len(hit))
	}

	// 写入 -wal 后 effectiveSQLiteStat 变化，缓存自动失效
	walPath := dbPath + "-wal"
	if err := os.WriteFile(walPath, []byte("wal-frame-delta"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(walPath, future, future)

	sz2, mtime2, ok2 := effectiveSQLiteStat(dbPath)
	if !ok2 || (sz2 == sz && mtime2 == mtime) {
		t.Fatalf("expected WAL write to change effectiveSQLiteStat, before=(%d,%d) after=(%d,%d)", sz, mtime, sz2, mtime2)
	}
	if _, stillHit := sc.hitMulti(env, "opencode", dbPath, sz2, mtime2); stillHit {
		t.Fatal("expected cache miss after WAL modification")
	}
}
