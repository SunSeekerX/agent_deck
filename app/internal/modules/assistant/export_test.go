package assistant

import (
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestMailDraftRoundTrip(t *testing.T) {
	t.Parallel()
	title := "周会\r\nBcc: nobody@example.org"
	text := strings.Repeat("计划正文 ✓\n", 32) + "\r\n.End."
	ext, body, err := DraftFile("mail", title, text, time.Time{})
	if err != nil || ext != ".eml" {
		t.Fatal(ext, err)
	}
	m, err := mail.ReadMessage(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("X-Unsent") != "1" || m.Header.Get("Bcc") != "" || m.Header.Get("To") != "" {
		t.Fatal("draft was addressed")
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil || subject != "周会 Bcc: nobody@example.org" {
		t.Fatal(subject, err)
	}
	data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
	if err != nil || string(data) != text {
		t.Fatal("mail text was changed")
	}
	for _, line := range strings.Split(body, "\r\n") {
		if len(line) > 998 || strings.ContainsAny(line, "\r\n") {
			t.Fatal("invalid RFC 5322 line")
		}
	}
}

func TestCalendarExportUsesUTCAndEscapedText(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 31, 23, 45, 0, 0, time.FixedZone("UTC+08", 8*3600))
	text := "a,b;c\\d\r\nBEGIN:VALARM\n" + strings.Repeat("会议🙂", 30)
	ext, body, err := DraftFile("calendar", "a,b;c", text, start)
	if err != nil || ext != ".ics" {
		t.Fatal(ext, err)
	}
	for _, line := range strings.Split(body, "\r\n") {
		if len(line) > 75 || !utf8.ValidString(line) {
			t.Fatal("improper folded line", line)
		}
	}
	unfolded := strings.ReplaceAll(body, "\r\n ", "")
	for _, required := range []string{"DTSTART:20261231T154500Z\r\n", "DTEND:20261231T164500Z\r\n", "SUMMARY:a\\,b\\;c\r\n", "DESCRIPTION:a\\,b\\;c\\\\d\\nBEGIN:VALARM\\n", "END:VEVENT\r\nEND:VCALENDAR\r\n"} {
		if !strings.Contains(unfolded, required) {
			t.Errorf("missing %q", required)
		}
	}
	if strings.Contains(unfolded, "\nBEGIN:VALARM") {
		t.Fatal("unescaped calendar content")
	}
	for _, bad := range []string{"\x00", "\x01", "invalid\xff"} {
		if _, _, err := DraftFile("calendar", "Title", bad, start); !errors.Is(err, ErrInput) {
			t.Fatal("control character in calendar", err)
		}
	}
	if _, _, err := DraftFile("calendar", "Title", "Body", time.Time{}); !errors.Is(err, ErrInput) {
		t.Fatal("no start")
	}
}

func TestExportRejectsUnexpectedDestination(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	for _, bad := range []string{".html", ".exe", "../ignored.eml", ".txt:stream"} {
		if _, err := OpenableResult(base, bad, "body"); !errors.Is(err, ErrInput) {
			t.Fatal(bad)
		}
	}
	if _, err := OpenableResult("", ".txt", "body"); !errors.Is(err, ErrInput) {
		t.Fatal("empty base accepted")
	}
	first, err := OpenableResult(base, ".txt", "plain")
	if err != nil || filepath.Dir(first) != filepath.Join(base, "assistant", "exports") {
		t.Fatal(first, err)
	}
	if err = WriteExport(first, "replacement"); !errors.Is(err, ErrFile) {
		t.Fatal("overwrite", err)
	}
	if b, err := os.ReadFile(first); err != nil || string(b) != "plain" {
		t.Fatal("original changed", err)
	}
}

func TestExportCannotEscapeDataRoot(t *testing.T) {
	t.Parallel()
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "assistant")); err != nil {
		t.Skip("symlinks unavailable", err)
	}
	if path, err := OpenableResult(dir, ".txt", "private"); path != "" || !errors.Is(err, ErrFile) {
		t.Fatal(path, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote outside the data directory")
	}
}
