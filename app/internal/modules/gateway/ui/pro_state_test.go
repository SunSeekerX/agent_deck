package ui

import (
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	registry "agent_deck/internal/drivers/agents"
)

func TestOAuthPoolSupportedAgentsExcludesUnsupportedGoogleOAuth(t *testing.T) {
	got := make(map[string]bool, len(oauthPoolSupportedAgents))
	for _, ag := range oauthPoolSupportedAgents {
		got[ag.ID] = true
	}
	for _, want := range []string{"claude", "codex", "kiro", "grokbuild", "opencode"} {
		if !got[want] {
			t.Fatalf("expected %q in oauthPoolSupportedAgents, got %+v", want, oauthPoolSupportedAgents)
		}
	}
	for _, forbidden := range []string{"gemini", "antigravity"} {
		if got[forbidden] {
			t.Fatalf("unexpected unsupported native OAuth agent %q in oauthPoolSupportedAgents", forbidden)
		}
	}
}

func TestOpenCodeOAuthPoolExtractionStrictProviderIsolation(t *testing.T) {
	now := time.Now().UTC()

	// 1. Only anthropic + unknown/unsupported vendors (no openai): must never emit api.openai.com.
	accAnthropicOnly := registry.SavedOAuthAccount{
		ID:        "acc-oc-1",
		AgentID:   "opencode",
		Account:   "anthropic, openrouter",
		Note:      "OpenCode Main",
		ExpiresAt: now.Add(time.Hour),
		Files: []registry.SavedOAuthFile{
			{
				RelKey: "opencode_auth",
				Content: `{
					"anthropic": {"type": "oauth", "access": "ant-oauth-secret"},
					"unknown_vendor": {"type": "oauth", "access": "unknown-secret"},
					"google": {"type": "oauth", "access": "ya29.google-secret"},
					"google-vertex": {"type": "oauth", "access": "vertex-secret"},
					"amazon-bedrock": {"type": "api", "key": "bedrock-secret"},
					"openrouter": {"type": "api", "key": "or-secret"}
				}`,
			},
		},
	}

	creds := extractOAuthPoolCredsFromAccounts([]registry.SavedOAuthAccount{accAnthropicOnly}, "opencode")
	if len(creds) != 1 {
		t.Fatalf("expected exactly 1 credential (anthropic only), got %d: %+v", len(creds), creds)
	}
	c := creds[0]
	if c.AccountID != "acc-oc-1:anthropic" || c.Provider != "anthropic" ||
		c.BaseURL != "https://api.anthropic.com" || c.Protocol != appcfg.ProtocolAnthropicMessages ||
		c.AuthHeader != "Authorization" || c.Token != "ant-oauth-secret" {
		t.Fatalf("unexpected anthropic credential from opencode_auth: %+v", c)
	}

	// 2. Multi-provider opencode auth.json: deterministic lexical ordering + exact per-provider endpoint/protocol/authHeader.
	accMulti := registry.SavedOAuthAccount{
		ID:        "acc-oc-2",
		AgentID:   "opencode",
		Account:   "multi",
		Note:      "Multi",
		ExpiresAt: now.Add(time.Hour),
		Files: []registry.SavedOAuthFile{
			{
				RelKey: "opencode_auth",
				Content: `{
					"xai": {"type": "api", "key": "xai-key-1"},
					"openai": {"type": "oauth", "access": "oai-oauth-1"},
					"anthropic": {"type": "api", "key": "sk-ant-api-1"},
					"custom-proxy": {"type": "oauth", "access": "custom-secret"}
				}`,
			},
		},
	}

	for iter := 0; iter < 20; iter++ {
		got := savedAccountToOAuthPoolCredentials(accMulti)
		if len(got) != 3 {
			t.Fatalf("iter %d: expected 3 credentials, got %d: %+v", iter, len(got), got)
		}
		// Lexical order of provider keys: anthropic, openai, xai.
		if got[0].AccountID != "acc-oc-2:anthropic" || got[0].Provider != "anthropic" ||
			got[0].BaseURL != "https://api.anthropic.com" || got[0].Protocol != appcfg.ProtocolAnthropicMessages ||
			got[0].AuthHeader != "x-api-key" || got[0].Token != "sk-ant-api-1" {
			t.Fatalf("iter %d: unexpected anthropic api cred: %+v", iter, got[0])
		}
		if got[1].AccountID != "acc-oc-2:openai" || got[1].Provider != "openai" ||
			got[1].BaseURL != "https://chatgpt.com/backend-api/codex" || got[1].Protocol != appcfg.ProtocolOpenAIResponses ||
			got[1].AuthHeader != "Authorization" || got[1].Token != "oai-oauth-1" {
			t.Fatalf("iter %d: unexpected openai oauth cred: %+v", iter, got[1])
		}
		if got[2].AccountID != "acc-oc-2:xai" || got[2].Provider != "xai" ||
			got[2].BaseURL != "https://api.x.ai/v1" || got[2].Protocol != appcfg.ProtocolGrokResponses ||
			got[2].AuthHeader != "Authorization" || got[2].Token != "xai-key-1" {
			t.Fatalf("iter %d: unexpected xai api cred: %+v", iter, got[2])
		}
	}

	// 3. Respect explicit entry type: type=="api" reads "key", type=="oauth" reads "access".
	accTypeStrict := registry.SavedOAuthAccount{
		ID:      "acc-oc-3",
		AgentID: "opencode",
		Files: []registry.SavedOAuthFile{
			{
				RelKey: "opencode_auth",
				Content: `{
					"openai": {"type": "api", "key": "sk-oai-direct", "access": "wrong-access"},
					"anthropic": {"type": "api", "access": "only-access-missing-key"}
				}`,
			},
		},
	}
	strictCreds := savedAccountToOAuthPoolCredentials(accTypeStrict)
	if len(strictCreds) != 1 || strictCreds[0].Provider != "openai" || strictCreds[0].Token != "sk-oai-direct" ||
		strictCreds[0].BaseURL != "https://api.openai.com/v1" || strictCreds[0].Protocol != appcfg.ProtocolOpenAIResponses ||
		strictCreds[0].AuthHeader != "Authorization" {
		t.Fatalf("expected strict type->field mapping (openai api key only -> api.openai.com/v1), got %+v", strictCreds)
	}
}

