package theme

// Settings navigation follows the window: the preferred width applies at the
// reference window width and scales proportionally on either side of it.
const (
	SettingsSidebarMinWidth float32 = 180
	SettingsContentFloor    float32 = 480

	settingsSidebarRefWindow float32 = 1280
	settingsSidebarMaxScale  float32 = 1.25
)

// SettingsSidebarScale returns the window-driven multiplier for the preferred width.
func SettingsSidebarScale(winW float32) float32 {
	minScale := SettingsSidebarMinWidth / SidebarDefaultWidth
	return min(max(winW/settingsSidebarRefWindow, minScale), settingsSidebarMaxScale)
}

// SettingsSidebarRange returns the docked width limits for the given window.
func SettingsSidebarRange(winW float32) (minW, maxW float32) {
	scale := SettingsSidebarScale(winW)
	minW = max(SidebarMinWidth*scale, SettingsSidebarMinWidth)
	maxW = min(SidebarMaxWidth*scale, winW-SettingsContentFloor)
	minW = max(min(minW, maxW), SettingsSidebarMinWidth)
	return minW, max(maxW, minW)
}

// SettingsSidebarWidth resolves the docked width from the preferred width.
func SettingsSidebarWidth(preferred, winW float32) float32 {
	if preferred <= 0 {
		preferred = SidebarDefaultWidth
	}
	minW, maxW := SettingsSidebarRange(winW)
	return min(max(preferred*SettingsSidebarScale(winW), minW), maxW)
}
