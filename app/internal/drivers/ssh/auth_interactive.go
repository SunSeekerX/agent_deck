package sshcore

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

type interactiveAuthCtxKey struct{}
type readOnlyHostKeyCtxKey struct{}

// withReadOnlyHostKey 标记当前拨号上下文为只读诊断（如 TestConnection 跳板机链路），禁止写入或覆盖 ssh_known_hosts
func withReadOnlyHostKey(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, readOnlyHostKeyCtxKey{}, true)
}

func isReadOnlyHostKey(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(readOnlyHostKeyCtxKey{}).(bool)
	return v
}

// ErrAuthCanceled 标识用户主动取消了交互式 SSH 密码或私钥口令认证弹窗
var ErrAuthCanceled = errors.New("ssh interactive authentication canceled")

// ErrHostKeyChanged 标识远端 SSH 主机公钥指纹相对已保存记录发生变化而被拦截
var ErrHostKeyChanged = errors.New("ssh host key fingerprint changed")

// ErrHostKeyRejected 标识未知主机指纹被用户或非交互策略拒绝
var ErrHostKeyRejected = errors.New("ssh host key fingerprint rejected")

// HostKeyChangedError 携带指纹变更时的主机与新旧 SHA-256 指纹元数据，供上层 UI 渲染内联核验入口
type HostKeyChangedError struct {
	HostID         string
	HostName       string
	HostAddr       string
	OldKeyType     string
	OldFingerprint string
	NewKeyType     string
	NewFingerprint string
	IsJumpHost     bool
}

func (e *HostKeyChangedError) Error() string {
	if e == nil {
		return ErrHostKeyChanged.Error()
	}
	return fmt.Sprintf("host key fingerprint changed for %s (old: %s, new: %s)", e.HostAddr, e.OldFingerprint, e.NewFingerprint)
}

func (e *HostKeyChangedError) Unwrap() error {
	return ErrHostKeyChanged
}

// IsHostKeyChangedError 判断错误是否由远端主机公钥指纹变更拦截产生
func IsHostKeyChangedError(err error) bool {
	return err != nil && errors.Is(err, ErrHostKeyChanged)
}

// AsHostKeyChangedError 提取错误链中的主机公钥指纹变更详情
func AsHostKeyChangedError(err error) (*HostKeyChangedError, bool) {
	var target *HostKeyChangedError
	if err != nil && errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

var errNeedPasswordPrompt = errors.New("ssh interactive password prompt required")

// WithInteractiveAuth 控制当前拨号上下文是否允许触发交互式凭据弹窗（默认 true；后台自动重连、批量运维等设为 false）
func WithInteractiveAuth(ctx context.Context, enabled bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, interactiveAuthCtxKey{}, enabled)
}

// InteractiveAuthEnabled 返回当前拨号上下文是否允许触发交互式凭据弹窗（默认 true）
func InteractiveAuthEnabled(ctx context.Context) bool {
	if ctx == nil {
		return true
	}
	if v, ok := ctx.Value(interactiveAuthCtxKey{}).(bool); ok {
		return v
	}
	return true
}

// NewAuthCanceledError 返回带国际化键的交互认证取消错误（支持 errors.Is(err, ErrAuthCanceled)）
func NewAuthCanceledError() error {
	return i18n.NewError("t_err_ssh_auth_canceled", "SSH authentication canceled", nil, ErrAuthCanceled)
}

// IsAuthCanceledError 判断错误是否由用户主动取消交互式认证弹窗产生
func IsAuthCanceledError(err error) bool {
	return err != nil && errors.Is(err, ErrAuthCanceled)
}

func isSSHPassphraseError(err error) bool {
	if err == nil {
		return false
	}
	var pmErr *ssh.PassphraseMissingError
	if errors.As(err, &pmErr) {
		return true
	}
	if errors.Is(err, x509.IncorrectPasswordError) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "cannot decode encrypted private keys") ||
		strings.Contains(low, "decryption password incorrect") ||
		strings.Contains(low, "incorrect passphrase")
}

func isSSHAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || IsAuthCanceledError(err) || IsHostKeyChangedError(err) || errors.Is(err, ErrHostKeyRejected) {
		return false
	}
	if errors.Is(err, errNeedPasswordPrompt) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, nonAuth := range []string{
		"known_hosts",
		"host key fingerprint",
		"untrusted host fingerprint",
		"2fa authentication canceled",
		"t_err_ssh_hostkey_rejected",
		"t_err_ssh_hostkey_changed",
		"t_err_ssh_2fa_canceled",
	} {
		if strings.Contains(low, nonAuth) {
			return false
		}
	}
	return strings.Contains(low, "unable to authenticate")
}

