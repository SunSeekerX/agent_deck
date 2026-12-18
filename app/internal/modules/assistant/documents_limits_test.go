package assistant

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectSelectionLimitAndPrivacy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	for _, name := range []string{".env.txt", "auth.json", "access_token.csv", "API-KEY.txt", "passwords.txt", "private_key.md", "我的密码.txt", "credentials.json", "~$office.docx"} {
		path := filepath.Join(dir, name)
		createFile(t, path, "ignore")
		if _, err := collect(ctx, []string{path}); err == nil {
			t.Fatalf("read private file %q", name)
		}
	}
	for i := 0; i < maxFiles; i++ {
		createFile(t, filepath.Join(dir, fmt.Sprintf("notes%02d.txt", i)), "hello")
	}
	path := filepath.Join(dir, "notes00.txt")
	items, err := collect(ctx, []string{path, dir + string(filepath.Separator), path})
	if err != nil || len(items) != maxFiles {
		t.Fatalf("duplicates or missing files: %d %v", len(items), err)
	}
	empty := t.TempDir()
	if _, err := collect(ctx, []string{path, empty + string(filepath.Separator)}); !errors.Is(err, ErrDocument) {
		t.Fatalf("omitted empty folder: %v", err)
	}
	createFile(t, filepath.Join(dir, "extra.csv"), "more")
	if _, err := collect(ctx, []string{dir + string(filepath.Separator)}); !errors.Is(err, ErrLimit) {
		t.Fatalf("file limit: %v", err)
	}
	createFile(t, path, strings.Repeat("x", maxText))
	if _, err := collect(ctx, []string{path, filepath.Join(dir, "extra.csv")}); !errors.Is(err, ErrLimit) {
		t.Fatalf("total text: %v", err)
	}
	createFile(t, path, "\x00")
	if _, err := collect(ctx, []string{path}); !errors.Is(err, ErrDocument) {
		t.Fatalf("binary: %v", err)
	}
}

func TestOfficePartScopeAndLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	for _, test := range []struct {
		name  string
		parts map[string]string
		want  string
		err   error
	}{
		{"pages.pptx", map[string]string{
			"ppt/slides/slide2.xml":      "<p><t>two</t></p>",
			"ppt/slides/slide10.xml":     "<p><t>ten</t></p>",
			"ppt/slides/slideHidden.xml": "<p><t>other</t></p>",
			"ppt/slides/slide1.xml.rels": "<p><t>link</t></p>",
		}, "two\n\nten", nil},
		{"invalid.xlsx", map[string]string{
			"xl/worksheets/sheet1.xml": "<row><c t=\"s\"><v>123</v></c></row>",
		}, "", ErrDocument},
		{"large.docx", map[string]string{"word/document.xml": "<p><t>" + strings.Repeat("x", maxText+1) + "</t></p>"}, "", ErrLimit},
		{"deep.docx", map[string]string{"word/document.xml": strings.Repeat("<p>", 300) + strings.Repeat("</p>", 300)}, "", ErrLimit},
	} {
		path := filepath.Join(dir, test.name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		archive := zip.NewWriter(f)
		for name, text := range test.parts {
			writer, err := archive.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = writer.Write([]byte(text)); err != nil {
				t.Fatal(err)
			}
		}
		if err = archive.Close(); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		items, err := collect(ctx, []string{path})
		if !errors.Is(err, test.err) {
			t.Fatalf("%s: got %v want %v", test.name, err, test.err)
		}
		if err == nil && (len(items) != 1 || items[0].text != test.want) {
			t.Fatalf("%s: wrong content %v", test.name, items)
		}
	}
}

func TestDocumentsHonorCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	if _, err := collect(ctx, []string{dir + string(filepath.Separator)}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := planMoves(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := applyMoves(ctx, dir, nil, false); !errors.Is(err, context.Canceled) || !confirmedNoDelivery(err) {
		t.Fatal(err)
	}
}

func TestCollectPreservesUserSelectionType(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "notes.txt")
	folder := path + string(filepath.Separator)
	createFile(t, path, "approved")
	if _, err := collect(ctx, []string{folder}); err == nil {
		t.Fatal("folder authorization reused for a file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	createFile(t, filepath.Join(path, "new.txt"), "requires separate consent")
	if _, err := collect(ctx, []string{path}); err == nil {
		t.Fatal("file authorization expanded to a directory")
	}
	items, err := collect(ctx, []string{folder})
	if err != nil || len(items) != 1 || items[0].name != "new.txt" {
		t.Fatalf("selected folder: %v %v", items, err)
	}
}
