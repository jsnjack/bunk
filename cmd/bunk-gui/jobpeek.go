package main

// The job peek (jobpane.go): a click on a job's badge on its agent's pane
// opens a popover with how the job goes and the last lines of its screen,
// refreshed while it is open, and buttons to show the job's pane or, once
// the job has ended, to close it. The job pane itself stays out of sight:
// the peek reads its session. A ghost that failed has no pane left
// (retireGhost): the peek shows the lines kept from it, and Close drops
// its badge.

import (
	"log/slog"
	"slices"
	"strings"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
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

// jobPeek is the open peek at a job.
type jobPeek struct {
	pop        *gtk.Popover
	job        *jobPane // the job it shows
	head, body *gtk.Label
	show       *gtk.Button
	close      *gtk.Button
}

// openJobPeek opens the peek at job, pointing at its badge at.
func (a *App) openJobPeek(job *jobPane, at gtk.Widgetter) {
	a.closeJobPeek()
	a.closeCtxMenu()
	if a.finished || a.modalOpen() || !job.live() {
		return
	}
	b, ok := gtk.BaseWidget(at).ComputeBounds(a.rootBox)
	if !ok {
		return
	}
	pk := &jobPeek{pop: gtk.NewPopover(), job: job, head: gtk.NewLabel(""), body: gtk.NewLabel(""),
		show: gtk.NewButtonWithLabel("Show pane"), close: gtk.NewButtonWithLabel("Close")}
	pk.pop.AddCSSClass("job-peek")
	pk.pop.SetPosition(gtk.PosBottom)
	box := gtk.NewBox(gtk.OrientationVertical, 8)
	box.SetMarginTop(4)
	box.SetMarginBottom(4)
	box.SetMarginStart(4)
	box.SetMarginEnd(4)
	pk.head.SetXAlign(0)
	pk.head.AddCSSClass("heading")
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
		switch {
		case job.pane != nil:
			if !job.pane.removeOnce {
				a.closePane(job.pane)
			}
		case job.owner != nil:
			job.owner.dropEndedJobs(func(e *jobPane) bool { return e == job })
			a.refreshChrome()
		}
	})
	box.Append(pk.head)
	box.Append(pk.body)
	box.Append(buttons)
	pk.pop.SetChild(box)
	pk.pop.SetParent(a.rootBox)
	rect := gdk.NewRectangle(int(b.X()), int(b.Y()), max(1, int(b.Width())), max(1, int(b.Height())))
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
	slog.Debug("jobs: peek", "pane", job.id, "title", job.title)
	pk.pop.Popup()
}

// refreshJobPeek brings the open peek up to date; it closes once its job
// has neither a pane nor a badge.
func (a *App) refreshJobPeek() {
	pk := a.jobPeek
	if pk == nil {
		return
	}
	j := pk.job
	if !j.live() {
		a.closeJobPeek()
		return
	}
	pk.head.SetText(j.summary(time.Now()))
	lines := j.lines
	if p := j.pane; p != nil {
		p.s.Lock()
		lines = lastLines(screenRows(p.s), peekLines, peekCols)
		p.s.Unlock()
	}
	pk.body.SetText(strings.Join(lines, "\n"))
	pk.body.SetVisible(len(lines) > 0)
	pk.show.SetVisible(j.pane != nil)
	pk.close.SetVisible(j.ended)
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
	for _, b := range []*gtk.Button{pk.show, pk.close} {
		if b.Label() == label && b.IsVisible() {
			b.Emit("clicked")
			return true
		}
	}
	return false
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
