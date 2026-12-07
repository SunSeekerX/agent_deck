package uikit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"agent_deck/assets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	relayEmbeddedAllOnce sync.Once
	relayEmbeddedMu      sync.RWMutex
	relayEmbeddedIcons   = map[string]ui.ImageSource{}

	pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

	relayRuntimeMu      sync.RWMutex
	relayRuntimeIcons   = map[string]ui.ImageSource{}
	relayRuntimePending = map[string]bool{}
	relayRuntimeFailed  = map[string]time.Time{}
	relayFetchSem       = make(chan struct{}, 4)
)

// RelayBrandAliasMap 将官方直连站点直接复用内置高精度官方品牌 SVG，避免重复打包位图
var RelayBrandAliasMap = map[string]string{
	"anthropic_official":     "claude",
	"openai_official":        "codex",
	"google_gemini_official": "gemini",
	"deepseek_official":      "dsh",
	"kimi_coding":            "kimi",
}

// RelayIconSpec 描述中转站或上游站点的模块无关图标解析信息
type RelayIconSpec struct {
	ID        string
	Name      string
	Homepage  string
	APIKeyURL string
	Endpoints []string
}

// EnsureRelayEmbeddedIconsLoaded 预热加载全部随包嵌入的中转站 64x64 PNG 图标（常规渲染走按 ID 惰性解码缓存）
func EnsureRelayEmbeddedIconsLoaded() {
	relayEmbeddedAllOnce.Do(func() {
		entries, err := assets.RelaysFS.ReadDir("relays")
		if err != nil {
			return
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			name := ent.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".png") {
				continue
			}
			id := strings.TrimSuffix(strings.ToLower(name), ".png")
			_, _ = LookupRelayEmbeddedIcon(id)
		}
	})
}

