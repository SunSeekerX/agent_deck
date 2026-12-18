package termkit

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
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

func TestDecodeDIBToPNGFormats(t *testing.T) {
	t.Parallel()
	le := binary.LittleEndian

	t.Run("32bit_bottom_up_BI_RGB", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 40+2*2*4)
		le.PutUint32(dib[0:], 40)
		le.PutUint32(dib[4:], 2)
		le.PutUint32(dib[8:], 2) // bottom-up
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 32)
		le.PutUint32(dib[16:], dibCompRGB)
		// Bottom row (y=1): pixel(0,1) = B=10, G=20, R=30
		dib[40+0], dib[40+1], dib[40+2], dib[40+3] = 10, 20, 30, 0
		// Top row (y=0): pixel(0,0) = B=40, G=150, R=220
		dib[40+8+0], dib[40+8+1], dib[40+8+2], dib[40+8+3] = 40, 150, 220, 0

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("DecodeDIBToPNG failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got != (color.NRGBA{R: 220, G: 150, B: 40, A: 255}) {
			t.Fatalf("pixel(0,0)=%+v, want RGB(220,150,40,255)", got)
		}
	})

	t.Run("32bit_V5_bitfields_with_alpha_and_duplicate_mask_quirk", func(t *testing.T) {
		t.Parallel()
		// Simulate Windows synthesized CF_DIBV5 quirk: 124-byte header + repeated 12-byte masks + 1x1 top-down pixel.
		dib := make([]byte, 124+12+4)
		le.PutUint32(dib[0:], 124)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], ^uint32(0)) // height = -1 (top-down)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 32)
		le.PutUint32(dib[16:], dibCompBitfields)
		le.PutUint32(dib[40:], 0x00FF0000)
		le.PutUint32(dib[44:], 0x0000FF00)
		le.PutUint32(dib[48:], 0x000000FF)
		le.PutUint32(dib[52:], 0xFF000000)
		copy(dib[124:136], dib[40:52])
		// BGRA = (10, 80, 200, 128)
		dib[136], dib[137], dib[138], dib[139] = 10, 80, 200, 128

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("DecodeDIBToPNG V5 quirk failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got != (color.NRGBA{R: 200, G: 80, B: 10, A: 128}) {
			t.Fatalf("V5 pixel=%+v, want RGBA(200,80,10,128)", got)
		}
	})

	t.Run("24bit_BGR_and_BMP_wrapper", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 40+4) // 1x1 24-bit row padded to 4 bytes
		le.PutUint32(dib[0:], 40)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 24)
		dib[40], dib[41], dib[42] = 5, 100, 250

		bmp := make([]byte, 14+len(dib))
		bmp[0], bmp[1] = 'B', 'M'
		le.PutUint32(bmp[2:], uint32(len(bmp)))
		le.PutUint32(bmp[10:], 54)
		copy(bmp[14:], dib)

		pngBytes, err := BMPBytesToPNG(bmp)
		if err != nil {
			t.Fatalf("BMPBytesToPNG failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got != (color.NRGBA{R: 250, G: 100, B: 5, A: 255}) {
			t.Fatalf("24-bit pixel=%+v, want RGB(250,100,5,255)", got)
		}
	})

	t.Run("16bit_RGB565_bitfields", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 40+12+4)
		le.PutUint32(dib[0:], 40)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 16)
		le.PutUint32(dib[16:], dibCompBitfields)
		le.PutUint32(dib[40:], 0xF800)
		le.PutUint32(dib[44:], 0x07E0)
		le.PutUint32(dib[48:], 0x001F)
		// Pure red in RGB565 = 0xF800
		le.PutUint16(dib[52:], 0xF800)

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("16-bit DecodeDIBToPNG failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got != (color.NRGBA{R: 255, G: 0, B: 0, A: 255}) {
			t.Fatalf("RGB565 pixel=%+v, want RGB(255,0,0,255)", got)
		}
	})

	t.Run("8bit_paletted", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 40+2*4+4)
		le.PutUint32(dib[0:], 40)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 8)
		le.PutUint32(dib[32:], 2) // biClrUsed = 2
		// Entry 1: B=20, G=180, R=60
		dib[40+4], dib[40+5], dib[40+6] = 20, 180, 60
		dib[48] = 1

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("8-bit DecodeDIBToPNG failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got != (color.NRGBA{R: 60, G: 180, B: 20, A: 255}) {
			t.Fatalf("8-bit pixel=%+v, want RGB(60,180,20,255)", got)
		}
	})

	t.Run("BI_PNG_and_invalid", func(t *testing.T) {
		t.Parallel()
		rawPNG := makeTestPNGBytes(t)
		dib := make([]byte, 40+len(rawPNG))
		le.PutUint32(dib[0:], 40)
		le.PutUint32(dib[16:], dibCompPNG)
		copy(dib[40:], rawPNG)
		got, err := DecodeDIBToPNG(dib)
		if err != nil || !bytes.Equal(got, rawPNG) {
			t.Fatalf("BI_PNG decode mismatch: err=%v len=%d", err, len(got))
		}
		if _, err := DecodeDIBToPNG([]byte("short")); err == nil {
			t.Fatal("expected error for malformed DIB")
		}
	})
}

