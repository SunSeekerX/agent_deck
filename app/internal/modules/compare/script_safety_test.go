package compare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScriptSelectionAndErrors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	l, r := filepath.Join(root, "left folder"), filepath.Join(root, "right folder")
	for _, d := range []string{l, r} {
		if err := os.Mkdir(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	lp, rp := filepath.Join(l, "item"), filepath.Join(r, "item")
	if err := os.WriteFile(lp, []byte("older"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rp, []byte("newer"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(lp, time.Now(), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	run := func(body string) ScriptRunResult {
		return RunScript(ctx, "load \"%1\" \"%2\"\n"+body, []string{l, r}, VFSOpenOptions{}, nil)
	}
	if res := run("select left.newer.files\ncopy left->right"); res.ExitCode != 0 || len(res.Logs) == 0 || !strings.Contains(res.Logs[len(res.Logs)-1].Message, "0 copied") {
		t.Fatal(res)
	}
	for _, body := range []string{"select all\ncopy invalid", "select all\ncopy left->right\nunknown", "sync bogus", "option confirm:no-to-all\nsync mirror:left->right", "select unknown\ncopy left->right", "copy left->right", "load \"%3\" bad"} {
		if res := run(body); res.ExitCode == 0 {
			t.Fatal(body)
		}
	}
	if b, _ := os.ReadFile(rp); string(b) != "newer" {
		t.Fatal("selection overwrote newer file")
	}
	if res := run("load broken.zip missing"); res.ExitCode == 0 {
		t.Fatal(res)
	}
	if res := run("select all.files\ncopy left->right"); res.ExitCode != 0 {
		t.Fatal(res)
	}
	if b, _ := os.ReadFile(rp); string(b) != "older" {
		t.Fatal("failed copy")
	}
}

func TestCredentialFreeSessionAndLabels(t *testing.T) {
	t.Parallel()
	raw := "ftp://user:private@host/path?access=token"
	p := filepath.Join(t.TempDir(), "session.json")
	if err := SaveSessionStore(p, SessionStoreData{Recent: []SavedSession{{Left: raw, Output: raw}}, Saved: []SavedSession{{Right: raw, Base: raw}}}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "token") || !strings.Contains(string(b), "ftp://host/path") {
		t.Fatal("endpoint secrets in session data")
	}
}

func TestScriptFilterAfterLoadAndSelectionScope(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	l, r, dst := filepath.Join(d, "l"), filepath.Join(d, "r"), filepath.Join(d, "out")
	for _, dir := range []string{l, r} {
		if err := os.MkdirAll(filepath.Join(dir, "dir"), 0755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"keep.tmp", "dir/one", "dir/excluded.tmp"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(dir), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	run := func(script string) ScriptRunResult {
		return RunScript(t.Context(), "load %1 %2\n"+script, []string{l, r, dst}, VFSOpenOptions{}, nil)
	}
	for _, s := range []string{"select left.right.orphan\ncopy left->right", "select all\nfilter -*.tmp\ncopy left->right", "select all\ncopy left->right\ntext-report output-to:%3"} {
		if run(s).ExitCode == 0 {
			t.Errorf("accepted %s", s)
		}
	}
	if res := run("criteria binary\nfilter -*.tmp\nexpand all\nselect left.diff.files\ncopyto left %3"); res.ExitCode != 0 {
		t.Fatal(res)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "dir", "one")); err != nil || string(b) != l {
		t.Fatalf("copyto: %s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "dir", "excluded.tmp")); !os.IsNotExist(err) {
		t.Fatal("excluded file exported")
	}
	if res := run("filter -*.tmp\ncriteria binary\nsync mirror:left->right"); res.ExitCode != 0 {
		t.Fatal(res)
	}
	for f, want := range map[string]string{"keep.tmp": r, "dir/one": l, "dir/excluded.tmp": r} {
		if b, err := os.ReadFile(filepath.Join(r, f)); err != nil || string(b) != want {
			t.Errorf("wrong sync content %s %s %v", f, b, err)
		}
	}
}

func TestSessionStorePreservesInvalidAndFutureData(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "sessions.json")
	if err := SaveSessionStore(p, DefaultSessionStoreData()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"null", "{", `{"version":9,"unknown":"future"}`} {
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SaveSessionStore(p, DefaultSessionStoreData()); err == nil {
			t.Fatalf("overwrote %q", bad)
		}
		if b, _ := os.ReadFile(p); string(b) != bad {
			t.Fatalf("store damaged %q", b)
		}
	}
}
