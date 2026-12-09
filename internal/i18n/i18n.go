// Package i18n gives the tool's messages in French or in English. The French
// text written in the code is the key: T returns its English version from the
// catalog when English is the current language.
package i18n

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

const (
	French  = "fr"
	English = "en"
)

var inEnglish atomic.Bool // French until Set says otherwise

// Set chooses the language of every message produced from now on.
func Set(lang string) { inEnglish.Store(lang == English) }

func Lang() string {
	if inEnglish.Load() {
		return English
	}
	return French
}

// Parse recognises French or English in a language name or in a locale such
// as fr_FR.UTF-8. Anything else is not ok.
func Parse(s string) (lang string, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexAny(s, "_-.@"); i >= 0 {
		s = s[:i]
	}
	switch s {
	case French, English:
		return s, true
	}
	return "", false
}

// Detect returns the language asked for with MW2GARMIN_LANG, else the one of
// the system, else English.
func Detect() string {
	if lang, ok := Parse(os.Getenv("MW2GARMIN_LANG")); ok {
		return lang
	}
	if lang, ok := Parse(systemLocale()); ok {
		return lang
	}
	return English
}

// T translates a message written in French.
func T(fr string) string {
	if inEnglish.Load() {
		if en, ok := english[fr]; ok {
			return en
		}
	}
	return fr
}

// F is fmt.Sprintf with a French format.
func F(fr string, args ...any) string {
	if false {
		_ = fmt.Sprintf(fr, args...) // lets go vet check the callers' formats
	}
	return fmt.Sprintf(T(fr), args...)
}

// Printf is fmt.Printf with a French format.
func Printf(fr string, args ...any) {
	if false {
		_ = fmt.Sprintf(fr, args...)
	}
	fmt.Printf(T(fr), args...)
}

// Errorf is fmt.Errorf with a French format.
func Errorf(fr string, args ...any) error {
	if false {
		_ = fmt.Errorf(fr, args...)
	}
	return fmt.Errorf(T(fr), args...)
}

// Error is an error whose French text is translated when it is read, so that
// package-level errors follow the language chosen at start-up.
func Error(fr string) error { return message(fr) }

type message string

func (m message) Error() string { return T(string(m)) }

// Translations returns the catalog, for the test that checks it against the code.
func Translations() map[string]string { return english }
