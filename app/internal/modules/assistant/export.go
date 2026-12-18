package assistant

import (
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"github.com/google/uuid"
)

const maxMarkdownExportBytes = 32 << 20

// Use the same bounded MIME body for an editable draft and a delivered email.
func writeMailBody(w io.Writer, text string) error {
	const headers = "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n"
	if _, err := io.WriteString(w, headers); err != nil {
		return err
	}
	raw := base64.StdEncoding.EncodeToString([]byte(text))
	for len(raw) > 0 {
		n := min(76, len(raw))
		if _, err := io.WriteString(w, raw[:n]+"\r\n"); err != nil {
			return err
		}
		raw = raw[n:]
	}
	return nil
}

func validDraftText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, c := range text {
		if c == 0x7f || c < 0x20 && c != '\r' && c != '\n' && c != '\t' {
			return false
		}
	}
	return true
}

// Draft files have fixed extensions and contain no executable HTML or alarm
// actions. They are exported only on a user gesture, never by a timer.
func DraftFile(kind, title, text string, start time.Time) (string, string, error) {
	if text == "" || len(title) > 512 || !validDraftText(title) {
		return "", "", ErrInput
	}
	title = strings.Join(strings.Fields(title), " ")
	if kind == "markdown" || kind == "md" {
		if len(text) > maxMarkdownExportBytes || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
			return "", "", ErrInput
		}
		return ".md", text, nil
	}
	if len(text) > maxResult || !validDraftText(text) {
		return "", "", ErrInput
	}
	switch kind {
	case "result":
		return ".txt", text, nil
	case "mail":
		var b strings.Builder
		b.WriteString("X-Unsent: 1\r\nSubject: " + mime.BEncoding.Encode("UTF-8", title) + "\r\n")
		if err := writeMailBody(&b, text); err != nil {
			return "", "", ErrFile
		}
		return ".eml", b.String(), nil
	case "calendar":
		if start.IsZero() || start.UTC().Year() < 1 || start.Add(time.Hour).UTC().Year() > 9999 {
			return "", "", ErrInput
		}
		const stamp = "20060102T150405Z"
		var b strings.Builder
		for _, field := range []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//AgentDeck//Assistant//EN", "BEGIN:VEVENT", "UID:" + uuid.NewString() + "@agentdeck.local", "DTSTAMP:" + time.Now().UTC().Format(stamp), "DTSTART:" + start.UTC().Format(stamp), "DTEND:" + start.Add(time.Hour).UTC().Format(stamp), "SUMMARY:" + icsText(title), "DESCRIPTION:" + icsText(text), "END:VEVENT", "END:VCALENDAR"} {
			used := 0
			for _, r := range field {
				n := utf8.RuneLen(r)
				if used+n > 75 {
					b.WriteString("\r\n ")
					used = 1
				}
				b.WriteRune(r)
				used += n
			}
			b.WriteString("\r\n")
		}
		return ".ics", b.String(), nil
	}
	return "", "", ErrInput
}
func icsText(s string) string {
	return strings.NewReplacer("\\", "\\\\", "\r\n", "\\n", "\r", "\\n", "\n", "\\n", ";", "\\;", ",", "\\,").Replace(s)
}
func WriteExport(path, body string) error {
	if !filepath.IsAbs(path) {
		return ErrInput
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return ErrFile
	}
	defer root.Close()
	return writeExport(root, filepath.Base(path), body)
}
func writeExport(root *os.Root, path, body string) error {
	ext := filepath.Ext(path)
	limit := maxResult * 4
	if ext == ".md" {
		limit = maxMarkdownExportBytes
	}
	if !exportType(ext) || body == "" || len(body) > limit || !utf8.ValidString(body) || strings.IndexByte(body, 0) >= 0 {
		return ErrInput
	}
	f, e := root.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		return ErrFile
	}
	_, e = f.WriteString(body)
	if e == nil {
		e = f.Sync()
	}
	info, _ := f.Stat()
	if e2 := f.Close(); e != nil || e2 != nil {
		if current, err := root.Lstat(path); err == nil && info != nil && os.SameFile(info, current) {
			_ = root.Remove(path)
		}
		return ErrFile
	}
	return nil
}
func exportType(ext string) bool {
	return ext == ".txt" || ext == ".md" || ext == ".ics" || ext == ".eml"
}

// ExportMarkdownToFile atomically writes full Markdown content (up to 32 MiB) to an
// explicit absolute .md file path with path-safety validation.
func ExportMarkdownToFile(path, content string) error {
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) || len(path) > 4096 || !utf8.ValidString(path) || strings.IndexByte(path, 0) >= 0 {
		return ErrInput
	}
	abs := filepath.Clean(path)
	if !strings.EqualFold(filepath.Ext(abs), ".md") {
		return ErrInput
	}
	if isHardBlockedWritePath(abs, "") {
		return ErrScope
	}
	if content == "" || len(content) > maxMarkdownExportBytes || !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return ErrInput
	}
	parent := filepath.Dir(abs)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return ErrFile
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return ErrFile
	}
	defer root.Close()
	if err := appcfg.AtomicWriteFile(abs, []byte(content), 0600); err != nil {
		return ErrFile
	}
	return nil
}
func OpenableResult(dir, ext, body string) (string, error) {
	if !filepath.IsAbs(dir) || !exportType(ext) {
		return "", ErrInput
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", ErrFile
	}
	defer root.Close()
	base := filepath.Join("assistant", "exports")
	if err := root.MkdirAll(base, 0700); err != nil {
		return "", ErrFile
	}
	path := filepath.Join(base, fmt.Sprintf("AgentDeck_%s_%s%s", time.Now().Format("20060102_150405"), uuid.NewString()[:8], ext))
	if err := writeExport(root, path, body); err != nil {
		return "", err
	}
	return filepath.Join(dir, path), nil
}
