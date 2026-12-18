package codews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultHexPageSize   = 64 * 1024 // 64 KiB (4096 rows of 16 bytes) per page
	HexBytesPerRow       = 16
	MaxInspectPDFScanLen = 2 << 20
)

// PDFPreviewMeta captures lightweight PDF document metadata extracted without heavy PDF engines.
type PDFPreviewMeta struct {
	Version   string
	PageCount int
	Title     string
	Author    string
	Creator   string
}

// HexPage holds one bounded page of binary bytes plus magic format info for virtualized Hex inspection.
type HexPage struct {
	Offset    int64
	TotalSize int64
	ModTime   time.Time
	Data      []byte
	MagicDesc string
	PDFMeta   *PDFPreviewMeta
}

var (
	pdfPageTypeRe = regexp.MustCompile(`/Type\s*/Page\b`)
	pdfTitleRe    = regexp.MustCompile(`/Title\s*\(([^)]{1,160})\)`)
	pdfAuthorRe   = regexp.MustCompile(`/Author\s*\(([^)]{1,160})\)`)
	pdfCreatorRe  = regexp.MustCompile(`/Creator\s*\(([^)]{1,160})\)`)
)

// ReadBinaryHexPage reads a bounded page at offset from absPath using random-access ReadAt (O(pageSize)).
func ReadBinaryHexPage(absPath string, offset int64, pageSize int) (HexPage, error) {
	if pageSize <= 0 {
		pageSize = DefaultHexPageSize
	}
	f, err := os.Open(absPath)
	if err != nil {
		return HexPage{}, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return HexPage{}, err
	}
	total := info.Size()
	if offset < 0 {
		offset = 0
	}
	if offset >= total && total > 0 {
		offset = ((total - 1) / int64(pageSize)) * int64(pageSize)
	}

	head := make([]byte, min(int64(512), total))
	if len(head) > 0 {
		n, _ := f.ReadAt(head, 0)
		head = head[:n]
	}

	rem := total - offset
	toRead := min(int64(pageSize), max(int64(0), rem))
	buf := make([]byte, toRead)
	if toRead > 0 {
		n, rerr := f.ReadAt(buf, offset)
		if rerr != nil && rerr != io.EOF {
			return HexPage{}, rerr
		}
		buf = buf[:n]
	}

	res := HexPage{
		Offset:    offset,
		TotalSize: total,
		ModTime:   info.ModTime().UTC(),
		Data:      buf,
		MagicDesc: DetectBinaryMagic(absPath, head),
	}
	if bytes.HasPrefix(head, []byte("%PDF-")) {
		res.PDFMeta = extractPDFMeta(f, total, head)
	}
	return res, nil
}

func extractPDFMeta(f *os.File, total int64, head []byte) *PDFPreviewMeta {
	meta := &PDFPreviewMeta{}
	if idx := bytes.IndexAny(head, "\r\n"); idx > 5 {
		meta.Version = strings.TrimSpace(string(head[5:idx]))
	}
	scanLen := min(total, int64(MaxInspectPDFScanLen))
	if scanLen <= 0 {
		return meta
	}
	raw := make([]byte, scanLen)
	n, _ := f.ReadAt(raw, 0)
	raw = raw[:n]
	meta.PageCount = len(pdfPageTypeRe.FindAllIndex(raw, -1))
	if m := pdfTitleRe.FindSubmatch(raw); len(m) == 2 {
		meta.Title = cleanPDFMetaString(m[1])
	}
	if m := pdfAuthorRe.FindSubmatch(raw); len(m) == 2 {
		meta.Author = cleanPDFMetaString(m[1])
	}
	if m := pdfCreatorRe.FindSubmatch(raw); len(m) == 2 {
		meta.Creator = cleanPDFMetaString(m[1])
	}
	return meta
}

