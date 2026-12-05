package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/modules/quickstart/relay_dir"
)

func TestExtractCandidatesSanitizesAffAndFiltersNonLLM(t *testing.T) {
	md := `
## Sponsors & APIs
- [PackyCode](https://api.packyapi.com/v1?aff=9999&utm_source=readme)
- [NewCleanRelay](https://relay.demo.example.org/v1?ref=abc&invitecode=xyz)
- [PlainDocs](https://docs.example.org/guide)
- [PlainHomepage](https://example-blog.org/)
- [BadProxy](https://www.iproyal.com/?r=123)
- [AdsPower](https://www.adspower.com/?ref=888)
- [Logo](https://cdn.example.org/logo.png)
`
	got := extractCandidatesFromMarkdown(md, "cc-switch")
	if len(got) != 2 {
		t.Fatalf("应过滤普通文档页/住宅代理/指纹浏览器/图片并仅保留 2 条显式 API 候选，实际 %d: %+v", len(got), got)
	}
	for _, e := range got {
		if strings.Contains(e.Homepage, "aff=") || strings.Contains(e.Homepage, "ref=") || strings.Contains(e.Homepage, "invitecode=") {
			t.Fatalf("提取结果不得残留返佣参数: %s", e.Homepage)
		}
	}
}

func TestBuildAndEmitArtifactsRoundTripWithRelaydirManager(t *testing.T) {
	ossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readme":
			_, _ = w.Write([]byte(`
| Provider | Link |
| --- | --- |
| PackyMirror | [Packy](https://packyapi.ai/?aff=777) |
| CommunityOne | [CommunityOne](https://community-relay.example.net/?ref=abc) |
`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ossSrv.Close()

	extraPath := filepath.Join(t.TempDir(), "community.yaml")
	if err := os.WriteFile(extraPath, []byte(`
providers:
  - id: custom_yaml_relay
    name: Custom YAML Relay
    tier: community
    homepage: https://yaml-relay.example.com/?aff=555
    api_key_url: https://yaml-relay.example.com/keys
    endpoint_candidates:
      - https://line1.yaml-relay.example.com/v1
    is_template: false
    endpoints:
      anthropic_messages: https://yaml-relay.example.com
    protocols: [anthropic_messages]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	bundle, err := buildDirectoryBundle(context.Background(), buildOptions{
		Version:    "2026.12.04-test",
		ExtraFiles: []string{extraPath},
		FetchOSS:   true,
		ProbeLive:  false,
		OSSSources: []ossSourceSpec{{ID: "test-oss", RawURL: ossSrv.URL + "/readme"}},
		HTTPClient: ossSrv.Client(),
	})
	if err != nil {
		t.Fatalf("buildDirectoryBundle 失败: %v", err)
	}

	packyCount := 0
	foundYAML := false
	for _, e := range bundle.Providers {
		if relaydir.CanonicalBrandKey(e) == "packycode" {
			packyCount++
		}
		if e.ID == "custom_yaml_relay" {
			foundYAML = true
			if strings.Contains(e.Homepage, "aff=") {
				t.Fatalf("YAML 候选的 aff 参数未被剥离: %s", e.Homepage)
			}
			if e.APIKeyURL != "https://yaml-relay.example.com/keys" || len(e.EndpointCandidates) != 1 {
				t.Fatalf("YAML snake_case 字段导入丢失: %+v", e)
			}
		}
	}
	if packyCount != 1 {
		t.Fatalf("PackyCode 多域名应合并为 1 条，实际 %d", packyCount)
	}
	if !foundYAML {
		t.Fatalf("未合入额外 YAML 候选条目")
	}

	outDir := t.TempDir()
	manifest, err := emitBundleArtifacts(outDir, "", bundle)
	if err != nil {
		t.Fatalf("emitBundleArtifacts 失败: %v", err)
	}
	if manifest.EntryCount != len(bundle.Providers) || manifest.SHA256 == "" || manifest.BundleURL == "" {
		t.Fatalf("manifest 校验字段不完整: %+v", manifest)
	}

	// 端到端验证：使用生成的产物直接对接 relaydir.Manager.CheckAndFetchOnline
	distSrv := httptest.NewServer(http.FileServer(http.Dir(outDir)))
	defer distSrv.Close()

	mgr := relaydir.NewManager(filepath.Join(t.TempDir(), "mgr"))
	updated, ver, err := mgr.CheckAndFetchOnline(context.Background(), distSrv.URL+"/manifest.json")
	if err != nil || !updated || ver != "2026.12.04-test" {
		t.Fatalf("relaydir.Manager 消费 relay_sync 产物失败: updated=%v ver=%q err=%v", updated, ver, err)
	}
}
