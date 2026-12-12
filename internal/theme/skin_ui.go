package theme

import "github.com/egoist/mygo/ui"

// SkinUI contains only resources prepared by the host. Lookups capture immutable
// tables owned by this skin, so a switch cannot reuse another pack's geometry.
type SkinUI struct {
	Icon         func(id string) *ProductIcon
	Illustration func(state string, dark bool) ui.ImageSource
	Sidebar      SidebarArt
	StartActions [3]string
}

type ProductIcon struct{ Fill, Line, Accent *ui.SVG }

type SidebarArt struct {
	Scene       string
	Light, Dark ui.ImageSource
	Layers      []SceneLayer
	Drift       bool
}

// AvailableSkinUI reports the active theme's contributions before user filtering.
func AvailableSkinUI() (string, SkinUI) {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin == nil {
		return "", SkinUI{}
	}
	return activeSkinOwner, activeSkin.OfferedUI
}

// RefreshSkinUI re-applies host controls without decoding any images on the UI thread.
func RefreshSkinUI(owner string, filter func(SkinUI) SkinUI) {
	skinMu.Lock()
	defer skinMu.Unlock()
	if activeSkin != nil && activeSkinOwner == owner {
		activeSkin.UI = filter(activeSkin.OfferedUI)
	}
}

func SkinIcon(id string) *ProductIcon {
	if !skinActive() {
		return nil
	}
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin != nil && activeSkin.UI.Icon != nil {
		return activeSkin.UI.Icon(id)
	}
	return nil
}

// Surfaces live only as long as their active theme.
func (p Palette) SidebarArt() SidebarArt {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin != nil {
		return activeSkin.UI.Sidebar
	}
	return SidebarArt{}
}

func (p Palette) StartActions() [3]string {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin != nil {
		return activeSkin.UI.StartActions
	}
	return [3]string{}
}

func (p Palette) SkinIllustration(state string) ui.ImageSource {
	skinMu.RLock()
	defer skinMu.RUnlock()
	if activeSkin != nil && activeSkin.UI.Illustration != nil {
		return activeSkin.UI.Illustration(state, p.Dark)
	}
	return nil
}
