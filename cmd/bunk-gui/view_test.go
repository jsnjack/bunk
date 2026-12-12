package main

import (
	"runtime"
	"testing"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"bunk/cmd/bunk-gui/gl"
)

// TestGUIViewTextures: the textures GTK still holds outlive unrealizing,
// and a hidden view frees them once GTK lets go.
func TestGUIViewTextures(t *testing.T) {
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

	checkUnmapFreesHeldTexture(t, view, pane)
}

// checkUnmapFreesHeldTexture: a hidden tab keeps no frame. The texture
// GTK still holds when the view unmaps is deleted once GTK lets go of it,
// and the slot's next texture outlives its own release, kept for reuse.
// It shares the test above's window: a second window in the test process
// crashes GTK's realize.
func checkUnmapFreesHeldTexture(t *testing.T, view cview, pane *Pane) {
	t.Helper()
	pane.tv = newTermView(nil)
	dropLastC(view) // start with no frame published
	viewMakeCurrentC(view)
	pane.freeSlots()

	held := publishTestSlot(view, &pane.slots[0])
	release := retainLastC(view)
	if release == nil {
		t.Fatal("the terminal did not publish a texture")
	}
	dropLastC(view) // as term_view_unmap does
	viewMakeCurrentC(view)
	pane.unmapped()
	if pane.slots[0] != (viewSlot{}) {
		t.Fatal("unmapping kept the slot GTK holds")
	}
	if !gl.IsTexture(held.tex) || !gl.IsSync(held.sync) {
		t.Fatal("unmapping deleted the texture or fence GTK still held")
	}
	if n := viewRetiredC(); n != 1 {
		t.Fatalf("%d textures wait for GTK, want 1", n)
	}
	release()
	pump(t, "GL cleanup after GTK released the hidden frame", func() bool {
		viewMakeCurrentC(view)
		return !gl.IsTexture(held.tex) && !gl.IsSync(held.sync)
	})
	if n := viewRetiredC(); n != 0 {
		t.Fatalf("%d textures wait for GTK after it let go, want 0", n)
	}

	// Shown again, the view draws into the same slot. Its token forgot
	// the retired texture, so releasing the new one keeps it for reuse.
	viewMakeCurrentC(view)
	next := publishTestSlot(view, &pane.slots[0])
	dropLastC(view)
	if viewSlotBusyC(view, 0) {
		t.Fatal("GTK holds the new frame after its last reference went")
	}
	for range 10 {
		glib.MainContextDefault().Iteration(false)
	}
	viewMakeCurrentC(view)
	if !gl.IsTexture(next.tex) || !gl.IsSync(next.sync) {
		t.Fatal("releasing the slot's new texture deleted it")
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
