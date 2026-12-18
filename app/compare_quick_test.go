package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompareCLIBCExitCodes(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	for p, body := range map[string]string{"one.txt": "x\n", "other.txt": "y\n", "crlf.txt": "x\r\n", "spaces.txt": "  x \t\n"} {
		if err := os.WriteFile(filepath.Join(d, p), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		flag, name string
		want       int
	}{{"/qc=size", "other.txt", 1}, {"/qc=crc", "other.txt", 11}, {"/qc", "one.txt", 1}, {"/qc=binary", "other.txt", 11}, {"/quickcompare=rules", "crlf.txt", 2}, {"/qc=rules", "other.txt", 13}, {"/qc=rules", "spaces.txt", 12}, {"/qc=size", "spaces.txt", 11}, {"/qc=crc", "one.txt", 1}, {"/qc=size", ".", 100}, {"/qc", "missing", 100}} {
		sub, _, args := splitCLISubcommand([]string{tc.flag, "one.txt", tc.name})
		if sub != "compare" {
			t.Fatal(sub)
		}
		p, err := parseCompareCLIArgs(args, d)
		if err != nil {
			t.Fatal(err)
		}
		if !p.Headless || !p.QuickMode || !p.BCQuick {
			t.Fatalf("GUI fallback for %s", tc.flag)
		}
		if got := runHeadlessCompareCLI(p); got != tc.want {
			t.Errorf("%v got %d", tc, got)
		}
	}
}

func TestCompareCLIHeadlessDispatchAndFailures(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	for _, argv := range [][]string{
		{"--data-dir", d, "compare", "/qc", "x", "y"},
		{"compare", "--portable", "/qc=rules", "x", "y"},
		{"--data-dir", d, "/qc=binary", "x", "y"},
		{"compare", "--left", "x", "-qc", "--right", "y"},
		{"compare", "x", "y", "/qc"},
		{"--qc", "x", "y"},
	} {
		sub, pre, tail := splitCLISubcommand(argv)
		p, err := parseCompareCLIArgs(append(pre, tail...), d)
		if sub != "compare" || err != nil || !p.Headless || !p.BCQuick || p.Payload.Left != filepath.Join(d, "x") || p.Payload.Right != filepath.Join(d, "y") {
			t.Fatalf("dispatch %q => %+v %v", argv, p, err)
		}
		if _, ok := parseComparePayloadFromSecondInstance(argv, d, false); ok {
			t.Fatal("headless request forwarded to GUI")
		}
	}
	for _, argv := range [][]string{{"--select-left"}, {"--with-left"}, {"--select-left", "x", "y"}, {"--script="}, {"--quick", "x", "y", "z"}, {"/qc", "--script", "a"}, {"x", "y", "--quick"}} {
		if _, err := parseCompareCLIArgs(argv, d); err == nil {
			t.Fatalf("accepted %q", argv)
		}
	}
	p, err := parseCompareCLIArgs([]string{"--data-dir", d, "@job.txt", "/qc", "--quick"}, d)
	if err != nil || !p.Headless || !p.BCScript || p.ScriptPath != filepath.Join(d, "job.txt") || len(p.ScriptArgs) != 2 || p.ScriptArgs[0] != "/qc" || p.BCQuick {
		t.Fatalf("script arguments incorrectly parsed %+v %v", p, err)
	}
	if err := os.WriteFile(filepath.Join(d, "config"), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--select-left", "--with-left"} {
		p, err := parseCompareCLIArgs([]string{"--data-dir", d, flag, "x"}, d)
		if err != nil || !resolveCompareWithLeftPayload(&p, false) || p.ExitCode != 2 {
			t.Fatalf("Explorer failure not reported %s %+v %v", flag, p, err)
		}
	}
}
