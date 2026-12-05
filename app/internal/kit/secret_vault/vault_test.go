package secretvault

import "testing"

func TestProtectAndUnprotectRoundTrip(t *testing.T) {
	secret := `{"accessToken":"sk-test-1234567890","refreshToken":"rt-中文密钥"}`
	enc, err := ProtectWithDomain(secret, "agent_deck.oauth.v1")
	if err != nil {
		t.Fatalf("ProtectWithDomain failed: %v", err)
	}
	if enc == secret || !IsProtected(enc) {
		t.Fatalf("expected encrypted payload with prefix, got %q", enc)
	}
	// 幂等保护：已加密字符串再次调用不应二次加密
	enc2, err := ProtectWithDomain(enc, "agent_deck.oauth.v1")
	if err != nil || enc2 != enc {
		t.Fatalf("expected idempotent protect, got err=%v", err)
	}

	plain, err := UnprotectWithDomain(enc, "agent_deck.oauth.v1")
	if err != nil {
		t.Fatalf("UnprotectWithDomain failed: %v", err)
	}
	if plain != secret {
		t.Fatalf("round-trip mismatch: got %q want %q", plain, secret)
	}

	// 跨隔离域解密必须失败
	if _, err := UnprotectWithDomain(enc, "agent_deck.other.v1"); err == nil {
		t.Fatal("expected cross-domain decrypt to fail")
	}

	// 拒绝明文回退读取
	if _, err := UnprotectWithDomain("plaintext-secret", "agent_deck.oauth.v1"); err == nil {
		t.Fatal("expected plaintext fallback rejection")
	}
}
