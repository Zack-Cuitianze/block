//go:build !darwin

package modals

import "github.com/egoist/mygo"

const quickWindowUsesPanel = true

// configureQuickWindow is a no-op outside macOS.
func configureQuickWindow(*mygo.Window) {}

func focusQuickWindow(win *mygo.Window) {
	if win != nil {
		win.Focus()
	}
}

func showAndFocusQuickWindow(win *mygo.Window) {
	if win != nil {
		win.Show()
		win.Focus()
	}
}

// ObserveAppVisibility is a no-op outside macOS.
func ObserveAppVisibility(func(), func()) {}