func TestOpenCodeOpenAIOAuthVsAPIKeyEndpoints(t *testing.T) {
	cases := []struct {
		name        string
		authJSON    string
		wantBaseURL string
		wantToken   string
	}{
		{
			name:        "explicit_oauth_routes_to_chatgpt_codex",
			authJSON:    `{"openai":{"type":"oauth","access":"chatgpt-oauth-tok"}}`,
			wantBaseURL: "https://chatgpt.com/backend-api/codex",
			wantToken:   "chatgpt-oauth-tok",
		},
		{
			name:        "explicit_api_key_routes_to_api_openai",
			authJSON:    `{"openai":{"type":"api","key":"sk-openai-api"}}`,
			wantBaseURL: "https://api.openai.com/v1",
			wantToken:   "sk-openai-api",
		},
		{
			name:        "implicit_type_with_access_routes_to_chatgpt_codex",
			authJSON:    `{"openai":{"access":"implicit-oauth-tok"}}`,
			wantBaseURL: "https://chatgpt.com/backend-api/codex",
			wantToken:   "implicit-oauth-tok",
		},
		{
			name:        "implicit_type_with_key_routes_to_api_openai",
			authJSON:    `{"openai":{"key":"sk-implicit-api"}}`,
			wantBaseURL: "https://api.openai.com/v1",
			wantToken:   "sk-implicit-api",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := registry.SavedOAuthAccount{
				ID:      "acc-" + tc.name,
				AgentID: "opencode",
				Files: []registry.SavedOAuthFile{
					{RelKey: "opencode_auth", Content: tc.authJSON},
				},
			}
			creds := savedAccountToOAuthPoolCredentials(acc)
			if len(creds) != 1 {
				t.Fatalf("expected 1 credential, got %d: %+v", len(creds), creds)
			}
			c := creds[0]
			if c.Provider != "openai" || c.BaseURL != tc.wantBaseURL ||
				c.Protocol != appcfg.ProtocolOpenAIResponses || c.AuthHeader != "Authorization" ||
				c.Token != tc.wantToken {
				t.Fatalf("unexpected credential: got %+v, want baseURL=%q token=%q", c, tc.wantBaseURL, tc.wantToken)
			}
		})
	}
}

