package plugins

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"block/internal/files"
	"block/internal/theme"
)

// Display preferences belong to the host. Published snapshots are immutable.
// Never change the manifest used to validate plugin commands and RPCs.
type displayPreferences struct {
	Hidden      map[string]bool   `json:"hidden,omitempty"`
	Preferred   map[string]string `json:"preferred,omitempty"`
	StatusOrder []string          `json:"status_order,omitempty"`
	Themes      *themePair        `json:"themes,omitempty"`
	filtered    map[string]bool
}

type DisplayEntry struct {
	PluginID, PluginName, Kind, ID, Label string
	Hidden, Preferred, Active             bool
}

func (e DisplayEntry) Key() string              { return displayKey(e.PluginID, e.Kind, e.ID) }
func displayKey(plugin, kind, id string) string { return plugin + "/" + kind + "/" + id }
func (s *Supervisor) displayPrefs() *displayPreferences {
	if p := s.display.Load(); p != nil {
		return p
	}
	return &displayPreferences{}
}

func readDisplayPreferences(dir string) *displayPreferences {
	var p displayPreferences
	if dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, "plugins", "display.json")); err == nil && json.Unmarshal(b, &p) != nil {
			return &displayPreferences{}
		}
	}
	return &p
}

func (s *Supervisor) publishDisplayPreferences(p *displayPreferences) {
	p.filtered = make(map[string]bool)
	for k, hidden := range p.Hidden {
		if hidden {
			id, _, _ := strings.Cut(k, "/")
			p.filtered[id] = true
		}
	}
	s.display.Store(p)
	s.contributionEpoch.Add(1)
}

// ContributionRevision lets open menus detect changes without enumerating plugins
// on each frame or rebuilding when unrelated plugin views request a redraw.
func (s *Supervisor) ContributionRevision() uint64 {
	if s == nil {
		return 0
	}
	return s.contributionEpoch.Load()
}

func (s *Supervisor) hidden(plugin, kind, id string) bool {
	p := s.display.Load()
	return p != nil && p.Hidden[displayKey(plugin, kind, id)]
}

// SettingsEntryVisible only affects the sidebar. The store can still open a
// plugin's settings directly so the user can update or remove the plugin.
func (s *Supervisor) SettingsEntryVisible(id string) bool { return !s.hidden(id, "settings_nav", "*") }

func (s *Supervisor) StatusStripVisible() bool { return !s.hidden("*", "status_strip", "*") }

