// Package jobs shows the long commands that agents run in bunk-gui's job
// panes (docs/gui.md, Job panes).
//
// An agent runs "bunk-gui run -- CMD". Run starts CMD on a PTY of its own,
// inside the agent's sandbox and process tree, and keeps a job directory
// under Root for it:
//
//	job.json  the pane's notify token, the command, its title (Job)
//	out       everything CMD writes to its terminal, as it came
//	in        a FIFO of frames from the job pane: keys and the pane's size
//	exit      CMD's exit status, once it has ended
//
// The agent gets a plain-text copy of the output on Run's stdout and CMD's
// exit status as Run's own. Each bunk-gui window watches Root, and the one
// that issued the token opens a job pane below that token's pane. The pane
// runs "bunk-gui job-attach DIR" (Attach), which writes out to the pane's
// terminal, sends the pane's keys and size back through in, and exits with
// CMD's status.
//
// Files, not the notify socket, connect the two sides: Codex's sandbox
// refuses to connect to a Unix socket but lets commands write to /tmp, so
// Root is under /tmp rather than $XDG_RUNTIME_DIR. Root and everything in
// it must be the user's own and private, and both sides check it.
//
// The same root holds requests to the window: "bunk-gui tab" asks for tabs
// (tabs.go), and "bunk-gui peers" and "bunk-gui tell" let the window's
// agents message each other (peers.go).
package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// EnvDir names the job root in the environment, in place of the default
// /tmp/bunk-gui-UID/jobs. The window tests set it, so their jobs stay
// apart from the user's.
const EnvDir = "BUNK_GUI_JOBS_DIR"

// Root returns the directory of job directories: EnvDir when it is an
// absolute path, else /tmp/bunk-gui-UID/jobs.
func Root(getenv func(string) string) string {
	if d := getenv(EnvDir); filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	return filepath.Join("/tmp", fmt.Sprintf("bunk-gui-%d", os.Getuid()), "jobs")
}

// Job is a job's job.json.
type Job struct {
	// Token is the notify token of the pane the agent runs in
	// (BUNK_NOTIFY_SESSION): it picks the window and the pane.
	Token string   `json:"token"`
	Argv  []string `json:"argv"`
	Cwd   string   `json:"cwd,omitempty"`
	// Title names the job in its pane's badge: --title, else the command.
	Title   string    `json:"title"`
	PID     int       `json:"pid"` // Run's process
	Started time.Time `json:"started"`
}

// The files of a job directory.
const (
	fileJob  = "job.json"
	fileOut  = "out"
	fileIn   = "in"
	fileExit = "exit"
	// fileAttached marks a job a pane shows: job-attach makes it, and Run
	// leaves the directory to the pane only then.
	fileAttached = "attached"
	// jobPrefix names job directories; a directory Run is still filling
	// has a "." before it, so a window sees each job once, complete.
	jobPrefix = "job-"
)

// IsJobName reports whether name is a complete job directory's name.
func IsJobName(name string) bool {
	return strings.HasPrefix(name, jobPrefix) && len(name) > len(jobPrefix) && !strings.ContainsAny(name, "/\x00")
}

// Prepare makes root and its parent for the user alone, or checks that
// they are; it returns an error when either belongs to someone else or
// others may use it.
func Prepare(root string) error {
	parent := filepath.Dir(root)
	if err := os.Mkdir(parent, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := ownedPrivate(parent, true); err != nil {
		return err
	}
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return ownedPrivate(root, true)
}

// staleAfter is how old a job directory must be for RemoveStale to take
// it away: its window closed or crashed before it removed it.
const staleAfter = 24 * time.Hour

// RemoveStale removes the job and request directories in root older than
// a day.
func RemoveStale(root string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := strings.TrimPrefix(e.Name(), ".")
		if !e.IsDir() || !IsJobName(name) && !IsRequestName(name) {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > staleAfter {
			os.RemoveAll(filepath.Join(root, e.Name())) //nolint:errcheck // best effort
		}
	}
}

// Open reads the job in dir, which must be a job directory directly in
// root that is the user's own and private.
func Open(root, dir string) (Job, error) {
	if err := checkDir(root, dir); err != nil {
		return Job{}, err
	}
	path := filepath.Join(dir, fileJob)
	if err := ownedPrivate(path, false); err != nil {
		return Job{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Job{}, err
	}
	var j Job
	if err := json.Unmarshal(data, &j); err != nil {
		return Job{}, fmt.Errorf("%s: %w", path, err)
	}
	if j.Token == "" || len(j.Argv) == 0 {
		return Job{}, fmt.Errorf("%s: no token or command", path)
	}
	j.Title = cleanTitle(j.Title)
	return j, nil
}

// titleMax caps a job's title, in runes.
const titleMax = 60

// cleanTitle is a title fit for a badge: control and bidi formatting
// characters go, and a long one is cut.
func cleanTitle(s string) string {
	kept := make([]rune, 0, len(s))
	for _, r := range s {
		if r != utf8.RuneError && !unicode.IsControl(r) && !unicode.Is(unicode.Bidi_Control, r) {
			kept = append(kept, r)
		}
	}
	if len(kept) > titleMax {
		kept = append(kept[:titleMax-1], '…')
	}
	return string(kept)
}

// EndedAt is when Run recorded the command's exit status in dir, a job
// directory of root's: when the command ended. ok is false before then.
func EndedAt(root, dir string) (at time.Time, ok bool) {
	if checkDir(root, dir) != nil {
		return time.Time{}, false
	}
	fi, err := os.Lstat(filepath.Join(dir, fileExit))
	if err != nil || !fi.Mode().IsRegular() {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// Remove takes a job directory away, once its pane is closed.
func Remove(root, dir string) {
	if checkDir(root, dir) == nil {
		os.RemoveAll(dir) //nolint:errcheck // best effort
	}
}

// checkDir checks that dir is a job directory of root's.
func checkDir(root, dir string) error {
	if root == "" || filepath.Dir(filepath.Clean(dir)) != filepath.Clean(root) || !IsJobName(filepath.Base(dir)) {
		return fmt.Errorf("%s: not a job directory", dir)
	}
	if err := ownedPrivate(root, true); err != nil {
		return err
	}
	return ownedPrivate(dir, true)
}

// ownedPrivate checks that path is the user's own directory (dir) or
// regular file, not a link, which no one else may use.
func ownedPrivate(path string, dir bool) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case dir && !fi.IsDir():
		return fmt.Errorf("%s: not a directory", path)
	case !dir && !fi.Mode().IsRegular():
		return fmt.Errorf("%s: not a regular file", path)
	case !ok || int(st.Uid) != os.Getuid():
		return fmt.Errorf("%s: not yours", path)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s: others may use it", path)
	}
	return nil
}
