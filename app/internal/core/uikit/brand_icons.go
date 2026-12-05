package uikit

import (
	"fmt"
	"path"
	"strings"
	"sync"

	"agent_deck/assets"
	"agent_deck/internal/core/config"
	"github.com/egoist/mygo/ui"
)

// BrandRenderKind 描述官方品牌图标在不同底板与日夜模式下的渲染策略
type BrandRenderKind uint8

const (
	BrandSVGMono      BrandRenderKind = iota // 官方单色矢量（随日夜文字色自适应）
	BrandSVGColor                            // 官方彩色矢量（保留官方色与渐变，currentColor 随主题）
	BrandSVGDarkTile                         // 官方浅色矢量（配深色圆角底座，如 Oh My Pi）
	BrandSVGFullBleed                        // 官方自带满幅底板矢量（如 OpenCode）
	BrandPNGFullBleed                        // 官方自带满幅圆角/方形底板位图（Kiro / Cursor / ZCode / Aider）
	BrandPNGNeutral                          // 官方透明彩色位图（Antigravity 彩虹 A，配柔和中立底座）
	BrandPNGLightTile                        // 官方黑线透明位图（Hermes，配纯净浅色底座确保深色模式清晰）
)

// BrandSpec 描述单个内置 AI 品牌图标的资源路径与排版参数
type BrandSpec struct {
	File       string
	Kind       BrandRenderKind
	AspectH    float32
	InsetScale float32
	DarkEdge   bool
}

// LoadedBrandIcon 保存已解析或解码完成的品牌图标资源
type LoadedBrandIcon struct {
	Spec BrandSpec
	SVG  *ui.SVG
	Img  ui.ImageSource
}

var (
	brandIconsOnce sync.Once
	brandIconCache map[string]*LoadedBrandIcon
)

