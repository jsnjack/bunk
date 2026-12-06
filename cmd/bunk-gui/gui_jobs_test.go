package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGUIJobPanes: a command an agent runs with bunk-gui run opens a job
// pane below the agent's pane without taking the focus; the user answers
// it there, the agent gets the output and the exit status, and the pane
// stays with its result. A second job opens beside the first; the job
// panes hide and show together, and a zoom keeps a new job out of sight.
func TestGUIJobPanes(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "bunk-gui", "jobs")
	g := runGUI(t, scenario{
		cost: 2,
		args: []string{"--size", "100x30"},
		env:  []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t)},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			`type "$BUNK_GUI_BIN" run --title tests -- sh -c 'echo job-started; read answer; echo "job-got-$answer"; exit 3'; echo "run-exit-$?"\r`,
			"wait tab.1.panes.#=2 pane.1.job.state=running pane.1.job.title=tests pane.1.job.owner=0 pane.1.screen~job-started",
			// The agent keeps the keyboard and gets the output as text.
			`wait focused_pane=0 keyboard_focus="pane 0" pane.0.screen~job-started pane.1.badge_row~"tests running"`,
			"snap running",
			"focus down",
			"wait focused_pane=1",
			`type yes\r`,
			`wait pane.1.job.state=failed pane.1.job.exit=3 pane.1.screen~job-got-yes pane.1.screen~"exit 3 after" pane.1.badge_row~"tests failed"`,
			"wait pane.0.screen~run-exit-3 pane.0.screen~job-got-yes",
			"snap ended",
			"focus up",
			"wait focused_pane=0",
			`type "$BUNK_GUI_BIN" run -- sh -c 'echo second-job'\r`,
			`wait tab.1.panes.#=3 pane.2.job.state=done pane.2.job.title="sh -c echo second-job" pane.2.screen~"done in" focused_pane=0`,
			"snap two",
			// The pane's menu hides them; the main menu shows them again.
			"click 0 0 3",
			"wait ctx_menu.kind=pane",
			"ctx-item Hide job panes",
			"wait ctx_menu=null tab.1.jobs_hidden=true pane.1.visible=false pane.2.visible=false pane.0.visible=true focused_pane=0",
			"toggle-jobs",
			"wait tab.1.jobs_hidden=false pane.1.visible=true pane.2.visible=true",
			// Zoomed on the agent, a new job stays out of sight.
			"zoom",
			"wait zoomed_pane=0",
			`type "$BUNK_GUI_BIN" run -- sh -c 'echo third-job'\r`,
			"wait tab.1.panes.#=4 pane.3.job.state=done zoomed_pane=0 pane.3.visible=false focused_pane=0",
			"quit",
		},
	})
	if tr := g.snap("two").Tree; treeString(tr) != "v(0,h(1,2))" {
		t.Errorf("tree %s, want the agent above its two jobs side by side", treeString(tr))
	}
	for _, p := range g.snap("ended").Panes {
		if text := strings.Join(p.Text, "\n"); strings.Contains(text, "Error:") {
			t.Errorf("pane %d shows an error line: %q", p.ID, text)
		}
	}
	running := g.snap("running")
	for _, p := range running.Panes {
		if p.ID == 1 && (p.Rect == nil || p.Rows >= running.Panes[0].Rows) {
			t.Errorf("job pane %+v: want it below, smaller than the agent's", p.Rect)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("job root after the run: %s, %v", strings.Join(names, " "), err)
	}
}
