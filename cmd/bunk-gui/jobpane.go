package main

// Job panes (docs/gui.md, Job panes): an agent runs a long command with
// "bunk-gui run", which keeps a job directory under jobs.Root. Every window
// watches the root, and the one that issued the job's token opens a job
// pane below that token's pane, without taking the focus. The pane runs
// "bunk-gui job-attach DIR", which shows the command's output and passes
// the pane's keys and size back; it exits with the command's status.
//
// The pane is in the tab's tree from the start, but out of sight until it
// shows: with jobs = "panes" once the command has run for a moment, with
// jobs = "badges" when the user asks for it from the job's badge on the
// agent's pane (jobpeek.go). Either way it shows when the command waits
// for input, and it closes a moment after the command succeeds.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"bunk/internal/badges"
	"bunk/internal/jobs"
	"bunk/internal/session"
	"bunk/internal/vt10x"
)

// maxJobPanes is how many job panes an agent gets before a new job of its
// takes the place of a finished one.
const maxJobPanes = 3

// The values of the jobs setting.
const (
	jobsPanes  = "panes"  // a job pane once the command has run a moment
	jobsBadges = "badges" // a badge on the agent's pane, a pane on request
)

// jobDelays are the moments a job pane waits for (--job-delays): reveal,
// how long a command runs before its pane shows with jobs = "panes"; close,
// how long a pane stays after its command succeeded; quiet, how long a
// command is silent before its screen counts as waiting for input
// (jobWaits); away, how long a tab is out of sight before its finished
// jobs go (tidyAway). Zero shows at once, never closes, never asks and
// never tidies.
type jobDelays struct{ reveal, close, quiet, away time.Duration }

// defaultJobDelays is --job-delays' default.
const defaultJobDelays = "2s,5s,1500ms,1m"

// jobPollMs is how often watchJobInput looks at the running jobs.
const jobPollMs = 250

// parseJobDelays reads --job-delays: three or four Go durations,
// comma-separated; without the fourth, away is 0.
func parseJobDelays(s string) (jobDelays, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 && len(parts) != 4 {
		return jobDelays{}, fmt.Errorf("%q: want REVEAL,CLOSE,QUIET[,AWAY]", s)
	}
	var ds [4]time.Duration
	for i, part := range parts {
		d, err := time.ParseDuration(strings.TrimSpace(part))
		if err == nil && d < 0 {
			err = errors.New("negative")
		}
		if err != nil {
			return jobDelays{}, fmt.Errorf("%q: %w", s, err)
		}
		ds[i] = d
	}
	return jobDelays{reveal: ds[0], close: ds[1], quiet: ds[2], away: ds[3]}, nil
}

// jobPane is what a job pane shows besides its terminal. A ghost whose
// command failed outlives its pane as a badge on its agent's pane
// (retireGhost).
type jobPane struct {
	owner *Pane // the pane of the agent that ran the command
	// pane is the job's pane, nil once retireGhost closed it; id is the
	// pane's id, which the report gives.
	pane  *Pane
	id    int
	lines []string // the last lines of its screen when its pane closed
	dir   string   // the job directory
	title string   // --title, else the command
	argv  []string // the command
	cwd   string   // and its directory
	seq   int      // the window's count of job panes when this one opened
	ended bool     // job-attach has exited
	exit  int      // its exit status, the command's, once ended
	// start and end are when the pane opened and when job-attach exited.
	start, end time.Time
	// cmdStart and cmdEnd are when Run started the command (job.json) and
	// recorded its status (the exit file's time), so that superseded can
	// tell which of two jobs ran first; zero when unknown.
	cmdStart, cmdEnd time.Time
	// pending: jobs = "panes", and the command has not yet run for the
	// reveal delay; a command that succeeds by then never shows.
	pending bool
	// ghost: jobs = "badges"; the job shows as a badge on its agent's
	// pane until the user asks for its pane or it waits for input.
	ghost bool
	// waiting: the command waits for input (jobWaits) and has written
	// nothing since; checked is the newest output jobWaits looked at
	// (Pane.outLast).
	waiting bool
	checked int64
	// minutes is how long the job had run when watchJobInput last synced
	// its agent's badges.
	minutes int
	// closeGen is bumped by each closing timer, so an older one leaves the
	// pane alone.
	closeGen int
}

