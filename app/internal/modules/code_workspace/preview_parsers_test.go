package codews

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/image/bmp"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/tiff"
)

func buildTestPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestDIB32(w, h int, bgra [4]byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2)) // XOR + AND
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // BI_RGB
	_ = binary.Write(&buf, binary.LittleEndian, uint32(w*h*4))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	for i := 0; i < w*h; i++ {
		buf.Write(bgra[:])
	}
	maskStride := ((w + 31) / 32) * 4
	buf.Write(make([]byte, maskStride*h))
	return buf.Bytes()
}

func buildMultiFrameICO(t *testing.T, isCur bool) []byte {
	t.Helper()
	png48 := buildTestPNG(t, 48, 48, color.NRGBA{R: 20, G: 120, B: 240, A: 255})
	dib16 := buildTestDIB32(16, 16, [4]byte{10, 200, 30, 255})

	var out bytes.Buffer
	typ := uint16(1)
	if isCur {
		typ = 2
	}
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, typ)
	_ = binary.Write(&out, binary.LittleEndian, uint16(2))

	off0 := uint32(6 + 2*16)
	off1 := off0 + uint32(len(dib16))

	writeDir := func(w, h byte, p1, p2 uint16, sz, off uint32) {
		out.WriteByte(w)
		out.WriteByte(h)
		out.WriteByte(0)
		out.WriteByte(0)
		_ = binary.Write(&out, binary.LittleEndian, p1)
		_ = binary.Write(&out, binary.LittleEndian, p2)
		_ = binary.Write(&out, binary.LittleEndian, sz)
		_ = binary.Write(&out, binary.LittleEndian, off)
	}
	if isCur {
		writeDir(16, 16, 4, 5, uint32(len(dib16)), off0)
		writeDir(48, 48, 12, 16, uint32(len(png48)), off1)
	} else {
		writeDir(16, 16, 1, 32, uint32(len(dib16)), off0)
		writeDir(48, 48, 1, 32, uint32(len(png48)), off1)
	}
	out.Write(dib16)
	out.Write(png48)
	return out.Bytes()
}

