package relaydir

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
	"github.com/klauspost/compress/zstd"
	"gopkg.in/yaml.v3"
)

func TestBuiltinDirectoryIntegrityAndCleanURLs(t *testing.T) {
	mgr := NewManager(t.TempDir())
	all := mgr.List(FilterOptions{PreferCN: true})
	if len(all) < 25 {
		t.Fatalf("expected at least 25 builtin relay directory entries, got %d", len(all))
	}
	seenID := map[string]bool{}
	for _, e := range all {
		if e.ID == "" || e.Name == "" {
			t.Fatalf("entry missing id/name: %+v", e)
		}
		if seenID[e.ID] {
			t.Fatalf("duplicate builtin id: %s", e.ID)
		}
		seenID[e.ID] = true
		for _, u := range []string{e.Homepage, e.APIKeyURL} {
			if strings.Contains(u, "aff=") || strings.Contains(u, "ref=") || strings.Contains(u, "invitecode=") {
				t.Fatalf("entry %s contains unstripped affiliate param in %q", e.ID, u)
			}
		}
	}
	if _, ok := mgr.FindByID("nexus_llysc"); !ok {
		t.Fatalf("expected nexus_llysc in builtin directory")
	}
	if matched, ok := mgr.MatchByBaseURL("https://nexusacc.itssx.com/api/common/v1"); !ok || matched.ID != "nexus_llysc" {
		t.Fatalf("expected MatchByBaseURL to resolve nexus_llysc, got (%+v, %v)", matched, ok)
	}
}

func TestSanitizeDedupeAndNonLLMFilter(t *testing.T) {
	if got := SanitizeURL("https://www.packyapi.ai/register?aff=cc-switch&utm_source=github"); got != "https://www.packyapi.ai" {
		t.Fatalf("unexpected SanitizeURL result: %q", got)
	}
	if !IsExcludedNonLLMHost("https://bestproxy.com/?keyword=123") {
		t.Fatalf("expected bestproxy.com to be excluded")
	}
	if !IsExcludedNonLLMHost("https://roxybrowser.com/invite/abc") {
		t.Fatalf("expected roxybrowser.com to be excluded")
	}
	if IsExcludedNonLLMHost("https://api.fenno.ai") {
		t.Fatalf("fenno.ai must not be excluded")
	}

	merged := MergeAndDedupe(
		[]RelayEntry{
			{
				ID:        "packy_a",
				Name:      "PackyCode",
				Tier:      TierRelayVerified,
				Homepage:  "https://www.packyapi.ai/register?aff=foo",
				Protocols: []appcfg.Protocol{appcfg.ProtocolAnthropicMessages},
				Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolAnthropicMessages: "https://www.packyapi.ai"},
				Sources:   []string{"cc-switch"},
			},
			{
				ID:       "noise_proxy",
				Name:     "BestProxy",
				Tier:     TierCommunity,
				Homepage: "https://bestproxy.com/?ref=x",
			},
		},
		[]RelayEntry{
			{
				ID:                 "packy_b",
				Name:               "PackyAPI",
				Tier:               TierCommunity,
				Homepage:           "https://www.packyapi.com/register?aff=bar",
				Protocols:          []appcfg.Protocol{appcfg.ProtocolOpenAIResponses},
				Endpoints:          map[appcfg.Protocol]string{appcfg.ProtocolOpenAIResponses: "https://www.packyapi.com/v1"},
				EndpointCandidates: []string{"https://cf.api.fan"},
				Sources:            []string{"CLIProxyAPI"},
			},
		},
	)
	if len(merged) != 1 {
		t.Fatalf("expected 1 merged entry after dedupe and noise filter, got %d: %+v", len(merged), merged)
	}
	got := merged[0]
	if got.Homepage != "https://www.packyapi.ai" {
		t.Fatalf("expected sanitized homepage, got %q", got.Homepage)
	}
	if got.CrossSourceCount != 2 {
		t.Fatalf("expected CrossSourceCount=2, got %d", got.CrossSourceCount)
	}
	if !got.SupportsProtocol(appcfg.ProtocolAnthropicMessages) || !got.SupportsProtocol(appcfg.ProtocolOpenAIResponses) {
		t.Fatalf("expected merged protocols, got %+v", got.Protocols)
	}
}

