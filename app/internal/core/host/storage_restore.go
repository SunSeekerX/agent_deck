package host

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/storage"
)

// BackupRestoreParams holds the narrow callbacks needed to safely quiesce, close, restore, and reopen a Hub.
type BackupRestoreParams struct {
	Layout       appcfg.DataLayout
	CurrentHub   *storage.Hub
	CurrentCfg   appcfg.Config
	AppVersion   string
	BackupDir    string
	BackupID     string
	SaveCoord    *SaveCoordinator
	Registry     *FeatureRegistry
	CancelTasks  func()
	OnHubClosing func(appcfg.DataLayout)
	OnHubOpened  func(appcfg.DataLayout, *storage.Hub)
	SetHub       func(*storage.Hub)
	ApplyConfig  func(appcfg.Config)
}

// ExecuteBackupRestore verifies the target backup, captures a pre-restore snapshot,
// quiesces all StorageLifecycleHook modules, closes the active Hub, applies the backup files,
// reopens the Hub, reloads config, and notifies modules to reattach cleanly.
func ExecuteBackupRestore(p BackupRestoreParams) error {
	if strings.TrimSpace(p.Layout.Root) == "" {
		return fmt.Errorf("storage layout is not initialized")
	}
	if _, err := storage.VerifyBackup(p.BackupDir); err != nil {
		return err
	}
	if p.CurrentHub != nil {
		if _, err := p.CurrentHub.CreateBackupPreserving("pre_restore_"+p.BackupID, p.BackupDir); err != nil {
			return fmt.Errorf("pre-restore backup failed: %w", err)
		}
	}
	if p.CancelTasks != nil {
		p.CancelTasks()
	}
	if p.SaveCoord != nil {
		if err := p.SaveCoord.FlushAll(); err != nil {
			return fmt.Errorf("flush pending saves before restore: %w", err)
		}
	}
	if p.Registry != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		beforeErr := p.Registry.BeforeStorageRestoreAll(ctx)
		cancel()
		if beforeErr != nil {
			p.Registry.AfterStorageRestoreAll(p.CurrentHub)
			return beforeErr
		}
	}
	if p.CurrentHub != nil {
		if p.CurrentHub.Search != nil {
			if err := p.CurrentHub.Search.InvalidateSessionsMirror(); err != nil {
				if p.Registry != nil {
					p.Registry.AfterStorageRestoreAll(p.CurrentHub)
				}
				return fmt.Errorf("invalidate session mirror before restore: %w", err)
			}
		}
		if p.OnHubClosing != nil {
			p.OnHubClosing(p.Layout)
		}
		_ = p.CurrentHub.Close()
		if p.SetHub != nil {
			p.SetHub(nil)
		}
	}
	restoreErr := storage.RestoreBackupToLayout(p.Layout, p.BackupDir)
	hubCfg, cfgErr := p.CurrentCfg, error(nil)
	if strings.TrimSpace(p.Layout.ConfigFile) != "" {
		var res appcfg.LoadResult
		if res, cfgErr = appcfg.Load(p.Layout.ConfigFile); cfgErr == nil {
			res.Config.Normalize()
			hubCfg = res.Config
		}
	}
	newHub, reopenErr := storage.OpenHub(p.Layout, storage.HubOptions{
		AppVersion:          p.AppVersion,
		HotCacheMB:          hubCfg.Storage.HotCacheMB,
		MaxBackups:          hubCfg.Storage.MaxBackups,
		EnableZvec:          hubCfg.Storage.EnableZvec,
		BackupBeforeUpgrade: hubCfg.Updater.BackupBeforeUpgrade,
	})
	var activeHub *storage.Hub
	if reopenErr == nil && newHub != nil {
		activeHub = newHub
		if p.SetHub != nil {
			p.SetHub(newHub)
		}
		if p.OnHubOpened != nil {
			p.OnHubOpened(p.Layout, newHub)
		}
	}
	if restoreErr == nil && cfgErr == nil && p.ApplyConfig != nil {
		p.ApplyConfig(hubCfg)
	}
	if p.Registry != nil {
		p.Registry.AfterStorageRestoreAll(activeHub)
	}
	return errors.Join(restoreErr, reopenErr, cfgErr)
}
