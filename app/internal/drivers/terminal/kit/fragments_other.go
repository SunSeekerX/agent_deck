//go:build !windows

package termkit

// DiscoverWTFragments 在非 Windows 平台返回空结果。
func DiscoverWTFragments() ([]Profile, map[string]ProfilePatch, []ColorScheme) {
	return nil, nil, nil
}

// DiscoverPowerShellCorePaths 在非 Windows 平台返回空切片。
func DiscoverPowerShellCorePaths() []string {
	return nil
}

// DiscoverVisualStudioProfiles 在非 Windows 平台返回空切片。
func DiscoverVisualStudioProfiles() []Profile {
	return nil
}

// DiscoverOpenSSHProfiles 在非 Windows 平台返回空切片。
func DiscoverOpenSSHProfiles() []Profile {
	return nil
}
