package main

import (
	"log/slog"
	"os"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
)

// A document panel out of sight, in a hidden tab or closed, keeps its page
// running in a web process of its own: 40 to 150 MB, and as much again in
// GPU buffers, which an integrated GPU takes from the same memory. Once it
// has been out of sight for --panel-suspend, suspend keeps the reader's
// place and ends the process; resume loads the page again when the panel
// shows, where the reader left it.

// defaultPanelSuspend is --panel-suspend's default.
const defaultPanelSuspend = 5 * time.Minute

// suspendLater suspends the page once the panel has been out of sight for
// --panel-suspend. The view's unmap and every load out of sight start the
// wait; its map ends it (resume).
func (pn *panel) suspendLater() {
	pn.cancelSuspend()
	after := pn.app.cfg.panelSuspend
	if after <= 0 || pn.suspended || pn.view.ptr == 0 || pn.view.widget.Mapped() {
		return
	}
	pn.suspendTimer = coreglib.TimeoutAdd(uint(after.Milliseconds()), func() bool {
		pn.suspendTimer = 0
		pn.suspend()
		return false
	})
}

func (pn *panel) cancelSuspend() {
	if pn.suspendTimer != 0 {
		coreglib.SourceRemove(pn.suspendTimer)
		pn.suspendTimer = 0
	}
}

// busy reports whether the shown page is loading, or "bunk present" waits
// for its problems: the page stays until it is done.
func (pn *panel) busy() bool {
	d := pn.cur
	return d != nil && (d.pending || d.inFlight || len(d.checks) > 0)
}

// suspend keeps what the reader did in the shown page, as showing another
// document would (leave): the scroll position, the state of an HTML page,
// and the sections, so that the next load tells what an edit made
// meanwhile changed. Then endPage ends the page.
func (pn *panel) suspend() {
	if pn.suspended || pn.view.ptr == 0 || pn.view.widget.Mapped() {
		return
	}
	if pn.busy() {
		pn.suspendLater()
		return
	}
	d := pn.cur
	if d == nil || !d.loaded {
		pn.endPage()
		return
	}
	pn.saveState(d)
	pn.saveSections(d)
	// Sent last, so its answer comes after the others'.
	pn.view.eval("String(window.scrollY)", true, func(v string, err error) {
		if err == nil && d == pn.cur {
			d.lastY = v
		}
		pn.endPage()
	})
}

// endPage ends the page's web process, unless the panel showed again or a
// page began to load while suspend read the old one.
func (pn *panel) endPage() {
	if pn.suspended || pn.view.ptr == 0 || pn.view.widget.Mapped() {
		return
	}
	if pn.busy() {
		pn.suspendLater()
		return
	}
	if d := pn.cur; d != nil {
		// Not loaded: present, toggle and resume load it whole, and
		// reload leaves a change of its file to that load.
		d.loaded = false
	}
	pn.suspended = true
	slog.Debug("present: page suspended", "tab", pn.app.tabIndex(pn.tab)+1, "home", pn.home)
	pn.view.kill() // crashed knows it was suspend
}

// resume loads the suspended page as the panel shows, where the reader
// left it. A document whose file changed meanwhile compares its sections
// with those suspend kept, as a reload would; an unchanged one keeps what
// its last edit changed.
func (pn *panel) resume() {
	pn.cancelSuspend()
	if !pn.suspended {
		return
	}
	switch d := pn.cur; {
	case d != nil:
		if fi, err := os.Stat(d.path); err == nil && fi.ModTime().Equal(d.loadedMod) {
			d.prevSections, d.havePrev = nil, false
		} else {
			d.reloads++
			d.updated = time.Now()
		}
		pn.show(d)
	case pn.home:
		pn.showDocuments()
	default:
		pn.suspended = false // nothing to show: the next load starts a process
	}
}
