package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestLogWayland: once bunk-gui installs its handler, a message from
// libwayland-client reaches stderr whole, prefixed, rather than GTK's
// debug log, which bunk-gui drops. It runs in a child process, since the
// message goes to the process's own stderr.
func TestLogWayland(t *testing.T) {
	if os.Getenv("BUNK_TEST_WL_LOG") == "1" {
		if !logWayland() {
			os.Exit(3) // libwayland-client is not loaded
		}
		if !waylandConnectFails() {
			os.Exit(4)
		}
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLogWayland$")
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") && !strings.HasPrefix(kv, "WAYLAND_DISPLAY=") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env, "BUNK_TEST_WL_LOG=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	var line string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "bunk-gui: wayland: ") {
			line = l
		}
	}
	if !strings.Contains(line, "XDG_RUNTIME_DIR") {
		t.Errorf("child's output %q: want a bunk-gui: wayland: line about XDG_RUNTIME_DIR", out)
	}
}
