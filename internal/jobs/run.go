package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"

	"bunk/internal/session"
)

// Options describe a command for Run.
type Options struct {
	Path  string   // the program, as exec.LookPath found it
	Argv  []string // its arguments, Argv[0] first
	Title string   // the job pane's title; "" names it after the command
	// Token is the notify token of the pane the agent runs in; without
	// one no window can show the job.
	Token string
	Root  string   // the job root (Root)
	Env   []string // the command's environment
	// Stdout gets the plain-text copy of the output; Stderr gets Run's
	// own errors once the command runs.
	Stdout, Stderr io.Writer
}

// ErrNoPane means Run made no job, because no bunk-gui window can show
// one here: the caller runs the command directly instead.
var ErrNoPane = errors.New("no job pane")

const (
	// outMax is how far out grows before Run starts it again; the job
	// pane's scrollback keeps what it showed.
	outMax = 64 << 20
	// flushAfter is how long a line that has not ended (a prompt) waits
	// before the agent's copy gets it.
	flushAfter = 300 * time.Millisecond
	// drainFor is how long Run reads output after the command exited,
	// for a process the command left behind that holds its terminal.
	drainFor = 500 * time.Millisecond
	// startCols and startRows size the terminal until the pane sends its
	// size.
	startCols, startRows = 80, 24
)

// Run runs the command on a terminal of its own, shown in a job pane, and
// returns its exit status: the shell's 128+N for a signal. It returns
// ErrNoPane, or why it could not make a job, before it starts anything:
// the caller then runs the command directly.
func Run(o Options) (int, error) {
	if o.Token == "" || o.Root == "" || len(o.Argv) == 0 {
		return 0, ErrNoPane
	}
	if err := Prepare(o.Root); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNoPane, err)
	}
	cwd, _ := os.Getwd()
	title := cleanTitle(o.Title)
	if title == "" {
		title = commandTitle(o.Argv)
	}
	dir, err := create(o.Root, Job{Token: o.Token, Argv: o.Argv, Cwd: cwd, Title: title, PID: os.Getpid(), Started: time.Now()})
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNoPane, err)
	}
	return serve(dir, o), nil
}

// commandTitle names a job after its command: the program's base name
// and its arguments, cut to a badge's length.
func commandTitle(argv []string) string {
	parts := append([]string{filepath.Base(argv[0])}, argv[1:]...)
	return cleanTitle(strings.Join(parts, " "))
}

// create makes a complete job directory for j in root: it fills a hidden
// one and renames it, so a window sees the job once, with every file.
func create(root string, j Job) (string, error) {
	tmp, err := os.MkdirTemp(root, "."+jobPrefix+"*") // mode 0700
	if err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		os.RemoveAll(tmp) //nolint:errcheck // best effort
		return "", err
	}
	data, err := json.Marshal(j)
	if err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, fileJob), data, 0o600); err != nil {
		return fail(err)
	}
	f, err := os.OpenFile(filepath.Join(tmp, fileOut), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if err := syscall.Mkfifo(filepath.Join(tmp, fileIn), 0o600); err != nil {
		return fail(err)
	}
	dir := filepath.Join(root, strings.TrimPrefix(filepath.Base(tmp), "."))
	if err := os.Rename(tmp, dir); err != nil {
		return fail(err)
	}
	return dir, nil
}

// serve runs the command for the job in dir until it ends, and returns its
// exit status.
func serve(dir string, o Options) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintf(o.Stderr, "bunk-gui run: %v\n", err)
		writeExit(dir, 127)
		return 127
	}
	out, err := os.OpenFile(filepath.Join(dir, fileOut), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = out.Close() }()
	cmd := exec.Command(o.Path, o.Argv[1:]...)
	cmd.Args[0] = o.Argv[0]
	cmd.Env = o.Env
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: startCols, Rows: startRows})
	if err != nil {
		return fail(err)
	}
	if p, err := session.Pollable(ptmx); err == nil {
		ptmx = p // so the read deadline after exit works
	}
	defer func() { _ = ptmx.Close() }()

	// The agent stops Run, not the command, which leads a session of its
	// own: pass the signals on to its process group.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		for sig := range sigs {
			syscall.Kill(-cmd.Process.Pid, sig.(syscall.Signal)) //nolint:errcheck // it may be gone
		}
	}()
	defer func() { signal.Stop(sigs); close(sigs) }()

	// Keys and sizes from the pane. Opening the FIFO for reading and
	// writing never blocks and never reads its end.
	if in, err := os.OpenFile(filepath.Join(dir, fileIn), os.O_RDWR, 0); err == nil {
		defer func() { _ = in.Close() }()
		go readFrames(in, func(kind byte, p []byte) { //nolint:errcheck // ends when in closes
			switch kind {
			case frameInput:
				ptmx.Write(p) //nolint:errcheck // the command may have closed its terminal
			case frameSize:
				if cols, rows, w, h, ok := parseSize(p); ok {
					session.Setsize(ptmx, &pty.Winsize{Cols: cols, Rows: rows, X: w, Y: h}) //nolint:errcheck // gone with the command
				}
			}
		})
	}

	started := time.Now()
	exited := make(chan struct{})
	go func() {
		cmd.Wait() //nolint:errcheck // ProcessState holds the status
		close(exited)
		ptmx.SetReadDeadline(time.Now().Add(drainFor)) //nolint:errcheck // blocking master: reads end at EIO
	}()

	text := newPlain(o.Stdout)
	flush := time.AfterFunc(time.Hour, text.Flush)
	flush.Stop()
	buf := make([]byte, 32<<10)
	written := 0
	for {
		n, err := ptmx.Read(buf)
		if n > 0 {
			if written+n > outMax {
				out.Truncate(0) //nolint:errcheck // the pane starts the file again
				written = 0
			}
			out.Write(buf[:n]) //nolint:errcheck // the pane may be gone; the command goes on
			written += n
			text.Write(buf[:n]) //nolint:errcheck // never fails
			flush.Reset(flushAfter)
		}
		if err != nil {
			break // EIO once the terminal has no other end, or the deadline
		}
	}
	<-exited
	flush.Stop()
	text.Close()
	code := exitStatus(cmd.ProcessState)
	writeExit(dir, code)
	leaveToPane(dir, started)
	return code
}

// attachWait is how long after a job starts Run waits for a pane to show
// it, before it takes the directory away itself.
const attachWait = 2 * time.Second

// leaveToPane leaves a finished job's directory to the pane that shows
// it, which removes it once it has shown everything; a job no pane
// attached to by attachWait after it started goes now, with its output.
func leaveToPane(dir string, started time.Time) {
	attached := func() bool {
		_, err := os.Lstat(filepath.Join(dir, fileAttached))
		return err == nil
	}
	if attached() {
		return
	}
	if wait := time.Until(started.Add(attachWait)); wait > 0 {
		time.Sleep(wait)
	}
	if !attached() {
		os.RemoveAll(dir) //nolint:errcheck // best effort; RemoveStale gets it later
	}
}

// exitStatus is a finished process's status as a shell reports it.
func exitStatus(ps *os.ProcessState) int {
	if ps == nil {
		return 1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// writeExit records the command's exit status, all at once.
func writeExit(dir string, code int) {
	tmp := filepath.Join(dir, "."+fileExit)
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf("%d\n", code)), 0o600); err != nil {
		return // the pane closed and took the directory
	}
	os.Rename(tmp, filepath.Join(dir, fileExit)) //nolint:errcheck // as above
}
