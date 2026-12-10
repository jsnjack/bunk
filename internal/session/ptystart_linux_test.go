package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/creack/pty"
)

// startSleep starts sleep with cmd's settings and ends it when the test
// does.
func startSleep(t *testing.T, cmd *exec.Cmd, start func() error) {
	t.Helper()
	if err := start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
}

// TestStartPTYControllingTerminal: the child leads a session of its own,
// whose controlling terminal is the new PTY.
func TestStartPTYControllingTerminal(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	var ptmx *os.File
	startSleep(t, cmd, func() (err error) {
		ptmx, err = StartPTY(cmd, &pty.Winsize{Cols: 80, Rows: 24})
		return err
	})
	defer func() { _ = ptmx.Close() }()
	want := fmt.Sprintf("belongs to session %d (sleep)", cmd.Process.Pid)
	if got := ttySession(ptmx); got != want {
		t.Errorf("ttySession = %q, want %q", got, want)
	}
	ws, err := pty.GetsizeFull(ptmx)
	if err != nil || ws.Cols != 80 || ws.Rows != 24 {
		t.Errorf("size %+v, %v; want 80x24", ws, err)
	}
}

// TestStartPTYTerminalTaken: the kernel refuses a child a controlling
// terminal that belongs to another session (EPERM), and the error says
// which session its own terminal belongs to. Here the child's standard
// input is a terminal another session holds.
func TestStartPTYTerminalTaken(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may take a terminal from another session")
	}
	m, s, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close(); _ = s.Close() }()
	holder := exec.Command("sleep", "30")
	holder.Stdin, holder.Stdout, holder.Stderr = s, s, s
	holder.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	startSleep(t, holder, holder.Start)
	if got, want := ttySession(m), fmt.Sprintf("belongs to session %d (sleep)", holder.Process.Pid); got != want {
		t.Errorf("holder's terminal: ttySession = %q, want %q", got, want)
	}

	cmd := exec.Command("true")
	cmd.Stdin = s
	ptmx, err := StartPTY(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err == nil {
		_ = cmd.Wait()
		_ = ptmx.Close()
		t.Fatal("started on a terminal another session holds")
	}
	if !errors.Is(err, syscall.EPERM) || !strings.Contains(err.Error(), "; its terminal /dev/pts/") ||
		!strings.HasSuffix(err.Error(), " belongs to no session") {
		t.Errorf("error %q: want EPERM and its terminal's session", err)
	}
}