func TestKiroOAuthPoolExtractionProtocolAndRegionValidation(t *testing.T) {
	now := time.Now().UTC()

	// Default region -> us-east-1 + ProtocolKiroEventStream.
	accDefault := registry.SavedOAuthAccount{
		ID:        "acc-kiro-default",
		AgentID:   "kiro",
		Note:      "Kiro Default",
		ExpiresAt: now.Add(time.Hour),
		Files: []registry.SavedOAuthFile{
			{RelKey: "kiro_token", Content: `{"accessToken":"kiro-tok-1"}`},
		},
	}
	creds := extractOAuthPoolCredsFromAccounts([]registry.SavedOAuthAccount{accDefault}, "kiro")
	if len(creds) != 1 {
		t.Fatalf("expected 1 kiro cred, got %+v", creds)
	}
	if creds[0].Protocol != appcfg.ProtocolKiroEventStream ||
		creds[0].BaseURL != "https://codewhisperer.us-east-1.amazonaws.com" ||
		creds[0].Provider != "kiro" || creds[0].AuthHeader != "Authorization" || creds[0].Token != "kiro-tok-1" {
		t.Fatalf("unexpected kiro default cred: %+v", creds[0])
	}

	// Explicit region -> normalized lowercase AWS endpoint.
	accEU := registry.SavedOAuthAccount{
		ID:        "acc-kiro-eu",
		AgentID:   "kiro",
		ExpiresAt: now.Add(time.Hour),
		Files: []registry.SavedOAuthFile{
			{RelKey: "kiro_token", Content: `{"accessToken":"kiro-tok-eu","region":"EU-CENTRAL-1","profileArn":"arn:aws:codewhisperer:eu-central-1:123456789012:profile/P1"}`},
		},
	}
	euCreds := savedAccountToOAuthPoolCredentials(accEU)
	if len(euCreds) != 1 || euCreds[0].BaseURL != "https://codewhisperer.eu-central-1.amazonaws.com" || euCreds[0].Protocol != appcfg.ProtocolKiroEventStream {
		t.Fatalf("unexpected kiro eu-central-1 cred: %+v", euCreds)
	}

	// Malformed/SSRF region values must be rejected.
	for _, badRegion := range []string{"us-east-1.evil.example#", "us-east-1/evil", "us-east-1@evil", "../etc", "invalid"} {
		accBad := registry.SavedOAuthAccount{
			ID:      "acc-kiro-bad",
			AgentID: "kiro",
			Files: []registry.SavedOAuthFile{
				{RelKey: "kiro_token", Content: `{"accessToken":"kiro-tok-bad","region":"` + badRegion + `"}`},
			},
		}
		if got := savedAccountToOAuthPoolCredentials(accBad); len(got) != 0 {
			t.Fatalf("expected invalid region %q to be rejected, got %+v", badRegion, got)
		}
	}

	// Fallback to kiro_cli_sqlite snapshot when kiro_token is absent.
	accCLI := registry.SavedOAuthAccount{
		ID:      "acc-kiro-cli",
		AgentID: "kiro",
		Files: []registry.SavedOAuthFile{
			{
				RelKey:  "kiro_cli_sqlite",
				Content: `{"authKv":{"kirocli:odic:token":"{\"access_token\":\"kiro-cli-tok\",\"region\":\"ap-northeast-1\"}"},"state":{}}`,
			},
		},
	}
	cliCreds := savedAccountToOAuthPoolCredentials(accCLI)
	if len(cliCreds) != 1 || cliCreds[0].Token != "kiro-cli-tok" ||
		cliCreds[0].BaseURL != "https://codewhisperer.ap-northeast-1.amazonaws.com" ||
		cliCreds[0].Protocol != appcfg.ProtocolKiroEventStream {
		t.Fatalf("unexpected kiro CLI sqlite cred: %+v", cliCreds)
	}
}

func TestGeminiAndAntigravityOAuthPoolNeverRouteToPublicGeminiAPI(t *testing.T) {
	now := time.Now().UTC()
	accounts := []registry.SavedOAuthAccount{
		{
			ID:        "acc-gemini-1",
			AgentID:   "gemini",
			Account:   "user@gmail.com",
			ExpiresAt: now.Add(time.Hour),
			Files: []registry.SavedOAuthFile{
				{RelKey: "gemini_oauth_creds", Content: `{"access_token":"ya29.code-assist-only-token"}`},
			},
		},
		{
			ID:        "acc-agy-1",
			AgentID:   "antigravity",
			Account:   "user@gmail.com",
			ExpiresAt: now.Add(time.Hour),
			Files: []registry.SavedOAuthFile{
				{RelKey: "antigravity_oauth_token", Content: `{"token":{"access_token":"ya29.antigravity-ccpa-token"}}`},
			},
		},
	}

	if got := extractOAuthPoolCredsFromAccounts(accounts, "gemini"); len(got) != 0 {
		t.Fatalf("gemini native OAuth must not be routed to public Gemini API, got %+v", got)
	}
	if got := extractOAuthPoolCredsFromAccounts(accounts, "antigravity"); len(got) != 0 {
		t.Fatalf("antigravity native OAuth must not be routed to public Gemini API, got %+v", got)
	}
}