func cleanPDFMetaString(raw []byte) string {
	var b strings.Builder
	for _, c := range raw {
		if c >= 0x20 && c <= 0x7E {
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

func isLikelyMZBinary(head []byte) bool {
	if len(head) < 64 || head[0] != 'M' || head[1] != 'Z' {
		return false
	}
	peOff := int(uint32(head[60]) | uint32(head[61])<<8 | uint32(head[62])<<16 | uint32(head[63])<<24)
	if peOff >= 64 && peOff+4 <= len(head) {
		sig := head[peOff : peOff+4]
		if bytes.Equal(sig, []byte{'P', 'E', 0, 0}) || (sig[0] == 'N' && sig[1] == 'E') || (sig[0] == 'L' && (sig[1] == 'E' || sig[1] == 'X')) {
			return true
		}
	}
	return bytes.IndexByte(head[2:64], 0) >= 0
}

// HasBinaryMagicSignature reports whether head starts with a known non-text binary container magic signature.
// Signatures with printable ASCII prefixes require structural non-printable/zero header fields so plain text is never misclassified.
func HasBinaryMagicSignature(head []byte) bool {
	switch {
	case isLikelyMZBinary(head):
		return true
	case bytes.HasPrefix(head, []byte{0x7F, 'E', 'L', 'F'}),
		bytes.HasPrefix(head, []byte{0x00, 'a', 's', 'm'}),
		bytes.HasPrefix(head, []byte{0xCA, 0xFE, 0xBA, 0xBE}),
		bytes.HasPrefix(head, []byte{0xCF, 0xFA, 0xED, 0xFE}),
		bytes.HasPrefix(head, []byte{0xCE, 0xFA, 0xED, 0xFE}),
		len(head) >= 7 && bytes.HasPrefix(head, []byte("%PDF-")) && head[5] >= '1' && head[5] <= '2' && head[6] == '.',
		bytes.HasPrefix(head, []byte("SQLite format 3\x00")),
		bytes.HasPrefix(head, []byte{'P', 'K', 0x03, 0x04}),
		bytes.HasPrefix(head, []byte{0x1F, 0x8B}),
		bytes.HasPrefix(head, []byte{0x28, 0xB5, 0x2F, 0xFD}),
		bytes.HasPrefix(head, []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}),
		bytes.HasPrefix(head, []byte("Rar!\x1A\x07")),
		bytes.HasPrefix(head, []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}),
		len(head) >= 10 && bytes.HasPrefix(head, []byte("BZh")) && head[3] >= '1' && head[3] <= '9' &&
			(bytes.Equal(head[4:10], []byte{0x31, 0x41, 0x59, 0x26, 0x53, 0x59}) || bytes.Equal(head[4:10], []byte{0x17, 0x72, 0x45, 0x38, 0x50, 0x90})),
		bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}),
		len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF,
		bytes.HasPrefix(head, []byte("GIF87a")) && len(head) >= 13 && head[12] == 0x00,
		bytes.HasPrefix(head, []byte("GIF89a")) && len(head) >= 13 && (head[10]&0x80 != 0 || head[12] == 0x00),
		len(head) >= 12 && string(head[0:4]) == "RIFF" && (string(head[8:12]) == "WEBP" || string(head[8:12]) == "WAVE"),
		len(head) >= 10 && bytes.HasPrefix(head, []byte("ID3")) && head[3] <= 4 && head[4] < 0xFF && (head[6]|head[7]|head[8]|head[9])&0x80 == 0,
		len(head) >= 8 && bytes.HasPrefix(head, []byte("fLaC")) && (head[4]&0x7F) == 0 && head[5] == 0x00,
		len(head) >= 6 && bytes.HasPrefix(head, []byte("OggS")) && head[4] == 0x00,
		len(head) >= 12 && head[0] == 0x00 && head[1] == 0x00 && head[2] == 0x00 && head[3] >= 16 && string(head[4:8]) == "ftyp",
		bytes.HasPrefix(head, []byte{0x1A, 0x45, 0xDF, 0xA3}),
		len(head) >= 16 && (bytes.HasPrefix(head, []byte("wOF2")) || bytes.HasPrefix(head, []byte("wOFF"))) && head[14] == 0x00 && head[15] == 0x00,
		len(head) >= 12 && bytes.HasPrefix(head, []byte("OTTO")) && head[4] == 0x00 && head[5] > 0,
		bytes.HasPrefix(head, []byte{0x00, 0x01, 0x00, 0x00}),
		bytes.HasPrefix(head, []byte{0xD0, 0xCF, 0x11, 0xE0}):
		return true
	default:
		return false
	}
}

