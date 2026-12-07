package termkit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSessionStateStoreSaveLoadTruncateAndSecurity(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionStateStore(dir)

	root := NewLeaf("p1")
	root.SplitPane("p1", "p_admin", SplitHorizontal)
	root.Ratio = 60

	savedAt := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
	layout := PersistedTerminalLayout{
		Version:         1,
		SavedAt:         savedAt,
		ActiveSessionID: "sess-1",
		Sessions: []PersistedSessionSpec{
			{
				ID:           "sess-1",
				WorkspaceID:  "ws-1",
				Title:        "AgentDeck Dev",
				TabColor:     "#2563EB",
				ActivePaneID: "p1",
				Root:         root,
				Pinned:       true,
				Order:        0,
				Panes: []PersistedPaneSpec{
					{
						PaneID:     "p1",
						ProfileID:  "builtin:pwsh",
						Program:    "pwsh.exe",
						Args:       []string{"-NoLogo"},
						WorkDir:    `D:\code\ssx\agent_deck`,
						DisplayDir: `D:\code\ssx\agent_deck`,
						Title:      "Main Shell",
						Elevated:   false,
					},
					{
						PaneID:     "p_admin",
						ProfileID:  "builtin:pwsh",
						Program:    "pwsh.exe",
						WorkDir:    `C:\Windows\System32`,
						Title:      "Admin Shell",
						Elevated:   true,
						BufferFile: "buf_p_admin.vt", // 即使预填也必须被强制清除
					},
				},
			},
		},
	}

	// 写入一个过期的孤儿缓冲文件，以及一个假装存在的旧提权窗格缓冲文件
	if err := os.MkdirAll(store.BuffersDir(), 0o755); err != nil {
		t.Fatalf("mkdir buffers: %v", err)
	}
	orphanPath := filepath.Join(store.BuffersDir(), "buf_orphan_old.vt")
	staleAdminPath := filepath.Join(store.BuffersDir(), "buf_p_admin.vt")
	if err := os.WriteFile(orphanPath, []byte("old-data"), 0o644); err != nil {
		t.Fatalf("write orphan: %v", err)
	}
	if err := os.WriteFile(staleAdminPath, []byte("old-admin-secret"), 0o644); err != nil {
		t.Fatalf("write stale admin: %v", err)
	}

	// p1 缓冲超过 64 字节上限，验证尾部换行对齐截断
	p1Buf := []byte("line-0001-discard\nline-0002-discard\n\x1b[32mline-0003-keep\x1b[m\nline-0004-keep\n")
	adminBuf := []byte("SUPER-SECRET-ADMIN-TOKEN")
	err := store.SaveLayoutAndBuffers(layout, map[string][]byte{
		"p1":      p1Buf,
		"p_admin": adminBuf,
	}, 48)
	if err != nil {
		t.Fatalf("SaveLayoutAndBuffers failed: %v", err)
	}

	// 读取并校验布局
	loaded, err := store.LoadLayout()
	if err != nil {
		t.Fatalf("LoadLayout failed: %v", err)
	}
	if loaded.ActiveSessionID != "sess-1" || len(loaded.Sessions) != 1 || len(loaded.Sessions[0].Panes) != 2 {
		t.Fatalf("unexpected loaded layout: %+v", loaded)
	}
	if loaded.Sessions[0].Root == nil || loaded.Sessions[0].Root.Ratio != 60 {
		t.Fatalf("expected split tree root persisted, got %+v", loaded.Sessions[0].Root)
	}

	p1Spec := loaded.Sessions[0].Panes[0]
	adminSpec := loaded.Sessions[0].Panes[1]
	if p1Spec.BufferFile != "buf_p1.vt" {
		t.Fatalf("p1 BufferFile = %q, want buf_p1.vt", p1Spec.BufferFile)
	}
	if adminSpec.BufferFile != "" {
		t.Fatalf("elevated pane must not persist BufferFile, got %q", adminSpec.BufferFile)
	}

	// 校验 p1 缓冲已按行边界安全截断且长度 <= 48
	gotBuf, err := store.LoadBuffer(p1Spec.BufferFile)
	if err != nil {
		t.Fatalf("LoadBuffer failed: %v", err)
	}
	if len(gotBuf) > 48 {
		t.Fatalf("truncated buffer len = %d, want <= 48", len(gotBuf))
	}
	if !bytes.HasPrefix(gotBuf, []byte("\x1b[32mline-0003-keep")) && !bytes.HasPrefix(gotBuf, []byte("line-0004-keep")) {
		t.Fatalf("expected line-aligned tail truncation, got %q", string(gotBuf))
	}
	if !bytes.Contains(gotBuf, []byte("line-0004-keep\n")) {
		t.Fatalf("expected newest line retained, got %q", string(gotBuf))
	}

	// 校验孤儿文件与提权旧缓冲均已清理
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("expected orphan buffer removed, stat err=%v", err)
	}
	if _, err := os.Stat(staleAdminPath); !os.IsNotExist(err) {
		t.Fatalf("expected elevated pane buffer absent/removed, stat err=%v", err)
	}

	// 校验路径穿越防御
	if _, err := store.LoadBuffer("../terminal_layout.json"); err == nil {
		t.Fatalf("expected path traversal LoadBuffer to fail")
	}
}

