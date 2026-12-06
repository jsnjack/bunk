package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"bunk/internal/jobs"
	"bunk/internal/session"
)

func init() {
	f := tabCmd.Flags()
	f.StringVar(&tabOpts.name, "name", "", "name the tab `NAME`")
	f.StringVar(&tabOpts.dir, "dir", "", "start the tab's shell in `DIR` (default: the current directory)")
	f.BoolVar(&tabOpts.wait, "wait", false, "wait until the tabs this pane opened have finished, and print their states")
	f.DurationVar(&tabOpts.timeout, "timeout", 0, "with --wait, print the states after `DURATION` even if tabs still work")
	// Flags after COMMAND belong to it: bunk-gui tab claude --resume.
	f.SetInterspersed(false)
	rootCmd.AddCommand(tabCmd)
}

var tabOpts struct {
	name, dir string
	wait      bool
	timeout   time.Duration
}

// tabCmd asks the bunk-gui window it runs in for tabs, which open once the
// user approves them in a banner (internal/jobs, tabs.go; docs/gui.md,
// Agent tabs).
var tabCmd = &cobra.Command{
	Use:   "tab [--name NAME] [--dir DIR] [--] COMMAND [ARG...] | tab - | tab --wait",
	Short: "Ask this window to open tabs that run commands, once the user approves",
	Long: `Asks the bunk-gui window this pane belongs to for a new tab whose shell starts
in DIR and runs COMMAND. The tabs open after this pane's tab, without taking
the keyboard focus, and only once the user chooses Open in the banner that
lists them: they run outside any sandbox the caller runs in.

"bunk-gui tab -" asks for a batch with one approval: one JSON object per line
on standard input, such as
  {"name":"e","dir":"~/src/e","argv":["claude","/y-upgrade-app"]}
A batch holds at most 32 tabs; each DIR must exist.

"bunk-gui tab --wait" waits until every tab this pane's requests opened has
finished: its agent is done, failed or idle, its command or agent ended, or
the user closed it. It prints one line per tab, "NAME: STATE (DIR)". With
--timeout it prints the states once DURATION has passed.

It prints one line and exits 0 when the tabs opened (or, with --wait, all
finished), 1 when they did not (the user declined or did not answer within 10
minutes, or the request was wrong), 2 outside a bunk-gui window, and 3 when
--timeout passed first.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getenv(session.EnvNotifySession) == "" {
			fmt.Println("No bunk-gui window here")
			return exitStatus(2)
		}
		req, err := tabRequestOf(args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bunk-gui tab: %v\n", err)
			return exitStatus(1)
		}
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
			return exitStatus(2)
		case err != nil:
			fmt.Fprintf(os.Stderr, "bunk-gui tab: %v\n", err)
			return exitStatus(1)
		}
		line, code := tabOutcome(r, req.Timeout)
		fmt.Print(line)
		if code != 0 {
			return exitStatus(code)
		}
		return nil
	},
}

// tabRequestOf builds the request the command line asks for.
func tabRequestOf(args []string) (jobs.Request, error) {
	req := jobs.Request{Token: os.Getenv(session.EnvNotifySession), PID: os.Getpid(), Created: time.Now()}
	cwd, err := os.Getwd()
	if err != nil {
		return req, err
	}
	home, _ := os.UserHomeDir()
	named := tabOpts.name != "" || tabOpts.dir != ""
	switch {
	case tabOpts.wait:
		if len(args) > 0 || named {
			return req, errors.New("--wait takes no command, --name or --dir")
		}
		req.Wait, req.Timeout = true, tabOpts.timeout
	case tabOpts.timeout != 0:
		return req, errors.New("--timeout goes with --wait")
	case len(args) == 1 && args[0] == "-":
		if named {
			return req, errors.New("a batch on standard input names its tabs and directories itself")
		}
		if req.Tabs, err = jobs.ParseTabs(os.Stdin, cwd, home); err != nil {
			return req, err
		}
	case len(args) > 0:
		dir, err := jobs.ResolveDir(tabOpts.dir, cwd, home)
		if err != nil {
			return req, err
		}
		req.Tabs = []jobs.TabSpec{{Name: tabOpts.name, Dir: dir, Argv: args}}
	default:
		return req, errors.New("give a command, - for a batch on standard input, or --wait")
	}
	return req, req.Check()
}

// tabOutcome is what the command prints for the window's reply, and its
// exit status.
func tabOutcome(r jobs.Reply, timeout time.Duration) (string, int) {
	states := func() string {
		var s string
		for _, t := range r.Tabs {
			s += fmt.Sprintf("%s: %s (%s)\n", t.Name, t.State, t.Dir)
		}
		return s
	}
	switch r.Answer {
	case jobs.AnswerOpened:
		if r.Opened == 1 {
			return "Opened 1 tab\n", 0
		}
		return fmt.Sprintf("Opened %d tabs\n", r.Opened), 0
	case jobs.AnswerDenied:
		return "The user declined\n", 1
	case jobs.AnswerExpired:
		return fmt.Sprintf("The user did not answer within %d minutes\n", int(jobs.AnswerWithin.Minutes())), 1
	case jobs.AnswerReplaced:
		return "A newer request from this pane replaced this one\n", 1
	case jobs.AnswerRefused:
		return fmt.Sprintf("The window refused: %s\n", r.Reason), 1
	case jobs.AnswerNoTabs:
		return "No tabs to wait for: this pane opened none\n", 1
	case jobs.AnswerFinished:
		return states(), 0
	case jobs.AnswerTimeout:
		return fmt.Sprintf("Still waiting after %s:\n%s", timeout, states()), 3
	}
	return fmt.Sprintf("The window answered %q\n", r.Answer), 1
}