// DetectBinaryMagic identifies common binary formats from header magic bytes.
func DetectBinaryMagic(path string, head []byte) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case len(head) >= 2 && head[0] == 'M' && head[1] == 'Z':
		if ext == ".dll" {
			return "Windows PE Dynamic Library (DLL)"
		}
		if ext == ".sys" {
			return "Windows PE Kernel Driver (SYS)"
		}
		return "Windows PE Executable (MZ)"
	case bytes.HasPrefix(head, []byte{0x7F, 'E', 'L', 'F'}):
		return "ELF Binary (Linux/Unix)"
	case bytes.HasPrefix(head, []byte{0x00, 'a', 's', 'm'}):
		return "WebAssembly Module (WASM)"
	case bytes.HasPrefix(head, []byte{0xCA, 0xFE, 0xBA, 0xBE}):
		return "Java Class / Mach-O Universal Binary"
	case bytes.HasPrefix(head, []byte{0xCF, 0xFA, 0xED, 0xFE}), bytes.HasPrefix(head, []byte{0xCE, 0xFA, 0xED, 0xFE}):
		return "Mach-O Binary (macOS)"
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "PDF Document"
	case bytes.HasPrefix(head, []byte("SQLite format 3\x00")):
		return "SQLite 3 Database"
	case bytes.HasPrefix(head, []byte{'P', 'K', 0x03, 0x04}):
		return "ZIP Archive Container"
	case bytes.HasPrefix(head, []byte{0x1F, 0x8B}):
		return "GZIP Compressed Stream"
	case bytes.HasPrefix(head, []byte{0x28, 0xB5, 0x2F, 0xFD}):
		return "Zstandard Compressed Stream (ZSTD)"
	case bytes.HasPrefix(head, []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}):
		return "7-Zip Archive"
	case bytes.HasPrefix(head, []byte("Rar!\x1A\x07")):
		return "RAR Archive"
	case bytes.HasPrefix(head, []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}):
		return "XZ Compressed Stream"
	case bytes.HasPrefix(head, []byte("BZh")):
		return "BZIP2 Compressed Stream"
	case bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}):
		return "PNG Image"
	case len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF:
		return "JPEG Image"
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "GIF Image"
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "WebP Image"
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WAVE":
		return "WAV Audio"
	case bytes.HasPrefix(head, []byte("ID3")):
		return "MP3 Audio (ID3)"
	case bytes.HasPrefix(head, []byte("fLaC")):
		return "FLAC Audio"
	case bytes.HasPrefix(head, []byte("OggS")):
		return "Ogg Media Container"
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		return "ISO BMFF Media (MP4 / MOV / AVIF)"
	case bytes.HasPrefix(head, []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return "Matroska / WebM Media"
	case bytes.HasPrefix(head, []byte("wOF2")):
		return "WOFF2 Web Font"
	case bytes.HasPrefix(head, []byte("wOFF")):
		return "WOFF Web Font"
	case bytes.HasPrefix(head, []byte("OTTO")):
		return "OpenType Font (CFF)"
	case bytes.HasPrefix(head, []byte{0x00, 0x01, 0x00, 0x00}):
		return "TrueType Font / Binary"
	case bytes.HasPrefix(head, []byte{0xD0, 0xCF, 0x11, 0xE0}):
		return "Microsoft Compound File (OLE / MSI / DOC)"
	}
	if ext != "" {
		return strings.ToUpper(strings.TrimPrefix(ext, ".")) + " Binary"
	}
	return "Binary Data"
}

// FormatHexRow formats up to 16 bytes into fixed-width offset, hex pairs (grouped 8+8), and ASCII text.
func FormatHexRow(baseOffset int64, chunk []byte) (addr, hexPart, asciiPart string) {
	addr = fmt.Sprintf("%08X", baseOffset)
	var hb strings.Builder
	var ab strings.Builder
	hb.Grow(49)
	ab.Grow(16)
	const digits = "0123456789ABCDEF"
	for i := 0; i < HexBytesPerRow; i++ {
		if i == 8 {
			hb.WriteByte(' ')
		}
		if i < len(chunk) {
			b := chunk[i]
			hb.WriteByte(digits[b>>4])
			hb.WriteByte(digits[b&0x0F])
			hb.WriteByte(' ')
			if b >= 0x20 && b <= 0x7E {
				ab.WriteByte(b)
			} else {
				ab.WriteByte('.')
			}
		} else {
			hb.WriteString("   ")
		}
	}
	return addr, strings.TrimRight(hb.String(), " "), ab.String()
}

// ComputeFileSHA256 streams absPath to compute its lowercase hex SHA-256 digest.
func ComputeFileSHA256(absPath string) (string, error) {
	return ComputeFileSHA256Context(context.Background(), absPath)
}

func ComputeFileSHA256Context(ctx context.Context, absPath string) (string, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, &ctxReader{ctx: ctx, r: f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
