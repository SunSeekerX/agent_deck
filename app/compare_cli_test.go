package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/modules/compare"
)

func TestCompareCLIParsingAndModes(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()

	// 1. Quick compare flags
	p, err := parseCompareCLIArgs([]string{"--quick", "--rules", "a.txt", "b.txt"}, wd)
	if err != nil {
		t.Fatalf("parse quick: %v", err)
	}
	if !p.Headless || !p.QuickMode || !p.QuickRules {
		t.Fatalf("expected Headless+QuickMode+QuickRules, got %+v", p)
	}
	if p.Payload.Left != filepath.Join(wd, "a.txt") || p.Payload.Right != filepath.Join(wd, "b.txt") {
		t.Fatalf("unexpected resolved paths: %+v", p.Payload)
	}

	// 2. 3-way merge
	pMerge, err := parseCompareCLIArgs([]string{"--merge", "l.go", "r.go", "b.go", "out.go"}, wd)
	if err != nil {
		t.Fatalf("parse merge: %v", err)
	}
	if pMerge.Payload.SessionKind != string(compare.SessionTextMerge) {
		t.Fatalf("expected text_merge kind, got %q", pMerge.Payload.SessionKind)
	}
	if pMerge.Payload.Base != filepath.Join(wd, "b.go") || pMerge.Payload.Output != filepath.Join(wd, "out.go") {
		t.Fatalf("unexpected base/output: %+v", pMerge.Payload)
	}

	// 3. Folder sync + clipboard
	pSync, err := parseCompareCLIArgs([]string{"--sync", wd, wd}, wd)
	if err != nil {
		t.Fatalf("parse sync: %v", err)
	}
	if pSync.Payload.SessionKind != string(compare.SessionFolderSync) {
		t.Fatalf("expected folder_sync, got %q", pSync.Payload.SessionKind)
	}
	pClip, err := parseCompareCLIArgs([]string{"--clipboard"}, wd)
	if err != nil || !pClip.Payload.Clipboard {
		t.Fatalf("expected clipboard payload, err=%v p=%+v", err, pClip)
	}

	// 4. Script mode
	pScr, err := parseCompareCLIArgs([]string{"--script", "job.bcs", "arg1", "arg2"}, wd)
	if err != nil {
		t.Fatalf("parse script: %v", err)
	}
	if !pScr.Headless || len(pScr.ScriptArgs) != 2 || pScr.ScriptArgs[0] != "arg1" {
		t.Fatalf("unexpected script parse: %+v", pScr)
	}
}

func TestCompareCLIHeadlessQuickAndScriptExecution(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f1 := filepath.Join(dir, "one.txt")
	f2 := filepath.Join(dir, "two.txt")
	f3 := filepath.Join(dir, "three.txt")
	_ = os.WriteFile(f1, []byte("alpha\nbeta\n"), 0o644)
	_ = os.WriteFile(f2, []byte("alpha\nbeta\n"), 0o644)
	_ = os.WriteFile(f3, []byte("alpha\ngamma\n"), 0o644)

	pSame, err := parseCompareCLIArgs([]string{"--quick", f1, f2}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if code := runHeadlessCompareCLI(pSame); code != compare.QuickExitSame {
		t.Fatalf("expected exit 0 for identical files, got %d", code)
	}

	pDiff, err := parseCompareCLIArgs([]string{"--quick", f1, f3}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if code := runHeadlessCompareCLI(pDiff); code != compare.QuickExitDiff {
		t.Fatalf("expected exit 1 for different files, got %d", code)
	}

	// Headless BC script generating a folder HTML report
	lDir := filepath.Join(dir, "left")
	rDir := filepath.Join(dir, "right")
	_ = os.MkdirAll(lDir, 0o755)
	_ = os.MkdirAll(rDir, 0o755)
	_ = os.WriteFile(filepath.Join(lDir, "a.txt"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(rDir, "a.txt"), []byte("v2"), 0o644)

	repOut := filepath.Join(dir, "report.html")
	scriptFile := filepath.Join(dir, "run.bcs")
	scriptBody := "criteria binary\nload \"%1\" \"%2\"\nfolder-report layout:side-by-side output-to:\"%3\" output-options:html-color\n"
	_ = os.WriteFile(scriptFile, []byte(scriptBody), 0o644)

	pScript, err := parseCompareCLIArgs([]string{"--script", scriptFile, lDir, rDir, repOut}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if code := runHeadlessCompareCLI(pScript); code != 0 {
		t.Fatalf("expected exit 0 for headless script, got %d", code)
	}
	repRaw, err := os.ReadFile(repOut)
	if err != nil || !strings.Contains(string(repRaw), "a.txt") {
		t.Fatalf("expected HTML report containing a.txt, err=%v len=%d", err, len(repRaw))
	}
}

func TestCompareCLISelectLeftAndSecondInstanceForwarding(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	leftFile := filepath.Join(dataDir, "left.txt")
	rightFile := filepath.Join(dataDir, "right.txt")

	pSel, err := parseCompareCLIArgs([]string{"--data-dir", dataDir, "--select-left", leftFile}, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !resolveCompareWithLeftPayload(&pSel, false) {
		t.Fatalf("expected --select-left to handle headlessly")
	}

	payload, ok := parseComparePayloadFromSecondInstance(
		[]string{"agent_deck.exe", "compare", "--data-dir", dataDir, "--with-left", rightFile},
		dataDir, false,
	)
	if !ok || payload == nil {
		t.Fatalf("expected second-instance compare payload (with exe argv[0])")
	}
	if payload.Left != leftFile || payload.Right != rightFile {
		t.Fatalf("expected Left=%q Right=%q, got %+v", leftFile, rightFile, payload)
	}

	payload2, ok2 := parseComparePayloadFromSecondInstance(
		[]string{"compare", "--data-dir", dataDir, "--with-left", rightFile},
		dataDir, false,
	)
	if !ok2 || payload2 == nil || payload2.Left != leftFile || payload2.Right != rightFile {
		t.Fatalf("expected second-instance compare payload (without exe argv[0]), ok=%v got=%+v", ok2, payload2)
	}
}
