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

// TestGUIJobPaneReuse: a rerun of a command takes its finished pane; once
// the agent has three job panes, a new job takes the pane of the oldest
// job that succeeded, else of the oldest that failed, and never a running
// job's. The job panes below an agent share the width equally, and the
// pane's menu closes the finished ones.
func TestGUIJobPaneReuse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "bunk-gui", "jobs")
	run := `"$BUNK_GUI_BIN" run --title `
	held := ` -- sh -c 'until [ -e "$STOP" ]; do sleep 0.1; done; echo held'`
	g := runGUI(t, scenario{
		cost: 2,
		args: []string{"--size", "120x30"},
		env:  []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t), "STOP=" + filepath.Join(dir, "stop")},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			"type " + run + `one -- sh -c 'echo one'\r`,
			"wait tab.1.panes.#=2 pane.1.job.state=done focused.line=$",
			// The same command again takes its pane.
			"type " + run + `again -- sh -c 'echo one'\r`,
			"wait tab.1.panes.#=2 pane.2.job.state=done pane.2.job.title=again pane.2.screen~one focused.line=$",
			"snap rerun",
			"type " + run + `two -- sh -c 'exit 1'\r`,
			"wait tab.1.panes.#=3 pane.3.job.state=failed focused.line=$",
			"type " + run + "held" + held + ` &\r`,
			"wait tab.1.panes.#=4 pane.4.job.state=running focused.line=$",
			"wait pane.2.settled=true pane.3.settled=true pane.4.settled=true idle 200ms",
			"snap three",
			// Three job panes: the oldest that succeeded makes room.
			"type " + run + `four -- sh -c 'echo four'\r`,
			"wait tab.1.panes.#=4 pane.5.job.state=done focused.line=$",
			"snap four",
			// The newest that succeeded goes before an older one that failed.
			"type " + run + `five -- sh -c 'echo five'\r`,
			"wait tab.1.panes.#=4 pane.6.job.state=done focused.line=$",
			"snap five",
			"type " + run + "held2" + held + ` &\r`,
			"wait tab.1.panes.#=4 pane.7.job.state=running focused.line=$",
			// With none that succeeded, the one that failed; running jobs stay.
			"type " + run + `eight -- sh -c 'echo eight'\r`,
			"wait tab.1.panes.#=4 pane.8.job.state=done focused.line=$ focused_pane=0",
			"snap eight",
			"click 0 0 3",
			"wait ctx_menu.kind=pane",
			"ctx-item Close finished job panes",
			"wait ctx_menu=null tab.1.panes.#=3 focused_pane=0",
			"wait pane.4.settled=true pane.7.settled=true idle 200ms",
			"snap closed",
			`type touch "$STOP"\r`,
			"wait pane.4.job.state=done pane.7.job.state=done",
			"quit",
		},
	})
	for _, c := range []struct{ snap, tree string }{
		{"rerun", "v(0,2)"},
		{"three", "v(0,h(2,h(3,4)))"},
		{"four", "v(0,h(5,h(3,4)))"},
		{"five", "v(0,h(6,h(3,4)))"},
		{"eight", "v(0,h(7,h(8,4)))"},
		{"closed", "v(0,h(7,4))"},
	} {
		if tr := treeString(g.snap(c.snap).Tree); tr != c.tree {
			t.Errorf("%s: tree %s, want %s", c.snap, tr, c.tree)
		}
	}
	for _, c := range []struct {
		snap string
		ids  []int
	}{{"three", []int{2, 3, 4}}, {"closed", []int{7, 4}}} {
		cols := map[int]int{}
		for _, p := range g.snap(c.snap).Panes {
			cols[p.ID] = p.Cols
		}
		lo, hi := cols[c.ids[0]], cols[c.ids[0]]
		for _, id := range c.ids {
			lo, hi = min(lo, cols[id]), max(hi, cols[id])
		}
		if lo < 10 || hi-lo > 1 {
			t.Errorf("%s: job panes %v have %v columns, want equal widths", c.snap, c.ids, cols)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("job root after the run: %d entries, %v", len(entries), err)
	}
}
