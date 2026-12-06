package main

// Job panes (docs/gui.md, Job panes): an agent runs a long command with
// "bunk-gui run", which keeps a job directory under jobs.Root. Every window
// watches the root, and the one that issued the job's token opens a job
// pane below that token's pane, without taking the focus. The pane runs
// "bunk-gui job-attach DIR", which shows the command's output and passes
// the pane's keys and size back; it exits with the command's status, and
// the pane stays, with a done or failed badge, until the user closes it.

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/diamondburned/gotk4/pkg/gio/v2"

	"bunk/internal/jobs"
	"bunk/internal/session"
)

// jobPane is what a job pane shows besides its terminal.
type jobPane struct {
	owner *Pane  // the pane of the agent that ran the command
	dir   string // the job directory
	title string // --title, else the command
	ended bool   // job-attach has exited
	exit  int    // its exit status, the command's, once ended
}

// watchJobs opens job panes for the jobs that this window's panes start.
func (a *App) watchJobs() {
	root := jobs.Root(os.Getenv)
	if err := jobs.Prepare(root); err != nil {
		slog.Warn("jobs: no job panes", "root", root, "err", err)
		return
	}
	jobs.RemoveStale(root, time.Now())
	mon, err := gio.NewFileForPath(root).MonitorDirectory(context.Background(), gio.FileMonitorWatchMoves)
	if err != nil {
		slog.Warn("jobs: no job panes", "root", root, "err", err)
		return
	}
	a.jobsRoot, a.jobsMonitor = root, mon
	gio.BaseFileMonitor(mon).ConnectChanged(func(file, other gio.Filer, ev gio.FileMonitorEvent) {
		// bunk-gui run and bunk-gui tab rename a complete directory into
		// place; bunk-gui tab removes its request once it has its reply.
		var name string
		gone := false
		switch ev {
		case gio.FileMonitorEventRenamed:
			if other != nil {
				name = other.Basename()
			}
		case gio.FileMonitorEventMovedIn, gio.FileMonitorEventCreated:
			if file != nil {
				name = file.Basename()
			}
		case gio.FileMonitorEventDeleted, gio.FileMonitorEventMovedOut:
			if file != nil {
				name, gone = file.Basename(), true
			}
		}
		switch {
		case jobs.IsJobName(name) && !gone:
			a.openJob(filepath.Join(root, name))
		case jobs.IsRequestName(name) && gone:
			a.tabRequestGone(filepath.Join(root, name))
		case jobs.IsRequestName(name):
			a.takeTabRequest(filepath.Join(root, name))
		}
	})
}

// openJob opens a job pane for the job in dir when one of this window's
// panes started it.
func (a *App) openJob(dir string) {
	if a.finished || a.jobsOpened[dir] {
		return
	}
	j, err := jobs.Open(a.jobsRoot, dir)
	if err != nil {
		slog.Debug("jobs: not a job", "dir", dir, "err", err)
		return
	}
	owner := a.paneByToken(j.Token)
	if owner == nil {
		return // another window's
	}
	exe, err := os.Executable()
	if err != nil {
		slog.Warn("jobs: cannot start job-attach", "err", err)
		return
	}
	if a.jobsOpened == nil {
		a.jobsOpened = map[string]bool{}
	}
	a.jobsOpened[dir] = true
	np := a.splitJob(owner, []string{exe, "job-attach", dir})
	if np == nil {
		return
	}
	np.job = &jobPane{owner: owner, dir: dir, title: j.Title}
	slog.Debug("jobs: job pane", "pane", np.id, "owner", owner.id, "title", j.Title)
	np.syncBadges()
}

// paneByToken is the live pane that holds the notify token, or nil.
func (a *App) paneByToken(token string) *Pane {
	if token == "" {
		return nil
	}
	for _, p := range a.panes {
		if p != nil && !p.removeOnce && p.token == token {
			return p
		}
	}
	return nil
}

// splitJob opens a job pane for owner without moving the focus: below
// owner, with a third of its height, or beside the job panes already
// below it.
func (a *App) splitJob(owner *Pane, args []string) *Pane {
	t := owner.tab
	if last := t.lastJobOf(owner); last != nil {
		return a.insertPane(last, args, false, 0.5, false)
	}
	return a.insertPane(owner, args, true, 0.7, false)
}

