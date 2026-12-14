package main

// The rail peek: holding Alt alone in a window with the collapsed rail
// shows a label beside each tab's ring. A label holds the key that selects
// the tab (Alt+N, without the Alt), then two lines. The first names the
// place, which tells tabs apart where most run the same agent: the tab's
// name if the user gave one, then the repo in bold and its branch in
// amber (grey for main and master), or a folder with its last part in
// bold. The second, smaller, holds the state dot, the agent and the
// places it runs. Every label is as wide as the widest, so the places
// start in one column. The labels float over the panes, which keep their
// size, and take no clicks. While they show, a scrim dims everything
// right of the rail, as the switcher's backdrop does, so busy pane text
// behind the labels recedes; the rail's rings stay bright beside their
// labels.
//
//   - They show once Alt has been held for rail_peek_delay (200 ms by
//     default) with no other key, so Alt+A, Alt+1 and a shell's Alt+B
//     never flash them.
//   - Alt+N while they show selects a tab, and the labels follow.
//   - Releasing Alt, the window going inactive, a dialog or the switcher
//     opening, and leaving the collapsed rail hide them.
//
// The labels sit at the rail items' places, which GTK knows only after
// it lays the items out, so after-paint places them (placeRailPeek): at
// once when Alt shows them, and in the frame after a chrome rebuild.

import (
	"fmt"
	"math"
	"strings"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
)

// railPeekRowH is a label's height in logical pixels: two lines within
// the 40 px rail item it sits beside, 6 px clear of the next label, as the
// items are 44 px apart.
const railPeekRowH = 38

// railPeekLineH is the height of a label of one line, for a tab with
// neither a name nor a directory.
const railPeekLineH = 30

// railPeek is the state of the rail peek.
type railPeek struct {
	// seq numbers each press of Alt; a timer that finds another number
	// was overtaken by a release or another key. Timers are never
	// removed: removing one that has run makes GLib log a critical.
	seq     uint64
	pending bool // Alt is held alone and the timer runs

	layer *gtk.Fixed // the labels while shown; nil when hidden
	scrim *gtk.Box   // dims the panes under the labels; nil when hidden
	rows  []railPeekRow
	gen   uint64 // a.chromeGen the rows show; another means rebuild
}

// railPeekRow is one tab's label and the rail item it sits beside.
type railPeekRow struct {
	t      *Tab
	box    *gtk.Box
	key    *gtk.Label
	branch *gtk.Label // nil without a branch
	labels []*gtk.Label
	item   gtk.Widgetter
	text   string  // the key, then the lines, joined by spaces, for the report
	h      float64 // the label's height: railPeekRowH or railPeekLineH

	x, y   float64 // where the label was put in the layer
	placed bool
}

// railPeekKey follows the keys for the rail peek. down is a press.
func (a *App) railPeekKey(keyval uint, state gdk.ModifierType, down bool) {
	pk := &a.peek
	alt := keyval == gdk.KEY_Alt_L || keyval == gdk.KEY_Alt_R
	switch {
	case alt && !down:
		pk.seq++
		pk.pending = false
		a.hideRailPeek()
	case alt && down:
		if pk.pending || pk.layer != nil {
			return // a repeat of the held key
		}
		if state&(gdk.ControlMask|gdk.ShiftMask|gdk.SuperMask) != 0 || !a.railPeekFits() {
			return
		}
		pk.seq++
		pk.pending = true
		seq := pk.seq
		coreglib.TimeoutAdd(uint(a.settings.RailPeekDelay), func() bool {
			if pk.seq == seq && pk.pending {
				pk.pending = false
				a.showRailPeek()
			}
			return false
		})
	case down && pk.pending:
		// A combination such as Alt+A: no peek this time.
		pk.seq++
		pk.pending = false
	}
}

// railPeekFits reports whether the peek may show: the collapsed rail in
// the active window, with no dialog or switcher over it.
func (a *App) railPeekFits() bool {
	return a.layout == "rail" && !a.railOpen && !a.finished && a.win.IsActive() &&
		!a.modalOpen() && a.switcher == nil && a.tabsBox != nil
}

