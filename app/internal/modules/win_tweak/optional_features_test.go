package wintweak

import "testing"

func TestOptionalFeatureInstallStateIsAuthoritative(t *testing.T) {
	for _, tc := range []struct {
		state              uint32
		enabled, wantError bool
	}{{1, true, false}, {2, false, false}, {3, false, false}, {4, false, true}, {0, false, true}} {
		got, err := optionalFeatureEnabled(map[string]uint32{"feature": tc.state}, "feature")
		if got != tc.enabled || (err != nil) != tc.wantError {
			t.Fatalf("state %d: enabled=%v err=%v", tc.state, got, err)
		}
	}
	if _, err := optionalFeatureEnabled(nil, "missing"); err == nil {
		t.Fatal("missing feature must not be guessed disabled")
	}
}
