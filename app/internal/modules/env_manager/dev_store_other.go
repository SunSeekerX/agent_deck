//go:build !windows

package envmgr

func scanInstalledSoftwareRegistry() []regAppMatch {
	return nil
}
