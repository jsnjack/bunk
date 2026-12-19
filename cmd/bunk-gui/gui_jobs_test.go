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
		cost:   2,
		config: "jobs = \"panes\"\n",
		args:   []string{"--size", "100x30", "--job-delays", "0,0,0"}, // shown at once, kept
		env:    []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t)},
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
		cost:   2,
		config: "jobs = \"panes\"\n",
		args:   []string{"--size", "120x30", "--job-delays", "0,0,0"}, // shown at once, kept
		env:    []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t), "STOP=" + filepath.Join(dir, "stop")},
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

// TestGUIJobTidy: with jobs = "panes", a job pane shows only
// once its command has run for the reveal delay, so a command that
// succeeds sooner never shows, and it closes the close delay after its
// command succeeds, but not while it has the focus. A failure shows at
// once and stays.
func TestGUIJobTidy(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "bunk-gui", "jobs")
	run := `"$BUNK_GUI_BIN" run --title `
	runGUI(t, scenario{
		cost:   2,
		config: "jobs = \"panes\"\n",
		args:   []string{"--size", "100x30", "--job-delays", "1s,1s,300ms"},
		env:    []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t)},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			// A command that succeeds within the reveal delay never shows.
			"type " + run + `quick -- sh -c 'sleep 0.4; echo quick'; echo "quick-exit-$?"\r`,
			"wait pane.1.job.pending=true pane.1.visible=false pane.0.badge_row!~quick",
			"wait pane.0.screen~quick-exit-0 tab.1.panes.#=1",
			// A longer one shows after it, below the agent, without the focus.
			"type " + run + `slow -- sh -c 'sleep 2; echo slow'; echo "slow-exit-$?"\r`,
			"wait pane.2.job.pending=true pane.2.visible=false",
			"wait pane.2.job.pending=false pane.2.visible=true pane.2.job.state=running focused_pane=0",
			// It stays while the user is in it, and closes once they leave.
			"focus down",
			"wait focused_pane=2 pane.2.job.state=done pane.0.screen~slow-exit-0",
			"sleep 1500ms",
			"wait tab.1.panes.#=2 pane.2.visible=true",
			"focus up",
			"wait focused_pane=0 tab.1.panes.#=1",
			// A failure shows at once and stays.
			"type " + run + `bad -- sh -c 'echo oops; exit 4'; echo "bad-exit-$?"\r`,
			"wait pane.3.job.state=failed pane.3.visible=true pane.0.screen~bad-exit-4 focused_pane=0",
			"sleep 1500ms",
			"wait tab.1.panes.#=2 pane.3.visible=true",
			"quit",
		},
	})
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("job root after the run: %d entries, %v", len(entries), err)
	}
}

// TestGUIJobKeepsFocus: an agent in a tab the user is not looking at
// opens a job pane, reruns its command in it and exits; the keyboard focus
// stays in the pane the user types into in the other tab.
func TestGUIJobKeepsFocus(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "bunk-gui", "jobs")
	run := `"$BUNK_GUI_BIN" run --title `
	g := runGUI(t, scenario{
		cost:   2,
		config: "jobs = \"panes\"\n",
		args:   []string{"--size", "100x30", "--job-delays", "0,0,0", "--tab", ""}, // shown at once, kept
		env:    []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t)},
		script: []string{
			"wait tabs.#=2 selected_tab=1 focused.line=$",
			"type sleep 1; " + run + `one -- sh -c 'echo one'; sleep 1; ` + run + `again -- sh -c 'echo one'; sleep 1; exit\r`,
			"select-tab 2",
			`wait selected_tab=2 focused_pane=1 focused.line=$ keyboard_focus="pane 1"`,
			"wait tab.1.panes.#=2 pane.2.job.state=done",
			"snap opened",
			"wait pane.3.job.state=done pane.3.job.title=again",
			"snap reused",
			"wait tab.1.panes.#=1",
			"snap closed",
			"type echo typed\r",
			"wait pane.1.screen~typed",
			"quit",
		},
	})
	for _, name := range []string{"opened", "reused", "closed"} {
		if s := g.snap(name); s.KeyboardFocus != "pane 1" || s.SelectedTab != 2 {
			t.Errorf("%s: keyboard focus %q in tab %d, want pane 1 in tab 2", name, s.KeyboardFocus, s.SelectedTab)
		}
	}
}

