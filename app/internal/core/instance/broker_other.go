//go:build !windows

package instance

import (
	"context"
	"errors"
)

func Acquire(context.Context, string, Launch, bool) (*Broker, bool, error) {
	return nil, false, errors.New("native launch coordination requires Windows")
}
