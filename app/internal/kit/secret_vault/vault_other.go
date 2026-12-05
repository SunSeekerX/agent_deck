//go:build !windows

package secretvault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"agent_deck/internal/kit/i18n"
)

const (
	localVaultPrefix = "local:v2:"
	defaultDomain    = "agent_deck.vault.v1"
	masterKeyBytes   = 32
)

var masterKeyMu sync.Mutex

func masterKeyPath() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("AGENT_DECK_VAULT_KEY_PATH")); custom != "" {
		return filepath.Clean(custom), nil
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		return filepath.Join(cfgDir, "agent_deck", ".vault_master_key"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate user directory for vault master key: %w", err)
	}
	return filepath.Join(home, ".agent_deck", ".vault_master_key"), nil
}

// loadOrCreateMasterKey 从仅当前用户可读 (0600) 的私密主密钥文件读取 256 位高熵随机主密钥，
// 若不存在则使用 crypto/rand 原子生成并落盘（绝不依赖 hostname/homedir 等公开信息派生密钥）。
func loadOrCreateMasterKey() ([]byte, error) {
	masterKeyMu.Lock()
	defer masterKeyMu.Unlock()

	keyPath, err := masterKeyPath()
	if err != nil {
		return nil, err
	}
	if raw, rerr := readMasterKeyFile(keyPath); rerr == nil {
		return raw, nil
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return nil, rerr
	}

	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, fmt.Errorf("failed to create vault key directory: %w", err)
	}

	key := make([]byte, masterKeyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("failed to generate random vault master key: %w", err)
	}
	encoded := []byte(hex.EncodeToString(key) + "\n")

	f, err := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return readMasterKeyFile(keyPath)
		}
		return nil, fmt.Errorf("failed to create vault master key file: %w", err)
	}
	if _, werr := f.Write(encoded); werr != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return nil, werr
	}
	if serr := f.Sync(); serr != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return nil, serr
	}
	if cerr := f.Close(); cerr != nil {
		return nil, cerr
	}
	return key, nil
}

func readMasterKeyFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != masterKeyBytes {
		return nil, fmt.Errorf("corrupt vault master key file %s", path)
	}
	return key, nil
}

func deriveDomainKey(domain string) ([]byte, error) {
	if strings.TrimSpace(domain) == "" {
		domain = defaultDomain
	}
	master, err := loadOrCreateMasterKey()
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, master)
	_, _ = mac.Write([]byte("agent_deck.kdf.v2|" + domain))
	return mac.Sum(nil), nil
}

// Protect 在非 Windows 环境使用基于 256 位随机主密钥派生的 AES-256-GCM 加密敏感凭据
func Protect(plain string) (string, error) {
	return ProtectWithDomain(plain, defaultDomain)
}

// Unprotect 在非 Windows 环境解密默认域敏感凭据
func Unprotect(stored string) (string, error) {
	return UnprotectWithDomain(stored, defaultDomain)
}

// ProtectWithDomain 使用指定隔离域密钥在非 Windows 环境加密敏感凭据
func ProtectWithDomain(plain, domain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if strings.HasPrefix(plain, localVaultPrefix) {
		return plain, nil
	}
	key, err := deriveDomainKey(domain)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), []byte(domain))
	return localVaultPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// UnprotectWithDomain 使用指定隔离域密钥在非 Windows 环境解密敏感凭据
func UnprotectWithDomain(stored, domain string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if !strings.HasPrefix(stored, localVaultPrefix) {
		return "", i18n.NewError("t_err_vault_unknown_format", "Unknown credential ciphertext format; plaintext fallback refused", nil, nil)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, localVaultPrefix))
	if err != nil {
		return "", err
	}
	key, err := deriveDomainKey(domain)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", i18n.NewError("t_err_vault_invalid_length", "Invalid credential ciphertext length", nil, nil)
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(domain))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// IsProtected 判断字符串是否已是本库加密后的密文格式
func IsProtected(v string) bool {
	return strings.HasPrefix(v, localVaultPrefix)
}