// hidden reports whether the job's pane waits to show: pending or a ghost.
func (j *jobPane) hidden() bool { return j.pending || j.ghost }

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
		// place; jobs.Ask removes its request once it has its reply.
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
			a.requestGone(filepath.Join(root, name))
		case jobs.IsRequestName(name):
			a.takeRequest(filepath.Join(root, name))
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
	jp := &jobPane{owner: owner, dir: dir, title: j.Title, argv: j.Argv, cwd: j.Cwd, start: time.Now(), cmdStart: j.Started}
	owner.dropEndedJobs(func(e *jobPane) bool { return slices.Equal(e.argv, j.Argv) && e.cwd == j.Cwd })
	var np *Pane
	shown := false // a rerun shows where its last run showed
	if old := reusedJobPane(t.panes(), owner, j.Argv, j.Cwd, t.focus, t.zoom); old != nil {
		slog.Debug("jobs: job takes a finished job's pane", "old", old.id, "title", old.job.title)
		shown = !old.job.hidden()
		np = a.replaceJob(old, owner, args)
	} else {
		np = a.splitJob(owner, args)
	}
	if np == nil {
		return
	}
	a.jobSeq++
	jp.seq = a.jobSeq
	np.job, jp.pane, jp.id = jp, np, np.id
	switch {
	case shown:
	case a.settings.Jobs == jobsBadges:
		jp.ghost = true
	case a.cfg.delays.reveal > 0:
		jp.pending = true
		coreglib.TimeoutAdd(uint(a.cfg.delays.reveal.Milliseconds()), func() bool {
			if !np.removeOnce && jp.pending {
				a.showJob(np)
			}
			return false
		})
	}
	if jp.hidden() && owner.cols > 0 {
		// A pane out of sight is never laid out, so it would keep the
		// size of its split, which halves with each job beside it: give
		// its program the agent's width, and the third of its height a
		// first job pane takes. Shown, it takes its real size.
		np.requestResize(owner.cols, max(1, owner.rows*3/10))
	}
	slog.Debug("jobs: job pane", "pane", np.id, "owner", owner.id, "title", j.Title, "pending", jp.pending, "ghost", jp.ghost)
	t.syncJobs()
	a.syncJobBadges(np)
	a.watchJobInput()
}

// showJob shows job pane p, which waited to show, below its agent and
// without the focus. A zoom or hidden job panes still keep it out of
// sight; its badge on the agent's pane then stands for it.
func (a *App) showJob(p *Pane) {
	j := p.job
	if p.removeOnce || !j.hidden() {
		return
	}
	j.pending, j.ghost = false, false
	slog.Debug("jobs: job pane shows", "pane", p.id, "waiting", j.waiting)
	p.tab.syncJobs()
	a.syncJobBadges(p)
	a.refreshChrome()
}

// pinJob shows job pane p because the user asked to (its peek's Show
// pane): whatever keeps it out of sight, a zoom or hidden job panes, ends.
func (a *App) pinJob(p *Pane) {
	if p.removeOnce {
		return
	}
	t := p.tab
	if t.zoom != nil && t.zoom != p {
		t.unzoom()
	}
	t.jobsHidden = false
	p.job.pending, p.job.ghost = false, false
	t.syncJobs()
	a.syncJobBadges(p)
	a.refreshChrome()
}

// syncJobBadges brings the badges of job pane p and of its agent's pane up
// to date: the agent's pane shows the jobs that are out of sight.
func (a *App) syncJobBadges(p *Pane) {
	p.syncBadges()
	if o := p.job.owner; o != nil {
		o.syncBadges()
	}
}

