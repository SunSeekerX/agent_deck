package appcfg

import (
	"path/filepath"
	"slices"
	"testing"
)

type testSectionNested struct {
	Host string `json:"host"`
	TLS  bool   `json:"tls"`
}

type testModuleSection struct {
	Enabled  bool              `json:"enabled"`
	Port     int               `json:"port"`
	Ratio    float64           `json:"ratio"`
	Tags     []string          `json:"tags,omitempty"`
	Optional *string           `json:"optional"`
	Nested   testSectionNested `json:"nested"`
}

func TestSectionRegistryDecodeEncodeAndTOMLRoundTrip(t *testing.T) {
	const secName = "test_sections_roundtrip"
	RegisterSection(secName, func() any {
		return testModuleSection{
			Enabled: true,
			Port:    19001,
			Ratio:   0.5,
			Tags:    []string{"default"},
			Nested:  testSectionNested{Host: "127.0.0.1", TLS: false},
		}
	})
	t.Cleanup(func() {
		sectionMu.Lock()
		delete(sectionRegistry, secName)
		sectionMu.Unlock()
	})

	if !slices.Contains(RegisteredSections(), secName) {
		t.Fatalf("expected %q in RegisteredSections()", secName)
	}

	// Missing section returns factory defaults.
	cfg := DefaultConfig()
	defVal, err := DecodeSection[testModuleSection](&cfg, secName)
	if err != nil {
		t.Fatalf("DecodeSection default failed: %v", err)
	}
	if !defVal.Enabled || defVal.Port != 19001 || defVal.Nested.Host != "127.0.0.1" {
		t.Fatalf("unexpected default section: %+v", defVal)
	}

	// Partial map overlays onto factory defaults.
	cfg.Modules = map[string]map[string]any{
		secName: {
			"port": int64(19999),
		},
	}
	partial, err := DecodeSection[testModuleSection](&cfg, secName)
	if err != nil {
		t.Fatalf("DecodeSection partial failed: %v", err)
	}
	if !partial.Enabled || partial.Port != 19999 || partial.Nested.Host != "127.0.0.1" {
		t.Fatalf("unexpected partial overlay: %+v", partial)
	}

	// EncodeSection (with nil pointer omitted) + SaveAtomic + Load round-trip.
	updated := testModuleSection{
		Enabled: true,
		Port:    20480,
		Ratio:   0.85,
		Tags:    []string{"alpha", "beta"},
		Nested:  testSectionNested{Host: "localhost", TLS: true},
	}
	if err := EncodeSection(&cfg, secName, updated); err != nil {
		t.Fatalf("EncodeSection failed: %v", err)
	}

	// Clone must isolate nested module maps.
	cloned := cfg.Clone()
	cloned.Modules[secName]["port"] = int64(1)
	if cfg.Modules[secName]["port"] != int64(20480) {
		t.Fatalf("Clone did not isolate Modules map: got %v", cfg.Modules[secName]["port"])
	}

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := SaveAtomic(cfgPath, cfg); err != nil {
		t.Fatalf("SaveAtomic with Modules failed: %v", err)
	}
	loadedRes, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after SaveAtomic failed: %v", err)
	}
	roundTrip, err := DecodeSection[testModuleSection](&loadedRes.Config, secName)
	if err != nil {
		t.Fatalf("DecodeSection after Load failed: %v", err)
	}
	if roundTrip.Port != 20480 || roundTrip.Ratio != 0.85 || len(roundTrip.Tags) != 2 || !roundTrip.Nested.TLS || roundTrip.Nested.Host != "localhost" {
		t.Fatalf("TOML round-trip mismatch: %+v", roundTrip)
	}
}
