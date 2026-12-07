package ui

import (
	"context"

	syncmgr "agent_deck/internal/modules/mcp_sync"
)

func (ctrl *Controller) cleanupSkillSnapshot(snap *syncmgr.StagedSkillSnapshot) {
	if snap == nil {
		return
	}
	if ctrl.securityClosed.Load() {
		snap.Cleanup()
		return
	}
	ctrl.skillCleanupWG.Add(1)
	go func() {
		defer ctrl.skillCleanupWG.Done()
		snap.Cleanup()
	}()
}

func (ctrl *Controller) releasePendingSkillSnapshot() {
	if ctrl.secUI == nil {
		return
	}
	snap := ctrl.secUI.PendingSkillSnapshot
	ctrl.secUI.PendingSkillSnapshot = nil
	ctrl.cleanupSkillSnapshot(snap)
}

func (ctrl *Controller) stopSkillStaging(ctx context.Context) error {
	ctrl.skillStageRunner.Cancel()
	if ctrl.secUI != nil {
		ctrl.secUI.SkillDistributeBusy = false
	}
	var err error
	if done := ctrl.skillStageDone; done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	ctrl.skillStageMu.Lock()
	snap := ctrl.skillStageReady
	ctrl.skillStageReady = nil
	ctrl.skillStageMu.Unlock()
	ctrl.cleanupSkillSnapshot(snap)
	ctrl.releasePendingSkillSnapshot()
	cleaned := make(chan struct{})
	go func() { ctrl.skillCleanupWG.Wait(); close(cleaned) }()
	select {
	case <-cleaned:
	case <-ctx.Done():
		err = ctx.Err()
	}
	return err
}
