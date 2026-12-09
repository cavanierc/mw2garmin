//go:build !gui

package main

import "mw2garmin/internal/i18n"

const hasGUI = false

func runGUI() error {
	return i18n.Error("cette version n'a pas de fenêtre : utilise mw2garmin-gui (make gui, ou mw2garmin-gui.exe sous Windows)")
}
