package updater

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"agent_deck/internal/kit/i18n"
)

const releaseSignatureDomain = "agent_deck_release_v1"

// NormalizeAssetKind 将各类内部/清单资产类型归一化为跨语言签名域固定取值（portable | installer | delta）。
func NormalizeAssetKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "portable", "portable_zip", "zip":
		return "portable"
	case "installer", "setup", "exe":
		return "installer"
	case "delta", "patch":
		return "delta"
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

// BuildSignaturePayload 构造带版本、资产类别、差分源版本与 SHA256 绑定的确定性签名载荷。
// 防止未签名清单被篡改时拿历史已签名的旧包做跨版本重放降级或类型混淆攻击。
func BuildSignaturePayload(version, kind, fromVersion, sha256Hex string) ([]byte, error) {
	normVer := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if normVer == "" {
		return nil, errors.New("empty release version for signature")
	}
	normKind := NormalizeAssetKind(kind)
	if normKind != "portable" && normKind != "installer" && normKind != "delta" {
		return nil, fmt.Errorf("unsupported release asset kind %q", kind)
	}
	normFrom := strings.TrimPrefix(strings.TrimSpace(fromVersion), "v")
	if normKind == "delta" && normFrom == "" {
		return nil, errors.New("delta asset signature requires fromVersion")
	}
	if normKind != "delta" {
		normFrom = ""
	}
	normSHA := normalizeSHA256(sha256Hex)
	if !isValidSHA256Hex(normSHA) {
		return nil, errors.New("invalid sha256 hex digest")
	}
	payload := fmt.Sprintf("%s\nversion=%s\nkind=%s\nfrom=%s\nsha256=%s\n",
		releaseSignatureDomain, normVer, normKind, normFrom, normSHA)
	return []byte(payload), nil
}

// GenerateSigningKeyPair 生成用于签署应用更新产物的 Ed25519 密钥对（Base64 编码）。
func GenerateSigningKeyPair() (publicKeyB64, privateKeyB64 string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv), nil
}

// ParsePublicKey 解码 Base64 编码的 32 字节 Ed25519 公钥。
func ParsePublicKey(raw string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid ed25519 update public key")
	}
	return ed25519.PublicKey(b), nil
}

// ParsePrivateKey 解码 Base64 编码的 64 字节 Ed25519 私钥（兼容 32 字节 seed 自动派生）。
func ParsePrivateKey(raw string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("invalid ed25519 update private key")
	}
	switch len(b) {
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	default:
		return nil, errors.New("invalid ed25519 update private key length")
	}
}

// SignReleaseAsset 使用 Ed25519 私钥对绑定了版本、资产类别、源版本与 SHA256 的规范化载荷执行签名。
func SignReleaseAsset(priv ed25519.PrivateKey, version, kind, fromVersion, sha256Hex string) (string, error) {
	payload, err := BuildSignaturePayload(version, kind, fromVersion, sha256Hex)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(priv, payload)
	return base64.StdEncoding.EncodeToString(sig), nil
}

// HasEmbeddedPublicKey 报告当前构建是否内置了强制验签的 Ed25519 公钥。
func HasEmbeddedPublicKey() bool {
	return strings.TrimSpace(BuildUpdatePublicKey) != ""
}

// VerifyReleaseAssetSignature 使用公钥校验绑定了版本与资产元数据的 Ed25519 签名。
// 当 pubKeyB64 为空时跳过非对称验签（仅依赖强制 SHA256）；
// 当 pubKeyB64 非空时必须提供匹配当前 version/kind/fromVersion/sha256 的合法签名，否则拒绝安装。
func VerifyReleaseAssetSignature(version, kind, fromVersion, sha256Hex, sigB64, pubKeyB64 string) error {
	pubRaw := strings.TrimSpace(pubKeyB64)
	if pubRaw == "" {
		return nil
	}
	pub, err := ParsePublicKey(pubRaw)
	if err != nil {
		return i18n.NewError("t_err_updater_signature_invalid", "Update signature verification failed", nil, err)
	}
	sigClean := strings.TrimSpace(sigB64)
	if sigClean == "" {
		return i18n.NewError("t_err_updater_signature_missing", "Update package is missing required Ed25519 signature", nil, nil)
	}
	sig, err := base64.StdEncoding.DecodeString(sigClean)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return i18n.NewError("t_err_updater_signature_invalid", "Update signature verification failed", nil, nil)
	}
	payload, err := BuildSignaturePayload(version, kind, fromVersion, sha256Hex)
	if err != nil {
		return i18n.NewError("t_err_updater_signature_invalid", "Update signature verification failed", nil, err)
	}
	if !ed25519.Verify(pub, payload, sig) {
		return i18n.NewError("t_err_updater_signature_invalid", "Update signature verification failed", nil, nil)
	}
	return nil
}
