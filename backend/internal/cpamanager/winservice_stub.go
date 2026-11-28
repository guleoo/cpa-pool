//go:build !windows

package cpamanager

import (
	"context"
	"errors"
)

func RunWindowsService(_ context.Context, _ string) error {
	return errors.New("_winservice is only supported on Windows")
}

func RunWindowsServiceForSpec(_ ServiceSpec) error {
	return errors.New("_winservice is only supported on Windows")
}
