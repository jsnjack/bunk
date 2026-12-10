package jobs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Attach shows the job in dir on tty, the job pane's terminal, until the
// job ends, and returns its exit status. It sends the pane's keys and
// size to the command through the job's FIFO. A job whose Run ended
// without a status returns 1, as one that is not a job does.
func Attach(root, dir string, tty *os.File) int {
	j, err := Open(root, dir)
	if err != nil {
		_, _ = fmt.Fprintf(tty, "bunk-gui job-attach: %v\r\n", err)
		return 1
	}
	// Run leaves the directory to this pane from now on.
	if f, err := os.OpenFile(filepath.Join(dir, fileAttached), os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_ = f.Close()
	}
	fd := int(tty.Fd())
	if old, err := term.MakeRaw(fd); err == nil {
		defer term.Restore(fd, old) //nolint:errcheck // the pane is closing
	}
	if in, err := os.OpenFile(filepath.Join(dir, fileIn), os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
		// Without a reader (Run is gone) the open fails, and keys go nowhere.
		defer func() { _ = in.Close() }()
		forwardInput(fd, tty, in)
	}
	screen := &lastByte{w: tty}
	code, ok := follow(dir, j, screen)
	// The last line goes below the output, with the cursor hidden: the
	// pane takes no more input.
	end := "\x1b[0m\x1b[?25l"
	if screen.last != '\n' {
		end = "\r\n" + end
	}
	if !ok {
		_, _ = fmt.Fprintf(tty, "%s\x1b[2m✕ the job ended without an exit status\x1b[0m", end)
		return 1
	}
	took := FormatTook(time.Since(j.Started))
	if code == 0 {
		_, _ = fmt.Fprintf(tty, "%s\x1b[2m✓ done in %s\x1b[0m", end, took)
	} else {
		_, _ = fmt.Fprintf(tty, "%s\x1b[2m✕ exit %d after %s\x1b[0m", end, code, took)
	}
	Remove(root, dir)
	return code
}

// lastByte is a writer that remembers the last byte written through it.
type lastByte struct {
	w    io.Writer
	last byte
}

func (l *lastByte) Write(p []byte) (int, error) {
	if len(p) > 0 {
		l.last = p[len(p)-1]
	}
	return l.w.Write(p)
}

// forwardInput sends the pane's size now and after each SIGWINCH, and
// its keys as they come, to in.
func forwardInput(fd int, tty, in *os.File) {
	sendSize := func() {
		if ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err == nil {
			writeFrame(in, frameSize, sizeFrame(ws.Col, ws.Row, ws.Xpixel, ws.Ypixel)) //nolint:errcheck // Run is gone
		}
	}
	sendSize()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	go func() {
		for range winch {
			sendSize()
		}
	}()
	go func() {
		buf := make([]byte, framePayload)
		for {
			n, err := tty.Read(buf)
			if n > 0 && writeFrame(in, frameInput, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
}

// follow copies the job's output to w as it grows, until the job has
// ended and all of it is copied. ok is false when Run ended without
// recording a status.
func follow(dir string, j Job, w io.Writer) (code int, ok bool) {
	out, err := os.Open(filepath.Join(dir, fileOut))
	if err != nil {
		return 0, false
	}
	defer func() { _ = out.Close() }()
	notify := newWatch(dir)
	defer notify.close()
	buf := make([]byte, 32<<10)
	var off int64
	drain := func() {
		for {
			n, err := out.Read(buf)
			if n > 0 {
				w.Write(buf[:n]) //nolint:errcheck // the pane is closing
				off += int64(n)
			}
			if err != nil || n == 0 {
				return
			}
		}
	}
	for {
		drain()
		// All output came before the status: read what is left once more.
		if code, ok := readExit(dir); ok {
			drain()
			return code, true
		}
		if fi, err := out.Stat(); err == nil && fi.Size() < off {
			out.Seek(0, io.SeekStart) //nolint:errcheck // Run started the file again
			off = 0
			continue
		}
		if syscall.Kill(j.PID, 0) == syscall.ESRCH {
			drain()
			code, ok := readExit(dir)
			return code, ok
		}
		notify.wait(time.Second)
	}
}

// readExit reads the job's exit status, once Run recorded it.
func readExit(dir string) (int, bool) {
	data, err := os.ReadFile(filepath.Join(dir, fileExit))
	if err != nil {
		return 0, false
	}
	code, err := strconv.Atoi(string(bytes.TrimSpace(data)))
	return code, err == nil
}

// FormatTook writes a job's duration for its last line and for bunk-gui's
// peek: 14s, 2m 14s, 1h 3m.
func FormatTook(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// watch wakes follow when the job directory changes: inotify, or a
// plain timeout where it is not available.
type watch struct{ fd int }

func newWatch(dir string) watch {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return watch{-1}
	}
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_MODIFY|unix.IN_MOVED_TO|unix.IN_CREATE|unix.IN_CLOSE_WRITE); err != nil {
		unix.Close(fd) //nolint:errcheck // falls back to the timeout
		return watch{-1}
	}
	return watch{fd}
}

// wait returns after a change or the timeout, whichever comes first.
func (w watch) wait(timeout time.Duration) {
	if w.fd < 0 {
		time.Sleep(min(timeout, 50*time.Millisecond))
		return
	}
	fds := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}}
	if _, err := unix.Poll(fds, int(timeout.Milliseconds())); err != nil && !errors.Is(err, unix.EINTR) {
		time.Sleep(50 * time.Millisecond)
	}
	var events [4096]byte
	for {
		if n, err := unix.Read(w.fd, events[:]); n <= 0 || err != nil {
			return
		}
	}
}

func (w watch) close() {
	if w.fd >= 0 {
		unix.Close(w.fd) //nolint:errcheck // nothing to do
	}
}
