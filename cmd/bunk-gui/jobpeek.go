package main

// The job peek (jobpane.go): a click on a job's badge on its agent's pane
// opens a popover with how the job goes and the last lines of its screen,
// refreshed while it is open, and buttons to show the job's pane or, once
// the job has ended, to close it. The job pane itself stays out of sight:
// the peek reads its session. A ghost that failed has no pane left
// (retireGhost): the peek shows the lines kept from it, and Close drops
// its badge.
//
// A click on the tray, the badge that counts the jobs that do not fit,
// opens the list: a row for each job the pane shows as a badge or a count,
// in the badges' order, with its last line, Show pane and Close, and
// Close finished below. A click on a row's summary peeks at that job.

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
	"github.com/rivo/uniseg"

	"bunk/internal/session"
)

// The peek shows the last peekLines lines of the job's screen, each cut
// to peekCols cells, and refreshes every peekMs.
const (
	peekLines = 12
	peekCols  = 100
	peekMs    = 500
)

// jobPeek is the open peek: at one job, or, with list set, at every job
// of a pane's badges.
type jobPeek struct {
	pop        *gtk.Popover
	job        *jobPane // the job it shows; nil for the list
	list       *jobList
	head, body *gtk.Label
	show       *gtk.Button
	close      *gtk.Button
}

// jobList is the peek from the tray.
type jobList struct {
	owner         *Pane         // the agent's pane
	at            gtk.Widgetter // the tray, which a row's peek points at too
	box           *gtk.Box      // the rows
	rows          []jobListRow
	closeFinished *gtk.Button
}

// jobListRow is one job of the list.
type jobListRow struct {
	job         *jobPane
	look        *gtk.Button // the job's summary; a click peeks at it alone
	last        *gtk.Label  // the last line of its screen
	show, close *gtk.Button
}

// newPeek is a peek's popover around box, below the badge at; ok is false
// when the badge has no place in the window.
func (a *App) newPeek(at gtk.Widgetter) (pk *jobPeek, box *gtk.Box, rect gdk.Rectangle, ok bool) {
	b, ok := gtk.BaseWidget(at).ComputeBounds(a.rootBox)
	if !ok {
		return nil, nil, rect, false
	}
	pk = &jobPeek{pop: gtk.NewPopover(), head: gtk.NewLabel(""), body: gtk.NewLabel(""),
		show: gtk.NewButtonWithLabel("Show pane"), close: gtk.NewButtonWithLabel("Close")}
	pk.pop.AddCSSClass("job-peek")
	pk.pop.SetPosition(gtk.PosBottom)
	box = gtk.NewBox(gtk.OrientationVertical, 8)
	box.SetMarginTop(4)
	box.SetMarginBottom(4)
	box.SetMarginStart(4)
	box.SetMarginEnd(4)
	pk.head.SetXAlign(0)
	pk.head.AddCSSClass("heading")
	return pk, box, gdk.NewRectangle(int(b.X()), int(b.Y()), max(1, int(b.Width())), max(1, int(b.Height()))), true
}

// popupPeek shows pk with child, pointing at rect, and keeps it up to date
// while it is open.
func (a *App) popupPeek(pk *jobPeek, child *gtk.Box, rect gdk.Rectangle) {
	pk.pop.SetChild(child)
	pk.pop.SetParent(a.rootBox)
	pk.pop.SetPointingTo(&rect)
	pk.pop.ConnectClosed(func() {
		if a.jobPeek == pk {
			a.jobPeek = nil
		}
		if p := a.activePane(); p != nil && a.switcher == nil && !a.modalOpen() && a.find == nil {
			p.widget.GrabFocus()
		}
		// Unparent after the button's handler: it runs after Popdown.
		coreglib.IdleAdd(pk.pop.Unparent)
	})
	a.jobPeek = pk
	a.refreshJobPeek()
	coreglib.TimeoutAdd(peekMs, func() bool {
		if a.jobPeek != pk {
			return false
		}
		a.refreshJobPeek()
		return true
	})
	pk.pop.Popup()
}

// openJobPeek opens the peek at job, pointing at its badge at.
func (a *App) openJobPeek(job *jobPane, at gtk.Widgetter) {
	a.closeJobPeek()
	a.closeCtxMenu()
	if a.finished || a.modalOpen() || !job.live() {
		return
	}
	pk, box, rect, ok := a.newPeek(at)
	if !ok {
		return
	}
	pk.job = job
	pk.body.SetXAlign(0)
	pk.body.AddCSSClass("monospace")
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 6)
	buttons.SetHAlign(gtk.AlignEnd)
	buttons.Append(pk.close)
	buttons.Append(pk.show)
	pk.show.AddCSSClass("suggested-action")
	pk.show.ConnectClicked(func() {
		pk.pop.Popdown()
		if p := job.pane; p != nil {
			a.pinJob(p)
		}
	})
	pk.close.ConnectClicked(func() {
		pk.pop.Popdown()
		a.dismissJob(job)
	})
	box.Append(pk.head)
	box.Append(pk.body)
	box.Append(buttons)
	slog.Debug("jobs: peek", "pane", job.id, "title", job.title)
	a.popupPeek(pk, box, rect)
}

