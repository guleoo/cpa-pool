//go:build windows

package cpamanager

import "golang.org/x/sys/windows"

var (
	kernel32DLL             = windows.NewLazySystemDLL("kernel32.dll")
	procGetUserDefaultUILng = kernel32DLL.NewProc("GetUserDefaultUILanguage")
)

// detectPlatformLocale inspects the Windows user UI language via GetUserDefaultUILanguage.
// Primary language ID 0x04 corresponds to LANG_CHINESE.
func detectPlatformLocale() string {
	if err := procGetUserDefaultUILng.Find(); err != nil {
		return ""
	}
	r1, _, _ := procGetUserDefaultUILng.Call()
	primaryLangID := uint16(r1) & 0x3ff
	if primaryLangID == 0x04 {
		return LangZH
	}
	if primaryLangID != 0 {
		return LangEN
	}
	return ""
}