func (a *App) showRailPeek() {
	pk := &a.peek
	if pk.layer != nil || !a.railPeekFits() {
		return
	}
	// Overlays draw in the order they are added: the scrim, then the
	// labels over it. placeRailPeek starts the scrim at the rail's edge.
	pk.scrim = gtk.NewBox(gtk.OrientationHorizontal, 0)
	pk.scrim.SetCanTarget(false)
	pk.scrim.AddCSSClass("railpeek-scrim")
	a.overlay.AddOverlay(pk.scrim)
	pk.layer = gtk.NewFixed()
	pk.layer.SetCanTarget(false) // clicks reach the panes below
	pk.layer.AddCSSClass("railpeek-layer")
	a.overlay.AddOverlay(pk.layer)
	a.buildRailPeek()
	a.placeRailPeek()
}

// hideRailPeek removes the labels, if they show.
func (a *App) hideRailPeek() {
	pk := &a.peek
	if pk.layer == nil {
		return
	}
	a.overlay.RemoveOverlay(pk.layer)
	a.overlay.RemoveOverlay(pk.scrim)
	pk.layer, pk.scrim, pk.rows = nil, nil, nil
}

// buildRailPeek makes a label for each rail item, from the tab infos the
// chrome shows.
func (a *App) buildRailPeek() {
	pk := &a.peek
	for _, r := range pk.rows {
		pk.layer.Remove(r.box)
	}
	pk.rows = pk.rows[:0]
	pk.gen = a.chromeGen
	infos := a.tabInfos()
	if len(infos) != len(a.tabItems) {
		return // a rebuild is on its way; the next after-paint retries
	}
	for i, in := range infos {
		r := a.railPeekLabel(in)
		r.item = a.tabItems[i].item
		pk.layer.Put(r.box, 0, 0)
		pk.rows = append(pk.rows, r)
	}
	alignRailPeek(pk.rows)
}

// railPeekLabel makes one tab's label: its key, then the place on the
// first line and the state, agent and places it runs on the second.
func (a *App) railPeekLabel(in tabInfo) railPeekRow {
	r := railPeekRow{t: in.t, h: railPeekRowH}
	r.box = gtk.NewBox(gtk.OrientationHorizontal, 8)
	r.box.AddCSSClass("railpeek")
	if in.active {
		r.box.AddCSSClass("active")
	}
	if in.needs {
		r.box.AddCSSClass("needs")
	}
	// add puts a label on a line; maxChars > 0 lets it shorten to that.
	add := func(line *gtk.Box, l *gtk.Label, maxChars int, mode pango.EllipsizeMode) *gtk.Label {
		if maxChars > 0 {
			l.SetEllipsize(mode)
			l.SetMaxWidthChars(maxChars)
		}
		l.SetVAlign(gtk.AlignBaseline)
		line.Append(l)
		r.labels = append(r.labels, l)
		return l
	}
	var texts []string
	k := strings.TrimPrefix(a.firstKey(fmt.Sprintf("select_tab_%d", in.index+1)), "Alt+")
	r.key = label(k, "peekkey")
	if k == "" {
		r.key.AddCSSClass("nokey") // keeps the column, so the places line up
	} else {
		texts = append(texts, k)
	}
	r.key.SetVAlign(gtk.AlignCenter)
	r.box.Append(r.key)
	lines := gtk.NewBox(gtk.OrientationVertical, 0)
	lines.SetVAlign(gtk.AlignCenter)
	r.box.Append(lines)

	place := gtk.NewBox(gtk.OrientationHorizontal, 0)
	var first []string
	if in.name != "" {
		add(place, label(in.name, "peekname"), 24, pango.EllipsizeEnd)
		first = append(first, in.name)
	}
	if in.repo != "" {
		first = append(first, in.repo)
		var dir []string
		if in.name != "" {
			add(place, label("·", "peeksep"), 0, 0)
			dir = append(dir, "named")
		}
		if in.st.Repo != "" {
			add(place, label(in.st.Repo, append(dir, "peekdir")...), 24, pango.EllipsizeEnd)
			if b := in.st.Branch; b != "" {
				add(place, label("⎇", "peeksep"), 0, 0)
				cls := []string{"peekbranch"}
				if b == "main" || b == "master" {
					cls = append(cls, "quiet") // the usual branch: the others stand out
				}
				r.branch = add(place, label(b, cls...), 32, pango.EllipsizeEnd)
			}
		} else {
			parent, last := splitDir(in.repo)
			if parent != "" {
				add(place, label(parent, "peekparent"), 20, pango.EllipsizeMiddle)
			}
			add(place, label(last, append(dir, "peekdir")...), 32, pango.EllipsizeEnd)
		}
	}
	if len(first) > 0 {
		lines.Append(place)
		texts = append(texts, strings.Join(first, " · "))
	}

	meta := gtk.NewBox(gtk.OrientationHorizontal, 5)
	meta.AddCSSClass("peekmeta")
	if len(first) == 0 {
		meta.AddCSSClass("only") // the agent alone names the tab
		r.h = railPeekLineH
	}
	second := []string{add(meta, label(in.look.dot, "dot", in.look.cls), 0, 0).Text()}
	agent := in.agent
	if in.more > 0 {
		agent += fmt.Sprintf(" +%d", in.more)
	}
	second = append(second, add(meta, label(agent, "peekagent"), 0, 0).Text())
	if in.loc != "" {
		second = append(second, add(meta, label(in.loc, "peekloc"), 30, pango.EllipsizeEnd).Text())
	}
	lines.Append(meta)
	texts = append(texts, strings.Join(second, " "))
	r.text = strings.Join(texts, " ")
	return r
}