var brandRegistry = map[string]BrandSpec{
	// 第一梯队 8 个核心 Agent（全部使用官方原版品牌图标）
	"claude":      {File: "claude.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"codex":       {File: "openai.svg", Kind: BrandSVGMono, InsetScale: 0.64},
	"gemini":      {File: "gemini.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"grokbuild":   {File: "grok.svg", Kind: BrandSVGMono, InsetScale: 0.64},
	"opencode":    {File: "opencode.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"kiro":        {File: "kiro.png", Kind: BrandPNGFullBleed},
	"cursor":      {File: "cursor.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"antigravity": {File: "antigravity.png", Kind: BrandPNGNeutral, InsetScale: 0.72},

	// 第二梯队 16 个扩展 Agent（全部使用官方原版品牌图标）
	"claude_desktop": {File: "claude.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"copilot":        {File: "copilot.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"cline":          {File: "cline.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"roo":            {File: "roo.svg", Kind: BrandSVGMono, InsetScale: 0.70},
	"hermes":         {File: "hermes.png", Kind: BrandPNGLightTile, InsetScale: 0.86},
	"pi":             {File: "pi.svg", Kind: BrandSVGColor, InsetScale: 0.62},
	"omp":            {File: "omp.svg", Kind: BrandSVGDarkTile, AspectH: 0.75, InsetScale: 0.72, DarkEdge: true},
	"kimi":           {File: "kimi.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"openclaw":       {File: "openclaw.svg", Kind: BrandSVGColor, InsetScale: 0.74},
	"workbuddy":      {File: "workbuddy.svg", Kind: BrandSVGFullBleed},
	"codebuddy":      {File: "tencent.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"zcode":          {File: "zcode.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"mcode":          {File: "minimax.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"dsh":            {File: "deepseek.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"aider":          {File: "aider.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"goose":          {File: "goose.svg", Kind: BrandSVGMono, InsetScale: 0.70},

	// VS Code / IDE 插件与原生 AI 编辑器生态（官方品牌图标）
	"vscode_copilot": {File: "copilot.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"vscode_claude":  {File: "vscode.png", Kind: BrandPNGNeutral, InsetScale: 0.72},
	"continue":       {File: "continue.png", Kind: BrandPNGLightTile, InsetScale: 0.84},
	"kilocode":       {File: "kilocode.svg", Kind: BrandSVGFullBleed},
	"cody":           {File: "cody.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"windsurf":       {File: "windsurf.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"amazon_q":       {File: "aws.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"zed":            {File: "zed.svg", Kind: BrandSVGColor, InsetScale: 0.66},

	// 教程生态全覆盖客户端品牌图标（CLI / IDE / 桌面端）
	"droid":           {File: "droid.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"qwen_code":       {File: "qwen.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"crush":           {File: "crush.png", Kind: BrandPNGFullBleed},
	"forge":           {File: "forge.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"kode":            {File: "kode.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"openhands":       {File: "openhands.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"openinterpreter": {File: "openinterpreter.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"trae_cn":         {File: "trae.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"qoder":           {File: "qoder.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"jetbrains":       {File: "jetbrains.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"warp":            {File: "warp.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"dyad":            {File: "dyad.png", Kind: BrandPNGFullBleed, DarkEdge: true},
}

// EnsureBrandIconsLoaded 惰性解析并缓存全部内置 AI Agent 品牌图标（单次初始化，相同文件共享解析结果）
func EnsureBrandIconsLoaded() {
	brandIconsOnce.Do(func() {
		brandIconCache = make(map[string]*LoadedBrandIcon, len(brandRegistry))
		svgByFile := make(map[string]*ui.SVG)
		imgByFile := make(map[string]ui.ImageSource)

		for id, spec := range brandRegistry {
			fullPath := path.Join("brands", spec.File)
			ext := strings.ToLower(path.Ext(spec.File))
			loaded := &LoadedBrandIcon{Spec: spec}

			if ext == ".svg" {
				s, ok := svgByFile[spec.File]
				if !ok {
					raw, err := assets.BrandsFS.ReadFile(fullPath)
					if err != nil {
						panic(fmt.Sprintf("missing embedded brand svg %s: %v", fullPath, err))
					}
					s = ui.MustParseSVG(raw)
					svgByFile[spec.File] = s
				}
				loaded.SVG = s
			} else {
				img, ok := imgByFile[spec.File]
				if !ok {
					raw, err := assets.BrandsFS.ReadFile(fullPath)
					if err != nil {
						panic(fmt.Sprintf("missing embedded brand image %s: %v", fullPath, err))
					}
					decoded, err := ui.DecodeImage(raw)
					if err != nil {
						panic(fmt.Sprintf("decode embedded brand image %s: %v", fullPath, err))
					}
					img = decoded
					imgByFile[spec.File] = img
				}
				loaded.Img = img
			}

			brandIconCache[id] = loaded
		}
	})
}

// LookupBrandIcon 按 Agent ID 查找已加载的品牌图标（自动归一化大小写与别名）
func LookupBrandIcon(agentID string) *LoadedBrandIcon {
	EnsureBrandIconsLoaded()
	key := strings.ToLower(strings.TrimSpace(agentID))
	if key == "grok" {
		key = "grokbuild"
	}
	if ico, ok := brandIconCache[key]; ok {
		return ico
	}
	return nil
}

// BrandIDForProtocol 将网关协议映射到对应官方品牌图标 ID
func BrandIDForProtocol(proto appcfg.Protocol) string {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "claude"
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolOpenAIChat:
		return "codex"
	case appcfg.ProtocolGemini:
		return "gemini"
	case appcfg.ProtocolGrokResponses:
		return "grokbuild"
	default:
		return ""
	}
}

// RenderAgentIcon 渲染各 AI Agent 的官方品牌图标（日夜主题自适应；未知自定义配置回退字母标识）
func RenderAgentIcon(c *ui.Context, p Palette, agentID string, boxSize float32) {
	radius := max(float32(5), boxSize*0.25)
	ico := LookupBrandIcon(agentID)
	if ico == nil {
		tintBg, tintFg, mono := p.AgentTint(agentID)
		fontSz := max(float32(9), boxSize*0.36)
		ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(tintBg).Center().Shrink(0).Children(func() {
			ui.Text(c, mono).FontSize(fontSz).FontWeight(p.FW(700)).TextColor(tintFg).SingleLine()
		})
		return
	}

	inset := ico.Spec.InsetScale
	if inset <= 0 {
		inset = 0.66
	}
	innerW := boxSize * inset
	innerH := innerW
	if ico.Spec.AspectH > 0 {
		innerH = innerW * ico.Spec.AspectH
	}

	neutralBg := ui.Hex("#FAFBFD")
	neutralBorder := p.Border.Alpha(0.75)
	if p.Dark {
		neutralBg = ui.Hex("#1B2334")
		neutralBorder = p.BorderStrong.Alpha(0.75)
	}

	switch ico.Spec.Kind {
	case BrandSVGMono:
		ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(neutralBg).
			Border(1, neutralBorder).Center().Shrink(0).Children(func() {
			ui.Icon(c, ico.SVG).Size(innerW, innerH).TextColor(p.Text)
		})

	case BrandSVGColor:
		ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(neutralBg).
			Border(1, neutralBorder).Center().Shrink(0).Children(func() {
			ui.Image(c, ico.SVG).Size(innerW, innerH).TextColor(p.Text)
		})

	case BrandSVGDarkTile:
		box := ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(ui.Hex("#141821")).
			Center().Shrink(0)
		if p.Dark {
			box.Border(1, ui.RGBA(255, 255, 255, 0.14))
		}
		box.Children(func() {
			ui.Image(c, ico.SVG).Size(innerW, innerH)
		})

	case BrandSVGFullBleed:
		box := ui.Box(c).Size(boxSize, boxSize).Radius(radius).Clip().Center().Shrink(0)
		if p.Dark && ico.Spec.DarkEdge {
			box.Border(1, ui.RGBA(255, 255, 255, 0.15))
		}
		box.Children(func() {
			ui.Image(c, ico.SVG).Size(boxSize, boxSize)
		})

	case BrandPNGFullBleed:
		box := ui.Box(c).Size(boxSize, boxSize).Radius(radius).Clip().Center().Shrink(0)
		if p.Dark && ico.Spec.DarkEdge {
			box.Border(1, ui.RGBA(255, 255, 255, 0.15))
		}
		box.Children(func() {
			ui.Image(c, ico.Img).Size(boxSize, boxSize)
		})

	case BrandPNGNeutral:
		ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(neutralBg).
			Border(1, neutralBorder).Center().Shrink(0).Children(func() {
			ui.Image(c, ico.Img).Size(innerW, innerH)
		})

	case BrandPNGLightTile:
		ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(ui.Hex("#F8FAFC")).
			Border(1, neutralBorder).Clip().Center().Shrink(0).Children(func() {
			ui.Image(c, ico.Img).Size(innerW, innerH)
		})
	}
}

// RenderAgentGlyph 渲染无外框的紧凑官方品牌小图标（用于筛选胶囊与同步矩阵芯片）
func RenderAgentGlyph(c *ui.Context, p Palette, agentID string, size float32, tint ui.Color) {
	ico := LookupBrandIcon(agentID)
	if ico == nil {
		return
	}
	r := max(float32(3), size*0.22)
	switch ico.Spec.Kind {
	case BrandSVGMono:
		ui.Icon(c, ico.SVG).Size(size, size).TextColor(tint).Shrink(0)
	case BrandSVGColor:
		ui.Image(c, ico.SVG).Size(size, size).TextColor(tint).Shrink(0)
	case BrandSVGDarkTile:
		ui.Box(c).Size(size, size).Radius(r).Background(ui.Hex("#141821")).Center().Shrink(0).Children(func() {
			ui.Image(c, ico.SVG).Size(size*0.8, size*0.6)
		})
	case BrandSVGFullBleed:
		ui.Box(c).Size(size, size).Radius(r).Clip().Shrink(0).Children(func() {
			ui.Image(c, ico.SVG).Size(size, size)
		})
	case BrandPNGFullBleed, BrandPNGNeutral:
		ui.Box(c).Size(size, size).Radius(r).Clip().Shrink(0).Children(func() {
			ui.Image(c, ico.Img).Size(size, size)
		})
	case BrandPNGLightTile:
		ui.Box(c).Size(size, size).Radius(r).Background(ui.Hex("#F8FAFC")).Clip().Shrink(0).Children(func() {
			ui.Image(c, ico.Img).Size(size, size)
		})
	}
}

// RenderAgentChip 渲染带官方品牌小图标的切换芯片
func RenderAgentChip(c *ui.Context, p Palette, key, agentID, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key("achip-"+key)).Height(24).Padding(0, 7).Radius(99).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		if agentID != "" && agentID != "all" {
			RenderAgentGlyph(c, p, agentID, 12.5, fg)
		}
		ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}
