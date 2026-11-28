//go:build !windows && !darwin

package cpamanager

func detectPlatformLocale() string {
	return ""
}
