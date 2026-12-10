package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"github.com/creack/pty"
)

// StartPTY starts cmd on a new PTY of size ws, as pty.StartWithSize does:
// cmd leads a new session whose controlling terminal is the PTY, which is
// its standard input, output and error unless cmd sets them. It returns
// the master. The kernel refuses (EPERM) a controlling terminal that
// belongs to another session, so a start that fails with EPERM says which
// session the new terminal belongs to.
func StartPTY(cmd *exec.Cmd, ws *pty.Winsize) (*os.File, error) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tty.Close() }() // the child has its own copy
	if err := Setsize(ptmx, ws); err != nil {
		_ = ptmx.Close()
		return nil, err
	}
	if cmd.Stdin == nil {
		cmd.Stdin = tty
	}
	if cmd.Stdout == nil {
		cmd.Stdout = tty
	}
	if cmd.Stderr == nil {
		cmd.Stderr = tty
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid, cmd.SysProcAttr.Setctty = true, true
	if err := cmd.Start(); err != nil {
		if errors.Is(err, syscall.EPERM) {
			if owner := ttySession(ptmx); owner != "" {
				err = fmt.Errorf("%w; its terminal %s %s", err, tty.Name(), owner)
			}
		}
		_ = ptmx.Close()
		return nil, err
	}
	return ptmx, nil
}

// Setsize sets the window size of the PTY master f, as pty.Setsize does,
// and the child gets SIGWINCH when it changed. pty.Setsize reads the
// descriptor with Fd, which does not hold it: when ReadLoop closes the PTY
// at the same time (the child exited), the ioctl races with Close and can
// reach another file that reused the number. SyscallConn's Control holds
// the descriptor for the call, or fails once f is closed.
func Setsize(f *os.File, ws *pty.Winsize) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return fmt.Errorf("pty setsize: %w", err)
	}
	var errno syscall.Errno
	err = rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(ws)))
	})
	if err != nil {
		return fmt.Errorf("pty setsize: %w", err)
	}
	if errno != 0 {
		return fmt.Errorf("pty setsize: %w", errno)
	}
	return nil
}
