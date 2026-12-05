package appicon

import (
	"bytes"
	"image/png"
	"testing"
)

func TestRenderAppAndDevIcons(t *testing.T) {
	prodPNG := RenderAppIconPNG(64)
	devPNG := RenderDevAppIconPNG(64)
	if len(prodPNG) == 0 || len(devPNG) == 0 {
		t.Fatalf("expected non-empty rendered PNGs")
	}
	if bytes.Equal(prodPNG, devPNG) {
		t.Fatalf("dev badge icon must differ visually from production icon")
	}
	imgProd, err := png.Decode(bytes.NewReader(prodPNG))
	if err != nil {
		t.Fatalf("decode prod PNG: %v", err)
	}
	imgDev, err := png.Decode(bytes.NewReader(devPNG))
	if err != nil {
		t.Fatalf("decode dev PNG: %v", err)
	}
	if imgProd.Bounds().Dx() != 64 || imgDev.Bounds().Dy() != 64 {
		t.Fatalf("unexpected icon dimensions: prod=%v dev=%v", imgProd.Bounds(), imgDev.Bounds())
	}
}
