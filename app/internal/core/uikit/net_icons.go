package uikit

import (
	"net/url"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// NetBuiltinBrandMap 将已有内置官方矢量/PNG 商标的非 Agent 探测站点直接映射至品牌图标库
var NetBuiltinBrandMap = map[string]string{
	"api-openai":    "codex",
	"api-anthropic": "claude",
	"api-gemini":    "gemini",
	"api-xai":       "grokbuild",
	"api-deepseek":  "dsh",
	"api-moonshot":  "kimi",
	"dom-qq":        "codebuddy",
}

// NetBuiltinRelayMap 将已有内置 64x64 官方 PNG 图标的站点直接映射至嵌入中转图标库
var NetBuiltinRelayMap = map[string]string{
	"api-zhipu":      "zhipu_glm",
	"api-openrouter": "openrouter",
	"dom-aliyun":     "aliyun_bailian",
}

// NetFaviconHostOverrides 将 API / Registry 子域名归一化至带标准 favicon 的官方主站域名
var NetFaviconHostOverrides = map[string]string{
	"dom-baidu":     "www.baidu.com",
	"dom-tuna":      "mirrors.tuna.tsinghua.edu.cn",
	"glb-cf":        "www.cloudflare.com",
	"glb-google":    "www.google.com",
	"glb-ms":        "www.microsoft.com",
	"glb-github":    "github.com",
	"glb-gh-api":    "github.com",
	"reg-gh-raw":    "github.com",
	"reg-npm":       "www.npmjs.com",
	"reg-npmmirror": "npmmirror.com",
	"reg-pypi":      "pypi.org",
	"reg-crates":    "crates.io",
}

// NetTargetIconSpec 描述网络探测站点的模块无关图标参数
type NetTargetIconSpec struct {
	ID              string
	Name            string
	URL             string
	AgentID         string
	AllowThirdParty bool
}

// NetTargetFaviconHost 返回探测站点的规范 favicon 主机名
func NetTargetFaviconHost(id, rawURL string) string {
	key := strings.ToLower(strings.TrimSpace(id))
	if h, ok := NetFaviconHostOverrides[key]; ok {
		return h
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if h == "" || h == "localhost" || h == "127.0.0.1" {
		return ""
	}
	return h
}

// RenderNetTargetIcon 为网络检查站点渲染混合图标：
// 1) Agent 官网直出官方 Agent 品牌图标；
// 2) 已有官方商标的内置站点零延迟直出内置 SVG/PNG；
// 3) 其余站点通过 lookupFavicon 走异步 favicon 拉取 + 本地磁盘缓存；
// 4) 拉取中或离线时回退克制彩色双字母徽标（空域名回退地球图标）。
func RenderNetTargetIcon(p Palette, spec NetTargetIconSpec, boxSize float32, lookupFavicon func(SiteFaviconRequest) (ui.ImageSource, bool)) {
	if spec.AgentID != "" {
		RenderAgentIcon(p, spec.AgentID, boxSize)
		return
	}
	id := strings.ToLower(strings.TrimSpace(spec.ID))
	radius := max(float32(5), boxSize*0.25)

	if brandID, ok := NetBuiltinBrandMap[id]; ok {
		RenderAgentIcon(p, brandID, boxSize)
		return
	}
	if relayID, ok := NetBuiltinRelayMap[id]; ok {
		if img, ok := LookupRelayEmbeddedIcon(relayID); ok {
			RenderRelayBitmapTile(p, img, boxSize, radius)
			return
		}
	}

	host := NetTargetFaviconHost(spec.ID, spec.URL)
	if host != "" {
		if lookupFavicon != nil {
			req := SiteFaviconRequest{Origin: FaviconOrigin(spec.URL)}
			if spec.AllowThirdParty {
				req = SiteFaviconRequest{Origin: FaviconOrigin("https://" + host), AllowThirdParty: true}
			}
			if img, ok := lookupFavicon(req); ok {
				RenderRelayBitmapTile(p, img, boxSize, radius)
				return
			}
		}
		bg, fg := RelayMonogramColors(p, host)
		mono := RelayMonogramText(spec.Name, host)
		fontSz := max(float32(9), boxSize*0.38)
		ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(mono).Style(s.FontSize(fontSz), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(fg), s.SingleLine(true))
		})
		return
	}
	ui.Box().Style(s.Width(boxSize), s.Height(boxSize), s.Radius(radius), s.Background(p.SurfaceSub), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Icon(IconGlobe).Style(s.Width(boxSize*0.54), s.Height(boxSize*0.54), s.TextColor(p.TextMuted))
	})
}