func TestDetectClipboardImageFormatHTMLAndPayloadSave(t *testing.T) {
	t.Parallel()

	pngBytes := makeTestPNGBytes(t)
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	jpgBytes := jpgBuf.Bytes()

	cases := []struct {
		name string
		data []byte
		ext  string
		ok   bool
	}{
		{"png", pngBytes, ".png", true},
		{"jpeg", jpgBytes, ".jpg", true},
		{"gif", []byte("GIF89a\x01\x00\x01\x00"), ".gif", true},
		{"webp", []byte("RIFF\x10\x00\x00\x00WEBPVP8 "), ".webp", true},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), ".svg", true},
		{"text", []byte("hello world"), "", false},
	}
	for _, tc := range cases {
		ext, ok := DetectClipboardImageFormat(tc.data)
		if ok != tc.ok || ext != tc.ext {
			t.Fatalf("%s: got (%q, %v), want (%q, %v)", tc.name, ext, ok, tc.ext, tc.ok)
		}
	}

	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	html := []byte(`<p>hi</p><img src="data:image/png;base64,` + b64[:12] + "\n" + b64[12:] + `">`)
	extracted, ok := ExtractDataURIImageFromHTML(html)
	if !ok || extracted.Ext != ".png" || !bytes.Equal(extracted.Bytes, pngBytes) {
		t.Fatalf("ExtractDataURIImageFromHTML failed: ok=%v ext=%q len=%d", ok, extracted.Ext, len(extracted.Bytes))
	}
	if _, ok := ExtractDataURIImageFromHTML([]byte(`<p>plain html</p>`)); ok {
		t.Fatal("expected plain HTML not to match data-URI image")
	}

	dir := t.TempDir()
	p0, err := ReserveAndSaveClipboardImagePayload(dir, "image", ClipboardImagePayload{Bytes: jpgBytes, Ext: ".jpg"})
	if err != nil || filepath.Base(p0) != "image.jpg" {
		t.Fatalf("expected image.jpg, got %q err=%v", p0, err)
	}
	p1, err := ReserveAndSaveClipboardImagePayload(dir, "image", ClipboardImagePayload{Bytes: jpgBytes, Ext: ".jpg"})
	if err != nil || filepath.Base(p1) != "image_1.jpg" {
		t.Fatalf("expected image_1.jpg, got %q err=%v", p1, err)
	}
	if conv, ok := ClipboardImagePayloadToPNG(ClipboardImagePayload{Bytes: jpgBytes, Ext: ".jpg"}); !ok || !IsValidPNG(conv) {
		t.Fatal("expected JPEG payload conversion to PNG to succeed")
	}
}

func TestClipboardTextMatchesFiles(t *testing.T) {
	t.Parallel()
	files := []string{`D:\code\ssx\agent_deck\docs`, `D:\code\ssx\agent_deck\app`}
	if !ClipboardTextMatchesFiles("D:\\code\\ssx\\agent_deck\\docs\r\nD:\\code\\ssx\\agent_deck\\app\r\n", files) {
		t.Fatal("expected CRLF-joined file paths to match")
	}
	if !ClipboardTextMatchesFiles("d:/code/ssx/agent_deck/docs\nD:\\code\\ssx\\agent_deck\\app", files) {
		t.Fatal("expected slash/case normalized paths to match")
	}
	if ClipboardTextMatchesFiles("some unrelated code snippet", files) {
		t.Fatal("unrelated text must not match file list")
	}
	if ClipboardTextMatchesFiles(`D:\code\ssx\agent_deck\docs`, nil) {
		t.Fatal("empty file list must not match")
	}
}

