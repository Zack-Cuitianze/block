//go:build darwin

package modals

import (
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

const (
	quickWindowUsesPanel               = false
	quickCollectionCanJoinAllSpaces    = 1 << 0
	quickCollectionTransient           = 1 << 3
	quickCollectionIgnoresCycle        = 1 << 6
	quickCollectionFullScreenAuxiliary = 1 << 8
	nsAppActivateIgnoringOtherApps     = 1 << 1
)

// configureQuickWindow configures Quick Note as an activating floating window
// on macOS: it stays on screen when the app is hidden (⌘H, Raycast "Hide App"),
// floats across all Spaces including full-screen apps, and keeps MyGoSurfaceView
// as first responder. Using a regular activating NSWindow (instead of a
// non-activating NSPanel) makes Quick Note the app's main/key window while
// editing so transient external panels like Raycast Clipboard History return
// keyboard focus and paste directly back into Quick Note.
func configureQuickWindow(win *mygo.Window) {
	if win == nil || !mygo.App.IsReady() {
		return
	}
	mygo.RunOnMain(func() {
		handle := win.NativeHandle()
		if handle == 0 {
			return
		}
		nsWin := objc.ID(handle)
		nsWin.Send(objc.RegisterName("setCanHide:"), false)
		behavior := uintptr(quickCollectionCanJoinAllSpaces | quickCollectionFullScreenAuxiliary | quickCollectionIgnoresCycle | quickCollectionTransient)
		nsWin.Send(objc.RegisterName("setCollectionBehavior:"), behavior)
		ensureSurfaceFirstResponderMain(win)
	})
}

// focusQuickWindow makes Quick Note key and activates Block without
// NSApplicationActivateAllWindows so Block's main window stays behind whatever
// app the user is working in.
func focusQuickWindow(win *mygo.Window) {
	if win == nil || !mygo.App.IsReady() {
		return
	}
	mygo.RunOnMain(func() {
		handle := win.NativeHandle()
		if handle == 0 {
			return
		}
		nsWin := objc.ID(handle)
		nsWin.Send(objc.RegisterName("makeKeyAndOrderFront:"), uintptr(0))
		currentApp := objc.Send[objc.ID](objc.ID(objc.GetClass("NSRunningApplication")), objc.RegisterName("currentApplication"))
		if currentApp != 0 {
			objc.Send[bool](currentApp, objc.RegisterName("activateWithOptions:"), uintptr(nsAppActivateIgnoringOtherApps))
		}
		ensureSurfaceFirstResponderMain(win)
	})
}

// showAndFocusQuickWindow shows Quick Note without dragging Block's main window
// forward, then focuses Quick Note and activates Block for single-window input.
func showAndFocusQuickWindow(win *mygo.Window) {
	if win == nil {
		return
	}
	win.ShowInactive()
	focusQuickWindow(win)
}

var appVisibility struct {
	once   sync.Once
	blocks [2]objc.Block
	tokens [2]objc.ID
}

// ObserveAppVisibility runs willHide before AppKit captures the windows to
// restore, and didUnhide on the next turn after it finishes restoring them.
func ObserveAppVisibility(willHide, didUnhide func()) {
	if !mygo.App.IsReady() {
		return
	}
	appVisibility.once.Do(func() {
		mygo.RunOnMain(func() {
			center := objc.ID(objc.GetClass("NSNotificationCenter")).Send(objc.RegisterName("defaultCenter"))
			appVisibility.blocks[0] = objc.NewBlock(func(_ objc.Block, _ objc.ID) {
				willHide()
			})
			appVisibility.blocks[1] = objc.NewBlock(func(_ objc.Block, _ objc.ID) {
				go mygo.RunOnMain(didUnhide)
			})
			for i, notification := range []string{"NSApplicationWillHideNotification", "NSApplicationDidUnhideNotification"} {
				name := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), notification)
				token := center.Send(objc.RegisterName("addObserverForName:object:queue:usingBlock:"), name, uintptr(0), uintptr(0), appVisibility.blocks[i])
				if token != 0 {
					appVisibility.tokens[i] = token.Send(objc.RegisterName("retain"))
				}
			}
		})
	})
}
