package privacy

import (
	"strings"
	"testing"
)

func TestMaskAccount(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"ssx@gmail.com", "s***@gmail.com"},
		{"dev.primary@gmail.com", "de***ry@gmail.com"},
		{"ssx@itssx.com", "s***@i***.com"},
		{"demo0001@example.com", "de***01@ex***.com"},
		{"alice.wang@mail.acme-corp.co.uk", "al***ng@m***.ac***.co.uk"},
		{"Google · EHGA3GRVQMUK", "Google · EH***UK"},
		{"ssx", "s***"},
		{"alice", "a***e"},
		{"SunSeekerX", "Su***rX"},
	}
	for _, tc := range cases {
		if got := MaskAccount(tc.in); got != tc.want {
			t.Errorf("MaskAccount(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMaskEndpointAndPrivateCheck(t *testing.T) {
	t.Parallel()
	// 官方公开端点与本机回环原样保留（无敏感参数时）
	for _, pub := range []string{
		"https://api.anthropic.com",
		"https://api.openai.com/v1",
		"https://chatgpt.com/backend-api/codex",
		"http://127.0.0.1:18787/proxy/claude",
		"http://localhost:11434/v1",
	} {
		if IsPrivateEndpoint(pub) {
			t.Errorf("expected IsPrivateEndpoint(%q) == false", pub)
		}
		if got := MaskEndpoint(pub); got != pub {
			t.Errorf("MaskEndpoint(%q) = %q, want unchanged", pub, got)
		}
	}

	// 私人中转域名、IP、Query 密钥、Vertex 项目 ID、用户凭据必须脱敏
	privCases := []struct {
		in        string
		forbidden []string
		mustHave  []string
	}{
		{
			in:        "https://relay.itssx.com:8443/v1",
			forbidden: []string{"relay.itssx.com", "itssx"},
			mustHave:  []string{"https://", ":8443/v1", ".com"},
		},
		{
			in:        "http://203.0.113.88:3000/v1",
			forbidden: []string{"203.0.113.88", ".88"},
			mustHave:  []string{"http://203.0.*.*:3000/v1"},
		},
		{
			in:        "https://generativelanguage.googleapis.com/v1beta/models?key=AIzaSyRealSecret1234567890",
			forbidden: []string{"AIzaSyRealSecret1234567890"},
			mustHave:  []string{"generativelanguage.googleapis.com", "key=***"},
		},
		{
			in:        "https://us-central1-aiplatform.googleapis.com/v1/projects/my-secret-gcp-proj/locations/us-central1",
			forbidden: []string{"my-secret-gcp-proj"},
			mustHave:  []string{"/projects/***/locations/"},
		},
		{
			in:        "socks5://myuser:mypass@192.168.50.10:1080",
			forbidden: []string{"myuser", "mypass", "192.168.50.10"},
			mustHave:  []string{"socks5://", "192.168.*.*:1080"},
		},
	}
	for _, tc := range privCases {
		if !IsPrivateEndpoint(tc.in) {
			t.Errorf("expected IsPrivateEndpoint(%q) == true", tc.in)
		}
		got := MaskEndpoint(tc.in)
		for _, bad := range tc.forbidden {
			if strings.Contains(got, bad) {
				t.Errorf("MaskEndpoint(%q) = %q, leaked %q", tc.in, got, bad)
			}
		}
		for _, want := range tc.mustHave {
			if !strings.Contains(got, want) {
				t.Errorf("MaskEndpoint(%q) = %q, missing %q", tc.in, got, want)
			}
		}
	}
}

func TestMaskPathAndSSHEndpoint(t *testing.T) {
	t.Parallel()
	pathCases := []struct {
		in   string
		want string
	}{
		{`C:\Users\ssx_real\.claude\settings.json`, `C:\Users\***\.claude\settings.json`},
		{`C:\Users\Public\Documents\test.json`, `C:\Users\Public\Documents\test.json`},
		{`\\wsl.localhost\Ubuntu-24.04\home\ssx_real\.codex\config.toml`, `\\wsl.localhost\Ubuntu-24.04\home\***\.codex\config.toml`},
		{`/home/ssx_real/.gemini/.env`, `/home/***/.gemini/.env`},
		{`/Users/ssx_real/.claude.json`, `/Users/***/.claude.json`},
		{`sftp://root@203.0.113.9:22/home/ubuntu/.claude.json`, `sftp://r***@203.0.*.*:22/home/***/.claude.json`},
	}
	for _, tc := range pathCases {
		if got := MaskPath(tc.in); got != tc.want {
			t.Errorf("MaskPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := MaskEnvLabel("SSH · root@prod.itssx.com:2222"); strings.Contains(got, "root") || strings.Contains(got, "itssx") {
		t.Errorf("MaskEnvLabel leaked SSH target: %q", got)
	}
}

func TestRedactConfigTextPreservesStructureAndMasksSecrets(t *testing.T) {
	t.Parallel()
	sample := `{
  "model": "claude-sonnet-4-5-20250929",
  "env": {
    "ANTHROPIC_BASE_URL": "https://api.private-relay.itssx.com/v1",
    "ANTHROPIC_AUTH_TOKEN": "my-custom-relay-token-123456"
  },
  "oauthAccount": {
    "emailAddress": "ssx@itssx.com",
    "organizationName": "SSX Studio"
  },
  "mcpPath": "C:\\Users\\ssx_real\\.claude\\mcp.json"
}`
	out := RedactConfigText(sample)
	if !strings.Contains(out, `"model": "claude-sonnet-4-5-20250929"`) {
		t.Fatalf("expected non-sensitive model preserved, got:\n%s", out)
	}
	for _, forbidden := range []string{
		"private-relay", "itssx", "my-custom-relay-token-123456",
		"ssx@itssx.com", "SSX Studio", "ssx_real",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("RedactConfigText leaked %q in:\n%s", forbidden, out)
		}
	}

	tomlSample := `model = "gpt-5.4"
base_url = "https://codex.itssx.com/v1"
OPENAI_API_KEY = "sk-proj-supersecretkey99887766"
`
	tomlOut := RedactConfigText(tomlSample)
	if !strings.Contains(tomlOut, `model = "gpt-5.4"`) {
		t.Fatalf("expected model preserved in TOML, got:\n%s", tomlOut)
	}
	for _, forbidden := range []string{"itssx", "sk-proj-supersecretkey99887766"} {
		if strings.Contains(tomlOut, forbidden) {
			t.Fatalf("RedactConfigText TOML leaked %q in:\n%s", forbidden, tomlOut)
		}
	}
}

func BenchmarkMaskFreeTextCleanFastPath(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = MaskFreeText("官方默认主力配置")
	}
}

func TestPrivacyAuditRegressions(t *testing.T) {
	t.Parallel()

	// #1: OpenCode access/refresh + GitHub Copilot login/user/oauth_token/host
	openCodeAndCopilot := `{
  "anthropic": {
    "type": "oauth",
    "access": "opaqueAccessToken987654",
    "refresh": "opaqueRefreshToken123456",
    "accountId": "acct_987654"
  },
  "last_logged_in_user": {
    "login": "octocat_dev",
    "user": "octocat_user",
    "host": "github.corp.internal"
  },
  "public_github": {
    "host": "github.com",
    "oauth_token": "rawCopilotOAuthValue"
  }
}`
	red1 := RedactConfigText(openCodeAndCopilot)
	for _, leak := range []string{"opaqueAccessToken987654", "opaqueRefreshToken123456", "octocat_dev", "octocat_user", "github.corp.internal", "rawCopilotOAuthValue"} {
		if strings.Contains(red1, leak) {
			t.Fatalf("#1 leaked %q in redacted config:\n%s", leak, red1)
		}
	}
	if !strings.Contains(red1, `"host": "github.com"`) {
		t.Fatalf("#1 should preserve public github.com host, got:\n%s", red1)
	}

	// #2: PowerShell $env:VAR = 'val' (with escaped '' and #), SetEnvironmentVariable, setx
	psSnippet := strings.Join([]string{
		`$env:COPILOT_PROVIDER_TYPE = 'openai'`,
		`$env:COPILOT_PROVIDER_BASE_URL = 'https://relay.itssx.com/v1'`,
		`$env:COPILOT_PROVIDER_API_KEY = 'rawkey#without''prefix123456'`,
		`$env:COPILOT_MODEL = 'gpt-5'`,
		`[Environment]::SetEnvironmentVariable('OPENAI_API_KEY', 'psSecretNoPrefix999', 'User')`,
		`setx ANTHROPIC_API_KEY "setxSecretNoPrefix888"`,
	}, "\n")
	red2 := RedactConfigText(psSnippet)
	for _, leak := range []string{"relay.itssx.com", "rawkey", "prefix123456", "psSecretNoPrefix999", "setxSecretNoPrefix888"} {
		if strings.Contains(red2, leak) {
			t.Fatalf("#2 PowerShell redaction leaked %q:\n%s", leak, red2)
		}
	}
	if !strings.Contains(red2, `$env:COPILOT_PROVIDER_API_KEY = '••••••••'`) || !strings.Contains(red2, `$env:COPILOT_MODEL = 'gpt-5'`) {
		t.Fatalf("#2 unexpected PowerShell redacted output:\n%s", red2)
	}

	// #3: Diff +/- lines, TOML inline tables, quoted keys, multiline strings, JSON array CLI args, # inside quotes
	complexConfig := strings.Join([]string{
		`--- a/C:\Users\alice\.codex\config.toml`,
		`+++ b/C:\Users\alice\.codex\config.toml`,
		`-OPENAI_API_KEY=oldRawEnvSecret123`,
		`+OPENAI_API_KEY=newRawEnvSecret456`,
		`-$env:COPILOT_PROVIDER_API_KEY = 'oldPsKey789'`,
		`+$env:COPILOT_PROVIDER_API_KEY = 'newPsKey012'`,
		`+"api_key" = "quotedKeySecret999"`,
		`+password = "pass#word#tail999" # real comment`,
		`+env = { OPENAI_API_KEY = "inlineSecret111", "X-API-Key" = 'inline#hash222', BASE_URL = "https://priv.itssx.com/v1" }`,
		`+client_secret = """`,
		`+multiLineSecretLineOne`,
		`+multiLineSecretLineTwo`,
		`+"""`,
		`{`,
		`  "args": [`,
		`    "--api-key",`,
		`    "splitArgSecret777",`,
		`    "-H",`,
		`    "Authorization: Bearer splitBearerTok888",`,
		`    "-H",`,
		`    "X-API-Key: splitHeaderKey999",`,
		`    "-e",`,
		`    "SECRET_TOKEN=splitEnvVal666"`,
		`  ]`,
		`}`,
	}, "\n")
	red3 := RedactConfigText(complexConfig)
	for _, leak := range []string{
		"alice", "oldRawEnvSecret123", "newRawEnvSecret456", "oldPsKey789", "newPsKey012",
		"quotedKeySecret999", "pass#word", "tail999", "inlineSecret111", "inline#hash222",
		"priv.itssx.com", "multiLineSecretLineOne", "multiLineSecretLineTwo",
		"splitArgSecret777", "splitBearerTok888", "splitHeaderKey999", "splitEnvVal666",
	} {
		if strings.Contains(red3, leak) {
			t.Fatalf("#3 complex config/diff redaction leaked %q:\n%s", leak, red3)
		}
	}
	if !strings.Contains(red3, `# real comment`) {
		t.Fatalf("#3 should preserve trailing comment after quoted # password:\n%s", red3)
	}

	// #4: MaskFreeText must NOT fast-return past pure alphanumeric Bearer/Basic/AIza tokens
	for _, tc := range []struct {
		in   string
		leak string
	}{
		{"Bearer abcdefgh12345678", "abcdefgh12345678"},
		{"Basic dXNlcjpwYXNzMTIz", "dXNlcjpwYXNzMTIz"},
		{"AIzaSyABCDEFGHIJKLMNOPQRST12", "AIzaSyABCDEFGHIJKLMNOPQRST12"},
		{"Authorization: Bearer purealphanum123456", "purealphanum123456"},
		{"Private Relay (relay.itssx.com)", "relay.itssx.com"},
	} {
		got := MaskFreeText(tc.in)
		if strings.Contains(got, tc.leak) {
			t.Fatalf("#4 MaskFreeText(%q) leaked %q -> %q", tc.in, tc.leak, got)
		}
	}
	// Preserve ordinary non-sensitive strings & public hosts/filenames
	if got := MaskFreeText("主力配置"); got != "主力配置" {
		t.Fatalf("ordinary CJK label modified: %q", got)
	}
	if got := MaskFreeText("settings.json · api.openai.com"); got != "settings.json · api.openai.com" {
		t.Fatalf("public host/filename modified: %q", got)
	}

	// #14: RedactDiffPair marks masked-only secret changes without leaking secrets
	oldCfg := "{\n  \"api_key\": \"sk-old-secret-1111111111\",\n  \"model\": \"claude-sonnet-4-5\"\n}\n"
	newCfg := "{\n  \"api_key\": \"sk-new-secret-2222222222\",\n  \"model\": \"claude-sonnet-4-5\"\n}\n"
	ro, rn, maskedOnly := RedactDiffPair(oldCfg, newCfg)
	if !maskedOnly {
		t.Fatalf("#14 expected maskedOnly=true when only secret value changed")
	}
	if ro == rn {
		t.Fatalf("#14 expected redacted diff pair to remain distinct when secret changed: %q", ro)
	}
	if strings.Contains(ro+rn, "sk-old") || strings.Contains(ro+rn, "sk-new") {
		t.Fatalf("#14 RedactDiffPair leaked secrets:\nold=%s\nnew=%s", ro, rn)
	}
}

func BenchmarkMaskPath(b *testing.B) {
	b.ReportAllocs()
	p := `C:\Users\developer\.claude\settings.json`
	for i := 0; i < b.N; i++ {
		_ = MaskPath(p)
	}
}

func TestPrivacyArrayAndQuotedArgumentValues(t *testing.T) {
	t.Parallel()
	const secret = "OpaqueFixture"
	for _, sample := range []string{
		`args = ['--api-key', 'OpaqueFixture']`,
		`args = ['--token=OpaqueFixture', '--foo', 'keep']`,
		`{"api_key":["OpaqueFixture", "SecondFixture"]}`,
		"token = [\n  'OpaqueFixture',\n   \"SecondFixture\",\n]",
		`servers = [{ name = "ok", secret = ['OpaqueFixture'] }]`,
		`{"providers":[{"access":["OpaqueFixture"]}]}`,
		`secrets = [123456789, 'OpaqueFixture']`,
		`args = ['-H', 'X-Api-Key: OpaqueFixture', '-e', 'SECRET=SecondFixture']`,
		`example --password "two words OpaqueFixture" --region local`,
		`example --token='prefix OpaqueFixture' --region local`,
		`example --secret "prefix \"inner\" OpaqueFixture" --region local`,
		`example --key prefix\ OpaqueFixture --region local`,
	} {
		got := RedactConfigText(sample)
		if strings.Contains(got, secret) || strings.Contains(got, "SecondFixture") || strings.Contains(got, "123456789") || !strings.Contains(got, MaskPlaceholder) {
			t.Errorf("sensitive argument in %q: %q", sample, got)
		}
		if strings.Count(got, "\n") != strings.Count(sample, "\n") || strings.Contains(sample, "--region local") && !strings.Contains(got, "--region local") {
			t.Errorf("changed structure: %q", got)
		}
	}
	for _, ordinary := range []string{`args = ['--model', 'keep', '-v']`, `[providers.client]`, `flags = [true, false, 3]`} {
		if got := RedactConfigText(ordinary); got != ordinary {
			t.Errorf("unexpected edit: %q -> %q", ordinary, got)
		}
	}
}

func TestPrivacyDiffMixedChanges(t *testing.T) {
	t.Parallel()
	a := `{"api_key":"stable", "password":"oldSample"}`
	b := `{"api_key":"stable", "password":"newSample"}`
	before := a + "\r\nmodel = 1\r\n"
	after := "enabled = true\r\n" + b + "\r\nmodel = 2\r\n"
	oldDisplay, newDisplay, only := RedactDiffPair(before, after)
	if only || !strings.Contains(oldDisplay, `"password":"`+MaskPlaceholder+` (-)"`) || !strings.Contains(newDisplay, `"password":"`+MaskPlaceholder+` (+)"`) {
		t.Fatalf("mixed edit missing or assigned to wrong field: %q / %q", oldDisplay, newDisplay)
	}
	if strings.Contains(oldDisplay+newDisplay, "Sample") || strings.Contains(oldDisplay+newDisplay, "stable") || !strings.Contains(newDisplay, "enabled = true\r\n") {
		t.Fatalf("leaked or lost changes: %q / %q", oldDisplay, newDisplay)
	}
	for _, pair := range [][2]string{
		{a, b},
		{`env = { api_key = "stable", password = "oldSample" }`, `env = { api_key = "stable", password = "newSample" }`},
	} {
		oldText, newText, only := RedactDiffPair(pair[0], pair[1])
		if !only || strings.Index(oldText, "(-)") < strings.Index(oldText, "password") || strings.Index(newText, "(+)") < strings.Index(newText, "password") {
			t.Errorf("wrong changed mask: %q / %q", oldText, newText)
		}
	}
}
