//go:build !windows

package disklens

import (
	"context"
	"errors"
)

// VHDXCompactPlan 描述 WSL2 虚拟磁盘安全压缩引导命令
type VHDXCompactPlan struct {
	Distro         string
	VHDXPath       string
	OptimizeVHDCmd string
	DiskpartScript string
	FullPowerShell string
}

// ScanWSL 非 Windows 环境下直接走本地并发遍历（用于单测与模拟）
func ScanWSL(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	if target.Path == "" {
		return nil, errors.New("empty path")
	}
	return ScanWindowsWalk(ctx, target, opts)
}

// BuildVHDXCompactPlan 非 Windows 环境返回空计划
func BuildVHDXCompactPlan(v *VHDXSummary) VHDXCompactPlan {
	if v == nil {
		return VHDXCompactPlan{}
	}
	return VHDXCompactPlan{
		Distro:   v.Distro,
		VHDXPath: v.VHDXPath,
	}
}
