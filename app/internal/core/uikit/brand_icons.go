package uikit

import (
	"fmt"
	"path"
	"strings"
	"sync"

	"agent_deck/assets"
	"agent_deck/internal/core/config"
	"github.com/egoist/mygo/style"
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
	brandIconsAllOnce sync.Once
	brandIconMu       sync.RWMutex
	brandIconCache    = map[string]*LoadedBrandIcon{}
	brandSVGByFile    = map[string]*ui.SVG{}
	brandImgByFile    = map[string]ui.ImageSource{}
)

var brandRegistry = map[string]BrandSpec{
	// 第一梯队 11 个核心 Agent（全部使用官方原版品牌图标）
	"claude":          {File: "claude.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"codex":           {File: "openai.svg", Kind: BrandSVGMono, InsetScale: 0.64},
	"gemini":          {File: "gemini.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"grokbuild":       {File: "grok.svg", Kind: BrandSVGMono, InsetScale: 0.64},
	"opencode":        {File: "opencode.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"kiro":            {File: "kiro.png", Kind: BrandPNGFullBleed},
	"kiro_cli":        {File: "kiro.png", Kind: BrandPNGFullBleed},
	"cursor":          {File: "cursor.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"cursor_cli":      {File: "cursor.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"antigravity":     {File: "antigravity.png", Kind: BrandPNGNeutral, InsetScale: 0.72},
	"antigravity_cli": {File: "antigravity.png", Kind: BrandPNGNeutral, InsetScale: 0.72},

	// 第二梯队扩展 Agent（全部使用官方原版品牌图标）
	"claude_desktop":   {File: "claude.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"codex_desktop":    {File: "openai.svg", Kind: BrandSVGMono, InsetScale: 0.64},
	"opencode_desktop": {File: "opencode.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"copilot":          {File: "copilot.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"cline":            {File: "cline.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"roo":              {File: "roo.svg", Kind: BrandSVGMono, InsetScale: 0.70},
	"hermes":           {File: "hermes.png", Kind: BrandPNGLightTile, InsetScale: 0.86},
	"pi":               {File: "pi.svg", Kind: BrandSVGColor, InsetScale: 0.62},
	"omp":              {File: "omp.svg", Kind: BrandSVGDarkTile, AspectH: 0.75, InsetScale: 0.72, DarkEdge: true},
	"kimi":             {File: "kimi.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"openclaw":         {File: "openclaw.svg", Kind: BrandSVGColor, InsetScale: 0.74},
	"openclaw_desktop": {File: "openclaw.svg", Kind: BrandSVGColor, InsetScale: 0.74},
	"workbuddy":        {File: "workbuddy.svg", Kind: BrandSVGFullBleed},
	"codebuddy":        {File: "tencent.svg", Kind: BrandSVGColor, InsetScale: 0.64},
	"zcode":            {File: "zcode.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"zcode_cli":        {File: "zcode.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"mcode":            {File: "minimax.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"dsh":              {File: "deepseek.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"aider":            {File: "aider.png", Kind: BrandPNGFullBleed, DarkEdge: true},
	"goose":            {File: "goose.svg", Kind: BrandSVGMono, InsetScale: 0.70},
	"goose_desktop":    {File: "goose.svg", Kind: BrandSVGMono, InsetScale: 0.70},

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
	"trae":            {File: "trae.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"trae_cn":         {File: "trae.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"trae_cli":        {File: "trae.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"qoder":           {File: "qoder.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"qoder_cli":       {File: "qoder.svg", Kind: BrandSVGFullBleed, DarkEdge: true},
	"jetbrains":       {File: "jetbrains.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"warp":            {File: "warp.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"warp_cli":        {File: "warp.svg", Kind: BrandSVGMono, InsetScale: 0.66},
	"dyad":            {File: "dyad.png", Kind: BrandPNGFullBleed, DarkEdge: true},

	// 拆分变体与全生态扩展 Agent 品牌图标（CLI / IDE / 桌面端 / 插件）
	"cline_cli":        {File: "cline.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"kilo_cli":         {File: "kilocode.svg", Kind: BrandSVGFullBleed},
	"amp":              {File: "amp.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"amp_ext":          {File: "amp.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"auggie":           {File: "augment.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"augment":          {File: "augment.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"mimo_code":        {File: "mimo.svg", Kind: BrandSVGFullBleed},
	"mimo_desktop":     {File: "mimo.svg", Kind: BrandSVGFullBleed},
	"zeroclaw":         {File: "zeroclaw.svg", Kind: BrandSVGFullBleed},
	"zeroclaw_desktop": {File: "zeroclaw.svg", Kind: BrandSVGFullBleed},
	"lobehub":          {File: "lobehub.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"lobehub_cli":      {File: "lobehub.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"mistral_vibe":     {File: "mistral_vibe.svg", Kind: BrandSVGColor, InsetScale: 0.74},
	"junie":            {File: "junie.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"comate":           {File: "comate.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"codebuff":         {File: "codebuff.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"letta_code":       {File: "letta.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"void":             {File: "void.svg", Kind: BrandSVGMono, InsetScale: 0.70},
	"gptme":            {File: "gptme.svg", Kind: BrandSVGMono, InsetScale: 0.72},
	"nanocoder":        {File: "nanocoder.svg", Kind: BrandSVGMono, InsetScale: 0.70},
	"jcode":            {File: "jcode.svg", Kind: BrandSVGMono, InsetScale: 0.72},
	"claurst":          {File: "claurst.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"claw_code":        {File: "claw_code.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"every_code":       {File: "every_code.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"plandex":          {File: "plandex.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"codewhale":        {File: "codewhale.svg", Kind: BrandSVGMono, InsetScale: 0.72},
	"ante":             {File: "ante.svg", Kind: BrandSVGColor, InsetScale: 0.68},
	"fx":               {File: "fx.svg", Kind: BrandSVGMono, InsetScale: 0.68},
	"openharness":      {File: "openharness.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"tabby":            {File: "tabby.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"twinny":           {File: "twinny.svg", Kind: BrandSVGMono, InsetScale: 0.72},
	"picoclaw":         {File: "picoclaw.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"nanobot":          {File: "nanobot.svg", Kind: BrandSVGColor, InsetScale: 0.74},
	"nanoclaw":         {File: "nanoclaw.svg", Kind: BrandSVGColor, InsetScale: 0.72},
	"chatbox":          {File: "chatbox.svg", Kind: BrandSVGColor, InsetScale: 0.70},
	"cherry_studio":    {File: "cherry_studio.svg", Kind: BrandSVGColor, InsetScale: 0.72},
}

// EnsureBrandIconsLoaded 预热解析并缓存全部内置 AI Agent 品牌图标（常规渲染按 ID 惰性加载，单次解码相同文件共享结果）
func EnsureBrandIconsLoaded() {
	brandIconsAllOnce.Do(func() {
		for id := range brandRegistry {
			_ = LookupBrandIcon(id)
		}
	})
}

// LookupBrandIcon 按 Agent ID 惰性解码并缓存官方品牌图标（自动归一化大小写与别名，共享相同资源文件）
func LookupBrandIcon(agentID string) *LoadedBrandIcon {
	key := strings.ToLower(strings.TrimSpace(agentID))
	switch key {
	case "grok":
		key = "grokbuild"
	case "agy":
		key = "antigravity"
	}

	brandIconMu.RLock()
	if ico, ok := brandIconCache[key]; ok {
		brandIconMu.RUnlock()
		return ico
	}
	brandIconMu.RUnlock()

	spec, ok := brandRegistry[key]
	if !ok {
		return nil
	}

	ext := strings.ToLower(path.Ext(spec.File))
	fullPath := path.Join("brands", spec.File)
	loaded := &LoadedBrandIcon{Spec: spec}

	if ext == ".svg" {
		brandIconMu.RLock()
		s, cached := brandSVGByFile[spec.File]
		brandIconMu.RUnlock()
		if !cached {
			raw, err := assets.BrandsFS.ReadFile(fullPath)
			if err != nil {
				panic(fmt.Sprintf("missing embedded brand svg %s: %v", fullPath, err))
			}
			s = ui.MustParseSVG(raw)
		}
		brandIconMu.Lock()
		if existing, exists := brandIconCache[key]; exists {
			brandIconMu.Unlock()
			return existing
		}
		if prev, exists := brandSVGByFile[spec.File]; exists {
			s = prev
		} else {
			brandSVGByFile[spec.File] = s
		}
		loaded.SVG = s
		brandIconCache[key] = loaded
		brandIconMu.Unlock()
		return loaded
	}

	brandIconMu.RLock()
	img, cached := brandImgByFile[spec.File]
	brandIconMu.RUnlock()
	if !cached {
		raw, err := assets.BrandsFS.ReadFile(fullPath)
		if err != nil {
			panic(fmt.Sprintf("missing embedded brand image %s: %v", fullPath, err))
		}
		decoded, err := ui.DecodeImage(raw)
		if err != nil {
			panic(fmt.Sprintf("decode embedded brand image %s: %v", fullPath, err))
		}
		img = decoded
	}
	brandIconMu.Lock()
	if existing, exists := brandIconCache[key]; exists {
		brandIconMu.Unlock()
		return existing
	}
	if prev, exists := brandImgByFile[spec.File]; exists {
		img = prev
	} else {
		brandImgByFile[spec.File] = img
	}
	loaded.Img = img
	brandIconCache[key] = loaded
	brandIconMu.Unlock()
	return loaded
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
func RenderAgentIcon(p Palette, agentID string, boxSize float32) {
	radius := max(float32(5), boxSize*0.25)
	ico := LookupBrandIcon(agentID)
	if ico == nil {
		tintBg, tintFg, mono := p.AgentTint(agentID)
		fontSz := max(float32(9), boxSize*0.36)
		ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Background(tintBg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(mono).Style(style.FontSize(fontSz), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(tintFg), style.SingleLine(true))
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

	neutralBg := style.Hex("#FAFBFD")
	neutralBorder := p.Border.Alpha(0.75)
	if p.Dark {
		neutralBg = style.Hex("#1B2334")
		neutralBorder = p.BorderStrong.Alpha(0.75)
	}

	switch ico.Spec.Kind {
	case BrandSVGMono:
		ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Background(neutralBg), style.BorderWidth(1), style.BorderColor(neutralBorder), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Icon(ico.SVG).Style(style.Width(innerW), style.Height(innerH), style.TextColor(p.Text))
		})

	case BrandSVGColor:
		ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Background(neutralBg), style.BorderWidth(1), style.BorderColor(neutralBorder), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Image(ico.SVG).Style(style.Width(innerW), style.Height(innerH), style.TextColor(p.Text))
		})

	case BrandSVGDarkTile:
		box := ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Background(style.Hex("#141821")), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
		if p.Dark {
			box.Style(style.BorderWidth(1), style.BorderColor(style.RGBA(255, 255, 255, 0.14)))
		}
		box.Children(func() {
			ui.Image(ico.SVG).Style(style.Width(innerW), style.Height(innerH))
		})

	case BrandSVGFullBleed:
		box := ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Overflow(style.Clip), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
		if p.Dark && ico.Spec.DarkEdge {
			box.Style(style.BorderWidth(1), style.BorderColor(style.RGBA(255, 255, 255, 0.15)))
		}
		box.Children(func() {
			ui.Image(ico.SVG).Style(style.Width(boxSize), style.Height(boxSize))
		})

	case BrandPNGFullBleed:
		box := ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Overflow(style.Clip), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
		if p.Dark && ico.Spec.DarkEdge {
			box.Style(style.BorderWidth(1), style.BorderColor(style.RGBA(255, 255, 255, 0.15)))
		}
		box.Children(func() {
			Image(ico.Img).Style(style.Width(boxSize), style.Height(boxSize))
		})

	case BrandPNGNeutral:
		ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Background(neutralBg), style.BorderWidth(1), style.BorderColor(neutralBorder), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			Image(ico.Img).Style(style.Width(innerW), style.Height(innerH))
		})

	case BrandPNGLightTile:
		ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.Radius(radius), style.Background(style.Hex("#F8FAFC")), style.BorderWidth(1), style.BorderColor(neutralBorder), style.Overflow(style.Clip), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			Image(ico.Img).Style(style.Width(innerW), style.Height(innerH))
		})
	}
}

// RenderAgentGlyph 渲染无外框的紧凑官方品牌小图标（用于筛选胶囊与同步矩阵芯片）
func RenderAgentGlyph(p Palette, agentID string, size float32, tint style.Color) {
	ico := LookupBrandIcon(agentID)
	if ico == nil {
		return
	}
	r := max(float32(3), size*0.22)
	switch ico.Spec.Kind {
	case BrandSVGMono:
		ui.Icon(ico.SVG).Style(style.Width(size), style.Height(size), style.TextColor(tint), style.NoShrink(true))
	case BrandSVGColor:
		ui.Image(ico.SVG).Style(style.Width(size), style.Height(size), style.TextColor(tint), style.NoShrink(true))
	case BrandSVGDarkTile:
		ui.Box().Style(style.Width(size), style.Height(size), style.Radius(r), style.Background(style.Hex("#141821")), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Image(ico.SVG).Style(style.Width(size*0.8), style.Height(size*0.6))
		})
	case BrandSVGFullBleed:
		ui.Box().Style(style.Width(size), style.Height(size), style.Radius(r), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
			ui.Image(ico.SVG).Style(style.Width(size), style.Height(size))
		})
	case BrandPNGFullBleed, BrandPNGNeutral:
		ui.Box().Style(style.Width(size), style.Height(size), style.Radius(r), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
			Image(ico.Img).Style(style.Width(size), style.Height(size))
		})
	case BrandPNGLightTile:
		ui.Box().Style(style.Width(size), style.Height(size), style.Radius(r), style.Background(style.Hex("#F8FAFC")), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
			Image(ico.Img).Style(style.Width(size), style.Height(size))
		})
	}
}

// RenderAgentChip 渲染带官方品牌小图标的切换芯片
func RenderAgentChip(p Palette, key, agentID, label string, active bool, onClick ...func()) ui.Element {
	attrs := []style.Attr{
		style.Height(24),
		style.Padding(0, 7),
		style.Radius(99),
		style.Align(style.Center),
		style.Gap(4),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.BorderWidth(1),
	}
	if active {
		attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs,
			style.Background(p.Card),
			style.BorderColor(p.Border),
			style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong)),
		)
	}
	btn := ui.ButtonBase().Key("achip-"+key).Style(attrs...).Label(label)
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		if agentID != "" && agentID != "all" {
			RenderAgentGlyph(p, agentID, 12.5, fg)
		}
		ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(Action(onClick[0]))
	}
	return btn
}