// splitDir splits a directory as badges.Where names it into its parent,
// with the slash, and its last part: "~/src/" and "web". "~" and "/" have
// no parent.
func splitDir(dir string) (parent, last string) {
	i := strings.LastIndex(dir, "/")
	if i < 0 || i == len(dir)-1 {
		return "", dir
	}
	return dir[:i+1], dir[i+1:]
}

// alignRailPeek gives every key the widest key's width and every label
// the widest label's, so the places start in one column and the labels
// end at one edge.
func alignRailPeek(rows []railPeekRow) {
	keyW, boxW := 0, 0
	for _, r := range rows {
		_, nat, _, _ := r.key.Measure(gtk.OrientationHorizontal, -1)
		keyW = max(keyW, nat)
	}
	for _, r := range rows {
		r.key.SetSizeRequest(keyW, -1)
		// GtkFixed gives a child its minimum size, where an ellipsizing
		// label is only "…": ask for the natural width, which the labels'
		// max-width-chars bound.
		_, nat, _, _ := r.box.Measure(gtk.OrientationHorizontal, -1)
		boxW = max(boxW, nat)
	}
	for _, r := range rows {
		r.box.SetSizeRequest(boxW, int(r.h))
	}
}

// placeRailPeek puts each label right of the rail, level with its item.
// It runs after every paint while the labels show, and moves nothing
// that is in place, so it draws no frames of its own.
func (a *App) placeRailPeek() {
	pk := &a.peek
	if pk.layer == nil {
		return
	}
	if !a.railPeekFits() {
		a.hideRailPeek()
		return
	}
	if pk.gen != a.chromeGen {
		a.buildRailPeek()
	}
	rail, ok := gtk.BaseWidget(a.chrome).ComputeBounds(a.overlay)
	if !ok {
		return
	}
	edge := rail.X() + rail.Width()
	if m := int(math.Ceil(float64(edge))); pk.scrim.MarginStart() != m {
		pk.scrim.SetMarginStart(m)
	}
	x := float64(edge) + 6
	for i := range pk.rows {
		r := &pk.rows[i]
		b, ok := gtk.BaseWidget(r.item).ComputeBounds(a.overlay)
		if !ok {
			continue
		}
		y := float64(b.Y()) + (float64(b.Height())-r.h)/2
		// ChildPosition gives the content's place, inside the label's
		// border and padding, so the row keeps the place it was given.
		if !r.placed || r.x != x || r.y != y {
			pk.layer.Move(r.box, x, y)
			r.x, r.y, r.placed = x, y, true
		}
	}
}
