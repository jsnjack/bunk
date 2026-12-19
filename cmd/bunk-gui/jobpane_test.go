package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"bunk/internal/badges"
	"bunk/internal/vt10x"
)

// TestReusedJobPane: a new job takes the pane of a finished job that ran
// the same command; once its agent has maxJobPanes job panes, the oldest
// pane whose job succeeded, then the oldest whose job failed. Running
// jobs, the focused and the zoomed pane, and other agents' jobs keep their
// panes.
func TestReusedJobPane(t *testing.T) {
	agent, other := &Pane{id: 0}, &Pane{id: 99}
	type job struct {
		owner   *Pane
		cmd     string
		cwd     string
		running bool
		exit    int
	}
	tabOf := func(jobs []job) []*Pane {
		panes := []*Pane{agent}
		for i, j := range jobs {
			panes = append(panes, &Pane{id: i + 1, job: &jobPane{owner: j.owner, argv: []string{"sh", "-c", j.cmd},
				cwd: j.cwd, seq: i + 1, ended: !j.running, exit: j.exit}})
		}
		return panes
	}
	for _, c := range []struct {
		name string
		jobs []job
		cmd  string
		cwd  string
		keep []int
		want int // the pane id, -1 for a pane of its own
	}{
		{name: "no jobs", cmd: "make check", want: -1},
		{name: "the same command", jobs: []job{{agent, "make test", "/r", false, 0}, {agent, "make check", "/r", false, 2}},
			cmd: "make check", cwd: "/r", want: 2},
		{name: "the same command elsewhere", jobs: []job{{agent, "make check", "/s", false, 0}},
			cmd: "make check", cwd: "/r", want: -1},
		{name: "the same command still running", jobs: []job{{agent, "make check", "/r", true, 0}},
			cmd: "make check", cwd: "/r", want: -1},
		{name: "below the limit", jobs: []job{{agent, "a", "", false, 0}, {agent, "b", "", false, 0}},
			cmd: "c", want: -1},
		{name: "the oldest that succeeded", jobs: []job{{agent, "a", "", false, 1}, {agent, "b", "", false, 0}, {agent, "c", "", false, 0}},
			cmd: "d", want: 2},
		{name: "a failed one when none succeeded", jobs: []job{{agent, "a", "", true, 0}, {agent, "b", "", false, 1}, {agent, "c", "", false, 2}},
			cmd: "d", want: 2},
		{name: "all running", jobs: []job{{agent, "a", "", true, 0}, {agent, "b", "", true, 0}, {agent, "c", "", true, 0}},
			cmd: "a", want: -1},
		{name: "focused and zoomed panes stay", jobs: []job{{agent, "a", "", false, 0}, {agent, "b", "", false, 0}, {agent, "c", "", false, 0}},
			cmd: "a", keep: []int{1, 2}, want: 3},
		{name: "another agent's jobs", jobs: []job{{other, "a", "", false, 0}, {other, "b", "", false, 0}, {agent, "c", "", false, 0}},
			cmd: "a", want: -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			panes := tabOf(c.jobs)
			var keep []*Pane
			for _, id := range c.keep {
				keep = append(keep, panes[id])
			}
			got := reusedJobPane(panes, agent, []string{"sh", "-c", c.cmd}, c.cwd, keep...)
			switch {
			case got == nil && c.want != -1:
				t.Errorf("a pane of its own, want pane %d's", c.want)
			case got != nil && got.id != c.want:
				t.Errorf("pane %d's, want %d", got.id, c.want)
			}
		})
	}
}

