package main

import (
	"fmt"
	"os"
	"syscall"

	"github.com/spf13/cobra"

	"bunk/internal/restore"
)

func init() {
	rootCmd.AddCommand(resumeCmd)
}

// resumeCmd runs, in a restored pane, the command a program reported
// through OSC 7577 before bunk-gui closed (internal/restore, launch.go).
// The pane types it at its shell's prompt; it opens no window.
var resumeCmd = &cobra.Command{
	Use:    "resume FILE",
	Short:  "Run the command a program reported to resume it (session restore)",
	Hidden: true,
	Args:   cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		r, err := restore.ReadLaunch(restore.LaunchDir(os.Getenv), args[0])
		if err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		path, err := restore.LaunchTarget(r)
		if err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		return fmt.Errorf("resume %s: %w", r.Argv[0], syscall.Exec(path, r.Argv, os.Environ()))
	},
}
