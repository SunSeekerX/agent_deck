package compare

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testRAR(payload []byte) []byte {
	var out bytes.Buffer
	out.WriteString("Rar!\x1a\x07\x00")
	block := func(kind byte, flags uint16, body []byte) {
		header := []byte{kind}
		header = binary.LittleEndian.AppendUint16(header, flags)
		header = binary.LittleEndian.AppendUint16(header, uint16(7+len(body)))
		header = append(header, body...)
		_ = binary.Write(&out, binary.LittleEndian, uint16(crc32.ChecksumIEEE(header)))
		out.Write(header)
	}
	block(0x73, 0, make([]byte, 6))
	name := "member.txt"
	var info []byte
	for i := 0; i < 2; i++ {
		info = binary.LittleEndian.AppendUint32(info, uint32(len(payload)))
	}
	info = append(info, 2)
	info = binary.LittleEndian.AppendUint32(info, crc32.ChecksumIEEE(payload))
	info = binary.LittleEndian.AppendUint32(info, 0x50210000)
	info = append(info, 20, 0x30)
	info = binary.LittleEndian.AppendUint16(info, uint16(len(name)))
	info = binary.LittleEndian.AppendUint32(info, 32)
	info = append(info, name...)
	block(0x74, 0x8000, info)
	out.Write(payload)
	block(0x7b, 0, nil)
	return out.Bytes()
}
func TestPackedFilesReadOnly(t *testing.T) {
	t.Parallel()
	data := []byte("Compare archive content")
	seven, err := base64.StdEncoding.DecodeString("N3q8ryccAAT3cAZ6FwAAAAAAAABSAAAAAAAAAICb+BlDb21wYXJlIGFyY2hpdmUgY29udGVudAEEBgABCRcABwsBAAEBAAwXAAgKAZJkHkoAAAUBERcAbQBlAG0AYgBlAHIALgB0AHgAdAAAABkEAAAAABQKAQAd2ZF3pYzdARUGAQAgAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"archive.rar": testRAR(data), "archive.7z": seven} {
		d := t.TempDir()
		file := filepath.Join(d, name)
		if err := os.WriteFile(file, raw, 0644); err != nil {
			t.Fatal(err)
		}
		a, err := OpenArchiveVFS(file)
		if err != nil {
			t.Fatal(name, err)
		}
		got, err := a.ReadAll(t.Context(), "member.txt", 0)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal(name, err, string(got))
		}
		if !a.ReadOnly() {
			t.Fatal("archive writable")
		}
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompressedStreamsPastOriginalLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("large archive boundary")
	}
	ctx := t.Context()
	for _, asTar := range []bool{false, true} {
		file := filepath.Join(t.TempDir(), "payload.gz")
		size := int64(64<<20) + 7
		if asTar {
			file = filepath.Join(filepath.Dir(file), "large.tar.gz")
			size = (256 << 20) + 7
		}
		f, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		g, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
		var w io.Writer = g
		var tarWriter *tar.Writer
		if asTar {
			tarWriter = tar.NewWriter(g)
			if err = tarWriter.WriteHeader(&tar.Header{Name: "payload", Size: size, Mode: 0644}); err != nil {
				t.Fatal(err)
			}
			w = tarWriter
		}
		zero := make([]byte, 1<<20)
		for i := int64(0); i < size>>20; i++ {
			if _, err = w.Write(zero); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = w.Write([]byte("end-tag")); err != nil {
			t.Fatal(err)
		}
		if asTar {
			if err = tarWriter.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err = g.Close(); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		a, err := OpenArchiveVFS(file)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := a.Open(ctx, "payload")
		if err != nil {
			a.Close()
			t.Fatal(err)
		}
		_, err = io.CopyN(io.Discard, rc, size-7)
		tail, readErr := io.ReadAll(rc)
		rc.Close()
		a.Close()
		if err != nil || readErr != nil || string(tail) != "end-tag" {
			t.Fatalf("truncated %v %v %q", err, readErr, tail)
		}
	}
}

func TestSnapshotHashAndInvalidMember(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	v := NewMemoryVFS("files")
	v.PutFile("included.txt", []byte("file"), time.Now())
	p := filepath.Join(t.TempDir(), "copy.adsnap")
	_, err := CreateFolderSnapshot(ctx, v, p, SnapshotOptions{ComputeCRC32: true, ComputeSHA256: true})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := OpenSnapshotVFS(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []ContentCompareMode{ContentCRC32, ContentSHA256} {
		cfg := DefaultFolderCriteria()
		cfg.ContentMode = mode
		res, err := CompareFolders(ctx, v, snap, cfg, FilterConfig{})
		if err != nil || res.Stats.SameFiles != 1 {
			t.Fatal(mode, err, res)
		}
	}
	zip := filepath.Join(t.TempDir(), "invalid.zip")
	if err = createTestZip(zip, map[string]string{"../invalid": "reject"}); err != nil {
		t.Fatal(err)
	}
	if v, err := OpenVFS(ctx, ParseEndpoint(zip), VFSOpenOptions{}); err == nil || v != nil {
		t.Fatal("unsafe member or typed nil")
	}
}

func TestArchiveCanceledAndStaleEdits(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "a.zip")
	if err := createTestZip(p, map[string]string{"old": "untouched", "other": "other"}); err != nil {
		t.Fatal(err)
	}
	v, err := OpenArchiveVFS(p)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := v.Remove(ctx, "old", false); err == nil {
		t.Fatal("canceled removal succeeded")
	}
	if err := v.Rename(ctx, "old", "new"); err == nil {
		t.Fatal("canceled rename succeeded")
	}
	if err := v.Write(t.Context(), "other", bytes.NewBufferString("updated"), 0644, time.Now()); err != nil {
		t.Fatal(err)
	}
	if raw, err := v.ReadAll(t.Context(), "old", 0); err != nil || string(raw) != "untouched" {
		t.Fatalf("untouched file %q %v", raw, err)
	}
	mt := time.Now().Add(10 * time.Minute)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove(t.Context(), "old", false); err == nil {
		t.Fatal("archive changed since open")
	}
	if raw, err := v.ReadAll(t.Context(), "old", 0); err != nil || string(raw) != "untouched" {
		t.Fatalf("changed file %q %v", raw, err)
	}
}
