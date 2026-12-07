package sftpfs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeLocalSHA256AndParseDigestLines(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "payload.bin")
	data := []byte("agent_deck integrity verification payload 2026")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])

	got, err := ComputeLocalSHA256(tmp)
	if err != nil || got != want {
		t.Fatalf("ComputeLocalSHA256 got (%q, %v), want %q", got, err, want)
	}

	// sha256sum / shasum / openssl 输出解析测试
	cases := []struct {
		in    string
		want  string
		avail bool
	}{
		{want + "  /tmp/payload.bin\n", want, true},
		{"\\" + strings.ToUpper(want) + " *file with spaces.bin\n", want, true},
		{"SHA256(/tmp/payload.bin)= " + want + "\n", want, true},
		{"__NO_SHA256__\n", "", false},
		{"not a valid hash line\n", "", false},
	}
	for _, tc := range cases {
		d, ok := ParseSHA256DigestLine(tc.in)
		if ok != tc.avail || d != tc.want {
			t.Fatalf("ParseSHA256DigestLine(%q) = (%q, %v), want (%q, %v)", tc.in, d, ok, tc.want, tc.avail)
		}
	}
}

func TestSCPFallbackHelpersAndHeaderValidation(t *testing.T) {
	if !IsSFTPSubsystemUnavailable(errors.New("ssh: subsystem request failed")) {
		t.Fatalf("expected subsystem request failed to trigger SCP fallback")
	}
	if IsSFTPSubsystemUnavailable(errors.New("permission denied")) {
		t.Fatalf("permission denied must not be treated as SFTP subsystem missing")
	}

	// POSIX 单引号转义与注入拦截
	q, err := QuoteSCPRemotePath("/var/log/my 'file'.log")
	if err != nil || q != `'/var/log/my '\''file'\''.log'` {
		t.Fatalf("QuoteSCPRemotePath got (%q, %v)", q, err)
	}
	for _, bad := range []string{"", "   ", "/tmp/a\nb", "/tmp/a\x00b"} {
		if _, err := QuoteSCPRemotePath(bad); err == nil {
			t.Fatalf("expected error for unsafe SCP path %q", bad)
		}
	}

	// SCP 文件头严格解析
	mode, size, name, err := ParseSCPFileHeader("C0644 1024 report.tar.gz\n")
	if err != nil || mode != 0o644 || size != 1024 || name != "report.tar.gz" {
		t.Fatalf("ParseSCPFileHeader valid got (%o, %d, %q, %v)", mode, size, name, err)
	}
	badHeaders := []string{
		"",
		"D0755 0 subdir",
		"C0644 -1 neg.bin",
		"C0644 10 ../escape.txt",
		"C0644 10 sub/dir.txt",
		"C0644 10 sub\\dir.txt",
		"C0644 10 ..",
		"C0644 10 " + strings.Repeat("a", 4100),
	}
	for _, hdr := range badHeaders {
		if _, _, _, err := ParseSCPFileHeader(hdr); err == nil {
			t.Fatalf("expected ParseSCPFileHeader to reject %q", hdr[:minInt(len(hdr), 40)])
		}
	}
}
