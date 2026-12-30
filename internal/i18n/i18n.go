// Package i18n provides lock-free Russian/English UI localization catalogs.
package i18n

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// Lang identifies a supported UI language.
type Lang string

const (
	// LangRU represents Russian (default).
	LangRU Lang = "ru"
	// LangEN represents English.
	LangEN Lang = "en"
)

const (
	langCodeRU int32 = 0
	langCodeEN int32 = 1
)

var active atomic.Int32

// Parse parses a language tag or name into a supported Lang.
func Parse(raw string) (Lang, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ru", "ru-ru", "ru_ru", "russian":
		return LangRU, true
	case "en", "en-us", "en-gb", "en_us", "en_gb", "english":
		return LangEN, true
	default:
		return "", false
	}
}

// Normalize returns LangEN when raw parses as English, otherwise LangRU.
func Normalize(raw string) Lang {
	if l, ok := Parse(raw); ok && l == LangEN {
		return LangEN
	}
	return LangRU
}

// Current returns the currently active language.
func Current() Lang {
	if active.Load() == langCodeEN {
		return LangEN
	}
	return LangRU
}

// Set updates the active language. Unknown values default to LangRU.
func Set(l Lang) {
	if l == LangEN {
		active.Store(langCodeEN)
		return
	}
	active.Store(langCodeRU)
}

// Toggle switches between LangRU and LangEN atomically and returns the new language.
func Toggle() Lang {
	for {
		cur := active.Load()
		next := langCodeEN
		if cur == langCodeEN {
			next = langCodeRU
		}
		if active.CompareAndSwap(cur, next) {
			if next == langCodeEN {
				return LangEN
			}
			return LangRU
		}
	}
}

// T looks up key in the currently active language.
func T(key string) string {
	return For(Current(), key)
}

// Tf formats the localized template for key in the currently active language.
func Tf(key string, args ...any) string {
	return Forf(Current(), key, args...)
}

// For looks up key in l, falling back to Russian, then to key itself.
func For(l Lang, key string) string {
	if l == LangEN {
		if msg, ok := messagesEN[key]; ok {
			return msg
		}
	}
	if msg, ok := messagesRU[key]; ok {
		return msg
	}
	return key
}

// Forf formats the localized template for key in l.
func Forf(l Lang, key string, args ...any) string {
	return fmt.Sprintf(For(l, key), args...)
}

// DisplayName returns the native display name for l.
func DisplayName(l Lang) string {
	if l == LangEN {
		return "English"
	}
	return "Русский"
}