func makePatchedJPEGDimensions(t *testing.T, width, height uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatalf("encode base jpeg: %v", err)
	}
	raw := bytes.Clone(buf.Bytes())
	// Locate SOF0 (0xFF 0xC0) or SOF2 (0xFF 0xC2) marker and overwrite height (offset+5..6) & width (offset+7..8).
	for i := 2; i+9 < len(raw); {
		if raw[i] != 0xFF {
			i++
			continue
		}
		for i < len(raw) && raw[i] == 0xFF {
			i++
		}
		if i >= len(raw) {
			break
		}
		marker := raw[i]
		i++
		if marker == 0xD8 || marker == 0xD9 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if i+2 > len(raw) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(raw[i : i+2]))
		if marker == 0xC0 || marker == 0xC2 {
			if i+7 > len(raw) {
				t.Fatal("truncated SOF segment")
			}
			binary.BigEndian.PutUint16(raw[i+3:i+5], height)
			binary.BigEndian.PutUint16(raw[i+5:i+7], width)
			return raw
		}
		if segLen < 2 {
			break
		}
		i += segLen
	}
	t.Fatal("SOF marker not found in encoded JPEG")
	return nil
}

func TestJPEGDecodeRejectsOversizedDimensions(t *testing.T) {
	t.Parallel()
	le := binary.LittleEndian

	// 10000x10000x4 = 400 MB >> maxClipboardPixelMem (64 MB)
	oversized := makePatchedJPEGDimensions(t, 10000, 10000)

	if out, ok := ClipboardImagePayloadToPNG(ClipboardImagePayload{Bytes: oversized, Ext: ".jpg"}); ok || len(out) > 0 {
		t.Fatalf("expected oversized JPEG payload conversion to be rejected, got ok=%v len=%d", ok, len(out))
	}

	dib := make([]byte, 40+len(oversized))
	le.PutUint32(dib[0:], 40)
	le.PutUint32(dib[16:], dibCompJPEG)
	copy(dib[40:], oversized)
	if _, err := DecodeDIBToPNG(dib); err != ErrInvalidClipboardImage {
		t.Fatalf("expected ErrInvalidClipboardImage for oversized BI_JPEG, got %v", err)
	}

	// Normal small BI_JPEG must still decode cleanly.
	var smallBuf bytes.Buffer
	smallImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	smallImg.Set(0, 0, color.RGBA{R: 200, G: 50, B: 20, A: 255})
	if err := jpeg.Encode(&smallBuf, smallImg, nil); err != nil {
		t.Fatalf("encode small jpeg: %v", err)
	}
	smallDIB := make([]byte, 40+smallBuf.Len())
	le.PutUint32(smallDIB[0:], 40)
	le.PutUint32(smallDIB[16:], dibCompJPEG)
	copy(smallDIB[40:], smallBuf.Bytes())
	if gotPNG, err := DecodeDIBToPNG(smallDIB); err != nil || !IsValidPNG(gotPNG) {
		t.Fatalf("expected valid small BI_JPEG to decode to PNG, err=%v len=%d", err, len(gotPNG))
	}
}

