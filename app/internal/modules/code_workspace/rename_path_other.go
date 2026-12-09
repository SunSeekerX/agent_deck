//go:build !windows && !linux

package codews

func RenamePathNoReplace(src, dst string) error {
	return ErrRenameRequiresCopy
}
