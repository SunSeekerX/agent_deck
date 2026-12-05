package sshcore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

// GenerateSSHKeyPair 纯 Go 生成 OpenSSH 格式密钥对（默认 Ed25519，可选 RSA-3072），无需外部 ssh-keygen
func GenerateSSHKeyPair(name, keyType, passphrase string) (SSHKeyRecord, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return SSHKeyRecord{}, i18n.NewError("t_err_ssh_key_name_empty", "Key name cannot be empty", nil, nil)
	}
	kt := strings.ToLower(strings.TrimSpace(keyType))
	if kt == "" {
		kt = "ed25519"
	}

	var (
		privKey any
		pubSSH  ssh.PublicKey
		err     error
	)
	switch kt {
	case "ed25519":
		pub, priv, gerr := ed25519.GenerateKey(rand.Reader)
		if gerr != nil {
			return SSHKeyRecord{}, gerr
		}
		privKey = priv
		pubSSH, err = ssh.NewPublicKey(pub)
	case "rsa":
		priv, gerr := rsa.GenerateKey(rand.Reader, 3072)
		if gerr != nil {
			return SSHKeyRecord{}, gerr
		}
		privKey = priv
		pubSSH, err = ssh.NewPublicKey(&priv.PublicKey)
	default:
		return SSHKeyRecord{}, i18n.NewError("t_err_ssh_key_unsupported_type", "Unsupported SSH key algorithm: {type}", i18n.Args{"type": kt}, nil)
	}
	if err != nil {
		return SSHKeyRecord{}, err
	}

	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(privKey, name+"@agentdeck", []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(privKey, name+"@agentdeck")
	}
	if err != nil {
		return SSHKeyRecord{}, err
	}
	privPEM := string(pem.EncodeToMemory(block))
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubSSH))) + " " + sanitizeKeyComment(name)

	return SSHKeyRecord{
		Name:        name,
		KeyType:     kt,
		Fingerprint: ssh.FingerprintSHA256(pubSSH),
		PublicKey:   pubLine,
		PrivateKey:  privPEM,
		Passphrase:  passphrase,
	}, nil
}

// ParseImportedSSHKey 校验并解析本地文件或 PEM 文本私钥，提取公钥与 SHA256 指纹
func ParseImportedSSHKey(name, privateKeyPEM, passphrase string) (SSHKeyRecord, error) {
	name = strings.TrimSpace(name)
	raw := strings.TrimSpace(privateKeyPEM)
	if name == "" {
		return SSHKeyRecord{}, i18n.NewError("t_err_ssh_key_name_empty", "Key name cannot be empty", nil, nil)
	}
	if raw == "" {
		return SSHKeyRecord{}, i18n.NewError("t_err_ssh_key_content_empty", "Private key content cannot be empty", nil, nil)
	}
	var (
		signer ssh.Signer
		err    error
	)
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(raw), []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey([]byte(raw))
	}
	if err != nil {
		return SSHKeyRecord{}, i18n.NewError("t_err_ssh_parse_key_failed", "Failed to parse SSH private key", nil, err)
	}
	pub := signer.PublicKey()
	kt := strings.TrimPrefix(pub.Type(), "ssh-")
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " " + sanitizeKeyComment(name)
	return SSHKeyRecord{
		Name:        name,
		KeyType:     kt,
		Fingerprint: ssh.FingerprintSHA256(pub),
		PublicKey:   pubLine,
		PrivateKey:  raw + "\n",
		Passphrase:  passphrase,
	}, nil
}

// ImportSSHKeyFile 从本地私钥文件读取并解析为托管密钥记录
func ImportSSHKeyFile(name, path, passphrase string) (SSHKeyRecord, error) {
	b, err := os.ReadFile(expandTildePath(path))
	if err != nil {
		return SSHKeyRecord{}, i18n.NewError("t_err_ssh_read_key_failed", "Failed to read private key file {path}", i18n.Args{"path": path}, err)
	}
	return ParseImportedSSHKey(name, string(b), passphrase)
}

// DeployPublicKey 实现 Windows 原生纯 Go ssh-copy-id：幂等写入远端 ~/.ssh/authorized_keys 并修正 700/600 权限
func DeployPublicKey(ctx context.Context, lease *Lease, publicKey string) (alreadyPresent bool, err error) {
	if lease == nil || lease.IsClosed() {
		return false, i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil)
	}
	pub := strings.TrimSpace(publicKey)
	if pub == "" || strings.ContainsAny(pub, "\r\n'") {
		return false, i18n.NewError("t_err_ssh_pubkey_invalid", "Public key format is invalid", nil, nil)
	}
	// 使用 ssh.ParseAuthorizedKey 做严格语法防注入校验
	if _, _, _, _, perr := ssh.ParseAuthorizedKey([]byte(pub)); perr != nil {
		return false, i18n.NewError("t_err_ssh_pubkey_invalid", "Public key format is invalid", nil, perr)
	}

	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// 通过 stdin 传入公钥避免任何 shell 注入；写入前检测 authorized_keys 末尾是否缺少换行，防止粘连破坏旧公钥
	script := `sh -c 'umask 077; AUTH="$HOME/.ssh/authorized_keys"; mkdir -p "$HOME/.ssh" && chmod 700 "$HOME/.ssh" && touch "$AUTH" && chmod 600 "$AUTH"; KEY=$(cat); if grep -Fqx "$KEY" "$AUTH" 2>/dev/null; then echo "__EXISTS__"; else if [ -s "$AUTH" ] && [ "$(tail -c 1 "$AUTH" | wc -l)" -eq 0 ]; then printf "\n" >> "$AUTH"; fi; printf "%s\n" "$KEY" >> "$AUTH" && echo "__ADDED__"; fi'`
	out, err := runAuxCommandWithContext(runCtx, lease, script, strings.NewReader(pub+"\n"))
	if err != nil {
		return false, fmt.Errorf("deploy public key: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	text := string(out)
	if strings.Contains(text, "__EXISTS__") {
		return true, nil
	}
	if strings.Contains(text, "__ADDED__") {
		return false, nil
	}
	return false, fmt.Errorf("unexpected deploy output: %s", strings.TrimSpace(text))
}

func sanitizeKeyComment(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, name)
	if cleaned == "" {
		return "agentdeck"
	}
	return cleaned + "@agentdeck"
}