// TestParseJobDelays: --job-delays takes three or four durations; 0 turns
// one off, and a missing fourth is 0.
func TestParseJobDelays(t *testing.T) {
	d, err := parseJobDelays(defaultJobDelays)
	if err != nil || d != (jobDelays{2 * time.Second, 5 * time.Second, 1500 * time.Millisecond, time.Minute}) {
		t.Errorf("default: %+v, %v", d, err)
	}
	if d, err := parseJobDelays("0, 0,0"); err != nil || d != (jobDelays{}) {
		t.Errorf("zeros: %+v, %v", d, err)
	}
	if d, err := parseJobDelays("1s,2s,3s,4s"); err != nil || d.away != 4*time.Second {
		t.Errorf("four: %+v, %v", d, err)
	}
	for _, bad := range []string{"", "1s,2s", "1s,2s,3s,4s,5s", "1s,-2s,3s", "1s,x,3s", "1s,2s,3s,-4s"} {
		if _, err := parseJobDelays(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// TestSuperseded: a success supersedes a failure of the same agent's that
// ended before it started, in the same directory or one inside or above
// it; never a running job, a success, another agent's failure or one that
// overlaps it. Without Run's times it goes by the window's.
func TestSuperseded(t *testing.T) {
	agent, other := &Pane{id: 1}, &Pane{id: 2}
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	failed := func(cwd string, from, to int) *jobPane {
		return &jobPane{owner: agent, cwd: cwd, ended: true, exit: 2, cmdStart: at(from), cmdEnd: at(to)}
	}
	fix := &jobPane{owner: agent, cwd: "/src/bunk", ended: true, cmdStart: at(10), cmdEnd: at(12)}
	for _, c := range []struct {
		name string
		f    *jobPane
		want bool
	}{
		{"same directory", failed("/src/bunk", 0, 5), true},
		{"ended as it started", failed("/src/bunk", 0, 10), true},
		{"a directory inside", failed("/src/bunk/cmd/bunk-gui", 0, 5), true},
		{"a directory above", failed("/src", 0, 5), true},
		{"a sibling", failed("/src/bunk-other", 0, 5), false},
		{"another checkout", failed("/tmp/wt/bunk", 0, 5), false},
		{"no directory", failed("", 0, 5), false},
		{"overlaps it", failed("/src/bunk", 0, 11), false},
		{"after it", failed("/src/bunk", 13, 14), false},
		{"another agent's", &jobPane{owner: other, cwd: "/src/bunk", ended: true, exit: 2, cmdEnd: at(5)}, false},
		{"still running", &jobPane{owner: agent, cwd: "/src/bunk", cmdStart: at(0)}, false},
		{"a success", &jobPane{owner: agent, cwd: "/src/bunk", ended: true, cmdEnd: at(5)}, false},
		{"exit unknown", &jobPane{owner: agent, cwd: "/src/bunk", ended: true, exit: -1, cmdEnd: at(5)}, true},
		{"itself", fix, false},
		{"by the window's times", &jobPane{owner: agent, cwd: "/src/bunk", ended: true, exit: 2, end: at(5)}, false},
	} {
		if got := superseded(c.f, fix); got != c.want {
			t.Errorf("%s: superseded %v, want %v", c.name, got, c.want)
		}
	}
	// Without Run's times, the window's: the pane opened, job-attach exited.
	byWindow := &jobPane{owner: agent, cwd: "/src/bunk", ended: true, start: at(10), end: at(12)}
	if f := (&jobPane{owner: agent, cwd: "/src/bunk", ended: true, exit: 2, start: at(0), end: at(5)}); !superseded(f, byWindow) {
		t.Error("by the window's times: not superseded")
	}
	if f := (&jobPane{owner: agent, cwd: "/src/bunk", ended: true, exit: 2, start: at(0), end: at(11)}); superseded(f, byWindow) {
		t.Error("by the window's times, overlapping: superseded")
	}
}

// TestRelatedDirs: the same directory, or one inside the other, by whole
// path elements.
func TestRelatedDirs(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/src/bunk", "/src/bunk", true},
		{"/src/bunk/", "/src/bunk", true},
		{"/src/bunk/cmd", "/src/bunk", true},
		{"/src", "/src/bunk/cmd", true},
		{"/", "/src", true},
		{"/src/bunk", "/src/bunk-gui", false},
		{"/src/a", "/src/b", false},
		{"", "/src", false},
		{"", "", false},
	} {
		if got := relatedDirs(c.a, c.b); got != c.want {
			t.Errorf("relatedDirs(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// TestJobWaits: a quiet command waits for input when its cursor shows
// after a prompt on its line, or it runs on the alternate screen; not
// after a progress line, at the start of a line, or with the cursor
// hidden.
func TestJobWaits(t *testing.T) {
	for _, c := range []struct {
		name, out string
		want      bool
	}{
		{"question", "Building\r\nProceed with install? ", true},
		{"y/N", "Continue [y/N] ", true},
		{"password", "Password:", true},
		{"choice", "(yes/no) ", true},
		{"shell prompt", "$ ", true},
		{"arrow", "> ", true},
		{"full screen", "\x1b[?1049hmenu", true},
		{"output ended its line", "ok  bunk/internal/jobs 0.4s\r\n", false},
		{"progress", "Downloading 45%", false},
		{"dots", "Building...", false},
		{"redrawn progress", "\r[=====>   ] 60%", false},
		{"cursor hidden", "\x1b[?25lSelect: ", false},
		{"nothing", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			term := vt10x.New(vt10x.WithSize(40, 5))
			if _, err := term.Write([]byte(c.out)); err != nil {
				t.Fatal(err)
			}
			if got := jobWaits(term); got != c.want {
				t.Errorf("jobWaits after %q = %v, want %v", c.out, got, c.want)
			}
		})
	}
}

// TestLastLines: the peek shows the last lines before the blank ones at
// the end, each cut to its width with an ellipsis.
func TestLastLines(t *testing.T) {
	rows := []string{"one", "two", "three", "", "four is long", "", ""}
	got := lastLines(rows, 3, 8)
	want := []string{"three", "", "four is…"}
	if !slices.Equal(got, want) {
		t.Errorf("lastLines = %q, want %q", got, want)
	}
	if got := lastLines([]string{"", ""}, 3, 8); len(got) != 0 {
		t.Errorf("blank screen: %q", got)
	}
	if got := lastLines([]string{"完了しました"}, 1, 7); got[0] != "完了し…" {
		t.Errorf("wide: %q", got)
	}
}

// TestJobVisibility: job panes that wait to show, or that the user hid,
// are out of sight, take no width in their row and, except one about to
// show, are badges on their agent's pane, the newest badges.MaxJobs.
func TestJobVisibility(t *testing.T) {
	tab := &Tab{}
	agent := &Pane{id: 0, tab: tab}
	mk := func(id int, j jobPane) *Pane {
		j.owner, j.seq, j.title, j.id = agent, id, fmt.Sprint("job", id), id
		p := &Pane{id: id, tab: tab, job: &j}
		j.pane = p
		return p
	}
	pending, ghost, shown := mk(1, jobPane{pending: true}), mk(2, jobPane{ghost: true}), mk(3, jobPane{})
	row := &node{a: &node{pane: pending}, b: &node{a: &node{pane: ghost}, b: &node{pane: shown}}}
	tab.root = &node{a: &node{pane: agent}, b: row}
	if !tab.outOfSight(row.a) || !tab.outOfSight(row.b.a) || tab.outOfSight(row.b) || tab.outOfSight(row) {
		t.Error("out of sight: want the pending and the ghost job, not the row")
	}
	if n := jobColumns(row); n != 1 {
		t.Errorf("columns %d, want 1: only the shown job", n)
	}
	ids := func(js []*jobPane) []int {
		var out []int
		for _, j := range js {
			out = append(out, j.id)
		}
		return out
	}
	if got := ids(tab.jobBadges(agent)); !slices.Equal(got, []int{2}) {
		t.Errorf("badges %v, want the ghost job", got)
	}
	tab.jobsHidden = true
	if !tab.outOfSight(row) {
		t.Error("hidden job panes: the row is out of sight")
	}
	if got := ids(tab.jobBadges(agent)); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("badges while hidden %v, want 2 and 3, not the pending job", got)
	}
	tab.jobsHidden = false
	var more []*Pane
	for i := 4; i < 4+badges.MaxJobs; i++ {
		more = append(more, mk(i, jobPane{ghost: true}))
	}
	for _, p := range more {
		row = &node{a: row, b: &node{pane: p}}
	}
	tab.root = &node{a: &node{pane: agent}, b: row}
	var newest []int
	for i := 4; i < 4+badges.MaxJobs; i++ {
		newest = append(newest, i)
	}
	if got := ids(tab.jobBadges(agent)); !slices.Equal(got, newest) {
		t.Errorf("badges %v, want the newest %d", got, badges.MaxJobs)
	}
	// The tree's order is not the order the jobs opened in.
	tree := &node{pane: agent}
	for _, id := range []int{9, 3, 7, 1, 5, 8, 12, 2, 11, 10} {
		tree = &node{a: tree, b: &node{pane: mk(id, jobPane{ghost: true})}}
	}
	tab.root = tree
	if got := ids(tab.jobBadges(agent)); !slices.Equal(got, []int{3, 5, 7, 8, 9, 10, 11, 12}) {
		t.Errorf("badges %v, want 3 5 7 8 9 10 11 12: the newest, oldest first", got)
	}
	// A ghost that failed keeps its badge once its pane has closed
	// (retireGhost), in the order the jobs opened, and counts once while
	// its pane is still in the tree.
	failed := mk(6, jobPane{ghost: true, ended: true, exit: 1})
	failed.job.pane = nil
	agent.endedJobs = []*jobPane{failed.job}
	if got := ids(tab.jobBadges(agent)); !slices.Equal(got, []int{5, 6, 7, 8, 9, 10, 11, 12}) {
		t.Errorf("badges %v, want 5 6 7 8 9 10 11 12: the failed ghost among the newest", got)
	}
	tab.root = &node{a: &node{pane: agent}, b: &node{pane: failed}}
	if got := ids(tab.jobBadges(agent)); !slices.Equal(got, []int{6}) {
		t.Errorf("badges %v, want the failed ghost once", got)
	}
}

// TestInSight checks the tree the collapsed rail draws: without the job
// panes out of sight, so a hidden job pane is no split in its ring or map.
func TestInSight(t *testing.T) {
	tab := &Tab{}
	agent := &Pane{id: 0, tab: tab}
	mk := func(id int, j jobPane) *Pane {
		j.owner, j.id = agent, id
		p := &Pane{id: id, tab: tab, job: &j}
		j.pane = p
		return p
	}
	var ids func(n *node) string
	ids = func(n *node) string {
		if n.pane != nil {
			return fmt.Sprint(n.pane.id)
		}
		sep := "|"
		if n.vertical {
			sep = "/"
		}
		return "(" + ids(n.a) + sep + ids(n.b) + ")"
	}
	other := &Pane{id: 4, tab: tab}
	pending, ghost, shown := mk(1, jobPane{pending: true}), mk(2, jobPane{ghost: true}), mk(3, jobPane{})
	row := &node{a: &node{pane: pending}, b: &node{a: &node{pane: ghost}, b: &node{pane: shown}}}
	tab.root = &node{vertical: true, a: &node{a: &node{pane: agent}, b: &node{pane: other}}, b: row}
	if got := ids(tab.inSight()); got != "((0|4)/3)" {
		t.Errorf("in sight %s, want ((0|4)/3): the shown job below the agents", got)
	}
	if got := len(tab.inSight().panes()); got != 3 {
		t.Errorf("%d panes in sight, want 3", got)
	}
	tab.jobsHidden = true
	if got := ids(tab.inSight()); got != "(0|4)" {
		t.Errorf("hidden job panes: in sight %s, want (0|4)", got)
	}
	tab.root = row // nothing but job panes: the tab shows them all
	if got := tab.inSight(); got != row {
		t.Errorf("only hidden job panes: in sight %s, want the whole tree", ids(got))
	}
	tab.jobsHidden = false
	tab.root = &node{pane: agent}
	if got := ids(tab.inSight()); got != "0" {
		t.Errorf("one pane: in sight %s, want 0", got)
	}
}
