package plugins

import (
	"fmt"
	"strings"

	"block/internal/files"
	"block/internal/theme"
)

// Keys include the contribution ID because a single plugin may ship several palettes.
type themePair struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
	skins [2]*theme.ThemeSkinSpec
}

func (p *themePair) key(dark bool) string {
	if p == nil {
		return ""
	}
	if dark {
		return p.Dark
	}
	return p.Light
}
func (p *themePair) skin(dark bool) *theme.ThemeSkinSpec {
	if p == nil {
		return nil
	}
	if dark {
		return p.skins[1]
	}
	return p.skins[0]
}

func offersThemes(a InstalledApp) bool {
	return !a.NeedsUpdate && a.Manifest.HasPermission(PermUIAppearance) && a.Manifest.Contributes != nil && len(a.Manifest.Contributes.Themes) > 0
}

func (s *Supervisor) ThemeChoices() ([]DisplayEntry, [2]string, [2]*theme.ThemeSkinSpec) {
	loc := s.Locale()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var options []DisplayEntry
	for _, a := range s.installed {
		m := a.Manifest
		if !offersThemes(a) || s.hidden(m.ID, "themes", "*") {
			continue
		}
		for _, t := range m.Contributes.Themes {
			label := m.Name.Resolve(loc)
			if title := t.Title.Resolve(loc); len(m.Contributes.Themes) > 1 && title != "" && title != label {
				label += " · " + title
			}
			if !a.Enabled {
				label += theme.Tr("（选择并启用）", " (Enable)")
			}
			options = append(options, DisplayEntry{ID: m.ID + "/" + t.ID, Label: label})
		}
	}
	pair := s.displayPrefs().Themes
	return options, [2]string{pair.key(false), pair.key(true)}, [2]*theme.ThemeSkinSpec{pair.skin(false), pair.skin(true)}
}

func (s *Supervisor) SelectTheme(dark bool, key string) error {
	if id, preset, ok := strings.Cut(key, "/"); ok {
		if a, found := s.GetInstalled(id); found && !a.Enabled && offersThemes(a) && !s.hidden(id, "themes", "*") {
			if _, valid := a.Manifest.Contributes.themeByID(preset); valid {
				s.SetPluginEnabled(id, true)
			}
		}
	}
	action := "theme-light"
	if dark {
		action = "theme-dark"
	}
	return s.SetDisplayEntry(DisplayEntry{Kind: "themes", ID: key}, action)
}

// Resolve once when preferences or plugin files change, never in the render loop.
func (s *Supervisor) loadThemesLocked(next *displayPreferences, strict bool) error {
	pair := themePair{}
	if next.Themes != nil {
		pair = *next.Themes
	}
	for i, key := range []*string{&pair.Light, &pair.Dark} {
		if i == 1 && *key == pair.Light {
			pair.skins[1] = pair.skins[0]
			continue
		}
		pair.skins[i] = nil
		if *key == "" {
			continue
		}
		id, preset, _ := strings.Cut(*key, "/")
		for _, a := range s.installed {
			if a.Manifest.ID != id || !a.Enabled || !offersThemes(a) || next.Hidden[displayKey(id, "themes", "*")] {
				continue
			}
			base, ok := a.Manifest.Contributes.themeByID(preset)
			// Vellum retired its second preset. Keep the chosen theme and
			// leave the independent window translucency preference alone.
			if !ok && id == solidShellSeed.Entry.ID && preset == "classic-solid-contrast" {
				base, ok = a.Manifest.Contributes.themeByID("classic-solid")
				if ok {
					*key = id + "/" + base.ID
				}
			}
			if !ok {
				break
			}
			spec, err := loadPluginThemeSkin(a.InstallDir, base.File)
			if err != nil {
				if strict {
					return err
				}
				files.LogErrorf("load theme %s: %v", *key, err)
				break
			}
			spec.OfferedUI = spec.UI
			pair.skins[i] = spec
			break
		}
		if pair.skins[i] == nil {
			if strict {
				return fmt.Errorf("theme unavailable: %s", *key)
			}
			*key = ""
		}
	}
	next.Themes = &pair
	delete(next.Preferred, "themes")
	return nil
}

func (s *Supervisor) SyncTheme() {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pair := s.displayPrefs().Themes
	dark := theme.IsDark()
	if skin := pair.skin(dark); skin != nil {
		owner, _, _ := strings.Cut(pair.key(dark), "/")
		s.setDisplaySkin(owner, skin)
	} else {
		theme.ClearActiveSkin("")
	}
}

func (s *Supervisor) refreshThemes(id string) {
	pair := s.displayPrefs().Themes
	if id != "" && !strings.HasPrefix(pair.key(false), id+"/") && !strings.HasPrefix(pair.key(true), id+"/") {
		return
	}
	if err := s.SetDisplayEntry(DisplayEntry{Kind: "themes"}, "theme-refresh"); err != nil {
		files.LogErrorf("refresh appearance: %v", err)
	}
}
