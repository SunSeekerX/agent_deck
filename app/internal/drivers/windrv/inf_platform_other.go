//go:build !windows

package windrv

func LoadApplicableInfMetadata(_ string) (InfMetadata, error) {
	return InfMetadata{}, errWindowsOnly
}