// TestGUIJobAway: finished jobs are news only while someone watches. A
// later success in the same checkout takes away the failures before it:
// a failed ghost's badge and a failed pane the user had shown, but not a
// failure in another checkout. A tab the user leaves keeps its failures
// for the away delay, and a return within it keeps them; past it, its
// finished jobs go, a job that fails there leaves nothing, and a running
// job stays.
func TestGUIJobAway(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "bunk-gui", "jobs")
	other := t.TempDir() // another checkout: not the panes' directory, nor inside it
	run := `"$BUNK_GUI_BIN" run --title `
	runGUI(t, scenario{
		cost: 2,
		args: []string{"--size", "100x30", "--job-delays", "1s,1s,300ms,2s", "--tab", ""},
		env: []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t), "OTHER=" + other,
			"STOP=" + filepath.Join(dir, "stop"), "STOP2=" + filepath.Join(dir, "stop2")},
		script: []string{
			"wait tabs.#=2 selected_tab=1 focused.line=$",
			// A job the user shows, which then fails: its pane stays.
			"type " + run + `held -- sh -c 'until [ -e "$STOP" ]; do sleep 0.1; done; exit 3' &\r`,
			`wait pane.2.job.ghost=true pane.0.badge_row~"● held "`,
			"click-job-badge 1",
			"wait job_peek.job=2",
			"peek-button Show pane",
			"wait job_peek=null pane.2.visible=true focused_pane=0",
			// Two failed ghosts: one here, one in another checkout.
			"type " + run + `bad -- sh -c 'exit 4'; (cd "$OTHER" && ` + run + `elsewhere -- sh -c 'exit 5')\r`,
			`wait tab.1.jobs="✕ bad ✕ elsewhere" focused.line=$`,
			`type touch "$STOP"\r`,
			"wait pane.2.job.state=failed pane.2.visible=true",
			"sleep 1500ms",
			"wait pane.2.visible=true tab.1.panes.#=2",
			// A success here supersedes the failures here, not the other.
			"type " + run + `fix -- sh -c 'echo fixed-line'\r`,
			"wait pane.0.screen~fixed-line focused.line=$",
			`wait tab.1.panes.#=1 tab.1.jobs="✕ elsewhere"`,
			// Back within the away delay: the failure stays.
			"select-tab 2",
			"wait selected_tab=2",
			"sleep 1s",
			"select-tab 1",
			"wait selected_tab=1",
			"sleep 2500ms",
			`wait tab.1.jobs="✕ elsewhere"`,
			// Away past it: the failure goes, a running job stays, and a
			// job that fails then leaves nothing.
			"type " + run + `long -- sh -c 'until [ -e "$STOP2" ]; do sleep 0.1; done' & sleep 4; ` + run + `late -- sh -c 'exit 6'; echo "late-exit-$?"\r`,
			"select-tab 2",
			`wait selected_tab=2 focused_pane=1 tab.1.jobs="●1"`,
			"wait pane.0.screen~late-exit-6",
			"sleep 500ms",
			`wait tab.1.jobs="●1" tab.1.panes.#=2`,
			// The running job succeeds there: it goes at once.
			`type touch "$STOP2"\r`,
			`wait tab.1.panes.#=1 tab.1.jobs=""`,
			"select-tab 1",
			"wait selected_tab=1 pane.0.badges.#=0",
			"quit",
		},
	})
}

