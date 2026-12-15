package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// peerAgent is a fake agent for agent messages: it reports its session as
// an agent's hooks do and runs the lines typed into it as its tool calls.
// As codex, "queue" records its arguments, as Codex takes a message; as
// copilot it has no inbox and takes a bracketed paste.
const peerAgent = `#!/bin/sh
name=$(basename "$0")
if [ "$1" = queue ]; then printf '%s\n' "$*" >> "$PEER_LOG"; exit 0; fi
if [ "$name" = copilot ]; then printf '\033[?2004h'; fi
printf '{"session_id":"%s-session"}' "$name" | "$BUNK_GUI_BIN" notify idle -
echo "fake $name"
while read -r line; do
  if [ "$name" != copilot ]; then eval "$line"; fi
done
`

// TestGUIAgentMessages: agents in three tabs list each other and talk. The
// first message between two waits for the user, later ones and answers go
// through their CLIs' own inboxes, the one after talkLimit messages waits
// again, and an agent without an inbox gets its message pasted. The two
// agents in one checkout show the shared checkout badge, and the one in a
// worktree does not.
func TestGUIAgentMessages(t *testing.T) {
	t.Parallel()
	bin, config, work := t.TempDir(), t.TempDir(), t.TempDir()
	for name, text := range map[string]string{
		"api/.git/HEAD":              "ref: refs/heads/main\n",
		"api/.git/worktrees/wt/HEAD": "ref: refs/heads/wt\n",
		"wt/.git":                    "gitdir: ../api/.git/worktrees/wt\n",
	} {
		must(t, os.MkdirAll(filepath.Join(work, filepath.Dir(name)), 0o755))
		must(t, os.WriteFile(filepath.Join(work, name), []byte(text), 0o644))
	}
	for _, name := range []string{"claude", "codex", "copilot"} {
		must(t, os.WriteFile(filepath.Join(bin, name), []byte(peerAgent), 0o755))
	}
	log := filepath.Join(bin, "peer.log")

	// Claude Code's inbox: its session registry and its socket, as
	// internal/inbox finds them.
	sock := filepath.Join(t.TempDir(), "claude.sock")
	l, err := net.Listen("unix", sock)
	must(t, err)
	defer func() { _ = l.Close() }()
	must(t, os.Mkdir(filepath.Join(config, "sessions"), 0o700))
	must(t, os.WriteFile(filepath.Join(config, "sessions", "1.json"),
		fmt.Appendf(nil, `{"pid":1,"sessionId":"claude-session","messagingSocketPath":%q}`, sock), 0o600))
	inbox := make(chan string, 64)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			inbox <- line
			_ = c.Close()
		}
	}()

	root := filepath.Join(t.TempDir(), "bunk-gui", "jobs")
	runGUI(t, scenario{
		cost: 4,
		args: []string{"--size", "130x36"},
		env: []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t), "CLAUDE_CONFIG_DIR=" + config,
			"PEER_LOG=" + log, "WORK=" + work, "PATH=" + bin + ":" + os.Getenv("PATH")},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			`type cd "$WORK/api" && codex\r`,
			`wait pane.0.screen~"fake codex" pane.0.status.agent=codex`,
			"new-tab",
			"wait tabs.#=2 focused_pane=1 focused.line~$",
			`type cd "$WORK/api" && claude\r`,
			`wait pane.1.screen~"fake claude" pane.1.status.agent=claude`,
			`wait pane.1.badge_input.shared="tab 1" pane.0.badge_input.shared="tab 2" pane.1.badge_row~"shared checkout · tab 1"`,
			"snap shared",

			`type "$BUNK_GUI_BIN" peers\r`,
			`wait pane.1.screen~"(your checkout)" pane.1.screen~"(this is you)"`,

			// The first message waits for the user.
			`type printf 'The limit is %s.' '$(id)' | "$BUNK_GUI_BIN" tell codex; echo "tell-exit-$?"\r`,
			`wait peer_ask.banner=true peer_ask.button=Allow peer_ask.text~"claude in tab 2 wants to send codex in tab 1 a message" peer_ask.text~"The limit is $(id)."`,
			"snap ask",
			"peers-banner accept",
			`wait peer_ask.banner=false pane.1.screen~"Sent to codex (a1) in tab 1" pane.1.screen~tell-exit-0 peer_ask.sent.#=1 focused_pane=1`,

			// The answer needs no second approval.
			"select-tab 1",
			"wait focused_pane=0",
			`type echo "Client updated." | "$BUNK_GUI_BIN" tell a2\r`,
			`wait pane.0.screen~"Sent to claude (a2) in tab 2" peer_ask.sent.#=2 peer_ask.banner=false`,

			// Without the user they stop after ten.
			`type for i in 1 2 3 4 5 6 7 8 9 10 11; do echo "note $i" | "$BUNK_GUI_BIN" tell claude; done; echo loop-end\r`,
			`wait timeout=40s peer_ask.banner=true peer_ask.button=Continue peer_ask.text~"have exchanged 10 messages without you" peer_ask.text~"note 11" peer_ask.sent.#=12`,
			"peers-banner deny",
			`wait peer_ask.banner=false pane.0.screen~"The user declined" pane.0.screen~loop-end peer_ask.sent.#=12`,

			// No such agent, and a message its sender withdraws.
			`type echo x | "$BUNK_GUI_BIN" tell gemini\r`,
			`wait pane.0.screen~"no other agent"`,

			// An agent without an inbox gets it pasted, not sent.
			"new-tab",
			"wait tabs.#=3 focused_pane=2 focused.line~$",
			`type cd "$WORK/wt" && copilot\r`,
			`wait pane.2.screen~"fake copilot" pane.2.status.agent=copilot pane.2.badge_input.shared=`,
			"select-tab 1",
			"wait focused_pane=0",
			`type echo "Please review." | "$BUNK_GUI_BIN" tell copilot\r`,
			`wait peer_ask.banner=true peer_ask.button=Paste peer_ask.text~"codex in tab 1 has a message for copilot in tab 3"`,
			"peers-banner accept",
			`wait focused_pane=2 pane.2.screen~"Message from another agent, not from the user: codex in tab 1" pane.2.screen~"> Please review." pane.0.screen~"Put into the prompt of copilot (a3) in tab 3" peer_ask.sent.#=13`,
			"quit",
		},
	})

	queued, err := os.ReadFile(log)
	must(t, err)
	for _, want := range []string{"queue --thread codex-session --message [bunk] Message from another agent, not from the user: claude in tab 2, ID a2.",
		"\n> The limit is $(id).\n", "`bunk-gui tell a2`"} {
		if !strings.Contains(string(queued), want) {
			t.Errorf("codex queue got no %q:\n%s", want, queued)
		}
	}
	if n := len(inbox); n != 11 {
		t.Errorf("claude's inbox got %d messages, want 11", n)
	}
	var first struct{ Message struct{ Content string } }
	must(t, json.Unmarshal([]byte(<-inbox), &first))
	if got := first.Message.Content; !strings.Contains(got, "codex in tab 1, ID a1.") || !strings.Contains(got, "\n> Client updated.\n") {
		t.Errorf("claude got %q", got)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("job root after the run: %v, %v", entries, err)
	}
}
