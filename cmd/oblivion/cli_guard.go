// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789-_@#%+*="

func isTerminalFile(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd()))
}

// confirmDanger gates destructive break-glass CLI operations. In a TTY it
// requires typing expectToken; in non-interactive runs it fails closed unless
// --yes was passed.
func confirmDanger(in io.Reader, errw io.Writer, isTTY bool, warning, expectToken string, yes bool) error {
	if yes {
		return nil
	}
	if !isTTY {
		return errors.New("refusing destructive action without --yes in non-interactive mode")
	}
	fmt.Fprintf(errw, "WARNING: %s\nType %q to confirm: ", warning, expectToken)
	line, err := bufio.NewReader(io.LimitReader(in, 256)).ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return errors.New("confirmation aborted")
	}
	if strings.TrimRight(line, "\r\n") != expectToken {
		return errors.New("confirmation did not match; aborted")
	}
	return nil
}

// readPasswordInteractive reads a password twice without echo in a TTY, or
// reads a single line from stdin when piped.
func readPasswordInteractive(in *os.File, errw io.Writer, login string) (string, error) {
	if isTerminalFile(in) {
		fd := int(in.Fd())
		fmt.Fprintf(errw, "Password for %s: ", login)
		p1, err := term.ReadPassword(fd)
		fmt.Fprintln(errw)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(errw, "Repeat password: ")
		p2, err := term.ReadPassword(fd)
		fmt.Fprintln(errw)
		if err != nil {
			return "", err
		}
		if string(p1) != string(p2) {
			return "", errors.New("passwords did not match")
		}
		return string(p1), nil
	}
	line, err := bufio.NewReader(io.LimitReader(in, 1024)).ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", errors.New("no password on standard input")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// generatePassword returns a 20-character printable ASCII password using
// rejection sampling on crypto/rand so there is no modulo bias.
func generatePassword() (string, error) {
	const length = 20
	maxByte := byte(256 - (256 % len(passwordAlphabet)))
	out := make([]byte, 0, length)
	var buf [32]byte
	for len(out) < length {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b >= maxByte {
				continue
			}
			out = append(out, passwordAlphabet[int(b)%len(passwordAlphabet)])
			if len(out) == length {
				break
			}
		}
	}
	return string(out), nil
}

func logBreakGlass(errw io.Writer, action, target string) {
	fmt.Fprintf(errw, "level=WARN msg=\"cli break-glass action\" action=%s target=%s\n", action, target)
}

// extractFlag strips every occurrence of flag from args and reports whether it was present.
func extractFlag(args []string, flag string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		if a == flag {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}
