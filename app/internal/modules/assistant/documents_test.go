package assistant

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func createFile(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestScopedOfficeAndTextSources(t *testing.T) {
	root := t.TempDir()
	createFile(t, filepath.Join(root, "a.txt"), "plain text")
	createFile(t, filepath.Join(root, ".env.txt"), "ignore")
	createFile(t, filepath.Join(root, "auth.json"), "ignore")
	if e := os.Mkdir(filepath.Join(root, "private"), 0700); e != nil {
		t.Fatal(e)
	}
	createFile(t, filepath.Join(root, "private", "info.txt"), "ignore")
	for file, pages := range map[string]map[string]string{
		"b.docx": {"word/document.xml": "<p><t>hello</t></p>"},
		"c.xlsx": {"xl/worksheets/sheet1.xml": `<row><c t="s"><v>0</v></c><c t="n"><v>43</v></c></row>`, "xl/sharedStrings.xml": "<si><t>sample</t></si>"},
		"d.pptx": {"ppt/slides/slide1.xml": "<p><t>slide</t></p>"},
	} {
		f, e := os.Create(filepath.Join(root, file))
		if e != nil {
			t.Fatal(e)
		}
		w := zip.NewWriter(f)
		for name, txt := range pages {
			p, e := w.Create(name)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = p.Write([]byte(txt)); e != nil {
				t.Fatal(e)
			}
		}
		if e = w.Close(); e != nil {
			t.Fatal(e)
		}
		f.Close()
	}
	got, e := collect(context.Background(), []string{root + string(filepath.Separator)})
	if e != nil || len(got) != 4 || got[2].text != "sample\t43" || got[3].text != "slide" {
		t.Fatalf("documents=%v err=%v", got, e)
	}
	createFile(t, filepath.Join(root, "large.txt"), strings.Repeat("x", maxText+1))
	if _, e = collect(context.Background(), []string{root + string(filepath.Separator)}); e != ErrLimit {
		t.Fatal("oversize accepted")
	}
}
func TestPreviewRevalidateMoveAndUndo(t *testing.T) {
	d := t.TempDir()
	ctx := context.Background()
	a, b := filepath.Join(d, "notes.txt"), filepath.Join(d, "p.jpg")
	createFile(t, a, "alpha")
	createFile(t, b, "beta")
	plan, e := planMoves(ctx, d)
	if e != nil || len(plan) != 2 {
		t.Fatal(e, plan)
	}
	createFile(t, b, "changed")
	if e = applyMoves(ctx, d, plan, false); e == nil {
		t.Fatal("changed file moved")
	}
	if _, e = os.Stat(a); e != nil {
		t.Fatal("preflight moved first item")
	}
	createFile(t, b, "beta")
	if e = applyMoves(ctx, d, plan, false); e != nil {
		t.Fatalf("move: %v", e)
	}
	if _, e = os.Stat(filepath.Join(d, "TXT", "notes.txt")); e != nil {
		t.Fatal(e)
	}
	createFile(t, a, "collision")
	if applyMoves(ctx, d, plan, true) == nil {
		t.Fatal("overwrote file")
	}
	if v, _ := os.ReadFile(a); string(v) != "collision" {
		t.Fatal("collision changed")
	}
	if e = os.Remove(a); e != nil {
		t.Fatal(e)
	}
	if e = applyMoves(ctx, d, plan, true); e != nil {
		t.Fatalf("undo: %v", e)
	}
	if v, _ := os.ReadFile(a); string(v) != "alpha" {
		t.Fatal("wrong content")
	}
}
func TestDraftExportKeepsTextInBody(t *testing.T) {
	for _, kind := range []string{"result", "calendar", "mail"} {
		ext, body, e := DraftFile(kind, "Monthly\r\nBcc: alice", strings.Repeat("会议记录", 60)+"\nBEGIN:VALARM", time.Now())
		if e != nil || ext == "" || body == "" {
			t.Fatal(e)
		}
		if kind != "result" && (strings.Contains(body, "\nBcc:") || strings.Contains(body, "\nBEGIN:VALARM")) {
			t.Fatal("injected field")
		}
		if kind == "calendar" {
			for _, l := range strings.Split(body, "\r\n") {
				if len(l) > 75 {
					t.Errorf("long: %d", len(l))
				}
			}
		}
		dest, e := OpenableResult(t.TempDir(), ext, body)
		if e != nil {
			t.Fatal(e)
		}
		if WriteExport(dest, "other") == nil {
			t.Fatal("overwrote draft")
		}
	}
}
