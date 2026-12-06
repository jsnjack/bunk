package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"syscall"

	"github.com/spf13/cobra"

	"bunk/internal/jobs"
	"bunk/internal/session"
)

func init() {
	runCmd.Flags().StringVar(&runTitle, "title", "", "name the job pane `TITLE` instead of after the command")
	// Flags after COMMAND belong to it: bunk-gui run make -j4.
	runCmd.Flags().SetInterspersed(false)
	rootCmd.AddCommand(runCmd, jobAttachCmd)
}

var runTitle string

// runCmd runs a long command of an agent's in a job pane below the agent's
// pane (internal/jobs, docs/gui.md, Job panes). Outside a bunk-gui pane,
// or where it cannot make a job, it runs the command directly.
var runCmd = &cobra.Command{
	Use:   "run [--title TITLE] [--] COMMAND [ARG...]",
	Short: "Run a long command in a job pane below this pane, where the user can watch it",
	Long: `Runs COMMAND in a job pane that opens below the bunk-gui pane it runs in,
without taking the keyboard focus. The user watches the output there and can
type into it. The caller still gets the output, as plain text, and COMMAND's
exit status.

Outside bunk-gui, or where the job pane cannot be reached, COMMAND runs
directly, as if bunk-gui run were not there. COMMAND's standard input is the
job pane, not bunk-gui run's; PAGER and GIT_PAGER are set to cat.`,
	Args:         cobra.MinimumNArgs(1),
	SilenceUsage: true,
	// The caller reads its output: only COMMAND's errors, and bunk-gui
	// run's own, belong there.
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		path, err := exec.LookPath(args[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "bunk-gui run: %v\n", err)
			return exitStatus(127)
		}
		env := append(os.Environ(), "PAGER=cat", "GIT_PAGER=cat")
		code, err := jobs.Run(jobs.Options{
			Path: path, Argv: args, Title: runTitle,
			Token: os.Getenv(session.EnvNotifySession), Root: jobs.Root(os.Getenv),
			Env: env, Stdout: os.Stdout, Stderr: os.Stderr,
		})
		if errors.Is(err, jobs.ErrNoPane) {
			slog.Debug("run: no job pane, running the command directly", "err", err)
			err = syscall.Exec(path, args, os.Environ())
			fmt.Fprintf(os.Stderr, "bunk-gui run: %s: %v\n", args[0], err)
			return exitStatus(126)
		}
		if code != 0 {
			return exitStatus(code)
		}
		return nil
	},
}

// jobAttachCmd is what a job pane runs: it shows the job in DIR and exits
// with the job's status.
var jobAttachCmd = &cobra.Command{
	Use:    "job-attach DIR",
	Short:  "Show a job in a job pane (bunk-gui run)",
	Hidden: true,
	Args:   cobra.ExactArgs(1),
	// The pane shows the job's status; Attach prints its own errors.
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if code := jobs.Attach(jobs.Root(os.Getenv), args[0], os.Stdin); code != 0 {
			return exitStatus(code)
		}
		return nil
	},
}