// RelayEmbeddedIcons 返回全部已加载嵌入中转图标的只读浅拷贝映射
func RelayEmbeddedIcons() map[string]ui.ImageSource {
	EnsureRelayEmbeddedIconsLoaded()
	relayEmbeddedMu.RLock()
	defer relayEmbeddedMu.RUnlock()
	out := make(map[string]ui.ImageSource, len(relayEmbeddedIcons))
	for k, v := range relayEmbeddedIcons {
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// LookupRelayEmbeddedIcon 按内置中转 ID 惰性解码并缓存随包嵌入的 PNG 图标
func LookupRelayEmbeddedIcon(id string) (ui.ImageSource, bool) {
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "" || strings.ContainsAny(key, `/\`) || strings.Contains(key, "..") {
		return nil, false
	}

	relayEmbeddedMu.RLock()
	img, ok := relayEmbeddedIcons[key]
	relayEmbeddedMu.RUnlock()
	if ok {
		return img, img != nil
	}

	raw, err := assets.RelaysFS.ReadFile("relays/" + key + ".png")
	var decoded ui.ImageSource
	if err == nil && len(raw) > 0 {
		if d, derr := ui.DecodeImage(raw); derr == nil {
			decoded = d
		}
	}

	relayEmbeddedMu.Lock()
	if existing, exists := relayEmbeddedIcons[key]; exists {
		relayEmbeddedMu.Unlock()
		return existing, existing != nil
	}
	relayEmbeddedIcons[key] = decoded
	relayEmbeddedMu.Unlock()
	return decoded, decoded != nil
}

// RenderRelayIcon 为中转站目录卡片渲染高清站点图标：
// 1) 官方品牌站点复用矢量 Brand SVG；2) 内置精选站点直出随包嵌入的 64x64 PNG；
// 3) 在线同步/用户自增站点通过 lookupFavicon 异步拉取缓存；4) 离线/兜底显示克制彩色双字母徽标。
func RenderRelayIcon(p Palette, spec RelayIconSpec, boxSize float32, lookupFavicon func(host string) (ui.ImageSource, bool)) {
	id := strings.ToLower(strings.TrimSpace(spec.ID))
	radius := max(float32(6), boxSize*0.26)

	if id == "custom_relay" {
		ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(p.AccentSoft), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(IconGlobe).Style(s.Width(boxSize*0.56), s.Height(boxSize*0.56), s.TextColor(p.Accent))
		})
		return
	}

	if brandID, ok := RelayBrandAliasMap[id]; ok {
		RenderAgentIcon(p, brandID, boxSize)
		return
	}

	if img, ok := LookupRelayEmbeddedIcon(id); ok {
		RenderRelayBitmapTile(p, img, boxSize, radius)
		return
	}

	host := ExtractRelayIconHost(spec)
	if host != "" && lookupFavicon != nil {
		if img, ok := lookupFavicon(host); ok {
			RenderRelayBitmapTile(p, img, boxSize, radius)
			return
		}
	}

	bg, fg := RelayMonogramColors(p, id+spec.Name)
	mono := RelayMonogramText(spec.Name, id)
	fontSz := max(float32(9.5), boxSize*0.38)
	ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(mono).Style(s.FontSize(fontSz), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.SingleLine(true))
	})
}

// RenderRelayBitmapTile 渲染带统一边框与内边距的站点位图图标底座
func RenderRelayBitmapTile(p Palette, img ui.ImageSource, boxSize, radius float32) {
	tileBg := s.Hex("#FFFFFF")
	tileBorder := p.Border.Alpha(0.75)
	if p.Dark {
		tileBg = s.Hex("#1E2636")
		tileBorder = s.RGBA(255, 255, 255, 0.14)
	}
	inner := boxSize * 0.80
	ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(tileBg), s.BorderWidth(1), s.BorderColor(tileBorder), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		Image(img).Style(s.Width(inner), s.Height(inner))
	})
}

// ExtractRelayIconHost 从主页、密钥页与端点列表中提取首个可用于抓取图标的非回环主机名
func ExtractRelayIconHost(spec RelayIconSpec) string {
	candidates := make([]string, 0, 2+len(spec.Endpoints))
	candidates = append(candidates, spec.Homepage, spec.APIKeyURL)
	candidates = append(candidates, spec.Endpoints...)
	for _, raw := range candidates {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		h := strings.ToLower(strings.TrimSpace(u.Hostname()))
		if h != "" && h != "localhost" && h != "127.0.0.1" {
			return h
		}
	}
	return ""
}

// SiteFaviconRequest 描述一次站点 Favicon 抓取请求及第三方兜底策略
type SiteFaviconRequest struct {
	Origin          string
	AllowThirdParty bool
}

// CacheKey 返回请求的唯一缓存键
func (r SiteFaviconRequest) CacheKey() string {
	return fmt.Sprintf("%s|third_party=%t", r.Origin, r.AllowThirdParty)
}

// FaviconOrigin 归一化 http/https URL 为小写 scheme://host 源站前缀
func FaviconOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return (&url.URL{Scheme: strings.ToLower(u.Scheme), Host: strings.ToLower(u.Host)}).String()
}

// FaviconRetryAllowed 判断上次抓取失败后是否已过负缓存冷却期（1 分钟）
func FaviconRetryAllowed(failedAt, now time.Time) bool {
	return failedAt.IsZero() || now.Sub(failedAt) >= time.Minute
}

// SiteFaviconLookupOptions 控制站点图标的内存/磁盘缓存与异步抓取行为
type SiteFaviconLookupOptions struct {
	Disabled      bool
	DataDir       string
	ProxyCacheKey string
	BuildClient   func() (*http.Client, error)
	OnLoaded      func()
}

// LookupOrQueueSiteFavicon 查询内存缓存的站点图标，未命中时按磁盘缓存 -> 异步网络抓取链路拉取并回调刷新
func LookupOrQueueSiteFavicon(request SiteFaviconRequest, opts SiteFaviconLookupOptions) (ui.ImageSource, bool) {
	request.Origin = FaviconOrigin(request.Origin)
	if request.Origin == "" {
		return nil, false
	}
	key := request.CacheKey()
	attemptKey := fmt.Sprintf("%s|%s", key, opts.ProxyCacheKey)
	relayRuntimeMu.Lock()
	if img, ok := relayRuntimeIcons[key]; ok {
		relayRuntimeMu.Unlock()
		return img, true
	}
	if opts.Disabled || relayRuntimePending[attemptKey] || !FaviconRetryAllowed(relayRuntimeFailed[attemptKey], time.Now()) {
		relayRuntimeMu.Unlock()
		return nil, false
	}
	relayRuntimePending[attemptKey] = true
	relayRuntimeMu.Unlock()

	cacheDir := ""
	if strings.TrimSpace(opts.DataDir) != "" {
		cacheDir = filepath.Join(opts.DataDir, "relay_dir", "icons")
	}

	go func() {
		defer func() {
			relayRuntimeMu.Lock()
			delete(relayRuntimePending, attemptKey)
			relayRuntimeMu.Unlock()
		}()
		fail := func() {
			relayRuntimeMu.Lock()
			relayRuntimeFailed[attemptKey] = time.Now()
			relayRuntimeMu.Unlock()
		}
		store := func(raw []byte) bool {
			var decoded ui.ImageSource
			var err error
			if bytes.HasPrefix(raw, pngMagic) {
				decoded, err = ui.DecodeImage(raw)
			}
			if decoded == nil || err != nil {
				img := DecodeAnyFavicon(raw)
				if img == nil {
					return false
				}
				var encoded bytes.Buffer
				if png.Encode(&encoded, img) != nil {
					return false
				}
				decoded, err = ui.DecodeImage(encoded.Bytes())
				if err != nil {
					return false
				}
			}
			relayRuntimeMu.Lock()
			relayRuntimeIcons[key] = decoded
			delete(relayRuntimeFailed, attemptKey)
			relayRuntimeMu.Unlock()
			if opts.OnLoaded != nil {
				opts.OnLoaded()
			}
			return true
		}

		cacheFile := ""
		if cacheDir != "" {
			cacheFile = filepath.Join(cacheDir, fmt.Sprintf("%x.png", sha256.Sum256([]byte(key))))
			if f, err := os.Open(cacheFile); err == nil {
				raw, readErr := io.ReadAll(io.LimitReader(f, 512*1024+1))
				_ = f.Close()
				if readErr == nil && len(raw) <= 512*1024 && store(raw) {
					return
				}
			}
		}

		relayFetchSem <- struct{}{}
		defer func() { <-relayFetchSem }()

		var client *http.Client
		if opts.BuildClient != nil {
			var err error
			client, err = opts.BuildClient()
			if err != nil {
				fail()
				return
			}
		} else {
			client = &http.Client{Timeout: 4500 * time.Millisecond}
		}
		defer client.CloseIdleConnections()

		raw := FetchRemoteFaviconPNG(request, client)
		if len(raw) == 0 || !store(raw) {
			fail()
			return
		}
		if cacheFile != "" {
			if os.MkdirAll(filepath.Dir(cacheFile), 0o755) == nil {
				_ = os.WriteFile(cacheFile, raw, 0o600)
			}
		}
	}()
	return nil, false
}

// IsPrivateIconHost 判断主机名是否属于私有/回环/内网地址，避免向第三方服务泄露私有地址
func IsPrivateIconHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	return host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

// FaviconRedirectAllowed 校验 Favicon 抓取重定向是否满足同源或第三方公网安全约束
func FaviconRedirectAllowed(request SiteFaviconRequest, target *url.URL) bool {
	if target == nil || target.User != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return false
	}
	origin, err := url.Parse(request.Origin)
	if err != nil {
		return false
	}
	if origin.Scheme == "https" && target.Scheme != "https" {
		return false
	}
	if request.AllowThirdParty {
		return !IsPrivateIconHost(target.Hostname())
	}
	return strings.EqualFold(origin.Host, target.Host)
}

// FetchRemoteFaviconPNG 抓取远端站点 Favicon 并转码为有界尺寸 PNG 字节流
func FetchRemoteFaviconPNG(request SiteFaviconRequest, client *http.Client) []byte {
	origin := FaviconOrigin(request.Origin)
	if origin == "" {
		return nil
	}
	request.Origin = origin
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if client == nil {
		client = &http.Client{Timeout: 4500 * time.Millisecond}
	}
	hc := *client
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !FaviconRedirectAllowed(request, req.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	urls := []string{origin + "/apple-touch-icon.png", origin + "/favicon.ico"}
	u, _ := url.Parse(origin)
	if request.AllowThirdParty && !IsPrivateIconHost(u.Hostname()) {
		urls = append(urls, "https://favicon.im/"+url.PathEscape(u.Hostname())+"?larger=true", "https://www.google.com/s2/favicons?domain="+url.QueryEscape(u.Hostname())+"&sz=64")
	}
	for _, rawURL := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "AgentDeck/1.0")
		resp, err := hc.Do(req)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024+1))
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || len(data) < 32 || len(data) > 512*1024 {
			continue
		}
		img := DecodeAnyFavicon(data)
		if img == nil || img.Bounds().Dx() < 16 || img.Bounds().Dy() < 16 {
			continue
		}
		var out bytes.Buffer
		if png.Encode(&out, img) == nil {
			return out.Bytes()
		}
	}
	return nil
}

const (
	maxFaviconDim    = 512
	maxFaviconPixels = 512 * 512
)

// DecodeAnyFavicon 解码 PNG/JPEG/GIF/ICO 站点图标并强制校验像素尺寸上限
func DecodeAnyFavicon(data []byte) image.Image {
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if cfg.Width < 16 || cfg.Height < 16 || cfg.Width > maxFaviconDim || cfg.Height > maxFaviconDim || int64(cfg.Width)*int64(cfg.Height) > maxFaviconPixels {
			return nil
		}
		if img, _, derr := image.Decode(bytes.NewReader(data)); derr == nil {
			return img
		}
		return nil
	}
	return DecodeICOImage(data)
}

// DecodeICOImage 解析 Windows .ico 容器（支持内嵌 PNG 与 24/32-bit BMP DIB，返回最大清晰帧）
func DecodeICOImage(data []byte) image.Image {
	if len(data) < 6 {
		return nil
	}
	if binary.LittleEndian.Uint16(data[0:2]) != 0 {
		return nil
	}
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if (typ != 1 && typ != 2) || count <= 0 || count > 64 || len(data) < 6+count*16 {
		return nil
	}
	var best image.Image
	bestArea := 0
	for i := 0; i < count; i++ {
		off := 6 + i*16
		size := int(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		start := int(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if start < 0 || size <= 0 || start+size > len(data) {
			continue
		}
		chunk := data[start : start+size]
		var img image.Image
		if len(chunk) >= 8 && string(chunk[:8]) == "\x89PNG\r\n\x1a\n" {
			cfg, cerr := png.DecodeConfig(bytes.NewReader(chunk))
			if cerr != nil || cfg.Width < 16 || cfg.Height < 16 || cfg.Width > maxFaviconDim || cfg.Height > maxFaviconDim || int64(cfg.Width)*int64(cfg.Height) > maxFaviconPixels {
				continue
			}
			img = DecodeAnyFavicon(chunk)
		} else {
			img = DecodeICOBMPDIB(chunk)
		}
		if img != nil {
			if area := img.Bounds().Dx() * img.Bounds().Dy(); area > bestArea {
				best = img
				bestArea = area
			}
		}
	}
	return best
}

// DecodeICOBMPDIB 解析经典 Windows .ico 内嵌的 32-bit BGRA / 24-bit BGR BMP DIB 位图与 AND 透明掩码
func DecodeICOBMPDIB(chunk []byte) image.Image {
	if len(chunk) < 40 {
		return nil
	}
	hdrSize := int(binary.LittleEndian.Uint32(chunk[0:4]))
	if hdrSize < 40 || hdrSize > len(chunk) {
		return nil
	}
	w := int(int32(binary.LittleEndian.Uint32(chunk[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(chunk[8:12])))
	planes := binary.LittleEndian.Uint16(chunk[12:14])
	bpp := binary.LittleEndian.Uint16(chunk[14:16])
	comp := binary.LittleEndian.Uint32(chunk[16:20])
	if planes != 1 || comp != 0 || (bpp != 32 && bpp != 24) {
		return nil
	}
	topDown := false
	if rawH < 0 {
		topDown = true
		rawH = -rawH
	}
	h := rawH / 2
	if w <= 0 || h <= 0 || w > 512 || h > 512 {
		return nil
	}
	bytesPerPixel := int(bpp / 8)
	rowStride := ((w*bytesPerPixel + 3) / 4) * 4
	xorSize := rowStride * h
	if hdrSize+xorSize > len(chunk) {
		return nil
	}
	xorBuf := chunk[hdrSize : hdrSize+xorSize]
	maskStride := ((w + 31) / 32) * 4
	var maskBuf []byte
	if hdrSize+xorSize+maskStride*h <= len(chunk) {
		maskBuf = chunk[hdrSize+xorSize : hdrSize+xorSize+maskStride*h]
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	hasAlpha := false
	if bpp == 32 {
		for y := 0; y < h && !hasAlpha; y++ {
			row := xorBuf[y*rowStride:]
			for x := 0; x < w; x++ {
				if row[x*4+3] != 0 {
					hasAlpha = true
					break
				}
			}
		}
	}
	for y := 0; y < h; y++ {
		srcY := h - 1 - y
		if topDown {
			srcY = y
		}
		row := xorBuf[srcY*rowStride:]
		for x := 0; x < w; x++ {
			off := x * bytesPerPixel
			b := row[off]
			g := row[off+1]
			r := row[off+2]
			a := uint8(255)
			if bpp == 32 && hasAlpha {
				a = row[off+3]
			} else if len(maskBuf) > 0 {
				if (maskBuf[srcY*maskStride+x/8]>>(7-uint(x%8)))&1 == 1 {
					a = 0
				}
			}
			out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
		}
	}
	return out
}

// RelayMonogramText 生成确定性的双字符大写徽标文本
func RelayMonogramText(name, id string) string {
	src := strings.TrimSpace(name)
	if src == "" {
		src = strings.TrimSpace(id)
	}
	var out []rune
	for _, r := range src {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToUpper(r))
			if len(out) >= 2 {
				break
			}
		}
	}
	if len(out) == 0 {
		return "AI"
	}
	return string(out)
}

// RelayMonogramColors 按种子稳定映射柔和双字母徽标的背景色与前景色
func RelayMonogramColors(p Palette, seed string) (bg, fg s.Color) {
	paletteLight := [][2]string{
		{"#E0EDFF", "#1D4ED8"},
		{"#E6F6EC", "#15803D"},
		{"#F3E8FF", "#7E22CE"},
		{"#FEF3C7", "#B45309"},
		{"#E0F2FE", "#0369A1"},
		{"#FCE7F3", "#BE185D"},
	}
	paletteDark := [][2]string{
		{"#1D2E4D", "#93C5FD"},
		{"#183529", "#86EFAC"},
		{"#2F2147", "#D8B4FE"},
		{"#3E2E14", "#FCD34D"},
		{"#173244", "#7DD3FC"},
		{"#421E34", "#F9A8D4"},
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	idx := int(h.Sum32()) % len(paletteLight)
	pair := paletteLight[idx]
	if p.Dark {
		pair = paletteDark[idx]
	}
	return s.Hex(pair[0]), s.Hex(pair[1])
}
