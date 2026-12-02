//go:build !windows

package accounts

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
)

// startOnTerminal starts cmd on a new pseudo terminal of size cols x rows,
// as its session's controlling terminal, and answers both ends. The caller
// keeps the terminal's own end (tty) open until it has read what the
// process printed last: with no process holding it any more, Linux may
// answer a read of the other end with EIO before the last lines reach it.
func startOnTerminal(cmd *exec.Cmd, cols, rows uint16) (ptmx, tty *os.File, err error) {
	ptmx, tty, err = pty.Open()
	if err != nil {
		return nil, nil, err
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: cols, Rows: rows}); err != nil {
		_ = ptmx.Close()
		_ = tty.Close()
		return nil, nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		_ = ptmx.Close()
		_ = tty.Close()
		return nil, nil, err
	}
	return ptmx, tty, nil
}
