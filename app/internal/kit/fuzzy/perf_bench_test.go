package fuzzy

import "testing"

var (
	benchFuzzyResSink  Result
	benchFuzzyBoolSink bool
)

func BenchmarkFuzzyMatchMiss(b *testing.B) {
	const query = "zqxj"
	candidates := []string{
		"app/internal/modules/gateway/server.go",
		"Split Terminal Pane Horizontally",
		"app/internal/core/storage/analytics.go",
		"Open Disk Lens Storage Treemap",
		"app/internal/drivers/terminal/emu/session.go",
		"Switch Active Model Provider",
		"app/internal/modules/sessions/body_sampling.go",
		"Inspect Local OAuth Accounts",
	}
	for _, c := range candidates {
		if _, ok := Match(query, c); ok {
			b.Fatalf("expected miss for %q against %q", query, c)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	var (
		res Result
		ok  bool
	)
	for i := 0; i < b.N; i++ {
		res, ok = Match(query, candidates[i&7])
	}
	benchFuzzyResSink = res
	benchFuzzyBoolSink = ok
}

func BenchmarkFuzzyMatchHit(b *testing.B) {
	const query = "gws"
	candidates := []string{
		"app/internal/modules/gateway/server.go",
		"Gateway WebSocket Stream",
		"app/internal/modules/gateway/store.go",
		"Configure Gateway Worker Settings",
		"app/internal/modules/gateway/security_guard.go",
		"Gateway Warmup Status",
		"app/internal/modules/gateway/shutdown.go",
		"Open Gateway Inspector",
	}
	for _, c := range candidates {
		if res, ok := Match(query, c); !ok || res.Score <= 0 {
			b.Fatalf("expected hit for %q against %q, got (%+v, %v)", query, c, res, ok)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	var (
		res Result
		ok  bool
	)
	for i := 0; i < b.N; i++ {
		res, ok = Match(query, candidates[i&7])
	}
	benchFuzzyResSink = res
	benchFuzzyBoolSink = ok
}