func TestOnlineSyncManifestZstdETagAndSHA256(t *testing.T) {
	bundle := DirectoryBundle{
		SchemaVersion: SchemaVersion,
		Version:       "2026.12.04.99",
		Providers: []RelayEntry{
			{
				ID:        "community_fast",
				Name:      "CommunityFast",
				Tier:      TierCommunity,
				Homepage:  "https://communityfast.example",
				Protocols: []appcfg.Protocol{appcfg.ProtocolOpenAIResponses},
				Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIResponses: "https://api.communityfast.example/v1"},
				Sources:   []string{"awesome-ai-api"},
			},
		},
	}
	jsonBytes, _ := json.Marshal(bundle)
	var zbuf bytes.Buffer
	zw, _ := zstd.NewWriter(&zbuf)
	_, _ = zw.Write(jsonBytes)
	_ = zw.Close()
	zBytes := zbuf.Bytes()
	sum := sha256.Sum256(zBytes)
	wantSHA := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			if r.Header.Get("If-None-Match") == `"v99"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v99"`)
			_ = json.NewEncoder(w).Encode(DirectoryManifest{
				SchemaVersion: SchemaVersion,
				Version:       "2026.12.04.99",
				BundleURL:     srv.URL + "/bundle.json.zst",
				SHA256:        wantSHA,
				EntryCount:    1,
			})
		case "/bundle.json.zst":
			_, _ = w.Write(zBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir())
	updated, ver, err := mgr.CheckAndFetchOnlineWithClient(context.Background(), srv.URL+"/manifest.json", srv.Client())
	if err != nil || !updated || ver != "2026.12.04.99" {
		t.Fatalf("first sync failed: updated=%v ver=%q err=%v", updated, ver, err)
	}
	if _, ok := mgr.FindByID("community_fast"); !ok {
		t.Fatalf("expected community_fast after online sync")
	}

	// 二次请求命中 ETag 304
	updated2, ver2, err2 := mgr.CheckAndFetchOnlineWithClient(context.Background(), srv.URL+"/manifest.json", srv.Client())
	if err2 != nil || updated2 || ver2 != "2026.12.04.99" {
		t.Fatalf("expected 304 no-op on second sync, got updated=%v ver=%q err=%v", updated2, ver2, err2)
	}
}

func TestParseDeepLinkAgentDeckAndCCSwitch(t *testing.T) {
	cfgJSON := `{"env":{"ANTHROPIC_MODEL":"claude-sonnet-4-5","ANTHROPIC_DEFAULT_HAIKU_MODEL":"claude-haiku-4-5"}}`
	usageScript := `({ request: { url: "https://nexusacc.itssx.com/api/relay/key-query?key={{apiKey}}", method: "GET" } })`
	ccURI := "ccswitch://v1/import?resource=provider&app=claude&name=Nexus_cc&homepage=https%3A%2F%2Fnexus.itssx.com&endpoint=https%3A%2F%2Fnexusacc.itssx.com%2Fapi%2Fcommon&apiKey=cr_test123&config=" +
		base64.StdEncoding.EncodeToString([]byte(cfgJSON)) +
		"&usageScript=" + base64.StdEncoding.EncodeToString([]byte(usageScript))

	p, err := ParseImportURI(ccURI)
	if err != nil {
		t.Fatalf("ParseImportURI(ccswitch) failed: %v", err)
	}
	if p.Scheme != "ccswitch" || p.App != "claude" || p.APIKey != "cr_test123" || p.Model != "claude-sonnet-4-5" || p.HaikuModel != "claude-haiku-4-5" {
		t.Fatalf("unexpected ccswitch parsed payload: %+v", p)
	}
	if !strings.Contains(p.UsageURL, "/api/relay/key-query") {
		t.Fatalf("expected UsageURL extracted from usageScript, got %q", p.UsageURL)
	}

	roundtrip := BuildAgentDeckImportURI(p)
	p2, err := ParseImportURI(roundtrip)
	if err != nil {
		t.Fatalf("ParseImportURI(agentdeck) failed: %v", err)
	}
	if p2.Scheme != "agentdeck" || p2.Endpoint != p.Endpoint || p2.APIKey != p.APIKey || p2.Model != p.Model {
		t.Fatalf("roundtrip mismatch: got %+v want %+v", p2, p)
	}
}

