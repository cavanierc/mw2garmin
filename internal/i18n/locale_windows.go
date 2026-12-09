package i18n

import "syscall"

// systemLocale names the language Windows displays its interface in.
func systemLocale() string {
	id, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	const langFrench = 0x0c // primary language of the LANGID
	switch {
	case id == 0:
		return ""
	case id&0x3ff == langFrench:
		return French
	}
	return English
}
