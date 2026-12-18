package ui

import (
	"sync"

	"github.com/egoist/mygo/ui"
)

// A popover that closes when the pointer goes down outside it must not close
// on a press of its own trigger button: the press would close it, then the
// click that follows would toggle it open again. Triggers report their press
// with TrackPopoverTrigger, and the popover asks PressedOutsideTrigger.

var (
	popoverTriggerMu   sync.Mutex
	popoverTriggerHeld = map[string]bool{}
)

// TrackPopoverTrigger records whether btn, the button toggling a popover, is
// being pressed. Build the trigger before the popover checks for a press
// outside it, as both happen in the same frame.
func TrackPopoverTrigger(id string, btn ui.Element) ui.Element {
	held := btn.Valid() && btn.Pressed()
	popoverTriggerMu.Lock()
	if held {
		popoverTriggerHeld[id] = true
	} else {
		delete(popoverTriggerHeld, id)
	}
	popoverTriggerMu.Unlock()
	return btn
}

// PopoverTriggerHeld reports whether any of the triggers is being pressed.
func PopoverTriggerHeld(ids ...string) bool {
	popoverTriggerMu.Lock()
	defer popoverTriggerMu.Unlock()
	for _, id := range ids {
		if popoverTriggerHeld[id] {
			return true
		}
	}
	return false
}

// PressedOutsideTrigger reports el.PressedOutside(), except while one of
// the triggers is being pressed, whose click then toggles the popover.
func PressedOutsideTrigger(el ui.Element, triggers ...string) bool {
	if PopoverTriggerHeld(triggers...) {
		return false
	}
	return el.PressedOutside()
}
