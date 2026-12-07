package secguard

import (
	"regexp"
	"strings"
)

// SecretMatch describes a high-confidence credential detected in outbound requests or local AI files.
type SecretMatch struct {
	Kind   string `json:"kind"`
	Masked string `json:"masked"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
}

type secretPattern struct {
	kind    string
	needAny []string
	re      *regexp.Regexp
}

const maxCollectedSecretsPerPattern = 256

var secretPatterns = []secretPattern{
	{
		kind:    "pem_private_key",
		needAny: []string{"PRIVATE KEY-----"},
		re:      regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA |PGP |ENCRYPTED )?PRIVATE KEY-----[\s\S]{20,1000}?[\s\S]{0,1000}?[\s\S]{0,1000}?[\s\S]{0,1000}?[\s\S]{0,96}?-----END (?:RSA |EC |OPENSSH |DSA |PGP |ENCRYPTED )?PRIVATE KEY-----`),
	},
	{
		kind:    "aws_access_key",
		needAny: []string{"AKIA", "ASIA"},
		re:      regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	},
	{
		kind:    "github_token",
		needAny: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"},
		re:      regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{30,}\b|\bgithub_pat_[A-Za-z0-9_]{30,}\b`),
	},
	{
		kind:    "anthropic_api_key",
		needAny: []string{"sk-ant-"},
		re:      regexp.MustCompile(`\bsk-ant-(?:api\d{2}|oat\d{2})-[A-Za-z0-9\-_]{24,}\b`),
	},
	{
		kind:    "openai_api_key",
		needAny: []string{"sk-"},
		re:      regexp.MustCompile(`\bsk-(?:proj|svcacct)-[A-Za-z0-9\-_]{24,}\b|\bsk-[A-Za-z0-9]{44,}\b`),
	},
	{
		kind:    "google_api_key",
		needAny: []string{"AIza"},
		re:      regexp.MustCompile(`\bAIza[0-9A-Za-z\-_]{35}\b`),
	},
	{
		kind:    "slack_token",
		needAny: []string{"xoxb-", "xoxa-", "xoxp-", "xoxr-", "xoxs-"},
		re:      regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z\-]{18,}\b`),
	},
	{
		kind:    "stripe_live_key",
		needAny: []string{"sk_live_", "rk_live_"},
		re:      regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{24,}\b`),
	},
	{
		kind:    "database_uri_credential",
		needAny: []string{"://"},
		re:      regexp.MustCompile(`\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|rediss|amqp)://[^:\s/@"'` + "`" + `]+:[^@\s"'` + "`" + `]{6,}@[^\s"'` + "`" + `]+`),
	},
}

func containsAnyLiteral(text string, literals []string) bool {
	if len(literals) == 0 {
		return true
	}
	for _, lit := range literals {
		if strings.Contains(text, lit) {
			return true
		}
	}
	return false
}

// ScanSecrets locates high-confidence live secrets in text, skipping obvious placeholder samples.
// Placeholder samples never consume the result cap, so any real credential later in the payload is still caught.
func ScanSecrets(text string) []SecretMatch {
	if text == "" {
		return nil
	}
	var out []SecretMatch
	for _, pat := range secretPatterns {
		if !containsAnyLiteral(text, pat.needAny) {
			continue
		}
		foundForPat := 0
		offset := 0
		for offset < len(text) && foundForPat < maxCollectedSecretsPerPattern {
			loc := pat.re.FindStringIndex(text[offset:])
			if loc == nil {
				break
			}
			start := offset + loc[0]
			end := offset + loc[1]
			if end <= offset {
				offset++
				continue
			}
			offset = end
			val := text[start:end]
			if isLikelyPlaceholderSecret(val) {
				continue
			}
			out = append(out, SecretMatch{
				Kind:   pat.kind,
				Masked: maskSecretValue(pat.kind, val),
				Start:  start,
				End:    end,
			})
			foundForPat++
		}
	}
	return out
}

// RedactSecrets replaces all high-confidence live secrets with [REDACTED:<kind>] placeholders.
func RedactSecrets(text string) (string, []SecretMatch) {
	matches := ScanSecrets(text)
	if len(matches) == 0 {
		return text, nil
	}
	redacted := text
	for _, pat := range secretPatterns {
		if !containsAnyLiteral(redacted, pat.needAny) {
			continue
		}
		redacted = pat.re.ReplaceAllStringFunc(redacted, func(val string) string {
			if isLikelyPlaceholderSecret(val) {
				return val
			}
			return "[REDACTED:" + pat.kind + "]"
		})
	}
	return redacted, matches
}

func isLikelyPlaceholderSecret(val string) bool {
	lo := strings.ToLower(val)
	for _, marker := range []string{
		"example", "placeholder", "your_api_key", "your-api-key",
		"xxxxxxxx", "00000000", "12345678", "dummy", "redacted", "changeme",
	} {
		if strings.Contains(lo, marker) {
			return true
		}
	}
	return false
}

func maskSecretValue(kind, val string) string {
	if kind == "pem_private_key" {
		return "-----BEGIN PRIVATE KEY-----...[REDACTED]"
	}
	if len(val) <= 10 {
		return "***"
	}
	return val[:6] + "..." + val[len(val)-4:]
}
