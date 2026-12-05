//go:build !gui

package main

import "errors"

const hasGUI = false

func runGUI() error {
	return errors.New("cette version n'a pas de fenêtre : utilise mw2garmin-gui (make gui, ou mw2garmin-gui.exe sous Windows)")
}
