//go:build !linux && !darwin && !windows

package cpamanager

import (
	"fmt"
	"runtime"
)

func newPlatformServiceManager(_ ServiceSpec) (ServiceManager, error) {
	return nil, fmt.Errorf("托管 CPA 服务仅支持 linux、darwin (macOS) 与 windows，当前系统为 %s", runtime.GOOS)
}
