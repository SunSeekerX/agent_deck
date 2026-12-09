//go:build !windows

package codews

import "context"

func searchFolderContentWSL(
	_ context.Context,
	_ int,
	_ WorkspaceFolder,
	_ ContentSearchOptions,
	_ *contentLineMatcher,
	_ map[string]bool,
	_ []contentSearchExcludePattern,
	_ int,
	_ int64,
) ([]indexedContentHit, int, bool, bool) {
	return nil, 0, false, false
}

func collectWorkspaceFilesWSL(_ context.Context, _ WorkspaceFolder, _ int) ([]FileSearchHit, bool) {
	return nil, false
}
