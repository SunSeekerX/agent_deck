package netcheck

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/drivers/sysnet"
)

type serviceAuditTransport func(*http.Request) (*http.Response, error)

func (f serviceAuditTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestServiceAuditDoesNotBorrowAnotherOrigin(t *testing.T) {
	var otherOriginCalls atomic.Int32
	client := &http.Client{Transport: serviceAuditTransport(func(req *http.Request) (*http.Response, error) {
		body := "OK"
		if req.URL.Host == "chatgpt.com" || req.URL.Host == "claude.ai" {
			otherOriginCalls.Add(1)
			body = "loc=CN\n"
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})}
	specs := defaultAIServiceSpecs()
	// 即便调用方误配跨域 trace，也不能拿它判断 API 的出口。
	specs[0].TraceURL = "https://chatgpt.com/cdn-cgi/trace"
	specs[1].TraceURL = "https://claude.ai/cdn-cgi/trace"
	rep := RunExitAudit(context.Background(), ExitAuditOptions{
		Mode: ProxyDirect, Timeout: time.Second, Client: client, DirectClient: client,
		AIServiceSpecs: specs,
		DNSCompareFunc: func(context.Context, string) []sysnet.DNSCompareResult { return nil },
		IPv6ProbeFunc:  func(context.Context) (bool, string) { return false, "" },
		AdaptersFunc:   func() ([]sysnet.LocalAdapterInfo, error) { return nil, nil },
	}, nil)
	if otherOriginCalls.Load() != 0 {
		t.Fatal("queried unrelated web origin")
	}
	for _, svc := range rep.AIServices {
		if svc.Status != "reachable" || svc.RegionCode != "" || svc.RegionStatus != "unverified" {
			t.Fatalf("borrowed another origin: %+v", svc)
		}
	}
}

func TestServiceRegionRequiresExplicitDenial(t *testing.T) {
	for _, tc := range []struct {
		code                     int
		body, connection, region string
	}{
		{401, `{"error":{"type":"authentication_error"}}`, "reachable", "unverified"},
		{404, "Not Found", "reachable", "unverified"},
		{200, "Countries and territories", "reachable", "unverified"},
		{403, "Access denied", "blocked", "unverified"},
		{403, `{"error":{"code":"unsupported_country_region_territory"}}`, "blocked", "blocked"},
		{400, "User location is not supported", "blocked", "blocked"},
		{429, "Too many requests", "rate_limited", "unverified"},
		{502, "Gateway error", "unreachable", "unverified"},
	} {
		if got := ClassifyAIServiceHTTPStatus(tc.code); got != tc.connection {
			t.Errorf("HTTP %d: %s", tc.code, got)
		}
		if got := classifyAIServiceRegion(tc.code, tc.body); got != tc.region {
			t.Errorf("region (%d %s): %s", tc.code, tc.body, got)
		}
	}
}

func TestServiceTraceRequiresSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		probe, trace string
		allowed      bool
	}{
		{"https://api.example.com/v1", "https://api.example.com:443/cdn-cgi/trace", true},
		{"https://api.example.com", "https://example.com/cdn-cgi/trace", false},
		{"https://api.example.com", "http://api.example.com/cdn-cgi/trace", false},
		{"https://api.example.com", "https://api.example.com:8443/cdn-cgi/trace", false},
		{"https://api.example.com", "", false},
	} {
		if got := sameProbeOrigin(tc.probe, tc.trace); got != tc.allowed {
			t.Errorf("origin comparison (%q,%q) = %v", tc.probe, tc.trace, got)
		}
	}
}