func TestTruncateVTBufferTailPreservesUTF8OnSingleLongLine(t *testing.T) {
	// 无换行符纯多字节中文，截断起点落在 UTF-8 续字节时必须前移至合法 rune 起点
	raw := []byte(strings.Repeat("中", 40)) // 120 字节
	got := truncateVTBufferTail(raw, 10)
	if len(got) > 10 || len(got) == 0 {
		t.Fatalf("unexpected truncated len = %d", len(got))
	}
	if !utf8.Valid(got) {
		t.Fatalf("truncated tail produced invalid UTF-8: %x", got)
	}
	if string(got) != "中中中" {
		t.Fatalf("got %q, want %q", string(got), "中中中")
	}
}

func TestFormatRestoredBanner(t *testing.T) {
	ts := time.Date(2026, 12, 6, 8, 9, 10, 0, time.UTC)
	got := string(FormatRestoredBanner(ts, "Session Restored"))
	want := "\x1b[100;37m  [Session Restored 2026-12-06 08:09:10]\x1b[K\x1b[m\r\n"
	if got != want {
		t.Fatalf("FormatRestoredBanner = %q, want %q", got, want)
	}

	// 确认控制字符注入会被清洗
	injected := string(FormatRestoredBanner(ts, "Restored\x1b[31m\n"))
	if strings.Count(injected, "\x1b") != 3 { // 仅允许固定 3 个模板 ESC 序列
		t.Fatalf("unexpected ESC injection in banner: %q", injected)
	}
}

func TestClosedHistoryStackTrim150To100AndConcurrency(t *testing.T) {
	stack := NewClosedHistoryStack()
	if _, ok := stack.Pop(); ok || stack.Len() != 0 {
		t.Fatal("expected empty stack pop to return false")
	}

	// 压满 150 条时不触发裁剪
	for i := 1; i <= MaxClosedHistory; i++ {
		stack.Push(ClosedEntry{
			Kind:      "session",
			SessionID: fmt.Sprintf("s-%d", i),
			Buffer:    []byte(fmt.Sprintf("buf-%d", i)),
		})
	}
	if stack.Len() != MaxClosedHistory {
		t.Fatalf("Len after 150 pushes = %d, want %d", stack.Len(), MaxClosedHistory)
	}

	// 第 151 条压栈触发 150 -> 100 裁剪，保留最新的 #52..#151
	stack.Push(ClosedEntry{
		Kind:      "session",
		SessionID: "s-151",
		Buffer:    []byte("buf-151"),
	})
	if stack.Len() != TrimmedClosedHistory {
		t.Fatalf("Len after 151st push = %d, want %d", stack.Len(), TrimmedClosedHistory)
	}

	top, ok := stack.Pop()
	if !ok || top.SessionID != "s-151" || string(top.Buffer) != "buf-151" {
		t.Fatalf("unexpected top entry: %+v ok=%v", top, ok)
	}

	// 弹出剩余 99 条，最旧一条应为 s-52
	var oldest ClosedEntry
	for stack.Len() > 0 {
		oldest, ok = stack.Pop()
		if !ok {
			t.Fatal("unexpected empty pop")
		}
	}
	if oldest.SessionID != "s-52" {
		t.Fatalf("oldest retained entry = %q, want s-52", oldest.SessionID)
	}

	// 并发安全压栈与清理
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				stack.Push(ClosedEntry{Kind: "pane", SessionID: fmt.Sprintf("g%d-%d", id, j)})
			}
		}(g)
	}
	wg.Wait()
	if stack.Len() == 0 || stack.Len() > MaxClosedHistory {
		t.Fatalf("unexpected concurrent stack len: %d", stack.Len())
	}
	stack.Clear()
	if stack.Len() != 0 {
		t.Fatalf("expected 0 after Clear, got %d", stack.Len())
	}
}

func TestAdaptiveScrollbackBytes(t *testing.T) {
	cases := []struct {
		panes int
		want  int
	}{
		{0, 128 << 20},
		{1, 128 << 20},
		{8, 128 << 20},
		{9, 128 << 20},
		{16, 128 << 20},
		{17, 64 << 20},
		{32, 64 << 20},
	}
	for _, tc := range cases {
		if got := AdaptiveScrollbackBytes(tc.panes); got != tc.want {
			t.Errorf("AdaptiveScrollbackBytes(%d) = %d, want %d", tc.panes, got, tc.want)
		}
	}
	if got := ResolveScrollbackBytes(-1, 1); got != -1 {
		t.Errorf("ResolveScrollbackBytes(-1, 1) = %d, want -1", got)
	}
	if got := ResolveScrollbackBytes(0, 1); got != 128<<20 {
		t.Errorf("ResolveScrollbackBytes(0, 1) = %d, want 128MiB", got)
	}
	if got := ResolveScrollbackBytes(256, 20); got != 256<<20 {
		t.Errorf("ResolveScrollbackBytes(256, 20) = %d, want 256MiB", got)
	}
	if got := ResolveScrollbackBytes(1, 1); got != 4<<20 {
		t.Errorf("ResolveScrollbackBytes(1, 1) clamp = %d, want 4MiB", got)
	}
	if got := ResolveScrollbackBytes(9999, 1); got != 512<<20 {
		t.Errorf("ResolveScrollbackBytes(9999, 1) clamp = %d, want 512MiB", got)
	}
}
