package jobs

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestPlain: the agent's copy of a command's output is its text, without
// escape sequences, with each line in its last state.
func TestPlain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{"lines", []string{"ok  bunk/a\r\nok  bunk/b\r\n"}, "ok  bunk/a\nok  bunk/b\n"},
		{"colours", []string{"\x1b[1;32mPASS\x1b[0m done\r\n"}, "PASS done\n"},
		{"progress", []string{"10%\r20%\r", "30%\r\n"}, "30%\n"},
		{"erase line", []string{"working…\x1b[2K\rdone\r\n"}, "done\n"},
		{"osc and dcs", []string{"\x1b]0;title\x07\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\ \x1bPq#0\x1b\\end\r\n"}, "link end\n"},
		{"charset and keypad", []string{"\x1b(Bx\x1b=y\r\n"}, "xy\n"},
		{"split escape", []string{"a\x1b[3", "1mb\x1b", "[0mc\r\n"}, "abc\n"},
		{"split rune", []string{"caf\xc3", "\xa9\r\n"}, "café\n"},
		{"backspace and bell", []string{"ab\bc\x07\r\n"}, "ac\n"},
		{"last line", []string{"no newline"}, "no newline\n"},
		{"cr lf split", []string{"line\r", "\nnext\r\n"}, "line\nnext\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			p := newPlain(&out)
			for _, c := range tc.chunks {
				p.Write([]byte(c)) //nolint:errcheck // never fails
			}
			p.Close()
			if got := out.String(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPlainFlush: a prompt reaches the agent before its line ends, and a
// line started again after it goes on a line of its own.
func TestPlainFlush(t *testing.T) {
	var out bytes.Buffer
	p := newPlain(&out)
	p.Write([]byte("Continue? [y/N] ")) //nolint:errcheck // never fails
	p.Flush()
	if out.String() != "Continue? [y/N] " {
		t.Fatalf("after Flush: %q", out.String())
	}
	p.Write([]byte("y\r\n50%")) //nolint:errcheck // never fails
	p.Flush()
	p.Write([]byte("\r60%\r\n")) //nolint:errcheck // never fails
	p.Close()
	if want := "Continue? [y/N] y\n50%\n60%\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

// TestFrames: frames carry input of any length and sizes intact.
func TestFrames(t *testing.T) {
	var buf bytes.Buffer
	long := bytes.Repeat([]byte("x"), 3*framePayload+7)
	if err := writeFrame(&buf, frameInput, []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(&buf, frameSize, sizeFrame(100, 30, 800, 600)); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(&buf, frameInput, long); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(&buf, 'z', []byte("unknown")); err != nil {
		t.Fatal(err)
	}
	var input []byte
	var sizes, unknown int
	err := readFrames(&buf, func(kind byte, p []byte) {
		switch kind {
		case frameInput:
			input = append(input, p...)
		case frameSize:
			if c, r, w, h, ok := parseSize(p); !ok || c != 100 || r != 30 || w != 800 || h != 600 {
				t.Errorf("size %d %d %d %d %v", c, r, w, h, ok)
			}
			sizes++
		default:
			unknown++
		}
	})
	if !errors.Is(err, io.EOF) {
		t.Errorf("readFrames ended with %v", err)
	}
	if string(input) != "ls\r"+string(long) || sizes != 1 || unknown != 1 {
		t.Errorf("input %d bytes, %d sizes, %d unknown", len(input), sizes, unknown)
	}
}

// testRoot is a job root of the test's own.
func testRoot(t *testing.T) string {
	return filepath.Join(t.TempDir(), "bunk-gui", "jobs")
}

// TestRoot: the job root is under /tmp, or where EnvDir says.
func TestRoot(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	if got := Root(env("")); !strings.HasPrefix(got, "/tmp/bunk-gui-") || filepath.Base(got) != "jobs" {
		t.Errorf("Root = %q", got)
	}
	if got := Root(env("/x/jobs/")); got != "/x/jobs" {
		t.Errorf("Root with %s = %q", EnvDir, got)
	}
	if got := Root(env("relative")); !strings.HasPrefix(got, "/tmp/") {
		t.Errorf("Root took a relative %s: %q", EnvDir, got)
	}
}

// TestRunNoPane: without a token, or with a root others may use, Run
// makes no job and starts nothing.
func TestRunNoPane(t *testing.T) {
	o := Options{Path: "/bin/true", Argv: []string{"true"}, Root: testRoot(t)}
	if _, err := Run(o); !errors.Is(err, ErrNoPane) {
		t.Errorf("no token: %v", err)
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	o.Token, o.Root = "tok", filepath.Join(shared, "jobs")
	if _, err := Run(o); !errors.Is(err, ErrNoPane) {
		t.Errorf("shared root: %v", err)
	}
	if entries, _ := os.ReadDir(o.Root); len(entries) != 0 {
		t.Errorf("a shared root got %d entries", len(entries))
	}
}

// TestOpenRefuses: only a private job directory of the root is a job.
func TestOpenRefuses(t *testing.T) {
	root := testRoot(t)
	if err := Prepare(root); err != nil {
		t.Fatal(err)
	}
	dir, err := create(root, Job{Token: "tok", Argv: []string{"true"}, Title: "true"})
	if err != nil {
		t.Fatal(err)
	}
	if j, err := Open(root, dir); err != nil || j.Token != "tok" {
		t.Fatalf("Open = %+v, %v", j, err)
	}
	if _, err := Open(filepath.Dir(root), dir); err == nil {
		t.Error("Open took a job of another root")
	}
	link := filepath.Join(root, "job-link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, link); err == nil {
		t.Error("Open followed a link")
	}
	if err := os.Chmod(filepath.Join(dir, fileJob), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, dir); err == nil {
		t.Error("Open took a job.json others can read")
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, dir); err == nil {
		t.Error("Open took a directory others can read")
	}
}

// TestEndedAt: a job has ended once Run wrote its status, at that file's
// time; a directory outside the root has no time.
func TestEndedAt(t *testing.T) {
	root := testRoot(t)
	if err := Prepare(root); err != nil {
		t.Fatal(err)
	}
	dir, err := create(root, Job{Token: "a", Argv: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	if at, ok := EndedAt(root, dir); ok {
		t.Errorf("running job ended at %v", at)
	}
	writeExit(dir, 3)
	then := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(dir, fileExit), then, then); err != nil {
		t.Fatal(err)
	}
	if at, ok := EndedAt(root, dir); !ok || !at.Equal(then) {
		t.Errorf("ended at %v, %v; want %v", at, ok, then)
	}
	if _, ok := EndedAt(filepath.Dir(root), dir); ok {
		t.Error("a job outside the root has an end")
	}
}

// TestRemoveStale: job directories a day old go, newer ones stay.
func TestRemoveStale(t *testing.T) {
	root := testRoot(t)
	if err := Prepare(root); err != nil {
		t.Fatal(err)
	}
	old, err := create(root, Job{Token: "a", Argv: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := create(root, Job{Token: "b", Argv: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-2 * staleAfter)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	RemoveStale(root, time.Now())
	if _, err := os.Stat(old); err == nil {
		t.Error("a day-old job stayed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("a new job went: %v", err)
	}
}

// syncBuffer is a bytes.Buffer for writers on several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRunAttach: a job pane's terminal shows the command's output, its
// keys and size reach the command, and both sides end with the command's
// exit status; the agent gets the output as text.
func TestRunAttach(t *testing.T) {
	root := testRoot(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := `printf '\033[32mhello\033[0m\n'; stty size; read x; echo "got:$x"; stty size; exit 3`
	var agent, errs syncBuffer
	runDone := make(chan int, 1)
	go func() {
		code, err := Run(Options{Path: sh, Argv: []string{"sh", "-c", script}, Title: "greet", Token: "tok",
			Root: root, Env: os.Environ(), Stdout: &agent, Stderr: &errs})
		if err != nil {
			t.Errorf("Run: %v", err)
		}
		runDone <- code
	}()
	dir := waitJob(t, root)
	j, err := Open(root, dir)
	if err != nil || j.Title != "greet" || j.Token != "tok" || j.PID != os.Getpid() {
		t.Fatalf("job %+v, %v", j, err)
	}

	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptmx.Close(); _ = tty.Close() }()
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	attachDone := make(chan int, 1)
	go func() { attachDone <- Attach(root, dir, tty) }()

	var screen syncBuffer
	go io.Copy(&screen, ptmx) //nolint:errcheck // ends when the PTY closes
	waitFor(t, &screen, "hello")
	if _, err := ptmx.Write([]byte("abc\r")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, &screen, "got:abc")
	waitFor(t, &screen, "30 100") // the pane's size reached the command
	waitFor(t, &screen, "✕ exit 3 after")

	select {
	case code := <-runDone:
		if code != 3 {
			t.Errorf("Run returned %d, want 3", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
	if code := <-attachDone; code != 3 {
		t.Errorf("Attach returned %d, want 3", code)
	}
	if !strings.Contains(screen.String(), "\x1b[32mhello") {
		t.Errorf("the pane lost the colours: %q", screen.String())
	}
	if got := agent.String(); !strings.Contains(got, "hello\n") || strings.Contains(got, "\x1b") || !strings.Contains(got, "got:abc\n") {
		t.Errorf("agent's copy %q", got)
	}
	if errs.String() != "" {
		t.Errorf("stderr %q", errs.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the finished job's directory stayed: %v", err)
	}
}

// TestAttachLost: a job whose Run is gone without a status ends its pane.
func TestAttachLost(t *testing.T) {
	root := testRoot(t)
	if err := Prepare(root); err != nil {
		t.Fatal(err)
	}
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dir, err := create(root, Job{Token: "tok", Argv: []string{"true"}, PID: gone.Process.Pid, Started: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptmx.Close(); _ = tty.Close() }()
	var screen syncBuffer
	go io.Copy(&screen, ptmx) //nolint:errcheck // ends when the PTY closes
	if code := Attach(root, dir, tty); code != 1 {
		t.Errorf("Attach returned %d, want 1", code)
	}
	waitFor(t, &screen, "without an exit status")
}

// TestExitStatus: a signal is reported as a shell does.
func TestExitStatus(t *testing.T) {
	cmd := exec.Command("sh", "-c", "kill -TERM $$")
	cmd.Run() //nolint:errcheck // the status is the point
	if got := exitStatus(cmd.ProcessState); got != 143 {
		t.Errorf("exitStatus = %d, want 143", got)
	}
	if got := FormatTook(134 * time.Second); got != "2m 14s" {
		t.Errorf("FormatTook = %q", got)
	}
}

// waitJob waits for the first complete job directory in root.
func waitJob(t *testing.T, root string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if IsJobName(e.Name()) {
				return filepath.Join(root, e.Name())
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no job appeared")
	return ""
}

// waitFor waits until b holds want.
func waitFor(t *testing.T, b *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(b.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q in %q", want, b.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRunUnattached: a job no pane showed takes its directory with it.
func TestRunUnattached(t *testing.T) {
	root := testRoot(t)
	var agent, errs syncBuffer
	code, err := Run(Options{Path: "/bin/sh", Argv: []string{"sh", "-c", "echo alone; exit 2"}, Token: "tok",
		Root: root, Env: os.Environ(), Stdout: &agent, Stderr: &errs})
	if err != nil || code != 2 || agent.String() != "alone\n" {
		t.Fatalf("Run = %d, %v; agent got %q", code, err, agent.String())
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("%d entries left in the job root", len(entries))
	}
}

// TestCleanTitle: a title shows no controls or bidi overrides, and a long
// one is cut.
func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"make test":                     "make test",
		"evil\x1b[31m\r\nline":          "evil[31mline",
		"abc\u202edef":                  "abcdef",
		strings.Repeat("x", 70):         strings.Repeat("x", 59) + "…",
		"bad\xffutf8":                   "badutf8",
		strings.Repeat("é", titleMax):   strings.Repeat("é", titleMax),
		strings.Repeat("é", titleMax+1): strings.Repeat("é", titleMax-1) + "…",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