func TestDecodeImagePreviewMultiFormats(t *testing.T) {
	t.Parallel()

	t.Run("ico_multiframe", func(t *testing.T) {
		raw := buildMultiFrameICO(t, false)
		prev, err := DecodeImagePreview("app.ico", raw)
		if err != nil {
			t.Fatalf("DecodeImagePreview(.ico) failed: %v", err)
		}
		if prev.Format != "ICO" || len(prev.Frames) != 2 {
			t.Fatalf("unexpected ICO preview: fmt=%q frames=%d", prev.Format, len(prev.Frames))
		}
		// Sorted descending by resolution: 48x48 first, 16x16 second.
		if prev.Frames[0].Width != 48 || prev.Frames[1].Width != 16 {
			t.Fatalf("unexpected frame order: %dx%d then %dx%d", prev.Frames[0].Width, prev.Frames[0].Height, prev.Frames[1].Width, prev.Frames[1].Height)
		}
		if _, err := png.Decode(bytes.NewReader(prev.Frames[1].PNGBytes)); err != nil {
			t.Fatalf("decoded DIB frame PNG invalid: %v", err)
		}
	})

	t.Run("cur_hotspot", func(t *testing.T) {
		raw := buildMultiFrameICO(t, true)
		prev, err := DecodeImagePreview("pointer.cur", raw)
		if err != nil {
			t.Fatalf("DecodeImagePreview(.cur) failed: %v", err)
		}
		if !prev.IsCursor || prev.Format != "CUR" || prev.Frames[0].HotspotX != 12 || prev.Frames[0].HotspotY != 16 {
			t.Fatalf("unexpected CUR preview: %+v", prev)
		}
	})

	t.Run("bmp_and_tiff", func(t *testing.T) {
		img := image.NewNRGBA(image.Rect(0, 0, 12, 8))
		img.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
		var bmpBuf bytes.Buffer
		if err := bmp.Encode(&bmpBuf, img); err != nil {
			t.Fatal(err)
		}
		bp, err := DecodeImagePreview("sample.bmp", bmpBuf.Bytes())
		if err != nil || bp.Width != 12 || bp.Height != 8 || bp.Format != "BMP" {
			t.Fatalf("BMP preview failed: %+v err=%v", bp, err)
		}

		var tiffBuf bytes.Buffer
		if err := tiff.Encode(&tiffBuf, img, nil); err != nil {
			t.Fatal(err)
		}
		tp, err := DecodeImagePreview("sample.tiff", tiffBuf.Bytes())
		if err != nil || tp.Width != 12 || tp.Height != 8 || tp.Format != "TIFF" {
			t.Fatalf("TIFF preview failed: %+v err=%v", tp, err)
		}
	})

	t.Run("tga_ppm_qoi", func(t *testing.T) {
		// Uncompressed 2x2 24-bit TGA
		tga := make([]byte, 18+2*2*3)
		tga[2] = 2
		binary.LittleEndian.PutUint16(tga[12:14], 2)
		binary.LittleEndian.PutUint16(tga[14:16], 2)
		tga[16] = 24
		tp, err := DecodeImagePreview("tex.tga", tga)
		if err != nil || tp.Width != 2 || tp.Height != 2 || tp.Format != "TGA" {
			t.Fatalf("TGA preview failed: %+v err=%v", tp, err)
		}

		ppm := []byte("P3\n2 1\n255\n255 0 0  0 255 0\n")
		pp, err := DecodeImagePreview("grad.ppm", ppm)
		if err != nil || pp.Width != 2 || pp.Height != 1 || pp.Format != "PPM" {
			t.Fatalf("PPM preview failed: %+v err=%v", pp, err)
		}

		// Minimal 2x1 QOI: header(14) + QOI_OP_RGB(4) + QOI_OP_RUN(1) + end marker(8)
		var qoi bytes.Buffer
		qoi.WriteString("qoif")
		_ = binary.Write(&qoi, binary.BigEndian, uint32(2))
		_ = binary.Write(&qoi, binary.BigEndian, uint32(1))
		qoi.Write([]byte{3, 0})
		qoi.Write([]byte{0xFE, 10, 20, 30, 0xC0})
		qoi.Write([]byte{0, 0, 0, 0, 0, 0, 0, 1})
		qp, err := DecodeImagePreview("img.qoi", qoi.Bytes())
		if err != nil || qp.Width != 2 || qp.Height != 1 || qp.Format != "QOI" {
			t.Fatalf("QOI preview failed: %+v err=%v", qp, err)
		}
	})

	t.Run("svg_dimensions", func(t *testing.T) {
		w, h, ok := ParseSVGDimensions([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 48"></svg>`))
		if !ok || w != 24 || h != 48 {
			t.Fatalf("ParseSVGDimensions viewBox got (%v,%v,%v)", w, h, ok)
		}
		w, h, ok = ParseSVGDimensions([]byte(`<svg width="120px" viewBox="0 0 60 30"></svg>`))
		if !ok || w != 120 || h != 60 {
			t.Fatalf("ParseSVGDimensions mixed width+viewBox got (%v,%v,%v)", w, h, ok)
		}
	})
}

func TestTableArchiveSQLiteFontHexPreviews(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	t.Run("csv_tsv_table", func(t *testing.T) {
		tbl := ParseTablePreview("metrics.csv", "\uFEFFname,score\nalpha,98\nbeta,87\n", 10)
		if len(tbl.Headers) != 2 || tbl.Headers[0] != "name" || tbl.TotalRows != 2 {
			t.Fatalf("unexpected CSV table: %+v", tbl)
		}
		idx := FilterTableRowIndices(tbl.Rows, "BET")
		if len(idx) != 1 || idx[0] != 1 {
			t.Fatalf("FilterTableRowIndices got %v", idx)
		}
		tsv := ParseTablePreview("data.tsv", "a\tb\n1\t2\n", 10)
		if tsv.Delimiter != '\t' || len(tsv.Rows) != 1 || tsv.Rows[0][1] != "2" {
			t.Fatalf("unexpected TSV table: %+v", tsv)
		}
	})

	t.Run("zip_tar_gz_zst_archives", func(t *testing.T) {
		zipPath := filepath.Join(dir, "bundle.zip")
		zf, err := os.Create(zipPath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(zf)
		w1, _ := zw.Create("docs/readme.txt")
		_, _ = w1.Write([]byte("hello from zip"))
		_ = zw.Close()
		_ = zf.Close()

		arc, err := ReadArchivePreview(zipPath, 100)
		if err != nil || arc.Format != "ZIP" || arc.FileCount != 1 {
			t.Fatalf("ReadArchivePreview(zip) failed: %+v err=%v", arc, err)
		}
		entryBytes, trunc, err := ReadArchiveEntryBytes(zipPath, "docs/readme.txt", 1024)
		if err != nil || trunc || string(entryBytes) != "hello from zip" {
			t.Fatalf("ReadArchiveEntryBytes failed: %q trunc=%v err=%v", string(entryBytes), trunc, err)
		}

		// tar.gz
		tgzPath := filepath.Join(dir, "pkg.tar.gz")
		tf, _ := os.Create(tgzPath)
		gw := gzip.NewWriter(tf)
		tw := tar.NewWriter(gw)
		payload := []byte("tarball payload")
		_ = tw.WriteHeader(&tar.Header{Name: "app/main.go", Mode: 0644, Size: int64(len(payload))})
		_, _ = tw.Write(payload)
		_ = tw.Close()
		_ = gw.Close()
		_ = tf.Close()

		tarc, err := ReadArchivePreview(tgzPath, 100)
		if err != nil || tarc.Format != "TAR.GZ" || tarc.FileCount != 1 {
			t.Fatalf("ReadArchivePreview(tar.gz) failed: %+v err=%v", tarc, err)
		}
		tb, _, err := ReadArchiveEntryBytes(tgzPath, "app/main.go", 1024)
		if err != nil || string(tb) != "tarball payload" {
			t.Fatalf("ReadArchiveEntryBytes(tar.gz) got %q err=%v", string(tb), err)
		}

		// tar.zst
		tzstPath := filepath.Join(dir, "pkg.tar.zst")
		zf2, _ := os.Create(tzstPath)
		zw2, _ := zstd.NewWriter(zf2)
		tw2 := tar.NewWriter(zw2)
		_ = tw2.WriteHeader(&tar.Header{Name: "hello.txt", Mode: 0644, Size: 5})
		_, _ = tw2.Write([]byte("world"))
		_ = tw2.Close()
		_ = zw2.Close()
		_ = zf2.Close()

		zarc, err := ReadArchivePreview(tzstPath, 100)
		if err != nil || zarc.Format != "TAR.ZST" || zarc.FileCount != 1 {
			t.Fatalf("ReadArchivePreview(tar.zst) failed: %+v err=%v", zarc, err)
		}
	})

	t.Run("sqlite_ro_and_fallback", func(t *testing.T) {
		dbPath := filepath.Join(dir, "sample.sqlite")
		db, err := sql.Open("sqlite3", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, title TEXT NOT NULL, raw BLOB); INSERT INTO items (id, title, raw) VALUES (1, 'one', X'00010203'), (2, 'two', NULL);`)
		_ = db.Close()
		if err != nil {
			t.Fatal(err)
		}

		tables, err := InspectSQLiteSchema(dbPath)
		if err != nil || len(tables) != 1 || tables[0].Name != "items" || tables[0].RowCount != 2 {
			t.Fatalf("InspectSQLiteSchema failed: %+v err=%v", tables, err)
		}
		cols, page, err := ReadSQLiteTableDetails(dbPath, "items", 0, 10)
		if err != nil || len(cols) != 3 || len(page.Rows) != 2 {
			t.Fatalf("ReadSQLiteTableDetails failed: cols=%d rows=%d err=%v", len(cols), len(page.Rows), err)
		}
		if page.Rows[0][2] != "<BLOB 4 B>" || page.Rows[1][2] != "NULL" {
			t.Fatalf("unexpected formatted sqlite cells: %+v", page.Rows)
		}

		// Non-sqlite .db file returns ErrNotSQLiteFile
		fakeDB := filepath.Join(dir, "not_sqlite.db")
		_ = os.WriteFile(fakeDB, []byte("plain binary garbage 1234567890"), 0644)
		if _, err := InspectSQLiteSchema(fakeDB); !errors.Is(err, ErrNotSQLiteFile) {
			t.Fatalf("expected ErrNotSQLiteFile, got %v", err)
		}
	})

	t.Run("font_sfnt_and_woff1", func(t *testing.T) {
		// Minimal valid SFNT with maxp + name tables (include repetitive copyright so zlib shrinks WOFF1 table)
		maxp := []byte{0x00, 0x01, 0x00, 0x00, 0x01, 0x2C} // 300 glyphs
		fam := []byte("TestFont")
		cpy := []byte(strings.Repeat("Copyright 2026 AgentDeck Font Preview ", 4))
		var nameTbl bytes.Buffer
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0)) // format
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(2)) // count
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(30)) // stringOffset (6 + 2*12)
		// NameRecord 1: platform=1 (Mac), enc=0, lang=0, nameID=1 (Family)
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(1))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(1))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(len(fam)))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		// NameRecord 2: platform=1 (Mac), enc=0, lang=0, nameID=0 (Copyright)
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(1))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(len(cpy)))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(len(fam)))
		nameTbl.Write(fam)
		nameTbl.Write(cpy)

		var sfnt bytes.Buffer
		sfnt.Write([]byte{0x00, 0x01, 0x00, 0x00})
		_ = binary.Write(&sfnt, binary.BigEndian, uint16(2))
		_ = binary.Write(&sfnt, binary.BigEndian, uint16(32))
		_ = binary.Write(&sfnt, binary.BigEndian, uint16(1))
		_ = binary.Write(&sfnt, binary.BigEndian, uint16(0))
		offMaxp := uint32(12 + 32)
		offName := offMaxp + uint32((len(maxp)+3)&^3)
		sfnt.WriteString("maxp")
		_ = binary.Write(&sfnt, binary.BigEndian, uint32(0))
		_ = binary.Write(&sfnt, binary.BigEndian, offMaxp)
		_ = binary.Write(&sfnt, binary.BigEndian, uint32(len(maxp)))
		sfnt.WriteString("name")
		_ = binary.Write(&sfnt, binary.BigEndian, uint32(0))
		_ = binary.Write(&sfnt, binary.BigEndian, offName)
		_ = binary.Write(&sfnt, binary.BigEndian, uint32(nameTbl.Len()))
		sfnt.Write(maxp)
		sfnt.Write(make([]byte, (4-len(maxp)%4)%4))
		sfnt.Write(nameTbl.Bytes())

		fi, err := ParseFontPreview("test.ttf", sfnt.Bytes())
		if err != nil || fi.Family != "TestFont" || fi.NumGlyphs != 300 || len(fi.RenderableSFNT) == 0 {
			t.Fatalf("ParseFontPreview(ttf) failed: %+v err=%v", fi, err)
		}

		// Wrap same tables into WOFF1 with zlib compression
		var compName bytes.Buffer
		zw := zlib.NewWriter(&compName)
		_, _ = zw.Write(nameTbl.Bytes())
		_ = zw.Close()

		var woff bytes.Buffer
		woff.WriteString("wOFF")
		woff.Write([]byte{0x00, 0x01, 0x00, 0x00})
		_ = binary.Write(&woff, binary.BigEndian, uint32(0)) // length placeholder
		_ = binary.Write(&woff, binary.BigEndian, uint16(2))
		_ = binary.Write(&woff, binary.BigEndian, uint16(0))
		_ = binary.Write(&woff, binary.BigEndian, uint32(sfnt.Len()))
		woff.Write(make([]byte, 24)) // rest of 44-byte WOFF header
		woffOff1 := uint32(44 + 40)
		woffOff2 := woffOff1 + uint32((len(maxp)+3)&^3)
		woff.WriteString("maxp")
		_ = binary.Write(&woff, binary.BigEndian, woffOff1)
		_ = binary.Write(&woff, binary.BigEndian, uint32(len(maxp)))
		_ = binary.Write(&woff, binary.BigEndian, uint32(len(maxp)))
		_ = binary.Write(&woff, binary.BigEndian, uint32(0))
		woff.WriteString("name")
		_ = binary.Write(&woff, binary.BigEndian, woffOff2)
		_ = binary.Write(&woff, binary.BigEndian, uint32(compName.Len()))
		_ = binary.Write(&woff, binary.BigEndian, uint32(nameTbl.Len()))
		_ = binary.Write(&woff, binary.BigEndian, uint32(0))
		woff.Write(maxp)
		woff.Write(make([]byte, (4-len(maxp)%4)%4))
		woff.Write(compName.Bytes())

		wfi, err := ParseFontPreview("test.woff", woff.Bytes())
		if err != nil || wfi.Format != "WOFF" || wfi.Family != "TestFont" || wfi.NumGlyphs != 300 {
			t.Fatalf("ParseFontPreview(woff) failed: %+v err=%v", wfi, err)
		}
	})

	t.Run("hex_magic_and_pdf_meta", func(t *testing.T) {
		pdfPath := filepath.Join(dir, "doc.pdf")
		pdfBytes := []byte("%PDF-1.7\n1 0 obj << /Type /Page >> endobj\n2 0 obj << /Type /Page >> endobj\n<< /Title (Spec) /Author (AgentDeck) >>\n")
		_ = os.WriteFile(pdfPath, pdfBytes, 0644)

		hp, err := ReadBinaryHexPage(pdfPath, 0, 1024)
		if err != nil || hp.MagicDesc != "PDF Document" || hp.PDFMeta == nil || hp.PDFMeta.Version != "1.7" || hp.PDFMeta.PageCount != 2 || hp.PDFMeta.Title != "Spec" {
			t.Fatalf("ReadBinaryHexPage(pdf) failed: %+v err=%v", hp, err)
		}
		addr, hexStr, asc := FormatHexRow(0, []byte{0x4D, 0x5A, 0x00, 0x41})
		if addr != "00000000" || !strings.HasPrefix(hexStr, "4D 5A 00 41") || asc != "MZ.A" {
			t.Fatalf("FormatHexRow got (%q, %q, %q)", addr, hexStr, asc)
		}
		sum, err := ComputeFileSHA256(pdfPath)
		if err != nil || len(sum) != 64 {
			t.Fatalf("ComputeFileSHA256 got %q err=%v", sum, err)
		}
	})
}

func TestSQLitePreviewReportsExclusiveLock(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "busy.db")
	writer, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec("CREATE TABLE sqliteDemo(id INTEGER); BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectSQLiteSchema(path); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("expected locked database error, got %v", err)
	}
	if _, err := writer.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	tables, err := InspectSQLiteSchema(path)
	if err != nil || len(tables) != 1 || tables[0].Name != "sqliteDemo" {
		t.Fatalf("expected current schema after unlocking, got %v, %v", tables, err)
	}
}

func TestPreviewSecurityWALArchiveBoundsAndWOFF2Regression(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Review #3: Oversized PNG header (20000x20000) and ICO containing oversized PNG must fail with ErrImageDimensionsExceeded.
	t.Run("oversized_image_dimension_guard", func(t *testing.T) {
		var hdr bytes.Buffer
		hdr.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
		var ihdr bytes.Buffer
		_ = binary.Write(&ihdr, binary.BigEndian, uint32(20000))
		_ = binary.Write(&ihdr, binary.BigEndian, uint32(20000))
		ihdr.Write([]byte{8, 6, 0, 0, 0})
		_ = binary.Write(&hdr, binary.BigEndian, uint32(ihdr.Len()))
		chunk := append([]byte("IHDR"), ihdr.Bytes()...)
		hdr.Write(chunk)
		_ = binary.Write(&hdr, binary.BigEndian, crc32.ChecksumIEEE(chunk))
		if _, err := DecodeImagePreview("bomb.png", hdr.Bytes()); !errors.Is(err, ErrImageDimensionsExceeded) {
			t.Fatalf("expected ErrImageDimensionsExceeded on 20000x20000 PNG, got %v", err)
		}
	})

	// 2. Review #11: >4 MiB binary file (PE / PDF) must return IsBinary=true, TooLarge=false so it enters Hex Inspector.
	t.Run("large_binary_enters_hex_viewer", func(t *testing.T) {
		bigExe := filepath.Join(dir, "large_app.exe")
		buf := make([]byte, (4<<20)+4096)
		buf[0], buf[1] = 'M', 'Z'
		if err := os.WriteFile(bigExe, buf, 0644); err != nil {
			t.Fatal(err)
		}
		res, err := ReadEditableTextFile(bigExe, DefaultMaxEditableFileBytes)
		if err != nil {
			t.Fatalf("ReadEditableTextFile(>4MiB exe): %v", err)
		}
		if !res.IsBinary || res.TooLarge {
			t.Fatalf("expected >4MiB binary to report IsBinary=true TooLarge=false, got IsBinary=%v TooLarge=%v", res.IsBinary, res.TooLarge)
		}

		// >4 MiB plain UTF-8 log file must STILL report TooLarge=true, IsBinary=false.
		bigLog := filepath.Join(dir, "server.log")
		if err := os.WriteFile(bigLog, bytes.Repeat([]byte("2026-12-17 INFO ok\n"), 250000), 0644); err != nil {
			t.Fatal(err)
		}
		lres, err := ReadEditableTextFile(bigLog, DefaultMaxEditableFileBytes)
		if err != nil || !lres.TooLarge || lres.IsBinary {
			t.Fatalf("expected >4MiB log to report TooLarge=true IsBinary=false, got %+v err=%v", lres, err)
		}
	})

	// 3. Review #13, #14, #15: SQLite WAL uncommitted-checkpoint live visibility, SQL-truncated large BLOB/TEXT, and broken view error surfacing.
	t.Run("sqlite_wal_live_visibility_and_errors", func(t *testing.T) {
		walDBPath := filepath.Join(dir, "live_wal.sqlite")
		writer, err := sql.Open("sqlite3", walDBPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = writer.Close() }()
		writer.SetMaxOpenConns(1)
		if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE events (id INTEGER PRIMARY KEY, note TEXT, payload BLOB);`); err != nil {
			t.Fatal(err)
		}
		longText := strings.Repeat("A", 1200)
		bigBlob := bytes.Repeat([]byte{0xAB}, 8192)
		if _, err := writer.Exec(`INSERT INTO events (id, note, payload) VALUES (1, ?, ?); CREATE VIEW broken_v AS SELECT * FROM missing_tbl;`, longText, bigBlob); err != nil {
			t.Fatal(err)
		}
		// Notice writer is STILL OPEN and uncheckpointed (data lives only in -wal)!
		tables, err := InspectSQLiteSchema(walDBPath)
		if err != nil || len(tables) != 2 {
			t.Fatalf("InspectSQLiteSchema on active WAL failed: tables=%+v err=%v", tables, err)
		}
		_, page, err := ReadSQLiteTableDetails(walDBPath, "events", 0, 10)
		if err != nil || len(page.Rows) != 1 {
			t.Fatalf("expected uncheckpointed WAL row visible via mode=ro, rows=%d err=%v", len(page.Rows), err)
		}
		if len([]rune(page.Rows[0][1])) != 513 || page.Rows[0][2] != "<BLOB 8192 B>" {
			t.Fatalf("expected SQL-truncated text (513 runes) and <BLOB 8192 B>, got len=%d blob=%q", len([]rune(page.Rows[0][1])), page.Rows[0][2])
		}
		if _, _, err := ReadSQLiteTableDetails(walDBPath, "broken_v", 0, 10); err == nil {
			t.Fatal("expected broken view query to return explicit error instead of empty page")
		}
	})

	// 4. Review #16 & #17: Archive hard stop at maxEntries + duplicate normalized entry paths resolved by exact Index.
	t.Run("archive_truncation_and_duplicate_paths", func(t *testing.T) {
		dupZip := filepath.Join(dir, "dups.zip")
		zf, err := os.Create(dupZip)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(zf)
		for i, item := range []struct{ name, body string }{
			{"./same/file.txt", "FIRST_ENTRY"},
			{"same/file.txt", "SECOND_ENTRY"},
			{"extra/third.txt", "THIRD_ENTRY"},
		} {
			hdr := &zip.FileHeader{Name: item.name, Method: zip.Store}
			w, werr := zw.CreateHeader(hdr)
			if werr != nil {
				t.Fatalf("entry %d: %v", i, werr)
			}
			_, _ = w.Write([]byte(item.body))
		}
		_ = zw.Close()
		_ = zf.Close()

		truncPrev, err := ReadArchivePreview(dupZip, 2)
		if err != nil || !truncPrev.Truncated || len(truncPrev.Entries) != 2 {
			t.Fatalf("expected hard stop at maxEntries=2 with Truncated=true, got %+v err=%v", truncPrev, err)
		}

		fullPrev, err := ReadArchivePreview(dupZip, 10)
		if err != nil || len(fullPrev.Entries) != 3 {
			t.Fatalf("expected 3 entries, got %+v err=%v", fullPrev, err)
		}
		b0, _, err0 := ReadArchiveEntryBytesByIndex(nil, dupZip, 0, "same/file.txt", 1024)
		b1, _, err1 := ReadArchiveEntryBytesByIndex(nil, dupZip, 1, "same/file.txt", 1024)
		if err0 != nil || err1 != nil || string(b0) != "FIRST_ENTRY" || string(b1) != "SECOND_ENTRY" {
			t.Fatalf("duplicate normalized paths collided: idx0=%q (%v) idx1=%q (%v)", string(b0), err0, string(b1), err1)
		}
	})

	// 5. Review #20: Full-file SHA-256 font identity, real Go Regular TTF specimen rasterization, and Brotli WOFF2 metadata unpacking.
	t.Run("font_sha256_specimen_and_woff2_brotli", func(t *testing.T) {
		fi1, err := ParseFontPreview("GoRegular.ttf", goregular.TTF)
		if err != nil || len(fi1.ContentSHA256) != 64 || len(fi1.RenderableSFNT) == 0 {
			t.Fatalf("ParseFontPreview(goregular.TTF) failed: %+v err=%v", fi1, err)
		}
		mutated := append([]byte(nil), goregular.TTF...)
		mutated[len(mutated)-1] ^= 0xFF // mutate last byte well past first 4096 bytes
		fi2, err := ParseFontPreview("GoRegular.ttf", mutated)
		if err != nil || fi2.ContentSHA256 == fi1.ContentSHA256 {
			t.Fatalf("expected full-file SHA-256 to detect tail mutation past 4096B: %q vs %q", fi1.ContentSHA256, fi2.ContentSHA256)
		}
		pngBytes, w, h, err := RenderFontSpecimenPNG(fi1.RenderableSFNT, "AgentDeck 0123", 20, color.NRGBA{R: 220, G: 230, B: 245, A: 255})
		if err != nil || w <= 24 || h <= 16 || len(pngBytes) == 0 {
			t.Fatalf("RenderFontSpecimenPNG failed: %dx%d len=%d err=%v", w, h, len(pngBytes), err)
		}

		// Build a valid WOFF2 container with Brotli-compressed maxp (tagIdx=4) + name (tagIdx=5) tables.
		maxp := []byte{0x00, 0x01, 0x00, 0x00, 0x02, 0x10} // 528 glyphs
		fam := []byte("RealWOFF2Family")
		var nameTbl bytes.Buffer
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(1))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(18))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(1))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(1))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(len(fam)))
		_ = binary.Write(&nameTbl, binary.BigEndian, uint16(0))
		nameTbl.Write(fam)

		var brotliBuf bytes.Buffer
		bw := brotli.NewWriter(&brotliBuf)
		_, _ = bw.Write(maxp)
		_, _ = bw.Write(nameTbl.Bytes())
		_ = bw.Close()

		var woff2 bytes.Buffer
		woff2.WriteString("wOF2")
		woff2.WriteString("OTTO")
		_ = binary.Write(&woff2, binary.BigEndian, uint32(0))
		_ = binary.Write(&woff2, binary.BigEndian, uint16(2))
		_ = binary.Write(&woff2, binary.BigEndian, uint16(0))
		_ = binary.Write(&woff2, binary.BigEndian, uint32(0))
		_ = binary.Write(&woff2, binary.BigEndian, uint32(brotliBuf.Len()))
		_ = binary.Write(&woff2, binary.BigEndian, uint16(1))
		_ = binary.Write(&woff2, binary.BigEndian, uint16(5))
		woff2.Write(make([]byte, 20)) // meta/priv offsets -> 48-byte WOFF2 header
		// Table dir: maxp (tagIdx=4, UIntBase128 len=6), name (tagIdx=5, UIntBase128 len=nameTbl.Len())
		woff2.WriteByte(4)
		woff2.WriteByte(byte(len(maxp)))
		woff2.WriteByte(5)
		woff2.WriteByte(byte(nameTbl.Len()))
		woff2.Write(brotliBuf.Bytes())

		w2Info, err := ParseFontPreview("misleading_filename.woff2", woff2.Bytes())
		if err != nil || !w2Info.WOFF2MetadataOK || w2Info.Family != "RealWOFF2Family" || w2Info.NumGlyphs != 528 {
			t.Fatalf("expected WOFF2 Brotli decompression to extract RealWOFF2Family/528 glyphs, got %+v err=%v", w2Info, err)
		}
	})
}

