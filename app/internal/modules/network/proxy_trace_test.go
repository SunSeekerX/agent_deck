package netcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProxyTraceRejectsGatewayFailure(t *testing.T) {
	for _, status := range []int{http.StatusProxyAuthRequired, http.StatusBadGateway, http.StatusGatewayTimeout} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
			defer proxy.Close()
			got := RunRouteTrace(context.Background(), RouteTraceOptions{
				Target: "http://target.invalid", Mode: ProxyCustom, CustomProxy: proxy.URL, MaxRounds: 1, HopTimeout: time.Second,
			}, nil, nil)
			last := got.Hops[len(got.Hops)-1]
			if got.Reached || got.Error == "" || last.Received != 0 || last.LossPct != 100 {
				t.Fatalf("HTTP %d counted as successful target: reached=%v error=%q hop=%+v", status, got.Reached, got.Error, last)
			}
		})
	}
}
