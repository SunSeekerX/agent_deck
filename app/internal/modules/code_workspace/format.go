package codews

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DetectLineEnding inspects content and returns "CRLF" when \r\n dominates, otherwise "LF".
func DetectLineEnding(content string) string {
	if content == "" {
		return "LF"
	}
	crlf := strings.Count(content, "\r\n")
	if crlf == 0 {
		return "LF"
	}
	lfOnly := strings.Count(content, "\n") - crlf
	if crlf >= lfOnly {
		return "CRLF"
	}
	return "LF"
}

// ConvertLineEnding normalizes all line endings in content to either "CRLF" or "LF".
func ConvertLineEnding(content, target string) string {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	if strings.EqualFold(target, "CRLF") {
		return strings.ReplaceAll(norm, "\n", "\r\n")
	}
	return norm
}

// ApplySaveCleanup optionally trims trailing whitespace on every line and ensures a trailing newline.
func ApplySaveCleanup(content string, trimTrailing, insertFinalNewline bool, lineEnding string) string {
	if !trimTrailing && !insertFinalNewline {
		return content
	}
	eol := "\n"
	if strings.EqualFold(lineEnding, "CRLF") {
		eol = "\r\n"
	}
	out := content
	if trimTrailing {
		lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
		for i, line := range lines {
			lines[i] = strings.TrimRight(line, " \t")
		}
		out = strings.Join(lines, eol)
	}
	if insertFinalNewline && out != "" && !strings.HasSuffix(out, "\n") {
		out += eol
	}
	return out
}

// FormatDocumentContent formats source text using built-in JSON formatting or an installed
// language formatter (gofmt, rustfmt, ruff/black, prettier) with a bounded timeout, falling
// back to safe whitespace cleanup when no external formatter is installed.
func FormatDocumentContent(ctx context.Context, filePath, content string) (formatted string, formatterName string, changed bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	ext := strings.ToLower(filepath.Ext(filePath))
	eol := DetectLineEnding(content)

	// Built-in zero-subprocess JSON formatter (strictly idempotent trailing newline).
	if ext == ".json" {
		var buf bytes.Buffer
		if jerr := json.Indent(&buf, []byte(content), "", "  "); jerr != nil {
			return content, "json", false, fmt.Errorf("invalid JSON: %w", jerr)
		}
		out := strings.TrimRight(buf.String(), " \t\r\n") + "\n"
		if eol == "CRLF" {
			out = ConvertLineEnding(out, "CRLF")
		}
		return out, "JSON", out != content, nil
	}

	absPath := strings.TrimSpace(filePath)
	if absPath != "" {
		if abs, err := filepath.Abs(absPath); err == nil {
			absPath = abs
		}
	}
	workDir := ""
	if absPath != "" {
		if dir := filepath.Dir(absPath); dir != "" && dir != "." {
			if info, serr := os.Stat(dir); serr == nil && info.IsDir() {
				workDir = dir
			}
		}
	}

	type fmtCandidate struct {
		name string
		bin  string
		args []string
	}
	var cands []fmtCandidate
	switch ext {
	case ".go":
		cands = append(cands, fmtCandidate{name: "gofmt", bin: "gofmt"})
	case ".rs":
		cands = append(cands, fmtCandidate{name: "rustfmt", bin: "rustfmt", args: []string{"--emit", "stdout"}})
	case ".py":
		cands = append(cands,
			fmtCandidate{name: "ruff", bin: "ruff", args: []string{"format", "--stdin-filename", absPath, "-"}},
			fmtCandidate{name: "black", bin: "black", args: []string{"-q", "--stdin-filename", absPath, "-"}},
		)
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".css", ".scss", ".less", ".html", ".vue", ".yaml", ".yml", ".md", ".graphql":
		cands = append(cands, fmtCandidate{name: "prettier", bin: "prettier", args: []string{"--stdin-filepath", absPath}})
	}

	for _, cand := range cands {
		binPath, lerr := exec.LookPath(cand.bin)
		if lerr != nil {
			continue
		}
		cmd := exec.CommandContext(fctx, binPath, cand.args...)
		if workDir != "" {
			cmd.Dir = workDir
		}
		hideFormatCmdWindow(cmd)
		cmd.Stdin = strings.NewReader(content)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if rerr := cmd.Run(); rerr != nil {
			errTxt := strings.TrimSpace(stderr.String())
			if errTxt == "" {
				errTxt = rerr.Error()
			}
			return content, cand.name, false, fmt.Errorf("%s: %s", cand.name, errTxt)
		}
		out := stdout.String()
		if eol == "CRLF" && !strings.Contains(out, "\r\n") && strings.Contains(out, "\n") {
			out = ConvertLineEnding(out, "CRLF")
		}
		return out, cand.name, out != content, nil
	}

	// Safe built-in fallback: trim trailing spaces & ensure final newline.
	cleaned := ApplySaveCleanup(content, true, true, eol)
	return cleaned, "trim", cleaned != content, nil
}
