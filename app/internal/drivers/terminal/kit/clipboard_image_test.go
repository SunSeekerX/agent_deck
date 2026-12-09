package termkit

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 12, G: 120, B: 240, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

func TestClipboardImageValidationNextAvailableAndPrune(t *testing.T) {
	t.Parallel()

	pngBytes := makeTestPNGBytes(t)
	if !IsValidPNG(pngBytes) {
		t.Fatal("expected valid PNG bytes to pass IsValidPNG")
	}
	if IsValidPNG([]byte("not a png")) || IsValidPNG(nil) {
		t.Fatal("expected non-PNG bytes to fail IsValidPNG")
	}

	dir := t.TempDir()
	p0, err := NextAvailableImagePath(dir, "image", ".png")
	if err != nil || filepath.Base(p0) != "image.png" {
		t.Fatalf("first image path = (%q, %v), want image.png", p0, err)
	}
	if err := SaveClipboardImageAtomic(p0, pngBytes); err != nil {
		t.Fatalf("SaveClipboardImageAtomic failed: %v", err)
	}
	got, err := os.ReadFile(p0)
	if err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("saved PNG mismatch: err=%v len=%d", err, len(got))
	}

	p1, err := NextAvailableImagePath(dir, "image", ".png")
	if err != nil || filepath.Base(p1) != "image_1.png" {
		t.Fatalf("second image path = (%q, %v), want image_1.png", p1, err)
	}
	if err := SaveClipboardImageAtomic(p1, pngBytes); err != nil {
		t.Fatalf("save second image: %v", err)
	}
	p2, err := NextAvailableImagePath(dir, "image", ".png")
	if err != nil || filepath.Base(p2) != "image_2.png" {
		t.Fatalf("third image path = (%q, %v), want image_2.png", p2, err)
	}

	// Test temp save + pruning old clipboard_*.png without deleting unrelated files.
	tmpBase := t.TempDir()
	now := time.Date(2026, 12, 8, 21, 30, 0, 0, time.UTC)
	saved, err := SaveClipboardImageToTemp(tmpBase, pngBytes, now)
	if err != nil {
		t.Fatalf("SaveClipboardImageToTemp failed: %v", err)
	}
	clipDir := filepath.Dir(saved)
	stalePath := filepath.Join(clipDir, "clipboard_20250101_000000_aaaa.png")
	keepOther := filepath.Join(clipDir, "user_note.png")
	if err := SaveClipboardImageAtomic(stalePath, pngBytes); err != nil {
		t.Fatal(err)
	}
	if err := SaveClipboardImageAtomic(keepOther, pngBytes); err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(stalePath, oldTime, oldTime)
	_ = os.Chtimes(keepOther, oldTime, oldTime)

	PruneClipboardImageDir(clipDir, now, 10, 7*24*time.Hour)
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("expected stale clipboard png to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(keepOther); err != nil {
		t.Fatalf("unrelated user file must not be pruned, err=%v", err)
	}
	if _, err := os.Stat(saved); err != nil {
		t.Fatalf("recent clipboard png must be preserved, err=%v", err)
	}
}

func TestResolveDialogDefaultDirForTerminalAndKittyMode(t *testing.T) {
	t.Parallel()

	if got := ResolveDialogDefaultDirForTerminal("/mnt/d/code/app", true, "Ubuntu"); got != `D:\code\app` {
		t.Fatalf("wsl /mnt/d dir = %q, want D:\\code\\app", got)
	}
	if got := ResolveDialogDefaultDirForTerminal("/home/ssx/work", true, "Ubuntu"); got != `\\wsl.localhost\Ubuntu\home\ssx\work` {
		t.Fatalf("wsl unix dir = %q", got)
	}
	if got := ResolveDialogDefaultDirForTerminal(`D:\code\ssx\agent_deck`, false, ""); got != filepath.Clean(`D:\code\ssx\agent_deck`) {
		t.Fatalf("windows dir = %q", got)
	}

	if active, found := HasKittyPasteEventsMode([]byte("hello \x1b[?5522h")); !found || !active {
		t.Fatalf("expected kitty paste mode enabled, got active=%v found=%v", active, found)
	}
	if active, found := HasKittyPasteEventsMode([]byte("\x1b[?5522h...\x1b[?5522l")); !found || active {
		t.Fatalf("expected kitty paste mode disabled, got active=%v found=%v", active, found)
	}
	if _, found := HasKittyPasteEventsMode([]byte("plain text")); found {
		t.Fatal("expected plain text not to report kitty paste mode change")
	}
}

type waitResizeMockConn struct {
	payload []byte
	read    bool
}

func (c *waitResizeMockConn) Read(p []byte) (int, error) {
	if c.read {
		return 0, io.EOF
	}
	c.read = true
	return copy(p, c.payload), nil
}
func (c *waitResizeMockConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *waitResizeMockConn) Close() error                { return nil }

func TestReconnectableConnWaitForInitialResize(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var gotCols, gotRows int
	rc := NewReconnectableConn(ReconnectableOptions{
		InitialCols:          80,
		InitialRows:          24,
		WaitForInitialResize: 300 * time.Millisecond,
		DisableKeepAlive:     true,
		Spawn: func(cols, rows int) (io.ReadWriteCloser, func() int, error) {
			mu.Lock()
			gotCols, gotRows = cols, rows
			mu.Unlock()
			return &waitResizeMockConn{payload: []byte("ready")}, func() int { return 0 }, nil
		},
	})
	defer func() { _ = rc.Close() }()

	done := make(chan string, 1)
	go func() {
		buf := make([]byte, 32)
		n, _ := rc.Read(buf)
		done <- string(buf[:n])
	}()

	// Transient tiny 1x1 layout should not prematurely wake initial spawn.
	time.Sleep(20 * time.Millisecond)
	_ = rc.Resize(1, 1)
	time.Sleep(15 * time.Millisecond)
	mu.Lock()
	premature := gotCols != 0
	mu.Unlock()
	if premature {
		t.Fatalf("degenerate 1x1 resize prematurely spawned PTY at %dx%d", gotCols, gotRows)
	}

	// Real bottom dock size wakes spawn immediately at 142x11.
	_ = rc.Resize(142, 11)
	select {
	case out := <-done:
		if out != "ready" {
			t.Fatalf("unexpected read output %q", out)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Read after initial Resize")
	}
	mu.Lock()
	c, r := gotCols, gotRows
	mu.Unlock()
	if c != 142 || r != 11 {
		t.Fatalf("expected spawn at 142x11, got %dx%d", c, r)
	}
}

func TestReserveAndSaveClipboardImageConcurrent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pngBytes := makeTestPNGBytes(t)
	const workers = 8
	paths := make([]string, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			paths[idx], errs[idx] = ReserveAndSaveClipboardImage(dir, "image", ".png", pngBytes)
		}(i)
	}
	close(start)
	wg.Wait()

	seen := make(map[string]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if seen[paths[i]] {
			t.Fatalf("duplicate reserved filename across concurrent saves: %q", paths[i])
		}
		seen[paths[i]] = true
		data, err := os.ReadFile(paths[i])
		if err != nil || !IsValidPNG(data) {
			t.Fatalf("saved image %q unreadable or invalid PNG: err=%v len=%d", paths[i], err, len(data))
		}
	}
	if len(seen) != workers {
		t.Fatalf("expected %d distinct saved image files, got %d", workers, len(seen))
	}
}
