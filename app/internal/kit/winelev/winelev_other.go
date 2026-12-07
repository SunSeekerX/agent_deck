//go:build !windows

package winelev

import "context"

func IsElevated() bool {
	return false
}

func HandleInternal(_ []string) (bool, int) {
	return false, 0
}

func executeElevated(_ context.Context, _ Request) (Response, error) {
	return Response{}, ErrUnsupportedOS
}

func CreateSystemRestorePoint(_ context.Context, _ string) error {
	return ErrUnsupportedOS
}

func CreateSystemRestorePointLocal(_ string) error {
	return ErrUnsupportedOS
}
