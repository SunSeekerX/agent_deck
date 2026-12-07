//go:build !windows

package wintweak

import "context"

func dsListDefenderExclusionsPlatform(_ context.Context) DefenderExclusionState {
	return DefenderExclusionState{Supported: false}
}

func dsListStartupRegistryItemsPlatform(_ context.Context) []StartupItem {
	return nil
}

func dsToggleStartupRegistryDirectPlatform(_ StartupItem, _ bool) (bool, error) {
	return false, nil
}