// jobBadges lists the jobs of owner's that its pane shows as badges:
// those whose panes are out of sight, because jobs = "badges", hidden job
// panes or a zoom keep them so, but not one about to show, and the ghosts
// whose panes closed when they failed (Pane.endedJobs); the newest
// badges.MaxJobs, in the order they opened.
func (t *Tab) jobBadges(owner *Pane) []*jobPane {
	var top [badges.MaxJobs]*jobPane
	n := t.collectJobBadges(owner, &top)
	return top[:n:n]
}

// collectJobBadges fills top, oldest first, with the jobs that jobBadges
// lists, keeping the newest, and returns how many it holds. It allocates
// nothing, as the badge sync after every frame must not.
func (t *Tab) collectJobBadges(owner *Pane, top *[badges.MaxJobs]*jobPane) int {
	n := t.collectJobPanes(t.root, owner, top, 0)
	for _, j := range owner.endedJobs {
		n = addJobBadge(top, n, j)
	}
	return n
}

// collectJobPanes adds to top[:n] the job panes under nd that jobBadges
// lists and returns how many top holds.
func (t *Tab) collectJobPanes(nd *node, owner *Pane, top *[badges.MaxJobs]*jobPane, n int) int {
	switch {
	case nd == nil:
		return n
	case nd.pane == nil:
		n = t.collectJobPanes(nd.a, owner, top, n)
		return t.collectJobPanes(nd.b, owner, top, n)
	}
	p := nd.pane
	j := p.job
	if j == nil || j.owner != owner || j.pane != p || p.removeOnce || j.pending ||
		!(j.ghost || t.jobsHidden || t.zoom != nil && t.zoom != p) {
		return n
	}
	return addJobBadge(top, n, j)
}

// addJobBadge adds j to top[:n], kept in the order the jobs opened, and
// returns how many top holds; with top full, the oldest makes room.
func addJobBadge(top *[badges.MaxJobs]*jobPane, n int, j *jobPane) int {
	i := n
	switch {
	case n < len(top):
		n++
	case j.seq < top[0].seq:
		return n // older than every one kept
	default:
		copy(top[:], top[1:]) // the oldest makes room
		i = n - 1
	}
	for ; i > 0 && top[i-1].seq > j.seq; i-- {
		top[i] = top[i-1]
	}
	top[i] = j
	return n
}

// retireGhost closes the pane of job pane p, a ghost whose command failed,
// and keeps the job as a badge on its agent's pane, with the last lines of
// its screen for the peek, until the user closes the badge or a rerun
// takes its place. A hidden pane would only hold the output that the
// agent already has.
func (a *App) retireGhost(p *Pane) {
	j := p.job
	o := j.owner
	if p.removeOnce || !j.ghost || o == nil || o.removeOnce {
		return
	}
	if n := p.tab.find(p); n == nil || n.parent == nil {
		return // closeJob keeps a pane alone in its tab
	}
	p.s.Lock()
	j.lines = lastLines(screenRows(p.s), peekLines, peekCols)
	p.s.Unlock()
	j.pane = nil
	o.endedJobs = append(o.endedJobs, j)
	if len(o.endedJobs) > badges.MaxJobs {
		o.endedJobs = slices.Delete(o.endedJobs, 0, 1)
	}
	slog.Debug("jobs: failed ghost keeps its badge", "pane", p.id, "owner", o.id, "title", j.title)
	a.closeJob(p) // removePane syncs o's badges
}

// dropEndedJobs drops the jobs in p.endedJobs that drop reports, and
// their badges.
func (p *Pane) dropEndedJobs(drop func(*jobPane) bool) {
	n := len(p.endedJobs)
	if p.endedJobs = slices.DeleteFunc(p.endedJobs, drop); len(p.endedJobs) != n {
		p.syncBadges()
	}
}

