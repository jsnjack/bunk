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
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"bunk/internal/jobs"
	"bunk/internal/session"
)

// maxJobPanes is how many job panes an agent gets before a new job of its
// takes the place of a finished one.
const maxJobPanes = 3

// jobPane is what a job pane shows besides its terminal.
type jobPane struct {
	owner *Pane    // the pane of the agent that ran the command
	dir   string   // the job directory
	title string   // --title, else the command
	argv  []string // the command
	cwd   string   // and its directory
	seq   int      // the window's count of job panes when this one opened
	ended bool     // job-attach has exited
	exit  int      // its exit status, the command's, once ended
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
	args := []string{exe, "job-attach", dir}
	t := owner.tab
	var np *Pane
	if old := reusedJobPane(t.panes(), owner, j.Argv, j.Cwd, t.focus, t.zoom); old != nil {
		slog.Debug("jobs: job takes a finished job's pane", "old", old.id, "title", old.job.title)
		np = a.replaceJob(old, owner, args)
	} else {
		np = a.splitJob(owner, args)
	}
	if np == nil {
		return
	}
	a.jobSeq++
	np.job = &jobPane{owner: owner, dir: dir, title: j.Title, argv: j.Argv, cwd: j.Cwd, seq: a.jobSeq}
	slog.Debug("jobs: job pane", "pane", np.id, "owner", owner.id, "title", j.Title)
	np.syncBadges()
}

// reusedJobPane picks the finished job pane of owner's, among panes, whose
// place a new job of owner's running argv in cwd takes: the pane that ran
// the same command, else, once owner has maxJobPanes job panes, the oldest
// whose job succeeded, then the oldest whose job failed. A running job and
// the panes in keep (the focused and the zoomed pane) keep their place.
// It is nil when the new job gets a pane of its own.
func reusedJobPane(panes []*Pane, owner *Pane, argv []string, cwd string, keep ...*Pane) *Pane {
	var same, done, failed *Pane
	count := 0
	older := func(p, than *Pane) bool { return than == nil || p.job.seq < than.job.seq }
	for _, p := range panes {
		if p == nil || p.job == nil || p.job.owner != owner || p.removeOnce {
			continue
		}
		count++
		if !p.job.ended || slices.Contains(keep, p) {
			continue
		}
		switch {
		case slices.Equal(p.job.argv, argv) && p.job.cwd == cwd:
			if older(p, same) {
				same = p
			}
		case p.job.exit == 0:
			if older(p, done) {
				done = p
			}
		default:
			if older(p, failed) {
				failed = p
			}
		}
	}
	switch {
	case same != nil:
		return same
	case count < maxJobPanes:
		return nil
	case done != nil:
		return done
	}
	return failed
}

// replaceJob starts a job pane for owner running args in the place of old,
// a finished job pane, and closes old. The layout and the focus stay.
func (a *App) replaceJob(old, owner *Pane, args []string) *Pane {
	t := old.tab
	n := t.find(old)
	if n == nil {
		return nil
	}
	np := a.newPane(t, args, owner.s.Cwd(), old.cols, old.rows)
	if np == nil {
		return nil
	}
	a.win.SetFocus(nil) // see closePane
	t.replace(n, np.frame)
	n.pane = np
	a.removePane(old)
	t.syncVisible()
	if t.focus != nil && a.active == t {
		t.focus.widget.GrabFocus()
	}
	t.restyle()
	a.refreshChrome()
	return np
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
// below it, which then share the width equally.
func (a *App) splitJob(owner *Pane, args []string) *Pane {
	t := owner.tab
	last := t.lastJobOf(owner)
	if last == nil {
		return a.insertPane(owner, args, true, 0.7, false)
	}
	// The row's node stays the row's when it becomes the new split.
	row := jobRow(t.find(last))
	width := gtk.BaseWidget(row.widget()).Width()
	np := a.insertPane(last, args, false, 0.5, false)
	if np != nil {
		balanceJobs(row, width)
	}
	return np
}

// jobRow is the largest part of the tree around n that holds only job
// panes: the row of job panes n is in.
func jobRow(n *node) *node {
	for n.parent != nil && jobsOnly(n.parent) {
		n = n.parent
	}
	return n
}

// balanceJobs gives the panes under n, a part of the tree that holds only
// job panes, equal widths: each side-by-side split shares its width as
// the columns of panes on each side count. width is n's width once laid
// out. GTK scales a laid-out split's position with its width, so such a
// split gets the share of the width it has now; a new split keeps the
// position it is given, so it gets its share of width and, once GTK lays
// it out, of its real width (newPaned).
func balanceJobs(n *node, width int) {
	if n == nil || n.pane != nil {
		return
	}
	if n.vertical {
		balanceJobs(n.a, width)
		balanceJobs(n.b, width)
		return
	}
	ca, cb := jobColumns(n.a), jobColumns(n.b)
	share := float64(ca) / float64(ca+cb)
	at := func(w int) int { return int(math.Round(share * float64(w-1))) } // the divider takes 1 px
	if now := n.paned.Width(); now > 1 {
		n.paned.SetPosition(at(now))
	} else {
		n.ratio = share
		if width > 1 {
			n.paned.SetPosition(at(width))
		}
	}
	left := max(0, at(width))
	balanceJobs(n.a, left)
	balanceJobs(n.b, max(0, width-1-left))
}

// jobColumns is how many panes side by side n holds.
func jobColumns(n *node) int {
	switch {
	case n == nil:
		return 0
	case n.pane != nil:
		return 1
	case n.vertical:
		return max(jobColumns(n.a), jobColumns(n.b))
	}
	return jobColumns(n.a) + jobColumns(n.b)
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

// finishedJobs lists t's job panes whose jobs have ended.
func (t *Tab) finishedJobs() []*Pane {
	var out []*Pane
	for _, p := range t.panes() {
		if p.job != nil && p.job.ended && !p.removeOnce {
			out = append(out, p)
		}
	}
	return out
}

// closeFinishedJobs closes t's job panes whose jobs have ended. A pane
// alone in its tab stays, so the tab stays.
func (a *App) closeFinishedJobs(t *Tab) {
	if t == nil {
		return
	}
	for _, p := range t.finishedJobs() {
		if n := t.find(p); n == nil || n.parent == nil {
			continue
		}
		a.closePane(p)
	}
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