func TestRound2ICOCumulativeCapUTF16LargeSniffArchiveCancelAndSQLiteGeneratedCols(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Round-2 P1 #3: ICO cumulative pixel ceiling (20 distinct 1024x1024 PNGs = 20 MP > 16 MP cap) & duplicate span dedup.
	t.Run("ico_cumulative_memory_cap_and_span_dedup", func(t *testing.T) {
		buildPNGHeaderOnly := func(w, h int, salt byte) []byte {
			var b bytes.Buffer
			b.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
			var ihdr bytes.Buffer
			_ = binary.Write(&ihdr, binary.BigEndian, uint32(w))
			_ = binary.Write(&ihdr, binary.BigEndian, uint32(h))
			ihdr.Write([]byte{8, 6, 0, 0, 0})
			_ = binary.Write(&b, binary.BigEndian, uint32(ihdr.Len()))
			ch := append([]byte("IHDR"), ihdr.Bytes()...)
			b.Write(ch)
			_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(ch))
			// Distinct trailing byte so spans differ per frame
			b.WriteByte(salt)
			return b.Bytes()
		}

		const frameCnt = 20
		chunks := make([][]byte, frameCnt)
		for i := 0; i < frameCnt; i++ {
			chunks[i] = buildPNGHeaderOnly(1024, 1024, byte(i))
		}
		var bombICO bytes.Buffer
		_ = binary.Write(&bombICO, binary.LittleEndian, uint16(0))
		_ = binary.Write(&bombICO, binary.LittleEndian, uint16(1))
		_ = binary.Write(&bombICO, binary.LittleEndian, uint16(frameCnt))
		curOff := uint32(6 + frameCnt*16)
		for i := 0; i < frameCnt; i++ {
			bombICO.Write([]byte{0, 0, 0, 0})
			_ = binary.Write(&bombICO, binary.LittleEndian, uint16(1))
			_ = binary.Write(&bombICO, binary.LittleEndian, uint16(32))
			_ = binary.Write(&bombICO, binary.LittleEndian, uint32(len(chunks[i])))
			_ = binary.Write(&bombICO, binary.LittleEndian, curOff)
			curOff += uint32(len(chunks[i]))
		}
		for i := 0; i < frameCnt; i++ {
			bombICO.Write(chunks[i])
		}
		if _, err := DecodeImagePreview("cumulative_bomb.ico", bombICO.Bytes()); !errors.Is(err, ErrImageDimensionsExceeded) {
			t.Fatalf("expected cumulative 20MP ICO container rejected with ErrImageDimensionsExceeded, got %v", err)
		}

		// 200 directory entries referencing the exact same 16x16 DIB chunk must deduplicate to 1 frame.
		dib := buildTestDIB32(16, 16, [4]byte{255, 0, 0, 255})
		const dupCnt = 200
		var dupICO bytes.Buffer
		_ = binary.Write(&dupICO, binary.LittleEndian, uint16(0))
		_ = binary.Write(&dupICO, binary.LittleEndian, uint16(1))
		_ = binary.Write(&dupICO, binary.LittleEndian, uint16(dupCnt))
		sharedOff := uint32(6 + dupCnt*16)
		for i := 0; i < dupCnt; i++ {
			dupICO.Write([]byte{16, 16, 0, 0})
			_ = binary.Write(&dupICO, binary.LittleEndian, uint16(1))
			_ = binary.Write(&dupICO, binary.LittleEndian, uint16(32))
			_ = binary.Write(&dupICO, binary.LittleEndian, uint32(len(dib)))
			_ = binary.Write(&dupICO, binary.LittleEndian, sharedOff)
		}
		dupICO.Write(dib)
		prev, err := DecodeImagePreview("shared_span.ico", dupICO.Bytes())
		if err != nil || len(prev.Frames) != 1 {
			t.Fatalf("expected 200 shared-span ICO entries deduplicated to 1 frame, got %d err=%v", len(prev.Frames), err)
		}
	})

	// 2. Round-2 P2 #7: >4 MiB UTF-16LE/BE (BOM & BOM-less) and MZ/ID3/OTTO plain text must NOT be misclassified as binary.
	t.Run("large_utf16_and_ascii_prefix_text_not_binary", func(t *testing.T) {
		line := "2026-12-18 00:30:00 INFO request processed cleanly\r\n"
		utf16Line, err := EncodeTextWithEncoding(line, EncodingUTF16LE)
		if err != nil {
			t.Fatal(err)
		}
		utf16Body := utf16Line[2:] // strip 2-byte FF FE BOM for repeat
		repeats := ((4 << 20) / len(utf16Body)) + 64

		// With BOM
		u16BOMPath := filepath.Join(dir, "app_utf16_bom.log")
		var bomBuf bytes.Buffer
		bomBuf.Write([]byte{0xFF, 0xFE})
		bomBuf.Write(bytes.Repeat(utf16Body, repeats))
		if err := os.WriteFile(u16BOMPath, bomBuf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		resBOM, err := ReadEditableTextFile(u16BOMPath, DefaultMaxEditableFileBytes)
		if err != nil || !resBOM.TooLarge || resBOM.IsBinary {
			t.Fatalf("expected >4MiB UTF-16LE BOM log classified as TooLarge text (not binary), got %+v err=%v", resBOM, err)
		}

		// BOM-less UTF-16LE
		u16NoBOMPath := filepath.Join(dir, "app_utf16_nobom.log")
		if err := os.WriteFile(u16NoBOMPath, bytes.Repeat(utf16Body, repeats), 0644); err != nil {
			t.Fatal(err)
		}
		resNoBOM, err := ReadEditableTextFile(u16NoBOMPath, DefaultMaxEditableFileBytes)
		if err != nil || !resNoBOM.TooLarge || resNoBOM.IsBinary {
			t.Fatalf("expected >4MiB BOM-less UTF-16LE log classified as TooLarge text (not binary), got %+v err=%v", resNoBOM, err)
		}

		// Plain text starting with "MZ...", "ID3...", "OTTO...", "BZh...", "1234ftyp..."
		for name, prefix := range map[string]string{
			"mz.csv":   "MZ_REGION,ORDER_ID,AMOUNT\n",
			"id3.csv":  "ID3,USER_NAME,STATUS\n",
			"otto.txt": "OTTO configuration log entry line\n",
			"bzh.txt":  "BZh91 plain text without bzip2 pi magic\n",
			"ftyp.txt": "1234ftyp plain text log line\n",
		} {
			p := filepath.Join(dir, name)
			body := []byte(prefix)
			if err := os.WriteFile(p, bytes.Repeat(body, ((4<<20)/len(body))+64), 0644); err != nil {
				t.Fatal(err)
			}
			r, err := ReadEditableTextFile(p, DefaultMaxEditableFileBytes)
			if err != nil || !r.TooLarge || r.IsBinary {
				t.Fatalf("%s with prefix %q misclassified as binary: %+v err=%v", name, prefix, r, err)
			}
		}
	})

	// 3. Round-2 P2 #8 & #10: TAR.GZ skip-decompression ctx cancellation, ZIP EOCD directory cap, and modified-archive detection.
	t.Run("archive_skip_cancel_dir_budget_and_disk_mutation", func(t *testing.T) {
		tgzPath := filepath.Join(dir, "large_skip.tar.gz")
		tf, err := os.Create(tgzPath)
		if err != nil {
			t.Fatal(err)
		}
		gzw := gzip.NewWriter(tf)
		tw := tar.NewWriter(gzw)
		const bigFrontSize = 24 << 20 // 24 MiB preceding entry
		_ = tw.WriteHeader(&tar.Header{Name: "front.bin", Mode: 0644, Size: bigFrontSize})
		chunk := bytes.Repeat([]byte("A"), 64*1024)
		for written := 0; written < bigFrontSize; written += len(chunk) {
			_, _ = tw.Write(chunk)
		}
		tailBody := []byte("TAIL_OK")
		_ = tw.WriteHeader(&tar.Header{Name: "tail.txt", Mode: 0644, Size: int64(len(tailBody))})
		_, _ = tw.Write(tailBody)
		_ = tw.Close()
		_ = gzw.Close()
		_ = tf.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tr, _, closeStream, err := openTarStream(ctx, tgzPath, "TAR.GZ", ArchiveSnapshotStamp{})
		if err != nil {
			t.Fatal(err)
		}
		defer closeStream()
		if hdr, err := tr.Next(); err != nil || hdr.Name != "front.bin" {
			t.Fatalf("missing leading archive entry: %v", err)
		}
		cancel()
		if _, err := tr.Next(); !errors.Is(err, context.Canceled) {
			t.Fatalf("tar reader ignored cancellation when skipping front.bin: %v", err)
		}
		start := time.Now()
		if _, _, err := ReadArchiveEntryBytesByIndex(ctx, tgzPath, 1, "tail.txt", 1024); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled during TAR.GZ tr.Next() skip, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("canceled TAR.GZ skip took too long: %v", elapsed)
		}

		// Synthetic ZIP EOCD declaring 64 MiB central directory must fail before zip.NewReader allocates slice.
		hugeCDZip := filepath.Join(dir, "huge_cd.zip")
		var eocd [22]byte
		eocd[0], eocd[1], eocd[2], eocd[3] = 'P', 'K', 0x05, 0x06
		binary.LittleEndian.PutUint16(eocd[10:12], 50000)
		binary.LittleEndian.PutUint32(eocd[12:16], 64<<20) // 64 MiB > 32 MiB budget
		if err := os.WriteFile(hugeCDZip, eocd[:], 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadArchivePreview(hugeCDZip, 100); !errors.Is(err, ErrArchiveDirectoryTooLarge) {
			t.Fatalf("expected ErrArchiveDirectoryTooLarge on oversized ZIP central directory, got %v", err)
		}

		// Archive rebuilt on disk with swapped entry order must return ErrArchiveModifiedOnDisk instead of wrong file content.
		mutZip := filepath.Join(dir, "mutated.zip")
		writeTwoEntryZip := func(n0, b0, n1, b1 string) {
			f, cerr := os.Create(mutZip)
			if cerr != nil {
				t.Fatal(cerr)
			}
			zw := zip.NewWriter(f)
			w0, _ := zw.Create(n0)
			_, _ = w0.Write([]byte(b0))
			w1, _ := zw.Create(n1)
			_, _ = w1.Write([]byte(b1))
			_ = zw.Close()
			_ = f.Close()
		}
		writeTwoEntryZip("alpha.txt", "ALPHA_V1", "beta.txt", "BETA_V1")
		snapPrev, err := ReadArchivePreview(mutZip, 10)
		if err != nil || len(snapPrev.Entries) != 2 {
			t.Fatalf("ReadArchivePreview: %+v err=%v", snapPrev, err)
		}
		// Replacing a file can preserve both size and modification time.
		if err := os.Rename(mutZip, mutZip+".old"); err != nil {
			t.Fatal(err)
		}
		writeTwoEntryZip("alpha.txt", "ALPHA_V2", "beta.txt", "BETA_V2")
		if err := os.Chtimes(mutZip, snapPrev.SourceModTime, snapPrev.SourceModTime); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadArchiveEntryBytesChecked(context.Background(), mutZip, snapPrev.Stamp(), 0, "alpha.txt", 1024); !errors.Is(err, ErrArchiveModifiedOnDisk) {
			t.Fatalf("expected replacement file to invalidate archive snapshot: %v", err)
		}
		snapPrev, err = ReadArchivePreview(mutZip, 10)
		if err != nil {
			t.Fatal(err)
		}
		// Rewrite archive with swapped order (and same or different size/mtime).
		writeTwoEntryZip("beta.txt", "BETA_V2_SWAPPED", "alpha.txt", "ALPHA_V2")
		_, _, rerr := ReadArchiveEntryBytesChecked(context.Background(), mutZip, snapPrev.Stamp(), 0, "alpha.txt", 1024)
		if !errors.Is(rerr, ErrArchiveModifiedOnDisk) {
			t.Fatalf("expected ErrArchiveModifiedOnDisk after archive entry order changed on disk, got %v", rerr)
		}
	})

	// 4. Round-2 P2 #11, #12, #14: SQLite GENERATED ALWAYS AS columns, deadline error preservation, and corrupt TTF error.
	t.Run("sqlite_generated_columns_errors_and_corrupt_ttf", func(t *testing.T) {
		genDB := filepath.Join(dir, "generated_cols.sqlite")
		db, err := sql.Open("sqlite3", genDB)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`
			CREATE TABLE invoice (
				id INTEGER PRIMARY KEY,
				price INTEGER NOT NULL,
				qty INTEGER NOT NULL,
				subtotal INTEGER GENERATED ALWAYS AS (price * qty) VIRTUAL,
				code TEXT GENERATED ALWAYS AS ('INV-' || id) STORED
			);
			INSERT INTO invoice (id, price, qty) VALUES (7, 15, 3);
		`)
		_ = db.Close()
		if err != nil {
			t.Fatalf("create table with generated columns: %v", err)
		}

		cols, page, err := ReadSQLiteTableDetails(genDB, "invoice", 0, 10)
		if err != nil {
			t.Fatalf("ReadSQLiteTableDetails(invoice): %v", err)
		}
		if len(cols) != 5 || len(page.Columns) != 5 || page.Columns[3] != "subtotal" || page.Columns[4] != "code" {
			t.Fatalf("expected 5 columns including VIRTUAL subtotal & STORED code, cols=%+v pageCols=%v", cols, page.Columns)
		}
		if len(page.Rows) != 1 || page.Rows[0][3] != "45" || page.Rows[0][4] != "INV-7" {
			t.Fatalf("unexpected generated column values: %+v", page.Rows)
		}

		// Expired context must return context.DeadlineExceeded, NOT "table not found".
		expCtx, expCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		expCancel()
		_, _, derr := ReadSQLiteTableDetailsContext(expCtx, genDB, "invoice", 0, 10)
		if !errors.Is(derr, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded (not table not found), got %v", derr)
		}

		// Corrupt TTF with valid 0x00010000 magic + broken directory must fail cleanly in ParseFontPreview.
		corruptTTF := append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte{0xFF}, 64)...)
		if _, ferr := ParseFontPreview("corrupt.ttf", corruptTTF); ferr == nil {
			t.Fatal("expected ParseFontPreview to return error on corrupt TTF")
		}
	})
}