// serverRejectedAllPasswordMethods 在已向服务器同时提供 password 与 keyboard-interactive 凭据后，
// 判断服务器是否完全未开放任何密码类认证方式（例如仅允许 publickey），避免无意义循环弹窗。
func serverRejectedAllPasswordMethods(err error, triedPassword bool) bool {
	if !triedPassword || err == nil || errors.Is(err, errNeedPasswordPrompt) {
		return false
	}
	low := strings.ToLower(err.Error())
	idx := strings.Index(low, "attempted methods [")
	if idx < 0 {
		return false
	}
	rest := low[idx+len("attempted methods ["):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return false
	}
	methods := rest[:end]
	return !strings.Contains(methods, "password") && !strings.Contains(methods, "keyboard-interactive")
}

// NormalizeTOTPSecret 规范化 Base32 TOTP 密钥（支持粘贴 otpauth://totp/... URI 与含空格/连字符的手动密钥）
func NormalizeTOTPSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "otpauth://") {
		if u, err := url.Parse(s); err == nil {
			if sec := strings.TrimSpace(u.Query().Get("secret")); sec != "" {
				s = sec
			}
		}
	}
	s = strings.ToUpper(s)
	s = strings.NewReplacer(" ", "", "-", "", "\t", "", "\n", "", "\r", "").Replace(s)
	return s
}

// GenerateTOTPCode 纯 Go 实现 RFC 6238 TOTP（HMAC-SHA1, 30 秒周期, 6 位数字验证码）
func GenerateTOTPCode(rawSecret string, now time.Time) (code string, remainSec int, err error) {
	sec := NormalizeTOTPSecret(rawSecret)
	if sec == "" {
		return "", 0, i18n.NewError("t_err_ssh_totp_empty", "TOTP secret is empty", nil, nil)
	}
	// 补齐 Base32 填充
	if pad := len(sec) % 8; pad != 0 {
		sec += strings.Repeat("=", 8-pad)
	}
	key, derr := base32.StdEncoding.DecodeString(sec)
	if derr != nil || len(key) == 0 {
		return "", 0, i18n.NewError("t_err_ssh_totp_invalid", "Invalid Base32 TOTP secret", nil, derr)
	}
	if now.IsZero() {
		now = time.Now()
	}
	unix := now.Unix()
	counter := uint64(unix / 30)
	remain := int(30 - (unix % 30))

	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	otp := binCode % 1000000
	return fmt.Sprintf("%06d", otp), remain, nil
}

// IsOTPChallengePrompt 判断 KeyboardInteractive 问题是否为 2FA/OTP/动态验证码挑战
func IsOTPChallengePrompt(question string) bool {
	q := strings.ToLower(strings.TrimSpace(question))
	for _, kw := range []string{
		"verification code", "authenticator", "one-time", "otp", "totp",
		"2fa", "mfa", "token", "passcode", "duo", "security code", "验证码", "动态码", "口令码",
	} {
		if strings.Contains(q, kw) {
			return true
		}
	}
	return false
}

// IsPasswordChallengePrompt 判断 KeyboardInteractive 问题是否为常规静态密码输入
func IsPasswordChallengePrompt(question string) bool {
	q := strings.ToLower(strings.TrimSpace(question))
	if IsOTPChallengePrompt(q) {
		return false
	}
	return strings.Contains(q, "password") || strings.Contains(q, "passphrase") || strings.Contains(q, "密码")
}

// IsSensitiveTerminalPrompt 判断终端行提示语是否处于密码 / 口令 / PIN / OTP / 密钥输入上下文
func IsSensitiveTerminalPrompt(promptLine string) bool {
	q := strings.ToLower(strings.TrimSpace(promptLine))
	if q == "" {
		return false
	}
	if IsOTPChallengePrompt(q) || IsPasswordChallengePrompt(q) {
		return true
	}
	for _, kw := range []string{
		"passwd", "pin:", "pin code", "enter token", "api key", "secret key", "access key", "口令",
	} {
		if strings.Contains(q, kw) {
			return true
		}
	}
	return false
}