func TestClaudeCodexGrokOAuthPoolExtraction(t *testing.T) {
	accounts := []registry.SavedOAuthAccount{
		{
			ID:      "acc-claude",
			AgentID: "claude",
			Files: []registry.SavedOAuthFile{
				{RelKey: "claude_credentials", Content: `{"claudeAiOauth":{"accessToken":"claude-oauth-tok"}}`},
			},
		},
		{
			ID:      "acc-codex-oauth",
			AgentID: "codex",
			Files: []registry.SavedOAuthFile{
				{RelKey: "codex_auth", Content: `{"tokens":{"access_token":"codex-oauth-tok"},"OPENAI_API_KEY":"sk-ignored-when-oauth"}`},
			},
		},
		{
			ID:      "acc-codex-api",
			AgentID: "codex",
			Files: []registry.SavedOAuthFile{
				{RelKey: "codex_auth", Content: `{"OPENAI_API_KEY":"sk-codex-key"}`},
			},
		},
		{
			ID:      "acc-grok",
			AgentID: "grokbuild",
			Files: []registry.SavedOAuthFile{
				{RelKey: "grok_auth", Content: `{"z_second":{"key":"xai-second"},"a_first":{"key":"xai-first"}}`},
			},
		},
	}

	claudeCreds := extractOAuthPoolCredsFromAccounts(accounts, "claude")
	if len(claudeCreds) != 1 || claudeCreds[0].BaseURL != "https://api.anthropic.com" ||
		claudeCreds[0].Protocol != appcfg.ProtocolAnthropicMessages || claudeCreds[0].AuthHeader != "Authorization" ||
		claudeCreds[0].Token != "claude-oauth-tok" || claudeCreds[0].Provider != "anthropic" {
		t.Fatalf("unexpected claude creds: %+v", claudeCreds)
	}

	codexCreds := extractOAuthPoolCredsFromAccounts(accounts, "codex")
	if len(codexCreds) != 2 {
		t.Fatalf("expected 2 codex creds, got %+v", codexCreds)
	}
	if codexCreds[0].BaseURL != "https://chatgpt.com/backend-api/codex" || codexCreds[0].Protocol != appcfg.ProtocolOpenAIResponses || codexCreds[0].Token != "codex-oauth-tok" {
		t.Fatalf("unexpected codex oauth cred: %+v", codexCreds[0])
	}
	if codexCreds[1].BaseURL != "https://api.openai.com/v1" || codexCreds[1].Protocol != appcfg.ProtocolOpenAIResponses || codexCreds[1].Token != "sk-codex-key" {
		t.Fatalf("unexpected codex api cred: %+v", codexCreds[1])
	}

	grokCreds := extractOAuthPoolCredsFromAccounts(accounts, "grokbuild")
	if len(grokCreds) != 1 || grokCreds[0].BaseURL != "https://api.x.ai/v1" ||
		grokCreds[0].Protocol != appcfg.ProtocolGrokResponses || grokCreds[0].Token != "xai-first" {
		t.Fatalf("unexpected grok creds: %+v", grokCreds)
	}
}

func TestOAuthPoolSnapshotCachePreservesDynamicFreshBeforeStaleOrdering(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	accounts := []registry.SavedOAuthAccount{
		{
			ID:        "acc-soon",
			AgentID:   "claude",
			Note:      "Soon Expiring",
			ExpiresAt: t0.Add(10 * time.Minute),
			Files: []registry.SavedOAuthFile{
				{RelKey: "claude_credentials", Content: `{"claudeAiOauth":{"accessToken":"tok-soon"}}`},
			},
		},
		{
			ID:        "acc-long",
			AgentID:   "claude",
			Note:      "Long Lived",
			ExpiresAt: t0.Add(2 * time.Hour),
			Files: []registry.SavedOAuthFile{
				{RelKey: "claude_credentials", Content: `{"claudeAiOauth":{"accessToken":"tok-long"}}`},
			},
		},
	}

	snap := buildOAuthPoolCacheMap(accounts)

	// At t0, both accounts are fresh -> original order preserved (acc-soon, acc-long).
	atT0 := lookupCachedOAuthPoolCreds(&snap, "claude", t0)
	if len(atT0) != 2 || atT0[0].AccountID != "acc-soon" || atT0[1].AccountID != "acc-long" {
		t.Fatalf("unexpected ordering at t0: %+v", atT0)
	}

	// At t0+30m, acc-soon is stale while acc-long is fresh -> fresh-before-stale without rebuilding snapshot!
	atT30 := lookupCachedOAuthPoolCreds(&snap, "windows:claude", t0.Add(30*time.Minute))
	if len(atT30) != 2 || atT30[0].AccountID != "acc-long" || atT30[1].AccountID != "acc-soon" {
		t.Fatalf("expected fresh-before-stale dynamic reordering at t0+30m, got %+v", atT30)
	}
}