// TestGUIJobBadges: with jobs = "badges", the default, a job is a badge on its agent's
// pane; a click on it peeks at the job's last lines, and Show pane opens
// the job pane. A job that waits for input shows its pane by itself. A
// success closes the job, a failure stays as a badge until the peek
// closes it.
func TestGUIJobBadges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "bunk-gui", "jobs")
	run := `"$BUNK_GUI_BIN" run --title `
	g := runGUI(t, scenario{
		cost: 2,
		args: []string{"--size", "100x30", "--job-delays", "1s,1s,300ms"},
		env:  []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t), "STOP=" + filepath.Join(dir, "stop")},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			"type " + run + `held -- sh -c 'echo held-line; until [ -e "$STOP" ]; do sleep 0.1; done' &\r`,
			// The agent gets the job's output as text, past its prompt.
			`wait pane.1.job.ghost=true pane.1.visible=false pane.0.badge_row~"● held " pane.0.screen~held-line`,
			"sleep 1500ms",
			"wait pane.1.visible=false",
			"snap ghost",
			// The peek shows how it goes; Show pane opens its pane.
			"click-job-badge 1",
			`wait job_peek.job=1 job_peek.head~"held · running" job_peek.text~held-line job_peek.close=false`,
			"peek-button Show pane",
			"wait job_peek=null pane.1.visible=true pane.1.job.ghost=false pane.0.badge_row!~held focused_pane=0",
			`type touch "$STOP"\r`,
			"wait pane.1.job.state=done",
			"wait tab.1.panes.#=1",
			// A job that waits for input shows its pane by itself.
			"type " + run + `ask -- sh -c 'printf "Proceed? [y/N] "; read a; echo "got-$a"'\r`,
			`wait pane.2.job.waiting=true pane.2.visible=true pane.2.badge_row~"ask needs you" focused_pane=0`,
			"focus down",
			`type y\r`,
			"wait pane.2.job.waiting=false pane.2.job.state=done pane.0.screen~got-y",
			"focus up",
			"wait focused_pane=0 tab.1.panes.#=1",
			// A failure keeps its badge, past the close delay, but not its
			// pane; a rerun takes the badge's place.
			`type printf '%s-out\n' first > msg\r`,
			"type " + run + `bad -- sh -c 'cat msg; exit 4'\r`,
			`wait pane.0.screen~first-out focused.line=$ tab.1.panes.#=1 pane.0.badge_row~"bad failed"`,
			"sleep 1500ms",
			`wait tab.1.panes.#=1 pane.0.badge_row~"bad failed"`,
			`type printf '%s-out\n' second > msg\r`,
			"type " + run + `bad -- sh -c 'cat msg; exit 4'\r`,
			`wait pane.0.screen~second-out focused.line=$ tab.1.panes.#=1`,
			"snap rerun",
			// Its peek shows the lines kept from its pane; Close drops it.
			"click-job-badge 1",
			`wait job_peek.job=4 job_peek.head~"exit 4" job_peek.text~second-out job_peek.show=false job_peek.close=true`,
			"peek-button Close",
			"wait job_peek=null tab.1.panes.#=1 pane.0.badge_row!~bad",
			"quit",
		},
	})
	ghost := g.snap("ghost")
	for _, p := range ghost.Panes {
		if p.ID != 0 {
			continue
		}
		var job *badgeReport
		for i := range p.Badges {
			if p.Badges[i].Job == 1 {
				job = &p.Badges[i]
			}
		}
		if job == nil || job.Role != "job-running" {
			t.Errorf("agent pane's badges %+v: want a running job badge", p.Badges)
		}
	}
	if tr := treeString(ghost.Tree); tr != "v(0,1)" {
		t.Errorf("tree %s: want the ghost job below its agent", tr)
	}
	// The rail draws the tab as the one pane in sight, not as a split.
	if tab := ghost.tab(t, 1); strings.Count(tab.Ring, "@") != 1 || tab.Map != "" {
		t.Errorf("ghost job: ring %q, map %q; want one closed ring and no map", tab.Ring, tab.Map)
	}
	rerun := g.snap("rerun")
	for _, p := range rerun.Panes {
		if p.ID != 0 {
			continue
		}
		var jobs []string
		for _, b := range p.Badges {
			if b.Job > 0 {
				jobs = append(jobs, b.Text)
			}
		}
		if len(jobs) != 1 || !strings.Contains(jobs[0], "bad failed") {
			t.Errorf("agent pane's job badges after a rerun %q: want one, bad failed", jobs)
		}
	}
}

// TestGUIJobTray runs more jobs than a narrow pane has room for: the one
// that failed keeps its badge beside the agent, three running ones theirs,
// and the tray counts the rest, with the hand pointer over it. The tray
// opens the list of every job, the failed one first; Close finished there
// drops it. The rail names the failure and counts the rest.
func TestGUIJobTray(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "bunk-gui", "jobs")
	g := runGUI(t, scenario{
		cost: 2,
		args: []string{"--size", "40x16", "--job-delays", "1s,1s,300ms"},
		env:  []string{"BUNK_GUI_JOBS_DIR=" + root, "BUNK_GUI_BIN=" + guiBinary(t), "STOP=" + filepath.Join(dir, "stop")},
		script: []string{
			"wait tabs.#=1 focused.line=$",
			`type for i in 1 2 3 4 5; do "$BUNK_GUI_BIN" run --title job$i -- sh -c 'echo line-$0; until [ -e "$STOP" ]; do sleep 0.1; done' $i & done\r`,
			`type "$BUNK_GUI_BIN" run --title bad -- sh -c 'echo bad-line; exit 2'\r`,
			// 40 cells: the failure by name, three running jobs, the tray.
			`wait pane.0.badges.#=5 pane.0.badges.0.text=" ✕ bad " pane.0.badges.4.role=job-tray pane.0.badges.4.text=" ●2 "`,
			`wait tab.1.jobs="✕ bad  ●5"`,
			"hover-job-badge tray",
			"wait pane.0.cursor=pointer",
			"snap tray",
			"click-job-badge tray",
			`wait job_peek.job=0 job_peek.head="6 jobs" job_peek.list.#=6 job_peek.list.0.text~"bad · exit 2" job_peek.list.0.close=true`,
			`wait job_peek.list.1.text~"· running" job_peek.list.1.last~line- job_peek.list.1.close=false job_peek.close_finished=true`,
			"snap list", "shot tray.png", "shot list.png peek",
			"peek-button Close finished",
			`wait job_peek=null pane.0.badges.#=5 tab.1.jobs="●5"`,
			`type touch "$STOP"\r`,
			"wait tab.1.panes.#=1 pane.0.badges.#=0",
			"quit",
		},
	})
	list := g.snap("list")
	if pk := list.JobPeek; pk == nil || len(pk.List) != 6 {
		t.Fatalf("job list %+v: want six rows", pk)
	}
	for i, r := range list.JobPeek.List[1:] {
		if !strings.HasPrefix(r.Text, "● job") || r.Close || !r.Show {
			t.Errorf("row %d %+v: want a running job with Show pane, no Close", i+1, r)
		}
	}
}
