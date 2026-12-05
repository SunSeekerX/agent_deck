//go:build !windows

package secretvault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAudit20_20_RandomMasterKeyIndependentOfPublicHostInfo 验证问题 #20：
// 非 Windows 平台不再仅由公开信息（domain|hostname|homedir）推导 AES 密钥，
// 而是使用随机持久化主密钥（0600 权限）经 HMAC-SHA256 派生域密钥。
func TestAudit20_20_RandomMasterKeyIndependentOfPublicHostInfo(t *testing.T) {
	keyPath1 := filepath.Join(t.TempDir(), "vault1", ".vault_master_key")
	keyPath2 := filepath.Join(t.TempDir(), "vault2", ".vault_master_key")

	t.Setenv("AGENT_DECK_VAULT_KEY_PATH", keyPath1)
	const (
		secret = "ssh-private-token-audit20"
		domain = "agent_deck.oauth.v1"
	)

	enc1, err := ProtectWithDomain(secret, domain)
	if err != nil {
		t.Fatalf("ProtectWithDomain #1 failed: %v", err)
	}
	if !strings.HasPrefix(enc1, localVaultPrefix) {
		t.Fatalf("expected prefix %q, got %q", localVaultPrefix, enc1)
	}

	info, err := os.Stat(keyPath1)
	if err != nil {
		t.Fatalf("expected persisted master key file at %s: %v", keyPath1, err)
	}
	rawKeyHex, err := os.ReadFile(keyPath1)
	if err != nil {
		t.Fatalf("read master key file failed: %v", err)
	}
	decodedKey, err := hex.DecodeString(strings.TrimSpace(string(rawKeyHex)))
	if err != nil || len(decodedKey) != masterKeyBytes {
		t.Fatalf("expected %d-byte hex-encoded master key, got len=%d err=%v", masterKeyBytes, len(decodedKey), err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions on master key file, got %o", perm)
	}

	// 验证不能通过旧的公开信息 SHA256(domain|host|home) 解密
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	publicKey := sha256.Sum256([]byte(domain + "|" + host + "|" + home))
	rawCipher, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc1, localVaultPrefix))
	if err != nil {
		t.Fatalf("decode ciphertext failed: %v", err)
	}
	block, _ := aes.NewCipher(publicKey[:])
	gcm, _ := cipher.NewGCM(block)
	if len(rawCipher) > gcm.NonceSize() {
		if _, decErr := gcm.Open(nil, rawCipher[:gcm.NonceSize()], rawCipher[gcm.NonceSize():], nil); decErr == nil {
			t.Fatal("ciphertext must NOT be decryptable using public domain|host|home hash")
		}
	}

	// 切换到独立生成的另一份随机主密钥文件后，即使 hostname/homedir/domain 全部相同也无法解密
	t.Setenv("AGENT_DECK_VAULT_KEY_PATH", keyPath2)
	if _, err := UnprotectWithDomain(enc1, domain); err == nil {
		t.Fatal("expected decrypt with a different master key file to fail")
	}

	// 切回原主密钥文件可正常解密
	t.Setenv("AGENT_DECK_VAULT_KEY_PATH", keyPath1)
	plain, err := UnprotectWithDomain(enc1, domain)
	if err != nil || plain != secret {
		t.Fatalf("expected decrypt with original master key to succeed, got %q err=%v", plain, err)
	}
}
