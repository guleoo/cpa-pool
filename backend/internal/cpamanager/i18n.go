package cpamanager

import (
	"fmt"
	"os"
	"strings"
)

const (
	LangZH = "zh"
	LangEN = "en"
)

// NormalizeLang normalizes a locale or language tag to either LangZH ("zh"), LangEN ("en"),
// or "" when the input is empty or neutral (such as "C" or "POSIX").
func NormalizeLang(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Handle GNU LANGUAGE priority lists like "zh_CN:en_US".
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		for _, part := range strings.Split(s, ":") {
			if lang := NormalizeLang(part); lang != "" {
				return lang
			}
		}
		return ""
	}
	// Strip charset (".UTF-8") and modifier ("@euro").
	if idx := strings.IndexAny(s, ".@"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(s, "_", "-")))
	if s == "" || s == "c" || s == "posix" {
		return ""
	}
	if s == "zh" || strings.HasPrefix(s, "zh-") || strings.Contains(s, "chinese") {
		return LangZH
	}
	return LangEN
}

// DetectSystemLang resolves the CLI language (Simplified Chinese or English) from
// environment variables and OS locale settings.
func DetectSystemLang() string {
	for _, key := range []string{"CPA_POOL_LANG", "LC_ALL", "LC_MESSAGES", "LANG", "LANGUAGE"} {
		if lang := NormalizeLang(os.Getenv(key)); lang != "" {
			return lang
		}
	}
	if lang := NormalizeLang(detectPlatformLocale()); lang != "" {
		return lang
	}
	return LangEN
}

func (m *Manager) lang() string {
	if m != nil && strings.TrimSpace(m.Lang) != "" {
		if l := NormalizeLang(m.Lang); l != "" {
			return l
		}
	}
	return DetectSystemLang()
}

func (m *Manager) isZH() bool {
	return m.lang() == LangZH
}

func (m *Manager) t(zh, en string) string {
	if m.isZH() {
		return zh
	}
	return en
}

func (m *Manager) tf(zh, en string, args ...any) string {
	return fmt.Sprintf(m.t(zh, en), args...)
}