// openJobsPeek opens the list of owner's jobs, pointing at its tray at.
func (a *App) openJobsPeek(owner *Pane, at *gtk.Inscription) {
	a.closeJobPeek()
	a.closeCtxMenu()
	if a.finished || a.modalOpen() || len(listJobs(owner)) == 0 {
		return
	}
	pk, box, rect, ok := a.newPeek(at)
	if !ok {
		return
	}
	l := &jobList{owner: owner, box: gtk.NewBox(gtk.OrientationVertical, 6), closeFinished: gtk.NewButtonWithLabel("Close finished")}
	pk.list = l
	l.at = at
	l.closeFinished.SetHAlign(gtk.AlignEnd)
	l.closeFinished.ConnectClicked(func() {
		pk.pop.Popdown()
		if t := owner.tab; t != nil && !owner.removeOnce {
			a.closeFinishedJobs(t)
		}
	})
	box.Append(pk.head)
	box.Append(l.box)
	box.Append(l.closeFinished)
	slog.Debug("jobs: list", "pane", owner.id)
	a.popupPeek(pk, box, rect)
}

// dismissJob closes job from a peek: its pane, or the badge of a failed
// ghost whose pane is gone.
func (a *App) dismissJob(job *jobPane) {
	switch {
	case job.pane != nil:
		if !job.pane.removeOnce {
			a.closePane(job.pane)
		}
	case job.owner != nil:
		job.owner.dropEndedJobs(func(e *jobPane) bool { return e == job })
		a.refreshChrome()
	}
}

// listJobs are the jobs owner's badges show or count, in the badges'
// order: waiting for input, failed, running, done, each in the order they
// started.
func listJobs(owner *Pane) []*jobPane {
	if owner == nil || owner.removeOnce || owner.tab == nil {
		return nil
	}
	out := slices.Clone(owner.tab.jobBadges(owner))
	rank := map[session.AgentState]int{session.AgentNeedsYou: 0, session.AgentFailed: 1, session.AgentWorking: 2, session.AgentDone: 3}
	slices.SortStableFunc(out, func(x, y *jobPane) int { return rank[x.state()] - rank[y.state()] })
	return out
}

// refreshJobPeek brings the open peek up to date; it closes once its job
// has neither a pane nor a badge, or the list has no job left.
func (a *App) refreshJobPeek() {
	pk := a.jobPeek
	if pk == nil {
		return
	}
	if pk.list != nil {
		a.refreshJobList(pk)
		return
	}
	j := pk.job
	if !j.live() {
		a.closeJobPeek()
		return
	}
	pk.head.SetText(j.summary(time.Now()))
	lines := j.screenLines(peekLines)
	pk.body.SetText(strings.Join(lines, "\n"))
	pk.body.SetVisible(len(lines) > 0)
	pk.show.SetVisible(j.pane != nil)
	pk.close.SetVisible(j.ended)
}

// screenLines are the last n lines of j's screen: from its pane's session
// while it has one, else the lines kept when it closed.
func (j *jobPane) screenLines(n int) []string {
	if p := j.pane; p != nil {
		p.s.Lock()
		defer p.s.Unlock()
		return lastLines(screenRows(p.s), n, peekCols)
	}
	if len(j.lines) > n {
		return j.lines[len(j.lines)-n:]
	}
	return j.lines
}

// refreshJobList brings the list up to date: its rows follow the jobs,
// rebuilt only when the jobs change, so the rows do not move while the
// user reads them.
func (a *App) refreshJobList(pk *jobPeek) {
	l := pk.list
	jobs := listJobs(l.owner)
	if len(jobs) == 0 {
		a.closeJobPeek()
		return
	}
	same := len(jobs) == len(l.rows)
	for i := 0; same && i < len(jobs); i++ {
		same = l.rows[i].job == jobs[i]
	}
	if !same {
		for c := l.box.FirstChild(); c != nil; c = l.box.FirstChild() {
			l.box.Remove(c)
		}
		l.rows = l.rows[:0]
		for _, j := range jobs {
			l.rows = append(l.rows, a.newJobRow(pk, j))
		}
	}
	now := time.Now()
	head := fmt.Sprintf("%d jobs", len(jobs))
	if len(jobs) == 1 {
		head = "1 job"
	}
	pk.head.SetText(head)
	finished := false
	for _, r := range l.rows {
		j := r.job
		r.look.SetLabel(j.summary(now))
		last := ""
		if lines := j.screenLines(1); len(lines) > 0 {
			last = lines[0]
		}
		r.last.SetText(last)
		r.last.SetVisible(last != "")
		r.show.SetVisible(j.pane != nil)
		r.close.SetVisible(j.ended)
		finished = finished || j.ended
	}
	l.closeFinished.SetVisible(finished)
}

