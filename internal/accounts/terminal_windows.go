package accounts

import (
	"errors"
	"os"
	"os/exec"
)

// startOnTerminal: a sign-in on a terminal is for Linux and macOS.
func startOnTerminal(*exec.Cmd, uint16, uint16) (*os.File, *os.File, error) {
	return nil, nil, errors.New("a sign-in on a terminal needs Linux or macOS")
}
