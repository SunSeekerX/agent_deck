//go:build !windows

package registry

import (
	"context"
	"errors"
)

func delegatePath(string) string            { return "" }
func validDelegatePath(string, string) bool { return false }

func runDelegation(context.Context, *cliDialog, string, []string) (string, error) {
	return "", errors.New("delegation requires Windows")
}