// DisplayEntries includes hidden entries so a user can always restore them.
func (s *Supervisor) DisplayEntries() []DisplayEntry {
	prefs := s.displayPrefs()
	loc := s.Locale()
	var out []DisplayEntry
	owner, offered := theme.AvailableSkinUI()
	activeBackdrop, _ := s.ActiveBackdrop()
	picker := s.ActiveFileIconPicker()
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.installed {
		if a.Manifest.ID == DiagnosticsPluginID {
			continue
		}
		m := a.Manifest
		name := m.Name.Resolve(loc)
		add := func(kind, id, label string) {
			if label == "" {
				label = id
			}
			e := DisplayEntry{PluginID: m.ID, PluginName: name, Kind: kind, ID: id, Label: label, Preferred: prefs.Preferred[kind] == m.ID}
			e.Hidden = prefs.Hidden[e.Key()]
			switch kind {
			case "themes":
				e.Preferred = strings.HasPrefix(prefs.Themes.key(theme.IsDark()), m.ID+"/")
				e.Active = owner == m.ID
			case "backdrops":
				e.Active = activeBackdrop.PluginID == m.ID
			case "file_icons":
				e.Active = picker != nil && picker.PluginID == m.ID
			}
			out = append(out, e)
		}
		if m.HasSettingsPage() {
			add("settings_nav", "*", name)
		}
		if !a.Enabled {
			continue
		}
		dirs := slices.Clone(s.runtimeIgnoredDirs[m.ID])
		if c := m.Contributes; c != nil {
			for _, v := range c.TitlebarButtons {
				add("titlebar", v.ID, v.Tooltip.Resolve(loc))
			}
			for _, v := range c.StatusItems {
				add("status", v.ID, v.Text.Resolve(loc))
			}
			for _, v := range c.SidebarSections {
				add("sidebar", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.SettingsSections {
				add("settings", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.FileBadges {
				add("badges", v.ID, v.Tooltip.Resolve(loc))
			}
			for _, v := range c.FileIcons {
				add("file_icons", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.BlockTypes {
				add("block_types", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.BlockDecorators {
				add("decorators", v.ID, v.Language)
			}
			for _, v := range c.Commands {
				if !v.Hidden {
					add("commands", v.ID, v.Title.Resolve(loc))
				}
			}
			for _, menu := range []struct {
				kind    string
				entries []MenuContrib
			}{{"page_menu", c.PageMenu}, {"editor_menu", c.EditorMenu}, {"slash_menu", c.SlashMenu}, {"sidebar_menu", c.SidebarMenu}, {"tab_menu", c.TabMenu}} {
				for _, v := range menu.entries {
					add(menu.kind, v.ID, v.Title.Resolve(loc))
				}
			}
			for _, v := range c.Panels {
				add("panels", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.Dialogs {
				add("dialogs", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.Stages {
				add("stages", v.ID, v.Title.Resolve(loc))
			}
			for _, v := range c.MenubarItems {
				add("menubar", v.ID, v.Tooltip.Resolve(loc))
			}
			if len(c.Backdrops) > 0 {
				add("backdrops", "*", name)
			}
			if len(c.Themes) > 0 {
				add("themes", "*", name)
				if owner == m.ID {
					if offered.Icon != nil {
						add("theme_ui", "icons", theme.Tr("界面图标", "Product icons"))
					}
					if offered.Illustration != nil {
						add("theme_ui", "illustrations", theme.Tr("空状态插画", "Empty state illustrations"))
					}
					if offered.Sidebar.Scene != "" {
						add("theme_ui", "sidebar", theme.Tr("侧栏装饰", "Sidebar decoration"))
					}
					if offered.StartActions[0] != "" {
						add("theme_ui", "start_actions", theme.Tr("空白页操作", "Start page actions"))
					}
				}
				add("quick_note", "*", name)
				add("ai_indicator", "*", name)
			}
			for _, v := range c.Languages {
				add("languages", v.ID, v.Name.Resolve(loc))
			}
			for _, v := range c.FileViewers {
				add("viewers", v.ID, v.Title.Resolve(loc)+" ("+strings.Join(v.Extensions, ", ")+")")
			}
			for _, v := range c.URIHandlers {
				add("uri_handlers", v.Action, v.Title.Resolve(loc))
			}
			dirs = append(dirs, c.IgnoredDirs...)
		}
		slices.Sort(dirs)
		for _, dir := range slices.Compact(dirs) {
			add("ignored_dirs", dir, dir)
		}
		if !m.IsDeclarativeOnly() {
			add("toast", "*", name)
			if m.HasPermission(PermSystemNotify) {
				add("notifications", "*", name)
			}
			if m.HasPermission(PermSystemBadge) {
				add("app_badge", "*", name)
			}
		}
		if m.HasPermission(PermAIComplete) {
			add("ai", "*", name)
		}
	}
	orderStatus(out, prefs.StatusOrder, func(e DisplayEntry) string {
		if e.Kind == "status" {
			return e.Key()
		}
		return ""
	})
	return out
}

func orderStatus[T any](items []T, order []string, key func(T) string) {
	if len(order) == 0 || len(items) < 2 {
		return
	}
	ranks := make(map[string]int, len(order))
	for i, k := range order {
		ranks[k] = i - len(order)
	}
	slices.SortStableFunc(items, func(a, b T) int { return cmp.Compare(ranks[key(a)], ranks[key(b)]) })
}

func (s *Supervisor) visibleSkinUI(plugin string, v theme.SkinUI) theme.SkinUI {
	p := s.displayPrefs()
	hidden := func(id string) bool { return p.Hidden[displayKey(plugin, "theme_ui", id)] }
	if hidden("icons") {
		v.Icon = nil
	}
	if hidden("illustrations") {
		v.Illustration = nil
	}
	if hidden("sidebar") {
		v.Sidebar = theme.SidebarArt{}
	}
	if hidden("start_actions") {
		v.StartActions = [3]string{}
	}
	return v
}

func (s *Supervisor) setDisplaySkin(plugin string, spec *theme.ThemeSkinSpec) {
	if s.hidden(plugin, "themes", "*") {
		return
	}
	skin := *spec
	skin.OfferedUI = spec.UI
	skin.UI = s.visibleSkinUI(plugin, spec.UI)
	if s.hidden(plugin, "quick_note", "*") {
		skin.QuickNote = nil
	}
	if s.hidden(plugin, "ai_indicator", "*") {
		skin.AIIndicator = nil
	}
	theme.SetActiveSkin(plugin, &skin)
}

// A user-selected theme takes precedence over other plugins' startup hooks.
func (s *Supervisor) preferredTheme() string {
	id := s.displayPrefs().Preferred["themes"]
	if id == "" || s.hidden(id, "themes", "*") {
		return ""
	}
	if a, ok := s.GetInstalled(id); ok && a.Enabled && a.Manifest.Contributes != nil && len(a.Manifest.Contributes.Themes) > 0 {
		return id
	}
	return ""
}

func (s *Supervisor) applyDisplayTheme(id string) error {
	app, ok := s.GetInstalled(id)
	if !ok || !app.Enabled || app.Manifest.Contributes == nil || len(app.Manifest.Contributes.Themes) == 0 || s.hidden(id, "themes", "*") {
		return nil
	}
	base := app.Manifest.Contributes.Themes[0]
	s.contrib.mu.RLock()
	prev := s.contrib.themeSkins[id]
	s.contrib.mu.RUnlock()
	if selected, found := app.Manifest.Contributes.themeByID(prev.ID); found {
		base = selected
	}
	spec, err := loadPluginThemeSkin(app.InstallDir, base.File)
	if err != nil {
		return err
	}
	s.contrib.mu.Lock()
	for k, st := range s.contrib.themeSkins {
		st.Enabled = false
		s.contrib.themeSkins[k] = st
	}
	s.contrib.themeSkins[id] = ThemeSkinState{ID: base.ID, Enabled: true, SkinID: spec.ID}
	s.contrib.saveLocked()
	s.contrib.mu.Unlock()
	s.setDisplaySkin(id, spec)
	return nil
}

// SetDisplayEntry persists a single choice. Provider preference is scoped to
// one kind, so changing a language cannot change tool or menu order.
func (s *Supervisor) SetDisplayEntry(e DisplayEntry, action string) error {
	var order []string
	if action == "up" || action == "down" {
		for _, v := range s.DisplayEntries() {
			if v.Kind == "status" {
				order = append(order, v.Key())
			}
		}
	}
	s.mu.Lock()
	next := *s.displayPrefs()
	next.Hidden = maps.Clone(next.Hidden)
	next.Preferred = maps.Clone(next.Preferred)
	if next.Hidden == nil {
		next.Hidden = map[string]bool{}
	}
	if next.Preferred == nil {
		next.Preferred = map[string]string{}
	}
	switch action {
	case "theme-light", "theme-dark":
		pair := themePair{Light: next.Themes.key(false), Dark: next.Themes.key(true)}
		if action == "theme-dark" {
			pair.Dark = e.ID
		} else {
			pair.Light = e.ID
		}
		next.Themes = &pair
	case "theme-refresh":
		// Reload selected presets after an upgrade or removal.
	case "hide":
		next.Hidden[e.Key()] = true
	case "show":
		delete(next.Hidden, e.Key())
	case "prefer":
		if next.Preferred[e.Kind] == e.PluginID || (e.Kind == "themes" && strings.HasPrefix(next.Themes.key(theme.IsDark()), e.PluginID+"/")) {
			delete(next.Preferred, e.Kind)
		} else {
			next.Preferred[e.Kind] = e.PluginID
			delete(next.Hidden, e.Key())
		}
	case "up", "down":
		i := slices.Index(order, e.Key())
		j := i - 1
		if action == "down" {
			j = i + 1
		}
		if i >= 0 && j >= 0 && j < len(order) {
			order[i], order[j] = order[j], order[i]
			next.StatusOrder = order
		}
	case "reset":
		next = displayPreferences{}
	default:
		s.mu.Unlock()
		return nil
	}
	if e.Kind == "themes" || action == "reset" {
		if action == "prefer" {
			key := ""
			for _, a := range s.installed {
				if a.Manifest.ID == next.Preferred["themes"] && a.Enabled && offersThemes(a) {
					key = a.Manifest.ID + "/" + a.Manifest.Contributes.Themes[0].ID
					break
				}
			}
			next.Themes = &themePair{Light: key, Dark: key}
		}
		if err := s.loadThemesLocked(&next, action == "theme-light" || action == "theme-dark"); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	if s.cfg.AppDataDir != "" {
		dir := filepath.Join(s.cfg.AppDataDir, "plugins")
		err := os.MkdirAll(dir, 0700)
		if err == nil {
			var data []byte
			data, err = json.MarshalIndent(next, "", "  ")
			if err == nil {
				err = files.WriteFileAtomic(filepath.Join(dir, "display.json"), data, 0600)
			}
		}
		if err != nil {
			s.mu.Unlock()
			return err
		}
	}
	s.publishDisplayPreferences(&next)
	changed := s.refreshIgnoredDirsLocked()
	var apps []InstalledApp
	var seq uint64
	if e.Kind == "languages" || e.Kind == "viewers" || action == "reset" {
		apps = slices.Clone(s.installed)
		seq = NextLanguageSyncSeq()
	}
	s.mu.Unlock()
	if seq != 0 {
		s.syncActiveLanguagesAndViewers(apps, seq)
	}
	if e.Kind == "theme_ui" && action != "reset" {
		theme.RefreshSkinUI(e.PluginID, func(v theme.SkinUI) theme.SkinUI { return s.visibleSkinUI(e.PluginID, v) })
	}
	inactiveOnly := (action == "theme-light" && theme.IsDark()) || (action == "theme-dark" && !theme.IsDark())
	if !inactiveOnly && (e.Kind == "themes" || e.Kind == "quick_note" || e.Kind == "ai_indicator" || action == "reset") {
		s.SyncTheme()
	}
	if action == "hide" {
		switch e.Kind {
		case "app_badge":
			go s.clearInactiveSystemBadge(e.PluginID)
		case "stages":
			s.CloseStage(e.PluginID, e.ID)
		case "panels":
			if s.cfg.UI != nil {
				s.cfg.UI.ClosePanel(e.PluginID, e.ID)
			}
		case "dialogs":
			if s.cfg.UI != nil {
				s.cfg.UI.CloseDialog(e.PluginID, e.ID)
			}
		}
	}
	s.notifyIgnoredDirsChanged(changed)
	s.notifyMenubarChanged()
	s.notifyChanged()
	s.notifyRedraw()
	return nil
}

func visibleItems[T any](p *displayPreferences, plugin, kind string, items []T, id func(T) string) []T {
	var kept []T
	for i, v := range items {
		if p.Hidden[displayKey(plugin, kind, id(v))] {
			if kept == nil {
				kept = make([]T, 0, len(items))
				kept = append(kept, items[:i]...)
			}
			continue
		}
		if kept != nil {
			kept = append(kept, v)
		}
	}
	if kept == nil {
		return items
	}
	return kept
}
func (p *displayPreferences) visibleContributions(plugin string, src *Contributes) *Contributes {
	if src == nil || !p.filtered[plugin] {
		return src
	}
	c := *src
	c.TitlebarButtons = visibleItems(p, plugin, "titlebar", c.TitlebarButtons, func(v TitlebarButtonContrib) string { return v.ID })
	c.TitlebarButtons = slices.DeleteFunc(slices.Clone(c.TitlebarButtons), func(b TitlebarButtonContrib) bool {
		return b.Panel != "" && p.Hidden[displayKey(plugin, "panels", b.Panel)]
	})
	c.StatusItems = visibleItems(p, plugin, "status", c.StatusItems, func(v StatusItemContrib) string { return v.ID })
	c.SidebarSections = visibleItems(p, plugin, "sidebar", c.SidebarSections, func(v SidebarSectionContrib) string { return v.ID })
	c.SettingsSections = visibleItems(p, plugin, "settings", c.SettingsSections, func(v SettingsSectionContrib) string { return v.ID })
	c.FileBadges = visibleItems(p, plugin, "badges", c.FileBadges, func(v FileBadgeContrib) string { return v.ID })
	c.FileIcons = visibleItems(p, plugin, "file_icons", c.FileIcons, func(v FileIconPackContrib) string { return v.ID })
	c.BlockTypes = visibleItems(p, plugin, "block_types", c.BlockTypes, func(v BlockTypeContrib) string { return v.ID })
	c.BlockDecorators = visibleItems(p, plugin, "decorators", c.BlockDecorators, func(v BlockDecoratorContrib) string { return v.ID })
	c.Commands = visibleItems(p, plugin, "commands", c.Commands, func(v CommandContrib) string { return v.ID })
	menuID := func(v MenuContrib) string { return v.ID }
	c.PageMenu = visibleItems(p, plugin, "page_menu", c.PageMenu, menuID)
	c.EditorMenu = visibleItems(p, plugin, "editor_menu", c.EditorMenu, menuID)
	c.SlashMenu = visibleItems(p, plugin, "slash_menu", c.SlashMenu, menuID)
	c.SidebarMenu = visibleItems(p, plugin, "sidebar_menu", c.SidebarMenu, menuID)
	c.TabMenu = visibleItems(p, plugin, "tab_menu", c.TabMenu, menuID)
	c.Panels = visibleItems(p, plugin, "panels", c.Panels, func(v PanelContrib) string { return v.ID })
	c.MenubarItems = visibleItems(p, plugin, "menubar", c.MenubarItems, func(v MenubarItemContrib) string { return v.ID })
	c.URIHandlers = visibleItems(p, plugin, "uri_handlers", c.URIHandlers, func(v URIHandlerContrib) string { return v.Action })
	if p.Hidden[displayKey(plugin, "backdrops", "*")] {
		c.Backdrops = nil
	}
	if p.Hidden[displayKey(plugin, "themes", "*")] {
		c.Themes = nil
	}
	return &c
}
func preferProvider(apps []InstalledApp, id string) {
	if id == "" {
		return
	}
	for i, a := range apps {
		if a.Manifest.ID == id {
			copy(apps[1:i+1], apps[:i])
			apps[0] = a
			return
		}
	}
}
func (s *Supervisor) providerContribs(kind string) []InstalledApp {
	apps := s.enabledContribs(func(c *Contributes) bool {
		switch kind {
		case "file_icons":
			return len(c.FileIcons) > 0
		case "block_types":
			return len(c.BlockTypes) > 0
		case "decorators":
			return len(c.BlockDecorators) > 0
		case "backdrops":
			return len(c.Backdrops) > 0
		default:
			return !c.empty()
		}
	})
	preferProvider(apps, s.displayPrefs().Preferred[kind])
	return apps
}
func (s *Supervisor) managedFormats(installed []InstalledApp) []InstalledApp {
	p := s.displayPrefs()
	apps := slices.Clone(installed)
	preferProvider(apps, p.Preferred["languages"])
	for i := range apps {
		m := &apps[i].Manifest
		if m.Contributes == nil {
			continue
		}
		c := *m.Contributes
		c.Languages = visibleItems(p, m.ID, "languages", c.Languages, func(v LanguageContrib) string { return v.ID })
		c.FileViewers = slices.Clone(visibleItems(p, m.ID, "viewers", c.FileViewers, func(v FileViewerContrib) string { return v.ID }))
		for j := range c.FileViewers {
			v := &c.FileViewers[j]
			v.Priority = min(defaultPluginViewerPrio, v.EffectivePriority())
			if p.Preferred["viewers"] == m.ID {
				v.Priority = maxPluginViewerPriority
			}
		}
		m.Contributes = &c
	}
	return apps
}
