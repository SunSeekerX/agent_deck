package uikit

import (
	"sync"

	"agent_deck/assets"
	"github.com/egoist/mygo/ui"
)

var (
	svgIconCacheMu sync.RWMutex
	svgIconCache   = map[string]*ui.SVG{}
)

func cachedSVG(cacheKey, rawSVG string) *ui.SVG {
	svgIconCacheMu.RLock()
	if cached, ok := svgIconCache[cacheKey]; ok {
		svgIconCacheMu.RUnlock()
		return cached
	}
	svgIconCacheMu.RUnlock()

	parsed := ui.MustParseSVG([]byte(rawSVG))
	svgIconCacheMu.Lock()
	if existing, ok := svgIconCache[cacheKey]; ok {
		svgIconCacheMu.Unlock()
		return existing
	}
	svgIconCache[cacheKey] = parsed
	svgIconCacheMu.Unlock()
	return parsed
}

// SVGIcon 解析标准 24x24 线性描边矢量图标（按路径缓存复用）
func SVGIcon(paths string) *ui.SVG {
	return cachedSVG("s:"+paths,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">`+
			paths+
			`</svg>`,
	)
}

// SVGFilled 解析标准 24x24 实心填充矢量图标（按路径缓存复用）
func SVGFilled(paths string) *ui.SVG {
	return cachedSVG("f:"+paths,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor">`+
			paths+
			`</svg>`,
	)
}