func TestRelayDirShortSHA256NoPanicAndStrictProtocolAndLocalDedupe(t *testing.T) {
	// 1. 异常短 sha256 不得触发切片越界 panic
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(DirectoryManifest{
				SchemaVersion: SchemaVersion,
				Version:       "bad-sha",
				BundleURL:     srv.URL + "/bundle.json",
				SHA256:        "a",
			})
		case "/bundle.json":
			_, _ = w.Write([]byte(`{"schema_version":1,"version":"bad-sha","providers":[{"id":"x","name":"X","tier":"community"}]}`))
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir())
	if _, _, err := mgr.CheckAndFetchOnlineWithClient(context.Background(), srv.URL+"/manifest.json", srv.Client()); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("expected clean SHA256 mismatch error without panic, got %v", err)
	}

	// 2. Chat-only 站点不得被误判为支持 OpenAI Responses
	chatOnly := RelayEntry{
		ID:        "chat_only",
		Name:      "ChatOnly",
		Protocols: []appcfg.Protocol{appcfg.ProtocolOpenAIChat},
		Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "https://chat-only.example/v1"},
	}
	if chatOnly.SupportsProtocol(appcfg.ProtocolOpenAIResponses) || chatOnly.EndpointForProtocol(appcfg.ProtocolOpenAIResponses) != "" {
		t.Fatalf("chat-only relay must not claim OpenAI Responses support")
	}

	// 3. 不同本地端口/IP 自建网关不得被合并成同一条
	mergedLocal := MergeAndDedupe([]RelayEntry{
		{ID: "local_a", Name: "NewAPI Local", Tier: TierCommunity, UserCustom: true, Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "http://127.0.0.1:3000/v1"}},
		{ID: "local_b", Name: "CLIProxy Local", Tier: TierCommunity, UserCustom: true, Endpoints: map[appcfg.Protocol]string{appcfg.ProtocolOpenAIChat: "http://127.0.0.1:8317/v1"}},
	})
	if len(mergedLocal) != 2 {
		t.Fatalf("distinct local ports must not collapse into 1 entry, got %d: %+v", len(mergedLocal), mergedLocal)
	}

	// 4. 在线层覆盖内置层更新迁移后的端点与默认模型
	mergedUpdate := MergeAndDedupe(
		[]RelayEntry{{
			ID:            "demo_relay",
			Name:          "DemoRelay",
			Tier:          TierRelayVerified,
			Homepage:      "https://demorelay.example",
			Endpoints:     map[appcfg.Protocol]string{appcfg.ProtocolAnthropicMessages: "https://old.demorelay.example"},
			DefaultModels: map[appcfg.Protocol]string{appcfg.ProtocolAnthropicMessages: "claude-old"},
		}},
		[]RelayEntry{{
			ID:            "demo_relay",
			Name:          "DemoRelay",
			Tier:          TierRelayVerified,
			Homepage:      "https://demorelay.example",
			Endpoints:     map[appcfg.Protocol]string{appcfg.ProtocolAnthropicMessages: "https://new.demorelay.example"},
			DefaultModels: map[appcfg.Protocol]string{appcfg.ProtocolAnthropicMessages: "claude-sonnet-4-5"},
		}},
	)
	if len(mergedUpdate) != 1 || mergedUpdate[0].Endpoints[appcfg.ProtocolAnthropicMessages] != "https://new.demorelay.example" || mergedUpdate[0].DefaultModels[appcfg.ProtocolAnthropicMessages] != "claude-sonnet-4-5" {
		t.Fatalf("online layer must be able to update builtin endpoint/model, got %+v", mergedUpdate)
	}

	// 5. YAML 反序列化保留全部 snake_case 字段
	var yEntry RelayEntry
	if err := yaml.Unmarshal([]byte("id: y1\nname: Y1\napi_key_url: https://y.example/key\nendpoint_candidates:\n  - https://l1.y.example\nis_template: true\n"), &yEntry); err != nil {
		t.Fatalf("yaml unmarshal failed: %v", err)
	}
	if yEntry.APIKeyURL != "https://y.example/key" || len(yEntry.EndpointCandidates) != 1 || !yEntry.IsTemplate {
		t.Fatalf("YAML snake_case fields dropped: %+v", yEntry)
	}
}
