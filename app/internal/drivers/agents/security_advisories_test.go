package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestEvaluateSecurityAdvisoryBuiltinFloors(t *testing.T) {
	m1 := EvaluateSecurityAdvisory("gemini", "0.35.0", nil)
	if !m1.Matched || m1.MinSafeVersion != "0.39.1" || len(m1.CVEs) == 0 || m1.CVEs[0] != "CVE-2026-12537" {
		t.Fatalf("expected gemini 0.35.0 matched CVE-2026-12537, got %+v", m1)
	}
	if m2 := EvaluateSecurityAdvisory("gemini", "0.39.1", nil); m2.Matched {
		t.Fatalf("expected gemini 0.39.1 safe, got %+v", m2)
	}

	m3 := EvaluateSecurityAdvisory("claude", "2.1.100", nil)
	if !m3.Matched || m3.MinSafeVersion != "2.1.163" || m3.Severity != "medium" || len(m3.CVEs) != 1 || m3.CVEs[0] != "CVE-2026-54316" {
		t.Fatalf("expected claude 2.1.100 matched ONLY CVE-2026-54316 (medium), got %+v", m3)
	}
	if m4 := EvaluateSecurityAdvisory("claude", "2.1.163", nil); m4.Matched {
		t.Fatalf("expected claude 2.1.163 safe, got %+v", m4)
	}

	// Claude 1.0.50 is affected by all three CVEs (highest severity = high from CVE-2025-59536).
	mClaudeOld := EvaluateSecurityAdvisory("claude", "1.0.50", nil)
	if !mClaudeOld.Matched || mClaudeOld.Severity != "high" || len(mClaudeOld.CVEs) != 3 || mClaudeOld.MinSafeVersion != "2.1.163" {
		t.Fatalf("expected claude 1.0.50 matched all 3 CVEs (high), got %+v", mClaudeOld)
	}
	// Claude 0.2.0 is below CVE-2026-54316's lower bound (>= 0.2.54) so only 2 CVEs apply.
	mClaudeAncient := EvaluateSecurityAdvisory("claude", "0.2.0", nil)
	if !mClaudeAncient.Matched || len(mClaudeAncient.CVEs) != 2 || mClaudeAncient.Severity != "high" {
		t.Fatalf("expected claude 0.2.0 matched only 2 CVEs, got %+v", mClaudeAncient)
	}

	// Cursor CVE-2025-54136 is fixed in 1.3.0.
	mCursorOld := EvaluateSecurityAdvisory("cursor", "1.2.4", nil)
	if !mCursorOld.Matched || mCursorOld.MinSafeVersion != "1.3.0" || mCursorOld.Severity != "high" {
		t.Fatalf("expected cursor 1.2.4 matched CVE-2025-54136 (< 1.3.0), got %+v", mCursorOld)
	}
	if mCursorFixed := EvaluateSecurityAdvisory("cursor", "1.3.0", nil); mCursorFixed.Matched {
		t.Fatalf("expected cursor 1.3.0 safe (official fix), got %+v", mCursorFixed)
	}
}

func TestLoadEffectiveSecurityAdvisoriesRemoteFeedAndETag(t *testing.T) {
	remoteAdv := []SecurityAdvisory{
		{
			AgentID:        "codex",
			MinSafeVersion: "0.200.0",
			CVEs:           []string{"CVE-2026-99999"},
			Severity:       "critical",
			Summary:        "Remote feed test advisory",
		},
	}
	arrBytes, _ := json.Marshal(remoteAdv)
	sum := sha256.Sum256(arrBytes)
	validSHA := hex.EncodeToString(sum[:])

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("If-None-Match") == `"v1-etag"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1-etag"`)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(advisoryFeedPayload{
			Version:    1,
			SHA256:     validSHA,
			Advisories: remoteAdv,
		})
	}))
	defer srv.Close()

	// Reset in-memory advisory cache for test determinism.
	advisoryMemMu.Lock()
	advisoryMemURL = ""
	advisoryMemItems = nil
	advisoryMemMu.Unlock()

	cachePath := filepath.Join(t.TempDir(), "sec_adv_cache.json")
	merged := LoadEffectiveSecurityAdvisories(context.Background(), srv.URL, cachePath, srv.Client())
	match := EvaluateSecurityAdvisory("codex", "0.150.0", merged)
	if !match.Matched || match.MinSafeVersion != "0.200.0" {
		t.Fatalf("expected remote advisory merged for codex, got %+v", match)
	}
	// Builtin gemini floor must still remain active alongside remote entries.
	if !EvaluateSecurityAdvisory("gemini", "0.38.0", merged).Matched {
		t.Fatal("expected builtin gemini CVE floor preserved when merging remote feed")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", calls.Load())
	}
}
