package main

// Per-pane status badges, as in bunk's TUI: internal/badges decides which
// show, their order, text and fitting from the pane's state and width in
// cells, and internal/theme their colours; here they become GTK widgets in
// a row at the top right of the pane, over its texture, in the terminal
// font. Changing a badge changes those widgets only: GSK reuses the pane's
// texture, so the pane draws no frame. A theme change restyles them
// through the theme's CSS (themes.go).
//
// The row follows the pane's state after every frame (App.syncBadges, from
// after-paint), which is where scrolling and a new grid width show up, and
// at once on events that may draw no frame: status reports, passthrough,
// zoom, the find bar and the Copied flash. A sync that finds nothing
// changed touches no widget, so an idle window stays without frames.

import (
	"fmt"
	"html"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
	"github.com/rivo/uniseg"

	"bunk/internal/badges"
	"bunk/internal/session"
	"bunk/internal/theme"
)

// badgeLook returns how a badge of role is painted in theme t: text and
// background colours (0xRRGGBB) and bold, as internal/theme gives them to
// both front ends.
func badgeLook(t *theme.Theme, role badges.Role) (fg, bg uint32, bold bool) {
	f, b, bold := t.Badge(role)
	return f.Hex(), b.Hex(), bold
}

// badgeClass is the CSS class of a role's colours.
func badgeClass(role badges.Role) string { return "badge-" + role.String() }

// badgeCSS styles each role's class with its colours in theme t. A job's
// badge, its text on the pane's background, gets a thin outline in its
// colour, and the tray one in its own, so the jobs read as badges that
// are not the agent's.
func badgeCSS(t *theme.Theme) string {
	var b strings.Builder
	for _, r := range badges.Roles {
		fg, bg, bold := badgeLook(t, r)
		weight := 400
		if bold {
			weight = 700
		}
		fmt.Fprintf(&b, ".badge.%s { color: #%06x; background: #%06x; font-weight: %d; }\n", badgeClass(r), fg, bg, weight)
		if a, ok := jobOutline[r]; ok {
			fmt.Fprintf(&b, ".badge.%s { box-shadow: inset 0 0 0 1px alpha(#%06x, %.2f); }\n", badgeClass(r), fg, a)
		}
	}
	// The tray when it counts a job that needs the user: what is not named
	// must not go unseen.
	fmt.Fprintf(&b, ".badge.%s.hot { box-shadow: inset 0 0 0 1px #%06x; }\n", badgeClass(badges.RoleJobTray), theme.AgentNeeds.Hex())
	return b.String()
}

// jobOutline is the opacity of the outline of a job's badge, in its text's
// colour: firmer the more the job needs the user.
var jobOutline = map[badges.Role]float64{
	badges.RoleJobRunning: 0.5, badges.RoleJobFailed: 0.65, badges.RoleJobDone: 0.35, badges.RoleJobTray: 0.4,
}

// trayColor is the colour of a job state's count in the tray, a role of
// the state's badge: the agent state's colour.
var trayColor = map[badges.Role]theme.Color{
	badges.RoleJobNeeds: theme.AgentNeeds, badges.RoleJobFailed: theme.AgentFailed,
	badges.RoleJobRunning: theme.AgentWorking, badges.RoleJobDone: theme.AgentDone,
}

// hotTray reports whether tray badge b counts a job that waits for input
// or failed.
func hotTray(b badges.Badge) bool {
	for _, sp := range b.Spans() {
		if sp.Role == badges.RoleJobNeeds || sp.Role == badges.RoleJobFailed {
			return true
		}
	}
	return false
}

// badgeKey is everything the badge row shows; the row changes only when
// it does.
type badgeKey struct {
	in    badges.Input
	font  string  // the terminal font
	cellW float64 // logical width of a cell
	top   int     // logical pixels above the row: the find bar while it is open
}

// badgeLabel is one badge of the row and what it shows. A GtkInscription
// takes the size of its text in characters of its font, not of its glyphs:
// with the terminal font a badge is exactly one cell high and a cell wide
// per column of text, as in the TUI, even where a glyph comes from a
// taller fallback font.
type badgeLabel struct {
	l    *gtk.Inscription
	text string
	role badges.Role
	job  int // badges.Badge.Job: which of the pane's jobBadges it shows
}

// clickable reports whether a click on the badge opens a peek: a job's
// badge or the tray.
func (b *badgeLabel) clickable() bool { return b.job > 0 || b.role == badges.RoleJobTray }

// newBadgeRow creates the pane's badge row, empty, in its frame overlay.
func (p *Pane) newBadgeRow() {
	p.badgeRow = gtk.NewBox(gtk.OrientationHorizontal, 0)
	p.badgeRow.SetHAlign(gtk.AlignEnd)
	p.badgeRow.SetVAlign(gtk.AlignStart)
	p.badgeRow.SetCanTarget(false) // clicks go to the terminal below
	p.badgeRow.SetVisible(false)
	p.frame.AddOverlay(p.badgeRow)
}

