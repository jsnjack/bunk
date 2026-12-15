package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"bunk/internal/jobs"
	"bunk/internal/session"
)

func init() {
	rootCmd.AddCommand(peersCmd, tellCmd)
}

// peersCmd lists the agents in the window (internal/jobs, peers.go;
// docs/gui.md, Agent messages).
var peersCmd = &cobra.Command{
	Use:   "peers",
	Short: "List the agents in this window, for bunk-gui tell",
	Long: `Lists the agents that run in the tabs of the bunk-gui window this pane belongs
to: each one's ID, tab, state, branch and directory. "your checkout" marks an
agent that works in the same git checkout as this pane's.

It exits 0, or 2 outside a bunk-gui window.`,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(_ *cobra.Command, _ []string) error {
		r, err := askWindow("peers", jobs.Request{Peers: true})
		if err != nil {
			return err
		}
		if r.Answer != jobs.AnswerPeers {
			fmt.Printf("The window refused: %s\n", r.Reason)
			return exitStatus(1)
		}
		fmt.Print(jobs.PeerTable(r.Peers))
		return nil
	},
}

// tellCmd sends an agent in the window a message.
var tellCmd = &cobra.Command{
	Use:   "tell AGENT < MESSAGE",
	Short: "Send a message to another agent in this window, once the user approves",
	Long: `Sends the text on standard input to the agent AGENT: an ID that "bunk-gui
peers" lists, the number or the name of its tab, or the agent's name when the
window has one of that name. Such as:
  bunk-gui tell codex <<'EOF'
  The schema is final, see docs/schema.md. Please update the client.
  EOF

The first message between two agents waits until the user allows them to talk,
and so does every 10th one without the user typing to either. An idle agent
starts on the message at once; a busy one reads it between two steps or after
its turn. The answer, if any, arrives as a message to you. Claude Code and
Codex take messages; for other agents the user pastes it into the prompt.

A message holds at most 16 KiB of text.

It prints one line and exits 0 when the message was delivered, 1 when it was
not (the user declined or did not answer within 10 minutes, or the window has
no such agent), and 2 outside a bunk-gui window.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(_ *cobra.Command, args []string) error {
		fi, err := os.Stdin.Stat()
		terminal := err == nil && fi.Mode()&os.ModeCharDevice != 0
		m, err := readMessage(args, os.Stdin, terminal)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bunk-gui tell: %v\n", err)
			return exitStatus(1)
		}
		r, err := askWindow("tell", jobs.Request{Tell: &m})
		if err != nil {
			return err
		}
		line, code := tellOutcome(r)
		fmt.Print(line)
		if code != 0 {
			return exitStatus(code)
		}
		return nil
	},
}

// readMessage is the message the command line and standard input give. The
// text comes on standard input alone: as an argument, the shell would run
// what it holds in backquotes or $( ).
func readMessage(args []string, stdin io.Reader, terminal bool) (jobs.Message, error) {
	switch {
	case len(args) == 0:
		return jobs.Message{}, errors.New("name an agent; bunk-gui peers lists them")
	case len(args) > 1:
		return jobs.Message{}, errors.New("give the message on standard input, not as an argument: bunk-gui tell AGENT <<'EOF'")
	case terminal:
		return jobs.Message{}, errors.New("give the message on standard input: bunk-gui tell AGENT <<'EOF'")
	}
	data, err := io.ReadAll(io.LimitReader(stdin, jobs.MessageMax+1))
	if err != nil {
		return jobs.Message{}, err
	}
	m := jobs.Message{To: args[0], Text: strings.ReplaceAll(string(data), "\r\n", "\n")}
	return m, jobs.Request{Token: "-", Tell: &m}.Check()
}

// tellOutcome is what the command prints for the window's reply, and its
// exit status.
func tellOutcome(r jobs.Reply) (string, int) {
	who := "the agent"
	if len(r.Peers) == 1 {
		p := r.Peers[0]
		who = fmt.Sprintf("%s (%s) in tab %d", p.Agent, p.ID, p.Tab)
	}
	switch r.Answer {
	case jobs.AnswerSent:
		return "Sent to " + who + "\n", 0
	case jobs.AnswerPasted:
		return "Put into the prompt of " + who + ", for the user to send\n", 0
	}
	return refusal(r), 1
}

// refusal is the line for a reply that refuses a request.
func refusal(r jobs.Reply) string {
	switch r.Answer {
	case jobs.AnswerDenied:
		return "The user declined\n"
	case jobs.AnswerExpired:
		return fmt.Sprintf("The user did not answer within %d minutes\n", int(jobs.AnswerWithin.Minutes()))
	case jobs.AnswerRefused:
		return fmt.Sprintf("The window refused: %s\n", r.Reason)
	}
	return fmt.Sprintf("The window answered %q\n", r.Answer)
}

// askWindow files req for the window this pane belongs to and returns its
// reply. name is the subcommand, for errors. SIGINT, SIGTERM and SIGHUP
// withdraw the request. On an error it has printed the reason, and the
// error is the command's exit status.
func askWindow(name string, req jobs.Request) (jobs.Reply, error) {
	req.Token = os.Getenv(session.EnvNotifySession)
	if req.Token == "" {
		fmt.Println("No bunk-gui window here")
		return jobs.Reply{}, exitStatus(2)
	}
	req.PID, req.Created = os.Getpid(), time.Now()
	stop := make(chan struct{})
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		if _, ok := <-sigs; ok {
			close(stop)
		}
	}()
	defer func() { signal.Stop(sigs); close(sigs) }()
	r, err := jobs.Ask(jobs.Root(os.Getenv), req, stop)
	switch {
	case errors.Is(err, jobs.ErrNoWindow):
		fmt.Println("No bunk-gui window here")
		return r, exitStatus(2)
	case err != nil:
		fmt.Fprintf(os.Stderr, "bunk-gui %s: %v\n", name, err)
		return r, exitStatus(1)
	}
	return r, nil
}
