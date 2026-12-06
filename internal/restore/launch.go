package restore

// A restored pane runs the command its program reported through OSC 7577
// (session.Resume) as a job of the user's interactive shell, after the
// shell's start-up files have set PATH and the rest. The protocol forbids
// building shell text from the program's arguments, so the pane does not
// type the command itself: it writes the arguments to a launch file of
// its own (WriteLaunch) and types "bunk-gui resume FILE", a line made of
// bunk-gui's path and the file's alone. That process reads and removes the
// file (ReadLaunch), which must be a launch file in LaunchDir, changes to
// the program's directory, finds the program on the shell's PATH
// (LaunchTarget) and execs it with its arguments as they were reported.
// Shell aliases and functions play no part, and the command runs once.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"bunk/internal/session"
)

// Resume is the command a pane's program reported to bring itself back
// (session.Resume).
type Resume struct {
	Argv []string `json:"argv"`
	Cwd  string   `json:"cwd,omitempty"`
	// CwdReported marks a Cwd the program reported: it does not resume
	// when the directory is gone.
	CwdReported bool `json:"cwd_reported,omitempty"`
}

// ResumeOf converts a session's resume command for a snapshot.
func ResumeOf(r session.Resume) *Resume {
	return &Resume{Argv: r.Argv, Cwd: r.Cwd, CwdReported: r.CwdReported}
}

// Valid reports whether r is a command a restored pane may run.
func (r *Resume) Valid() bool {
	return r != nil && session.ValidResume(session.Resume{Argv: r.Argv, Cwd: r.Cwd, CwdReported: r.CwdReported})
}

// launchPattern names launch files.
const launchPattern = "resume-*.json"

// LaunchDir is the directory of launch files: bunk-gui under the user's
// runtime directory, which getenv names; "" without an absolute one.
func LaunchDir(getenv func(string) string) string {
	rt := getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(rt) {
		return ""
	}
	return filepath.Join(rt, "bunk-gui")
}

// WriteLaunch saves r in a new file under dir for one run of the resume
// command, and returns the file's path. dir is created for the user alone
// and must be theirs; the file is readable by the user alone.
func WriteLaunch(dir string, r Resume) (string, error) {
	if !r.Valid() {
		return "", errors.New("not a command to resume")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := ownedPrivate(dir, true); err != nil {
		return "", err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	removeStaleLaunches(dir, time.Now())
	f, err := os.CreateTemp(dir, launchPattern) // mode 0600
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()           //nolint:errcheck // the write error is the one to report
		os.Remove(f.Name()) //nolint:errcheck // best effort
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name()) //nolint:errcheck // best effort
		return "", err
	}
	return f.Name(), nil
}

// launchStale is how old a launch file must be for WriteLaunch to remove
// it: its pane's shell never ran the line, as when the pane closed first.
const launchStale = time.Hour

// removeStaleLaunches removes the launch files in dir older than
// launchStale.
func removeStaleLaunches(dir string, now time.Time) {
	old, _ := filepath.Glob(filepath.Join(dir, launchPattern))
	for _, p := range old {
		if fi, err := os.Lstat(p); err == nil && now.Sub(fi.ModTime()) > launchStale {
			os.Remove(p) //nolint:errcheck // best effort
		}
	}
}

// ReadLaunch reads the launch file at path and removes it, so its command
// runs once. It refuses anything but a launch file directly in dir (see
// LaunchDir) that is the user's own regular file, which no one else can
// read or write: the command runs only what bunk-gui wrote for it.
func ReadLaunch(dir, path string) (Resume, error) {
	if dir == "" || filepath.Dir(filepath.Clean(path)) != filepath.Clean(dir) {
		return Resume{}, fmt.Errorf("%s: not a launch file of bunk-gui's", path)
	}
	if ok, _ := filepath.Match(launchPattern, filepath.Base(path)); !ok {
		return Resume{}, fmt.Errorf("%s: not a launch file of bunk-gui's", path)
	}
	if err := ownedPrivate(dir, true); err != nil {
		return Resume{}, err
	}
	if err := ownedPrivate(path, false); err != nil {
		return Resume{}, err
	}
	data, err := os.ReadFile(path)
	if rmErr := os.Remove(path); err == nil && rmErr != nil {
		return Resume{}, rmErr
	}
	if err != nil {
		return Resume{}, err
	}
	var r Resume
	if err := json.Unmarshal(data, &r); err != nil {
		return Resume{}, err
	}
	if !r.Valid() {
		return Resume{}, errors.New("not a command to resume")
	}
	return r, nil
}

// ownedPrivate checks that path is the user's own directory (dir) or
// regular file, which no one else may read or write.
func ownedPrivate(path string, dir bool) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case dir && !fi.IsDir(), !dir && !fi.Mode().IsRegular():
		return fmt.Errorf("%s: not a %s", path, map[bool]string{true: "directory", false: "regular file"}[dir])
	case !ok || int(st.Uid) != os.Getuid():
		return fmt.Errorf("%s: not yours", path)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s: others may use it", path)
	}
	return nil
}

// LaunchTarget prepares r to replace the calling process: it changes to
// r's directory and returns the program to exec, argv[0] itself when it
// is a path, else the one PATH names. A directory the program reported
// that is gone stops the resume; another one is skipped.
func LaunchTarget(r Resume) (string, error) {
	if r.Cwd != "" {
		if err := os.Chdir(r.Cwd); err != nil && r.CwdReported {
			return "", fmt.Errorf("not resuming %s: %w", r.Argv[0], err)
		}
	}
	if filepath.IsAbs(r.Argv[0]) {
		return r.Argv[0], nil
	}
	return exec.LookPath(r.Argv[0])
}