// badgeInput is the pane's state as its badges show it: the scroll
// offset and width of the last frame, the status as shown (status
// overrides included), the command mark, passthrough, zoom and the flash.
func (p *Pane) badgeInput() badges.Input {
	st := p.status()
	in := contextInput(st)
	in.Passthrough = p.passthrough
	in.ScrollOffset = p.tv.sbOff
	in.Agent, in.State, in.Notice = st.Agent, st.State, st.Notice
	in.CommandState, in.Command = p.mark.State, p.mark.Name
	if p.job != nil {
		in.CommandState, in.Command = p.job.mark()
	} else if p.tab != nil {
		var top [badges.MaxJobs]*jobPane
		n := p.tab.collectJobBadges(p, &top)
		now := time.Now()
		for i, j := range top[:n] {
			in.Jobs[i] = j.badge(now)
		}
	}
	in.Zoomed = p.tab != nil && p.tab.zoom == p
	in.Flash = p.flash
	in.Where, in.AltScreen = p.whereOf(st), p.tv.alt
	in.Shared = p.shared
	in.Width = p.tv.cols
	return in
}

// whereCache is the where badge's text and the status fields it comes
// from.
type whereCache struct {
	repo, branch, cwd, process, host string
	text                             string
	ok                               bool
}

// whereOf is badges.WhereOf for st, kept until the fields it reads
// change, so the badge sync after every frame allocates nothing.
func (p *Pane) whereOf(st session.Status) string {
	c := &p.where
	if !c.ok || c.repo != st.Repo || c.branch != st.Branch || c.cwd != st.Cwd || c.process != st.Process || c.host != st.Host {
		*c = whereCache{repo: st.Repo, branch: st.Branch, cwd: st.Cwd, process: st.Process, host: st.Host, ok: true}
		c.text = badges.WhereOf(st, userHome())
	}
	return c.text
}

// userHome is the user's home directory, which the where badge shows as
// "~"; "" when unknown.
var userHome = sync.OnceValue(func() string {
	home, _ := os.UserHomeDir()
	return home
})

// contextInput is the badge input of the context badge, from a pane's
// status: the foreground process, its ssh host and the container. The
// tab's places (panePlaces) come from it too.
func contextInput(st session.Status) badges.Input {
	// Status.Container is "TYPE NAME"; a type is one word.
	ctype, cid, _ := strings.Cut(st.Container, " ")
	return badges.Input{Process: st.Process, ContainerType: ctype, ContainerID: cid, SSHHost: st.SSHHost}
}

// badgeTop is how far below the pane's top the row sits: under the find
// bar while it is open on this pane, at the top otherwise.
func (p *Pane) badgeTop() int {
	if f := p.app.find; f != nil && f.p == p {
		return f.height + 4
	}
	return 0
}

// syncBadges brings the badge row up to date. It changes no widget when
// nothing it shows changed.
func (p *Pane) syncBadges() {
	if p.badgeRow == nil || p.removeOnce || p.s == nil {
		return
	}
	k := badgeKey{in: p.badgeInput(), font: p.app.fontDesc, top: p.badgeTop()}
	if p.atlas != nil && p.atlas.Scale > 0 {
		k.cellW = float64(p.atlas.CellW) / p.atlas.Scale
	}
	if k == p.badgeKey {
		return
	}
	p.badgeKey = k
	setBadgeFont(k.font)
	row := badges.Layout(k.in)
	for len(p.badgeLabels) < len(row.Badges) {
		l := gtk.NewInscription("")
		l.AddCSSClass("badge")
		l.SetMinLines(1)
		l.SetNatLines(1)
		l.SetVisible(false)
		p.badgeRow.Prepend(l) // Badges run right to left
		p.badgeLabels = append(p.badgeLabels, badgeLabel{l: l})
	}
	for i := range p.badgeLabels {
		b := &p.badgeLabels[i]
		if i >= len(row.Badges) {
			b.l.SetVisible(false)
			continue
		}
		want := row.Badges[i]
		b.job = want.Job
		if b.text != want.Text || (b.role == badges.RoleJobTray) != (want.Role == badges.RoleJobTray) {
			b.text = want.Text
			if want.Role == badges.RoleJobTray {
				b.l.SetMarkup(trayMarkup(want))
			} else {
				b.l.SetText(want.Text)
				if b.role == badges.RoleJobTray {
					b.l.SetAttributes(nil) // the tray's colours
				}
			}
			cells := uint(uniseg.StringWidth(want.Text))
			b.l.SetMinChars(cells)
			b.l.SetNatChars(cells)
		}
		if b.role != want.Role {
			if b.role != badges.RoleNone {
				b.l.RemoveCSSClass(badgeClass(b.role))
			}
			b.role = want.Role
			b.l.AddCSSClass(badgeClass(want.Role))
		}
		if hot := want.Role == badges.RoleJobTray && hotTray(want); hot != b.l.HasCSSClass("hot") {
			if hot {
				b.l.AddCSSClass("hot")
			} else {
				b.l.RemoveCSSClass("hot")
			}
		}
		b.l.SetVisible(true)
	}
	p.badgeRow.SetMarginEnd(int(math.Round(float64(row.Inset) * k.cellW)))
	p.badgeRow.SetMarginTop(k.top)
	p.badgeRow.SetVisible(len(row.Badges) > 0)
}

