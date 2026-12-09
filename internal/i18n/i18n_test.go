package i18n

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{
		"fr": French, "FR_fr.UTF-8": French, "fr-CA": French, " en ": English, "en_US.UTF-8": English, "en@euro": English,
		"": "", "C": "", "C.UTF-8": "", "POSIX": "", "de_DE": "", "frr_DE": "", "auto": "", "english": "",
	} {
		if got, ok := Parse(in); got != want || ok != (want != "") {
			t.Errorf("Parse(%q) = %q, %v", in, got, ok)
		}
	}
}

func TestEnglishDatesInASentence(t *testing.T) {
	day := time.Date(2027, time.January, 5, 9, 4, 0, 0, time.UTC)
	for fr, en := range english {
		if !strings.HasPrefix(fr, "02/01") {
			continue
		}
		if got := day.Format(en); strings.Contains(got, "  ") || !strings.Contains(got, "Jan") {
			t.Errorf("%q gives %q", fr, got)
		}
	}
}

func TestDetectPrefersTheVariable(t *testing.T) {
	t.Setenv("MW2GARMIN_LANG", "fr")
	if got := Detect(); got != French {
		t.Errorf("MW2GARMIN_LANG=fr: %s", got)
	}
	t.Setenv("MW2GARMIN_LANG", "en")
	if got := Detect(); got != English {
		t.Errorf("MW2GARMIN_LANG=en: %s", got)
	}
}

func TestMessagesFollowTheLanguage(t *testing.T) {
	t.Cleanup(func() { Set(French) })
	sentinel := Error("fichier tronqué")
	wrapped := func() error { return Errorf("téléchargement interrompu : %w", sentinel) }

	Set(French)
	if T("Annuler") != "Annuler" || sentinel.Error() != "fichier tronqué" || F("Produit %d", 7) != "Produit 7" {
		t.Errorf("French: %q %q", T("Annuler"), sentinel)
	}
	Set(English)
	if Lang() != English || T("Annuler") != "Cancel" || F("Produit %d", 7) != "Product 7" {
		t.Errorf("English: %q %q", T("Annuler"), F("Produit %d", 7))
	}
	// an error created before the language was chosen is read in that language
	if sentinel.Error() != "truncated file" {
		t.Errorf("sentinel: %q", sentinel)
	}
	if err := wrapped(); err.Error() != "download cut short: truncated file" || !errors.Is(err, sentinel) {
		t.Errorf("wrapped: %q", err)
	}
	if got := T("pas dans le catalogue"); got != "pas dans le catalogue" {
		t.Errorf("a text without a translation must be left alone: %q", got)
	}
}

func TestEnglishKeepsTheVerbs(t *testing.T) {
	// a format whose English lost an argument would print %!d(MISSING)
	t.Cleanup(func() { Set(French) })
	Set(English)
	if got := F("Envoyer %d séances vers Garmin Connect (mode %s) ?", 2, "classic"); got != "Send 2 rides to Garmin Connect (classic mode)?" {
		t.Error(got)
	}
	if got := fmt.Sprint(Errorf("%w (HTTP %d)", errors.New("x"), 429)); got != "x (HTTP 429)" {
		t.Error(got)
	}
}
