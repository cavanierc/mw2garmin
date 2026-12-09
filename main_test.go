package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mw2garmin/internal/i18n"
	"mw2garmin/internal/store"
)

func TestLanguageChoice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MW2GARMIN_HOME", home)
	save := func(json string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, store.FileConfig), []byte(json), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save(`{"language":"fr"}`)
	for env, want := range map[string]string{"en": i18n.English, "fr_FR.UTF-8": i18n.French} {
		t.Setenv("MW2GARMIN_LANG", env)
		if got := language(); got != want {
			t.Errorf("MW2GARMIN_LANG=%s: %s", env, got)
		}
	}
	save(`{"language":"en"}`)
	for _, env := range []string{"de", "C", "auto"} { // not a choice: the saved preference stays
		t.Setenv("MW2GARMIN_LANG", env)
		if got := language(); got != i18n.English {
			t.Errorf("MW2GARMIN_LANG=%s must leave the saved preference: %s", env, got)
		}
	}
	save(`{"language":"fr"}`)
	t.Setenv("MW2GARMIN_LANG", "")
	if got := language(); got != i18n.French {
		t.Errorf("saved preference fr: %s", got)
	}
	save(`{"language":"en"}`)
	if got := language(); got != i18n.English {
		t.Errorf("saved preference en: %s", got)
	}
	save(`{"upload_mode":"classic"}`) // no preference: the system decides
	if got := language(); got != i18n.French && got != i18n.English {
		t.Errorf("system language: %q", got)
	}
}

func TestConfigLang(t *testing.T) {
	t.Setenv("MW2GARMIN_HOME", t.TempDir())
	t.Setenv("MW2GARMIN_LANG", "")
	t.Cleanup(func() { i18n.Set(i18n.French) })
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	a := &app{ctx: context.Background(), store: st}
	a.cfg.UploadMode = "classic"
	for _, c := range []struct{ arg, saved string }{{"en", "en"}, {"fr", "fr"}, {"auto", ""}} {
		if err := a.config([]string{"lang", c.arg}); err != nil {
			t.Fatalf("config lang %s: %v", c.arg, err)
		}
		var got config
		if _, err := st.ReadJSON(store.FileConfig, &got); err != nil || got.Language != c.saved || got.UploadMode != "classic" {
			t.Errorf("config lang %s saved %+v (%v)", c.arg, got, err)
		}
		if c.saved != "" && i18n.Lang() != c.saved {
			t.Errorf("config lang %s: messages are in %s", c.arg, i18n.Lang())
		}
	}
	if err := a.config([]string{"lang", "de"}); err == nil {
		t.Error("an unknown language must be refused")
	}
}

func TestLongTextsInBothLanguages(t *testing.T) {
	t.Cleanup(func() { i18n.Set(i18n.French) })
	i18n.Set(i18n.French)
	fr, frHelp, frKm := usage(), blockedHelp(), decimal(5.32)
	i18n.Set(i18n.English)
	en, enHelp, enKm := usage(), blockedHelp(), decimal(5.32)
	if !strings.Contains(fr, "mw2garmin "+version+" : envoie") || !strings.Contains(en, "mw2garmin "+version+": sends") {
		t.Errorf("usage:\n%s\n%s", fr[:60], en[:60])
	}
	// the two texts must describe the same commands, in the same order
	grouped := map[string]bool{"login": true, "logout": true, "device": true, "config": true}
	commands := func(s string) (out []string) {
		for _, line := range strings.Split(s, "\n") {
			f := strings.Fields(line)
			switch {
			case len(f) > 1 && strings.HasPrefix(f[0], "mw2garmin") && !strings.HasSuffix(f[1], ":") && f[1] != version:
				name := f[1]
				if grouped[name] && len(f) > 2 {
					name += " " + f[2]
					if len(f) > 3 && strings.HasPrefix(f[3], "--") {
						name += " " + f[3]
					}
				}
				out = append(out, name)
			case len(f) > 0 && strings.HasPrefix(f[0], "--"):
				out = append(out, f[0])
			}
		}
		return out
	}
	a, b := commands(fr), commands(en)
	if strings.Join(a, "\n") != strings.Join(b, "\n") {
		t.Errorf("usage does not list the same commands:\n  fr: %q\n  en: %q", a, b)
	}
	for _, want := range []string{
		"login mywhoosh", "login garmin", "login garmin --ticket", "logout mywhoosh|garmin|all", "sync", "--dry-run", "--retry",
		"list", "rename", "status", "device show", "device detect", "device import", "device set --product", "config mode", "config lang",
		"inspect", "update", "version", "gui",
	} {
		if !slices.Contains(a, want) {
			t.Errorf("usage does not mention %q: %q", want, a)
		}
	}
	if frHelp == enHelp || !strings.Contains(enHelp, "--ticket") || frKm != "5,3" || enKm != "5.3" {
		t.Errorf("help or decimal: %q %q", frKm, enKm)
	}
}