// closeJobLater closes job pane p, whose command succeeded, once the close
// delay has passed and the user is not in it (jobInUse); it looks again
// after each further delay.
func (a *App) closeJobLater(p *Pane) {
	d := a.cfg.delays.close
	if d <= 0 {
		return
	}
	p.job.closeGen++
	gen := p.job.closeGen
	coreglib.TimeoutAdd(uint(d.Milliseconds()), func() bool {
		if p.removeOnce || p.job.closeGen != gen {
			return false
		}
		if a.jobInUse(p) {
			return true
		}
		a.closeJob(p)
		return false
	})
}

// jobInUse reports whether the user is in job pane p or its tab in a way
// that closing it would disturb: it has the focus or the pointer, is
// scrolled back, holds a selection or is peeked at, or the tab is zoomed
// (closing a pane ends a zoom).
func (a *App) jobInUse(p *Pane) bool {
	t := p.tab
	if t.zoom != nil || t.focus == p || p.pointerIn || p.tv.sbOff > 0 {
		return true
	}
	if pk := a.jobPeek; pk != nil && pk.job == p.job {
		return true
	}
	p.s.Lock()
	sel := p.s.SelText() != ""
	p.s.Unlock()
	return sel
}

// closeJob closes job pane p on its own: not a pane alone in its tab, and
// the keyboard focus stays where it is, say in the document panel.
func (a *App) closeJob(p *Pane) {
	t := p.tab
	if p.removeOnce {
		return
	}
	if n := t.find(p); n == nil || n.parent == nil {
		return
	}
	slog.Debug("jobs: job pane closes", "pane", p.id, "title", p.job.title)
	keep := a.win.Focus()
	outside := keep != nil && !gtk.BaseWidget(keep).IsAncestor(t.holder)
	a.closePane(p)
	if outside {
		gtk.BaseWidget(keep).GrabFocus() // in the tab shown, closePane focuses a pane
	}
}

// watchJobInput looks at the running jobs every jobPollMs while there are
// any: a command that has been quiet for the quiet delay and whose screen
// waits for input (jobWaits) shows its pane, and its badges say needs you
// until it writes again or the user types into it.
func (a *App) watchJobInput() {
	if a.jobsPolling || a.cfg.delays.quiet <= 0 {
		return
	}
	a.jobsPolling = true
	coreglib.TimeoutAdd(jobPollMs, func() bool {
		running := false
		now := time.Now()
		for _, p := range a.panes {
			if a.finished || p == nil || p.removeOnce || p.job == nil || p.job.ended {
				continue
			}
			running = true
			a.checkJobInput(p)
			// A badge's minutes go on while its agent's pane draws nothing.
			if m := p.job.badge(now).Minutes; m != p.job.minutes {
				p.job.minutes = m
				if o := p.job.owner; o != nil && !o.removeOnce {
					o.syncBadges()
				}
			}
		}
		a.jobsPolling = running
		return running
	})
}

// checkJobInput is watchJobInput's look at job pane p.
func (a *App) checkJobInput(p *Pane) {
	j := p.job
	last := p.outLast.Load()
	if last == 0 {
		return
	}
	if monoNs()-last < a.cfg.delays.quiet.Nanoseconds() {
		if j.waiting {
			j.waiting = false
			a.syncJobBadges(p)
		}
		return
	}
	if j.waiting || j.checked == last {
		return
	}
	j.checked = last
	p.s.Lock()
	waits := jobWaits(p.s.Term)
	p.s.Unlock()
	if !waits {
		return
	}
	slog.Debug("jobs: job waits for input", "pane", p.id, "title", j.title)
	j.waiting = true
	if j.hidden() {
		a.showJob(p)
		return
	}
	a.syncJobBadges(p)
}

// jobAnswered records that the user typed into job pane p: it no longer
// counts as waiting for input, whatever the command writes back.
func (a *App) jobAnswered(p *Pane) {
	j := p.job
	j.checked = p.outLast.Load()
	if j.waiting {
		j.waiting = false
		a.syncJobBadges(p)
	}
}

