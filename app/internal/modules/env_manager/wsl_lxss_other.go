//go:build !windows

package envmgr

import "context"

func listWSLDistroRuntimeOS(_ context.Context) ([]WSLDistroRuntime, error) {
	return nil, nil
}
