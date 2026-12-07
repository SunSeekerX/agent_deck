package ui

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

type terminalBGImageCache struct {
	mu      sync.Mutex
	path    string
	modTime time.Time
	size    int64
	loading bool
	failed  bool
	bitmap  *ui.Bitmap
}

func (m *Module) resolveTerminalBackgroundImage() *ui.Bitmap {
	if m.disableDesktop() {
		return nil
	}
	rawPath := strings.TrimSpace(m.cfg().Terminal.BackgroundImagePath)
	if rawPath == "" {
		m.bgImgCache.mu.Lock()
		m.bgImgCache.path = ""
		m.bgImgCache.bitmap = nil
		m.bgImgCache.failed = false
		m.bgImgCache.loading = false
		m.bgImgCache.mu.Unlock()
		return nil
	}

	m.bgImgCache.mu.Lock()
	if m.bgImgCache.path == rawPath {
		if m.bgImgCache.bitmap != nil || m.bgImgCache.loading || m.bgImgCache.failed {
			bmp := m.bgImgCache.bitmap
			m.bgImgCache.mu.Unlock()
			return bmp
		}
	}
	m.bgImgCache.path = rawPath
	m.bgImgCache.loading = true
	m.bgImgCache.failed = false
	m.bgImgCache.bitmap = nil
	m.bgImgCache.mu.Unlock()

	go func(p string) {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > 32<<20 {
			m.bgImgCache.mu.Lock()
			if m.bgImgCache.path == p {
				m.bgImgCache.loading = false
				m.bgImgCache.failed = true
			}
			m.bgImgCache.mu.Unlock()
			return
		}
		data, err := os.ReadFile(p)
		if err != nil {
			m.bgImgCache.mu.Lock()
			if m.bgImgCache.path == p {
				m.bgImgCache.loading = false
				m.bgImgCache.failed = true
			}
			m.bgImgCache.mu.Unlock()
			return
		}
		bmp, err := ui.DecodeBitmap(data)
		m.updateUI(func() {
			m.bgImgCache.mu.Lock()
			defer m.bgImgCache.mu.Unlock()
			if m.bgImgCache.path != p {
				return
			}
			m.bgImgCache.loading = false
			if err != nil || bmp == nil {
				m.bgImgCache.failed = true
				m.bgImgCache.bitmap = nil
				return
			}
			m.bgImgCache.modTime = info.ModTime()
			m.bgImgCache.size = info.Size()
			m.bgImgCache.bitmap = bmp
			m.bgImgCache.failed = false
			m.bumpAppearanceAndViews()
		})
	}(rawPath)

	return nil
}

func (m *Module) invalidateTerminalBackgroundImage() {
	m.bgImgCache.mu.Lock()
	m.bgImgCache.path = ""
	m.bgImgCache.bitmap = nil
	m.bgImgCache.failed = false
	m.bgImgCache.loading = false
	m.bgImgCache.mu.Unlock()
}

func (m *Module) shouldUseTransparentTerminal() bool {
	cfg := m.cfg().Terminal
	if strings.TrimSpace(cfg.BackgroundImagePath) != "" {
		return true
	}
	return cfg.EffectiveBackgroundOpacity() < 100
}

func resolveBackgroundImageFit(stretch string) ui.Fit {
	switch strings.ToLower(strings.TrimSpace(stretch)) {
	case "contain":
		return ui.Contain
	case "fill":
		return ui.FillBox
	default:
		return ui.Cover
	}
}
