package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"
)

var stdin = bufio.NewReader(os.Stdin)

// ask reads one line from the terminal. An empty answer returns def.
func ask(ctx context.Context, label, def string) (string, error) {
	if def != "" {
		fmt.Printf("%s [%s] : ", label, def)
	} else {
		fmt.Printf("%s : ", label)
	}
	type answer struct {
		line string
		err  error
	}
	ch := make(chan answer, 1)
	go func() {
		line, err := stdin.ReadString('\n')
		ch <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		fmt.Println()
		return "", errors.New("interrompu")
	case a := <-ch:
		line := strings.TrimSpace(a.line)
		if a.err != nil && line == "" {
			return "", errors.New("aucune saisie possible : lance cette commande dans un terminal")
		}
		if line == "" {
			return def, nil
		}
		return line, nil
	}
}

// askSecret reads a password without echo. It refuses anything but a
// terminal, so a password can only be typed, never piped or scripted.
func askSecret(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("le mot de passe se saisit au clavier : lance cette commande dans un terminal")
	}
	state, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	// Ctrl-C must not leave the terminal with echo switched off.
	interrupt := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(interrupt, os.Interrupt)
	go func() {
		select {
		case <-interrupt:
			term.Restore(fd, state)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	fmt.Print(prompt)
	secret, err := term.ReadPassword(fd)
	close(done)
	signal.Stop(interrupt)
	fmt.Println()
	if err != nil {
		return "", err
	}
	if len(secret) == 0 {
		return "", errors.New("mot de passe vide")
	}
	return string(secret), nil
}
