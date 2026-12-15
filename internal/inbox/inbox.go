// Package inbox delivers a message to a running agent through the way in
// that the agent's own CLI offers, so bunk-gui never types into an agent's
// prompt (docs/gui.md, Agent messages).
//
// Claude Code binds a Unix socket per session, where its other sessions
// leave messages. Its documentation describes the socket, but neither the
// registry that names it nor the message's format, so a new version may
// change them; Send then fails, and bunk-gui offers to paste the message.
// Codex takes messages with "codex queue". Other agents have no way in.
package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrNone means that the agent takes no messages from other programs, or
// that bunk does not know which of its conversations to send to.
var ErrNone = errors.New("the agent has no inbox")

// sendWithin bounds one delivery.
const sendWithin = 20 * time.Second

// Target is the running agent a message goes to.
type Target struct {
	Agent string // session.Status.Agent
	// Session is the agent's own session ID from its hook reports
	// (session.Status.AgentSession); "" when it has reported none.
	Session string
	// PID is the agent's process, which finds a Claude Code session that
	// has reported no ID; 0 when unknown or in a PID namespace of its own.
	PID int
}

// Reachable reports whether Send knows a way to t. It may still fail.
func (t Target) Reachable() bool {
	switch t.Agent {
	case "claude":
		return t.Session != "" || t.PID > 0
	case "codex":
		return t.Session != ""
	}
	return false
}

// Send delivers text to t and returns once the agent's CLI has taken it.
// An idle agent starts a turn with it. A busy Claude Code reads it between
// two tool calls, a busy Codex after its turn.
func Send(ctx context.Context, t Target, text string) error {
	ctx, cancel := context.WithTimeout(ctx, sendWithin)
	defer cancel()
	if !t.Reachable() {
		return ErrNone
	}
	if t.Agent == "codex" {
		return sendCodex(ctx, t, text)
	}
	return sendClaude(ctx, t, text)
}

// claudeSession is what bunk reads of a file in Claude Code's session
// registry, sessions/PID.json in its configuration directory.
type claudeSession struct {
	PID     int    `json:"pid"`
	Session string `json:"sessionId"`
	Socket  string `json:"messagingSocketPath"`
}

// claudeDir is Claude Code's configuration directory.
func claudeDir() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// claudeSocket finds the inbox socket of t: of the session with its ID,
// else of its process.
func claudeSocket(t Target) (string, error) {
	dir, err := claudeDir()
	if err != nil {
		return "", err
	}
	files, err := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
	if err != nil {
		return "", err
	}
	byPID := ""
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue // the session ended meanwhile
		}
		var s claudeSession
		if err := json.Unmarshal(data, &s); err != nil {
			slog.Debug("inbox: claude session", "file", f, "err", err)
			continue
		}
		switch {
		case s.Socket == "":
		case t.Session != "" && s.Session == t.Session:
			return s.Socket, nil
		case t.PID > 0 && s.PID == t.PID:
			byPID = s.Socket
		}
	}
	if byPID == "" {
		return "", fmt.Errorf("%w: no Claude Code session %q or process %d with a messaging socket in %s", ErrNone, t.Session, t.PID, dir)
	}
	return byPID, nil
}

func sendClaude(ctx context.Context, t Target, text string) error {
	path, err := claudeSocket(t)
	if err != nil {
		return err
	}
	// The path comes from a file: it must lead to the user's own socket.
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); fi.Mode().Type() != os.ModeSocket || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s: not a socket of yours", path)
	}
	type content struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	line, err := json.Marshal(struct {
		Type    string  `json:"type"`
		Message content `json:"message"`
	}{"user", content{"user", text}})
	if err != nil {
		return err
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		if err := c.SetWriteDeadline(dl); err != nil {
			return err
		}
	}
	// Claude Code answers nothing on the socket, so a complete write is
	// all there is to see.
	_, err = c.Write(append(line, '\n'))
	return err
}

func sendCodex(ctx context.Context, t Target, text string) error {
	out, err := exec.CommandContext(ctx, codexProgram(t.PID), "queue", "--thread", t.Session, "--message", text).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codex queue: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// codexProgram is the program the agent's process runs, so that the same
// version queues the message even where codex is not on bunk-gui's PATH;
// else codex from PATH.
func codexProgram(pid int) string {
	if pid > 0 {
		if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && filepath.Base(exe) == "codex" {
			return exe
		}
	}
	return "codex"
}
