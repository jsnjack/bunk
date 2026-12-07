package main

import "testing"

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
