package restore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLaunchOnce: a launch file holds the command as reported, is the
// user's alone, and runs once.
func TestLaunchOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bunk-gui")
	want := Resume{Argv: []string{"nvim", "-S", "$(reboot); a b", ""}, Cwd: "/srv", CwdReported: true}
	path, err := WriteLaunch(dir, want)
	if err != nil {
		t.Fatal(err)
	}
	for p, perm := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != perm {
			t.Errorf("%s: mode %v, %v; want %v", p, fi.Mode().Perm(), err, perm)
		}
	}
	got, err := ReadLaunch(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Argv, "\x00") != strings.Join(want.Argv, "\x00") || got.Cwd != want.Cwd || !got.CwdReported {
		t.Errorf("ReadLaunch = %+v, want %+v", got, want)
	}
	if _, err := ReadLaunch(dir, path); err == nil {
		t.Error("a launch file ran twice")
	}
	if _, err := WriteLaunch(dir, Resume{Argv: []string{"./relative"}}); err == nil {
		t.Error("WriteLaunch took a relative command")
	}
	stale, err := WriteLaunch(dir, want)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * launchStale)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteLaunch(dir, want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("a launch file that never ran stayed past launchStale")
	}
}

// TestLaunchRefusesShared: a file or directory others may use, a symbolic
// link, or a file outside the launch directory or not named as a launch
// file is refused.
func TestLaunchRefusesShared(t *testing.T) {
	top := t.TempDir()
	dir := filepath.Join(top, "bunk-gui")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(Resume{Argv: []string{"htop"}})
	write := func(path string) string {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	open := write(filepath.Join(dir, "resume-open.json"))
	if err := os.Chmod(open, 0o644); err != nil { // past the umask
		t.Fatal(err)
	}
	if _, err := ReadLaunch(dir, open); err == nil {
		t.Error("ReadLaunch took a file others can read")
	}
	private := write(filepath.Join(dir, "resume-private.json"))
	link := filepath.Join(dir, "resume-link.json")
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLaunch(dir, link); err == nil {
		t.Error("ReadLaunch followed a symbolic link")
	}
	if _, err := ReadLaunch(dir, write(filepath.Join(top, "resume-outside.json"))); err == nil {
		t.Error("ReadLaunch took a file outside the launch directory")
	}
	if _, err := ReadLaunch(dir, write(filepath.Join(dir, "other.json"))); err == nil {
		t.Error("ReadLaunch took a file not named as a launch file")
	}
	if _, err := ReadLaunch("", private); err == nil {
		t.Error("ReadLaunch ran without a launch directory")
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLaunch(dir, private); err == nil {
		t.Error("ReadLaunch took a file from a directory others can read")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLaunch(dir, private); err != nil {
		t.Errorf("ReadLaunch refused a launch file: %v", err)
	}
	shared := filepath.Join(top, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteLaunch(shared, Resume{Argv: []string{"htop"}}); err == nil {
		t.Error("WriteLaunch wrote into a directory others can read")
	}
}

// TestLaunchTarget: the program comes from PATH or its absolute path, in
// its directory; a reported directory that is gone stops it.
func TestLaunchTarget(t *testing.T) {
	bin := t.TempDir()
	prog := filepath.Join(bin, "fakeprog")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) }) //nolint:errcheck // back to the package directory
	work := t.TempDir()
	if got, err := LaunchTarget(Resume{Argv: []string{"fakeprog"}, Cwd: work}); err != nil || got != prog {
		t.Errorf("LaunchTarget = %q, %v; want %q", got, err, prog)
	}
	if now, _ := os.Getwd(); now != work {
		t.Errorf("working directory %q, want %q", now, work)
	}
	if got, err := LaunchTarget(Resume{Argv: []string{"/bin/true"}, Cwd: "/gone/dir"}); err != nil || got != "/bin/true" {
		t.Errorf("a directory found by bunk that is gone: %q, %v; want /bin/true", got, err)
	}
	if _, err := LaunchTarget(Resume{Argv: []string{"fakeprog"}, Cwd: "/gone/dir", CwdReported: true}); err == nil {
		t.Error("a reported directory that is gone did not stop the resume")
	}
	if _, err := LaunchTarget(Resume{Argv: []string{"no-such-program"}}); err == nil {
		t.Error("a program PATH does not hold was found")
	}
}

// TestLaunchDir: launch files live under an absolute runtime directory.
func TestLaunchDir(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	if got := LaunchDir(env("/run/user/1000")); got != "/run/user/1000/bunk-gui" {
		t.Errorf("LaunchDir = %q", got)
	}
	for _, rt := range []string{"", "run/user/1000"} {
		if got := LaunchDir(env(rt)); got != "" {
			t.Errorf("LaunchDir(%q) = %q, want none", rt, got)
		}
	}
}

// TestPaneResumeJSON: a snapshot keeps the reported command.
func TestPaneResumeJSON(t *testing.T) {
	data, err := json.Marshal(Pane{Cwd: "/w", Resume: &Resume{Argv: []string{"lazygit"}, Cwd: "/w/repo", CwdReported: true}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"cwd":"/w","resume":{"argv":["lazygit"],"cwd":"/w/repo","cwd_reported":true}}`; string(data) != want {
		t.Errorf("JSON %s, want %s", data, want)
	}
	var p Pane
	if err := json.Unmarshal(data, &p); err != nil || !p.Resume.Valid() {
		t.Errorf("round trip: %+v, %v", p.Resume, err)
	}
}
