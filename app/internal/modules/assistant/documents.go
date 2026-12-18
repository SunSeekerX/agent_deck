package assistant

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxText     = 192 << 10
	maxResult   = 96 << 10
	maxFiles    = 24
	maxFileSize = 24 << 20
)

type material struct{ name, text string }

func extension(p string) string { return strings.ToLower(filepath.Ext(p)) }
func readable(p string) bool {
	base := strings.ToLower(filepath.Base(p))
	if base == ".env.example" || strings.HasSuffix(base, ".env.example") {
		return true
	}
	switch extension(p) {
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".log", ".json", ".jsonc", ".xml",
		".docx", ".pptx", ".xlsx", ".srt",
		".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".java", ".c", ".cpp", ".h", ".hpp",
		".cs", ".rb", ".php", ".sh", ".ps1", ".sql", ".yaml", ".yml", ".toml", ".ini",
		".html", ".htm", ".css", ".scss", ".vue", ".svelte", ".bat", ".cmd",
		".mod", ".sum", ".proto", ".graphql", ".dockerfile":
		return true
	}
	return false
}

func eligible(name string) bool {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, ":\\/\x00") || !utf8.ValidString(name) {
		return false
	}
	n := strings.ToLower(name)
	if n == ".env.example" {
		return true
	}
	if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "~") {
		return false
	}
	for _, word := range []string{"credential", "secret", "password", "private_key", "private-key", "api_key", "api-key", "apikey", "api key", "token", "密码", "密钥", "私钥", "令牌"} {
		if strings.Contains(n, word) {
			return false
		}
	}
	switch n {
	case "auth.json", "config.json", "settings.json", "desktop.ini", "thumbs.db":
		return false
	}
	return true
}

// Only use the immediate children of the selected directory, sorted for stable previews.
func listTop(dir *os.File) ([]os.DirEntry, error) {
	a, err := dir.ReadDir(2001)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ErrFile
	}
	if len(a) > 2000 {
		return nil, ErrLimit
	}
	slices.SortFunc(a, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return a, nil
}

func collect(ctx context.Context, paths []string) ([]material, error) {
	var out []material
	var total int
	var matched bool
	seen := map[string]bool{}
	add := func(dir *os.File, name string, explicit bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := strings.ToLower(filepath.Join(dir.Name(), name))
		if seen[key] {
			matched = true
			return nil
		}
		if !readable(name) || !eligible(name) {
			return ErrDocument
		}
		f, err := openSource(dir, name, false)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ErrFile
			}
			if !explicit && errors.Is(err, ErrScope) {
				return nil // Ignore hidden files, reparse points and links in selected folders.
			}
			return err
		}
		defer f.Close()
		if len(out) >= maxFiles {
			return ErrLimit
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return ErrScope
		}
		if info.Size() > maxFileSize {
			return ErrLimit
		}
		var data []byte
		switch extension(name) {
		case ".docx", ".xlsx", ".pptx":
			data, err = readOffice(ctx, f, info.Size(), extension(name))
		default:
			data, err = io.ReadAll(io.LimitReader(f, int64(maxText-total+1)))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrLimit) || len(data) > maxText-total {
			return ErrLimit
		}
		if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return ErrDocument
		}
		value := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
		if value == "" {
			return ErrDocument
		}
		matched = true
		seen[key] = true
		total += len(data)
		out = append(out, material{name, value})
		return nil
	}
	for _, p := range paths {
		matched = false
		if err := collectPath(ctx, p, add); err != nil {
			return nil, err
		}
		if !matched {
			return nil, ErrDocument
		}
	}
	return out, nil
}

func collectPath(ctx context.Context, p string, add func(*os.File, string, bool) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The picker keeps a trailing separator on folder selections. Never
	// broaden a single-file grant if a directory takes its place later.
	if !localSelection(p) {
		return ErrScope
	}
	explicit := !os.IsPathSeparator(p[len(p)-1])
	parent := p
	if explicit {
		parent = filepath.Dir(p)
	}
	dir, err := openSelectedFolder(parent)
	if errors.Is(err, os.ErrNotExist) {
		return ErrFile
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	if explicit {
		return add(dir, filepath.Base(p), true)
	}
	entries, err := listTop(dir)
	if err != nil {
		return err
	}
	for _, item := range entries {
		if !item.Type().IsRegular() || !eligible(item.Name()) || !readable(item.Name()) {
			continue
		}
		if err = add(dir, item.Name(), false); err != nil {
			return err
		}
	}
	return nil
}

// Office archives are streamed in memory. Never extract files, run macros,
// evaluate formulae or resolve external relationships.
func officePart(ext, name string) bool {
	var prefix string
	switch ext {
	case ".docx":
		return name == "word/document.xml"
	case ".pptx":
		prefix = "ppt/slides/slide"
	case ".xlsx":
		if name == "xl/sharedStrings.xml" {
			return true
		}
		prefix = "xl/worksheets/sheet"
	default:
		return false
	}
	number, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	number, ok = strings.CutSuffix(number, ".xml")
	if !ok || number == "" {
		return false
	}
	_, err := strconv.ParseUint(number, 10, 32)
	return err == nil
}

func readOffice(ctx context.Context, f io.ReaderAt, size int64, ext string) ([]byte, error) {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return nil, ErrDocument
	}
	if len(z.File) > 2048 {
		return nil, ErrLimit
	}
	var out bytes.Buffer
	var shared []string
	var parts []*zip.File
	for _, p := range z.File {
		if officePart(ext, p.Name) {
			parts = append(parts, p)
		}
	}
	slices.SortFunc(parts, func(a, b *zip.File) int {
		if len(a.Name) != len(b.Name) {
			return len(a.Name) - len(b.Name)
		}
		return strings.Compare(a.Name, b.Name)
	})
	var remaining uint64 = 16 << 20
	for _, p := range parts {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if p.UncompressedSize64 > remaining {
			return nil, ErrLimit
		}
		remaining -= p.UncompressedSize64
		stream, e := p.Open()
		if e != nil {
			return nil, e
		}
		err = officeXML(ctx, stream, &out, &shared, p.Name == "xl/sharedStrings.xml")
		stream.Close()
		if err != nil {
			return nil, err
		}
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

func officeXML(ctx context.Context, r io.Reader, out *bytes.Buffer, shared *[]string, table bool) error {
	dec := xml.NewDecoder(r)
	var kind string
	var group strings.Builder
	depth := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if out.Len() > maxText || group.Len() > maxText || len(*shared) > 65536 || depth > 256 {
			return ErrLimit
		}
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			depth++
			switch el.Name.Local {
			case "c":
				kind = ""
				for _, a := range el.Attr {
					if a.Name.Local == "t" {
						kind = a.Value
					}
				}
			case "t", "v":
				depth--
				var text string
				if err := dec.DecodeElement(&text, &el); err != nil {
					return err
				}
				if table {
					group.WriteString(text)
					continue
				}
				if kind == "s" && el.Name.Local == "v" {
					n, err := strconv.Atoi(text)
					if err != nil || n < 0 || n >= len(*shared) {
						return ErrDocument
					}
					text = (*shared)[n]
				}
				if len(text) > maxText-out.Len() {
					return ErrLimit
				}
				out.WriteString(text)
			case "tab":
				out.WriteByte('\t')
			case "br":
				out.WriteByte('\n')
			}
		case xml.EndElement:
			depth--
			switch el.Name.Local {
			case "si":
				*shared = append(*shared, group.String())
				group.Reset()
			case "p", "row":
				out.WriteByte('\n')
			case "c":
				kind = ""
				out.WriteByte('\t')
			}
		}
	}
}
