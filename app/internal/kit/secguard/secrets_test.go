package secguard

import (
	"fmt"
	"strings"
	"testing"
)

func TestPEMSecretLengthBounds(t *testing.T) {
	for _, size := range []int{19, 20, 999, 1000, 1001, 4000, 4096, 4097} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			text := "-----BEGIN PRIVATE KEY-----" + strings.Repeat("A", size) + "-----END PRIVATE KEY-----"
			wantMatch := size >= 20 && size <= 4096
			matches := ScanSecrets(text)
			if (len(matches) == 1) != wantMatch {
				t.Fatalf("size=%d: got %d matches, wantMatch=%t", size, len(matches), wantMatch)
			}
			redacted, _ := RedactSecrets(text)
			if wantMatch && redacted != "[REDACTED:pem_private_key]" || !wantMatch && redacted != text {
				t.Fatalf("size=%d: redaction disagrees with length bound", size)
			}
		})
	}
}
