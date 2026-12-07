package assets

import (
	"bytes"
	"image/png"
	"path"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestEmbeddedBrandAndRelayAssetsDecodeCleanly(t *testing.T) {
	brandEntries, err := BrandsFS.ReadDir("brands")
	if err != nil {
		t.Fatalf("read brands dir: %v", err)
	}
	if len(brandEntries) < 30 {
		t.Fatalf("expected >= 30 embedded brand icons, got %d", len(brandEntries))
	}
	for _, ent := range brandEntries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		raw, err := BrandsFS.ReadFile(path.Join("brands", name))
		if err != nil || len(raw) == 0 {
			t.Fatalf("read brand asset %s: %v", name, err)
		}
		ext := strings.ToLower(path.Ext(name))
		switch ext {
		case ".svg":
			if _, err := ui.ParseSVG(raw); err != nil {
				t.Fatalf("parse brand svg %s failed: %v", name, err)
			}
		case ".png":
			if _, err := ui.DecodeImage(raw); err != nil {
				t.Fatalf("decode brand png %s failed: %v", name, err)
			}
		}
	}

	relayEntries, err := RelaysFS.ReadDir("relays")
	if err != nil {
		t.Fatalf("read relays dir: %v", err)
	}
	if len(relayEntries) < 28 {
		t.Fatalf("expected >= 28 embedded relay icons, got %d", len(relayEntries))
	}
	for _, ent := range relayEntries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".png") {
			continue
		}
		raw, err := RelaysFS.ReadFile(path.Join("relays", name))
		if err != nil || len(raw) == 0 {
			t.Fatalf("read relay asset %s: %v", name, err)
		}
		if _, err := ui.DecodeImage(raw); err != nil {
			t.Fatalf("decode relay png %s failed: %v", name, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("decode relay png config %s failed: %v", name, err)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 128 || cfg.Height > 128 {
			t.Fatalf("relay png %s dimensions %dx%d exceed 128x128 limit", name, cfg.Width, cfg.Height)
		}
	}
}
