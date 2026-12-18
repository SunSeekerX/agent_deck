package wintweak

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

var rollbackBackendFactory = NewPlatformBackend

func init() {
	appcfg.RegisterRollbackTarget("win11_tweak", SnapshotBucketTargetPath, RollbackKindWinTweak)
	// 将 Windows 调优快照回退处理器注册到 AgentDeck 通用「更新记录」引擎，
	// 使用户在全局「更新记录」页点击一键回退时也能完整还原注册表与系统服务状态。
	appcfg.RegisterRollbackHandler(RollbackKindWinTweak, func(snapDir, agentID string, entry appcfg.RollbackFileEntry, maxKeep int) (appcfg.RollbackFileEntry, error) {
		svc := NewService(rollbackBackendFactory(), snapDir, "", maxKeep)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		sys, _, _, _ := svc.backend.ProbeSystem(ctx)
		res, err := svc.RollbackFromSnapshot(ctx, sys, entry.SnapshotPath)
		if err != nil {
			return appcfg.RollbackFileEntry{}, err
		}
		return appcfg.RollbackFileEntry{
			TargetPath:    SnapshotBucketTargetPath,
			SnapshotPath:  res.SnapshotPath,
			ExistedBefore: res.SnapshotPath != "",
			Kind:          RollbackKindWinTweak,
		}, nil
	})
}

// saveWinTweakSnapshot 将调优前状态序列化为 JSON 快照，自动落盘并固化永久 baseline
func saveWinTweakSnapshot(snapDir string, payload SnapshotPayload, maxKeep int) (appcfg.SnapshotMeta, error) {
	if strings.TrimSpace(snapDir) == "" {
		// 无持久化快照目录（如纯内存测试）时跳过磁盘落盘
		return appcfg.SnapshotMeta{}, nil
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return appcfg.SnapshotMeta{}, i18n.NewError("t_wintweak_err_snapshot_marshal", "序列化调优快照失败", nil, err)
	}
	return appcfg.CreateRawSnapshotBytes(snapDir, "win11_tweak", SnapshotBucketTargetPath, ".json", raw, maxKeep)
}