// newJobRow adds job's row to the list of pk.
func (a *App) newJobRow(pk *jobPeek, job *jobPane) jobListRow {
	r := jobListRow{job: job, look: gtk.NewButtonWithLabel(""), last: gtk.NewLabel(""),
		show: gtk.NewButtonWithLabel("Show pane"), close: gtk.NewButtonWithLabel("Close")}
	top := gtk.NewBox(gtk.OrientationHorizontal, 6)
	r.look.AddCSSClass("flat")
	r.look.SetHExpand(true)
	if l, ok := r.look.Child().(*gtk.Label); ok {
		l.SetXAlign(0)
	}
	at := pk.list.at
	r.look.ConnectClicked(func() {
		pk.pop.Popdown()
		a.openJobPeek(job, at)
	})
	r.show.ConnectClicked(func() {
		pk.pop.Popdown()
		if p := job.pane; p != nil {
			a.pinJob(p)
		}
	})
	r.close.ConnectClicked(func() {
		pk.pop.Popdown()
		a.dismissJob(job)
	})
	top.Append(r.look)
	top.Append(r.close)
	top.Append(r.show)
	r.last.SetXAlign(0)
	r.last.AddCSSClass("monospace")
	r.last.AddCSSClass("dim-label")
	r.last.SetEllipsize(pango.EllipsizeEnd)
	r.last.SetMaxWidthChars(72)
	r.last.SetMarginStart(12)
	row := gtk.NewBox(gtk.OrientationVertical, 0)
	row.Append(top)
	row.Append(r.last)
	pk.list.box.Append(row)
	return r
}

// live reports whether job j still has its pane, or its badge once a
// failed ghost's pane closed (Pane.endedJobs).
func (j *jobPane) live() bool {
	if j.pane != nil {
		return !j.pane.removeOnce
	}
	return j.owner != nil && !j.owner.removeOnce && slices.Contains(j.owner.endedJobs, j)
}

func (a *App) closeJobPeek() {
	if pk := a.jobPeek; pk != nil {
		a.jobPeek = nil
		pk.pop.Popdown()
	}
}

// clickPeekButton clicks the open peek's button named label; the script's
// peek-button step.
func (a *App) clickPeekButton(label string) bool {
	pk := a.jobPeek
	if pk == nil {
		return false
	}
	buttons := []*gtk.Button{pk.show, pk.close}
	if l := pk.list; l != nil {
		buttons = []*gtk.Button{l.closeFinished}
		for _, r := range l.rows {
			buttons = append(buttons, r.look, r.show, r.close)
		}
	}
	for _, b := range buttons {
		if b.Label() == label && b.IsVisible() {
			b.Emit("clicked")
			return true
		}
	}
	return false
}

// jobPeekReport is the open peek pk for the report.
func (a *App) jobPeekReport(pk *jobPeek) *jobPeekReport {
	r := &jobPeekReport{Head: pk.head.Text()}
	if l := pk.list; l != nil {
		r.CloseFinished = l.closeFinished.IsVisible()
		for _, row := range l.rows {
			r.List = append(r.List, jobRowReport{Job: row.job.id, Text: row.look.Label(), Last: row.last.Text(),
				Show: row.show.IsVisible(), Close: row.close.IsVisible()})
		}
		return r
	}
	r.Job, r.Text, r.Show, r.Close = pk.job.id, pk.body.Text(), pk.show.IsVisible(), pk.close.IsVisible()
	return r
}

// screenRows is the text of each row of s's live grid, trailing blanks
// trimmed. The caller holds the session lock.
func screenRows(s *session.Session) []string {
	cols, rows := s.Term.Size()
	out := make([]string, 0, rows)
	for y := 0; y < rows; y++ {
		var b strings.Builder
		for _, gl := range session.CaptureRow(s.Term, y, cols) {
			switch {
			case gl.Width < 0:
			case gl.Char == 0:
				b.WriteByte(' ')
			default:
				b.WriteRune(gl.Char)
			}
		}
		out = append(out, strings.TrimRight(b.String(), " "))
	}
	return out
}

// lastLines is the last n of rows once blank rows at the end are dropped,
// each cut to cols cells with an ellipsis.
func lastLines(rows []string, n, cols int) []string {
	end := len(rows)
	for end > 0 && rows[end-1] == "" {
		end--
	}
	out := make([]string, 0, n)
	for _, r := range rows[max(0, end-n):end] {
		if uniseg.StringWidth(r) > cols {
			r = fitWidth(r, cols-1) + "…"
		}
		out = append(out, r)
	}
	return out
}

// fitWidth is the longest start of s at most cols cells wide.
func fitWidth(s string, cols int) string {
	w := 0
	g := uniseg.NewGraphemes(s)
	end := 0
	for g.Next() {
		w += g.Width()
		if w > cols {
			break
		}
		_, end = g.Positions()
	}
	return s[:end]
}
