//go:build !windows

package updater

func validateWindowsPEHeader(string) error { return nil }

// ReadPEFileVersionMajor 在非 Windows 平台返回未嵌入状态。
func ReadPEFileVersionMajor(string) (int, bool) { return 0, false }

// VerifyExtractedBinaryVersion 在非 Windows 平台为无操作。
func VerifyExtractedBinaryVersion(string, string) error { return nil }