func TestBMPBytesToPNGRespectsBfOffBitsAndRejectsInvalidOffsets(t *testing.T) {
	t.Parallel()
	le := binary.LittleEndian

	// Build a valid 2x1 24-bit BMP with a 16-byte non-zero gap between BITMAPINFOHEADER and pixel data.
	const gapBytes = 16
	dibHeader := make([]byte, 40)
	le.PutUint32(dibHeader[0:], 40)
	le.PutUint32(dibHeader[4:], 2) // width = 2
	le.PutUint32(dibHeader[8:], 1) // height = 1
	le.PutUint16(dibHeader[12:], 1)
	le.PutUint16(dibHeader[14:], 24)

	gap := bytes.Repeat([]byte{0xAA}, gapBytes)
	// Row stride = ((2*24 + 31) / 32) * 4 = 8 bytes
	pixels := []byte{
		10, 20, 30, // pixel(0,0) BGR -> RGB(30,20,10)
		5, 100, 250, // pixel(1,0) BGR -> RGB(250,100,5)
		0, 0, // row padding
	}
	bfOffBits := uint32(14 + len(dibHeader) + gapBytes)
	bmp := make([]byte, 0, int(bfOffBits)+len(pixels))
	var fileHdr [14]byte
	fileHdr[0], fileHdr[1] = 'B', 'M'
	le.PutUint32(fileHdr[2:], uint32(int(bfOffBits)+len(pixels)))
	le.PutUint32(fileHdr[10:], bfOffBits)
	bmp = append(bmp, fileHdr[:]...)
	bmp = append(bmp, dibHeader...)
	bmp = append(bmp, gap...)
	bmp = append(bmp, pixels...)

	pngBytes, err := BMPBytesToPNG(bmp)
	if err != nil {
		t.Fatalf("BMPBytesToPNG with bfOffBits gap failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	p0 := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	p1 := color.NRGBAModel.Convert(img.At(1, 0)).(color.NRGBA)
	if p0 != (color.NRGBA{R: 30, G: 20, B: 10, A: 255}) {
		t.Fatalf("pixel(0,0)=%+v, want RGB(30,20,10,255)", p0)
	}
	if p1 != (color.NRGBA{R: 250, G: 100, B: 5, A: 255}) {
		t.Fatalf("pixel(1,0)=%+v, want RGB(250,100,5,255)", p1)
	}

	// Corrupted bfOffBits pointing inside the header must fail cleanly.
	badLow := bytes.Clone(bmp)
	le.PutUint32(badLow[10:], 20)
	if _, err := BMPBytesToPNG(badLow); err != ErrInvalidClipboardImage {
		t.Fatalf("expected ErrInvalidClipboardImage for bfOffBits inside header, got %v", err)
	}

	// Corrupted bfOffBits pointing past EOF must fail cleanly.
	badHigh := bytes.Clone(bmp)
	le.PutUint32(badHigh[10:], uint32(len(bmp)+8))
	if _, err := BMPBytesToPNG(badHigh); err != ErrInvalidClipboardImage {
		t.Fatalf("expected ErrInvalidClipboardImage for bfOffBits past EOF, got %v", err)
	}
}

func TestDecodeDIBExplicitAlphaPreservesTransparentPixels(t *testing.T) {
	t.Parallel()
	le := binary.LittleEndian

	t.Run("V5_BI_BITFIELDS_explicit_alpha_all_zero_stays_transparent", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 124+4)
		le.PutUint32(dib[0:], 124)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], ^uint32(0)) // top-down height = -1
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 32)
		le.PutUint32(dib[16:], dibCompBitfields)
		le.PutUint32(dib[40:], 0x00FF0000)
		le.PutUint32(dib[44:], 0x0000FF00)
		le.PutUint32(dib[48:], 0x000000FF)
		le.PutUint32(dib[52:], 0xFF000000) // explicit alpha mask
		// Fully transparent red pixel: BGRA = (0, 0, 255, 0)
		dib[124], dib[125], dib[126], dib[127] = 0, 0, 255, 0

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("DecodeDIBToPNG failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got.A != 0 {
			t.Fatalf("expected explicit alpha=0 pixel to remain transparent, got %+v", got)
		}
	})

	t.Run("V1_BI_ALPHABITFIELDS_explicit_alpha_all_zero_stays_transparent", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 40+16+4)
		le.PutUint32(dib[0:], 40)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 32)
		le.PutUint32(dib[16:], dibCompAlphaBitfields)
		le.PutUint32(dib[40:], 0x00FF0000)
		le.PutUint32(dib[44:], 0x0000FF00)
		le.PutUint32(dib[48:], 0x000000FF)
		le.PutUint32(dib[52:], 0xFF000000) // explicit 4th alpha mask
		dib[56], dib[57], dib[58], dib[59] = 0, 0, 255, 0

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("DecodeDIBToPNG BI_ALPHABITFIELDS failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got.A != 0 {
			t.Fatalf("expected BI_ALPHABITFIELDS alpha=0 pixel to remain transparent, got %+v", got)
		}
	})

	t.Run("V4_BI_RGB_explicit_header_alpha_mask_stays_transparent", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 108+4)
		le.PutUint32(dib[0:], 108)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 32)
		le.PutUint32(dib[16:], dibCompRGB)
		le.PutUint32(dib[52:], 0xFF000000) // explicit bV4AlphaMask
		dib[108], dib[109], dib[110], dib[111] = 0, 0, 255, 0

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("DecodeDIBToPNG V4 BI_RGB failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got.A != 0 {
			t.Fatalf("expected V4 BI_RGB with explicit bV4AlphaMask to stay transparent, got %+v", got)
		}
	})

	t.Run("V5_BI_RGB_zero_alpha_mask_still_falls_back_opaque_BGRX", func(t *testing.T) {
		t.Parallel()
		dib := make([]byte, 124+4)
		le.PutUint32(dib[0:], 124)
		le.PutUint32(dib[4:], 1)
		le.PutUint32(dib[8:], 1)
		le.PutUint16(dib[12:], 1)
		le.PutUint16(dib[14:], 32)
		le.PutUint32(dib[16:], dibCompRGB)
		// bV5AlphaMask = 0 -> opaque BGRX padding
		dib[124], dib[125], dib[126], dib[127] = 10, 20, 255, 0

		pngBytes, err := DecodeDIBToPNG(dib)
		if err != nil {
			t.Fatalf("DecodeDIBToPNG V5 BI_RGB BGRX failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("png.Decode failed: %v", err)
		}
		got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
		if got != (color.NRGBA{R: 255, G: 20, B: 10, A: 255}) {
			t.Fatalf("expected opaque BGRX fallback RGB(255,20,10,255), got %+v", got)
		}
	})
}
