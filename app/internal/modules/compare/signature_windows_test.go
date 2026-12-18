//go:build windows

package compare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPEImportAndSignature(t *testing.T) {
	t.Parallel()
	name := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	info := ParseBinaryVersionBytes(name, b)
	if info.Format != "PE (Windows)" || len(info.Imports) == 0 {
		t.Fatalf("imports missing, %s", info.Format)
	}
	hasDLL := false
	for _, s := range info.Imports {
		if strings.HasSuffix(strings.ToLower(s), ".dll") {
			hasDLL = true
		}
	}
	if !hasDLL {
		t.Fatal("no DLL imports")
	}
	if verifySignature([]byte("untrusted input")) == "verified" {
		t.Fatal("invalid signature accepted")
	}
	if info.HasAuthenticode && info.SignatureStatus != "verified" {
		t.Fatal("unverified image claims valid signature")
	}
}