// jobWaits reports whether a quiet command waits for input, as its screen
// shows: a full-screen program, or a visible cursor after a prompt on its
// line (promptLike). The caller holds the session lock.
func jobWaits(t vt10x.Terminal) bool {
	if t.Mode()&vt10x.ModeAltScreen != 0 {
		return true
	}
	if !t.CursorVisible() {
		return false
	}
	cur := t.Cursor()
	cols, rows := t.Size()
	if cur.X <= 0 || cur.Y < 0 || cur.Y >= rows {
		return false
	}
	var b strings.Builder
	for _, gl := range session.CaptureRow(t, cur.Y, min(cur.X, cols)) {
		switch {
		case gl.Width < 0:
		case gl.Char == 0:
			b.WriteByte(' ')
		default:
			b.WriteRune(gl.Char)
		}
	}
	return promptLike(b.String())
}

// promptLike reports whether line, the text before the cursor, ends as a
// prompt does: "Continue? ", "Password: ", "[y/N] ", "> ", "(yes/no) ".
// A progress line ("45%", "Building...") does not.
func promptLike(line string) bool {
	line = strings.TrimRight(line, " ")
	r, _ := utf8.DecodeLastRuneInString(line)
	return line != "" && strings.ContainsRune("?:>]$#)", r)
}

