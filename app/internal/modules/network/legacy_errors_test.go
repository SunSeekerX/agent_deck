package netcheck

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/kit/i18n"
)

func TestLegacyProxySnapshotsRelocalizeAllLanguages(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)

	for _, source := range i18n.SupportedLocales {
		t.Run(source.Tag, func(t *testing.T) {
			i18n.SetActive(source.Tag)
			report := RunCheck(context.Background(), []ProbeTarget{{ID: "offline", URL: "http://127.0.0.1/"}}, Options{
				Mode: ProxyCustom, CustomProxy: "", IncludeExitIP: false,
			}, nil)
			_, initErr := BuildHTTPClientWithBypass("ftp://127.0.0.1:8080", "", "", time.Second)
			if initErr == nil || len(report.Results) != 1 {
				t.Fatal("expected offline proxy configuration and initialization errors")
			}
			cases := []struct {
				code, kind, detail, detailKey, wantCode string
				args                                    i18n.Args
			}{
				{"config", i18n.T("t_net_err_proxy_config"), report.Results[0].ErrorDetail, "t_err_net_invalid_custom_proxy", "proxy_config", nil},
				{"proxy_config", i18n.T("t_network_err_proxy_config"), report.Results[0].ErrorDetail, "t_err_net_invalid_custom_proxy", "proxy_config", nil},
				{"proxy_init", i18n.T("t_network_err_proxy_init"), i18n.FormatError(initErr), "t_err_net_unsupported_proxy_scheme", "proxy_init", i18n.Args{"scheme": "ftp"}},
				{"proxy", i18n.T("t_net_err_proxy_init"), i18n.FormatError(initErr), "t_err_net_unsupported_proxy_scheme", "proxy_init", i18n.Args{"scheme": "ftp"}},
				{"", i18n.T("t_network_err_proxy_init"), i18n.FormatError(initErr), "t_err_net_unsupported_proxy_scheme", "proxy_init", i18n.Args{"scheme": "ftp"}},
			}
			for _, tc := range cases {
				old := ProbeResult{Status: StatusFail, ErrorCode: tc.code, ErrorKind: tc.kind, ErrorDetail: tc.detail}
				raw, err := json.Marshal(old)
				if err != nil {
					t.Fatal(err)
				}
				var restored ProbeResult
				if err := json.Unmarshal(raw, &restored); err != nil {
					t.Fatal(err)
				}
				clean := SanitizeProbeResult(restored)
				if clean.ErrorCode != tc.wantCode || clean.ErrorDetailKey != tc.detailKey {
					t.Fatalf("old code %q did not recover structured error: %+v", tc.code, clean)
				}
				// 校验升级后的元数据再次落盘、读回仍可任意切换语言。
				raw, err = json.Marshal(clean)
				if err != nil {
					t.Fatal(err)
				}
				var reloaded ProbeResult
				if err := json.Unmarshal(raw, &reloaded); err != nil {
					t.Fatal(err)
				}
				for _, target := range i18n.SupportedLocales {
					i18n.SetActive(target.Tag)
					wantDetail := i18n.Tf(tc.detailKey, tc.args)
					wantKind := i18n.T("t_net_err_" + tc.wantCode)
					for _, row := range []ProbeResult{restored, reloaded} {
						if got := LocalizedResultErrorDetail(row); got != wantDetail {
							t.Fatalf("%s -> %s code=%q detail=%q, want %q", source.Tag, target.Tag, tc.code, got, wantDetail)
						}
						if got := LocalizedResultStatus(row); got != wantKind {
							t.Fatalf("%s -> %s code=%q status=%q, want %q", source.Tag, target.Tag, tc.code, got, wantKind)
						}
					}
				}
				if restored.ErrorDetailKey != "" {
					t.Fatal("display must not mutate the original snapshot")
				}
			}
		})
	}
}

func TestLegacyProxyErrorsPreserveUnknownRequestErrors(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("en")
	detail := `parse "http://proxy.example/%xx": invalid URL escape "%xx"`
	r := ProbeResult{Status: StatusFail, ErrorCode: "config", ErrorKind: "Invalid Request", ErrorDetail: detail}
	if got := LocalizedResultErrorDetail(r); got != detail {
		t.Fatalf("request error must retain the original cause: %q", got)
	}
	if got := LocalizedResultStatus(r); got != i18n.T("t_net_err_invalid_request") {
		t.Fatalf("the word proxy in a target URL must not classify a request as a proxy failure: %q", got)
	}
	unknown := ProbeResult{Status: StatusFail, ErrorCode: "proxy_init", ErrorDetail: "custom proxy plugin unavailable"}
	if got := LocalizedResultErrorDetail(unknown); got != unknown.ErrorDetail {
		t.Fatalf("unrecognized error must be preserved: %q", got)
	}
	for _, loc := range i18n.SupportedLocales {
		r.ErrorKind = i18n.BundleFor(loc.Tag).T("t_network_err_proxy_config")
		r.ErrorDetail = ""
		if got := LocalizedResultErrorDetail(r); got != i18n.T("t_err_net_invalid_custom_proxy") {
			t.Fatalf("legacy %s category without detail was not localized: %q", loc.Tag, got)
		}
	}
}

func TestLegacyProxyErrorRecoveryPreservesCauseAndRedacts(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	const rawProxy = "http://audit:legacy_secret@127.0.0.1:7890"
	const safeProxy = "http://127.0.0.1:7890"
	for _, loc := range i18n.SupportedLocales {
		i18n.SetActive(loc.Tag)
		rows := []ProbeResult{
			{Status: StatusFail, ErrorCode: "proxy_init", ErrorDetail: i18n.Tf("t_err_net_proxy_parse_failed", i18n.Args{"proxy": rawProxy})},
			{Status: StatusFail, ErrorCode: "proxy_init", ErrorDetail: i18n.NewError("t_err_net_socks5_init_failed", "", nil, errors.New("dial via "+rawProxy+": refused")).Error()},
		}
		i18n.SetActive("en")
		wants := []string{
			i18n.Tf("t_err_net_proxy_parse_failed", i18n.Args{"proxy": safeProxy}),
			i18n.T("t_err_net_socks5_init_failed") + ": dial via " + safeProxy + ": refused",
		}
		for idx, row := range rows {
			clean := SanitizeProbeResult(row)
			if got := LocalizedResultErrorDetail(clean); got != wants[idx] {
				t.Fatalf("%s case %d detail=%q, want %q", loc.Tag, idx, got, wants[idx])
			}
			raw, err := json.Marshal(clean)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "legacy_secret") || strings.Contains(string(raw), "audit:") {
				t.Fatalf("%s case %d retained credentials", loc.Tag, idx)
			}
		}
	}
}