var (
	// IconBrand 为 AgentDeck 极简 Nexus 交织中枢品牌矢量图标（与桌面/托盘图标保持一致）
	IconBrand = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none">` +
			`<defs>` +
			`<linearGradient id="ad-bg" x1="2" y1="2" x2="22" y2="22" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#0D162A"/><stop offset="1" stop-color="#16294E"/></linearGradient>` +
			`<linearGradient id="ad-tr" x1="14" y1="10" x2="18.5" y2="5.5" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#0EA5E9"/><stop offset="1" stop-color="#38D9FA"/></linearGradient>` +
			`<linearGradient id="ad-bl" x1="10" y1="14" x2="5.5" y2="18.5" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#3B82F6"/><stop offset="1" stop-color="#63A8FC"/></linearGradient>` +
			`</defs>` +
			`<rect x="0.75" y="0.75" width="22.5" height="22.5" rx="6" fill="url(#ad-bg)" stroke="#38BDF8" stroke-opacity="0.22" stroke-width="0.75"/>` +
			`<path d="M14.35 9.65 17.4 6.6" stroke="url(#ad-tr)" stroke-width="2.65" stroke-linecap="round"/>` +
			`<path d="M9.65 14.35 6.6 17.4" stroke="url(#ad-bl)" stroke-width="2.65" stroke-linecap="round"/>` +
			`<path d="M6.6 6.6 17.4 17.4" stroke="#F8FAFC" stroke-width="2.65" stroke-linecap="round"/>` +
			`</svg>`,
	))

	// 顶栏、导航轨与工作台模块图标
	IconSidebar  = SVGIcon(`<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M9 4v16"/>`)
	IconAgents   = SVGIcon(`<rect x="3.5" y="3.5" width="7" height="7" rx="1.8"/><rect x="13.5" y="3.5" width="7" height="7" rx="1.8"/><rect x="3.5" y="13.5" width="7" height="7" rx="1.8"/><rect x="13.5" y="13.5" width="7" height="7" rx="1.8"/>`)
	IconSessions = SVGIcon(`<path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><path d="M8 9h8"/><path d="M8 13h5"/>`)
	IconMCP      = SVGIcon(`<path d="M12 2v6"/><path d="M6 8h12"/><path d="M8 8v5a4 4 0 0 0 8 0V8"/><path d="M12 17v5"/>`)
	IconRules    = SVGIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M8 13h8"/><path d="M8 17h6"/>`)
	IconGateway  = SVGIcon(`<circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="6" r="2.5"/><circle cx="12" cy="18" r="2.5"/><path d="M8.2 7.2 10.6 15.8"/><path d="M15.8 7.2 13.4 15.8"/><path d="M8.5 6h7"/>`)
	IconTerminal = SVGIcon(`<path d="m4 17 6-5-6-5"/><path d="M12 19h8"/>`)
	IconSSH      = SVGIcon(`<rect x="3" y="4" width="18" height="6" rx="1.5"/><rect x="3" y="14" width="18" height="6" rx="1.5"/><path d="M7 7h.01"/><path d="M7 17h.01"/><path d="M11 7h6"/><path d="M11 17h6"/>`)
	IconSFTP     = SVGIcon(`<path d="M3 6a2 2 0 0 1 2-2h4.2l2 2H19a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/><path d="M12 10v6"/><path d="m9.5 13.5 2.5 2.5 2.5-2.5"/>`)

	// 通用操作图标
	IconSearch       = SVGIcon(`<circle cx="11" cy="11" r="7.5"/><path d="m20 20-3.8-3.8"/>`)
	IconClose        = SVGIcon(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	IconPlus         = SVGIcon(`<path d="M12 5v14"/><path d="M5 12h14"/>`)
	IconRefresh      = SVGIcon(`<path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/>`)
	IconGrid         = SVGIcon(`<rect x="3.5" y="3.5" width="7" height="7" rx="1.8"/><rect x="13.5" y="3.5" width="7" height="7" rx="1.8"/><rect x="3.5" y="13.5" width="7" height="7" rx="1.8"/><rect x="13.5" y="13.5" width="7" height="7" rx="1.8"/>`)
	IconList         = SVGIcon(`<path d="M8 6h12"/><path d="M8 12h12"/><path d="M8 18h12"/><circle cx="4.5" cy="6" r="1"/><circle cx="4.5" cy="12" r="1"/><circle cx="4.5" cy="18" r="1"/>`)
	IconSun          = SVGIcon(`<circle cx="12" cy="12" r="4"/><path d="M12 2.5v2"/><path d="M12 19.5v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2.5 12h2"/><path d="M19.5 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>`)
	IconMoon         = SVGIcon(`<path d="M20.5 14.5A8.5 8.5 0 0 1 9.5 3.5a8.5 8.5 0 1 0 11 11z"/>`)
	IconThemeAuto    = SVGIcon(`<circle cx="12" cy="12" r="8.5"/><path d="M12 3.5v17"/><path d="M12 8l4.5-2.5"/><path d="M12 12l6-3.2"/><path d="M12 16l5-2.8"/>`)
	IconSettings     = SVGIcon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.08a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.08a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>`)
	IconFolder       = SVGIcon(`<path d="M3 6a2 2 0 0 1 2-2h4.2l2 2H19a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>`)
	IconEdit         = SVGIcon(`<path d="M17 3a2.83 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"/>`)
	IconCode         = SVGIcon(`<path d="m16 18 6-6-6-6"/><path d="m8 6-6 6 6 6"/>`)
	IconDiff         = SVGIcon(`<path d="M12 3v18"/><path d="M5 9h4"/><path d="M7 7v4"/><path d="M15 15h4"/>`)
	IconHistory      = SVGIcon(`<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l3 2"/>`)
	IconCopy         = SVGIcon(`<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`)
	IconTrash        = SVGIcon(`<path d="M3 6h18"/><path d="M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/>`)
	IconPlay         = SVGFilled(`<path d="M8 5.5v13l10.5-6.5z"/>`)
	IconStop         = SVGFilled(`<rect x="6" y="6" width="12" height="12" rx="2"/>`)
	IconCheck        = SVGIcon(`<path d="m5 12.5 4.5 4.5L19 7.5"/>`)
	IconAlert        = SVGIcon(`<path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z"/><path d="M12 9v4"/><path d="M12 17h.01"/>`)
	IconSparkle      = SVGIcon(`<path d="M12 3l2.2 6.8L21 12l-6.8 2.2L12 21l-2.2-6.8L3 12l6.8-2.2z"/>`)
	IconDownload     = SVGIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/><path d="M12 15V3"/>`)
	IconUpload       = SVGIcon(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m17 8-5-5-5 5"/><path d="M12 3v12"/>`)
	IconChevronDown  = SVGIcon(`<path d="m6 9 6 6 6-6"/>`)
	IconChevronLeft  = SVGIcon(`<path d="m15 6-6 6 6 6"/>`)
	IconChevronRight = SVGIcon(`<path d="m9 6 6 6-6 6"/>`)
	IconEye          = SVGIcon(`<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/>`)
	IconEyeOff       = SVGIcon(`<path d="M17.94 17.94A10.07 10.07 0 0 1 12 19c-6.5 0-10-7-10-7a18.45 18.45 0 0 1 5.06-5.94"/><path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c6.5 0 10 7 10 7a18.5 18.5 0 0 1-2.16 3.19"/><path d="M14.12 14.12a3 3 0 1 1-4.24-4.24"/><line x1="2" y1="2" x2="22" y2="22"/>`)
	IconBolt         = SVGIcon(`<path d="M13 2 3 14h9l-1 8 10-12h-9l1-8z"/>`)
	IconLayers       = SVGIcon(`<path d="m12 3 9 4.5-9 4.5-9-4.5Z"/><path d="m3 12 9 4.5 9-4.5"/><path d="m3 16.5 9 4.5 9-4.5"/>`)
	IconGlobe        = SVGIcon(`<circle cx="12" cy="12" r="9"/><path d="M3.5 12h17"/><path d="M12 3a13.5 13.5 0 0 1 0 18"/><path d="M12 3a13.5 13.5 0 0 0 0 18"/>`)
	IconExternalLink = SVGIcon(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	IconUser         = SVGIcon(`<circle cx="12" cy="8" r="4"/><path d="M5 20a7 7 0 0 1 14 0"/>`)
	IconSwitch       = SVGIcon(`<path d="m17 3 4 4-4 4"/><path d="M3 7h18"/><path d="m7 21-4-4 4-4"/><path d="M21 17H3"/>`)
	IconShield       = SVGIcon(`<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>`)
	IconSplitH       = SVGIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 4v16"/>`)
	IconSplitV       = SVGIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 12h18"/>`)
	IconFocus        = SVGIcon(`<path d="M8 3H5a2 2 0 0 0-2 2v3"/><path d="M16 3h3a2 2 0 0 1 2 2v3"/><path d="M8 21H5a2 2 0 0 1-2-2v-3"/><path d="M16 21h3a2 2 0 0 0 2-2v-3"/>`)
	IconPin          = SVGIcon(`<path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/>`)
	IconMore         = SVGIcon(`<circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/><circle cx="5" cy="12" r="1"/>`)
	IconPalette      = SVGIcon(`<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.926 0 1.648-.746 1.648-1.688 0-.437-.18-.835-.437-1.125-.29-.289-.438-.652-.438-1.125a1.64 1.64 0 0 1 1.668-1.668h1.996c3.051 0 5.555-2.503 5.555-5.554C21.965 6.012 17.461 2 12 2z"/>`)
	IconBroadcast    = SVGIcon(`<circle cx="12" cy="12" r="2"/><path d="M16.24 7.76a6 6 0 0 1 0 8.49"/><path d="M7.76 16.24a6 6 0 0 1 0-8.49"/><path d="M19.07 4.93a10 10 0 0 1 0 14.14"/><path d="M4.93 19.07a10 10 0 0 1 0-14.14"/>`)
	IconTunnel       = SVGIcon(`<path d="M4 12h16"/><path d="m14 6 6 6-6 6"/><path d="M4 7v10"/>`)
	IconMonitor      = SVGIcon(`<path d="M3 12h4l3-7 4 14 3-7h4"/>`)
	IconFile         = SVGIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/>`)
	IconKey          = SVGIcon(`<circle cx="7.5" cy="15.5" r="4.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3"/>`)
	IconLink         = SVGIcon(`<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>`)
	IconFolderPlus   = SVGIcon(`<path d="M12 10v6"/><path d="M9 13h6"/><path d="M3 6a2 2 0 0 1 2-2h4.2l2 2H19a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>`)
	IconArrowUp      = SVGIcon(`<path d="m18 15-6-6-6 6"/>`)
	IconEnv          = SVGIcon(`<rect x="6" y="6" width="12" height="12" rx="2"/><rect x="9" y="9" width="6" height="6" rx="1"/><path d="M9 2v4"/><path d="M15 2v4"/><path d="M9 18v4"/><path d="M15 18v4"/><path d="M2 9h4"/><path d="M2 15h4"/><path d="M18 9h4"/><path d="M18 15h4"/>`)
	IconNetwork      = SVGIcon(`<path d="M5 12.55a11 11 0 0 1 14.08 0"/><path d="M1.42 9a16 16 0 0 1 21.16 0"/><path d="M8.53 16.11a6 6 0 0 1 6.95 0"/><circle cx="12" cy="20" r="1"/>`)
	IconPackage      = SVGIcon(`<path d="m16.5 9.4-9-5.19"/><path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><path d="M3.27 6.96 12 12.01l8.73-5.05"/><path d="M12 22.08V12"/>`)
	IconSliders      = SVGIcon(`<line x1="4" y1="21" x2="4" y2="14"/><line x1="4" y1="10" x2="4" y2="3"/><line x1="12" y1="21" x2="12" y2="12"/><line x1="12" y1="8" x2="12" y2="3"/><line x1="20" y1="21" x2="20" y2="16"/><line x1="20" y1="12" x2="20" y2="3"/><line x1="2" y1="14" x2="6" y2="14"/><line x1="10" y1="8" x2="14" y2="8"/><line x1="18" y1="16" x2="22" y2="16"/>`)
	IconArchive      = SVGIcon(`<rect x="2" y="4" width="20" height="5" rx="1.5"/><path d="M4 9v9a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9"/><path d="M10 13h4"/>`)
	IconBell         = SVGIcon(`<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/>`)
	IconBottomPanel  = SVGIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 14h18"/>`)
	IconMaximize     = SVGIcon(`<path d="M15 3h6v6"/><path d="M9 21H3v-6"/><path d="m21 3-7 7"/><path d="m3 21 7-7"/>`)
	IconDisk         = SVGIcon(`<line x1="22" y1="12" x2="2" y2="12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/><line x1="6" y1="16" x2="6.01" y2="16"/><line x1="10" y1="16" x2="10.01" y2="16"/>`)
	IconTag          = SVGIcon(`<path d="M12 2H2v10l9.29 9.29c.94.94 2.48.94 3.42 0l6.58-6.58c.94-.94.94-2.48 0-3.42L12 2Z"/><path d="M7 7h.01"/>`)
	IconBook         = SVGIcon(`<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/><path d="M8 7h8"/><path d="M8 11h6"/>`)
	IconInfo         = SVGIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`)
	IconFilePlus     = SVGIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M12 18v-6"/><path d="M9 15h6"/>`)
	IconFolderOpen   = SVGIcon(`<path d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"/>`)
	IconMoveUp       = SVGIcon(`<path d="M12 19V5"/><path d="m5 12 7-7 7 7"/>`)
	IconMoveDown     = SVGIcon(`<path d="M12 5v14"/><path d="m19 12-7 7-7-7"/>`)
	IconMoveTop      = SVGIcon(`<path d="M5 4h14"/><path d="M12 20V8"/><path d="m6 14 6-6 6 6"/>`)
	IconMoveBottom   = SVGIcon(`<path d="M5 20h14"/><path d="M12 4v12"/><path d="m6 10 6 6 6-6"/>`)
	IconSave         = SVGIcon(`<path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><path d="M17 21v-8H7v8"/><path d="M7 3v5h8"/>`)
	IconGitBranch    = SVGIcon(`<line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>`)
	IconSortAsc      = SVGIcon(`<path d="M11 5h10"/><path d="M11 9h7"/><path d="M11 13h4"/><path d="m3 17 3 3 3-3"/><path d="M6 18V4"/>`)
	IconSortDesc     = SVGIcon(`<path d="M11 5h4"/><path d="M11 9h7"/><path d="M11 13h10"/><path d="m3 17 3 3 3-3"/><path d="M6 18V4"/>`)
	IconClipboard    = SVGIcon(`<rect x="8" y="2" width="8" height="4" rx="1"/><path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2"/>`)
	IconPause        = SVGIcon(`<rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/>`)
	IconEraser       = SVGIcon(`<path d="m7 21-4.3-4.3c-1-1-1-2.5 0-3.4l9.6-9.6c1-1 2.5-1 3.4 0l5.6 5.6c1 1 1 2.5 0 3.4L13 21"/><path d="M22 21H7"/><path d="m5 11 9 9"/>`)
	IconDriver       = SVGIcon(`<rect x="4" y="5" width="16" height="12" rx="2"/><rect x="8" y="8.5" width="5" height="5" rx="1"/><path d="M16 9h.01"/><path d="M16 13h.01"/><path d="M7 17v3"/><path d="M11 17v3"/><path d="M15 17v3"/>`)
	IconHardware     = SVGIcon(`<rect x="5" y="5" width="14" height="14" rx="2"/><rect x="9" y="9" width="6" height="6" rx="1"/><path d="M9 2v3"/><path d="M15 2v3"/><path d="M9 19v3"/><path d="M15 19v3"/><path d="M2 9h3"/><path d="M2 15h3"/><path d="M19 9h3"/><path d="M19 15h3"/>`)
	IconDisplay      = SVGIcon(`<rect x="2" y="3" width="20" height="14" rx="2"/><path d="M8 21h8"/><path d="M12 17v4"/>`)
	IconBroom        = SVGIcon(`<path d="m19 3-8.5 8.5"/><path d="M8.5 11.5 5 15l4 4 3.5-3.5"/><path d="M5 15c-1.5 1.5-2 3.5-2 6 2.5 0 4.5-.5 6-2"/>`)
	IconClock        = SVGIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`)
	IconImage        = SVGIcon(`<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="m21 15-5-5L5 21"/>`)
	IconCompare      = SVGIcon(`<rect x="3" y="4" width="7.5" height="16" rx="1.5"/><rect x="13.5" y="4" width="7.5" height="16" rx="1.5"/><path d="M6.5 9h1.5"/><path d="M16 9h2"/><path d="M6.5 13h2"/><path d="M16 13h1.5"/>`)
	IconMerge        = SVGIcon(`<circle cx="6" cy="5.5" r="2.2"/><circle cx="18" cy="5.5" r="2.2"/><circle cx="12" cy="18.5" r="2.2"/><path d="M6 7.7v2.3a4 4 0 0 0 4 4h2"/><path d="M18 7.7v2.3a4 4 0 0 1-4 4h-2"/><path d="M12 14v2.3"/>`)
	IconTable        = SVGIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18"/><path d="M3 14.5h18"/><path d="M9.5 4v16"/><path d="M15.5 4v16"/>`)
	IconHex          = SVGIcon(`<path d="M12 2.8 19.5 7v10L12 21.2 4.5 17V7Z"/><path d="M8.5 10h2.5"/><path d="M13 10h2.5"/><path d="M8.5 14h2.5"/><path d="M13 14h2.5"/>`)
	IconAudio        = SVGIcon(`<path d="M9 18V6l11-2v12"/><circle cx="6.5" cy="18" r="2.5"/><circle cx="17.5" cy="16" r="2.5"/>`)
	IconRegistry     = SVGIcon(`<path d="M4 5.5 10.5 3l6.5 2.5v7L10.5 15 4 12.5Z"/><path d="M10.5 8v7"/><path d="M14 14h6"/><path d="M14 18h6"/><path d="M17 11v10"/>`)
	IconScript       = SVGIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8Z"/><path d="M14 2v6h6"/><path d="m9 13 2 2-2 2"/><path d="M13 17h3"/>`)
	IconSnapshot     = SVGIcon(`<path d="M4 7.5A2.5 2.5 0 0 1 6.5 5h2l1.5-2h4l1.5 2h2A2.5 2.5 0 0 1 20 7.5v10A2.5 2.5 0 0 1 17.5 20h-11A2.5 2.5 0 0 1 4 17.5Z"/><circle cx="12" cy="12.5" r="3.2"/>`)
	IconFilter       = SVGIcon(`<path d="M3 5h18l-7 8v6l-4-2v-4Z"/>`)
	IconReport       = SVGIcon(`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8Z"/><path d="M14 2v6h6"/><path d="M8 13h8"/><path d="M8 17h5"/><path d="M8 9h2"/>`)
)

// TrayIconPNG 返回预嵌入的 32x32 抗锯齿托盘图标
func TrayIconPNG() []byte {
	return assets.TrayIconPNG
}

// Clamp01 将浮点数夹紧在 [0, 1] 闭区间
func Clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Clamp01Float32 将单精度浮点数夹紧在 [0, 1] 闭区间
func Clamp01Float32(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
