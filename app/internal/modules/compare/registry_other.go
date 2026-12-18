//go:build !windows

package compare

import "fmt"

func readLiveRegistryTree(rawPath string, _ int) (RegistrySnapshot, error) {
	return RegistrySnapshot{}, fmt.Errorf("live Windows registry inspection is only supported on Windows (%s)", rawPath)
}
