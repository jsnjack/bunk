package inbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// claudeInbox is a Claude Code session in a registry of the test's own: it
// returns the lines its socket receives.
func claudeInbox(t *testing.T, config string, pid int, session string) <-chan string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	register(t, config, pid, session, sock)
	got := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			for sc := bufio.NewScanner(c); sc.Scan(); {
				got <- sc.Text()
			}
			_ = c.Close()
		}
	}()
	return got
}

func register(t *testing.T, config string, pid int, session, sock string) {
	t.Helper()
	dir := filepath.Join(config, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"messagingSocketPath":%q,"peerProtocol":1}`, pid, session, sock)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSendClaude: a message reaches the socket of the session with the
// target's ID, or of its process when it has reported no ID, as one line
// that holds the whole text.
func TestSendClaude(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	one, two := claudeInbox(t, config, 101, "id-one"), claudeInbox(t, config, 102, "id-two")
	const text = "first line\n\"quoted\" `code` $(x)\n"
	for _, tc := range []struct {
		name   string
		target Target
		inbox  <-chan string
	}{
		{"by session ID", Target{Agent: "claude", Session: "id-two"}, two},
		{"the ID wins over the process", Target{Agent: "claude", Session: "id-one", PID: 102}, one},
		{"by process", Target{Agent: "claude", PID: 101}, one},
	} {
		if err := Send(context.Background(), tc.target, text); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		select {
		case line := <-tc.inbox:
			var m struct {
				Type    string
				Message struct{ Role, Content string }
			}
			if err := json.Unmarshal([]byte(line), &m); err != nil || m.Type != "user" || m.Message.Role != "user" || m.Message.Content != text {
				t.Errorf("%s: received %q, %v", tc.name, line, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: nothing received", tc.name)
		}
	}
}

// TestSendClaudeRefuses: no session, a socket that is gone and a path that
// is no socket are errors, so the caller can offer to paste instead.
func TestSendClaudeRefuses(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	register(t, config, 1, "gone", filepath.Join(config, "gone.sock"))
	register(t, config, 2, "file", file)
	register(t, config, 3, "none", "")
	for _, id := range []string{"gone", "file", "none", "unknown"} {
		err := Send(context.Background(), Target{Agent: "claude", Session: id}, "x")
		if err == nil {
			t.Errorf("session %s: no error", id)
		}
		if unknown := id == "none" || id == "unknown"; errors.Is(err, ErrNone) != unknown {
			t.Errorf("session %s: %v", id, err)
		}
	}
}

// TestSendCodex: the text reaches codex queue as one argument, unchanged,
// and its failure comes back with what it printed.
func TestSendCodex(t *testing.T) {
	bin := t.TempDir()
	out := filepath.Join(bin, "args")
	script := "#!/bin/sh\nif [ \"$3\" = bad ]; then echo no such thread >&2; exit 1; fi\nprintf '%s\\0' \"$@\" > " + out + "\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	const text = "run `rm x` and $(y)\n'done'"
	if err := Send(context.Background(), Target{Agent: "codex", Session: "t-1"}, text); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if want := strings.Join([]string{"queue", "--thread", "t-1", "--message", text, ""}, "\x00"); err != nil || string(data) != want {
		t.Errorf("codex got %q, %v; want %q", data, err, want)
	}
	if err := Send(context.Background(), Target{Agent: "codex", Session: "bad"}, text); err == nil || !strings.Contains(err.Error(), "no such thread") {
		t.Errorf("a failed queue: %v", err)
	}
}

// TestReachable: only Claude Code and Codex have a way in, and Codex only
// once it has reported its session.
func TestReachable(t *testing.T) {
	for _, tc := range []struct {
		target Target
		want   bool
	}{
		{Target{Agent: "claude", Session: "s"}, true},
		{Target{Agent: "claude", PID: 7}, true},
		{Target{Agent: "claude"}, false},
		{Target{Agent: "codex", Session: "s"}, true},
		{Target{Agent: "codex", PID: 7}, false},
		{Target{Agent: "copilot", Session: "s", PID: 7}, false},
	} {
		if got := tc.target.Reachable(); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.target, got, tc.want)
		}
		if err := Send(context.Background(), tc.target, "x"); !tc.want && !errors.Is(err, ErrNone) {
			t.Errorf("%+v: Send = %v, want ErrNone", tc.target, err)
		}
	}
}
