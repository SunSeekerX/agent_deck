package winicon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSplitAndNonExistentIcon(t *testing.T) {
	if _, err := ExtractIconPNG(""); err == nil {
		t.Fatalf("expected error on empty icon path")
	}
	if _, err := ExtractIconPNG(filepath.Join(t.TempDir(), "missing.png")); err == nil {
		t.Fatalf("expected error on missing icon file")
	}
	cache := NewIconPNGCache(4)
	if cache == nil {
		t.Fatalf("expected non-nil cache")
	}
	if _, ok := cache.GetOrSchedule("", nil); ok {
		t.Fatalf("empty key should miss")
	}
}

func TestExtractDirectPNGHeaderValidation(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(bad, []byte("not-a-png"), 0o644); err != nil {
		t.Fatalf("write bad png: %v", err)
	}
	if _, err := ExtractIconPNG(bad); err == nil {
		t.Fatalf("expected error for invalid png header")
	}
}