// lastJobOf is the last job pane of owner's in tree order, or nil.
func (t *Tab) lastJobOf(owner *Pane) *Pane {
	var last *Pane
	for _, p := range t.panes() {
		if p.job != nil && p.job.owner == owner && !p.removeOnce {
			last = p
		}
	}
	return last
}

// jobEnded records that a job pane's job-attach exited, with the
// command's status, and keeps the pane.
func (a *App) jobEnded(p *Pane) {
	if p.job.ended {
		return
	}
	p.job.ended = true
	p.job.exit = -1
	if ps := p.s.Cmd.ProcessState; ps != nil {
		p.job.exit = ps.ExitCode()
	}
	jobs.Remove(a.jobsRoot, p.job.dir)
	p.syncBadges()
	a.refreshChrome()
}

// jobMark is the command badge of a job pane: the job's title, running
// until it ends, then done or failed.
func (j *jobPane) mark() (session.AgentState, string) {
	switch {
	case !j.ended:
		return session.AgentWorking, j.title
	case j.exit == 0:
		return session.AgentDone, j.title
	}
	return session.AgentFailed, j.title
}

// hasJobs reports whether t holds a job pane.
func (t *Tab) hasJobs() bool {
	for _, p := range t.panes() {
		if p.job != nil {
			return true
		}
	}
	return false
}

// toggleJobs hides t's job panes, or shows them again.
func (a *App) toggleJobs(t *Tab) {
	if t == nil || !t.hasJobs() || jobsOnly(t.root) {
		return // nothing would be left to show
	}
	t.jobsHidden = !t.jobsHidden
	t.syncVisible()
	if t.jobsHidden && t.focus != nil && t.focus.job != nil {
		next := t.focus.job.owner
		if next == nil || next.removeOnce || next.tab != t {
			next = t.firstShown()
		}
		if next != nil {
			t.focus = next
			if a.active == t {
				next.widget.GrabFocus()
			}
		}
	}
	a.refreshChrome()
}

// jobsLabel names the job panes' menu item.
func jobsLabel(t *Tab) string {
	if t != nil && t.jobsHidden {
		return "Show job panes"
	}
	return "Hide job panes"
}

// syncVisible shows t's panes as its zoom and its hidden job panes say:
// a zoomed pane alone, else every pane but hidden job panes. A part of
// the tree that holds only job panes hides as one, so its divider goes
// with it.
func (t *Tab) syncVisible() {
	var walk func(n *node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		n.widget().(interface{ SetVisible(bool) }).SetVisible(true)
		walk(n.a)
		walk(n.b)
	}
	walk(t.root)
	hide := func(n *node) { n.widget().(interface{ SetVisible(bool) }).SetVisible(false) }
	if t.zoom != nil {
		for c := t.find(t.zoom); c != nil && c.parent != nil; c = c.parent {
			sib := c.parent.a
			if sib == c {
				sib = c.parent.b
			}
			hide(sib)
		}
		return
	}
	if !t.jobsHidden {
		return
	}
	var hideJobs func(n *node)
	hideJobs = func(n *node) {
		if n == nil || n.pane != nil {
			return
		}
		for _, c := range []*node{n.a, n.b} {
			if jobsOnly(c) {
				hide(c)
			} else {
				hideJobs(c)
			}
		}
	}
	if !jobsOnly(t.root) {
		hideJobs(t.root)
	}
}

// jobsOnly reports whether every pane under n is a job pane.
func jobsOnly(n *node) bool {
	if n == nil {
		return false
	}
	if n.pane != nil {
		return n.pane.job != nil
	}
	return jobsOnly(n.a) && jobsOnly(n.b)
}

// shown reports whether p is visible in its tab: no zoom or hidden job
// panes hide it.
func (t *Tab) shown(p *Pane) bool {
	if p == nil || t.find(p) == nil {
		return false
	}
	for n := t.find(p); n != nil; n = n.parent {
		if !n.widget().(interface{ IsVisible() bool }).IsVisible() {
			return false
		}
	}
	return true
}

// firstShown is the first visible pane of t, or nil.
func (t *Tab) firstShown() *Pane {
	for _, p := range t.panes() {
		if t.shown(p) {
			return p
		}
	}
	return nil
}
