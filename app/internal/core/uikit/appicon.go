package uikit

import (
	"agent_deck/assets"
	"agent_deck/internal/kit/appicon"
)

// RenderAppIconPNG 使用 4x 超采样绘制 AgentDeck 极简 Nexus 几何中枢应用图标
func RenderAppIconPNG(size int) []byte {
	return appicon.RenderAppIconPNG(size)
}

// RenderDevAppIconPNG 使用 4x 超采样绘制带醒目 DEV 徽章角标的开发版应用图标
func RenderDevAppIconPNG(size int) []byte {
	return appicon.RenderDevAppIconPNG(size)
}

// AppIconPNG 返回预嵌入的 256x256 高清窗口与任务栏图标
func AppIconPNG() []byte {
	return assets.AppIconPNG
}

// DevAppIconPNG 返回带 DEV 角标的 256x256 开发版窗口与任务栏图标
func DevAppIconPNG() []byte {
	if len(assets.DevAppIconPNG) > 0 {
		return assets.DevAppIconPNG
	}
	return assets.AppIconPNG
}

// DevTrayIconPNG 返回带 DEV 角标的 32x32 开发版系统托盘图标
func DevTrayIconPNG() []byte {
	if len(assets.DevTrayIconPNG) > 0 {
		return assets.DevTrayIconPNG
	}
	return assets.TrayIconPNG
}
