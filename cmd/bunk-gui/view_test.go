package main

import (
	"runtime"
	"testing"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"bunk/cmd/bunk-gui/gl"
)

func TestGUIViewTextureSurvivesUnrealize(t *testing.T) {
	needWindow(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	gtk.Init()
	previousApp := theApp
	a := &App{panes: make([]*Pane, 1)}
	theApp = a
	defer func() { theApp = previousApp }()

	ptr, view := viewNewC(0)
	widget := wrapWidget(ptr)
	window := gtk.NewWindow()
	defer window.Destroy()
	window.SetChild(widget)
	window.Realize()
	widget.Realize()
	if !viewHasCtxC(view) {
		t.Fatalf("realize terminal GL context: %s", viewErrorC(view))
	}
	if err := gl.Init(); err != nil {
		t.Fatal(err)
	}

	pane := &Pane{view: view, removeOnce: true}
	a.panes[0] = pane
	old := publishTestSlot(view, &pane.slots[0])
	release := retainLastC(view)
	if release == nil {
		t.Fatal("the terminal did not publish a texture")
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	widget.Unrealize()
	if a.panes[0] != nil || pane.slots[0] != (viewSlot{}) {
		t.Fatal("unrealizing should detach the pane and its render slot")
	}

	// The retained texture can outlive the view's old GL context while the
	// same widget starts drawing with another context and new slots.
	widget.Realize()
	if !viewHasCtxC(view) {
		t.Fatalf("re-realize terminal GL context: %s", viewErrorC(view))
	}
	if !gl.IsTexture(old.tex) || !gl.IsSync(old.sync) {
		t.Fatal("unrealizing deleted the texture or fence GTK still held")
	}
	if viewSlotBusyC(view, 0) {
		t.Fatal("the old texture still occupies a slot in the new context")
	}

	a.panes[0] = pane
	newSlot := publishTestSlot(view, &pane.slots[0])
	release()
	release = nil
	pump(t, "GL cleanup after GTK released the texture", func() bool {
		return !gl.IsTexture(old.tex) && !gl.IsSync(old.sync)
	})
	if !viewSlotBusyC(view, 0) || !gl.IsTexture(newSlot.tex) || !gl.IsSync(newSlot.sync) {
		t.Fatal("releasing the old texture affected the new slot")
	}
}

func publishTestSlot(view cview, slot *viewSlot) viewSlot {
	allocSlot(slot, 16, 16)
	slot.sync = gl.FenceSync()
	gl.Flush()
	viewPublishC(view, 0, slot.tex, slot.sync, slot.w, slot.h)
	gl.BindFramebuffer(gl.FRAMEBUFFER, 0)
	return *slot
}