// summary says how p's job goes, for its peek: "● tests · running 42s",
// "✓ tests · done in 14s".
func (j *jobPane) summary(now time.Time) string {
	dot, label, _, _ := badges.CommandLook(j.state())
	switch {
	case !j.ended && j.waiting:
		return fmt.Sprintf("%s %s · waits for input", dot, j.title)
	case !j.ended:
		return fmt.Sprintf("%s %s · %s %s", dot, j.title, label, jobs.FormatTook(now.Sub(j.start)))
	case j.exit == 0:
		return fmt.Sprintf("%s %s · done in %s", dot, j.title, jobs.FormatTook(j.end.Sub(j.start)))
	}
	return fmt.Sprintf("%s %s · exit %d after %s", dot, j.title, j.exit, jobs.FormatTook(j.end.Sub(j.start)))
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
	restore := a.dropFocus(t, true)
	t.replace(n, np.frame)
	n.pane = np
	a.removePane(old)
	t.syncVisible()
	restore()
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
	if ca+cb == 0 {
		return // nothing here shows
	}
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

// jobColumns is how many panes side by side n holds, not counting job
// panes that wait to show.
func jobColumns(n *node) int {
	switch {
	case n == nil:
		return 0
	case n.pane != nil && n.pane.job != nil && n.pane.job.hidden():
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
// command's status. A pane whose command failed stays, but a ghost's
// closes and leaves its badge (retireGhost); one whose command succeeded
// closes after the close delay, at once if it never showed, and takes away
// the failures it supersedes (supersedeFailures). In a tab the user has
// been away from for the away delay, the job leaves nothing (tidyAway).
func (a *App) jobEnded(p *Pane) {
	if p.job.ended {
		return
	}
	j := p.job
	j.ended, j.end, j.waiting = true, time.Now(), false
	j.exit = -1
	if ps := p.s.Cmd.ProcessState; ps != nil {
		j.exit = ps.ExitCode()
	}
	if at, ok := jobs.EndedAt(a.jobsRoot, j.dir); ok {
		j.cmdEnd = at
	}
	jobs.Remove(a.jobsRoot, j.dir)
	if j.exit == 0 {
		a.supersedeFailures(p)
	}
	switch {
	case j.exit == 0 && j.pending:
		// A command that succeeded before its pane showed never shows.
		coreglib.IdleAdd(func() { a.closeJob(p) })
	case j.exit == 0:
		a.closeJobLater(p)
	case j.pending:
		a.showJob(p) // a failure shows
	case j.ghost:
		coreglib.IdleAdd(func() { a.retireGhost(p) })
	}
	if t := p.tab; a.tabAway(t) {
		// After what the switch started, so a failed ghost's badge goes
		// too; tidyAway closes the pane itself if it comes first.
		coreglib.IdleAdd(func() { a.tidyAway(t) })
	}
	a.syncJobBadges(p)
	a.refreshChrome()
}

// mark is the command badge of a job pane: the job's title and state.
func (j *jobPane) mark() (session.AgentState, string) { return j.state(), j.title }

// badge is the job as its badge shows it at now: its state, title and,
// while it runs, the whole minutes since it started.
func (j *jobPane) badge(now time.Time) badges.Job {
	b := badges.Job{State: j.state(), Title: j.title}
	if b.State == session.AgentWorking && !j.start.IsZero() {
		b.Minutes = int(now.Sub(j.start) / time.Minute)
	}
	return b
}

// state is how the job goes: running, needs you while it waits for input,
// then done or failed.
func (j *jobPane) state() session.AgentState {
	switch {
	case !j.ended && j.waiting:
		return session.AgentNeedsYou
	case !j.ended:
		return session.AgentWorking
	case j.exit == 0:
		return session.AgentDone
	}
	return session.AgentFailed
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
	t.syncJobs()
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

// hasFinishedJobs reports whether t holds a job pane whose job has ended,
// or the badge of a ghost that failed (Pane.endedJobs).
func (t *Tab) hasFinishedJobs() bool {
	for _, p := range t.panes() {
		if len(p.endedJobs) > 0 || p.job != nil && p.job.ended && !p.removeOnce {
			return true
		}
	}
	return false
}

// closeFinishedJobs closes t's job panes whose jobs have ended, and the
// badges of the ghosts that failed. A pane alone in its tab stays, so the
// tab stays.
func (a *App) closeFinishedJobs(t *Tab) {
	if t == nil {
		return
	}
	for _, p := range t.panes() {
		p.dropEndedJobs(func(*jobPane) bool { return true })
	}
	for _, p := range t.finishedJobs() {
		if n := t.find(p); n == nil || n.parent == nil {
			continue
		}
		a.closePane(p)
	}
}

// superseded reports whether f, a failed job, is out of date because by,
// a job that succeeded, ran after it: a job of the same agent's that
// started once f's command had ended, in f's directory or one inside or
// above it.
func superseded(f, by *jobPane) bool {
	if f == by || f.owner == nil || f.owner != by.owner || !f.ended || f.exit == 0 {
		return false
	}
	end, start := f.cmdEnd, by.cmdStart
	if end.IsZero() || start.IsZero() {
		end, start = f.end, by.start // as the window saw them
	}
	return !end.After(start) && relatedDirs(f.cwd, by.cwd)
}

// relatedDirs reports whether a and b are the same directory or one is
// inside the other.
func relatedDirs(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	inside := func(dir, parent string) bool {
		return strings.HasPrefix(dir, strings.TrimSuffix(parent, "/")+"/")
	}
	return a == b || inside(a, b) || inside(b, a)
}

// supersedeFailures takes away the failed jobs that job pane p, whose
// command succeeded, supersedes (superseded): their badges go, and their
// panes close as a success's do, after the close delay and not while the
// user is in them.
func (a *App) supersedeFailures(p *Pane) {
	j := p.job
	o := j.owner
	if o == nil || o.removeOnce {
		return
	}
	o.dropEndedJobs(func(f *jobPane) bool { return superseded(f, j) })
	for _, q := range p.tab.panes() {
		if q == p || q.job == nil || q.removeOnce || !superseded(q.job, j) {
			continue
		}
		slog.Debug("jobs: a success supersedes a failure", "pane", q.id, "title", q.job.title, "by", p.id)
		if q.job.hidden() {
			coreglib.IdleAdd(func() { a.closeJob(q) }) // a ghost not yet retired
		} else {
			a.closeJobLater(q)
		}
	}
}

// tabAway reports whether the user has been away from t for the away
// delay: another tab is shown, and t was last shown that long ago, or
// never.
func (a *App) tabAway(t *Tab) bool {
	d := a.cfg.delays.away
	return d > 0 && t != nil && a.active != t && time.Since(t.left) >= d
}

// leaveTab records that the user left t for another tab, and tidies t
// once they have been away for the away delay (tidyAway).
func (a *App) leaveTab(t *Tab) {
	t.left = time.Now()
	d := a.cfg.delays.away
	if d <= 0 {
		return
	}
	coreglib.TimeoutAdd(uint(d.Milliseconds())+1, func() bool {
		a.tidyAway(t) // a no-op if they came back, or left again since
		return false
	})
}

// tidyAway takes away the finished jobs of t, a tab the user has been
// away from for the away delay (tabAway): they were only news while
// someone watched. Failed ghosts' badges go, and finished job panes close
// as closeJob closes them, keeping the focus where it is and a pane alone
// in its tab; not while the tab is zoomed, since closing a pane ends a
// zoom, nor one the user peeks at.
func (a *App) tidyAway(t *Tab) {
	if a.finished || a.tabIndex(t) < 0 || !a.tabAway(t) {
		return
	}
	for _, p := range t.panes() {
		p.dropEndedJobs(func(*jobPane) bool { return true })
	}
	if t.zoom != nil {
		return
	}
	for _, p := range t.finishedJobs() {
		if pk := a.jobPeek; pk != nil && pk.job == p.job {
			continue
		}
		slog.Debug("jobs: finished job goes from a tab left", "pane", p.id, "title", p.job.title)
		a.closeJob(p)
	}
}

// jobsLabel names the job panes' menu item.
func jobsLabel(t *Tab) string {
	if t != nil && t.jobsHidden {
		return "Show job panes"
	}
	return "Hide job panes"
}

// syncJobs gives the shown panes of each row of t's job panes equal
// widths, then shows t's panes as syncVisible says.
func (t *Tab) syncJobs() {
	rows := map[*node]bool{}
	for _, p := range t.panes() {
		if p.job == nil {
			continue
		}
		if row := jobRow(t.find(p)); !rows[row] {
			rows[row] = true
			balanceJobs(row, gtk.BaseWidget(row.widget()).Width())
		}
	}
	t.syncVisible()
	for _, p := range t.panes() {
		p.syncBadges() // the agents' panes show the jobs out of sight
	}
}

// syncVisible shows t's panes as its zoom and its job panes say: a zoomed
// pane alone, else every pane but the job panes out of sight (outOfSight).
// A part of the tree that holds only such panes hides as one, so its
// divider goes with it.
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
	if t.outOfSight(t.root) {
		return // nothing would be left to show
	}
	var hideJobs func(n *node)
	hideJobs = func(n *node) {
		if n == nil || n.pane != nil {
			return
		}
		for _, c := range []*node{n.a, n.b} {
			if t.outOfSight(c) {
				hide(c)
			} else {
				hideJobs(c)
			}
		}
	}
	hideJobs(t.root)
}

// outOfSight reports whether every pane under n is a job pane that t keeps
// out of sight: every job pane while the user hid them, else those that
// wait to show.
func (t *Tab) outOfSight(n *node) bool {
	switch {
	case n == nil:
		return false
	case n.pane != nil:
		j := n.pane.job
		return j != nil && (t.jobsHidden || j.hidden())
	}
	return t.outOfSight(n.a) && t.outOfSight(n.b)
}

// inSight is a copy of t's tree without the job panes that t keeps out of
// sight (outOfSight): the panes it shows, placed as it shows them, a zoom
// aside. The collapsed rail draws its rings and maps from it, so a hidden
// job pane is not drawn as a split. When nothing would be left, the tab
// shows every pane (syncVisible), and so does the copy.
func (t *Tab) inSight() *node {
	if t.root == nil || t.outOfSight(t.root) {
		return t.root
	}
	var cp func(n *node) *node
	cp = func(n *node) *node {
		switch {
		case n.pane != nil:
			return &node{pane: n.pane}
		case t.outOfSight(n.a):
			return cp(n.b)
		case t.outOfSight(n.b):
			return cp(n.a)
		}
		c := &node{vertical: n.vertical, a: cp(n.a), b: cp(n.b)}
		c.a.parent, c.b.parent = c, c
		return c
	}
	return cp(t.root)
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
