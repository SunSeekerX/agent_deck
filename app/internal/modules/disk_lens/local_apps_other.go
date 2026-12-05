//go:build !windows

package disklens

// LocalApp 描述本机已安装软件元信息（非 Windows 占位结构）
type LocalApp struct {
	KeyName         string
	DisplayName     string
	Publisher       string
	InstallLocation string
	DisplayIcon     string
	ExePath         string
}

// LocalAppIndex 非 Windows 平台轻量占位索引
type LocalAppIndex struct {
	Apps      []LocalApp
	Populated bool
}

// BuildLocalAppIndex 非 Windows 平台返回未填充索引（避免单测误标残留）
func BuildLocalAppIndex() *LocalAppIndex {
	return &LocalAppIndex{}
}

// MatchFolder 非 Windows 平台默认不关联本机注册表
func (idx *LocalAppIndex) MatchFolder(fullPath, folderName string) (LocalApp, bool) {
	return LocalApp{}, false
}

// MatchInstallDirFast 非 Windows 平台占位
func (idx *LocalAppIndex) MatchInstallDirFast(normLowerPath string) (LocalApp, bool) {
	return LocalApp{}, false
}

// MatchContainerChildFast 非 Windows 平台占位
func (idx *LocalAppIndex) MatchContainerChildFast(folderNameLower string) (LocalApp, bool) {
	return LocalApp{}, false
}

// IsAppInstalled 非 Windows 平台默认视为已安装（测试可手动设置 Populated=true 模拟未安装）
func (idx *LocalAppIndex) IsAppInstalled(detectKeys, detectExes []string) (bool, string) {
	if idx != nil && idx.Populated {
		return false, ""
	}
	return true, ""
}