// trayMarkup is the tray badge b as Pango markup: each count in its job
// state's colour (badges.Badge.Spans, trayColor), the rest in the tray's,
// which its CSS class gives.
func trayMarkup(b badges.Badge) string {
	var s strings.Builder
	for _, sp := range b.Spans() {
		text := html.EscapeString(sp.Text)
		if sp.Role == badges.RoleJobTray {
			s.WriteString(text)
			continue
		}
		weight := "normal"
		if sp.Role == badges.RoleJobNeeds || sp.Role == badges.RoleJobFailed {
			weight = "bold"
		}
		fmt.Fprintf(&s, `<span foreground="%s" weight="%s">%s</span>`, trayColor[sp.Role], weight, text)
	}
	return s.String()
}

// jobBadgeAt returns the badge at x, y in p's view that a click opens a
// peek from: a job's badge, with its job, or the tray, with tray set. l
// is nil when there is none.
func (p *Pane) jobBadgeAt(x, y float64) (job *jobPane, tray bool, l *gtk.Inscription) {
	if p.job != nil || p.tab == nil || p.badgeRow == nil || !p.badgeRow.IsVisible() {
		return nil, false, nil
	}
	for _, b := range p.badgeLabels {
		if !b.clickable() || !b.l.IsVisible() {
			continue
		}
		r, ok := b.l.ComputeBounds(p.widget)
		if !ok || x < float64(r.X()) || x >= float64(r.X()+r.Width()) || y < float64(r.Y()) || y >= float64(r.Y()+r.Height()) {
			continue
		}
		if b.job == 0 {
			return nil, true, b.l
		}
		// Only once the pointer is on a job's badge: this runs on every
		// pointer motion.
		if jobs := p.tab.jobBadges(p); b.job <= len(jobs) {
			return jobs[b.job-1], false, b.l
		}
	}
	return nil, false, nil
}

// badgeFontCSS sets the badges in the terminal font; badgeFontNow is the
// font it holds.
var (
	badgeFontCSS *gtk.CSSProvider
	badgeFontNow string
)

// setBadgeFont sets the badges in font (a Pango description such as
// "Noto Sans Mono 11") at its size in logical pixels, as the glyph atlas
// does (96 dpi), whatever the desktop's text scaling, so a badge spans
// the cells the model counted.
func setBadgeFont(font string) {
	if font == badgeFontNow {
		return
	}
	badgeFontNow = font
	desc := pango.FontDescriptionFromString(font)
	px := float64(desc.Size()) / pango.SCALE
	if !desc.SizeIsAbsolute() {
		px = px * 96 / 72
	}
	var families []string
	for _, f := range strings.Split(desc.Family(), ",") {
		if f = strings.TrimSpace(f); f != "" {
			families = append(families, strconv.Quote(f))
		}
	}
	css := fmt.Sprintf(".badge { font-family: %s; font-size: %.3fpx; }", strings.Join(append(families, "monospace"), ", "), px)
	if badgeFontCSS == nil {
		badgeFontCSS = gtk.NewCSSProvider()
		gtk.StyleContextAddProviderForDisplay(gdk.DisplayGetDefault(), badgeFontCSS, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
	}
	badgeFontCSS.LoadFromString(css)
}

// showFlash shows text as the pane's flash badge for badges.FlashFor, as
// the TUI does after a copy.
func (p *Pane) showFlash(text string) {
	p.flash = text
	p.flashGen++
	gen := p.flashGen
	p.syncBadges()
	coreglib.TimeoutAdd(uint(badges.FlashFor.Milliseconds()), func() bool {
		if p.flashGen == gen {
			p.flash = ""
			p.syncBadges()
		}
		return false
	})
}

// syncBadges updates the badge rows of the selected tab's panes. It runs
// after every frame: a frame is where a new scroll offset or grid width
// shows up. It allocates nothing when no row changes.
func (a *App) syncBadges() {
	if a.active != nil && !a.finished {
		syncBadgeTree(a.active.root)
	}
}

func syncBadgeTree(n *node) {
	if n == nil {
		return
	}
	if n.pane != nil {
		n.pane.syncBadges()
		return
	}
	syncBadgeTree(n.a)
	syncBadgeTree(n.b)
}
